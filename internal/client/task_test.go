package client

// task.go 的单测：过滤参数拼装与附件上传的 multipart 形状（字段名 file/name
// 与服务端 handleAttachmentUpload 对齐）。工具面行为在 internal/mcpserver 测。

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"lumen/internal/task"
)

func TestListTasksQuery(t *testing.T) {
	var path, auth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.RequestURI(), r.Header.Get("Authorization")
		writeJSONTest(w, map[string]any{"tasks": []task.TaskSummary{}})
	}))
	defer ts.Close()
	rows, err := ListTasks(context.Background(), ts.URL, "tok", TaskListOptions{
		Project: "P1", Status: task.StatusDoing, Assignee: "me", Label: "ui", Limit: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows = %v", rows)
	}
	if path != "/api/tasks?assignee=me&label=ui&limit=30&project=P1&status=doing" {
		t.Fatalf("query = %q", path)
	}
	if auth != "Bearer tok" {
		t.Fatalf("auth = %q", auth)
	}

	// 空参数 → 裸路径。
	if _, err := ListTasks(context.Background(), ts.URL, "tok", TaskListOptions{}); err != nil {
		t.Fatal(err)
	}
	if path != "/api/tasks" {
		t.Fatalf("query = %q", path)
	}
}

func TestUploadAttachmentMultipart(t *testing.T) {
	var (
		gotName   string
		gotField  string
		gotBody   []byte
		gotHeader string
	)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tasks/T-5/attachments" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
			return
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			t.Errorf("file 字段: %v", err)
			return
		}
		defer file.Close()
		body, _ := io.ReadAll(file)
		gotField = "file"
		gotName = r.FormValue("name")
		gotBody = body
		gotHeader = header.Filename
		writeJSONTest(w, task.Attachment{ID: "a1", TaskID: "T-5", Name: gotName, Size: int64(len(body))})
	}))
	defer ts.Close()
	att, err := UploadAttachment(context.Background(), ts.URL, "tok", "T-5", "report.md", []byte("# hi"))
	if err != nil {
		t.Fatal(err)
	}
	if gotField != "file" || gotName != "report.md" || gotHeader != "report.md" || string(gotBody) != "# hi" {
		t.Fatalf("multipart 不对：field=%s name=%s filename=%s body=%q", gotField, gotName, gotHeader, gotBody)
	}
	if att.ID != "a1" || att.Size != 4 {
		t.Fatalf("响应 = %+v", att)
	}
}

func writeJSONTest(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
