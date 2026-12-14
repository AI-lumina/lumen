// prepare 指令的执行（设计文档 §7.3）：按 item_key 定位本机内容，打包成草稿
// 并上传。密钥命中时阻断（failed），绝不上传命中内容。
//
// 计划偏差（2026-11-29 质量审查，记录于此备查）：
//   - 终态与环境级分开：服务端 4xx 拒绝与空 item_key（草稿被放弃）按 failed
//     回报终态，只有网络/5xx/本机 IO 才留在环境级等下一轮；Tick 分发处对环境
//     级失败 continue 而不是 return，单个坏作业不再饿死本轮。
//   - skill 名字一律取目录名（主设计 §7.2：目录名 = 清单名 = 草稿名，服务端
//     校验三者一致），不读 SKILL.md frontmatter 的 name——它若与目录名不同，
//     每次打包都会被服务端以名字不匹配拒绝。
package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/redact"
	"lumen/internal/share"
)

// maxPrepareBytes 是本机目录能打包上传的总字节上限，与服务端草稿上传的
// multipart 上限（api.maxDraftBody，25MB）对齐：超过必然被拒，提前阻断，
// 免得进入"必然失败的重试循环"。
const maxPrepareBytes = 25 << 20

// runPrepare 执行一条 prepare 指令，返回（结果状态, 给用户看的明细）。
// err 非 nil 表示本轮环境级失败（网络、5xx、本机 IO），不回报，下一轮重试；
// 可判定的坏状态（服务端 4xx、草稿被放弃、密钥命中）返回 failed 终态。
func (s *Syncer) runPrepare(ctx context.Context, job share.Job, agents agentcfg.Config) (string, string, error) {
	switch {
	case job.Kind != "prepare":
		return "", "", fmt.Errorf("runPrepare got job kind %q", job.Kind)
	case job.ItemKey == "":
		// 草稿被用户放弃（draft 删除时 draft_id 置 NULL，JOIN 出来是空串）：
		// 没有可打包的位置。这是终态，回报 failed，不能让设备静默重试 7 天。
		return "failed", "草稿已被放弃，无法打包", nil
	case strings.ContainsRune(job.ItemKey, 0):
		return "", "", fmt.Errorf("bad item_key")
	case job.TargetKind == share.KindMCP:
		return s.prepareMCP(ctx, job, agents)
	case job.TargetKind == share.KindSkill:
		return s.prepareSkill(ctx, job, agents)
	default:
		// 服务端总会带 TargetKind（草稿行必有 kind）；空值只可能是旧服务端
		// 或坏指令——重试不会变好，终态失败而不是无限重试。
		return "failed", fmt.Sprintf("指令缺少打包目标（targetKind=%q）", job.TargetKind), nil
	}
}

// prepareSkill 打包一个 skill 目录：读文件（排除规则与扫描同源）→ 逐文件
// redact 阻断 → 规范 tar.gz → 上传草稿。
func (s *Syncer) prepareSkill(ctx context.Context, job share.Job, agents agentcfg.Config) (string, string, error) {
	// item_key 是清单里的真实路径，但旧版本客户端会把多级链接的中间一跳当成
	// 真实路径上报：解析到底再走目录，WalkDir 不进入作为根的链接。
	src, _, err := agentcfg.Resolve(job.ItemKey)
	if err != nil {
		return "", "", err
	}
	files := map[string][]byte{}
	exec := map[string]bool{}
	err = filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == src {
			return nil
		}
		rel, rerr := filepath.Rel(src, p)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		if share.SkillExcluded(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("%s：链接条目", rel)
		}
		if d.IsDir() {
			return nil
		}
		body, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		if hits := redact.MatchFileBytes(rel, body); len(hits) > 0 {
			parts := make([]string, 0, len(hits))
			for _, h := range hits {
				parts = append(parts, fmt.Sprintf("%s:%d", rel, h.Line))
			}
			return blockedErr{strings.Join(parts, ", ")}
		}
		files[rel] = body
		exec[rel] = isExecutable(d)
		return nil
	})
	var blocked blockedErr
	if err != nil {
		if errors.As(err, &blocked) {
			return "failed", "命中敏感内容：" + blocked.detail, nil
		}
		return "", "", err
	}
	if len(files) == 0 {
		return "", "", fmt.Errorf("目录为空：%s", job.ItemKey)
	}
	var total int64
	for _, body := range files {
		total += int64(len(body))
	}
	if total > maxPrepareBytes {
		return "failed", fmt.Sprintf("目录超出 25MB 上限（%d 字节），服务端必拒，先在本机瘦身", total), nil
	}
	// manifest 从文件集构造（与扫描同源）：sha、大小、可执行位。名字一律取
	// 目录名：草稿名来自清单（清单名 = 目录名），服务端校验表单名 == 草稿名 ==
	// manifest.Name，链上任何一环换成 frontmatter 的 name 都会在名字不同的
	// 时候被打包-上传-拒绝的死循环。frontmatter 只给描述。
	var manifest share.SkillManifest
	for rel := range files {
		manifest.Files = append(manifest.Files, share.SkillFile{
			Path: rel, SHA256: shaHexOf(files[rel]), Size: int64(len(files[rel])),
			Executable: exec[rel],
		})
	}
	slices.SortFunc(manifest.Files, func(a, b share.SkillFile) int {
		return strings.Compare(a.Path, b.Path)
	})
	manifest.Name = filepath.Base(strings.TrimSuffix(job.ItemKey, "/"))
	if body, ok := files["SKILL.md"]; ok {
		_, desc := share.ParseFrontmatter(body)
		manifest.Description = share.ClipDescription(desc)
	}
	if !share.ValidName(manifest.Name) {
		return "failed", "目录名不能用于分享（先在本机改名）：" + manifest.Name, nil
	}
	archive, err := share.BuildArchive(files, exec)
	if err != nil {
		return "", "", err
	}
	definition, err := json.Marshal(manifest)
	if err != nil {
		return "", "", err
	}
	fields := map[string]string{
		"kind":       share.KindSkill,
		"name":       manifest.Name,
		"contentSha": manifest.ContentSHA(),
		"definition": string(definition),
		"secrets":    "[]",
		"size":       fmt.Sprint(manifest.TotalSize()),
		"fileCount":  fmt.Sprint(len(manifest.Files)),
		"archiveSha": shaHexOf(archive),
	}
	if err := client.UploadDraft(ctx, s.cfg.ServerURL, s.cfg.Token, job.DraftID, fields, archive); err != nil {
		if st, rejected := client.IsRejected(err); rejected {
			// 服务端明确拒绝（redact 阻断、名字不匹配、草稿已消费……）：
			// 重试不会变好，回报终态。
			return "failed", fmt.Sprintf("服务端拒绝（%d）：%v", st, err), nil
		}
		return "", "", err
	}
	return "ok", "", nil
}

// blockedErr 是打包被敏感内容阻断：detail 只有文件与行号，绝不含命中值
// （redact.MatchFileBytes 的约定——明细会展示给用户并存服务端）。
type blockedErr struct{ detail string }

func (e blockedErr) Error() string { return "blocked: " + e.detail }

// prepareMCP 打包一个 MCP 条目：读原始定义 → 提取密钥槽 → leftover 阻断 → 上传。
// item_key = <agent>/<name>（与扫描端一致）；从该 agent 的配置读出的是原始值版本。
func (s *Syncer) prepareMCP(ctx context.Context, job share.Job, agents agentcfg.Config) (string, string, error) {
	agent, name, found := strings.Cut(job.ItemKey, "/")
	if !found || name == "" {
		return "failed", fmt.Sprintf("坏掉的 MCP item_key：%q", job.ItemKey), nil
	}
	if !slices.Contains(share.SupportedAgents, agent) {
		return "failed", "不支持的 agent：" + agent, nil
	}
	if redact.ContainsSecret(name) {
		// 名字会原样进 definition 与表单字段回显，服务端不扫它——这里拦住，
		// 明细里也不回显名字本身。
		return "failed", "MCP 名字命中密钥规则，不能分享", nil
	}
	specs, err := agents.ReadMCP(agent)
	if err != nil {
		return "", "", err
	}
	var raw *share.MCPSpec
	for i := range specs {
		if specs[i].Name == name {
			raw = &specs[i]
			break
		}
	}
	if raw == nil {
		return "", "", fmt.Errorf("mcp %s not found in %s config", name, agent)
	}
	masked, slots, leftover := share.ExtractSecrets(*raw, redact.ContainsSecret)
	if len(leftover) > 0 {
		return "failed", "有像密钥的值没有规则能变成槽：" + strings.Join(leftover, "; "), nil
	}
	definition, err := masked.Canonical()
	if err != nil {
		return "", "", err
	}
	slotsJSON, err := json.Marshal(slots)
	if err != nil {
		return "", "", err
	}
	fields := map[string]string{
		"kind":       share.KindMCP,
		"name":       name,
		"contentSha": masked.ContentSHA(),
		"definition": string(definition),
		"secrets":    string(slotsJSON),
	}
	if err := client.UploadDraft(ctx, s.cfg.ServerURL, s.cfg.Token, job.DraftID, fields, nil); err != nil {
		if st, rejected := client.IsRejected(err); rejected {
			return "failed", fmt.Sprintf("服务端拒绝（%d）：%v", st, err), nil
		}
		return "", "", err
	}
	return "ok", "", nil
}

func shaHexOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
