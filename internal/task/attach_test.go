package task

import (
	"strings"
	"testing"
)

func TestCleanFileName(t *testing.T) {
	cases := map[string]string{
		"report.pdf":                      "report.pdf",
		`C:\Users\x\报告.pdf`:               "报告.pdf",
		"../../etc/passwd":                "passwd",
		"a\x00b.txt":                      "ab.txt",
		"":                                "attachment",
		".":                               "attachment",
		"..":                              "attachment",
		"...":                             "attachment",
		"///":                             "attachment",
		"   ":                             "attachment",
		"\x00\t":                          "attachment",
		strings.Repeat("长", 300) + ".txt": strings.Repeat("长", 200),
	}
	for in, want := range cases {
		if got := CleanFileName(in); got != want {
			t.Errorf("CleanFileName(%q) = %q, want %q", in, got, want)
		}
	}
}
