//go:build embedweb

package webui

import (
	"embed"
	"io/fs"
	"log/slog"
)

// dist 由打包流程在构建前填充（scripts 里把 web/dist 复制到这里）；
// 用 all: 前缀保证 _ 与 . 开头的文件也被嵌入（Vite 产物里可能存在）。
//
//go:embed all:site
var embedded embed.FS

// Assets 返回嵌入的前端站点根目录；未嵌入时返回 nil，调用方据此跳过挂载。
func Assets() fs.FS {
	sub, err := fs.Sub(embedded, "site")
	if err != nil {
		// site 目录缺失属于构建配置错误：返回 nil 让服务按「无内嵌前端」启动，
		// 而不是带着一个永远 404 的处理器上线。
		slog.Error("webui: 嵌入的 site 不可用，将不提供内嵌前端", "err", err.Error())
		return nil
	}
	if st, err := fs.Stat(sub, "index.html"); err != nil || !st.Mode().IsRegular() {
		slog.Error("webui: 嵌入的 site 缺少 index.html，将不提供内嵌前端")
		return nil
	}
	return sub
}
