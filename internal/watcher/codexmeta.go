package watcher

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"lumen/internal/zstd"
)

// Codex 的会话组织（2026-12 实测 ~/.codex/sessions，782 个 rollout）：
//
//   - 一个线程对应 session_meta.payload.id。线程被续接时 Codex 新开一个
//     rollout-<时间>-<线程id>_<新uuid> 文件接着写，旧段不再变动；各段时间上首尾
//     相接，消息数与 token 精确相加（同一线程最多见到 13 段）。所以「一个会话」=
//     该线程全部段按时间顺序拼接，只取任何一段都是残缺的。
//   - subagent 线程有自己的 id（session_id 指向父线程），source 是对象
//     {"subagent":{…}}（或 thread_source 为 "subagent"）。Codex 客户端的线程目录
//     （codex.db local_thread_catalog）里没有 subagent，它们不是用户眼里的会话。
//   - 旧会话被压缩成 rollout-*.jsonl.zst 归档，客户端照常列出（实测 680 个归档里
//     有 187 个顶层线程；不算它们，项目里的会话数就对不上客户端）。

// codexMeta 是 rollout 文件头 session_meta 的最小投影。
type codexMeta struct {
	ID        string
	Cwd       string
	Timestamp string // session_meta.timestamp：这一段 rollout 的起点
	Subagent  bool
}

// isCodexRollout 判断文件名是否为 Codex rollout（.jsonl 或 .zst 压缩归档）。
func isCodexRollout(name string) bool {
	return strings.HasPrefix(name, "rollout-") &&
		(strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".jsonl.zst"))
}

// codexZstReader 给 .zst 归档的 io.Reader 补上 Close（关底层文件）。
type codexZstReader struct {
	f *os.File
	r *zstd.Reader
}

func (z *codexZstReader) Read(p []byte) (int, error) { return z.r.Read(p) }
func (z *codexZstReader) Close() error               { return z.f.Close() }

// openCodexFile 打开 rollout，返回可直接逐行读的明文流；.zst 外包一层流式解压
// （按块解压，读文件头只付出首块的代价）。调用方负责 Close。
func openCodexFile(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(path, ".zst") {
		return f, nil
	}
	return &codexZstReader{f: f, r: zstd.NewReader(f)}, nil
}

// scanCodexMeta 读取 rollout 文件头，取首个 session_meta 的 id / cwd / timestamp，
// 并判断是否 subagent 线程。找不到 session_meta、id 为空或读取解压失败返回 false。
func scanCodexMeta(path string) (codexMeta, bool) {
	r, err := openCodexFile(path)
	if err != nil {
		return codexMeta{}, false
	}
	defer r.Close()
	br := bufio.NewReaderSize(r, 16<<10)
	for i := 0; i < 32; i++ { // session_meta 正常是第一行；容忍前面有少量坏行
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			var rec struct {
				Type    string `json:"type"`
				Payload struct {
					ID           string          `json:"id"`
					SessionID    string          `json:"session_id"`
					Cwd          string          `json:"cwd"`
					Timestamp    string          `json:"timestamp"`
					Source       json.RawMessage `json:"source"`
					ThreadSource string          `json:"thread_source"`
				} `json:"payload"`
			}
			if json.Unmarshal(bytes.TrimSpace(line), &rec) == nil && rec.Type == "session_meta" {
				m := codexMeta{
					ID:        rec.Payload.ID,
					Cwd:       rec.Payload.Cwd,
					Timestamp: rec.Payload.Timestamp,
					Subagent:  rec.Payload.ThreadSource == "subagent" || isSubagentSource(rec.Payload.Source),
				}
				if m.ID == "" {
					m.ID = rec.Payload.SessionID
				}
				return m, m.ID != ""
			}
		}
		if err != nil { // io.EOF：文件读完（或解压失败）
			break
		}
	}
	return codexMeta{}, false
}

// isSubagentSource 判断 session_meta.source 是否标明 subagent 线程：对象形
// {"subagent":{…}}（现行格式）或字符串 "subagent"。其余（"vscode" / "cli" …）不是。
func isSubagentSource(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return false
	}
	if raw[0] == '"' {
		var s string
		return json.Unmarshal(raw, &s) == nil && s == "subagent"
	}
	if raw[0] != '{' {
		return false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return false
	}
	_, ok := obj["subagent"]
	return ok
}

// codexMetaCache 缓存 rollout 文件头的解析结果（路径 → mtime/size + 结果）。
// 发现每 10s 一轮，而归档段解压文件头不便宜（实测 680 个 .zst 一轮 632ms）：
// 文件没变就不该每轮重解。按 (mtime, size) 校验，变了即重扫。
var codexMetaCache = struct {
	sync.Mutex
	entries map[string]codexMetaEntry
}{entries: map[string]codexMetaEntry{}}

type codexMetaEntry struct {
	mtimeMs, size int64
	meta          codexMeta
	ok            bool
}

// cachedCodexMeta 取文件头元信息，命中缓存的未变文件不再读盘。
func cachedCodexMeta(c candidate) (codexMeta, bool) {
	codexMetaCache.Lock()
	e, hit := codexMetaCache.entries[c.path]
	codexMetaCache.Unlock()
	if hit && e.mtimeMs == c.mtimeMs && e.size == c.size {
		return e.meta, e.ok
	}
	meta, ok := scanCodexMeta(c.path)
	codexMetaCache.Lock()
	codexMetaCache.entries[c.path] = codexMetaEntry{mtimeMs: c.mtimeMs, size: c.size, meta: meta, ok: ok}
	codexMetaCache.Unlock()
	return meta, ok
}

// pruneCodexMetaCache 丢掉本轮没再出现的文件的缓存（会话被删 / 换了扫描目录），
// 缓存体积随现存 rollout 数走。只有明显超出时才付一次遍历的代价。
func pruneCodexMetaCache(cands []candidate) {
	codexMetaCache.Lock()
	defer codexMetaCache.Unlock()
	if len(codexMetaCache.entries) <= 2*len(cands)+64 {
		return
	}
	current := make(map[string]bool, len(cands))
	for _, c := range cands {
		current[c.path] = true
	}
	for path := range codexMetaCache.entries {
		if !current[path] {
			delete(codexMetaCache.entries, path)
		}
	}
}

// ReadCodexSegments 按顺序读取一个 Codex 线程的 rollout 段，拼成一份 JSONL
// （段之间保证换行分隔）返回。整个线程都会进内存，只在调用方确实需要一份
// 完整缓冲时用（lumen upload）；采集走 OpenCodexSegments 的流式读取。
func ReadCodexSegments(paths []string) ([]byte, error) {
	r, err := OpenCodexSegments(paths)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

// OpenCodexSegments 把一个 Codex 线程的 rollout 段串成一个连续的字节流（段之间
// 保证换行分隔；.zst 边读边解压），调用方负责 Close。读的过程中不把整个线程
// 拼成一份大缓冲——一个线程的 rollout 可以到几百 MB，而转换与 commit 扫描都是
// 逐行处理的，只需要正在读的那一行在内存里。
func OpenCodexSegments(paths []string) (io.ReadCloser, error) {
	return &codexSegments{paths: paths}, nil
}

// codexSegments 是多个 rollout 段的顺序拼接流。
type codexSegments struct {
	paths   []string
	next    int           // 下一个要打开的段
	r       io.ReadCloser // 当前正在读的段
	started bool          // 流里已经有字节
	last    byte          // 流里最后一个字节
	needNL  bool          // 上一段结尾没有换行：下一段开始前先补一个
}

func (s *codexSegments) Read(p []byte) (int, error) {
	for {
		if s.r == nil {
			if s.next >= len(s.paths) {
				return 0, io.EOF
			}
			if s.needNL {
				p[0] = '\n'
				s.needNL, s.started, s.last = false, true, '\n'
				return 1, nil
			}
			path := s.paths[s.next]
			r, err := openCodexFile(path)
			if err != nil {
				return 0, err
			}
			s.next++
			s.r = r
		}
		n, err := s.r.Read(p)
		if n > 0 {
			s.started, s.last = true, p[n-1]
			return n, nil
		}
		if err == io.EOF {
			_ = s.r.Close()
			s.r = nil
			s.needNL = s.started && s.last != '\n'
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("%s: %w", filepath.Base(s.paths[s.next-1]), err)
		}
	}
}

func (s *codexSegments) Close() error {
	if s.r != nil {
		err := s.r.Close()
		s.r = nil
		return err
	}
	return nil
}

// codexSegment 是发现阶段给一个 rollout 段打的标记：文件 + 文件头元信息。
type codexSegment struct {
	c    candidate
	meta codexMeta
}

// startMs 是段起点的毫秒时间（session_meta.timestamp）；缺失或无法解析为 0。
func (s codexSegment) startMs() int64 {
	if t, err := parseRFC3339(s.meta.Timestamp); err == nil {
		return t.UnixMilli()
	}
	return 0
}

// sortCodexSegments 把一个线程的 rollout 段排成时间顺序：先按各自 session_meta
// 的起点时间，并列（或没有时间）按路径——文件名带创建时间，字典序即时间序。
func sortCodexSegments(segs []codexSegment) {
	sort.Slice(segs, func(i, j int) bool {
		a, b := segs[i].startMs(), segs[j].startMs()
		if a != b {
			return a < b
		}
		return segs[i].c.path < segs[j].c.path
	})
}

func parseRFC3339(s string) (time.Time, error) { return time.Parse(time.RFC3339Nano, s) }

// codexThreadPaths 返回排好序的段路径。
func codexThreadPaths(segs []codexSegment) []string {
	paths := make([]string, len(segs))
	for i, s := range segs {
		paths[i] = s.c.path
	}
	return paths
}

// CodexThreadFiles 返回 path 所属 Codex 线程的全部 rollout 段（时间顺序）。
// 供 lumen upload 用：一个线程的会话分散在多段里，只传一段会把服务端那条完整
// 记录覆盖成残缺的。path 读不出线程 id、是 subagent、或不在 sessions/ 目录下时，
// 原样返回 [path]。
func CodexThreadFiles(path string) ([]string, error) {
	meta, ok := scanCodexMeta(path)
	if !ok || meta.ID == "" || meta.Subagent {
		return []string{path}, nil
	}
	abs, err := filepath.Abs(path) // 相对路径也能定位到 sessions/
	if err != nil {
		return []string{path}, nil
	}
	sessions := codexSessionsDir(abs)
	if sessions == "" {
		return []string{path}, nil
	}
	var segs []codexSegment
	for _, c := range walkJSONL(sessions, isCodexRollout, 0, true) {
		if m, ok := scanCodexMeta(c.path); ok && !m.Subagent && m.ID == meta.ID {
			segs = append(segs, codexSegment{c: c, meta: m})
		}
	}
	if len(segs) == 0 {
		return []string{path}, nil
	}
	sortCodexSegments(segs)
	return codexThreadPaths(segs), nil
}

// codexSessionsDir 从 rollout 路径向上找名为 sessions 的目录（<codex 根>/sessions）；
// 找不到返回空串。
func codexSessionsDir(path string) string {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if filepath.Base(dir) == "sessions" {
			return dir
		}
		if filepath.Dir(dir) == dir {
			return ""
		}
	}
}

// CodexSubagentIDs 扫描 Codex rollout（含 .zst 归档），返回所有 subagent 线程的
// session id（去重、按字典序）。lumen prune-codex 用它清理历史误采的子会话。
func CodexSubagentIDs(codexDir string) ([]string, error) {
	var ids []string
	seen := map[string]bool{}
	for _, c := range walkJSONL(filepath.Join(codexDir, "sessions"), isCodexRollout, 0, true) {
		meta, ok := scanCodexMeta(c.path)
		if !ok || !meta.Subagent || meta.ID == "" {
			continue
		}
		if !seen[meta.ID] {
			seen[meta.ID] = true
			ids = append(ids, meta.ID)
		}
	}
	sort.Strings(ids)
	return ids, nil
}
