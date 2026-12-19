package httpx

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/passhash"
)

// hashPassword 统一口令哈希入口（Argon2id；历史 bcrypt 由 passhash 兼容校验）。
func hashPassword(s string) (string, error) {
	return passhash.Hash(s)
}

var (
	usernameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{3,20}$`)
	emailRe    = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
)

// fail 统一错误响应（§5）。
func fail(c *gin.Context, status int, msg string) {
	c.JSON(status, gin.H{"error": msg})
}

// nonNil 把 nil slice 归一为空数组：列表接口恒返回 []，不能是 null。
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// clientErr 收敛底层错误文案：剥掉哨兵错误的英文前缀，无法归一时用中文兜底。
// 细节仍由调用点的服务端日志保留，不回显给客户端。
func clientErr(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	msg := strings.TrimSpace(err.Error())
	for _, prefix := range []string{"invalid plugin: ", "invalid server plugin manifest: "} {
		msg = strings.TrimPrefix(msg, prefix)
	}
	if msg == "" || msg == "invalid plugin" || msg == "invalid server plugin manifest" {
		return fallback
	}
	return msg
}

// bind 解析 JSON 请求体，失败回 400。
func bind(c *gin.Context, obj any) bool {
	if err := c.ShouldBindJSON(obj); err != nil {
		// 请求体超过中间件上限：返回 413 而不是笼统的 400，
		// 便于客户端区分「格式错」与「太大」。
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			fail(c, http.StatusRequestEntityTooLarge, "请求体过大")
			return false
		}
		fail(c, http.StatusBadRequest, "请求格式错误")
		return false
	}
	return true
}

// validateUsername 3-20 位字母数字下划线连字符。
func validateUsername(s string) string {
	if !usernameRe.MatchString(s) {
		return "用户名需为 3-20 位字母、数字、下划线或连字符"
	}
	return ""
}

// validatePassword 6-72 字节。
//
// 72 是 bcrypt 的历史上限（超出部分被静默截断），现有算法已换成 Argon2id、
// 不再有该限制，但这里**故意保持 72**：放宽下限没有实际收益，却会让
// 「同一口令在旧 bcrypt 账号上只比较前 72 字节」这类边界继续存在于文档之外。
// 要放宽时请同时更新后端需求规格与前端输入校验。
func validatePassword(s string) string {
	n := len(s)
	if n < 6 {
		return "密码至少 6 位"
	}
	if n > 72 {
		return "密码最长 72 位"
	}
	return ""
}

// convMetaFrame 会话元信息变更（成员 / 群名 / 公告 / 退群踢人）。
//
// 必须与「仅有一条新消息」的 conv_change 区分开：客户端收到 meta 帧才重拉
// 成员与群文件，否则每来一条消息都会触发两次接口请求。
func convMetaFrame(convID uint) gin.H {
	return gin.H{"type": "conv_change", "convId": convID, "meta": true}
}

// validateNickname 1-20（trim 后）。
func validateNickname(s string) string {
	t := strings.TrimSpace(s)
	if len([]rune(t)) < 1 || len([]rune(t)) > 20 {
		return "昵称需为 1-20 个字符"
	}
	return ""
}

// validateEmail 可空；非空需合法。
// maxAvatarLen 头像 data URL 字符上限（约 256KB 二进制）。
const maxAvatarLen = 512 * 1024

var avatarDataURLRe = regexp.MustCompile(`^data:image/(png|jpeg|webp);base64,[A-Za-z0-9+/=]+$`)

// validAvatarDataURL 校验头像：仅允许 png/jpeg/webp 的 base64 data URL，且不超长。
// 头像由前端压缩到 256×256 后提交，服务端不再做图像处理。
func validAvatarDataURL(s string) bool {
	if len(s) > maxAvatarLen {
		return false
	}
	return avatarDataURLRe.MatchString(s)
}

// maxAvatarThumbLen 64×64 webp q0.7 的 base64 通常 1–4KB，16KB 足够宽裕。
const maxAvatarThumbLen = 16 * 1024

// validAvatarThumbDataURL 校验缩略图：与头像同样的 MIME 白名单，长度收紧到 16KB。
func validAvatarThumbDataURL(s string) bool {
	if len(s) > maxAvatarThumbLen {
		return false
	}
	return avatarDataURLRe.MatchString(s)
}

func validateEmail(s string) string {
	if s == "" {
		return ""
	}
	if len(s) > 254 || !emailRe.MatchString(s) {
		return "邮箱格式不正确"
	}
	return ""
}

// internal 500 统一响应，细节进日志。
//
// 所有 handler 的「未预期错误」都走这里，避免把底层错误文本回显给客户端。
func internal(c *gin.Context, err error) {
	if err == nil {
		// 调用方常见写法 if err != nil || u == nil { httpx.Internal(c, err) }：
		// u == nil 时 err 为 nil，直接 err.Error() 会 panic。
		err = errors.New("unknown error (nil error passed to Internal)")
	}
	slog.Error("internal error", "path", c.Request.URL.Path, "err", err.Error())
	fail(c, http.StatusInternalServerError, "服务器开小差了，请稍后再试")
}

// randomToken 生成 nBytes 字节随机数的 hex 串（长度 2*nBytes）。
func randomToken(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// ---- 路由参数与查询串解析 ----

// parseConvID 解析路径参数 :id 为会话 ID。
func parseConvID(c *gin.Context) (uint, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "会话 id 不合法")
		return 0, false
	}
	return uint(id), true
}

// parseMessageID 解析路径参数 :messageId 为消息 ID。
func parseMessageID(c *gin.Context) (uint, bool) {
	id, err := strconv.ParseUint(c.Param("messageId"), 10, 32)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "消息 id 不合法")
		return 0, false
	}
	return uint(id), true
}

// parseUint64 宽松解析：非法值按 0 处理（用于可选游标参数）。
func parseUint64(s string) uint64 {
	n, _ := strconv.ParseUint(s, 10, 64)
	return n
}

// ParseUint32 解析十进制无符号整数并限制在 32 位内（非法或越界返回 0）。
//
// 路径/查询串里的 ID 用它：直接 ParseUint(..., 64) 再转 uint 在 32 位平台上
// 会静默截断，先按 32 位解析可从入口就拒绝越界值。
func ParseUint32(s string) uint {
	n, err := strconv.ParseUint(s, 10, 32)
	if err != nil {
		return 0
	}
	return uint(n)
}

// parseUint64Default 宽松解析并带默认值（用于可选 limit/page 参数）。
func parseUint64Default(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// parsePaging 解析 page/pageSize 并钳制到 [1,100]，默认 1/20。
//
// 后台列表接口统一口径，避免每个 handler 各写一遍钳制逻辑。
func parsePaging(c *gin.Context) (page, pageSize int) {
	page = parseUint64Default(c.Query("page"), 1)
	pageSize = parseUint64Default(c.Query("pageSize"), 20)
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	return page, pageSize
}

// without 返回删掉 exclude 后的新切片（不修改入参）。
func without(ids []uint, exclude uint) []uint {
	out := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id != exclude {
			out = append(out, id)
		}
	}
	return out
}

// parseUserID 解析路径参数 :id 为用户 ID。
func parseUserID(c *gin.Context) (uint, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil || id == 0 {
		fail(c, http.StatusBadRequest, "用户 id 不合法")
		return 0, false
	}
	return uint(id), true
}

const passwordAlphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// randomPassword 生成 n 位随机密码（去除易混字符）。
func randomPassword(n int) string {
	out := make([]byte, n)
	max := big.NewInt(int64(len(passwordAlphabet)))
	for i := range out {
		r, err := rand.Int(rand.Reader, max)
		if err != nil {
			panic("crypto/rand unavailable: " + err.Error())
		}
		out[i] = passwordAlphabet[r.Int64()]
	}
	return string(out)
}

// ---- 导出包装：供 internal/api/<domain> 子包复用，避免拆包时改 600+ 调用点 ----

const (
	MaxAvatarLen      = maxAvatarLen
	MaxAvatarThumbLen = maxAvatarThumbLen
)

func Fail(c *gin.Context, status int, msg string) { fail(c, status, msg) }
func Internal(c *gin.Context, err error)          { internal(c, err) }
func Bind(c *gin.Context, obj any) bool           { return bind(c, obj) }
func NonNil[T any](s []T) []T                     { return nonNil(s) }
func ClientErr(err error, fallback string) string { return clientErr(err, fallback) }
func ConvMetaFrame(convID uint) gin.H             { return convMetaFrame(convID) }
func ParseConvID(c *gin.Context) (uint, bool)     { return parseConvID(c) }
func ParseMessageID(c *gin.Context) (uint, bool)  { return parseMessageID(c) }
func ParseUserID(c *gin.Context) (uint, bool)     { return parseUserID(c) }
func ParseUint64(s string) uint64                 { return parseUint64(s) }

// ParseUint32Slice 解析逗号分隔的 32 位无符号整数列表（非法项跳过）。
func ParseUint32Slice(s string) ([]uint, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	out := make([]uint, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.ParseUint(strings.TrimSpace(p), 10, 32)
		if err != nil {
			return nil, err
		}
		out = append(out, uint(n))
	}
	return out, nil
}
func ParseUint64Default(s string, def int) int        { return parseUint64Default(s, def) }
func ParsePaging(c *gin.Context) (page, pageSize int) { return parsePaging(c) }
func RandomToken(nBytes int) string                   { return randomToken(nBytes) }
func HashPassword(s string) (string, error)           { return hashPassword(s) }
func RandomPassword(n int) string                     { return randomPassword(n) }
func ValidAvatarDataURL(s string) bool                { return validAvatarDataURL(s) }
func ValidAvatarThumbDataURL(s string) bool           { return validAvatarThumbDataURL(s) }
func ValidateUsername(s string) string                { return validateUsername(s) }
func ValidatePassword(s string) string                { return validatePassword(s) }
func ValidateNickname(s string) string                { return validateNickname(s) }
func ValidateEmail(s string) string                   { return validateEmail(s) }
func Without(ids []uint, exclude uint) []uint         { return without(ids, exclude) }
