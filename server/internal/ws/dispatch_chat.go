package ws

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// validPlainContentLength 按 Unicode 码点数校验明文长度。
// RuneCountInString 与 len([]rune(raw)) 的计数语义一致，但只需扫描一次且不构造切片。
func validPlainContentLength(raw string, maxLen int) bool {
	n := utf8.RuneCountInString(raw)
	return n >= 1 && n <= maxLen
}

// handleChat 发消息链路（§9.1）。
// isEncryptedContent 识别 content 内的 E2EE 信封（协议内自描述前缀，WS/REST 字段零变更）。
func isEncryptedContent(s string) bool {
	return strings.HasPrefix(s, "enc1.") || strings.HasPrefix(s, "enc2.")
}

const maxCipherContentBytes = 48 * 1024 // enc1./enc2. 信封 base64 上限，仍低于 64KB 帧上限

func (h *Hub) handleChat(c *Client, f *clientFrame) {
	if h.deps == nil {
		return
	}
	// 限流：每用户 20 条/分
	if !h.deps.MsgLimiter.Allow(ukey(c.UserID)) {
		slog.Warn("ws message rate limited", "uid", c.UserID, "conv", f.ConvID)
		h.sendError(c, "操作过于频繁，请稍后再试", f.ClientMsgID)
		return
	}
	// 成员行一次取足：成员校验、禁言检查与全员禁言的角色判定都复用它。
	// 此前 requireMember + 下方各查一次 MemberOf，一条消息重复两次成员查询。
	member, ok := h.memberForFrame(c, f.ConvID, f.ClientMsgID)
	if !ok {
		return
	}
	// 禁言：到时间自动失效；命中时直接拒绝发送
	if h.memberMuted(member) {
		h.sendError(c, "你已被禁言，暂时不能发送消息", f.ClientMsgID)
		return
	}
	// 全员禁言：群主与管理员不受影响
	conv, err := h.deps.Convs.ByID(f.ConvID)
	if err != nil {
		slog.Error("ws conversation lookup", "err", err.Error(), "conv", f.ConvID)
		h.sendError(c, "服务器开小差了，请稍后再试", f.ClientMsgID)
		return
	}
	if conv != nil && conv.Type == 3 {
		h.sendError(c, "系统通知会话只能由站长公告写入", f.ClientMsgID)
		return
	}
	if conv != nil && conv.MuteAll && !h.deps.Convs.CanBypassMuteAll(conv, member) {
		h.sendError(c, "群已开启全员禁言，只有群主和管理员可以发言", f.ClientMsgID)
		return
	}
	// 消息长度上限与敏感词可在后台调整，默认 1000 / 无敏感词
	ops := store.DefaultOps()
	if h.deps.Settings != nil {
		ops = h.deps.Settings.Ops()
	}
	maxLen := ops.MaxMessageLength
	if f.MsgType == "chatcard" {
		maxLen = maxCardContentChars
	}
	// E2EE 密文：content 是不可读的 enc1. 信封，敏感词/媒体归属/卡片深校验
	// 全部无法在服务端进行，可信边界转移到客户端；仍保留结构校验与帧上限。
	cipher := isEncryptedContent(f.Content)
	if cipher {
		if len(f.Content) < 5 || len(f.Content) > maxCipherContentBytes {
			h.sendError(c, "加密消息内容不合法或过大", f.ClientMsgID)
			return
		}
	} else if !validPlainContentLength(f.Content, maxLen) {
		h.sendError(c, fmt.Sprintf("消息需为 1-%d 个字符", maxLen), f.ClientMsgID)
		return
	}
	content := f.Content
	if f.MsgType == "chatcard" && len(f.Content) > maxCardContentBytes {
		h.sendError(c, "聊天记录内容过大，请减少选中消息", f.ClientMsgID)
		return
	}
	if f.ClientMsgID == "" || len(f.ClientMsgID) > 36 {
		h.sendError(c, "clientMsgId 不合法", f.ClientMsgID)
		return
	}
	msgType := f.MsgType
	if msgType == "" {
		msgType = "text"
	}
	if l := len(msgType); l > 32 || !isSafeMsgType(msgType) {
		h.sendError(c, "msgType 不合法", f.ClientMsgID)
		return
	}
	if !cipher && msgType == "text" && hitBlockedWord(ops.BlockedWords, content) {
		h.sendError(c, "消息包含敏感词，请修改后重发", f.ClientMsgID)
		return
	}
	// 由存储实现自己判断 URL 归属（本地是 /uploads/，S3 是配置的对外域名），
	// 这样换存储不用改校验逻辑。测试里未注入 Storage 时退回本地前缀判断。
	// 归一化对象存储直连地址（历史客户端把预签名直传地址去参后写进了正文）：
	// 必须放在归属校验之前，否则归一化后的地址会被 Owns 判成外链，整条消息被拒。
	if !cipher {
		if n, ok := h.deps.Storage.(service.URLNormalizer); ok && n != nil {
			content = n.NormalizeURL(content)
		}
	}
	ownsMedia := func(s string) bool {
		if h.deps.Storage != nil {
			return h.deps.Storage.Owns(s)
		}
		return strings.HasPrefix(s, "/uploads/") && !strings.Contains(s, "..")
	}
	// 卡片的 content 是 JSON 快照：敏感词藏在 JSON 字段里，普通文本分支拦不到；
	// 快照里的媒体 URL 也必须校验归属，否则可借卡片加载外部资源。
	if !cipher && msgType == "chatcard" && !validChatCard(content, ops.BlockedWords, ownsMedia) {
		h.sendError(c, "聊天记录内容不合法，请减少选中消息后重试", f.ClientMsgID)
		return
	}
	// 媒体消息（图片/语音/表情/视频）的 content 必须是本站上传目录下的地址。
	// 不校验的话用户可以塞 https://evil.com/x.mp4，接收方客户端会去加载外部资源
	// （泄露 IP、可被打点统计），而消息看起来完全正常。
	if !cipher && (msgType == "image" || msgType == "audio" || msgType == "sticker" || msgType == "video" || msgType == "file") {
		if !ownsMedia(content) {
			h.sendError(c, "媒体消息的内容必须是本站上传地址", f.ClientMsgID)
			return
		}
	}

	// 成员列表：@ 校验、收件箱冗余与单聊拉黑校验共用，只取一次。
	// 单聊对端直接从这份列表推导，不再为拉黑检查额外跑一次 OtherMemberID；
	// 成员缓存由 REST 成员变更入口即时失效，30 秒 TTL 只是直改库的兜底。
	memberIDs, err := h.MemberUserIDsCached(f.ConvID)
	if err != nil {
		slog.Error("ws members", "err", err.Error())
		h.sendError(c, "服务器开小差了，请稍后再试", f.ClientMsgID)
		return
	}
	// 单聊拉黑：任一方向拉黑后双方都不能再发送（拉黑即互不打扰）
	if conv != nil && conv.Type == 1 && h.deps.Moderation != nil {
		if peerID := firstOtherMemberID(memberIDs, c.UserID); peerID > 0 {
			if blocked, bErr := h.deps.Moderation.BlockedEither(c.UserID, peerID); bErr != nil {
				slog.Error("ws block lookup", "err", bErr.Error())
				h.sendError(c, "服务器开小差了，请稍后再试", f.ClientMsgID)
				return
			} else if blocked {
				h.sendError(c, "你们已互相拉黑，无法发送消息", f.ClientMsgID)
				return
			}
		}
	}

	// 引用必须指向同一条会话里的消息：
	// 不校验的话可以引用别的会话的消息 id，把那个会话的内容透出来。
	var replyTo *uint64
	if f.ReplyToID != nil && *f.ReplyToID > 0 {
		target, tErr := h.deps.Messages.ByID(uint(*f.ReplyToID))
		if tErr != nil || target == nil || target.ConversationID != f.ConvID {
			h.sendError(c, "引用的消息不存在", f.ClientMsgID)
			return
		}
		replyTo = f.ReplyToID
	}

	// @ 只保留「确实在群里」的 id，并去掉自己
	mentions := resolveMentions(memberIDs, c.UserID, f.Mentions)
	if cipher {
		mentions = nil // 密文消息服务端看不到 @，强制清空
	}

	msg := &model.Message{
		ConversationID: f.ConvID,
		SenderID:       c.UserID,
		ClientMsgID:    f.ClientMsgID,
		MsgType:        msgType,
		Content:        content,
		ReplyToID:      replyTo,
		Mentions:       mentions,
		Forwarded:      f.Forwarded,
		CreatedAt:      time.Now(),
	}
	var outbox *model.MessageOutbox
	if h.OutboxEnabled() {
		outbox = model.NewMessageOutbox(memberIDs, c.UserID, f.ClientMsgID, "")
	}
	// 幂等由 (conversation_id, client_msg_id) 唯一索引兜底：正常新消息直接写，
	// 不再先发一条 SELECT；只有并发重发 / 断线重试命中唯一键时才回查原消息。
	if err := h.deps.Messages.CreateWithInbox(msg, memberIDs, outbox); err != nil {
		// 并发重发命中唯一键：只有同一发送者、仍可见（未撤回/未管理员删除）的原消息
		// 才允许幂等回放；否则重放 clientMsgId 会泄露已删正文或他人历史消息。
		if errors.Is(err, store.ErrDuplicateMessage) {
			if existing, qErr := h.deps.Messages.ByClientMsg(f.ConvID, f.ClientMsgID); qErr == nil &&
				existing != nil && existing.SenderID == c.UserID &&
				!existing.IsRecalled && existing.AdminDeletedAt == nil {
				one := []model.Message{*existing}
				if aErr := h.deps.Messages.AttachReply(one); aErr == nil {
					existing.ReplyTo = one[0].ReplyTo
				}
				c.trySend(mustJSON(messageFrame(existing, f.ClientMsgID)))
				return
			}
		}
		slog.Error("ws create message", "err", err.Error(), "uid", c.UserID, "conv", f.ConvID)
		h.sendError(c, "发送失败，请稍后重试", f.ClientMsgID)
		return
	}
	if outbox == nil {
		h.DispatchNow(msg, memberIDs, f.ClientMsgID, "")
	} else {
		// 事务已提交：立刻唤醒 worker，别等 2s 兜底轮询。
		h.NotifyOutbox()
	}
}

// firstOtherMemberID 从成员列表取单聊对端。缓存列表在成员变更入口会即时失效，
// 这里只做纯内存扫描；返回 0 表示会话里已没有另一位成员。
func firstOtherMemberID(memberIDs []uint, selfID uint) uint {
	for _, id := range memberIDs {
		if id != 0 && id != selfID {
			return id
		}
	}
	return 0
}

// resolveMentions 过滤 @ 目标：只留会话成员、去重、排除发送者，上限 20 个。
//
// 不校验的话客户端可以 @ 任意 user id，把「有人@我」的提示推给无关的人。
func resolveMentions(memberIDs []uint, senderID uint, want []uint) []uint {
	if len(want) == 0 {
		return nil
	}
	allowed := make(map[uint]struct{}, len(memberIDs))
	for _, id := range memberIDs {
		allowed[id] = struct{}{}
	}
	out := make([]uint, 0, len(want))
	seen := make(map[uint]struct{}, len(want))
	for _, id := range want {
		if id == 0 || id == senderID {
			continue
		}
		if _, ok := allowed[id]; !ok {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
		if len(out) >= 20 {
			break
		}
	}
	return out
}

// hitBlockedWord 文本是否命中后台配置的敏感词（子串匹配，大小写敏感）。
func hitBlockedWord(words []string, content string) bool {
	for _, w := range words {
		if w != "" && strings.Contains(content, w) {
			return true
		}
	}
	return false
}

// 合并转发卡片的落库快照（字段与前端 chat/mergeCard.ts 一一对应）。
// 用短键名是为了在 64KB 帧预算里塞下更多条目。
type chatCardPayload struct {
	V     int    `json:"v"`
	Title string `json:"title"`
	Items []struct {
		N string `json:"n"`
		T string `json:"t"`
		M string `json:"m"`
		C string `json:"c"`
	} `json:"items"`
}

// validChatCard 校验卡片快照：结构合法、条数不超上限、敏感词与媒体归属都过一遍。
// 解析失败一律拒绝——畸形 JSON 会让接收端渲染出空白卡片，不如当场报错。
func validChatCard(raw string, words []string, ownsMedia func(string) bool) bool {
	var p chatCardPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return false
	}
	if p.V != 1 || len(p.Items) == 0 || len(p.Items) > maxCardItems {
		return false
	}
	if hitBlockedWord(words, p.Title) {
		return false
	}
	for _, it := range p.Items {
		if hitBlockedWord(words, it.N) || hitBlockedWord(words, it.C) {
			return false
		}
		if utf8.RuneCountInString(it.C) > 1000 {
			return false
		}
		// 快照里的媒体若是外链，接收端会去加载——与媒体消息同样的 SSRF/打点面
		if it.M == "image" || it.M == "audio" || it.M == "sticker" || it.M == "video" {
			if !ownsMedia(it.C) {
				return false
			}
		}
	}
	return true
}

func isSafeMsgType(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		ok := b == '-' || b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z')
		if !ok {
			return false
		}
	}
	return utf8.RuneCountInString(s) > 0
}

func withoutID(ids []uint, exclude uint) []uint {
	out := make([]uint, 0, len(ids))
	for _, id := range ids {
		if id != exclude {
			out = append(out, id)
		}
	}
	return out
}
