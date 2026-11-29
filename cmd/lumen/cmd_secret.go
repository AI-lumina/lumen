// lumen secret set|rm <MCP名> <槽名>（主设计 §7.8）。值存 OS keyring
// （service "lumen"，键 secret:<shareID>:<槽名>）；keyring 不可用的环境可用
// 环境变量 LUMEN_SECRET_<槽名> 兜底（设备端 LoadSecret 的顺序）。set 隐藏输入；
// watcher 不需要通知——下一轮 tick（一分钟内）发现槽录齐就自动重试安装。
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"lumen/internal/client"
	"lumen/internal/share"
)

func cmdSecret(args []string) error {
	if len(args) < 1 {
		return errors.New("用法：lumen secret set|rm <MCP名> <槽名>")
	}
	host, token, err := requireAuth()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	switch args[0] {
	case "set":
		if len(args) != 3 {
			return errors.New("用法：lumen secret set <MCP名> <槽名>")
		}
		mcpName, slot := args[1], args[2]
		if !share.ValidName(mcpName) {
			return fmt.Errorf("MCP 名字不合法：%q", mcpName)
		}
		if slot == "" || len(slot) > 100 {
			return errors.New("槽名不能为空")
		}
		shareID, err := resolveMCPShare(ctx, host, token, mcpName)
		if err != nil {
			return err
		}
		fmt.Printf("%s 的密钥槽 %s：", mcpName, slot)
		raw, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		if err != nil {
			return fmt.Errorf("读取密钥失败: %w", err)
		}
		value := strings.TrimSpace(string(raw))
		if value == "" {
			return errors.New("密钥值为空，未保存")
		}
		if err := client.SaveSecret(shareID, slot, value); err != nil {
			return fmt.Errorf("写入 keyring 失败: %w（无 keyring 的环境可用环境变量 %s）",
				err, client.SecretEnvName(slot))
		}
		fmt.Println("已保存。设备在一分钟内自动重试安装。")
		return nil
	case "rm":
		if len(args) != 3 {
			return errors.New("用法：lumen secret rm <MCP名> <槽名>")
		}
		shareID, err := resolveMCPShare(ctx, host, token, args[1])
		if err != nil {
			return err
		}
		if err := client.DeleteSecret(shareID, args[2]); err != nil {
			return fmt.Errorf("删除失败: %w", err)
		}
		fmt.Println("已删除。")
		return nil
	default:
		return fmt.Errorf("未知子命令 %q（set|rm）", args[0])
	}
}

// resolveMCPShare 按分享名在当前用户可见的 mcp 分享里找 ID。
// 名字匹配做成纯函数（pickShareByName）便于测试。
func resolveMCPShare(ctx context.Context, host, token, name string) (string, error) {
	shares, err := client.ListShares(ctx, host, token, "mcp")
	if err != nil {
		return "", fmt.Errorf("拉取分享列表失败: %w", err)
	}
	id, ok := pickShareByName(shares, name)
	if !ok {
		return "", fmt.Errorf("找不到名为 %s 的 MCP 分享（资源库共享页里确认名字）", name)
	}
	return id, nil
}

func pickShareByName(rows []share.ShareRow, name string) (string, bool) {
	for _, r := range rows {
		if r.Name == name {
			return r.ID, true
		}
	}
	return "", false
}
