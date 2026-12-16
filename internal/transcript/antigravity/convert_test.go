package antigravity

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"

	"lumen/internal/transcript"
)

func TestStreamConverterFullConversation(t *testing.T) {
	lines := []string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-15T12:36:01Z","content":"<USER_REQUEST>\n实现系统托盘\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-12-15T20:36:01+08:00.\n</ADDITIONAL_METADATA>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-15T12:36:02Z","model":"gemini-4-neon-medium","input_tokens":1000,"cache_read_tokens":500,"output_tokens":120,"thinking":"先检查入口文件","tool_calls":[{"name":"read_file","args":{"Path":"\"c:\\\\work\\\\main.go\"","StartLine":"1"}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-15T12:36:03Z","content":"Created At: 2026-12-15T20:36:03+08:00\nCompleted At: 2026-12-15T20:36:04+08:00\npackage main"}`,
		`{"step_index":3,"source":"SYSTEM","type":"SYSTEM_MESSAGE","status":"DONE","created_at":"2026-12-15T12:36:05Z","content":"system wakeup"}`,
		`{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-15T12:36:06Z","model":"gemini-4-neon-high","input_tokens":200,"cache_read_tokens":1500,"output_tokens":80,"content":"已经完成系统托盘修改。"}`,
	}

	conv := NewStreamConverter(Options{SessionID: "conv-1", Cwd: `C:\work\lumen`})
	for _, l := range lines {
		conv.Feed([]byte(l))
	}
	res, err := conv.Finish()
	if err != nil {
		t.Fatal(err)
	}
	tr := res.Transcript
	if tr.Source != transcript.SourceAntigravity {
		t.Fatalf("source = %q, want antigravity", tr.Source)
	}
	if tr.ID != "conv-1" {
		t.Fatalf("id = %q, want conv-1", tr.ID)
	}
	if tr.UserMsgCount != 1 || tr.ToolCount != 1 || tr.MessageCount != 4 {
		t.Fatalf("counts = user:%d tool:%d msg:%d", tr.UserMsgCount, tr.ToolCount, tr.MessageCount)
	}
	if tr.Model == nil || *tr.Model != "gemini-4-neon-high" {
		t.Fatalf("model = %v", tr.Model)
	}
	if tr.TokenUsage.InputTokens != 1200 || tr.TokenUsage.CachedInputTokens != 2000 || tr.TokenUsage.OutputTokens != 200 || tr.TokenUsage.TotalTokens != 3400 {
		t.Fatalf("usage = %+v", tr.TokenUsage)
	}
	if tr.BlendedTokens != 1400 {
		t.Fatalf("blended = %d, want 1400", tr.BlendedTokens)
	}
	// 验证用户消息已剥离标签、工具参数已解包、工具结果已剥离时间头
	if tr.Messages[0].Type != transcript.MsgUser || tr.Messages[0].Text != "实现系统托盘" {
		t.Fatalf("msg[0] = %+v", tr.Messages[0])
	}
	if tr.Messages[1].Type != transcript.MsgThinking || tr.Messages[1].Text != "先检查入口文件" {
		t.Fatalf("msg[1] = %+v", tr.Messages[1])
	}
	tc := tr.Messages[2]
	if tc.Type != transcript.MsgToolCall || tc.ToolName == nil || *tc.ToolName != "read_file" {
		t.Fatalf("msg[2] = %+v", tc)
	}
	var args map[string]any
	if err := json.Unmarshal(tc.Input, &args); err != nil {
		t.Fatal(err)
	}
	if args["Path"] != `c:\work\main.go` {
		t.Fatalf("unwrapped Path = %#v", args["Path"])
	}
	var out string
	if err := json.Unmarshal(tc.Output, &out); err != nil || out != "package main" {
		t.Fatalf("tool output = %q (%v)", out, err)
	}
	if tr.Messages[3].Type != transcript.MsgAgent || tr.Messages[3].Text != "已经完成系统托盘修改。" {
		t.Fatalf("msg[3] = %+v", tr.Messages[3])
	}
}

func TestStreamConverterSkipsSubagentWithoutUserInput(t *testing.T) {
	conv := NewStreamConverter(Options{SessionID: "sub-1"})
	conv.Feed([]byte(`{"step_index":0,"source":"SYSTEM","type":"SYSTEM_MESSAGE","content":"subagent prompt"}`))
	conv.Feed([]byte(`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","content":"done"}`))
	if _, err := conv.Finish(); err != ErrNoRecords {
		t.Fatalf("err = %v, want ErrNoRecords", err)
	}
}

func TestLoadSummaryMetasAndFileURI(t *testing.T) {
	dir := t.TempDir()
	dbPath := SummariesDBPath(dir)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE conversation_summaries (
		conversation_id TEXT PRIMARY KEY,
		workspace_uris TEXT NOT NULL,
		parent_conversation_id TEXT NOT NULL DEFAULT '',
		nesting_depth INTEGER NOT NULL DEFAULT 0
	)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO conversation_summaries VALUES
		('main-1', '["file:///c%3A/Users/jige/IdeaProjects/lumen"]', '', 0),
		('sub-1', '["file:///c%3A/Users/jige/IdeaProjects/lumen"]', 'main-1', 1)`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	metas := LoadSummaryMetas(dir)
	m1, ok := metas["main-1"]
	if !ok || m1.IsSubagent {
		t.Fatalf("main-1 meta = %+v, ok=%v", m1, ok)
	}
	if filepath.ToSlash(m1.WorkspacePath) != "C:/Users/jige/IdeaProjects/lumen" {
		t.Fatalf("workspace = %q, want C:/Users/jige/IdeaProjects/lumen", m1.WorkspacePath)
	}
	if !metas["sub-1"].IsSubagent {
		t.Fatalf("sub-1 should be marked subagent: %+v", metas["sub-1"])
	}
}
