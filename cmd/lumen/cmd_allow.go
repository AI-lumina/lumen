package main

import (
	"errors"
	"fmt"
	"os"

	"lumen/internal/client"
	"lumen/internal/watcher"
)

// cmdAllow / cmdDeny 实现 lumen allow 与 lumen deny：
// 解析当前目录所属 repo（git origin 归一化）→ 写入 settings.json。
// 纯本地操作，无需登录。
func cmdAllow(_ []string) error { return setRepoAllowed(true) }

func cmdDeny(_ []string) error { return setRepoAllowed(false) }

func setRepoAllowed(allowed bool) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	repo := watcher.ResolveRepoID(cwd)
	if repo == nil {
		return errors.New("当前目录不是 git 仓库（或没有 origin remote），无法解析 repo id")
	}

	settings, err := client.LoadSettings()
	if err != nil {
		return err
	}
	if allowed {
		if err := settings.Allow(*repo); err != nil {
			return err
		}
	} else {
		if err := settings.Deny(*repo); err != nil {
			return err
		}
	}

	action := "允许上传"
	if !allowed {
		action = "不再上传"
	}
	fmt.Printf("%s：repo=%s 已写入 settings.json\n", action, *repo)
	if settings.Mode == client.ModeAllowlist {
		fmt.Println("当前为 allowlist 模式：只有显式 allow 的仓库会上传。")
	} else {
		fmt.Println("当前为 denylist 模式：除显式 deny 外的仓库都会上传。")
	}
	fmt.Println("watcher 下轮扫描即生效（被 deny 跳过的文件不记指纹，allow 后自动恢复上传）。")
	return nil
}
