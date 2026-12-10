// Package pull 把平台上的会话同步到本机的 agent（设计
// docs/superpowers/specs/2026-12-10-session-pull-design.md）。v1 只做 Codex → Codex：
// 用登录态取回归一化会话 → 逆转换成 rollout → 写进 Codex home 的 sessions/。
// 桌面壳的本机端点与 `lumen pull` 共用这一条实现链；全部外部依赖经 Deps 注入，
// 测试不碰真实环境。
package pull

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/transcript"
	"lumen/internal/transcript/codex"
	"lumen/internal/watcher"
)

// Deps 是同步用到的全部外部依赖。生产值见 DefaultDeps；测试逐项替换。
type Deps struct {
	// Fetch 用登录态取会话详情（生产 = client.FetchTranscript）。
	Fetch func(ctx context.Context, host, token, transcriptID string) (*client.TranscriptDetail, error)
	// CodexHome 返回 Codex home（$CODEX_HOME，否则 ~/.codex）。
	CodexHome func() (string, error)
	// ModelProvider 读 Codex home 里 config.toml 的 model_provider。
	ModelProvider func(codexHome string) string
	// LocalDirs 返回本机 agent 会话用过的工作目录（最近使用在前），用于目录建议。
	LocalDirs func() []string
	// ResolveRepo 从目录读 git origin，返回归一化的 host/owner/repo；没有返回 ""。
	ResolveRepo func(cwd string) string
	// StateDir 是 lumen 状态目录（放同步账本）。
	StateDir string
	// UserHome 是当前用户家目录（展开 ~）。
	UserHome string
	// Now / NewThreadID 供测试注入；nil 用真实实现。
	Now         func() time.Time
	NewThreadID func() string
}

// Preview 是「同步前先看看」的结果：这条会话能不能同步、建议写到哪个目录、
// 以前同步过没有。
type Preview struct {
	Supported   bool         `json:"supported"`
	Source      string       `json:"source"`
	Reason      string       `json:"reason,omitempty"` // supported=false 的原因
	Suggestions []Suggestion `json:"suggestions"`
	Synced      *SyncedInfo  `json:"synced"`
	Images      int          `json:"images"` // 会话里的图片总数（图片不同步）
}

// Suggestion 是一个建议的工作目录。
type Suggestion struct {
	Cwd    string `json:"cwd"`
	Reason string `json:"reason"` // own-path：会话原目录；same-repo：本机用过的同仓库目录
}

// SyncedInfo 是账本里这条会话的同步记录。
type SyncedInfo struct {
	ThreadID string `json:"threadId"`
	Path     string `json:"path"`
	Cwd      string `json:"cwd"`
	SyncedAt string `json:"syncedAt"`
	Current  bool   `json:"current"` // 账本里的 sha256 仍是平台上的当前值
}

// Result 是一次同步的结果。transcriptID 在各处都指**会话行 id**（TranscriptRow.ID，
// 即详情页地址 /t/<id> 里那一个），不是原始会话的 transcriptId。
type Result struct {
	ThreadID      string   `json:"threadId"`
	Path          string   `json:"path"`
	Cwd           string   `json:"cwd"`
	ResumeCommand string   `json:"resumeCommand"`
	AlreadySynced bool     `json:"alreadySynced"` // 同版本已同步过，这次没有写文件
	Turns         int      `json:"turns"`
	Messages      int      `json:"messages"`
	ImagesSkipped int      `json:"imagesSkipped"`
	Notes         []string `json:"notes"`
	SyncedAt      string   `json:"syncedAt"`
}

// Preview 取会话详情并算出目录建议与同步状态。来源不支持时不是错误：
// Supported=false、Reason=source_unsupported。
func (d Deps) Preview(ctx context.Context, host, token, transcriptID string) (*Preview, error) {
	id := strings.TrimSpace(transcriptID)
	if id == "" {
		return nil, fail(http.StatusBadRequest, CodeBadRequest, "缺少会话 id")
	}
	det, err := d.Fetch(ctx, host, token, id)
	if err != nil {
		return nil, fetchError(err)
	}
	pv := &Preview{Source: det.Source, Suggestions: []Suggestion{}, Images: countImages(&det.Transcript)}
	if det.Source != string(transcript.SourceCodex) {
		pv.Reason = CodeSourceUnsupported
		return pv, nil
	}
	pv.Supported = true
	pv.Suggestions = d.suggestions(det)
	if e := findLedger(loadLedger(d.StateDir), host, id); e != nil {
		pv.Synced = &SyncedInfo{
			ThreadID: e.ThreadID, Path: e.Path, Cwd: e.Cwd, SyncedAt: e.SyncedAt,
			Current: e.Sha256 == det.Sha256,
		}
	}
	return pv, nil
}

// Codex 把一条 Codex 会话同步到本机 Codex：取数 → 幂等检查 → 重建 → 落盘 → 记账。
// 同版本已同步过（且文件还在）时直接返回原结果，不写文件。
func (d Deps) Codex(ctx context.Context, host, token, transcriptID, cwd string) (*Result, error) {
	id := strings.TrimSpace(transcriptID)
	if id == "" || strings.TrimSpace(cwd) == "" {
		return nil, fail(http.StatusBadRequest, CodeBadRequest, "缺少会话 id 或目录")
	}
	// 便宜的检查放在取数之前：目录不对、本机没有 Codex 时不用白等一次下载。
	dir, err := validateDir(cwd, d.UserHome)
	if err != nil {
		return nil, err
	}
	codexHome, err := d.CodexHome()
	if err != nil {
		return nil, internalErr("定位 Codex home 失败", err)
	}
	if st, err := os.Stat(codexHome); err != nil || !st.IsDir() {
		return nil, fail(http.StatusPreconditionFailed, CodeNoCodexHome,
			"本机没有检测到 Codex（"+codexHome+" 不存在）：先打开一次 Codex 再同步")
	}
	det, err := d.Fetch(ctx, host, token, id)
	if err != nil {
		return nil, fetchError(err)
	}
	if det.Source != string(transcript.SourceCodex) {
		return nil, fail(http.StatusBadRequest, CodeSourceUnsupported, "只支持 Codex 会话，这条会话来自 "+det.Source)
	}
	now := d.now()
	ledger := loadLedger(d.StateDir)
	if e := findLedger(ledger, host, id); e != nil && e.Sha256 == det.Sha256 {
		if _, err := os.Stat(e.Path); err == nil {
			return resultFrom(e, true), nil
		}
	}

	threadID := d.newThreadID()
	built, err := codex.BuildRollout(&det.Transcript, codex.BuildOptions{
		ThreadID: threadID, Cwd: dir, ModelProvider: d.provider(codexHome),
		Author: det.Username, SyncedAt: now,
	})
	if errors.Is(err, codex.ErrEmpty) {
		return nil, fail(http.StatusUnprocessableEntity, CodeEmpty, "这条会话里没有可同步的消息")
	}
	if err != nil {
		return nil, internalErr("重建会话失败", err)
	}
	if len(built.Data) > MaxRolloutBytes {
		return nil, fail(http.StatusRequestEntityTooLarge, CodeTooLarge, fmt.Sprintf(
			"会话太大（%d MB），超过上限 %d MB", len(built.Data)>>20, MaxRolloutBytes>>20))
	}
	start, _ := det.Transcript.SessionTimes()
	if start.IsZero() {
		start = now
	}
	path := rolloutPath(codexHome, threadID, start, time.Local)
	// 永远新建：线程 id 是随机的，撞车实际不会发生；真撞上也不覆盖。
	if _, err := os.Lstat(path); err == nil {
		return nil, fail(http.StatusConflict, CodeAlreadyExists, "目标文件已存在，没有覆盖："+path)
	}
	if err := writeAtomic(path, built.Data); err != nil {
		return nil, internalErr("写入会话文件失败", err)
	}

	e := ledgerEntry{
		Host: host, TranscriptID: id, Sha256: det.Sha256, ThreadID: threadID,
		Path: path, Cwd: dir, SyncedAt: now.Format(time.RFC3339),
	}
	res := resultFrom(&e, false)
	res.Turns, res.Messages, res.ImagesSkipped = built.Turns, built.Messages, built.Images
	res.Notes = append([]string{}, built.Notes...)
	// 账本写失败不算同步失败：文件已经到位了。
	if err := saveLedger(d.StateDir, upsertLedger(ledger, e)); err != nil {
		res.Notes = append(res.Notes, "同步账本写入失败（不影响本次同步）："+err.Error())
	}
	return res, nil
}

// DefaultDeps 组装生产依赖。agents 须已 Fill（Claude / ZCode 的目录与 Codex 的缺省
// 目录都在里面）；stateDir 是 watcher.StateDir()，userHome 是家目录，lookupEnv 读
// 环境变量（生产 os.Getenv）。
//
// Codex home 认 $CODEX_HOME——这是 Codex 自己的规则，同步出来的会话得写在 Codex 会
// 去读的地方。agentcfg 的目录表有意不读它（采集范围保持现状），所以这里单独判。
func DefaultDeps(agents agentcfg.Config, stateDir, userHome string, lookupEnv func(string) string) Deps {
	codexHome := ""
	if lookupEnv != nil {
		codexHome = strings.TrimSpace(lookupEnv("CODEX_HOME"))
	}
	if codexHome == "" {
		codexHome = agents.CodexDir
	}
	if codexHome == "" {
		codexHome = filepath.Join(userHome, ".codex")
	}
	return Deps{
		Fetch:         client.FetchTranscript,
		CodexHome:     func() (string, error) { return codexHome, nil },
		ModelProvider: ReadModelProvider,
		LocalDirs:     func() []string { return localSessionDirs(agents) },
		ResolveRepo:   resolveRepo,
		StateDir:      stateDir,
		UserHome:      userHome,
		Now:           time.Now,
		NewThreadID:   NewThreadID,
	}
}

// suggestions 算目录建议：① 会话原目录在本机存在；② 本机 agent 会话用过、且 git
// origin 与会话所属仓库相同的目录。两类命中同一目录时只留前者。
func (d Deps) suggestions(det *client.TranscriptDetail) []Suggestion {
	var out []Suggestion
	seen := make(map[string]bool)
	add := func(dir, reason string) {
		dir = filepath.Clean(dir)
		key := dir
		if runtime.GOOS == "windows" {
			key = strings.ToLower(dir)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, Suggestion{Cwd: dir, Reason: reason})
	}
	// 详情里的 cwd 在上传者家目录下时是 ~ 折叠的展示格式，否则就是绝对路径：两种都
	// 要认，在本机存在才给出。
	if det.Cwd != nil {
		cwd := strings.TrimSpace(*det.Cwd)
		if expanded, ok := expandHome(cwd, d.UserHome); ok {
			cwd = expanded
		}
		if filepath.IsAbs(cwd) {
			if st, err := os.Stat(cwd); err == nil && st.IsDir() {
				add(cwd, reasonOwnPath)
			}
		}
	}
	var repo string
	if det.Transcript.Git != nil && det.Transcript.Git.Repo != nil {
		repo = *det.Transcript.Git.Repo
	}
	if repo != "" && d.LocalDirs != nil && d.ResolveRepo != nil {
		for i, dir := range d.LocalDirs() {
			if i >= suggestionScanLimit {
				break
			}
			if strings.TrimSpace(dir) == "" {
				continue
			}
			if d.ResolveRepo(dir) == repo {
				add(dir, reasonSameRepo)
			}
		}
	}
	return out
}

// 目录建议的原因。
const (
	reasonOwnPath  = "own-path"  // 会话原目录在本机存在
	reasonSameRepo = "same-repo" // 本机 agent 会话用过、且与会话同仓库的目录
)

// suggestionScanLimit 是算同仓库目录时最多看多少个本机目录（每个都要读一次 .git/config）。
const suggestionScanLimit = 40

// localSessionDirs 取本机 agent 会话用过的工作目录，最近使用在前、去重。
func localSessionDirs(agents agentcfg.Config) []string {
	files, _ := watcher.Discover(watcher.DiscoverConfig{
		CodexDir:  agents.CodexDir,
		ClaudeDir: agents.ClaudeDir,
		ZcodeDir:  agents.Homes["zcode"],
		Limit:     100,
	})
	seen := make(map[string]bool)
	out := []string{}
	for _, f := range files {
		dir := strings.TrimSpace(f.Cwd)
		if dir == "" {
			continue
		}
		dir = filepath.Clean(dir)
		key := dir
		if runtime.GOOS == "windows" {
			key = strings.ToLower(dir)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, dir)
	}
	return out
}

// resolveRepo 复用采集上传时的仓库识别（watcher.ResolveRepoID：读 .git/config 的 origin，
// 归一成小写 host/owner/repo），保证与会话的 Git.Repo 是同一口径。
func resolveRepo(cwd string) string {
	if r := watcher.ResolveRepoID(cwd); r != nil {
		return *r
	}
	return ""
}

func countImages(tr *transcript.UnifiedTranscript) int {
	n := 0
	for i := range tr.Messages {
		n += len(tr.Messages[i].Images)
	}
	return n
}

func resultFrom(e *ledgerEntry, already bool) *Result {
	return &Result{
		ThreadID: e.ThreadID, Path: e.Path, Cwd: e.Cwd,
		ResumeCommand: "codex resume " + e.ThreadID, AlreadySynced: already,
		Notes: []string{}, SyncedAt: e.SyncedAt,
	}
}

func (d Deps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d Deps) newThreadID() string {
	if d.NewThreadID != nil {
		return d.NewThreadID()
	}
	return NewThreadID()
}

func (d Deps) provider(codexHome string) string {
	if d.ModelProvider != nil {
		return d.ModelProvider(codexHome)
	}
	return "openai"
}
