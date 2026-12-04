// task_attach 的客户端闸门（协作设计 §10.3）：路径框定 + redact.CheckAttachment
// + 上限。任务正文是别人写的，agent 会照着执行，所以这些检查不依赖模型判断。
// 客户端先过一遍，密钥不离开本机；服务端上传时再过一遍（同一份实现）。
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"lumen/internal/client"
	"lumen/internal/redact"
	"lumen/internal/task"
)

// fileResult 是逐文件的结果：一个文件被拒不影响同批其他文件（§10.3）。
type fileResult struct {
	File   string `json:"file"`
	OK     bool   `json:"ok"`
	Size   int64  `json:"size,omitempty"`
	Reason string `json:"reason,omitempty"`
	Line   int    `json:"line,omitempty"` // 0 = 按文件名整文件拒绝
}

// gatedFile 是过了本地闸门的待上传文件；idx 是它在 results 里的下标。
type gatedFile struct {
	idx  int
	name string
	data []byte
}

// taskAttach 是 task_attach 工具的实现主体。本地闸门全批先过（密钥不出本机、
// 被拒文件不上传）；上传逐文件进行，401 只对当前文件失效重读一次，已上传的
// 不重复上传。
func (sv *server) taskAttach(ctx context.Context, in taskAttachIn) (*mcp.CallToolResult, any, error) {
	if !task.ValidID(in.Task) {
		return nil, nil, fmt.Errorf("task 不合法：%q（形如 T-5）", in.Task)
	}
	if len(in.Files) == 0 {
		return nil, nil, errors.New("files 不能为空")
	}
	if len(in.Files) > task.MaxAttachments {
		return nil, nil, fmt.Errorf("一次最多上传 %d 个文件", task.MaxAttachments)
	}
	host, token, err := sv.auth()
	if err != nil {
		return nil, nil, loginGuide(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, nil, fmt.Errorf("取工作目录失败：%v", err)
	}

	// 第一遍：本地闸门（路径、大小、脱敏）。
	results := make([]fileResult, 0, len(in.Files))
	var gated []gatedFile
	total := int64(0)
	for _, f := range in.Files {
		res, gf, ok := gateOne(cwd, f, len(results), &total)
		results = append(results, res)
		if ok {
			gated = append(gated, gf)
		}
	}

	// 第二遍：逐文件上传。401 → 失效重读再试一次；仍是 401（或重读失败）则
	// 当前与余下文件按登录指引拒绝，已上传的不动。
	authDead := false
	for _, gf := range gated {
		if authDead {
			results[gf.idx].Reason = loginHint
			continue
		}
		att, err := sv.uploadWithAuth(ctx, &host, &token, in.Task, gf.name, gf.data)
		switch {
		case err == nil:
			results[gf.idx].OK = true
			results[gf.idx].Size = att.Size
		case errors.Is(err, errAuthDead):
			results[gf.idx].Reason = loginHint
			authDead = true
		default:
			results[gf.idx].Reason = "上传失败：" + err.Error()
		}
	}

	okCount := 0
	for _, r := range results {
		if r.OK {
			okCount++
		}
	}
	if okCount == 0 {
		return nil, nil, errors.New(renderAttach(in.Task, results, false))
	}
	return textResult(renderAttach(in.Task, results, true)), nil, nil
}

// errAuthDead 表示重读登录态后仍是 401：余下文件不必再试。
var errAuthDead = errors.New("mcpserver: authentication dead")

// uploadWithAuth 上传一个文件；401 时失效缓存重读登录态再试一次，仍 401 返回
// errAuthDead（文本由调用方统一给登录指引）。
func (sv *server) uploadWithAuth(ctx context.Context, host, token *string, taskID, name string, data []byte) (*task.Attachment, error) {
	for attempt := 0; ; attempt++ {
		att, err := client.UploadAttachment(ctx, *host, *token, taskID, name, data)
		if err == nil {
			return att, nil
		}
		if st, rejected := client.IsRejected(err); !rejected || st != http.StatusUnauthorized {
			return nil, normalizeErr(err)
		}
		if attempt > 0 {
			return nil, errAuthDead
		}
		sv.invalidate()
		h, t, aerr := sv.auth()
		if aerr != nil {
			return nil, errAuthDead
		}
		*host, *token = h, t
	}
}

// gateOne 对单个文件走本地闸门（路径框定、单文件与合计上限、脱敏）。ok 为
// true 时 data/name 已就绪待上传。只报原因与行号，不回显内容。
func gateOne(cwd, f string, idx int, total *int64) (fileResult, gatedFile, bool) {
	res := fileResult{File: f}
	gf := gatedFile{idx: idx}
	// 闸门 1：路径必须在进程工作目录之内（filepath.Rel 不以 .. 开头）。
	abs, err := filepath.Abs(f)
	if err != nil {
		res.Reason = "解析不了路径：" + f
		return res, gf, false
	}
	rel, err := filepath.Rel(cwd, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		res.Reason = "路径在工作目录之外（交付物必须在工作目录内）"
		return res, gf, false
	}
	// 打开与限额：Stat 先行给个友好的拒绝，读取用 LimitReader 卡死上限。
	file, err := os.Open(abs)
	if err != nil {
		res.Reason = "读不到文件：" + f
		return res, gf, false
	}
	defer file.Close()
	fi, err := file.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		res.Reason = "不是可读的普通文件：" + f
		return res, gf, false
	}
	if fi.Size() > task.MaxAttachmentBytes {
		res.Reason = fmt.Sprintf("超过单文件上限 %s", humanSize(task.MaxAttachmentBytes))
		return res, gf, false
	}
	data, err := io.ReadAll(io.LimitReader(file, task.MaxAttachmentBytes+1))
	if err != nil {
		res.Reason = "读文件失败：" + f
		return res, gf, false
	}
	if len(data) > task.MaxAttachmentBytes {
		res.Reason = fmt.Sprintf("超过单文件上限 %s", humanSize(task.MaxAttachmentBytes))
		return res, gf, false
	}
	if *total+int64(len(data)) > task.MaxAttachmentTotal {
		res.Reason = fmt.Sprintf("超过单任务附件合计上限 %s", humanSize(task.MaxAttachmentTotal))
		return res, gf, false
	}
	name := task.CleanFileName(filepath.Base(abs))
	// 闸门 2：脱敏（敏感文件名 + 密钥正则，redact.MatchFileBytes 一份实现）。
	if rej := redact.CheckAttachment(name, data); rej != nil {
		res.Reason = "已拒绝：" + rej.Reason
		res.Line = rej.Line
		return res, gf, false
	}
	gf.name, gf.data = name, data
	*total += int64(len(data)) // 占用本批的合计预算
	return res, gf, true
}

// renderAttach 汇总逐文件结果为返回文本；首行带任务标记。
func renderAttach(taskID string, results []fileResult, anyOK bool) string {
	var b strings.Builder
	if anyOK {
		ok := 0
		for _, r := range results {
			if r.OK {
				ok++
			}
		}
		b.WriteString(fmt.Sprintf("已上传 [lumen-task:%s]：%d 个成功，%d 个被拒。\n",
			taskID, ok, len(results)-ok))
	} else {
		b.WriteString(fmt.Sprintf("全部 %d 个文件都被拒绝，没有上传任何附件 [lumen-task:%s]。\n",
			len(results), taskID))
	}
	for _, r := range results {
		if r.OK {
			fmt.Fprintf(&b, "- %s：已上传（%s）\n", filepath.Base(r.File), humanSize(r.Size))
			continue
		}
		line := ""
		if r.Line > 0 {
			line = fmt.Sprintf("（第 %d 行）", r.Line)
		}
		fmt.Fprintf(&b, "- %s：%s%s\n", filepath.Base(r.File), r.Reason, line)
	}
	return strings.TrimRight(b.String(), "\n")
}
