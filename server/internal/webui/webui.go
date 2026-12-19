// Package webui 把前端构建产物（web/dist）嵌进二进制，让自托管部署可以只分发
// 一个可执行文件，不必再配 Nginx 托管静态资源。
//
// 是否嵌入由构建标签决定：
//
//	go build -tags embedweb ./cmd/server      // 嵌入 server/internal/webui/site
//	go build ./cmd/server                     // 不嵌入，Assets() 返回 nil
//
// 默认不嵌入，是因为仓库里没有构建产物（web/dist 在 .gitignore 中），CI 的
// server job 也不会先跑前端构建；把嵌入做成默认会让 `go build ./...` 直接失败。
// 单二进制发版由打包流程先把 web/dist 复制到 server/internal/webui/site/，再加标签构建。
package webui

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// New 以 fsys 为根构造静态资源处理器。
//
// 语义刻意收窄到「只服务静态站点」，不做目录列举、不跟随符号链接：
//
//   - 命中常规文件：直接返回；`assets/` 前缀视为带内容哈希的不可变资源，
//     给一年 immutable；其余（含 index.html）用 no-cache，保证发版后立刻生效。
//   - 未命中且路径没有扩展名：按 SPA 路由回退到 index.html（刷新 /chat 不会 404）。
//   - 未命中且带扩展名：404 —— 缺失的 .js/.css 必须真切报错，
//     否则会以 200 返回 HTML，浏览器拿到 text/html 的脚本直接语法错误。
func New(fsys fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// path.Clean 之后再拼前导斜杠：`/../secret` 之类的穿越会在这里被消掉，
		// fs.ValidPath 再兜一层（它拒绝 ".." 段与空段）。
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		if fs.ValidPath(name) {
			if st, err := fs.Stat(fsys, name); err == nil && st.Mode().IsRegular() {
				serveFile(w, r, fsys, name, st)
				return
			}
		}
		if path.Ext(name) == "" {
			if st, err := fs.Stat(fsys, "index.html"); err == nil && st.Mode().IsRegular() {
				serveFile(w, r, fsys, "index.html", st)
				return
			}
		}
		http.NotFound(w, r)
	})
}

// serveFile 用 ServeContent 处理 Range / If-None-Match，并给出缓存策略。
func serveFile(w http.ResponseWriter, r *http.Request, fsys fs.FS, name string, st fs.FileInfo) {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// 前端 bundle 已知大小，ReadFile 的内存开销可接受；换 http.ServeFileFS 需要
	// go1.22+ 且对 embed.FS 的 ModTime 恒为零，会失去 Last-Modified。
	if strings.HasPrefix(name, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		// index.html 与根目录的其它文件不带哈希：改版必须立刻可见，
		// 否则用户刷新仍是旧页面（旧页面又指向已删除的 assets/*）。
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, modTime(st), strings.NewReader(string(data)))
}

// modTime 只用于 Last-Modified。embed.FS 的 ModTime 恒为零值，
// 此时不设置比给一个假时间更诚实（客户端会退化为按 ETag/长度判断）。
func modTime(st fs.FileInfo) time.Time {
	t := st.ModTime()
	if t.IsZero() || t.Year() < 2000 {
		return time.Time{}
	}
	return t
}
