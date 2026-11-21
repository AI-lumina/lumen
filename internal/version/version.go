// Package version 由构建时 ldflags 注入（scripts/release.sh）。
// 默认值为开发态：dev (none)。
package version

var (
	Version = "dev"
	Commit  = "none"
)

func String() string { return Version + " (" + Commit + ")" }
