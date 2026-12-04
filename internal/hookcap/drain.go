package hookcap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"time"

	"lumen/internal/redact"
	"lumen/internal/transcript"
)

// SessionIdle 是会话静默落定阈值（设计 §9）：一个 (tool, sessionId) 会话的
// 最后一个事件距今超过它，就按落定处理——不等 stop / session_end。
const SessionIdle = 10 * time.Minute

// DrainEvery 是 drain 循环的轮询间隔（设计 §4：watcher 进程内每 5s 一轮）。
const DrainEvery = 5 * time.Second

// SessionTranscriptID 是 hook 会话的稳定幂等键（任务 Task 4 裁决，取代设计 §9
// 的「内容哈希」方案）：ID = "hook-" + sha256(tool \0 sessionID) 前 16 字节的
// 十六进制。同一会话的每一轮合成得到同一个 ID——上传失败重试、Consume 失败
// 重传，服务端 ingest 都按 (user, transcript_id) + sha256 三态幂等收敛，不会
// 产生重复行；同会话下一轮有新事件时按 "updated" 刷新同一行。
func SessionTranscriptID(tool, sessionID string) string {
	sum := sha256.Sum256([]byte(tool + "\x00" + sessionID))
	return "hook-" + hex.EncodeToString(sum[:16])
}

// sessionKey 是 drain 的聚合键：(tool, sessionId)。
func sessionKey(ev Event) string { return ev.Tool + "\x00" + ev.SessionID }

// atTime 把事件毫秒时间转成 time.Time。
func atTime(at int64) time.Time { return time.UnixMilli(at) }

// Settled 是 Synthesize 的一次落定产物。Transcript 为 nil 表示该会话（或该批
// 事件）没有可合成的内容——事件照常消费丢弃，不产出会话。
type Settled struct {
	Tool      string
	SessionID string
	// Transcript 合成稿；nil = 无内容（空轮次）或工具由 watcher 文件采集拥有
	// 真相（Synth:false，事件只消费）。Events 是本轮要消费掉的全部事件。
	Transcript *transcript.UnifiedTranscript
	Events     []Event
}

// Synthesizer 把 spool 事件聚合落定为合成稿（设计 §9）。Now 可注入时钟：
// 静默落定按 Now-最后事件时间判定，测试据此造「过了 10 分钟」。
type Synthesizer struct {
	Now func() time.Time // nil = time.Now
}

func (s *Synthesizer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// accum 是一个 (tool, sessionId) 会话的进行中聚合。events 里事件的 At 单调
// （ReadAll 按 At 稳定排序后才进来）。
type accum struct {
	tool      string
	sessionID string
	firstAt   int64
	cwd       string
	messages  []transcript.Message
	userCount int
	toolCount int
	tokens    int64
	events    []Event
}

func (a *accum) lastAt() int64 { return a.events[len(a.events)-1].At }

// Synthesize 聚合并落定。events 须已按 At 排序去重（Spool.ReadAll 的输出即满足）。
//
// 落定规则（设计 §9 + Task 4 裁决）：
//   - stop / session_end 落定当前轮次（stop 的 Tail 非空时追加一条 MsgAgent），
//     产出合成稿并重置该会话的累积——同一会话可以接连落定多轮；
//   - 最后一个事件距今（Now）超过 SessionIdle 的会话静默落定；
//   - prompt_submit 追加一条 MsgUser（Prompt 为空时不追加消息，事件仍计活动）；
//   - tool_use 只增加 ToolCount，不生成消息；
//   - Synth:false 的工具（claude/codex/zcode，watcher 文件采集拥有真相）与
//     描述表之外的未知工具：事件只消费不合成，凑成一个无合成稿的 Settled。
func (s *Synthesizer) Synthesize(events []Event) []Settled {
	var (
		out     []Settled
		dropped []Event // Synth:false / 未知工具：只消费
		accs    = map[string]*accum{}
		order   []string // 首见顺序，保证输出与静默扫描稳定
	)
	for _, ev := range events {
		spec, ok := Get(ev.Tool)
		if !ok || !spec.Synth {
			dropped = append(dropped, ev)
			continue
		}
		k := sessionKey(ev)
		a := accs[k]
		if a == nil {
			a = &accum{tool: ev.Tool, sessionID: ev.SessionID, firstAt: ev.At}
			accs[k] = a
			order = append(order, k)
		}
		a.events = append(a.events, ev)
		if a.cwd == "" && ev.Cwd != "" {
			a.cwd = ev.Cwd
		}
		if ev.Tokens != nil {
			a.tokens += int64(*ev.Tokens)
		}
		switch ev.Kind {
		case KindPromptSubmit:
			if ev.Prompt != "" {
				ts := atTime(ev.At)
				a.messages = append(a.messages, transcript.Message{
					Type: transcript.MsgUser, Text: ev.Prompt, Timestamp: &ts,
				})
				a.userCount++
			}
		case KindToolUse:
			a.toolCount++
		case KindStop, KindSessionEnd:
			if ev.Tail != "" {
				ts := atTime(ev.At)
				a.messages = append(a.messages, transcript.Message{
					Type: transcript.MsgAgent, Text: ev.Tail, Timestamp: &ts,
				})
			}
			out = append(out, a.finish()) // 落定一轮，重置累积（会话本身继续）
			delete(accs, k)
		}
	}
	// 静默落定：按首见顺序扫描仍在累积的会话。会话可能有多个（stop 落定后
	// 又攒出第二轮），逐个判定。
	for _, k := range order {
		a, ok := accs[k]
		if !ok {
			continue
		}
		if s.now().Sub(atTime(a.lastAt())) >= SessionIdle {
			out = append(out, a.finish())
			delete(accs, k)
		}
	}
	if len(dropped) > 0 {
		out = append(out, Settled{Events: dropped})
	}
	return out
}

// finish 落定当前累积为 Settled。整轮没有任何消息且没有任何工具使用（例如只有
// session_start）时不合成稿——空会话没有上传价值，事件直接消费丢弃。
func (a *accum) finish() Settled {
	st := Settled{Tool: a.tool, SessionID: a.sessionID, Events: a.events}
	if len(a.messages) == 0 && a.toolCount == 0 {
		return st
	}
	tr := &transcript.UnifiedTranscript{
		V:            1,
		ID:           SessionTranscriptID(a.tool, a.sessionID),
		Source:       transcript.Source("hook-" + a.tool),
		Timestamp:    atTime(a.firstAt),
		MessageCount: len(a.messages),
		UserMsgCount: a.userCount,
		ToolCount:    a.toolCount,
		TokenUsage:   transcript.TokenUsage{TotalTokens: a.tokens},
		Messages:     a.messages,
	}
	if a.cwd != "" {
		cwd := a.cwd
		tr.Cwd = &cwd
	}
	st.Transcript = tr
	return st
}

// Drainer 是 drain 的一轮管线（设计 §9）：读 spool → 聚合落定 → 脱敏 → 上传 →
// 消费已上传事件。依赖全部经字段注入（生产由 cmd_watch 接线：Auth 走
// client.LoadAuth，Upload 走 watcher.Upload 且 blob 恒 nil），测试注入假实现。
type Drainer struct {
	Spool Spool
	Now   func() time.Time // nil = time.Now（透传给 Synthesizer）
	// Auth 返回当前登录态；ok=false = 未登录，整轮静默跳过（不消费事件）。
	Auth func() (host, token string, ok bool)
	// Upload 上传一稿（生产 = watcher.Upload(ctx, host, token, tr, nil)）。
	// nil = 未接线：整轮报错跳过，事件保留。
	Upload func(ctx context.Context, host, token string, tr *transcript.UnifiedTranscript) error
	Quiet  bool // 静默进度输出（照抄 watcher/library 的纪律；错误仍输出）
}

// Drain 跑一轮。返回本轮成功上传的会话数。轮级错误（读 spool、消费 spool、
// 未接线）从 err 返回；单个会话上传失败只记日志、事件保留到下一轮，不算轮级
// 失败。全部成功（或无内容）的会话事件经 Consume 移除；Consume 失败时上传已
// 完成、事件留下轮重传——稳定 ID + 服务端 sha256 幂等保证重传是无害短路的。
func (d *Drainer) Drain(ctx context.Context) (uploaded int, err error) {
	events, err := d.Spool.ReadAll()
	if err != nil {
		return 0, fmt.Errorf("read spool: %w", err)
	}
	if len(events) == 0 {
		return 0, nil
	}
	if d.Upload == nil {
		return 0, errors.New("upload not wired (Drainer.Upload is nil), events kept")
	}
	host, token, ok := d.auth()
	if !ok {
		d.infof("not logged in, skipping %d spool event(s)", len(events))
		return 0, nil
	}

	syn := Synthesizer{Now: d.Now}
	consumed := map[string]bool{}
	for _, st := range syn.Synthesize(events) {
		if st.Transcript == nil {
			// 空轮次或 Synth:false 工具：没有产出，事件直接消费。
			for _, ev := range st.Events {
				consumed[ev.key()] = true
			}
			continue
		}
		if ctx.Err() != nil {
			return uploaded, nil // 取消中：本轮就此打住，事件整体留下轮
		}
		redact.Redact(st.Transcript)
		if err := d.Upload(ctx, host, token, st.Transcript); err != nil {
			d.errorf("upload %s session %s (%d event(s) kept for retry): %v",
				st.Transcript.Source, st.SessionID, len(st.Events), err)
			continue
		}
		d.infof("uploaded %s id=%s (%d messages, %d tool calls)",
			st.Transcript.Source, st.Transcript.ID, st.Transcript.MessageCount, st.Transcript.ToolCount)
		uploaded++
		for _, ev := range st.Events {
			consumed[ev.key()] = true
		}
	}
	if len(consumed) == 0 {
		return uploaded, nil // 全部失败或全部未落定：不动 spool
	}
	if err := d.Spool.Consume(func(ev Event) bool { return !consumed[ev.key()] }); err != nil {
		return uploaded, fmt.Errorf("consume spool: %w", err)
	}
	return uploaded, nil
}

func (d *Drainer) auth() (host, token string, ok bool) {
	if d.Auth == nil {
		return "", "", false
	}
	return d.Auth()
}

func (d *Drainer) infof(format string, args ...any) {
	if d.Quiet {
		return
	}
	log.Printf("[hookdrain] "+format, args...)
}

// errorf 输出错误日志，任何模式都输出。
func (d *Drainer) errorf(format string, args ...any) {
	log.Printf("[hookdrain] "+format, args...)
}

// DrainLoop 是 drain 循环（设计 §4/§9）：立即一轮，之后每 DrainEvery 一轮，
// ctx 取消即返回。立即首轮是有意的：watcher --once（冒烟脚本 spec §12 的驱动
// 方式）里主循环只活几秒，事件若在 watcher 启动前已入 spool，首轮必须马上
// 消化掉。任何一轮失败只记日志（ShareLoop 同款纪律），不拖累采集。
func DrainLoop(ctx context.Context, d *Drainer) {
	if d == nil {
		return
	}
	ticker := time.NewTicker(DrainEvery)
	defer ticker.Stop()
	d.round(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.round(ctx)
		}
	}
}

func (d *Drainer) round(ctx context.Context) {
	uploaded, err := d.Drain(ctx)
	if err != nil {
		d.errorf("round failed: %v", err)
		return
	}
	if uploaded > 0 {
		d.infof("round done: %d session(s) uploaded", uploaded)
	}
}
