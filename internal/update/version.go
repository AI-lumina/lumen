package update

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"
)

var describeRe = regexp.MustCompile(`(?:^|-)\d+-g[0-9a-f]+(?:-|$)`)

type semver struct {
	n   [3]int
	pre string
}

// Released 报告 v 是否为正式/预发布版本号（排除 dev、dirty 与 git describe 后缀）。
func Released(v string) bool {
	s := parseSemver(v)
	return s != nil && !describeRe.MatchString(s.pre) && !strings.Contains(s.pre, "dirty")
}

// NormalizeVersion 去掉首尾空白与前缀 v，便于统一展示与比对。
func NormalizeVersion(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}

// Newer 报告语义化版本 a 是否严格新于 b。
func Newer(a, b string) bool {
	x, y := parseSemver(a), parseSemver(b)
	if x == nil || y == nil {
		return false
	}
	for i := range 3 {
		if x.n[i] != y.n[i] {
			return x.n[i] > y.n[i]
		}
	}
	return comparePre(x.pre, y.pre) > 0
}

func parseSemver(v string) *semver {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	v, _, _ = strings.Cut(v, "+")
	v, pre, hasPre := strings.Cut(v, "-")
	if hasPre && pre == "" {
		return nil
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return nil
	}
	var s semver
	for i, p := range parts {
		if p == "" || p[0] == '+' || p[0] == '-' {
			return nil
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil
		}
		s.n[i] = n
	}
	s.pre = pre
	return &s
}

func comparePre(a, b string) int {
	switch {
	case a == b:
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	}
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(x) && i < len(y); i++ {
		m, errM := strconv.ParseUint(x[i], 10, 64)
		n, errN := strconv.ParseUint(y[i], 10, 64)
		switch {
		case errM == nil && errN == nil:
			if m != n {
				return cmp.Compare(m, n)
			}
		case errM == nil:
			return -1
		case errN == nil:
			return 1
		default:
			if c := strings.Compare(x[i], y[i]); c != 0 {
				return c
			}
		}
	}
	return cmp.Compare(len(x), len(y))
}
