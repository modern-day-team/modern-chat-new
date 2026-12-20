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

	"github.com/modern-day-team/modern-chat-new/server/internal/agenttool"
	"github.com/modern-day-team/modern-chat-new/server/internal/metrics"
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
	Role       string           `json:"role"`
	Content    string           `json:"content"`
	ToolCalls  []map[string]any `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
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
	metrics.ObserveAgentRunStart()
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
	_, _ = h.deps.Agents.CancelPendingApprovals(run.ID, time.Now())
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
	h         *Hub
	runID     uint64
	convID    uint
	members   []uint
	startedAt time.Time

	mu   sync.Mutex
	buf  strings.Builder
	seq  int
	last time.Time
}

func newAgentBatcher(h *Hub, run *model.AgentRun, members []uint) *agentBatcher {
	started := time.Now()
	if run.StartedAt != nil {
		started = *run.StartedAt
	}
	return &agentBatcher{
		h: h, runID: run.ID, convID: run.ConversationID, members: members, startedAt: started,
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
	if b.seq == 0 {
		metrics.ObserveAgentFirstToken(time.Since(b.startedAt))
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

// AddEvent 追加一条非 delta 事件（tool_call / approval / tool_result），
// 先冲刷当前文本批次，再以新的 seq 落库；广播帧由调用方带 seq 发送。
func (b *agentBatcher) AddEvent(kind string, payload ginH) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.flushLocked(); err != nil {
		return 0, err
	}
	b.seq++
	ev := model.AgentRunEvent{
		RunID: b.runID, Seq: b.seq, Kind: kind,
		Payload: string(mustJSON(payload)), CreatedAt: time.Now(),
	}
	if err := b.h.deps.Agents.AppendEvents(b.runID, []model.AgentRunEvent{ev}, b.seq); err != nil {
		return 0, err
	}
	b.last = time.Now()
	return b.seq, nil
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
		if m.MsgType != "text" || m.Content == "" || strings.HasPrefix(m.Content, "enc1.") || strings.HasPrefix(m.Content, "enc2.") {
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
	registry := h.deps.Tools
	if registry == nil {
		registry = agenttool.Builtin()
	}
	batcher := newAgentBatcher(h, run, members)
	var content strings.Builder
	const maxToolRounds = 3
	for round := 0; round < maxToolRounds; round++ {
		calls, roundText, status, streamErr := h.streamAgentRound(ctx, batcher, &content, messages, agent, registry)
		if streamErr != nil {
			if flushErr := batcher.Close(); flushErr != nil && !errors.Is(flushErr, store.ErrAgentRunClosed) {
				slog.Error("agent flush failed", "err", flushErr.Error(), "run", run.ID)
			}
			h.handleAgentStreamFailure(ctx, run, agent, members, content.String(), inputHash, batcher.Seq(), streamErr, status)
			return
		}
		if len(calls) == 0 {
			if flushErr := batcher.Close(); flushErr != nil {
				if errors.Is(flushErr, store.ErrAgentRunClosed) {
					return
				}
				slog.Error("agent flush failed", "err", flushErr.Error(), "run", run.ID)
				h.finishAgentRun(run, agent, members, content.String(), model.AgentRunFailed, "流式写入失败", inputHash, batcher.Seq())
				return
			}
			if content.Len() == 0 {
				h.finishAgentRun(run, agent, members, "", model.AgentRunFailed, "AI 没有返回内容", inputHash, batcher.Seq())
				return
			}
			h.finishAgentRun(run, agent, members, content.String(), model.AgentRunDone, "", inputHash, batcher.Seq())
			return
		}
		for i := range calls {
			if calls[i].ID == "" {
				calls[i].ID = fmt.Sprintf("call_%d_%d", run.ID, i)
			}
		}
		messages = append(messages, agentChatMessage{
			Role: "assistant", Content: roundText, ToolCalls: toolCallsPayload(calls),
		})
		for _, call := range calls {
			if ctx.Err() != nil {
				if flushErr := batcher.Close(); flushErr != nil && !errors.Is(flushErr, store.ErrAgentRunClosed) {
					slog.Error("agent flush failed", "err", flushErr.Error(), "run", run.ID)
				}
				latest, _ := h.deps.Agents.RunByID(run.ID)
				if latest == nil || latest.Status != model.AgentRunRunning {
					return
				}
				h.finishAgentRun(run, agent, members, content.String(), model.AgentRunCanceled, "已取消", inputHash, batcher.Seq())
				return
			}
			result := h.runAgentTool(ctx, run, agent, conv, members, call, registry, batcher)
			messages = append(messages, agentChatMessage{
				Role: "tool", Content: result, ToolCallID: call.ID,
			})
		}
	}
	if flushErr := batcher.Close(); flushErr != nil {
		if errors.Is(flushErr, store.ErrAgentRunClosed) {
			return
		}
		slog.Error("agent flush failed", "err", flushErr.Error(), "run", run.ID)
		h.finishAgentRun(run, agent, members, content.String(), model.AgentRunFailed, "流式写入失败", inputHash, batcher.Seq())
		return
	}
	h.finishAgentRun(run, agent, members, content.String(), model.AgentRunFailed, "工具调用次数过多", inputHash, batcher.Seq())
}

// streamAgentRound 调一次上游并返回本轮的文本与工具调用；文本会同时进入
// 全局 content 与增量批处理，工具调用由 accumulator 按 index 聚合。
func (h *Hub) streamAgentRound(ctx context.Context, batcher *agentBatcher, all *strings.Builder, messages []agentChatMessage, agent *model.Agent, registry *agenttool.Registry) ([]agentToolCall, string, int, error) {
	modelName := strings.TrimSpace(agent.Model)
	if modelName == "" {
		modelName = h.deps.AgentAI.Model
	}
	body, err := json.Marshal(ginH{
		"model": modelName, "messages": messages, "temperature": 0.7,
		"stream": true, "max_tokens": agent.MaxTokens,
		"tools": registry.Definitions(), "tool_choice": "auto",
	})
	if err != nil {
		return nil, "", 0, err
	}
	acc := newAgentToolCallAccumulator()
	var round strings.Builder
	onData := func(raw []byte) error {
		chunk := parseAgentSSEChunk(raw)
		if chunk.Content != "" {
			round.WriteString(chunk.Content)
			all.WriteString(chunk.Content)
			if err := batcher.Add(chunk.Content); err != nil {
				return err
			}
		}
		if len(chunk.ToolCalls) > 0 {
			acc.Add(chunk.ToolCalls)
		}
		return nil
	}
	timeout := h.deps.AgentAI.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	status, err := plugin.SafeStreamRequest(ctx, h.deps.AgentAI.BaseURL, body,
		map[string]string{"Authorization": "Bearer " + h.deps.AgentAI.APIKey},
		4<<20, timeout, h.deps.AgentAI.AllowPrivate, onData)
	if err != nil {
		return nil, round.String(), status, err
	}
	return acc.Calls(), round.String(), status, nil
}

func (h *Hub) handleAgentStreamFailure(ctx context.Context, run *model.AgentRun, agent *model.Agent, members []uint, content, inputHash string, seq int, err error, status int) {
	if errors.Is(err, store.ErrAgentRunClosed) {
		return
	}
	if errors.Is(err, context.Canceled) {
		latest, _ := h.deps.Agents.RunByID(run.ID)
		if latest == nil || latest.Status != model.AgentRunRunning {
			return
		}
		h.finishAgentRun(run, agent, members, "", model.AgentRunCanceled, "已取消", inputHash, seq)
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		h.finishAgentRun(run, agent, members, content, model.AgentRunTimeout, "Agent 响应超时", inputHash, seq)
		return
	}
	slog.Warn("agent upstream failed", "status", status, "err", err.Error(), "run", run.ID)
	h.finishAgentRun(run, agent, members, content, model.AgentRunFailed, "AI 上游不可用", inputHash, seq)
}

func toolCallsPayload(calls []agentToolCall) []map[string]any {
	out := make([]map[string]any, 0, len(calls))
	for _, c := range calls {
		out = append(out, map[string]any{
			"id": c.ID, "type": "function",
			"function": map[string]any{"name": c.Name, "arguments": c.Arguments},
		})
	}
	return out
}

// runAgentTool 校验并执行一次工具调用；写/外部副作用工具先落审批并等待人类决定。
func (h *Hub) runAgentTool(ctx context.Context, run *model.AgentRun, agent *model.Agent, conv *model.Conversation, members []uint, call agentToolCall, registry *agenttool.Registry, batcher *agentBatcher) string {
	metrics.ObserveAgentToolCall()
	tool, ok := registry.Get(call.Name)
	if !ok {
		seq, _ := batcher.AddEvent("tool_call", ginH{"tool": call.Name, "risk": "unknown", "argsSummary": ""})
		if seq > 0 {
			h.ToUsers(members, agentToolCallFrame(conv.ID, run.ID, 0, call.Name, "unknown", "", seq))
		}
		h.recordAgentAudit(run, agent, "tool.error", "unknown", "", "", "未知工具 "+call.Name)
		return "未知工具：" + call.Name
	}
	args, err := tool.ParseArgs(call.Arguments)
	if err != nil {
		seq, _ := batcher.AddEvent("tool_call", ginH{"tool": tool.Name, "risk": string(tool.Risk), "argsSummary": ""})
		if seq > 0 {
			h.ToUsers(members, agentToolCallFrame(conv.ID, run.ID, 0, tool.Name, string(tool.Risk), "", seq))
		}
		h.recordAgentAudit(run, agent, "tool.error", string(tool.Risk), "", "", err.Error())
		return "工具参数不合法：" + err.Error()
	}
	summary := summarizeToolArgs(tool.Name, args)
	switch tool.Risk {
	case agenttool.RiskRead:
		seq, evErr := batcher.AddEvent("tool_call", ginH{"tool": tool.Name, "risk": string(tool.Risk), "argsSummary": summary})
		if evErr != nil {
			if errors.Is(evErr, store.ErrAgentRunClosed) {
				return "运行已结束"
			}
			return "工具事件写入失败"
		}
		h.ToUsers(members, agentToolCallFrame(conv.ID, run.ID, 0, tool.Name, string(tool.Risk), summary, seq))
		result := h.executeAgentTool(ctx, run, conv, members, tool, args, seq)
		h.recordAgentAudit(run, agent, "tool.call", string(tool.Risk), sha256Hex(call.Arguments), sha256Hex(result), tool.Name+" "+summary)
		return result
	case agenttool.RiskWrite, agenttool.RiskExternal:
		return h.runApprovedTool(ctx, run, agent, conv, members, tool, call, args, summary, batcher)
	default:
		return "工具风险等级未知，未执行"
	}
}

// agentApprovers 返回可审批该 run 工具调用的用户：触发者本人 + 会话 owner/admin。
// 参数快照（argsSummary）包含待发送正文摘要，只能发给这些用户，不能广播给普通成员。
func (h *Hub) agentApprovers(convID uint, requesterID uint) []uint {
	ids := []uint{requesterID}
	seen := map[uint]bool{requesterID: true}
	members, err := h.MemberUserIDsCached(convID)
	if err != nil {
		return ids
	}
	for _, uid := range members {
		if seen[uid] {
			continue
		}
		m, mErr := h.deps.Convs.MemberOf(convID, uid)
		if mErr != nil || m == nil {
			continue
		}
		if m.Role == "owner" || m.Role == "admin" {
			ids = append(ids, uid)
			seen[uid] = true
		}
	}
	return ids
}

func (h *Hub) runApprovedTool(ctx context.Context, run *model.AgentRun, agent *model.Agent, conv *model.Conversation, members []uint, tool agenttool.Tool, call agentToolCall, args map[string]any, summary string, batcher *agentBatcher) string {
	now := time.Now()
	expires := now.Add(2 * time.Minute)
	approval := &model.AgentApproval{
		RunID: run.ID, AgentID: run.AgentID, ConversationID: run.ConversationID,
		RequesterID: run.UserID, Tool: tool.Name, Risk: string(tool.Risk),
		Args: string(mustJSON(args)), Status: model.AgentApprovalPending,
		CreatedAt: now, ExpiresAt: &expires,
	}
	metrics.ObserveAgentApproval()
	if err := h.deps.Agents.CreateApproval(approval); err != nil {
		slog.Error("agent approval create", "err", err.Error(), "run", run.ID)
		return "审批创建失败，工具未执行"
	}
	approvers := h.agentApprovers(conv.ID, run.UserID)
	// 审批尚未决策而被放弃（运行结束/事件写入失败）时必须清掉，否则永久 pending。
	abandon := func() {
		if _, err := h.deps.Agents.DecideApproval(approval.ID, model.AgentApprovalCanceled, 0, time.Now()); err != nil {
			slog.Warn("agent approval abandon", "err", err.Error(), "approval", approval.ID)
		}
	}
	seq, evErr := batcher.AddEvent("tool_call", ginH{
		"tool": tool.Name, "risk": string(tool.Risk), "argsSummary": summary, "approvalId": approval.ID,
	})
	if evErr != nil {
		// 审批行刚创建、尚无任何事件/帧引用它，直接删除，避免留下孤儿 pending。
		if _, dErr := h.deps.Agents.DeletePendingApproval(approval.ID); dErr != nil {
			slog.Warn("agent approval rollback", "err", dErr.Error(), "approval", approval.ID)
		}
		if errors.Is(evErr, store.ErrAgentRunClosed) {
			return "运行已结束"
		}
		return "工具事件写入失败"
	}
	h.ToUsers(approvers, agentToolCallFrame(conv.ID, run.ID, approval.ID, tool.Name, string(tool.Risk), summary, seq))
	seq2, evErr := batcher.AddEvent("approval", ginH{
		"approvalId": approval.ID, "status": model.AgentApprovalPending, "expiresAt": expires,
	})
	if evErr != nil {
		abandon()
		h.ToUsers(approvers, agentApprovalFrame(conv.ID, run.ID, approval.ID, model.AgentApprovalCanceled, nil, seq))
		if errors.Is(evErr, store.ErrAgentRunClosed) {
			return "运行已结束"
		}
		return "审批事件写入失败，工具未执行"
	}
	h.ToUsers(approvers, agentApprovalFrame(conv.ID, run.ID, approval.ID, model.AgentApprovalPending, &expires, seq2))
	h.recordAgentAudit(run, agent, "tool.approval", model.AgentApprovalPending, sha256Hex(call.Arguments), "", tool.Name+" "+summary)

	decision := h.waitAgentApproval(ctx, approval.ID, expires)
	if decision == model.AgentApprovalTimeout {
		// 定时器与人工决策可能同时就绪：只有条件更新命中 pending 才算真正超时，
		// 否则以库里已写入的终态（approved/rejected/canceled）为准，避免「已批准却被当作超时」。
		ok, dErr := h.deps.Agents.DecideApproval(approval.ID, model.AgentApprovalTimeout, 0, time.Now())
		if dErr != nil {
			slog.Warn("agent approval timeout decide", "err", dErr.Error(), "approval", approval.ID)
		}
		if !ok {
			cur, qErr := h.deps.Agents.ApprovalByID(approval.ID)
			if qErr == nil && cur != nil {
				decision = cur.Status
			}
		}
	} else if decision == model.AgentApprovalCanceled {
		_, _ = h.deps.Agents.DecideApproval(approval.ID, model.AgentApprovalCanceled, 0, time.Now())
	}
	if decision != model.AgentApprovalCanceled {
		if seq3, evErr := batcher.AddEvent("approval", ginH{"approvalId": approval.ID, "status": decision}); evErr == nil {
			h.ToUsers(approvers, agentApprovalFrame(conv.ID, run.ID, approval.ID, decision, nil, seq3))
		}
	}
	action := "tool." + decision
	status := decision
	if decision == model.AgentApprovalApproved {
		action, status = "tool.result", "ok"
	}
	if decision == model.AgentApprovalCanceled {
		h.recordAgentAudit(run, agent, action, status, sha256Hex(call.Arguments), "", tool.Name+" "+summary)
		return "运行已取消"
	}
	if decision != model.AgentApprovalApproved {
		h.recordAgentAudit(run, agent, action, status, sha256Hex(call.Arguments), "", tool.Name+" "+summary)
		return "用户未批准该操作（" + decision + "），未执行"
	}
	// 批准与 run 取消可能同时发生：执行前再确认 ctx 未取消，避免取消后仍发消息。
	if ctx.Err() != nil {
		h.recordAgentAudit(run, agent, "tool.canceled", model.AgentApprovalCanceled, sha256Hex(call.Arguments), "", tool.Name+" "+summary)
		return "运行已取消"
	}
	result := h.executeAgentTool(ctx, run, conv, members, tool, args, batcher.Seq())
	h.recordAgentAudit(run, agent, action, status, sha256Hex(call.Arguments), sha256Hex(result), tool.Name)
	return result
}

func (h *Hub) waitAgentApproval(ctx context.Context, approvalID uint64, expires time.Time) string {
	ch := make(chan string, 1)
	h.agentApprovals.Store(approvalID, ch)
	defer h.agentApprovals.Delete(approvalID)
	timer := time.NewTimer(time.Until(expires))
	defer timer.Stop()
	return awaitApprovalDecision(ctx, ch, timer)
}

// awaitApprovalDecision 在人工决策、超时与取消之间取值。
// 定时器与决策通道同时就绪时优先采用人工决策：超时是否真正生效由调用方用条件更新判定，
// 避免「已批准却被当作超时未执行」。ctx 已取消时一律视为 canceled。
func awaitApprovalDecision(ctx context.Context, ch <-chan string, timer *time.Timer) string {
	select {
	case d := <-ch:
		if ctx.Err() != nil {
			return model.AgentApprovalCanceled
		}
		return d
	case <-timer.C:
		// 超时与人工决策可能同时就绪，先取走非阻塞到达的决策。
		select {
		case d := <-ch:
			if ctx.Err() != nil {
				return model.AgentApprovalCanceled
			}
			return d
		default:
		}
		return model.AgentApprovalTimeout
	case <-ctx.Done():
		return model.AgentApprovalCanceled
	}
}

// executeAgentTool 执行内置工具；P1 只在进程内做有界 IO，不加载用户代码。
func (h *Hub) executeAgentTool(ctx context.Context, run *model.AgentRun, conv *model.Conversation, members []uint, tool agenttool.Tool, args map[string]any, seq int) string {
	if ctx.Err() != nil {
		return "运行已取消"
	}
	if tool.Source == "mcp" {
		if h.deps.MCP == nil {
			return "MCP 未配置，外部工具不可用"
		}
		out, err := h.deps.MCP.Call(ctx, tool.Name, args)
		if err != nil {
			return "MCP 工具执行失败：" + err.Error()
		}
		return out
	}
	switch tool.Name {
	case "conv_search":
		query, _ := args["query"].(string)
		query = strings.TrimSpace(query)
		if query == "" || utf8.RuneCountInString(query) > 50 {
			return "参数不合法：query 需为 1-50 字符"
		}
		limit := 10
		if v, ok := args["limit"].(float64); ok {
			limit = int(v)
		}
		if limit < 1 {
			limit = 1
		}
		if limit > 20 {
			limit = 20
		}
		if h.deps.Messages == nil {
			return "检索不可用"
		}
		hits, err := h.deps.Messages.Search(run.UserID, conv.ID, query, limit)
		if err != nil {
			return "检索失败"
		}
		if len(hits) == 0 {
			return "没有找到匹配的消息"
		}
		var b strings.Builder
		for _, r := range hits {
			fmt.Fprintf(&b, "[%s] %s: %s\n", r.CreatedAt.Format("2006-01-02 15:04"), r.SenderNickname, textutil.TruncateRunes(r.Content, 200))
		}
		return b.String()
	case "sandbox_echo":
		input, _ := args["input"].(string)
		if input == "" || utf8.RuneCountInString(input) > 4000 {
			return "参数不合法：input 需为 1-4000 字符"
		}
		if h.deps.Agentd == nil {
			return "agentd 未配置，沙箱工具不可用"
		}
		out, err := h.deps.Agentd.Execute(ctx, "echo", []byte(input))
		if err != nil {
			return "沙箱执行失败：" + err.Error()
		}
		return string(out)
	case "conv_send":
		content, _ := args["content"].(string)
		content = strings.TrimSpace(content)
		if content == "" || utf8.RuneCountInString(content) > 5000 {
			return "参数不合法：content 需为 1-5000 字符"
		}
		if h.deps.Messages == nil {
			return "发送不可用"
		}
		agent, err := h.deps.Agents.ByID(run.AgentID)
		if err != nil || agent == nil {
			return "Agent 不存在"
		}
		aid := agent.ID
		msg := &model.Message{
			ConversationID: conv.ID, SenderID: 0, SenderKind: "agent",
			SenderAgentID: &aid, SenderAgentName: agent.Name, SenderAgentAvatarColor: agent.AvatarColor,
			ClientMsgID: fmt.Sprintf("at-%d-%d", run.ID, seq), MsgType: "text",
			Content: content, CreatedAt: time.Now(),
		}
		var outbox *model.MessageOutbox
		if h.OutboxEnabled() {
			outbox = model.NewMessageOutbox(members, 0, msg.ClientMsgID, "")
		}
		if err := h.deps.Messages.CreateWithInbox(msg, members, outbox); err != nil {
			return "发送失败"
		}
		if outbox == nil {
			h.DispatchNow(msg, members, msg.ClientMsgID, "")
		} else {
			h.NotifyOutbox()
		}
		return fmt.Sprintf("已发送消息 #%d", msg.ID)
	}
	return "未知工具"
}

func summarizeToolArgs(tool string, args map[string]any) string {
	if tool == "conv_send" {
		if s, ok := args["content"].(string); ok {
			return textutil.TruncateRunes(s, 500)
		}
	}
	raw, _ := json.Marshal(args)
	return textutil.TruncateRunes(string(raw), 500)
}

func agentToolCallFrame(convID uint, runID, approvalID uint64, tool, risk, summary string, seq int) ginH {
	frame := ginH{
		"type": "agent_tool_call", "convId": convID, "runId": runID,
		"tool": tool, "risk": risk, "argsSummary": summary, "seq": seq,
	}
	if approvalID > 0 {
		frame["approvalId"] = approvalID
	}
	return frame
}

func agentApprovalFrame(convID uint, runID, approvalID uint64, status string, expires *time.Time, seq int) ginH {
	frame := ginH{
		"type": "agent_approval", "convId": convID, "runId": runID,
		"approvalId": approvalID, "status": status, "seq": seq,
	}
	if expires != nil {
		frame["expiresAt"] = *expires
	}
	return frame
}

// finishAgentRun 落最终消息、置终态、写审计并广播 end/error。
// 部分回复（失败/超时）也会保存，messageId 随 agent_error 下发。
func (h *Hub) finishAgentRun(run *model.AgentRun, agent *model.Agent, members []uint, content, status, reason, inputHash string, seq int) {
	if h == nil || h.deps == nil || h.deps.Agents == nil || run == nil || agent == nil {
		return
	}
	// 先条件抢占终态：若已被取消/完成（FinishRun 返回 false），直接返回，
	// 既不落库也不广播，避免用户已取消仍收到并保存完整 AI 回复。
	claimedStatus, claimedReason := status, reason
	ok, err := h.deps.Agents.FinishRun(run.ID, status, reason, nil, seq, time.Now())
	if err != nil {
		slog.Error("agent finish failed", "err", err.Error(), "run", run.ID)
		return
	}
	if !ok {
		return // 已被取消/完成，终态与广播由先到者负责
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
	// 最终状态与抢占时不同（保存失败/无内容）或补上了 messageId 时回填运行记录。
	if status != claimedStatus || reason != claimedReason || messageID != nil {
		if uErr := h.deps.Agents.UpdateRunResult(run.ID, status, reason, messageID); uErr != nil {
			slog.Error("agent update result failed", "err", uErr.Error(), "run", run.ID)
		}
	}
	started := time.Now()
	if run.StartedAt != nil {
		started = *run.StartedAt
	}
	metrics.ObserveAgentRunEnd(status, time.Since(started))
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

// handleAgentApprove 处理 agent.approve：仅触发者或群主/管理员可批准/拒绝；
// 决策写库后唤醒等待中的 run，由 run 侧统一回 agent_approval 帧并继续模型循环。
func (h *Hub) handleAgentApprove(c *Client, f *clientFrame) {
	if h == nil || h.deps == nil || h.deps.Agents == nil || h.deps.Convs == nil {
		h.sendAgentInvokeError(c, f, "Agent 运行时未启用")
		return
	}
	if f.ConvID == 0 || f.ApprovalID == 0 || (f.Decision != "approve" && f.Decision != "reject") {
		h.sendAgentInvokeError(c, f, "审批参数不合法")
		return
	}
	approval, err := h.deps.Agents.ApprovalByID(f.ApprovalID)
	if err != nil {
		slog.Error("agent approval lookup", "err", err.Error(), "approval", f.ApprovalID)
		h.sendAgentInvokeError(c, f, "服务器开小差了，请稍后再试")
		return
	}
	if approval == nil || approval.ConversationID != f.ConvID {
		h.sendAgentInvokeError(c, f, "审批记录不存在")
		return
	}
	member, err := h.deps.Convs.MemberOf(f.ConvID, c.UserID)
	if err != nil {
		slog.Error("agent approval member lookup", "err", err.Error(), "conv", f.ConvID)
		h.sendAgentInvokeError(c, f, "服务器开小差了，请稍后再试")
		return
	}
	if member == nil {
		h.sendAgentInvokeError(c, f, "无权访问该会话")
		return
	}
	run, err := h.deps.Agents.RunByID(approval.RunID)
	if err != nil || run == nil || run.ConversationID != f.ConvID {
		h.sendAgentInvokeError(c, f, "运行记录不存在")
		return
	}
	if run.Status != model.AgentRunRunning {
		_, _ = h.deps.Agents.DecideApproval(approval.ID, model.AgentApprovalCanceled, 0, time.Now())
		h.sendAgentInvokeError(c, f, "运行已结束，审批已作废")
		return
	}
	if run.UserID != c.UserID && member.Role != "owner" && member.Role != "admin" {
		h.sendAgentInvokeError(c, f, "无权审批该操作")
		return
	}
	if approval.Status != model.AgentApprovalPending {
		return // 重复点击/已超时：幂等忽略
	}
	status := model.AgentApprovalApproved
	if f.Decision == "reject" {
		status = model.AgentApprovalRejected
	}
	ok, err := h.deps.Agents.DecideApproval(approval.ID, status, c.UserID, time.Now())
	if err != nil {
		slog.Error("agent approval decide", "err", err.Error(), "approval", approval.ID)
		h.sendAgentInvokeError(c, f, "审批失败，请稍后再试")
		return
	}
	if !ok {
		return
	}
	if v, ok := h.agentApprovals.Load(approval.ID); ok {
		select {
		case v.(chan string) <- status:
		default:
		}
		return
	}
	// 等待方已退出（例如服务重启）：仍把终态广播给会话，避免前端卡片永远 pending。
	if members, mErr := h.MemberUserIDsCached(f.ConvID); mErr == nil && len(members) > 0 {
		h.ToUsers(members, agentApprovalFrame(f.ConvID, run.ID, approval.ID, status, nil, run.LastSeq))
	}
}
