package router

import "github.com/gin-gonic/gin"

// servePublicFile 公开静态资源（头像）的文件服务：与 serveUploadFile 共用同一套
// 路径校验与 ETag/Range 处理，只把缓存语义改为 public —— 头像可通过 CDN 与
// 任意账号共享缓存，不受 Cookie 影响。
func servePublicFile(c *gin.Context, base, rel string) {
	serveFileWithPolicy(c, base, rel, true)
}
