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
	if raw == "" || len(raw) > 1024 || strings.Contains(raw, "..") || !h.storage.Owns(raw) {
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
	key := strings.TrimPrefix(u.Path, "/")
	if unescaped, err := url.PathUnescape(key); err == nil {
		key = unescaped
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	stat, err := inspector.StatObject(ctx, key)
	if err != nil || stat.Size <= 0 {
		httpx.Fail(c, http.StatusBadGateway, "读取对象信息失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"size": stat.Size})
}
