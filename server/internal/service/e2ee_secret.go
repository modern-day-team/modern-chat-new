package service

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"

	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// E2EEEscrow 保存会话主密钥（CK）的服务端托管副本（方案 A）。
//
// 托管的目的：成员登录后直接从服务端取回会话密钥，不再要求口令身份与成员间
// 逐个封装分发；管理后台凭同一份 CK 解密群消息用于审查。
// 代价是服务端（管理员）具备解密能力——这是「管理面板可解密」的必要前提。
type E2EEEscrow struct {
	master     string
	masterRaw  string
	jwtSecret  string
	convSecret *store.E2EEStore
	settings   *store.SettingStore

	// 主密钥与 AEAD 只解析/构造一次：每页消息解密与每次成员取钥都会用到，
	// 避免重复解码 base64/hex、HMAC 派生与 AES 密钥扩展。
	masterOnce   sync.Once
	masterCached []byte
	masterErr    error
	aeadOnce     sync.Once
	aeadCached   cipher.AEAD
	aeadErr      error
}

// NewE2EEEscrow 构造托管器。convSecret 为会话密钥存储（nil 时只做加解密）；
// settings 为全局设置（nil 时视为开启加密）；masterKey 为 E2EE_MASTER_KEY
// （可为空，此时由 jwtSecret 派生）。
func NewE2EEEscrow(convSecret *store.E2EEStore, settings *store.SettingStore, masterKey, jwtSecret string) *E2EEEscrow {
	return &E2EEEscrow{convSecret: convSecret, settings: settings, masterRaw: masterKey, jwtSecret: jwtSecret}
}

// GlobalEnabled 管理端全局开关 e2ee.enabled（默认开启）。
func (e *E2EEEscrow) GlobalEnabled() bool {
	if e == nil || e.settings == nil {
		return true
	}
	return e.settings.Ops().E2EEEnabled
}

// masterKey 返回 32 字节主密钥：优先环境变量 E2EE_MASTER_KEY（base64 或 hex），
// 否则由 JWT_SECRET 经 HMAC 派生（标签 mc-e2ee-master）。
func (e *E2EEEscrow) masterKey() ([]byte, error) {
	e.masterOnce.Do(func() {
		e.masterCached, e.masterErr = e.resolveMasterKey()
	})
	return e.masterCached, e.masterErr
}

// aead 返回用主密钥构造的 AES-256-GCM（进程内缓存）。
func (e *E2EEEscrow) aead() (cipher.AEAD, error) {
	e.aeadOnce.Do(func() {
		key, err := e.masterKey()
		if err != nil {
			e.aeadErr = err
			return
		}
		e.aeadCached, e.aeadErr = newGCM(key)
	})
	return e.aeadCached, e.aeadErr
}

func (e *E2EEEscrow) resolveMasterKey() ([]byte, error) {
	if e.master != "" {
		return decodeMasterKey(e.master)
	}
	if raw := strings.TrimSpace(e.masterRaw); raw != "" {
		return decodeMasterKey(raw)
	}
	secret := e.jwtSecret
	if secret == "" {
		return nil, errors.New("未配置 E2EE 主密钥（E2EE_MASTER_KEY / JWT_SECRET）")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("mc-e2ee-master"))
	return mac.Sum(nil), nil
}

// sealKey 包装会话密钥：base64(nonce12 || AES-256-GCM(master, ck))。
func (e *E2EEEscrow) sealKey(convID uint, ck []byte) (string, error) {
	aead, err := e.aead()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	aad := []byte("mc-escrow-ck|" + strconv.FormatUint(uint64(convID), 10))
	ct := aead.Seal(nil, nonce, ck, aad)
	out := append(nonce, ct...)
	return base64.RawStdEncoding.EncodeToString(out), nil
}

// openKey 解封会话密钥。
func (e *E2EEEscrow) openKey(convID uint, wrapped string) ([]byte, error) {
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(wrapped))
	if err != nil {
		return nil, err
	}
	aead, err := e.aead()
	if err != nil {
		return nil, err
	}
	nonceSize := aead.NonceSize()
	if len(raw) < nonceSize+16 {
		return nil, errors.New("会话密钥封装长度不足")
	}
	aad := []byte("mc-escrow-ck|" + strconv.FormatUint(uint64(convID), 10))
	ck, err := aead.Open(nil, raw[:nonceSize], raw[nonceSize:], aad)
	if err != nil {
		return nil, err
	}
	return ck, nil
}

// EnsureConvKey 返回会话的会话密钥（CK）：已托管则解封，否则随机生成 32 字节并托管。
func (e *E2EEEscrow) EnsureConvKey(convID uint) ([]byte, error) {
	if e == nil || e.convSecret == nil {
		return nil, errors.New("未初始化会话密钥存储")
	}
	if wrapped, ok, err := e.convSecret.GetConvSecret(convID); err != nil {
		return nil, err
	} else if ok && wrapped != "" {
		return e.openKey(convID, wrapped)
	}
	ck := make([]byte, 32)
	if _, err := rand.Read(ck); err != nil {
		return nil, err
	}
	wrapped, err := e.sealKey(convID, ck)
	if err != nil {
		return nil, err
	}
	// 只在缺失时写入并取回最终胜出的封装值：并发首次请求不会各自生成随机 CK
	// 再互相覆盖，避免先返回给调用方的 CK 与库中最终 CK 不一致导致消息无法解密。
	winner, err := e.convSecret.InsertConvSecretIfAbsent(convID, wrapped)
	if err != nil {
		return nil, err
	}
	if winner != "" && winner != wrapped {
		return e.openKey(convID, winner)
	}
	return ck, nil
}

// ConvKey 只读取已有托管密钥，不生成（管理端解密用：为缺失密钥的会话生成新 CK
// 不可能解开历史密文，只会制造一个无用的假密钥）。
func (e *E2EEEscrow) ConvKey(convID uint) ([]byte, bool, error) {
	if e == nil || e.convSecret == nil {
		return nil, false, nil
	}
	wrapped, ok, err := e.convSecret.GetConvSecret(convID)
	if err != nil || !ok || wrapped == "" {
		return nil, false, err
	}
	ck, err := e.openKey(convID, wrapped)
	if err != nil {
		return nil, false, err
	}
	return ck, true, nil
}

// DecryptContent 解密 enc1. 消息信封（格式：enc1. + base64url([1][nonce12][ct])，
// AAD = mc-e2ee|<convID>|<purpose>，purpose 依次尝试 msg / edit）。
func (e *E2EEEscrow) DecryptContent(convID uint, ck []byte, envelope string) (string, error) {
	if !strings.HasPrefix(envelope, "enc1.") {
		return "", errors.New("不是 E2EE 密文")
	}
	raw, err := base64.RawURLEncoding.DecodeString(envelope[len("enc1."):])
	if err != nil {
		return "", err
	}
	if len(raw) < 1+12+16 || raw[0] != 1 {
		return "", errors.New("加密信封格式无效")
	}
	aead, err := newGCM(ck)
	if err != nil {
		return "", err
	}
	nonce := raw[1:13]
	ct := raw[13:]
	for _, purpose := range []string{"msg", "edit"} {
		aad := []byte("mc-e2ee|" + strconv.FormatUint(uint64(convID), 10) + "|" + purpose)
		if pt, err := aead.Open(nil, nonce, ct, aad); err == nil {
			return string(pt), nil
		}
	}
	return "", errors.New("解密失败")
}

// DecryptMessageIfNeeded 管理端展示消息用：若 content 是 enc1. 密文，尝试用托管
// 会话密钥解密并替换；解密失败保留密文原文（不使整页报错）。
func (e *E2EEEscrow) DecryptMessageIfNeeded(convID uint, content *string) {
	if content == nil {
		return
	}
	e.DecryptMessagesIfNeeded(convID, []*string{content})
}

// DecryptMessagesIfNeeded 批量解密同一会话的消息：整页只读取并解封一次会话密钥，
// 避免逐条查库 + 解封（后台消息列表最多 100 条/页）。
func (e *E2EEEscrow) DecryptMessagesIfNeeded(convID uint, contents []*string) {
	if e == nil || len(contents) == 0 {
		return
	}
	need := false
	for _, content := range contents {
		if content != nil && strings.HasPrefix(*content, "enc1.") {
			need = true
			break
		}
	}
	if !need {
		return
	}
	ck, ok, err := e.ConvKey(convID)
	if err != nil || !ok {
		return
	}
	for _, content := range contents {
		if content == nil || !strings.HasPrefix(*content, "enc1.") {
			continue
		}
		if plain, err := e.DecryptContent(convID, ck, *content); err == nil {
			*content = plain
		}
	}
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func decodeMasterKey(raw string) ([]byte, error) {
	if b, err := hex.DecodeString(raw); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(raw); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.RawURLEncoding.DecodeString(raw); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(raw); err == nil && len(b) == 32 {
		return b, nil
	}
	return nil, errors.New("E2EE 主密钥格式无效：需 32 字节（base64 或 hex）")
}
