package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"lumen/internal/client"
	"lumen/internal/watcher"
)

// cmdLogout 实现 lumen logout：先停后台采集，再吊销服务端会话、清除本机凭据与
// 采集状态。watcher 与界面进程同名（都是 lumen.exe），没法按进程名只杀它；它
// 认状态目录里的停止请求文件（watcher.Stop），所以注销由这里发起停止、等它退出
// 后再清凭据——它内存里握着这份会话，不能边跑边清。
func cmdLogout(_ []string) error {
	if watcher.Running() {
		fmt.Println("正在停止后台采集（watcher）…")
		if err := watcher.Stop(20 * time.Second); err != nil {
			return err
		}
		fmt.Println("后台采集已停止。")
	}
	host, token, err := client.LoadAuth()
	if errors.Is(err, client.ErrNoToken) {
		fmt.Println("当前未登录。")
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取登录态：%w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	logoutErr := client.Logout(ctx, host, token)
	cancel()
	if logoutErr != nil {
		// 服务器不可达 / 会话已失效：不阻塞本地清理，旧会话到服务端过期前自然失效
		fmt.Printf("服务端吊销未完成（%v）；仍继续清除本机状态。\n", logoutErr)
	}
	if err := client.ClearAuth(host); err != nil {
		return fmt.Errorf("清除本地凭据：%w", err)
	}
	if err := watcher.ClearLocalState(); err != nil {
		return fmt.Errorf("清除采集状态：%w", err)
	}
	fmt.Printf("已退出登录：%s\n", host)
	fmt.Println("本机凭据与采集指纹已清除；换账号登录后近期会话按新账号重新上传（全量：lumen watch --once --backfill）。")
	return nil
}
