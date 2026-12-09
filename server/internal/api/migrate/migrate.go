package migrate

// 旧站迁移 HTTP 接口（契约：modern-chat-new/docs/architecture/旧站迁移方案.md §4）。
//
// 所有接口都是 JSON POST；除 /api/auth/migrate-login（在 auth.go）外，
// 必须携带请求头 X-Migrate-Secret，与 LEGACY_API_SECRET 做常量时间比较。
// 业务逻辑全部在 service.MigrateService，本文件只做参数校验与错误到
// HTTP 状态码的映射（契约 §4 的错误语义：503 未启用、401 密钥/票据错误、
// 404 用户或任务不存在、409 已迁移/未完成）。

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
)

// MigrateHandler 旧站迁移接口。
type MigrateHandler struct {
	cfg        config.Config
	svc        *service.MigrateService
	secretHash [sha256.Size]byte
}

// NewMigrateHandler 构造迁移接口处理器；svc 在迁移功能关闭时也不会连接旧库。
// 预先哈希密钥：比较时两侧都是固定长度，避免 length mismatch 提前返回泄露长度。
func NewMigrateHandler(cfg config.Config, svc *service.MigrateService) *MigrateHandler {
	return &MigrateHandler{
		cfg:        cfg,
		svc:        svc,
		secretHash: sha256.Sum256([]byte(cfg.LegacyAPISecret)),
	}
}

// guard 统一校验「功能已启用 + X-Migrate-Secret 正确」。
// 返回 false 时响应已写好，调用方直接 return。
func (h *MigrateHandler) guard(c *gin.Context) bool {
	if h.svc == nil || !h.svc.Enabled() {
		httpx.Fail(c, http.StatusServiceUnavailable, "迁移功能未启用")
		return false
	}
	gotHash := sha256.Sum256([]byte(c.GetHeader("X-Migrate-Secret")))
	if subtle.ConstantTimeCompare(gotHash[:], h.secretHash[:]) != 1 {
		// 密钥试错是安全信号（迁移接口能拖全站用户数据），必须留痕
		slog.Warn("migrate secret rejected", "remote", c.ClientIP(), "path", c.Request.URL.Path)
		httpx.Fail(c, http.StatusUnauthorized, "无效的迁移密钥")
		return false
	}
	return true
}

// failMigrate 把 service 层错误映射成契约约定的 HTTP 状态码。
func (h *MigrateHandler) failMigrate(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrMigrateDisabled):
		httpx.Fail(c, http.StatusServiceUnavailable, "迁移功能未启用")
	case errors.Is(err, service.ErrLegacyUnavailable):
		// 旧库连不上是运维事故（对用户只是 503），必须落到服务端日志
		slog.Error("legacy database unavailable", "err", err.Error())
		httpx.Fail(c, http.StatusServiceUnavailable, "旧站数据库不可用，请稍后再试")
	case errors.Is(err, service.ErrLegacyUserNotFound):
		httpx.Fail(c, http.StatusNotFound, "旧站用户不存在")
	case errors.Is(err, service.ErrAlreadyMigrated):
		httpx.Fail(c, http.StatusConflict, "已迁移")
	case errors.Is(err, service.ErrJobNotFound):
		httpx.Fail(c, http.StatusNotFound, "迁移任务不存在")
	case errors.Is(err, service.ErrJobNotFinished):
		httpx.Fail(c, http.StatusConflict, "迁移尚未完成")
	case errors.Is(err, service.ErrNoLegacyMap):
		httpx.Fail(c, http.StatusNotFound, "该用户尚未迁移")
	case errors.Is(err, service.ErrTicketInvalid):
		httpx.Fail(c, http.StatusUnauthorized, "登录票据无效或已过期")
	default:
		httpx.Internal(c, err)
	}
}

// Preview 预览旧站用户与可迁移数据量（§4.1，只读）。
// POST /api/migrate/preview  {"legacyUserId": 123}
func (h *MigrateHandler) Preview(c *gin.Context) {
	if !h.guard(c) {
		return
	}
	var req struct {
		LegacyUserID int32 `json:"legacyUserId"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	if req.LegacyUserID <= 0 {
		httpx.Fail(c, http.StatusBadRequest, "legacyUserId 无效")
		return
	}
	res, err := h.svc.Preview(req.LegacyUserID)
	if err != nil {
		h.failMigrate(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// Start 创建迁移任务（§4.2）。
// POST /api/migrate/start  {"legacyUserId": 123, "excludePrivateIds": [...], "excludeGroupIds": [...]}
// 排除列表语义：省略或为 null = 全部迁移；列表里是「明确不要迁移的旧消息 id」，
// 其余全部迁移（空数组等同不排除）。这样 preview 只展示 50 条样例也不会误删数据。
func (h *MigrateHandler) Start(c *gin.Context) {
	if !h.guard(c) {
		return
	}
	var req struct {
		LegacyUserID      int32    `json:"legacyUserId"`
		ExcludePrivateIDs *[]int64 `json:"excludePrivateIds"`
		ExcludeGroupIDs   *[]int64 `json:"excludeGroupIds"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	if req.LegacyUserID <= 0 {
		httpx.Fail(c, http.StatusBadRequest, "legacyUserId 无效")
		return
	}
	res, err := h.svc.Start(req.LegacyUserID, excludeIDList(req.ExcludePrivateIDs), excludeIDList(req.ExcludeGroupIDs))
	if err != nil {
		h.failMigrate(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// Tick 推进迁移（§4.3，每次最多 200 条消息或一个阶段）。
// POST /api/migrate/tick  {"jobId": "..."}
func (h *MigrateHandler) Tick(c *gin.Context) {
	if !h.guard(c) {
		return
	}
	var req struct {
		JobID string `json:"jobId"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	if req.JobID == "" {
		httpx.Fail(c, http.StatusBadRequest, "jobId 不能为空")
		return
	}
	res, err := h.svc.Tick(req.JobID)
	if err != nil {
		h.failMigrate(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// Complete 迁移完成后签发票据（§4.4）。
// POST /api/migrate/complete  {"jobId": "..."}
func (h *MigrateHandler) Complete(c *gin.Context) {
	if !h.guard(c) {
		return
	}
	var req struct {
		JobID string `json:"jobId"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	if req.JobID == "" {
		httpx.Fail(c, http.StatusBadRequest, "jobId 不能为空")
		return
	}
	res, err := h.svc.Complete(req.JobID)
	if err != nil {
		h.failMigrate(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// CompleteExisting 对已迁移用户直接签发票据（§4.4 complete-existing）。
// POST /api/migrate/complete-existing  {"legacyUserId": 123}
func (h *MigrateHandler) CompleteExisting(c *gin.Context) {
	if !h.guard(c) {
		return
	}
	var req struct {
		LegacyUserID int32 `json:"legacyUserId"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	if req.LegacyUserID <= 0 {
		httpx.Fail(c, http.StatusBadRequest, "legacyUserId 无效")
		return
	}
	res, err := h.svc.CompleteExisting(req.LegacyUserID)
	if err != nil {
		h.failMigrate(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// excludeIDList 把排除列表转成去重后的旧消息 id 切片：
// nil（字段省略或为 null）表示「不排除任何消息」；空数组同样返回空切片。
func excludeIDList(ids *[]int64) []int64 {
	if ids == nil {
		return nil
	}
	seen := make(map[int64]bool, len(*ids))
	out := make([]int64, 0, len(*ids))
	for _, id := range *ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}
