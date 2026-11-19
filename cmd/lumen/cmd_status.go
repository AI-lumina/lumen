package main

import (
	"context"
	"fmt"
	"time"

	"lumen/internal/client"
)

// cmdStatus 实现 lumen status：登录态（/api/me）+ watcher 进程探测。
func cmdStatus(_ []string) error {
	host, token, err := client.LoadAuth()
	if err != nil {
		fmt.Println("未登录。运行 lumen login <服务器地址> 开始登录。")
		printWatcherState()
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	u, err := client.Me(ctx, host, token)
	cancel()
	if err != nil {
		fmt.Printf("已配置服务器 %s，但登录态无效或服务器不可达：%v\n", host, err)
		fmt.Println("重新登录：lumen login", host)
		printWatcherState()
		return nil
	}

	email := u.Email
	if email == "" {
		email = "-"
	}
	fmt.Printf("用户：%s（%s）\n角色：%s\n邮箱：%s\n服务器：%s\n",
		displayUser(u), u.Username, u.Role, email, host)
	printWatcherState()
	return nil
}

func printWatcherState() {
	if watcherRunning() {
		fmt.Println("watcher：运行中")
		return
	}
	fmt.Println("watcher：未运行（lumen watch 手动运行，或 lumen install 注册自启）")
}
