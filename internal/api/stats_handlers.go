package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"lumen/internal/db"
)

// ---- Task 6：GET /api/stats/overview?days=N 统计聚合 ----
// mine 按请求者的 CanSee 谓词聚合；team 仅 admin 计算/序列化（谓词对 admin 恒真 → 天然全员，
// 与列表/详情/blob 共用同一谓词，避免可见性口径漂移）。

type statModel struct {
	Model    string  `json:"model"`
	Sessions int64   `json:"sessions"`
	Tokens   int64   `json:"tokens"`
	CostUsd  float64 `json:"costUsd"`
}

type statDaily struct {
	Date     string `json:"date"` // YYYY-MM-DD（UTC）
	Sessions int64  `json:"sessions"`
	Tokens   int64  `json:"tokens"`
}

type statRepo struct {
	Repo     string `json:"repo"`
	Sessions int64  `json:"sessions"`
	Tokens   int64  `json:"tokens"`
}

type statMember struct {
	Username string  `json:"username"`
	Sessions int64   `json:"sessions"`
	Tokens   int64   `json:"tokens"`
	CostUsd  float64 `json:"costUsd"`
}

type statsMine struct {
	Sessions    int64       `json:"sessions"`
	TotalTokens int64       `json:"totalTokens"`
	CostUsd     float64     `json:"costUsd"`
	TopModels   []statModel `json:"topModels"`
	Daily       []statDaily `json:"daily"`
}

type statsTeam struct {
	Sessions       int64        `json:"sessions"`
	TotalTokens    int64        `json:"totalTokens"`
	CostUsd        float64      `json:"costUsd"`
	ActiveUsers    int64        `json:"activeUsers"`
	TopRepos       []statRepo   `json:"topRepos"`
	TopMembers     []statMember `json:"topMembers"`
	ModelBreakdown []statModel  `json:"modelBreakdown"`
}

type statsOverview struct {
	Mine statsMine  `json:"mine"`
	Team *statsTeam `json:"team,omitempty"` // 仅 admin（member 响应无该键）
}

// statsRows 逐行回调扫描，统一 rows 关闭与空结果为非 nil 切片。
func statsRows[T any](d *db.DB, q string, args []any, scan func(*sql.Rows) (T, error)) ([]T, error) {
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// handleStatsOverview GET /api/stats/overview?days=N（1..365，缺省 7）。
// 窗口 = created_at > now-days*24h（毫秒）。folder 参数可选：存在但为空 = 未归类
// （cwd IS NULL OR cwd=”），非空 = cwd 精确匹配；mine 与 team 两条聚合都生效。
func (s *Server) handleStatsOverview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	days := 7
	if v := q.Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 365 {
			writeErr(w, 400, "bad_request")
			return
		}
		days = n
	}
	windowStart := time.Now().UnixMilli() - int64(days)*24*3600*1000
	if dev := DeviceFrom(r); dev != nil {
		cond := `t.created_at > ? AND t.device_id = ? AND t.user_id IS NULL`
		args := []any{windowStart, dev.ID}
		if q.Has("folder") {
			if folder := q.Get("folder"); folder == "" {
				cond += ` AND (t.cwd IS NULL OR t.cwd = '')`
			} else {
				cond += ` AND t.cwd = ?`
				args = append(args, folder)
			}
		}
		mine, err := s.statsMineOverview(cond, args)
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
		writeJSON(w, 200, statsOverview{Mine: *mine})
		return
	}

	user := UserFrom(r)
	filter, err := s.parseTranscriptScopeFilter(r, user.ID)
	if errors.Is(err, errScopeBadRequest) {
		writeErr(w, 400, "bad_request")
		return
	}
	if errors.Is(err, errScopeProjectNotFound) {
		writeErr(w, 404, "not_found")
		return
	}
	if err != nil {
		writeCollabErr(w, err)
		return
	}
	var cond string
	var args []any
	if user.Role == "admin" {
		// 管理员全库可见，免去 6 分支 TranscriptCanSeeSQL 干扰索引选择。
		cond = `t.created_at > ?`
		args = []any{windowStart}
	} else {
		cond = `t.created_at > ? AND ` + db.TranscriptCanSeeSQL
		args = append([]any{windowStart}, db.CanSeeArgs(user.ID)...)
	}
	extraSQL, extraArgs := filter.AppendSQL(user.ID)
	cond += extraSQL
	args = append(args, extraArgs...)
	if q.Has("folder") {
		if folder := q.Get("folder"); folder == "" {
			cond += ` AND (t.cwd IS NULL OR t.cwd = '')`
		} else {
			cond += ` AND t.cwd = ?`
			args = append(args, folder)
		}
	}

	if user.Role == "admin" {
		// 管理员下 mine 与 team 作用在同一集合上：先算 team，直接派生 mine 的总量与 Top3 模型，
		// 减少 2 次对 transcripts 的重复全表聚合扫描。
		team, err := s.statsTeamOverview(cond, args)
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
		daily, err := statsRows(s.DB, `SELECT date(t.created_at/1000, 'unixepoch') AS d, COUNT(*), COALESCE(SUM(t.total_tokens),0)
			FROM transcripts t WHERE `+cond+` GROUP BY d ORDER BY d ASC`, args,
			func(rows *sql.Rows) (statDaily, error) {
				var sd statDaily
				err := rows.Scan(&sd.Date, &sd.Sessions, &sd.Tokens)
				return sd, err
			})
		if err != nil {
			writeErr(w, 500, "internal")
			return
		}
		topModels := team.ModelBreakdown
		if len(topModels) > 3 {
			topModels = topModels[:3]
		}
		if topModels == nil {
			topModels = []statModel{}
		}
		out := statsOverview{
			Mine: statsMine{
				Sessions:    team.Sessions,
				TotalTokens: team.TotalTokens,
				CostUsd:     team.CostUsd,
				TopModels:   topModels,
				Daily:       daily,
			},
			Team: team,
		}
		writeJSON(w, 200, out)
		return
	}

	mine, err := s.statsMineOverview(cond, args)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, statsOverview{Mine: *mine})
}

func (s *Server) statsMineOverview(cond string, args []any) (*statsMine, error) {
	m := &statsMine{}
	var sessions, tokens int64
	var cost float64
	err := s.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(t.total_tokens),0), COALESCE(SUM(t.cost_usd),0)
		FROM transcripts t WHERE `+cond, args...).Scan(&sessions, &tokens, &cost)
	if err != nil {
		return nil, err
	}
	m.Sessions, m.TotalTokens, m.CostUsd = sessions, tokens, cost

	m.TopModels, err = statsRows(s.DB, `SELECT t.model, COUNT(*), COALESCE(SUM(t.total_tokens),0), COALESCE(SUM(t.cost_usd),0)
		FROM transcripts t WHERE `+cond+` AND t.model IS NOT NULL
		GROUP BY t.model ORDER BY SUM(t.total_tokens) DESC LIMIT 3`, args,
		func(rows *sql.Rows) (statModel, error) {
			var st statModel
			err := rows.Scan(&st.Model, &st.Sessions, &st.Tokens, &st.CostUsd)
			return st, err
		})
	if err != nil {
		return nil, err
	}

	m.Daily, err = statsRows(s.DB, `SELECT date(t.created_at/1000, 'unixepoch') AS d, COUNT(*), COALESCE(SUM(t.total_tokens),0)
		FROM transcripts t WHERE `+cond+` GROUP BY d ORDER BY d ASC`, args,
		func(rows *sql.Rows) (statDaily, error) {
			var sd statDaily
			err := rows.Scan(&sd.Date, &sd.Sessions, &sd.Tokens)
			return sd, err
		})
	return m, err
}

func (s *Server) statsTeamOverview(cond string, args []any) (*statsTeam, error) {
	tm := &statsTeam{}
	var sessions, tokens, activeUsers int64
	var cost float64
	err := s.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(t.total_tokens),0), COALESCE(SUM(t.cost_usd),0),
		COUNT(DISTINCT t.user_id) FROM transcripts t WHERE `+cond, args...).
		Scan(&sessions, &tokens, &cost, &activeUsers)
	if err != nil {
		return nil, err
	}
	tm.Sessions, tm.TotalTokens, tm.CostUsd, tm.ActiveUsers = sessions, tokens, cost, activeUsers

	tm.TopRepos, err = statsRows(s.DB, `SELECT r.repo, COUNT(*), COALESCE(SUM(t.total_tokens),0)
		FROM transcripts t JOIN repos r ON r.id = t.repo_id
		WHERE `+cond+` GROUP BY t.repo_id, r.repo ORDER BY SUM(t.total_tokens) DESC LIMIT 5`, args,
		func(rows *sql.Rows) (statRepo, error) {
			var sr statRepo
			err := rows.Scan(&sr.Repo, &sr.Sessions, &sr.Tokens)
			return sr, err
		})
	if err != nil {
		return nil, err
	}

	tm.TopMembers, err = statsRows(s.DB, `SELECT u.username, COUNT(*), COALESCE(SUM(t.total_tokens),0), COALESCE(SUM(t.cost_usd),0)
		FROM transcripts t JOIN users u ON u.id = t.user_id
		WHERE `+cond+` GROUP BY t.user_id, u.username ORDER BY SUM(t.total_tokens) DESC LIMIT 5`, args,
		func(rows *sql.Rows) (statMember, error) {
			var sm statMember
			err := rows.Scan(&sm.Username, &sm.Sessions, &sm.Tokens, &sm.CostUsd)
			return sm, err
		})
	if err != nil {
		return nil, err
	}

	tm.ModelBreakdown, err = statsRows(s.DB, `SELECT t.model, COUNT(*), COALESCE(SUM(t.total_tokens),0), COALESCE(SUM(t.cost_usd),0)
		FROM transcripts t WHERE `+cond+` AND t.model IS NOT NULL
		GROUP BY t.model ORDER BY SUM(t.total_tokens) DESC`, args,
		func(rows *sql.Rows) (statModel, error) {
			var st statModel
			err := rows.Scan(&st.Model, &st.Sessions, &st.Tokens, &st.CostUsd)
			return st, err
		})
	return tm, err
}
