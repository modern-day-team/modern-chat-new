package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
)

// ErrPresignNotSupported 表示当前存储后端不支持浏览器直传（例如本地磁盘）。
var ErrPresignNotSupported = errors.New("storage does not support presigned upload")

const (
	// DefaultPresignTTL 预签名 URL 的有效期。
	DefaultPresignTTL = 15 * time.Minute
	// MaxPresignTTL 预签名 URL 允许的最长有效期。
	MaxPresignTTL = 7 * 24 * time.Hour
)

// Presigner 让浏览器把文件直传到存储后端，服务端只签发一次性上传凭据。
type Presigner interface {
	// PresignPut 返回一个 HTTP PUT 到 key 的预签名地址（兼容旧客户端，不绑定长度）。
	PresignPut(ctx context.Context, key, contentType string, ttl time.Duration) (string, error)
	// PresignPost 返回带 content-length-range 的 POST policy，新客户端优先使用。
	PresignPost(ctx context.Context, key, contentType string, minSize, maxSize int64, ttl time.Duration) (string, map[string]string, error)
}

// PublicURLer 把存储 key 还原为浏览器可访问的公网地址。
type PublicURLer interface {
	PublicURL(key string) string
}

// extMime 是直传允许的扩展名白名单，避免客户端写入任意后缀。
var extMime = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".webp": "image/webp",
	".gif":  "image/gif",
	".mp3":  "audio/mpeg",
	".m4a":  "audio/mp4",
	".aac":  "audio/aac",
	".ogg":  "audio/ogg",
	".opus": "audio/opus",
	".wav":  "audio/wav",
	".webm": "video/webm",
	".mp4":  "video/mp4",
	".mov":  "video/quicktime",
	".m4v":  "video/x-m4v",
	".pdf":  "application/pdf",
	".zip":  "application/zip",
	".txt":  "text/plain",
	".json": "application/json",
}

// mimeExt 是 contentType 到扩展名的反向映射，用于客户端只给 contentType 的情况。
var mimeExt = map[string]string{
	"image/jpeg":       ".jpg",
	"image/png":        ".png",
	"image/webp":       ".webp",
	"image/gif":        ".gif",
	"audio/mpeg":       ".mp3",
	"audio/mp4":        ".m4a",
	"audio/aac":        ".aac",
	"audio/ogg":        ".ogg",
	"audio/opus":       ".opus",
	"audio/wav":        ".wav",
	"audio/webm":       ".webm",
	"video/webm":       ".webm",
	"video/mp4":        ".mp4",
	"video/quicktime":  ".mov",
	"video/x-m4v":      ".m4v",
	"application/pdf":  ".pdf",
	"application/zip":  ".zip",
	"text/plain":       ".txt",
	"application/json": ".json",
}

// PresignMimeAllowed 校验直传声明的 kind 与解析后的 MIME 是否匹配白名单。
// 与本地 Save 使用同一套类型表：image/音频/视频各走自己的白名单，file 走群文件白名单，
// 明确拒绝 text/html、image/svg+xml 等可在浏览器同源渲染为页面的类型。
func PresignMimeAllowed(kind, mime string) bool {
	mime = strings.ToLower(strings.TrimSpace(mime))
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	switch kind {
	case "image", "sticker":
		_, ok := imageTypes[mime]
		return ok
	case "audio":
		if _, ok := audioTypes[mime]; ok {
			return true
		}
		return mime == "audio/aac" || mime == "audio/opus"
	case "video":
		_, ok := videoTypes[mime]
		return ok
	case "file":
		switch mime {
		case "application/json", "audio/wav", "audio/x-wav", "audio/aac", "audio/opus":
			return true
		}
		_, ok := fileTypes[mime]
		return ok
	}
	return false
}

// PresignKey 生成直传使用的存储 key，并返回应当签入预签名 URL 的 Content-Type。
//
// key 规则与 Storage.Save 保持一致：年/月/随机串+扩展名。文件名只用于取扩展名，
// 不会出现在 key 里，因此客户端无法通过文件名注入路径。
func PresignKey(name, contentType string) (key string, resolvedType string, err error) {
	cleaned := strings.TrimSpace(name)
	cleaned = strings.ReplaceAll(cleaned, "\\", "/")
	cleaned = path.Base(cleaned)
	if cleaned == "." || cleaned == "/" || cleaned == ".." {
		cleaned = ""
	}

	ext := strings.ToLower(path.Ext(cleaned))
	declared := strings.ToLower(strings.TrimSpace(contentType))
	if i := strings.IndexByte(declared, ';'); i >= 0 {
		declared = strings.TrimSpace(declared[:i])
	}

	if ext == "" {
		// 客户端没给扩展名时，用 contentType 推断。
		if guess, ok := mimeExt[declared]; ok {
			ext = guess
		}
	}
	if ext != "" {
		mime, ok := extMime[ext]
		if !ok {
			return "", "", fmt.Errorf("不支持的文件类型：%s", ext)
		}
		// .webm 同时可能是 audio/webm 与 video/webm；客户端声明的 MIME 与扩展名匹配时优先采用，
		// 避免语音消息被写成 video/webm 的 Content-Type。
		if declared != "" && mimeExt[declared] == ext {
			mime = declared
		}
		resolvedType = mime
	}
	if resolvedType == "" {
		if declared == "" {
			return "", "", errors.New("缺少文件类型")
		}
		resolvedType = declared
		if guess, ok := mimeExt[declared]; ok && ext == "" {
			ext = guess
		}
	}
	if ext == "" {
		return "", "", errors.New("缺少文件扩展名")
	}

	now := time.Now()
	key = path.Join(now.Format("2006"), now.Format("01"), randomName()+ext)
	return key, resolvedType, nil
}

// clampPresignTTL 把有效期限制在 (0, MaxPresignTTL] 内。
func clampPresignTTL(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return DefaultPresignTTL
	}
	if ttl > MaxPresignTTL {
		return MaxPresignTTL
	}
	return ttl
}

// PresignPut 为 S3 兼容存储签发 PUT 直传地址。
func (s *S3Storage) PresignPut(ctx context.Context, key, contentType string, ttl time.Duration) (string, error) {
	ttl = clampPresignTTL(ttl)
	// 把 Content-Type 签进预签名头：客户端无法把 PNG 声明改成 text/html 或 image/svg+xml
	// 再 PUT 到同一 URL（对象存储验签会要求请求头与签名一致）。大小仍由 confirm 核验。
	headers := http.Header{}
	if ct := strings.TrimSpace(contentType); ct != "" {
		headers.Set("Content-Type", ct)
	}
	u, err := s.client.PresignHeader(ctx, http.MethodPut, s.bucket, key, ttl, nil, headers)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

// PresignPost 为 S3 兼容存储签发带长度约束的 POST policy。
// POST 策略把 content-length-range 签进 policy，服务端与浏览器都无法绕过，
// 修复 PUT 预签名只绑定 key/Content-Type、客户端可声明小文件后上传大对象的问题。
func (s *S3Storage) PresignPost(ctx context.Context, key, contentType string, minSize, maxSize int64, ttl time.Duration) (string, map[string]string, error) {
	ttl = clampPresignTTL(ttl)
	policy := minio.NewPostPolicy()
	if err := policy.SetBucket(s.bucket); err != nil {
		return "", nil, err
	}
	if err := policy.SetKey(key); err != nil {
		return "", nil, err
	}
	if err := policy.SetContentType(contentType); err != nil {
		return "", nil, err
	}
	if err := policy.SetContentLengthRange(minSize, maxSize); err != nil {
		return "", nil, err
	}
	if err := policy.SetExpires(time.Now().Add(ttl)); err != nil {
		return "", nil, err
	}
	u, fields, err := s.client.PresignedPostPolicy(ctx, policy)
	if err != nil {
		return "", nil, err
	}
	return u.String(), fields, nil
}

// PublicURL 返回 S3 对象的公网访问地址。
func (s *S3Storage) PublicURL(key string) string {
	return strings.TrimRight(s.publicBase, "/") + "/" + strings.TrimLeft(key, "/")
}

// PresignPut 对本地存储永远返回 ErrPresignNotSupported。
func (l *LocalStorage) PresignPut(ctx context.Context, key, contentType string, ttl time.Duration) (string, error) {
	return "", ErrPresignNotSupported
}

// PresignPost 对本地存储永远返回 ErrPresignNotSupported。
func (l *LocalStorage) PresignPost(ctx context.Context, key, contentType string, minSize, maxSize int64, ttl time.Duration) (string, map[string]string, error) {
	return "", nil, ErrPresignNotSupported
}

// PublicURL 返回本地存储的访问地址。
func (l *LocalStorage) PublicURL(key string) string {
	return strings.TrimRight(l.baseURL, "/") + "/" + strings.TrimLeft(key, "/")
}
