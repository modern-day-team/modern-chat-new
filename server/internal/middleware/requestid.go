package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
)

// RequestIDHeader 是贯穿反代、应用与前端错误提示的关联 ID 头。
const RequestIDHeader = "X-Request-Id"

// requestIDKey 是 gin.Context 中的键名。
const requestIDKey = "request_id"

// 只接受字母数字与 . _ -，长度 8–64。
//
// 这不是洁癖：`X-Request-Id` 会原样写进日志行与响应头，
// 允许换行符等于允许攻击者伪造一条假日志（日志注入），
// 允许引号则可以让结构化字段错位。
var requestIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{8,64}$`)

type requestIDCtxKey struct{}

// RequestID 为每个请求确定一个关联 ID：上游（Nginx / 网关）带了合法的
// `X-Request-Id` 就沿用，便于把反代访问日志与应用日志对上；不合法或缺失时
// 用 crypto/rand 生成。
//
// 必须注册在 Logger 之前，否则日志里拿不到 ID。
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := strings.TrimSpace(c.GetHeader(RequestIDHeader))
		if !requestIDRe.MatchString(id) {
			id = newRequestID()
		}
		c.Set(requestIDKey, id)
		// 回写响应头：用户反馈问题时截图/复制这个值，运维就能直接 grep 到整条链路。
		c.Header(RequestIDHeader, id)
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), requestIDCtxKey{}, id))
		c.Next()
	}
}

// RequestIDFrom 从 gin.Context 取当前请求的关联 ID（没有则返回空串）。
func RequestIDFrom(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if v, ok := c.Get(requestIDKey); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// RequestIDFromContext 从标准 context 取关联 ID，供不依赖 gin 的 service 使用。
func RequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if s, ok := ctx.Value(requestIDCtxKey{}).(string); ok {
		return s
	}
	return ""
}

// newRequestID 生成 16 字节随机 ID 的十六进制表示（32 字符）。
// 不用时间戳拼机器名：「猜得到下一个 ID」本身就是不必要的暴露面。
func newRequestID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand 失败时退化到固定值而不是空串：空串会让所有请求看起来一样。
		return "0000000000000000"
	}
	return hex.EncodeToString(buf)
}
