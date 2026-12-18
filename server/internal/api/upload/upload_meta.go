package upload

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
)

// Meta 供同源的自动加载视频读取对象大小。对象存储的 CORS 配置通常不开放读
// Content-Length，浏览器直接发 HEAD 会被拦；改由已鉴权的服务端向自己的存储查询，
// 不暴露对象存储凭据，也不接受任意 URL（必须通过 Storage.Owns 归属校验）。
func (h *UploadHandler) Meta(c *gin.Context) {
	if me := middleware.UserFrom(c); me == nil {
		httpx.Fail(c, http.StatusUnauthorized, "未登录")
		return
	}
	raw := strings.TrimSpace(c.Query("url"))
	// 归属方法多只校验原始前缀，不能单独防住百分号编码的路径穿越。
	if raw == "" || len(raw) > 1024 || strings.ContainsAny(raw, "\x00\\") || !h.storage.Owns(raw) {
		httpx.Fail(c, http.StatusBadRequest, "不是本站存储的地址")
		return
	}
	u, err := url.Parse(raw)
	if err != nil || u.Path == "" || strings.HasPrefix(raw, "/uploads/") {
		httpx.Fail(c, http.StatusBadRequest, "该地址不支持查询大小")
		return
	}
	inspector, ok := h.storage.(service.ObjectInspector)
	if !ok {
		httpx.Fail(c, http.StatusBadRequest, "当前存储不支持查询大小")
		return
	}
	key := strings.TrimPrefix(u.EscapedPath(), "/")
	// Owns 校验的是客户端提供的字符串；按实际传给对象存储的 key 再检查每段，
	// 拒绝一次或多次编码的 ./..、分隔符和隐藏段，避免解码前后边界不一致。
	segments := strings.Split(key, "/")
	for i, segment := range segments {
		decoded, err := url.PathUnescape(segment)
		// 一次解码后仍含 % 表示多重编码，不猜测存储后续会解码几层。
		if err != nil || decoded == "" || strings.HasPrefix(decoded, ".") || strings.ContainsAny(decoded, "/%\\\x00") {
			httpx.Fail(c, http.StatusBadRequest, "非法的对象地址")
			return
		}
		segments[i] = decoded
	}
	key = strings.Join(segments, "/")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	stat, err := inspector.StatObject(ctx, key)
	if err != nil || stat.Size <= 0 {
		httpx.Fail(c, http.StatusBadGateway, "读取对象信息失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"size": stat.Size})
}
