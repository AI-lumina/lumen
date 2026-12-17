package experts

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"lumen/internal/task"
)

const (
	// MaxBundleBytes 单个专家压缩包体积上限（64 MiB）。
	MaxBundleBytes = 64 << 20
	// MaxBundleFiles 单个专家压缩包内最大条目数。
	MaxBundleFiles = 3000
	// MaxSingleFileBytes 包内单文件最大解压大小（16 MiB）。
	MaxSingleFileBytes = 16 << 20
	// MaxReadTextBytes 按需读取包内文本文件的最大返回字节数（256 KiB）。
	MaxReadTextBytes = 256 << 10
)

// ParsedBundle 是解析 .tar.gz 专家包后的完整结果。
type ParsedBundle struct {
	Expert          task.CatalogExpert
	AvatarBytes     []byte
	AvatarMediaType string
	BundleSHA256    string
	BundleSize      int64
}

type pluginJSON struct {
	Name               string          `json:"name"`
	Version            string          `json:"version"`
	Description        json.RawMessage `json:"description"`
	ExpertType         string          `json:"expertType"`
	AgentName          string          `json:"agentName"`
	Agents             []string        `json:"agents"`
	Skills             []string        `json:"skills"`
	DisplayName        json.RawMessage `json:"displayName"`
	Profession         json.RawMessage `json:"profession"`
	DisplayDescription json.RawMessage `json:"displayDescription"`
	Avatar             string          `json:"avatar"`
	CategoryID         string          `json:"categoryId"`
	DefaultInitPrompt  json.RawMessage `json:"defaultInitPrompt"`
	Tags               json.RawMessage `json:"tags"`
	QuickPrompts       json.RawMessage `json:"quickPrompts"`
	TeamInfo           *struct {
		LeadAgent    string   `json:"leadAgent"`
		MemberAgents []string `json:"memberAgents"`
	} `json:"teamInfo"`
	Members []struct {
		ID          string          `json:"id"`
		Name        json.RawMessage `json:"name"`
		DisplayName json.RawMessage `json:"displayName"`
		Profession  json.RawMessage `json:"profession"`
		Role        string          `json:"role"`
	} `json:"members"`
}

// ParseBundle 校验并解析一个 .tar.gz 专家压缩包（兼容 WorkBuddy / CodeBuddy 插件包结构）。
func ParseBundle(tgz []byte, fallbackFileName string) (*ParsedBundle, error) {
	if len(tgz) == 0 {
		return nil, errors.New("空的专家压缩包")
	}
	if len(tgz) > MaxBundleBytes {
		return nil, fmt.Errorf("专家压缩包超过上限（%d MiB）", MaxBundleBytes>>20)
	}
	sum := sha256.Sum256(tgz)
	bundleSHA := hex.EncodeToString(sum[:])

	gz, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return nil, fmt.Errorf("不是有效的 gzip 压缩包：%w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	files := map[string][]byte{}
	var fileList []string
	var hasScripts, hasMCP bool

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("读取 tar 归档失败：%w", err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		// 跳过符号链接/硬链接等非普通文件，防止路径逃逸。
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		clean, err := cleanBundleRelPath(hdr.Name)
		if err != nil {
			return nil, err
		}
		if clean == "" {
			continue
		}
		fileList = append(fileList, clean)
		if len(fileList) > MaxBundleFiles {
			return nil, fmt.Errorf("专家包内文件数超过上限（%d）", MaxBundleFiles)
		}

		parts := strings.Split(clean, "/")
		if parts[0] == "bin" || parts[0] == "scripts" || strings.Contains(clean, "/scripts/") {
			hasScripts = true
		}
		if clean == ".mcp.json" || strings.HasSuffix(clean, "/.mcp.json") {
			hasMCP = true
		}

		// 只把解析必需的元信息、agents/*.md、SKILL.md、avatars/* 读进内存，避免超大二进制文件占内存。
		needContent := clean == ".codebuddy-plugin/plugin.json" ||
			(strings.HasPrefix(clean, "agents/") && strings.HasSuffix(strings.ToLower(clean), ".md")) ||
			(strings.HasPrefix(clean, "avatars/") && isImageExt(clean)) ||
			(strings.HasPrefix(clean, "skills/") && strings.EqualFold(path.Base(clean), "SKILL.md"))
		if needContent {
			if hdr.Size > MaxSingleFileBytes {
				return nil, fmt.Errorf("包内文件 %s 过大", clean)
			}
			data, err := io.ReadAll(io.LimitReader(tr, MaxSingleFileBytes+1))
			if err != nil {
				return nil, fmt.Errorf("读取 %s 失败：%w", clean, err)
			}
			if int64(len(data)) > MaxSingleFileBytes {
				return nil, fmt.Errorf("包内文件 %s 过大", clean)
			}
			files[clean] = data
		}
	}

	if len(fileList) == 0 {
		return nil, errors.New("专家压缩包内没有有效文件")
	}
	sort.Strings(fileList)

	var pj pluginJSON
	if rawPJ, ok := files[".codebuddy-plugin/plugin.json"]; ok {
		if err := json.Unmarshal(rawPJ, &pj); err != nil {
			return nil, fmt.Errorf("解析 plugin.json 失败：%w", err)
		}
	}

	// 收集包内 agents / rules / references / skills
	var agentFiles, ruleFiles, refFiles []string
	skillFileCount := map[string]int{}
	skillHasScripts := map[string]bool{}
	skillMDPath := map[string]string{}
	for _, f := range fileList {
		parts := strings.Split(f, "/")
		switch parts[0] {
		case "agents":
			if strings.HasSuffix(strings.ToLower(f), ".md") {
				agentFiles = append(agentFiles, f)
			}
		case "rules":
			ruleFiles = append(ruleFiles, f)
		case "references":
			refFiles = append(refFiles, f)
		case "skills":
			if len(parts) >= 2 && parts[1] != "" && !strings.HasPrefix(parts[1], ".") {
				sk := parts[1]
				skillFileCount[sk]++
				if strings.Contains(f, "/scripts/") || (len(parts) >= 3 && parts[2] == "scripts") {
					skillHasScripts[sk] = true
				}
				if len(parts) == 3 && strings.EqualFold(parts[2], "SKILL.md") {
					skillMDPath[sk] = f
				}
			}
		}
	}

	if len(agentFiles) == 0 {
		return nil, errors.New("专家包缺少 agents/*.md 角色定义文件")
	}

	// 决定主 Agent 文件
	mainAgentFile := agentFiles[0]
	if pj.AgentName != "" {
		cand := "agents/" + strings.TrimSuffix(pj.AgentName, ".md") + ".md"
		if _, ok := files[cand]; ok {
			mainAgentFile = cand
		}
	}
	if pj.TeamInfo != nil && pj.TeamInfo.LeadAgent != "" {
		cand := "agents/" + strings.TrimSuffix(pj.TeamInfo.LeadAgent, ".md") + ".md"
		if _, ok := files[cand]; ok {
			mainAgentFile = cand
		}
	}

	mainParsed, _ := ParseMarkdown(string(files[mainAgentFile]), "general", strings.TrimSuffix(path.Base(mainAgentFile), ".md"))
	stem := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(fallbackFileName), ".gz"), ".tar")
	slug := task.NormalizeExpertSlug(pj.Name)
	if slug == "" {
		slug = task.NormalizeExpertSlug(mainParsed.Slug)
	}
	if slug == "" {
		slug = task.NormalizeExpertSlug(stem)
	}
	if slug == "" {
		return nil, errors.New("无法推导专家 slug")
	}

	expertType := "agent"
	if strings.EqualFold(pj.ExpertType, "team") || pj.TeamInfo != nil || len(pj.Members) > 1 {
		expertType = "team"
	}

	prof := pickLocalizedText(pj.Profession)
	disp := pickLocalizedText(pj.DisplayName)
	name := prof
	subtitle := ""
	if expertType == "team" && disp != "" {
		name = disp
		if prof != "" && prof != disp {
			subtitle = prof
		}
	} else {
		if name == "" {
			name = disp
		}
		if disp != "" && name != disp {
			subtitle = disp
		}
	}
	if name == "" {
		name = mainParsed.Name
	}
	if name == "" {
		name = slug
	}

	desc := pickLocalizedText(pj.DisplayDescription)
	if desc == "" {
		desc = pickLocalizedText(pj.Description)
	}
	if desc == "" {
		desc = mainParsed.Description
	}
	if desc == "" {
		desc = pickLocalizedText(pj.DefaultInitPrompt)
	}

	category := mapCategoryID(pj.CategoryID)
	if category == "general" && mainParsed.Category != "" && mainParsed.Category != "general" {
		category = mainParsed.Category
	}

	tags := pickLocalizedList(pj.Tags, 8)
	if len(tags) == 0 && len(mainParsed.Tags) > 0 {
		tags = mainParsed.Tags
	}
	quickPrompts := pickLocalizedList(pj.QuickPrompts, 6)
	if len(quickPrompts) == 0 {
		if initP := pickLocalizedText(pj.DefaultInitPrompt); initP != "" {
			quickPrompts = []string{initP}
		}
	}

	// 组装专家专属技能清单
	skillNames := make([]string, 0, len(skillFileCount))
	for sk := range skillFileCount {
		skillNames = append(skillNames, sk)
	}
	sort.Strings(skillNames)
	skillInfos := make([]task.ExpertSkillInfo, 0, len(skillNames))
	for _, sk := range skillNames {
		mdPath := skillMDPath[sk]
		skDesc := ""
		if mdPath != "" {
			if rawMD, ok := files[mdPath]; ok {
				if parsedSk, err := ParseMarkdown(string(rawMD), "general", sk); err == nil {
					skDesc = parsedSk.Description
				}
			}
		}
		skillInfos = append(skillInfos, task.ExpertSkillInfo{
			Name:        sk,
			Description: skDesc,
			SkillMDPath: mdPath,
			HasScripts:  skillHasScripts[sk],
			FileCount:   skillFileCount[sk],
		})
	}

	// 组装专家团成员列表
	var teamMembers []task.ExpertTeamMember
	if expertType == "team" {
		if len(pj.Members) > 0 {
			for _, m := range pj.Members {
				mName := pickLocalizedText(m.DisplayName)
				if mName == "" {
					mName = pickLocalizedText(m.Name)
				}
				mProf := pickLocalizedText(m.Profession)
				if mName == "" {
					mName = mProf
				}
				if mName == "" {
					mName = m.ID
				}
				agentPath := ""
				var mSkills []string
				cand := "agents/" + strings.TrimSuffix(m.ID, ".md") + ".md"
				if rawAgent, ok := files[cand]; ok {
					agentPath = cand
					if parsedM, err := ParseMarkdown(string(rawAgent), "general", m.ID); err == nil && len(parsedM.Skills) > 0 {
						mSkills = parsedM.Skills
					}
				}
				teamMembers = append(teamMembers, task.ExpertTeamMember{
					ID:         m.ID,
					Name:       mName,
					Profession: mProf,
					Role:       m.Role,
					AgentPath:  agentPath,
					Skills:     mSkills,
				})
			}
		} else {
			leadID := ""
			if pj.TeamInfo != nil {
				leadID = pj.TeamInfo.LeadAgent
			}
			for _, af := range agentFiles {
				id := strings.TrimSuffix(path.Base(af), ".md")
				role := "member"
				if id == leadID || af == mainAgentFile {
					role = "lead"
				}
				p, _ := ParseMarkdown(string(files[af]), "general", id)
				teamMembers = append(teamMembers, task.ExpertTeamMember{
					ID:         id,
					Name:       p.Name,
					Profession: p.Description,
					Role:       role,
					AgentPath:  af,
					Skills:     p.Skills,
				})
			}
		}
	}

	// 提取主头像
	var avatarBytes []byte
	var avatarMedia string
	avatarCandidates := []string{}
	if a := strings.TrimPrefix(strings.TrimSpace(pj.Avatar), "./"); a != "" {
		avatarCandidates = append(avatarCandidates, a)
	}
	avatarCandidates = append(avatarCandidates, "avatars/expert.png", "avatars/expert.jpg", "avatars/team.png", "avatars/team.jpg")
	for _, cand := range avatarCandidates {
		if b, ok := files[cand]; ok && len(b) > 0 {
			avatarBytes = b
			avatarMedia = detectImageMIME(cand)
			break
		}
	}
	if len(avatarBytes) == 0 {
		for _, f := range fileList {
			if strings.HasPrefix(f, "avatars/") && isImageExt(f) {
				if b, ok := files[f]; ok && len(b) > 0 {
					avatarBytes = b
					avatarMedia = detectImageMIME(f)
					break
				}
			}
		}
	}

	prompt := mainParsed.Prompt
	if len([]rune(prompt)) > task.MaxExpertPromptLen {
		prompt = string([]rune(prompt)[:task.MaxExpertPromptLen])
	}

	manifest := &task.ExpertBundleManifest{
		Skills:       skillInfos,
		LeadSkills:   mainParsed.Skills,
		Rules:        nonNilSlice(ruleFiles),
		References:   nonNilSlice(refFiles),
		Agents:       nonNilSlice(agentFiles),
		HasScripts:   hasScripts,
		HasMCPConfig: hasMCP,
		FileCount:    len(fileList),
	}

	return &ParsedBundle{
		Expert: task.CatalogExpert{
			Slug:         slug,
			Name:         name,
			Subtitle:     subtitle,
			ExpertType:   expertType,
			Category:     category,
			Tags:         nonNilSlice(tags),
			Description:  desc,
			Vibe:         mainParsed.Vibe,
			Emoji:        mainParsed.Emoji,
			Color:        mainParsed.Color,
			QuickPrompts: nonNilSlice(quickPrompts),
			TeamMembers:  teamMembers,
			BundleSHA256: bundleSHA,
			BundleSize:   int64(len(tgz)),
			Bundle:       manifest,
			Source:       task.ExpertMarketplace,
			Provider:     "lumen",
			Version:      strings.TrimSpace(pj.Version),
			Skills:       nonNilSlice(skillNames),
			Prompt:       prompt,
		},
		AvatarBytes:     avatarBytes,
		AvatarMediaType: avatarMedia,
		BundleSHA256:    bundleSHA,
		BundleSize:      int64(len(tgz)),
	}, nil
}

// ReadBundleFile 从 .tar.gz 专家包中安全读取单个相对路径文件内容。
func ReadBundleFile(tgz []byte, relPath string) ([]byte, error) {
	want, err := cleanBundleRelPath(relPath)
	if err != nil || want == "" {
		return nil, errors.New("非法的包内文件路径")
	}
	gz, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return nil, err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, os.ErrNotExist
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		clean, err := cleanBundleRelPath(hdr.Name)
		if err != nil {
			continue
		}
		if clean == want {
			if hdr.Size > MaxReadTextBytes {
				return nil, fmt.Errorf("文件过大（超过 %d KiB）", MaxReadTextBytes>>10)
			}
			return io.ReadAll(io.LimitReader(tr, MaxReadTextBytes))
		}
	}
}

// ExtractBundleToDir 将 .tar.gz 专家包安全、原子地解压到目标独立目录（如 ~/.lumen/experts/<slug>）。
// 所有文件（含专家专属 skills/、rules/、references/、scripts/）严格限制在 destDir 内，
// 绝不触碰本机全局 skills 目录。
func ExtractBundleToDir(tgz []byte, destDir string, fallbackName string) (*ParsedBundle, error) {
	parsed, err := ParseBundle(tgz, fallbackName)
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(destDir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	tmpDir, err := os.MkdirTemp(parent, ".expert-extract-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	gz, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return nil, err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	count := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		clean, err := cleanBundleRelPath(hdr.Name)
		if err != nil {
			return nil, err
		}
		if clean == "" {
			continue
		}
		count++
		if count > MaxBundleFiles {
			return nil, fmt.Errorf("专家包内文件数超过上限（%d）", MaxBundleFiles)
		}
		if hdr.Size > MaxSingleFileBytes {
			return nil, fmt.Errorf("包内文件 %s 过大", clean)
		}
		target := filepath.Join(tmpDir, filepath.FromSlash(clean))
		// 二次校验防止越界写出 tmpDir
		relCheck, err := filepath.Rel(tmpDir, target)
		if err != nil || strings.HasPrefix(relCheck, "..") {
			return nil, fmt.Errorf("非法路径：%s", clean)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return nil, err
		}
		_, copyErr := io.Copy(f, io.LimitReader(tr, MaxSingleFileBytes))
		closeErr := f.Close()
		if copyErr != nil {
			return nil, copyErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
	}

	if err := os.RemoveAll(destDir); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpDir, destDir); err != nil {
		return nil, err
	}
	return parsed, nil
}

func cleanBundleRelPath(raw string) (string, error) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	for strings.HasPrefix(s, "./") {
		s = strings.TrimPrefix(s, "./")
	}
	if s == "" || s == "." {
		return "", nil
	}
	if strings.HasPrefix(s, "/") || (len(s) >= 2 && s[1] == ':') {
		return "", fmt.Errorf("压缩包包含非法绝对路径：%s", raw)
	}
	cleaned := path.Clean(s)
	if cleaned == "." || cleaned == "" {
		return "", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("压缩包包含路径穿越：%s", raw)
	}
	return cleaned, nil
}

func mapCategoryID(catID string) string {
	s := strings.ToLower(strings.TrimSpace(catID))
	switch {
	case strings.Contains(s, "product"):
		return "product"
	case strings.Contains(s, "engineer"), strings.Contains(s, "quality"), strings.Contains(s, "security"), strings.Contains(s, "tencent"):
		return "engineering"
	case strings.Contains(s, "design"), strings.Contains(s, "game"), strings.Contains(s, "spatial"):
		return "design"
	case strings.Contains(s, "data"), strings.Contains(s, "ai"):
		return "data"
	case strings.Contains(s, "content"), strings.Contains(s, "creative"):
		return "content"
	case strings.Contains(s, "market"), strings.Contains(s, "growth"), strings.Contains(s, "sales"), strings.Contains(s, "commerce"):
		return "marketing"
	case strings.Contains(s, "operat"), strings.Contains(s, "hr"), strings.Contains(s, "finance"), strings.Contains(s, "consult"), strings.Contains(s, "global"), strings.Contains(s, "school"):
		return "operations"
	default:
		return "general"
	}
}

func pickLocalizedText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err == nil {
		for _, k := range []string{"zh", "zh-CN", "zh_CN", "en"} {
			if v := strings.TrimSpace(m[k]); v != "" {
				return v
			}
		}
		for _, v := range m {
			if strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}

func pickLocalizedList(raw json.RawMessage, limit int) []string {
	if len(raw) == 0 {
		return nil
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil
	}
	out := make([]string, 0, len(arr))
	seen := map[string]bool{}
	for _, item := range arr {
		txt := pickLocalizedText(item)
		if txt == "" || seen[txt] {
			continue
		}
		seen[txt] = true
		out = append(out, txt)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func isImageExt(p string) bool {
	ext := strings.ToLower(path.Ext(p))
	return ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp" || ext == ".gif" || ext == ".svg"
}

func detectImageMIME(p string) string {
	if mt := mime.TypeByExtension(strings.ToLower(path.Ext(p))); mt != "" {
		return mt
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".svg":
		return "image/svg+xml"
	default:
		return "image/png"
	}
}

func nonNilSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
