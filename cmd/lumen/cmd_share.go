package main

import (
	"errors"
	"fmt"

	"lumen/internal/client"
)

// cmdShare 实现 lumen share on|off：打开或关闭 skill 与 MCP 清单的上报。
// 纯本地操作，写 settings.json；不碰服务端上已经上报的清单。
func cmdShare(args []string) error {
	if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
		return errors.New("用法：lumen share on|off（打开或关闭 skill 与 MCP 清单的上报）")
	}
	settings, err := client.LoadSettings()
	if err != nil {
		return err
	}
	if err := settings.SetCatalog(args[0] == "on"); err != nil {
		return err
	}
	if args[0] == "on" {
		fmt.Println("已打开 skill 与 MCP 清单的上报。")
		fmt.Println("上报的只有名字、描述、指纹这类元数据；配置值要等你开启某一项的分享之后才上传。")
	} else {
		fmt.Println("已关闭 skill 与 MCP 清单的上报。服务端上已经上报的清单会保留。")
	}
	if watcherRunning() {
		fmt.Println("watcher 下一轮（一分钟内）生效。")
	} else {
		fmt.Println("watcher 未运行；下次启动 watcher 时生效。")
	}
	return nil
}
