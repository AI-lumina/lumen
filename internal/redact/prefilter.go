package redact

import (
	"math"
	"math/bits"
	"regexp"
	"regexp/syntax"
	"strings"
	"sync"
	"unicode/utf8"
)

// 预筛：密钥模式表的必要条件过滤。
//
// RedactString / ContainsSecret 原先对每个字符串顺序跑全部 1600+ 条正则，实测约
// 4.6ms/KB（其中只有约 200 条「无字面前缀」的模式在烧时间，其余靠 regexp 自带的
// 前缀跳过几乎为零）。这里给每条模式找一组「触发器」——锚点字面量，加上它后面到第一
// 个可空节点为止的必要子表达式（核）——先用一趟 Aho-Corasick 扫描找出锚点出现的
// 模式，只对「锚点出现且核匹配」的模式跑正则。
//
// 预筛只做「不可能命中就跳过」的判定，必须没有假阴性（漏遮 = 泄漏），假阳性只是
// 多跑一次正则。等价性靠三条保守规则（TestPrefilterEquivalence 与 FuzzPrefilter
// 逐字节对照朴素实现）：
//
//   - 锚点扫描在「原始字符串」上只做一次，而 RedactString 是顺序应用（后面的模式
//     看到的是前面模式替换过的串）。等长替换只会把字节改成 '*'，所以含 '*' 的字面量
//     可能被「制造」出来——这类字面量不能当锚点（见 piecesOf）；
//   - 大小写不敏感的字面量只接受纯 ASCII：折叠等价类要能逐字节复现（见 foldBytes）；
//   - 核是原模式的必要子表达式，在「当前字符串」上求值（对任何文本都成立的必要
//     条件，不受顺序应用影响）。

// candWords 是候选位图的字数（4096 位）。位图分三段，n 是模式数、s 是核槽位数：
//
//	[0, n)      待检查的模式（扫描后归纳的结果；eachCandidate 只遍历这一段）
//	[n, 2n)     裸字面量出现（字面量出现即候选，模式自己不用再筛）
//	[2n, 2n+s)  核槽位被触发（锚点字面量出现，还要看核）
const candWords = 64

// 锚点展开的上限：沿连续的字面量 / 小字符类往右展开，候选字面量数不超过它。
const (
	maxProducts     = 12
	maxClassMembers = 8
)

// candSet 是本轮触发情况，布局见 candWords。
type candSet [candWords]uint64

func (c *candSet) set(i int)      { c[i>>6] |= 1 << uint(i&63) }
func (c *candSet) has(i int) bool { return c[i>>6]&(1<<uint(i&63)) != 0 }

type prefilter struct {
	n         int
	ac        acAutomaton      // 折叠空间上的字面量自动机；输出 = 裸字面量位或核槽位
	cores     []*regexp.Regexp // 锚点字面量之后的必要子表达式
	slotCore  []int32          // 核槽位 → 核下标
	slotPat   []int32          // 核槽位 → 所属模式
	slotStart []int32          // 模式 i 的核槽位区间 [slotStart[i], slotStart[i+1])
	bare      candSet          // 没有可用锚点的模式（恒候选），直接落在待检查段
}

var (
	patternsOnce sync.Once
	patternsAll  *compiledPatterns
)

// compiledPatterns 是模式表与预筛的组合，首次使用时构建。懒初始化是为了 lumen hook、
// lumen status 这类短命令：它们经 hookcap / mcpserver 间接 import 本包，不该为编译
// 1600+ 条正则白付启动时间（实测约 16ms，hook 接收器每次工具事件都要起一个进程）。
type compiledPatterns struct {
	list []*regexp.Regexp
	pre  *prefilter // nil = 预筛不可用，退回全量顺序扫描
}

func patterns() *compiledPatterns {
	patternsOnce.Do(func() {
		list := secretPatterns()
		patternsAll = &compiledPatterns{list: list, pre: buildPrefilter(list)}
	})
	return patternsAll
}

// candidates 在 s 上跑锚点扫描。没有预筛时全部置位。
func (p *compiledPatterns) candidates(s string) candSet {
	var c candSet
	if p.pre == nil {
		for i := range c {
			c[i] = ^uint64(0)
		}
		return c
	}
	pre := p.pre
	n := pre.n
	pre.ac.scanFolded(s, &c)
	// 两段触发结果都归纳进待检查段；没有锚点的模式恒在其中。
	c.forEach(n, 2*n, func(i int) { c.set(i) })
	base := 2 * n
	c.forEach(base, base+len(pre.slotCore), func(slot int) { c.set(int(pre.slotPat[slot])) })
	for w := 0; w < wordsFor(n); w++ {
		c[w] |= pre.bare[w]
	}
	return c
}

// forEach 按升序访问 [lo, hi) 里每个置位的位置，idx 是相对 lo 的下标。
func (c *candSet) forEach(lo, hi int, fn func(idx int)) {
	for w, end := lo/64, wordsFor(hi); w < end; w++ {
		set := c[w]
		if w == lo/64 && lo%64 != 0 {
			set &^= 1<<uint(lo%64) - 1
		}
		if w == end-1 && hi%64 != 0 {
			set &= 1<<uint(hi%64) - 1
		}
		for ; set != 0; set &= set - 1 {
			fn(w*64 + bits.TrailingZeros64(set) - lo)
		}
	}
}

func wordsFor(n int) int { return (n + 63) / 64 }

// eachCandidate 按下标升序访问每个可能命中的模式（保持顺序应用的次序），fn 返回
// true 表示提前结束。按位置位遍历而不是逐条模式检查：没被触发的模式整字跳过。
func (p *compiledPatterns) eachCandidate(c *candSet, s string, fn func(i int, re *regexp.Regexp) bool) bool {
	if p.pre == nil {
		for i, re := range p.list {
			if fn(i, re) {
				return true
			}
		}
		return false
	}
	n := len(p.list)
	for w := 0; w < wordsFor(n); w++ {
		// 末字里 n 之后的位属于下一段，不是模式
		set := c[w]
		if w == wordsFor(n)-1 && n%64 != 0 {
			set &= 1<<uint(n%64) - 1
		}
		for ; set != 0; set &= set - 1 {
			i := w*64 + bits.TrailingZeros64(set)
			if p.candidate(c, i, s) && fn(i, p.list[i]) {
				return true
			}
		}
	}
	return false
}

// candidate 报告模式 i 在当前字符串 s 上是否可能命中：裸字面量出现，或某个被触发的
// 核在 s 上匹配。核在调用时求值（而不是在 candidates 里一次性算完），所以对「前面
// 模式替换过的串」同样成立。
func (p *compiledPatterns) candidate(c *candSet, i int, s string) bool {
	if p.pre == nil || c.has(p.pre.n+i) {
		return true // 没有预筛，或裸字面量出现
	}
	pre := p.pre
	for slot := pre.slotStart[i]; slot < pre.slotStart[i+1]; slot++ {
		if c.has(2*pre.n+int(slot)) && pre.cores[pre.slotCore[slot]].MatchString(s) {
			return true
		}
	}
	return false
}

// buildPrefilter 给模式表建预筛。任何一步失败都只让相关模式退回恒候选，不影响正确性；
// 位图容不下时同样退回（整体或逐条）。
func buildPrefilter(list []*regexp.Regexp) *prefilter {
	if len(list) > candWords*64 {
		return nil
	}
	n := len(list)
	p := &prefilter{n: n, slotStart: make([]int32, n+1)}
	lits := map[string][]int32{} // 折叠后的字面量 → 裸字面量位（n+i）或核槽位（2n+槽位）
	for i, re := range list {
		p.slotStart[i] = int32(len(p.slotCore))
		parsed, err := syntax.Parse(re.String(), syntax.Perl)
		if err != nil {
			p.bare.set(i)
			continue
		}
		a := anchorsOf(parsed)
		slots := 0
		for _, core := range a.cores {
			if core != nil {
				slots++
			}
		}
		if !a.ok || 2*n+len(p.slotCore)+slots >= candWords*64 {
			p.bare.set(i)
			continue
		}
		seen := map[string]bool{}
		for k, l := range a.lits {
			if seen[l] {
				continue
			}
			seen[l] = true
			if a.cores[k] == nil {
				lits[l] = append(lits[l], int32(n+i))
				continue
			}
			slot := int32(len(p.slotCore))
			p.slotCore = append(p.slotCore, int32(len(p.cores)))
			p.slotPat = append(p.slotPat, int32(i))
			p.cores = append(p.cores, a.cores[k])
			lits[l] = append(lits[l], int32(2*n+int(slot)))
		}
	}
	p.slotStart[n] = int32(len(p.slotCore))
	p.ac = buildAC(lits)
	return p
}

// ---- 锚点 ----
//
// 「re 的任何匹配（后面紧跟 follow）都必然满足方案之一」是全部要证明的性质。按节点
// 类型归纳：
//
//   - 字面量 / 小字符类：匹配必然包含它（的某个成员）——锚点；沿 follow 开头连续的
//     字面量 / 小字符类往右展开成更长的字面量，follow 的其余部分是核；
//   - 连接：每个子节点都恰好匹配一次，任一子节点的必要条件就是整体的必要条件——
//     取各子节点方案里在典型文本中最罕见的那个。子节点之后紧跟的部分 = 右边的
//     兄弟到第一个可空节点为止；碰到可空兄弟时不能再往外接（它可能非空）；
//   - 分支：命中必然走了其中一支——各支方案取并，每支都得有方案；
//   - 捕获组、至少一次的重复：透传（重复取最后一次，它后面紧跟 follow）；
//   - 其它（可空节点、零宽断言、大字符类、通配）：没有方案。

// piece 是锚点展开的一级：字面量节点原样，字符类则展开成单个成员的新字面量节点。
// folded 是进自动机的折叠形。
type piece struct {
	node   *syntax.Regexp
	folded string
	ci     bool // 不区分大小写的字面量：任何大小写变体都会真的进入核的尝试
}

// anchorPlan 是一个方案：若干候选字面量（各由几级 piece 拼成）加它们之后到第一个
// 可空节点为止的剩余部分。
type anchorPlan struct {
	products [][]piece
	rest     []*syntax.Regexp
}

type anchor struct {
	lits  []string         // 候选字面量（折叠形式）
	cores []*regexp.Regexp // 与 lits 等长；nil = 字面量出现即候选
	ok    bool
}

// anchorsOf 给模式找锚点：一组方案的并集（见本节开头）。找不到时 ok=false。
func anchorsOf(parsed *syntax.Regexp) anchor {
	plans, ok := alternatives(parsed, nil)
	if !ok {
		return anchor{}
	}
	out := anchor{ok: true}
	whole := parsed.String()
	for _, plan := range plans {
		for _, prod := range plan.products {
			var lit strings.Builder
			for _, pc := range prod {
				lit.WriteString(pc.folded)
			}
			out.lits = append(out.lits, lit.String())
			if len(plan.rest) == 0 {
				out.cores = append(out.cores, nil) // 字面量就是全部必要条件
				continue
			}
			sub := make([]*syntax.Regexp, 0, len(prod)+len(plan.rest))
			for _, pc := range prod {
				sub = append(sub, pc.node)
			}
			sub = append(sub, plan.rest...)
			src := (&syntax.Regexp{Op: syntax.OpConcat, Sub: sub}).String()
			if src == whole {
				out.cores = append(out.cores, nil) // 核就是整个模式：字面量出现后直接跑原模式
				continue
			}
			// 编译失败按无核处理：只靠字面量筛，仍然正确，只是多一点假阳性。
			cre, _ := regexp.Compile(src)
			out.cores = append(out.cores, cre)
		}
	}
	return out
}

// alternatives 返回一组方案的并集：re 的任何匹配（后接 follow）都必然满足其中之一。
// ok=false 表示没有可用方案。follow 是 re 之后必然紧跟、且每个节点都非空的部分。
func alternatives(re *syntax.Regexp, follow []*syntax.Regexp) ([]anchorPlan, bool) {
	switch re.Op {
	case syntax.OpLiteral, syntax.OpCharClass:
		first, ok := piecesOf(re)
		if !ok {
			return nil, false
		}
		prods := make([][]piece, 0, len(first))
		for _, pc := range first {
			prods = append(prods, []piece{pc})
		}
		return []anchorPlan{expand(prods, follow)}, true
	case syntax.OpConcat:
		sub := re.Sub
		var best []anchorPlan
		bestScore := math.Inf(1)
		for j := range sub {
			pl, ok := alternatives(sub[j], suffixRun(sub, j+1, follow))
			if !ok {
				continue
			}
			if s := plansScore(pl); s < bestScore {
				best, bestScore = pl, s
			}
		}
		return best, best != nil
	case syntax.OpAlternate:
		var out []anchorPlan
		for _, branch := range re.Sub {
			if nullable(branch) {
				return nil, false // 可能走空支：没有必然出现的东西
			}
			pl, ok := alternatives(branch, follow)
			if !ok {
				return nil, false
			}
			out = append(out, pl...)
		}
		return out, true
	case syntax.OpCapture, syntax.OpPlus:
		return alternatives(re.Sub[0], follow)
	case syntax.OpRepeat:
		if re.Min >= 1 {
			return alternatives(re.Sub[0], follow)
		}
	}
	return nil, false
}

// expand 让锚点沿 follow 开头连续的字面量 / 小字符类往右生长：候选字面量越长、越
// 罕见，触发的假阳性越少，核也带上更长的字面前缀。每个字节的频率都小于 1，所以
// 展开得越深越好，直到碰到非锚点节点或候选数超过上限。
func expand(prods [][]piece, follow []*syntax.Regexp) anchorPlan {
	d := 0
	for ; d < len(follow); d++ {
		next, ok := piecesOf(follow[d])
		if !ok || len(prods)*len(next) > maxProducts {
			break
		}
		merged := make([][]piece, 0, len(prods)*len(next))
		for _, p1 := range prods {
			for _, pc := range next {
				merged = append(merged, append(append([]piece(nil), p1...), pc))
			}
		}
		prods = merged
	}
	return anchorPlan{products: prods, rest: follow[d:]}
}

// plansScore 估算方案并集在一串文本上的代价，越低越好。每个候选字面量有两笔账：
// 折叠形每出现一次就要调一回核（索引扫描，按字节计）；核里的字面量是大小写敏感的
// （展开自字符类的成员），所以只有精确大小写的出现才会在核里各付一次尝试——那比
// 索引扫描贵得多。attemptWeight 是这两笔账的单价比（按 8KB 的串标定）。
const attemptWeight = 650

func plansScore(plans []anchorPlan) float64 {
	score := 0.0
	for _, plan := range plans {
		for _, prod := range plan.products {
			trigger, exact := 1.0, 1.0
			for _, pc := range prod {
				for i := 0; i < len(pc.folded); i++ {
					trigger *= freqFolded(pc.folded[i])
					if pc.ci {
						exact *= freqFolded(pc.folded[i])
					} else {
						exact *= byteFreqTable[pc.node.Rune[i]]
					}
				}
			}
			score += trigger + attemptWeight*exact
		}
	}
	return score
}

// suffixRun 返回 sub[from:] 里到第一个可空节点之前的连续后缀；走到本层末尾时再接上
// 外层的 follow。碰到可空兄弟就不能再往外接：它可能非空，外层的部分不一定紧跟。
func suffixRun(sub []*syntax.Regexp, from int, follow []*syntax.Regexp) []*syntax.Regexp {
	end := from
	for end < len(sub) && !nullable(sub[end]) {
		end++
	}
	if end < len(sub) {
		follow = nil
	}
	rest := make([]*syntax.Regexp, 0, end-from+len(follow))
	rest = append(rest, sub[from:end]...)
	return append(rest, follow...)
}

// piecesOf 把节点变成锚点展开的一级：
//
//   - 字面量：它自己。含 '*' 的不能当锚点（可能被前面模式的等长替换「制造」出来）；
//     U+FFFD 与文本里的非法字节等价，字节级匹配会漏；不区分大小写的字面量只接受
//     纯 ASCII（折叠等价类要能逐字节复现，见 foldBytes）；
//   - 字符类：成员很少（≤ maxClassMembers）且全是 ASCII 时，展开成每个成员一个
//     字面量。`[g|G][i|I]…` 这类「类内或」写法没有任何多字面量，只能靠它；
//   - 其它节点：不能当锚点。
func piecesOf(re *syntax.Regexp) ([]piece, bool) {
	switch re.Op {
	case syntax.OpLiteral:
		s := string(re.Rune)
		if s == "" || !usableLiteral(s, re.Flags&syntax.FoldCase != 0) {
			return nil, false
		}
		return []piece{{node: re, folded: foldStr(s), ci: re.Flags&syntax.FoldCase != 0}}, true
	case syntax.OpCharClass:
		if re.Flags&syntax.FoldCase != 0 || len(re.Rune) > 2*maxClassMembers {
			return nil, false
		}
		out := make([]piece, 0, len(re.Rune)/2)
		for i := 0; i+1 < len(re.Rune); i += 2 {
			lo, hi := re.Rune[i], re.Rune[i+1]
			if hi-lo >= maxClassMembers || len(out)+int(hi-lo)+1 > maxClassMembers {
				return nil, false
			}
			for r := lo; r <= hi; r++ {
				if r >= utf8.RuneSelf || !usableLiteral(string(r), false) {
					return nil, false
				}
				out = append(out, piece{node: &syntax.Regexp{Op: syntax.OpLiteral, Rune: []rune{r}}, folded: foldStr(string(r))})
			}
		}
		return out, len(out) > 0
	}
	return nil, false
}

// usableLiteral 报告字面量能否当锚点（规则见 piecesOf）。
func usableLiteral(s string, foldCase bool) bool {
	if strings.ContainsAny(s, "*\uFFFD") {
		return false
	}
	if foldCase && !isASCII(s) {
		return false
	}
	return true
}

// nullable 报告节点能否匹配空串。能匹配空的兄弟对必要条件没有贡献：它可能占位，
// 后面的兄弟不一定紧跟。
func nullable(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpStar, syntax.OpQuest, syntax.OpEmptyMatch,
		syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText, syntax.OpEndText,
		syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return true
	case syntax.OpRepeat:
		return re.Min == 0 || nullable(re.Sub[0])
	case syntax.OpCapture, syntax.OpPlus:
		return nullable(re.Sub[0])
	case syntax.OpAlternate:
		for _, sub := range re.Sub {
			if nullable(sub) {
				return true
			}
		}
		return false
	case syntax.OpConcat:
		for _, sub := range re.Sub {
			if !nullable(sub) {
				return false
			}
		}
		return true
	}
	return false
}

// ---- 折叠 ----

// foldTable 是 ASCII 大写字母的小写化表，其余字节不变。
var foldTable = func() [256]byte {
	var t [256]byte
	for i := range t {
		t[i] = byte(i)
	}
	for c := 'A'; c <= 'Z'; c++ {
		t[c] = byte(c + 32)
	}
	return t
}()

// foldBytes 把 src 折叠进 dst 并返回写入的字节数（dst 容量不小于 len(src) 即安全）。
//
// 折叠与 regexp 的 (?i) 简单折叠等价类一致：ASCII 字母大小写归一；非 ASCII 里只有
// 两个字符与 ASCII 字母同属一个等价类——KELVIN SIGN (U+212A) ~ k、LATIN SMALL LETTER
// LONG S (U+017F) ~ s——它们的 UTF-8 序列折叠成对应的 ASCII 字母（TestFoldOrbits 锁定
// 这个前提；扫描时由 acAutomaton.scanFolded 逐字节做同样的折叠）。其余字节原样保留：
// 它们永远不会等于折叠后字面量里的 ASCII 字节。
//
// 大小写敏感的字面量也按同一张表折叠后放进自动机：这只会多出候选（"AP" 的折叠形会
// 命中 "ap"），不会漏——真正是否命中由随后的正则决定。
func foldBytes(dst []byte, src string) int {
	n := 0
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch c {
		case 0xE2: // E2 84 AA = U+212A KELVIN SIGN → 'k'
			if i+2 < len(src) && src[i+1] == 0x84 && src[i+2] == 0xAA {
				dst[n] = 'k'
				i += 2
			} else {
				dst[n] = c
			}
		case 0xC5: // C5 BF = U+017F LATIN SMALL LETTER LONG S → 's'
			if i+1 < len(src) && src[i+1] == 0xBF {
				dst[n] = 's'
				i++
			} else {
				dst[n] = c
			}
		default:
			dst[n] = foldTable[c]
		}
		n++
	}
	return n
}

func foldStr(s string) string {
	b := make([]byte, len(s))
	return string(b[:foldBytes(b, s)])
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// byteFreqTable 是典型「代码 + 英文 + JSON」文本里各 ASCII 字节的粗略频率。
// 只用来给锚点方案打分（越罕见越好），不影响正确性。
var byteFreqTable = func() [128]float64 {
	var t [128]float64
	for i := range t {
		t[i] = 0.0005
	}
	set := func(s string, f float64) {
		for i := 0; i < len(s); i++ {
			t[s[i]] = f
		}
	}
	set(" ", 0.17)
	set("\n", 0.02)
	set("\t", 0.005)
	set("\r", 0.002)
	set("e", 0.05)
	set("t", 0.04)
	set("a", 0.036)
	set("o", 0.032)
	set("i", 0.031)
	set("n", 0.03)
	set("s", 0.027)
	set("r", 0.024)
	set("h", 0.02)
	set("l", 0.017)
	set("d", 0.015)
	set("c", 0.014)
	set("u", 0.013)
	set("m", 0.012)
	set("f", 0.01)
	set("p", 0.009)
	set("g", 0.008)
	set("w", 0.008)
	set("y", 0.007)
	set("b", 0.007)
	set("v", 0.005)
	set("k", 0.003)
	set("x", 0.0015)
	set("j", 0.001)
	set("q", 0.0008)
	set("z", 0.0006)
	for c := 'A'; c <= 'Z'; c++ {
		t[c] = 0.0015
	}
	set("ACIMPST", 0.0025)
	for c := '0'; c <= '9'; c++ {
		t[c] = 0.004
	}
	set("01", 0.008)
	set(".", 0.009)
	set(",", 0.009)
	set("\"", 0.008)
	set("'", 0.003)
	set(":", 0.004)
	set(";", 0.002)
	set("()", 0.005)
	set("{}", 0.003)
	set("[]<>", 0.002)
	set("/", 0.005)
	set("\\", 0.002)
	set("|", 0.0005)
	set("-_", 0.005)
	set("=", 0.003)
	set("+*", 0.002)
	set("&%", 0.001)
	set("#", 0.002)
	set("@$`", 0.0005)
	set("!?", 0.0015)
	return t
}()

// freqFolded 是折叠形字节在文本里的出现频率：小写字母要把大写算进来。
func freqFolded(b byte) float64 {
	if b >= utf8.RuneSelf {
		return 0.0005
	}
	if 'a' <= b && b <= 'z' {
		return byteFreqTable[b] + byteFreqTable[b-32]
	}
	return byteFreqTable[b]
}
