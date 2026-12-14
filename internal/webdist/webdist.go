// Package webdist 是前端构建产物的唯一嵌入点（web/ → vite build → dist/），
// 服务端（internal/api）与客户端（internal/uiconsole，即 lumen ui）共用——方向
// 文档 P9「客户端是同一份界面的壳」，靠的就是这一份产物。
//
// 仓库里提交了占位 dist/index.html 保证 go:embed 始终可编译；正式流程：先
// `cd web && bun run build`（emptyOutDir 会替换占位文件）再 go build。Built()
// 报告嵌进去的是不是真实产物。
package webdist

import (
	"embed"
	"io/fs"
	"strings"
)

// all 嵌入 dist/ 子树（index.html、assets/、图标、manifest）。全新克隆里只有占位的
// index.html，目录模式照样匹配，不会因为「没有匹配的文件」编译失败。
//
//go:embed all:dist
var all embed.FS

// placeholderMark 是仓库里占位 index.html 的特征串。
const placeholderMark = "lumen dev placeholder"

// FS 返回构建产物子树（根就是 dist/：index.html 在根上）。
func FS() fs.FS {
	sub, err := fs.Sub(all, "dist")
	if err != nil {
		// fs.Sub 对合法的名字不会出错；真出了错是构建问题，启动即失败好过带病运行。
		panic("webdist: embed broken: " + err.Error())
	}
	return sub
}

// Built 报告嵌入的是否为真实构建产物（占位页 → false）。
func Built() bool {
	data, err := all.ReadFile("dist/index.html")
	return err == nil && !strings.Contains(string(data), placeholderMark)
}
