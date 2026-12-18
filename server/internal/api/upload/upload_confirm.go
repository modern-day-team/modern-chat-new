package upload

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
)

// issuedKeyTTL 直传凭据的兜底有效期：只有调用方没给出预签名到期时间时才用它。
// 正常签发路径按「预签名到期 + issuedConfirmGrace」计算，凭据寿命不会远超签名。
const issuedKeyTTL = 30 * time.Minute

// issuedConfirmGrace 预签名到期后仍允许 confirm 的宽限期：浏览器可能刚把 PUT 传完
// 签名就到期了，留 5 分钟收尾；超过这个窗口必须重新申请预签名。
const issuedConfirmGrace = 5 * time.Minute

// issuedKeys 的容量治理：每条凭据要等上传完成 confirm 才会被消费，
// 高峰期或客户端上传失败时会在 TTL 窗口内堆积，必须给表一个硬上限。
const (
	issuedKeysSweepAt    = 1024 // 达到这个条数才开始全表清扫过期条目
	issuedKeysMaxEntries = 4096 // 硬上限：超过就淘汰最旧的一批
	issuedKeysKeepAfter  = 3072 // 淘汰后保留的条数（硬上限的 3/4，留出突发余量）
)

// issuedKey 一次 presign 签发的凭据：只允许用它签出的 key 调 confirm，
// 否则任何人都能拿任意 key 让服务端去删对象存储里的文件。
type issuedKey struct {
	kind      string
	maxSize   int64
	declared  int64 // 申请时申报的字节数：confirm 用它核对实际大小有没有超过申报值
	expiresAt time.Time
}

// issuedKeys 进程内已签发凭据表（并发安全）。
//
// 只存内存：凭据 15 分钟过期，服务重启后重新申请即可，没必要落库。
type issuedKeys struct {
	mu   sync.Mutex
	keys map[string]issuedKey
}

func newIssuedKeys() *issuedKeys {
	return &issuedKeys{keys: make(map[string]issuedKey)}
}

// register 记录一次签发结果（有效期取预签名 TTL + 宽限，并顺手做容量治理）。
func (r *issuedKeys) register(key, kind string, maxSize, declared int64) {
	r.registerWithExpiry(key, kind, maxSize, declared, time.Now().Add(service.DefaultPresignTTL))
}

// registerWithExpiry 同 register，但显式给出预签名到期时间（测试与特殊签名时长使用）。
func (r *issuedKeys) registerWithExpiry(key, kind string, maxSize, declared int64, presignExpiresAt time.Time) {
	if r == nil || key == "" {
		return
	}
	now := time.Now()
	expiresAt := now.Add(issuedKeyTTL)
	if !presignExpiresAt.IsZero() {
		expiresAt = presignExpiresAt.Add(issuedConfirmGrace)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// 每签一次都全表扫是纯浪费：只在高水位时清扫过期条目。
	if len(r.keys) >= issuedKeysSweepAt {
		r.sweepLocked(now)
	}
	// 仍超上限（TTL 内高频签发）就按到期时间淘汰最旧的一批，保证内存有界。
	if len(r.keys) >= issuedKeysMaxEntries {
		r.trimLocked(issuedKeysKeepAfter)
	}
	r.keys[key] = issuedKey{kind: kind, maxSize: maxSize, declared: declared, expiresAt: expiresAt}
}

// sweepLocked 删除所有已过期条目（调用方需持有锁）。
func (r *issuedKeys) sweepLocked(now time.Time) {
	for k, v := range r.keys {
		if now.After(v.expiresAt) {
			delete(r.keys, k)
		}
	}
}

// trimLocked 把表裁到 keep 条，优先淘汰最先到期的条目（调用方需持有锁）。
func (r *issuedKeys) trimLocked(keep int) {
	if len(r.keys) <= keep {
		return
	}
	type entry struct {
		key       string
		expiresAt time.Time
	}
	all := make([]entry, 0, len(r.keys))
	for k, v := range r.keys {
		all = append(all, entry{key: k, expiresAt: v.expiresAt})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].expiresAt.Before(all[j].expiresAt) })
	for i := 0; i < len(all)-keep; i++ {
		delete(r.keys, all[i].key)
	}
}

// issuedLookup 凭据查询结果：区分「没签过」与「签过但过期了」，
// 让 confirm 能给出「凭据已失效」和「凭据已过期」两种不同提示。
type issuedLookup int

const (
	issuedFound issuedLookup = iota
	issuedMissing
	issuedExpired
)

// lookup 查询凭据；未签发或已过期都会删除条目并返回对应状态。
func (r *issuedKeys) lookup(key string) (issuedKey, issuedLookup) {
	if r == nil || key == "" {
		return issuedKey{}, issuedMissing
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.keys[key]
	if !ok {
		return issuedKey{}, issuedMissing
	}
	if time.Now().After(v.expiresAt) {
		delete(r.keys, key)
		return issuedKey{}, issuedExpired
	}
	return v, issuedFound
}

// consume 原子地取出凭据并作废（命中即删除，同一 key 只有一个调用者能拿到）。
//
// 与 lookup + forget 两步式相比，这里把「查询」和「删除」放进同一把锁：
// 并发 confirm 只有一个能拿到 issuedFound，其余全部收到 issuedMissing，
// 从根上保证单个 key 最多触发一次下游 HEAD。
func (r *issuedKeys) consume(key string) (issuedKey, issuedLookup) {
	if r == nil || key == "" {
		return issuedKey{}, issuedMissing
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.keys[key]
	if !ok {
		return issuedKey{}, issuedMissing
	}
	delete(r.keys, key)
	if time.Now().After(v.expiresAt) {
		return issuedKey{}, issuedExpired
	}
	return v, issuedFound
}

// forget 消费掉凭据（confirm 成功后一次性作废）。
func (r *issuedKeys) forget(key string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.keys, key)
}

// confirmRequest 浏览器 PUT 直传完成后上报的对象信息。
type confirmRequest struct {
	Kind string `json:"kind"`
	Key  string `json:"key"`
	Size int64  `json:"size"`
}

// Confirm 核验浏览器 PUT 直传的对象（仅 method=PUT 需要）。
//
// PUT 预签名无法签入 content-length-range，浏览器可以往签名里塞任意大小的文件，
// 所以服务端必须在上传后自己 HEAD 一次：大小、类型不符的对象当场删掉，
// 免得对象存储被当成免费图床。
func (h *UploadHandler) Confirm(c *gin.Context) {
	if me := middleware.UserFrom(c); me == nil {
		httpx.Fail(c, http.StatusUnauthorized, "未登录")
		return
	}

	var req confirmRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Fail(c, http.StatusBadRequest, "参数不合法")
		return
	}

	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	imageMax, audioMax, fileMax, videoMax := h.limits()
	maxSize, ok := presignKindMax(kind, imageMax, audioMax, fileMax, videoMax)
	if !ok {
		httpx.Fail(c, http.StatusBadRequest, "不支持的类型")
		return
	}

	key := strings.TrimSpace(req.Key)
	// consume 是原子的「取出并作废」：并发 confirm 只有一个能拿到凭据，
	// 因此即便有人并发重放同一个 key，下游 HEAD 也只会发生一次。
	// 取到凭据即作废，后续任何校验失败（含下方参数不一致）都需要重新 presign，
	// 这是「一次性凭据」的必然结果，换来的是单 key 下游 HEAD 上限为 1。
	issued, state := h.issued.consume(key)
	if state == issuedExpired {
		httpx.Fail(c, http.StatusBadRequest, "上传凭据已过期，请重新上传")
		return
	}
	if state != issuedFound || issued.kind != kind {
		httpx.Fail(c, http.StatusBadRequest, "上传凭据已失效，请重新上传")
		return
	}
	// 申报大小核对：presign 与 confirm 上报的是同一个 blob 的 size，
	// 对不上说明报文被篡改或串了凭据，此时连 HEAD 都不必发。
	if req.Size > 0 && issued.declared > 0 && req.Size != issued.declared {
		httpx.Fail(c, http.StatusBadRequest, "上传参数与凭据不一致")
		return
	}
	if issued.maxSize > 0 && issued.maxSize < maxSize {
		maxSize = issued.maxSize
	}

	inspector, ok := h.storage.(service.ObjectInspector)
	if !ok {
		httpx.Fail(c, http.StatusBadRequest, "当前存储不支持直传确认")
		return
	}

	ctx := c.Request.Context()
	stat, err := inspector.StatObject(ctx, key)
	if err != nil {
		// 对象存储返回的错误里不含密钥，但为避免泄露 bucket 内部细节，只记关键信息。
		slog.Warn("confirm stat object failed", "key", key, "err", err.Error())
		httpx.Fail(c, http.StatusBadRequest, "文件未上传成功，请重试")
		return
	}

	if stat.Size <= 0 {
		h.discardObject(ctx, inspector, key)
		httpx.Fail(c, http.StatusBadRequest, "文件内容为空")
		return
	}
	if stat.Size > maxSize {
		h.discardObject(ctx, inspector, key)
		httpx.Fail(c, http.StatusBadRequest, fmt.Sprintf("文件超过 %d MB 上限", maxSize>>20))
		return
	}
	// 申报大小一致性：签发时已按申报值校验过上限，这里再核对实际字节数。
	// PUT 预签名拦不住上传瞬间的流量，但至少要拦住「申报 1MB、实传 500MB」并当场清理。
	// 用 != 而不是 >：申报值就是浏览器手里的 blob.size，实际对象只可能等长或三处不一致。
	if issued.declared > 0 && stat.Size != issued.declared {
		h.discardObject(ctx, inspector, key)
		httpx.Fail(c, http.StatusBadRequest, "上传内容与申报大小不符")
		return
	}
	// 类型校验：不能因为对象存储 HEAD 没返回 Content-Type 就放行，否则可以借 PUT
	// 直传写入任意可执行内容（如 HTML/SVG）。PUT 预签名已把 Content-Type 签进请求头，
	// 正常客户端上传后 HEAD 必然能读到类型；缺失一律按非法对象清理。
	if strings.TrimSpace(stat.ContentType) == "" {
		h.discardObject(ctx, inspector, key)
		httpx.Fail(c, http.StatusBadRequest, "文件缺少内容类型，请重新上传")
		return
	}
	if msg := validatePresignType(kind, stat.ContentType); msg != "" {
		h.discardObject(ctx, inspector, key)
		httpx.Fail(c, http.StatusBadRequest, "文件类型与上传类型不符")
		return
	}

	url := key
	if p, ok := h.storage.(service.PublicURLer); ok {
		if u := p.PublicURL(key); u != "" {
			url = u
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":          true,
		"url":         url,
		"size":        stat.Size,
		"contentType": stat.ContentType,
	})
}

// discardObject 清理非法对象；删除失败只记日志（对象存储有生命周期规则兜底）。
func (h *UploadHandler) discardObject(ctx context.Context, inspector service.ObjectInspector, key string) {
	if err := inspector.RemoveObject(ctx, key); err != nil {
		slog.Warn("confirm remove object failed", "key", key, "err", err.Error())
	}
}
