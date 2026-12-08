package library

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"lumen/internal/share"
)

// TestRegisterFallsBackToLegacyAgents 锁住旧服务端兼容：第一次带 25 家被 400
// 拒，第二次只带 claude/codex 成功；本地安装不受影响（由别的测试覆盖）。
func TestRegisterFallsBackToLegacyAgents(t *testing.T) {
	var bodies [][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in share.DeviceInfo
		_ = json.NewDecoder(r.Body).Decode(&in)
		bodies = append(bodies, in.Agents)
		if len(bodies) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"bad_request"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"device":{"id":"d1","name":"pc","platform":"windows","version":"v","agents":["claude"],"autoSyncOwn":false,"catalogEnabled":true,"lastSeenAt":0,"createdAt":0}}`))
	}))
	defer srv.Close()

	s := New(Config{ServerURL: srv.URL, Token: "t", Quiet: true})
	if err := s.register(context.Background(), []string{"claude", "cursor", "codex"}, true); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 {
		t.Fatalf("请求次数 = %d，want 2", len(bodies))
	}
	if !reflect.DeepEqual(bodies[0], []string{"claude", "cursor", "codex"}) {
		t.Fatalf("第一次 agents = %v", bodies[0])
	}
	if !reflect.DeepEqual(bodies[1], []string{"claude", "codex"}) {
		t.Fatalf("降级 agents = %v", bodies[1])
	}
}
