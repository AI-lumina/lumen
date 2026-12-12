package codex

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/transcript"
)

// marshalResult 把转换结果整体序列化（会话 + blob），用来逐字节比较两次转换。
func marshalResult(res *transcript.ConversionResult, err error) string {
	if err != nil {
		return "err: " + err.Error()
	}
	b, merr := json.Marshal(struct {
		Tr    *transcript.UnifiedTranscript `json:"tr"`
		Blobs map[string][]byte             `json:"blobs"`
	}{res.Transcript, res.Blobs})
	if merr != nil {
		return "marshal error: " + merr.Error()
	}
	return string(b)
}

func codexTestdata(t *testing.T) map[string][]byte {
	t.Helper()
	names, err := filepath.Glob(filepath.Join("..", "testdata", "codex-*.jsonl"))
	if err != nil || len(names) == 0 {
		t.Fatalf("no codex testdata: %v", err)
	}
	out := map[string][]byte{}
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(n)] = b
	}
	return out
}

// 流式转换与「整份读进来再转」的结果逐字节相同。
func TestConvertReaderMatchesConvert(t *testing.T) {
	for name, data := range codexTestdata(t) {
		want := marshalResult(Convert(data, Options{}))
		got := marshalResult(ConvertReader(bytes.NewReader(data), Options{}))
		if got != want {
			t.Errorf("%s: ConvertReader differs from Convert", name)
		}
	}
}

// 流式转换不保留任何指向输入行的引用：每行处理完立刻把行里的字节抹掉，结果
// 必须不受影响。留着引用的话（比如把 payload 原样塞进消息），抹掉之后序列化
// 出来的内容就会变。
func TestStreamConverterDoesNotRetainInput(t *testing.T) {
	for name, data := range codexTestdata(t) {
		want := marshalResult(Convert(data, Options{}))
		scratch := append([]byte(nil), data...)
		c := NewStreamConverter(Options{})
		for line := range bytes.SplitSeq(scratch, []byte("\n")) {
			c.Feed(line)
			for i := range line {
				line[i] = 'x'
			}
		}
		if got := marshalResult(c.Finish()); got != want {
			t.Errorf("%s: the converter keeps a reference into its input", name)
		}
	}
}

// rawRef 必须是输入里的那段字节本身（不拷贝）。encoding/json 日后若改成给
// UnmarshalJSON 传一份临时拷贝，这里会先叫起来——那意味着 rawRef 指向的内存在
// 返回后就失效了，得改回拷贝的 json.RawMessage。
func TestRawRefAliasesInput(t *testing.T) {
	data := []byte(`{"timestamp":"2026-01-01T00:00:00Z","type":"x","payload":{"a":1}}`)
	var ev event
	if err := json.Unmarshal(data, &ev); err != nil {
		t.Fatal(err)
	}
	want := `{"a":1}`
	if string(ev.Payload) != want {
		t.Fatalf("payload = %q, want %q", ev.Payload, want)
	}
	at := bytes.Index(data, []byte(want))
	if at < 0 || &ev.Payload[0] != &data[at] {
		t.Fatalf("rawRef no longer aliases the input buffer (offset %d)", at)
	}
}

// 逐行喂入的切分与按 "\n" 切分等价：空行、坏行、没有结尾换行都跳过或照常处理。
func TestStreamConverterSkipsBadLines(t *testing.T) {
	lines := []string{
		`{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"id":"s1","cwd":"C:/w"}}`,
		``,
		`not json`,
		`{"type":"response_item","payload":"a string, not an object"}`,
		`{"timestamp":"2026-01-01T00:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}}`,
	}
	res, err := Convert([]byte(strings.Join(lines, "\n")+"\n"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Transcript.ID != "s1" || len(res.Transcript.Messages) != 1 || res.Transcript.Messages[0].Text != "hi" {
		t.Fatalf("unexpected transcript: %+v", res.Transcript)
	}
	// 没有 payload 可用的行：只有坏行时等于没有记录。
	if _, err := Convert([]byte("not json\n\n"), Options{}); err != ErrNoRecords {
		t.Fatalf("err = %v, want ErrNoRecords", err)
	}
}

// 去重键改成结构体之后语义不变：同一条消息重复出现只留一份，正文相同但时间戳
// 不同的照常保留。
func TestStreamConverterDedupe(t *testing.T) {
	msg := func(ts, text string) string {
		return `{"timestamp":"` + ts + `","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"` + text + `"}]}}`
	}
	data := strings.Join([]string{
		msg("2026-01-01T00:00:00Z", "same"), msg("2026-01-01T00:00:00Z", "same"),
		msg("2026-01-01T00:00:05Z", "same"), msg("2026-01-01T00:00:05Z", "other"),
	}, "\n")
	res, err := Convert([]byte(data), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Transcript.MessageCount != 3 {
		t.Fatalf("message count = %d, want 3 (duplicate dropped, distinct kept)", res.Transcript.MessageCount)
	}
}
