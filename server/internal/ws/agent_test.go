package ws

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/agenttool"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

func TestParseAgentDelta(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{`{"choices":[{"delta":{"content":"你好"}}]}`, "你好"},
		{`{"choices":[{"message":{"content":"兜底"}}]}`, "兜底"},
		{`{"choices":[]}`, ""},
		{`{"choices":[{"delta":{"role":"assistant"}}]}`, ""},
		{`not-json`, ""},
	}
	for _, c := range cases {
		if got := parseAgentDelta([]byte(c.raw)); got != c.want {
			t.Fatalf("parseAgentDelta(%s) = %q，期望 %q", c.raw, got, c.want)
		}
	}
}

func TestBuildAgentMessagesBasic(t *testing.T) {
	hub := NewHub(&Deps{})
	conv := &model.Conversation{ID: 1, Type: 1}
	agent := &model.Agent{Name: "小助手", SystemPrompt: "只回答一句话"}
	prompt := &model.Message{ID: 2, SenderID: 7, Content: "你好", MsgType: "text"}
	msgs := hub.buildAgentMessages(conv, agent, prompt)
	if len(msgs) != 2 {
		t.Fatalf("messages len=%d", len(msgs))
	}
	if msgs[0].Role != "system" || !strings.Contains(msgs[0].Content, "小助手") || !strings.Contains(msgs[0].Content, "只回答一句话") {
		t.Fatalf("system prompt 错误: %#v", msgs[0])
	}
	if msgs[1].Role != "user" || msgs[1].Content != "你好" {
		t.Fatalf("prompt 错误: %#v", msgs[1])
	}
}

func TestAgentFrames(t *testing.T) {
	started := time.Now()
	run := &model.AgentRun{
		ID: 9, ConversationID: 1, AgentID: 3, TriggerClientMsgID: "uuid",
		StartedAt: &started,
	}
	start := agentStartFrame(run)
	if start["type"] != "agent_start" || start["runId"] != uint64(9) || start["seq"] != 0 || start["clientMsgId"] != "uuid" {
		t.Fatalf("agent_start 帧错误: %#v", start)
	}
	world := uint64(1026)
	end := agentEndFrame(1, 9, world, 4)
	if end["type"] != "agent_end" || end["messageId"] != world || end["seq"] != 4 {
		t.Fatalf("agent_end 帧错误: %#v", end)
	}
	errFrame := agentRunErrorFrame(run, 3, nil, "AI 上游不可用")
	if errFrame["type"] != "agent_error" || errFrame["runId"] != uint64(9) || errFrame["seq"] != 3 {
		t.Fatalf("agent_error 帧错误: %#v", errFrame)
	}
	if _, ok := errFrame["messageId"]; ok {
		t.Fatal("无部分回复时不应带 messageId")
	}
	invokeErr := agentInvokeErrorFrame(1, 3, "uuid", "Agent 未绑定到该会话")
	if invokeErr["type"] != "agent_error" || invokeErr["clientMsgId"] != "uuid" || invokeErr["agentId"] != uint64(3) {
		t.Fatalf("invoke 级 agent_error 帧错误: %#v", invokeErr)
	}
	if _, ok := invokeErr["runId"]; ok {
		t.Fatal("invoke 级失败不应带 runId")
	}
}

func TestStartOfDayAndSha(t *testing.T) {
	now := time.Date(2026, 12, 15, 18, 30, 0, 0, time.Local)
	start := startOfDay(now)
	if start.Hour() != 0 || start.Minute() != 0 || start.Second() != 0 || start.Day() != 15 {
		t.Fatalf("startOfDay=%v", start)
	}
	if got := sha256Hex("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("sha256Hex=%s", got)
	}
}

func TestSummarizeToolArgs(t *testing.T) {
	if got := summarizeToolArgs("conv_send", map[string]any{"content": "记得开会"}); got != "记得开会" {
		t.Fatalf("conv_send 摘要=%q", got)
	}
	got := summarizeToolArgs("conv_search", map[string]any{"query": "部署", "limit": float64(5)})
	if !strings.Contains(got, `"query":"部署"`) || !strings.Contains(got, `"limit":5`) {
		t.Fatalf("通用 JSON 摘要=%q", got)
	}
	long := strings.Repeat("字", 600)
	if n := len([]rune(summarizeToolArgs("conv_send", map[string]any{"content": long}))); n > 501 {
		t.Fatalf("摘要未截断: %d", n)
	}
}

func TestToolCallsPayload(t *testing.T) {
	payload := toolCallsPayload([]agentToolCall{{ID: "call_1", Name: "conv_send", Arguments: `{"content":"x"}`}})
	if len(payload) != 1 || payload[0]["id"] != "call_1" || payload[0]["type"] != "function" {
		t.Fatalf("payload=%#v", payload)
	}
	fn, ok := payload[0]["function"].(map[string]any)
	if !ok || fn["name"] != "conv_send" || fn["arguments"] != `{"content":"x"}` {
		t.Fatalf("function=%#v", payload[0]["function"])
	}
}

func TestAgentApprovalFrames(t *testing.T) {
	expires := time.Now().Add(2 * time.Minute)
	call := agentToolCallFrame(1, 9, 12, "conv_send", "write", "记得开会", 6)
	if call["type"] != "agent_tool_call" || call["approvalId"] != uint64(12) || call["seq"] != 6 {
		t.Fatalf("tool_call 帧错误: %#v", call)
	}
	pending := agentApprovalFrame(1, 9, 12, model.AgentApprovalPending, &expires, 7)
	if pending["type"] != "agent_approval" || pending["status"] != model.AgentApprovalPending || pending["approvalId"] != uint64(12) {
		t.Fatalf("approval 帧错误: %#v", pending)
	}
	if _, ok := agentToolCallFrame(1, 9, 0, "conv_search", "read", "q", 1)["approvalId"]; ok {
		t.Fatal("只读工具不应带 approvalId")
	}
}

// 定时器与人工批准同时就绪时，必须优先采用人工决策，不能被当作超时。
func TestAwaitApprovalPrefersDecisionOverTimer(t *testing.T) {
	ch := make(chan string, 1)
	ch <- model.AgentApprovalApproved
	timer := time.NewTimer(-time.Second)
	defer timer.Stop()

	if got := awaitApprovalDecision(context.Background(), ch, timer); got != model.AgentApprovalApproved {
		t.Fatalf("已批准时返回 %q，期望 approved", got)
	}
}

// run 已取消时即使收到批准也不能执行写工具，须返回 canceled。
func TestAwaitApprovalRejectsAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ch := make(chan string, 1)
	ch <- model.AgentApprovalApproved
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()

	if got := awaitApprovalDecision(ctx, ch, timer); got != model.AgentApprovalCanceled {
		t.Fatalf("已取消时返回 %q，期望 canceled", got)
	}
}

// 等待结束后必须清理审批等待通道，避免 agent.approve 向已退出的 run 投递。
func TestWaitAgentApprovalCleansWaiter(t *testing.T) {
	hub := NewHub(&Deps{})
	done := make(chan string, 1)
	go func() {
		done <- hub.waitAgentApproval(context.Background(), 44, time.Now().Add(time.Hour))
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		v, ok := hub.agentApprovals.Load(uint64(44))
		if !ok {
			time.Sleep(time.Millisecond)
			continue
		}
		v.(chan string) <- model.AgentApprovalRejected
		break
	}
	if got := <-done; got != model.AgentApprovalRejected {
		t.Fatalf("审批决策返回 %q，期望 rejected", got)
	}
	if _, ok := hub.agentApprovals.Load(uint64(44)); ok {
		t.Fatal("等待结束后应清理等待通道")
	}
}

func TestExecuteAgentToolRefusesCanceledContext(t *testing.T) {
	hub := NewHub(&Deps{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := hub.executeAgentTool(ctx, nil, &model.Conversation{ID: 1}, nil, agenttool.Tool{Name: "conv_send"}, map[string]any{"content": "hi"}, 0); got != "运行已取消" {
		t.Fatalf("取消后仍执行工具: %q", got)
	}
}

type fakeAgentd struct {
	out []byte
	err error
}

func (f fakeAgentd) Execute(ctx context.Context, tool string, input []byte) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	return append(f.out, input...), nil
}

func TestExecuteSandboxEcho(t *testing.T) {
	hub := NewHub(&Deps{Agentd: fakeAgentd{out: []byte("out:")}})
	run := &model.AgentRun{ID: 1, ConversationID: 1, AgentID: 3, UserID: 7}
	conv := &model.Conversation{ID: 1}
	if got := hub.executeAgentTool(context.Background(), run, conv, []uint{7}, agenttool.Tool{Name: "sandbox_echo", Source: "builtin"}, map[string]any{"input": "hi"}, 1); got != "out:hi" {
		t.Fatalf("sandbox_echo=%q", got)
	}
	noAgentd := NewHub(&Deps{})
	if got := noAgentd.executeAgentTool(context.Background(), run, conv, nil, agenttool.Tool{Name: "sandbox_echo", Source: "builtin"}, map[string]any{"input": "hi"}, 1); !strings.Contains(got, "agentd 未配置") {
		t.Fatalf("未配置时应明确拒绝: %q", got)
	}
}

func TestExecuteMCPToolWithoutManager(t *testing.T) {
	hub := NewHub(&Deps{})
	run := &model.AgentRun{ID: 1, ConversationID: 1}
	conv := &model.Conversation{ID: 1}
	got := hub.executeAgentTool(context.Background(), run, conv, nil,
		agenttool.Tool{Name: "mcp_fake_echo", Source: "mcp", Risk: agenttool.RiskExternal},
		map[string]any{"input": "x"}, 1)
	if !strings.Contains(got, "MCP 未配置") {
		t.Fatalf("未配置 MCP 应明确拒绝: %q", got)
	}
}
