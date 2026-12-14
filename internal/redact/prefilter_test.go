package redact

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// 预筛的等价性测试：预筛只能跳过「不可能命中」的模式，所以对任意输入，带预筛的
// ContainsSecret / RedactString 必须与朴素的全量顺序扫描逐字节一致。朴素实现原样
// 保留在测试里当参照（naiveMask 是改造前 RedactString 的内联替换函数）。

func naiveMask(match string) string {
	out := make([]byte, 0, len(match))
	for i := 0; i < len(match); {
		c := match[i]
		if c == '\\' {
			out = append(out, '\\')
			i++
			if i >= len(match) {
				break
			}
			isUnicodeEscape := match[i] == 'u'
			out = append(out, match[i])
			i++
			if isUnicodeEscape {
				for k := 0; k < 4 && i < len(match); k++ {
					out = append(out, match[i])
					i++
				}
			}
			continue
		}
		if preserveJSONBytes[c] {
			out = append(out, c)
		} else {
			out = append(out, '*')
		}
		i++
	}
	return string(out)
}

func naiveContains(s string) bool {
	for _, re := range secretPatterns() {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

func naiveRedactString(s string) string {
	for _, re := range secretPatterns() {
		s = re.ReplaceAllStringFunc(s, naiveMask)
	}
	return s
}

func parseForTest(t *testing.T, src string) *syntax.Regexp {
	t.Helper()
	parsed, err := syntax.Parse(src, syntax.Perl)
	if err != nil {
		t.Fatalf("parse %s: %v", src, err)
	}
	return parsed
}

// foldBytes 的前提：ASCII 字母的简单折叠等价类只有大小写两个成员，k 与 s 另加
// 一个非 ASCII 伙伴；ASCII 以外没有别的字符与 ASCII 字母同类。
func TestFoldOrbits(t *testing.T) {
	for c := rune(0); c < utf8.RuneSelf; c++ {
		for f := unicode.SimpleFold(c); f != c; f = unicode.SimpleFold(f) {
			allowed := f == unicode.ToUpper(c) || f == unicode.ToLower(c) ||
				(c == 'k' || c == 'K') && f == '\u212A' || (c == 's' || c == 'S') && f == '\u017F'
			if !allowed {
				t.Fatalf("fold orbit of %q has unexpected partner U+%04X", c, f)
			}
		}
	}
	// 折叠对等价类成员给出同一个字节
	for _, group := range [][]string{{"k", "K", "\u212A"}, {"s", "S", "\u017F"}, {"a", "A"}} {
		want := foldStr(group[0])
		for _, m := range group[1:] {
			if got := foldStr(m); got != want {
				t.Fatalf("fold(%q) = %q, want %q", m, got, want)
			}
		}
	}
}

func TestACScan(t *testing.T) {
	// 字面量共享前后缀 + 一组是另一组的后缀
	a := buildAC(map[string][]int32{"sk-": {0}, "key": {1}, "api_key": {2}, "KEY": {3}, "password": {4}})
	scan := func(s string) []int {
		var c candSet
		a.scanFolded(s, &c)
		var out []int
		for i := 0; i < 8; i++ {
			if c.has(i) {
				out = append(out, i)
			}
		}
		return out
	}
	for _, tc := range []struct {
		in   string
		want []int
	}{
		{"nothing here", nil},
		{"x sk- y", []int{0}},
		{"api_key", []int{1, 2}},      // "key" 是 "api_key" 的后缀：沿 fail 链一并命中
		{"monkey business", []int{1}}, // 后缀命中
		{"KEY", []int{1}},             // 扫描是折叠的：所以建树的字面量必须是折叠形（见 buildPrefilter）
		{"K\u212Aey", []int{1}},       // KELVIN SIGN 折成 k：仍然命中 "key"
		{"s\u017Fcret", nil},
		{"my password is", []int{4}},
		{"s", nil},
	} {
		got := scan(tc.in)
		if fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("scan(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestPrefilterBuilt(t *testing.T) {
	p := patterns()
	if p.pre == nil {
		t.Fatal("prefilter not built")
	}
	bare, cores := 0, 0
	for i := range p.list {
		if p.pre.bare.has(i) {
			bare++
		}
	}
	for _, core := range p.pre.cores {
		if core != nil {
			cores++
		}
	}
	if bare > len(p.list)/20 {
		t.Fatalf("too many patterns without an anchor: %d/%d", bare, len(p.list))
	}
	t.Logf("patterns=%d bare=%d cores=%d slots=%d", len(p.list), bare, cores, len(p.pre.slotCore))
	// 没有预筛可用时（pre 为 nil）退回全量：候选集全置位
	if c := (&compiledPatterns{list: p.list}).candidates("x"); !c.has(0) || !c.has(len(p.list)-1) {
		t.Fatal("nil prefilter must make everything a candidate")
	}
}

// anchorsOf 的结构锁定：每个案例同时断言「触发器的并集是必要条件」这一面。
func TestAnchorsOf(t *testing.T) {
	for _, tc := range []struct {
		src  string
		lits []string // 折叠形式，排序去重后；nil = 没有可用锚点，空切片 = 不锁定具体选了哪个
		core string   // "none"（字面量出现即候选）/ "some"（都带核）
	}{
		{`sk-ant-[a-zA-Z0-9\-_]{20,}`, []string{"sk-ant-"}, "none"}, // 核就是整个模式
		{`AKIA[0-9A-Z]{16}`, []string{"akia"}, "none"},
		{`(?:\s|=|:|"|^)AP[\dABCDEF][a-zA-Z0-9]{8,}`, []string{"ap"}, "some"},
		{`[MN][A-Za-z\d]{23}\.[\w\-]{6}\.[\w\-]{27}`, []string{"m", "n"}, "some"},   // 核是大小写敏感的：小写 m/n 触发后一次索引扫描就拒绝，比在每个句点上尝试便宜
		{`[g|G][i|I][t|T]x`, []string{}, "none"},                                    // 类内或：展开吃掉了整个模式，字面量即候选
		{`\b([0-9A-Za-z]{3,20}.try.clickhelp.co)\b`, []string{"clickhelp"}, "some"}, // 点是通配：核 = clickhelp.co
		{`(?:maxmind|geoip).{0,40}\b([0-9A-Za-z]{16})\b`, []string{"geoip", "maxmind"}, "none"},
		{`(?i)(secret|password|pwd)['"\s:=]+[^\s'"]{8,}`, []string{"assword", "secret", "wd"}, "some"}, // parser 提出了公共前缀 p
		{`(?:abc)x?y`, []string{"abc"}, "none"},                                                        // 可空兄弟之后的部分不一定紧跟：核不能带上 y
		{`x*y*z*`, nil, ""},
		{`(?:a|\d+)`, nil, ""},   // 一支没有锚点 → 整体没有
		{`\*abc`, nil, ""},       // 含 '*'：可被等长替换制造
		{`(?i)\x{e9}x`, nil, ""}, // 不区分大小写的非 ASCII 字面量：折叠等价类不可逐字节复现
	} {
		a := anchorsOf(parseForTest(t, tc.src))
		if tc.lits == nil {
			if a.ok {
				t.Errorf("anchorsOf(%s) = ok with %v, want none", tc.src, a.lits)
			}
			continue
		}
		if !a.ok {
			t.Errorf("anchorsOf(%s) = none, want %v", tc.src, tc.lits)
			continue
		}
		lits := slices.Clone(a.lits)
		slices.Sort(lits)
		lits = slices.Compact(lits)
		if len(tc.lits) > 0 && !slices.Equal(lits, tc.lits) {
			t.Errorf("anchorsOf(%s) lits = %v, want %v", tc.src, lits, tc.lits)
		}
		withCore := 0
		for _, core := range a.cores {
			if core != nil {
				withCore++
			}
		}
		switch tc.core {
		case "none":
			if withCore != 0 {
				t.Errorf("anchorsOf(%s): expected no cores, got %d", tc.src, withCore)
			}
		case "some":
			if withCore != len(a.cores) {
				t.Errorf("anchorsOf(%s): expected cores on every literal, got %d/%d", tc.src, withCore, len(a.cores))
			}
		}
	}
	// 核是「有增益的必要条件」：命中样本要过，无关样本要挡。
	coreOf := func(src string) *regexp.Regexp {
		a := anchorsOf(parseForTest(t, src))
		for _, core := range a.cores {
			if core != nil {
				return core
			}
		}
		return nil
	}
	for src, tc := range map[string]struct{ yes, no []string }{
		`(?:\s|=|:|"|^)AP[\dABCDEF][a-zA-Z0-9]{8,}`: {[]string{"AP0abcdefghi"}, []string{"apple", "ap", "AP"}},
		`[MN][A-Za-z\d]{23}\.[\w\-]{6}\.[\w\-]{27}`: {[]string{"M" + strings.Repeat("a", 23) + ".abcdef.abcdefghijklmnopqrstuvwxyz0"}, []string{"Magic", "M" + strings.Repeat("a", 23) + ".", "m" + strings.Repeat("a", 23) + ".abcdef.abcdefghijklmnopqrstuvwxyz0"}},
		`\b(ey[a-zA-Z0-9]{73}\.ey[a-z]{5})\b`:       {[]string{"ey" + strings.Repeat("a", 73) + ".eyabcde"}, []string{"they are"}},
	} {
		core := coreOf(src)
		if core == nil {
			t.Errorf("no core for %s", src)
			continue
		}
		for _, s := range tc.yes {
			if !core.MatchString(s) {
				t.Errorf("core %q of %s should match %q", core, src, s)
			}
		}
		for _, s := range tc.no {
			if core.MatchString(s) {
				t.Errorf("core %q of %s should not match %q", core, src, s)
			}
		}
	}
}

// ---- 样本生成：从语法树造必然命中的样本，再裹上各种上下文 ----

type sampleGen struct{ r *rand.Rand }

func genSample(src string, r *rand.Rand) (string, bool) {
	parsed, err := syntax.Parse(src, syntax.Perl)
	if err != nil {
		return "", false
	}
	var b strings.Builder
	g := sampleGen{r}
	for i := 0; i < 6 && b.Len() == 0 && mayProduce(parsed); i++ {
		b.Reset()
		g.into(&b, parsed)
	}
	return b.String(), true
}

func mayProduce(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpNoMatch, syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine,
		syntax.OpBeginText, syntax.OpEndText, syntax.OpWordBoundary, syntax.OpNoWordBoundary,
		syntax.OpStar, syntax.OpQuest:
		return false
	case syntax.OpRepeat:
		return re.Min > 0 && mayProduce(re.Sub[0])
	case syntax.OpCapture, syntax.OpPlus:
		return mayProduce(re.Sub[0])
	case syntax.OpAlternate:
		for _, s := range re.Sub {
			if mayProduce(s) {
				return true
			}
		}
		return false
	case syntax.OpConcat:
		for _, s := range re.Sub {
			if mayProduce(s) {
				return true
			}
		}
		return false
	}
	return true
}

func (g sampleGen) runeFrom(lo, hi rune) rune {
	if lo <= 0x7E && hi >= 0x20 {
		// 偏向可打印 ASCII（样本要像真实文本）
		a, b := lo, hi
		if a < 0x20 {
			a = 0x20
		}
		if b > 0x7E {
			b = 0x7E
		}
		if g.r.IntN(8) != 0 || hi <= 0x7E {
			return a + rune(g.r.Int64N(int64(b-a)+1))
		}
	}
	span := hi - lo
	if span > 0x3000 {
		span = 0x3000
	}
	return lo + rune(g.r.Int64N(int64(span)+1))
}

func (g sampleGen) into(b *strings.Builder, re *syntax.Regexp) {
	switch re.Op {
	case syntax.OpLiteral:
		s := string(re.Rune)
		if re.Flags&syntax.FoldCase != 0 {
			var sb strings.Builder
			for _, c := range s {
				orbit := []rune{c}
				for f := unicode.SimpleFold(c); f != c; f = unicode.SimpleFold(f) {
					orbit = append(orbit, f)
				}
				sb.WriteRune(orbit[g.r.IntN(len(orbit))])
			}
			s = sb.String()
		}
		b.WriteString(s)
	case syntax.OpCharClass:
		n := len(re.Rune) / 2
		k := g.r.IntN(n)
		b.WriteRune(g.runeFrom(re.Rune[2*k], re.Rune[2*k+1]))
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		if g.r.IntN(8) == 0 {
			b.WriteRune(g.runeFrom(0x80, 0x2FFF))
		} else {
			b.WriteByte(byte(0x20 + g.r.IntN(0x5F)))
		}
	case syntax.OpCapture:
		g.into(b, re.Sub[0])
	case syntax.OpStar:
		for n := g.r.IntN(3); n > 0; n-- {
			g.into(b, re.Sub[0])
		}
	case syntax.OpQuest:
		if g.r.IntN(2) == 0 {
			g.into(b, re.Sub[0])
		}
	case syntax.OpPlus:
		for n := 1 + g.r.IntN(3); n > 0; n-- {
			g.into(b, re.Sub[0])
		}
	case syntax.OpRepeat:
		n := re.Min + g.r.IntN(2)
		if re.Max >= 0 && n > re.Max {
			n = re.Max
		}
		for ; n > 0; n-- {
			g.into(b, re.Sub[0])
		}
	case syntax.OpConcat:
		for _, s := range re.Sub {
			g.into(b, s)
		}
	case syntax.OpAlternate:
		g.into(b, re.Sub[g.r.IntN(len(re.Sub))])
	}
}

var contextPieces = []string{
	"", " ", "\n", "\t", `"`, "'", ":", "=", ": ", " = ", ", ", "{", "}", "[", "]",
	"\\", "\\\\", "\\n", "\\u00", "**", "*", "***", "x", "foo", "FOO", "key", "KEY", "token",
	"password: ", "secret=", "sk-ant-", "Bearer ", "https://user:pass@host/", "http://h:3000/p",
	"AP", "ap", "apple", "//", "://", "ey", "AK", "k", "\u212A", "\u017F", "é", "中文", "\xff",
	"0123456789abcdef", "deadbeef", "-----BEGIN ", "PRIVATE KEY-----", "`", "|", "msg.", ".",
	"GitHub", "github_token", "M", "N", "MN", "firebase", "r8_", "co-", "SG.",
}

func wrapSample(sample string, r *rand.Rand) string {
	var b strings.Builder
	for n := r.IntN(4); n > 0; n-- {
		b.WriteString(contextPieces[r.IntN(len(contextPieces))])
		if r.IntN(6) == 0 {
			b.WriteByte(byte(0x20 + r.IntN(0x5F)))
		}
	}
	switch r.IntN(4) {
	case 0:
		b.WriteString(sample)
	case 1:
		b.WriteString(strings.ToLower(sample)) // 整体小写：折叠形不会漏
	case 2:
		b.WriteString(strings.ToUpper(sample))
	default:
		b.WriteString(contextPieces[r.IntN(len(contextPieces))])
		b.WriteString(sample)
	}
	for n := r.IntN(4); n > 0; n-- {
		b.WriteString(contextPieces[r.IntN(len(contextPieces))])
	}
	return b.String()
}

// 每条模式生成若干必然命中的样本并裹上随机上下文，逐个对照朴素实现：
//
//   - 整体：ContainsSecret / RedactString 与朴素实现逐字节一致；
//   - 逐条：模式真的命中样本时，预筛必须把它判成候选（触发器的并集是必要条件）。
//
// 样本数量按模式表规模定：每条 4 个，总耗时控制在几秒内（更深的随机探索走 fuzz）。
func TestPrefilterEquivalence(t *testing.T) {
	p := patterns()
	r := rand.New(rand.NewPCG(20261205, 1))
	checked, matched := 0, 0
	for i, re := range p.list {
		for n := 0; n < 4; n++ {
			sample, ok := genSample(re.String(), r)
			if !ok {
				continue
			}
			s := wrapSample(sample, r)
			if len(s) > 4096 {
				s = s[:4096]
			}
			checkEquivalent(t, i, s)
			if re.MatchString(s) {
				matched++
				if c := p.candidates(s); !p.candidate(&c, i, s) {
					t.Fatalf("pattern %d matches but prefilter skipped it: %s\ninput: %q", i, re, s)
				}
			}
			checked++
		}
	}
	// 顺序应用的交互：把两个命中样本拼在一起，让后面的模式看到被替换过的串
	hits := make([]string, 0, 40)
	for _, re := range p.list {
		if s, ok := genSample(re.String(), r); ok && len(s) < 200 && re.MatchString(s) {
			hits = append(hits, s)
		}
		if len(hits) == 40 {
			break
		}
	}
	for a := 0; a < len(hits); a++ {
		for b := 0; b < len(hits); b++ {
			s := hits[a] + contextPieces[r.IntN(len(contextPieces))] + hits[b]
			checkEquivalent(t, -1, s)
			checked++
			if naiveContains(s) {
				matched++
			}
		}
	}
	// 手工边角：折叠伙伴、非法字节、转义序列、长度跨过折叠缓冲的分块边界
	for _, e := range []string{
		"(?i)SECRET\u017F", "s\u212Acret", "\uFFFDsk-ant-api03-abcdefghij1234567890",
		`password: \u0041\u0042\u0043\u0044\u0045\u0046\u0047\u0048`,
		"Authorization: Bearer abc.def.ghi",
	} {
		s := wrapSample(e, r)
		checkEquivalent(t, -1, s)
		checked++
	}
	long := strings.Repeat("the quick brown fox jumps over the lazy dog. ", 70) + "ghp_" + strings.Repeat("A", 36) +
		strings.Repeat(" pack my box with five dozen liquor jugs. ", 70)
	checkEquivalent(t, -1, long)
	checked++
	if naiveContains(long) {
		matched++
	}
	t.Logf("checked=%d matched=%d", checked, matched)
	if matched == 0 {
		t.Fatal("no sample matched anything — generator is broken")
	}
}

func checkEquivalent(t *testing.T, i int, s string) {
	t.Helper()
	if got, want := ContainsSecret(s), naiveContains(s); got != want {
		t.Fatalf("ContainsSecret mismatch (pattern %d): got %v want %v\ninput: %q", i, got, want, s)
	}
	if got, want := RedactString(s), naiveRedactString(s); got != want {
		t.Fatalf("RedactString mismatch (pattern %d):\n got: %q\nwant: %q\ninput: %q", i, got, want, s)
	}
}

func FuzzPrefilter(f *testing.F) {
	seeds := []string{
		"", "hello world", "sk-ant-api03-abcdefghij1234567890", "ghp_16C7e42F292c6912E7710c838347Ae178B4a",
		"password: hunter2hunter2", "AKIAIOSFODNN7EXAMPLE", "Bearer eyJhbGciOiJI.eyJzdWIi.sigtok",
		"postgres://u:p@h/db", "\u212Aey \u017Fecret", "\xff\xfe sk-", "api_key = " + strings.Repeat("x", 40),
		"twilio_api_key: SK9abc", `auth": "Basic dXNlcjpwYXNz"`, "AP0123456789abc", "//u:p@h",
		"[g|G][i|I] github", "MN2345678901234567890123.abcdef.abcdefghijklmnopqrstuvwxyz", "x*y*z*",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		s := string(data)
		if got, want := ContainsSecret(s), naiveContains(s); got != want {
			t.Fatalf("ContainsSecret mismatch: got %v want %v\ninput: %q", got, want, s)
		}
		if got, want := RedactString(s), naiveRedactString(s); got != want {
			t.Fatalf("RedactString mismatch:\n got: %q\nwant: %q\ninput: %q", got, want, s)
		}
	})
}
