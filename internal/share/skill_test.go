package share

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestManifestContentSHA(t *testing.T) {
	files := []SkillFile{
		{Path: "SKILL.md", SHA256: "a1", Size: 10, Executable: false},
		{Path: "scripts/run.sh", SHA256: "b2", Size: 20, Executable: true},
		{Path: "refs/x.md", SHA256: "c3", Size: 30},
	}
	m := SkillManifest{Name: "demo", Description: "d", Files: files}

	if m.ContentSHA() == "" {
		t.Fatal("ContentSHA 为空")
	}
	// 文件顺序与 description 都不影响指纹。
	shuffled := SkillManifest{Name: "demo", Description: "别的描述", Files: []SkillFile{files[2], files[0], files[1]}}
	if shuffled.ContentSHA() != m.ContentSHA() {
		t.Errorf("打乱顺序后指纹变了：%s vs %s", shuffled.ContentSHA(), m.ContentSHA())
	}
	// 任一字段变化都改变指纹。
	for i := range files {
		altered := SkillManifest{Files: append([]SkillFile(nil), files...)}
		switch i {
		case 0:
			altered.Files[0].SHA256 = "zz"
		case 1:
			altered.Files[1].Executable = false
		case 2:
			altered.Files[2].Size++
		}
		if altered.ContentSHA() == m.ContentSHA() {
			t.Errorf("第 %d 个文件变了，指纹没变", i)
		}
	}
	if m.TotalSize() != 60 {
		t.Errorf("TotalSize = %d, want 60", m.TotalSize())
	}
}

// nil 与空切片要得到同一指纹：统一按 [] 序列化，不变量由 ContentSHA 自己保证。
func TestManifestEmptyFilesFingerprint(t *testing.T) {
	nilFiles := SkillManifest{Name: "x"}
	emptyFiles := SkillManifest{Name: "x", Files: []SkillFile{}}
	if nilFiles.ContentSHA() == "" {
		t.Fatal("ContentSHA 为空")
	}
	if nilFiles.ContentSHA() != emptyFiles.ContentSHA() {
		t.Errorf("nil 与空切片指纹不同：%s vs %s", nilFiles.ContentSHA(), emptyFiles.ContentSHA())
	}
}

func TestSkillExcluded(t *testing.T) {
	cases := map[string]bool{
		".git/HEAD": true, "node_modules/x/index.js": true, "__pycache__/a.pyc": true,
		".venv/bin/python": true, "scripts/.DS_Store": true, "scripts/a.pyc": true,
		"SKILL.md": false, "scripts/run.sh": false, ".gitignore": false, "node_modules.json": false,
	}
	for in, want := range cases {
		if got := SkillExcluded(in); got != want {
			t.Errorf("SkillExcluded(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestExecutableByExt(t *testing.T) {
	for _, n := range []string{"run.sh", "a.EXE", "x.bat"} {
		if !ExecutableByExt(n) {
			t.Errorf("%s 应当可执行", n)
		}
	}
	for _, n := range []string{"SKILL.md", "a.py", "run"} {
		if ExecutableByExt(n) {
			t.Errorf("%s 不应当可执行", n)
		}
	}
}

func TestParseFrontmatter(t *testing.T) {
	cases := []struct {
		name               string
		in                 string
		wantName, wantDesc string
	}{
		{"单行", "---\nname: codebase-visualizer\ndescription: Generate an interactive tree view.\n---\n\n# Body\n", "codebase-visualizer", "Generate an interactive tree view."},
		{"引号与冒号", "---\nname: \"x\"\ndescription: 'Use when: the repo is new'\n---\n", "x", "Use when: the repo is new"},
		{"折叠块标量", "---\ndescription: >\n  First line\n  second line\nname: y\n---\n", "y", "First line second line"},
		{"CRLF 与 BOM", "\xef\xbb\xbf---\r\nname: z\r\ndescription: d\r\n---\r\n", "z", "d"},
		{"没有 front matter", "# Title\n", "", ""},
		{"嵌套键不算顶层", "---\nmetadata:\n  name: nested\ndescription: top\n---\n", "", "top"},
		{"先出现的值优先", "---\nname: a\nname: b\n---\n", "a", ""},
		{"空值不吞下一个键", "---\nname:\ndescription: d\n---\n", "", "d"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			name, desc := ParseFrontmatter([]byte(c.in))
			if name != c.wantName || desc != c.wantDesc {
				t.Errorf("got (%q, %q), want (%q, %q)", name, desc, c.wantName, c.wantDesc)
			}
		})
	}
}

func TestClipDescription(t *testing.T) {
	if got := ClipDescription("短"); got != "短" {
		t.Errorf("短描述不该变：%q", got)
	}
	got := ClipDescription(string(make([]byte, maxDescription+10)))
	if len(got) != len("…")+maxDescription {
		t.Errorf("长度 = %d, want %d", len(got), len("…")+maxDescription)
	}
	// 按字节截断不能切碎多字节字符：回退到符界后结果仍是合法 UTF-8。
	got = ClipDescription(strings.Repeat("汉", 400))
	if !utf8.ValidString(got) {
		t.Errorf("截断结果不是合法 UTF-8")
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("截断结果缺省略号")
	}
}

func TestMCPSpecCanonicalAndClone(t *testing.T) {
	// nil 与空的 map、slice 得到相同的字节。
	withNil := MCPSpec{Name: "a", Transport: "stdio"}
	withEmpty := MCPSpec{Name: "a", Transport: "stdio", Args: []string{}, Env: map[string]string{}}
	if string(mustCanonical(t, withNil)) != `{"name":"a","transport":"stdio"}` {
		t.Errorf("意外的规范化结果：%s", mustCanonical(t, withNil))
	}
	if withNil.ContentSHA() != withEmpty.ContentSHA() {
		t.Errorf("nil 与空值的指纹不同")
	}
	// map 的键排序。
	m := MCPSpec{Name: "a", Transport: "stdio", Env: map[string]string{"B": "2", "A": "1"}}
	if want := `{"name":"a","transport":"stdio","env":{"A":"1","B":"2"}}`; string(mustCanonical(t, m)) != want {
		t.Errorf("Canonical = %s, want %s", mustCanonical(t, m), want)
	}
	// Clone 是深拷贝。
	c := m.Clone()
	c.Env["A"] = "改了"
	c.Args = append(c.Args, "x")
	if m.Env["A"] != "1" || len(m.Args) != 0 {
		t.Errorf("Clone 没有深拷贝：%v %v", m.Env, m.Args)
	}
}

func TestValidName(t *testing.T) {
	for _, n := range []string{"..", ".", ".hidden", "a..b", "a/b", "a\\b", "a b", "上下文", "", "a:b", "-x", string(make([]byte, maxNameLen+1)),
		// Win32 剥掉尾随点：os.Mkdir("a.") 实际建出 "a"，会静默冲突；
		// 保留设备名 mkdir 直接失败。
		"a.", "con.", "CON", "com1", "aux"} {
		if ValidName(n) {
			t.Errorf("%q 不该是合法名字", n)
		}
	}
	for _, n := range []string{"codebase-visualizer", "a.b_c-1", "x", "_x", "a.b.c", "conan"} {
		if !ValidName(n) {
			t.Errorf("%q 该是合法名字", n)
		}
	}
	if !reflect.DeepEqual([]string{KindSkill, KindMCP}, []string{"skill", "mcp"}) {
		t.Error("Kind 常量被改了")
	}
}

func mustCanonical(t *testing.T, s MCPSpec) []byte {
	t.Helper()
	b, err := s.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	return b
}
