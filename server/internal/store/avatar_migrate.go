package store

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/avatar"
)

// avatarExts 允许被搬进公开目录的头像扩展名（与上传接口的头像格式白名单一致）。
// avatarMagic 与扩展名对应的文件头校验：防止把 .html/.txt 等内容借助头像
// 字段搬进免鉴权的公开目录（公开路由只按扩展名给 Content-Type）。
func avatarMagic(ext string, b []byte) bool {
	switch ext {
	case ".png":
		return bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n"))
	case ".jpg", ".jpeg":
		return len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF
	case ".gif":
		return bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a"))
	case ".webp":
		return len(b) >= 12 && bytes.HasPrefix(b, []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP"))
	}
	return false
}

// avatarMover 把一条 /uploads 引用搬成 /avatars：校验扩展名与文件头，
// 用临时文件 + rename 原子落盘（避免进程中断留下截断头像）。
func avatarMover(uploadsRoot, avatarsRoot string) func(string) (string, bool) {
	return func(raw string) (string, bool) {
		if !strings.HasPrefix(raw, "/uploads/") {
			return "", false
		}
		rel := strings.TrimPrefix(raw, "/uploads/")
		if rel == "" || strings.Contains(rel, "..") {
			return "", false
		}
		ext := avatar.Ext(rel)
		if !avatar.IsSafeRel(rel) {
			// 公开路由按同一套规则取文件：这里不改写，避免把引用写成
			// 路由其实提供不了的地址，旧 /uploads 引用继续可用。
			slog.Warn("skip avatar migration: 不符合公开头像路径规则", "url", raw)
			return "", false
		}
		if !avatar.IsExt(ext) {
			slog.Warn("skip avatar migration: 不是头像扩展名", "url", raw)
			return "", false
		}
		src := filepath.Join(uploadsRoot, filepath.FromSlash(rel))
		dst := filepath.Join(avatarsRoot, filepath.FromSlash(rel))
		if data, err := os.ReadFile(dst); err == nil && avatarMagic(ext, data) {
			// 目标已存在且是合法头像：幂等返回
			return "/avatars/" + rel, true
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return "", false
		}
		if !avatarMagic(ext, data) {
			slog.Warn("skip avatar migration: 文件头与扩展名不符", "url", raw)
			return "", false
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return "", false
		}
		tmp, err := os.CreateTemp(filepath.Dir(dst), ".avatar-migrate-*")
		if err != nil {
			return "", false
		}
		tmpName := tmp.Name()
		_, werr := tmp.Write(data)
		cerr := tmp.Close()
		if werr != nil || cerr != nil {
			os.Remove(tmpName)
			return "", false
		}
		if err := os.Rename(tmpName, dst); err != nil {
			os.Remove(tmpName)
			return "", false
		}
		return "/avatars/" + rel, true
	}
}

// 以下三段迁移查询刻意使用字面量 SQL（不做任何列名/表名拼接），
// 同时按 id 游标分批，避免整表一次载入内存。
const (
	selUsersAvatar  = "id, avatar"
	selUsersThumb   = "id, avatar_thumb"
	selConvsAvatar  = "id, avatar"
	migrateBatchCap = 200
	uploadsPrefix   = "/uploads/%"
)

type userAvatarRow struct {
	ID     uint64
	Avatar string
}

type userThumbRow struct {
	ID          uint64
	AvatarThumb string
}

// migrateUserAvatars 迁移 users.avatar 中指向 /uploads 的头像。
func migrateUserAvatars(db *gorm.DB, move func(string) (string, bool)) error {
	var lastID uint64
	for {
		var rows []userAvatarRow
		if err := db.Table("users").
			Select(selUsersAvatar).
			Where("id > ?", lastID).
			Where("avatar LIKE ?", uploadsPrefix).
			Order("id ASC").
			Limit(migrateBatchCap).
			Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for _, r := range rows {
			if nu, ok := move(r.Avatar); ok {
				if err := db.Table("users").Where("id = ?", r.ID).
					Update("avatar", nu).Error; err != nil {
					return err
				}
			}
			lastID = r.ID
		}
	}
}

// migrateUserAvatarThumbs 迁移 users.avatar_thumb 中指向 /uploads 的缩略图。
func migrateUserAvatarThumbs(db *gorm.DB, move func(string) (string, bool)) error {
	var lastID uint64
	for {
		var rows []userThumbRow
		if err := db.Table("users").
			Select(selUsersThumb).
			Where("id > ?", lastID).
			Where("avatar_thumb LIKE ?", uploadsPrefix).
			Order("id ASC").
			Limit(migrateBatchCap).
			Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for _, r := range rows {
			if nu, ok := move(r.AvatarThumb); ok {
				if err := db.Table("users").Where("id = ?", r.ID).
					Update("avatar_thumb", nu).Error; err != nil {
					return err
				}
			}
			lastID = r.ID
		}
	}
}

// migrateConversationAvatars 迁移群头像 conversations.avatar。
func migrateConversationAvatars(db *gorm.DB, move func(string) (string, bool)) error {
	var lastID uint64
	for {
		var rows []userAvatarRow
		if err := db.Table("conversations").
			Select(selConvsAvatar).
			Where("id > ?", lastID).
			Where("avatar LIKE ?", uploadsPrefix).
			Order("id ASC").
			Limit(migrateBatchCap).
			Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for _, r := range rows {
			if nu, ok := move(r.Avatar); ok {
				if err := db.Table("conversations").Where("id = ?", r.ID).
					Update("avatar", nu).Error; err != nil {
					return err
				}
			}
			lastID = r.ID
		}
	}
}

// MigrateAvatars 把历史上落在受登录态保护的 /uploads/ 下的头像，搬到公开的
// /avatars/ 目录并改写引用。
//
// 背景：头像存 /uploads 时，其它账号与 CDN 回源（不带 Cookie）读到 401 会统一
// 回落默认头像。迁移是幂等的：已迁移（/avatars/ 开头）的引用不再处理；源文件
// 缺失、扩展名不在头像白名单或文件头不匹配时跳过不改写，避免把非头像内容
// 搬进免鉴权目录，或把头像变成悬空引用。
func MigrateAvatars(db *gorm.DB, dataDir string) error {
	move := avatarMover(filepath.Join(dataDir, "uploads"), filepath.Join(dataDir, "avatars"))
	if err := migrateUserAvatars(db, move); err != nil {
		return err
	}
	if err := migrateUserAvatarThumbs(db, move); err != nil {
		return err
	}
	return migrateConversationAvatars(db, move)
}
