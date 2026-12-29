// ModernChat 单实例后端：Gin + GORM(MySQL) + gorilla/websocket。
package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	_ "github.com/go-sql-driver/mysql"
	"github.com/joho/godotenv"

	"github.com/modern-day-team/modern-chat-new/server/internal/agentd"
	"github.com/modern-day-team/modern-chat-new/server/internal/agenttool"
	"github.com/modern-day-team/modern-chat-new/server/internal/cluster"
	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/logx"
	"github.com/modern-day-team/modern-chat-new/server/internal/mcp"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/router"
	"github.com/modern-day-team/modern-chat-new/server/internal/serverplugin"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
	"github.com/modern-day-team/modern-chat-new/server/internal/ws"
)

func main() {
	// 本地开发便利：存在 .env 时加载（已 gitignore）；环境变量优先于 .env
	_ = godotenv.Load()

	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}
	logCloser, err := setupLogger(cfg)
	if err != nil {
		slog.Error("logger init", "err", err)
		os.Exit(1)
	}
	gin.SetMode(cfg.GinMode)

	// 数据库（重试连接）
	db, err := store.OpenWithPool(cfg.DBDSN, 10, 2*time.Second, store.PoolConfig{
		MaxOpen:         cfg.DBMaxOpenConns,
		MaxIdle:         cfg.DBMaxIdleConns,
		ConnMaxLifetime: time.Duration(cfg.DBConnMaxLifetimeMinutes) * time.Minute,
	})
	if err != nil {
		slog.Error("db open", "err", err)
		os.Exit(1)
	}
	if cfg.Migrate {
		if err := store.RunMigrations(cfg.DBDSN); err != nil {
			slog.Error("migrate", "err", err)
			os.Exit(1)
		}
		slog.Info("migrations applied")
	} else {
		if err := store.AutoMigrate(db); err != nil {
			slog.Error("automigrate", "err", err)
			os.Exit(1)
		}
	}
	// FULLTEXT ngram 索引：迁移 0022 在生产负责，这里幂等兜底（AutoMigrate 不建全文索引）
	if err := store.EnsureMessageFulltext(db); err != nil {
		slog.Warn("ensure message fulltext index", "err", err)
	}

	// 头像历史迁移：/uploads 下的头像搬到公开 /avatars（否则其它账号与 CDN 回源读到 401）
	if err := store.MigrateAvatars(db, cfg.DataDir); err != nil {
		slog.Warn("migrate avatars", "err", err)
	}

	// 初始公开群：首次启动时创建并把现有用户加入；之后注册的新用户自动加入
	if err := store.BootstrapDefaultGroup(db); err != nil {
		slog.Warn("bootstrap default group failed", "err", err.Error())
	}

	// 限流后端：优先 Redis（多实例共享配额），不可用时降级为内存。
	// 按用途生成独立键前缀，避免认证/消息/插件/上传等接口共用同一 IP/UID 键时
	// 互相挤占配额（例如登录失败多次后，同 IP 的迁移接口也被连带限流）。
	// 登录 cookie 的作用域：配置了父域（.example.com）时，同父域的管理面板能读到登录态。
	middleware.CookieDomain = cfg.CookieDomain
	var limiterFactory middleware.LimiterFactory = middleware.MemoryLimiterFactory
	rdb, redisErr := store.OpenRedis(cfg.Redis.Addr, cfg.Redis.Password, cfg.Redis.DB)
	if rdb != nil {
		slog.Info("rate limiting backed by redis", "addr", cfg.Redis.Addr, "db", cfg.Redis.DB)
		limiterFactory = middleware.RedisLimiterFactory(rdb)
	} else if cfg.Redis.Enabled() {
		slog.Warn("redis unavailable, falling back to in-memory limiter",
			"addr", cfg.Redis.Addr, "err", redisErr)
	} else {
		slog.Info("redis not configured (REDIS_ADDR empty), using in-memory limiter")
	}
	authLimiter := limiterFactory("auth", 10, 10)
	msgLimiter := limiterFactory("msg", 20, 20)
	pluginLimiter := limiterFactory("plugin", 5, 5)

	// 系统设置 + 上传存储：Hub 与 router 都要用，所以在装配处构造一次。
	// 存储类型取决于后台是否配了对象存储（数据库优先于环境变量）。
	box, boxErr := store.NewSecretBox(cfg.JWTSecret)
	if boxErr != nil {
		slog.Error("init secretbox failed", "err", boxErr.Error())
	}
	settings := store.NewSettingStore(db, box)

	// 发信风控计数表：纯运行期数据，不进 golang-migrate 版本序列，
	// 启动时幂等建表并清掉两天前的计数（窗口只要 24h，留一倍冗余便于排查）。
	mailSends := store.NewMailSendStore(db)
	if err := mailSends.AutoMigrate(); err != nil {
		slog.Warn("mail send log migrate failed", "err", err)
	}
	if err := mailSends.Prune(time.Now().Add(-48 * time.Hour)); err != nil {
		slog.Warn("mail send log prune failed", "err", err)
	}

	storageCfg := service.StorageConfig{Kind: "local", DataDir: cfg.DataDir}
	if ss := settings.StorageSettings(); ss.Configured {
		region := service.ResolveRegion(ss.Provider, ss.Region)
		endpoint := service.ResolveEndpoint(ss.Provider, ss.Endpoint, region)
		if endpoint == "" || ss.AccessKey == "" || ss.SecretKey == "" {
			// 只填了 bucket、端点或密钥不完整：默认存本地，避免上传接口整体不可用。
			// 配置完整但初始化失败仍会 disable 上传（不静默改本地，防止数据写错地方）。
			slog.Warn("object storage config incomplete; falling back to local storage",
				"bucket", ss.Bucket, "endpoint", endpoint,
				"has_access_key", ss.AccessKey != "", "has_secret_key", ss.SecretKey != "")
		} else {
			storageCfg = service.StorageConfig{
				Kind:       "s3",
				DataDir:    cfg.DataDir,
				Provider:   ss.Provider,
				Endpoint:   endpoint,
				Region:     region,
				Bucket:     ss.Bucket,
				AccessKey:  ss.AccessKey,
				SecretKey:  ss.SecretKey,
				PublicBase: ss.PublicBase,
				PathStyle:  service.FindS3Provider(ss.Provider).PathStyle,
			}
		}
	}
	uploadStorage, stErr := service.NewStorage(storageCfg)
	if stErr != nil {
		// 存储不可用不阻断启动：文本聊天仍可用，上传接口不注册
		slog.Error("init upload storage failed; upload API disabled", "err", stErr.Error())
		uploadStorage = nil
	} else {
		slog.Info("upload storage ready", "kind", uploadStorage.Kind())
	}

	// 数据库备份：手动接口随时可用；配置了间隔后额外开启定时备份
	backupDir := cfg.BackupDir
	if backupDir == "" {
		backupDir = filepath.Join(cfg.DataDir, "backups")
	}
	backup := service.NewBackupService(cfg.DBDSN, backupDir, cfg.BackupRetain, cfg.MysqldumpPath)
	backupCtx, backupCancel := context.WithCancel(context.Background())
	var backupWg sync.WaitGroup
	if cfg.BackupIntervalHours > 0 {
		slog.Info("automatic backup enabled",
			"dir", backupDir, "hours", cfg.BackupIntervalHours, "retain", cfg.BackupRetain)
		backupWg.Add(1)
		go func() {
			defer backupWg.Done()
			backup.LoopContext(backupCtx, time.Hour*time.Duration(cfg.BackupIntervalHours))
		}()
	}

	// Web Push（未配置 VAPID 密钥时 Enabled=false，所有推送静默跳过）
	pushService := service.NewPushService(cfg.VAPIDPublicKey, cfg.VAPIDPrivateKey, cfg.VAPIDSubject)
	if pushService.Enabled() {
		slog.Info("web push enabled")
	}

	// 图形化更新（站长后台）：WEB_UPDATE=false 关闭；部署能力由 Updater.Available()
	// 检测（systemd 部署；更新源优先 RELEASE_API_URL/RELEASE_DL_URL，未配置时按
	// RELEASE_REPO_GITHUB 或默认官方仓库走 GitHub Release，git clone 部署仍走源码模式）。
	// Docker / 裸机自动不可用。
	var updater *service.Updater
	logDir := filepath.Join(cfg.DataDir, "logs")
	if cfg.WebUpdate {
		wd, wdErr := os.Getwd()
		root := ""
		if wdErr == nil {
			root = filepath.Dir(wd)
		}
		updater = service.NewUpdater(root, cfg.Port, service.ReleaseSource{
			API:   cfg.ReleaseAPIURL,
			DL:    cfg.ReleaseDLURL,
			Repo:  cfg.ReleaseRepoGithub,
			Token: cfg.GithubToken,
		})
		// 日志目录必须先于模式日志设置：更新方式偏好持久化在 DATA_DIR/logs/update-mode，
		// 否则启动日志里的 mode 与随后几个小时的后台展示会不一致。
		updater.SetLogDir(logDir)
		// 目录布局与 systemd 单元探测必须先于 LoadModePref：默认更新方式取决于
		// 「是否由 systemd 托管」，而单元名不再硬编码 modernchat@.service。
		updater.InitDirs(service.DirOptions{
			SourceDir:   cfg.UpdateSourceDir,
			BinaryDir:   cfg.UpdateBinaryDir,
			FrontendDir: cfg.UpdateFrontendDir,
			GitURL:      cfg.UpdateGitURL,
			Unit:        cfg.UpdateUnit,
		})
		updater.SetGitHubApp(cfg.GitHubClientID, cfg.GitHubClientSecret)
		updater.LoadModePref()
		if updater.Available() {
			slog.Info("web update enabled", "mode", updater.Mode(), "repo", updater.Repo(), "root", updater.RootDir(), "port", updater.Port())
		}
	} else {
		updater = service.NewUpdater("", cfg.Port, service.ReleaseSource{})
		slog.Info("web update disabled (WEB_UPDATE=false)")
	}

	// 自动更新：定时检查 GitHub Release 的新 tag，命中则复用图形化更新的 Start()
	// 链路（下载 / sha256 / 原子替换 / 重启）。仅发行版 + systemd 部署生效，
	// 源码模式与 Docker / 裸机在 Start() 里自行跳过并写入 skipReason。
	auditStore := store.NewAuditStore(db)
	var autoScheduler *service.AutoScheduler
	onAutoTrigger := func(tag, local, remote string) {
		detail := "检测到新版本 " + tag + "（本地 " + local + "），自动触发升级"
		if err := auditStore.Record(store.AuditEntry{
			AdminID:    0, // 系统触发，非某位站长手动操作
			Action:     "auto_update",
			TargetType: "system",
			TargetName: "web_update",
			Detail:     detail,
			IP:         "system",
		}); err != nil {
			slog.Warn("auto update audit write failed", "err", err.Error())
		}
	}
	autoScheduler = service.NewAutoScheduler(updater,
		time.Duration(cfg.AutoUpdateIntervalMin)*time.Minute, onAutoTrigger)
	// 后台站长手动启停（DATA_DIR/logs/update-auto）优先于 .env 的 AUTO_UPDATE。
	autoScheduler.SetDefaultEnabled(cfg.AutoUpdate && cfg.WebUpdate)
	if !autoScheduler.Start() {
		slog.Info("auto update not running", "autoUpdate", cfg.AutoUpdate, "webUpdate", cfg.WebUpdate,
			"reason", autoScheduler.State().SkipReason)
	}

	// 实时源码编译更新：轮询 GitHub main 分支 commit，发现新提交触发源码更新。
	// 默认关闭；启用需站长在后台输入登录密码。仅源码（git clone）部署可用，
	// 其余部署在 Start() 内写 skipReason，后台展示「不可用 + 原因」。
	// 更新任务日志持久化到 DATA_DIR/logs（进程重启后仍可回看历史）。
	var sourceWatcher *service.SourceWatcher
	if cfg.WebUpdate {
		sourceWatcher = service.NewSourceWatcher(updater, 2*time.Minute, logDir)
		// 本机专属：SOURCE_WATCH_DEFAULT_ON=1 的机器才显示该区块并默认启用
		sourceWatcher.SetHostScoped(cfg.SourceWatchDefaultOn)
		sourceWatcher.Start()
	}

	// 服务端声明式插件：runtime 由 main 拥有，router 与 WS 共用同一实例。
	// 启动期加载一次，之后管理员安装/启停/删除时会 Reload。
	serverPluginStore := store.NewServerPluginStore(db)
	serverPluginRuntime := serverplugin.NewRuntime(cfg.JWTSecret, serverPluginStore)
	serverPluginRuntime.SetKVStore(store.NewServerPluginKVStore(db))
	if cfg.AIEnabled() {
		serverPluginRuntime.SetAIConfig(serverplugin.AIConfig{
			BaseURL: cfg.AIBaseURL, APIKey: cfg.AIAPIKey, Model: cfg.AIModel,
			Timeout: time.Duration(cfg.AITimeoutSeconds) * time.Second, AllowPrivate: cfg.AIAllowPrivate,
		})
	}

	//服务端插件 db.read：使用独立只读账号的连接池（账号仅 SELECT 权限）。
	//未配置 DB_READ_DSN 或 DB_READ_ALLOW_TABLES 时视为未授权，声明 db.read 的插件会被拒绝加载。
	// db.read 审计不依赖只读连接池是否可用，先注入。
	if auditStore != nil {
		serverPluginRuntime.SetDBAudit(func(ctx context.Context, action, pluginName, detail string) {
			err := auditStore.Record(store.AuditEntry{
				Action:     action,
				TargetType: "plugin",
				TargetName: pluginName,
				Detail:     detail,
			})
			if err != nil {
				slog.Warn("server plugin db audit record failed", "err", err.Error())
			}
		})
	}
	if cfg.DBReadDSN != "" && cfg.DBReadAllowTables != "" {
		readDB, readErr := sql.Open("mysql", cfg.DBReadDSN)
		if readErr != nil {
			slog.Error("server plugin db.read readonly pool open failed", "err", readErr.Error())
		} else {
			// Ping 一次，只读账号配错时尽早暴露（而不是等到插件第一次查询）。
			pingCtx, pingCancel := context.WithTimeout(context.Background(), 3*time.Second)
			pingErr := readDB.PingContext(pingCtx)
			pingCancel()
			if pingErr != nil {
				slog.Error("server plugin db.read readonly pool ping failed", "err", pingErr.Error())
				_ = readDB.Close()
			} else {
				readDB.SetMaxOpenConns(4)
				readDB.SetMaxIdleConns(2)
				defer readDB.Close()
				serverPluginRuntime.SetDBAuthorization(&serverplugin.DBAuthorization{
					DB:          readDB,
					AllowTables: strings.Split(cfg.DBReadAllowTables, ","),
				})
			}
		}
	}

	// 宿主能力依赖：与 Hub 共用同一组 store，避免多实例口径漂移。
	pluginUsers := store.NewUserStore(db)
	// 旧版本首个注册账号被写成 admin 而非 owner：启动时幂等补齐站长，避免存量站点
	// 的在线更新 / 站长转让永久 403（已有站长时不改动）。
	if promoted, oErr := pluginUsers.EnsureSiteOwner(); oErr != nil {
		slog.Warn("ensure site owner failed", "err", oErr.Error())
	} else if promoted {
		slog.Info("site owner backfilled from earliest admin")
	}
	pluginConvs := store.NewConversationStore(db)
	pluginMsgs := store.NewMessageStore(db)
	messageOutbox := store.NewMessageOutboxStore(db)
	pluginPushSubs := store.NewPushStore(db)

	// 跨实例踢线总线：仅在 Redis 可用时启用。未配置 Redis 时保持 nil，
	// Hub 退化为纯单实例（踢本地连接，远端靠连接级复核），组件可独立部署。
	var clusterBus *cluster.Bus
	if rdb != nil {
		clusterBus = cluster.NewBus(rdb, "")
		slog.Info("cross-instance kick bus enabled", "node", clusterBus.NodeID())
	}

	// WebSocket Hub（宿主 message.send 需要它广播，因此先于 SetHost 构造）
	var agentdClient *agentd.Client
	if cfg.AgentdAddr != "" {
		agentdClient = agentd.NewClient(cfg.AgentdAddr, cfg.AgentdToken, time.Duration(cfg.AgentdTimeoutSeconds)*time.Second)
	}
	// 工具注册表：内置 + 管理员配置的 MCP server（启动时发现；失败只跳过该 server）。
	toolRegistry := agenttool.Builtin()
	var mcpManager *mcp.Manager
	if strings.TrimSpace(cfg.MCPServers) != "" {
		mcpCfg, parseErr := mcp.ParseConfig(cfg.MCPServers)
		if parseErr != nil {
			slog.Warn("MCP_SERVERS 配置无效，外部工具源禁用", "err", parseErr.Error())
		} else {
			mcpManager = mcp.Discover(context.Background(), mcpCfg)
			for _, t := range mcpManager.Tools() {
				err := toolRegistry.Register(agenttool.Tool{
					Name: t.ModelName, Description: t.Description, Risk: agenttool.Risk(t.Risk),
					Parameters: t.InputSchema, Source: "mcp", Server: t.Server,
				})
				if err != nil {
					slog.Warn("MCP 工具注册失败", "tool", t.ModelName, "err", err.Error())
				}
			}
			slog.Info("MCP tools discovered", "servers", len(mcpCfg.Servers), "tools", len(mcpManager.Tools()))
		}
	}
	hubDeps := &ws.Deps{
		Convs:      pluginConvs,
		Messages:   pluginMsgs,
		Outbox:     messageOutbox,
		Friends:    store.NewFriendStore(db),
		Users:      pluginUsers, // 连接级封禁 / tv 复核（task-4 修复点）
		Moderation: store.NewModerationStore(db),
		MsgLimiter: msgLimiter,
		Storage:    uploadStorage,
		Settings:   settings,
		Push:       pushService,
		PushSubs:   pluginPushSubs,
		Events:     serverPluginRuntime,
		// Agent 运行时：身份/运行/审计与 SSE 网关配置（与 /api/ai/chat 共用）
		Agents: store.NewAgentStore(db),
		AgentAI: ws.AgentAIOptions{
			Enabled:      cfg.AIEnabled(),
			BaseURL:      cfg.AIBaseURL,
			APIKey:       cfg.AIAPIKey,
			Model:        cfg.AIModel,
			Timeout:      time.Duration(cfg.AITimeoutSeconds) * time.Second,
			AllowPrivate: cfg.AIAllowPrivate,
		},
		Agentd:    agentdClient,
		Tools:     toolRegistry,
		MCP:       mcpManager,
		Workflows: store.NewAgentWorkflowStore(db),
		CallQuota: store.NewCallQuotaStore(db),
	}
	if clusterBus != nil {
		hubDeps.Broadcaster = clusterBus
		hubDeps.ClusterEvents = clusterBus
	}
	hub := ws.NewHub(hubDeps)
	go hub.Run()

	// 更新重启前先广播提示：重启会断开所有在线连接，让客户端显示"服务器即将重启更新"。
	// 回调由 main 注入，service 包不反向依赖 ws。
	if updater != nil {
		updater.SetBeforeRestart(func() {
			hub.BroadcastAll(map[string]any{
				"type":    "server_restart",
				"message": "服务器即将重启更新，您的连接会暂时断开。",
			})
			// 给 WebSocket 写协程留出投递时间，避免帧还没写出去进程就退出。
			time.Sleep(500 * time.Millisecond)
		})
	}

	// 注入宿主业务能力，必须先于 Reload/Start：插件首个 host call 就能用到完整能力。
	router.WireServerPluginHost(serverPluginRuntime, pluginUsers, pluginConvs, pluginMsgs,
		hub, settings, uploadStorage, pluginPushSubs, pushService, msgLimiter)
	if err := serverPluginRuntime.Reload(); err != nil {
		slog.Warn("server plugin reload failed", "err", err.Error())
	}
	r := router.New(router.Deps{
		Cfg:            cfg,
		DB:             db,
		Mailer:         service.NewMailer(cfg.SMTP, cfg.SES),
		MailSends:      mailSends,
		Notifier:       hub,
		WS:             hub,
		Settings:       settings,
		Storage:        uploadStorage,
		Backup:         backup,
		Push:           pushService,
		AuthLimiter:    authLimiter,
		PluginLimiter:  pluginLimiter,
		MsgLimiter:     msgLimiter,
		LimiterFactory: limiterFactory,
		Updater:        updater,
		AutoUpdater:    autoScheduler,
		SourceWatch:    sourceWatcher,
		ServerPlugins:  serverPluginRuntime,
		Outbox:         messageOutbox,
	})

	// router.New 内部会完成插件 runtime 的 KV/AI/宿主能力注入；必须等它之后再启动
	// runtime 的定时/事件 goroutine，否则 Start 立即 Reload 会与无锁注入并发读写。
	// 插件 runtime 就绪后再消费 outbox，避免历史事件打到未初始化的插件宿主。
	runtimeCtx, runtimeCancel := context.WithCancel(context.Background())
	go serverPluginRuntime.Start(runtimeCtx)
	workflowsDone := make(chan struct{})
	go func() {
		defer close(workflowsDone)
		hub.RunAgentWorkflows(runtimeCtx)
	}()
	// outbox 使用独立可取消 ctx + WaitGroup：停机时先停止投递并等本轮 drain 结束，
	// 再关闭 Hub/DB，避免 worker 在 store.Close 后仍持有事务。
	outboxCtx, outboxCancel := context.WithCancel(context.Background())
	var outboxWg sync.WaitGroup
	outboxWg.Add(1)
	go func() {
		defer outboxWg.Done()
		hub.RunOutbox(outboxCtx)
	}()

	// 只设读头/空闲超时，不设 ReadTimeout / WriteTimeout：
	// WebSocket 与文件上传/下载都是长连接，整体读写超时会误杀正常会话。
	// ReadHeaderTimeout 防 Slowloris（只发一半请求头长期占连接），
	// IdleTimeout 回收 keep-alive 空闲连接（默认无上限）。
	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	go func() {
		slog.Info("server started", "port", cfg.Port, "mode", cfg.GinMode, "tls", cfg.TLSCertFile != "" && cfg.TLSKeyFile != "")
		var serveErr error
		if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
			// 配置了证书则直接启用 HTTPS，不再依赖前置反向代理
			serveErr = srv.ListenAndServeTLS(cfg.TLSCertFile, cfg.TLSKeyFile)
		} else {
			serveErr = srv.ListenAndServe()
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			slog.Error("listen", "err", serveErr)
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
	<-quit

	slog.Info("shutting down")
	autoScheduler.Stop()
	if sourceWatcher != nil {
		sourceWatcher.Stop()
	}
	// 先停止 outbox 并等待当前批次结束：它依赖插件 runtime、Hub 与 DB。
	outboxCancel()
	outboxWg.Wait()
	backupCancel()
	backupWg.Wait()
	runtimeCancel()
	// 等待定时 Agent 工作流退出，避免 store.Close 后才写库。
	<-workflowsDone
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		slog.Error("shutdown", "err", err)
	}
	hub.Close()
	if rdb != nil {
		_ = rdb.Close()
	}
	store.Close(db)
	slog.Info("bye")
	_ = logCloser.Close()
}

func setupLogger(cfg config.Config) (io.Closer, error) {
	var lv slog.Level
	switch cfg.LogLevel {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	return logx.Setup(lv, cfg.LogDir, cfg.LogRetainDays)
}
