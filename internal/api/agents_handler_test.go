package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestAgentsHandler 锁住 /api/agents：25 家、能力与证据级别齐全、不泄漏本机路径。
func TestAgentsHandler(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/agents", nil)
	(&Server{}).handleAgents(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	var body struct {
		Agents []struct {
			ID, Name, SkillsTier, MCPTier string
			Skills, MCP                   bool
			Transports                    []string
		} `json:"agents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Agents) != 25 {
		t.Fatalf("agents = %d, want 25", len(body.Agents))
	}
	byID := map[string]bool{}
	for _, a := range body.Agents {
		byID[a.ID] = true
		if a.Name == "" || a.SkillsTier == "" || a.MCPTier == "" {
			t.Fatalf("字段不全：%+v", a)
		}
	}
	for _, id := range []string{"claude", "cursor", "workbuddy", "zcode", "joycode"} {
		if !byID[id] {
			t.Fatalf("缺 %s", id)
		}
	}
	if strings.Contains(rec.Body.String(), "C:\\\\") || strings.Contains(rec.Body.String(), "/Users/") {
		t.Fatal("响应里不应有本机路径")
	}
}
