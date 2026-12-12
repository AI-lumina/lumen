package share

import "testing"

// MCPLocalOnly：定义里引用了只在这台机器上才有的东西——本机回环地址，或写成
// 绝对路径的命令——装到别的设备上不能用。只认这两条，别的（裸命令名、外网
// 地址、参数里的 /c 这类开关）都算可移植。判定与运行它的操作系统无关：
// Windows 上报的条目，服务端跑在 Linux 上也要得出同样的结论。
func TestMCPLocalOnly(t *testing.T) {
	cases := []struct {
		name string
		spec MCPSpec
		want bool
	}{
		{"回环地址 127.0.0.1", MCPSpec{Transport: TransportHTTP, URL: "http://127.0.0.1:3425/mcp"}, true},
		{"localhost", MCPSpec{Transport: TransportSSE, URL: "http://localhost:8080/sse"}, true},
		{"IPv6 回环", MCPSpec{Transport: TransportHTTP, URL: "http://[::1]:8080/mcp"}, true},
		{"外网地址", MCPSpec{Transport: TransportHTTP, URL: "https://mcp.example.com/mcp"}, false},
		{"形似 localhost 的域名", MCPSpec{Transport: TransportHTTP, URL: "https://localhost.evil.example/mcp"}, false},
		{"Windows 绝对路径的命令", MCPSpec{Transport: TransportStdio, Command: `C:\Users\me\AppData\Local\Programs\magpie\magpie.exe`}, true},
		{"UNC 路径的命令", MCPSpec{Transport: TransportStdio, Command: `\\server\share\tool.exe`}, true},
		{"POSIX 绝对路径的命令", MCPSpec{Transport: TransportStdio, Command: "/home/me/bin/tool"}, true},
		{"裸命令名", MCPSpec{Transport: TransportStdio, Command: "npx", Args: []string{"-y", "server"}}, false},
		{"cmd 包装：参数里的 /c 是开关不是路径", MCPSpec{Transport: TransportStdio, Command: "cmd", Args: []string{"/c", "npx", "-y", "server"}}, false},
		{"没有地址也没有命令", MCPSpec{Transport: TransportStdio}, false},
	}
	for _, c := range cases {
		if got := MCPLocalOnly(c.spec); got != c.want {
			t.Errorf("%s：MCPLocalOnly = %v，want %v", c.name, got, c.want)
		}
	}
}
