package admin

import (
	"fmt"
	"github.com/gin-gonic/gin"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"log/slog"
	"net/http"
)

// Plugins 插件聚合列表（按 name，含全局下架状态）。
func (h *AdminHandler) Plugins(c *gin.Context) {
	page, pageSize := httpx.ParsePaging(c)
	rows, total, err := h.plugins.AdminList(page, pageSize)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"plugins":  httpx.NonNil(rows),
		"total":    total,
		"page":     page,
		"pageSize": pageSize,
	})
}

// SetPluginGlobalDisabled 旧动作端点：body 携带 name + disabled。

// SetPluginGlobalDisabled 旧动作端点：body 携带 name + disabled。
func (h *AdminHandler) SetPluginGlobalDisabled(c *gin.Context) {
	var req struct {
		Name     string `json:"name"`
		Disabled bool   `json:"disabled"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	h.setPluginGlobalDisabled(c, req.Name, req.Disabled)
}

// SetPluginGlobalDisabledByName RESTful 资源端点：PATCH /admin/plugins/:name。

// SetPluginGlobalDisabledByName RESTful 资源端点：PATCH /admin/plugins/:name。
func (h *AdminHandler) SetPluginGlobalDisabledByName(c *gin.Context) {
	var req struct {
		Disabled bool `json:"disabled"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	h.setPluginGlobalDisabled(c, c.Param("name"), req.Disabled)
}

func (h *AdminHandler) setPluginGlobalDisabled(c *gin.Context, name string, disabled bool) {
	if name == "" || len([]rune(name)) > 30 {
		httpx.Fail(c, http.StatusBadRequest, "插件名不合法")
		return
	}
	affected, err := h.plugins.SetGlobalDisabledByName(name, disabled)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if affected == 0 {
		httpx.Fail(c, http.StatusNotFound, "插件不存在")
		return
	}
	action := "restore_plugin"
	if disabled {
		action = "disable_plugin"
	}
	h.audit(c, action, "plugin", 0, name, fmt.Sprintf("affected=%d", affected))
	slog.Warn("plugin globally toggled",
		"name", name, "disabled", disabled, "affected", affected,
		"by", middleware.UserFrom(c).ID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "affected": affected})
}

// SetRole 调整账号角色：只有站长能改，且只能改成「管理员」或「用户」。
// 站长自身不能在这里降级（要换站长必须走「转让站长」并由对方确认），
// 目标若是站长同样拒绝，避免出现两个站长或站点没人能管。

// PurgePlugin 旧动作端点：body 携带 name + userId。
func (h *AdminHandler) PurgePlugin(c *gin.Context) {
	var req struct {
		Name   string `json:"name"`
		UserID uint   `json:"userId"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	h.purgePlugin(c, req.Name, req.UserID)
}

// PurgePluginInstallations RESTful 资源端点：DELETE /admin/plugins/:name/installations。
// 可选 body {userId}；留空表示清除所有用户。

// PurgePluginInstallations RESTful 资源端点：DELETE /admin/plugins/:name/installations。
// 可选 body {userId}；留空表示清除所有用户。
func (h *AdminHandler) PurgePluginInstallations(c *gin.Context) {
	var req struct {
		UserID uint `json:"userId"`
	}
	if c.Request.ContentLength > 0 && !httpx.Bind(c, &req) {
		return
	}
	h.purgePlugin(c, c.Param("name"), req.UserID)
}

func (h *AdminHandler) purgePlugin(c *gin.Context, name string, userID uint) {
	if name == "" || len([]rune(name)) > 30 {
		httpx.Fail(c, http.StatusBadRequest, "插件名不合法")
		return
	}
	affected, err := h.plugins.PurgeByName(name, userID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if affected == 0 {
		httpx.Fail(c, http.StatusNotFound, "没有匹配的插件安装记录")
		return
	}
	h.audit(c, "purge_plugin", "plugin", userID, name,
		fmt.Sprintf("affected=%d userId=%d", affected, userID))
	slog.Warn("plugin purged",
		"name", name, "userId", userID, "affected", affected, "by", middleware.UserFrom(c).ID)
	c.JSON(http.StatusOK, gin.H{"ok": true, "affected": affected})
}

// Announce 全站公告：写入系统会话（type=3）并向所有用户推送。
//
// 系统会话首次发送时创建，并把当时所有用户加为成员；之后新注册用户
// 在下次公告时补入（AddMembersIgnoreDuplicate 幂等）。
