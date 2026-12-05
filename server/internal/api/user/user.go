package user

import (
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// SessionRevoker 消费方定义的窄接口（由 service.SessionService 实现）。
type SessionRevoker interface {
	RevokeAll(uid uint) error
}

// UserHandler 用户搜索。
type UserHandler struct {
	users    *store.UserStore
	sessions SessionRevoker
}

func NewUserHandler(users *store.UserStore) *UserHandler { return &UserHandler{users: users} }

// SetSessions 注入会话撤销能力（可选；未注入时 logout-others 仍靠 tv+1 全端失效）。
func (h *UserHandler) SetSessions(sessions SessionRevoker) { h.sessions = sessions }

// Search 搜人（摘要，不含 email）。
func (h *UserHandler) Search(c *gin.Context) {
	kw := c.Query("kw")
	if len([]rune(kw)) == 0 || len([]rune(kw)) > 50 {
		httpx.Fail(c, http.StatusBadRequest, "关键词需为 1-50 个字符")
		return
	}
	rows, err := h.users.Search(kw, 20)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, rows)
}

// LogoutOthers 让该账号的所有登录态失效（token_version+1）。
//
// 当前 JWT 是无状态的，没有「单条会话」标识，因此这里只能一次性让全部设备
// 重新登录。对用户表现为「退出所有设备」，对安全场景（怀疑令牌泄露）够用。
func (h *UserHandler) LogoutOthers(c *gin.Context) {
	me := middleware.UserFrom(c)
	if err := h.users.BumpTokenVersion(me.ID); err != nil {
		httpx.Internal(c, err)
		return
	}
	// 仅 bump token_version 不会影响已建立的 WS 连接（它们只缓存握手时的 tv），
	// 必须显式踢掉，否则旧连接可以继续收发消息直到自然断开。
	if h.sessions != nil {
		if err := h.sessions.RevokeAll(me.ID); err != nil {
			// 撤销记录失败不阻断：tv+1 本身已经让所有旧 token 失效
			slog.Warn("logout others revoke sessions failed", "uid", me.ID, "err", err.Error())
		}
	}
	httpx.NotifyFor(c).KickUser(me.ID, "已退出所有设备，请重新登录")
	slog.Info("logout all devices", "uid", me.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
