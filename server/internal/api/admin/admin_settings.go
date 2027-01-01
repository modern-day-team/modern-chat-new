package admin

import (
	"encoding/json"
	"fmt"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// ===== 系统设置（站长可改，落库覆盖环境变量）=====
//
// 设计要点：
//  1. 敏感字段（SMTP 密码 / Redis 密码 / 对象存储 SecretKey）**从不回显**，
//     只返回 hasXxx 表示"是否已设置"；提交时留空表示不修改。
//  2. SMTP 保存后立即热生效（Mailer 支持热更新）；Redis 配置在启动时构造限流器，
//     改完必须重启，接口会显式提示。
//  3. 对象存储（S3 兼容）在启动时按库内配置构造，保存后需重启才切换存储实现；
//     图片 / 语音上传会随新配置写入对象存储。

// sectionFields 记录请求 JSON 里实际出现的字段名，用于「字段级存在性感知」：
// 分区出现只代表「要改这一块」，客户端没提交的字段同样不能被清空成零值。
// nil 表示结构体是用字面量构造的（回显、内部调用、老测试），按「整块提交」处理。
type sectionFields map[string]bool

func (f sectionFields) has(key string) bool { return f == nil || f[key] }

// captureFields 解析出 JSON 对象的顶层键集合；对象本身非法时报错。
func captureFields(b []byte) (sectionFields, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	f := make(sectionFields, len(m))
	for k := range m {
		f[k] = true
	}
	return f, nil
}

type smtpSetting struct {
	// present 记录本次请求实际提交了哪些字段（json:"-" 不参与序列化）
	present sectionFields `json:"-"`
	// Provider smtp（默认，走 host/port/user/pass）、api（走 apiUrl/apiKey）或 ses（腾讯云 SES）。
	Provider string `json:"provider"`
	APIURL   string `json:"apiUrl"`
	// APIKey 仅用于提交；留空表示不修改
	APIKey    string `json:"apiKey,omitempty"`
	HasAPIKey bool   `json:"hasApiKey"`
	// 腾讯云 SES：SecretId 回显；SecretKey 只提交不回显。
	SESSecretID           string `json:"sesSecretId"`
	SESSecretKey          string `json:"sesSecretKey,omitempty"`
	HasSESSecretKey       bool   `json:"hasSesSecretKey"`
	SESRegion             string `json:"sesRegion"`
	SESTemplateID         string `json:"sesTemplateId"`
	SESResetTemplateID    string `json:"sesResetTemplateId"`
	SESNoticeTemplateID   string `json:"sesNoticeTemplateId"`
	SESLoginTemplateID    string `json:"sesLoginTemplateId"`
	SESAnnounceTemplateID string `json:"sesAnnounceTemplateId"`
	Host                  string `json:"host"`
	Port                  string `json:"port"`
	User                  string `json:"user"`
	From                  string `json:"from"`
	// Pass 仅用于提交；读取时为空 → omitempty 不出现在响应里
	Pass    string `json:"pass,omitempty"`
	HasPass bool   `json:"hasPass"`
}

// UnmarshalJSON 在正常解析的同时记下请求里出现了哪些字段，
// 使未提交的可选字段（如 SES 模板 ID）不会被当成「清空」写回库。
func (s *smtpSetting) UnmarshalJSON(b []byte) error {
	type alias smtpSetting
	var v alias
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	f, err := captureFields(b)
	if err != nil {
		return err
	}
	*s = smtpSetting(v)
	s.present = f
	return nil
}

type redisSetting struct {
	Addr string `json:"addr"`
	DB   string `json:"db"`
	Pass string `json:"pass,omitempty"`
	// HasPass 回显是否已设置密码
	HasPass bool `json:"hasPass"`
}

type storageSetting struct {
	// present 记录本次请求实际提交了哪些字段
	present      sectionFields `json:"-"`
	Provider     string        `json:"provider"`
	Endpoint     string        `json:"endpoint"`
	Region       string        `json:"region"`
	Bucket       string        `json:"bucket"`
	AccessKey    string        `json:"accessKey"`
	HasAccessKey bool          `json:"hasAccessKey"`
	SecretKey    string        `json:"secretKey,omitempty"`
	HasSecretKey bool          `json:"hasSecretKey"`
	// PublicBase 对外访问前缀（CDN 域名），留空按 endpoint/bucket 拼
	PublicBase string `json:"publicBase"`
}

// UnmarshalJSON 同 smtpSetting：记录字段级存在性，避免未提交字段被清空。
func (s *storageSetting) UnmarshalJSON(b []byte) error {
	type alias storageSetting
	var v alias
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	f, err := captureFields(b)
	if err != nil {
		return err
	}
	*s = storageSetting(v)
	s.present = f
	return nil
}

// siteSetting 站点信息：改了即时生效（前端拉 /api/site 拿）。
type siteSetting struct {
	Name               string `json:"name"`
	AllowRegister      bool   `json:"allowRegister"`
	MaintenanceMode    bool   `json:"maintenanceMode"`
	MaintenanceMessage string `json:"maintenanceMessage"`
	RequireInviteCode  bool   `json:"requireInviteCode"`
	// RequireEmailVerify 注册需邮箱验证（默认开；开启前必须配好 SMTP）
	RequireEmailVerify bool `json:"requireEmailVerify"`
	// CallEnabled 语音/视频通话（默认开；关闭后入口隐藏且信令拒绝）。
	// 用指针区分「未传」与「显式 false」：老前端整体 PUT 时不致误关通话。
	CallEnabled *bool `json:"callEnabled"`
	// CallForceRelay 是否强制语音通话全部走 TURN 中继（测试/受限网络用）。
	CallForceRelay *bool `json:"callForceRelay"`
	// CallStunServers 额外配置的 STUN 服务器（逗号分隔，可多台）。
	CallStunServers *string `json:"callStunServers"`
	// CallQuotaMinutes 普通用户每月可用语音通话分钟数（默认 300；0 表示不限制）。
	CallQuotaMinutes *int `json:"callQuotaMinutes"`
	// CallVideoQuotaMinutes 普通用户每月可用视频通话分钟数（默认 60；0 表示不限制）。
	CallVideoQuotaMinutes *int `json:"callVideoQuotaMinutes"`
	// CallVoiceGwUrl 语音凭据网关地址（签发 TURN 临时凭据）；留空则用环境变量。
	CallVoiceGwUrl string `json:"callVoiceGwUrl"`
	// CallVoiceGwSecret 网关共享密钥：只写不读（回显 hasCallVoiceGwSecret）。
	CallVoiceGwSecret string `json:"callVoiceGwSecret,omitempty"`
	// HasCallVoiceGwSecret 已配置网关密钥（供前端提示「留空表示不修改」）。
	HasCallVoiceGwSecret bool `json:"hasCallVoiceGwSecret"`
	// CallTurnUrl / CallTurnUser / CallTurnPass 静态 TURN 兜底（网关不可用时使用）。
	CallTurnUrl  string `json:"callTurnUrl"`
	CallTurnUser string `json:"callTurnUser"`
	CallTurnPass string `json:"callTurnPass,omitempty"`
	// HasCallTurnPass 已配置静态 TURN 密码（只写不读）。
	HasCallTurnPass bool `json:"hasCallTurnPass"`
	// CallSfuUrl 视频通话 SFU 的 WebSocket 地址（如 wss://video.modern-chat.top/websocket）；
	// 留空则用环境变量 SFU_URL，都为空时视频通话仍走 P2P。
	// 用指针：未传时保持原值，避免旧前端整体 PUT 时把已配置的 SFU 地址清空。
	CallSfuUrl *string `json:"callSfuUrl"`
	// E2EEEnabled 端到端加密全局开关（默认开；关闭后全部会话按明文收发）。
	// 同样用指针：未传时保持原值，避免旧前端整体 PUT 时误关加密。
	E2EEEnabled *bool `json:"e2eeEnabled"`
	// MediaDomains 媒体域名白名单（换行/逗号分隔，支持 *.example.com）。
	// 用指针：未传时保持原值，避免旧前端整体 PUT 时清空白名单。
	MediaDomains *string `json:"mediaDomains"`
}

// securitySetting 登录安全策略。
type securitySetting struct {
	LoginMaxAttempts int `json:"loginMaxAttempts"`
	LoginLockMinutes int `json:"loginLockMinutes"`
}

// chatSetting 聊天规则：服务端每次请求现读，无需重启。
type chatSetting struct {
	MaxMessageLength int `json:"maxMessageLength"`
	RecallMinutes    int `json:"recallMinutes"`
	MaxGroupMembers  int `json:"maxGroupMembers"`
	// BlockedWords 敏感词（换行分隔，原样存取）
	BlockedWords string `json:"blockedWords"`
}

// uploadSetting 上传体积上限（MB）。
type uploadSetting struct {
	MaxImageMB int `json:"maxImageMB"`
	MaxAudioMB int `json:"maxAudioMB"`
	MaxFileMB  int `json:"maxFileMB"`
	MaxVideoMB int `json:"maxVideoMB"`
	// MaxStorageMB 本地上传目录总配额（0=不限制）
	MaxStorageMB int `json:"maxStorageMB"`
}

// settingsPayload 与 settingsView 的区别是：各分区用指针表达「请求里是否出现」。
// 解码时缺失的分区为 nil，保存时就被跳过，不会把库里的旧值写成零值。
type settingsPayload struct {
	SMTP     *smtpSetting     `json:"smtp"`
	Redis    *redisSetting    `json:"redis"`
	Storage  *storageSetting  `json:"storage"`
	Site     *siteSetting     `json:"site"`
	Chat     *chatSetting     `json:"chat"`
	Upload   *uploadSetting   `json:"upload"`
	Security *securitySetting `json:"security"`
	// UploadRelayFallback 已配置对象存储时，允许直传失败后回落到服务器中转（指针：缺省不改动）
	UploadRelayFallback *bool `json:"uploadRelayFallback"`
}

type settingsView struct {
	SMTP     smtpSetting     `json:"smtp"`
	Redis    redisSetting    `json:"redis"`
	Storage  storageSetting  `json:"storage"`
	Site     siteSetting     `json:"site"`
	Chat     chatSetting     `json:"chat"`
	Upload   uploadSetting   `json:"upload"`
	Security securitySetting `json:"security"`
	// UploadRelayFallback 已配置对象存储时，允许直传失败后回落到服务器中转（默认关）
	UploadRelayFallback bool `json:"uploadRelayFallback"`
	// 生效状态
	SMTPEnabled    bool `json:"smtpEnabled"`
	RedisEnabled   bool `json:"redisEnabled"`
	StorageApplied bool `json:"storageApplied"`
	// Redis 限流器在启动时构造，改动需重启
	RedisNeedsRestart bool `json:"redisNeedsRestart"`
}

// GetSettings 读取系统设置（敏感项只给 hasXxx）。
func (h *AdminHandler) GetSettings(c *gin.Context) {
	all, err := h.settings.All()
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	view := settingsView{
		SMTP: smtpSetting{
			Provider:              all[store.KeyMailProvider],
			APIURL:                all[store.KeyMailAPIURL],
			HasAPIKey:             all[store.KeyMailAPIKey] != "",
			SESSecretID:           all[store.KeyMailSESSecretID],
			HasSESSecretKey:       all[store.KeyMailSESSecretKey] != "",
			SESRegion:             all[store.KeyMailSESRegion],
			SESTemplateID:         all[store.KeyMailSESTemplateID],
			SESResetTemplateID:    all[store.KeyMailSESResetTemplateID],
			SESNoticeTemplateID:   all[store.KeyMailSESNoticeTemplateID],
			SESLoginTemplateID:    all[store.KeyMailSESLoginTemplateID],
			SESAnnounceTemplateID: all[store.KeyMailSESAnnounceTemplateID],
			Host:                  all[store.KeySMTPHost],
			Port:                  all[store.KeySMTPPort],
			User:                  all[store.KeySMTPUser],
			From:                  all[store.KeySMTPFrom],
			HasPass:               all[store.KeySMTPPass] != "",
		},
		Redis: redisSetting{
			Addr:    all[store.KeyRedisAddr],
			DB:      all[store.KeyRedisDB],
			HasPass: all[store.KeyRedisPass] != "",
		},
		Storage: storageSetting{
			Provider: all[store.KeyStorageProvider],
			Endpoint: all[store.KeyStorageEndpoint],
			Region:   all[store.KeyStorageRegion],
			Bucket:   all[store.KeyStorageBucket],
			// AccessKey 只是身份标识（能签名的是 SecretKey），与腾讯云 SES 的
			// SecretId 一样完整回显：掩码回显会被表单原样回传，导致 key 永远存不进去。
			AccessKey:    all[store.KeyStorageAccessKey],
			HasAccessKey: all[store.KeyStorageAccessKey] != "",
			HasSecretKey: all[store.KeyStorageSecretKey] != "",
			PublicBase:   all[store.KeyStoragePublicBase],
		},
		SMTPEnabled:  h.mailer.Config().Enabled(),
		RedisEnabled: all[store.KeyRedisAddr] != "",
		StorageApplied: storageConfigured(all[store.KeyStorageProvider], all[store.KeyStorageEndpoint],
			all[store.KeyStorageRegion], all[store.KeyStorageBucket], all[store.KeyStorageAccessKey], all[store.KeyStorageSecretKey]),
		RedisNeedsRestart: true,
	}

	// 站点 / 聊天 / 上传：走 Ops() 拿到的是「填过就是填的值，没填就是默认值」，
	// 所以表单永远显示当前真实生效的数值，而不是空。
	ops := h.settings.Ops()
	stunJoined := strings.Join(ops.CallStunServers, ",")
	mediaDomainsJoined := strings.Join(ops.MediaDomains, "\n")
	view.Site = siteSetting{
		Name:                  ops.SiteName,
		AllowRegister:         ops.AllowRegister,
		MaintenanceMode:       ops.MaintenanceMode,
		MaintenanceMessage:    ops.MaintenanceMessage,
		RequireInviteCode:     ops.RequireInviteCode,
		RequireEmailVerify:    ops.RequireEmailVerify,
		CallEnabled:           &ops.CallEnabled,
		CallForceRelay:        &ops.CallForceRelay,
		CallStunServers:       &stunJoined,
		CallQuotaMinutes:      &ops.CallQuotaMinutes,
		CallVideoQuotaMinutes: &ops.CallVideoQuotaMinutes,
		CallVoiceGwUrl:        ops.CallVoiceGWURL,
		HasCallVoiceGwSecret:  ops.CallVoiceGWSecret != "",
		CallTurnUrl:           ops.CallTurnURL,
		CallTurnUser:          ops.CallTurnUser,
		HasCallTurnPass:       ops.CallTurnPass != "",
		CallSfuUrl:            &ops.CallSfuURL,
		E2EEEnabled:           &ops.E2EEEnabled,
		MediaDomains:          &mediaDomainsJoined,
	}
	view.Security = securitySetting{
		LoginMaxAttempts: ops.LoginMaxAttempts,
		LoginLockMinutes: ops.LoginLockMinutes,
	}
	view.Chat = chatSetting{
		MaxMessageLength: ops.MaxMessageLength,
		RecallMinutes:    ops.RecallMinutes,
		MaxGroupMembers:  ops.MaxGroupMembers,
		BlockedWords:     strings.Join(ops.BlockedWords, "\n"),
	}
	view.Upload = uploadSetting{
		MaxImageMB:   ops.MaxImageMB,
		MaxAudioMB:   ops.MaxAudioMB,
		MaxFileMB:    ops.MaxFileMB,
		MaxVideoMB:   ops.MaxVideoMB,
		MaxStorageMB: ops.MaxStorageMB,
	}
	// 直传失败是否允许回落到服务器中转：后台开关，默认关（配了对象存储就必须直传）
	view.UploadRelayFallback = ops.AllowRelayFallback
	c.JSON(http.StatusOK, view)
}

// SaveSettings 保存系统设置并让 SMTP 立即生效。
//
// settingsPayload 的各分区是指针：只有请求体里实际出现的分区才会被写入。
// 这样老前端、脚本或只改某一分区的请求不会把其它分区写成零值
// （历史事故：只保存站点设置时把 storage.publicBase 等旧值清空）。
func (h *AdminHandler) SaveSettings(c *gin.Context) {
	var req settingsPayload
	if !httpx.Bind(c, &req) {
		return
	}

	// 校验：只在分区出现时进行；缺失分区表示「不修改」。
	if req.SMTP != nil {
		if p := strings.TrimSpace(req.SMTP.Port); p != "" && !isAllDigits(p) {
			httpx.Fail(c, http.StatusBadRequest, "SMTP 端口必须是数字")
			return
		}
		if msg := httpx.ValidateEmail(strings.TrimSpace(req.SMTP.From)); msg != "" {
			httpx.Fail(c, http.StatusBadRequest, "发件人"+msg)
			return
		}
		if p := strings.TrimSpace(req.SMTP.Provider); p != "" && p != "smtp" && p != "api" && p != "ses" {
			httpx.Fail(c, http.StatusBadRequest, "邮件服务商仅支持 smtp、api 或 ses")
			return
		}
	}
	if req.Redis != nil {
		if db := strings.TrimSpace(req.Redis.DB); db != "" && !isAllDigits(db) {
			httpx.Fail(c, http.StatusBadRequest, "Redis DB 必须是数字")
			return
		}
	}
	// 新增字段兼容：老版本前端/脚本不带 maxVideoMB（零值）时回落默认值，
	// 而不是被区间校验拒成 400。仅在本分区出现时处理。
	if req.Upload != nil && req.Upload.MaxVideoMB == 0 {
		req.Upload.MaxVideoMB = store.DefaultOps().MaxVideoMB
	}

	// 站点 / 聊天 / 上传：越界直接拒，而不是静默收敛。
	if req.Site != nil {
		if n := len([]rune(strings.TrimSpace(req.Site.Name))); n > 40 {
			httpx.Fail(c, http.StatusBadRequest, "站点名称最多 40 个字符")
			return
		}
		if n := len([]rune(strings.TrimSpace(req.Site.MaintenanceMessage))); n > 200 {
			httpx.Fail(c, http.StatusBadRequest, "维护提示最多 200 个字符")
			return
		}
		// 邮箱验证依赖邮件服务：没配好就开启，注册页会卡在「收不到验证码」。
		if req.Site.RequireEmailVerify {
			// 密钥类字段不回显：站长只改其它项时密钥提交为空，需同时参考库里已保存的配置。
			_, savedReady := h.settings.MailConfig(h.cfg.SMTP.LogResetLink)
			var provider, host, apiURL, apiKey, sesID, sesKey, from string
			if req.SMTP != nil {
				provider = strings.TrimSpace(req.SMTP.Provider)
				host = strings.TrimSpace(req.SMTP.Host)
				apiURL = strings.TrimSpace(req.SMTP.APIURL)
				apiKey = strings.TrimSpace(req.SMTP.APIKey)
				sesID = strings.TrimSpace(req.SMTP.SESSecretID)
				sesKey = strings.TrimSpace(req.SMTP.SESSecretKey)
				from = strings.TrimSpace(req.SMTP.From)
			}
			ready := h.mailer.Ready() || savedReady || host != "" ||
				(provider == "api" && apiURL != "" && apiKey != "") ||
				(provider == "ses" && sesID != "" && sesKey != "" && from != "")
			if !ready {
				httpx.Fail(c, http.StatusBadRequest, "开启注册邮箱验证前请先配置邮件服务（SMTP / API / 腾讯云 SES）")
				return
			}
		}
	}
	if req.Security != nil {
		if v := req.Security.LoginMaxAttempts; v != 0 && (v < 2 || v > 20) {
			httpx.Fail(c, http.StatusBadRequest, "登录失败次数阈值需为 0（关闭）或 2-20")
			return
		}
		if v := req.Security.LoginLockMinutes; v < 1 || v > 1440 {
			httpx.Fail(c, http.StatusBadRequest, "锁定时长需为 1-1440 分钟")
			return
		}
	}
	if req.Chat != nil {
		// 敏感词按行分隔；限制总长度，避免误粘贴超长文本拖慢每条消息的匹配。
		if n := len([]rune(strings.TrimSpace(req.Chat.BlockedWords))); n > 2000 {
			httpx.Fail(c, http.StatusBadRequest, "敏感词总长度最多 2000 个字符")
			return
		}
		checks := []struct {
			label string
			v     int
			min   int
			max   int
		}{
			{"单条消息长度", req.Chat.MaxMessageLength, 100, 5000},
			{"撤回时限（分钟）", req.Chat.RecallMinutes, 0, 60},
			{"群成员上限", req.Chat.MaxGroupMembers, 2, 2000},
		}
		for _, ck := range checks {
			if ck.v < ck.min || ck.v > ck.max {
				httpx.Fail(c, http.StatusBadRequest,
					fmt.Sprintf("%s需为 %d-%d", ck.label, ck.min, ck.max))
				return
			}
		}
	}
	if req.Upload != nil {
		checks := []struct {
			label string
			v     int
			min   int
			max   int
		}{
			{"图片大小上限（MB）", req.Upload.MaxImageMB, 1, 32},
			{"语音大小上限（MB）", req.Upload.MaxAudioMB, 1, 32},
			{"群文件大小上限（MB）", req.Upload.MaxFileMB, 1, 200},
			{"视频大小上限（MB）", req.Upload.MaxVideoMB, 1, 100},
		}
		for _, ck := range checks {
			if ck.v < ck.min || ck.v > ck.max {
				httpx.Fail(c, http.StatusBadRequest,
					fmt.Sprintf("%s需为 %d-%d", ck.label, ck.min, ck.max))
				return
			}
		}
		if v := req.Upload.MaxStorageMB; v < 0 || v > 102400 {
			httpx.Fail(c, http.StatusBadRequest, "存储配额需为 0（不限制）或 1-102400 MB")
			return
		}
	}
	// 存储服务商 ID 白名单：拒绝任意值（避免把错拼的字符串存进去，下次启动静默走错通道）。
	if req.Storage != nil {
		if p := strings.TrimSpace(req.Storage.Provider); p != "" && !validStorageProvider(p) {
			httpx.Fail(c, http.StatusBadRequest, "对象存储服务商不在支持列表中")
			return
		}
	}
	// 语音网关地址必须是 http(s):// 开头的绝对地址：填成裸主机名/错别字（如 "xmh"）时
	// voicegw 会拼出无协议头的 URL，每次签发都失败，强制中继直接连不上。
	// 只校验「本次改动」的值：库里已有的旧脏值不应把其它设置的保存也一起拦死。
	if req.Site != nil {
		gwURL := strings.TrimSpace(req.Site.CallVoiceGwUrl)
		stored := ""
		if h.settings != nil {
			stored = strings.TrimSpace(h.settings.Ops().CallVoiceGWURL)
		}
		if gwURL != "" && gwURL != stored && !validHTTPURL(gwURL) {
			httpx.Fail(c, http.StatusBadRequest, "语音网关地址需以 http:// 或 https:// 开头，例如 http://host:8099")
			return
		}
		// 视频 SFU 地址必须是 ws:// 或 wss:// 的 WebSocket 地址（浏览器 new WebSocket 只接受这两种协议）。
		// 指针判空：未传时跳过校验（保持原值），避免旧前端整体 PUT 误报格式错误。
		if req.Site.CallSfuUrl != nil {
			sfuURL := strings.TrimSpace(*req.Site.CallSfuUrl)
			sfuStored := ""
			if h.settings != nil {
				sfuStored = strings.TrimSpace(h.settings.Ops().CallSfuURL)
			}
			if sfuURL != "" && sfuURL != sfuStored && !validWSURL(sfuURL) {
				httpx.Fail(c, http.StatusBadRequest, "视频 SFU 地址需以 ws:// 或 wss:// 开头，例如 wss://video.example.com/websocket")
				return
			}
		}
	}

	updates := collectSettingsUpdates(req)
	if err := h.settings.Save(updates, middleware.UserFrom(c).ID); err != nil {
		httpx.Internal(c, err)
		return
	}

	// SMTP 热生效
	h.reloadSMTP()

	h.audit(c, "save_settings", "system", 0, "系统设置", describeSettings(req))
	slog.Warn("system settings saved", "by", middleware.UserFrom(c).ID, "sections", len(updates))

	redisNeedsRestart := req.Redis != nil && strings.TrimSpace(req.Redis.Addr) != ""
	// 对象存储实例在进程启动时构造，保存新配置后必须重启服务才生效。
	// 不提示的话，站长会看到「已生效」却仍在上传本地磁盘，误以为配置没保存。
	storageNeedsRestart := req.Storage != nil
	// 「已生效」必须四项齐全（endpoint/bucket/AK/SK）：缺任一凭证时
	// service.NewStorage 会回退本地磁盘，页面却显示云存储已生效，会误导排查。
	storageApplied := storageConfigured(h.settings.Get(store.KeyStorageProvider), h.settings.Get(store.KeyStorageEndpoint),
		h.settings.Get(store.KeyStorageRegion), h.settings.Get(store.KeyStorageBucket),
		h.settings.Get(store.KeyStorageAccessKey), h.settings.Get(store.KeyStorageSecretKey))
	c.JSON(http.StatusOK, gin.H{
		"ok":                  true,
		"redisNeedsRestart":   redisNeedsRestart,
		"storageNeedsRestart": storageNeedsRestart,
		"storageApplied":      storageApplied,
	})
}

// collectSettingsUpdates 把请求中出现的分区转成待写库的键值对。
// 只包含实际出现的分区，缺失的分区不产生任何键，因此不会覆盖旧配置。
// SMTP / 对象存储两块进一步做字段级存在性判断：分区里没提交的字段也不写，
// 避免「只渲染了 SMTP 的表单顺手把 SES 模板 ID 清空」这类更深一层的数据丢失。
// 显式提交空字符串仍会写入（允许清空 CDN 前缀等非敏感项）；
// 敏感字段的空串由 SettingStore.Save 统一跳过。
func collectSettingsUpdates(req settingsPayload) map[string]string {
	updates := make(map[string]string, 48)
	if s := req.SMTP; s != nil {
		if s.present.has("provider") {
			updates[store.KeyMailProvider] = strings.TrimSpace(s.Provider)
		}
		if s.present.has("apiUrl") {
			updates[store.KeyMailAPIURL] = strings.TrimSpace(s.APIURL)
		}
		if s.present.has("apiKey") {
			updates[store.KeyMailAPIKey] = s.APIKey
		}
		if s.present.has("sesSecretId") {
			updates[store.KeyMailSESSecretID] = strings.TrimSpace(s.SESSecretID)
		}
		if s.present.has("sesSecretKey") {
			updates[store.KeyMailSESSecretKey] = s.SESSecretKey
		}
		if s.present.has("sesRegion") {
			updates[store.KeyMailSESRegion] = strings.TrimSpace(s.SESRegion)
		}
		if s.present.has("sesTemplateId") {
			updates[store.KeyMailSESTemplateID] = strings.TrimSpace(s.SESTemplateID)
		}
		if s.present.has("sesResetTemplateId") {
			updates[store.KeyMailSESResetTemplateID] = strings.TrimSpace(s.SESResetTemplateID)
		}
		if s.present.has("sesNoticeTemplateId") {
			updates[store.KeyMailSESNoticeTemplateID] = strings.TrimSpace(s.SESNoticeTemplateID)
		}
		if s.present.has("sesLoginTemplateId") {
			updates[store.KeyMailSESLoginTemplateID] = strings.TrimSpace(s.SESLoginTemplateID)
		}
		if s.present.has("sesAnnounceTemplateId") {
			updates[store.KeyMailSESAnnounceTemplateID] = strings.TrimSpace(s.SESAnnounceTemplateID)
		}
		if s.present.has("host") {
			updates[store.KeySMTPHost] = strings.TrimSpace(s.Host)
		}
		if s.present.has("port") {
			updates[store.KeySMTPPort] = strings.TrimSpace(s.Port)
		}
		if s.present.has("user") {
			updates[store.KeySMTPUser] = strings.TrimSpace(s.User)
		}
		if s.present.has("from") {
			updates[store.KeySMTPFrom] = strings.TrimSpace(s.From)
		}
		if s.present.has("pass") {
			updates[store.KeySMTPPass] = s.Pass
		}
	}
	if s := req.Redis; s != nil {
		updates[store.KeyRedisAddr] = strings.TrimSpace(s.Addr)
		updates[store.KeyRedisDB] = strings.TrimSpace(s.DB)
		updates[store.KeyRedisPass] = s.Pass
	}
	if s := req.Storage; s != nil {
		if s.present.has("provider") {
			updates[store.KeyStorageProvider] = strings.TrimSpace(s.Provider)
		}
		if s.present.has("endpoint") {
			updates[store.KeyStorageEndpoint] = strings.TrimSpace(s.Endpoint)
		}
		if s.present.has("region") {
			updates[store.KeyStorageRegion] = strings.TrimSpace(s.Region)
		}
		if s.present.has("bucket") {
			updates[store.KeyStorageBucket] = strings.TrimSpace(s.Bucket)
		}
		if s.present.has("accessKey") {
			v := strings.TrimSpace(s.AccessKey)
			// AccessKey 完整回显，留空表示「不改」。
			// 兼容老版本残留的掩码值（****abcd）：那是掩码不是真实 key，直接丢弃，
			// 否则会覆盖库里的真实 AccessKey。
			if strings.HasPrefix(v, "****") {
				v = ""
			}
			if v != "" {
				updates[store.KeyStorageAccessKey] = v
			}
		}
		if s.present.has("secretKey") {
			// SecretKey 只写不读：留空表示「不改」（store 层也会跳过空值，不会清空已存密钥）。
			if v := strings.TrimSpace(s.SecretKey); v != "" {
				updates[store.KeyStorageSecretKey] = v
			}
		}
		if s.present.has("publicBase") {
			updates[store.KeyStoragePublicBase] = strings.TrimSpace(s.PublicBase)
		}
	}
	if s := req.Site; s != nil {
		updates[store.KeySiteName] = strings.TrimSpace(s.Name)
		updates[store.KeySiteAllowRegister] = strconv.FormatBool(s.AllowRegister)
		updates[store.KeySiteMaintenanceMode] = strconv.FormatBool(s.MaintenanceMode)
		updates[store.KeySiteMaintenanceMsg] = strings.TrimSpace(s.MaintenanceMessage)
		updates[store.KeySiteRequireInviteCode] = strconv.FormatBool(s.RequireInviteCode)
		updates[store.KeySiteRequireEmailVerify] = strconv.FormatBool(s.RequireEmailVerify)
		// callEnabled 用指针接收：未传时保持原值，避免老前端整体 PUT 时误关通话。
		if s.CallEnabled != nil {
			updates[store.KeySiteCallEnabled] = strconv.FormatBool(*s.CallEnabled)
		}
		if s.CallForceRelay != nil {
			updates[store.KeySiteCallForceRelay] = strconv.FormatBool(*s.CallForceRelay)
		}
		if s.CallStunServers != nil {
			updates[store.KeySiteCallStunServers] = strings.TrimSpace(*s.CallStunServers)
		}
		// 0 是有效值（不限制时长），只在未传时保持原值。
		if s.CallQuotaMinutes != nil && *s.CallQuotaMinutes >= 0 {
			m := *s.CallQuotaMinutes
			if m > 100000 {
				m = 100000
			}
			updates[store.KeySiteCallQuotaMinutes] = strconv.Itoa(m)
		}
		if s.CallVideoQuotaMinutes != nil && *s.CallVideoQuotaMinutes >= 0 {
			m := *s.CallVideoQuotaMinutes
			if m > 100000 {
				m = 100000
			}
			updates[store.KeySiteCallVideoQuotaMinutes] = strconv.Itoa(m)
		}
		// 语音网关地址：留空表示清空（回落到环境变量）。格式校验在 SaveSettings 里做。
		updates[store.KeySiteCallVoiceGWURL] = strings.TrimSpace(s.CallVoiceGwUrl)
		// 密钥只写不读：留空表示「不修改」已存密钥。
		if v := strings.TrimSpace(s.CallVoiceGwSecret); v != "" {
			updates[store.KeySiteCallVoiceGWSecret] = v
		}
		// 静态 TURN 兜底：地址与账号留空表示清空；密码同样只写不读。
		updates[store.KeySiteCallTurnURL] = strings.TrimSpace(s.CallTurnUrl)
		updates[store.KeySiteCallTurnUser] = strings.TrimSpace(s.CallTurnUser)
		if v := strings.TrimSpace(s.CallTurnPass); v != "" {
			updates[store.KeySiteCallTurnPass] = v
		}
		// 视频 SFU 地址：未传保持原值；显式传空字符串表示清空（回落到环境变量 SFU_URL）。
		if s.CallSfuUrl != nil {
			updates[store.KeySiteCallSfuURL] = strings.TrimSpace(*s.CallSfuUrl)
		}
		// e2eeEnabled 同理：未传时保持原值，避免旧前端整体 PUT 时误关加密。
		if s.E2EEEnabled != nil {
			updates[store.KeyE2EEEnabled] = strconv.FormatBool(*s.E2EEEnabled)
		}
		// mediaDomains 同理：未传保持原值；显式传空字符串表示清空白名单。
		if s.MediaDomains != nil {
			updates[store.KeySiteMediaDomains] = strings.TrimSpace(*s.MediaDomains)
		}
	}
	if s := req.Security; s != nil {
		updates[store.KeySecurityLoginMaxAttempts] = strconv.Itoa(s.LoginMaxAttempts)
		updates[store.KeySecurityLoginLockMinutes] = strconv.Itoa(s.LoginLockMinutes)
	}
	// uploadRelayFallback 用指针接收：未传时保持原值，避免老前端整体 PUT 时误开中转。
	if req.UploadRelayFallback != nil {
		updates[store.KeyStorageAllowRelayFallback] = strconv.FormatBool(*req.UploadRelayFallback)
	}
	if s := req.Chat; s != nil {
		updates[store.KeyChatMaxMessageLen] = strconv.Itoa(s.MaxMessageLength)
		updates[store.KeyChatRecallMinutes] = strconv.Itoa(s.RecallMinutes)
		updates[store.KeyChatMaxGroupMembers] = strconv.Itoa(s.MaxGroupMembers)
		updates[store.KeyChatBlockedWords] = strings.TrimSpace(s.BlockedWords)
	}
	if s := req.Upload; s != nil {
		updates[store.KeyUploadMaxImageMB] = strconv.Itoa(s.MaxImageMB)
		updates[store.KeyUploadMaxAudioMB] = strconv.Itoa(s.MaxAudioMB)
		updates[store.KeyUploadMaxFileMB] = strconv.Itoa(s.MaxFileMB)
		updates[store.KeyUploadMaxVideoMB] = strconv.Itoa(s.MaxVideoMB)
		updates[store.KeyUploadMaxStorageMB] = strconv.Itoa(s.MaxStorageMB)
	}
	return updates
}

func validStorageProvider(id string) bool {
	for _, p := range service.S3Providers {
		if p.ID == id {
			return true
		}
	}
	return false
}

// StorageProviders 返回 S3 服务商预设（id / label / region / pathStyle）。
// 前端据此渲染下拉并在选择时自动填 endpoint/region 占位值。
func (h *AdminHandler) StorageProviders(c *gin.Context) {
	type providerView struct {
		ID               string `json:"id"`
		Label            string `json:"label"`
		DefaultRegion    string `json:"defaultRegion"`
		EndpointTemplate string `json:"endpointTemplate"`
		PathStyle        bool   `json:"pathStyle"`
	}
	out := make([]providerView, 0, len(service.S3Providers))
	for _, p := range service.S3Providers {
		out = append(out, providerView{
			ID: p.ID, Label: p.Label, DefaultRegion: p.DefaultRegion,
			EndpointTemplate: p.EndpointTemplate, PathStyle: p.PathStyle,
		})
	}
	c.JSON(http.StatusOK, gin.H{"providers": out})
}

// TestStorage 用当前保存的对象存储配置做只读连通性自检（HEAD Bucket）。
// 不复用运行中的 Storage 实例：后台可能刚保存了新配置还没重启，这里按
// 刚保存的值重建客户端探测，让站长在重启前就知道配置对不对。
func (h *AdminHandler) TestStorage(c *gin.Context) {
	ss := h.settings.StorageSettings()
	if !ss.Configured {
		httpx.Fail(c, http.StatusBadRequest, "尚未配置对象存储（bucket 为空）")
		return
	}
	region := service.ResolveRegion(ss.Provider, ss.Region)
	endpoint := service.ResolveEndpoint(ss.Provider, ss.Endpoint, region)
	if endpoint == "" || ss.AccessKey == "" || ss.SecretKey == "" {
		httpx.Fail(c, http.StatusBadRequest, "对象存储配置不完整：请填写可用的端点、AccessKey 与 SecretKey")
		return
	}
	cfg := service.StorageConfig{
		Kind: "s3", Provider: ss.Provider, Endpoint: endpoint, Region: region,
		Bucket: ss.Bucket, AccessKey: ss.AccessKey, SecretKey: ss.SecretKey,
		PublicBase: ss.PublicBase, PathStyle: service.FindS3Provider(ss.Provider).PathStyle,
	}
	s, err := service.NewStorage(cfg)
	if err != nil {
		slog.Warn("storage test init failed", "provider", ss.Provider, "err", err.Error())
		httpx.Fail(c, http.StatusBadRequest, "对象存储配置无效，请检查端点、Bucket 与密钥后重试")
		return
	}
	probe, ok := s.(interface{ Probe() error })
	if !ok {
		httpx.Fail(c, http.StatusBadRequest, "当前存储不支持连接自检")
		return
	}
	if err := probe.Probe(); err != nil {
		slog.Warn("storage test probe failed", "provider", ss.Provider, "err", err.Error())
		httpx.Fail(c, http.StatusBadRequest, "存储连通性测试失败，请检查配置或服务端日志")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "provider": ss.Provider, "endpoint": service.ResolveEndpoint(ss.Provider, ss.Endpoint, service.ResolveRegion(ss.Provider, ss.Region))})
}

// TestSMTP 用当前配置发一封测试邮件，返回具体失败原因（配错了要看得到）。
func (h *AdminHandler) TestSMTP(c *gin.Context) {
	var req struct {
		To string `json:"to"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	to := strings.TrimSpace(req.To)
	if msg := httpx.ValidateEmail(to); msg != "" {
		httpx.Fail(c, http.StatusBadRequest, "收件"+msg)
		return
	}
	if to == "" {
		httpx.Fail(c, http.StatusBadRequest, "请填写收件邮箱")
		return
	}

	h.reloadSMTP() // 确保用最新配置
	if err := h.mailer.SendTest(to); err != nil {
		slog.Warn("smtp test failed", "to", to, "err", err.Error())
		httpx.Fail(c, http.StatusBadRequest, fmt.Sprintf("发送失败：%s", err.Error()))
		return
	}
	h.audit(c, "test_smtp", "system", 0, "SMTP", "to="+to)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// storageConfigured 判断对象存储是否已具备生效条件：endpoint 允许留空由服务商模板
// （如 cos/aws/oss 的 EndpointTemplate + region）推导，不能只看手填字段。
func storageConfigured(provider, endpoint, region, bucket, accessKey, secretKey string) bool {
	resolved := service.ResolveEndpoint(provider, endpoint, service.ResolveRegion(provider, region))
	return resolved != "" && bucket != "" && accessKey != "" && secretKey != ""
}

// reloadSMTP 把库里的 SMTP 配置套到 Mailer；库里没配过（含被站长清空）时回落到环境变量。
// 注意不能直接 return：否则清空 SMTP 后 Mailer 仍保留旧配置，界面显示"已生效"却还在发信。
func (h *AdminHandler) reloadSMTP() {
	// 日志脱敏策略沿用启动配置（环境变量）
	cfg, ok := h.settings.SMTPConfig(h.cfg.SMTP.LogResetLink)
	if !ok {
		cfg = h.cfg.SMTP
	}
	h.mailer.SetConfig(cfg)
	h.mailer.SetSESConfig(service.MergeSESConfig(h.cfg.SES, cfg))
}

func describeSettings(req settingsPayload) string {
	parts := make([]string, 0, 3)
	if req.SMTP != nil {
		if req.SMTP.Host != "" {
			parts = append(parts, "smtp="+req.SMTP.Host)
		}
		if req.SMTP.Provider == "ses" {
			// 审计只记通道，不记 SecretId / SecretKey
			parts = append(parts, "mail=ses")
		}
	}
	if req.Redis != nil && req.Redis.Addr != "" {
		parts = append(parts, "redis="+req.Redis.Addr)
	}
	if req.Storage != nil && req.Storage.Endpoint != "" {
		parts = append(parts, "storage="+req.Storage.Endpoint)
	}
	if req.Site != nil && req.Site.CallEnabled != nil {
		parts = append(parts, "call="+strconv.FormatBool(*req.Site.CallEnabled))
	}
	if req.Site != nil && req.Site.E2EEEnabled != nil {
		parts = append(parts, "e2ee="+strconv.FormatBool(*req.Site.E2EEEnabled))
	}
	return strings.Join(parts, " ")
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// validHTTPURL 判断是否为带主机名的 http/https 绝对地址。
// 用于语音网关地址：填成裸主机名（如 "xmh"）时 voicegw 会拼出无协议头的 URL，
// 每次签发都报 unsupported protocol scheme，强制中继因此永远连不上。
func validHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// validWSURL 判断是否为浏览器 new WebSocket 可用的地址：只接受 ws:// 与 wss://。
// http(s):// 会被浏览器直接抛异常（"URL scheme must be 'ws' or 'wss'"）。
func validWSURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "ws" || u.Scheme == "wss") && u.Host != ""
}
