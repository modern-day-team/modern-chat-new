package chat

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// E2EEHandler 端到端加密元数据接口。服务端只搬运公钥与密文，无法解密。
type E2EEHandler struct {
	e2ee  *store.E2EEStore
	convs *store.ConversationStore
}

func NewE2EEHandler(e2ee *store.E2EEStore, convs *store.ConversationStore) *E2EEHandler {
	return &E2EEHandler{e2ee: e2ee, convs: convs}
}

// requireMemberE2EE 校验当前用户是会话成员；返回会话 id 与错误响应。
func (h *E2EEHandler) requireMemberE2EE(c *gin.Context, convID uint) bool {
	me := middleware.UserFrom(c)
	if me == nil {
		httpx.Fail(c, http.StatusUnauthorized, "请先登录")
		return false
	}
	member, err := h.convs.MemberOf(convID, me.ID)
	if err != nil || member == nil {
		httpx.Fail(c, http.StatusForbidden, "你不是该会话成员")
		return false
	}
	return true
}

// PutIdentity 上传身份公钥与口令加密的私钥备份。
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
func (h *E2EEHandler) GetIdentity(c *gin.Context) {
	me := middleware.UserFrom(c)
	backup, ok, err := h.e2ee.GetBackup(me.ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if !ok {
		c.JSON(http.StatusOK, gin.H{"backup": "", "registered": false})
		return
	}
	c.JSON(http.StatusOK, gin.H{"backup": backup, "registered": true})
}

// GetIdentities 批量取成员公钥。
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
func (h *E2EEHandler) PutConvKeys(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok || !h.requireMemberE2EE(c, convID) {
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
	_ = me
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// GetConvKey 取当前用户在某会话的会话密钥封装。
func (h *E2EEHandler) GetConvKey(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok || !h.requireMemberE2EE(c, convID) {
		return
	}
	me := middleware.UserFrom(c)
	row, err := h.e2ee.GetConvKeyFor(convID, me.ID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	enabled, err := h.e2ee.IsEnabled(convID)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	if row == nil {
		c.JSON(http.StatusOK, gin.H{"enabled": enabled, "found": false})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"enabled": enabled, "found": true,
		"fromPublicKey": row.FromPublicKey, "wrappedKey": row.WrappedKey,
	})
}

// SetEnabled 开启/关闭会话 E2EE（仅成员；关闭不删除已存密钥）。
func (h *E2EEHandler) SetEnabled(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok || !h.requireMemberE2EE(c, convID) {
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	if err := h.e2ee.SetEnabled(convID, req.Enabled); err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "enabled": req.Enabled})
}

// PutProtectedURLs 上报加密会话引用的媒体 URL，加入 GC 保护集。
func (h *E2EEHandler) PutProtectedURLs(c *gin.Context) {
	convID, ok := httpx.ParseConvID(c)
	if !ok || !h.requireMemberE2EE(c, convID) {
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
	clean := make([]string, 0, len(req.URLs))
	for _, u := range req.URLs {
		if strings.HasPrefix(u, "/uploads/") && !strings.Contains(u, "..") && len(u) <= 512 {
			clean = append(clean, u)
		}
	}
	if err := h.e2ee.AddProtectedURLs(convID, clean); err != nil {
		httpx.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}
