package library

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"lumen/internal/agentcfg"
	"lumen/internal/redact"
	"lumen/internal/share"
)

// 扫描本机的 skill 与 MCP，产出要上报的清单（设计文档 §7.2）。

const (
	// maxSkillFile 与 maxSkillTotal 是一个 skill 能被分享的体积上限，与接收端
	// 解包的上限（设计文档 §7.6）一致。超出的 skill 进不了清单。
	maxSkillFile  = 50 << 20
	maxSkillTotal = 100 << 20
)

var errLinkInside = errors.New("skill 目录里有链接，无法分享")

// fileStamp 是指纹缓存的条目：文件大小与修改时间（含纳秒）作为「内容没变」的
// 依据，sha 是上次算出的内容指纹。二者任一变了就重读文件并刷新条目。
type fileStamp struct {
	size  int64
	mtime time.Time
	sha   string
}

// scanCache 是文件指纹缓存：键是归一化的绝对路径（pathKey）。Syncer 持有一份
// 跨轮复用，60 秒一轮的扫描里没变的文件不再重读；一次性扫描传 nil（不缓存）。
type scanCache map[string]fileStamp

// Scan 扫描 detected 这几个 agent 能看到的 skill 与 MCP。同一份内容经链接或
// 共享目录出现在多个 agent 面前时是一个条目，Agents 列出谁能看到它。
//
// problems 是单个条目的毛病：读不了或含链接的 skill 目录、解析不了的 MCP 配置。
// 有毛病的 skill 不丢——带着原因（Problem）、没有内容指纹留在清单里，网页上才
// 看得到它、知道为什么分享不了；解析不了的 MCP 配置则整个跳过。都不影响其余
// 条目。两个切片总是非 nil 且有序，所以 CatalogReport.SHA 是确定的。
//
// error 只用于整轮性失败（agent 目录解析不了）：这时不能返回空报告——上报端
// 无法区分「环境坏了」和「真的没有条目」，而 PutCatalog 是整体替换，会把服务端
// 已有的清单清空。检测不到 agent（detected 为空）是合法清空：error 为 nil、
// 切片为空。
func Scan(c agentcfg.Config, detected []string) (share.CatalogReport, []string, error) {
	return scanWithCache(c, detected, nil)
}

// scanWithCache 是 Scan 的带缓存版本。cache 非 nil 时按 size+mtime 跳过未变
// 文件的重复读取——分享循环（Syncer.Tick）每 60 秒扫一遍，绝大多数文件是稳定
// 的，省下的是整轮的文件读取与哈希。
func scanWithCache(c agentcfg.Config, detected []string, cache scanCache) (share.CatalogReport, []string, error) {
	rep := share.CatalogReport{Skills: []share.CatalogItem{}, MCPs: []share.CatalogItem{}}
	if len(detected) == 0 {
		return rep, nil, nil
	}
	if err := c.Fill(); err != nil {
		return rep, nil, fmt.Errorf("解析 agent 目录失败：%w", err)
	}
	skills, problems := scanSkills(c, detected, cache)
	rep.Skills = skills
	mcps, mcpProblems := scanMCP(c, detected)
	rep.MCPs = mcps
	problems = append(problems, mcpProblems...)
	return rep, problems, nil
}

// scanCatalog 是 Syncer 的带缓存清单扫描，扫完顺手把已不存在文件的缓存条目
// 清掉（缓存不得随删除的 skill 无界增长）。
func (s *Syncer) scanCatalog(detected []string) (share.CatalogReport, []string, error) {
	rep, problems, err := scanWithCache(s.cfg.Agents, detected, s.shaCache)
	s.pruneSHACache()
	return rep, problems, err
}

// pruneSHACache 丢掉已经不存在的文件的缓存条目：skill 被删、目录改名之后，
// 这些条目再也不会被扫到。每个缓存键一次 stat——比起读文件加哈希，stat 便宜
// 几个数量级。
func (s *Syncer) pruneSHACache() {
	for k := range s.shaCache {
		if _, err := os.Stat(k); err != nil {
			delete(s.shaCache, k)
		}
	}
}

// scanSkills 列出各 agent 的 skills 目录与共享目录，按真实路径归并。
// 同一共享目录（如 ~/.agents/skills、~/.claude/skills）本轮只枚举一次。
func scanSkills(c agentcfg.Config, detected []string, cache scanCache) ([]share.CatalogItem, []string) {
	var problems []string
	byReal := map[string]*share.CatalogItem{}
	type dirResult struct {
		entries []agentcfg.SkillEntry
		err     error
	}
	dirCache := make(map[string]dirResult)
	for _, agent := range detected {
		for _, dir := range c.SkillsDirs(agent) {
			dk := pathKey(dir)
			res, ok := dirCache[dk]
			if !ok {
				entries, err := agentcfg.ListSkillDirs(dir)
				res = dirResult{entries: entries, err: err}
				dirCache[dk] = res
				if err != nil {
					problems = append(problems, fmt.Sprintf("列出 %s 失败：%v", dir, err))
				}
			}
			if res.err != nil {
				continue
			}
			for _, e := range res.entries {
				key := pathKey(e.RealDir)
				if item, ok := byReal[key]; ok {
					item.Agents = appendUnique(item.Agents, agent)
					continue
				}
				m, found, err := scanSkill(e.RealDir, cache)
				if err != nil {
					// 进不了清单的原因也进清单（Problem）：网页上显示成灰色的行，
					// 用户才知道有这个 skill、为什么分享不了。它没有内容指纹，
					// 服务端不接受对它的发布。日志照报。
					problems = append(problems, fmt.Sprintf("skill %s 没进清单：%v", e.Name, err))
					byReal[key] = &share.CatalogItem{
						Key:     e.RealDir,
						Name:    filepath.Base(e.RealDir),
						Agents:  []string{agent},
						Problem: err.Error(),
					}
					continue
				}
				if !found {
					continue // 没有 SKILL.md：不是 skill
				}
				byReal[key] = &share.CatalogItem{
					Key:         e.RealDir,
					Name:        filepath.Base(e.RealDir),
					ContentSHA:  m.ContentSHA(),
					Agents:      []string{agent},
					Description: share.ClipDescription(m.Description),
					Size:        m.TotalSize(),
					FileCount:   len(m.Files),
				}
			}
		}
	}
	items := make([]share.CatalogItem, 0, len(byReal))
	for _, item := range byReal {
		items = append(items, *item)
	}
	slices.SortFunc(items, func(a, b share.CatalogItem) int {
		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}
		return strings.Compare(a.Key, b.Key)
	})
	markNameClashes(items)
	return items, problems
}

// scanSkill 算出一个 skill 目录的内容清单。目录里再有链接就不扫了：接收端解包
// 时拒绝链接条目，这样的包发出去也装不上。cache 非 nil 时未变文件不重读。
func scanSkill(realDir string, cache scanCache) (m share.SkillManifest, found bool, err error) {
	// 先查 SKILL.md 再 WalkDir：非 skill 的大普通目录立即早退，不白扫整棵目录树。
	data, err := os.ReadFile(filepath.Join(realDir, "SKILL.md"))
	if errors.Is(err, os.ErrNotExist) {
		return share.SkillManifest{}, false, nil // 没有 SKILL.md 的目录不是 skill
	}
	if err != nil {
		return share.SkillManifest{}, false, err
	}
	var total int64
	err = filepath.WalkDir(realDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == realDir {
			return nil
		}
		rel, rerr := filepath.Rel(realDir, p)
		if rerr != nil {
			return rerr
		}
		if share.SkillExcluded(filepath.ToSlash(rel)) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("%s：%w", rel, errLinkInside)
		}
		if d.IsDir() {
			return nil
		}
		// 读完之前先拦体积：混进一个大文件（误拷的 dump、模型权重）时，
		// 不能每轮扫描都把它完整读一遍。
		info, err := d.Info()
		if err != nil {
			return err
		}
		size := info.Size()
		if size > maxSkillFile || total+size > maxSkillTotal {
			return fmt.Errorf("%s：skill 超过体积上限", rel)
		}
		sum, err := hashFile(p, info, cache)
		if err != nil {
			return err
		}
		total += size
		m.Files = append(m.Files, share.SkillFile{
			Path: filepath.ToSlash(rel), SHA256: sum, Size: size, Executable: isExecutable(d),
		})
		return nil
	})
	if errors.Is(err, errLinkInside) {
		return share.SkillManifest{}, false, err
	}
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && len(m.Files) == 0 {
			return share.SkillManifest{}, false, nil // 目录在扫描途中被删了
		}
		return share.SkillManifest{}, false, err
	}
	m.Name, m.Description = share.ParseFrontmatter(data)
	return m, true, nil
}

// scanMCP 读各 agent 的 MCP 配置。每个定义先换成密钥槽再进清单，所以清单里
// 没有任何配置值（设计文档 §7.2）。名字与指纹都相同的定义归并成一个条目。
func scanMCP(c agentcfg.Config, detected []string) ([]share.CatalogItem, []string) {
	var problems []string
	byContent := map[string]*share.CatalogItem{}
	for _, agent := range detected {
		specs, err := c.ReadMCP(agent)
		if err != nil {
			problems = append(problems, fmt.Sprintf("读取 %s 的 MCP 配置失败：%v", agent, err))
			continue
		}
		for _, spec := range specs {
			masked, slots, leftover := share.ExtractSecrets(spec, redact.ContainsSecret)
			sha := masked.ContentSHA()
			key := spec.Name + "\x00" + sha
			if item, ok := byContent[key]; ok {
				item.Agents = appendUnique(item.Agents, agent)
				continue
			}
			command := ""
			if spec.Command != "" {
				command = filepath.Base(spec.Command) // 只报可执行文件名
			}
			// 名字也过一遍密钥检查：粘进密钥的名字（复制粘贴事故）leftover
			// 覆盖不到，标上 HasLeftover 才会被发布拦截。
			byContent[key] = &share.CatalogItem{
				Key:         agent + "/" + spec.Name,
				Name:        spec.Name,
				ContentSHA:  sha,
				Agents:      []string{agent},
				Transport:   spec.Transport,
				Command:     command,
				Secrets:     slots,
				HasLeftover: len(leftover) > 0 || redact.ContainsSecret(spec.Name),
				// 回环地址、绝对路径的命令：装到别的设备上不能用。只提醒不拦截。
				LocalOnly: share.MCPLocalOnly(masked),
			}
		}
	}
	items := make([]share.CatalogItem, 0, len(byContent))
	for _, item := range byContent {
		items = append(items, *item)
	}
	slices.SortFunc(items, func(a, b share.CatalogItem) int {
		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}
		return strings.Compare(a.Key, b.Key)
	})
	markNameClashes(items)
	return items, problems
}

// markNameClashes 给同名的条目打上标记：两份不同内容叫同一个名字，装到别的
// 机器上会撞在一起，所以不能发布。同名同内容的多份副本不算——那是一个
// skill 装给了不共用目录的几个 agent，发哪一份都一样。进不了清单的条目
// （Problem）没有内容，也不参与：不能因为另一份有问题就把好好的那份标成冲突。
func markNameClashes(items []share.CatalogItem) {
	shas := map[string]map[string]bool{}
	for _, item := range items {
		if item.Problem != "" {
			continue
		}
		if shas[item.Name] == nil {
			shas[item.Name] = map[string]bool{}
		}
		shas[item.Name][item.ContentSHA] = true
	}
	for i := range items {
		items[i].NameClash = len(shas[items[i].Name]) > 1
	}
}

func fileSHA(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// hashFile 算一个文件的 sha256。cache 非 nil 时先按大小与修改时间（含纳秒）
// 比对缓存，都没变就不重读文件、直接用上次的指纹；任一变了才重读并刷新条目。
// 修改时间保留纳秒精度（NTFS 是 100ns 单位），把「同一秒内改写」的漏检窗口压到
// 文件系统自身的时间粒度。cache 为 nil（一次性扫描）时每次都读。
func hashFile(p string, info fs.FileInfo, cache scanCache) (string, error) {
	if cache == nil {
		return fileSHA(p)
	}
	key := pathKey(p)
	if st, ok := cache[key]; ok && st.size == info.Size() && st.mtime.Equal(info.ModTime()) {
		return st.sha, nil
	}
	sum, err := fileSHA(p)
	if err != nil {
		return "", err
	}
	cache[key] = fileStamp{size: info.Size(), mtime: info.ModTime(), sha: sum}
	return sum, nil
}

func isExecutable(d fs.DirEntry) bool {
	if runtime.GOOS == "windows" {
		return share.ExecutableByExt(d.Name())
	}
	info, err := d.Info()
	return err == nil && info.Mode().Perm()&0o111 != 0
}

// pathKey 是真实路径的归并键：Windows 不分大小写。
func pathKey(p string) string {
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

func appendUnique(list []string, v string) []string {
	if slices.Contains(list, v) {
		return list
	}
	return append(list, v)
}
