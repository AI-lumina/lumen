package client

import "testing"

// 槽值的两个键名格式：环境变量与 keyring。团队仓库对账（mcp/*.yaml 的
// {{lumen-secret:槽}}）按这两个约定解析，钉住不漂移。
func TestSecretNames(t *testing.T) {
	if got := SecretEnvName("DEMO_K"); got != "LUMEN_SECRET_DEMO_K" {
		t.Errorf("SecretEnvName = %q", got)
	}
	if got := SecretKeyringName("sh1", "DEMO_K"); got != "secret:sh1:DEMO_K" {
		t.Errorf("SecretKeyringName = %q", got)
	}
}

// LoadSecret 的环境变量兜底（keyring 无条目时）。空串环境变量不算值：
// 返回 ("", nil)，调用方据空值记 needs_secret，而不是把空串写进配置。
func TestLoadSecretEnvFallback(t *testing.T) {
	t.Setenv("LUMEN_SECRET_DEMO_K", "env-value")
	if v, err := LoadSecret("no-such-share", "DEMO_K"); err != nil || v != "env-value" {
		t.Errorf("env fallback = %q, %v", v, err)
	}

	t.Setenv("LUMEN_SECRET_DEMO_K", "   ")
	if v, err := LoadSecret("no-such-share", "DEMO_K"); err != nil || v != "" {
		t.Errorf("空白环境变量应视为没有值 = %q, %v", v, err)
	}

	t.Setenv("LUMEN_SECRET_DEMO_K", "")
	if v, err := LoadSecret("no-such-share", "DEMO_K"); err != nil || v != "" {
		t.Errorf("未设值应返回空且无错 = %q, %v", v, err)
	}
}
