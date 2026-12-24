package store

import (
	"os"
	"path/filepath"
	"testing"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// TestMigrateAvatarsDB 迁移必须把 /uploads 下的头像搬到 /avatars 并改写引用，
// 且对已迁移/缺文件的引用保持幂等。无 DB_DSN 时跳过（CI 集成覆盖）。
func TestMigrateAvatarsDB(t *testing.T) {
	dsn := os.Getenv("DB_DSN")
	if dsn == "" {
		t.Skip("DB_DSN 未设置，跳过头像迁移测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{TranslateError: true})
	if err != nil {
		t.Skipf("数据库连接失败: %v", err)
	}

	dir := t.TempDir()
	rel := "2026/12/avatar-migrate-test.webp"
	src := filepath.Join(dir, "uploads", filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("RIFF....WEBP"), 0o644); err != nil {
		t.Fatal(err)
	}

	const uid = 999999
	if err := db.Exec("DELETE FROM users WHERE id = ?", uid).Error; err != nil {
		t.Skipf("users 表不可用: %v", err)
	}
	// 只填需要的最小列；不同版本 users 列可能不同，失败则跳过
	if err := db.Exec(
		"INSERT INTO users (id, username, password_hash, avatar) VALUES (?, ?, ?, ?)",
		uid, "avatar-migrate-test", "x", "/uploads/"+rel,
	).Error; err != nil {
		t.Skipf("插入测试用户失败: %v", err)
	}
	t.Cleanup(func() { db.Exec("DELETE FROM users WHERE id = ?", uid) })

	if err := MigrateAvatars(db, dir); err != nil {
		t.Fatalf("MigrateAvatars: %v", err)
	}

	var got string
	if err := db.Table("users").Select("avatar").Where("id = ?", uid).Scan(&got).Error; err != nil {
		t.Fatal(err)
	}
	if want := "/avatars/" + rel; got != want {
		t.Fatalf("avatar = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "avatars", filepath.FromSlash(rel))); err != nil {
		t.Fatalf("迁移后文件缺失: %v", err)
	}

	// 再跑一次必须保持幂等
	if err := MigrateAvatars(db, dir); err != nil {
		t.Fatalf("第二次 MigrateAvatars: %v", err)
	}
	var again string
	db.Table("users").Select("avatar").Where("id = ?", uid).Scan(&again)
	if again != got {
		t.Fatalf("幂等性被破坏: %q -> %q", got, again)
	}
}
