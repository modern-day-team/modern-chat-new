package ws

import (
	"strings"
	"testing"
	"time"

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
