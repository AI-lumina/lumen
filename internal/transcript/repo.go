package transcript

import (
	"regexp"
	"strings"
)

var (
	reRemoteSSH   = regexp.MustCompile(`git@([^:]+):(.+?)(?:\.git)?$`)
	reRemoteHTTPS = regexp.MustCompile(`https?://([^/]+)/(.+?)(?:\.git)?$`)
	reHostPath    = regexp.MustCompile(`^[a-z0-9.-]+(/[a-z0-9._-]+){2,}$`) // 两段以上：GitLab 有子组
)

// ParseRemoteURL 把 SSH / HTTPS remote URL 归一化为小写 host/owner/repo（如 "github.com/owner/repo"）；
// 无法识别时返回空串。
//
// 原先在 internal/watcher。现在 watcher（采集时决定会话归到哪个仓库）与服务端（添加项目仓库）
// 共用这一份：服务端 repos.repo 是 UNIQUE BINARY，两边在大小写或 .git 后缀上有分歧，
// 就会把一个仓库裂成两个。
func ParseRemoteURL(url string) string {
	url = strings.TrimSpace(url)
	if url == "" {
		return ""
	}
	if m := reRemoteSSH.FindStringSubmatch(url); m != nil {
		return strings.ToLower(m[1] + "/" + m[2])
	}
	if m := reRemoteHTTPS.FindStringSubmatch(url); m != nil {
		return strings.ToLower(m[1] + "/" + m[2])
	}
	return ""
}

// NormalizeRepo 接受 remote URL 或 host/owner/repo 两种写法，返回与 ParseRemoteURL 相同的形态。
// 服务端添加项目仓库时用它；无法识别返回空串。
func NormalizeRepo(raw string) string {
	raw = strings.TrimSpace(raw)
	if s := ParseRemoteURL(raw); s != "" {
		return s
	}
	s := strings.ToLower(strings.TrimSuffix(raw, ".git"))
	if !reHostPath.MatchString(s) {
		return ""
	}
	return s
}
