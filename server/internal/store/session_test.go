package store

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// TestSessionColumnNames 锁定会话表列名与迁移 SQL 一致。
// SID 曾未显式声明 column:sid，AutoMigrate 生成 s_id，导致开发/集成库查询失败。
func TestSessionColumnNames(t *testing.T) {
	field, ok := reflect.TypeOf(model.UserSession{}).FieldByName("SID")
	if !ok {
		t.Fatal("UserSession 缺少 SID 字段")
	}
	tag := field.Tag.Get("gorm")
	if !strings.Contains(tag, "column:sid") {
		t.Fatalf("SID 必须显式声明 column:sid，got %q", tag)
	}
	if !strings.Contains(tag, "uniqueIndex:uk_user_sessions_sid") {
		t.Fatalf("SID 唯一索引名必须与迁移一致，got %q", tag)
	}
}

// TestSessionStoreRoundTrip 在有 DB_DSN 时验证真实 SQL 往返；无库跳过（CI integration 覆盖）。
func TestSessionStoreRoundTrip(t *testing.T) {
	dsn := os.Getenv("DB_DSN")
	if dsn == "" {
		t.Skip("DB_DSN 未设置，跳过真实存储往返")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{TranslateError: true})
	if err != nil {
		t.Skipf("数据库连接失败: %v", err)
	}
	if err := db.AutoMigrate(&model.UserSession{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	s := NewSessionStore(db)
	sid := "test-session-" + time.Now().Format("20060102150405.000")
	t.Cleanup(func() { _ = db.Exec("DELETE FROM user_sessions WHERE sid = ?", sid) })
	row, err := s.Activate(1, sid, "web", "test", "0", "127.0.0.1")
	if err != nil || row == nil {
		t.Fatalf("Activate: row=%v err=%v", row, err)
	}
	// Touch 只更新已存在行，不得补建；这里验证更新路径。
	if _, err := s.Touch(1, sid, "web", "test", "1", "127.0.0.2"); err != nil {
		t.Fatalf("Touch: %v", err)
	}
	got, err := s.ActiveBySID(sid)
	if err != nil || got == nil || got.SID != sid {
		t.Fatalf("ActiveBySID: got=%v err=%v", got, err)
	}
	if _, err := s.Revoke(1, row.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if again, err := s.ActiveBySID(sid); err != nil || again != nil {
		t.Fatalf("撤销后不得再活跃: got=%v err=%v", again, err)
	}
}

// TestSessionNewLoginDoesNotResurrectRevoked 新登录使用新 sid；被撤销的旧 sid 永久失效。
func TestSessionNewLoginDoesNotResurrectRevoked(t *testing.T) {
	dsn := os.Getenv("DB_DSN")
	if dsn == "" {
		t.Skip("DB_DSN 未设置，跳过真实存储往返")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{TranslateError: true})
	if err != nil {
		t.Skipf("数据库连接失败: %v", err)
	}
	if err := db.AutoMigrate(&model.UserSession{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	s := NewSessionStore(db)
	oldSID := "test-old-" + time.Now().Format("20060102150405.000")
	newSID := "test-new-" + time.Now().Format("20060102150405.000")
	cleanup := func() { _ = db.Exec("DELETE FROM user_sessions WHERE sid IN (?, ?)", oldSID, newSID) }
	cleanup()
	t.Cleanup(cleanup)

	first, err := s.Activate(1, oldSID, "web", "Chrome · Windows", "0.12.0", "127.0.0.1")
	if err != nil || first == nil {
		t.Fatalf("first Activate: row=%v err=%v", first, err)
	}
	if _, err := s.Revoke(1, first.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	second, err := s.Activate(1, newSID, "web", "Chrome · Windows", "0.12.0", "127.0.0.1")
	if err != nil || second == nil {
		t.Fatalf("second Activate: row=%v err=%v", second, err)
	}
	if second.ID == first.ID {
		t.Fatalf("新登录必须使用新会话行: first=%d second=%d", first.ID, second.ID)
	}
	if revoked, err := s.ActiveBySID(oldSID); err != nil || revoked != nil {
		t.Fatalf("旧 sid 不得复活: got=%v err=%v", revoked, err)
	}
	if active, err := s.ActiveBySID(newSID); err != nil || active == nil {
		t.Fatalf("新 sid 应活跃: got=%v err=%v", active, err)
	}
	// Touch 对不存在的 sid 不得补建。
	if row, err := s.Touch(1, "missing-"+oldSID, "web", "test", "0", "127.0.0.1"); err != nil || row != nil {
		t.Fatalf("Touch 不应补建: row=%v err=%v", row, err)
	}
}
