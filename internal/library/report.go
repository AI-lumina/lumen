// 撤回处理、缺密钥重试与安装状态全量上报（§7.5 revoked、§7.1 第 2 步、§8）。
package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/share"
)

// handleRevoked 本机已装、但已对该用户不可见的分享：只把记账标
// source_revoked，不删任何东西（§7.7 撤回）。
func (s *Syncer) handleRevoked(revoked []share.ShareRef) {
	for _, ref := range revoked {
		rec, err := s.cfg.Ledger.Get(ref.ShareID)
		if err != nil || rec == nil {
			continue
		}
		if rec.State == "source_revoked" {
			continue
		}
		rec.State = "source_revoked"
		rec.Detail = ""
		if err := s.cfg.Ledger.Upsert(*rec); err != nil {
			s.errorf("标记撤回 %s: %v", ref.ShareID, err)
		} else {
			s.infof("分享 %s 已撤回，本机内容保留", rec.Name)
		}
	}
}

// retryNeedsSecret 重试槽已录齐的 needs_secret 安装（§7.1 第 2 步）：重新向
// 服务端取该版本的定义，分享已不可见就不装（§7.8）。记账 Detail 是逗号分隔
// 的缺失槽名（installMCP 的约定）。
func (s *Syncer) retryNeedsSecret(ctx context.Context) {
	recs, err := s.cfg.Ledger.List()
	if err != nil {
		s.errorf("list installs: %v", err)
		return
	}
	for _, rec := range recs {
		if rec.Kind != share.KindMCP || rec.State != "needs_secret" {
			continue
		}
		// 先探一次可见性（§7.8：分享已不可见就不装）；真正安装由 runInstall
		// 自取定义，这里只消费它的 404。
		if _, err := client.GetShareVersion(ctx, s.cfg.ServerURL, s.cfg.Token,
			share.KindMCP, rec.ShareID, rec.Version); err != nil {
			if st, rejected := client.IsRejected(err); rejected {
				// 只有不可见（404）才终态撤回；401/403 等其他 4xx 按本轮
				// 环境问题跳过（§11：401 本轮放弃），needs_secret 记账保留
				if st == http.StatusNotFound {
					rec.State = "source_revoked"
					if uerr := s.cfg.Ledger.Upsert(rec); uerr != nil {
						s.errorf("标记撤回 %s: %v", rec.ShareID, uerr)
					}
					continue
				}
				s.errorf("retry %s: 取定义被拒（%d），本轮跳过", rec.Name, st)
				continue
			}
			s.errorf("retry %s: 取定义失败: %v", rec.Name, err)
			continue
		}
		var missing []string
		for _, slot := range strings.Split(rec.Detail, ",") {
			slot = strings.TrimSpace(slot)
			if slot == "" {
				continue
			}
			v, err := client.LoadSecret(rec.ShareID, slot)
			if err != nil || v == "" {
				missing = append(missing, slot)
			}
		}
		if len(missing) > 0 {
			continue // 还没录齐：保持 needs_secret，下轮再看
		}
		job := share.Job{ID: "retry-" + rec.ShareID, Kind: "install",
			ShareID: rec.ShareID, Version: rec.Version, TargetKind: share.KindMCP}
		status, detail, err := s.runInstall(ctx, job)
		if err != nil {
			continue // 环境级：下轮重试
		}
		s.infof("重试安装 %s → %s（%s）", rec.Name, status, detail)
	}
}

// reportInstalls 从记账生成全量安装状态上报（§8：PUT /api/device/installs，
// 整表替换）。上报前做一次轻量核对，让服务端看到本机当前真状态：
// skill——实体与链接还在、内容没改则 ok，否则 missing/modified；mcp——条目
// sha 与记账一致则 ok，不一致 modified，条目没了 missing。conflict 与
// source_revoked 由指令链路写入并保持原值。
func (s *Syncer) reportInstalls(ctx context.Context) {
	recs, err := s.cfg.Ledger.List()
	if err != nil {
		s.errorf("list installs: %v", err)
		return
	}
	reports := make([]share.InstallReport, 0, len(recs))
	// 单轮缓存各 agent 的 MCP 配置，避免 M 条已装 MCP × K 个 agent 重复读盘与解析。
	type mcpRead struct {
		specs []share.MCPSpec
		err   error
	}
	mcpCache := make(map[string]mcpRead)
	readMCP := func(agent string) ([]share.MCPSpec, error) {
		if r, ok := mcpCache[agent]; ok {
			return r.specs, r.err
		}
		specs, err := s.cfg.Agents.ReadMCP(agent)
		mcpCache[agent] = mcpRead{specs: specs, err: err}
		return specs, err
	}
	for _, rec := range recs {
		// git/ 前缀是团队仓库对账（stage-2 设计 §1）的本地事实：服务端
		// ReplaceDeviceInstalls 只认已知 share_id（WHERE EXISTS shares），
		// 这些行发上去会被整体丢弃——跳过。舰队可见性走现有清单扫描
		// （对账装的 junction 就是 skill，设备页自然可见）。
		if strings.HasPrefix(rec.ShareID, "git/") {
			continue
		}
		state := rec.State
		if state != "source_revoked" && state != "conflict" {
			state = s.currentInstallStateWithMCP(rec, readMCP)
		}
		reports = append(reports, share.InstallReport{
			ShareID: rec.ShareID, Version: rec.Version, State: state,
			Agents: rec.Agents, Detail: rec.Detail,
		})
	}
	// §8 是整表替换：服务端已经接受过同一份就不再发——闲置轮的 PUT 是纯开销。
	// 指纹只在 PUT 成功后记下；失败的这轮不记，下一轮自然重试。
	digest := installDigest(reports)
	if digest != "" && digest == s.installsDigest {
		return
	}
	if err := client.PutInstalls(ctx, s.cfg.ServerURL, s.cfg.Token, reports); err != nil {
		// 旧服务端只认 claude/codex：整批 400 时把 agents 过滤成子集重试一次。
		if st, rejected := client.IsRejected(err); rejected && st == http.StatusBadRequest {
			legacy := make([]share.InstallReport, 0, len(reports))
			for _, r := range reports {
				r.Agents = legacyAgents(r.Agents)
				legacy = append(legacy, r)
			}
			if retryErr := client.PutInstalls(ctx, s.cfg.ServerURL, s.cfg.Token, legacy); retryErr == nil {
				s.installsDigest = digest
				return
			}
		}
		s.errorf("put installs: %v", err)
		return
	}
	s.installsDigest = digest
}

// installDigest 是安装上报载荷的指纹。InstallReport 全是定长字段，序列化是
// 确定的；失败返回 ""——空指纹永不命中缓存，按每次都上报处理（宁多发不漏发）。
func installDigest(reports []share.InstallReport) string {
	b, err := json.Marshal(reports)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// currentInstallState 核对本机现状（记账之外的真实状态）。
func (s *Syncer) currentInstallState(rec InstallRecord) string {
	return s.currentInstallStateWithMCP(rec, s.cfg.Agents.ReadMCP)
}

func (s *Syncer) currentInstallStateWithMCP(rec InstallRecord, readMCP func(string) ([]share.MCPSpec, error)) string {
	switch rec.Kind {
	case share.KindSkill:
		if _, err := os.Stat(rec.EntityDir); err != nil {
			return "missing"
		}
		// 链接得还是这个分享的：被用户换了指向、或被别的同名分享占了，这条
		// 安装在 agent 目录里就已经不在了，不能因为路径上还有个链接就报 ok。
		shareRoot := filepath.Join(s.cfg.LibraryDir, "skills", rec.ShareID)
		for _, p := range rec.LinkPaths {
			if !agentcfg.SkillLinkPointsInto(p, shareRoot) {
				return "missing"
			}
		}
		manifest, found, err := scanSkill(rec.EntityDir, s.shaCache)
		if err != nil || !found || manifest.ContentSHA() != rec.ContentSHA {
			return "modified"
		}
		return "ok"
	case share.KindMCP:
		for _, a := range rec.Agents {
			current, err := readMCP(a)
			if err != nil {
				return rec.State // 读不了：保持上次状态
			}
			found := false
			for _, e := range current {
				if e.Name == rec.Name {
					found = true
					if specSHA(e) != rec.EntrySHA {
						return "modified"
					}
				}
			}
			if !found {
				return "missing"
			}
		}
		return "ok"
	}
	return rec.State
}
