// uninstall 指令与本地卸载（主设计 §7.7）。只动自己的：agent 目录里的链接
// 只用 os.Remove（RemoveSkillLink 内部，§10.1 红线）；实体的递归删除只发生
// 在 library/ 之内；MCP 条目与记账比对一致才删，用户改过就保留。
package library

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/share"
)

// runUninstall 执行一条 uninstall 指令。
func (s *Syncer) runUninstall(ctx context.Context, job share.Job) (string, string, error) {
	rec, err := s.cfg.Ledger.Get(job.ShareID)
	if err != nil {
		return "", "", err
	}
	if rec == nil {
		// §7.5：目标已不存在，直接成功（幂等重放）
		return "ok", "", nil
	}
	detail, err := s.uninstallRecord(*rec)
	if err != nil {
		return "", "", err
	}
	return "ok", detail, nil
}

// uninstallRecord 执行卸载并清记账。CLI 的本地卸载复用同一段（不触网，
// 服务端状态由 watcher 下一轮上报收敛）。返回给用户看的报告明细。
func (s *Syncer) uninstallRecord(rec InstallRecord) (string, error) {
	var report []string
	switch rec.Kind {
	case share.KindSkill:
		// 1) 删链接：不是这个分享的不动，报告出来——用户换了指向的，和被
		//    别的同名分享占了的（修复前的安装会留下这种状态）
		shareRoot := filepath.Join(s.cfg.LibraryDir, "skills", rec.ShareID)
		for _, p := range rec.LinkPaths {
			removed, repointed, err := agentcfg.RemoveSkillLink(p, shareRoot)
			if err != nil {
				return "", err
			}
			switch {
			case removed:
				report = append(report, "已删链接 "+p)
			case repointed && agentcfg.IsOurSkillLink(p, s.cfg.LibraryDir):
				report = append(report, p+" 已属于另一个分享，未删除")
			case repointed:
				report = append(report, p+" 已被换指向，未删除")
			}
		}
		// 2) 实体：没被改过就删；改过移 backup
		if rec.EntityDir != "" {
			removed, err := s.removeEntityIfUntouched(rec)
			if err != nil {
				return "", err
			}
			if removed {
				report = append(report, "已删实体 "+rec.EntityDir)
			} else {
				report = append(report, "实体已被修改，移到 backup")
			}
		}
	case share.KindMCP:
		for _, a := range rec.Agents {
			current, err := s.cfg.Agents.ReadMCP(a)
			if err != nil {
				report = append(report, a+" 配置读不了，保留未删："+err.Error())
				continue
			}
			var cur *share.MCPSpec
			for i := range current {
				if current[i].Name == rec.Name {
					cur = &current[i]
					break
				}
			}
			if cur == nil {
				continue // 条目已经没了：算卸载成功（§7.5 幂等）
			}
			want := ""
			if rec.AgentEntries != nil {
				want = rec.AgentEntries[a]
			}
			if want == "" {
				want = rec.EntrySHA
			}
			if want != "" && specSHA(*cur) != want {
				// 用户改过：保留条目，只清记账
				report = append(report, a+" 的条目已被修改，保留未删")
				continue
			}
			changed, err := agentcfg.DeleteMCP(s.cfg.Agents, a, rec.Name,
				filepath.Join(s.cfg.LibraryDir, "backup"))
			if err != nil {
				report = append(report, a+" 删除失败："+err.Error())
				continue
			}
			if changed {
				report = append(report, "已从 "+a+" 删除")
			}
		}
	default:
		return "", fmt.Errorf("uninstall: 未知类型 %q", rec.Kind)
	}
	if err := s.cfg.Ledger.Delete(rec.ShareID); err != nil {
		return "", err
	}
	if len(report) == 0 {
		return "没有可卸载的内容", nil
	}
	return strings.Join(report, "；"), nil
}

// removeEntityIfUntouched 实体没被改过 → 删除返回 true；改过 → 移进 backup
// 返回 false。改动判定：按扫描同源的 manifest 重算内容指纹与记账 content_sha
// 比对——目录损坏或缺 SKILL.md 时指纹必变，走 backup（绝不静默丢用户改动）。
func (s *Syncer) removeEntityIfUntouched(rec InstallRecord) (bool, error) {
	if _, err := os.Stat(rec.EntityDir); os.IsNotExist(err) {
		return true, nil // 已经不在了：按卸载成功
	}
	manifest, found, err := scanSkill(rec.EntityDir, nil) // 一次性判定，缓存无益（实体马上就删）
	if err != nil || !found || manifest.ContentSHA() != rec.ContentSHA {
		return false, s.setAsideEntity(rec)
	}
	if err := os.RemoveAll(rec.EntityDir); err != nil {
		return false, err
	}
	return true, nil
}

// setAsideEntity 把（被改过的）实体移进 backup/<unixmilli>/<shareID>/。
// 目标已存在时加序号后缀，绝不覆盖用户的东西。
func (s *Syncer) setAsideEntity(rec InstallRecord) error {
	dir := filepath.Join(s.cfg.LibraryDir, "backup", fmt.Sprint(time.Now().UnixMilli()), rec.ShareID)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	dst := dir
	for i := 2; ; i++ {
		if _, err := os.Stat(dst); os.IsNotExist(err) {
			break
		}
		dst = dir + fmt.Sprintf("-%d", i)
	}
	return os.Rename(rec.EntityDir, dst)
}

// NewLocalUninstaller 构造只做本地卸载的执行器（CLI 用，不触网）。
func NewLocalUninstaller(cfg Config) *LocalUninstaller {
	return &LocalUninstaller{syncer: New(cfg)}
}

// LocalUninstaller 是 CLI 的本地卸载入口。
type LocalUninstaller struct{ syncer *Syncer }

// UninstallLocal 执行卸载并清记账（不联网；watcher 下轮上报收敛）。
func (u *LocalUninstaller) UninstallLocal(rec InstallRecord) (string, error) {
	return u.syncer.uninstallRecord(rec)
}
