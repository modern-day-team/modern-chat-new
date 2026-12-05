// ModernChat 鍗曞疄渚嬪悗绔細Gin + GORM(MySQL) + gorilla/websocket銆?package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"

	"github.com/modern-day-team/modern-chat-new/server/internal/cluster"
	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/logx"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/router"
	"github.com/modern-day-team/modern-chat-new/server/internal/serverplugin"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
	"github.com/modern-day-team/modern-chat-new/server/internal/ws"
)

func main() {
	// 鏈湴寮€鍙戜究鍒╋細瀛樺湪 .env 鏃跺姞杞斤紙宸?gitignore锛夛紱鐜鍙橀噺浼樺厛浜?.env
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

	// 鏁版嵁搴擄紙閲嶈瘯杩炴帴锛?	db, err := store.Open(cfg.DBDSN, 10, 2*time.Second)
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
	// FULLTEXT ngram 绱㈠紩锛氳縼绉?0022 鍦ㄧ敓浜ц礋璐ｏ紝杩欓噷骞傜瓑鍏滃簳锛圓utoMigrate 涓嶅缓鍏ㄦ枃绱㈠紩锛?	if err := store.EnsureMessageFulltext(db); err != nil {
		slog.Warn("ensure message fulltext index", "err", err)
	}

	// 鍒濆鍏紑缇わ細棣栨鍚姩鏃跺垱寤哄苟鎶婄幇鏈夌敤鎴峰姞鍏ワ紱涔嬪悗娉ㄥ唽鐨勬柊鐢ㄦ埛鑷姩鍔犲叆
	if err := store.BootstrapDefaultGroup(db); err != nil {
		slog.Warn("bootstrap default group failed", "err", err.Error())
	}

	// 闄愭祦鍚庣锛氫紭鍏?Redis锛堝瀹炰緥鍏变韩閰嶉锛夛紝涓嶅彲鐢ㄦ椂闄嶇骇涓哄唴瀛樸€?	// 鎸夌敤閫旂敓鎴愮嫭绔嬮敭鍓嶇紑锛岄伩鍏嶈璇?娑堟伅/鎻掍欢/涓婁紶绛夋帴鍙ｅ叡鐢ㄥ悓涓€ IP/UID 閿椂
	// 浜掔浉鎸ゅ崰閰嶉锛堜緥濡傜櫥褰曞け璐ュ娆″悗锛屽悓 IP 鐨勮縼绉绘帴鍙ｄ篃琚繛甯﹂檺娴侊級銆?	// 鐧诲綍 cookie 鐨勪綔鐢ㄥ煙锛氶厤缃簡鐖跺煙锛?example.com锛夋椂锛屽悓鐖跺煙鐨勭鐞嗛潰鏉胯兘璇诲埌鐧诲綍鎬併€?	middleware.CookieDomain = cfg.CookieDomain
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

	// 绯荤粺璁剧疆 + 涓婁紶瀛樺偍锛欻ub 涓?router 閮借鐢紝鎵€浠ュ湪瑁呴厤澶勬瀯閫犱竴娆°€?	// 瀛樺偍绫诲瀷鍙栧喅浜庡悗鍙版槸鍚﹂厤浜嗗璞″瓨鍌紙鏁版嵁搴撲紭鍏堜簬鐜鍙橀噺锛夈€?	box, boxErr := store.NewSecretBox(cfg.JWTSecret)
	if boxErr != nil {
		slog.Error("init secretbox failed", "err", boxErr.Error())
	}
	settings := store.NewSettingStore(db, box)

	// 鍙戜俊椋庢帶璁℃暟琛細绾繍琛屾湡鏁版嵁锛屼笉杩?golang-migrate 鐗堟湰搴忓垪锛?	// 鍚姩鏃跺箓绛夊缓琛ㄥ苟娓呮帀涓ゅぉ鍓嶇殑璁℃暟锛堢獥鍙ｅ彧瑕?24h锛岀暀涓€鍊嶅啑浣欎究浜庢帓鏌ワ級銆?	mailSends := store.NewMailSendStore(db)
	if err := mailSends.AutoMigrate(); err != nil {
		slog.Warn("mail send log migrate failed", "err", err)
	}
	if err := mailSends.Prune(time.Now().Add(-48 * time.Hour)); err != nil {
		slog.Warn("mail send log prune failed", "err", err)
	}

	storageCfg := service.StorageConfig{Kind: "local", DataDir: cfg.DataDir}
	if ss := settings.StorageSettings(); ss.Configured {
		storageCfg = service.StorageConfig{
			Kind:       "s3",
			DataDir:    cfg.DataDir,
			Provider:   ss.Provider,
			Endpoint:   ss.Endpoint,
			Region:     ss.Region,
			Bucket:     ss.Bucket,
			AccessKey:  ss.AccessKey,
			SecretKey:  ss.SecretKey,
			PublicBase: ss.PublicBase,
			PathStyle:  service.FindS3Provider(ss.Provider).PathStyle,
		}
	}
	uploadStorage, stErr := service.NewStorage(storageCfg)
	if stErr != nil {
		// 瀛樺偍涓嶅彲鐢ㄤ笉闃绘柇鍚姩锛氭枃鏈亰澶╀粛鍙敤锛屼笂浼犳帴鍙ｄ笉娉ㄥ唽
		slog.Error("init upload storage failed; upload API disabled", "err", stErr.Error())
		uploadStorage = nil
	} else {
		slog.Info("upload storage ready", "kind", uploadStorage.Kind())
	}

	// 鏁版嵁搴撳浠斤細鎵嬪姩鎺ュ彛闅忔椂鍙敤锛涢厤缃簡闂撮殧鍚庨澶栧紑鍚畾鏃跺浠?	backupDir := cfg.BackupDir
	if backupDir == "" {
		backupDir = filepath.Join(cfg.DataDir, "backups")
	}
	backup := service.NewBackupService(cfg.DBDSN, backupDir, cfg.BackupRetain, cfg.MysqldumpPath)
	if cfg.BackupIntervalHours > 0 {
		slog.Info("automatic backup enabled",
			"dir", backupDir, "hours", cfg.BackupIntervalHours, "retain", cfg.BackupRetain)
		go backup.Loop(time.Hour * time.Duration(cfg.BackupIntervalHours))
	}

	// Web Push锛堟湭閰嶇疆 VAPID 瀵嗛挜鏃?Enabled=false锛屾墍鏈夋帹閫侀潤榛樿烦杩囷級
	pushService := service.NewPushService(cfg.VAPIDPublicKey, cfg.VAPIDPrivateKey, cfg.VAPIDSubject)
	if pushService.Enabled() {
		slog.Info("web push enabled")
	}

	// 鍥惧舰鍖栨洿鏂帮紙绔欓暱鍚庡彴锛夛細WEB_UPDATE=false 鍏抽棴锛涢儴缃茶兘鍔涚敱 Updater.Available()
	// 妫€娴嬶紙systemd 閮ㄧ讲锛涙洿鏂版簮浼樺厛 RELEASE_API_URL/RELEASE_DL_URL锛屾湭閰嶇疆鏃舵寜
	// RELEASE_REPO_GITHUB 鎴栭粯璁ゅ畼鏂逛粨搴撹蛋 GitHub Release锛実it clone 閮ㄧ讲浠嶈蛋婧愮爜妯″紡锛夈€?	// Docker / 瑁告満鑷姩涓嶅彲鐢ㄣ€?	var updater *service.Updater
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
		if updater.Available() {
			slog.Info("web update enabled", "mode", updater.Mode(), "repo", updater.Repo(), "root", updater.RootDir(), "port", updater.Port())
		}
	} else {
		updater = service.NewUpdater("", cfg.Port, service.ReleaseSource{})
		slog.Info("web update disabled (WEB_UPDATE=false)")
	}

	// 鑷姩鏇存柊锛氬畾鏃舵鏌?GitHub Release 鐨勬柊 tag锛屽懡涓垯澶嶇敤鍥惧舰鍖栨洿鏂扮殑 Start()
	// 閾捐矾锛堜笅杞?/ sha256 / 鍘熷瓙鏇挎崲 / 閲嶅惎锛夈€備粎鍙戣鐗?+ systemd 閮ㄧ讲鐢熸晥锛?	// 婧愮爜妯″紡涓?Docker / 瑁告満鍦?Start() 閲岃嚜琛岃烦杩囧苟鍐欏叆 skipReason銆?	auditStore := store.NewAuditStore(db)
	var autoScheduler *service.AutoScheduler
	if cfg.AutoUpdate && cfg.WebUpdate {
		autoScheduler = service.NewAutoScheduler(updater,
			time.Duration(cfg.AutoUpdateIntervalMin)*time.Minute,
			func(tag, local, remote string) {
				detail := "妫€娴嬪埌鏂扮増鏈?" + tag + "锛堟湰鍦?" + local + "锛夛紝鑷姩瑙﹀彂鍗囩骇"
				if err := auditStore.Record(store.AuditEntry{
					AdminID:    0, // 绯荤粺瑙﹀彂锛岄潪鏌愪綅绔欓暱鎵嬪姩鎿嶄綔
					Action:     "auto_update",
					TargetType: "system",
					TargetName: "web_update",
					Detail:     detail,
					IP:         "system",
				}); err != nil {
					slog.Warn("auto update audit write failed", "err", err.Error())
				}
			})
		autoScheduler.Start()
	} else {
		slog.Info("auto update disabled", "autoUpdate", cfg.AutoUpdate, "webUpdate", cfg.WebUpdate)
		// 鍗充娇鍏抽棴涔熸瀯閫犱竴涓湭鍚姩鐨勮皟搴﹀櫒锛岃鍚庡彴鑳芥樉绀恒€屽凡鍏抽棴銆嶇姸鎬?		autoScheduler = service.NewAutoScheduler(updater, time.Duration(cfg.AutoUpdateIntervalMin)*time.Minute, nil)
	}

	// 鏈嶅姟绔０鏄庡紡鎻掍欢锛歳untime 鐢?main 鎷ユ湁锛宺outer 涓?WS 鍏辩敤鍚屼竴瀹炰緥銆?	// 鍚姩鏈熷姞杞戒竴娆★紝涔嬪悗绠＄悊鍛樺畨瑁?鍚仠/鍒犻櫎鏃朵細 Reload銆?	serverPluginStore := store.NewServerPluginStore(db)
	serverPluginRuntime := serverplugin.NewRuntime(cfg.JWTSecret, serverPluginStore)
	serverPluginRuntime.SetKVStore(store.NewServerPluginKVStore(db))
	if cfg.AIEnabled() {
		serverPluginRuntime.SetAIConfig(serverplugin.AIConfig{
			BaseURL: cfg.AIBaseURL, APIKey: cfg.AIAPIKey, Model: cfg.AIModel,
			Timeout: time.Duration(cfg.AITimeoutSeconds) * time.Second, AllowPrivate: cfg.AIAllowPrivate,
		})
	}

	// 瀹夸富鑳藉姏渚濊禆锛氫笌 Hub 鍏辩敤鍚屼竴缁?store锛岄伩鍏嶅瀹炰緥鍙ｅ緞婕傜Щ銆?	pluginUsers := store.NewUserStore(db)
	pluginConvs := store.NewConversationStore(db)
	pluginMsgs := store.NewMessageStore(db)
	pluginPushSubs := store.NewPushStore(db)

	// 璺ㄥ疄渚嬭涪绾挎€荤嚎锛氫粎鍦?Redis 鍙敤鏃跺惎鐢ㄣ€傛湭閰嶇疆 Redis 鏃朵繚鎸?nil锛?	// Hub 閫€鍖栦负绾崟瀹炰緥锛堣涪鏈湴杩炴帴锛岃繙绔潬杩炴帴绾у鏍革級锛岀粍浠跺彲鐙珛閮ㄧ讲銆?	var clusterBus *cluster.Bus
	if rdb != nil {
		clusterBus = cluster.NewBus(rdb, "")
		slog.Info("cross-instance kick bus enabled", "node", clusterBus.NodeID())
	}

	// WebSocket Hub锛堝涓?message.send 闇€瑕佸畠骞挎挱锛屽洜姝ゅ厛浜?SetHost 鏋勯€狅級
	hubDeps := &ws.Deps{
		Convs:      pluginConvs,
		Messages:   pluginMsgs,
		Friends:    store.NewFriendStore(db),
		Users:      pluginUsers, // 杩炴帴绾у皝绂?/ tv 澶嶆牳锛坱ask-4 淇鐐癸級
		Moderation: store.NewModerationStore(db),
		MsgLimiter: msgLimiter,
		Storage:    uploadStorage,
		Settings:   settings,
		Push:       pushService,
		PushSubs:   pluginPushSubs,
		Events:     serverPluginRuntime,
	}
	if clusterBus != nil {
		hubDeps.Broadcaster = clusterBus
		hubDeps.ClusterEvents = clusterBus
	}
	hub := ws.NewHub(hubDeps)
	go hub.Run()

	// 娉ㄥ叆瀹夸富涓氬姟鑳藉姏锛屽繀椤诲厛浜?Reload/Start锛氭彃浠堕涓?host call 灏辫兘鐢ㄥ埌瀹屾暣鑳藉姏銆?	router.WireServerPluginHost(serverPluginRuntime, pluginUsers, pluginConvs, pluginMsgs,
		hub, settings, uploadStorage, pluginPushSubs, pushService, msgLimiter)
	if err := serverPluginRuntime.Reload(); err != nil {
		slog.Warn("server plugin reload failed", "err", err.Error())
	}
	runtimeCtx, runtimeCancel := context.WithCancel(context.Background())
	go serverPluginRuntime.Start(runtimeCtx)

	r := router.New(router.Deps{
		Cfg:            cfg,
		DB:             db,
		Mailer:         service.NewMailer(cfg.SMTP),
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
		ServerPlugins:  serverPluginRuntime,
	})

	// 鍙璇诲ご/绌洪棽瓒呮椂锛屼笉璁?ReadTimeout / WriteTimeout锛?	// WebSocket 涓庢枃浠朵笂浼?涓嬭浇閮芥槸闀胯繛鎺ワ紝鏁翠綋璇诲啓瓒呮椂浼氳鏉€姝ｅ父浼氳瘽銆?	// ReadHeaderTimeout 闃?Slowloris锛堝彧鍙戜竴鍗婅姹傚ご闀挎湡鍗犺繛鎺ワ級锛?	// IdleTimeout 鍥炴敹 keep-alive 绌洪棽杩炴帴锛堥粯璁ゆ棤涓婇檺锛夈€?	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	go func() {
		slog.Info("server started", "port", cfg.Port, "mode", cfg.GinMode, "tls", cfg.TLSCertFile != "" && cfg.TLSKeyFile != "")
		var serveErr error
		if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
			// 閰嶇疆浜嗚瘉涔﹀垯鐩存帴鍚敤 HTTPS锛屼笉鍐嶄緷璧栧墠缃弽鍚戜唬鐞?			serveErr = srv.ListenAndServeTLS(cfg.TLSCertFile, cfg.TLSKeyFile)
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
	runtimeCancel()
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

