package auth

// 兼容层：让从 handler 包迁出的文件继续使用小写 helper 名称，拆包期间零调用点改动。
// Phase 2 完成后可把这些包装收敛到 internal/httpx 并逐步删除。

import (
	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
)

type Notifier = httpx.Notifier

const (
	maxAvatarLen      = httpx.MaxAvatarLen
	maxAvatarThumbLen = httpx.MaxAvatarThumbLen
)

func fail(c *gin.Context, status int, msg string) { httpx.Fail(c, status, msg) }
func internal(c *gin.Context, err error)          { httpx.Internal(c, err) }
func bind(c *gin.Context, obj any) bool           { return httpx.Bind(c, obj) }
func nonNil[T any](s []T) []T                     { return httpx.NonNil(s) }
func clientErr(err error, fallback string) string { return httpx.ClientErr(err, fallback) }
func convMetaFrame(convID uint) gin.H             { return httpx.ConvMetaFrame(convID) }
func parseConvID(c *gin.Context) (uint, bool)     { return httpx.ParseConvID(c) }
func parseMessageID(c *gin.Context) (uint, bool)  { return httpx.ParseMessageID(c) }
func parseUserID(c *gin.Context) (uint, bool)     { return httpx.ParseUserID(c) }
func parseUint64(s string) uint64                 { return httpx.ParseUint64(s) }
func parseUint64Default(s string, def int) int    { return httpx.ParseUint64Default(s, def) }
func parsePaging(c *gin.Context) (int, int)       { return httpx.ParsePaging(c) }
func randomToken(n int) string                    { return httpx.RandomToken(n) }
func hashPassword(s string) (string, error)       { return httpx.HashPassword(s) }
func randomPassword(n int) string                 { return httpx.RandomPassword(n) }
func validAvatarDataURL(s string) bool            { return httpx.ValidAvatarDataURL(s) }
func validAvatarThumbDataURL(s string) bool       { return httpx.ValidAvatarThumbDataURL(s) }
func validateUsername(s string) string            { return httpx.ValidateUsername(s) }
func validatePassword(s string) string            { return httpx.ValidatePassword(s) }
func validateNickname(s string) string            { return httpx.ValidateNickname(s) }
func validateEmail(s string) string               { return httpx.ValidateEmail(s) }
func without(ids []uint, exclude uint) []uint     { return httpx.Without(ids, exclude) }

func notifyFor(c *gin.Context) httpx.Notifier { return httpx.NotifyFor(c) }
