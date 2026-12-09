package admin

import (
	"errors"
	"fmt"
	"github.com/gin-gonic/gin"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"log/slog"
	"net/http"
	"strings"
)

// Announce 全站公告：写入系统会话（type=3）并向所有用户推送。
//
// 系统会话首次发送时创建，并把当时所有用户加为成员；之后新注册用户
// 在下次公告时补入（AddMembersIgnoreDuplicate 幂等）。
func (h *AdminHandler) Announce(c *gin.Context) {
	var req struct {
		Content string `json:"content"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	admin := middleware.UserFrom(c)
	if admin == nil {
		httpx.Fail(c, http.StatusUnauthorized, "未登录")
		return
	}

	conv, msg, userIDs, err := h.announce.Publish(admin.ID, req.Content)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrAnnounceContent), errors.Is(err, service.ErrAnnounceNoUsers):
			httpx.Fail(c, http.StatusBadRequest, err.Error())
		default:
			httpx.Internal(c, err)
		}
		return
	}
	content := strings.TrimSpace(req.Content)

	frame := gin.H{
		"type":      "message",
		"id":        msg.ID,
		"convId":    conv.ID,
		"from":      gin.H{"id": admin.ID, "nickname": admin.Nickname},
		"content":   content,
		"msgType":   "text",
		"createdAt": msg.CreatedAt,
	}
	// 公告可能补入新成员（AddMembersIgnoreDuplicate），失效成员列表缓存
	httpx.NotifyFor(c).InvalidateMembers(conv.ID)
	httpx.NotifyFor(c).ToUsers(userIDs, frame)
	httpx.NotifyFor(c).ToUsers(userIDs, gin.H{"type": "conv_change", "convId": conv.ID})

	h.audit(c, "announce", "system", conv.ID, "系统通知", content)
	slog.Warn("announce sent",
		"conv", conv.ID, "msg", msg.ID, "recipients", len(userIDs), "by", admin.ID)
	// 站内推送之外的邮件副本：异步发，不拖慢接口；失败只记日志（公告本身已经送达）。
	go h.mailAnnounce(conv.ID, content)
	c.JSON(http.StatusOK, gin.H{
		"ok":         true,
		"convId":     conv.ID,
		"messageId":  msg.ID,
		"recipients": len(userIDs),
	})
}

// mailAnnounce 把全站公告按腾讯云 SES 公告模板（240872）抄送一份到邮箱。
//
// 模板里的链接是 https://<站点>/app/{{noticePath}}，所以 noticePath 给一个能
// 定位到这次公告的稳定片段；页面侧没有对应路由时前端会回落到聊天首页。

// mailAnnounce 把全站公告按腾讯云 SES 公告模板（240872）抄送一份到邮箱。
//
// 模板里的链接是 https://<站点>/app/{{noticePath}}，所以 noticePath 给一个能
// 定位到这次公告的稳定片段；页面侧没有对应路由时前端会回落到聊天首页。
func (h *AdminHandler) mailAnnounce(convID uint, content string) {
	if h.mailer == nil || !h.mailer.Ready() {
		return
	}
	recips, err := h.users.AnnounceRecipients()
	if err != nil {
		slog.Error("announce mail: list recipients", "err", err.Error())
		return
	}
	if len(recips) == 0 {
		return
	}
	title := "站点公告"
	path := fmt.Sprintf("system-%d", convID)
	sent, failed := 0, 0
	for _, r := range recips {
		if err := h.mailer.SendAnnounce(r.Email, title, content, path); err != nil {
			failed++
			continue
		}
		sent++
	}
	slog.Info("announce mail done", "conv", convID, "sent", sent, "failed", failed)
}

// Audits 操作审计列表（最新在前）。
