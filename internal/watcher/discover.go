package watcher

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"lumen/internal/transcript"
	"lumen/internal/transcript/zcode"
)

const defaultDiscoverLimit = 100

// cwdHeadScanBytes 是提取 cwd 时查看文件头部的上限：session_meta / cwd 字段
// 总在文件前部，超过它的行不再看，避免为大文件付全量 I/O。
const cwdHeadScanBytes = 512 << 10

// headReadBuf 是读文件头的块大小：绝大多数文件第一行就有 cwd，一次读够。
const headReadBuf = 16 << 10

// DiscoveredFile 是发现到的一个会话文件，或一个 zcode 会话。
type DiscoveredFile struct {
	Path      string
	Source    transcript.Source
	SessionID string
	Cwd       string
	// State 是非文件来源自带的指纹状态（zcode 用会话的更新时间与消息数）；
	// nil 表示来源是文件，按 Path 做 os.Stat 取 mtime/size。
	State *FileState
}

// Key 是去抖状态与指纹持久化的键。文件来源用路径（已有指纹的键不能变）；
// zcode 的 Path 是同一个库文件，必须用会话 id 区分。
func (f DiscoveredFile) Key() string {
	if f.Source == transcript.SourceZcode {
		return "zcode:" + f.SessionID
	}
	return f.Path
}

// Label 是日志里的显示名：文件用文件名，zcode 用会话 id。
func (f DiscoveredFile) Label() string {
	if f.Source == transcript.SourceZcode {
		return "zcode:" + f.SessionID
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
	CodexDir  string
	ClaudeDir string
	ZcodeDir  string
	// Limit 是每个来源返回的最大数量（mtime 倒序截断）；<=0 用默认 100。
	Limit int
	// All 为 backfill 模式：忽略 Limit 全量返回。
	All bool
}

// Discover 扫描三家会话来源，按 mtime 倒序返回（新文件优先）。
// Codex 只收集 rollout-*.jsonl（.zst 压缩归档自然被后缀过滤排除）；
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

// fileWithMtime 携带 mtime 供跨来源合并排序。
type fileWithMtime struct {
	DiscoveredFile
	mtimeMs int64
}

// candidate 是排序阶段的中间产物：路径 + mtime。
type candidate struct {
	path    string
	mtimeMs int64
}

// discoverCodex 收集 sessions/ 子树下的 rollout-*.jsonl，mtime 倒序截断后
// 逐个提取 SessionID（文件名 UUID 段）与 cwd（首个 session_meta payload.cwd），
// 追加到 out 并返回追加数量。
func discoverCodex(codexDir string, limit int, all bool, out *[]fileWithMtime) int {
	sessions := filepath.Join(codexDir, "sessions")
	cands := walkJSONL(sessions, func(name string) bool {
		return strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl")
	}, limit, all)

	for _, c := range cands {
		*out = append(*out, fileWithMtime{
			DiscoveredFile: DiscoveredFile{
				Path:      c.path,
				Source:    transcript.SourceCodex,
				SessionID: codexSessionIDFromName(filepath.Base(c.path)),
				Cwd:       scanCodexCwd(c.path),
			},
			mtimeMs: c.mtimeMs,
		})
	}
	return len(cands)
}

// discoverClaude 收集 projects/ 子树下的 *.jsonl，mtime 倒序截断后逐个提取
// SessionID（文件名去扩展名）与 cwd（首个含 cwd 字段的记录）。
func discoverClaude(claudeDir string, limit int, all bool, out *[]fileWithMtime) int {
	projects := filepath.Join(claudeDir, "projects")
	cands := walkJSONL(projects, func(name string) bool {
		return strings.HasSuffix(name, ".jsonl")
	}, limit, all)

	for _, c := range cands {
		*out = append(*out, fileWithMtime{
			DiscoveredFile: DiscoveredFile{
				Path:      c.path,
				Source:    transcript.SourceClaudeCode,
				SessionID: strings.TrimSuffix(filepath.Base(c.path), ".jsonl"),
				Cwd:       scanClaudeCwd(c.path),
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
		cands = append(cands, candidate{path: path, mtimeMs: info.ModTime().UnixMilli()})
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

var reSessionUUID = regexp.MustCompile(`(?i)([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`)

// codexSessionIDFromName 从 rollout 文件名提取 UUID 段（fork 文件名约定
// rollout-<时间戳>-<uuid>.jsonl）；无 UUID 时退化为去前缀/扩展名的全名。
func codexSessionIDFromName(name string) string {
	stem := strings.TrimSuffix(strings.TrimPrefix(name, "rollout-"), ".jsonl")
	if m := reSessionUUID.FindAllStringSubmatch(stem, -1); len(m) > 0 {
		return m[len(m)-1][1] // 最右侧 UUID（时间戳段不构成 UUID 形态）
	}
	return stem
}

// scanCodexCwd 读文件头，取首个 session_meta 的 payload.cwd；找不到为空。
func scanCodexCwd(path string) string {
	type rec struct {
		Type    string `json:"type"`
		Payload struct {
			Cwd string `json:"cwd"`
		} `json:"payload"`
	}
	cwd := ""
	scanHeadLines(path, func(line []byte) bool {
		var r rec // 每行都从零值解析：encoding/json 不清空缺省字段
		if jsonLineBytes(line, &r) && r.Type == "session_meta" {
			cwd = r.Payload.Cwd
			return true
		}
		return false
	})
	return cwd
}

// scanClaudeCwd 读文件头，取首个含字符串 cwd 字段的记录；找不到为空。
// 按原始键解码（不用结构体：encoding/json 的结构体解码对键名大小写不敏感）。
func scanClaudeCwd(path string) string {
	cwd := ""
	scanHeadLines(path, func(line []byte) bool {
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
