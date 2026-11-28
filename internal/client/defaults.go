// 客户端默认配置：随发行包内嵌的服务器地址（构建时打进二进制）。
// 改默认登录目标 = 改 defaults.json 再重新打包；运行时仍可用
// `lumen login <服务器地址>` 或 `--host` 覆盖单个设备的选择。
package client

import (
	_ "embed"
	"encoding/json"
)

//go:embed defaults.json
var defaultsJSON []byte

// DefaultServerURL 返回内嵌的服务器默认地址；配置为空或损坏时返回空串，
// 调用方回退到交互式输入（绝不因配置文件问题 panic）。
func DefaultServerURL() string {
	return parseDefaults(defaultsJSON)
}

// parseDefaults 从 JSON 原文提取 serverURL；任何问题返回空串。
func parseDefaults(data []byte) string {
	var d struct {
		ServerURL string `json:"serverURL"`
	}
	if err := json.Unmarshal(data, &d); err != nil {
		return ""
	}
	return d.ServerURL
}
