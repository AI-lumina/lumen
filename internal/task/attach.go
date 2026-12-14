package task

import (
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// 附件上限（协作设计 §10.3）。网页上传与 lumen mcp 的 task_attach 两端共用。
const (
	MaxAttachmentBytes = 10 << 20 // 单个文件
	MaxAttachmentTotal = 50 << 20 // 单个任务合计
	MaxAttachments     = 100      // 单个任务最多几个
)

// CleanFileName 得到一个可以安全展示与下载的文件名：去掉路径部分与控制字符，限制长度。
// 反斜杠先换成斜杠，Windows 与 Unix 的路径写法都能剥干净。
// 只做路径层的安全。Windows 保留设备名（CON、NUL）、结尾的点与空格、RTL 控制字符都保留：
// 这个名字只用于展示与下载（Content-Disposition 带引号、界面经 React 转义），不参与拼路径。
func CleanFileName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	if utf8.RuneCountInString(name) > 200 {
		name = string([]rune(name)[:200])
	}
	// 剩下的全是分隔符、点或空白也算「没有可用名字」（`///`、`   `、`...`）。
	if strings.Trim(name, " ./\\") == "" {
		return "attachment"
	}
	return name
}
