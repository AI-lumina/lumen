package zcode

import "encoding/json"

// BashCall 是一个已完成的 Bash 工具调用，供 watcher 做 commit 回读。
type BashCall struct {
	Command string
	Output  string
	Time    int64 // part 的 time_created，毫秒
}

// BashOutputs 按时间顺序返回会话里状态为 completed 的 Bash 调用。
// 只取成功的：失败的 commit 不会产生 "[branch sha] title"。
// 库文件不存在返回 (nil, nil)。
func BashOutputs(dbPath, sessionID string) ([]BashCall, error) {
	db, _, err := openChecked(dbPath)
	if err != nil {
		return nil, err
	}
	if db == nil {
		return nil, nil
	}
	defer db.Close()

	rows, err := db.Query(`SELECT data, time_created FROM part WHERE session_id = ? ORDER BY time_created, id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BashCall
	for rows.Next() {
		var raw []byte
		var created int64
		if err := rows.Scan(&raw, &created); err != nil {
			return nil, err
		}
		var p zcPart
		if json.Unmarshal(raw, &p) != nil ||
			p.Type != "tool" || p.Tool != "Bash" || p.State == nil || p.State.Status != "completed" {
			continue
		}
		var in struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(p.State.Input, &in)
		out = append(out, BashCall{Command: in.Command, Output: outputText(p.State.Output), Time: created})
	}
	return out, rows.Err()
}

// outputText 取字符串形态的 output；其他形态忽略。
func outputText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}
