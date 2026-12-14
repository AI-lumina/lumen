// Package reconcile 是阶段二的团队仓库对账引擎（设计补遗
// docs/superpowers/specs/2026-12-04-lumen-stage2-sync-design.md）：守护进程从
// 团队 git 仓库拉取 skills / MCP 定义，与本地账本（state.db 的 installed 表）
// 对账，经既有 S3 安装引擎（library.InstallFromContent / InstallMCPFromContent）
// 落地；仓库里消失的条目本地卸载（成员改过的实体自动进 backup，teamai 语义）。
//
// 它跑在 watcher 进程的独立 goroutine 里（watcher.Config.ReconcileLoop 注入，
// watcher 负责 panic recover），失败只写日志，不碰采集的进程内状态。账本键
// 复用整张 installed 表：share_id = git/<repoSlug>/<name>，不迁移。
package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/library"
	"lumen/internal/share"
	"lumen/internal/transcript"
)

const (
	// TickEvery 是对账循环的轮间隔（与分享循环同节奏，设计 §1：每 60s）。
	TickEvery = 60 * time.Second
	// gitTimeout 是单个 git 命令的时限；超时按整轮跳过处理。
	gitTimeout = 120 * time.Second
)

// gitIDPrefix 是 git 来源条目在 installed.share_id 里的命名空间前缀。上报侧
// （library.reportInstalls）按它过滤：服务端 ReplaceDeviceInstalls 只认已知
// share_id，git 行是本地事实，发上去会被整体丢弃。
const gitIDPrefix = "git/"

// ShareID 构造 git 来源条目的账本键：git/<repoSlug>/<name>。
func ShareID(repoSlug, name string) string { return gitIDPrefix + repoSlug + "/" + name }

// Result 是一轮对账的结果（设计 §4），lumen sync status 与日志消费，
// 并落盘 <SyncDir>/last-result.json。Blocked 与 Failed 都是「该条目保留旧版」：
// Blocked 是用户可修的阻断（明文密钥、缺密钥槽），Failed 是冲突、坏定义、
// 环境失败。
type Result struct {
	Installed []string `json:"installed,omitempty"`
	Updated   []string `json:"updated,omitempty"`
	Removed   []string `json:"removed,omitempty"`
	Partial   []string `json:"partial,omitempty"` // 装到了部分工具（冲突/单点失败）
	Blocked   []string `json:"blocked,omitempty"`
	Failed    []string `json:"failed,omitempty"`
	Skipped   string   `json:"skipped,omitempty"`
	At        int64    `json:"at,omitempty"` // unix millis，saveResult 落盘时填
}

// Reconciler 是对账引擎。Ledger 为 nil 或 Repo 为空时整轮跳过。
type Reconciler struct {
	Repo       string // 团队仓库地址（本地路径也行；凭据由系统 git 自己管，O3）
	Ref        string // 分支；空 = main
	LibraryDir string // <stateDir>/library：skill 实体 / tmp / backup 的根
	SyncDir    string // <stateDir>/sync：git 检出与 last-result.json 的根
	Ledger     *library.Ledger
	Agents     agentcfg.Config
	Quiet      bool

	// 下面三个是对账循环跨轮记忆（都只在对账 goroutine 里读写，无需锁）。
	// verifiedRepo/verifiedRef：已验证「检出属于这个仓库、这个分支」——pull 不
	// 会改这两件事，闲置轮据此省掉 rev-parse/remote 两个探测进程；配置换仓库
	// 或分支后不再匹配，探测照跑。lastRepo/lastRef/lastHead：上一轮完整跑完且
	// 无 Failed/Partial 时的仓库/分支/HEAD——三者都没动且已装 skill 完好时，
	// 下一轮逐条目打包必然全是 no-op，跳过（见 Reconcile）。lastSkillBlocked：
	// 那一轮被阻断的 skill 名单，闲置轮沿用。
	verifiedRepo     string
	verifiedRef      string
	lastRepo         string
	lastRef          string
	lastHead         string
	lastSkillBlocked []string
}

// FromDirs 从状态目录构造对账引擎（cmd watch / cmd sync 与 uiconsole 控制台
// 共用同一份目录推导，不复制逻辑）。ledger 可为 nil——调用方在构造前自行把关。
func FromDirs(repo, ref, stateDir string, agents agentcfg.Config, ledger *library.Ledger, quiet bool) *Reconciler {
	return &Reconciler{
		Repo:       repo,
		Ref:        ref,
		LibraryDir: filepath.Join(stateDir, "library"),
		SyncDir:    filepath.Join(stateDir, "sync"),
		Ledger:     ledger,
		Agents:     agents,
		Quiet:      quiet,
	}
}

// Run 是对账循环：立即首轮，之后每 TickEvery 一轮，直到 ctx 取消。panic 的
// recover 由注入方（watcher）统一包，与 ShareLoop 同一纪律。
func Run(ctx context.Context, r *Reconciler) {
	ticker := time.NewTicker(TickEvery)
	defer ticker.Stop()
	r.Reconcile(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.Reconcile(ctx)
		}
	}
}

// Reconcile 跑一轮：pull（失败整轮跳过，绝不推进）→ ScanRepo → 逐条目 diff
// （新增/变更经 S3 引擎落地，同内容 no-op，消失的本地卸载）→ 结果落盘。
// 冲突即停按条目：某条目失败保留旧版，其余继续。返回的 error 只在整轮没跑
// 起来时非 nil（Skipped 里同时有人话原因）。
func (r *Reconciler) Reconcile(ctx context.Context) (Result, error) {
	res := Result{}
	switch {
	case r.Repo == "":
		res.Skipped = "未配置团队仓库（lumen sync <仓库地址> 开启）"
		r.saveResult(res)
		return res, nil
	case r.Ledger == nil:
		res.Skipped = "安装记账不可用"
		r.saveResult(res)
		return res, nil
	}
	slug := RepoSlug(r.Repo)
	if slug == "" {
		res.Skipped = "仓库地址无法归一化：" + r.Repo
		r.saveResult(res)
		return res, nil
	}
	ref := r.Ref
	if ref == "" {
		ref = "main"
	}
	// 1) 拉取：无检出则浅克隆，有则 ff-only 快进。失败=整轮跳过、下轮重试。
	checkout := filepath.Join(r.SyncDir, "checkout")
	if err := r.ensureCheckout(ctx, checkout); err != nil {
		res.Skipped = "git 拉取失败，整轮跳过（已装内容保持不动）：" + clipErr(err)
		r.saveResult(res)
		return res, err
	}
	// 拉完取 HEAD（闲置判定用）。失败不跳轮：按完整路径走，只是这轮不进闲置
	// 快路径，也不会更新 lastHead（下轮继续全量对账）。
	head := ""
	if out, err := r.gitOut(ctx, "-C", checkout, "rev-parse", "HEAD"); err == nil {
		head = strings.TrimSpace(out)
	} else {
		r.errorf("rev-parse HEAD 失败（本轮按完整路径对账）：%v", err)
	}
	// 2) 解析仓库树为期望状态。
	skills, mcps, ignored, err := ScanRepo(checkout)
	if err != nil {
		res.Skipped = "解析仓库树失败：" + clipErr(err)
		r.saveResult(res)
		return res, err
	}
	for _, note := range ignored {
		r.infof("仓库条目未消费：%s", note)
	}
	recs, err := r.Ledger.List()
	if err != nil {
		res.Skipped = "读安装账本失败：" + clipErr(err)
		r.saveResult(res)
		return res, err
	}
	byID := make(map[string]library.InstallRecord, len(recs))
	for i := range recs {
		byID[recs[i].ShareID] = recs[i]
	}
	// 闲置快路径（自愈语义不放松，见下）：仓库与分支都没换、HEAD 与上一轮
	// 完整跑完的轮次一致——同一提交的树就不可能变，逐条目打包必然全是 no-op。
	// 前提是仓库里**每一个** skill 条目都有一条完好的记账（ok 且实体/链接都在）：
	// 按期望集逐个核对，而不是只看账本里已有的记录——某个技能的记账没了（被
	// 卸载、账本行丢失）时，完整路径下一轮就会按期望状态把它装回来，闲置轮却会
	// 一直跳过到上游有新提交为止。任何一条缺记录 / 被删 / 损坏 / 状态不是 ok
	// （partial 下轮还要补齐）→ 不闲置，走既有完整路径；上游有新提交 → HEAD
	// 变 → 同样走完整路径。
	// MCP 的核对便宜且承担 needs_secret 重试与配置自愈，每一轮照跑不跳过。
	idle := head != "" && r.lastRepo == r.Repo && r.lastRef == ref && r.lastHead == head
	if idle {
		for _, entry := range skills {
			rec, ok := byID[ShareID(slug, entry.Name)]
			if !ok || rec.State != "ok" || !skillIntact(&rec, r.LibraryDir) {
				idle = false
				break
			}
		}
	}
	if idle {
		// 被阻断的 skill 保留旧版、闲置轮不再重新打包，但告警得一直在：沿用上
		// 一轮完整对账得出的名单（原先每一轮都会重新算出同一份，界面上一直看得见）。
		res.Blocked = append(res.Blocked, r.lastSkillBlocked...)
	}
	// 落地走既有 S3 引擎：同一套冲突检查 / junction / 配置写入 / 记账。
	syncer := library.New(library.Config{
		Agents: r.Agents, LibraryDir: r.LibraryDir, Ledger: r.Ledger, Quiet: true,
	})
	// 期望集：扫描出的每个条目都在（Blocked 的也还在树里，不能按消失卸载，
	// 它保留的是旧版本）。
	desired := make(map[string]bool, len(skills)+len(mcps))
	for _, entry := range skills {
		id := ShareID(slug, entry.Name)
		desired[id] = true
		if idle {
			continue // 闲置轮：完好性上面已逐一查过，跳过打包
		}
		old, hasOld := byID[id]
		r.reconcileSkill(syncer, old, hasOld, id, entry, &res)
	}
	skillBlocked := len(res.Blocked) // 到这里为止的阻断都来自 skill；之后是 MCP 的
	for _, entry := range mcps {
		id := ShareID(slug, entry.Name)
		desired[id] = true
		old, hasOld := byID[id]
		r.reconcileMCP(syncer, old, hasOld, id, entry, &res)
	}
	// 3) 消失即卸：git/ 命名空间里不在期望集的——本仓库树没有的，以及换过
	// 仓库后前一个 slug 留下的（不再受管理，卸载防僵尸）。
	uninstaller := library.NewLocalUninstaller(library.Config{
		Agents: r.Agents, LibraryDir: r.LibraryDir, Ledger: r.Ledger,
	})
	for i := range recs {
		rec := recs[i]
		if !strings.HasPrefix(rec.ShareID, gitIDPrefix) || desired[rec.ShareID] {
			continue
		}
		detail, err := uninstaller.UninstallLocal(rec)
		if err != nil {
			res.Failed = append(res.Failed, rec.Name)
			r.errorf("卸载 %s 失败（保留记账，下轮重试）：%v", rec.ShareID, err)
			continue
		}
		res.Removed = append(res.Removed, rec.Name)
		r.infof("已卸载 %s：%s", rec.ShareID, detail)
	}
	// 完整干净的一轮才记 HEAD：有 Failed/Partial 的轮次（环境失败、部分装上、
	// 仓库里有坏定义）下一轮必须原样重试，不能进闲置快路径。Blocked 是「保留
	// 旧版」的终态：记下这轮的 skill 阻断名单，闲置轮沿用它，告警不会因为跳过
	// 打包而从界面（last-result.json）上消失。
	if head != "" && len(res.Failed) == 0 && len(res.Partial) == 0 {
		r.lastRepo, r.lastRef, r.lastHead = r.Repo, ref, head
		r.lastSkillBlocked = append(r.lastSkillBlocked[:0], res.Blocked[:skillBlocked]...)
	}
	res.At = time.Now().UnixMilli()
	r.saveResult(res)
	return res, nil
}

// reconcileSkill 对账一个 skill 条目：打包（redact 闸门）→ 与账本比对 →
// 新增/变更落地，同内容 no-op，同内容但实体/链接被破坏的按同版本重装自愈。
func (r *Reconciler) reconcileSkill(syncer *library.Syncer, old library.InstallRecord, hasOld bool, id string, entry SkillEntry, res *Result) {
	oldVer := 0
	if hasOld {
		oldVer = old.Version
	}
	ver, archive, err := packageSkill(entry, oldVer)
	if err != nil {
		var blocked *BlockedError
		if errors.As(err, &blocked) {
			res.Blocked = append(res.Blocked, entry.Name)
			r.errorf("skill %s 被阻断（命中敏感内容：%s），保留旧版", entry.Name, blocked.Detail)
		} else {
			res.Failed = append(res.Failed, entry.Name)
			r.errorf("skill %s 打包失败（保留旧版）：%v", entry.Name, err)
		}
		return
	}
	if hasOld && old.ContentSHA == ver.ContentSHA {
		// 同内容：完好 → no-op（不动版本号）；实体或链接被删（用户清理、
		// 同步盘搞坏）→ 同版本重装自愈。完好判定比 library 的幂等检查宽：
		// 链接被用户换指向不算坏，对账不抢用户改过的东西（卸载语义同样保留）。
		if old.State == "ok" && skillIntact(&old, r.LibraryDir) {
			return
		}
		ver.Version = old.Version
	}
	status, detail, err := syncer.InstallFromContent(id, &ver, archive)
	if err != nil {
		res.Failed = append(res.Failed, entry.Name)
		r.errorf("skill %s 安装失败（保留旧版，下轮重试）：%v", entry.Name, err)
		return
	}
	if status != "ok" && status != "partial" {
		bucketAttemptFailure(res, entry.Name, status)
		r.errorf("skill %s 未安装（%s%s），保留旧版", entry.Name, status, detailSuffix(detail))
		return
	}
	if status == "partial" {
		res.Partial = append(res.Partial, entry.Name)
		r.errorf("skill %s 部分安装%s", entry.Name, detailSuffix(detail))
	}
	if hasOld {
		res.Updated = append(res.Updated, entry.Name)
		r.infof("skill %s 更新到 v%d", entry.Name, ver.Version)
	} else {
		res.Installed = append(res.Installed, entry.Name)
		r.infof("skill %s 已安装 v%d", entry.Name, ver.Version)
	}
}

// reconcileMCP 对账一个 MCP 条目：坏定义 / 明文密钥先拦（保留现状），否则与
// 账本比对 → 新增/变更（或 needs_secret 补齐后）经 MCP 写入链落地。
func (r *Reconciler) reconcileMCP(syncer *library.Syncer, old library.InstallRecord, hasOld bool, id string, entry MCPEntry, res *Result) {
	if entry.Problem != "" {
		res.Failed = append(res.Failed, entry.Name)
		r.errorf("mcp %s 定义不合规（%s），保留现状", entry.Name, entry.Problem)
		return
	}
	if entry.Blocked {
		res.Blocked = append(res.Blocked, entry.Name)
		r.errorf("mcp %s 被阻断（yaml 有明文密钥：%s），拒装%s", entry.Name, entry.BlockedDetail, keepNote(hasOld))
		return
	}
	defJSON, err := json.Marshal(entry.Spec)
	if err != nil {
		res.Failed = append(res.Failed, entry.Name)
		r.errorf("mcp %s 定义序列化失败：%v", entry.Name, err)
		return
	}
	verNo := 1
	if hasOld {
		verNo = old.Version + 1
	}
	ver := share.ShareVersion{
		Kind:       share.KindMCP,
		Name:       entry.Name,
		Version:    verNo,
		ContentSHA: entry.Spec.ContentSHA(), // 槽引用版定义的指纹（设计 §4 记账基准）
		Definition: string(defJSON),
		Secrets:    entry.Secrets,
	}
	if hasOld && old.ContentSHA == ver.ContentSHA {
		// 同内容：配置条目完好 → no-op；needs_secret → 同版本重试（槽录齐即装，
		// 版本不涨——内容没变）；条目被删/改 → 同版本重装。
		if old.State == "ok" && mcpIntact(r.Agents, &old) {
			return
		}
		ver.Version = old.Version
	}
	status, detail, err := syncer.InstallMCPFromContent(id, &ver)
	if err != nil {
		res.Failed = append(res.Failed, entry.Name)
		r.errorf("mcp %s 安装失败（保留旧版，下轮重试）：%v", entry.Name, err)
		return
	}
	if status != "ok" && status != "partial" {
		bucketAttemptFailure(res, entry.Name, status)
		if status == "needs_secret" {
			r.errorf("mcp %s 缺密钥槽（%s），已记账、不写配置；本机录入后下轮自动重试"+
				"（git 来源用环境变量 LUMEN_SECRET_<槽名>，随 watcher 进程生效）", entry.Name, detail)
		} else {
			r.errorf("mcp %s 未安装（%s%s），保留旧版", entry.Name, status, detailSuffix(detail))
		}
		return
	}
	if status == "partial" {
		res.Partial = append(res.Partial, entry.Name)
		r.errorf("mcp %s 部分安装%s", entry.Name, detailSuffix(detail))
	}
	if hasOld {
		res.Updated = append(res.Updated, entry.Name)
		r.infof("mcp %s 更新到 v%d", entry.Name, ver.Version)
	} else {
		res.Installed = append(res.Installed, entry.Name)
		r.infof("mcp %s 已安装 v%d", entry.Name, ver.Version)
	}
}

// bucketAttemptFailure 把安装引擎的非 ok 状态分桶：needs_secret 是用户可修的
// 阻断（Blocked），其余（conflict/unsupported/failed）算 Failed。两者都保留旧版。
func bucketAttemptFailure(res *Result, name, status string) {
	if status == "needs_secret" {
		res.Blocked = append(res.Blocked, name)
		return
	}
	res.Failed = append(res.Failed, name)
}

// skillIntact 检查账本记录指向的实体与链接都还在。比 library 的幂等判定宽：
// 链接被用户换指向不算坏，对账不覆盖用户改过的链接。但链接被 library 里的
// 另一个分享占了不算完好——这条安装实际没生效，要让对账走完整路径、按冲突
// 报出来，不能因为路径上还有个链接就当成没事。
func skillIntact(rec *library.InstallRecord, libraryDir string) bool {
	if rec.EntityDir == "" {
		return false
	}
	if fi, err := os.Stat(rec.EntityDir); err != nil || !fi.IsDir() {
		return false
	}
	shareRoot := filepath.Join(libraryDir, "skills", rec.ShareID)
	for _, p := range rec.LinkPaths {
		if _, err := os.Lstat(p); err != nil {
			return false
		}
		if agentcfg.IsOurSkillLink(p, libraryDir) && !agentcfg.SkillLinkPointsInto(p, shareRoot) {
			return false
		}
	}
	return true
}

// mcpIntact 检查记账里各 agent 的配置条目还在且仍是 lumen 写的那份
// （EntrySHA 是写入条目的 canonical sha，share.MCPSpec.ContentSHA 与其同源）。
func mcpIntact(agents agentcfg.Config, rec *library.InstallRecord) bool {
	if rec.EntrySHA == "" || len(rec.Agents) == 0 {
		return false
	}
	for _, a := range rec.Agents {
		current, err := agents.ReadMCP(a)
		if err != nil {
			return false
		}
		want := ""
		if rec.AgentEntries != nil {
			want = rec.AgentEntries[a]
		}
		if want == "" {
			want = rec.EntrySHA
		}
		found := false
		for _, e := range current {
			if e.Name == rec.Name && e.ContentSHA() == want {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func keepNote(hasOld bool) string {
	if hasOld {
		return "，保留旧版"
	}
	return "，不安装"
}

func detailSuffix(detail string) string {
	if detail == "" {
		return ""
	}
	return "：" + detail
}

func clipErr(err error) string {
	s := err.Error()
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

// ensureCheckout 保证 checkout 目录是「这个仓库、这个分支」的最新检出：无则
// 浅克隆，有则 ff-only 快进（设计 §4：失败返回 err，整轮跳过，绝不推进）。
// 检出损坏（.git 不在）、分支不符（用户改了 --ref）或仓库换了（改了 sync 的
// 地址——检出里的 origin 还指着旧仓库，pull 永远拉旧的）时清掉重新克隆。
//
// 本进程已验证过「这份检出属于同一仓库同一分支」时（verifiedRepo/verifiedRef），
// 省掉 rev-parse/remote 两个探测进程：pull 永远不会改分支与 origin，检出又是
// lumen 的私有状态目录，这中间只有 pull 自己在动它。配置换了仓库或分支后
// verified* 不再匹配，探测照跑（origin 还指着旧仓库的坑由此拦住）；.git 整个
// 没了也照旧重克隆。每次 git 进程几十毫秒，60 秒一轮的闲置对账里是纯开销。
func (r *Reconciler) ensureCheckout(ctx context.Context, dir string) error {
	ref := r.Ref
	if ref == "" {
		ref = "main"
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil &&
		r.verifiedRepo == r.Repo && r.verifiedRef == ref {
		return r.git(ctx, "-C", dir, "pull", "--ff-only")
	}
	fresh := false
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		fresh = true
		if cur, err := r.gitOut(ctx, "-C", dir, "rev-parse", "--abbrev-ref", "HEAD"); err != nil ||
			strings.TrimSpace(cur) != ref {
			fresh = false // 分支不符
		}
		if fresh {
			if url, err := r.gitOut(ctx, "-C", dir, "remote", "get-url", "origin"); err != nil ||
				strings.TrimSpace(url) != r.Repo {
				fresh = false // 仓库换了（origin 还指着旧地址）
			}
		}
	}
	if fresh {
		if err := r.git(ctx, "-C", dir, "pull", "--ff-only"); err != nil {
			return err
		}
		r.verifiedRepo, r.verifiedRef = r.Repo, ref
		return nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	if err := r.git(ctx, "clone", "--depth", "1", "--branch", ref, r.Repo, dir); err != nil {
		return err
	}
	r.verifiedRepo, r.verifiedRef = r.Repo, ref
	return nil
}

// git 跑一个 git 命令（系统 git；对账不碰认证，凭据由 git 自己管，O3）。
func (r *Reconciler) git(ctx context.Context, args ...string) error {
	_, err := r.gitOut(ctx, args...)
	return err
}

func (r *Reconciler) gitOut(ctx context.Context, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		// 输出截断：够定位即可，也避免把带凭据的 URL 长篇刷进日志。
		if len(out) > 400 {
			out = out[:400]
		}
		return "", fmt.Errorf("git %s：%v：%s", args[0], err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// RepoSlug 把仓库地址归一化为账本命名空间的一段（设计 §1）：SSH / HTTPS remote
// 走 transcript.ParseRemoteURL（host/owner/repo），同一仓库的 .git 后缀与大小写
// 差异不裂账本；本地路径等其他写法 kebab 化（对账只在单机上消费，稳定即可）。
func RepoSlug(repo string) string {
	if s := transcript.ParseRemoteURL(repo); s != "" {
		return s
	}
	return kebab(repo)
}

func kebab(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimSuffix(s, ".git")
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isAlnum {
			b.WriteRune(r)
			prevDash = false
		} else if b.Len() > 0 && !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// saveResult 把最近一轮结果落盘（lumen sync status 消费）；失败只写日志。
func (r *Reconciler) saveResult(res Result) {
	if r.SyncDir == "" {
		return
	}
	if err := os.MkdirAll(r.SyncDir, 0o755); err != nil {
		r.errorf("建 sync 目录失败：%v", err)
		return
	}
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return
	}
	if err := os.WriteFile(filepath.Join(r.SyncDir, "last-result.json"), b, 0o644); err != nil {
		r.errorf("写 last-result.json 失败：%v", err)
	}
}

// LoadLastResult 读最近一轮对账结果；没有返回 (nil, nil)。
func LoadLastResult(syncDir string) (*Result, error) {
	b, err := os.ReadFile(filepath.Join(syncDir, "last-result.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var res Result
	if err := json.Unmarshal(b, &res); err != nil {
		return nil, fmt.Errorf("解析 last-result.json: %w", err)
	}
	return &res, nil
}

func (r *Reconciler) infof(format string, args ...any) {
	if r.Quiet {
		return
	}
	log.Printf("[sync] "+format, args...)
}

func (r *Reconciler) errorf(format string, args ...any) {
	log.Printf("[sync] "+format, args...)
}
