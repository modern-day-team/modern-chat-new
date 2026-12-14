package store

import (
	"os"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// TestMessageOutboxClaimRetryDone 有 DB_DSN 时验证 SKIP LOCKED 领取、退避与删除。
func TestMessageOutboxClaimRetryDone(t *testing.T) {
	dsn := os.Getenv("DB_DSN")
	if dsn == "" {
		t.Skip("DB_DSN 未设置，跳过真实存储往返")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{TranslateError: true})
	if err != nil {
		t.Skipf("数据库连接失败: %v", err)
	}
	if err := db.AutoMigrate(&model.MessageOutbox{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	s := NewMessageOutboxStore(db)

	ev := model.NewMessageOutbox([]uint{1, 2}, 1, "outbox-test", "")
	ev.MessageID = uint64(time.Now().UnixNano())
	ev.ConversationID = 1
	if err := db.Create(ev).Error; err != nil {
		t.Fatalf("create outbox: %v", err)
	}
	t.Cleanup(func() { _ = db.Where("id = ?", ev.ID).Delete(&model.MessageOutbox{}).Error })

	events, err := s.Claim(1)
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if len(events) != 1 || events[0].ID != ev.ID {
		t.Fatalf("Claim 返回 %#v，期望 id=%d", events, ev.ID)
	}

	// 失败后进入 pending，且下次重试时间未到，Claim 不应再领取。
	if err := s.Fail(ev.ID, 1, "boom"); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	if again, err := s.Claim(10); err != nil || len(again) != 0 {
		t.Fatalf("退避期内不应领取: events=%#v err=%v", again, err)
	}
	if err := db.Model(&model.MessageOutbox{}).Where("id = ?", ev.ID).
		Update("next_attempt_at", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatalf("reschedule: %v", err)
	}
	again, err := s.Claim(10)
	if err != nil || len(again) != 1 || again[0].ID != ev.ID {
		t.Fatalf("到期后应重新领取: events=%#v err=%v", again, err)
	}

	// 处理中租约过期可重新领取。
	if err := db.Model(&model.MessageOutbox{}).Where("id = ?", ev.ID).
		Updates(map[string]any{"status": outboxStatusProcessing, "claimed_at": time.Now().Add(-time.Hour)}).Error; err != nil {
		t.Fatalf("expire lease: %v", err)
	}
	if lease, err := s.Claim(10); err != nil || len(lease) != 1 || lease[0].ID != ev.ID {
		t.Fatalf("租约过期应重新领取: events=%#v err=%v", lease, err)
	}

	// 达到重试上限转 failed，不再自动领取；运营重放后回到 pending 可重新领取。
	if err := s.Fail(ev.ID, OutboxMaxAttempts(), "poison"); err != nil {
		t.Fatalf("Fail to dead letter: %v", err)
	}
	failed, err := s.ListFailed(10)
	if err != nil || len(failed) == 0 {
		t.Fatalf("ListFailed: rows=%d err=%v", len(failed), err)
	}
	if dead, err := s.Claim(10); err != nil || len(dead) != 0 {
		t.Fatalf("死信不应被自动领取: events=%#v err=%v", dead, err)
	}
	// 此时该行已是 failed：重放应成功回到 pending，并能在下一轮被领取。
	if ok, err := s.Replay(ev.ID); err != nil || !ok {
		t.Fatalf("failed 行应可重放: ok=%v err=%v", ok, err)
	}
	if replayed, err := s.Claim(10); err != nil || len(replayed) != 1 || replayed[0].ID != ev.ID {
		t.Fatalf("重放后应可领取 id=%d: events=%#v err=%v", ev.ID, replayed, err)
	}
	// 已回到 processing（非 failed）的行不可重复重放。
	if ok, err := s.Replay(ev.ID); err != nil || ok {
		t.Fatalf("非 failed 行不应重放: ok=%v err=%v", ok, err)
	}

	if err := s.Done(ev.ID); err != nil {
		t.Fatalf("Done: %v", err)
	}
	var count int64
	if err := db.Model(&model.MessageOutbox{}).Where("id = ?", ev.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("完成后应删除: count=%d err=%v", count, err)
	}
}
