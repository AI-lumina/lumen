package claudecode

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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

func claudeTestdata(t *testing.T) map[string][]byte {
	t.Helper()
	names, err := filepath.Glob(filepath.Join("..", "testdata", "*.jsonl"))
	if err != nil || len(names) == 0 {
		t.Fatalf("no testdata: %v", err)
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

// 流式转换与「整份读进来再转」的结果逐字节相同（仓库里全部样本都过一遍）。
func TestConvertReaderMatchesConvert(t *testing.T) {
	for name, data := range claudeTestdata(t) {
		want := marshalResult(Convert(data, Options{}))
		got := marshalResult(ConvertReader(bytes.NewReader(data), Options{}))
		if got != want {
			t.Errorf("%s: ConvertReader differs from Convert", name)
		}
	}
}

// 流式转换不保留任何指向输入行的引用：每行处理完立刻把行里的字节抹掉，结果
// 必须不受影响。记录要留到读完整份文件（排序去重），所以留下来的只能是解码
// 器拷贝出来的字段。
func TestStreamConverterDoesNotRetainInput(t *testing.T) {
	for name, data := range claudeTestdata(t) {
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
