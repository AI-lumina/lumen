// Package antigravity 解析 Antigravity（AGY）本地落盘的会话记录：
// ~/.gemini/antigravity/brain/<conversation-id>/.system_generated/logs/transcript.jsonl
// 并从 ~/.gemini/antigravity/conversation_summaries.db 只读补充工作目录与子代理标记。
package antigravity

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// SummaryMeta 是从 conversation_summaries.db 读出的单条会话元数据。
type SummaryMeta struct {
	ConversationID string
	WorkspacePath  string
	IsSubagent     bool
}

// SummariesDBPath 返回 Antigravity 会话摘要库路径。
func SummariesDBPath(agyDir string) string {
	return filepath.Join(agyDir, "conversation_summaries.db")
}

// LoadSummaryMetas 只读加载所有会话的工作目录与子代理标记。
// 库文件不存在、被锁定或表结构变更时降级返回空表（不阻塞 transcript.jsonl 的发现）。
func LoadSummaryMetas(agyDir string) map[string]SummaryMeta {
	out := make(map[string]SummaryMeta)
	if agyDir == "" {
		return out
	}
	dbPath := SummariesDBPath(agyDir)
	if _, err := os.Stat(dbPath); err != nil {
		return out
	}
	// 使用 file: URI + mode=ro 只读打开，不创建 WAL/SHM，不干扰运行中的 Antigravity。
	dsn := "file:" + filepath.ToSlash(dbPath) + "?mode=ro&_pragma=busy_timeout(2000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return out
	}
	defer db.Close()

	rows, err := db.Query(`SELECT conversation_id, workspace_uris, parent_conversation_id, nesting_depth
		FROM conversation_summaries`)
	if err != nil {
		return out
	}
	defer rows.Close()

	for rows.Next() {
		var cid, urisJSON, parentID string
		var depth int
		if err := rows.Scan(&cid, &urisJSON, &parentID, &depth); err != nil {
			continue
		}
		if cid == "" {
			continue
		}
		out[cid] = SummaryMeta{
			ConversationID: cid,
			WorkspacePath:  firstWorkspacePath(urisJSON),
			IsSubagent:     strings.TrimSpace(parentID) != "" || depth > 0,
		}
	}
	return out
}

// firstWorkspacePath 从 JSON 字符串数组（如 ["file:///c%3A/Users/..."]）提取首个本地路径。
func firstWorkspacePath(urisJSON string) string {
	if strings.TrimSpace(urisJSON) == "" {
		return ""
	}
	var uris []string
	if err := json.Unmarshal([]byte(urisJSON), &uris); err != nil {
		return ""
	}
	for _, raw := range uris {
		if p := fileURIToPath(raw); p != "" {
			return p
		}
	}
	return ""
}

// fileURIToPath 把 file:// URI（含 Windows 盘符编码 file:///c%3A/...）转为本地路径。
func fileURIToPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(strings.ToLower(s), "file://") {
		return filepath.Clean(s)
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	p := u.Path
	if unescaped, err := url.PathUnescape(p); err == nil {
		p = unescaped
	}
	// Windows 盘符形态：/c:/Users/... → C:/Users/...（统一大写盘符，与 os.UserHomeDir 及其他来源的 ~ 折叠一致）
	if len(p) >= 3 && p[0] == '/' && isASCIIAlpha(p[1]) && p[2] == ':' {
		p = strings.ToUpper(p[1:2]) + p[2:]
	}
	if p == "" {
		return ""
	}
	return filepath.Clean(filepath.FromSlash(p))
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}
