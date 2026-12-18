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

// macOS .app Bundle 查找顺序：LUMEN_DEFAULT_HOST → 设备配置目录 → MacOS 同级 →
// .app 同级外置 defaults.json → .app/Contents/Resources/defaults.json。
func TestDefaultServerURLMacAppBundle(t *testing.T) {
	oldExe, oldCfg := executablePath, configDirectory
	t.Cleanup(func() {
		executablePath, configDirectory = oldExe, oldCfg
	})
	rootDir, cfgDir := t.TempDir(), t.TempDir()
	appDir := filepath.Join(rootDir, "Lumen.app")
	exePath := filepath.Join(appDir, "Contents", "MacOS", "lumen")
	executablePath = func() (string, error) { return exePath, nil }
	configDirectory = func() (string, error) { return cfgDir, nil }
	t.Setenv("LUMEN_DEFAULT_HOST", "")

	// 1) 仅有 .app/Contents/Resources/defaults.json（拖走单独的 .app 也能生效）。
	resDefaults := filepath.Join(appDir, "Contents", "Resources", "defaults.json")
	writeDefaults(t, resDefaults, "https://bundle-resources.example.com")
	if got := DefaultServerURL(); got != "https://bundle-resources.example.com" {
		t.Fatalf("应读 .app/Contents/Resources/defaults.json，得到 %q", got)
	}

	// 2) .app 同级外置 defaults.json 优先于 Resources 内置配置。
	siblingDefaults := filepath.Join(rootDir, "defaults.json")
	writeDefaults(t, siblingDefaults, "https://bundle-sibling.example.com")
	if got := DefaultServerURL(); got != "https://bundle-sibling.example.com" {
		t.Fatalf(".app 同级 defaults.json 应优先于 Resources，得到 %q", got)
	}

	// 3) 设备配置目录覆盖 .app 外置与内置配置。
	writeDefaults(t, filepath.Join(cfgDir, "defaults.json"), "https://user-config.example.com")
	if got := DefaultServerURL(); got != "https://user-config.example.com" {
		t.Fatalf("设备配置目录应覆盖 .app 配置，得到 %q", got)
	}

	// 4) 外置与配置目录均损坏时应回退到 Resources/defaults.json。
	if err := os.WriteFile(filepath.Join(cfgDir, "defaults.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(siblingDefaults, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DefaultServerURL(); got != "https://bundle-resources.example.com" {
		t.Fatalf("上层损坏应回退到 Resources/defaults.json，得到 %q", got)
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
