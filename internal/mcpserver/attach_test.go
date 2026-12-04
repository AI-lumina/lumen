package mcpserver

// task_attach 的闸门测试（§17 T11 的 mcpserver 一半）：路径逃逸、敏感文件名、
// 密钥正则（必命中样例）、大小上限、逐文件结果与混合批次。

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"lumen/internal/task"
)

func writeTestFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// attachAPI 是收附件的假服务端：记录每次上传的展示名与内容；failFirst 让第一次
// 请求回 401（验证已传的不重复、重读后继续）。
type attachAPI struct {
	mu        sync.Mutex
	names     []string
	bodies    [][]byte
	failFirst bool
	reqs      int
}

func (a *attachAPI) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/tasks/T-5/attachments", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.reqs++
		if a.failFirst && a.reqs == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			writeJSON(w, 400, map[string]string{"error": "bad_multipart"})
			return
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": "no_file"})
			return
		}
		defer file.Close()
		var buf bytes.Buffer
		if _, err := io.Copy(&buf, file); err != nil {
			writeJSON(w, 400, map[string]string{"error": "read"})
			return
		}
		name := r.FormValue("name")
		a.names = append(a.names, name)
		a.bodies = append(a.bodies, buf.Bytes())
		writeJSON(w, 201, task.Attachment{ID: "a1", TaskID: "T-5", Name: name, Size: int64(buf.Len())})
	})
	return mux
}

func TestTaskAttachGates(t *testing.T) {
	td := t.TempDir()
	t.Chdir(td)
	writeTestFile(t, td, "report.md", "# 报告\n正文")
	writeTestFile(t, td, "notes.env", "api_key = \"sk-ant-abcdefghijklmnopqrst\"")
	writeTestFile(t, td, ".env", "A=1") // 精确名命中敏感文件规则
	writeTestFile(t, td, filepath.Join("..", "escape.txt"), "outside")
	// 大文件：10 MiB + 1
	big := filepath.Join(td, "big.bin")
	if err := os.WriteFile(big, make([]byte, task.MaxAttachmentBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	api := &attachAPI{}
	h := newHarness(t, api.handler())

	// 全部被拒：IsError，且逐文件给出原因；密钥内容绝不回显。
	args := map[string]any{"task": "T-5", "files": []string{
		"notes.env",     // 密钥正则命中（第 1 行）
		"../escape.txt", // 路径逃逸
		big,             // 超单文件上限
		"missing.txt",   // 读不到
	}}
	out := errText(t, h.call(t, "task_attach", args))
	if !strings.Contains(out, "全部 4 个文件都被拒绝") || !strings.Contains(out, "[lumen-task:T-5]") {
		t.Fatalf("全拒文本不对：\n%s", out)
	}
	if !strings.Contains(out, "notes.env：已拒绝：第 1 行命中密钥规则（第 1 行）") {
		t.Fatalf("密钥命中行号缺失：\n%s", out)
	}
	if !strings.Contains(out, "escape.txt：路径在工作目录之外") {
		t.Fatalf("路径逃逸原因缺失：\n%s", out)
	}
	if !strings.Contains(out, "big.bin：超过单文件上限") {
		t.Fatalf("大小上限原因缺失：\n%s", out)
	}
	if strings.Contains(out, "sk-ant") {
		t.Fatalf("密钥值被回显：\n%s", out)
	}
	if len(api.names) != 0 {
		t.Fatalf("被拒文件不应上传，实际传了 %v", api.names)
	}

	// 敏感文件名：.env 命中（Line=0，无行号括号）。
	out = errText(t, h.call(t, "task_attach", map[string]any{"task": "T-5", "files": []string{".env"}}))
	if !strings.Contains(out, "敏感文件名：.env") || strings.Contains(out, "（第") {
		t.Fatalf("敏感文件名拒绝文本不对：\n%s", out)
	}

	// 混合批次：一个成功一个被拒，其余照常。
	out = okText(t, h.call(t, "task_attach", map[string]any{"task": "T-5", "files": []string{"report.md", "notes.env"}}))
	if !strings.Contains(out, "已上传 [lumen-task:T-5]：1 个成功，1 个被拒") ||
		!strings.Contains(out, "report.md：已上传") {
		t.Fatalf("混合批次文本不对：\n%s", out)
	}
	if len(api.names) != 1 || api.names[0] != "report.md" || string(api.bodies[0]) != "# 报告\n正文" {
		t.Fatalf("上传内容不对：%v", api.names)
	}

	// 工作目录本身不是普通文件。
	out = errText(t, h.call(t, "task_attach", map[string]any{"task": "T-5", "files": []string{"."}}))
	if !strings.Contains(out, "不是可读的普通文件") {
		t.Fatalf("目录拒绝文本不对：\n%s", out)
	}

	// 非法入参：缺 files 被 SDK 的入参校验拦下；空数组由处理函数拦下。
	if s := errText(t, h.call(t, "task_attach", map[string]any{"task": "T-5"})); !strings.Contains(s, "files") {
		t.Fatalf("缺 files 校验不对：\n%s", s)
	}
	if s := errText(t, h.call(t, "task_attach", map[string]any{"task": "T-5", "files": []string{}})); !strings.Contains(s, "files 不能为空") {
		t.Fatalf("空 files 校验不对：\n%s", s)
	}
}

func TestTaskAttachUnauthorizedMidBatch(t *testing.T) {
	td := t.TempDir()
	t.Chdir(td)
	writeTestFile(t, td, "a.txt", "A")
	writeTestFile(t, td, "b.txt", "B")
	api := &attachAPI{failFirst: true}
	h := newHarness(t, api.handler())
	out := okText(t, h.call(t, "task_attach", map[string]any{
		"task": "T-5", "files": []string{"a.txt", "b.txt"},
	}))
	// 首传 401 → 失效重读重试 → 成功（failFirst 只拦第一次请求）。
	if !strings.Contains(out, "已上传 [lumen-task:T-5]：2 个成功") {
		t.Fatalf("401 重试后应全部成功：\n%s", out)
	}
	if api.reqs != 3 { // a 两次（401+成功）、b 一次
		t.Fatalf("请求数 = %d, want 3", api.reqs)
	}
}

// TestTaskAttachPathAbsoluteInside 绝对路径但仍在工作目录内：允许。
func TestTaskAttachPathAbsoluteInside(t *testing.T) {
	td := t.TempDir()
	t.Chdir(td)
	p := writeTestFile(t, td, "in.txt", "ok")
	api := &attachAPI{}
	h := newHarness(t, api.handler())
	out := okText(t, h.call(t, "task_attach", map[string]any{"task": "T-5", "files": []string{p}}))
	if !strings.Contains(out, "in.txt：已上传") {
		t.Fatalf("工作目录内的绝对路径应放行：\n%s", out)
	}
}

// TestGateOneTotalAccumulates 验证合计预算的累加：预算只剩 1 字节时，2 字节
// 文件被拒、1 字节文件放行且预算归零。（上限常量 50 MiB 太大，直接以
// gateOne 的累加器行为为准。）
func TestGateOneTotalAccumulates(t *testing.T) {
	td := t.TempDir()
	t.Chdir(td)
	p := writeTestFile(t, td, "x.txt", "data") // 4 字节
	total := int64(task.MaxAttachmentTotal) - 1
	res, _, ok := gateOne(td, p, 0, &total)
	if ok {
		t.Fatalf("超合计预算应被拒：%+v", res)
	}
	if !strings.Contains(res.Reason, "合计上限") {
		t.Fatalf("原因不对：%s", res.Reason)
	}
	small := writeTestFile(t, td, "s.txt", "x") // 1 字节
	total = int64(task.MaxAttachmentTotal) - 1
	if _, _, ok = gateOne(td, small, 0, &total); !ok {
		t.Fatalf("预算内的文件应放行")
	}
	if total != int64(task.MaxAttachmentTotal) {
		t.Fatalf("total 应累加到上限，got %d", total)
	}
}
