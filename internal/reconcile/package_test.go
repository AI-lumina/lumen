package reconcile

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lumen/internal/share"
)

func shareInspect(data []byte) ([]share.ArchiveEntry, map[string][]byte, error) {
	return share.InspectArchive(data)
}

func verDefinitionFiles(t *testing.T, ver share.ShareVersion) []share.SkillFile {
	t.Helper()
	var m share.SkillManifest
	if err := json.Unmarshal([]byte(ver.Definition), &m); err != nil {
		t.Fatal(err)
	}
	return m.Files
}

// T2：打包——排除规则、ContentSHA 与分享 prepareSkill 同源（同内容同指纹）、
// redact 命中阻断（不回显值）、版本号接账本旧值。

func writeSkillDir(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPackageSkillDeterministicSHA(t *testing.T) {
	dir := t.TempDir()
	writeSkillDir(t, dir, map[string]string{
		"SKILL.md":     "---\nname: demo\ndescription: demo\n---\n# hi\n",
		"scripts/x.sh": "echo hi\n",
	})
	entry := SkillEntry{Name: "demo", Dir: dir, Description: "demo"}

	ver1, archive1, err := packageSkill(entry, 0)
	if err != nil {
		t.Fatal(err)
	}
	ver2, archive2, err := packageSkill(entry, 4)
	if err != nil {
		t.Fatal(err)
	}
	if ver1.ContentSHA != ver2.ContentSHA || string(archive1) != string(archive2) {
		t.Fatal("同内容两次打包指纹与字节都应一致")
	}
	if ver1.Version != 1 || ver2.Version != 5 {
		t.Fatalf("version = %d / %d，应各接旧值+1", ver1.Version, ver2.Version)
	}
	if ver1.ArchiveSHA == "" || ver1.Name != "demo" || ver1.Kind != "skill" {
		t.Fatalf("ver = %+v", ver1)
	}
	// 归档能过接收端检验，且解包内容与原文件一致
	entries, contents, err := shareInspect(archive1)
	if err != nil {
		t.Fatalf("归档不合规：%v", err)
	}
	if string(contents["SKILL.md"]) != "---\nname: demo\ndescription: demo\n---\n# hi\n" {
		t.Fatalf("SKILL.md 内容不符：%q", contents["SKILL.md"])
	}
	if len(entries) != 2 {
		t.Fatalf("归档条目 = %d", len(entries))
	}
}

func TestPackageSkillExcludesVCSAndJunk(t *testing.T) {
	dir := t.TempDir()
	writeSkillDir(t, dir, map[string]string{
		"SKILL.md":          "---\nname: demo\ndescription: d\n---\n",
		".git/config":       "[core]\n",
		"node_modules/x.js": "js\n",
		"__pycache__/a.pyc": "py\n",
		".DS_Store":         "\x00",
		"keep.txt":          "留下\n",
	})
	ver, _, err := packageSkill(SkillEntry{Name: "demo", Dir: dir}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range verDefinitionFiles(t, ver) {
		switch f.Path {
		case ".git/config", "node_modules/x.js", "__pycache__/a.pyc", ".DS_Store":
			t.Fatalf("%s 不应进包", f.Path)
		case "keep.txt", "SKILL.md":
			// 应该在
		default:
			t.Fatalf("意外的文件 %s", f.Path)
		}
	}
}

func TestPackageSkillBlockedNoEcho(t *testing.T) {
	dir := t.TempDir()
	writeSkillDir(t, dir, map[string]string{
		"SKILL.md":  "---\nname: demo\ndescription: d\n---\n",
		"creds.txt": "api_key = \"sk-ant-abcdefghijklmnopqrst\"\n",
	})
	_, _, err := packageSkill(SkillEntry{Name: "demo", Dir: dir}, 0)
	var blocked *BlockedError
	if !errors.As(err, &blocked) {
		t.Fatalf("应 Blocked，得到 %v", err)
	}
	if !strings.Contains(blocked.Detail, "creds.txt:1") {
		t.Fatalf("detail 应含文件与行号：%q", blocked.Detail)
	}
	if strings.Contains(blocked.Detail, "sk-ant") {
		t.Fatalf("detail 绝不能回显值：%q", blocked.Detail)
	}
}

func TestPackageSkillEmptyDir(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := packageSkill(SkillEntry{Name: "demo", Dir: dir}, 0); err == nil {
		t.Fatal("空目录应报错")
	}
}
