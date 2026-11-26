package zcode

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"lumen/internal/transcript"
	"lumen/internal/transcript/zcode/zcodetest"
)

// seedRichSession 造一个覆盖各种消息形态的会话 s1，返回 (zcodeRoot, dbPath)。
// 每种形态对应设计文档 §6.3 的一条规则。
func seedRichSession(t *testing.T) (string, string) {
	t.Helper()
	root, dbPath := zcodetest.NewDB(t)
	zcodetest.InsertSession(t, dbPath, "s1", "interactive", `C:\work\repo`, ts, ts+9000, false)

	add := func(id, role string, offset int64, extra string, parts ...string) {
		zcodetest.InsertMessage(t, dbPath, id, "s1", ts+offset,
			`{"role":"`+role+`","time":{"created":`+strconv.FormatInt(ts+offset, 10)+`}`+extra+`}`)
		for i, p := range parts {
			zcodetest.InsertPart(t, dbPath, fmt.Sprintf("%s-p%d", id, i+1), id, "s1", ts+offset, p)
		}
	}

	// 真实提问：正文保留，宿主注入的合成文本丢弃
	add("m1", "user", 100, `,"semantics":{"origin":"real_user","kind":"user_prompt","transcriptVisibility":"visible"}`,
		`{"type":"text","text":"你好"}`,
		`{"type":"text","text":"The user hasn't heard from you in a while.","synthetic":true}`)
	// 新版 assistant：步进事件丢弃；思考 / 文本 / 工具按顺序产出
	add("m2", "assistant", 200, `,"modelID":"GLM-5.3","providerID":"p","tokens":{"total":115733,"input":113820,"output":1913,"reasoning":0,"cache":{"read":112384,"write":0}}`,
		`{"type":"step-start"}`,
		`{"type":"reasoning","text":"想一想"}`,
		`{"type":"text","text":"好的"}`,
		`{"type":"tool","callID":"c1","tool":"Bash","state":{"status":"completed","input":{"command":"ls"},"output":"a.txt"}}`,
		`{"type":"step-finish","tokens":{"total":115733}}`)
	// 错误态的 Edit：带 Error；没有输出，输入保持原样
	add("m3", "assistant", 300, `,"modelID":"GLM-5.3","tokens":{"total":0,"input":0,"output":0,"cache":{"read":0}}`,
		`{"type":"tool","tool":"Edit","state":{"status":"error","input":{"file_path":"a.go","old_string":"x","new_string":"y"},"error":"File has not been read yet."}}`)
	// 隐藏的系统提醒：内容全部丢弃
	add("m4", "user", 400, `,"semantics":{"origin":"agent_runtime","kind":"system_reminder","transcriptVisibility":"hidden"}`,
		`{"type":"text","text":"<system-reminder>hidden</system-reminder>"}`)
	// 旧版消息：没有 semantics，模型名是小写 d 的 modelId
	add("m5", "user", 500, "", `{"type":"text","text":"旧版提问"}`)
	add("m6", "assistant", 600, `,"modelId":"GLM-5.2","tokens":{"total":100,"input":100,"output":10,"reasoning":0,"cache":{"read":80,"write":0}}`,
		`{"type":"text","text":"旧版回答"}`)
	// 同一次压缩挂在一条可见的 timeline 消息和一条隐藏的 compact_summary 上：只出一个标记
	add("m7", "assistant", 700, `,"semantics":{"origin":"system","kind":"timeline_event","transcriptVisibility":"visible"}`,
		`{"type":"compaction","operationId":"op1","compactReason":"auto"}`,
		`{"type":"timeline","timelineType":"model_change"}`)
	add("m8", "user", 710, `,"semantics":{"origin":"agent_runtime","kind":"compact_summary","transcriptVisibility":"hidden"}`,
		`{"type":"compaction","operationId":"op1","compactReason":"auto"}`,
		`{"type":"text","text":"summary that must not appear"}`)
	// 未知 part 类型与坏 JSON 跳过；成功的 Edit 被改写为 diff 形态
	add("m9", "assistant", 800, `,"modelID":"GLM-5.3"`,
		`{"type":"brand-new","x":1}`,
		`{not json`,
		`{"type":"text","text":"结束"}`,
		`{"type":"tool","tool":"Edit","state":{"status":"completed","input":{"file_path":"b.go","old_string":"x","new_string":"y"},"output":"ok"}}`)
	// 坏 JSON 的消息行与未知 role：跳过
	zcodetest.InsertMessage(t, dbPath, "bad-json", "s1", ts+850, `{not json`)
	zcodetest.InsertMessage(t, dbPath, "bad-role", "s1", ts+860, `{"role":"system"}`)
	return root, dbPath
}

func TestConvertMapsMessages(t *testing.T) {
	_, dbPath := seedRichSession(t)

	res, err := Convert(dbPath, "s1", Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := res.Transcript.Messages
	wantTypes := []transcript.MessageType{
		transcript.MsgUser, transcript.MsgThinking, transcript.MsgAgent,
		transcript.MsgToolCall, transcript.MsgToolCall,
		transcript.MsgUser, transcript.MsgAgent,
		transcript.MsgCompactionSummary, transcript.MsgAgent, transcript.MsgToolCall,
	}
	if len(got) != len(wantTypes) {
		for i, m := range got {
			t.Logf("got[%d] = %s %q", i, m.Type, m.Text)
		}
		t.Fatalf("got %d messages, want %d", len(got), len(wantTypes))
	}
	for i, want := range wantTypes {
		if got[i].Type != want {
			t.Fatalf("got[%d].Type = %s, want %s", i, got[i].Type, want)
		}
	}

	if got[0].Text != "你好" {
		t.Errorf("user text = %q; synthetic text must be dropped", got[0].Text)
	}
	if got[1].Text != "想一想" || got[2].Text != "好的" || got[5].Text != "旧版提问" || got[6].Text != "旧版回答" || got[8].Text != "结束" {
		t.Errorf("texts = %q %q %q %q %q", got[1].Text, got[2].Text, got[5].Text, got[6].Text, got[8].Text)
	}
	// Bash：输入原样、输出是 JSON 字符串
	if *got[3].ToolName != "Bash" || string(got[3].Input) != `{"command":"ls"}` || string(got[3].Output) != `"a.txt"` {
		t.Errorf("bash call = %s / %s / %s", *got[3].ToolName, got[3].Input, got[3].Output)
	}
	// 错误态的 Edit：Error 写入，输入未被改写
	if got[4].Error == nil || *got[4].Error != "File has not been read yet." || !strings.Contains(string(got[4].Input), `"old_string":"x"`) {
		t.Errorf("failed edit = %+v", got[4])
	}
	// 成功的 Edit：输入改写为 diff 形态（前端 DiffView 只认这个）
	if string(got[9].Input) != `{"file_path":"b.go","diff":"-x\n+y\n"}` {
		t.Errorf("edit input = %s", got[9].Input)
	}
	if got[7].Text != "上下文已压缩（auto）" {
		t.Errorf("compaction text = %q", got[7].Text)
	}
	// 隐藏的 compact_summary 的正文绝不能出现
	for i, m := range got {
		if strings.Contains(m.Text, "must not appear") || strings.Contains(m.Text, "system-reminder") {
			t.Errorf("got[%d] leaked hidden content: %q", i, m.Text)
		}
	}
	// 消息时间取 data.time.created
	if got[0].Timestamp == nil || got[0].Timestamp.UnixMilli() != ts+100 {
		t.Errorf("timestamp = %v", got[0].Timestamp)
	}
	// 模型名两套键都要认
	if got[2].Model == nil || *got[2].Model != "GLM-5.3" || got[6].Model == nil || *got[6].Model != "GLM-5.2" {
		t.Errorf("models = %v / %v", got[2].Model, got[6].Model)
	}

	tr := res.Transcript
	if tr.ID != "s1" || tr.Source != transcript.SourceZcode || tr.V != 1 {
		t.Errorf("header = id:%s source:%s v:%d", tr.ID, tr.Source, tr.V)
	}
	if tr.Cwd == nil || *tr.Cwd != `C:\work\repo` {
		t.Errorf("cwd = %v", tr.Cwd)
	}
	if tr.MessageCount != 10 || tr.ToolCount != 3 || tr.UserMsgCount != 2 {
		t.Errorf("counts = %d / %d / %d; want 10 / 3 / 2", tr.MessageCount, tr.ToolCount, tr.UserMsgCount)
	}
}

// 跳过项非零时打一条汇总日志（便于发现 ZCode 新版本带来的未知形态）。
func TestConvertLogsSkipSummary(t *testing.T) {
	_, dbPath := seedRichSession(t)
	var logs []string
	logf := func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }

	if _, err := Convert(dbPath, "s1", Options{Logf: logf}); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(logs, "\n")
	for _, want := range []string{"zcode s1", "2 bad json rows", "1 unknown roles", "1 unknown part types"} {
		if !strings.Contains(joined, want) {
			t.Errorf("log missing %q:\n%s", want, joined)
		}
	}
}

// 图片有两个入口（part 表的 file 行、tool.state.attachments），共用一套解析；
// 同一字节只存一份 blob。
func TestConvertResolvesImagesFromBothEntrances(t *testing.T) {
	root, dbPath := zcodetest.NewDB(t)
	img := zcodetest.PNG()
	want := shaOf(img)
	dataURL := zcodetest.DataURL("image/png", img)
	// 入口 A 的 artifact 在当前会话 s1 下；入口 B 的在父会话 s-parent 下
	zcodetest.WriteArtifact(t, root, "s1", "prompt-attachment-1-95d0f3f5", "att-1", dataURL)
	zcodetest.WriteArtifact(t, root, "s-parent", "call_01c41e71", "tool-result-9f", dataURL)

	zcodetest.InsertSession(t, dbPath, "s1", "fork", `C:\work\repo`, ts+10000, ts+20000, false)
	zcodetest.InsertMessage(t, dbPath, "m-user", "s1", ts+15000, `{"role":"user"}`)
	zcodetest.InsertPart(t, dbPath, "p-text", "m-user", "s1", ts+15000, `{"type":"text","text":"看这张图"}`)
	zcodetest.InsertPart(t, dbPath, "p-att", "m-user", "s1", ts+15000,
		`{"type":"file","mime":"image/png","filename":"a.png","url":"zcode-artifact://s1/att-1"}`)
	zcodetest.InsertPart(t, dbPath, "p-note", "m-user", "s1", ts+15000,
		`{"type":"file","mime":"text/plain","filename":"notes.txt","url":"C:\\Users\\nobody\\notes.txt"}`)
	zcodetest.InsertMessage(t, dbPath, "m-tool", "s1", ts+16000, `{"role":"assistant","modelID":"GLM-5.3"}`)
	zcodetest.InsertPart(t, dbPath, "p-tool", "m-tool", "s1", ts+16000,
		`{"type":"tool","tool":"Read","state":{"status":"completed","input":{"file_path":"shot.png"},"output":"[image]","attachments":[{"type":"file","mime":"image/png","filename":"Read image","url":"zcode-artifact://s-parent/tool-result-9f"}]}}`)

	res, err := Convert(dbPath, "s1", Options{ZcodeDir: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Blobs) != 1 {
		t.Fatalf("blobs = %d, want 1", len(res.Blobs))
	}
	if _, ok := res.Blobs[want]; !ok {
		t.Fatalf("blob sha mismatch; want %s", want)
	}
	got := res.Transcript.Messages
	if len(got) != 2 {
		t.Fatalf("got %d messages, want 2 (user + tool call)", len(got))
	}
	wantRef := []transcript.ImageRef{{Sha256: want, MediaType: "image/png"}}
	if len(got[0].Images) != 1 || got[0].Images[0] != wantRef[0] {
		t.Errorf("user images = %+v", got[0].Images)
	}
	if len(got[1].Images) != 1 || got[1].Images[0] != wantRef[0] {
		t.Errorf("tool images = %+v", got[1].Images)
	}
	// 文本附件只留一行引用，不读内容
	if !strings.Contains(got[0].Text, "看这张图") || !strings.Contains(got[0].Text, "附件：notes.txt（内容未采集）") {
		t.Errorf("user text = %q", got[0].Text)
	}
}

func TestConvertNoRecords(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	zcodetest.InsertSession(t, dbPath, "s-empty", "interactive", `C:\w`, ts, ts, false)
	// 只有一条隐藏消息的会话同样算"无可映射内容"
	zcodetest.InsertSession(t, dbPath, "s-hidden", "interactive", `C:\w`, ts, ts, false)
	zcodetest.InsertMessage(t, dbPath, "h1", "s-hidden", ts, `{"role":"user","semantics":{"transcriptVisibility":"hidden"}}`)

	for _, id := range []string{"s-empty", "s-hidden"} {
		if _, err := Convert(dbPath, id, Options{}); !errors.Is(err, ErrNoRecords) {
			t.Errorf("Convert(%s) err = %v, want ErrNoRecords", id, err)
		}
	}
}

func TestConvertSessionNotFound(t *testing.T) {
	_, dbPath := zcodetest.NewDB(t)
	if _, err := Convert(dbPath, "no-such-session", Options{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestConvertMissingDBIsNotFound(t *testing.T) {
	if _, err := Convert(filepath.Join(t.TempDir(), "nope.sqlite"), "s1", Options{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestConvertSchemaError(t *testing.T) {
	// 有 session 与 message、没有 part 表的库
	_, dbPath := zcodetest.NewDB(t)
	zcodetest.Exec(t, dbPath, `DROP TABLE part`)
	_, err := Convert(dbPath, "s1", Options{})
	var se *ErrSchema
	if !errors.As(err, &se) {
		t.Fatalf("err = %v, want *ErrSchema", err)
	}
}
