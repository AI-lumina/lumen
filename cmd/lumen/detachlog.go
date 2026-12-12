package main

import (
	"log"
	"os"
	"path/filepath"
)

// detachedLogMaxBytes 是后台进程单个日志文件的体积上限：超过即把现文件转存为
// <name>.1（覆盖上一份），再从空文件继续。只留一份历史——这些日志只用来事后
// 排查，不值得为它占住磁盘。
const detachedLogMaxBytes = 8 << 20

// redirectLogToStateDir 让后台分离启动的子进程把日志落到 <状态目录>/logs/<name>
// （追加），标准输出 / 标准错误也指向同一个文件。
//
// log 包的默认输出在包初始化时就已绑定到当时的 os.Stderr：事后改 os.Stderr 这个
// 变量不会改变它的去向。所以这里必须显式 log.SetOutput——只改 os.Stderr 的话
// [watcher] 那些日志一行都落不了盘，无人值守 + quiet 模式下出了错就完全没有
// 线索（2026-12 排查服务端停机期间采集空转时发现）。
//
// 任何一步失败都返回 nil：日志写不进文件不该拦住后台进程启动（此时保持原样）。
func redirectLogToStateDir(stateDir, name string) *os.File {
	logDir := filepath.Join(stateDir, "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return nil
	}
	path := filepath.Join(logDir, name)
	if fi, err := os.Stat(path); err == nil && fi.Size() > detachedLogMaxBytes {
		_ = os.Rename(path, path+".1") // 转存失败就继续追加，下次启动再试
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil
	}
	log.SetOutput(f)
	os.Stdout = f
	os.Stderr = f
	return f
}
