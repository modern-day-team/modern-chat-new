package admin

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
)

// CallStats GET /api/admin/call/stats
// 当前语音 / 视频通话中的人数（后台用户管理顶部统计展示）。
func (h *AdminHandler) CallStats(c *gin.Context) {
	st := httpx.NotifyFor(c).CallStats()
	c.JSON(http.StatusOK, gin.H{"voice": st.Voice, "video": st.Video})
}

// DropCalls POST /api/admin/call/drop
// 管理员批量断开通话：scope = all（语音+视频）/ audio（仅语音）/ video（仅视频）。
// 被断开的人会收到 call.ended（reason=admin）与一条提示（含管理员留言）。
func (h *AdminHandler) DropCalls(c *gin.Context) {
	var req struct {
		Scope   string `json:"scope"`
		Message string `json:"message"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	scope := strings.TrimSpace(req.Scope)
	if scope != "all" && scope != "audio" && scope != "video" {
		scope = "all"
	}
	msg := strings.TrimSpace(req.Message)
	text := dropCallMessage(scope, msg)
	dropped := httpx.NotifyFor(c).DropCalls(scope, text)
	admin := middleware.UserFrom(c)
	name := ""
	if admin != nil {
		name = admin.Username
	}
	h.audit(c, "drop_calls", "call", 0, scope,
		"scope="+scope+" voice="+itoa(dropped.Voice)+" video="+itoa(dropped.Video)+" message="+msg)
	c.JSON(http.StatusOK, gin.H{"ok": true, "voice": dropped.Voice, "video": dropped.Video, "operator": name})
}

// DisconnectAll POST /api/admin/disconnect-all
// 断开所有在线连接（WS + 语音 + 视频）；客户端提示后自动重连，不退出登录。
func (h *AdminHandler) DisconnectAll(c *gin.Context) {
	var req struct {
		Message string `json:"message"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	msg := strings.TrimSpace(req.Message)
	text := "服务器主动关闭了与你的连接，请重试！"
	if msg != "" {
		text += "管理员留言：" + msg
	}
	n := httpx.NotifyFor(c).DisconnectAll(text)
	h.audit(c, "disconnect_all", "conn", 0, "all", "conns="+itoa(n)+" message="+msg)
	c.JSON(http.StatusOK, gin.H{"ok": true, "conns": n})
}

// CallConnectionsGET GET /api/admin/call/connections
// 当前全部通话连接（后台「通话管理」列表）：每个参与用户一行，含对端、协议、端口、
// 候选类型与中转类型（TURN / SFU），用于排障与单条断开。
func (h *AdminHandler) CallConnectionsGET(c *gin.Context) {
	list := httpx.NotifyFor(c).CallConnections()
	if list == nil {
		list = []httpx.CallConnectionView{}
	}
	c.JSON(http.StatusOK, gin.H{"connections": list})
}

// DropCallConnectionPOST POST /api/admin/call/drop-conn
// 断开单条连接：body {callId, userId, message}。单聊结束整路，群聊移除该成员；
// 受影响用户会收到 call.ended（reason=admin）与含管理员留言的 notice 提示。
func (h *AdminHandler) DropCallConnectionPOST(c *gin.Context) {
	var req struct {
		CallID  string `json:"callId"`
		UserID  uint   `json:"userId"`
		Message string `json:"message"`
	}
	if !httpx.Bind(c, &req) {
		return
	}
	callID := strings.TrimSpace(req.CallID)
	msg := strings.TrimSpace(req.Message)
	if callID == "" || req.UserID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}
	// 判断媒体类型以拼出对应提示（voice/video）；找不到连接时按 all 提示。
	media := "all"
	for _, conn := range httpx.NotifyFor(c).CallConnections() {
		if conn.CallID == callID {
			if conn.MediaType == "video" {
				media = "video"
			} else {
				media = "audio"
			}
			break
		}
	}
	text := dropCallMessage(media, msg)
	ok := httpx.NotifyFor(c).DropCallConnection(callID, req.UserID, text)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "连接不存在或已断开"})
		return
	}
	admin := middleware.UserFrom(c)
	name := ""
	if admin != nil {
		name = admin.Username
	}
	h.audit(c, "drop_call_conn", "call", req.UserID, callID,
		"callId="+callID+" user="+itoa(int(req.UserID))+" media="+media+" message="+msg)
	c.JSON(http.StatusOK, gin.H{"ok": true, "operator": name})
}

// dropCallMessage 按断开范围拼出用户看到的提示文案。
func dropCallMessage(scope, note string) string {
	var base string
	switch scope {
	case "audio":
		base = "服务器管理员断开了你的语音通话连接，请重试！"
	case "video":
		base = "服务器管理员断开了你的视频通话连接，请重试！"
	default:
		base = "服务器管理员断开了你的语音/视频通话连接，请重试！"
	}
	if note != "" {
		base += "管理员留言：" + note
	}
	return base
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
