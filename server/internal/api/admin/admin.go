package admin

import (
	"log/slog"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// AdminHandler 站长后台。
type AdminHandler struct {
	users     *store.UserStore
	convs     *store.ConversationStore
	msgs      *store.MessageStore
	plugins   *store.PluginStore
	audits    *store.AuditStore
	settings  *store.SettingStore
	mailer    *service.Mailer
	cfg       config.Config
	userAdmin UserAdminManager
	announce  AnnounceManager
	outbox    OutboxStore         // 死信查询 / 重放（可为 nil：测试环境）
	callQuota CallQuotaAdminStore //语音通话配额（可为 nil：未启用语音通话）

	// 概览计数短 TTL 缓存（见 statsSnapshot）。
	statsMu   sync.Mutex
	statsAt   time.Time
	statsSnap adminStatsSnapshot
}

// adminStartedAt 进程启动时间，用于概览里的运行时长。
var adminStartedAt = time.Now()

// UserAdminManager 用户治理业务窄接口（由 service.UserAdminService 实现）。
// 封禁 / 解封 / 重置密码 / 角色调整 / 资料编辑规则归内核，handler 只做传输与通知。
type UserAdminManager interface {
	UpdateProfile(id uint, callerIsOwner bool, nickname *string, email *string) (*model.User, error)
	Ban(id uint, days int, reason string, now time.Time) (*time.Time, error)
	Unban(id uint) error
	ResetPassword(id uint, plaintext string, hashFn func(string) (string, error)) error
	SetRole(callerID uint, callerIsOwner bool, id uint, role string) (bool, error)
}

// AnnounceManager 公告业务窄接口（由 service.AnnounceService 实现）。
type AnnounceManager interface {
	Publish(adminID uint, rawContent string) (*model.Conversation, *model.Message, []uint, error)
}

func NewAdminHandler(
	cfg config.Config,
	users *store.UserStore,
	convs *store.ConversationStore,
	msgs *store.MessageStore,
	plugins *store.PluginStore,
	audits *store.AuditStore,
	settings *store.SettingStore,
	mailer *service.Mailer,
) *AdminHandler {
	return &AdminHandler{
		users: users, convs: convs, msgs: msgs, plugins: plugins,
		audits: audits, settings: settings, mailer: mailer, cfg: cfg,
		userAdmin: service.NewUserAdminService(users),
		announce:  service.NewAnnounceService(convs),
	}
}

// audit 记录一条站长操作。写失败只打日志，不影响主流程。
func (h *AdminHandler) audit(c *gin.Context, action, targetType string, targetID uint, targetName, detail string) {
	admin := middleware.UserFrom(c)
	if admin == nil {
		return
	}
	if err := h.audits.Record(store.AuditEntry{
		AdminID:    admin.ID,
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		TargetName: targetName,
		Detail:     detail,
		IP:         c.ClientIP(),
	}); err != nil {
		slog.Warn("admin audit write failed", "action", action, "target", targetID, "err", err.Error())
	}
}
