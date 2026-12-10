package chat

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
)

// AddMember PUT /conversations/:id/members/:userId
// 目标是自己 = 入群；目标是别人 = 拉好友入群（需 caller 是好友）。
func (h *ConversationHandler) AddMember(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	targetID, ok := parseMemberID(c)
	if !ok {
		return
	}
	me := middleware.UserFrom(c)
	if targetID == me.ID {
		h.joinCore(c, convID, me.ID)
		return
	}
	h.inviteCore(c, convID, me.ID, []uint{targetID})
}

// RemoveMember DELETE /conversations/:id/members/:userId
// 目标是自己 = 退群；目标是别人 = 群主/管理员踢人。
func (h *ConversationHandler) RemoveMember(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	targetID, ok := parseMemberID(c)
	if !ok {
		return
	}
	me := middleware.UserFrom(c)
	if targetID == me.ID {
		h.leaveCore(c, convID, me.ID)
		return
	}
	h.kickCore(c, convID, me.ID, targetID)
}

// PatchMember PATCH /conversations/:id/members/:userId
// body: {admin?: bool} 或 {minutes?: int}，一次只允许修改一种属性。
func (h *ConversationHandler) PatchMember(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	targetID, ok := parseMemberID(c)
	if !ok {
		return
	}
	var req struct {
		Admin   *bool `json:"admin"`
		Minutes *int  `json:"minutes"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	if req.Admin == nil && req.Minutes == nil {
		httpx.Fail(c, http.StatusBadRequest, "没有需要修改的属性")
		return
	}
	if req.Admin != nil && req.Minutes != nil {
		httpx.Fail(c, http.StatusUnprocessableEntity, "一次只能修改角色或禁言")
		return
	}
	me := middleware.UserFrom(c)
	if req.Admin != nil {
		h.setAdminCore(c, convID, me.ID, targetID, *req.Admin)
		return
	}
	h.muteCore(c, convID, me.ID, targetID, *req.Minutes)
}

func parseMemberID(c *gin.Context) (uint, bool) {
	id, err := strconv.ParseUint(c.Param("userId"), 10, 32)
	if err != nil || id == 0 {
		httpx.Fail(c, http.StatusBadRequest, "用户 id 不合法")
		return 0, false
	}
	return uint(id), true
}
