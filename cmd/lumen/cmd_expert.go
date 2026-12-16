// lumen expert：本机隔离专家包管理（与本机全局 skills 彻底隔离，安装在 <StateDir>/experts/<slug>/）。
//
//	lumen expert list                      列出本机已安装的专家及其专属技能
//	lumen expert import <file.tar.gz>      导入本地专家压缩包到本机隔离目录 [--publish]
//	lumen expert install <slug>            从服务端下载专家包并安装到本机隔离目录
//	lumen expert uninstall <slug>          卸载本机专家及其全部专属技能
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lumen/internal/client"
	"lumen/internal/experts"
	"lumen/internal/watcher"
)

func cmdExpert(args []string) error {
	if len(args) == 0 {
		return errors.New("用法：lumen expert <list | import <file.tar.gz> [--publish] | install <slug> | uninstall <slug>>")
	}
	stateDir, err := watcher.StateDir()
	if err != nil {
		return err
	}
	store := experts.NewLocalStore(filepath.Join(stateDir, "experts"))

	switch args[0] {
	case "list":
		list, err := store.List()
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Println("本机还没有安装隔离专家包。可用 lumen expert import <file.tar.gz> 或在界面中安装。")
			return nil
		}
		for _, item := range list {
			skCount := len(item.Expert.Skills)
			fmt.Printf("%-32s  %-18s  专属技能:%d  目录:%s\n", item.Slug, item.Expert.Name, skCount, item.Dir)
		}
		return nil

	case "import":
		if len(args) < 2 {
			return errors.New("用法：lumen expert import <file.tar.gz> [--publish]")
		}
		path := args[1]
		publish := false
		for _, a := range args[2:] {
			if a == "--publish" {
				publish = true
			}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("读取压缩包失败：%w", err)
		}
		inst, err := store.InstallFromTarGz(data, filepath.Base(path))
		if err != nil {
			return err
		}
		fmt.Printf("已安装专家「%s」（%s）到独立目录：%s\n", inst.Expert.Name, inst.Slug, inst.Dir)
		if len(inst.Expert.Skills) > 0 {
			fmt.Printf("专属技能（仅该专家可用，未写入全局 skills）：%s\n", strings.Join(inst.Expert.Skills, "、"))
		}
		if publish {
			host, token, err := client.LoadAuth()
			if err != nil {
				return fmt.Errorf("本机已导入，但未登录服务端无法提交发布：%w", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			up, err := client.UploadExpertBundle(ctx, host, token, filepath.Base(path), data, true)
			if err != nil {
				return fmt.Errorf("本机已导入，但提交服务端发布失败：%w", err)
			}
			fmt.Printf("已提交服务端（状态：%s，id：%s）。\n", up.Status, up.ID)
		}
		return nil

	case "install":
		if len(args) < 2 {
			return errors.New("用法：lumen expert install <slug>")
		}
		host, token, err := client.LoadAuth()
		if err != nil {
			return fmt.Errorf("尚未登录，请先运行 lumen login <服务地址>：%w", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		tgz, err := client.DownloadExpertBundle(ctx, host, token, args[1])
		if err != nil {
			return fmt.Errorf("下载专家包失败：%w", err)
		}
		inst, err := store.InstallFromTarGz(tgz, args[1]+".tar.gz")
		if err != nil {
			return err
		}
		fmt.Printf("已安装专家「%s」（%s）到独立目录：%s\n", inst.Expert.Name, inst.Slug, inst.Dir)
		if len(inst.Expert.Skills) > 0 {
			fmt.Printf("专属技能（仅该专家可用）：%s\n", strings.Join(inst.Expert.Skills, "、"))
		}
		return nil

	case "uninstall":
		if len(args) < 2 {
			return errors.New("用法：lumen expert uninstall <slug>")
		}
		if err := store.Uninstall(args[1]); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("本机未安装专家 %q", args[1])
			}
			return err
		}
		fmt.Printf("已卸载本机专家 %s 及其专属技能。\n", args[1])
		return nil

	default:
		return fmt.Errorf("未知子命令 %q（支持 list | import | install | uninstall）", args[0])
	}
}
