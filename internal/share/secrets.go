package share

import (
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// 密钥槽（设计文档 §7.3）：MCP 定义里该保护的值换成 {{lumen-secret:<槽名>}}。
// 槽名确定性地生成，同一份配置在任何设备上、任何版本里得到相同的槽名，接收者
// 录入一次之后更新不必重录。

const (
	secretPrefix = "{{lumen-secret:"
	secretSuffix = "}}"
	argPrefix    = "ARG__"
	headerPrefix = "HEADER__"
	urlPrefix    = "URL__"
)

var (
	secretRefRe = regexp.MustCompile(`^\{\{lumen-secret:([A-Z0-9_]+)\}\}$`)
	anySlotRe   = regexp.MustCompile(`\{\{lumen-secret:[A-Z0-9_]+\}\}`)
	envRefRe    = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_]*\}$`)
	nonSlotChar = regexp.MustCompile(`[^A-Z0-9_]+`)
	nonWord     = regexp.MustCompile(`[^A-Z0-9]+`)
	// longArgRe 匹配 --name 与 --name=value。短选项（-t value）不处理：单字母的
	// 参数名不会命中敏感词。
	longArgRe = regexp.MustCompile(`^--([A-Za-z0-9][A-Za-z0-9_.-]*?)(=.*)?$`)
)

// sensitiveWords 是敏感词表。SensitiveName 按词匹配，不是子串。AUTHORIZATION 与
// COOKIE 是标准的头名，单独列出：按词它们不以 AUTH 结尾。
var sensitiveWords = []string{
	"KEY", "TOKEN", "SECRET", "PASSWORD", "PASSWD", "PWD", "AUTH", "AUTHORIZATION",
	"COOKIE", "CREDENTIAL", "CREDENTIALS", "CERT", "PRIVATE",
}

// SecretRef 返回槽 slot 在定义里的写法。
func SecretRef(slot string) string { return secretPrefix + slot + secretSuffix }

// SecretSlot 判断 value 是否恰好是一个槽，是则返回槽名。
func SecretSlot(value string) (string, bool) {
	m := secretRefRe.FindStringSubmatch(value)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// IsEnvRef 判断 value 是否恰好是一个 ${NAME} 环境变量引用。这样的值不是密钥。
func IsEnvRef(value string) bool { return envRefRe.MatchString(value) }

// stripSlots 去掉 value 里的全部槽，剩下的才是要检查的部分。
func stripSlots(value string) string { return anySlotRe.ReplaceAllString(value, "") }

// LooksSecret 判断一个字符串值像不像密钥。实现由调用方注入（internal/redact），
// 这个包不依赖它。
type LooksSecret func(value string) bool

// SensitiveName 判断变量名、头名、参数名是否命中敏感词：按非字母数字切成词之后，
// 有一个词等于敏感词，或以敏感词结尾。按词而不是按子串，是为了不把 --author
// 当成 --auth。
func SensitiveName(name string) bool {
	for _, w := range nonWord.Split(strings.ToUpper(name), -1) {
		if slices.ContainsFunc(sensitiveWords, func(sw string) bool {
			return w == sw || strings.HasSuffix(w, sw)
		}) {
			return true
		}
	}
	return false
}

// SlotName 把任意名字变成合法槽名：大写，非 [A-Z0-9_] 换成 _，去掉首尾的 _。
func SlotName(name string) string {
	s := nonSlotChar.ReplaceAllString(strings.ToUpper(name), "_")
	return strings.Trim(s, "_")
}

// ExtractSecrets 把定义里该保护的值换成密钥槽，原值不出现在返回的定义里。
//
//   - env 与 header 的值：名字命中敏感词，或值像密钥，值成为槽。header 的值形如
//     "Bearer xxx" 时保留 scheme，只把 xxx 换成槽。
//   - url 的 query 参数、args 的 --name value 与 --name=value：参数名命中敏感词，
//     参数值成为槽。
//   - 整个值是一个 ${NAME} 引用时不动：它本来就没有真实值可泄露。
//
// slots 是槽名，按首次出现的顺序，已去重。leftover 是仍然像密钥、却没有任何规则
// 能把它变成槽的位置（command、args 的非参数位置、url 的参数以外的部分）；
// 调用方据此阻止发布（设计文档 §7.3）。
func ExtractSecrets(s MCPSpec, looks LooksSecret) (out MCPSpec, slots, leftover []string) {
	if looks == nil {
		looks = func(string) bool { return false }
	}
	out = s.Clone()

	for _, k := range slices.Sorted(maps.Keys(out.Env)) {
		v := out.Env[k]
		if v == "" {
			continue
		}
		// 值已经是一个槽（Codex 的 env_vars 读出来就是这样）：记下槽名，值不动。
		if slot, ok := SecretSlot(v); ok {
			out.Env[k] = addSlot(&slots, slot)
			continue
		}
		if IsEnvRef(v) {
			continue
		}
		if SensitiveName(k) || looks(stripSlots(v)) {
			// 槽名为空（键名全是非 [A-Z0-9_] 字符，如中文）时写不出可解析的
			// 占位符：值留在定义里，进 leftover，宁可发布不了。
			slot := SlotName(k)
			if slot == "" {
				addLeftover(&leftover, "env["+k+"]")
				continue
			}
			out.Env[k] = addSlot(&slots, slot)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(out.Headers)) {
		v := out.Headers[k]
		scheme, rest, hasScheme := strings.Cut(v, " ")
		if v == "" || IsEnvRef(v) {
			continue
		}
		// 值已经是一个槽（Codex 的 bearer_token_env_var 读出来是 "Bearer <槽>"）：
		// 保留它本来的槽名，不再包一层。
		if slot, ok := SecretSlot(v); ok {
			out.Headers[k] = addSlot(&slots, slot)
			continue
		}
		if slot, ok := SecretSlot(rest); hasScheme && ok {
			out.Headers[k] = scheme + " " + addSlot(&slots, slot)
			continue
		}
		// "Bearer xxx"：名字不敏感时，xxx 像密钥也算。
		if !SensitiveName(k) && !looks(stripSlots(v)) && !(hasScheme && looks(stripSlots(rest))) {
			continue
		}
		name := SlotName(k)
		if name == "" {
			// 头名成不了槽名：同 env，值留在定义里，进 leftover。
			addLeftover(&leftover, "header["+k+"]")
			continue
		}
		slot := addSlot(&slots, headerPrefix+name)
		if hasScheme {
			out.Headers[k] = scheme + " " + slot
			continue
		}
		out.Headers[k] = slot
	}
	if out.URL != "" {
		out.URL = maskURLQuery(out.URL, &slots, &leftover)
	}
	maskArgs(out.Args, &slots, &leftover)

	// 槽的写法本身可能像密钥（长尾正则会命中 token= 后面的一长串），
	// 检查残留之前先把槽去掉。
	if looks(stripSlots(out.Command)) {
		addLeftover(&leftover, "command")
	}
	for i, a := range out.Args {
		if looks(stripSlots(a)) {
			addLeftover(&leftover, "args["+strconv.Itoa(i)+"]")
		}
	}
	if looks(stripSlots(out.URL)) {
		addLeftover(&leftover, "url")
	}
	return out, slots, leftover
}

// maskArgs 就地把 args 里敏感参数的值换成槽。
func maskArgs(args []string, slots, leftover *[]string) {
	for i := 0; i < len(args); i++ {
		m := longArgRe.FindStringSubmatch(args[i])
		if m == nil || !SensitiveName(m[1]) {
			continue
		}
		name := SlotName(m[1])
		if name == "" {
			// 参数名成不了槽名：同 env/header，值留在原地，进 leftover。
			addLeftover(leftover, "args["+strconv.Itoa(i)+"]")
			continue
		}
		if m[2] != "" { // --name=value
			args[i] = "--" + m[1] + "=" + addSlot(slots, argPrefix+name)
			continue
		}
		// --name value：下一个元素不是别的选项时才是它的值。
		if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			args[i+1] = addSlot(slots, argPrefix+name)
			i++
			continue
		}
		// 尾部（或紧邻别的选项）的裸 --flag 没有值可消费：完全不产生槽，
		// 否则用户要多录一个无处安放的密钥；flag 名本身不是密钥值，
		// 也不进 leftover。
	}
}

// maskURLQuery 把 url 里参数名命中敏感词的 query 参数值换成槽，其余部分原样保留。
func maskURLQuery(rawURL string, slots, leftover *[]string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.RawQuery == "" {
		return rawURL
	}
	parts := strings.Split(u.RawQuery, "&")
	for i, part := range parts {
		k, _, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		name, err := url.QueryUnescape(k)
		if err != nil || !SensitiveName(name) {
			continue
		}
		slot := SlotName(name)
		if slot == "" {
			// 参数名成不了槽名：同 env/header，值留在原地，进 leftover。
			addLeftover(leftover, "url")
			continue
		}
		parts[i] = k + "=" + addSlot(slots, urlPrefix+slot)
	}
	u.RawQuery = strings.Join(parts, "&")
	return u.String()
}

// addSlot 记下槽并返回它在定义里的写法。
func addSlot(slots *[]string, slot string) string {
	if !slices.Contains(*slots, slot) {
		*slots = append(*slots, slot)
	}
	return SecretRef(slot)
}

// addLeftover 记下一个像密钥、却不能成槽的位置，已去重。
func addLeftover(leftover *[]string, pos string) {
	if !slices.Contains(*leftover, pos) {
		*leftover = append(*leftover, pos)
	}
}
