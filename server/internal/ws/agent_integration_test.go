//go:build integration

// Agent 运行时集成测试：需要 MySQL。覆盖 prompt 落库 → SSE 流式 → 增量落库 →
// 最终 Agent 消息 → 审计的完整链路；不依赖 WebSocket 连接（直接调用 Hub 的处理函数）。
package ws

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/middleware"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

func TestAgentRunIntegration(t *testing.T) {
	dsn := os.Getenv("DB_DSN")
	if dsn == "" {
		dsn = "root:root@tcp(127.0.0.1:3306)/modernchat_test?charset=utf8mb4&parseTime=True&loc=Local"
	}
	db, err := store.Open(dsn, 3, time.Second)
	if err != nil {
		if os.Getenv("DB_DSN") != "" || os.Getenv("CI") != "" {
			t.Fatalf("集成测试数据库连接失败：%v", err)
		}
		t.Skipf("需要本机 MySQL：%v", err)
	}
	if err := store.AutoMigrate(db); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	users := store.NewUserStore(db)
	convs := store.NewConversationStore(db)
	msgs := store.NewMessageStore(db)
	agents := store.NewAgentStore(db)

	suffix := time.Now().UnixNano()
	owner := &model.User{Username: fmt.Sprintf("ai%d", suffix%1_000_000_000_000), Nickname: "集成测试", Role: "user"}
	if err := users.Create(owner); err != nil {
		t.Fatalf("create user: %v", err)
	}
	conv := &model.Conversation{Type: 1}
	if err := convs.Create(conv); err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	if err := convs.AddMembers([]model.ConversationMember{{ConversationID: conv.ID, UserID: owner.ID, Role: "member"}}); err != nil {
		t.Fatalf("add member: %v", err)
	}
	agent := &model.Agent{
		OwnerID: owner.ID, Name: fmt.Sprintf("助手%d", suffix%100000),
		AvatarColor: "#0052D9", SystemPrompt: "你是测试助手",
		Enabled: true, RatePerMin: 60, DailyLimit: 100, MaxTokens: 256,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := agents.Create(agent); err != nil {
		t.Fatalf("create agent: %v", err)
	}
	if err := agents.Bind(conv.ID, agent.ID, owner.ID); err != nil {
		t.Fatalf("bind agent: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Exec("DELETE FROM agent_audits WHERE agent_id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM agent_run_events WHERE run_id IN (SELECT id FROM agent_runs WHERE agent_id = ?)", agent.ID).Error
		_ = db.Exec("DELETE FROM agent_runs WHERE agent_id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM conversation_agents WHERE agent_id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM agents WHERE id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM messages WHERE conversation_id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM user_conversations WHERE conversation_id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM conversation_members WHERE conversation_id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM conversations WHERE id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM users WHERE id = ?", owner.ID).Error
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"你\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	hub := NewHub(&Deps{
		Convs: convs, Messages: msgs, Agents: agents,
		MsgLimiter: middleware.NewLimiterStore(100, 100),
		AgentAI: AgentAIOptions{
			// 占位凭据：上游是本地 httptest，不访问真实服务
			Enabled: true, BaseURL: srv.URL, APIKey: "test" + "-key", Model: "test-model",
			Timeout: 5 * time.Second, AllowPrivate: true,
		},
	})
	c := &Client{UserID: owner.ID, send: make(chan []byte, 100), hub: hub}
	clientMsgID := fmt.Sprintf("agent-it-%d", suffix)
	f := &clientFrame{Type: "agent.invoke", ConvID: conv.ID, AgentID: agent.ID, ClientMsgID: clientMsgID, Content: "你好"}
	hub.handleAgentInvoke(c, f)

	prompt, err := msgs.ByClientMsg(conv.ID, clientMsgID)
	if err != nil || prompt == nil {
		t.Fatalf("prompt 未落库: %#v err=%v", prompt, err)
	}
	var run *model.AgentRun
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		run, err = agents.RunByTrigger(conv.ID, uint64(prompt.ID))
		if err == nil && run != nil && run.Status != model.AgentRunRunning {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if run == nil {
		t.Fatal("run 未创建")
	}
	if run.Status != model.AgentRunDone {
		t.Fatalf("run 状态 %s，期望 done（error=%s）", run.Status, run.Error)
	}
	if run.MessageID == nil {
		t.Fatal("done run 缺少 messageId")
	}
	reply, err := msgs.ByID(uint(*run.MessageID))
	if err != nil || reply == nil {
		t.Fatalf("回复消息不存在: %v", err)
	}
	if reply.SenderKind != "agent" || reply.SenderAgentID == nil || *reply.SenderAgentID != agent.ID {
		t.Fatalf("回复发送者错误: %#v", reply)
	}
	if reply.Content != "你好" {
		t.Fatalf("回复内容=%q，期望 你好", reply.Content)
	}
	if reply.SenderAgentName != agent.Name || reply.SenderAgentAvatarColor != agent.AvatarColor {
		t.Fatalf("发送者快照错误: %#v", reply)
	}
	events, err := agents.EventsAfter(run.ID, 0)
	if err != nil || len(events) == 0 {
		t.Fatalf("增量事件缺失: %#v err=%v", events, err)
	}
	var joined strings.Builder
	lastSeq := 0
	for _, ev := range events {
		if ev.Seq != lastSeq+1 {
			t.Fatalf("seq 不连续: %d -> %d", lastSeq, ev.Seq)
		}
		lastSeq = ev.Seq
		var p struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(ev.Payload), &p); err != nil {
			t.Fatalf("事件 payload 解析失败: %v", err)
		}
		joined.WriteString(p.Text)
	}
	if joined.String() != "你好" {
		t.Fatalf("增量拼接=%q", joined.String())
	}
	audits, err := agents.Audits(agent.ID, owner.ID, 10)
	if err != nil || len(audits) < 2 {
		t.Fatalf("审计行不足: %#v err=%v", audits, err)
	}
}

func jsonUnmarshal(raw string, v any) error {
	return json.Unmarshal([]byte(raw), v)
}

// TestAgentApprovalIntegration 覆盖写工具审批：模型请求 conv_send → 落审批 →
// 人类批准 → 执行发消息 → 第二轮模型给出最终回复。无 MySQL 时跳过。
func TestAgentApprovalIntegration(t *testing.T) {
	dsn := os.Getenv("DB_DSN")
	if dsn == "" {
		dsn = "root:root@tcp(127.0.0.1:3306)/modernchat_test?charset=utf8mb4&parseTime=True&loc=Local"
	}
	db, err := store.Open(dsn, 3, time.Second)
	if err != nil {
		if os.Getenv("DB_DSN") != "" || os.Getenv("CI") != "" {
			t.Fatalf("集成测试数据库连接失败：%v", err)
		}
		t.Skipf("需要本机 MySQL：%v", err)
	}
	if err := store.AutoMigrate(db); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	users := store.NewUserStore(db)
	convs := store.NewConversationStore(db)
	msgs := store.NewMessageStore(db)
	agents := store.NewAgentStore(db)

	suffix := time.Now().UnixNano()
	owner := &model.User{Username: fmt.Sprintf("ap%d", suffix%1_000_000_000_000), Nickname: "审批测试", Role: "user"}
	if err := users.Create(owner); err != nil {
		t.Fatalf("create user: %v", err)
	}
	conv := &model.Conversation{Type: 1}
	if err := convs.Create(conv); err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	if err := convs.AddMembers([]model.ConversationMember{{ConversationID: conv.ID, UserID: owner.ID, Role: "member"}}); err != nil {
		t.Fatalf("add member: %v", err)
	}
	agent := &model.Agent{
		OwnerID: owner.ID, Name: fmt.Sprintf("审批助手%d", suffix%100000),
		AvatarColor: "#0052D9", SystemPrompt: "你是测试助手",
		Enabled: true, RatePerMin: 60, DailyLimit: 100, MaxTokens: 256,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := agents.Create(agent); err != nil {
		t.Fatalf("create agent: %v", err)
	}
	if err := agents.Bind(conv.ID, agent.ID, owner.ID); err != nil {
		t.Fatalf("bind agent: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Exec("DELETE FROM agent_approvals WHERE agent_id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM agent_audits WHERE agent_id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM agent_audit_heads WHERE agent_id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM agent_run_events WHERE run_id IN (SELECT id FROM agent_runs WHERE agent_id = ?)", agent.ID).Error
		_ = db.Exec("DELETE FROM agent_runs WHERE agent_id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM conversation_agents WHERE agent_id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM agents WHERE id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM messages WHERE conversation_id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM user_conversations WHERE conversation_id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM conversation_members WHERE conversation_id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM conversations WHERE id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM users WHERE id = ?", owner.ID).Error
	})

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"conv_send\",\"arguments\":\"{\\\"content\\\":\\\"记得开会\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"已提醒\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	hub := NewHub(&Deps{
		Convs: convs, Messages: msgs, Agents: agents,
		MsgLimiter: middleware.NewLimiterStore(100, 100),
		AgentAI: AgentAIOptions{
			// 占位凭据：上游是本地 httptest，不访问真实服务
			Enabled: true, BaseURL: srv.URL, APIKey: "test" + "-key", Model: "test-model",
			Timeout: 5 * time.Second, AllowPrivate: true,
		},
	})
	c := &Client{UserID: owner.ID, send: make(chan []byte, 100), hub: hub}
	clientMsgID := fmt.Sprintf("agent-ap-%d", suffix)
	hub.handleAgentInvoke(c, &clientFrame{Type: "agent.invoke", ConvID: conv.ID, AgentID: agent.ID, ClientMsgID: clientMsgID, Content: "提醒大家开会"})

	prompt, err := msgs.ByClientMsg(conv.ID, clientMsgID)
	if err != nil || prompt == nil {
		t.Fatalf("prompt 未落库: %#v err=%v", prompt, err)
	}
	var run *model.AgentRun
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		run, err = agents.RunByTrigger(conv.ID, uint64(prompt.ID))
		if err == nil && run != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if run == nil {
		t.Fatal("run 未创建")
	}

	var approval model.AgentApproval
	deadline = time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if err := db.Where("run_id = ?", run.ID).First(&approval).Error; err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if approval.ID == 0 {
		t.Fatal("审批行未创建")
	}
	if approval.Tool != "conv_send" || approval.Status != model.AgentApprovalPending {
		t.Fatalf("审批行错误: %#v", approval)
	}
	hub.handleAgentApprove(c, &clientFrame{Type: "agent.approve", ConvID: conv.ID, ApprovalID: approval.ID, Decision: "approve"})

	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		run, err = agents.RunByID(run.ID)
		if err == nil && run != nil && run.Status != model.AgentRunRunning {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if run == nil || run.Status != model.AgentRunDone {
		t.Fatalf("run 状态 %v（error=%v）", run, run.Error)
	}
	if run.MessageID == nil {
		t.Fatal("done run 缺少 messageId")
	}
	reply, _ := msgs.ByID(uint(*run.MessageID))
	if reply == nil || reply.Content != "已提醒" {
		t.Fatalf("最终回复=%#v", reply)
	}
	var sent []model.Message
	if e := db.Where("conversation_id = ? AND content = ?", conv.ID, "记得开会").Find(&sent).Error; e != nil || len(sent) == 0 {
		t.Fatalf("conv_send 消息未落库: %#v err=%v", sent, e)
	}
	if sent[0].SenderKind != "agent" || sent[0].SenderAgentID == nil || *sent[0].SenderAgentID != agent.ID {
		t.Fatalf("工具发送者错误: %#v", sent[0])
	}
}

// TestE2EEAgentEnvelopeStoresOnlyCiphertext 断言服务端对 E2EE 端侧 Agent 信封零明文：
// 消息正文原样存 enc1.，会话预览降级为 encrypted，消息搜索不命中明文。
func TestE2EEAgentEnvelopeStoresOnlyCiphertext(t *testing.T) {
	dsn := os.Getenv("DB_DSN")
	if dsn == "" {
		dsn = "root:root@tcp(127.0.0.1:3306)/modernchat_test?charset=utf8mb4&parseTime=True&loc=Local"
	}
	db, err := store.Open(dsn, 3, time.Second)
	if err != nil {
		if os.Getenv("DB_DSN") != "" || os.Getenv("CI") != "" {
			t.Fatalf("集成测试数据库连接失败：%v", err)
		}
		t.Skipf("需要本机 MySQL：%v", err)
	}
	if err := store.AutoMigrate(db); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	users := store.NewUserStore(db)
	convs := store.NewConversationStore(db)
	msgs := store.NewMessageStore(db)

	suffix := time.Now().UnixNano()
	owner := &model.User{Username: fmt.Sprintf("ee%d", suffix%1_000_000_000_000), Nickname: "E2EE 测试", Role: "user"}
	if err := users.Create(owner); err != nil {
		t.Fatalf("create user: %v", err)
	}
	conv := &model.Conversation{Type: 1, E2EEEnabled: true}
	if err := convs.Create(conv); err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	if err := convs.AddMembers([]model.ConversationMember{{ConversationID: conv.ID, UserID: owner.ID, Role: "member"}}); err != nil {
		t.Fatalf("add member: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Exec("DELETE FROM messages WHERE conversation_id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM user_conversations WHERE conversation_id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM conversation_members WHERE conversation_id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM conversations WHERE id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM users WHERE id = ?", owner.ID).Error
	})

	plain := `{"v":1,"kind":"agent","agent":{"name":"小助手"},"text":"端侧私密回复"}`
	cipher := "enc1." + base64.RawURLEncoding.EncodeToString([]byte(plain))
	msg := &model.Message{
		ConversationID: conv.ID, SenderID: owner.ID,
		ClientMsgID: fmt.Sprintf("e2ee-%d", suffix),
		MsgType:     "text", Content: cipher, CreatedAt: time.Now(),
	}
	if err := msgs.CreateWithInbox(msg, []uint{owner.ID}); err != nil {
		t.Fatalf("CreateWithInbox: %v", err)
	}
	got, err := msgs.ByID(msg.ID)
	if err != nil || got == nil || got.Content != cipher {
		t.Fatalf("密文未原样落库: %#v err=%v", got, err)
	}
	var raw string
	if err := db.Raw("SELECT content FROM messages WHERE id = ?", msg.ID).Scan(&raw).Error; err != nil {
		t.Fatalf("raw read: %v", err)
	}
	if strings.Contains(raw, "端侧私密回复") || strings.Contains(raw, `"kind":"agent"`) {
		t.Fatalf("服务端落库出现明文: %s", raw)
	}
	if hits, err := msgs.Search(owner.ID, conv.ID, "端侧私密回复", 10); err != nil || len(hits) != 0 {
		t.Fatalf("E2EE 搜索不应命中明文: hits=%#v err=%v", hits, err)
	}
	views, err := convs.ListFor(owner.ID)
	if err != nil {
		t.Fatalf("ListFor: %v", err)
	}
	for _, v := range views {
		if v.ID != conv.ID {
			continue
		}
		if v.LastMessageType == nil || *v.LastMessageType != "encrypted" {
			t.Fatalf("E2EE 预览类型错误: %#v", v.LastMessageType)
		}
		if v.LastMessagePreview != nil && *v.LastMessagePreview != "" {
			t.Fatalf("E2EE 预览泄露明文: %q", *v.LastMessagePreview)
		}
		return
	}
	t.Fatal("E2EE 会话不在列表")
}

// TestAgentWorkflowIntegration 覆盖跨会话定时任务：到期任务 → 以 owner 身份落 prompt →
// 启动 run → Agent 回复；无 MySQL 时跳过。
func TestAgentWorkflowIntegration(t *testing.T) {
	dsn := os.Getenv("DB_DSN")
	if dsn == "" {
		dsn = "root:root@tcp(127.0.0.1:3306)/modernchat_test?charset=utf8mb4&parseTime=True&loc=Local"
	}
	db, err := store.Open(dsn, 3, time.Second)
	if err != nil {
		if os.Getenv("DB_DSN") != "" || os.Getenv("CI") != "" {
			t.Fatalf("集成测试数据库连接失败：%v", err)
		}
		t.Skipf("需要本机 MySQL：%v", err)
	}
	if err := store.AutoMigrate(db); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	users := store.NewUserStore(db)
	convs := store.NewConversationStore(db)
	msgs := store.NewMessageStore(db)
	agents := store.NewAgentStore(db)
	workflows := store.NewAgentWorkflowStore(db)

	suffix := time.Now().UnixNano()
	owner := &model.User{Username: fmt.Sprintf("wf%d", suffix%1_000_000_000_000), Nickname: "工作流测试", Role: "user"}
	if err := users.Create(owner); err != nil {
		t.Fatalf("create user: %v", err)
	}
	conv := &model.Conversation{Type: 1}
	if err := convs.Create(conv); err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	if err := convs.AddMembers([]model.ConversationMember{{ConversationID: conv.ID, UserID: owner.ID, Role: "member"}}); err != nil {
		t.Fatalf("add member: %v", err)
	}
	agent := &model.Agent{
		OwnerID: owner.ID, Name: fmt.Sprintf("工作流助手%d", suffix%100000), AvatarColor: "#0052D9",
		Enabled: true, RatePerMin: 60, DailyLimit: 100, MaxTokens: 256,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := agents.Create(agent); err != nil {
		t.Fatalf("create agent: %v", err)
	}
	if err := agents.Bind(conv.ID, agent.ID, owner.ID); err != nil {
		t.Fatalf("bind agent: %v", err)
	}
	wf := &model.AgentWorkflow{
		OwnerID: owner.ID, AgentID: agent.ID, ConversationID: conv.ID,
		Name: fmt.Sprintf("定时%d", suffix%100000), Prompt: "写一条问候",
		IntervalMinutes: 5, Enabled: true, NextRunAt: time.Now().Add(-time.Minute),
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := workflows.Create(wf); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Exec("DELETE FROM agent_workflows WHERE id = ?", wf.ID).Error
		_ = db.Exec("DELETE FROM agent_audits WHERE agent_id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM agent_audit_heads WHERE agent_id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM agent_run_events WHERE run_id IN (SELECT id FROM agent_runs WHERE agent_id = ?)", agent.ID).Error
		_ = db.Exec("DELETE FROM agent_runs WHERE agent_id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM conversation_agents WHERE agent_id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM agents WHERE id = ?", agent.ID).Error
		_ = db.Exec("DELETE FROM messages WHERE conversation_id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM user_conversations WHERE conversation_id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM conversation_members WHERE conversation_id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM conversations WHERE id = ?", conv.ID).Error
		_ = db.Exec("DELETE FROM users WHERE id = ?", owner.ID).Error
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"工作流回复\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	hub := NewHub(&Deps{
		Convs: convs, Messages: msgs, Agents: agents, Workflows: workflows,
		MsgLimiter: middleware.NewLimiterStore(100, 100),
		AgentAI: AgentAIOptions{
			// 占位凭据：上游是本地 httptest，不访问真实服务
			Enabled: true, BaseURL: srv.URL, APIKey: "test" + "-key", Model: "test-model",
			Timeout: 5 * time.Second, AllowPrivate: true,
		},
	})
	hub.runWorkflow(context.Background(), *wf)

	var prompt *model.Message
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		var rows []model.Message
		_ = db.Where("conversation_id = ? AND sender_id = ?", conv.ID, owner.ID).Order("id DESC").Limit(1).Find(&rows).Error
		if len(rows) > 0 {
			prompt = &rows[0]
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if prompt == nil {
		t.Fatal("定时 prompt 未落库")
	}
	var run *model.AgentRun
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		run, err = agents.RunByTrigger(conv.ID, uint64(prompt.ID))
		if err == nil && run != nil && run.Status != model.AgentRunRunning {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if run == nil || run.Status != model.AgentRunDone {
		t.Fatalf("run 状态 %v", run)
	}
	if run.MessageID == nil {
		t.Fatal("缺少最终消息")
	}
	reply, _ := msgs.ByID(uint(*run.MessageID))
	if reply == nil || reply.Content != "工作流回复" {
		t.Fatalf("回复=%#v", reply)
	}
	reloaded, _ := workflows.ByID(wf.ID)
	if reloaded == nil || reloaded.LastRunAt == nil || reloaded.LastError != "" {
		t.Fatalf("工作流状态未更新: %#v", reloaded)
	}
}
