// Package router 汇总全部路由与中间件装配。
package router

import (
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-contrib/gzip"
	"gorm.io/gorm"

	"github.com/gin-gonic/gin"

	adminapi "github.com/modern-day-team/modern-chat-new/server/internal/api/admin"
	authapi "github.com/modern-day-team/modern-chat-new/server/internal/api/auth"
	chatapi "github.com/modern-day-team/modern-chat-new/server/internal/api/chat"
	migrateapi "github.com/modern-day-team/modern-chat-new/server/internal/api/migrate"
	plugapi "github.com/modern-day-team/modern-chat-new/server/internal/api/plugin"
	siteapi "github.com/modern-day-team/modern-chat-new/server/internal/api/site"
	uploadapi "github.com/modern-day-team/modern-chat-new/server/internal/api/upload"
	userapi "github.com/modern-day-team/modern-chat-new/server/internal/api/user"
	avatar "github.com/modern-day-team/modern-chat-new/server/internal/avatar"
	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/metrics"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/serverplugin"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
	"github.com/modern-day-team/modern-chat-new/server/internal/voicegw"
	"github.com/modern-day-team/modern-chat-new/server/internal/webui"
	"github.com/modern-day-team/modern-chat-new/server/internal/ws"
)

// Deps 路由依赖容器。
type Deps struct {
	Cfg           config.Config
	DB            *gorm.DB
	Mailer        *service.Mailer
	Notifier      httpx.Notifier
	WS            *ws.Hub
	AuthLimiter   middleware.Limiter // 认证类接口按 IP 限流
	PluginLimiter middleware.Limiter // 插件安装按用户限流
	MsgLimiter    middleware.Limiter // 消息限流（WS 与服务端插件宿主共用）
	// LimiterFactory 为其余按用途隔离的限流点创建后端。main 在 Redis 可用时
	// 注入共享配额工厂，否则回退内存；测试未注入时按内存处理。
	LimiterFactory middleware.LimiterFactory
	// MailSends 发信风控计数（日限额 / 发送间隔；测试可为 nil）
	MailSends *store.MailSendStore
	// Settings 与 Storage 由 main 装配（Hub 也要用同一个 Storage 做 URL 归属校验）
	Settings *store.SettingStore
	Storage  service.Storage
	// Backup 备份服务（可为 nil：测试环境或未启用）
	Backup *service.BackupService
	// Updater 站长后台图形化更新（可为 nil：测试环境；Docker / 裸机自动不可用）
	Updater *service.Updater
	// AutoUpdater 自动更新调度器（可为 nil：未启用；状态并入 /update/status）
	AutoUpdater *service.AutoScheduler
	// Push Web Push 服务（可为 nil 或未配置，此时前端显示「未启用」）
	Push *service.PushService
	// ServerPlugins 服务端插件运行时（main 构造并启动；测试可为 nil）
	ServerPlugins *serverplugin.Runtime
	// Outbox 消息分发事件存储（main 与 Hub 共用同一实例；测试可为 nil）
	Outbox *store.MessageOutboxStore
}

// New 装配引擎。
func New(d Deps) *gin.Engine {
	// 限流后端按用途隔离：每个用途一个独立键前缀，避免同一 IP/UID 在不同
	// 接口间串配额。未注入工厂（测试）时回退内存版，保持既有行为。
	limiterFactory := d.LimiterFactory
	if limiterFactory == nil {
		limiterFactory = middleware.MemoryLimiterFactory
	}
	newLimiter := func(name string, perMin, burst int) middleware.Limiter {
		return limiterFactory(name, perMin, burst)
	}

	r := gin.New()
	// 修复缺陷：gin 默认 trustedProxies 为 0.0.0.0/0 + ::/0（信任所有代理），
	// 客户端可伪造 X-Forwarded-For 冒充任意 IP，从而绕过按 IP 的认证接口限流。
	// 这里显式限定为配置的可信代理（默认仅回环）；配置非法时告警并退化为
	// 不信任任何代理 —— 传 nil 的语义是「不使用任何转发头」，ClientIP() 只取 RemoteAddr。
	if err := r.SetTrustedProxies(d.Cfg.TrustedProxies); err != nil {
		slog.Warn("invalid TRUSTED_PROXIES, falling back to distrusting all proxies",
			"value", d.Cfg.TrustedProxies, "err", err.Error())
		_ = r.SetTrustedProxies(nil)
	}
	// RequestID 必须在 Logger 之前：日志行要带上同一个关联 ID，
	// 否则「用户报障 → 捞日志」这一步只能靠时间窗口猜。
	r.Use(gin.Recovery(), middleware.RequestID(), middleware.Logger())
	// 跨源（CORS）：按 FRONTEND_URL 白名单放行 Web / 桌面 WebView / 移动 WebView 的
	// 浏览器来源，预检 OPTIONS 直接 204。必须在路由与限流之前——否则预检会被
	// 认证接口的 10/min 限流误伤。原生客户端无 Origin，不受影响。
	r.Use(middleware.CORS(d.Cfg.FrontendURLs))
	// Prometheus 指标：记录路由级请求计数，并导出 /api/metrics
	metrics.Init(d.DB, func() int {
		if d.WS == nil {
			return 0
		}
		return d.WS.OnlineCount()
	})
	r.Use(metrics.Middleware())
	// 安全响应头 + 请求体上限（防超大 JSON 撑爆内存）。
	// 插件上传是 octet-stream，按 PLUGIN_MAX_SIZE 单独放宽。
	r.Use(middleware.SecurityHeaders())
	r.Use(middleware.BodyLimit(1<<20, map[string]int64{
		"/api/plugins/upload": d.Cfg.PluginMaxSize + 64*1024,
		// 干跑校验同样是裸源码上传，与 upload 同上限。
		"/api/plugins/validate": d.Cfg.PluginMaxSize + 64*1024,
		// 管理员上传 WASM：二进制单独放宽到 8MB + 1。
		"/api/admin/server-plugins/wasm": 8<<20 + 1,
		// 上传走 multipart，单独放宽。这里用「配置允许的最大值」而不是当前值：
		// 站长随时可能在后台调大上限，中间件在启动时构造，用当前值会立刻卡住。
		// 真正的逐类型限额由 UploadHandler 用 MaxBytesReader 在读之前卡住。
		"/api/upload": service.MaxAllowedUploadBytes + (1 << 20),
	}))
	// REST 响应压缩（设计文档 §9.2）。
	// /ws 必须排除：WebSocket 升级依赖 Hijack，被 gzip 包装的 ResponseWriter 会破坏握手；
	// WS 侧用 permessage-deflate 单独压缩（见 internal/ws 的 upgraderFor）。
	// /uploads 也排除：JPEG/视频/音频本身已是压缩格式，再 gzip 白耗 CPU 且几乎不再变小。
	// MinLength=1024：小于该长度的响应压缩后反而更大（gzip 头 + 熵不足）。
	// 压缩级别取 BestSpeed 而非默认 6 级：
	// 动态 JSON（会话列表 / 消息页）用实测 29KB 载荷对比——1 级 126µs vs 6 级
	// 444µs（约 3.5× 快），压缩后仅多 558B（3.9KB vs 3.3KB）。REST 响应普遍是
	// 小体积、高 QPS，CPU 是更稀缺的资源，多出的几百字节可忽略。
	// 静态资源默认不走这里（nginx gzip_static 直接发预压缩文件）；用
	// -tags embedweb 构建单二进制时前端也由本进程服务，会按同一策略压缩。
	r.Use(gzip.Gzip(
		gzip.BestSpeed,
		// /api/ext 的插件响应可能只有几十字节；gzip 中间件会给小响应错误地打上
		// Content-Encoding: gzip（浏览器解压失败），统一排除动态插件接口。
		gzip.WithExcludedPaths([]string{"/ws", "/uploads", "/api/ext", "/api/ext-public"}),
		gzip.WithMinLength(1024),
	))
	if d.Notifier != nil {
		r.Use(func(c *gin.Context) {
			c.Set("notifier", d.Notifier)
			c.Next()
		})
	}

	users := store.NewUserStore(d.DB)
	friends := store.NewFriendStore(d.DB)
	convs := store.NewConversationStore(d.DB)
	msgs := store.NewMessageStore(d.DB)
	stickers := store.NewStickerStore(d.DB)
	files := store.NewFileStore(d.DB)
	invites := store.NewInviteStore(d.DB)
	loginAttempts := store.NewLoginAttemptStore(d.DB)
	moderation := store.NewModerationStore(d.DB)
	e2eeStore := store.NewE2EEStore(d.DB)
	agentStore := store.NewAgentStore(d.DB)
	workflowStore := store.NewAgentWorkflowStore(d.DB)
	pushSubs := store.NewPushStore(d.DB)
	plugins := store.NewPluginStore(d.DB)
	pluginData := store.NewPluginDataStore(d.DB)
	serverPluginStore := store.NewServerPluginStore(d.DB)
	// main 拥有并启动同一个 runtime（ws.Emit 也用它）；测试未注入时用本地实例兜底。
	spRuntime := d.ServerPlugins
	if spRuntime == nil {
		spRuntime = serverplugin.NewRuntime(d.Cfg.JWTSecret, serverPluginStore)
	}
	spRuntime.SetKVStore(store.NewServerPluginKVStore(d.DB))
	if d.Cfg.AIEnabled() {
		spRuntime.SetAIConfig(serverplugin.AIConfig{
			BaseURL: d.Cfg.AIBaseURL, APIKey: d.Cfg.AIAPIKey, Model: d.Cfg.AIModel,
			Timeout: time.Duration(d.Cfg.AITimeoutSeconds) * time.Second, AllowPrivate: d.Cfg.AIAllowPrivate,
		})
	}
	// 注入宿主业务能力（message.send / conv.* / user.* / notification.push）。
	// 权限边界与限流见 plugin_host.go；未配置的服务注入 nil，mc_call 返回明确错误。
	WireServerPluginHost(spRuntime, users, convs, msgs, d.WS, d.Settings, d.Storage, pushSubs, d.Push, d.MsgLimiter)
	resets := store.NewPasswordResetStore(d.DB)
	audits := store.NewAuditStore(d.DB)
	sessions := store.NewSessionStore(d.DB)

	// 系统设置与上传存储由 main 装配（Hub 也要用同一个 Storage 做 URL 归属校验）
	settings := d.Settings
	// 启动时用库里的配置覆盖环境变量：后台改过的值重启后继续生效
	mailCfg, mailOK := settings.SMTPConfig(d.Cfg.SMTP.LogResetLink)
	if mailOK {
		d.Mailer.SetConfig(mailCfg)
		slog.Info("smtp config loaded from database", "host", mailCfg.Host, "port", mailCfg.Port)
	} else {
		mailCfg = d.Cfg.SMTP
	}
	// 与后台保存后的 reloadSMTP 同口径：启动时也要把库里的 SES 模板/区域/发件人
	// 合并进 Mailer，否则重启后 SES 配置丢失、Ready() 误判可用却发送失败。
	d.Mailer.SetSESConfig(service.MergeSESConfig(d.Cfg.SES, mailCfg))

	// 注册邮箱验证码：哈希密钥由 JWT_SECRET 派生（换密钥后旧码自动失效）
	emailCodes := store.NewEmailCodeStore(d.DB, d.Cfg.JWTSecret)
	// 旧站迁移：旧库连接懒建（首次请求才 dial），功能关闭时不连接、不影响启动
	migrateSvc := service.NewMigrateService(d.Cfg, d.DB, users, convs, msgs)
	twofaCodes := store.NewTwofaRecoveryStore(d.DB)
	authH := authapi.NewAuthHandler(d.Cfg, users, resets, d.Mailer, convs, msgs, settings, invites, loginAttempts, emailCodes, twofaCodes, migrateSvc)
	// 登录签发按设备指纹激活会话，避免重复登录刷出多条相同设备。
	authH.SetSessions(sessions)
	// 头像转存：本地部署必须走 /avatars 公开存储（/uploads 需登录态，其它账号与
	// CDN 回源读不到）；对象存储本身返回公网 CDN 地址，继续用同一实例。
	avatarStorage := d.Storage
	if d.Storage != nil && d.Storage.Kind() == "local" {
		s, err := service.NewAvatarStorage(d.Cfg.DataDir)
		if err != nil {
			// 不能静默回退到 /uploads：那条路径要登录态，其它账号与 CDN 读到 401
			// 会回落默认头像，正是本次要修的问题。这里必须留下明确告警。
			slog.Error("avatar storage init failed, avatar uploads fall back to /uploads which requires login (other accounts and CDN will get 401)",
				"dataDir", d.Cfg.DataDir, "err", err)
		} else {
			avatarStorage = s
		}
	}
	authH.SetStorage(avatarStorage)
	authH.SetMailGuard(d.MailSends)
	inviteSvc := service.NewInviteService(invites)
	inviteH := adminapi.NewInviteHandler(inviteSvc)
	sessionSvc := service.NewSessionService(sessions)
	userH := userapi.NewUserHandler(users)
	userH.SetSessions(sessionSvc)
	sessionH := authapi.NewSessionHandler(sessionSvc, d.WS)
	friendH := chatapi.NewFriendHandler(service.NewFriendService(friends, users, moderation))
	// 收藏域业务规则归位 service 内核：handler 依赖窄接口而非具体 store。
	convH := chatapi.NewConversationHandler(users, friends, convs, msgs, moderation, settings, d.Storage)
	modH := chatapi.NewModerationHandler(users, convs, msgs, moderation)
	e2eeEscrow := service.NewE2EEEscrow(e2eeStore, settings, os.Getenv("E2EE_MASTER_KEY"), d.Cfg.JWTSecret, os.Getenv("E2EE_MASTER_KEY_PREVIOUS"))
	e2eeH := chatapi.NewE2EEHandler(e2eeStore, convs, audits).WithEscrow(e2eeEscrow)
	agentH := chatapi.NewAgentHandler(agentStore, convs, d.WS)
	workflowH := chatapi.NewAgentWorkflowHandler(workflowStore, agentStore, convs)
	stickerH := chatapi.NewStickerHandler(stickers, d.Storage)
	fileH := chatapi.NewFileHandler(files, convs, d.Storage)
	pluginH := plugapi.NewPluginHandler(d.Cfg, plugins, audits)
	pluginH.SetPluginData(pluginData)
	pluginDataH := plugapi.NewPluginDataHandler(plugins, pluginData)
	serverPluginH := plugapi.NewServerPluginHandler(serverPluginStore, audits, spRuntime)
	aiH := siteapi.NewAIHandler(d.Cfg)
	adminH := adminapi.NewAdminHandler(d.Cfg, users, convs, msgs, plugins, audits, settings, d.Mailer)
	// 死信查询 / 重放与 worker 共用同一 message_outbox 表，这里另建轻量 store 句柄。
	adminH.SetOutbox(store.NewMessageOutboxStore(d.DB))
	adminH.SetCallQuotaStore(store.NewCallQuotaStore(d.DB))
	opsH := adminapi.NewOpsHandler(d.Cfg, d.DB, d.Backup)
	pushH := siteapi.NewPushHandler(d.Push, pushSubs)
	// 旧站迁移接口（PHP 侧服务端调用，靠 X-Migrate-Secret 鉴权，不走 JWT）
	migrateH := migrateapi.NewMigrateHandler(d.Cfg, migrateSvc)
	// 站长后台群聊管理（只读）
	adminGroupsH := adminapi.NewAdminGroupsHandler(convs, msgs).WithEscrow(e2eeEscrow)

	// 上传文件存储由 main 依据配置构造（本地或 S3 兼容），这里只挂接口与静态服务
	storage := d.Storage
	var uploadH *uploadapi.UploadHandler
	if storage != nil {
		uploadH = uploadapi.NewUploadHandler(storage, settings)
		// 静态服务**始终**挂载：改用对象存储后，历史消息里的 /uploads/... 仍要能打开
		// （否则老图片/语音全部 404，而数据库里还留着这些 URL）。
		// 新文件走当前存储，本地目录只服务历史文件，留空也只是 404，无副作用。
		uploads := r.Group("/uploads",
			// 必须登录才能读取：历史消息里的 URL 不带签名，浏览器 <img>/<video>
			// 依靠同源 HttpOnly cookie 通过校验，旧数据无需迁移。
			middleware.UploadAuth(users, d.Cfg.JWTSecret, sessions),
			// 维护模式下与 API 一致的受控行为（管理员仍可访问）
			middleware.Maintenance(settings),
		)
		base := service.UploadsDir(d.Cfg.DataDir)
		serveUpload := func(c *gin.Context) {
			rel := filepath.Clean("/" + c.Param("filepath"))
			rel = strings.TrimPrefix(rel, "/")
			rel = strings.TrimPrefix(rel, `\`)
			// 点文件（.env / .git 配置等）误落到上传目录时也不能被下载。
			for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
				if strings.HasPrefix(seg, ".") {
					c.Status(http.StatusNotFound)
					return
				}
			}
			serveUploadFile(c, base, rel)
		}
		uploads.GET("/*filepath", serveUpload)
		uploads.HEAD("/*filepath", serveUpload)
	}

	registerAvatarRoutes(r, d.Cfg.DataDir)

	api := r.Group("/api")
	api.GET("/health", siteapi.Health)
	api.GET("/version", siteapi.Version)
	// 存活 / 就绪探针（免鉴权、不走维护模式）：编排器与负载均衡据此重启或摘流。
	// livez 不碰外部依赖；readyz 检查 DB 可达与 outbox 积压。
	api.GET("/livez", siteapi.Livez)
	prober := siteapi.Prober{MaxLag: siteapi.DefaultOutboxMaxLag}
	if d.DB != nil {
		if sqlDB, err := d.DB.DB(); err == nil {
			prober.DB = sqlDB
		}
	}
	// 只有 outbox worker 确实在跑时才检查积压：降级为同步分发（DispatchNow）的
	// 环境不消费 message_outbox，按积压判失败会把自己永久摘流。
	if d.Outbox != nil && d.WS != nil && d.WS.OutboxEnabled() {
		prober.Backlog = d.Outbox.Backlog
	}
	api.GET("/readyz", prober.Readyz)
	// Prometheus 指标（可通过 METRICS_TOKEN 加 Bearer 保护）
	api.GET("/metrics", metrics.Handler(d.Cfg.MetricsToken, d.Cfg.GinMode != "release"))
	// 站点信息（免鉴权）：站点名、注册开关、消息长度/撤回时限/上传上限。
	// 不含任何密钥类配置。
	siteH := siteapi.NewSiteHandler(settings, d.Mailer, users, d.Cfg.Call, voicegw.New(d.Cfg.Call.VoiceGWURL, d.Cfg.Call.VoiceGWSecret), store.NewCallQuotaStore(d.DB))
	api.GET("/site", siteH.Get)
	// 客户端版本探测（免鉴权）：各端启动时提示升级，不阻断旧端登录
	api.GET("/client/version", siteapi.ClientVersion(d.Cfg.MinClientVersion))
	// 群邀请落地页信息（免登录可看；实际加入需要登录）
	// 免登录 + token 不可枚举，但仍按 IP 限流，避免匿名刷接口探测数据库。
	inviteLimit := middleware.RateLimit(newLimiter("invite", 30, 10), middleware.KeyByIP)
	api.GET("/invite/:token", inviteLimit, convH.InviteInfo)

	// 认证（免鉴权，按 IP 限流 10/min）
	authLimit := middleware.RateLimit(d.AuthLimiter, middleware.KeyByIP)
	// login 不挂维护中间件：必须给管理员留一条登录进来关掉维护模式的路
	api.POST("/auth/login", authLimit, authH.Login)
	// 清登录 cookie（HttpOnly，前端无法自行删除）。放在未登录组，
	// 维护模式下也要能调用；不鉴权，token 已失效时同样允许清理。
	api.POST("/auth/logout", authH.Logout)
	api.POST("/auth/register", authLimit, middleware.Maintenance(settings), authH.Register)
	api.POST("/auth/forgot", authLimit, middleware.Maintenance(settings), authH.Forgot)
	api.POST("/auth/reset", authLimit, middleware.Maintenance(settings), authH.Reset)
	// 注册验证码：与注册同组限流（IP 10/min），另外 store 内对同一邮箱有 60 秒冷却
	api.POST("/auth/email-code", authLimit, middleware.Maintenance(settings), authH.EmailCode)

	// 旧站迁移（契约 §4）：除 migrate-login 外都校验请求头 X-Migrate-Secret；
	// 由旧站 PHP 服务端调用，不要求 JWT。迁移功能未启用时统一 503。
	// 这几条是不带 JWT 的公网端点，单独按 IP 限流：既能挡密钥爆破，
	// 也能兜住旧站 PHP 的重试风暴（一个大用户的 messages 阶段会有几十次 tick）。
	// 120/min + burst 20 足够正常迁移跑满，又不至于把带宽/CPU 打满。
	migrateLimit := middleware.RateLimit(newLimiter("migrate", 120, 20), middleware.KeyByIP)
	api.POST("/migrate/preview", migrateLimit, migrateH.Preview)
	api.POST("/migrate/start", migrateLimit, migrateH.Start)
	api.POST("/migrate/tick", migrateLimit, migrateH.Tick)
	api.POST("/migrate/complete", migrateLimit, migrateH.Complete)
	api.POST("/migrate/complete-existing", migrateLimit, migrateH.CompleteExisting)
	// 迁移完成后的免密登录：公开接口，按 IP 限流，一次性 token+key 校验
	api.POST("/auth/migrate-login", authLimit, authH.MigrateLogin)

	// 统一登录（聚合登录中心，handler/sso.go）：一次性票据防泄漏，state 防 CSRF。
	// 未配置 SSO_* 时全部 404，不影响正常使用；start/callback 是浏览器跳转链路。
	api.GET("/auth/sso/status", authH.SSOStatus)
	api.GET("/auth/sso/start", authLimit, authH.SSOStart)
	api.GET("/auth/sso/callback", authLimit, authH.SSOCallback)
	api.POST("/auth/sso/exchange", authLimit, authH.SSOExchange)

	// 扫码登录（handler/auth_qr.go）：桌面展示二维码，手机端已登录会话扫码确认。
	// 桌面未登录态轮询 status（POST 传 body，票据不进访问日志），专用限流 60/min
	// —— authLimit 的 10/min 会被 2.5s 一次的轮询打满。
	qrLimit := middleware.RateLimit(newLimiter("qr", 60, 20), middleware.KeyByIP)
	api.POST("/auth/qr/start", authLimit, authH.QRStart)
	api.POST("/auth/qr/status", qrLimit, authH.QRStatus)
	// 服务端插件的公开动态接口：只放行 manifest 标记 public 的路由（扫码首屏/回调）。
	// 独立限流，避免匿名脚本打爆 WASM 实例。
	extPublicLimit := middleware.RateLimit(newLimiter("ext-public", 120, 30), middleware.KeyByIP)
	api.Any("/ext-public/:plugin/*path", extPublicLimit, serverPluginH.DynamicPublic)

	// 两步验证（handler/auth_2fa.go，默认关闭）：登录密码正确后若开了 2FA，
	// 只发短寿命票据，verify 通过才签 JWT。verify/email-code 免鉴权靠票据，
	// 每票据最多试 5 次 + authLimit 双重限流；设置页接口走 authed 组。
	api.POST("/auth/2fa/verify", authLimit, authH.TwofaVerify)
	api.POST("/auth/2fa/email-code", authLimit, authH.TwofaEmailCodeForLogin)

	// 需登录（Auth → Ban → Maintenance：维护模式要能读到用户角色）
	authed := api.Group(
		"",
		middleware.Auth(users, d.Cfg.JWTSecret, sessions),
		middleware.Ban(),
		middleware.Maintenance(settings),
	)
	{
		authed.GET("/me", authH.Me)
		profileLimit := middleware.RateLimit(newLimiter("profile", 30, 10), middleware.KeyByUID)
		authed.PATCH("/me", profileLimit, authH.UpdateMe)
		// 扫码登录：手机端（已登录）确认授权桌面登录；维护模式随组内中间件 503
		authed.POST("/auth/qr/confirm", authH.QRConfirm)
		// 两步验证：状态 / 开启（TOTP、邮箱）/ 关闭（需密码再认证）
		twofaLimit := middleware.RateLimit(newLimiter("twofa", 10, 10), middleware.KeyByUID)
		authed.GET("/me/2fa", authH.TwofaStatus)
		authed.POST("/me/2fa/totp/setup", twofaLimit, authH.TwofaTotpSetup)
		authed.POST("/me/2fa/totp/enable", twofaLimit, authH.TwofaTotpEnable)
		authed.POST("/me/2fa/email/code", authH.TwofaEmailCode)
		authed.POST("/me/2fa/email/enable", twofaLimit, authH.TwofaEmailEnable)
		authed.POST("/me/2fa/disable", twofaLimit, authH.TwofaDisable)
		// 换绑邮箱：给「新邮箱」发验证码（按用户限流，60 秒冷却由 store 保证）
		emailCodeLimit := middleware.RateLimit(newLimiter("email-code-change", 5, 5), middleware.KeyByUID)
		authed.POST("/me/email-code", emailCodeLimit, authH.EmailCodeChange)

		authed.GET("/users/search", userH.Search)
		// 登录会话：查看各端设备 / 单独退出某台
		authed.GET("/me/sessions", sessionH.List)
		authed.DELETE("/me/sessions/:id", sessionH.Revoke)
		// 退出所有设备：旧 JWT 全部失效（需重新登录）
		authed.POST("/me/logout-others", userH.LogoutOthers)

		authed.GET("/friends", friendH.List)
		authed.GET("/friends/requests", friendH.Requests)
		authed.GET("/friends/outgoing", friendH.Outgoing)
		authed.POST("/friends/withdraw", friendH.Withdraw)
		authed.POST("/friends/apply", friendH.Apply)
		authed.POST("/friends/handle", friendH.Handle)
		authed.DELETE("/friends/:friendId", friendH.Remove)

		authed.GET("/conversations", convH.List)
		authed.GET("/conversations/search", convH.SearchGroups)
		authed.POST("/conversations/single", convH.CreateSingle)
		authed.POST("/conversations/group", convH.CreateGroup)
		authed.GET("/conversations/:id/messages", convH.Messages)
		authed.DELETE("/conversations/:id/messages/:messageId", convH.DeleteMessage)
		authed.GET("/conversations/:id/members", convH.Members)
		// RESTful 群成员资源：批量拉人 / 单成员增删改 / 群主转让
		authed.POST("/conversations/:id/members", convH.Invite)
		authed.PUT("/conversations/:id/members/:userId", convH.AddMember)
		authed.DELETE("/conversations/:id/members/:userId", convH.RemoveMember)
		authed.PATCH("/conversations/:id/members/:userId", convH.PatchMember)
		authed.PUT("/conversations/:id/owner", convH.Transfer)
		authed.POST("/conversations/:id/invite-links", convH.CreateInviteLink)
		authed.DELETE("/conversations/:id/invite-links/:token", convH.RevokeInviteLink)
		// 旧动作端点（deprecated，保留兼容）
		authed.POST("/conversations/:id/join", convH.Join)
		authed.POST("/conversations/:id/invite", convH.Invite)
		authed.POST("/conversations/:id/invite-link", convH.CreateInviteLink)
		authed.POST("/invite/:token/join", convH.JoinByInvite)
		authed.POST("/conversations/:id/leave", convH.Leave)
		authed.POST("/conversations/:id/read", convH.Read)
		authed.PATCH("/conversations/:id", convH.Rename)
		authed.DELETE("/conversations/:id", convH.Delete)
		authed.DELETE("/conversations/:id/messages", convH.Clear)
		authed.PUT("/conversations/:id/mute-all", convH.SetMuteAll)
		authed.PUT("/conversations/:id/read-cursor", convH.Read)
		// 各成员当前已读游标（离线补齐「已读 / 已发送」；实时状态仍以 WS read 帧为准）
		authed.GET("/conversations/:id/read-cursors", convH.ReadCursors)
		// 旧动作端点（deprecated，保留兼容）
		authed.POST("/conversations/:id/clear", convH.Clear)
		authed.POST("/conversations/:id/mute-all", convH.SetMuteAll)
		authed.PUT("/conversations/:id/avatar", convH.SetAvatar)
		authed.POST("/conversations/:id/kick", convH.Kick)
		authed.POST("/conversations/:id/admin", convH.SetAdmin)
		authed.POST("/conversations/:id/mute", convH.Mute)
		authed.POST("/conversations/:id/transfer", convH.Transfer)

		// 收藏夹（消息收藏）
		// 会话个人设置（置顶 / 免打扰）
		authed.PATCH("/conversations/:id/prefs", convH.SetPrefs)
		// 群公告（仅群主）
		authed.PUT("/conversations/:id/announcement", convH.SetAnnouncement)
		// 群文件（文件本体走 /api/upload?kind=file）
		authed.GET("/conversations/:id/files", fileH.List)
		authed.POST("/conversations/:id/files", fileH.Add)
		authed.DELETE("/files/:id", fileH.Delete)
		authed.GET("/favorites", convH.Favorites)
		authed.GET("/search/messages", convH.SearchMessages)

		// 端到端加密：身份公钥/备份、会话密钥封装、会话开关、GC 保护集
		// 公钥可批量查询（最多 500 个 id），按用户限流防止批量枚举注册身份。
		e2eeLimit := middleware.RateLimit(newLimiter("e2ee", 30, 10), middleware.KeyByUID)
		authed.PUT("/e2ee/identity", e2eeLimit, e2eeH.PutIdentity)
		authed.GET("/e2ee/identity", e2eeLimit, e2eeH.GetIdentity)
		authed.GET("/e2ee/identities", e2eeLimit, e2eeH.GetIdentities)
		authed.GET("/e2ee/conversations/:id/key", e2eeLimit, e2eeH.GetConvKey)
		authed.PUT("/e2ee/conversations/:id/keys", e2eeLimit, e2eeH.PutConvKeys)
		authed.PUT("/e2ee/conversations/:id", e2eeLimit, e2eeH.SetEnabled)
		authed.POST("/e2ee/conversations/:id/rotate", e2eeLimit, e2eeH.RotateConvKey)
		authed.PUT("/e2ee/conversations/:id/protected-urls", e2eeLimit, e2eeH.PutProtectedURLs)

		// Agent 运行时 P0：身份管理、会话绑定与运行重放（发消息只走 WS agent.invoke）
		agentManageLimit := middleware.RateLimit(newLimiter("agent", 30, 10), middleware.KeyByUID)
		authed.GET("/agents", agentH.List)
		authed.POST("/agents", agentManageLimit, agentH.Create)
		authed.GET("/agents/:id", agentH.Get)
		authed.PATCH("/agents/:id", agentManageLimit, agentH.Update)
		authed.DELETE("/agents/:id", agentManageLimit, agentH.Delete)
		authed.GET("/agents/:id/audits", agentH.Audits)
		authed.GET("/agents/:id/audits/verify", agentH.VerifyAudits)
		authed.GET("/agent-workflows", workflowH.List)
		authed.POST("/agent-workflows", agentManageLimit, workflowH.Create)
		authed.PATCH("/agent-workflows/:id", agentManageLimit, workflowH.Update)
		authed.DELETE("/agent-workflows/:id", agentManageLimit, workflowH.Delete)
		authed.GET("/conversations/:id/agents", agentH.ConversationAgents)
		authed.POST("/conversations/:id/agents", agentManageLimit, agentH.Bind)
		authed.DELETE("/conversations/:id/agents/:agentId", agentManageLimit, agentH.Unbind)
		authed.GET("/conversations/:id/agent-runs", agentH.Runs)
		authed.GET("/conversations/:id/agent-runs/:runId", agentH.RunDetail)

		// 个人表情库（表情文件走 /api/upload?kind=sticker）
		authed.GET("/stickers", stickerH.List)
		authed.POST("/stickers", stickerH.Add)
		authed.DELETE("/stickers/:id", stickerH.Delete)
		authed.PUT("/messages/:messageId/favorite", convH.Favorite)
		authed.DELETE("/messages/:messageId/favorite", convH.Unfavorite)
		authed.POST("/messages/:messageId/favorite", convH.Favorite) // deprecated
		// 治理：拉黑 / 举报 / 管理员删除违规消息
		authed.GET("/users/:id/block", modH.BlockStatus)
		authed.POST("/users/:id/block", modH.Block)
		authed.DELETE("/users/:id/block", modH.Unblock)
		authed.POST("/messages/:messageId/report", modH.Report)
		authed.POST("/messages/:messageId/admin-delete", modH.AdminDeleteMessage)
		// Web Push：公钥下发与订阅管理
		authed.GET("/push/key", pushH.Key)
		authed.POST("/push/subscribe", pushH.Subscribe)
		authed.DELETE("/push/subscribe", pushH.Unsubscribe)

		authed.GET("/plugins", pluginH.List)
		authed.GET("/plugins/active", pluginH.Active)
		authed.GET("/plugins/:id/code", pluginH.Code)
		pluginLimit := middleware.RateLimit(d.PluginLimiter, middleware.KeyByUID)
		authed.POST("/plugins/upload", pluginLimit, pluginH.Upload)
		// 干跑校验：开发工具（scripts/dev-plugin.mjs）与安装走同一套 Go 规则。
		// 与 upload 共用限流桶——它同样要跑 esbuild 转译，算力开销一样。
		authed.POST("/plugins/validate", pluginLimit, pluginH.Validate)

		// 图片 / 语音上传：按用户限流（10 次/分），避免被当图床刷
		if uploadH != nil {
			uploadLimit := middleware.RateLimit(newLimiter("upload", 10, 10), middleware.KeyByUID)
			// confirm 单独一个桶：它每次都会向对象存储发 HEAD 请求，跟普通上传共用一个桶时
			// 既能被拿来打满上传配额，也会让 HEAD 风暴直接压在业务服务器上。
			uploadConfirmLimit := middleware.RateLimit(newLimiter("upload-confirm", 30, 10), middleware.KeyByUID)
			uploadMetaLimit := middleware.RateLimit(newLimiter("upload-meta", 120, 10), middleware.KeyByUID)
			authed.POST("/upload", uploadLimit, uploadH.Upload)
			// 服务端代查对象存储大小：给自动加载视频判断阈值用（外链直发 HEAD 常被 CORS 拦）。
			authed.GET("/upload/meta", uploadMetaLimit, uploadH.Meta)

			// 浏览器直传：签发预签名凭据（POST policy 或 PUT；本地存储返回 supported=false，前端回退 multipart）。
			authed.POST("/upload/presign", uploadLimit, uploadH.Presign)
			// 浏览器直传（PUT 方式）完成后的服务端核验：校验对象大小/类型并清理非法对象。
			authed.POST("/upload/confirm", uploadConfirmLimit, uploadH.Confirm)
		}
		authed.POST("/plugins/from-url", pluginLimit, pluginH.FromURL)
		authed.PATCH("/plugins/:id", pluginH.SetEnabled)
		authed.DELETE("/plugins/:id", pluginH.Remove)
		// 用户插件服务端私有 KV（按「当前用户 + 插件 id」隔离）
		authed.GET("/plugins/:id/data", pluginDataH.Get)
		authed.PUT("/plugins/:id/data", pluginDataH.Set)
		authed.DELETE("/plugins/:id/data", pluginDataH.Delete)
		authed.GET("/plugins/:id/data/keys", pluginDataH.Keys)
		// 服务端统一 AI 代理：密钥只在服务端；按用户限流，避免用户插件刷爆上游
		aiLimit := middleware.RateLimit(newLimiter("ai", 20, 5), middleware.KeyByUID)
		// WebRTC ICE 配置（TURN 凭据只经此登录接口下发）
		authed.GET("/call/config", siteH.CallConfig)
		authed.GET("/call/quota", siteH.CallQuota)
		authed.POST("/call/usage", siteH.ReportCallUsage)
		authed.GET("/ai/status", aiH.Status)
		authed.POST("/ai/chat", aiLimit, aiH.Chat)
		// 服务端插件：页面声明与动态接口（仍需登录，按用户限流，避免插件接口被刷）
		authed.GET("/server-plugins/pages", serverPluginH.Pages)
		extLimit := middleware.RateLimit(newLimiter("ext", 60, 20), middleware.KeyByUID)
		authed.Any("/ext/:plugin/*path", extLimit, serverPluginH.Dynamic)
	}

	// GitHub OAuth 回调必须免鉴权：浏览器从 github.com 跳回本站时不会带上
	// Authorization 头。安全性由一次性 state 保证（服务端保存、10 分钟过期、
	// 恒定时间比较、用后即删），且回调只写入本机 GitHub 会话文件。
	ghCallbackH := adminapi.NewAdminUpdateHandler(d.Updater, audits, d.AutoUpdater, users, d.Cfg)
	api.GET("/admin/update/github/callback", ghCallbackH.GitHubCallback)

	// 站长
	admin := api.Group("/admin", middleware.Auth(users, d.Cfg.JWTSecret, sessions), middleware.Ban(), middleware.Admin())
	{
		admin.GET("/stats", adminH.Stats)
		// 通话服务器连接统计（后台概览 / 用户管理顶部展示）与批量断开
		admin.GET("/call/stats", adminH.CallStats)
		admin.POST("/call/drop", adminH.DropCalls)
		admin.GET("/call/connections", adminH.CallConnectionsGET)
		admin.POST("/call/drop-conn", adminH.DropCallConnectionPOST)
		admin.POST("/disconnect-all", adminH.DisconnectAll)
		admin.GET("/users", adminH.Users)
		admin.GET("/users/:id", adminH.UserDetail)
		// RESTful 规范资源：用户资料 / 封禁 / 角色 / 会话 / 密码重置
		admin.PATCH("/users/:id", adminH.UpdateUser)
		admin.PUT("/users/:id", adminH.UpdateUser) // 兼容旧客户端（语义同 PATCH）
		admin.PUT("/users/:id/ban", adminH.Ban)
		admin.DELETE("/users/:id/ban", adminH.Unban)
		admin.PUT("/users/:id/role", adminH.SetRole)
		admin.GET("/users/:id/call-quota", adminH.CallQuota)
		admin.PUT("/users/:id/call-quota", adminH.SetCallQuota)
		admin.DELETE("/users/:id/sessions", adminH.Kick)
		admin.POST("/users/:id/password-resets", adminH.ResetPassword)
		// 旧动作端点（deprecated，保留兼容；新客户端用上方资源端点）
		admin.POST("/users/:id/ban", adminH.Ban)
		admin.POST("/users/:id/unban", adminH.Unban)
		admin.POST("/users/:id/kick", adminH.Kick)
		admin.POST("/users/:id/reset-password", adminH.ResetPassword)

		admin.GET("/plugins", adminH.Plugins)
		// RESTful 规范资源：插件全局启停 / 安装记录
		admin.PATCH("/plugins/:name", adminH.SetPluginGlobalDisabledByName)
		admin.DELETE("/plugins/:name/installations", adminH.PurgePluginInstallations)
		// 旧动作端点（deprecated，保留兼容）
		admin.POST("/plugins/global-disable", adminH.SetPluginGlobalDisabled)
		admin.POST("/plugins/purge", adminH.PurgePlugin)
		// 服务端声明式插件（manifest 安装 / 启停 / 删除）
		admin.GET("/server-plugins", serverPluginH.List)
		admin.POST("/server-plugins", serverPluginH.Install)
		admin.POST("/server-plugins/wasm", serverPluginH.UploadWASM)
		admin.PATCH("/server-plugins/:id", serverPluginH.SetEnabled)
		admin.DELETE("/server-plugins/:id", serverPluginH.Delete)
		admin.POST("/users/:id/role", adminH.SetRole)
		admin.GET("/ownership-transfers", adminH.PendingOwnership)
		admin.POST("/ownership-transfers", adminH.TransferOwnership)
		admin.PATCH("/ownership-transfers/:id", adminH.PatchOwnershipTransfer)
		admin.GET("/ownership-transfers/staff", adminH.StaffList)
		// 旧动作端点（deprecated，保留兼容）
		admin.GET("/ownership/pending", adminH.PendingOwnership)
		admin.POST("/ownership/transfer", adminH.TransferOwnership)
		admin.POST("/ownership/respond", adminH.RespondOwnership)
		admin.POST("/ownership/cancel", adminH.CancelOwnership)
		admin.GET("/ownership/staff", adminH.StaffList)
		// 注册邀请码
		admin.GET("/invites", inviteH.List)
		admin.POST("/invites", inviteH.Create)
		admin.PATCH("/invites/:id", inviteH.SetDisabled)
		admin.POST("/invites/:id/disable", inviteH.SetDisabled) // deprecated
		admin.POST("/announcements", adminH.Announce)
		admin.POST("/announce", adminH.Announce) // deprecated
		admin.GET("/audits", adminH.Audits)
		admin.GET("/outbox/failed", adminH.FailedOutbox)
		admin.POST("/outbox/:id/replay", adminH.ReplayOutbox)
		// 群聊管理（只读；契约 docs/architecture/旧站迁移方案.md §8）
		admin.GET("/groups", adminGroupsH.Groups)
		admin.GET("/groups/:id", adminGroupsH.GroupDetail)
		admin.GET("/groups/:id/messages", adminGroupsH.GroupMessages)
		// 系统设置（SMTP / Redis / 对象存储）
		admin.GET("/settings", adminH.GetSettings)
		admin.PUT("/settings", adminH.SaveSettings)
		admin.POST("/settings/smtp/test", adminH.TestSMTP)
		// 对象存储服务商预设 + 只读连通性自检（HEAD Bucket，不写对象）
		admin.GET("/settings/storage/providers", adminH.StorageProviders)
		admin.POST("/settings/storage/test", adminH.TestStorage)
		// 邮件模板（本地优先 + 云端下载；SMTP 发信使用本地 HTML）
		mailTplH := adminapi.NewMailTemplateHandler()
		admin.GET("/mail-templates", mailTplH.List)
		admin.POST("/mail-templates/sync", mailTplH.Sync)

		// 运维：附件统计/孤儿清理、数据库备份
		admin.GET("/storage/stats", opsH.StorageStats)
		admin.DELETE("/storage/orphans", opsH.GCOrphans)
		admin.POST("/storage/gc", opsH.GC) // deprecated
		admin.GET("/backups", opsH.Backups)
		admin.POST("/backups", opsH.RunBackup)

		// 在线更新（图形化；Docker / 裸机部署自动不可用，WEB_UPDATE=false 可整体关闭）
		updateH := adminapi.NewAdminUpdateHandler(d.Updater, audits, d.AutoUpdater, users, d.Cfg)
		admin.GET("/update/status", updateH.Status)
		admin.GET("/update/check", updateH.Check)
		admin.POST("/update-jobs", updateH.Start)
		admin.POST("/update/start", updateH.Start) // deprecated
		// 更新日志窗口 / 任务历史（持久化，进程重启后可回看）
		admin.GET("/update/log", updateH.Log)
		admin.GET("/update/jobs", updateH.Jobs)
		admin.GET("/update/jobs/:id/log", updateH.JobLog)
		// 开机自启（systemd 托管部署可开关；Docker 部署不可用）
		admin.PUT("/update/boot", updateH.BootSet)
		// 更新通道偏好（稳定版 / 尝鲜版）与自动更新启停（站长）
		admin.PUT("/update/channel", updateH.SetChannel)
		admin.PATCH("/update-settings", updateH.SetChannel) // deprecated：更新通道偏好
		// GitHub 登录（OAuth App）：授权地址 + 登出（回调见免鉴权组，浏览器跳转不带 Authorization）
		admin.GET("/update/github/login", updateH.GitHubLoginURL)
		admin.DELETE("/update/github", updateH.GitHubLogout)
		// 在后台直接配置 GitHub 账号：OAuth App 凭据 或 个人访问令牌（PAT）直连
		admin.PUT("/update/github/app", updateH.GitHubSetApp)
		admin.POST("/update/github/token", updateH.GitHubConnectToken)
		admin.PUT("/update/auto", updateH.AutoEnable)
		admin.DELETE("/update/auto", updateH.AutoDisable)
		admin.POST("/update/mode", updateH.SetChannel)          // deprecated：更新通道偏好
		admin.POST("/update/auto/enable", updateH.AutoEnable)   // deprecated
		admin.POST("/update/auto/disable", updateH.AutoDisable) // deprecated
	}

	// WebSocket（握手自行校验 JWT 与 Origin，不走中间件组）
	if d.WS != nil {
		r.GET("/ws", func(c *gin.Context) {
			ws.Serve(d.Cfg.JWTSecret, d.Cfg.FrontendURLs, users, d.WS, settings, c.ClientIP(), c.Writer, c.Request, sessions)
		})
	}

	// 单二进制部署（-tags embedweb）：前端由本进程提供。
	// 默认 Assets() 为 nil（前端仍由 Nginx 托管），此时不注册兜底路由，
	// 未匹配路径行为与改造前完全一致。
	if assets := webui.Assets(); assets != nil {
		site := webui.New(assets)
		r.NoRoute(func(c *gin.Context) {
			p := c.Request.URL.Path
			// 接口命名空间下的未匹配路径保持 404：不能回退成 index.html，
			// 否则前端会把 HTML 当 JSON 解析，报出与真实原因无关的错误。
			if p == "/ws" || strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/uploads/") || strings.HasPrefix(p, "/avatars/") {
				c.AbortWithStatus(http.StatusNotFound)
				return
			}
			site.ServeHTTP(c.Writer, c.Request)
		})
	}

	return r
}

// headOnlyWriter 在 HEAD 请求下丢弃任何 body 写入。
// http.ServeContent 本身已按 r.Method == HEAD 只写头部，这里再兜一层：
// 将来若替换发送实现或包装层误写 body，也不会把文件内容发给 HEAD 客户端。
type headOnlyWriter struct{ http.ResponseWriter }

func (w headOnlyWriter) Write(p []byte) (int, error) { return len(p), nil }

// serveUploadFile 发送上传目录内的单个文件。
//
// 旧实现每个请求至少 3 次 stat + 1 次 open（handler 算 ETag 一次、
// onlyFilesFS.Open 一次、http.FileServer 又一次）；这里只 open + stat 一次，
// Cache-Control/ETag 直接下发给 http.ServeContent，由标准库处理
// Range/206、If-Modified-Since、If-None-Match 与 HEAD。
//
// rel 是已 Clean 的站内相对路径；这里再做一次 Rel 越界校验，
// 防止 Windows 盘符/绝对路径绕过前面的前缀处理。
func serveUploadFile(c *gin.Context, base, rel string) {
	serveFileWithPolicy(c, base, rel, false)
}

func serveFileWithPolicy(c *gin.Context, base, rel string, public bool) {
	// 公开头像再走一层字符白名单：头像文件名固定为 16 位 hex + 扩展名，
	// 多一层收紧不伤历史文件。uploads 路由不套（历史附件可能带中文名/空格）。
	if public && !avatar.IsSafeRel(rel) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	// filepath.IsLocal + Clean：CodeQL 与标准库都认可这条拒绝路径穿越的断言。
	cleanRel := filepath.Clean(filepath.FromSlash(rel))
	if !filepath.IsLocal(cleanRel) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	full := filepath.Join(base, cleanRel)
	if r, err := filepath.Rel(base, full); err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	f, err := os.Open(full)
	if err != nil {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	// 文件名随机且内容不可变（上传后从不覆盖），可安全长期缓存；
	// 仍用 private：资源受 cookie 保护，禁止代理/CDN 共享缓存。
	// immutable 让浏览器命中缓存时不再发条件请求，减少往返。
	if public {
		// 头像等公开资源：可被 CDN 与任何账号共享缓存。
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		// private：资源受 cookie 保护，禁止代理/CDN 共享缓存。
		c.Header("Cache-Control", "private, max-age=31536000, immutable")
		c.Header("Vary", "Cookie, Authorization")
	}
	c.Header("X-Content-Type-Options", "nosniff")
	// 强 ETag（mtime+size）：ServeContent 据此处理 If-None-Match 304。
	c.Header("ETag", `"`+strconv.FormatInt(st.ModTime().UnixNano(), 36)+`-`+strconv.FormatInt(st.Size(), 36)+`"`)
	if c.Request.Method == http.MethodHead {
		http.ServeContent(headOnlyWriter{c.Writer}, c.Request, st.Name(), st.ModTime(), f)
		c.Writer.WriteHeaderNow()
		return
	}
	http.ServeContent(c.Writer, c.Request, st.Name(), st.ModTime(), f)
	// ServeContent 命中 If-None-Match 时只调用 WriteHeader(304)、不写 body；
	// Gin 的 ResponseWriter 把状态码延迟到 Write/WriteHeaderNow 才下发，
	// 这里显式冲刷，确保 304 不会在 handler 返回后丢失（正常 200/206 已是 no-op）。
	c.Writer.WriteHeaderNow()
}

// registerAvatarRoutes 注册 /avatars 公开路由：头像不是敏感内容，必须能被未携带
// Cookie 的其它账号与 CDN 回源读到，所以不挂 UploadAuth 中间件。
// 抽成独立函数以便测试直接验证真实注册逻辑。
func registerAvatarRoutes(r *gin.Engine, dataDir string) {
	base := service.AvatarsDir(dataDir)
	serve := func(c *gin.Context) {
		rel := strings.TrimPrefix(c.Param("filepath"), "/")
		if !avatar.IsSafeRel(rel) {
			c.Status(http.StatusNotFound)
			return
		}
		servePublicFile(c, base, rel)
	}
	r.GET("/avatars/*filepath", serve)
	r.HEAD("/avatars/*filepath", serve)
}
