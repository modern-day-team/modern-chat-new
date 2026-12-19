//go:build !embedweb

package webui

import "io/fs"

// Assets 在未使用 embedweb 标签时恒返回 nil：前端仍由 Nginx（或任意静态服务器）
// 托管，进程只提供 /api、/ws 与 /uploads。返回 nil 是「不接管」的显式约定，
// 而不是错误——绝大多数部署都是这种形态。
func Assets() fs.FS { return nil }
