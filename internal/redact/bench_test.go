package redact

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"lumen/internal/transcript"
)

// 脱敏热路径基准（预筛前后的对照用）：RedactString 按串长、Redact 按整份会话。
// go test ./internal/redact -run XXX -bench 'Redact' -benchmem

func benchText(n int) string {
	line := "func (s *Server) handleList(w http.ResponseWriter, r *http.Request) { rows, err := s.DB.List(userID) }\n"
	var b strings.Builder
	for b.Len() < n {
		b.WriteString(line)
	}
	return b.String()[:n]
}

func BenchmarkRedactString(b *testing.B) {
	for _, n := range []int{16, 128, 1024, 8192, 65536} {
		s := benchText(n)
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.SetBytes(int64(n))
			for i := 0; i < b.N; i++ {
				RedactString(s)
			}
		})
	}
}

// BenchmarkRedactStringHit：串里带一个命中（真的要走替换路径）。
func BenchmarkRedactStringHit(b *testing.B) {
	s := "export TOKEN=ghp_16C7e42F292c6912E7710c838347Ae178B4a\n" + benchText(4096)
	b.SetBytes(int64(len(s)))
	for i := 0; i < b.N; i++ {
		RedactString(s)
	}
}

func BenchmarkContainsSecret(b *testing.B) {
	s := benchText(8192)
	b.SetBytes(int64(len(s)))
	for i := 0; i < b.N; i++ {
		ContainsSecret(s)
	}
}

// synthTranscript 合成文本为主的会话：每三条消息 = 1KB 正文 + 工具入参 + 4KB 工具输出，
// 入参与输出是合法 JSON（与转换器的产出一致）。
func synthTranscript(n int) *transcript.UnifiedTranscript {
	tr := &transcript.UnifiedTranscript{}
	for i := 0; i < n; i++ {
		text := "I will update the handler in the server package. Here is the plan.\n" + benchText(1000)
		input, _ := json.Marshal(map[string]string{
			"file_path":  "internal/api/read_handlers.go",
			"old_string": benchText(400),
			"new_string": benchText(500),
		})
		output, _ := json.Marshal(map[string]any{
			"stdout":      benchText(3900),
			"stderr":      "",
			"interrupted": false,
		})
		tool := "Edit"
		if i%3 == 0 {
			tool = "Bash"
		}
		tr.Messages = append(tr.Messages,
			transcript.Message{Type: transcript.MsgAgent, Text: text},
			transcript.Message{Type: transcript.MsgToolCall, ToolName: &tool, Input: input, Output: output},
		)
	}
	return tr
}

func BenchmarkRedactSynthetic(b *testing.B) {
	tr := synthTranscript(100) // ≈ 600KB 的字符串内容
	n := 0
	for _, m := range tr.Messages {
		n += len(m.Text) + len(m.Input) + len(m.Output)
	}
	b.SetBytes(int64(n))
	for i := 0; i < b.N; i++ {
		out := *tr
		out.Messages = append([]transcript.Message(nil), tr.Messages...)
		Redact(&out)
	}
}
