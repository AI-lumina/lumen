package share

import (
	"bytes"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// skill 目录的内容清单（设计文档 §7.2、§7.3）。content_sha 是清单的指纹：按路径
// 排序后的文件列表的 sha256，相同内容必得相同的值。排除项不进清单，所以它们
// 的变化不算内容变化。

// SkillFile 是 skill 目录里的一个文件。
type SkillFile struct {
	Path       string `json:"path"` // 相对 skill 目录，斜杠分隔
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
	Executable bool   `json:"executable"`
}

// SkillManifest 是 skill 目录的内容清单，也是 wire 上 skill 版本定义的形态。
type SkillManifest struct {
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	Files       []SkillFile `json:"files"`
}

// ContentSHA 是清单的指纹。
func (m SkillManifest) ContentSHA() string {
	files := m.Files
	if len(files) == 0 {
		// nil 与空切片统一按 [] 序列化，指纹一致。
		files = []SkillFile{}
	} else {
		files = slices.Clone(files)
		slices.SortFunc(files, func(a, b SkillFile) int { return strings.Compare(a.Path, b.Path) })
	}
	b, err := canonicalJSON(files)
	if err != nil {
		return ""
	}
	return sha256Hex(b)
}

// TotalSize 是清单里文件的总字节数。
func (m SkillManifest) TotalSize() int64 {
	var n int64
	for _, f := range m.Files {
		n += f.Size
	}
	return n
}

// excludedDirs 是不进清单的目录：版本控制的内部目录与可重建的依赖产物。
var excludedDirs = map[string]bool{
	".git": true, "node_modules": true, "__pycache__": true, ".venv": true,
}

// SkillExcluded 判断相对路径（斜杠分隔）是否不进清单：路径里任何一段命中排除
// 目录，或最后一段命中排除文件。
func SkillExcluded(relPath string) bool {
	for _, seg := range strings.Split(relPath, "/") {
		if excludedDirs[seg] {
			return true
		}
	}
	base := path.Base(relPath)
	return base == ".DS_Store" || strings.HasSuffix(base, ".pyc")
}

// execExts 是 Windows 上推断可执行位用的扩展名。
var execExts = map[string]bool{
	".exe": true, ".bat": true, ".cmd": true, ".com": true, ".sh": true,
}

// ExecutableByExt 是 Windows 上的可执行位：没有 mode，按扩展名推断。
func ExecutableByExt(name string) bool { return execExts[strings.ToLower(path.Ext(name))] }

// maxDescription 是 description 的上限，清单与预览里只需要开头一段。
const maxDescription = 1024

// ParseFrontmatter 读 SKILL.md 的 YAML front matter，取顶层的 name 与 description。
// 只认这两个键；单行值与 >、| 块标量都支持，引号去掉。读不到返回空串。
func ParseFrontmatter(markdown []byte) (name, description string) {
	text := strings.ReplaceAll(string(bytes.TrimPrefix(markdown, []byte("\xef\xbb\xbf"))), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimRight(lines[0], " \t") != "---" {
		return "", ""
	}
	for i := 1; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimRight(line, " \t")
		if trimmed == "---" || trimmed == "..." {
			break
		}
		// 顶层键顶格写；缩进的行属于上一个键的块或嵌套表。
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			continue
		}
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		var val string
		if rest = strings.TrimSpace(rest); rest == "" || rest[0] == '>' || rest[0] == '|' {
			var parts []string
			for i+1 < len(lines) && (lines[i+1] != "" && (lines[i+1][0] == ' ' || lines[i+1][0] == '\t')) {
				i++
				parts = append(parts, strings.TrimSpace(lines[i]))
			}
			val = strings.Join(parts, " ")
		} else {
			val = unquote(rest)
		}
		switch strings.TrimSpace(key) {
		case "name":
			if name == "" {
				name = val
			}
		case "description":
			if description == "" {
				description = val
			}
		}
	}
	return name, description
}

// unquote 去掉 YAML 单行值首尾成对的引号。
func unquote(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// ClipDescription 把 description 截到 maxDescription 个字节，截断处补省略号。
// 按字节切会落在多字节字符中间，回退到符界再补，结果保持合法 UTF-8。
func ClipDescription(d string) string {
	if len(d) <= maxDescription {
		return d
	}
	b := d[:maxDescription]
	for len(b) > 0 {
		r, size := utf8.DecodeLastRuneInString(b)
		if r != utf8.RuneError || size > 1 {
			break
		}
		b = b[:len(b)-1]
	}
	return b + "…"
}
