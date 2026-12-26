//go:build integration

package tests

import (
	"fmt"
	"os"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// 基准：上行帧「成员校验 + 会话属性」的两条取数方式。
//
// 发消息（chat）、编辑（edit）、送达回执（delivered）都必须先判成员、再判会话属性
// （系统会话 / 全员禁言 / 是否单聊）。重构前是 MemberOf + ByID 两次点查，
// 现在是 MemberWithConversation 的一次 INNER JOIN。
//
// 这是唯一能真实测出「少一次数据库往返 ≈ 少多少延迟」的地方（需要真实 MySQL）：
//
//	cd server && DB_DSN=... go test -tags integration ./tests/integration/ \
//	  -run XXX -bench BenchmarkMemberLookup -benchmem
//
// 数据规模按最大群 200 人建，接近生产最坏情况。
func BenchmarkMemberLookup(b *testing.B) {
	db := benchDB(b)
	var u model.User
	for i := 0; i < 210; i++ {
		u = model.User{
			Username:     fmt.Sprintf("bench%03d", i),
			Nickname:     "基准",
			PasswordHash: "x",
			Avatar:       "",
		}
		if err := db.Create(&u).Error; err != nil {
			b.Fatalf("create user: %v", err)
		}
	}
	name := "基准群"
	conv := model.Conversation{Type: 2, Name: &name}
	if err := db.Create(&conv).Error; err != nil {
		b.Fatalf("create conversation: %v", err)
	}
	members := make([]model.ConversationMember, 0, 200)
	for i := 1; i <= 200; i++ {
		members = append(members, model.ConversationMember{ConversationID: conv.ID, UserID: uint(i), Role: "member"})
	}
	if err := db.Create(&members).Error; err != nil {
		b.Fatalf("create members: %v", err)
	}
	probe := members[7].UserID

	convs := store.NewConversationStore(db)

	b.Run("two-queries", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			m, err := convs.MemberOf(conv.ID, probe)
			if err != nil || m == nil {
				b.Fatalf("MemberOf: %v", err)
			}
			c, err := convs.ByID(conv.ID)
			if err != nil || c == nil {
				b.Fatalf("ByID: %v", err)
			}
		}
	})

	b.Run("single-join", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			m, c, err := convs.MemberWithConversation(conv.ID, probe)
			if err != nil || m == nil || c == nil {
				b.Fatalf("MemberWithConversation: %v", err)
			}
		}
	})
}

// benchDB 打开集成测试库并按需建表；与 setup 的区别是不启动 HTTP/WS，
// 基准只关心数据库往返本身。
func benchDB(b *testing.B) *gorm.DB {
	b.Helper()
	dsn := dsnDefault
	if v := os.Getenv("DB_DSN"); v != "" {
		dsn = v
	}
	db, err := store.Open(dsn, 3, time.Second)
	if err != nil {
		b.Fatalf("集成测试数据库连接失败（基准必须连真实库）：%v", err)
	}
	if err := store.AutoMigrate(db); err != nil {
		b.Fatalf("automigrate: %v", err)
	}
	for _, table := range []string{"conversation_members", "conversations", "users"} {
		stmt := "DELETE FROM " + table
		if err := db.Exec(stmt).Error; err != nil {
			b.Fatalf("清理表 %s: %v", table, err)
		}
	}
	b.Cleanup(func() {
		for _, table := range []string{"conversation_members", "conversations", "users"} {
			stmt := "DELETE FROM " + table
			_ = db.Exec(stmt).Error
		}
		store.Close(db)
	})
	return db
}
