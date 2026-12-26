//go:build integration

package tests

import (
	"fmt"
	"os"
	"strings"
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

// benchCleanupStatements 是基准要清理的三张表的整表清空语句。
// 表名写死在常量里：不做任何字符串拼接，避免被误当成注入点。
var benchCleanupStatements = []string{
	"DELETE FROM conversation_members",
	"DELETE FROM conversations",
	"DELETE FROM users",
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
	// 基准会整表清空 users / conversations / conversation_members，
	// 只允许在名字以 _test 结尾的库上运行，避免 DB_DSN 指向共享库或生产库时误删数据。
	var dbName string
	if err := db.Raw("SELECT DATABASE()").Scan(&dbName).Error; err != nil {
		b.Fatalf("读取当前数据库名: %v", err)
	}
	if !strings.HasSuffix(dbName, "_test") {
		b.Fatalf("基准会清空整表，拒绝在非 _test 库上运行：%s", dbName)
	}

	for _, stmt := range benchCleanupStatements {
		if err := db.Exec(stmt).Error; err != nil {
			b.Fatalf("清理基准数据: %v", err)
		}
	}
	b.Cleanup(func() {
		for _, stmt := range benchCleanupStatements {
			_ = db.Exec(stmt).Error
		}
		store.Close(db)
	})
	return db
}
