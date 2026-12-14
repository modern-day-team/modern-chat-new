package chat

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

func TestValidateAgentName(t *testing.T) {
	cases := []struct {
		in    string
		want  string
		valid bool
	}{
		{"  小助手  ", "小助手", true},
		{"a", "a", true},
		{strings.Repeat("名", 30), strings.Repeat("名", 30), true},
		{strings.Repeat("名", 31), "", false},
		{"   ", "", false},
	}
	for _, c := range cases {
		got, ok := validateAgentName(c.in)
		if ok != c.valid || got != c.want {
			t.Fatalf("validateAgentName(%q) = (%q,%v)，期望 (%q,%v)", c.in, got, ok, c.want, c.valid)
		}
	}
}

func TestValidAvatarColor(t *testing.T) {
	for _, ok := range []string{"#0052D9", "#abcdef", "#ABCDEF"} {
		if !validAvatarColor(ok) {
			t.Fatalf("合法颜色被拒: %s", ok)
		}
	}
	for _, bad := range []string{"", "#0052D", "#0052D99", "0052D9", "#GGGGGG", "#0052d9 "} {
		if validAvatarColor(bad) {
			t.Fatalf("非法颜色被接受: %q", bad)
		}
	}
}

func TestBriefAgentsDoesNotLeakPrompt(t *testing.T) {
	rows := []model.Agent{{
		ID: 3, OwnerID: 7, Name: "小助手", AvatarColor: "#0052D9",
		SystemPrompt: "秘密提示词", Model: "gpt-4o-mini", Enabled: true,
		RatePerMin: 6, DailyLimit: 200, MaxTokens: 2048,
	}}
	briefs := briefAgents(rows)
	if len(briefs) != 1 {
		t.Fatalf("briefs len=%d", len(briefs))
	}
	b, _ := json.Marshal(briefs[0])
	if strings.Contains(string(b), "秘密提示词") || strings.Contains(string(b), "systemPrompt") {
		t.Fatalf("AgentBrief 泄露提示词: %s", b)
	}
	if !strings.Contains(string(b), `"name":"小助手"`) {
		t.Fatalf("AgentBrief 缺少名称: %s", b)
	}
}

func TestEventViews(t *testing.T) {
	rows := []model.AgentRunEvent{
		{RunID: 1, Seq: 1, Kind: "delta", Payload: `{"text":"好的，"}`},
		{RunID: 1, Seq: 2, Kind: "tool_call", Payload: `{"name":"search"}`},
		{RunID: 1, Seq: 3, Kind: "delta", Payload: `not-json`},
	}
	views := eventViews(rows)
	if len(views) != 3 {
		t.Fatalf("views len=%d", len(views))
	}
	if views[0].Seq != 1 || views[0].Text != "好的，" || views[0].Payload != nil {
		t.Fatalf("delta 解析错误: %#v", views[0])
	}
	if views[1].Kind != "tool_call" || string(views[1].Payload) != `{"name":"search"}` {
		t.Fatalf("payload 透传错误: %#v", views[1])
	}
	if views[2].Text != "" || views[2].Payload != nil {
		t.Fatalf("坏 JSON 不应透传: %#v", views[2])
	}
}

// Agent 路由必须在已登录组内，且与既有 /conversations/:id 路由共存。
func TestAgentRoutesRegistered(t *testing.T) {
	b, err := os.ReadFile("../../router/router.go")
	if err != nil {
		t.Fatalf("read router.go: %v", err)
	}
	src := string(b)
	for _, route := range []string{
		`authed.GET("/agents", agentH.List)`,
		`authed.POST("/agents", agentManageLimit, agentH.Create)`,
		`authed.GET("/agents/:id", agentH.Get)`,
		`authed.PATCH("/agents/:id", agentManageLimit, agentH.Update)`,
		`authed.DELETE("/agents/:id", agentManageLimit, agentH.Delete)`,
		`authed.GET("/agents/:id/audits", agentH.Audits)`,
		`authed.GET("/agents/:id/audits/verify", agentH.VerifyAudits)`,
		`authed.GET("/conversations/:id/agents", agentH.ConversationAgents)`,
		`authed.POST("/conversations/:id/agents", agentManageLimit, agentH.Bind)`,
		`authed.DELETE("/conversations/:id/agents/:agentId", agentManageLimit, agentH.Unbind)`,
		`authed.GET("/conversations/:id/agent-runs", agentH.Runs)`,
		`authed.GET("/conversations/:id/agent-runs/:runId", agentH.RunDetail)`,
	} {
		if !strings.Contains(src, route) {
			t.Fatalf("missing agent route: %s", route)
		}
	}
}
