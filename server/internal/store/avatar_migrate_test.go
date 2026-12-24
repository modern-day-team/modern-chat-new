package store

import (
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// webpBytes 是一段最小可识别的 WebP 头（RIFF....WEBP）。
var webpBytes = append([]byte("RIFF\x24\x00\x00\x00WEBP"), make([]byte, 16)...)

// TestAvatarMover 覆盖迁移搬运的各类边界：源缺失不改写、非头像扩展名跳过、
// 文件头不匹配跳过、成功搬运、目标已存在且合法时幂等、目标损坏时覆盖修复。
func TestAvatarMover(t *testing.T) {
	dir := t.TempDir()
	uploadsRoot := filepath.Join(dir, "uploads")
	avatarsRoot := filepath.Join(dir, "avatars")
	move := avatarMover(uploadsRoot, avatarsRoot)

	write := func(rel string, b []byte) {
		p := filepath.Join(uploadsRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1) 源缺失：跳过
	if _, ok := move("/uploads/2026/12/missing.webp"); ok {
		t.Fatal("missing source must be skipped")
	}
	// 2) 非头像扩展名：跳过
	write("2026/12/evil.html", []byte("<script>alert(1)</script>"))
	if _, ok := move("/uploads/2026/12/evil.html"); ok {
		t.Fatal("non-avatar extension must be skipped")
	}
	// 3) 扩展名是头像但文件头不符：跳过
	write("2026/12/fake.png", []byte("not a png"))
	if _, ok := move("/uploads/2026/12/fake.png"); ok {
		t.Fatal("magic mismatch must be skipped")
	}
	// 4) 正常头像：搬运成功，URL 改成 /avatars
	write("2026/12/ok.webp", webpBytes)
	got, ok := move("/uploads/2026/12/ok.webp")
	if !ok || got != "/avatars/2026/12/ok.webp" {
		t.Fatalf("move ok.webp = (%q, %v), want /avatars/2026/12/ok.webp", got, ok)
	}
	if _, err := os.Stat(filepath.Join(avatarsRoot, "2026", "12", "ok.webp")); err != nil {
		t.Fatalf("moved file missing: %v", err)
	}
	// 5) 目标已存在且合法：幂等返回
	write("2026/12/ok.webp", webpBytes)
	if again, ok := move("/uploads/2026/12/ok.webp"); !ok || again != got {
		t.Fatalf("idempotent move = (%q, %v), want (%q, true)", again, ok, got)
	}
	// 6) 目标已存在但内容损坏（模拟上次中断）：应覆盖修复
	broken := filepath.Join(avatarsRoot, "2026", "12", "broken.webp")
	if err := os.MkdirAll(filepath.Dir(broken), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(broken, []byte("trunc"), 0o644); err != nil {
		t.Fatal(err)
	}
	write("2026/12/broken.webp", webpBytes)
	if _, ok := move("/uploads/2026/12/broken.webp"); !ok {
		t.Fatal("broken target should be repaired")
	}
	gotBytes, err := os.ReadFile(broken)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotBytes) != len(webpBytes) {
		t.Fatalf("repaired file size = %d, want %d", len(gotBytes), len(webpBytes))
	}
}

// TestMigrateAvatarsDB 迁移必须把 /uploads 下的头像搬到 /avatars 并改写引用，
// 且对已迁移/缺文件的引用保持幂等。无 DB_DSN 时跳过（CI 集成覆盖）。
//
// 为了不误删真实数据，测试使用随机高位用户 ID：若该 ID 已存在就直接跳过，
// 不做任何 delete。
func TestMigrateAvatarsDB(t *testing.T) {
	dsn := os.Getenv("DB_DSN")
	if dsn == "" {
		t.Skip("DB_DSN 未设置，跳过头像迁移测试")
	}
	// 只允许连到测试库：迁移测试带破坏性插入/删除。
	if os.Getenv("ALLOW_AVATAR_MIGRATE_TEST") != "1" {
		t.Skip("未设置 ALLOW_AVATAR_MIGRATE_TEST=1，跳过真实库迁移测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{TranslateError: true})
	if err != nil {
		t.Skipf("数据库连接失败: %v", err)
	}

	uid := uint64(900000000 + rand.Intn(99999999))
	var count int64
	if err := db.Table("users").Where("id = ?", uid).Count(&count).Error; err != nil {
		t.Skipf("users 表不可用: %v", err)
	}
	if count != 0 {
		t.Skip("随机测试 ID 冲突，跳过")
	}

	dir := t.TempDir()
	rel := "2026/12/avatar-migrate-test.webp"
	src := filepath.Join(dir, "uploads", filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, webpBytes, 0o644); err != nil {
		t.Fatal(err)
	}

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
