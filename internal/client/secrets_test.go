package client

import (
	"testing"
)

// 密钥槽取值顺序：OS keyring → 进程环境变量。env 兜底路径不依赖 keyring
// 可用性（keyring 里没有这条目就走 env）。
func TestSecretEnvFallback(t *testing.T) {
	id := "share-test-env-fallback"
	t.Setenv(SecretEnvName("TEST_SLOT"), "from-env")
	v, err := LoadSecret(id, "TEST_SLOT")
	if err != nil || v != "from-env" {
		t.Fatalf("v=%q err=%v", v, err)
	}

	// 空环境变量不算值，不外泄
	t.Setenv(SecretEnvName("TEST_SLOT"), "")
	v, err = LoadSecret(id, "TEST_SLOT")
	if err != nil || v != "" {
		t.Fatalf("empty env should not leak: v=%q", v)
	}
}

// 真实 OS keyring 的往返（CI/沙箱可能不可用：可用则往返一致，不可用跳过）。
func TestSecretKeyringRoundTrip(t *testing.T) {
	id := "share-test-keyring"
	slot := "ROUND"
	// 隔离 env 兜底，往返断言只看 keyring
	t.Setenv(SecretEnvName(slot), "")
	if err := SaveSecret(id, slot, "val"); err != nil {
		t.Skip("keyring unavailable:", err)
	}
	t.Cleanup(func() { DeleteSecret(id, slot) })

	v, err := LoadSecret(id, slot)
	if err != nil || v != "val" {
		t.Fatalf("v=%q err=%v", v, err)
	}
	if err := DeleteSecret(id, slot); err != nil {
		t.Fatal(err)
	}
	if v, err := LoadSecret(id, slot); err != nil || v != "" {
		t.Fatalf("after delete v=%q err=%v, want empty", v, err)
	}
}

// keyring 名与 env 名的格式（主设计 §7.8）：service 固定 lumen，user 键
// secret:<shareID>:<槽名>，与 token 的 host 键不冲突。
func TestSecretNames(t *testing.T) {
	if got := SecretKeyringName("abc", "OPENAI_API_KEY"); got != "secret:abc:OPENAI_API_KEY" {
		t.Fatalf("keyring name = %q", got)
	}
	if got := SecretEnvName("OPENAI_API_KEY"); got != "LUMEN_SECRET_OPENAI_API_KEY" {
		t.Fatalf("env name = %q", got)
	}
}
