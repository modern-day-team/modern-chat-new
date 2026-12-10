package admin

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// ownershipView 是站长转让请求的对外形态（附带双方用户名，方便面板直接展示）。
type ownershipView struct {
	ID        uint       `json:"id"`
	FromID    uint       `json:"fromUserId"`
	FromName  string     `json:"fromName"`
	ToID      uint       `json:"toUserId"`
	ToName    string     `json:"toName"`
	Status    string     `json:"status"`
	Note      string     `json:"note"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt *time.Time `json:"expiresAt"`
}

func (h *AdminHandler) viewOf(t *store.OwnershipTransfer) ownershipView {
	v := ownershipView{
		ID:        t.ID,
		FromID:    t.FromUserID,
		ToID:      t.ToUserID,
		Status:    t.Status,
		Note:      t.Note,
		CreatedAt: t.CreatedAt,
		ExpiresAt: t.ExpiresAt,
	}
	if u, err := h.users.ByID(t.FromUserID); err == nil && u != nil {
		v.FromName = u.Username
	}
	if u, err := h.users.ByID(t.ToUserID); err == nil && u != nil {
		v.ToName = u.Username
	}
	return v
}

// PendingOwnership 返回「我是谁、谁想转给我、我发出去的那一条」，面板据此渲染。
func (h *AdminHandler) PendingOwnership(c *gin.Context) {
	me := middleware.UserFrom(c)
	if me == nil {
		httpx.Fail(c, http.StatusUnauthorized, "未登录")
		return
	}
	incoming, err := h.users.PendingTransfersFor(me.ID)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, "读取转让请求失败")
		return
	}
	outgoing, err := h.users.OutgoingTransfer(me.ID)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, "读取转让请求失败")
		return
	}
	in := make([]ownershipView, 0, len(incoming))
	for i := range incoming {
		in = append(in, h.viewOf(&incoming[i]))
	}
	resp := gin.H{"incoming": in, "outgoing": nil, "isOwner": me.IsOwner}
	if outgoing != nil {
		resp["outgoing"] = h.viewOf(outgoing)
	}
	c.JSON(http.StatusOK, resp)
}

// StaffList 给站长转让时选择目标：只列站长与管理员。
func (h *AdminHandler) StaffList(c *gin.Context) {
	me := middleware.UserFrom(c)
	if me == nil {
		httpx.Fail(c, http.StatusUnauthorized, "未登录")
		return
	}
	var staff []model.User
	if err := h.users.ListStaff(&staff); err != nil {
		httpx.Fail(c, http.StatusInternalServerError, "读取管理员列表失败")
		return
	}
	out := make([]gin.H, 0, len(staff))
	for _, u := range staff {
		out = append(out, gin.H{
			"id":       u.ID,
			"username": u.Username,
			"nickname": u.Nickname,
			"role":     u.Role,
			"owner":    u.IsOwner,
		})
	}
	c.JSON(http.StatusOK, gin.H{"staff": out})
}

// TransferOwnership 站长发起转让：只能转给管理员（普通用户没有管理面板，无法确认）。
func (h *AdminHandler) TransferOwnership(c *gin.Context) {
	me := middleware.UserFrom(c)
	if me == nil {
		httpx.Fail(c, http.StatusUnauthorized, "未登录")
		return
	}
	if !me.IsOwner {
		httpx.Fail(c, http.StatusForbidden, store.ErrOwnerOnly.Error())
		return
	}
	var req struct {
		ToUserID uint `json:"toUserId"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.ToUserID == 0 {
		httpx.Fail(c, http.StatusBadRequest, "缺少转让对象")
		return
	}
	if req.ToUserID == me.ID {
		httpx.Fail(c, http.StatusBadRequest, store.ErrTransferTarget.Error())
		return
	}
	target, err := h.users.ByID(req.ToUserID)
	if err != nil || target == nil {
		httpx.Fail(c, http.StatusNotFound, "账号不存在")
		return
	}
	raw, err := h.users.RawRole(req.ToUserID)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, "读取账号失败")
		return
	}
	if raw == "owner" {
		httpx.Fail(c, http.StatusBadRequest, store.ErrTransferTarget.Error())
		return
	}
	if raw != "admin" {
		httpx.Fail(c, http.StatusBadRequest, "只能转让给管理员，请先把对方设为管理员")
		return
	}
	if target.BannedUntil != nil && target.BannedUntil.After(time.Now()) {
		httpx.Fail(c, http.StatusBadRequest, "该账号已被封禁，不能接手站长")
		return
	}
	tr, err := h.users.CreateTransfer(me.ID, req.ToUserID)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, "创建转让请求失败")
		return
	}
	h.audit(c, "transfer_owner", "user", target.ID, target.Username, "to="+target.Username)
	c.JSON(http.StatusOK, gin.H{"ok": true, "transfer": h.viewOf(tr)})
}

// RespondOwnership 旧动作端点：body {id, accept}。
func (h *AdminHandler) RespondOwnership(c *gin.Context) {
	var req struct {
		ID     uint `json:"id"`
		Accept bool `json:"accept"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.ID == 0 {
		httpx.Fail(c, http.StatusBadRequest, "缺少转让请求编号")
		return
	}
	h.respondOwnershipCore(c, req.ID, req.Accept)
}

// CancelOwnership 旧动作端点：body {id}。
func (h *AdminHandler) CancelOwnership(c *gin.Context) {
	var req struct {
		ID uint `json:"id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.ID == 0 {
		httpx.Fail(c, http.StatusBadRequest, "缺少转让请求编号")
		return
	}
	h.cancelOwnershipCore(c, req.ID)
}

// PatchOwnershipTransfer RESTful 资源端点：
// PATCH /admin/ownership-transfers/:id {status:"accepted"|"rejected"|"cancelled"}。
func (h *AdminHandler) PatchOwnershipTransfer(c *gin.Context) {
	id64, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil || id64 == 0 {
		httpx.Fail(c, http.StatusBadRequest, "转让请求编号不合法")
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	switch req.Status {
	case "accepted":
		h.respondOwnershipCore(c, uint(id64), true)
	case "rejected":
		h.respondOwnershipCore(c, uint(id64), false)
	case "cancelled":
		h.cancelOwnershipCore(c, uint(id64))
	default:
		httpx.Fail(c, http.StatusBadRequest, "status 只能是 accepted / rejected / cancelled")
	}
}

func (h *AdminHandler) respondOwnershipCore(c *gin.Context, id uint, accept bool) {
	me := middleware.UserFrom(c)
	if me == nil {
		httpx.Fail(c, http.StatusUnauthorized, "未登录")
		return
	}
	tr, err := h.users.RespondTransfer(id, me.ID, accept)
	if err != nil {
		switch err {
		case store.ErrTransferNotFound:
			httpx.Fail(c, http.StatusNotFound, "转让请求不存在")
		case store.ErrTransferExpired:
			httpx.Fail(c, http.StatusBadRequest, "转让请求已过期")
		case store.ErrTransferTarget:
			httpx.Fail(c, http.StatusForbidden, "这个转让请求不是发给你的")
		default:
			httpx.Fail(c, http.StatusInternalServerError, "处理转让请求失败")
		}
		return
	}
	action := "decline_owner"
	if accept {
		action = "accept_owner"
	}
	h.audit(c, action, "user", me.ID, me.Username, "transfer="+tr.Status)
	c.JSON(http.StatusOK, gin.H{"ok": true, "transfer": h.viewOf(tr)})
}

func (h *AdminHandler) cancelOwnershipCore(c *gin.Context, id uint) {
	me := middleware.UserFrom(c)
	if me == nil {
		httpx.Fail(c, http.StatusUnauthorized, "未登录")
		return
	}
	if err := h.users.CancelTransfer(id, me.ID); err != nil {
		switch err {
		case store.ErrTransferNotFound:
			httpx.Fail(c, http.StatusNotFound, "转让请求不存在")
		case store.ErrTransferTarget:
			httpx.Fail(c, http.StatusForbidden, "只能撤回自己发起的转让")
		default:
			httpx.Fail(c, http.StatusInternalServerError, "撤回失败")
		}
		return
	}
	h.audit(c, "cancel_owner", "user", me.ID, me.Username, "id")
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
