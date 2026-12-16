package watcher

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"lumen/internal/transcript"
	"lumen/internal/transcript/antigravity"
	"lumen/internal/transcript/zcode"
)

const defaultDiscoverLimit = 100

// cwdHeadScanBytes 是提取 cwd 时查看文件头部的上限：session_meta / cwd 字段
// 总在文件前部，超过它的行不再看，避免为大文件付全量 I/O。
const cwdHeadScanBytes = 512 << 10

// headReadBuf 是读文件头的块大小：绝大多数文件第一行就有 cwd，一次读够。
const headReadBuf = 16 << 10

// DiscoveredFile 是发现到的一个会话文件，或一个 zcode 会话，
// 或一个由多个 rollout 段组成的 Codex 线程。
type DiscoveredFile struct {
	Path      string
	Source    transcript.Source
	SessionID string
	Cwd       string
	// Segments 是 Codex 线程的全部 rollout 段路径（时间顺序，Segments[0] == Path）。
	// 只有会话分散在多段时非空；其余情况会话就在 Path 这一个文件里。
	Segments []string
	// State 是自带指纹状态的来源（zcode 用会话的更新时间与消息数；Codex 线程用
	// 各段 mtime 的最大值与体积之和）；nil 表示来源是单文件，按 Path os.Stat。
	State *FileState
}

// Paths 返回该条目要读取的全部文件：Codex 多段线程是全部 rollout 段，其余即 Path。
func (f DiscoveredFile) Paths() []string {
	if len(f.Segments) > 0 {
		return f.Segments
	}
	return []string{f.Path}
}

// Key 是去抖状态与指纹持久化的键。文件来源用路径（已有指纹的键不能变）；
// zcode 的 Path 是同一个库文件、Codex 线程的会话分散在多个 rollout 段，
// 都必须用会话 id 区分。
func (f DiscoveredFile) Key() string {
	switch {
	case f.Source == transcript.SourceZcode:
		return "zcode:" + f.SessionID
	case f.Source == transcript.SourceCodex && f.SessionID != "":
		return "codex:" + f.SessionID
	}
	return f.Path
}

// Label 是日志里的显示名：文件用文件名，zcode 用会话 id，Codex 多段线程
// 用首段文件名加段数。
func (f DiscoveredFile) Label() string {
	switch {
	case f.Source == transcript.SourceZcode:
		return "zcode:" + f.SessionID
	case f.Source == transcript.SourceAntigravity:
		return "antigravity:" + f.SessionID
	case f.Source == transcript.SourceCodex && len(f.Segments) > 1:
		return fmt.Sprintf("%s (+%d segments)", filepath.Base(f.Path), len(f.Segments)-1)
	}
	return filepath.Base(f.Path)
}

// currentState 取本轮的指纹状态：文件来源 stat，其余用自带的 State。
func (f DiscoveredFile) currentState() (FileState, error) {
	if f.State != nil {
		return *f.State, nil
	}
	info, err := os.Stat(f.Path)
	if err != nil {
		return FileState{}, err
	}
	return FileState{MtimeMs: info.ModTime().UnixMilli(), Size: info.Size()}, nil
}

// DiscoverConfig 用显式目录配置发现（不读环境变量，测试无需覆盖 HOME）。
// CodexDir/ClaudeDir 分别是 ~/.codex / ~/.claude 的根，实际扫描其下
// sessions/ 与 projects/ 子树；ZcodeDir 是 ~/.zcode 的根，读其下的会话库。
type DiscoverConfig struct {
	CodexDir       string
	ClaudeDir      string
	ZcodeDir       string
	AntigravityDir string
	// Limit 是每个来源返回的最大数量（mtime 倒序截断）；<=0 用默认 100。
	Limit int
	// All 为 backfill 模式：忽略 Limit 全量返回。
	All bool
}

// Discover 扫描三家会话来源，按 mtime 倒序返回（新会话优先）。
// Codex 以线程为单位：收集 rollout-*.jsonl 与压缩归档 rollout-*.jsonl.zst，把同一线程
// （session_meta.id 相同）的各段合成一个条目；subagent 线程不算用户会话，跳过
// （组织方式详见 codexmeta.go）。
// Claude 收集 projects 下全部 *.jsonl。目录不存在或不可读返回空结果。
// zcode 来源出错时（库打不开、结构不符），其余来源的结果照常返回，
// 同时把错误带回——由调用方决定如何记录。
func Discover(cfg DiscoverConfig) ([]DiscoveredFile, error) {
	limit := cfg.Limit
	if limit <= 0 && !cfg.All {
		limit = defaultDiscoverLimit
	}

	var found []fileWithMtime
	discoverCodex(cfg.CodexDir, limit, cfg.All, &found)
	discoverClaude(cfg.ClaudeDir, limit, cfg.All, &found)
	discoverAntigravity(cfg.AntigravityDir, limit, cfg.All, &found)
	zcodeErr := discoverZcode(cfg.ZcodeDir, limit, cfg.All, &found)

	sort.SliceStable(found, func(i, j int) bool { return found[i].mtimeMs > found[j].mtimeMs })
	out := make([]DiscoveredFile, len(found))
	for i, f := range found {
		out[i] = f.DiscoveredFile
	}
	return out, zcodeErr
}

// discoverZcode 把 ZCode 会话库里的会话加入 found。指纹状态取会话的
// time_updated（实测零滞后于最后一条内容）与消息数，放进 State；
// 库文件不存在视为该来源为空。
func discoverZcode(zcodeDir string, limit int, all bool, out *[]fileWithMtime) error {
	if zcodeDir == "" {
		return nil
	}
	n := limit
	if all {
		n = 0 // 不限
	}
	dbPath := zcode.DBPath(zcodeDir)
	sessions, err := zcode.Discover(dbPath, n)
	if err != nil {
		return err
	}
	for _, s := range sessions {
		*out = append(*out, fileWithMtime{
			DiscoveredFile: DiscoveredFile{
				Path:      dbPath,
				Source:    transcript.SourceZcode,
				SessionID: s.ID,
				Cwd:       s.Dir,
				State:     &FileState{MtimeMs: s.TimeUpdated, Size: int64(s.MsgCount)},
			},
			mtimeMs: s.TimeUpdated,
		})
	}
	return nil
}

// discoverAntigravity 扫描 ~/.gemini/antigravity/brain/*/.system_generated/logs/transcript.jsonl。
// 优先结合 conversation_summaries.db 过滤子代理并获取工作目录；库不可用时降级凭首行过滤。
func discoverAntigravity(agyDir string, limit int, all bool, out *[]fileWithMtime) int {
	if agyDir == "" {
		return 0
	}
	brainDir := filepath.Join(agyDir, "brain")
	entries, err := os.ReadDir(brainDir)
	if err != nil {
		return 0
	}
	metas := antigravity.LoadSummaryMetas(agyDir)
	type agyCand struct {
		path    string
		convID  string
		cwd     string
		mtimeMs int64
	}
	var cands []agyCand
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		convID := e.Name()
		meta, hasMeta := metas[convID]
		if hasMeta && meta.IsSubagent {
			continue
		}
		p := filepath.Join(brainDir, convID, ".system_generated", "logs", "transcript.jsonl")
		info, err := os.Stat(p)
		if err != nil || info.IsDir() || info.Size() == 0 {
			continue
		}
		if !hasMeta && !agyFileHasUserInput(p) {
			continue
		}
		cands = append(cands, agyCand{
			path:    p,
			convID:  convID,
			cwd:     meta.WorkspacePath,
			mtimeMs: info.ModTime().UnixMilli(),
		})
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].mtimeMs > cands[j].mtimeMs })
	if !all && limit > 0 && len(cands) > limit {
		cands = cands[:limit]
	}
	for _, c := range cands {
		*out = append(*out, fileWithMtime{
			DiscoveredFile: DiscoveredFile{
				Path:      c.path,
				Source:    transcript.SourceAntigravity,
				SessionID: c.convID,
				Cwd:       c.cwd,
			},
			mtimeMs: c.mtimeMs,
		})
	}
	return len(cands)
}

// agyFileHasUserInput 在摘要库缺失时快速检查文件头部是否含用户主动输入（排除纯子代理会话）。
func agyFileHasUserInput(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, headReadBuf)
	n, _ := f.Read(buf)
	return bytes.Contains(buf[:n], []byte(`"USER_EXPLICIT"`))
}

// fileWithMtime 携带 mtime 供跨来源合并排序。
type fileWithMtime struct {
	DiscoveredFile
	mtimeMs int64
}

// candidate 是排序阶段的中间产物：路径 + mtime + 体积。
type candidate struct {
	path    string
	mtimeMs int64
	size    int64
}

// discoverCodex 收集 sessions/ 子树下的 rollout 段，按线程合成条目，mtime 倒序。
// 逐个读文件头 session_meta：subagent 线程跳过；同一线程的各段合成一个条目，
// 指纹状态取各段 mtime 的最大值与体积之和（任何一段变动 / 新增段都会触发重传）。
// limit 按「线程」截断，名额不会被同一会话的多个 rollout 段占满。
func discoverCodex(codexDir string, limit int, all bool, out *[]fileWithMtime) int {
	cands := walkJSONL(filepath.Join(codexDir, "sessions"), isCodexRollout, 0, true)
	pruneCodexMetaCache(cands)

	threads := map[string][]codexSegment{}
	for _, c := range cands {
		meta, ok := cachedCodexMeta(c)
		if !ok || meta.ID == "" || meta.Subagent {
			continue
		}
		threads[meta.ID] = append(threads[meta.ID], codexSegment{c: c, meta: meta})
	}

	picked := make([]fileWithMtime, 0, len(threads))
	for id, segs := range threads {
		sortCodexSegments(segs)
		st := FileState{}
		for _, s := range segs {
			st.Size += s.c.size
			st.MtimeMs = max(st.MtimeMs, s.c.mtimeMs)
		}
		df := DiscoveredFile{
			Path:      segs[0].c.path,
			Source:    transcript.SourceCodex,
			SessionID: id,
			Cwd:       segs[0].meta.Cwd,
			State:     &st,
		}
		if len(segs) > 1 {
			df.Segments = codexThreadPaths(segs)
		}
		picked = append(picked, fileWithMtime{DiscoveredFile: df, mtimeMs: st.MtimeMs})
	}
	// map 遍历无序：按最后活动倒序，并列按线程 id，保证每轮顺序确定。
	sort.Slice(picked, func(i, j int) bool {
		if picked[i].mtimeMs != picked[j].mtimeMs {
			return picked[i].mtimeMs > picked[j].mtimeMs
		}
		return picked[i].SessionID < picked[j].SessionID
	})
	if !all && len(picked) > limit {
		picked = picked[:limit]
	}
	*out = append(*out, picked...)
	return len(picked)
}

// claudeCwdCache 按 (path, mtimeMs, size) 缓存 Claude Code 会话文件的 cwd，
// 避免稳态每 10 秒轮询重复打开、读取、JSON 解析 200 个未变化文件头。
type claudeCwdEntry struct {
	mtimeMs int64
	size    int64
	cwd     string
}

var claudeCwdCache = struct {
	mu      sync.Mutex
	entries map[string]claudeCwdEntry
}{
	entries: make(map[string]claudeCwdEntry),
}

func cachedClaudeCwd(path string, mtimeMs, size int64) string {
	claudeCwdCache.mu.Lock()
	if e, ok := claudeCwdCache.entries[path]; ok && e.mtimeMs == mtimeMs && e.size == size {
		claudeCwdCache.mu.Unlock()
		return e.cwd
	}
	claudeCwdCache.mu.Unlock()

	cwd := scanClaudeCwd(path)

	claudeCwdCache.mu.Lock()
	claudeCwdCache.entries[path] = claudeCwdEntry{mtimeMs: mtimeMs, size: size, cwd: cwd}
	claudeCwdCache.mu.Unlock()
	return cwd
}

func pruneClaudeCwdCache(cands []candidate) {
	live := make(map[string]struct{}, len(cands))
	for _, c := range cands {
		live[c.path] = struct{}{}
	}
	claudeCwdCache.mu.Lock()
	if len(claudeCwdCache.entries) > len(live)*2+64 {
		for k := range claudeCwdCache.entries {
			if _, ok := live[k]; !ok {
				delete(claudeCwdCache.entries, k)
			}
		}
	}
	claudeCwdCache.mu.Unlock()
}

// discoverClaude 收集 projects/ 子树下的 *.jsonl，mtime 倒序截断后逐个提取
// SessionID（文件名去扩展名）与 cwd（首个含 cwd 字段的记录），并复用 walkJSONL
// 已拿到的 mtime/size 填充 State，避免下游 currentState 再次全量 os.Stat。
func discoverClaude(claudeDir string, limit int, all bool, out *[]fileWithMtime) int {
	projects := filepath.Join(claudeDir, "projects")
	cands := walkJSONL(projects, func(name string) bool {
		return strings.HasSuffix(name, ".jsonl")
	}, limit, all)
	pruneClaudeCwdCache(cands)

	for _, c := range cands {
		*out = append(*out, fileWithMtime{
			DiscoveredFile: DiscoveredFile{
				Path:      c.path,
				Source:    transcript.SourceClaudeCode,
				SessionID: strings.TrimSuffix(filepath.Base(c.path), ".jsonl"),
				Cwd:       cachedClaudeCwd(c.path, c.mtimeMs, c.size),
			},
			mtimeMs: c.mtimeMs,
		})
	}
	return len(cands)
}

// walkJSONL 递归收集匹配规则的 JSONL 文件，按 mtime 倒序（并列按路径升序
// 保证确定性），除非 all=true 否则截断到 limit。
func walkJSONL(root string, match func(name string) bool, limit int, all bool) []candidate {
	var cands []candidate
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // 不可读的子树静默跳过
		}
		if d.IsDir() || !match(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		cands = append(cands, candidate{path: path, mtimeMs: info.ModTime().UnixMilli(), size: info.Size()})
		return nil
	})

	sort.Slice(cands, func(i, j int) bool {
		if cands[i].mtimeMs != cands[j].mtimeMs {
			return cands[i].mtimeMs > cands[j].mtimeMs
		}
		return cands[i].path < cands[j].path
	})
	if !all && len(cands) > limit {
		cands = cands[:limit]
	}
	return cands
}

// scanClaudeCwd 读文件头，取首个含字符串 cwd 字段的记录；找不到为空。
// 按原始键解码（不用结构体：encoding/json 的结构体解码对键名大小写不敏感）。
// 仅在行包含 `"cwd"` 或 `\u` 转义时才进入 JSON 解析，跳过几十 KB 的快照/摘要头。
func scanClaudeCwd(path string) string {
	cwd := ""
	cwdKey := []byte(`"cwd"`)
	escKey := []byte(`\u`)
	scanHeadLines(path, func(line []byte) bool {
		if !bytes.Contains(line, cwdKey) && !bytes.Contains(line, escKey) {
			return false
		}
		var r map[string]json.RawMessage
		if jsonLineBytes(line, &r) {
			var s string
			if json.Unmarshal(r["cwd"], &s) == nil && s != "" {
				cwd = s
				return true
			}
		}
		return false
	})
	return cwd
}

// scanHeadLines 逐行读文件头部，对每一行调用 fn；fn 返回 true 即停。只看起始偏移在
// cwdHeadScanBytes 以内的行（与旧行为一致：超过上限的文件只看前 cwdHeadScanBytes 字节
// 里完整的行）。
//
// 每轮发现都要对全部候选文件重新提取 cwd，所以这里必须是真正的「读够即止」：
// 按块读、拿到即返回，不再整文件读取。实测 300 个 1MB 的会话文件一轮从 872ms / 606MB
// 分配降到毫秒级（BenchmarkDiscover）。
func scanHeadLines(path string, fn func(line []byte) bool) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, headReadBuf)
	var offset int64
	for offset < cwdHeadScanBytes {
		line, rerr := r.ReadBytes('\n')
		if len(line) == 0 {
			return
		}
		offset += int64(len(line))
		if offset > cwdHeadScanBytes {
			return // 这一行跨出了上限
		}
		if fn(line) {
			return
		}
		if rerr != nil { // io.EOF：文件读完
			return
		}
	}
}

// jsonLine 容错解析一行 JSON（空行/坏行静默跳过，发现阶段不因个别坏行失败）。
func jsonLine(line string, v any) bool { return jsonLineBytes([]byte(line), v) }

// jsonLineBytes 是 jsonLine 的字节版：文件头的行直接按字节解析，不为每行拷贝字符串。
func jsonLineBytes(line []byte, v any) bool {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return false
	}
	return json.Unmarshal(line, v) == nil
}
