package share

import (
	"net"
	"net/url"
	"regexp"
	"strings"
)

// windowsDriveRe 匹配 Windows 的盘符绝对路径（C:\ 或 C:/）。
var windowsDriveRe = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

// MCPLocalOnly 报告一个 MCP 定义是不是只在发布它的那台机器上能用：地址是本机
// 回环地址（localhost、127.0.0.0/8、::1），或命令写成了绝对路径（别的机器、
// 别的用户下未必在同一个位置）。只提示，不拦截——机器配置一样的团队照装。
//
// 判定与运行它的操作系统无关：清单在设备上扫，导入确认框里的提示在服务端算，
// 两边必须得出同一个结论，所以不用 filepath.IsAbs（它只认当前系统的写法）。
// 参数不看：命令行开关（cmd 的 /c）和路径分不清，宁可少报。
func MCPLocalOnly(spec MCPSpec) bool {
	if spec.URL != "" {
		if u, err := url.Parse(spec.URL); err == nil {
			if host := u.Hostname(); host != "" {
				ip := net.ParseIP(host)
				if strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback()) {
					return true
				}
			}
		}
	}
	return isAbsPathAnyOS(spec.Command)
}

// isAbsPathAnyOS 判断 s 是不是绝对路径——按写法判断，不看当前操作系统：
// 盘符开头、UNC（\\）或 / 开头都算。
func isAbsPathAnyOS(s string) bool {
	return strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\\`) || windowsDriveRe.MatchString(s)
}
