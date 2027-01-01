package httpx

import "github.com/gin-gonic/gin"

// Notifier REST 侧向 WS Hub 推帧的窄接口（由 ws.Hub 实现）。
type Notifier interface {
	// ToUsers 向一组在线用户的全部连接发送任意帧（JSON 序列化）。
	ToUsers(userIDs []uint, frame any)
	// NotifyUserChange 资料变更广播给好友与同会话成员（含本人多端）。
	NotifyUserChange(userID uint, nickname, avatar, avatarColor string)
	// KickUser 强制断开该用户的全部既有连接（封禁 / 重置密码后使用）。
	// 修复缺陷：仅推 kicked 帧不会断开连接，客户端忽略该帧即可继续收发。
	KickUser(userID uint, reason string)
	// KickSession 强制断开指定会话（sid）的 WS 连接，不影响该用户其他设备。
	KickSession(sid, reason string)
	// OnlineCount 当前在线用户数（后台概览用）。
	OnlineCount() int
	// CallStats 当前语音/视频通话中的人数（后台概览 / 用户管理展示用）。
	CallStats() CallStatsView
	// DropCalls 管理员批量断开通话：scope 为 all / audio / video。
	DropCalls(scope, message string) CallStatsView
	// DisconnectAll 管理员断开全部在线连接（WS + 通话），客户端提示后自动重连。
	DisconnectAll(message string) int
	// CallConnections 当前全部通话连接（后台「通话管理」列表：用户、对端、协议端口、类型）。
	CallConnections() []CallConnectionView
	// DropCallConnection 断开单条连接（单聊整路 / 群聊移除该成员），返回是否命中。
	DropCallConnection(callID string, userID uint, message string) bool
	// Online 该用户是否在线。
	Online(userID uint) bool
	// InvalidateMembers 会话成员增减后失效 Hub 侧成员列表缓存（WS 控制帧
	// 每帧查成员列表走短 TTL 缓存，见 ws/membercache.go）。
	InvalidateMembers(convID uint)
	// InvalidateRelated 好友关系变化后失效该用户「相关受众」缓存
	//（presence / user_change 广播目标，见 ws/presence.go）。参数为变化双方。
	InvalidateRelated(userID, friendID uint)
}

// CallStatsView 通话统计（按媒体类型分开的人数）。
type CallStatsView struct {
	Voice int `json:"voice"`
	Video int `json:"video"`
}

// CallConnectionView 后台「通话管理」中的一条连接（每个参与用户一行）。
type CallConnectionView struct {
	CallID        string `json:"callId"`
	MediaType     string `json:"mediaType"`
	Group         bool   `json:"group"`
	ConvID        uint   `json:"convId"`
	UserID        uint   `json:"userId"`
	UserName      string `json:"userName"`
	PeerID        uint   `json:"peerId"`
	PeerName      string `json:"peerName"`
	FromUserID    uint   `json:"fromUserId"`
	FromUserName  string `json:"fromUserName"`
	ToUserID      uint   `json:"toUserId"`
	ToUserName    string `json:"toUserName"`
	Protocol      string `json:"protocol"`
	Port          int    `json:"port"`
	CandidateType string `json:"candidateType"`
	RelayKind     string `json:"relayKind"`
	ConnectedAt   string `json:"connectedAt"`
}

// NoopNotifier 空实现（测试 / Hub 未就绪）。
type NoopNotifier struct{}

func (NoopNotifier) ToUsers([]uint, any) {}

func (NoopNotifier) NotifyUserChange(uint, string, string, string) {}

func (NoopNotifier) KickUser(uint, string) {}

func (NoopNotifier) KickSession(string, string) {}

func (NoopNotifier) OnlineCount() int { return 0 }

func (NoopNotifier) CallStats() CallStatsView { return CallStatsView{} }

func (NoopNotifier) DropCalls(string, string) CallStatsView { return CallStatsView{} }

func (NoopNotifier) DisconnectAll(string) int { return 0 }

func (NoopNotifier) CallConnections() []CallConnectionView { return nil }

func (NoopNotifier) DropCallConnection(string, uint, string) bool { return false }

func (NoopNotifier) Online(uint) bool { return false }

func (NoopNotifier) InvalidateMembers(uint) {}

func (NoopNotifier) InvalidateRelated(uint, uint) {}

// notifyFor 从 gin 上下文取 Notifier。
func notifyFor(c *gin.Context) Notifier {
	n, ok := c.Get("notifier")
	if !ok {
		return NoopNotifier{}
	}
	return n.(Notifier)
}

// NotifyFor 导出包装：供 internal/api/<domain> 子包复用。
func NotifyFor(c *gin.Context) Notifier { return notifyFor(c) }
