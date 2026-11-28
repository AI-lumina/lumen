package client

import "testing"

// parseDefaults 解析内嵌的客户端默认配置：serverURL 为空 / 缺字段 / JSON 损坏
// 都回退为空串（调用方回退到交互式输入），绝不因配置文件问题 panic。
func TestParseDefaults(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"ok", `{"serverURL":"https://lumen.darkchaser.com"}`, "https://lumen.darkchaser.com"},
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

// 内嵌的 defaults.json 是打包时的服务器默认地址：非空且必须是 https。
// （构建配置断言——改地址时这个测试强迫开发者明确知道自己在改所有客户端的默认登录目标。）
func TestDefaultServerURL(t *testing.T) {
	got := DefaultServerURL()
	if got == "" {
		t.Fatal("DefaultServerURL is empty; defaults.json missing or invalid")
	}
	const want = "https://lumen.darkchaser.com"
	if got != want {
		t.Fatalf("DefaultServerURL = %q, want %q", got, want)
	}
}
