package store

import (
	"fmt"
	"os"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

func TestAgentWorkflowStore(t *testing.T) {
	dsn := os.Getenv("DB_DSN")
	if dsn == "" {
		t.Skip("DB_DSN 未设置，跳过真实存储往返")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{TranslateError: true})
	if err != nil {
		t.Skipf("数据库连接失败: %v", err)
	}
	if err := db.AutoMigrate(&model.AgentWorkflow{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	s := NewAgentWorkflowStore(db)
	owner := uint(7)
	w := &model.AgentWorkflow{
		OwnerID: owner, AgentID: 3, ConversationID: 9,
		Name: fmt.Sprintf("wf-%d", time.Now().UnixNano()%1_000_000_000), Prompt: "总结今天的讨论",
		IntervalMinutes: 5, Enabled: true, NextRunAt: time.Now().Add(-time.Minute),
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := s.Create(w); err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { _ = db.Where("id = ?", w.ID).Delete(&model.AgentWorkflow{}).Error })

	due, err := s.ClaimDue(time.Now(), 10)
	if err != nil {
		t.Fatalf("ClaimDue: %v", err)
	}
	var claimed *model.AgentWorkflow
	for i := range due {
		if due[i].ID == w.ID {
			claimed = &due[i]
		}
	}
	if claimed == nil {
		t.Fatalf("到期任务未被领取: %#v", due)
	}
	if !claimed.NextRunAt.After(time.Now()) {
		t.Fatalf("领取后 next_run_at 未推进: %v", claimed.NextRunAt)
	}
	if err := s.MarkRun(w.ID, time.Now(), "ok"); err != nil {
		t.Fatalf("MarkRun: %v", err)
	}
	reloaded, err := s.ByID(w.ID)
	if err != nil || reloaded == nil || reloaded.LastRunAt == nil || reloaded.LastError != "ok" {
		t.Fatalf("MarkRun 未落库: %#v err=%v", reloaded, err)
	}
	rows, err := s.List(owner, 9)
	if err != nil || len(rows) == 0 {
		t.Fatalf("List: %#v err=%v", rows, err)
	}
	reloaded.Enabled = false
	if err := s.Save(reloaded); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if again, err := s.ClaimDue(time.Now().Add(24*time.Hour), 10); err != nil {
		t.Fatalf("ClaimDue2: %v", err)
	} else {
		for _, row := range again {
			if row.ID == w.ID {
				t.Fatal("停用任务不应被领取")
			}
		}
	}
	if ok, err := s.Delete(w.ID, owner); err != nil || !ok {
		t.Fatalf("Delete: ok=%v err=%v", ok, err)
	}
}
