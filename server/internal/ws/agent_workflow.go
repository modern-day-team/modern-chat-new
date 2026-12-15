package ws

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/metrics"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// RunAgentWorkflows 每 30s 领取到期定时任务；ClaimDue 已把 next_run_at 推进，
// 慢任务不会被重复领取。任务触发一次普通 prompt 消息 + 一次 Agent run。
func (h *Hub) RunAgentWorkflows(ctx context.Context) {
	if h == nil || h.deps == nil || h.deps.Workflows == nil {
		return
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.drainWorkflows(ctx)
		}
	}
}

func (h *Hub) drainWorkflows(ctx context.Context) {
	rows, err := h.deps.Workflows.ClaimDue(time.Now(), 5)
	if err != nil {
		slog.Warn("agent workflow claim failed", "err", err.Error())
		return
	}
	for _, wf := range rows {
		h.runWorkflow(ctx, wf)
	}
}

func (h *Hub) runWorkflow(ctx context.Context, wf model.AgentWorkflow) {
	fail := func(reason string) {
		if err := h.deps.Workflows.MarkRun(wf.ID, time.Now(), reason); err != nil {
			slog.Warn("agent workflow mark failed", "workflow", wf.ID, "err", err.Error())
		}
	}
	if !wf.Enabled {
		return
	}
	conv, err := h.deps.Convs.ByID(wf.ConversationID)
	if err != nil || conv == nil {
		fail("会话不存在")
		return
	}
	member, err := h.deps.Convs.MemberOf(wf.ConversationID, wf.OwnerID)
	if err != nil || member == nil {
		fail("任务所有者已不在会话")
		return
	}
	agent, err := h.deps.Agents.ByID(wf.AgentID)
	if err != nil || agent == nil || !agent.Enabled {
		fail("Agent 不存在或已停用")
		return
	}
	bound, err := h.deps.Agents.IsBound(wf.ConversationID, wf.AgentID)
	if err != nil || !bound {
		fail("Agent 未绑定到该会话")
		return
	}
	if conv.E2EEEnabled {
		fail("加密会话不支持服务端 Agent")
		return
	}
	if agent.DailyLimit > 0 {
		n, qErr := h.deps.Agents.CountRunsToday(agent.ID, wf.OwnerID, startOfDay(time.Now()))
		if qErr != nil || n >= int64(agent.DailyLimit) {
			fail("已达到该 Agent 的今日调用上限")
			return
		}
	}
	release, ok := h.acquireAgentRun(agent.ID)
	if !ok {
		fail("Agent 繁忙，本轮跳过")
		return
	}
	members, err := h.MemberUserIDsCached(wf.ConversationID)
	if err != nil || len(members) == 0 {
		release()
		fail("会话成员读取失败")
		return
	}
	now := time.Now()
	msg := &model.Message{
		ConversationID: wf.ConversationID, SenderID: wf.OwnerID,
		ClientMsgID: fmt.Sprintf("wf-%d-%d", wf.ID, now.Unix()),
		MsgType:     "text", Content: wf.Prompt, CreatedAt: now,
	}
	var outbox *model.MessageOutbox
	if h.OutboxEnabled() {
		outbox = model.NewMessageOutbox(members, wf.OwnerID, msg.ClientMsgID, "")
	}
	if err := h.deps.Messages.CreateWithInbox(msg, members, outbox); err != nil {
		release()
		fail("Prompt 消息落库失败")
		return
	}
	if outbox == nil {
		h.DispatchNow(msg, members, msg.ClientMsgID, "")
	} else {
		h.NotifyOutbox()
	}
	run := &model.AgentRun{
		ConversationID: wf.ConversationID, AgentID: agent.ID, UserID: wf.OwnerID,
		TriggerMessageID: uint64(msg.ID), TriggerClientMsgID: msg.ClientMsgID,
		Status: model.AgentRunRunning, StartedAt: &now,
	}
	if err := h.deps.Agents.CreateRun(run); err != nil {
		release()
		fail("Agent 运行记录创建失败")
		return
	}
	metrics.ObserveAgentRunStart()
	h.recordAgentAudit(run, agent, "run.start", model.AgentRunRunning, sha256Hex(msg.Content), "", "workflow:"+wf.Name)
	h.ToUsers(members, agentStartFrame(run))
	runCtx, cancel := context.WithCancel(ctx)
	h.agentRunCancels.Store(run.ID, cancel)
	go h.runAgent(runCtx, cancel, release, run, agent, conv, members, msg)
	fail("") // 只更新 last_run_at/last_error，next_run_at 已由 ClaimDue 推进
}
