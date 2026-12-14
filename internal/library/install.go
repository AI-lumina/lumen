// install 指令的执行（主设计 §7.6）。skill 五步：下载校验 → 解包到 tmp →
// 冲突检查（全有或全无）→ 实体入库 + 各 agent 建链接 → 记账。MCP 四步：
// 槽解析 → 冲突检查 → 写入（三件保障在 agentcfg.WriteMCP）→ 记账。
// 需要重试的失败分两类回报：判定性的终态（conflict/unsupported/needs_secret/
// failed）直接回报；环境级（网络、IO、ErrHeld）返回 error 不回报，下一轮重来。
//
// 指令路径与内容路径共用落地段：InstallFromContent / InstallMCPFromContent 是
// 「内容已在本地」的入口（团队仓库对账，internal/reconcile 用），指令路径先取
// 输入（installVersion + 下载）再进同一段。落地段行为两条路径完全一致。
package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/share"
)

// runInstall 执行一条 install 指令。返回（结果状态, 给用户看的明细, 环境级错误）。
func (s *Syncer) runInstall(ctx context.Context, job share.Job) (string, string, error) {
	if job.Kind != "install" {
		return "", "", fmt.Errorf("runInstall got job kind %q", job.Kind)
	}
	if job.Version < 1 {
		return "failed", "指令缺少版本号", nil
	}
	// 指令按 TargetKind 分流（服务端从分享行的 kind 带出；见 handleDeviceJobs）。
	// 空值只可能来自旧服务端或分享行已删——重试不会变好，终态失败。
	switch job.TargetKind {
	case share.KindSkill:
		return s.installSkill(ctx, job)
	case share.KindMCP:
		return s.installMCP(ctx, job)
	default:
		return "failed", fmt.Sprintf("指令缺少安装目标（targetKind=%q）", job.TargetKind), nil
	}
}

// installVersion 取一个分享版本的完整定义。分享对该设备所有者已不可见 → 404
// → 这条指令已不可能完成，终态 failed（重放也不会变好，§7.6 前置）。
func (s *Syncer) installVersion(ctx context.Context, job share.Job) (*share.ShareVersion, string, string, error) {
	ver, err := client.GetShareVersion(ctx, s.cfg.ServerURL, s.cfg.Token,
		job.TargetKind, job.ShareID, job.Version)
	if err != nil {
		if st, rejected := client.IsRejected(err); rejected && st == http.StatusNotFound {
			return nil, "failed", "分享已不可见，无法安装", nil
		}
		return nil, "", "", err
	}
	return ver, "", "", nil
}

// installSkill 实现 §7.6 的 skill 五步的取输入段（步骤 1），落地交给
// installFromContent（步骤 2–5）。
func (s *Syncer) installSkill(ctx context.Context, job share.Job) (string, string, error) {
	detected := s.cfg.Agents.Detected()
	if len(detected) == 0 {
		return "unsupported", "设备上没有受支持的 agent", nil
	}
	ver, status, detail, err := s.installVersion(ctx, job)
	if err != nil || status != "" {
		return status, detail, err
	}
	// 步骤 1：下载并校验 sha256（DownloadArchive 内置校验与 20MB 上限）。
	if ver.ArchiveSHA == "" {
		return "failed", "skill 版本缺少归档", nil
	}
	data, err := client.DownloadArchive(ctx, s.cfg.ServerURL, s.cfg.Token,
		job.ShareID, job.Version, ver.ArchiveSHA)
	if err != nil {
		// 只对判定性的拒绝（不可见/禁止）终态；401 等按环境级下一轮重试（§11）
		if st, rejected := client.IsRejected(err); rejected &&
			(st == http.StatusNotFound || st == http.StatusForbidden) {
			return "failed", fmt.Sprintf("服务端拒绝（下载）：%v", err), nil
		}
		return "", "", err
	}
	// tmp 名沿用指令 id：幂等重放的断言与排查都以它为锚。
	return s.installFromContent(job.ShareID, ver, data, "install-"+job.ID)
}

// InstallFromContent 从归档字节安装一个 skill 版本——内容已在本地（团队仓库
// 对账的入口，internal/reconcile 打包后调它），只差落地段。ver.Version 决定
// 实体目录与记账版本，shareID 是账本与实体目录的键。返回与指令路径同一词汇的
// （结果状态, 明细）；error 是环境级失败。
func (s *Syncer) InstallFromContent(shareID string, ver *share.ShareVersion, archive []byte) (string, string, error) {
	if s.cfg.Ledger == nil {
		return "", "", errors.New("安装记账不可用")
	}
	// shareID 含 /（git/<slug>/<name>），tmp 是目录名：换掉斜杠。
	tmp := "install-" + strings.NewReplacer("/", "_").Replace(shareID) +
		"-v" + fmt.Sprint(ver.Version)
	return s.installFromContent(shareID, ver, archive, tmp)
}

// installFromContent 是 skill 安装的落地段（§7.6 步骤 2–5）：解包到 tmp →
// 冲突检查（全有或全无）→ 实体入库 + 各 agent 建链接 → 旧版本清理 → 记账。
// tmpName 是解包临时目录的基名（指令路径 install-<jobID>，对账路径
// install-<shareID>-v<N>，互不碰撞）。两条调用路径行为一致。
func (s *Syncer) installFromContent(shareID string, ver *share.ShareVersion, archive []byte, tmpName string) (string, string, error) {
	detected := s.cfg.Agents.Detected()
	if len(detected) == 0 {
		return "unsupported", "设备上没有受支持的 agent", nil
	}
	old, err := s.cfg.Ledger.Get(shareID)
	if err != nil {
		return "", "", err
	}
	// 步骤 2：解包到 tmp（InspectArchive 已拒绝绝对路径/../链接条目/超限/
	// 重复条目），与实体同卷（library 在 stateDir 内，tmp 也在其中）。
	_, contents, err := share.InspectArchive(archive)
	if err != nil {
		return "failed", fmt.Sprintf("归档不合规：%v", err), nil
	}
	tmpDir := filepath.Join(s.cfg.LibraryDir, "tmp", tmpName)
	if err := os.RemoveAll(tmpDir); err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmpDir)
	for rel, body := range contents {
		p := filepath.Join(tmpDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", "", err
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			return "", "", err
		}
	}
	// 步骤 3：逐落点冲突检查（共享目录只读，不参与）。同名条目不是这个分享的
	// → 该落点跳过，其余落点照装（25 家后按部分成功处理）。「不是这个分享的」
	// 有两种：用户自己的内容；lumen 为另一个分享装的链接——后者也在 library
	// 里，但那是别人的安装，不能借重装之名改指向。
	dirAgents := map[string][]string{}
	for _, a := range detected {
		for _, dir := range s.cfg.Agents.OwnSkillsDirs(a) {
			dirAgents[dir] = appendUnique(dirAgents[dir], a)
		}
	}
	shareRoot := filepath.Join(s.cfg.LibraryDir, "skills", shareID)
	conflictDirs := map[string]bool{}
	var conflicts, foreign []string
	for dir := range dirAgents {
		p := filepath.Join(dir, ver.Name)
		_, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", "", err
		}
		if agentcfg.SkillLinkPointsInto(p, shareRoot) {
			continue
		}
		conflictDirs[dir] = true
		conflicts = append(conflicts, p)
		if agentcfg.IsOurSkillLink(p, s.cfg.LibraryDir) {
			foreign = append(foreign, p)
		}
	}
	sort.Strings(conflicts)
	sort.Strings(foreign)
	// 幂等：同版本同内容已装、所有 detected agent 的链接都完好 → 直接成功。
	if old != nil && old.Version == ver.Version && old.ContentSHA == ver.ContentSHA &&
		old.State == "ok" && s.skillIntact(old) && sameAgentSet(old.Agents, detected) {
		return "ok", "", nil
	}
	// 步骤 4：实体入库 + 各落点建链接。单个落点失败只记该落点，不撤回其他
	// （部分成功；下一轮对账按 content_sha 相同再试）。
	entity := filepath.Join(shareRoot, fmt.Sprint(ver.Version))
	if err := os.RemoveAll(entity); err != nil {
		return "", "", err
	}
	// os.Rename 不建父目录：实体层级先落好
	if err := os.MkdirAll(filepath.Dir(entity), 0o755); err != nil {
		return "", "", err
	}
	if err := os.Rename(tmpDir, entity); err != nil {
		return "", "", err
	}
	var created []string
	var okAgents []string
	var failed []string
	for dir, agents := range dirAgents {
		if conflictDirs[dir] {
			failed = append(failed, agents...)
			continue
		}
		if err := agentcfg.LinkSkill(dir, ver.Name, entity); err != nil {
			if errors.Is(err, agentcfg.ErrConflict) {
				conflicts = append(conflicts, filepath.Join(dir, ver.Name))
			}
			failed = append(failed, agents...)
			continue
		}
		created = append(created, filepath.Join(dir, ver.Name))
		for _, a := range agents {
			okAgents = appendUnique(okAgents, a)
		}
	}
	sort.Strings(created)
	sort.Strings(conflicts)
	sort.Strings(failed)
	if len(created) == 0 {
		os.RemoveAll(entity)
		if len(conflicts) > 0 {
			return "conflict", skillConflictDetail(conflicts, foreign), nil
		}
		return "failed", "没有可写的 skills 落点", nil
	}
	// 旧版本实体清理（library 内的递归删除）。
	if entries, err := os.ReadDir(shareRoot); err == nil {
		for _, e := range entries {
			if e.Name() != fmt.Sprint(ver.Version) {
				os.RemoveAll(filepath.Join(shareRoot, e.Name()))
			}
		}
	}
	// 步骤 5：记账。部分成功写 partial，并保留冲突/失败明细供网页展示。
	state := "ok"
	detail := ""
	if len(conflicts) > 0 || len(failed) > 0 {
		state = "partial"
		var parts []string
		if len(conflicts) > 0 {
			parts = append(parts, "冲突："+skillConflictDetail(conflicts, foreign))
		}
		if len(failed) > 0 {
			parts = append(parts, "未装："+strings.Join(uniqueStrings(failed), ", "))
		}
		detail = strings.Join(parts, "；")
	}
	linkPaths := append([]string{}, created...)
	sort.Strings(linkPaths)
	if err := s.cfg.Ledger.Upsert(InstallRecord{
		Kind: share.KindSkill, ShareID: shareID, Name: ver.Name,
		Version: ver.Version, ContentSHA: ver.ContentSHA,
		Agents: okAgents, LinkPaths: linkPaths, EntityDir: entity, State: state, Detail: detail,
	}); err != nil {
		return "", "", err
	}
	return state, detail, nil
}

// skillIntact 校验记账里的实体与链接都还在、链接仍指向这个分享（幂等判定）。
// 检测到的 agent 集可能比记账时少（用户卸了 agent），语义按"各自仍是这个
// 分享的链接且存在"判，不要求与本轮 detected 完全一致。链接被用户换了指向、
// 或被别的同名分享占了，都不算在。
func (s *Syncer) skillIntact(rec *InstallRecord) bool {
	if fi, err := os.Stat(rec.EntityDir); err != nil || !fi.IsDir() {
		return false
	}
	shareRoot := filepath.Join(s.cfg.LibraryDir, "skills", rec.ShareID)
	for _, p := range rec.LinkPaths {
		if !agentcfg.SkillLinkPointsInto(p, shareRoot) {
			return false
		}
	}
	return true
}

// skillConflictDetail 把冲突落点按来源分开说：用户自己的内容，和 lumen 为
// 另一个分享装的链接（foreign 是 conflicts 里属于后者的那部分）。
func skillConflictDetail(conflicts, foreign []string) string {
	var own []string
	for _, p := range conflicts {
		if !slices.Contains(foreign, p) {
			own = append(own, p)
		}
	}
	var parts []string
	if len(own) > 0 {
		parts = append(parts, "同名条目不是 lumen 装的："+strings.Join(own, "; "))
	}
	if len(foreign) > 0 {
		parts = append(parts, "同名条目是 lumen 为另一个分享装的："+strings.Join(foreign, "; "))
	}
	return strings.Join(parts, "；")
}

// installMCP 实现 §7.6 的 MCP 四步的取输入段，落地交给 InstallMCPFromContent。
func (s *Syncer) installMCP(ctx context.Context, job share.Job) (string, string, error) {
	detected := s.cfg.Agents.Detected()
	if len(detected) == 0 {
		return "unsupported", "设备上没有受支持的 agent", nil
	}
	ver, status, detail, err := s.installVersion(ctx, job)
	if err != nil || status != "" {
		return status, detail, err
	}
	return s.InstallMCPFromContent(job.ShareID, ver)
}

// InstallMCPFromContent 从版本定义安装一个 MCP——定义（含密钥槽）已在本地
// （团队仓库对账的入口），只差落地段：transport 分流 → 槽解析 → 冲突检查 →
// 写入 → 记账。槽值经 client.LoadSecret(shareID, 槽)（keyring → 环境变量
// LUMEN_SECRET_<槽>）。返回与指令路径同一词汇的（结果状态, 明细）。
func (s *Syncer) InstallMCPFromContent(shareID string, ver *share.ShareVersion) (string, string, error) {
	if s.cfg.Ledger == nil {
		return "", "", errors.New("安装记账不可用")
	}
	detected := s.cfg.Agents.Detected()
	if len(detected) == 0 {
		return "unsupported", "设备上没有受支持的 agent", nil
	}
	old, err := s.cfg.Ledger.Get(shareID)
	if err != nil {
		return "", "", err
	}
	var spec share.MCPSpec
	if err := json.Unmarshal([]byte(ver.Definition), &spec); err != nil {
		return "failed", "定义不是合法的 MCP JSON", nil
	}
	spec.Name = ver.Name
	// 按 transport 与通道能力筛目标：没有 MCP 通道的、不支持该传输的都跳过。
	var targets, skipped []string
	for _, a := range detected {
		as, ok := agentcfg.Spec(a)
		if !ok || !as.HasMCP() {
			skipped = append(skipped, a+"（无 MCP 通道）")
			continue
		}
		if !as.Supports(spec.Transport) {
			skipped = append(skipped, a+"（不支持 "+spec.Transport+"）")
			continue
		}
		targets = append(targets, a)
	}
	if len(targets) == 0 {
		return "unsupported", "本机的 agent 都不支持 " + spec.Transport + " 传输", nil
	}
	// 步骤 1：解析槽。任一缺失 → needs_secret，不写任何配置（§7.6/§7.8）。
	var missing []string
	values := map[string]string{}
	for _, slot := range ver.Secrets {
		v, err := client.LoadSecret(shareID, slot)
		if err != nil {
			return "", "", err
		}
		if v == "" {
			missing = append(missing, slot)
			continue
		}
		values[slot] = v
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		// 记账只含 ID/版本/缺失槽名（retryNeedsSecret 按 Detail 的逗号分隔
		// 槽名重试），槽引用版定义随之存档；EntrySHA 沿用旧版（配置未动）。
		rec := InstallRecord{Kind: share.KindMCP, ShareID: shareID, Name: ver.Name,
			Version: ver.Version, ContentSHA: ver.ContentSHA,
			EntrySlots: ver.Definition, State: "needs_secret",
			Detail: strings.Join(missing, ",")}
		if old != nil && old.EntrySHA != "" {
			rec.EntrySHA = old.EntrySHA
		}
		if err := s.cfg.Ledger.Upsert(rec); err != nil {
			return "", "", err
		}
		return "needs_secret", "缺少密钥槽：" + strings.Join(missing, ", ") +
			"（lumen secret set " + ver.Name + " <槽名>）", nil
	}
	// 槽引用替换成真实值（值只进 agent 配置，§7.8：与手工配置 MCP 同果）。
	resolved := spec
	for slot, v := range values {
		ref := share.SecretRef(slot)
		for i, a := range resolved.Args {
			resolved.Args[i] = strings.ReplaceAll(a, ref, v)
		}
		for k, ev := range resolved.Env {
			resolved.Env[k] = strings.ReplaceAll(ev, ref, v)
		}
		for k, hv := range resolved.Headers {
			resolved.Headers[k] = strings.ReplaceAll(hv, ref, v)
		}
		resolved.URL = strings.ReplaceAll(resolved.URL, ref, v)
	}
	entrySHA := specSHA(resolved)
	// 步骤 2：逐 agent 冲突检查。同名条目不是 lumen 装的 → 该 agent 跳过，其余
	// 照装（部分成功）；已是目标内容（幂等）或上一版 lumen 装的（升级）→ 允许。
	conflictAgents := map[string]bool{}
	var conflicts []string
	for _, a := range targets {
		current, err := s.cfg.Agents.ReadMCP(a)
		if err != nil {
			conflictAgents[a] = true
			conflicts = append(conflicts, a+"（读配置失败："+err.Error()+"）")
			continue
		}
		for _, e := range current {
			if e.Name != ver.Name {
				continue
			}
			oldSHA := ""
			if old != nil {
				oldSHA = old.AgentEntries[a]
				if oldSHA == "" {
					oldSHA = old.EntrySHA // 旧记录只有全局一份
				}
			}
			if specSHA(e) == entrySHA || specSHA(e) == specSHA(spec) || (oldSHA != "" && specSHA(e) == oldSHA) {
				continue
			}
			conflictAgents[a] = true
			conflicts = append(conflicts, a+"/"+ver.Name)
		}
	}
	// 步骤 3：逐 agent 写入（备份/锁/原子最小改动在 WriteMCP 内）。一个失败
	// 不阻断其他；写成功的记进 agent_entries。
	agentEntries := map[string]string{}
	var written, failed []string
	for _, a := range targets {
		if conflictAgents[a] {
			continue
		}
		if err := agentcfg.WriteMCP(s.cfg.Agents, a, ver.Name, resolved,
			filepath.Join(s.cfg.LibraryDir, "backup")); err != nil {
			failed = append(failed, a+"："+err.Error())
			continue
		}
		written = append(written, a)
		agentEntries[a] = entrySHA
	}
	sort.Strings(written)
	sort.Strings(conflicts)
	sort.Strings(failed)
	if len(written) == 0 {
		if len(conflicts) > 0 {
			return "conflict", "同名条目不是 lumen 装的：" + strings.Join(conflicts, "; "), nil
		}
		return "failed", "没有可写的 MCP 目标：" + strings.Join(failed, "; "), nil
	}
	// 步骤 4：记账（记 lumen 写进去的那份：sha + 槽引用版条目，不存明文值）。
	state := "ok"
	detail := "装到 " + strings.Join(written, ", ")
	if len(skipped) > 0 {
		detail += "；跳过 " + strings.Join(skipped, ",")
	}
	if len(conflicts) > 0 || len(failed) > 0 {
		state = "partial"
		if len(conflicts) > 0 {
			detail += "；冲突 " + strings.Join(conflicts, "; ")
		}
		if len(failed) > 0 {
			detail += "；失败 " + strings.Join(failed, "; ")
		}
	}
	if err := s.cfg.Ledger.Upsert(InstallRecord{
		Kind: share.KindMCP, ShareID: shareID, Name: ver.Name,
		Version: ver.Version, ContentSHA: ver.ContentSHA, Agents: written,
		EntrySHA: entrySHA, EntrySlots: ver.Definition, AgentEntries: agentEntries,
		State: state, Detail: detail,
	}); err != nil {
		return "", "", err
	}
	return state, detail, nil
}

// specSHA 是条目的 canonical sha（记账比对基准）。
func specSHA(s share.MCPSpec) string {
	b, err := s.Canonical()
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// uniqueStrings 去重并排序。
func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// sameAgentSet 比较记账里的 agent 集与本轮检测集；用于「新装了 agent 时补链接」。
func sameAgentSet(old, detected []string) bool {
	if len(old) != len(detected) {
		return false
	}
	want := map[string]bool{}
	for _, a := range old {
		want[a] = true
	}
	for _, a := range detected {
		if !want[a] {
			return false
		}
	}
	return true
}
