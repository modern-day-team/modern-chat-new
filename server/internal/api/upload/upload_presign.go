package upload

import (
	"errors"
	"fmt"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"log/slog"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/service"
)

// presignRequest 是 POST /upload/presign 的请求体。
type presignRequest struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	ContentType string `json:"contentType"`
}

// presignKindMax 返回某类文件允许的大小上限（字节），ok=false 表示该类型不支持直传。
func presignKindMax(kind string, imageMax, audioMax, fileMax, videoMax int64) (int64, bool) {
	switch kind {
	case "image":
		return imageMax, true
	case "audio":
		return audioMax, true
	case "sticker":
		return service.MaxStickerBytes, true
	case "file":
		return fileMax, true
	case "video":
		return videoMax, true
	default:
		return 0, false
	}
}

// validatePresign 校验类型与大小，通过时返回该类型的上限（字节），否则返回给用户看的错误文案。
func validatePresign(kind string, size int64, imageMax, audioMax, fileMax, videoMax int64) (int64, string) {
	max, ok := presignKindMax(kind, imageMax, audioMax, fileMax, videoMax)
	if !ok {
		return 0, "不支持的类型"
	}
	if size <= 0 {
		return 0, "文件大小不合法"
	}
	if size > max {
		return 0, fmt.Sprintf("文件超过 %d MB 上限", max>>20)
	}
	return max, ""
}

// validatePresignType 校验 kind 与实际解析出的 MIME 一致：
// 否则可以用 image 的小限额签发视频/任意文件，绕过按类型的体积上限。
func validatePresignType(kind, mime string) string {
	if !service.PresignMimeAllowed(kind, mime) {
		return "文件类型与声明不符或不受支持：" + kind
	}
	return ""
}

// Presign 为浏览器直传签发预签名凭据，响应里的 method 指定浏览器用哪种方式上传：
//   - POST：返回 postUrl + postFields（multipart/form-data 表单直传，大小由 content-length-range 约束）；
//   - PUT：返回 uploadUrl（浏览器直接 PUT 原文件，需带 Content-Type；大小无法在签名里约束，
//     上传完必须再调 POST /api/upload/confirm 由服务端核验并清理非法对象）。
//
// 本地磁盘存储没有直传能力，返回 200 {supported:false}；配置了对象存储时则一定直传，
// 是否允许失败后回落服务器中转由后台开关 storage.allowRelayFallback 决定。
func (h *UploadHandler) Presign(c *gin.Context) {
	var req presignRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Fail(c, 400, "参数不合法")
		return
	}

	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	// 先判存储能力再校验文件名/类型：本地磁盘没有直传能力，必须返回 local_storage
	// 让前端继续走 multipart 中转，不能因为普通文件（如 .docx）不在直传白名单里就 400。
	if h.storage == nil || h.storage.Kind() == "local" {
		c.JSON(200, gin.H{"supported": false, "kind": kind, "reason": "local_storage"})
		return
	}
	imageMax, audioMax, fileMax, videoMax := h.limits()
	maxSize, msg := validatePresign(kind, req.Size, imageMax, audioMax, fileMax, videoMax)
	if msg != "" {
		httpx.Fail(c, 400, msg)
		return
	}

	key, contentType, err := service.PresignKey(req.Name, req.ContentType)
	if err != nil {
		httpx.Fail(c, 400, err.Error())
		return
	}
	if msg := validatePresignType(kind, contentType); msg != "" {
		httpx.Fail(c, 400, msg)
		return
	}

	presigner, ok := h.storage.(service.Presigner)
	if !ok {
		// reason 让前端能区分「本地磁盘本来就不支持直传」和「已配对象存储但签名失败」：
		// 前者继续走 multipart 中转，后者必须按直传失败提示，否则真实原因会被中转文案盖住。
		c.JSON(200, gin.H{"supported": false, "kind": kind, "reason": "local_storage"})
		return
	}

	publicURL := ""
	if p, ok := h.storage.(service.PublicURLer); ok {
		publicURL = p.PublicURL(key)
	}

	method := service.DirectMethodPOST
	if mp, ok := h.storage.(service.DirectMethodProvider); ok {
		if m := mp.DirectUploadMethod(); m == service.DirectMethodPUT {
			method = service.DirectMethodPUT
		}
	}

	expiresIn := int(service.DefaultPresignTTL.Seconds())
	if method == service.DirectMethodPUT {
		// PUT 预签名无法签入 content-length-range：大小靠上传后的 confirm 阶段核验。
		uploadURL, putErr := presigner.PresignPut(
			c.Request.Context(), key, contentType, service.DefaultPresignTTL)
		if putErr != nil || uploadURL == "" {
			if putErr != nil && !errors.Is(putErr, service.ErrPresignNotSupported) {
				slog.Warn("presign put failed", "err", putErr.Error(), "kind", kind)
			}
			c.JSON(200, gin.H{"supported": false, "kind": kind, "reason": "presign_failed"})
			return
		}
		h.issued.register(key, kind, maxSize, req.Size)
		c.JSON(200, gin.H{
			"supported":   true,
			"kind":        kind,
			"key":         key,
			"publicUrl":   publicURL,
			"contentType": contentType,
			"expiresIn":   expiresIn,
			"method":      string(service.DirectMethodPUT),
			"uploadUrl":   uploadURL,
		})
		return
	}

	postURL, postFields, postErr := presigner.PresignPost(
		c.Request.Context(), key, contentType, 1, maxSize, service.DefaultPresignTTL)
	if postErr != nil || postURL == "" || len(postFields) == 0 {
		if postErr != nil && !errors.Is(postErr, service.ErrPresignNotSupported) {
			slog.Warn("presign post policy failed", "err", postErr.Error(), "kind", kind)
		}
		c.JSON(200, gin.H{"supported": false, "kind": kind, "reason": "presign_failed"})
		return
	}
	h.issued.register(key, kind, maxSize, req.Size)
	c.JSON(200, gin.H{
		"supported":       true,
		"kind":            kind,
		"key":             key,
		"publicUrl":       publicURL,
		"contentType":     contentType,
		"expiresIn":       expiresIn,
		"method":          string(service.DirectMethodPOST),
		"postUrl":         postURL,
		"postFields":      postFields,
		"preferredMethod": "POST",
	})
}
