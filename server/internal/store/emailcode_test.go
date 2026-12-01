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

// TestEmailCodeIssueCooldownReturnsNoCode 冷却期内再次发码必须返回空 code，
// 而不是一个新生成但未落库的验证码（回归：曾把冷却分支的 retryAfter 丢掉、
// 返回新 code，用户收到永远校验不过的验证码，同时冷却形同虚设）。
// 与其它 store 单测一致：无 DB_DSN 时跳过，真实链路由集成环境覆盖。
func TestEmailCodeIssueCooldownReturnsNoCode(t *testing.T) {
	dsn := os.Getenv("DB_DSN")
	if dsn == "" {
		t.Skip("DB_DSN 未设置，跳过真实存储往返")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{TranslateError: true})
	if err != nil {
		t.Skipf("数据库连接失败: %v", err)
	}
	if err := db.AutoMigrate(&model.EmailCode{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	s := NewEmailCodeStore(db, "test-secret")
	email := fmt.Sprintf("cooldown-%d@example.test", time.Now().UnixNano())
	t.Cleanup(func() {
		_ = db.Where("email = ?", email).Delete(&model.EmailCode{}).Error
	})

	code, retryAfter, err := s.Issue(email, EmailVerifyPurposeRegister)
	if err != nil || code == "" || retryAfter != 0 {
		t.Fatalf("首次发码应成功：code=%q retryAfter=%v err=%v", code, retryAfter, err)
	}

	code2, retryAfter2, err := s.Issue(email, EmailVerifyPurposeRegister)
	if err != nil {
		t.Fatalf("冷却期发码不应报错: %v", err)
	}
	if code2 != "" {
		t.Fatalf("冷却期不得返回未落库的新验证码，got %q", code2)
	}
	if retryAfter2 <= 0 {
		t.Fatalf("冷却期应返回正数 retryAfter，got %v", retryAfter2)
	}

	// 首次的码仍应可用，证明冷却分支没有覆盖已落库的哈希。
	ok, err := s.Verify(email, EmailVerifyPurposeRegister, code)
	if err != nil || !ok {
		t.Fatalf("首次验证码应仍可校验：ok=%v err=%v", ok, err)
	}
}
