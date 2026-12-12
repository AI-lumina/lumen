package watcher

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/transcript/claudecode"
	"lumen/internal/transcript/codex"
)

// countReader 数一共读了多少字节。
type countReader struct {
	r io.Reader
	n int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// 转换与 commit 回读共用同一遍读取：文件只被读一次（原先上传之后要为找 commit
// 再把整个文件读一遍），两边的产出与各自单独跑一致。
func TestConvertStreamReadsSourceOnce(t *testing.T) {
	lines := []string{
		`{"uuid":"u1","type":"user","timestamp":"2026-11-19T10:00:00Z","cwd":"C:/work/repo","message":{"role":"user","content":"please commit"}}`,
		`{"uuid":"u2","type":"assistant","timestamp":"2026-11-19T10:00:01Z","message":{"role":"assistant","model":"claude-x","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"git commit -m 'feat: x'"}}]}}`,
		`{"uuid":"u3","type":"user","timestamp":"2026-11-19T10:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"[main abc1234] feat: x\n 1 file changed"}]}}`,
	}
	data := []byte(strings.Join(lines, "\n") + "\n")

	cr := &countReader{r: bytes.NewReader(data)}
	res, commits, err := convertStream(cr,
		claudecode.NewStreamConverter(claudecode.Options{}),
		&claudeCommitScanner{pending: make(map[string]bool)})
	if err != nil {
		t.Fatal(err)
	}
	if cr.n != int64(len(data)) {
		t.Fatalf("read %d bytes for a %d-byte source: it must be read exactly once", cr.n, len(data))
	}
	if res.Transcript.MessageCount != 2 { // 用户消息 + 工具调用（tool_result 是工具调用的 Output）
		t.Fatalf("messages = %d, want 2", res.Transcript.MessageCount)
	}
	if len(commits) != 1 || commits[0].Sha != "abc1234" || commits[0].Title != "feat: x" {
		t.Fatalf("commits = %+v, want one commit abc1234 'feat: x'", commits)
	}

	// 与整份读进来再转换的结果逐字节相同。
	whole, err := claudecode.Convert(data, claudecode.Options{})
	if err != nil {
		t.Fatal(err)
	}
	streamJSON, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	wholeJSON, err := json.Marshal(whole)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(streamJSON, wholeJSON) {
		t.Fatal("streamed conversion differs from a whole-buffer conversion")
	}
}

// Codex 多段线程走流式读取：段之间补换行、.zst 边读边解压，转换与 commit 配对
// 跨段成立——以前是把整个线程拼成一份大缓冲。
func TestConvertStreamCodexSegments(t *testing.T) {
	dir := t.TempDir()
	a := writeTestFile(t, filepath.Join(dir, "a.jsonl"), // 没有结尾换行
		`{"timestamp":"2026-11-19T10:00:00Z","type":"session_meta","payload":{"id":"s-stream","cwd":"C:/work/repo"}}`+"\n"+
			`{"timestamp":"2026-11-19T10:00:01Z","type":"response_item","payload":{"type":"function_call","call_id":"c9","arguments":"{\"cmd\":\"git commit -m 'feat: stream'\"}"}}`)
	b := writeTestFile(t, filepath.Join(dir, "b.jsonl"),
		`{"timestamp":"2026-11-19T10:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c9","output":"[main beef123] feat: stream"}}`+"\n")

	r, err := OpenCodexSegments([]string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	cr := &countReader{r: r}
	defer r.Close()
	res, commits, err := convertStream(cr,
		codex.NewStreamConverter(codex.Options{}),
		&codexCommitScanner{pending: make(map[string]bool)})
	if err != nil {
		t.Fatal(err)
	}
	fiA, _ := os.Stat(a)
	fiB, _ := os.Stat(b)
	if cr.n != fiA.Size()+fiB.Size()+1 { // 两段都读完，外加中间补的一个换行
		t.Fatalf("read %d bytes, want %d (both segments, read exactly once, plus one inserted newline)",
			cr.n, fiA.Size()+fiB.Size()+1)
	}
	if res.Transcript.ID != "s-stream" || res.Transcript.MessageCount != 1 {
		t.Fatalf("unexpected transcript: id=%q messages=%d", res.Transcript.ID, res.Transcript.MessageCount)
	}
	if len(commits) != 1 || commits[0].Sha != "beef123" {
		t.Fatalf("commits = %+v, want beef123 from the second segment", commits)
	}

	// 缺失的段：读到那里才报错，不能静默返回半截。
	r2, _ := OpenCodexSegments([]string{a, filepath.Join(dir, "nope.jsonl")})
	if _, _, err := convertStream(&countReader{r: r2},
		codex.NewStreamConverter(codex.Options{}),
		&codexCommitScanner{pending: make(map[string]bool)}); err == nil {
		t.Fatal("missing segment: want an error")
	}
}
