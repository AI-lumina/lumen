package redact

// acAutomaton 是字节级 Aho-Corasick 自动机（锚点预筛用，见 prefilter.go）。
//
// 根用 256 项稠密表：正常文本里绝大多数字节不是任何锚点字面量的首字节，一趟比较就能
// 跳过；其余状态的子节点很少，用线性扫描的小切片比 map 快。构建后只读，并发安全。
// 扫描在折叠后的字节上进行（与 regexp 的 (?i) 折叠等价类一致，见 prefilter.go 的
// foldBytes），所以字面量一律以折叠形式建树。
type acAutomaton struct {
	root  [256]int32 // 根的转移；0 = 无
	edges [][]acEdge // 非根状态的转移
	fail  []int32
	out   [][]int32 // 以该状态结尾的字面量指向的触发项：模式位，或 n 之后的核槽位
}

type acEdge struct {
	b    byte
	next int32
}

// acNode 是建树期的 trie 节点；BFS 编号后转成 acAutomaton 的数组形态。
type acNode struct {
	children map[byte]*acNode
	ids      []int32 // 以此节点结尾的字面量指向的触发项
	b        byte    // 进入本节点的字节
	next     int32   // BFS 编号（= 自动机状态）
	parent   int32
}

// buildAC 从「折叠后的字面量 → 触发项」建自动机。
func buildAC(lits map[string][]int32) acAutomaton {
	root := &acNode{children: map[byte]*acNode{}}
	for lit, ids := range lits {
		cur := root
		for i := 0; i < len(lit); i++ {
			c := lit[i]
			child := cur.children[c]
			if child == nil {
				child = &acNode{children: map[byte]*acNode{}, b: c}
				cur.children[c] = child
			}
			cur = child
		}
		cur.ids = append(cur.ids, ids...)
	}
	nodes := []*acNode{root}
	for qi := 0; qi < len(nodes); qi++ { // BFS：fail 指向更浅的节点，先于本节点处理完
		u := nodes[qi]
		for _, c := range u.children {
			c.next = int32(len(nodes))
			c.parent = u.next
			nodes = append(nodes, c)
		}
	}
	a := acAutomaton{
		fail:  make([]int32, len(nodes)),
		out:   make([][]int32, len(nodes)),
		edges: make([][]acEdge, len(nodes)),
	}
	for b, c := range root.children {
		a.root[b] = c.next
	}
	for _, n := range nodes[1:] {
		f := a.fail[n.parent]
		for f != 0 && a.gotoState(f, n.b) == 0 {
			f = a.fail[f]
		}
		if g := a.gotoState(f, n.b); g != 0 && g != n.next {
			a.fail[n.next] = g
		}
		n.ids = append(append([]int32(nil), a.out[a.fail[n.next]]...), n.ids...)
		a.out[n.next] = n.ids
		es := make([]acEdge, 0, len(n.children))
		for _, c := range n.children {
			es = append(es, acEdge{b: c.b, next: c.next})
		}
		a.edges[n.next] = es
	}
	return a
}

// gotoState 是状态 st 经字节 b 的转移；0 = 无。根状态查稠密表。
func (a *acAutomaton) gotoState(st int32, b byte) int32 {
	if st == 0 {
		return a.root[b]
	}
	for _, e := range a.edges[st] {
		if e.b == b {
			return e.next
		}
	}
	return 0
}

// scanFolded 边折叠边扫描 s，把命中的触发项置进 c。折叠规则与 foldBytes 相同，
// 逐字节就地进行（不经缓冲区）：ASCII 大写字母小写化，KELVIN SIGN（E2 84 AA）与
// LATIN SMALL LETTER LONG S（C5 BF）两段序列分别折成 'k'、's'。
func (a *acAutomaton) scanFolded(s string, c *candSet) {
	st := int32(0)
	for i := 0; i < len(s); i++ {
		b := s[i]
		var fb byte
		if b < utf8RuneSelf {
			fb = foldTable[b]
		} else {
			switch b {
			case 0xE2:
				if i+2 < len(s) && s[i+1] == 0x84 && s[i+2] == 0xAA {
					fb = 'k'
					i += 2
				} else {
					fb = b
				}
			case 0xC5:
				if i+1 < len(s) && s[i+1] == 0xBF {
					fb = 's'
					i++
				} else {
					fb = b
				}
			default:
				fb = b
			}
		}
		if st == 0 {
			if st = a.root[fb]; st == 0 {
				continue
			}
		} else {
			for {
				if n := a.gotoState(st, fb); n != 0 {
					st = n
					break
				}
				if st = a.fail[st]; st == 0 {
					st = a.root[fb]
					break
				}
			}
		}
		if o := a.out[st]; len(o) > 0 {
			for _, id := range o {
				c.set(int(id))
			}
		}
	}
}

const utf8RuneSelf = 0x80
