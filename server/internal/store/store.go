// Package store 数据访问层（GORM）。查询不到返回 (nil, nil)，真实错误才返回 error。
package store

import (
	"log/slog"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlog "gorm.io/gorm/logger"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// gormLogConfig GORM 日志策略：
//   - ParameterizedQueries=true：SQL 只打印占位符，不落参数值，避免用户名/邮箱/
//     重置令牌等明文进日志；
//   - IgnoreRecordNotFoundError=true：查询不到是业务常态（返回 nil,nil），不该刷日志；
//   - SlowThreshold=200ms：慢查询告警阈值；
//   - LogLevel=Warn：只记警告与错误。
var gormLogConfig = gormlog.Config{
	SlowThreshold:             200 * time.Millisecond,
	LogLevel:                  gormlog.Warn,
	IgnoreRecordNotFoundError: true,
	ParameterizedQueries:      true,
	Colorful:                  false,
}

// Open 连接 MySQL，带重试与连接池设置。
// PoolConfig 数据库连接池参数（0 值沿用历史默认，保持测试 / 迁移工具调用兼容）。
type PoolConfig struct {
	MaxOpen         int
	MaxIdle         int
	ConnMaxLifetime time.Duration
}

// Open 使用历史默认连接池参数（200/50/1h）。生产入口请用 OpenWithPool 注入配置。
func Open(dsn string, retries int, interval time.Duration) (*gorm.DB, error) {
	return OpenWithPool(dsn, retries, interval, PoolConfig{})
}

// OpenWithPool 按预算配置连接池后连接数据库。
func OpenWithPool(dsn string, retries int, interval time.Duration, pool PoolConfig) (*gorm.DB, error) {
	if pool.MaxOpen <= 0 {
		pool.MaxOpen = 200
	}
	if pool.MaxIdle < 0 || pool.MaxIdle > pool.MaxOpen {
		pool.MaxIdle = pool.MaxOpen / 4
		if pool.MaxIdle < 1 {
			pool.MaxIdle = 1
		}
	}
	if pool.ConnMaxLifetime <= 0 {
		pool.ConnMaxLifetime = time.Hour
	}
	var (
		db  *gorm.DB
		err error
	)
	for attempt := 1; attempt <= retries; attempt++ {
		db, err = gorm.Open(mysql.Open(dsn), &gorm.Config{
			Logger:         gormlog.New(slogGormWriter{}, gormLogConfig),
			NowFunc:        time.Now,
			TranslateError: true, // 唯一键冲突等方言错误转为 gorm.ErrDuplicatedKey，handler 才能映射 409 而非 500
		})
		if err == nil {
			sqlDB, e := db.DB()
			if e != nil {
				return nil, e
			}
			sqlDB.SetMaxOpenConns(pool.MaxOpen)
			sqlDB.SetMaxIdleConns(pool.MaxIdle)
			sqlDB.SetConnMaxLifetime(pool.ConnMaxLifetime)
			slog.Info("db connected")
			return db, nil
		}
		slog.Warn("db connect failed, retrying", "attempt", attempt, "err", err.Error())
		time.Sleep(interval)
	}
	return nil, err
}

// AutoMigrate 开发期建表。
func AutoMigrate(db *gorm.DB) error {
	return db.AutoMigrate(
		&model.User{},
		&model.Conversation{},
		&model.ConversationMember{},
		&model.Message{},
		&model.MessageOutbox{},
		&model.UserConversation{},
		&model.MessageDeletion{},
		&model.MessageFavorite{},
		&model.MessageReaction{},
		&model.Friend{},
		&model.Plugin{},
		&model.PasswordReset{},
		&model.TwofaRecoveryCode{},
		&model.AdminAudit{},
		&model.SystemSetting{},
		&model.Sticker{},
		&model.ConversationFile{},
		&model.InviteCode{},
		&model.LoginAttempt{},
		&model.UserBlock{},
		&model.MessageReport{},
		&model.ConversationInvite{},
		&model.PushSubscription{},
		&model.EmailCode{},
		// E2EE 会话级加密（生产由迁移 0042 建表）
		&model.E2EEIdentity{},
		&model.E2EEConvKey{},
		&model.E2EEProtectedURL{},
		// 服务端托管会话密钥（生产由迁移 0047 建表）
		&model.E2EEConvSecret{},
		// Agent 会话运行时 P0（生产由迁移 0043 建表）
		&model.Agent{},
		&model.ConversationAgent{},
		&model.AgentRun{},
		&model.AgentRunEvent{},
		&model.AgentAudit{},
		&model.AgentAuditHead{},
		&model.AgentApproval{},
		&model.AgentWorkflow{},
		&model.UserSession{},
		&model.UserPluginData{},
		&model.ServerPlugin{},
		&model.ServerPluginKV{},
		// 旧站迁移（生产由迁移 0026 建表，开发期 AutoMigrate 保持一致）
		&model.LegacyUserMap{},
		&model.MigrationJob{},
		&model.MigrationSSOToken{},
		// 站长转让记录（生产由迁移 0039 建表，开发期 AutoMigrate 必须保持一致）
		&OwnershipTransfer{},
	)
}

// EnsureMessageFulltext 确保消息正文存在 FULLTEXT ngram 索引（幂等）。
//
// 生产由迁移 0022 负责；开发期 AutoMigrate 不会建 FULLTEXT 索引（GORM 不支持），
// 这里按 information_schema 探测后补建，两种模式都在启动时调用。
func EnsureMessageFulltext(db *gorm.DB) error {
	var count int64
	if err := db.Raw(
		"SELECT COUNT(*) FROM information_schema.statistics " +
			"WHERE table_schema = DATABASE() AND table_name = 'messages' AND index_name = 'idx_messages_content_ft'",
	).Scan(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	return db.Exec(
		"ALTER TABLE messages ADD FULLTEXT INDEX idx_messages_content_ft (content) WITH PARSER ngram",
	).Error
}

// Close 释放连接池。
func Close(db *gorm.DB) {
	if sqlDB, err := db.DB(); err == nil {
		_ = sqlDB.Close()
	}
}
