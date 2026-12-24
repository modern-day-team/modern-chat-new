package store

import (
	"os"
	"path/filepath"
	"strings"

	"gorm.io/gorm"
)

// MigrateAvatars 把历史上落在受登录态保护的 /uploads/ 下的头像，搬到公开的
// /avatars/ 目录并改写引用。
//
// 背景：头像存 /uploads 时，其它账号与 CDN 回源（不带 Cookie）读到 401 会统一
// 回落默认头像。迁移是幂等的：已迁移（/avatars/ 开头）的引用不再处理，源文件
// 缺失只跳过不改写，避免把头像变成悬空引用。
func MigrateAvatars(db *gorm.DB, dataDir string) error {
	uploadsRoot := filepath.Join(dataDir, "uploads")
	avatarsRoot := filepath.Join(dataDir, "avatars")

	if _, err := os.Stat(uploadsRoot); err != nil {
		// 没有旧目录就没什么可搬的
		return nil
	}
	_ = avatarsRoot

	type row struct {
		ID     uint64
		Avatar string
	}

	moveOne := func(raw string) (string, bool) {
		if !strings.HasPrefix(raw, "/uploads/") {
			return "", false
		}
		rel := strings.TrimPrefix(raw, "/uploads/")
		if rel == "" || strings.Contains(rel, "..") {
			return "", false
		}
		src := filepath.Join(uploadsRoot, filepath.FromSlash(rel))
		dst := filepath.Join(avatarsRoot, filepath.FromSlash(rel))
		if _, err := os.Stat(src); err != nil {
			return "", false
		}
		if _, err := os.Stat(dst); err != nil {
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return "", false
			}
			data, err := os.ReadFile(src)
			if err != nil {
				return "", false
			}
			if err := os.WriteFile(dst, data, 0o644); err != nil {
				return "", false
			}
		}
		return "/avatars/" + rel, true
	}

	migrate := func(table, column string) error {
		var rows []row
		if err := db.Table(table).
			Select("id, " + column + " AS avatar").
			Where(column + " LIKE '/uploads/%'").
			Find(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			nu, ok := moveOne(r.Avatar)
			if !ok {
				continue
			}
			if err := db.Table(table).Where("id = ?", r.ID).Update(column, nu).Error; err != nil {
				return err
			}
		}
		return nil
	}

	if err := migrate("users", "avatar"); err != nil {
		return err
	}
	if err := migrate("users", "avatar_thumb"); err != nil {
		return err
	}
	if err := migrate("conversations", "avatar"); err != nil {
		return err
	}
	return nil
}
