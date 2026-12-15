package admin

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// OutboxStore 死信查询 / 重放的窄接口（由 store.MessageOutboxStore 实现）。
type OutboxStore interface {
	ListFailed(limit int) ([]model.MessageOutbox, error)
	Replay(id uint64) (bool, error)
}

// SetOutbox 注入 outbox 存储；组合根在路由装配后调用。
func (h *AdminHandler) SetOutbox(s OutboxStore) { h.outbox = s }

// failedOutboxView 对外视图：不含成员快照与插件载荷，避免泄露数据。
type failedOutboxView struct {
	ID             uint64 `json:"id"`
	MessageID      uint64 `json:"messageId"`
	ConversationID uint   `json:"conversationId"`
	ClientMsgID    string `json:"clientMsgId"`
	Status         string `json:"status"`
	Attempts       int    `json:"attempts"`
	LastError      string `json:"lastError"`
	CreatedAt      string `json:"createdAt"`
	UpdatedAt      string `json:"updatedAt"`
}

// FailedOutbox 列出超过重试上限的死信事件，供运营定位毒消息。
func (h *AdminHandler) FailedOutbox(c *gin.Context) {
	if h.outbox == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "死信查询不可用"})
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	rows, err := h.outbox.ListFailed(limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "死信查询失败"})
		return
	}
	views := make([]failedOutboxView, 0, len(rows))
	for _, ev := range rows {
		views = append(views, failedOutboxView{
			ID: ev.ID, MessageID: ev.MessageID, ConversationID: ev.ConversationID,
			ClientMsgID: ev.ClientMsgID, Status: ev.Status, Attempts: ev.Attempts,
			LastError: ev.LastError,
			CreatedAt: ev.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
			UpdatedAt: ev.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		})
	}
	c.JSON(http.StatusOK, views)
}

// ReplayOutbox 把一条死信重新入队；非 failed 行幂等返回 replayed:false。
func (h *AdminHandler) ReplayOutbox(c *gin.Context) {
	if h.outbox == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "死信重放不可用"})
		return
	}
	// ID 按 32 位解析：与其他路径参数口径一致，避免 32 位平台上 uint 静默截断。
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "事件 ID 无效"})
		return
	}
	ok, err := h.outbox.Replay(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "死信重放失败"})
		return
	}
	if ok {
		h.audit(c, "outbox_replay", "outbox", uint(id), "消息投递死信", "")
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "replayed": ok})
}
