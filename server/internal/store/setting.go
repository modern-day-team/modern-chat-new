package store

import (
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// 已知配置键。只有这里列出的键才能通过后台写入，
// 避免变成一个任意 key 的"伪 KV 数据库"。
const (
	KeyMailProvider = "mail.provider" // smtp | api | ses
	KeyMailAPIURL   = "mail.apiUrl"
	KeyMailAPIKey   = "mail.apiKey" // 加密

	// 腾讯云 SES（Provider=ses）。SecretKey 加密；SecretId 仅作标识，随表单回显。
	KeyMailSESSecretID   = "mail.sesSecretId"
	KeyMailSESSecretKey  = "mail.sesSecretKey" // 加密
	KeyMailSESRegion     = "mail.sesRegion"
	KeyMailSESTemplateID = "mail.sesTemplateId"
	// 重置密码单独一个模板：腾讯云要求模板体现具体业务、变量占比不超过 1:5，
	// 验证码与重置共用一个「全内容」变量会被审核拒绝。
	KeyMailSESResetTemplateID = "mail.sesResetTemplateId"
	// 通知/登录通知/公告各自一个模板 ID；留空时该用途回退纯文本。
	KeyMailSESNoticeTemplateID   = "mail.sesNoticeTemplateId"
	KeyMailSESLoginTemplateID    = "mail.sesLoginTemplateId"
	KeyMailSESAnnounceTemplateID = "mail.sesAnnounceTemplateId"

	KeySMTPHost = "smtp.host"
	KeySMTPPort = "smtp.port"
	KeySMTPUser = "smtp.user"
	KeySMTPPass = "smtp.pass" // 加密
	KeySMTPFrom = "smtp.from"

	// 发信风控（防止邮件接口被当炮台打）：三项都可后台即时调整，0 = 关闭该项。
	//   mail.noticeDedupMinutes 同一账号的登录类通知在多少分钟内只发一封（默认 5）
	//   mail.dailyLimit         单一邮箱 24 小时内的发信上限（默认 50）
	//   mail.intervalSeconds    同一「邮箱 + IP」两次发信的最小间隔（默认 60）
	KeyMailNoticeDedupMin = "mail.noticeDedupMinutes"
	KeyMailDailyLimit     = "mail.dailyLimit"
	KeyMailIntervalSec    = "mail.intervalSeconds"

	KeyRedisAddr = "redis.addr"
	KeyRedisPass = "redis.pass" // 加密
	KeyRedisDB   = "redis.db"

	// 对象存储：S3 兼容（MinIO / AWS S3 / OSS / COS）。Endpoint + Bucket 都配置时
	// 上传走对象存储；否则回落到本地磁盘（DATA_DIR/uploads）。
	KeyStorageProvider  = "storage.provider" // S3 服务商 ID（见 service.S3Providers）
	KeyStorageEndpoint  = "storage.endpoint"
	KeyStorageRegion    = "storage.region"
	KeyStorageBucket    = "storage.bucket"
	KeyStorageAccessKey = "storage.accessKey"
	KeyStorageSecretKey = "storage.secretKey" // 加密
	// PublicBase 对象存储的对外访问前缀（CDN 域名）。留空则按 endpoint/bucket 拼。
	KeyStoragePublicBase = "storage.publicBase"
	// AllowRelayFallback 已配置对象存储时，浏览器直传失败是否允许回落到
	// 业务服务器中转（POST /upload multipart）。默认关闭：只有显式写 "true" 才开，
	// 避免直传失败被静默吞掉，让全部流量偷偷压回业务服务器。
	KeyStorageAllowRelayFallback = "storage.allowRelayFallback"

	// 站点
	KeySiteName              = "site.name"
	KeySiteAllowRegister     = "site.allowRegister"
	KeySiteMaintenanceMode   = "site.maintenanceMode"
	KeySiteMaintenanceMsg    = "site.maintenanceMessage"
	KeySiteRequireInviteCode = "site.requireInviteCode"
	// 注册需邮箱验证：默认开启；开启时注册必须带邮箱 + 邮件验证码。
	// 首个账号（站长）始终豁免，保证没有 SMTP 时也能把站点引导起来。
	KeySiteRequireEmailVerify = "site.requireEmailVerify"
	// 语音/视频通话：默认开启；关闭后前端隐藏入口、WS 信令拒绝发起。
	KeySiteCallEnabled      = "site.callEnabled"
	KeySiteCallQuotaMinutes = "site.callQuotaMinutes"
	// KeySiteCallVideoQuotaMinutes 普通用户每月可用视频通话分钟数（默认 60；0 表示不限制）。
	KeySiteCallVideoQuotaMinutes = "site.callVideoQuotaMinutes"
	KeySiteCallForceRelay        = "site.callForceRelay"
	KeySiteCallStunServers       = "site.callStunServers"
	// 语音通话中转服务器：网关地址（签发 TURN 临时凭据）+ 共享密钥。
	// 后台配置后无需改 .env 重启；留空则回落到环境变量 VOICE_GW_URL/VOICE_GW_SECRET。
	KeySiteCallVoiceGWURL    = "site.callVoiceGwUrl"
	KeySiteCallVoiceGWSecret = "site.callVoiceGwSecret"
	// TURN 兜底：网关不可用时使用的静态 TURN 地址与账号（与网关二选一）。
	KeySiteCallTurnURL  = "site.callTurnUrl"
	KeySiteCallTurnUser = "site.callTurnUser"
	KeySiteCallTurnPass = "site.callTurnPass"
	// 视频通话 SFU 的 WebSocket 地址（如 wss://video.modern-chat.top/websocket）；留空则视频仍走 P2P。
	KeySiteCallSfuURL = "site.callSfuUrl"
	// 端到端加密全局开关：默认开启；关闭后所有会话按明文收发，
	// 用户侧不再暴露开关，只有管理员/站长可在系统设置里控制。
	KeyE2EEEnabled = "e2ee.enabled"

	// 安全
	KeySecurityLoginMaxAttempts = "security.loginMaxAttempts"
	KeySecurityLoginLockMinutes = "security.loginLockMinutes"

	// 媒体域名白名单：允许客户端把消息里的这些域名 URL 解析成图片/视频/语音/音频。
	// 逗号/换行分隔，支持 *.example.com 通配子域；空数组表示不信任任何外部域名。
	KeySiteMediaDomains = "site.mediaDomains"

	// 聊天规则
	KeyChatMaxMessageLen   = "chat.maxMessageLength"
	KeyChatRecallMinutes   = "chat.recallMinutes"
	KeyChatMaxGroupMembers = "chat.maxGroupMembers"
	// 敏感词：换行分隔；文本消息命中即拒绝发送
	KeyChatBlockedWords = "chat.blockedWords"

	// 上传体积上限（MB）
	KeyUploadMaxImageMB = "upload.maxImageMB"
	KeyUploadMaxAudioMB = "upload.maxAudioMB"
	KeyUploadMaxFileMB  = "upload.maxFileMB"
	// 视频（MB）：手机短视频体积大，默认给 30
	KeyUploadMaxVideoMB = "upload.maxVideoMB"
	// 本地上传目录总配额（MB，0=不限制）
	KeyUploadMaxStorageMB = "upload.maxStorageMB"
)

var knownKeys = map[string]bool{
	KeyMailProvider: true, KeyMailAPIURL: true, KeyMailAPIKey: true,
	KeyMailSESSecretID: true, KeyMailSESSecretKey: true, KeyMailSESRegion: true,
	KeyMailSESTemplateID: true, KeyMailSESResetTemplateID: true,
	KeyMailSESNoticeTemplateID: true, KeyMailSESLoginTemplateID: true, KeyMailSESAnnounceTemplateID: true,
	KeySMTPHost: true, KeySMTPPort: true, KeySMTPUser: true, KeySMTPPass: true, KeySMTPFrom: true,
	KeyMailNoticeDedupMin: true, KeyMailDailyLimit: true, KeyMailIntervalSec: true,
	KeyRedisAddr: true, KeyRedisPass: true, KeyRedisDB: true,
	KeyStorageProvider: true, KeyStorageEndpoint: true, KeyStorageRegion: true, KeyStorageBucket: true,
	KeyStorageAccessKey: true, KeyStorageSecretKey: true, KeyStoragePublicBase: true,
	KeyStorageAllowRelayFallback: true,

	KeySiteName: true, KeySiteAllowRegister: true,
	KeySiteMaintenanceMode: true, KeySiteMaintenanceMsg: true, KeySiteRequireInviteCode: true,
	KeySiteRequireEmailVerify: true, KeySiteCallEnabled: true,
	KeySiteCallQuotaMinutes: true, KeySiteCallVideoQuotaMinutes: true, KeySiteCallForceRelay: true, KeySiteCallStunServers: true,
	KeySiteCallVoiceGWURL: true, KeySiteCallVoiceGWSecret: true,
	KeySiteCallTurnURL: true, KeySiteCallTurnUser: true, KeySiteCallTurnPass: true, KeySiteCallSfuURL: true,
	KeyE2EEEnabled:       true,
	KeySiteMediaDomains:  true,
	KeyChatMaxMessageLen: true, KeyChatRecallMinutes: true, KeyChatMaxGroupMembers: true,
	KeyChatBlockedWords: true,
	KeyUploadMaxImageMB: true, KeyUploadMaxAudioMB: true, KeyUploadMaxFileMB: true,
	KeyUploadMaxVideoMB:         true,
	KeyUploadMaxStorageMB:       true,
	KeySecurityLoginMaxAttempts: true, KeySecurityLoginLockMinutes: true,
}

// secretKeys 落库前加密、返回前端时脱敏。
var secretKeys = map[string]bool{
	KeyMailAPIKey:       true,
	KeyMailSESSecretKey: true,
	KeySMTPPass:         true,
	KeyRedisPass:        true,
	KeyStorageSecretKey: true,
	// 语音网关共享密钥与静态 TURN 密码同为敏感凭据，落库前加密。
	KeySiteCallVoiceGWSecret: true,
	KeySiteCallTurnPass:      true,
}

// IsSecretKey 判断是否敏感字段。
func IsSecretKey(key string) bool { return secretKeys[key] }

// IsKnownKey 判断是否允许后台写入。
func IsKnownKey(key string) bool { return knownKeys[key] }

// SettingStore 系统配置的读写。带进程内缓存，避免每次读配置都查库。
type SettingStore struct {
	db  *gorm.DB
	box *SecretBox

	mu    sync.RWMutex
	cache map[string]string // 解密后的明文缓存
	// rev 配置版本：Save/Invalidate 递增，供上层（如 /api/site 的 ETag 响应缓存）
	// 在配置变化时立即失效，而不是等 TTL 到期。
	rev atomic.Uint64
	// ops 解析后的业务规则缓存。
	//
	// Ops() 在每个请求里至少被调用 2 次（维护中间件 + handler 本身），
	// 每次都从 map 深拷贝再解析 ~20 个键（TrimSpace / strconv / 敏感词拆分）。
	// 配置很少变，这里缓存解析结果；Save/Invalidate 时置空重算。
	ops atomic.Pointer[Ops]
}

func NewSettingStore(db *gorm.DB, box *SecretBox) *SettingStore {
	return &SettingStore{db: db, box: box}
}

func (s *SettingStore) load() (map[string]string, error) {
	var rows []model.SystemSetting
	if err := s.db.Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		if r.Encrypted {
			plain, err := s.box.Open(r.Value)
			if err != nil {
				// 单个值解不开（多半是换过 JWT_SECRET）不应拖垮整站：
				// 跳过该键，让调用方回落到环境变量。
				continue
			}
			out[r.Key] = plain
			continue
		}
		out[r.Key] = r.Value
	}
	return out, nil
}

// All 返回解密后的全部配置（内部使用，不回前端）。
func (s *SettingStore) All() (map[string]string, error) {
	s.mu.RLock()
	if s.cache != nil {
		cp := make(map[string]string, len(s.cache))
		for k, v := range s.cache {
			cp[k] = v
		}
		s.mu.RUnlock()
		return cp, nil
	}
	s.mu.RUnlock()

	for attempt := 0; attempt < 2; attempt++ {
		revBefore := s.rev.Load()
		loaded, err := s.load()
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		// 加载期间若 Save/Invalidate 已推进版本，不能把旧快照写回缓存；重读一次。
		if s.rev.Load() != revBefore {
			s.mu.Unlock()
			continue
		}
		s.cache = loaded
		s.mu.Unlock()
		cp := make(map[string]string, len(loaded))
		for k, v := range loaded {
			cp[k] = v
		}
		return cp, nil
	}
	loaded, err := s.load()
	if err != nil {
		return nil, err
	}
	cp := make(map[string]string, len(loaded))
	for k, v := range loaded {
		cp[k] = v
	}
	return cp, nil
}

// Get 读单个配置，缺失返回空串。
func (s *SettingStore) Get(key string) string {
	all, err := s.All()
	if err != nil {
		return ""
	}
	return all[key]
}

// Save 写入配置。空字符串的敏感字段表示「不修改」，
// 避免前端不回显密码时把已存的密码清空。
func (s *SettingStore) Save(updates map[string]string, by uint) error {
	for key, val := range updates {
		if !IsKnownKey(key) {
			continue
		}
		if IsSecretKey(key) && val == "" {
			continue
		}
		stored := val
		if IsSecretKey(key) {
			enc, err := s.box.Seal(val)
			if err != nil {
				return err
			}
			stored = enc
		}
		row := model.SystemSetting{
			Key:       key,
			Value:     stored,
			Encrypted: IsSecretKey(key),
			UpdatedBy: by,
		}
		// upsert：按主键覆盖
		if err := s.db.Save(&row).Error; err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.cache = nil // 失效缓存，下次读取重新加载
	s.mu.Unlock()
	s.ops.Store(nil) // 解析结果一并失效，否则新配置要等进程重启才生效
	s.rev.Add(1)
	return nil
}

// Invalidate 丢弃缓存（例如外部直接改库后）。
func (s *SettingStore) Invalidate() {
	s.mu.Lock()
	s.cache = nil
	s.mu.Unlock()
	s.ops.Store(nil)
	s.rev.Add(1)
}

// Revision 当前配置版本。递增发生在 Save / Invalidate 之后，
// 上层缓存可用它做「配置变化立即失效」的判断。
func (s *SettingStore) Revision() uint64 {
	return s.rev.Load()
}

// Ops 可在后台调整的业务规则（站点 / 聊天 / 上传）。
//
// 与 SMTP/Redis/存储这类「改了要重启」的配置不同，这些是**即时生效**的：
// 读的是 SettingStore 的缓存，Save 时缓存失效，下一次请求就是新值。
type Ops struct {
	SiteName           string
	AllowRegister      bool
	MaintenanceMode    bool
	MaintenanceMessage string
	RequireInviteCode  bool
	// RequireEmailVerify 注册需邮箱验证（默认开）
	RequireEmailVerify bool
	// CallEnabled 语音/视频通话（默认开；关闭后 WS 信令拒绝发起）
	CallEnabled bool
	// CallQuotaMinutes 语音通话月度额度（分钟，0 表示不限制）。
	CallQuotaMinutes int
	// CallVideoQuotaMinutes 视频通话月度额度（分钟，0 表示不限制）。
	CallVideoQuotaMinutes int
	CallForceRelay        bool
	CallStunServers       []string
	// CallVoiceGWURL 语音凭据网关地址（签发 TURN 临时凭据）；空则用环境变量。
	CallVoiceGWURL string
	// CallVoiceGWSecret 网关共享密钥（HMAC-SHA256）；空则用环境变量。
	CallVoiceGWSecret string
	// CallTurnURL / CallTurnUser / CallTurnPass 静态 TURN 兜底配置。
	CallTurnURL  string
	CallTurnUser string
	CallTurnPass string
	// CallSfuURL 视频通话 SFU 的 WebSocket 地址；空则用环境变量 SFU_URL。
	CallSfuURL string
	// E2EEEnabled 端到端加密全局开关（默认开；关闭后全部会话按明文处理）
	E2EEEnabled bool
	// MediaDomains 媒体域名白名单（精确域名或 *.example.com 通配子域），空表示不信任外部域名。
	MediaDomains     []string
	MaxMessageLength int
	RecallMinutes    int
	MaxGroupMembers  int
	// BlockedWords 敏感词（已按行拆分、去空、去首尾空白）
	BlockedWords []string
	MaxImageMB   int
	MaxAudioMB   int
	MaxFileMB    int
	MaxVideoMB   int
	// MaxStorageMB 本地上传目录总配额（0=不限制）
	MaxStorageMB int
	// AllowRelayFallback 已配置对象存储时，直传失败是否允许服务器中转（默认关）
	AllowRelayFallback bool
	LoginMaxAttempts   int
	LoginLockMinutes   int
	// MailNoticeDedupMin 同一账号登录类通知的去重窗口（分钟，0=每次都发）
	MailNoticeDedupMin int
	// MailDailyLimit 单一邮箱 24 小时内发信上限（0=不限制）
	MailDailyLimit int
	// MailIntervalSec 同一「邮箱 + IP」两次发信的最小间隔（秒，0=不限制）
	MailIntervalSec int
}

// MailDailyWindow 日限额的统计窗口：固定 24 小时（配置项只调数量，不调窗口）。
const MailDailyWindow = 24 * time.Hour

// MailRestriction 一次发信被风控拦下的原因与解除时间。
type MailRestriction struct {
	// Until 什么时候恢复（提示里给用户看的就是它）
	Until time.Time
	// Reason daily = 日限额，interval = 发送间隔
	Reason string
}

// Message 用户可见的提示文案（与产品口径一致，不要各写一套）。
func (r MailRestriction) Message() string {
	return "您的邮件发送过于频繁，已限制发送邮件到：" + r.Until.Local().Format("2006-01-02 15:04") +
		"，如有问题联系管理员"
}

// CheckMailInterval 发送间隔：同一「邮箱 + IP」在 MailIntervalSec 内只放行一次。
// last 是该组合上一次发信时间（零值表示从未发过）。
func (o Ops) CheckMailInterval(last, now time.Time) *MailRestriction {
	if o.MailIntervalSec <= 0 || last.IsZero() {
		return nil
	}
	until := last.Add(time.Duration(o.MailIntervalSec) * time.Second)
	if now.Before(until) {
		return &MailRestriction{Until: until, Reason: "interval"}
	}
	return nil
}

// CheckMailDaily 日限额：24 小时内同一邮箱已发 count 封（limit 为上限）。
// first 是窗口内最早一封的时间——「限制到」= 它 + 24 小时，这样提示的是一个
// 会自然滚动的窗口，而不是每次尝试都把封锁时间往后推（那样等于永久封禁）。
func (o Ops) CheckMailDaily(count int64, first, now time.Time) *MailRestriction {
	if o.MailDailyLimit <= 0 || count < int64(o.MailDailyLimit) {
		return nil
	}
	until := first.Add(MailDailyWindow)
	if until.Before(now) {
		until = now.Add(MailDailyWindow)
	}
	return &MailRestriction{Until: until, Reason: "daily"}
}

// DefaultOps 缺省值。后台没配过任何一项时的行为，与改造前完全一致。
func DefaultOps() Ops {
	return Ops{
		SiteName:           "ModernChat",
		AllowRegister:      true,
		MaintenanceMode:    false,
		MaintenanceMessage: "站点正在维护，请稍后再试。",
		RequireInviteCode:  false,
		// 默认要求邮箱验证：站点的第一件事通常是配好 SMTP。
		// 首个账号（站长）在 Register 里豁免，不会把部署者锁在门外。
		RequireEmailVerify:    true,
		CallEnabled:           true,
		CallQuotaMinutes:      300,
		CallVideoQuotaMinutes: 60,
		CallForceRelay:        false,
		E2EEEnabled:           true,
		MaxMessageLength:      1000,
		RecallMinutes:         2,
		MaxGroupMembers:       200,
		MaxImageMB:            8,
		MaxAudioMB:            5,
		MaxFileMB:             20,
		MaxVideoMB:            30,
		// 默认禁止中转：配置了对象存储就必须直传，直传失败不能被静默回退。
		AllowRelayFallback: false,
		LoginMaxAttempts:   5,
		LoginLockMinutes:   15,
		// 发信风控默认值：登录类通知 5 分钟内只发一封、单邮箱每天 50 封、
		// 同一邮箱+IP 每 60 秒一封。
		MailNoticeDedupMin: 5,
		MailDailyLimit:     50,
		MailIntervalSec:    60,
	}
}

// Ops 读取业务规则。任何一项缺失或非法都回落到默认值，
// 不会因为后台存了个错值就把功能卡死。
//
// 返回值是结构体拷贝（与之前语义一致）；内部切片字段（敏感词）只读，
// 调用方不要原地修改。
func (s *SettingStore) Ops() Ops {
	if p := s.ops.Load(); p != nil {
		return *p
	}
	all, err := s.All()
	if err != nil {
		// DB 瞬时错误时不要把 DefaultOps() 缓存起来（否则故障恢复后仍长期用默认值）。
		return DefaultOps()
	}
	out := OpsFrom(all)
	s.ops.Store(&out)
	return out
}

// OpsFrom 把原始 KV 解析成 Ops（纯函数，便于单测）。
func OpsFrom(all map[string]string) Ops {
	def := DefaultOps()
	out := def

	if v := strings.TrimSpace(all[KeySiteName]); v != "" {
		// 站点名过长会撑坏标题栏与登录页，按 rune 截断
		if r := []rune(v); len(r) > 40 {
			v = string(r[:40])
		}
		out.SiteName = v
	}
	// 只有显式写 "false" 才算关闭注册：没配过 / 配了脏值都保持开放，
	// 避免一个手误把所有人都挡在门外
	switch strings.TrimSpace(all[KeySiteAllowRegister]) {
	case "false":
		out.AllowRegister = false
	case "true":
		out.AllowRegister = true
	}
	if strings.TrimSpace(all[KeySiteMaintenanceMode]) == "true" {
		out.MaintenanceMode = true
	}
	if v := strings.TrimSpace(all[KeySiteMaintenanceMsg]); v != "" {
		if r := []rune(v); len(r) > 200 {
			v = string(r[:200])
		}
		out.MaintenanceMessage = v
	}
	if strings.TrimSpace(all[KeySiteRequireInviteCode]) == "true" {
		out.RequireInviteCode = true
	}
	// 默认开：只有显式写 "false" 才关闭（与 AllowRegister 的「默认开」口径相反，
	// 因为这里的安全默认值是「要验证」，而不是「不验证」）
	if strings.TrimSpace(all[KeySiteRequireEmailVerify]) == "false" {
		out.RequireEmailVerify = false
	}
	// 默认开：只有显式写 "false" 才关闭（升级后不突然禁用现有通话）
	if strings.TrimSpace(all[KeySiteCallEnabled]) == "false" {
		out.CallEnabled = false
	}

	if v := strings.TrimSpace(all[KeySiteCallQuotaMinutes]); v != "" {
		// 0 也是有效值：表示语音通话不限制时长。
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			out.CallQuotaMinutes = n
		}
	}
	if v := strings.TrimSpace(all[KeySiteCallVideoQuotaMinutes]); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			out.CallVideoQuotaMinutes = n
		}
	}
	if strings.TrimSpace(all[KeySiteCallForceRelay]) == "true" {
		out.CallForceRelay = true
	}
	if v := strings.TrimSpace(all[KeySiteCallStunServers]); v != "" {
		for _, s := range strings.Split(v, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out.CallStunServers = append(out.CallStunServers, s)
			}
		}
	}
	out.CallVoiceGWURL = strings.TrimSpace(all[KeySiteCallVoiceGWURL])
	out.CallVoiceGWSecret = strings.TrimSpace(all[KeySiteCallVoiceGWSecret])
	out.CallTurnURL = strings.TrimSpace(all[KeySiteCallTurnURL])
	out.CallTurnUser = strings.TrimSpace(all[KeySiteCallTurnUser])
	out.CallTurnPass = strings.TrimSpace(all[KeySiteCallTurnPass])
	out.CallSfuURL = strings.TrimSpace(all[KeySiteCallSfuURL])
	// 默认开：只有显式写 "false" 才关闭端到端加密
	if strings.TrimSpace(all[KeyE2EEEnabled]) == "false" {
		out.E2EEEnabled = false
	}
	out.MediaDomains = splitMediaDomains(all[KeySiteMediaDomains])

	out.MaxMessageLength = clampInt(all[KeyChatMaxMessageLen], 100, 5000, def.MaxMessageLength)
	out.RecallMinutes = clampInt(all[KeyChatRecallMinutes], 0, 60, def.RecallMinutes)
	out.MaxGroupMembers = clampInt(all[KeyChatMaxGroupMembers], 2, 2000, def.MaxGroupMembers)
	out.BlockedWords = splitBlockedWords(all[KeyChatBlockedWords])
	out.MaxImageMB = clampInt(all[KeyUploadMaxImageMB], 1, 32, def.MaxImageMB)
	out.MaxAudioMB = clampInt(all[KeyUploadMaxAudioMB], 1, 32, def.MaxAudioMB)
	out.MaxFileMB = clampInt(all[KeyUploadMaxFileMB], 1, 200, def.MaxFileMB)
	out.MaxVideoMB = clampInt(all[KeyUploadMaxVideoMB], 1, 100, def.MaxVideoMB)
	// 0 = 不限制；其它值 1-102400（100 GB）
	if raw := strings.TrimSpace(all[KeyUploadMaxStorageMB]); raw == "0" || raw == "" {
		out.MaxStorageMB = 0
	} else {
		out.MaxStorageMB = clampInt(raw, 1, 102400, 0)
	}
	// 0 = 关闭账号锁定；其它值收敛到 2-20 次
	if raw := strings.TrimSpace(all[KeySecurityLoginMaxAttempts]); raw == "0" {
		out.LoginMaxAttempts = 0
	} else {
		out.LoginMaxAttempts = clampInt(raw, 2, 20, def.LoginMaxAttempts)
	}
	out.LoginLockMinutes = clampInt(all[KeySecurityLoginLockMinutes], 1, 1440, def.LoginLockMinutes)

	// 发信风控：0 = 关闭该项（与 LoginMaxAttempts 的 0=关闭 口径一致）
	out.MailNoticeDedupMin = clampZeroInt(all[KeyMailNoticeDedupMin], 1, 1440, def.MailNoticeDedupMin)
	out.MailDailyLimit = clampZeroInt(all[KeyMailDailyLimit], 1, 1000, def.MailDailyLimit)
	out.MailIntervalSec = clampZeroInt(all[KeyMailIntervalSec], 1, 3600, def.MailIntervalSec)

	// 默认关：只有显式写 "true" 才允许中转，没配过 / 脏值一律禁止。
	out.AllowRelayFallback = strings.EqualFold(strings.TrimSpace(all[KeyStorageAllowRelayFallback]), "true")
	return out
}

// clampZeroInt 与 clampInt 的区别：显式写 "0" 表示「关闭限制」，原样返回 0；
// 其余值收敛到 [min,max]，空/脏值回落 fallback。
func clampZeroInt(raw string, min, max, fallback int) int {
	raw = strings.TrimSpace(raw)
	if raw == "0" {
		return 0
	}
	return clampInt(raw, min, max, fallback)
}

// splitBlockedWords 把后台填写的多行敏感词拆成列表：去空行、去首尾空白，
// 单个词按 rune 截断到 50，最多保留 200 个（防止误粘贴超长文本拖慢每条消息的匹配）。
func splitBlockedWords(raw string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		w := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if w == "" {
			continue
		}
		if r := []rune(w); len(r) > 50 {
			w = string(r[:50])
		}
		out = append(out, w)
		if len(out) >= 200 {
			break
		}
	}
	return out
}

// splitMediaDomains 解析媒体域名白名单：逗号/换行分隔，去空白、小写化并去重。
// 拒绝空串、单独的 *、0.0.0.0 等会等同于放开全部外部域名的条目；非法条目直接丢弃。
func splitMediaDomains(raw string) []string {
	// 始终返回非 nil 空切片：前端/客户端按数组处理，nil 会序列化成 null。
	out := make([]string, 0, 8)
	seen := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSuffix(strings.TrimSpace(line), "\r")
		if line == "" {
			continue
		}
		for _, part := range strings.Split(line, ",") {
			dom := strings.ToLower(strings.TrimSpace(part))
			if dom == "" || dom == "*" || dom == "0.0.0.0" || strings.ContainsAny(dom, " /\t") {
				continue
			}
			// 仅接受 host 或 *.host 形态
			host := strings.TrimPrefix(dom, "*.")
			if host == "" || !strings.Contains(host, ".") {
				continue
			}
			if seen[dom] {
				continue
			}
			seen[dom] = true
			out = append(out, dom)
			if len(out) >= 200 {
				return out
			}
		}
	}
	return out
}

// clampInt 解析整数并收敛到 [min,max]；空串或非法值用 fallback。
func clampInt(raw string, min, max, fallback int) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	if n < min {
		return min
	}
	if n > max {
		return max
	}
	return n
}

// StorageSettings 对象存储的原始配置快照（不依赖 service 包，避免循环导入）。
// configured 表示 bucket 非空，即确实启用了对象存储。
type StorageSettings struct {
	Provider, Endpoint, Region, Bucket, AccessKey, SecretKey, PublicBase string
	Configured                                                           bool
}

func (s *SettingStore) StorageSettings() StorageSettings {
	all, err := s.All()
	if err != nil {
		return StorageSettings{}
	}
	out := StorageSettings{
		Provider:   strings.TrimSpace(all[KeyStorageProvider]),
		Endpoint:   strings.TrimSpace(all[KeyStorageEndpoint]),
		Region:     strings.TrimSpace(all[KeyStorageRegion]),
		Bucket:     strings.TrimSpace(all[KeyStorageBucket]),
		AccessKey:  strings.TrimSpace(all[KeyStorageAccessKey]),
		SecretKey:  all[KeyStorageSecretKey],
		PublicBase: strings.TrimSpace(all[KeyStoragePublicBase]),
	}
	out.Configured = out.Bucket != ""
	return out
}

// MailConfig 用库里的配置构造邮件发送配置。
// 第二个返回值表示库里是否真的配过（未配置时调用方保留环境变量配置）。
//
// Provider=api 只看 apiUrl/apiKey；Provider=ses 看 SecretId/SecretKey/发件人；
// Provider=smtp 沿用原 host/from 判断。
// logResetLink 由调用方传入：它只跟运行模式有关，不属于站长可改项。
func (s *SettingStore) MailConfig(logResetLink bool) (config.SMTPConfig, bool) {
	all, err := s.All()
	if err != nil {
		return config.SMTPConfig{}, false
	}
	provider := strings.TrimSpace(all[KeyMailProvider])
	if provider == "api" {
		apiURL := strings.TrimSpace(all[KeyMailAPIURL])
		apiKey := strings.TrimSpace(all[KeyMailAPIKey])
		if apiURL == "" || apiKey == "" {
			return config.SMTPConfig{}, false
		}
		return config.SMTPConfig{
			Provider: "api", APIURL: apiURL, APIKey: apiKey,
			From:         strings.TrimSpace(all[KeySMTPFrom]),
			LogResetLink: logResetLink,
		}, true
	}
	if provider == "ses" {
		secretID := strings.TrimSpace(all[KeyMailSESSecretID])
		secretKey := strings.TrimSpace(all[KeyMailSESSecretKey])
		from := strings.TrimSpace(all[KeySMTPFrom])
		if secretID == "" || secretKey == "" || from == "" {
			return config.SMTPConfig{}, false
		}
		return config.SMTPConfig{
			Provider: "ses", SESSecretID: secretID, SESSecretKey: secretKey, From: from,
			SESRegion:             strings.TrimSpace(all[KeyMailSESRegion]),
			SESTemplateID:         strings.TrimSpace(all[KeyMailSESTemplateID]),
			SESResetTemplateID:    strings.TrimSpace(all[KeyMailSESResetTemplateID]),
			SESNoticeTemplateID:   strings.TrimSpace(all[KeyMailSESNoticeTemplateID]),
			SESLoginTemplateID:    strings.TrimSpace(all[KeyMailSESLoginTemplateID]),
			SESAnnounceTemplateID: strings.TrimSpace(all[KeyMailSESAnnounceTemplateID]),
			LogResetLink:          logResetLink,
		}, true
	}
	host := all[KeySMTPHost]
	if host == "" {
		return config.SMTPConfig{}, false
	}
	port := all[KeySMTPPort]
	if port == "" {
		port = "465"
	}
	from := all[KeySMTPFrom]
	if from == "" {
		from = all[KeySMTPUser]
	}
	return config.SMTPConfig{
		Provider:     "smtp",
		Host:         host,
		Port:         port,
		User:         all[KeySMTPUser],
		Pass:         all[KeySMTPPass],
		From:         from,
		LogResetLink: logResetLink,
	}, true
}

// SMTPConfig 兼容旧调用点（router / admin_settings 里已有引用）。
func (s *SettingStore) SMTPConfig(logResetLink bool) (config.SMTPConfig, bool) {
	return s.MailConfig(logResetLink)
}
