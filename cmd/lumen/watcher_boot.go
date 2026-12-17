package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"lumen/internal/client"
	"lumen/internal/watcher"
)

// ensureWatcher 在「已配置目标服务器且没有 watcher 在跑」时后台拉起一个（无控制台）。
// 打开客户端（lumen ui，含双击入口）与壳内配置服务器/登录都会调用：无需先登录，
// 启动即可按持久设备身份自动开始采集；同服务器登录、退出、切换账号均不重启 watcher。
// 返回是否真的启动了一个。
//
// 不走 `watch --detach`：那个父进程按 os.Args 拼子进程参数（从 ui 入口调用
// 会拼成 `ui … --detach-child`）。这里直接派生 `watch --quiet --detach-child`，
// 分离属性与 detach 父进程一致；--detach-child 自己把日志落到 stateDir/logs。
func ensureWatcher() (bool, error) {
	if watcher.Running() {
		return false, nil
	}
	host := client.ResolveTargetHost()
	if host == "" {
		if h, _, err := client.LoadAuth(); err == nil {
			host = h
		}
	}
	if host == "" {
		return false, nil // 尚无默认服务器配置，等用户在界面配置服务器地址或登录后再拉起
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
