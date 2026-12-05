package store

import (
	"errors"
	"fmt"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/mysql"
	"github.com/golang-migrate/migrate/v4/source/iofs"

	"github.com/modern-day-team/modern-chat-new/server/migrations"
)

// RunMigrations 生产建表：按嵌入二进制的版本化 SQL 执行到最新。
// DSN（GORM 格式）转 migrate URL：加 mysql:// 前缀。
func RunMigrations(gormDSN string) error {
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return fmt.Errorf("migrate source: %w", err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", src, "mysql://"+gormDSN)
	if err != nil {
		return fmt.Errorf("migrate init: %w", err)
	}
	defer m.Close()

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate up: %w", err)
	}
	version, dirty, err := m.Version()
	if err != nil {
		return fmt.Errorf("migrate version: %w", err)
	}
	if dirty {
		return fmt.Errorf("migrate: version %d 处于 dirty 状态，请人工修复后再启动", version)
	}
	if version < migrations.ExpectedVersion {
		return fmt.Errorf("migrate: 数据库版本 %d 低于代码期望 %d，拒绝启动", version, migrations.ExpectedVersion)
	}
	return nil
}
