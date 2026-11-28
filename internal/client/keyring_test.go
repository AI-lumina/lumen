package client

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// keyring 测试只用 MemoryStore（真实 keyring 在 CI/无头环境会弹窗或失败）；
// KeyringStore 是对 go-keyring 的纯薄包装，不单测。

func TestMemoryStoreRoundtrip(t *testing.T) {
	st := NewMemoryStore()
	if _, err := st.Load("h1"); !errors.Is(err, ErrNoToken) {
		t.Fatalf("missing load err = %v, want ErrNoToken", err)
	}
	if err := st.Save("h1", "tok1"); err != nil {
		t.Fatal(err)
	}
	got, err := st.Load("h1")
	if err != nil || got != "tok1" {
		t.Fatalf("load = %q, %v", got, err)
	}
	if err := st.Save("h1", "tok2"); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Load("h1"); got != "tok2" {
		t.Fatalf("upsert = %q", got)
	}
	if err := st.Delete("h1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load("h1"); !errors.Is(err, ErrNoToken) {
		t.Fatalf("after delete err = %v, want ErrNoToken", err)
	}
	// Delete 不存在的条目是幂等 no-op
	if err := st.Delete("h1"); err != nil {
		t.Fatalf("idempotent delete: %v", err)
	}
}

func TestServerConfigRoundtrip(t *testing.T) {
	dir := useConfigDir(t)

	// 无文件 → 空 host（未配置过服务器）
	sc, err := LoadServerConfig()
	if err != nil {
		t.Fatal(err)
	}
	if sc.Host != "" {
		t.Fatalf("fresh host = %q, want empty", sc.Host)
	}

	if err := SaveServerConfig(ServerConfig{Host: "http://127.0.0.1:3000"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "server.json")); err != nil {
		t.Fatalf("server.json not written: %v", err)
	}
	sc, err = LoadServerConfig()
	if err != nil {
		t.Fatal(err)
	}
	if sc.Host != "http://127.0.0.1:3000" {
		t.Fatalf("host = %q", sc.Host)
	}
}

// LoadAuth：host 来自 server.json、token 来自注入的 SecretStore；
// 任一缺失报 ErrNoToken。
func TestLoadAuth(t *testing.T) {
	useConfigDir(t)
	mem := NewMemoryStore()

	if _, _, err := LoadAuthWith(mem); !errors.Is(err, ErrNoToken) {
		t.Fatalf("no host: err = %v, want ErrNoToken", err)
	}
	if err := SaveServerConfig(ServerConfig{Host: "http://s1"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadAuthWith(mem); !errors.Is(err, ErrNoToken) {
		t.Fatalf("no token: err = %v, want ErrNoToken", err)
	}
	if err := mem.Save("http://s1", "tok"); err != nil {
		t.Fatal(err)
	}
	host, token, err := LoadAuthWith(mem)
	if err != nil || host != "http://s1" || token != "tok" {
		t.Fatalf("auth = %q %q %v", host, token, err)
	}
}

// LUMEN_TOKEN 环境变量在 keyring 无 token 时作为回退（调试/CI 注入口）。
func TestLoadAuthEnvTokenFallback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LUMEN_CONFIG_DIR", dir)
	t.Setenv("LUMEN_TOKEN", "env-token-123")
	if err := SaveServerConfig(ServerConfig{Host: "test.local"}); err != nil {
		t.Fatal(err)
	}
	// MemoryStore 为空 → 走 env 回退
	host, token, err := LoadAuthWith(&MemoryStore{secrets: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	if host != "test.local" || token != "env-token-123" {
		t.Fatalf("got %s/%s", host, token)
	}
	// keyring 有 token 时优先于 env
	mem := &MemoryStore{secrets: map[string]string{"test.local": "keyring-token"}}
	_, token2, err := LoadAuthWith(mem)
	if err != nil {
		t.Fatal(err)
	}
	if token2 != "keyring-token" {
		t.Fatalf("keyring should take priority, got %s", token2)
	}
}

// ClearAuthWith：删 keyring 条目 + server.json host 置空 → LoadAuthWith 回 ErrNoToken。
func TestClearAuthWith(t *testing.T) {
	useConfigDir(t)
	store := NewMemoryStore()
	host := "http://127.0.0.1:3990"
	if err := store.Save(host, "tok"); err != nil {
		t.Fatal(err)
	}
	if err := SaveServerConfig(ServerConfig{Host: host}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadAuthWith(store); err != nil {
		t.Fatalf("pre-clear load: %v", err)
	}

	if err := ClearAuthWith(store, host); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadAuthWith(store); !errors.Is(err, ErrNoToken) {
		t.Fatalf("post-clear load err = %v, want ErrNoToken", err)
	}
	sc, err := LoadServerConfig()
	if err != nil || sc.Host != "" {
		t.Fatalf("server.json host = %q, %v; want empty", sc.Host, err)
	}
}
