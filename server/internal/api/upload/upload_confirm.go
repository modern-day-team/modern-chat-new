package upload

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
)

// issuedKeyTTL 直传凭据的确认有效期：比预签名有效期（15 分钟）留足余量，
// 让大视频上传 + 客户端重试也来得及确认；过期后必须重新申请预签名。
const issuedKeyTTL = 30 * time.Minute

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

// register 记录一次签发结果，并顺手清理已过期的条目。
func (r *issuedKeys) register(key, kind string, maxSize, declared int64) {
	if r == nil || key == "" {
		return
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range r.keys {
		if now.After(v.expiresAt) {
			delete(r.keys, k)
		}
	}
	r.keys[key] = issuedKey{kind: kind, maxSize: maxSize, declared: declared, expiresAt: now.Add(issuedKeyTTL)}
}

// lookup 查询凭据；未签发或已过期都返回 false。
func (r *issuedKeys) lookup(key string) (issuedKey, bool) {
	if r == nil || key == "" {
		return issuedKey{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.keys[key]
	if !ok {
		return issuedKey{}, false
	}
	if time.Now().After(v.expiresAt) {
		delete(r.keys, key)
		return issuedKey{}, false
	}
	return v, true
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
	issued, hit := h.issued.lookup(key)
	if !hit || issued.kind != kind {
		httpx.Fail(c, http.StatusBadRequest, "上传凭据已失效，请重新上传")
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
	// PUT 预签名拦不住上传瞬间的流量，但至少让「申报 1MB、实传 500MB」当场暴露并清理。
	if issued.declared > 0 && stat.Size > issued.declared {
		h.discardObject(ctx, inspector, key)
		httpx.Fail(c, http.StatusBadRequest, "上传内容与申报大小不符")
		return
	}
	if msg := validatePresignType(kind, strings.ToLower(stat.ContentType)); msg != "" {
		h.discardObject(ctx, inspector, key)
		httpx.Fail(c, http.StatusBadRequest, "文件类型与上传类型不符")
		return
	}

	// 一次性：确认成功后作废凭据
	h.issued.forget(key)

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
