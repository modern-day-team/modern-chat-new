// Package config 负责环境变量解析与默认值（见 .env.example）。
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config 全部运行配置，来源仅环境变量。
type Config struct {
	Port    string
	GinMode string
	DBDSN   string
	// DBReadDSN 是服务端插件 db.read 能力使用的只读账号 DSN（仅 SELECT 权限）。留空=未授权该能力。
	DBReadDSN string
	// DBReadAllowTables 是站长授权给服务端插件 db.read 的表白名单（逗号分隔的表名，按字面匹配）。留空=不授权。
	DBReadAllowTables string
	// DB 连接池参数可按部署预算调节：多实例部署时须保证「所有实例 MaxOpenConns 之和
	// ≤ MySQL max_connections 预算」，不要把单实例的 200 直接复制到每个副本。
	DBMaxOpenConns           int
	DBMaxIdleConns           int
	DBConnMaxLifetimeMinutes int
	JWTSecret                string
	LogLevel                 string
	// LegacyAPISecret 旧站迁移接口共享密钥（请求头 X-Migrate-Secret）；
	// 与旧站 chat/migrate_config.php 保持一致。为空 = 迁移功能整体关闭。
	LegacyAPISecret string
	// LegacyDBDSN 旧站 MySQL 只读 DSN（LEGACY_DB_DSN）。
	// 为空 = 迁移功能整体关闭；服务只读旧库，绝不写入。
	LegacyDBDSN string
	// LegacyUploadBase 旧站上传目录公网前缀（LEGACY_UPLOAD_BASE），如
	// https://legacy.example.com/chat/，用于把旧站头像的相对路径改写成可访问地址。
	// 留空 = 不改写相对路径（头像留空），迁移其余部分照常进行。
	LegacyUploadBase string
	// LegacyTimeZone 旧站数据库时间列所在时区（IANA 名，如 Asia/Shanghai）；空=服务器本地时区。
	LegacyTimeZone string
	Migrate        bool
	PluginMaxSize  int64
	FrontendURLs   []string // 允许的前端来源（WS Origin + CORS 白名单 + 找回密码链接）
	// MinClientVersion 最低客户端版本（如 0.2.0）；空表示不限制。
	// 仅作提示：各端通过 /api/client/version 探测，不阻断旧端登录。
	MinClientVersion string
	TrustedProxies   []string // 可信反向代理网段；空表示不信任任何代理（不使用 XFF 判定 ClientIP）
	// CookieDomain 登录 cookie 的作用域；留空为 host-only。填 .example.com 时，
	// 同父域的管理面板可以在服务端读到当前登录态，实现「登录过聊天站即自动进入面板」。
	CookieDomain  string
	LogDir        string // 日志目录；留空则只输出 stdout
	DataDir       string // 数据目录（图片/语音等上传文件），默认 ./data
	LogRetainDays int    // 日志保留天数（默认 15）
	// MetricsToken 非空时 /api/metrics 需要 Bearer token
	MetricsToken string
	// BackupDir 备份目录；默认 <DataDir>/backups
	BackupDir string
	// BackupIntervalHours 自动备份间隔（0=关闭）
	BackupIntervalHours int
	// BackupRetain 保留最近多少份备份
	BackupRetain int
	// MysqldumpPath mysqldump 可执行文件路径（默认取 PATH）
	MysqldumpPath string
	// WebUpdate 站长后台图形化更新开关（WEB_UPDATE，默认开）
	WebUpdate bool
	// AutoUpdate 自动更新开关（AUTO_UPDATE，默认关）：定时查询 GitHub Release，
	// 发现新 tag 自动触发升级。仅发行版 + systemd 部署生效；源码模式不自动
	// git pull（本地构建风险更高，且 tag 在源码模式没有语义）。
	// 默认关闭：发行包与 .sha256 走同一通道、没有签名，托管账号被接管时
	// 同源校验挡不住替换，无人值守升级等于把仓库账号变成服务器 RCE。
	// 需要自动更新时显式设 AUTO_UPDATE=true，并确保 RELEASE_* 使用 https。
	AutoUpdate bool
	// AutoUpdateIntervalMin 自动更新检查间隔分钟（AUTO_UPDATE_INTERVAL，默认 30，
	// 下限 5 分钟防止打爆 GitHub 匿名 60 次/小时的 API 限额）。
	AutoUpdateIntervalMin int
	// SourceWatchDefaultOn 本机专属的「实时源码编译更新」开关
	// （SOURCE_WATCH_DEFAULT_ON，默认关）：为真时这台机器的后台才显示该
	// 区块，且首次启动即写入已启用；其余机器不显示、不启用。
	SourceWatchDefaultOn bool
	// ReleaseAPIURL / ReleaseDLURL 发行版模式：releases/latest API 与下载前缀
	// （RELEASE_API_URL / RELEASE_DL_URL，install.sh 写入 .env）。都为空时按
	// ReleaseRepoGithub 派生（未配置则用官方仓库），仅 git clone 部署仍走源码模式。
	ReleaseAPIURL string
	ReleaseDLURL  string
	// ReleaseRepoGithub 发行版托管仓库（RELEASE_REPO_GITHUB，格式 owner/repo）。
	// RELEASE_API_URL / RELEASE_DL_URL 未配置时用它派生两者；为空用官方仓库。
	// 用于把 Release 托管在 fork / 自建镜像仓库的场景。
	ReleaseRepoGithub string
	// GithubToken 访问 GitHub API 的令牌（GITHUB_TOKEN，可选）。
	// 匿名调用 api.github.com 限流 60 次/小时/IP，配置后提升到 5000 次/小时，
	// 并支持私有仓库的 Release 检查。仅用于更新请求头，不落日志。
	GithubToken string
	// 实时源码更新的目录布局（均可选；空值按安装目录推导，且后台保存的配置优先）：
	//   - UpdateSourceDir 源码目录（含 .git 的仓库根，原地构建）
	//   - UpdateBinaryDir 编译物目录（服务端二进制的安装位置）
	//   - UpdateFrontendDir 前端页面目录（web/dist 的安装位置）
	//   - UpdateGitURL 源码仓库地址（默认 https://github.com/<repo>.git）
	//   - UpdateUnit systemd 单元名（默认自动探测）
	UpdateSourceDir   string
	UpdateBinaryDir   string
	UpdateFrontendDir string
	UpdateGitURL      string
	UpdateUnit        string
	// GitHub 登录（OAuth App，GITHUB_OAUTH_CLIENT_ID / _CLIENT_SECRET）。
	// 配置后「版本更新」页可登录 GitHub 并显示账号名；令牌仅用于读取 /user。
	GitHubClientID     string
	GitHubClientSecret string
	// SSO 统一登录（聚合登录中心，见 handler/sso.go）：
	//   - SSOSiteURL 本站对外地址（如 https://chat.example.com，用于拼回调与回跳页）
	//   - SSOAppBase 前端挂载前缀（默认 /app；前端部署在站点根时设为空）
	//   - SSOHubURL 聚合登录中心地址（/oauth/authorize、/api/oauth/token 等）
	//   - SSOClientID / SSOClientSecret 中心为本站签发的客户端凭据
	SSOSiteURL      string
	SSOAppBase      string
	SSOHubURL       string
	SSOClientID     string
	SSOClientSecret string
	// 服务端统一 AI 代理（OpenAI 兼容 /chat/completions）：
	// BaseURL 填完整端点，APIKey 只存在服务端，Model 为默认模型。
	AIBaseURL        string
	AIAPIKey         string
	AIModel          string
	AITimeoutSeconds int
	// AIAllowPrivate 允许 AI 端点访问私网（本地 Ollama 等）；默认关闭。
	AIAllowPrivate bool
	// Agentd 独立工具沙箱进程的 HTTP 地址与共享令牌；Addr 为空时 WASM 工具不可用。
	AgentdAddr           string
	AgentdToken          string
	AgentdTimeoutSeconds int
	// MCPServers 是管理员配置的 MCP server JSON（空=不启用外部工具源）。
	MCPServers string
	// AIEnabled 是否已配置可用的服务端 AI 代理。

	// Web Push（VAPID）；两项都配置才启用
	VAPIDPublicKey  string
	VAPIDPrivateKey string
	VAPIDSubject    string
	// Call WebRTC ICE：STUN 默认公开地址；TURN 三项都配才下发（凭据只经 /api/site 给登录用户）。
	Call  CallConfig
	Redis RedisConfig
	SMTP  SMTPConfig
	// SES 腾讯云邮件推送（模板发送制）。只在环境变量里配，凭据严禁入库。
	SES SESConfig
	// TLSCertFile / TLSKeyFile：可选 TLS 证书路径。两项都设置时服务端启用 HTTPS，
	// 否则以明文 HTTP 运行（依赖前置反向代理终止 TLS）。
	TLSCertFile string
	TLSKeyFile  string
}

// CallConfig 一对一 WebRTC 通话的 ICE 配置；TURN 三项都配置才启用。
type CallConfig struct {
	STUNServer string
	TURNServer string
	TURNUser   string
	TURNPass   string
	// VoiceGWURL 语音凭证网关地址（如 http://154.36.163.110:8099）。
	// 配置后 TURN 凭据按登录用户动态签发，优先于静态 TURNUser/TURNPass。
	VoiceGWURL string
	// VoiceGWSecret 调用凭证网关的共享密钥（HMAC-SHA256）。
	VoiceGWSecret string
}

// TurnEnabled TURN 凭据完整（credential 仅经 /api/site 下发给登录用户，不写日志）。
func (c CallConfig) TurnEnabled() bool {
	return c.TURNServer != "" && c.TURNUser != "" && c.TURNPass != ""
}

// RedisConfig 可选：配置后限流使用 Redis 共享配额，连接失败自动降级为内存。
type RedisConfig struct {
	Addr     string
	Password string
	DB       int
}

// Enabled 是否配置了 Redis（Addr 为空即禁用）。
func (r RedisConfig) Enabled() bool { return r.Addr != "" }

// SMTPConfig 邮件发送配置；为空时打日志（开发期）。
// Provider=smtp（默认）走原有 SMTP 实现；api 走通用 HTTP 邮件 API；
// ses 走腾讯云 SES 官方 SDK。
type SMTPConfig struct {
	Provider                     string // smtp | api | ses
	Host, Port, User, Pass, From string
	// HTTP API 通道（Provider=api 时必填）：
	// APIURL 形如 https://api.resend.com/emails，APIKey 走 Bearer 头。
	// 只做通用 JSON 投递，不绑定任何厂商私有字段。
	APIURL string
	APIKey string
	// 腾讯云 SES 通道（Provider=ses 时必填）：
	// SecretID / SecretKey 来自腾讯云访问管理；Region 留空默认 ap-hongkong（国内站填 ap-guangzhou）。
	//
	// 腾讯云要求模板必须体现具体业务、变量与文字比不超过 1:5，因此验证码与重置密码
	// 各用一个模板（变量分别是 code / token），不能共用一个「全内容」变量。
	// SESTemplateID 未填时走 Simple 正文（需向腾讯云申请非模板发送权限）。
	SESSecretID           string
	SESSecretKey          string
	SESRegion             string
	SESTemplateID         string // 验证码模板（变量：code / email / minutes / username / year）
	SESResetTemplateID    string // 重置密码模板（变量：token / email / minutes / username / year）
	SESNoticeTemplateID   string // 通知模板（变量：noticeTitle / noticeContent / noticePath / username / email / time / year）
	SESLoginTemplateID    string // 登录通知模板（变量：loginTime / loginDevice / loginLocation / loginIp / username / email / year）
	SESAnnounceTemplateID string // 公告模板（变量：announceTitle / announceContent / announcePath / time / year）
	// LogResetLink 旧配置兼容项：开启时未配置邮件服务也只记录重置链接的
	// 目标站点（scheme + host），令牌与完整链接永不写入日志。默认关闭。
	LogResetLink bool
}

func (c SMTPConfig) Enabled() bool {
	switch c.Provider {
	case "api":
		return c.APIURL != "" && c.APIKey != ""
	case "ses":
		return c.SESSecretID != "" && c.SESSecretKey != "" && c.From != ""
	default:
		return c.Host != ""
	}
}

// SESConfig 腾讯云邮件推送（SES）——模板发送制。
//
// 与 SMTPConfig 分开是因为：SES 的凭据（SecretId/SecretKey）只允许来自环境变量，
// 不进数据库、不进后台设置页；而 SMTP 那套是可以在后台改并加密落库的。
// 模板 ID 是控制台审核通过后固定下来的，按用途各一个；
// 变量名必须与模板正文里的 {{...}} 完全一致，改模板就得同步改这里的 map。
type SESConfig struct {
	SecretID  string
	SecretKey string
	Region    string // 缺省 ap-guangzhou
	From      string // 发件地址（须已在 SES 控制台验证，可带别名）
	// 各用途的模板 ID（控制台审核通过后固定）
	TemplateCode     string // 注册/换绑/二次验证的验证码
	TemplateReset    string // 重置密码
	TemplateNotice   string // 单人通知
	TemplateLogin    string //账号登录通知（240879）
	TemplateAnnounce string // 全站公告
}

// Enabled 凭据与发件地址齐全即具备真实投递能力（模板 ID 缺失时该用途单独失败）。
func (c SESConfig) Enabled() bool {
	return strings.TrimSpace(c.SecretID) != "" &&
		strings.TrimSpace(c.SecretKey) != "" &&
		strings.TrimSpace(c.From) != ""
}

// TemplateFor 按用途取模板 ID；未配置返回空串（调用方据此回退其它通道）。
func (c SESConfig) TemplateFor(purpose SESPurpose) string {
	switch purpose {
	case SESPurposeCode:
		return c.TemplateCode
	case SESPurposeReset:
		return c.TemplateReset
	case SESPurposeNotice:
		return c.TemplateNotice
	case SESPurposeLogin:
		return c.TemplateLogin
	case SESPurposeAnnounce:
		return c.TemplateAnnounce
	}
	return ""
}

// SESPurpose 邮件用途（决定用哪个模板与哪组变量）。
type SESPurpose string

const (
	SESPurposeCode     SESPurpose = "code"     // 验证码
	SESPurposeReset    SESPurpose = "reset"    // 重置密码
	SESPurposeNotice   SESPurpose = "notice"   // 单人通知
	SESPurposeLogin    SESPurpose = "login"    //账号登录通知
	SESPurposeAnnounce SESPurpose = "announce" // 全站公告
)

// LegacyEnabled 旧站迁移功能是否启用：两个配置项都非空才启用。
// 任一为空时迁移相关接口统一返回 503，且不会建立旧库连接（不影响正常启动）。
func (c Config) LegacyEnabled() bool {
	return strings.TrimSpace(c.LegacyAPISecret) != "" && strings.TrimSpace(c.LegacyDBDSN) != ""
}

// SSOEnabled 统一登录是否启用：站点地址、中心地址与客户端凭据都非空才启用。
// 未启用时 /api/auth/sso/* 一律 404，不影响正常启动。
func (c Config) SSOEnabled() bool {
	return strings.TrimSpace(c.SSOSiteURL) != "" &&
		strings.TrimSpace(c.SSOHubURL) != "" &&
		strings.TrimSpace(c.SSOClientID) != "" &&
		strings.TrimSpace(c.SSOClientSecret) != ""
}

// AIEnabled 是否配置了完整的服务端 AI 代理。
func (c Config) AIEnabled() bool {
	return strings.TrimSpace(c.AIBaseURL) != "" &&
		strings.TrimSpace(c.AIAPIKey) != "" &&
		strings.TrimSpace(c.AIModel) != ""
}

// Load 读取环境变量。JWT_SECRET 规则：
//   - 生产（GIN_MODE=release）必须显式设置且 ≥32 字节，否则拒绝启动；
//   - 开发模式缺省时生成随机值并告警（重启即全端失效）。
//
// DB_DSN 规则：无弱默认值，必须显式配置（开发模式同样要求），避免静默以 root:root 连接。
func Load() (Config, error) {
	cfg := Config{
		Port:                     getv("PORT", "8080"),
		GinMode:                  getv("GIN_MODE", "release"),
		DBDSN:                    getv("DB_DSN", ""),
		DBReadDSN:                getv("DB_READ_DSN", ""),
		DBReadAllowTables:        getv("DB_READ_ALLOW_TABLES", ""),
		DBMaxOpenConns:           getInt("DB_MAX_OPEN_CONNS", 200),
		DBMaxIdleConns:           getInt("DB_MAX_IDLE_CONNS", 50),
		DBConnMaxLifetimeMinutes: getInt("DB_CONN_MAX_LIFETIME_MINUTES", 60),
		JWTSecret:                os.Getenv("JWT_SECRET"),
		LogLevel:                 getv("LOG_LEVEL", "info"),
		LegacyAPISecret:          getv("LEGACY_API_SECRET", ""),
		LegacyDBDSN:              getv("LEGACY_DB_DSN", ""),
		LegacyUploadBase:         getv("LEGACY_UPLOAD_BASE", ""),
		LegacyTimeZone:           strings.TrimSpace(os.Getenv("LEGACY_TZ")),
		Migrate:                  getBool("MIGRATE", false),
		PluginMaxSize:            geti("PLUGIN_MAX_SIZE", 1<<20),
		MinClientVersion:         strings.TrimSpace(os.Getenv("MIN_CLIENT_VERSION")),
		CookieDomain:             strings.TrimSpace(os.Getenv("COOKIE_DOMAIN")),
		LogDir:                   getv("LOG_DIR", "logs"),
		DataDir:                  getv("DATA_DIR", "data"),
		LogRetainDays:            getInt("LOG_RETAIN_DAYS", 15),
		MetricsToken:             getv("METRICS_TOKEN", ""),
		BackupDir:                getv("BACKUP_DIR", ""),
		BackupIntervalHours:      getInt("BACKUP_INTERVAL_HOURS", 0),
		BackupRetain:             getInt("BACKUP_RETAIN", 7),
		MysqldumpPath:            getv("MYSQLDUMP_PATH", "mysqldump"),
		// WebUpdate 站长后台图形化更新开关（默认开）。关闭后 /api/admin/update/*
		// 一律不可用；仅支持 install.sh 的 systemd 部署，Docker / 裸机自动不可用。
		WebUpdate: getBool("WEB_UPDATE", true),
		// 自动更新默认开启；间隔下限 5 分钟，非法值回退 30 分钟
		AutoUpdate:            getBool("AUTO_UPDATE", false),
		AutoUpdateIntervalMin: autoUpdateInterval(),
		// 本机专属（默认关）：只有显式配置的机器才显示并默认启用实时源码更新
		SourceWatchDefaultOn: getBool("SOURCE_WATCH_DEFAULT_ON", false),
		// 发行版模式（install.sh 写入 .env）：非空即从 Release 下载预编译包更新
		ReleaseAPIURL:     os.Getenv("RELEASE_API_URL"),
		ReleaseDLURL:      os.Getenv("RELEASE_DL_URL"),
		ReleaseRepoGithub: os.Getenv("RELEASE_REPO_GITHUB"),
		GithubToken:       os.Getenv("GITHUB_TOKEN"),
		// 目录布局（实时源码更新）：空值时按安装目录推导
		// （源码 = 安装目录；编译物 = 安装目录/bin；前端页面 = 安装目录/web/dist）；
		// 站长在后台保存的目录配置优先于这两项。
		UpdateSourceDir:   os.Getenv("UPDATE_SOURCE_DIR"),
		UpdateBinaryDir:   os.Getenv("UPDATE_BINARY_DIR"),
		UpdateFrontendDir: os.Getenv("UPDATE_FRONTEND_DIR"),
		UpdateGitURL:      os.Getenv("UPDATE_GIT_URL"),
		UpdateUnit:        os.Getenv("UPDATE_UNIT"),
		// GitHub 登录（OAuth App）：配置后「版本更新」页可登录并显示 GitHub 账号
		GitHubClientID:     os.Getenv("GITHUB_OAUTH_CLIENT_ID"),
		GitHubClientSecret: os.Getenv("GITHUB_OAUTH_CLIENT_SECRET"),
		// 统一登录（聚合登录中心）：全部配置才启用，见 SSOEnabled
		SSOSiteURL:           os.Getenv("SSO_SITE_URL"),
		SSOAppBase:           getv("SSO_APP_BASE", "/app"),
		SSOHubURL:            os.Getenv("SSO_HUB_URL"),
		SSOClientID:          os.Getenv("SSO_CLIENT_ID"),
		SSOClientSecret:      os.Getenv("SSO_CLIENT_SECRET"),
		AIBaseURL:            os.Getenv("AI_BASE_URL"),
		AIAPIKey:             os.Getenv("AI_API_KEY"),
		AIModel:              getv("AI_MODEL", "gpt-4o-mini"),
		AITimeoutSeconds:     getInt("AI_TIMEOUT_SECONDS", 60),
		AIAllowPrivate:       getBool("AI_ALLOW_PRIVATE", false),
		AgentdAddr:           getv("AGENTD_ADDR", ""),
		AgentdToken:          os.Getenv("AGENTD_TOKEN"),
		AgentdTimeoutSeconds: getInt("AGENTD_TIMEOUT_SECONDS", 15),
		MCPServers:           os.Getenv("MCP_SERVERS"),
		VAPIDPublicKey:       getv("VAPID_PUBLIC_KEY", ""),
		VAPIDPrivateKey:      getv("VAPID_PRIVATE_KEY", ""),
		VAPIDSubject:         getv("VAPID_SUBJECT", "mailto:admin@localhost"),
		Call: CallConfig{
			STUNServer:    getv("STUN_SERVER", "stun:stun.l.google.com:19302"),
			TURNServer:    os.Getenv("TURN_SERVER"),
			TURNUser:      os.Getenv("TURN_USER"),
			TURNPass:      os.Getenv("TURN_PASS"),
			VoiceGWURL:    os.Getenv("VOICE_GW_URL"),
			VoiceGWSecret: os.Getenv("VOICE_GW_SECRET"),
		},
		Redis: RedisConfig{
			Addr:     os.Getenv("REDIS_ADDR"),
			Password: os.Getenv("REDIS_PASSWORD"),
			DB:       getInt("REDIS_DB", 0),
		},
		SMTP: SMTPConfig{
			Provider:           getv("MAIL_PROVIDER", "smtp"),
			APIURL:             os.Getenv("MAIL_API_URL"),
			APIKey:             os.Getenv("MAIL_API_KEY"),
			SESSecretID:        os.Getenv("MAIL_SES_SECRET_ID"),
			SESSecretKey:       os.Getenv("MAIL_SES_SECRET_KEY"),
			SESRegion:          getv("MAIL_SES_REGION", "ap-hongkong"),
			SESTemplateID:      os.Getenv("MAIL_SES_TEMPLATE_ID"),
			SESResetTemplateID: os.Getenv("MAIL_SES_RESET_TEMPLATE_ID"),
			Host:               os.Getenv("SMTP_HOST"),
			Port:               getv("SMTP_PORT", "587"),
			User:               os.Getenv("SMTP_USER"),
			Pass:               os.Getenv("SMTP_PASS"),
			From:               getv("SMTP_FROM", "modernchat@localhost"),
			// 令牌永不写日志；此项仅控制是否额外记目标站点，默认关闭
			LogResetLink: getBool("LOG_RESET_LINK", false),
		},
		TLSCertFile: os.Getenv("TLS_CERT_FILE"),
		TLSKeyFile:  os.Getenv("TLS_KEY_FILE"),
		// 腾讯云 SES：只走环境变量（凭据不入库）。模板 ID 缺省即线上已过审的那几套。
		SES: SESConfig{
			SecretID:         os.Getenv("TENCENT_SES_SECRET_ID"),
			SecretKey:        os.Getenv("TENCENT_SES_SECRET_KEY"),
			Region:           getv("TENCENT_SES_REGION", "ap-guangzhou"),
			From:             os.Getenv("TENCENT_SES_FROM"),
			TemplateCode:     getv("TENCENT_SES_TEMPLATE_CODE", "240868"),
			TemplateReset:    getv("TENCENT_SES_TEMPLATE_RESET", "240870"),
			TemplateNotice:   getv("TENCENT_SES_TEMPLATE_NOTICE", "240871"),
			TemplateLogin:    getv("TENCENT_SES_TEMPLATE_LOGIN", "240879"),
			TemplateAnnounce: getv("TENCENT_SES_TEMPLATE_ANNOUNCE", "240872"),
		},
	}
	// 前端来源：逗号分隔，用于 WS Origin 白名单与找回密码链接。
	// 必须先 TrimSpace 再 TrimSuffix：配置项写成 "https://a.com/, https://b.com/ " 时，
	// 第二个值的尾部是空格，若先 TrimSuffix 会漏掉斜杠 —— 浏览器 Origin 不带尾斜杠，
	// 残留的斜杠会让 WS 握手被 Origin 白名单拒绝。
	for _, u := range strings.Split(getv("FRONTEND_URL", "http://localhost:5173"), ",") {
		if u = strings.TrimSuffix(strings.TrimSpace(u), "/"); u != "" {
			cfg.FrontendURLs = append(cfg.FrontendURLs, u)
		}
	}
	// 解析后为空（例如 FRONTEND_URL="," / 全空白项）：WS Origin 白名单会拒绝
	// 所有浏览器来源，找回密码链接也取不到 prefix（曾导致 index out of range panic）。
	// 启动时直接报错，让部署者知道配置有问题。
	if len(cfg.FrontendURLs) == 0 {
		return cfg, fmt.Errorf("FRONTEND_URL 解析后为空，请至少配置一个前端来源（如 http://localhost:5173）")
	}
	// 可信反向代理：默认只信任本机回环（nginx 同机部署）。
	// 修复缺陷：gin 默认信任所有代理，攻击者伪造 X-Forwarded-For 即可换 IP，
	// 绕过按 IP 的登录/注册限流。显式设为空串（TRUSTED_PROXIES=）表示不信任任何代理。
	if v, ok := os.LookupEnv("TRUSTED_PROXIES"); ok {
		if v = strings.TrimSpace(v); v == "" {
			cfg.TrustedProxies = []string{}
		} else {
			for _, p := range strings.Split(v, ",") {
				if p = strings.TrimSpace(p); p != "" {
					cfg.TrustedProxies = append(cfg.TrustedProxies, p)
				}
			}
		}
	} else {
		cfg.TrustedProxies = []string{"127.0.0.1", "::1"}
	}
	if len(cfg.JWTSecret) < 32 {
		if cfg.JWTSecret != "" {
			return cfg, fmt.Errorf("JWT_SECRET 长度不足 32 字节")
		}
		if cfg.GinMode == "release" {
			return cfg, fmt.Errorf("生产模式（GIN_MODE=release）必须显式设置 JWT_SECRET（≥32 字节，如 openssl rand -hex 32）")
		}
		cfg.JWTSecret = randomHex(32)
		fmt.Fprintln(os.Stderr, "WARN: JWT_SECRET 未设置，已生成随机值（重启后所有登录态失效；仅限本地开发）")
	}
	// DB_DSN 无弱默认值：未显式设置时拒绝启动，避免静默以 root:root 等弱凭据连接数据库
	if strings.TrimSpace(cfg.DBDSN) == "" {
		return cfg, fmt.Errorf("必须显式设置 DB_DSN 环境变量（连接字符串，如 root:密码@tcp(127.0.0.1:3306)/modernchat）")
	}
	// 连接池参数非法时回退默认值而不是带病启动：MaxOpen<=0 会用尽默认值，
	// MaxIdle>MaxOpen 会让连接池长期持有超过上限的空闲连接。
	if cfg.DBMaxOpenConns <= 0 {
		cfg.DBMaxOpenConns = 200
	}
	if cfg.DBMaxIdleConns < 0 || cfg.DBMaxIdleConns > cfg.DBMaxOpenConns {
		cfg.DBMaxIdleConns = cfg.DBMaxOpenConns / 4
		if cfg.DBMaxIdleConns < 1 {
			cfg.DBMaxIdleConns = 1
		}
	}
	if cfg.DBConnMaxLifetimeMinutes <= 0 {
		cfg.DBConnMaxLifetimeMinutes = 60
	}
	return cfg, nil
}

func getv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func geti(key string, def int64) int64 {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return def
}

// getInt 读取 int 型配置：按 32 位解析后再转 int，避免 64 位值在 32 位平台上截断。
func getInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.ParseInt(v, 10, 32); err == nil {
			return int(n)
		}
	}
	return def
}

// autoUpdateInterval 自动更新检查间隔：下限 5 分钟（GitHub 匿名 API 60 次/小时，
// 低于 5 分钟容易在多个实例上叠加触发限流）；非法值回退 30 分钟。
func autoUpdateInterval() int {
	const def = 30
	n := geti("AUTO_UPDATE_INTERVAL", def)
	if n < 5 || n > 1440 {
		return def
	}
	return int(n)
}

// getBool 解析布尔环境变量；空值或无法识别时回退 def。
// getBool 解析常见布尔写法（1/true/yes/on 与 0/false/no/off），避免只认小写 true。
func getBool(key string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return def
}
