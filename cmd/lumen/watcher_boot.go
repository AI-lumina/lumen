package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"lumen/internal/client"
	"lumen/internal/watcher"
)

// ensureWatcher 在「已登录且没有 watcher 在跑」时后台拉起一个（无控制台）。
// 打开客户端（lumen ui，含双击入口）与壳内登录都会调用：用户不需要再记
// `lumen install` / `lumen watch`，登录即开始采集；注销会先停它，下次登录
// 再自动拉起。返回是否真的启动了一个。
//
// 不走 `watch --detach`：那个父进程按 os.Args 拼子进程参数（从 ui 入口调用
// 会拼成 `ui … --detach-child`）。这里直接派生 `watch --quiet --detach-child`，
// 分离属性与 detach 父进程一致；--detach-child 自己把日志落到 stateDir/logs。
func ensureWatcher() (bool, error) {
	if watcher.Running() {
		return false, nil
	}
	if _, _, err := client.LoadAuth(); err != nil {
		return false, nil // 未登录：登录成功后会再调一次
	}
	exe, err := os.Executable()
	if err != nil {
		return false, err
	}
	if exe, err = filepath.Abs(exe); err != nil {
		return false, err
	}
	cmd := exec.Command(exe, "watch", "--quiet", "--detach-child")
	cmd.SysProcAttr = detachSysProcAttr()
	if err := cmd.Start(); err != nil {
		return false, fmt.Errorf("启动后台采集失败：%w", err)
	}
	// 子进程长跑；go Wait 只负责回收，界面退出不影响它（分离进程组）。
	go func() { _ = cmd.Wait() }()
	return true, nil
}
