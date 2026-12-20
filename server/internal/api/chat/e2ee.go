package chat

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// escrowKeySource 会话密钥托管能力（方便 handler 单测注入 fake）。
type escrowKeySource interface {
	GlobalEnabled() bool
	EnsureConvKeyVersion(convID uint) ([]byte, uint, error)
	ConvKeyVersion(convID uint) ([]byte, uint, bool, error)
	ConvKeyVersions(convID uint) (map[uint][]byte, uint, error)
	RotateConvKey(convID uint) (uint, []byte, error)
}

// E2EEHandler 端到端加密元数据接口。启用托管后服务端持有会话密钥托管副本，
// 成员从 GetConvKey 直接取回明文会话密钥，管理后台可用同一密钥解密群消息。
type E2EEHandler struct {
	e2ee   *store.E2EEStore
	convs  *store.ConversationStore
	audits *store.AuditStore
	escrow escrowKeySource
}

func NewE2EEHandler(e2ee *store.E2EEStore, convs *store.ConversationStore, audits *store.AuditStore) *E2EEHandler {
	return &E2EEHandler{e2ee: e2ee, convs: convs, audits: audits}
}

// WithEscrow 注入会话密钥托管器（方案 A）。
func (h *E2EEHandler) WithEscrow(escrow escrowKeySource) *E2EEHandler {
	h.escrow = escrow
	return h
}

// convKeyForResponse 决定下发的托管密钥：开启时允许生成并封存，关闭时只读已有密钥
// （换设备解密历史用），不得生成新密钥；错误只记日志不阻断响应。
func (h *E2EEHandler) convKeyForResponse(convID uint, enabled bool) (string, uint, bool) {
	if h.escrow == nil {
		return "", 0, false
	}
	if enabled {
		ck, keyID, err := h.escrow.EnsureConvKeyVersion(convID)
		if err != nil {
			slog.Warn("e2ee escrow ensure key failed", "conv", convID, "err", err.Error())
			return "", 0, false
		}
		return base64.RawURLEncoding.EncodeToString(ck), keyID, true
	}
	ck, keyID, ok, err := h.escrow.ConvKeyVersion(convID)
	if err != nil {
		slog.Warn("e2ee escrow read history key failed", "conv", convID, "err", err.Error())
		return "", 0, false
	}
	if !ok {
		return "", 0, false
	}
	return base64.RawURLEncoding.EncodeToString(ck), keyID, true
}

// requireMemberE2EE 校验当前用户是会话成员，并返回成员记录（含角色）。
func (h *E2EEHandler) requireMemberE2EE(c *gin.Context, convID uint) (*model.ConversationMember, bool) {
	me := middleware.UserFrom(c)
	if me == nil {
		httpx.Fail(c, http.StatusUnauthorized, "请先登录")
		return nil, false
	}
	member, err := h.convs.MemberOf(convID, me.ID)
	if err != nil {
		// 数据库故障不能当成「不是成员」返回 403，否则权限判断被真实故障掩盖。
		slog.Error("e2ee membership lookup failed", "conv", convID, "uid", me.ID, "err", err.Error())
		httpx.Internal(c, err)
		return nil, false
	}
	if member == nil {
		httpx.Fail(c, http.StatusForbidden, "你不是该会话成员")
		return nil, false
	}
	return member, true
}

// PutIdentity 上传身份公钥与口令加密的私钥备份。
//
// 已废弃（仅兼容旧数据）：旧版 X25519 身份路径，新功能使用托管会话密钥。
func (h *E2EEHandler) PutIdentity(c *gin.Context) {
	me := middleware.UserFrom(c)
	var req struct {
		PublicKey string `json:"publicKey" binding:"required"`
		Backup    string `json:"backup" binding:"required"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	// base64url 公钥解码后必须恰好 32 字节（X25519）；备份 blob 限长防滥用。
	pk, ok := decodePublicKey(req.PublicKey)
	if !ok {
		httpx.Fail(c, http.StatusBadRequest, "身份公钥格式错误")
		return
	}
	if len(pk) != 32 || len(req.Backup) > 8192 {
		httpx.Fail(c, http.StatusBadRequest, "身份公钥或备份不合法")
		return
	}
	if err := h.e2ee.PutIdentity(me.ID, req.PublicKey, req.Backup); err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// decodePublicKey 严格 base64url 解码（无填充、无 +/）。
func decodePublicKey(s string) ([]byte, bool) {
	if s == "" || strings.ContainsAny(s, "+/=") {
		return nil, false
	}
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	for _, ch := range s {
		if !strings.ContainsRune(alphabet, ch) {
			return nil, false
		}
	}
	// 32 字节 -> 43 个 base64url 字符
	if len(s) != 43 {
		return nil, false
	}
	out := make([]byte, 32)
	acc, n := 0, 0
	oi := 0
	for _, ch := range s {
		acc = (acc << 6) | strings.IndexRune(alphabet, ch)
		n += 6
		if n >= 8 {
			n -= 8
			out[oi] = byte(acc >> n)
			oi++
			acc &= (1 << n) - 1
		}
	}
	return out, oi == 32
}

// GetIdentity 取自己的私钥备份 blob（跨设备恢复用）。
//
// 已废弃（仅兼容旧数据）：旧版 X25519 身份路径。
func (h *E2EEHandler) GetIdentity(c *gin.Context) {
	me := middleware.UserFrom(c)
	backup, ok, err := h.e2ee.GetBackup(me.ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if !ok {
		c.JSON(http.StatusOK, gin.H{"backup": "", "publicKey": "", "registered": false})
		return
	}
	// 一并返回已注册公钥，供跨设备恢复时校验备份解出的身份是否一致。
	pubs, err := h.e2ee.GetIdentities([]uint{me.ID})
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"backup": backup, "publicKey": pubs[me.ID], "registered": true})
}

// GetIdentities 批量取成员公钥。
//
// 已废弃（仅兼容旧数据）：旧版 X25519 身份路径。
func (h *E2EEHandler) GetIdentities(c *gin.Context) {
	ids, err := httpx.ParseUint32Slice(c.Query("userIds"))
	if err != nil || len(ids) == 0 || len(ids) > 500 {
		httpx.Fail(c, http.StatusBadRequest, "userIds 不合法（最多 500 个）")
		return
	}
	pubs, err := h.e2ee.GetIdentities(ids)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"identities": pubs})
}

// PutConvKeys 分发会话密钥封装（会话成员可调用；校验每个目标成员都真实在会话里）。
//
// 已废弃（仅兼容旧数据）：旧版逐成员包装路径，托管模式下无需调用。
func (h *E2EEHandler) PutConvKeys(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if _, okMember := h.requireMemberE2EE(c, convID); !ok || !okMember {
		return
	}
	me := middleware.UserFrom(c)
	var req struct {
		FromPublicKey string `json:"fromPublicKey" binding:"required"`
		Keys          []struct {
			ToUserID   uint   `json:"toUserId"`
			WrappedKey string `json:"wrappedKey"`
		} `json:"keys" binding:"required"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	if len(req.Keys) == 0 || len(req.Keys) > 500 {
		httpx.Fail(c, http.StatusBadRequest, "keys 数量不合法")
		return
	}
	if pk, valid := decodePublicKey(req.FromPublicKey); !valid || len(pk) != 32 {
		httpx.Fail(c, http.StatusBadRequest, "包装方公钥格式错误")
		return
	}
	// 来源公钥必须绑定到调用者已注册的加密身份，否则成员可冒充他人分发会话密钥。
	registered, err := h.e2ee.GetIdentities([]uint{me.ID})
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if registered[me.ID] != req.FromPublicKey {
		httpx.Fail(c, http.StatusForbidden, "包装方公钥与已注册加密身份不一致")
		return
	}
	memberIDs, err := h.convs.MemberUserIDs(convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	inConv := make(map[uint]bool, len(memberIDs))
	for _, id := range memberIDs {
		inConv[id] = true
	}
	entries := make([]store.E2EEKeyEntry, 0, len(req.Keys))
	seen := make(map[uint]bool, len(req.Keys))
	for _, k := range req.Keys {
		if !inConv[k.ToUserID] || seen[k.ToUserID] || k.ToUserID == 0 || len(k.WrappedKey) == 0 || len(k.WrappedKey) > 8192 {
			httpx.Fail(c, http.StatusBadRequest, "会话密钥封装的目标成员不合法")
			return
		}
		seen[k.ToUserID] = true
		entries = append(entries, store.E2EEKeyEntry{ToUserID: k.ToUserID, WrappedKey: k.WrappedKey})
	}
	if err := h.e2ee.PutConvKeys(convID, req.FromPublicKey, entries); err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// GetConvKey 取当前用户在某会话的会话密钥封装。
func (h *E2EEHandler) GetConvKey(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	me := middleware.UserFrom(c)
	if me == nil {
		httpx.Fail(c, http.StatusUnauthorized, "请先登录")
		return
	}
	// 一次 JOIN 同时拿到成员归属、会话开关与旧版 wrapped key（原三次查询）。
	lookup, err := h.e2ee.LookupConvKey(convID, me.ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if lookup == nil {
		httpx.Fail(c, http.StatusForbidden, "你不是该会话成员")
		return
	}
	enabled := lookup.Enabled
	// 有效开关 = 会话标记 && 管理端全局开关 e2ee.enabled
	if h.escrow != nil && !h.escrow.GlobalEnabled() {
		enabled = false
	}
	resp := gin.H{"enabled": enabled, "found": false}
	// 方案 A：服务端托管会话密钥，成员登录后可直接取回（无需口令身份与成员间封装）。
	// 关闭会话/全局加密后仍下发已有的托管 CK（只读不生成），供换设备解密历史密文。
	if key, keyID, ok := h.convKeyForResponse(convID, enabled); ok {
		resp["key"] = key
		resp["keyId"] = keyID
		if h.escrow != nil {
			if versions, currentID, vErr := h.escrow.ConvKeyVersions(convID); vErr == nil && len(versions) > 0 {
				ids := make([]uint, 0, len(versions))
				for id := range versions {
					ids = append(ids, id)
				}
				sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
				list := make([]gin.H, 0, len(ids))
				for _, id := range ids {
					list = append(list, gin.H{
						"keyId": id,
						"key":   base64.RawURLEncoding.EncodeToString(versions[id]),
					})
				}
				resp["keys"] = list
				if currentID > 0 {
					resp["keyId"] = currentID
				}
			} else if vErr != nil {
				slog.Warn("e2ee escrow list key versions failed", "conv", convID, "err", vErr.Error())
			}
		}
	}
	if !lookup.HasLegacy {
		c.JSON(http.StatusOK, resp)
		return
	}
	resp["found"] = true
	resp["fromPublicKey"] = lookup.FromPublicKey
	resp["wrappedKey"] = lookup.WrappedKey
	c.JSON(http.StatusOK, resp)
}

// convKeyRotateGate 校验轮换权限与加密开关；返回 0 表示允许。
func convKeyRotateGate(convType int8, role string, enabled bool) (int, string) {
	if !enabled {
		return http.StatusConflict, "会话未开启端到端加密"
	}
	if convType == 2 && role != "owner" && role != "admin" {
		return http.StatusForbidden, "仅群主或管理员可轮换会话密钥"
	}
	return 0, ""
}

// RotateConvKey 手动轮换会话当前密钥（群聊限群主/管理员，单聊成员可调用）：
// 旧当前密钥封存进历史版本表，新消息用新版本号加密，随后广播 e2ee_state 让客户端重取密钥。
func (h *E2EEHandler) RotateConvKey(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok {
		return
	}
	member, okMember := h.requireMemberE2EE(c, convID)
	if !okMember {
		return
	}
	me := middleware.UserFrom(c)
	conv, err := h.convs.ByID(convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if conv == nil {
		httpx.Fail(c, http.StatusNotFound, "会话不存在")
		return
	}
	if h.escrow == nil {
		httpx.Fail(c, http.StatusServiceUnavailable, "未启用会话密钥托管")
		return
	}
	effectiveEnabled, err := h.e2ee.IsEnabled(convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if h.escrow != nil && !h.escrow.GlobalEnabled() {
		effectiveEnabled = false
	}
	if status, msg := convKeyRotateGate(conv.Type, member.Role, effectiveEnabled); status != 0 {
		httpx.Fail(c, status, msg)
		return
	}
	keyID, _, err := h.escrow.RotateConvKey(convID)
	if err != nil {
		slog.Warn("e2ee rotate conv key failed", "conv", convID, "err", err.Error())
		httpx.Internal(c, err)
		return
	}
	if ids, err := h.convs.MemberUserIDs(convID); err != nil {
		slog.Warn("e2ee rotate broadcast: load members failed", "conv", convID, "err", err.Error())
	} else {
		// 复用 e2ee_state（enabled=true）：客户端收到后清理缓存并重新取回含新版本的密钥列表
		httpx.NotifyFor(c).ToUsers(ids, gin.H{
			"type": "e2ee_state", "convId": convID, "enabled": true, "byUserId": me.ID,
		})
	}
	if h.audits != nil {
		if err := h.audits.Record(store.AuditEntry{
			AdminID: me.ID, Action: "e2ee_rotate", TargetType: "conversation",
			TargetID: convID, Detail: fmt.Sprintf("keyId=%d by=%d", keyID, me.ID), IP: c.ClientIP(),
		}); err != nil {
			slog.Warn("e2ee rotate audit write failed", "conv", convID, "err", err.Error())
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "keyId": keyID})
}

// shouldRotateConvKey 重新开启 E2EE 且会话尚无历史密文时才安全轮换 CK；
// 已有密文时必须保留旧 CK，否则历史消息将无法解密（完整周期轮换需 enc2. 密钥版本信封）。
func shouldRotateConvKey(wasEnabled, willEnable, hasEncrypted bool) bool {
	return willEnable && !wasEnabled && !hasEncrypted
}

// canDisableE2EE 关闭会话 E2EE 的权限：单聊两名成员对等（成员行角色恒为 member，
// 永远不会出现 owner/admin），任一成员可关闭；群聊关闭会让全体成员回落到明文，
// 仅群主/管理员可触发。
func canDisableE2EE(convType int8, role string) bool {
	if convType == 1 {
		return true
	}
	return role == "owner" || role == "admin"
}

// SetEnabled 开启/关闭会话 E2EE（开启限成员；关闭单聊限成员、群聊限群主/管理员；
// 关闭不删除已存密钥）。
func (h *E2EEHandler) SetEnabled(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	member, okMember := h.requireMemberE2EE(c, convID)
	if !ok || !okMember {
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	if !req.Enabled {
		// 关闭会让全会话回落到明文：群聊限群主/管理员，单聊任一成员可关。
		conv, err := h.convs.ByID(convID)
		if err != nil {
			httpx.Internal(c, err)
			return
		}
		if conv == nil {
			httpx.Fail(c, http.StatusNotFound, "会话不存在")
			return
		}
		if !canDisableE2EE(conv.Type, member.Role) {
			httpx.Fail(c, http.StatusForbidden, "仅群主或管理员可关闭端到端加密")
			return
		}
	}
	me := middleware.UserFrom(c)
	wasEnabled, err := h.e2ee.IsEnabled(convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	rotate := false
	if req.Enabled && !wasEnabled {
		hasEncrypted, hErr := h.e2ee.HasEncryptedMessages(convID)
		if hErr != nil {
			httpx.Internal(c, hErr)
			return
		}
		rotate = shouldRotateConvKey(wasEnabled, req.Enabled, hasEncrypted)
	}
	if err := h.e2ee.SetEnabledWithRotate(convID, req.Enabled, rotate); err != nil {
		httpx.Internal(c, err)
		return
	}
	if rotate && h.escrow != nil {
		if inv, ok := h.escrow.(interface{ InvalidateConvKey(uint) }); ok {
			inv.InvalidateConvKey(convID)
		}
	}
	// 状态变化必须广播：否则其他成员继续按加密态发送，服务端却已开始明文处理。
	ids, err := h.convs.MemberUserIDs(convID)
	if err != nil {
		slog.Warn("e2ee state broadcast: load members failed", "conv", convID, "err", err.Error())
	} else {
		httpx.NotifyFor(c).ToUsers(ids, gin.H{
			"type": "e2ee_state", "convId": convID, "enabled": req.Enabled, "byUserId": me.ID,
		})
	}
	if h.audits != nil {
		if err := h.audits.Record(store.AuditEntry{
			AdminID: me.ID, Action: "e2ee_toggle", TargetType: "conversation",
			TargetID: convID, Detail: fmt.Sprintf("enabled=%t by=%d", req.Enabled, me.ID), IP: c.ClientIP(),
		}); err != nil {
			slog.Warn("e2ee toggle audit write failed", "conv", convID, "err", err.Error())
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "enabled": req.Enabled})
}

// protectedURLRe 只接受规范化的 /uploads/ 路径（禁止 ..、双斜杠、外链）。
var protectedURLRe = regexp.MustCompile(`^/uploads/[A-Za-z0-9._~%/-]+$`)

// sanitizeProtectedURLs 去重并过滤不合法的媒体 URL（单次最多 100 个）。
func sanitizeProtectedURLs(urls []string) []string {
	seen := make(map[string]bool, len(urls))
	clean := make([]string, 0, len(urls))
	for _, u := range urls {
		if len(u) > 512 || !protectedURLRe.MatchString(u) || strings.Contains(u, "..") || strings.Contains(u, "//") {
			continue
		}
		if seen[u] {
			continue
		}
		seen[u] = true
		clean = append(clean, u)
	}
	return clean
}

// PutProtectedURLs 上报加密会话引用的媒体 URL，加入 GC 保护集。
func (h *E2EEHandler) PutProtectedURLs(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if _, okMember := h.requireMemberE2EE(c, convID); !ok || !okMember {
		return
	}
	var req struct {
		URLs []string `json:"urls" binding:"required"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	if len(req.URLs) == 0 || len(req.URLs) > 100 {
		httpx.Fail(c, http.StatusBadRequest, "urls 数量不合法")
		return
	}
	clean := sanitizeProtectedURLs(req.URLs)
	if err := h.e2ee.AddProtectedURLs(convID, clean); err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
