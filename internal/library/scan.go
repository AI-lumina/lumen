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

// Scan 扫描 detected 这几个 agent 能看到的 skill 与 MCP。同一份内容经链接或
// 共享目录出现在多个 agent 面前时是一个条目，Agents 列出谁能看到它。
//
// problems 是单个条目的毛病：读不了的 skill 目录、含链接的 skill、解析不了的
// MCP 配置。这些条目被跳过，不影响其余。两个切片总是非 nil 且有序，所以
// CatalogReport.SHA 是确定的。
//
// error 只用于整轮性失败（agent 目录解析不了）：这时不能返回空报告——上报端
// 无法区分「环境坏了」和「真的没有条目」，而 PutCatalog 是整体替换，会把服务端
// 已有的清单清空。检测不到 agent（detected 为空）是合法清空：error 为 nil、
// 切片为空。
func Scan(c agentcfg.Config, detected []string) (share.CatalogReport, []string, error) {
	rep := share.CatalogReport{Skills: []share.CatalogItem{}, MCPs: []share.CatalogItem{}}
	if len(detected) == 0 {
		return rep, nil, nil
	}
	if err := c.Fill(); err != nil {
		return rep, nil, fmt.Errorf("解析 agent 目录失败：%w", err)
	}
	skills, problems := scanSkills(c, detected)
	rep.Skills = skills
	mcps, mcpProblems := scanMCP(c, detected)
	rep.MCPs = mcps
	problems = append(problems, mcpProblems...)
	return rep, problems, nil
}

// scanSkills 列出各 agent 的 skills 目录与共享目录，按真实路径归并。
func scanSkills(c agentcfg.Config, detected []string) ([]share.CatalogItem, []string) {
	var problems []string
	byReal := map[string]*share.CatalogItem{}
	for _, agent := range detected {
		dirs := []string{c.SkillsDir(agent)}
		if agentcfg.ReadsSharedSkills(agent) {
			dirs = append(dirs, c.AgentsDir)
		}
		for _, dir := range dirs {
			entries, err := agentcfg.ListSkillDirs(dir)
			if err != nil {
				problems = append(problems, fmt.Sprintf("列出 %s 失败：%v", dir, err))
				continue
			}
			for _, e := range entries {
				key := pathKey(e.RealDir)
				if item, ok := byReal[key]; ok {
					item.Agents = appendUnique(item.Agents, agent)
					continue
				}
				m, found, err := scanSkill(e.RealDir)
				if err != nil {
					problems = append(problems, fmt.Sprintf("skill %s 没进清单：%v", e.Name, err))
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
// 时拒绝链接条目，这样的包发出去也装不上。
func scanSkill(realDir string) (m share.SkillManifest, found bool, err error) {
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
		sum, err := fileSHA(p)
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
	data, err := os.ReadFile(filepath.Join(realDir, "SKILL.md"))
	if errors.Is(err, os.ErrNotExist) {
		return share.SkillManifest{}, false, nil // 没有 SKILL.md 的目录不是 skill
	}
	if err != nil {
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
// 机器上会撞在一起，所以不能发布。
func markNameClashes(items []share.CatalogItem) {
	count := map[string]int{}
	for _, item := range items {
		count[item.Name]++
	}
	for i := range items {
		items[i].NameClash = count[items[i].Name] > 1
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
