package uiconsole

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"lumen/internal/pull"
)

// 会话同步的本机端点（设计 2026-12-10-session-pull-design.md §6）：实现全部经 Opts
// 注入（与 `lumen pull` 同一条链），这里只测端点自己的事——登录态、参数、错误码到
// HTTP 状态的映射、未注入时的口径、方法匹配。
func TestPullEndpoints(t *testing.T) {
	f := newFixture(t)
	var seenHost, seenToken string
	f.start(t, func(o *Opts) {
		o.PullPreview = func(ctx context.Context, host, token, id string) (*pull.Preview, error) {
			seenHost, seenToken = host, token
			if id == "" {
				return nil, &pull.Error{Status: http.StatusBadRequest, Code: pull.CodeBadRequest, Message: "缺少会话 id"}
			}
			return &pull.Preview{Supported: true, Source: "codex",
				Suggestions: []pull.Suggestion{{Cwd: `C:\work\demo`, Reason: "same-repo"}}, Images: 2}, nil
		}
		o.PullCodex = func(ctx context.Context, host, token, id, cwd string) (*pull.Result, error) {
			switch cwd {
			case "missing":
				return nil, &pull.Error{Status: http.StatusBadRequest, Code: pull.CodeDirNotFound, Message: "目录不存在：missing"}
			case "boom":
				return nil, errors.New("disk on fire")
			}
			return &pull.Result{ThreadID: "t-1", Path: `C:\c\s\rollout-x.jsonl`, Cwd: cwd,
				ResumeCommand: "codex resume t-1", Notes: []string{}, SyncedAt: "2026-12-10T12:00:00+08:00"}, nil
		}
	})

	// 未登录 → 401（两个端点都是）。
	if code, _, _ := f.do(t, http.MethodGet, "/api/pull/preview?transcriptId=row-1", nil, true); code != http.StatusUnauthorized {
		t.Fatalf("未登录的 preview = %d，期望 401", code)
	}
	if code, _, _ := f.do(t, http.MethodPost, "/api/pull", map[string]string{"transcriptId": "row-1", "cwd": `C:\work`}, true); code != http.StatusUnauthorized {
		t.Fatalf("未登录的 pull = %d，期望 401", code)
	}
	f.authErr = nil

	code, m := pullJSON(t, f, http.MethodGet, "/api/pull/preview?transcriptId=row-1", nil)
	if code != http.StatusOK || m["supported"] != true || m["images"] != float64(2) {
		t.Fatalf("preview = %d %v", code, m)
	}
	if suggestions, _ := m["suggestions"].([]any); len(suggestions) != 1 || suggestions[0].(map[string]any)["reason"] != "same-repo" {
		t.Fatalf("suggestions = %v", m["suggestions"])
	}
	if seenHost != f.serverURL || seenToken != "tok-xxxxxxxx" {
		t.Fatalf("登录态没传进去：host=%q token=%q", seenHost, seenToken)
	}

	code, m = pullJSON(t, f, http.MethodGet, "/api/pull/preview", nil) // 缺 id：实现层报 400，带人话
	if code != http.StatusBadRequest || m["error"] != pull.CodeBadRequest || m["message"] != "缺少会话 id" {
		t.Fatalf("缺 id 的 preview = %d %v", code, m)
	}

	code, m = pullJSON(t, f, http.MethodPost, "/api/pull", map[string]string{"transcriptId": "row-1", "cwd": `C:\work\demo`})
	if code != http.StatusOK || m["threadId"] != "t-1" || m["resumeCommand"] != "codex resume t-1" {
		t.Fatalf("pull = %d %v", code, m)
	}

	code, m = pullJSON(t, f, http.MethodPost, "/api/pull", map[string]string{"transcriptId": "row-1", "cwd": "missing"})
	if code != http.StatusBadRequest || m["error"] != pull.CodeDirNotFound || m["message"] != "目录不存在：missing" {
		t.Fatalf("目录不存在的 pull = %d %v", code, m)
	}

	code, m = pullJSON(t, f, http.MethodPost, "/api/pull", map[string]string{"transcriptId": "row-1", "cwd": "boom"})
	if code != http.StatusInternalServerError || m["error"] != "internal" || m["message"] != "同步失败：disk on fire" {
		t.Fatalf("非 pull.Error 的失败 = %d %v", code, m)
	}

	if code, _, _ := f.do(t, http.MethodPost, "/api/pull", nil, true); code != http.StatusBadRequest {
		t.Fatalf("空请求体 = %d，期望 400", code)
	}
	// 本机端点表按方法精确匹配。
	if code, _, _ := f.do(t, http.MethodGet, "/api/pull", nil, true); code != http.StatusNotFound {
		t.Fatalf("GET /api/pull = %d，期望 404", code)
	}
	if code, _, _ := f.do(t, http.MethodPost, "/api/pull/preview", map[string]string{}, true); code != http.StatusNotFound {
		t.Fatalf("POST /api/pull/preview = %d，期望 404", code)
	}
}

func TestPullEndpointsNotConfigured(t *testing.T) {
	f := newFixture(t)
	f.authErr = nil
	f.start(t, nil) // 没注入 PullPreview / PullCodex
	code, m := pullJSON(t, f, http.MethodGet, "/api/pull/preview?transcriptId=row-1", nil)
	if code != http.StatusInternalServerError || m["error"] != "not_configured" {
		t.Fatalf("未注入的 preview = %d %v", code, m)
	}
	code, m = pullJSON(t, f, http.MethodPost, "/api/pull", map[string]string{"transcriptId": "row-1", "cwd": `C:\work`})
	if code != http.StatusInternalServerError || m["error"] != "not_configured" {
		t.Fatalf("未注入的 pull = %d %v", code, m)
	}
}

// pullJSON 发请求并解 JSON 应答（成功与失败应答都是 JSON）。
func pullJSON(t *testing.T, f *fixture, method, path string, body any) (int, map[string]any) {
	t.Helper()
	code, data, _ := f.do(t, method, path, body, true)
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("%s %s 的应答不是 JSON（%d）：%v\n%s", method, path, code, err, data)
	}
	return code, m
}
