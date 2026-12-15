package store

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// TestAgentStoreRoundTrip 有 DB_DSN 时验证 Agent 身份、绑定、run、事件与审计的真实 SQL 往返。
// 无库时跳过，集成环境覆盖；与其它 store 单测口径一致。
func TestAgentStoreRoundTrip(t *testing.T) {
	dsn := os.Getenv("DB_DSN")
	if dsn == "" {
		t.Skip("DB_DSN 未设置，跳过真实存储往返")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{TranslateError: true})
	if err != nil {
		t.Skipf("数据库连接失败: %v", err)
	}
	if err := db.AutoMigrate(
		&model.Agent{}, &model.ConversationAgent{}, &model.AgentRun{},
		&model.AgentRunEvent{}, &model.AgentAudit{}, &model.AgentAuditHead{}, &model.AgentApproval{},
	); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	s := NewAgentStore(db)

	owner := uint(7)
	a := &model.Agent{
		OwnerID: owner, Name: fmt.Sprintf("测试-%d", time.Now().UnixNano()),
		AvatarColor: "#0052D9", SystemPrompt: "你是测试助手",
		Enabled: true, RatePerMin: 6, DailyLimit: 200, MaxTokens: 2048,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := s.Create(a); err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Where("agent_id = ?", a.ID).Delete(&model.ConversationAgent{}).Error
		_ = db.Where("run_id IN (SELECT id FROM agent_runs WHERE agent_id = ?)", a.ID).Delete(&model.AgentRunEvent{}).Error
		_ = db.Where("agent_id = ?", a.ID).Delete(&model.AgentRun{}).Error
		_ = db.Where("agent_id = ?", a.ID).Delete(&model.AgentAudit{}).Error
		_ = db.Where("agent_id = ?", a.ID).Delete(&model.AgentAuditHead{}).Error
		_ = db.Where("agent_id = ?", a.ID).Delete(&model.AgentApproval{}).Error
		_ = db.Where("id = ?", a.ID).Delete(&model.Agent{}).Error
	})

	got, err := s.ByID(a.ID)
	if err != nil || got == nil || got.Name != a.Name || got.SystemPrompt != "你是测试助手" {
		t.Fatalf("ByID: %#v err=%v", got, err)
	}
	list, err := s.ByOwner(owner)
	if err != nil || len(list) == 0 {
		t.Fatalf("ByOwner: len=%d err=%v", len(list), err)
	}

	convID := uint(time.Now().UnixNano()%1_000_000_000) + 1
	if err := s.Bind(convID, a.ID, owner); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	if err := s.Bind(convID, a.ID, owner); err != nil {
		t.Fatalf("重复 Bind 应幂等: %v", err)
	}
	if ok, err := s.IsBound(convID, a.ID); err != nil || !ok {
		t.Fatalf("IsBound: ok=%v err=%v", ok, err)
	}
	bound, err := s.Bound(convID)
	if err != nil || len(bound) != 1 || bound[0].ID != a.ID {
		t.Fatalf("Bound: %#v err=%v", bound, err)
	}

	run := &model.AgentRun{
		ConversationID: convID, AgentID: a.ID, UserID: owner,
		TriggerMessageID: uint64(time.Now().UnixNano()), TriggerClientMsgID: "agent-test",
		Status: model.AgentRunRunning, StartedAt: ptrTime(time.Now()),
	}
	if err := s.CreateRun(run); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if byTrigger, err := s.RunByTrigger(convID, run.TriggerMessageID); err != nil || byTrigger == nil || byTrigger.ID != run.ID {
		t.Fatalf("RunByTrigger: %#v err=%v", byTrigger, err)
	}
	events := []model.AgentRunEvent{
		{RunID: run.ID, Seq: 1, Kind: "delta", Payload: `{"text":"你"}`, CreatedAt: time.Now()},
		{RunID: run.ID, Seq: 2, Kind: "delta", Payload: `{"text":"好"}`, CreatedAt: time.Now()},
	}
	if err := s.AppendEvents(run.ID, events, 2); err != nil {
		t.Fatalf("AppendEvents: %v", err)
	}
	after, err := s.EventsAfter(run.ID, 1)
	if err != nil || len(after) != 1 || after[0].Seq != 2 {
		t.Fatalf("EventsAfter: %#v err=%v", after, err)
	}
	if n, err := s.CountRunsToday(a.ID, owner, time.Now().Add(-time.Hour)); err != nil || n != 1 {
		t.Fatalf("CountRunsToday: n=%d err=%v", n, err)
	}

	msgID := uint64(1024)
	if ok, err := s.FinishRun(run.ID, model.AgentRunDone, "", &msgID, 2, time.Now()); err != nil || !ok {
		t.Fatalf("FinishRun: ok=%v err=%v", ok, err)
	}
	if ok, err := s.FinishRun(run.ID, model.AgentRunDone, "", &msgID, 2, time.Now()); err != nil || ok {
		t.Fatalf("二次 FinishRun 不应命中: ok=%v err=%v", ok, err)
	}
	if err := s.AppendEvents(run.ID, []model.AgentRunEvent{{RunID: run.ID, Seq: 3, Kind: "delta", Payload: `{"text":"x"}`}}, 3); !errors.Is(err, ErrAgentRunClosed) {
		t.Fatalf("终态后 AppendEvents 应拒绝: %v", err)
	}
	reloaded, _ := s.RunByID(run.ID)
	if reloaded == nil || reloaded.Status != model.AgentRunDone || reloaded.MessageID == nil || *reloaded.MessageID != msgID || reloaded.LastSeq != 2 {
		t.Fatalf("终态字段错误: %#v", reloaded)
	}

	auditsToWrite := []*model.AgentAudit{
		{RunID: run.ID, AgentID: a.ID, OwnerID: owner, ConversationID: convID, ActorID: owner,
			Action: "run.start", Risk: "read", Status: "running", InputHash: "abc", CreatedAt: time.Now()},
		{RunID: run.ID, AgentID: a.ID, OwnerID: owner, ConversationID: convID, ActorID: owner,
			Action: "run.end", Risk: "read", Status: "done", InputHash: "abc", OutputHash: "def", CreatedAt: time.Now()},
		{RunID: run.ID, AgentID: a.ID, OwnerID: owner, ConversationID: convID, ActorID: owner,
			Action: "run.cancel", Risk: "read", Status: "canceled", InputHash: "abc", CreatedAt: time.Now()},
	}
	for i, audit := range auditsToWrite {
		if err := s.RecordAudit(audit); err != nil {
			t.Fatalf("RecordAudit[%d]: %v", i, err)
		}
		if audit.Hash == "" {
			t.Fatalf("RecordAudit[%d] 未生成 hash", i)
		}
		if i == 0 && audit.PrevHash != "" {
			t.Fatalf("链首 prev_hash 应为空: %q", audit.PrevHash)
		}
		if i > 0 && audit.PrevHash != auditsToWrite[i-1].Hash {
			t.Fatalf("第 %d 行 prev_hash 不匹配", i)
		}
	}
	audits, err := s.Audits(a.ID, owner, 10)
	if err != nil || len(audits) != 3 || audits[0].RunID != run.ID {
		t.Fatalf("Audits: %#v err=%v", audits, err)
	}
	if count, brokenAt, ok, err := s.VerifyAudits(a.ID, owner); err != nil || !ok || count != 3 || brokenAt != 0 {
		t.Fatalf("VerifyAudits: count=%d broken=%d ok=%v err=%v", count, brokenAt, ok, err)
	}
	// 篡改中间行的 detail：hash 不再匹配，应定位到该行
	if err := db.Model(&model.AgentAudit{}).Where("id = ?", auditsToWrite[1].ID).
		Update("detail", "tampered").Error; err != nil {
		t.Fatalf("tamper audit: %v", err)
	}
	if count, brokenAt, ok, err := s.VerifyAudits(a.ID, owner); err != nil || ok || count != 1 || brokenAt != auditsToWrite[1].ID {
		t.Fatalf("篡改后 VerifyAudits: count=%d broken=%d ok=%v err=%v", count, brokenAt, ok, err)
	}

	approval := &model.AgentApproval{
		RunID: run.ID, AgentID: a.ID, ConversationID: convID, RequesterID: owner,
		Tool: "conv_send", Risk: "write", Args: `{"content":"x"}`,
		Status: model.AgentApprovalPending, CreatedAt: time.Now(), ExpiresAt: ptrTime(time.Now().Add(2 * time.Minute)),
	}
	if err := s.CreateApproval(approval); err != nil {
		t.Fatalf("CreateApproval: %v", err)
	}
	if got, err := s.ApprovalByID(approval.ID); err != nil || got == nil || got.Tool != "conv_send" {
		t.Fatalf("ApprovalByID: %#v err=%v", got, err)
	}
	if ok, err := s.DecideApproval(approval.ID, model.AgentApprovalApproved, owner, time.Now()); err != nil || !ok {
		t.Fatalf("DecideApproval: ok=%v err=%v", ok, err)
	}
	if ok, err := s.DecideApproval(approval.ID, model.AgentApprovalRejected, owner, time.Now()); err != nil || ok {
		t.Fatalf("二次 DecideApproval 不应命中: ok=%v err=%v", ok, err)
	}
	pending := &model.AgentApproval{
		RunID: run.ID, AgentID: a.ID, ConversationID: convID, RequesterID: owner,
		Tool: "conv_send", Risk: "write", Args: `{}`, Status: model.AgentApprovalPending, CreatedAt: time.Now(),
	}
	if err := s.CreateApproval(pending); err != nil {
		t.Fatalf("CreateApproval pending: %v", err)
	}
	if n, err := s.CancelPendingApprovals(run.ID, time.Now()); err != nil || n != 1 {
		t.Fatalf("CancelPendingApprovals: n=%d err=%v", n, err)
	}

	if ok, err := s.Unbind(convID, a.ID); err != nil || !ok {
		t.Fatalf("Unbind: ok=%v err=%v", ok, err)
	}
	if ok, err := s.Disable(a.ID, owner); err != nil || !ok {
		t.Fatalf("Disable: ok=%v err=%v", ok, err)
	}
	disabled, _ := s.ByID(a.ID)
	if disabled == nil || disabled.Enabled {
		t.Fatalf("Disable 后仍启用: %#v", disabled)
	}
}

func ptrTime(t time.Time) *time.Time { return &t }
