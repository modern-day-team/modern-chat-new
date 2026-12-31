package service

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// E2EEEscrow 保存会话主密钥（CK）的服务端托管副本（方案 A）。
//
// 托管的目的：成员登录后直接从服务端取回会话密钥，不再要求口令身份与成员间
// 逐个封装分发；管理后台凭同一份 CK 解密群消息用于审查。
// 代价是服务端（管理员）具备解密能力——这是「管理面板可解密」的必要前提。
type E2EEEscrow struct {
	masterRaw   string
	previousRaw string
	jwtSecret   string
	convSecret  *store.E2EEStore
	settings    *store.SettingStore

	// 主密钥与 AEAD 只解析/构造一次：每页消息解密与每次成员取钥都会用到，
	// 避免重复解码 base64/hex、HMAC 派生与 AES 密钥扩展。
	masterOnce    sync.Once
	mastersCached [][]byte
	masterErr     error
	aeadOnce      sync.Once
	aeadCached    cipher.AEAD
	aeadErr       error

	// 已解封会话密钥的内存缓存（有界 + TTL）：成员每次打开会话、后台每次翻页都会取钥，
	// 命中后不再查库 + AES-GCM 解封。TTL 限制明文 CK 驻留时间，同时兜底外部
	// 覆盖托管密钥后未及时失效的极端情况。
	cacheMu  sync.RWMutex
	keyCache map[uint]convKeyCacheEntry
	// 按会话的 singleflight：并发首次取钥共享同一飞行任务，不同会话互不阻塞。
	flightMu sync.Mutex
	flights  map[uint]*convKeyFlight
	// rotateMu 串行化密钥轮换（轮换与首次生成可能竞争当前行）。
	rotateMu sync.Mutex
}

type convKeyFlight struct {
	done  chan struct{}
	key   []byte
	keyID uint
	err   error
}

const (
	convKeyCacheMax = 4096
	convKeyCacheTTL = 5 * time.Minute

	// 托管密钥封装 v2：base64url(nonce12 || AES-256-GCM(KEK, ck))，KEK 由主密钥经
	// HKDF-SHA256 按会话派生；无前缀的旧值仍按直接 AES-256-GCM 解封。
	sealedV2Prefix = "v2:"
	escrowKDFInfo  = "mc-escrow-ck-v2"
)

type convKeyCacheEntry struct {
	key       []byte
	keyID     uint
	expiresAt time.Time
}

// NewE2EEEscrow 构造托管器。convSecret 为会话密钥存储（nil 时只做加解密）；
// settings 为全局设置（nil 时视为开启加密）；masterKey 为 E2EE_MASTER_KEY
// （可为空，此时由 jwtSecret 派生）。
func NewE2EEEscrow(convSecret *store.E2EEStore, settings *store.SettingStore, masterKey, jwtSecret string, previousMasterKeys ...string) *E2EEEscrow {
	if strings.TrimSpace(masterKey) == "" && jwtSecret != "" {
		slog.Warn("E2EE_MASTER_KEY is not set; deriving escrow master key from JWT_SECRET",
			"impact", "rotating JWT_SECRET makes all escrowed conversation keys unreadable; set a dedicated 32-byte base64/hex E2EE_MASTER_KEY")
	}
	return &E2EEEscrow{
		convSecret: convSecret, settings: settings,
		masterRaw: masterKey, previousRaw: strings.Join(previousMasterKeys, ","), jwtSecret: jwtSecret,
	}
}

// UsesFallbackMasterKey 是否依赖 JWT_SECRET 派生主密钥（未单独配置 E2EE_MASTER_KEY）。
func (e *E2EEEscrow) UsesFallbackMasterKey() bool {
	// 只看构造入参，不依赖 masterKey() 是否已被调用。
	return e != nil && strings.TrimSpace(e.masterRaw) == "" && e.jwtSecret != ""
}

// GlobalEnabled 管理端全局开关 e2ee.enabled（默认开启）。
func (e *E2EEEscrow) GlobalEnabled() bool {
	if e == nil || e.settings == nil {
		return true
	}
	return e.settings.Ops().E2EEEnabled
}

// masterKey 返回 32 字节主密钥（当前主密钥）：优先环境变量 E2EE_MASTER_KEY（base64 或 hex），
// 否则由 JWT_SECRET 经 HMAC 派生（标签 mc-e2ee-master）。
func (e *E2EEEscrow) masterKey() ([]byte, error) {
	keys, err := e.masterKeys()
	if err != nil {
		return nil, err
	}
	return keys[0], nil
}

// masterKeys 返回主密钥环：当前主密钥在首位，其后是 E2EE_MASTER_KEY_PREVIOUS 中的旧主密钥。
// 旧主密钥仅用于解封/惰性重封历史托管密钥，轮换主密钥时无需停服迁移。
func (e *E2EEEscrow) masterKeys() ([][]byte, error) {
	e.masterOnce.Do(func() {
		e.mastersCached, e.masterErr = e.resolveMasterKeys()
	})
	return e.mastersCached, e.masterErr
}

// aead 返回用当前主密钥构造的 AES-256-GCM（进程内缓存，兼容旧调用方）。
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

func (e *E2EEEscrow) resolveMasterKeys() ([][]byte, error) {
	primary, err := e.resolvePrimaryMasterKey()
	if err != nil {
		return nil, err
	}
	keys := [][]byte{primary}
	seen := map[string]bool{string(primary): true}
	for _, raw := range splitKeyList(e.previousRaw) {
		key, err := decodeMasterKey(raw)
		if err != nil {
			return nil, fmt.Errorf("E2EE_MASTER_KEY_PREVIOUS 格式无效: %w", err)
		}
		if seen[string(key)] {
			continue
		}
		seen[string(key)] = true
		keys = append(keys, key)
	}
	return keys, nil
}

func (e *E2EEEscrow) resolvePrimaryMasterKey() ([]byte, error) {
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

// splitKeyList 解析逗号/分号/空白分隔的旧主密钥列表。
func splitKeyList(raw string) []string {
	return strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
}

// escrowAAD 返回托管密钥封装的 AAD；v2 使用独立标签做域分离，旧格式保持原值。
func escrowAAD(convID uint, v2 bool) []byte {
	prefix := "mc-escrow-ck|"
	if v2 {
		prefix = "mc-escrow-ck-v2|"
	}
	return []byte(prefix + strconv.FormatUint(uint64(convID), 10))
}

// deriveEscrowKEK 由主密钥与会话 ID 经 HKDF-SHA256 派生该会话专用的密钥加密密钥（KEK），
// 让不同会话的封装使用相互独立的 AES-GCM 密钥，避免同一主密钥下跨会话 nonce 碰撞风险。
func deriveEscrowKEK(master []byte, convID uint) ([]byte, error) {
	var salt [4]byte
	binary.BigEndian.PutUint32(salt[:], uint32(convID))
	return hkdf.Key(sha256.New, master, salt[:], escrowKDFInfo, 32)
}

// sealKey 用当前主密钥派生会话 KEK 并包装会话密钥：
// v2:base64url(nonce12 || AES-256-GCM(KEK, ck))。
func (e *E2EEEscrow) sealKey(convID uint, ck []byte) (string, error) {
	keys, err := e.masterKeys()
	if err != nil {
		return "", err
	}
	kek, err := deriveEscrowKEK(keys[0], convID)
	if err != nil {
		return "", err
	}
	aead, err := newGCM(kek)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := aead.Seal(nil, nonce, ck, escrowAAD(convID, true))
	out := append(nonce, ct...)
	return sealedV2Prefix + base64.RawURLEncoding.EncodeToString(out), nil
}

// openKeyMeta 解封会话密钥，并返回是否需要按当前主密钥重封：
// v2 封装用旧主密钥解出、或 legacy 无前缀封装都需要惰性重封。
func (e *E2EEEscrow) openKeyMeta(convID uint, wrapped string) ([]byte, bool, error) {
	wrapped = strings.TrimSpace(wrapped)
	keys, err := e.masterKeys()
	if err != nil {
		return nil, false, err
	}
	if strings.HasPrefix(wrapped, sealedV2Prefix) {
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(wrapped, sealedV2Prefix))
		if err != nil {
			return nil, false, err
		}
		if len(raw) < 12+16 {
			return nil, false, errors.New("会话密钥封装长度不足")
		}
		nonce, ct := raw[:12], raw[12:]
		aad := escrowAAD(convID, true)
		for idx, master := range keys {
			kek, err := deriveEscrowKEK(master, convID)
			if err != nil {
				continue
			}
			aead, err := newGCM(kek)
			if err != nil {
				continue
			}
			ck, err := aead.Open(nil, nonce, ct, aad)
			if err == nil {
				return ck, idx != 0, nil
			}
		}
		return nil, false, errors.New("会话密钥解封失败")
	}
	// legacy：base64.RawStdEncoding(nonce12 || AES-256-GCM(master, ck))，直接使用主密钥。
	raw, err := base64.RawStdEncoding.DecodeString(wrapped)
	if err != nil {
		raw, err = base64.RawURLEncoding.DecodeString(wrapped)
		if err != nil {
			return nil, false, err
		}
	}
	if len(raw) < 12+16 {
		return nil, false, errors.New("会话密钥封装长度不足")
	}
	nonce, ct := raw[:12], raw[12:]
	aad := escrowAAD(convID, false)
	for _, master := range keys {
		aead, err := newGCM(master)
		if err != nil {
			continue
		}
		ck, err := aead.Open(nil, nonce, ct, aad)
		if err == nil {
			return ck, true, nil
		}
	}
	return nil, false, errors.New("会话密钥解封失败")
}

// openKey 解封会话密钥（兼容旧调用方）。
func (e *E2EEEscrow) openKey(convID uint, wrapped string) ([]byte, error) {
	ck, _, err := e.openKeyMeta(convID, wrapped)
	return ck, err
}

// openStoredKey 解封从数据库读出的封装；若仍是 legacy 或旧主密钥封装，则惰性重封为
// 当前主密钥 v2 格式，使主密钥轮换可以在后续读取时逐步完成。
func (e *E2EEEscrow) openStoredKey(convID uint, wrapped string) ([]byte, error) {
	ck, needsRewrap, err := e.openKeyMeta(convID, wrapped)
	if err != nil {
		return nil, err
	}
	if needsRewrap {
		e.rewrapStoredKey(convID, wrapped, ck)
	}
	return ck, nil
}

// rewrapStoredKey 尝试把旧封装替换为当前主密钥的 v2 封装；失败只告警不阻断读取。
func (e *E2EEEscrow) rewrapStoredKey(convID uint, oldWrapped string, ck []byte) {
	if e.convSecret == nil {
		return
	}
	newWrapped, err := e.sealKey(convID, ck)
	if err != nil {
		slog.Warn("e2ee escrow rewrap seal failed", "conv", convID, "err", err.Error())
		return
	}
	if newWrapped == oldWrapped {
		return
	}
	if err := e.convSecret.RewrapConvSecret(convID, oldWrapped, newWrapped); err != nil {
		slog.Warn("e2ee escrow rewrap persist failed", "conv", convID, "err", err.Error())
	}
}

func (e *E2EEEscrow) cachedConvKey(convID uint) ([]byte, uint, bool) {
	e.cacheMu.RLock()
	entry, ok := e.keyCache[convID]
	e.cacheMu.RUnlock()
	if !ok {
		return nil, 0, false
	}
	if time.Now().After(entry.expiresAt) {
		e.cacheMu.Lock()
		// 只删自己看到的过期条目，避免误删并发刷新后的新值。
		if cur, exists := e.keyCache[convID]; exists && cur.expiresAt.Equal(entry.expiresAt) {
			delete(e.keyCache, convID)
		}
		e.cacheMu.Unlock()
		return nil, 0, false
	}
	return entry.key, entry.keyID, true
}

func (e *E2EEEscrow) rememberConvKey(convID uint, ck []byte, keyID uint) {
	e.cacheMu.Lock()
	defer e.cacheMu.Unlock()
	if e.keyCache == nil {
		e.keyCache = make(map[uint]convKeyCacheEntry, 64)
	}
	if _, exists := e.keyCache[convID]; !exists && len(e.keyCache) >= convKeyCacheMax {
		for k := range e.keyCache {
			delete(e.keyCache, k)
			break
		}
	}
	cp := make([]byte, len(ck))
	copy(cp, ck)
	if keyID == 0 {
		keyID = 1
	}
	e.keyCache[convID] = convKeyCacheEntry{key: cp, keyID: keyID, expiresAt: time.Now().Add(convKeyCacheTTL)}
}

// InvalidateConvKey 立即清除某会话的密钥缓存（托管密钥被覆盖/轮换时调用；
// 即使调用方遗漏，TTL 也会在 convKeyCacheTTL 后自动回源数据库）。
func (e *E2EEEscrow) InvalidateConvKey(convID uint) {
	if e == nil {
		return
	}
	e.cacheMu.Lock()
	delete(e.keyCache, convID)
	e.cacheMu.Unlock()
}

// EnsureConvKeyVersion 返回当前会话密钥及其版本号：已托管则解封，否则随机生成 32 字节并托管。
func (e *E2EEEscrow) EnsureConvKeyVersion(convID uint) ([]byte, uint, error) {
	if e == nil {
		return nil, 0, errors.New("未初始化会话密钥存储")
	}
	if ck, keyID, ok := e.cachedConvKey(convID); ok {
		return ck, keyID, nil
	}
	// 按会话 singleflight：并发首次未命中共享一次 DB/生成任务，不同会话互不阻塞。
	e.flightMu.Lock()
	if f, ok := e.flights[convID]; ok {
		e.flightMu.Unlock()
		<-f.done
		return f.key, f.keyID, f.err
	}
	if e.flights == nil {
		e.flights = make(map[uint]*convKeyFlight)
	}
	f := &convKeyFlight{done: make(chan struct{})}
	e.flights[convID] = f
	e.flightMu.Unlock()

	ck, keyID, err := e.loadOrCreateConvKey(convID)
	f.key, f.keyID, f.err = ck, keyID, err
	close(f.done)
	e.flightMu.Lock()
	delete(e.flights, convID)
	e.flightMu.Unlock()
	return ck, keyID, err
}

// EnsureConvKey 返回会话当前密钥（兼容旧调用方）。
func (e *E2EEEscrow) EnsureConvKey(convID uint) ([]byte, error) {
	ck, _, err := e.EnsureConvKeyVersion(convID)
	return ck, err
}

func (e *E2EEEscrow) loadOrCreateConvKey(convID uint) ([]byte, uint, error) {
	if ck, keyID, ok := e.cachedConvKey(convID); ok {
		return ck, keyID, nil
	}
	if e.convSecret == nil {
		return nil, 0, errors.New("未初始化会话密钥存储")
	}
	if wrapped, keyID, ok, err := e.convSecret.GetConvSecretVersion(convID); err != nil {
		return nil, 0, err
	} else if ok && wrapped != "" {
		ck, err := e.openStoredKey(convID, wrapped)
		if err != nil {
			return nil, 0, err
		}
		if keyID == 0 {
			keyID = 1
		}
		e.rememberConvKey(convID, ck, keyID)
		return ck, keyID, nil
	}
	ck := make([]byte, 32)
	if _, err := rand.Read(ck); err != nil {
		return nil, 0, err
	}
	wrapped, err := e.sealKey(convID, ck)
	if err != nil {
		return nil, 0, err
	}
	// 只在缺失时写入并取回最终胜出的封装值：并发首次请求不会各自生成随机 CK
	// 再互相覆盖，避免先返回给调用方的 CK 与库中最终 CK 不一致导致消息无法解密。
	winner, err := e.convSecret.InsertConvSecretIfAbsent(convID, wrapped)
	if err != nil {
		return nil, 0, err
	}
	if winner != "" && winner != wrapped {
		ck, err := e.openStoredKey(convID, winner)
		if err != nil {
			return nil, 0, err
		}
		e.rememberConvKey(convID, ck, 1)
		return ck, 1, nil
	}
	e.rememberConvKey(convID, ck, 1)
	return ck, 1, nil
}

// ConvKeyVersion 只读取已有当前托管密钥（不生成）。
func (e *E2EEEscrow) ConvKeyVersion(convID uint) ([]byte, uint, bool, error) {
	if e == nil {
		return nil, 0, false, nil
	}
	if ck, keyID, ok := e.cachedConvKey(convID); ok {
		return ck, keyID, true, nil
	}
	if e.convSecret == nil {
		return nil, 0, false, nil
	}
	wrapped, keyID, ok, err := e.convSecret.GetConvSecretVersion(convID)
	if err != nil || !ok || wrapped == "" {
		return nil, 0, false, err
	}
	ck, err := e.openStoredKey(convID, wrapped)
	if err != nil {
		return nil, 0, false, err
	}
	if keyID == 0 {
		keyID = 1
	}
	e.rememberConvKey(convID, ck, keyID)
	return ck, keyID, true, nil
}

// ConvKey 只读取已有当前托管密钥（兼容旧调用方）。
func (e *E2EEEscrow) ConvKey(convID uint) ([]byte, bool, error) {
	ck, _, ok, err := e.ConvKeyVersion(convID)
	return ck, ok, err
}

// ConvKeyVersions 返回会话的全部密钥版本（当前 + 历史）及当前版本号：
// 当前版本优先；历史版本用于解密轮换前的 enc2. 旧消息与旧 enc1. 密文。
func (e *E2EEEscrow) ConvKeyVersions(convID uint) (map[uint][]byte, uint, error) {
	out := make(map[uint][]byte)
	if e == nil {
		return out, 0, nil
	}
	currentID := uint(0)
	if ck, keyID, ok, err := e.ConvKeyVersion(convID); err != nil {
		return nil, 0, err
	} else if ok {
		out[keyID] = ck
		currentID = keyID
	}
	if e.convSecret != nil {
		versions, err := e.convSecret.ListConvSecretVersions(convID)
		if err != nil {
			return nil, 0, err
		}
		for _, v := range versions {
			if _, exists := out[v.KeyID]; exists {
				continue
			}
			ck, err := e.openStoredKey(convID, v.WrappedKey)
			if err != nil {
				continue
			}
			out[v.KeyID] = ck
		}
	}
	if currentID == 0 {
		for id := range out {
			if id > currentID {
				currentID = id
			}
		}
	}
	return out, currentID, nil
}

// RotateConvKey 轮换会话当前 CK：旧当前密钥封存进历史版本表，返回新版本号与新密钥。
func (e *E2EEEscrow) RotateConvKey(convID uint) (uint, []byte, error) {
	if e == nil || e.convSecret == nil {
		return 0, nil, errors.New("未初始化会话密钥存储")
	}
	e.rotateMu.Lock()
	defer e.rotateMu.Unlock()
	if _, _, err := e.EnsureConvKeyVersion(convID); err != nil {
		return 0, nil, err
	}
	// 乐观锁重试：多实例并发轮换时条件更新失败（key_id/wrapped_key 已被改动）则重读当前版本重试。
	for attempt := 0; attempt < 3; attempt++ {
		wrapped, oldID, ok, err := e.convSecret.GetConvSecretVersion(convID)
		if err != nil {
			return 0, nil, err
		}
		if !ok || wrapped == "" {
			return 0, nil, errors.New("缺少当前会话密钥")
		}
		if oldID == 0 {
			oldID = 1
		}
		ck := make([]byte, 32)
		if _, err := rand.Read(ck); err != nil {
			return 0, nil, err
		}
		newWrapped, err := e.sealKey(convID, ck)
		if err != nil {
			return 0, nil, err
		}
		// 新版本号由存储在事务内按「当前 + 历史最大版本」计算，避免历史版本号回退冲突。
		newID, err := e.convSecret.RotateConvSecret(convID, oldID, wrapped, newWrapped)
		if errors.Is(err, store.ErrConvSecretVersionConflict) {
			e.InvalidateConvKey(convID)
			continue
		}
		if err != nil {
			return 0, nil, err
		}
		e.InvalidateConvKey(convID)
		e.rememberConvKey(convID, ck, newID)
		return newID, ck, nil
	}
	return 0, nil, store.ErrConvSecretVersionConflict
}

// IsEncryptedEnvelope 判断 content 是否为受支持的 E2EE 信封（enc1./enc2.）。
func IsEncryptedEnvelope(s string) bool {
	return strings.HasPrefix(s, "enc1.") || strings.HasPrefix(s, "enc2.")
}

// EnvelopeKeyID 从 enc2. 信封头读取 keyId；enc1. 返回 (0,false)。
func EnvelopeKeyID(envelope string) (uint, bool) {
	if !strings.HasPrefix(envelope, "enc2.") {
		return 0, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(envelope[len("enc2."):])
	if err != nil || len(raw) < 1+4+12+16 || raw[0] != 2 {
		return 0, false
	}
	return uint(binary.BigEndian.Uint32(raw[1:5])), true
}

// convAAD 返回会话消息 / 编辑帧的 AAD（避免逐条消息重复拼接与格式化）。
func convAAD(convID uint) (msg, edit []byte) {
	prefix := "mc-e2ee|" + strconv.FormatUint(uint64(convID), 10) + "|"
	return []byte(prefix + "msg"), []byte(prefix + "edit")
}

func decryptEnvelope(aead cipher.AEAD, envelope string, aadMsg, aadEdit []byte) (string, error) {
	var nonce, ct []byte
	switch {
	case strings.HasPrefix(envelope, "enc1."):
		raw, err := base64.RawURLEncoding.DecodeString(envelope[len("enc1."):])
		if err != nil {
			return "", err
		}
		if len(raw) < 1+12+16 || raw[0] != 1 {
			return "", errors.New("加密信封格式无效")
		}
		nonce, ct = raw[1:13], raw[13:]
	case strings.HasPrefix(envelope, "enc2."):
		raw, err := base64.RawURLEncoding.DecodeString(envelope[len("enc2."):])
		if err != nil {
			return "", err
		}
		if len(raw) < 1+4+12+16 || raw[0] != 2 {
			return "", errors.New("加密信封格式无效")
		}
		nonce, ct = raw[5:17], raw[17:]
	default:
		return "", errors.New("不是 E2EE 密文")
	}
	if pt, err := aead.Open(nil, nonce, ct, aadMsg); err == nil {
		return string(pt), nil
	}
	if pt, err := aead.Open(nil, nonce, ct, aadEdit); err == nil {
		return string(pt), nil
	}
	return "", errors.New("解密失败")
}

// DecryptContent 解密 enc1./enc2. 消息信封；调用方需提供对应版本的 CK。
func (e *E2EEEscrow) DecryptContent(convID uint, ck []byte, envelope string) (string, error) {
	aead, err := newGCM(ck)
	if err != nil {
		return "", err
	}
	aadMsg, aadEdit := convAAD(convID)
	return decryptEnvelope(aead, envelope, aadMsg, aadEdit)
}

// DecryptMessageIfNeeded 管理端展示消息用：若 content 是密文信封，尝试用托管
// 会话密钥解密并替换；解密失败保留密文原文（不使整页报错）。
func (e *E2EEEscrow) DecryptMessageIfNeeded(convID uint, content *string) {
	if content == nil {
		return
	}
	e.DecryptMessagesIfNeeded(convID, []*string{content})
}

// DecryptMessagesIfNeeded 批量解密同一会话的消息：整页读取并解封一次全部密钥版本，
// 逐条按 enc2. keyId 或当前/历史 CK 尝试解密。
func (e *E2EEEscrow) DecryptMessagesIfNeeded(convID uint, contents []*string) {
	if e == nil || len(contents) == 0 {
		return
	}
	need := false
	for _, content := range contents {
		if content != nil && IsEncryptedEnvelope(*content) {
			need = true
			break
		}
	}
	if !need {
		return
	}
	keys, currentID, err := e.ConvKeyVersions(convID)
	if err != nil || len(keys) == 0 {
		return
	}
	// 每个版本只构造一次 AEAD；AAD 整页复用。
	aeads := make(map[uint]cipher.AEAD, len(keys))
	for id, ck := range keys {
		if aead, err := newGCM(ck); err == nil {
			aeads[id] = aead
		}
	}
	aadMsg, aadEdit := convAAD(convID)
	ids := make([]uint, 0, len(keys))
	for id := range keys {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] > ids[j] }) // 当前/较新版本优先
	decryptOne := func(envelope string) (string, bool) {
		order := make([]uint, 0, len(ids))
		if id, ok := EnvelopeKeyID(envelope); ok {
			if _, exists := aeads[id]; exists {
				order = append(order, id)
			}
		}
		if currentID != 0 {
			if _, exists := aeads[currentID]; exists {
				order = append(order, currentID)
			}
		}
		for _, id := range ids {
			already := false
			for _, o := range order {
				if o == id {
					already = true
					break
				}
			}
			if !already {
				order = append(order, id)
			}
		}
		for _, id := range order {
			if plain, err := decryptEnvelope(aeads[id], envelope, aadMsg, aadEdit); err == nil {
				return plain, true
			}
		}
		return "", false
	}
	for _, content := range contents {
		if content == nil || !IsEncryptedEnvelope(*content) {
			continue
		}
		if plain, ok := decryptOne(*content); ok {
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
