package ws

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"golang.org/x/time/rate"
	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/plugin"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
	"github.com/modern-day-team/modern-chat-new/server/internal/textutil"
)

// Agent 运行时 P0 的并发与限流：
//   - 进程内最多 16 路流式 run（P2 拆 agentd 后由独立 worker 承担）；
//   - 单 Agent 最多 4 路，避免一个热门 Agent 占满全局；
//   - 速率按 (调用者, Agent) 建桶，Agent 配额变更时 SetLimit 原地刷新。
var (
	agentRunSem      = make(chan struct{}, 16)
	agentRunGates    sync.Map // agentID -> *agentRunGate
	agentRateBuckets sync.Map // "uid:agentID" -> *rate.Limiter
)

type agentRunGate struct{ n atomic.Int32 }

func (h *Hub) acquireAgentRun(agentID uint64) (func(), bool) {
	select {
	case agentRunSem <- struct{}{}:
	default:
		return nil, false
	}
	v, _ := agentRunGates.LoadOrStore(agentID, &agentRunGate{})
	gate := v.(*agentRunGate)
	if gate.n.Add(1) > 4 {
		gate.n.Add(-1)
		<-agentRunSem
		return nil, false
	}
	return func() {
		gate.n.Add(-1)
		<-agentRunSem
	}, true
}

func (h *Hub) allowAgentRate(userID uint, agentID uint64, perMin int) bool {
	if perMin <= 0 {
		perMin = 6
	}
	if perMin > 60 {
		perMin = 60
	}
	key := fmt.Sprintf("%d:%d", userID, agentID)
	v, _ := agentRateBuckets.LoadOrStore(key, rate.NewLimiter(rate.Limit(float64(perMin)/60.0), 1))
	lim := v.(*rate.Limiter)
	lim.SetLimit(rate.Limit(float64(perMin) / 60.0))
	lim.SetBurst(1)
	return lim.Allow()
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// agentChatMessage 是发给 OpenAI 兼容上游的单条消息。
type agentChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// parseAgentDelta 从一条 SSE data JSON 中取增量文本；兼容 delta.content 与
// 少数上游的 message.content。解析失败按空增量处理（keepalive/usage 帧）。
func parseAgentDelta(raw []byte) string {
	var chunk struct {
		Choices []struct {
			Delta struct {
				Content string `json:"content"`
			} `json:"delta"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &chunk) != nil || len(chunk.Choices) == 0 {
		return ""
	}
	if chunk.Choices[0].Delta.Content != "" {
		return chunk.Choices[0].Delta.Content
	}
	return chunk.Choices[0].Message.Content
}

func agentStartFrame(run *model.AgentRun) ginH {
	started := time.Now()
	if run.StartedAt != nil {
		started = *run.StartedAt
	}
	return ginH{
		"type": "agent_start", "convId": run.ConversationID, "runId": run.ID,
		"agentId": run.AgentID, "clientMsgId": run.TriggerClientMsgID,
		"seq": 0, "startedAt": started,
	}
}

func agentDeltaFrame(convID uint, runID uint64, seq int, text string) ginH {
	return ginH{"type": "agent_delta", "convId": convID, "runId": runID, "seq": seq, "text": text}
}

func agentEndFrame(convID uint, runID uint64, messageID uint64, seq int) ginH {
	return ginH{
		"type": "agent_end", "convId": convID, "runId": runID,
		"messageId": messageID, "seq": seq, "endedAt": time.Now(),
	}
}

func agentRunErrorFrame(run *model.AgentRun, seq int, messageID *uint64, reason string) ginH {
	frame := ginH{
		"type": "agent_error", "convId": run.ConversationID, "runId": run.ID,
		"agentId": run.AgentID, "seq": seq, "reason": reason,
	}
	if messageID != nil {
		frame["messageId"] = *messageID
	}
	return frame
}

func agentInvokeErrorFrame(convID uint, agentID uint64, clientMsgID, reason string) ginH {
	frame := ginH{"type": "agent_error", "convId": convID, "reason": reason}
	if agentID > 0 {
		frame["agentId"] = agentID
	}
	if clientMsgID != "" {
		frame["clientMsgId"] = clientMsgID
	}
	return frame
}

func (h *Hub) sendAgentInvokeError(c *Client, f *clientFrame, reason string) {
	if c == nil || f == nil {
		return
	}
	c.trySend(mustJSON(agentInvokeErrorFrame(f.ConvID, f.AgentID, f.ClientMsgID, reason)))
}

// handleAgentInvoke 处理 agent.invoke：先按普通 chat 校验并落 prompt 消息，
// 再创建 run 与流式任务。所有 Agent 专属失败都回 agent_error，不建 run。
func (h *Hub) handleAgentInvoke(c *Client, f *clientFrame) {
	if h == nil || h.deps == nil || h.deps.Agents == nil || h.deps.Convs == nil || h.deps.Messages == nil {
		h.sendAgentInvokeError(c, f, "Agent 运行时未启用")
		return
	}
	if !h.deps.AgentAI.Enabled {
		h.sendAgentInvokeError(c, f, "服务端 AI 未配置")
		return
	}
	if h.deps.MsgLimiter == nil {
		h.sendAgentInvokeError(c, f, "Agent 运行时未启用")
		return
	}
	if f.ConvID == 0 || f.AgentID == 0 || f.ClientMsgID == "" || len(f.ClientMsgID) > 36 || utf8.RuneCountInString(f.Content) < 1 {
		h.sendAgentInvokeError(c, f, "Agent 调用参数不合法")
		return
	}
	conv, err := h.deps.Convs.ByID(f.ConvID)
	if err != nil {
		slog.Error("agent conv lookup", "err", err.Error(), "conv", f.ConvID)
		h.sendAgentInvokeError(c, f, "服务器开小差了，请稍后再试")
		return
	}
	if conv == nil {
		h.sendAgentInvokeError(c, f, "会话不存在")
		return
	}
	member, err := h.deps.Convs.MemberOf(f.ConvID, c.UserID)
	if err != nil {
		slog.Error("agent member lookup", "err", err.Error(), "conv", f.ConvID)
		h.sendAgentInvokeError(c, f, "服务器开小差了，请稍后再试")
		return
	}
	if member == nil {
		h.sendAgentInvokeError(c, f, "无权访问该会话")
		return
	}
	if conv.Type == 3 {
		h.sendAgentInvokeError(c, f, "系统通知会话不能调用 Agent")
		return
	}
	if conv.E2EEEnabled {
		h.sendAgentInvokeError(c, f, "加密会话暂不支持服务端 Agent")
		return
	}
	if h.memberMuted(member) {
		h.sendAgentInvokeError(c, f, "你已被禁言，暂时不能调用 Agent")
		return
	}
	agent, err := h.deps.Agents.ByID(f.AgentID)
	if err != nil {
		slog.Error("agent lookup", "err", err.Error(), "agent", f.AgentID)
		h.sendAgentInvokeError(c, f, "服务器开小差了，请稍后再试")
		return
	}
	if agent == nil || !agent.Enabled {
		h.sendAgentInvokeError(c, f, "Agent 不存在或已停用")
		return
	}
	bound, err := h.deps.Agents.IsBound(f.ConvID, f.AgentID)
	if err != nil {
		slog.Error("agent bind lookup", "err", err.Error(), "agent", f.AgentID, "conv", f.ConvID)
		h.sendAgentInvokeError(c, f, "服务器开小差了，请稍后再试")
		return
	}
	if !bound {
		h.sendAgentInvokeError(c, f, "Agent 未绑定到该会话")
		return
	}
	if !h.allowAgentRate(c.UserID, agent.ID, agent.RatePerMin) {
		h.sendAgentInvokeError(c, f, "Agent 调用过于频繁，请稍后再试")
		return
	}
	runsToday, err := h.deps.Agents.CountRunsToday(agent.ID, c.UserID, startOfDay(time.Now()))
	if err != nil {
		slog.Error("agent quota lookup", "err", err.Error(), "agent", agent.ID)
		h.sendAgentInvokeError(c, f, "服务器开小差了，请稍后再试")
		return
	}
	if agent.DailyLimit > 0 && runsToday >= int64(agent.DailyLimit) {
		h.sendAgentInvokeError(c, f, "已达到该 Agent 的今日调用上限")
		return
	}
	release, ok := h.acquireAgentRun(agent.ID)
	if !ok {
		h.sendAgentInvokeError(c, f, "Agent 繁忙，请稍后再试")
		return
	}
	// 后续任一早退都要归还并发配额；真正启动 goroutine 后由 runAgent 负责。
	started := false
	defer func() {
		if !started {
			release()
		}
	}()

	// 复用 chat 链路：成员/禁言/敏感词/长度/幂等/收件箱/outbox 全部不另写第二套。
	chat := *f
	chat.Type = "chat"
	chat.MsgType = "text"
	chat.ReplyToID = nil
	chat.Mentions = nil
	chat.Forwarded = false
	h.handleChat(c, &chat)
	prompt, err := h.deps.Messages.ByClientMsg(f.ConvID, f.ClientMsgID)
	if err != nil {
		slog.Error("agent prompt lookup", "err", err.Error(), "conv", f.ConvID)
		return
	}
	if prompt == nil {
		// handleChat 已回 error 帧（参数/限流/禁言等），不再建 run。
		return
	}

	// clientMsgId 重试：已有 prompt 与 run 时只回 start，让客户端按 seq 续读。
	if existing, err := h.deps.Agents.RunByTrigger(f.ConvID, uint64(prompt.ID)); err == nil && existing != nil {
		c.trySend(mustJSON(agentStartFrame(existing)))
		return
	}
	members, err := h.MemberUserIDsCached(f.ConvID)
	if err != nil || len(members) == 0 {
		slog.Error("agent members lookup", "err", err)
		h.sendAgentInvokeError(c, f, "服务器开小差了，请稍后再试")
		return
	}
	now := time.Now()
	run := &model.AgentRun{
		ConversationID: f.ConvID, AgentID: agent.ID, UserID: c.UserID,
		TriggerMessageID: uint64(prompt.ID), TriggerClientMsgID: f.ClientMsgID,
		Status: model.AgentRunRunning, StartedAt: &now,
	}
	if err := h.deps.Agents.CreateRun(run); err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			if existing, qErr := h.deps.Agents.RunByTrigger(f.ConvID, uint64(prompt.ID)); qErr == nil && existing != nil {
				c.trySend(mustJSON(agentStartFrame(existing)))
			}
			return
		}
		slog.Error("agent run create", "err", err.Error(), "conv", f.ConvID, "agent", agent.ID)
		h.sendAgentInvokeError(c, f, "Agent 启动失败，请稍后再试")
		return
	}
	h.recordAgentAudit(run, agent, "run.start", model.AgentRunRunning, sha256Hex(prompt.Content), "", "")
	h.ToUsers(members, agentStartFrame(run))

	ctx, cancel := context.WithCancel(context.Background())
	h.agentRunCancels.Store(run.ID, cancel)
	started = true
	go h.runAgent(ctx, cancel, release, run, agent, conv, members, prompt)
}

// handleAgentCancel 取消运行中的 run：触发者本人或群主/管理员。
func (h *Hub) handleAgentCancel(c *Client, f *clientFrame) {
	if h == nil || h.deps == nil || h.deps.Agents == nil || h.deps.Convs == nil {
		h.sendAgentInvokeError(c, f, "Agent 运行时未启用")
		return
	}
	if f.ConvID == 0 || f.RunID == 0 {
		h.sendAgentInvokeError(c, f, "取消参数不合法")
		return
	}
	run, err := h.deps.Agents.RunByID(f.RunID)
	if err != nil {
		slog.Error("agent run lookup", "err", err.Error(), "run", f.RunID)
		h.sendAgentInvokeError(c, f, "服务器开小差了，请稍后再试")
		return
	}
	if run == nil || run.ConversationID != f.ConvID {
		h.sendAgentInvokeError(c, f, "运行记录不存在")
		return
	}
	member, err := h.deps.Convs.MemberOf(f.ConvID, c.UserID)
	if err != nil {
		slog.Error("agent cancel member lookup", "err", err.Error(), "conv", f.ConvID)
		h.sendAgentInvokeError(c, f, "服务器开小差了，请稍后再试")
		return
	}
	if member == nil {
		h.sendAgentInvokeError(c, f, "无权访问该会话")
		return
	}
	if run.UserID != c.UserID && member.Role != "owner" && member.Role != "admin" {
		h.sendAgentInvokeError(c, f, "无权取消该运行")
		return
	}
	if run.Status != model.AgentRunRunning {
		return
	}
	ok, err := h.deps.Agents.FinishRun(run.ID, model.AgentRunCanceled, "", nil, 0, time.Now())
	if err != nil {
		slog.Error("agent cancel finish", "err", err.Error(), "run", run.ID)
		h.sendAgentInvokeError(c, f, "取消失败，请稍后再试")
		return
	}
	if !ok {
		return
	}
	if v, ok := h.agentRunCancels.Load(run.ID); ok {
		v.(context.CancelFunc)()
	}
	// 重读 last_seq：取消时 runner 可能刚写完一批增量。
	seq := run.LastSeq
	if latest, qErr := h.deps.Agents.RunByID(run.ID); qErr == nil && latest != nil {
		seq = latest.LastSeq
	}
	members, _ := h.MemberUserIDsCached(f.ConvID)
	if len(members) > 0 {
		h.ToUsers(members, agentRunErrorFrame(run, seq, nil, "已取消"))
	}
	agent, _ := h.deps.Agents.ByID(run.AgentID)
	h.recordAgentAudit(run, agent, "run.cancel", model.AgentRunCanceled, "", "", "用户取消")
}

// agentBatcher 把 token 聚合为 250ms / 512B 的增量批次：先写库再广播，
// 客户端按 (runId, seq) 去重，断线可从 afterSeq 续读。
type agentBatcher struct {
	h       *Hub
	runID   uint64
	convID  uint
	members []uint

	mu   sync.Mutex
	buf  strings.Builder
	seq  int
	last time.Time
}

func newAgentBatcher(h *Hub, run *model.AgentRun, members []uint) *agentBatcher {
	return &agentBatcher{
		h: h, runID: run.ID, convID: run.ConversationID, members: members,
		// 首 token 立即落一批，慢模型下客户端不必等第二个 token。
		last: time.Now().Add(-time.Second),
	}
}

func (b *agentBatcher) Add(text string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.WriteString(text)
	if b.buf.Len() >= 512 || time.Since(b.last) >= 250*time.Millisecond {
		return b.flushLocked()
	}
	return nil
}

func (b *agentBatcher) flushLocked() error {
	if b.buf.Len() == 0 {
		return nil
	}
	text := b.buf.String()
	b.buf.Reset()
	b.seq++
	ev := model.AgentRunEvent{
		RunID: b.runID, Seq: b.seq, Kind: "delta",
		Payload: string(mustJSON(ginH{"text": text})), CreatedAt: time.Now(),
	}
	if err := b.h.deps.Agents.AppendEvents(b.runID, []model.AgentRunEvent{ev}, b.seq); err != nil {
		return err
	}
	b.last = time.Now()
	b.h.ToUsers(b.members, agentDeltaFrame(b.convID, b.runID, b.seq, text))
	return nil
}

func (b *agentBatcher) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.flushLocked()
}

func (b *agentBatcher) Seq() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.seq
}

// buildAgentMessages 组装系统提示 + 最近文本历史 + 本次 prompt。
// 历史按最近优先取，总量上限 60KB；E2EE 密文与非 text 消息不进入上下文。
func (h *Hub) buildAgentMessages(conv *model.Conversation, agent *model.Agent, prompt *model.Message) []agentChatMessage {
	system := fmt.Sprintf("你是 ModernChat 会话中的 AI 助手「%s」。请使用与用户相同的语言，回答简洁、准确；不要声称执行了未执行的操作。", agent.Name)
	if strings.TrimSpace(agent.SystemPrompt) != "" {
		system += "\n\n" + agent.SystemPrompt
	}
	out := []agentChatMessage{{Role: "system", Content: system}}

	var history []model.Message
	if h.deps.Messages != nil {
		rows, _, err := h.deps.Messages.PageBefore(conv.ID, prompt.SenderID, 0, 20)
		if err != nil {
			slog.Warn("agent history query failed", "err", err.Error(), "conv", conv.ID)
		} else {
			history = rows
		}
	}
	names := map[uint]string{}
	if h.deps.Convs != nil {
		if members, err := h.deps.Convs.MembersView(conv.ID); err == nil {
			for _, m := range members {
				names[m.User.ID] = m.User.Nickname
			}
		}
	}

	// history 是新→旧；先按新→旧收集，再反转成旧→新，保证 prompt 永远是最后一条。
	picked := make([]agentChatMessage, 0, len(history))
	total := 0
	for _, m := range history {
		if m.ID == prompt.ID || m.IsRecalled || m.AdminDeletedAt != nil {
			continue
		}
		if m.MsgType != "text" || m.Content == "" || strings.HasPrefix(m.Content, "enc1.") {
			continue
		}
		content := m.Content
		if utf8.RuneCountInString(content) > 4000 {
			content = string([]rune(content)[:4000])
		}
		role := "user"
		if m.SenderKind == "agent" {
			role = "assistant"
		} else if m.SenderID != prompt.SenderID {
			if name := names[m.SenderID]; name != "" {
				content = name + ": " + content
			}
		}
		if total+len(content) > 60000 {
			break
		}
		picked = append(picked, agentChatMessage{Role: role, Content: content})
		total += len(content)
	}
	for i, j := 0, len(picked)-1; i < j; i, j = i+1, j-1 {
		picked[i], picked[j] = picked[j], picked[i]
	}
	out = append(out, picked...)
	promptContent := prompt.Content
	if conv.Type == 2 {
		if name := names[prompt.SenderID]; name != "" {
			promptContent = name + ": " + promptContent
		}
	}
	out = append(out, agentChatMessage{Role: "user", Content: promptContent})
	return out
}

// runAgent 执行一次流式 run：上游 SSE → 批量落库/广播 → 终态消息与审计。
func (h *Hub) runAgent(ctx context.Context, cancel context.CancelFunc, release func(), run *model.AgentRun, agent *model.Agent, conv *model.Conversation, members []uint, prompt *model.Message) {
	inputHash := sha256Hex(prompt.Content)
	defer cancel()
	defer h.agentRunCancels.Delete(run.ID)
	defer release()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("agent run panic", "run", run.ID, "panic", r)
			h.finishAgentRun(run, agent, members, "", model.AgentRunFailed, "内部错误", inputHash, 0)
		}
	}()

	messages := h.buildAgentMessages(conv, agent, prompt)
	modelName := strings.TrimSpace(agent.Model)
	if modelName == "" {
		modelName = h.deps.AgentAI.Model
	}
	body, err := json.Marshal(ginH{
		"model": modelName, "messages": messages, "temperature": 0.7,
		"stream": true, "max_tokens": agent.MaxTokens,
	})
	if err != nil {
		h.finishAgentRun(run, agent, members, "", model.AgentRunFailed, "Agent 请求构造失败", inputHash, 0)
		return
	}

	batcher := newAgentBatcher(h, run, members)
	var content strings.Builder
	onData := func(raw []byte) error {
		text := parseAgentDelta(raw)
		if text == "" {
			return nil
		}
		content.WriteString(text)
		return batcher.Add(text)
	}
	timeout := h.deps.AgentAI.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	status, streamErr := plugin.SafeStreamRequest(ctx, h.deps.AgentAI.BaseURL, body,
		map[string]string{"Authorization": "Bearer " + h.deps.AgentAI.APIKey},
		4<<20, timeout, h.deps.AgentAI.AllowPrivate, onData)
	if flushErr := batcher.Close(); flushErr != nil {
		if errors.Is(flushErr, store.ErrAgentRunClosed) {
			return // 已被取消/终态，取消方已广播
		}
		slog.Error("agent flush failed", "err", flushErr.Error(), "run", run.ID)
		h.finishAgentRun(run, agent, members, content.String(), model.AgentRunFailed, "流式写入失败", inputHash, batcher.Seq())
		return
	}
	if streamErr != nil {
		if errors.Is(streamErr, store.ErrAgentRunClosed) {
			return
		}
		if errors.Is(streamErr, context.Canceled) {
			latest, _ := h.deps.Agents.RunByID(run.ID)
			if latest == nil || latest.Status != model.AgentRunRunning {
				return
			}
			h.finishAgentRun(run, agent, members, "", model.AgentRunCanceled, "已取消", inputHash, batcher.Seq())
			return
		}
		if errors.Is(streamErr, context.DeadlineExceeded) {
			h.finishAgentRun(run, agent, members, content.String(), model.AgentRunTimeout, "Agent 响应超时", inputHash, batcher.Seq())
			return
		}
		slog.Warn("agent upstream failed", "status", status, "err", streamErr.Error(), "run", run.ID)
		h.finishAgentRun(run, agent, members, content.String(), model.AgentRunFailed, "AI 上游不可用", inputHash, batcher.Seq())
		return
	}
	if content.Len() == 0 {
		h.finishAgentRun(run, agent, members, "", model.AgentRunFailed, "AI 没有返回内容", inputHash, batcher.Seq())
		return
	}
	h.finishAgentRun(run, agent, members, content.String(), model.AgentRunDone, "", inputHash, batcher.Seq())
}

// finishAgentRun 落最终消息、置终态、写审计并广播 end/error。
// 部分回复（失败/超时）也会保存，messageId 随 agent_error 下发。
func (h *Hub) finishAgentRun(run *model.AgentRun, agent *model.Agent, members []uint, content, status, reason, inputHash string, seq int) {
	if h == nil || h.deps == nil || h.deps.Agents == nil || run == nil || agent == nil {
		return
	}
	var messageID *uint64
	if content != "" && status != model.AgentRunCanceled && h.deps.Messages != nil {
		aid := agent.ID
		msg := &model.Message{
			ConversationID:         run.ConversationID,
			SenderID:               0,
			SenderKind:             "agent",
			SenderAgentID:          &aid,
			SenderAgentName:        agent.Name,
			SenderAgentAvatarColor: agent.AvatarColor,
			ClientMsgID:            fmt.Sprintf("ar-%d", run.ID),
			MsgType:                "text",
			Content:                content,
			CreatedAt:              time.Now(),
		}
		var outbox *model.MessageOutbox
		if h.OutboxEnabled() {
			outbox = model.NewMessageOutbox(members, 0, msg.ClientMsgID, "")
		}
		err := h.deps.Messages.CreateWithInbox(msg, members, outbox)
		if errors.Is(err, store.ErrDuplicateMessage) {
			if existing, qErr := h.deps.Messages.ByClientMsg(run.ConversationID, msg.ClientMsgID); qErr == nil && existing != nil {
				id := uint64(existing.ID)
				messageID = &id
			}
		} else if err != nil {
			slog.Error("agent reply persist failed", "err", err.Error(), "run", run.ID)
			status = model.AgentRunFailed
			reason = "回复保存失败"
		} else {
			id := uint64(msg.ID)
			messageID = &id
			if outbox == nil {
				h.DispatchNow(msg, members, msg.ClientMsgID, "")
			} else {
				h.NotifyOutbox()
			}
		}
	}
	if status == model.AgentRunDone && messageID == nil {
		status = model.AgentRunFailed
		reason = "AI 没有返回内容"
	}
	ok, err := h.deps.Agents.FinishRun(run.ID, status, reason, messageID, seq, time.Now())
	if err != nil {
		slog.Error("agent finish failed", "err", err.Error(), "run", run.ID)
		return
	}
	if !ok {
		return // 已被取消/完成，终态与广播由先到者负责
	}
	action := "run.end"
	switch status {
	case model.AgentRunCanceled:
		action = "run.cancel"
	case model.AgentRunFailed, model.AgentRunTimeout:
		action = "run.error"
	}
	outputHash := ""
	if content != "" {
		outputHash = sha256Hex(content)
	}
	h.recordAgentAudit(run, agent, action, status, inputHash, outputHash, reason)
	if status == model.AgentRunDone && messageID != nil {
		h.ToUsers(members, agentEndFrame(run.ConversationID, run.ID, *messageID, seq))
	} else {
		h.ToUsers(members, agentRunErrorFrame(run, seq, messageID, reason))
	}
}

func (h *Hub) recordAgentAudit(run *model.AgentRun, agent *model.Agent, action, status, inputHash, outputHash, detail string) {
	if h == nil || h.deps == nil || h.deps.Agents == nil || run == nil || agent == nil {
		return
	}
	a := &model.AgentAudit{
		RunID: run.ID, AgentID: run.AgentID, OwnerID: agent.OwnerID,
		ConversationID: run.ConversationID, ActorID: run.UserID,
		Action: action, Risk: "read", Status: status,
		InputHash: inputHash, OutputHash: outputHash,
		Detail: textutil.TruncateRunes(detail, 500), CreatedAt: time.Now(),
	}
	if err := h.deps.Agents.RecordAudit(a); err != nil {
		slog.Warn("agent audit failed", "err", err.Error(), "run", run.ID)
	}
}
