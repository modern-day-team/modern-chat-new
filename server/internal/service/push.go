package service

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// ErrPushGone 端点已失效（浏览器卸载/清空站点数据），调用方应删除该订阅。
var ErrPushGone = errors.New("push subscription gone")

const (
	// pushTimeout 单次推送超时：webpush-go 默认用无超时的 http.Client，
	// 端点不响应时会永久占用 goroutine 与连接。
	pushTimeout = 10 * time.Second
	// pushMaxConcurrent 同时向浏览器推送服务的出站请求上限。
	// 大群群发时避免瞬间打出成百上千条外连、耗尽本机连接/文件描述符。
	pushMaxConcurrent = 16
)

// pushEndpointHosts 允许的 Web Push 服务域名。
// endpoint 由客户端提交，服务端会向它发起 POST；仅允许主流浏览器的推送网关，
// 避免被填成内网地址或任意域名（SSRF / 被当成探测代理）。
var pushEndpointHosts = []string{
	"fcm.googleapis.com",
	"android.googleapis.com",
	"push.services.mozilla.com",
	"notify.windows.com",
	"push.apple.com",
	"webpush.apple.com",
}

// ValidPushEndpoint 校验推送端点：必须 https、无 userinfo、域名属于已知推送网关。
func ValidPushEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range pushEndpointHosts {
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	return false
}

// PushService Web Push（VAPID）。未配置密钥时 Enabled=false，所有推送静默跳过。
type PushService struct {
	publicKey  string
	privateKey string
	subject    string
	client     *http.Client
	sem        chan struct{}
}

func NewPushService(publicKey, privateKey, subject string) *PushService {
	if subject == "" {
		subject = "mailto:admin@localhost"
	}
	return &PushService{
		publicKey:  publicKey,
		privateKey: privateKey,
		subject:    subject,
		client:     &http.Client{Timeout: pushTimeout},
		sem:        make(chan struct{}, pushMaxConcurrent),
	}
}

func (p *PushService) Enabled() bool { return p != nil && p.publicKey != "" && p.privateKey != "" }

// PublicKey 下发给前端用于 pushManager.subscribe。
func (p *PushService) PublicKey() string {
	if p == nil {
		return ""
	}
	return p.publicKey
}

// PushPreview 消息在浏览器通知里的预览文案：媒体消息给占位，文本截前 60 字符。
// WS 主链路与服务端插件宿主共用，避免两处文案漂移。
func PushPreview(content, msgType string) string {
	switch msgType {
	case "image":
		return "[图片]"
	case "audio":
		return "[语音]"
	case "sticker":
		return "[表情]"
	case "video":
		return "[视频]"
	case "chatcard":
		return "[聊天记录]"
	case "file":
		return "[文件]"
	}
	// 按 range 的字节下标取前 60 个 rune，避免把整段长正文转成 []rune 分配大切片。
	count := 0
	for i := range content {
		count++
		if count > 60 {
			return content[:i] + "…"
		}
	}
	return content
}

// Send 推送一条 JSON 消息；410/404 视为端点失效。
func (p *PushService) Send(sub *model.PushSubscription, payload any) error {
	if !p.Enabled() {
		return nil
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return p.SendBody(sub, body)
}

// SendBody 推送已序列化的 JSON 字节：多订阅扇出时调用方只 Marshal 一次，
// 避免同一 payload 在每个订阅上重复编码。
func (p *PushService) SendBody(sub *model.PushSubscription, body []byte) error {
	if !p.Enabled() {
		return nil
	}
	// 并发上限：满了就丢弃本次推送（消息已在库里，用户下次打开仍可见），
	// 不排队堆积 goroutine。
	select {
	case p.sem <- struct{}{}:
		defer func() { <-p.sem }()
	default:
		slog.Warn("web push concurrency limit reached, drop")
		return nil
	}
	resp, err := webpush.SendNotification(body, &webpush.Subscription{
		Endpoint: sub.Endpoint,
		Keys:     webpush.Keys{P256dh: sub.P256dh, Auth: sub.Auth},
	}, &webpush.Options{
		Subscriber:      p.subject,
		VAPIDPublicKey:  p.publicKey,
		VAPIDPrivateKey: p.privateKey,
		TTL:             3600,
		HTTPClient:      p.client,
	})
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode == 404 || resp.StatusCode == 410 {
		return ErrPushGone
	}
	if resp.StatusCode >= 300 {
		slog.Warn("web push rejected", "status", resp.StatusCode, "endpoint", sub.Endpoint)
	}
	return nil
}
