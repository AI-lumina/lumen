package uiconsole

import "testing"

// TestServerTargetInvalidUsesLoopback 锁住坏地址的哨兵落在回环：系统代理会
// 接管一切主机名，假域名会让壳的 502 被代理的 502 顶替（console_test.go 的
// TestProxyWithoutAuthAndUnreachable 在配了 HTTP_PROXY 的机器上就是这样翻车的）。
func TestServerTargetInvalidUsesLoopback(t *testing.T) {
	for _, host := range []string{"", "not a url", "http://", "ftp://weird host/"} {
		u := serverTarget(host)
		if u.Scheme != "http" || u.Host != "127.0.0.1:0" {
			t.Fatalf("%q 的哨兵应是 127.0.0.1:0，得到 %s", host, u)
		}
	}
	u := serverTarget("https://team.example.com:3000")
	if u.String() != "https://team.example.com:3000" {
		t.Fatalf("合法地址被改写：%s", u)
	}
}
