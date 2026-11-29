// lumen library list | uninstall <name>（主设计 §7.9）。本地状态面，不联网：
// list 显示本机已装的分享（版本、状态、缺哪些槽）；uninstall 本地卸载并清
// 记账，服务端状态由 watcher 下一轮全量上报收敛。
package main

import (
	"errors"
	"fmt"
	"path/filepath"

	"lumen/internal/agentcfg"
	"lumen/internal/library"
	"lumen/internal/watcher"
)

func cmdLibrary(args []string) error {
	if len(args) < 1 {
		return errors.New("用法：lumen library list | uninstall <name>")
	}
	dir, err := watcher.StateDir()
	if err != nil {
		return err
	}
	ledger, err := library.OpenLedger(filepath.Join(dir, "state.db"))
	if err != nil {
		return err
	}
	defer ledger.Close()
	switch args[0] {
	case "list":
		recs, err := ledger.List()
		if err != nil {
			return err
		}
		if len(recs) == 0 {
			fmt.Println("本机没有安装任何分享。")
			return nil
		}
		for _, r := range recs {
			line := fmt.Sprintf("%-8s %-30s v%-3d %s", r.Kind, r.Name, r.Version, r.State)
			if r.State == "needs_secret" && r.Detail != "" {
				line += "（缺: " + r.Detail + "）"
			}
			fmt.Println(line)
		}
		return nil
	case "uninstall":
		if len(args) != 2 {
			return errors.New("用法：lumen library uninstall <name>")
		}
		recs, err := ledger.List()
		if err != nil {
			return err
		}
		var found *library.InstallRecord
		for i := range recs {
			if recs[i].Name == args[1] {
				found = &recs[i]
				break
			}
		}
		if found == nil {
			return fmt.Errorf("本机没有名为 %s 的安装（lumen library list 查看）", args[1])
		}
		var agents agentcfg.Config
		if err := agents.Fill(); err != nil {
			return err
		}
		u := library.NewLocalUninstaller(library.Config{
			Agents:     agents,
			LibraryDir: filepath.Join(dir, "library"),
			Ledger:     ledger,
		})
		detail, err := u.UninstallLocal(*found)
		if err != nil {
			return err
		}
		fmt.Println(detail)
		fmt.Println("服务端状态由 watcher 下一轮上报收敛。")
		return nil
	default:
		return fmt.Errorf("未知子命令 %q（list | uninstall）", args[0])
	}
}
