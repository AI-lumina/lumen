package share

import (
	"regexp"
	"strings"
)

// 密钥槽的写法：MCP 定义里该保护的值写成 {{lumen-secret:<槽名>}}。槽名确定性地
// 生成，同一份配置在任何设备上、任何版本里得到相同的槽名。分享流已移除，这套
// 语法仍被团队仓库对账（mcp/*.yaml）与 agent 配置的读写（agentcfg）使用：安装
// 时槽引用经 client.LoadSecret（环境变量 LUMEN_SECRET_<槽名>）替换成真实值。

const (
	secretPrefix = "{{lumen-secret:"
	secretSuffix = "}}"
)

var nonSlotChar = regexp.MustCompile(`[^A-Z0-9_]+`)

// SecretRef 返回槽 slot 在定义里的写法。
func SecretRef(slot string) string { return secretPrefix + slot + secretSuffix }

// SlotName 把任意名字变成合法槽名：大写，非 [A-Z0-9_] 换成 _，去掉首尾的 _。
func SlotName(name string) string {
	s := nonSlotChar.ReplaceAllString(strings.ToUpper(name), "_")
	return strings.Trim(s, "_")
}
