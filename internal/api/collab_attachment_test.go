package api

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"testing"

	"lumen/internal/redact"
	"lumen/internal/task"
)

// upload 以 user 的身份给任务上传一个文件，返回状态码与响应体。
// displayName 非空时放进表单字段 name——网页上传走这条路，不受文件名编码的影响。
func (f *collabFixture) upload(t *testing.T, user, taskID, filename, contentType, displayName string, content []byte) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if displayName != "" {
		if err := mw.WriteField("name", displayName); err != nil {
			t.Fatal(err)
		}
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+filename+`"`)
	h.Set("Content-Type", contentType)
	part, err := mw.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	mw.Close()
	req, err := http.NewRequest("POST", f.ts.URL+"/api/tasks/"+taskID+"/attachments", &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+f.tokens[user])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, b
}

// uploadOK 上传并断言 201，把响应解码进 out。
func (f *collabFixture) uploadOK(t *testing.T, user, taskID, filename, contentType, displayName string, content []byte, out any) {
	t.Helper()
	code, raw := f.upload(t, user, taskID, filename, contentType, displayName, content)
	if code != 201 {
		t.Fatalf("upload %s as %s: status %d, body %s", filename, user, code, raw)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("upload %s: bad json: %v\n%s", filename, err, raw)
	}
}

// getRaw 发 GET 并返回整个响应（读响应头用）。
func (f *collabFixture) getRaw(t *testing.T, user, path string) *http.Response {
	t.Helper()
	req, err := http.NewRequest("GET", f.ts.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.tokens[user])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAttachmentEndpoints(t *testing.T) {
	f := newCollabFixture(t)
	tk := f.mustCreateTask(t, "带附件")

	// 干净的文本文件：收下
	var att task.Attachment
	f.uploadOK(t, "owner", tk.ID, "notes.txt", "text/plain", "", []byte("hello\n"), &att)
	first := att.ID
	if att.Name != "notes.txt" || att.MediaType != "text/plain" || att.Size != 6 ||
		att.Uploader == nil || att.Uploader.Username != "owner" {
		t.Fatalf("attachment = %+v", att)
	}
	// 下载：白名单内的文本按原类型回，但强制下载；与 blob 是同一套响应头
	resp := f.getRaw(t, "owner", "/api/attachments/"+first)
	body := readBody(t, resp)
	ct, cd := resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition")
	if resp.StatusCode != 200 || body != "hello\n" {
		t.Errorf("download = %d %q", resp.StatusCode, body)
	}
	if ct != "text/plain" {
		t.Errorf("Content-Type = %q", ct)
	}
	if want := mime.FormatMediaType("attachment", map[string]string{"filename": "notes.txt"}); cd != want {
		t.Errorf("Content-Disposition = %q, want %q", cd, want)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("nosniff header missing")
	}

	// 图片内联（界面里直接预览）；成员可以下载别人的附件
	png := []byte("\x89PNG\r\n\x1a\n")
	f.uploadOK(t, "owner", tk.ID, "pixel.png", "image/png", "", png, &att)
	resp = f.getRaw(t, "peer", "/api/attachments/"+att.ID)
	cd = resp.Header.Get("Content-Disposition")
	readBody(t, resp)
	if want := mime.FormatMediaType("inline", map[string]string{"filename": "pixel.png"}); cd != want {
		t.Errorf("image should be inline: Content-Disposition = %q, want %q", cd, want)
	}

	// 伪装成 HTML 的脚本：白名单外的类型一律 octet-stream + 强制下载
	f.uploadOK(t, "owner", tk.ID, "evil.html", "text/html", "", []byte("<script>alert(1)</script>"), &att)
	if att.MediaType != "application/octet-stream" {
		t.Errorf("media type outside the whitelist must collapse, got %q", att.MediaType)
	}
	resp = f.getRaw(t, "peer", "/api/attachments/"+att.ID)
	ct, cd = resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition")
	readBody(t, resp)
	if ct != "application/octet-stream" || !strings.HasPrefix(cd, "attachment;") {
		t.Errorf("html upload: Content-Type %q, Content-Disposition %q", ct, cd)
	}

	// 闸门：敏感文件名整文件拒绝；密钥正则按行报告，不回显内容
	code, raw := f.upload(t, "owner", tk.ID, ".env", "text/plain", "", []byte("DATABASE_URL=postgres://x\n"))
	if code != 400 || !strings.Contains(string(raw), "attachment_rejected") {
		t.Errorf("sensitive file name: %d %s", code, raw)
	}
	secret := "sk-ant-abcdefghijklmnopqrst"
	code, raw = f.upload(t, "owner", tk.ID, "notes.md", "text/markdown", "", []byte("line1\napi_key = \""+secret+"\"\n"))
	var rejected struct {
		Error  string                     `json:"error"`
		Detail redact.AttachmentRejection `json:"detail"`
	}
	if code != 400 || json.Unmarshal(raw, &rejected) != nil || rejected.Error != "attachment_rejected" {
		t.Fatalf("secret pattern: %d %s", code, raw)
	}
	if rejected.Detail.Line != 2 || strings.Contains(string(raw), secret) {
		t.Errorf("rejection = %+v, body leaks the secret: %s", rejected.Detail, raw)
	}

	// 超限：单文件上限是 10 MiB
	if code, raw = f.upload(t, "owner", tk.ID, "big.bin", "application/octet-stream", "",
		make([]byte, task.MaxAttachmentBytes+1)); code != 413 || !strings.Contains(string(raw), "body_too_large") {
		t.Errorf("oversized: %d %s", code, raw)
	}

	// 展示名走表单字段 name：路径与控制字符被清掉
	f.uploadOK(t, "owner", tk.ID, "upload.bin", "application/octet-stream", `..\..\etc\passwd`+"\x00", []byte("x"), &att)
	if att.Name != "passwd" {
		t.Errorf("cleaned name = %q", att.Name)
	}

	// 权限跟着任务走
	if code, _ = f.upload(t, "outsider", tk.ID, "x.txt", "text/plain", "", []byte("x")); code != 404 {
		t.Errorf("outsider upload: %d", code)
	}
	f.want(t, "outsider", "GET", "/api/attachments/"+first, nil, 404, "not_found")
	f.want(t, "peer", "DELETE", "/api/attachments/"+first, nil, 404, "not_found") // peer 不是上传者，也不是项目管理员
	f.want(t, "outsider", "DELETE", "/api/attachments/"+first, nil, 404, "not_found")
	f.ok(t, "owner", "DELETE", "/api/attachments/"+first, nil, nil)
	f.want(t, "owner", "GET", "/api/attachments/"+first, nil, 404, "not_found")

	// 任务进回收站后，附件跟着不可见
	var detail taskDetail
	f.ok(t, "owner", "GET", "/api/tasks/"+tk.ID, nil, &detail)
	if len(detail.Attachments) != 3 {
		t.Fatalf("attachments in detail = %+v", detail.Attachments)
	}
	f.ok(t, "owner", "DELETE", "/api/tasks/"+tk.ID, nil, nil)
	f.want(t, "owner", "GET", "/api/attachments/"+detail.Attachments[0].ID, nil, 404, "not_found")
}
