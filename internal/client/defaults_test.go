package client

import (
	"os"
	"path/filepath"
	"testing"
)

// parseDefaults 解析默认配置：serverURL 为空 / 缺字段 / JSON 损坏都回退为空串
// （调用方回退到交互式输入），绝不因配置文件问题 panic。
func TestParseDefaults(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"ok", `{"serverURL":"https://lumen.darkchaser.com"}`, "https://lumen.darkchaser.com"},
		{"trimmed", `{"serverURL":"  http://127.0.0.1:3000 "}`, "http://127.0.0.1:3000"},
		{"empty value", `{"serverURL":""}`, ""},
		{"missing field", `{}`, ""},
		{"broken json", `not json`, ""},
	}
	for _, c := range cases {
		if got := parseDefaults([]byte(c.in)); got != c.want {
			t.Errorf("%s: parseDefaults = %q, want %q", c.name, got, c.want)
		}
	}
}

// 默认服务器地址的查找顺序：环境变量 → 设备配置目录 → 可执行文件旁边 → 空。
// 用注入的配置目录 / 可执行路径 + 临时文件，不依赖真实的安装位置。
func TestDefaultServerURLResolution(t *testing.T) {
	oldExe, oldCfg := executablePath, configDirectory
	t.Cleanup(func() {
		executablePath, configDirectory = oldExe, oldCfg
	})
	exeDir, cfgDir := t.TempDir(), t.TempDir()
	executablePath = func() (string, error) { return filepath.Join(exeDir, "lumen.exe"), nil }
	configDirectory = func() (string, error) { return cfgDir, nil }
	t.Setenv("LUMEN_DEFAULT_HOST", "")

	// 1) 都没有 → 空（登录页回退手填）。
	if got := DefaultServerURL(); got != "" {
		t.Fatalf("空环境应返回空串，得到 %q", got)
	}

	// 2) 包内 defaults.json（可执行文件旁边）。
	writeDefaults(t, filepath.Join(exeDir, "defaults.json"), "https://lumen.darkchaser.com")
	if got := DefaultServerURL(); got != "https://lumen.darkchaser.com" {
		t.Fatalf("应读安装目录旁的 defaults.json，得到 %q", got)
	}

	// 3) 设备配置目录覆盖包内默认值。
	writeDefaults(t, filepath.Join(cfgDir, "defaults.json"), "http://127.0.0.1:3100")
	if got := DefaultServerURL(); got != "http://127.0.0.1:3100" {
		t.Fatalf("配置目录应覆盖安装包默认值，得到 %q", got)
	}

	// 4) 坏文件按「没有」处理，回退到下一层。
	if err := os.WriteFile(filepath.Join(cfgDir, "defaults.json"), []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DefaultServerURL(); got != "https://lumen.darkchaser.com" {
		t.Fatalf("坏文件应回退到安装目录，得到 %q", got)
	}

	// 5) 环境变量最优先（--host / 测试的显式覆盖）。
	t.Setenv("LUMEN_DEFAULT_HOST", "http://127.0.0.1:3200")
	if got := DefaultServerURL(); got != "http://127.0.0.1:3200" {
		t.Fatalf("环境变量应最优先，得到 %q", got)
	}
}

func writeDefaults(t *testing.T, path, url string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"serverURL":"`+url+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}
