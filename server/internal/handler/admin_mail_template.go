package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/service"
)

// MailTemplateHandler 邮件模板：站长查看本地状态、触发缺失下载。
type MailTemplateHandler struct{}

// NewMailTemplateHandler 构造。
func NewMailTemplateHandler() *MailTemplateHandler {
	return &MailTemplateHandler{}
}

// List GET /api/v1/admin/mail-templates：列出全部模板的本地状态。
func (h *MailTemplateHandler) List(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"items": service.MailTemplateList()})
}

// Sync POST /api/v1/admin/mail-templates/sync：下载缺失模板（可按 kind 单个）。
func (h *MailTemplateHandler) Sync(c *gin.Context) {
	var req struct {
		Kind string `json:"kind"`
	}
	_ = c.ShouldBindJSON(&req)

	kinds := []string{req.Kind}
	if req.Kind == "" {
		kinds = []string{"code", "reset", "login", "notice", "announce"}
	}

	items := make([]map[string]any, 0, len(kinds))
	for _, kind := range kinds {
		body, source, err := service.EnsureMailTemplate(kind)
		if err != nil {
			items = append(items, map[string]any{"kind": kind, "status": "failed", "error": err.Error()})
			continue
		}
		items = append(items, map[string]any{"kind": kind, "status": source, "bytes": len(body)})
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "items": items})
}
