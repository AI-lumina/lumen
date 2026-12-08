package api

import (
	"net/http"

	"lumen/internal/agentcfg"
)

// agentInfo 是网页与客户端展示所需的工具事实（不含任何本机路径）。
type agentInfo struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Skills     bool     `json:"skills"`
	MCP        bool     `json:"mcp"`
	Transports []string `json:"transports,omitempty"`
	SkillsTier string   `json:"skillsTier"`
	MCPTier    string   `json:"mcpTier"`
	Note       string   `json:"note,omitempty"`
}

// handleAgents GET /api/agents：25 家工具的能力表。证据级别让网页能把
// 「推断路径」标出来，而不是假装都验证过。
func (s *Server) handleAgents(w http.ResponseWriter, r *http.Request) {
	out := make([]agentInfo, 0, len(agentcfg.Agents))
	for _, a := range agentcfg.Agents {
		out = append(out, agentInfo{
			ID: a.ID, Name: a.Name, Skills: a.HasSkills(), MCP: a.HasMCP(),
			Transports: a.Transports, SkillsTier: string(a.Skills.Evidence),
			MCPTier: string(a.MCP.Evidence), Note: a.Note,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": out})
}
