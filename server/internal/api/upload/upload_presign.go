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
	mime = strings.ToLower(mime)
	need := ""
	switch kind {
	case "image", "sticker":
		need = "image/"
	case "audio":
		need = "audio/"
	case "video":
		need = "video/"
	}
	if need != "" && !strings.HasPrefix(mime, need) {
		return "文件类型与声明不符：" + kind + " 需要 " + need + "*"
	}
	return ""
}

// Presign 为浏览器直传签发预签名 PUT 地址。
//
// 本地磁盘存储无法直传，返回 200 {supported:false}，前端回退到 multipart 上传。
func (h *UploadHandler) Presign(c *gin.Context) {
	var req presignRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		httpx.Fail(c, 400, "参数不合法")
		return
	}

	kind := strings.ToLower(strings.TrimSpace(req.Kind))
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
		c.JSON(200, gin.H{"supported": false, "kind": kind})
		return
	}

	publicURL := ""
	if p, ok := h.storage.(service.PublicURLer); ok {
		publicURL = p.PublicURL(key)
	}

	// 只签发带 content-length-range 的 POST policy；不再返回无长度约束的 PUT URL。
	postURL, postFields, postErr := presigner.PresignPost(
		c.Request.Context(), key, contentType, 1, maxSize, service.DefaultPresignTTL)
	if postErr != nil || postURL == "" || len(postFields) == 0 {
		if postErr != nil && !errors.Is(postErr, service.ErrPresignNotSupported) {
			slog.Warn("presign post policy failed", "err", postErr.Error(), "kind", kind)
		}
		c.JSON(200, gin.H{"supported": false, "kind": kind})
		return
	}
	c.JSON(200, gin.H{
		"supported":       true,
		"kind":            kind,
		"key":             key,
		"publicUrl":       publicURL,
		"contentType":     contentType,
		"expiresIn":       int(service.DefaultPresignTTL.Seconds()),
		"postUrl":         postURL,
		"postFields":      postFields,
		"preferredMethod": "POST",
	})
}
