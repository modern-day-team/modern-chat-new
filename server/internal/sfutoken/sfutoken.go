// Package sfutoken 为视频通话 SFU 签发短期房间令牌并校验。
//
// SFU 是共享实例：若客户端只凭站点配置的静态 ws 地址直连，所有并发通话会进入
// 同一个房间、互相收到媒体。因此主服务器在通话建立时用 JWT_SECRET 签发一枚绑定
// callId 的 HMAC 令牌（room = callId），客户端连接时以 ?token= 携带；SFU 服务端用
// 同一密钥校验后按 room 隔离媒体。令牌只在本次通话有效，匿名/过期/篡改一律拒绝。
package sfutoken

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// DefaultTTL 令牌默认有效期：覆盖握手与中途重连，远小于一次通话的典型时长。
const DefaultTTL = 10 * time.Minute

// Claims 是令牌载荷：room 即通话的 callId。
type Claims struct {
	Room string `json:"room"`
	UID  uint   `json:"uid"`
	Exp  int64  `json:"exp"`
}

var (
	// ErrMalformed 令牌格式不合法。
	ErrMalformed = errors.New("sfutoken: malformed token")
	// ErrBadSignature 签名不匹配（篡改或密钥不一致）。
	ErrBadSignature = errors.New("sfutoken: bad signature")
	// ErrExpired 令牌已过期。
	ErrExpired = errors.New("sfutoken: expired")
)

func sign(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Sign 为一次通话签发令牌。room 必须非空（callId）。
func Sign(secret, room string, uid uint, ttl time.Duration) (string, error) {
	if secret == "" {
		return "", errors.New("sfutoken: secret not configured")
	}
	if room == "" {
		return "", errors.New("sfutoken: room required")
	}
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	payload, err := json.Marshal(Claims{Room: room, UID: uid, Exp: time.Now().Add(ttl).Unix()})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding.EncodeToString(payload)
	return enc + "." + sign(secret, payload), nil
}

// Verify 校验令牌并返回载荷。签名先于过期判断，避免无签名令牌探测。
func Verify(secret, token string) (*Claims, error) {
	if secret == "" {
		return nil, errors.New("sfutoken: secret not configured")
	}
	enc, sig, ok := strings.Cut(strings.TrimSpace(token), ".")
	if !ok || enc == "" || sig == "" {
		return nil, ErrMalformed
	}
	payload, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		return nil, ErrMalformed
	}
	if !hmac.Equal([]byte(sig), []byte(sign(secret, payload))) {
		return nil, ErrBadSignature
	}
	var c Claims
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, ErrMalformed
	}
	if c.Room == "" {
		return nil, ErrMalformed
	}
	if c.Exp <= time.Now().Unix() {
		return nil, ErrExpired
	}
	return &c, nil
}

// RoomURL 把令牌拼到 SFU 的 WebSocket 地址上（保留原有查询参数）。
func RoomURL(baseURL, token string) string {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" || token == "" {
		return baseURL
	}
	sep := "?"
	if strings.Contains(baseURL, "?") {
		sep = "&"
	}
	return fmt.Sprintf("%s%stoken=%s", baseURL, sep, token)
}
