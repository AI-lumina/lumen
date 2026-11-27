package share

import (
	"reflect"
	"strings"
	"testing"
)

// fakeLooks 是测试用的密钥判定：fake_ 开头的值像密钥。
func fakeLooks(v string) bool { return strings.HasPrefix(v, "fake_") }

func TestSensitiveName(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"API_KEY", true}, {"GITHUB_TOKEN", true}, {"api-key", true}, {"X-Api-Key", true},
		{"Authorization", true}, {"Proxy-Authorization", true}, {"Cookie", true}, {"author", false},
		{"NODE_ENV", false}, {"DEBUG", false},
		{"CLIENTSECRET", true}, {"AUTHTOKEN", true}, {"auth", true}, {"OAUTH", true},
		{"PASSWORD", true}, {"CLIENT_CERT", true}, {"CERTIFICATE", false}, {"CREDENTIALS", true},
		{"aws_secret_access_key", true}, {"PRIVATE_KEY", true}, {"PWD", true}, {"", false},
	}
	for _, c := range cases {
		if got := SensitiveName(c.name); got != c.want {
			t.Errorf("SensitiveName(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSlotName(t *testing.T) {
	cases := map[string]string{
		"token": "TOKEN", "api-key": "API_KEY", "X-Api.Key": "X_API_KEY",
		"  -- Authorization ": "AUTHORIZATION", "中文": "", "a__b": "A__B",
	}
	for in, want := range cases {
		if got := SlotName(in); got != want {
			t.Errorf("SlotName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSecretSlot(t *testing.T) {
	if slot, ok := SecretSlot(SecretRef("A_B")); !ok || slot != "A_B" {
		t.Errorf("SecretSlot(SecretRef) = %q, %v", slot, ok)
	}
	for _, v := range []string{"", "Bearer {{lumen-secret:A}}", "{{lumen-secret:a}}", "${A}"} {
		if _, ok := SecretSlot(v); ok {
			t.Errorf("SecretSlot(%q) 应当不匹配", v)
		}
	}
}

// TestExtractSecrets 覆盖设计文档 §7.3 的四类位置。leak 为 true 的用例额外断言
// 不变量：提取后的定义里不含任何原始密钥值。
func TestExtractSecrets(t *testing.T) {
	cases := []struct {
		name     string
		in       MCPSpec
		wantJSON string
		wantSlot []string
		wantLeft []string
		leak     bool
	}{
		{
			name:     "env 的名字命中敏感词",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "npx", Env: map[string]string{"API_KEY": "fake_v1", "PATH": "/usr/bin"}},
			wantJSON: `{"name":"a","transport":"stdio","command":"npx","env":{"API_KEY":"{{lumen-secret:API_KEY}}","PATH":"/usr/bin"}}`,
			wantSlot: []string{"API_KEY"}, leak: true,
		},
		{
			name:     "env 的值像密钥而名字不敏感",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "npx", Env: map[string]string{"NOTE": "fake_v1"}},
			wantJSON: `{"name":"a","transport":"stdio","command":"npx","env":{"NOTE":"{{lumen-secret:NOTE}}"}}`,
			wantSlot: []string{"NOTE"}, leak: true,
		},
		{
			name:     "整个值是环境变量引用时不动",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "npx", Env: map[string]string{"API_KEY": "${MY_KEY}"}},
			wantJSON: `{"name":"a","transport":"stdio","command":"npx","env":{"API_KEY":"${MY_KEY}"}}`,
		},
		{
			name:     "header 的值成为槽，Bearer 只换掉令牌",
			in:       MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp", Headers: map[string]string{"X-Api-Key": "fake_v1", "Authorization": "Bearer fake_v2", "X-Trace": "on"}},
			wantJSON: `{"name":"a","transport":"http","url":"https://h/mcp","headers":{"Authorization":"Bearer {{lumen-secret:HEADER__AUTHORIZATION}}","X-Api-Key":"{{lumen-secret:HEADER__X_API_KEY}}","X-Trace":"on"}}`,
			wantSlot: []string{"HEADER__AUTHORIZATION", "HEADER__X_API_KEY"}, leak: true,
		},
		{
			name:     "授权头的值没有 scheme 时整个值成为槽",
			in:       MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp", Headers: map[string]string{"Authorization": "not-a-known-pattern"}},
			wantJSON: `{"name":"a","transport":"http","url":"https://h/mcp","headers":{"Authorization":"{{lumen-secret:HEADER__AUTHORIZATION}}"}}`,
			wantSlot: []string{"HEADER__AUTHORIZATION"},
		},
		{
			name:     "header 的名字不敏感，但 Bearer 后面的值像密钥",
			in:       MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp", Headers: map[string]string{"X-Custom": "Bearer fake_v1"}},
			wantJSON: `{"name":"a","transport":"http","url":"https://h/mcp","headers":{"X-Custom":"Bearer {{lumen-secret:HEADER__X_CUSTOM}}"}}`,
			wantSlot: []string{"HEADER__X_CUSTOM"}, leak: true,
		},
		{
			name:     "header 的值已经是一个槽：保留原槽名，并记进槽列表",
			in:       MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp", Headers: map[string]string{"Authorization": "Bearer " + SecretRef("GITHUB_TOKEN")}},
			wantJSON: `{"name":"a","transport":"http","url":"https://h/mcp","headers":{"Authorization":"Bearer {{lumen-secret:GITHUB_TOKEN}}"}}`,
			wantSlot: []string{"GITHUB_TOKEN"},
		},
		{
			name:     "env 的值已经是一个槽：同上",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "node", Env: map[string]string{"HOME": SecretRef("HOME"), "REGION": SecretRef("REGION")}},
			wantJSON: `{"name":"a","transport":"stdio","command":"node","env":{"HOME":"{{lumen-secret:HOME}}","REGION":"{{lumen-secret:REGION}}"}}`,
			wantSlot: []string{"HOME", "REGION"},
		},
		{
			name:     "url 里参数名敏感的 query 参数",
			in:       MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp?token=fake_v1&x=1&flag"},
			wantJSON: `{"name":"a","transport":"http","url":"https://h/mcp?token={{lumen-secret:URL__TOKEN}}&x=1&flag"}`,
			wantSlot: []string{"URL__TOKEN"}, leak: true,
		},
		{
			name: "args 的两种写法",
			in: MCPSpec{Name: "a", Transport: "stdio", Command: "npx",
				Args: []string{"serve", "--token=fake_v1", "--api-key", "fake_v2", "--port", "8080", "-t", "short-ok"}},
			wantJSON: `{"name":"a","transport":"stdio","command":"npx","args":["serve","--token={{lumen-secret:ARG__TOKEN}}","--api-key","{{lumen-secret:ARG__API_KEY}}","--port","8080","-t","short-ok"]}`,
			wantSlot: []string{"ARG__TOKEN", "ARG__API_KEY"}, leak: true,
		},
		{
			name:     "同值不同名各成各的槽",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "npx", Env: map[string]string{"TOKEN": "fake_v1", "B": "fake_v1"}},
			wantJSON: `{"name":"a","transport":"stdio","command":"npx","env":{"B":"{{lumen-secret:B}}","TOKEN":"{{lumen-secret:TOKEN}}"}}`,
			wantSlot: []string{"B", "TOKEN"}, leak: true,
		},
		{
			name:     "command 像密钥却无法成为槽",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "fake_v1"},
			wantJSON: `{"name":"a","transport":"stdio","command":"fake_v1"}`,
			wantLeft: []string{"command"},
		},
		{
			name:     "args 里非参数位置的值像密钥",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "npx", Args: []string{"run", "--note", "fake_v1"}},
			wantJSON: `{"name":"a","transport":"stdio","command":"npx","args":["run","--note","fake_v1"]}`,
			wantLeft: []string{"args[2]"},
		},
		{
			name:     "没有可选字段",
			in:       MCPSpec{Name: "a", Transport: "stdio", Command: "npx"},
			wantJSON: `{"name":"a","transport":"stdio","command":"npx"}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := c.in.ContentSHA()
			got, slots, leftover := ExtractSecrets(c.in, fakeLooks)
			b, err := got.Canonical()
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != c.wantJSON {
				t.Errorf("定义 = %s\nwant  %s", b, c.wantJSON)
			}
			if !reflect.DeepEqual(slots, c.wantSlot) {
				t.Errorf("slots = %v, want %v", slots, c.wantSlot)
			}
			if !reflect.DeepEqual(leftover, c.wantLeft) {
				t.Errorf("leftover = %v, want %v", leftover, c.wantLeft)
			}
			if c.leak && strings.Contains(string(b), "fake_") {
				t.Errorf("提取后的定义里仍有原始密钥值：%s", b)
			}
			if c.in.ContentSHA() != before {
				t.Errorf("ExtractSecrets 改动了入参")
			}
		})
	}
}

func TestExtractSecretsDeterministic(t *testing.T) {
	in := MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp?token=fake_v1",
		Headers: map[string]string{"X-Custom": "Bearer fake_v2", "X-Api-Key": "fake_v3"}}
	var first string
	var firstSlots []string
	for i := 0; i < 20; i++ {
		got, slots, _ := ExtractSecrets(in, fakeLooks)
		sha := got.ContentSHA()
		if i == 0 {
			first, firstSlots = sha, slots
			continue
		}
		if sha != first || !reflect.DeepEqual(slots, firstSlots) {
			t.Fatalf("第 %d 次结果不同：%s %v vs %s %v", i, sha, slots, first, firstSlots)
		}
	}
	if first == "" || len(firstSlots) != 3 {
		t.Errorf("content_sha = %q, slots = %v", first, firstSlots)
	}
}

func TestExtractSecretsNilLooks(t *testing.T) {
	got, slots, leftover := ExtractSecrets(MCPSpec{Name: "a", Transport: "stdio", Command: "fake_v1", Env: map[string]string{"API_KEY": "fake_v1"}}, nil)
	if len(slots) != 1 || len(leftover) != 0 || got.Env["API_KEY"] != SecretRef("API_KEY") {
		t.Errorf("nil looks 时只按名字判定：%v %v %v", got, slots, leftover)
	}
}

// 槽的写法本身可能像密钥：真实环境里 redact 的长尾正则会命中 token= 后面的一长串。
// 换成槽之后，不能再把它当成残留的密钥。
func TestExtractSecretsSlotIsNotLeftover(t *testing.T) {
	looks := func(v string) bool { return strings.Contains(v, "lumen-secret") }

	got, slots, leftover := ExtractSecrets(MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp?token=x"}, looks)
	if got.URL != "https://h/mcp?token={{lumen-secret:URL__TOKEN}}" || len(slots) != 1 || len(leftover) != 0 {
		t.Errorf("got %q, slots %v, leftover %v", got.URL, slots, leftover)
	}
	// 不在参数位置的同样文字仍然算残留。
	_, _, leftover = ExtractSecrets(MCPSpec{Name: "a", Transport: "http", URL: "https://h/lumen-secret-x/mcp"}, looks)
	if len(leftover) != 1 || leftover[0] != "url" {
		t.Errorf("leftover = %v, want [url]", leftover)
	}
}
