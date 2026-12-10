package chat

import (
	"errors"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
)

// FriendHandler 好友关系传输层：参数解析、状态码映射与通知副作用。
// 业务规则归 service.FriendService，本层不再直连 store。
type FriendHandler struct {
	svc *service.FriendService
}

func NewFriendHandler(svc *service.FriendService) *FriendHandler {
	return &FriendHandler{svc: svc}
}

// friendFail 把好友域哨兵错误映射为状态码，其余按 500。
func friendFail(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrFriendUserNotFound):
		httpx.Fail(c, http.StatusNotFound, "用户不存在")
	case errors.Is(err, service.ErrFriendSelf), errors.Is(err, service.ErrFriendSelfDelete):
		httpx.Fail(c, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, service.ErrFriendBlocked):
		httpx.Fail(c, http.StatusForbidden, "无法向对方发送好友申请")
	case errors.Is(err, service.ErrFriendConflict):
		httpx.Fail(c, http.StatusConflict, "对方已是好友或申请中")
	case errors.Is(err, service.ErrFriendRequestGone):
		httpx.Fail(c, http.StatusNotFound, "申请不存在或已处理")
	default:
		httpx.Internal(c, err)
	}
}

// List 我的好友。
func (h *FriendHandler) List(c *gin.Context) {
	rows, err := h.svc.List(middleware.UserFrom(c).ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, rows)
}

// Requests 收到的好友申请。
func (h *FriendHandler) Requests(c *gin.Context) {
	rows, err := h.svc.Requests(middleware.UserFrom(c).ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, rows)
}

// Outgoing 我发出的好友申请（待处理）。
func (h *FriendHandler) Outgoing(c *gin.Context) {
	rows, err := h.svc.Outgoing(middleware.UserFrom(c).ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, rows)
}

// Withdraw 撤回我发出的好友申请；被撤回后可重新申请。
func (h *FriendHandler) Withdraw(c *gin.Context) {
	var req struct {
		RequestID uint `json:"requestId"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	if err := h.svc.Withdraw(me.ID, req.RequestID); err != nil {
		friendFail(c, err)
		return
	}
	slog.Info("friend request withdrawn", "user", me.ID, "request", req.RequestID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Apply 发好友申请；拒绝后可重新申请（复活原记录）。
func (h *FriendHandler) Apply(c *gin.Context) {
	var req struct {
		ToUsername string `json:"toUsername"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	targetID, err := h.svc.Apply(me.ID, req.ToUsername)
	if err != nil {
		friendFail(c, err)
		return
	}
	slog.Info("friend request sent", "from", me.ID, "to", targetID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Handle 同意 / 拒绝收到的申请。
func (h *FriendHandler) Handle(c *gin.Context) {
	var req struct {
		RequestID uint `json:"requestId"`
		Accept    bool `json:"accept"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	me := middleware.UserFrom(c)
	applicantID, err := h.svc.Handle(me.ID, req.RequestID, req.Accept)
	if err != nil {
		friendFail(c, err)
		return
	}
	if req.Accept {
		slog.Info("friend request accepted", "from", applicantID, "by", me.ID)
		// 好友关系变化改变 presence / user_change 的广播受众，立即失效双方缓存
		httpx.NotifyFor(c).InvalidateRelated(me.ID, applicantID)
	} else {
		slog.Info("friend request rejected", "from", applicantID, "by", me.ID)
	}
	// 双方各自若无单聊则保持未创建（首次发消息/点开时由前端 createSingle 幂等创建）
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Remove 删除好友（路径参数 = 对方 user_id），单聊保留。
func (h *FriendHandler) Remove(c *gin.Context) {
	friendID, err := strconv.ParseUint(c.Param("friendId"), 10, 32)
	if err != nil || friendID == 0 {
		httpx.Fail(c, http.StatusBadRequest, "路径参数不合法")
		return
	}
	me := middleware.UserFrom(c)
	if err := h.svc.Remove(me.ID, uint(friendID)); err != nil {
		friendFail(c, err)
		return
	}
	slog.Info("friend removed", "user", me.ID, "friend", friendID)
	httpx.NotifyFor(c).InvalidateRelated(me.ID, uint(friendID))
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
