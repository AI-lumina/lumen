package transcript

import "testing"

func TestParseRemoteURL(t *testing.T) {
	cases := map[string]string{
		"git@github.com:Owner/Repo.git":     "github.com/owner/repo",
		"git@gitlab.com:group/sub/repo":     "gitlab.com/group/sub/repo",
		"https://GitHub.com/Owner/Repo.git": "github.com/owner/repo",
		" https://github.com/o/r ":          "github.com/o/r",
		"GitHub.com/Owner/Repo":             "", // 没有协议头，不是 remote URL
		"":                                  "",
		"not a url":                         "",
	}
	for in, want := range cases {
		if got := ParseRemoteURL(in); got != want {
			t.Errorf("ParseRemoteURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeRepo(t *testing.T) {
	cases := map[string]string{
		"git@github.com:Owner/Repo.git": "github.com/owner/repo",
		"https://GitHub.com/Owner/Repo": "github.com/owner/repo",
		"GitHub.com/Owner/Repo":         "github.com/owner/repo",
		"github.com/o/r.git":            "github.com/o/r",
		"github.com/o/r":                "github.com/o/r",
		"gitlab.com/group/sub/repo":     "gitlab.com/group/sub/repo", // 子组可以嵌套
		"github.com/o":                  "",                          // 少一段
		"":                              "",
		"ssh://x":                       "",
		"github.com/a b/c":              "",
	}
	for in, want := range cases {
		if got := NormalizeRepo(in); got != want {
			t.Errorf("NormalizeRepo(%q) = %q, want %q", in, got, want)
		}
	}
}
