package share

import (
	"reflect"
	"slices"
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

// 键名全是非 [A-Z0-9_] 字符（如中文）时成不了槽名：不能写出连包自己都解析不了
// 的 {{lumen-secret:}} 死占位符。值留在定义里，位置进 leftover 阻止发布。
func TestExtractSecretsEmptySlotName(t *testing.T) {
	got, slots, leftover := ExtractSecrets(MCPSpec{Name: "a", Transport: "stdio", Command: "npx",
		Env: map[string]string{"令牌": "fake_v1"}}, fakeLooks)
	b, err := got.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"name":"a","transport":"stdio","command":"npx","env":{"令牌":"fake_v1"}}`; string(b) != want {
		t.Errorf("定义 = %s\nwant  %s", b, want)
	}
	if len(slots) != 0 {
		t.Errorf("slots = %v, want 空", slots)
	}
	if !slices.Contains(leftover, "env[令牌]") {
		t.Errorf("leftover = %v, want 含 env[令牌]", leftover)
	}

	// header 同理：名字成不了槽名时值留在原地。
	got, slots, leftover = ExtractSecrets(MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp",
		Headers: map[string]string{"授权": "Bearer fake_v1"}}, fakeLooks)
	b, err = got.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"name":"a","transport":"http","url":"https://h/mcp","headers":{"授权":"Bearer fake_v1"}}`; string(b) != want {
		t.Errorf("定义 = %s\nwant  %s", b, want)
	}
	if len(slots) != 0 {
		t.Errorf("slots = %v, want 空", slots)
	}
	if !slices.Contains(leftover, "header[授权]") {
		t.Errorf("leftover = %v, want 含 header[授权]", leftover)
	}
}

// 尾部的裸 --flag（或紧邻别的选项）没有值可消费：不产生槽——用户不该为一个
// 无处安放的参数录密钥；flag 名本身不是密钥值，也不进 leftover。
func TestExtractSecretsBareFlagNoSlot(t *testing.T) {
	for _, args := range [][]string{
		{"serve", "--api-key"},
		{"serve", "--api-key", "--port", "8080"},
	} {
		got, slots, leftover := ExtractSecrets(MCPSpec{Name: "a", Transport: "stdio", Command: "npx", Args: args}, fakeLooks)
		b, err := got.Canonical()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "lumen-secret") {
			t.Errorf("裸 flag 不该产生槽：%s", b)
		}
		if len(slots) != 0 || len(leftover) != 0 {
			t.Errorf("args %v: slots %v, leftover %v, 都该为空", args, slots, leftover)
		}
	}
}

// 幂等往返：对提取结果再提取一遍，定义、槽列表、残留都不变。已有的
// Deterministic 测试每遍都从原始输入重来，测不出这一点。
func TestExtractSecretsIdempotent(t *testing.T) {
	in := MCPSpec{Name: "a", Transport: "http", URL: "https://h/mcp?token=fake_v1",
		Headers: map[string]string{"Authorization": "Bearer fake_v2"},
		Env:     map[string]string{"API_KEY": "fake_v3"},
		Args:    []string{"serve", "--api-key", "fake_v4"}}
	first, slots1, left1 := ExtractSecrets(in, fakeLooks)
	if len(slots1) != 4 {
		t.Fatalf("首遍槽 = %v, want 4 个", slots1)
	}
	if len(left1) != 0 {
		t.Errorf("首遍残留 = %v, want 空", left1)
	}
	second, slots2, left2 := ExtractSecrets(first, fakeLooks)
	b1, err1 := first.Canonical()
	b2, err2 := second.Canonical()
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	if string(b1) != string(b2) {
		t.Errorf("第二遍定义不同：\n%s\n%s", b1, b2)
	}
	if !reflect.DeepEqual(slots1, slots2) {
		t.Errorf("第二遍槽不同：%v vs %v", slots1, slots2)
	}
	if !reflect.DeepEqual(left1, left2) {
		t.Errorf("第二遍残留不同：%v vs %v", left1, left2)
	}
}
