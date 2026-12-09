package admin

import (
	"github.com/gin-gonic/gin"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"net/http"
)

// Audits 操作审计列表（最新在前）。
func (h *AdminHandler) Audits(c *gin.Context) {
	page, pageSize := httpx.ParsePaging(c)
	rows, total, err := h.audits.List(page, pageSize)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"audits":   httpx.NonNil(rows),
		"total":    total,
		"page":     page,
		"pageSize": pageSize,
	})
}
