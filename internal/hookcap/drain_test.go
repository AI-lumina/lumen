package hookcap

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"lumen/internal/transcript"
)

// drainTestBase 是事件时间的公共基点（毫秒）。
const drainTestBase = int64(1_700_000_000_000)

func drainEv(kind, tool, sid string, at int64) Event {
	return Event{Version: 1, Tool: tool, Kind: kind, SessionID: sid, At: at}
}

func drainFixedNow(at int64) func() time.Time {
	return func() time.Time { return atTime(at) }
}

// T4-1 聚合落定：prompt_submit + tool_use + stop(Tail) 合成两消息的稿子，
// 统计字段与 token 透传逐项断言。
func TestSynthesizePromptAndStopSettles(t *testing.T) {
	tok1, tok2 := 100, 20
	events := []Event{
		{Version: 1, Tool: "cursor", Kind: KindSessionStart, SessionID: "s1", Cwd: "C:/work/proj", At: drainTestBase},
		{Version: 1, Tool: "cursor", Kind: KindPromptSubmit, SessionID: "s1", Cwd: "C:/work/proj",
			Prompt: "hello world", Tokens: &tok1, At: drainTestBase + 1000},
		{Version: 1, Tool: "cursor", Kind: KindToolUse, SessionID: "s1", ToolName: "bash", At: drainTestBase + 2000},
		{Version: 1, Tool: "cursor", Kind: KindStop, SessionID: "s1", Tail: "all done", Tokens: &tok2, At: drainTestBase + 3000},
	}
	syn := &Synthesizer{Now: drainFixedNow(drainTestBase + 4000)}
	out := syn.Synthesize(events)
	if len(out) != 1 {
		t.Fatalf("落定数 = %d, want 1", len(out))
	}
	st := out[0]
	if st.Tool != "cursor" || st.SessionID != "s1" {
		t.Errorf("落定键 = (%s, %s), want (cursor, s1)", st.Tool, st.SessionID)
	}
	if len(st.Events) != 4 {
		t.Errorf("消费事件数 = %d, want 4", len(st.Events))
	}
	tr := st.Transcript
	if tr == nil {
		t.Fatal("Transcript = nil, want 合成稿")
	}
	if tr.V != 1 {
		t.Errorf("V = %d, want 1", tr.V)
	}
	if tr.ID != SessionTranscriptID("cursor", "s1") {
		t.Errorf("ID = %s, want %s", tr.ID, SessionTranscriptID("cursor", "s1"))
	}
	if !strings.HasPrefix(tr.ID, "hook-") || len(tr.ID) != len("hook-")+32 {
		t.Errorf("ID 形态 = %s, want hook- + 32 位十六进制", tr.ID)
	}
	if tr.Source != "hook-cursor" || !tr.Source.Valid() {
		t.Errorf("Source = %s, want hook-cursor 且合法", tr.Source)
	}
	if tr.Cwd == nil || *tr.Cwd != "C:/work/proj" {
		t.Errorf("Cwd = %v, want C:/work/proj", tr.Cwd)
	}
	if tr.Timestamp.UnixMilli() != drainTestBase {
		t.Errorf("Timestamp = %v, want 首事件时间", tr.Timestamp)
	}
	if tr.MessageCount != 2 || tr.UserMsgCount != 1 || tr.ToolCount != 1 {
		t.Errorf("计数 = (msg %d, user %d, tool %d), want (2, 1, 1)",
			tr.MessageCount, tr.UserMsgCount, tr.ToolCount)
	}
	if tr.TokenUsage.TotalTokens != 120 || tr.TokenUsage.InputTokens != 0 {
		t.Errorf("TokenUsage = %+v, want Total=120 其余零", tr.TokenUsage)
	}
	if len(tr.Messages) != 2 {
		t.Fatalf("消息数 = %d, want 2", len(tr.Messages))
	}
	if tr.Messages[0].Type != transcript.MsgUser || tr.Messages[0].Text != "hello world" {
		t.Errorf("消息0 = %s/%q, want user/hello world", tr.Messages[0].Type, tr.Messages[0].Text)
	}
	if tr.Messages[1].Type != transcript.MsgAgent || tr.Messages[1].Text != "all done" {
		t.Errorf("消息1 = %s/%q, want agent/all done", tr.Messages[1].Type, tr.Messages[1].Text)
	}
	if tr.Messages[0].Timestamp == nil || tr.Messages[0].Timestamp.UnixMilli() != drainTestBase+1000 {
		t.Errorf("消息0时间 = %v, want 事件时间", tr.Messages[0].Timestamp)
	}
}

// T4-2 静默落定：无 stop/session_end 的会话，最后事件距今超过 SessionIdle 才落定。
func TestSynthesizeIdleSettle(t *testing.T) {
	events := []Event{
		{Version: 1, Tool: "cursor", Kind: KindPromptSubmit, SessionID: "s1", Prompt: "hi", At: drainTestBase},
	}
	// 9 分钟：活跃，不落定。
	syn := &Synthesizer{Now: drainFixedNow(drainTestBase + int64(9*time.Minute/time.Millisecond))}
	if out := syn.Synthesize(events); len(out) != 0 {
		t.Fatalf("9 分钟时落定数 = %d, want 0", len(out))
	}
	// 10 分钟整：落定（阈值含边界——「超过」按 >= 判定，与 10min 静默语义一致）。
	syn = &Synthesizer{Now: drainFixedNow(drainTestBase + int64(SessionIdle/time.Millisecond))}
	out := syn.Synthesize(events)
	if len(out) != 1 || out[0].Transcript == nil {
		t.Fatalf("10 分钟时落定 = %+v, want 1 个带合成稿的 Settled", out)
	}
	if out[0].Transcript.MessageCount != 1 {
		t.Errorf("静默落定稿消息数 = %d, want 1", out[0].Transcript.MessageCount)
	}
}

// T4-3 幂等键稳定：同输入两次合成 ID 相同；不同会话/不同工具 ID 不同。
func TestSynthesizeStableID(t *testing.T) {
	events := func(sid string) []Event {
		return []Event{
			{Version: 1, Tool: "cursor", Kind: KindPromptSubmit, SessionID: sid, Prompt: "q", At: drainTestBase},
			{Version: 1, Tool: "cursor", Kind: KindStop, SessionID: sid, At: drainTestBase + 100},
		}
	}
	syn := &Synthesizer{Now: drainFixedNow(drainTestBase + 200)}
	first := syn.Synthesize(events("s1"))[0].Transcript.ID
	second := syn.Synthesize(events("s1"))[0].Transcript.ID
	if first != second {
		t.Errorf("同输入两次合成 ID = %s vs %s, want 相同", first, second)
	}
	other := syn.Synthesize(events("s2"))[0].Transcript.ID
	if other == first {
		t.Errorf("不同会话 ID 撞键: %s", other)
	}
	otherTool := SessionTranscriptID("copilot", "s1")
	if otherTool == first {
		t.Errorf("不同工具 ID 撞键: %s", otherTool)
	}
}

// T4-4 Synth:false 工具（claude/codex/zcode）与未知工具的事件只消费不合成。
func TestSynthesizeParserBackedToolsDropped(t *testing.T) {
	events := []Event{
		{Version: 1, Tool: "claude", Kind: KindPromptSubmit, SessionID: "c1", Prompt: "p", At: drainTestBase},
		{Version: 1, Tool: "claude", Kind: KindStop, SessionID: "c1", Tail: "t", At: drainTestBase + 100},
		{Version: 1, Tool: "ghost-tool", Kind: KindPromptSubmit, SessionID: "c2", Prompt: "p", At: drainTestBase + 200},
		{Version: 1, Tool: "cursor", Kind: KindPromptSubmit, SessionID: "s1", Prompt: "q", At: drainTestBase + 300},
		{Version: 1, Tool: "cursor", Kind: KindStop, SessionID: "s1", At: drainTestBase + 400},
	}
	syn := &Synthesizer{Now: drainFixedNow(drainTestBase + 500)}
	out := syn.Synthesize(events)
	var dropped *Settled
	var synthesized int
	for i := range out {
		if out[i].Transcript == nil {
			dropped = &out[i]
		} else {
			synthesized++
			if out[i].Transcript.Source != "hook-cursor" {
				t.Errorf("合成来源 = %s, want 只有 hook-cursor", out[i].Transcript.Source)
			}
		}
	}
	if synthesized != 1 {
		t.Errorf("合成稿数 = %d, want 1（只有 cursor）", synthesized)
	}
	if dropped == nil {
		t.Fatal("没有只消费的 Settled")
	}
	if len(dropped.Events) != 3 {
		t.Errorf("丢弃事件数 = %d, want 3（claude 两条 + 未知工具一条）", len(dropped.Events))
	}
}

// T4-5 上传失败的事件保留在 spool（下轮重试），成功后消费；稳定 ID 使重传幂等。
func TestDrainUploadFailureKeepsEvents(t *testing.T) {
	sp := Spool{Dir: t.TempDir()}
	mustAppend(t, sp,
		drainEv(KindPromptSubmit, "cursor", "s1", drainTestBase),
		Event{Version: 1, Tool: "cursor", Kind: KindStop, SessionID: "s1", Tail: "t", At: drainTestBase + 100},
	)
	var (
		calls    int
		captured *transcript.UnifiedTranscript
	)
	d := &Drainer{
		Spool: sp,
		Now:   drainFixedNow(drainTestBase + 200),
		Auth:  func() (string, string, bool) { return "http://x", "tok", true },
		Upload: func(ctx context.Context, host, token string, tr *transcript.UnifiedTranscript) error {
			calls++
			if calls == 1 {
				return errors.New("network down")
			}
			captured = tr
			return nil
		},
	}
	uploaded, err := d.Drain(context.Background())
	if err != nil {
		t.Fatalf("单会话上传失败不该算轮级错误: %v", err)
	}
	if uploaded != 0 {
		t.Errorf("uploaded = %d, want 0", uploaded)
	}
	if kept := spoolCount(t, sp); kept != 2 {
		t.Fatalf("失败后 spool 剩 %d 条事件, want 2", kept)
	}

	// 第二轮：同样的稳定 ID，成功后事件被消费。
	uploaded, err = d.Drain(context.Background())
	if err != nil {
		t.Fatalf("重试轮错误: %v", err)
	}
	if uploaded != 1 {
		t.Errorf("重试 uploaded = %d, want 1", uploaded)
	}
	if n := spoolCount(t, sp); n != 0 {
		t.Errorf("成功后 spool 剩 %d 条事件, want 0", n)
	}
	if captured == nil || captured.ID != SessionTranscriptID("cursor", "s1") {
		t.Errorf("上传稿 ID = %v, want 稳定幂等键", captured)
	}
}

// T4-6 落定会话消费后，活跃会话（未 stop、未静默）的事件留在 spool。
func TestDrainKeepsActiveSessionEvents(t *testing.T) {
	sp := Spool{Dir: t.TempDir()}
	mustAppend(t, sp,
		Event{Version: 1, Tool: "cursor", Kind: KindPromptSubmit, SessionID: "done", Prompt: "finished work", At: drainTestBase},
		drainEv(KindStop, "cursor", "done", drainTestBase+100),
		drainEv(KindPromptSubmit, "cursor", "active", drainTestBase+200),
	)
	d := &Drainer{
		Spool: sp,
		Now:   drainFixedNow(drainTestBase + int64(time.Minute/time.Millisecond)), // active 会话才 40s 龄
		Auth:  func() (string, string, bool) { return "http://x", "tok", true },
		Upload: func(ctx context.Context, host, token string, tr *transcript.UnifiedTranscript) error {
			return nil
		},
	}
	uploaded, err := d.Drain(context.Background())
	if err != nil || uploaded != 1 {
		t.Fatalf("Drain = (%d, %v), want (1, nil)", uploaded, err)
	}
	rest := spoolEvents(t, sp)
	if len(rest) != 1 || rest[0].SessionID != "active" {
		t.Fatalf("留存事件 = %+v, want 只剩 active 会话的 prompt", rest)
	}
}

// T4-7 空会话（只有 session_start，无消息无工具）静默落定时不出稿、事件照常消费。
func TestDrainEmptySessionConsumedWithoutTranscript(t *testing.T) {
	sp := Spool{Dir: t.TempDir()}
	mustAppend(t, sp, drainEv(KindSessionStart, "cursor", "s3", drainTestBase))
	d := &Drainer{
		Spool: sp,
		Now:   drainFixedNow(drainTestBase + int64(SessionIdle/time.Millisecond) + 1),
		Auth:  func() (string, string, bool) { return "http://x", "tok", true },
		Upload: func(ctx context.Context, host, token string, tr *transcript.UnifiedTranscript) error {
			t.Errorf("空会话不该触发上传: %+v", tr)
			return nil
		},
	}
	uploaded, err := d.Drain(context.Background())
	if err != nil || uploaded != 0 {
		t.Fatalf("Drain = (%d, %v), want (0, nil)", uploaded, err)
	}
	if n := spoolCount(t, sp); n != 0 {
		t.Errorf("空会话事件没被消费，剩 %d 条", n)
	}
}

// T4-8 未登录：整轮静默跳过，事件原封不动。
func TestDrainNotLoggedInSkips(t *testing.T) {
	sp := Spool{Dir: t.TempDir()}
	mustAppend(t, sp,
		drainEv(KindPromptSubmit, "cursor", "s1", drainTestBase),
		drainEv(KindStop, "cursor", "s1", drainTestBase+100),
	)
	d := &Drainer{
		Spool: sp,
		Auth:  func() (string, string, bool) { return "", "", false },
		Upload: func(ctx context.Context, host, token string, tr *transcript.UnifiedTranscript) error {
			t.Error("未登录不该上传")
			return nil
		},
	}
	uploaded, err := d.Drain(context.Background())
	if err != nil || uploaded != 0 {
		t.Fatalf("Drain = (%d, %v), want (0, nil)", uploaded, err)
	}
	if n := spoolCount(t, sp); n != 2 {
		t.Errorf("未登录轮动了 spool：剩 %d 条, want 2", n)
	}
}

// T4-9 合成稿上传前过 redact（与 watcher 同一函数）：密钥样式的 prompt 被遮蔽。
func TestDrainRedactsTranscript(t *testing.T) {
	secret := "ghp_" + strings.Repeat("a1B2c3D4e5", 4) // 命中 redact 的 GitHub token 正则（36 位字母数字）
	sp := Spool{Dir: t.TempDir()}
	mustAppend(t, sp, Event{Version: 1, Tool: "cursor", Kind: KindPromptSubmit, SessionID: "s1",
		Prompt: "use key " + secret, At: drainTestBase},
		drainEv(KindStop, "cursor", "s1", drainTestBase+100))
	var text string
	d := &Drainer{
		Spool: sp,
		Now:   drainFixedNow(drainTestBase + 200),
		Auth:  func() (string, string, bool) { return "http://x", "tok", true },
		Upload: func(ctx context.Context, host, token string, tr *transcript.UnifiedTranscript) error {
			text = tr.Messages[0].Text
			return nil
		},
	}
	if _, err := d.Drain(context.Background()); err != nil {
		t.Fatalf("Drain: %v", err)
	}
	if strings.Contains(text, secret) {
		t.Errorf("上传稿里还有明文密钥: %q", text)
	}
}

// T4-10 同一会话接连多轮（stop 落定后再来一轮）：每轮各出一稿、ID 相同、全部消费。
func TestDrainMultipleRoundsSameSession(t *testing.T) {
	sp := Spool{Dir: t.TempDir()}
	mustAppend(t, sp,
		Event{Version: 1, Tool: "cursor", Kind: KindPromptSubmit, SessionID: "s1", Prompt: "round one", At: drainTestBase},
		drainEv(KindStop, "cursor", "s1", drainTestBase+100),
		Event{Version: 1, Tool: "cursor", Kind: KindPromptSubmit, SessionID: "s1", Prompt: "round two", At: drainTestBase + 200},
		drainEv(KindStop, "cursor", "s1", drainTestBase+300),
	)
	var ids []string
	d := &Drainer{
		Spool: sp,
		Now:   drainFixedNow(drainTestBase + 400),
		Auth:  func() (string, string, bool) { return "http://x", "tok", true },
		Upload: func(ctx context.Context, host, token string, tr *transcript.UnifiedTranscript) error {
			ids = append(ids, tr.ID)
			return nil
		},
	}
	uploaded, err := d.Drain(context.Background())
	if err != nil || uploaded != 2 {
		t.Fatalf("Drain = (%d, %v), want (2, nil)", uploaded, err)
	}
	if len(ids) != 2 || ids[0] != ids[1] {
		t.Fatalf("两轮 ID = %v, want 相同的稳定键", ids)
	}
	if n := spoolCount(t, sp); n != 0 {
		t.Errorf("spool 剩 %d 条, want 0", n)
	}
}

// T4-11 未接线 Upload：整轮报错跳过、事件保留（配置错误必须可见，不能静默丢）。
func TestDrainUnwiredUploadKeepsEvents(t *testing.T) {
	sp := Spool{Dir: t.TempDir()}
	mustAppend(t, sp, drainEv(KindPromptSubmit, "cursor", "s1", drainTestBase))
	d := &Drainer{Spool: sp}
	uploaded, err := d.Drain(context.Background())
	if err == nil || uploaded != 0 {
		t.Fatalf("Drain = (%d, %v), want (0, err)", uploaded, err)
	}
	if n := spoolCount(t, sp); n != 1 {
		t.Errorf("spool 剩 %d 条, want 1", n)
	}
}

// T4-12 DrainLoop：ctx 取消即返回（后台跑，cancel 后等它退出）。
func TestDrainLoopStopsOnCancel(t *testing.T) {
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer close(done)
		DrainLoop(ctx, &Drainer{Spool: Spool{Dir: t.TempDir()}, Quiet: true})
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("DrainLoop 没有随 ctx 退出")
	}
}

// ---- 夹具 ----

func mustAppend(t *testing.T, sp Spool, events ...Event) {
	t.Helper()
	for _, ev := range events {
		if err := sp.Append(ev); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
}

func spoolEvents(t *testing.T, sp Spool) []Event {
	t.Helper()
	events, err := sp.ReadAll()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	return events
}

func spoolCount(t *testing.T, sp Spool) int {
	t.Helper()
	return len(spoolEvents(t, sp))
}
