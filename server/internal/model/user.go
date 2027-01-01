// Package model 全部 GORM 模型（表结构见 docs/architecture/设计文档.md §5）。
package model

import (
	"time"

	"gorm.io/gorm"
)

// User 用户。JSON 输出即对外的 User 实体（camelCase）。
type User struct {
	ID       uint   `gorm:"primaryKey" json:"id"`
	Username string `gorm:"size:20;uniqueIndex" json:"username"`
	// size:255 与迁移 0048 对齐：bcrypt 固定 60 字符，Argon2id 的 PHC 字符串约 97 字符。
	// 保持 size:60 会让 AutoMigrate 与生产迁移不一致，严格模式下注册直接报错。
	PasswordHash string `gorm:"size:255" json:"-"`
	Nickname     string `gorm:"size:20" json:"nickname"`
	AvatarColor  string `gorm:"size:16" json:"avatarColor"`
	// Avatar 自定义头像：前端压缩后的 data URL（≤256KB，256×256 webp），
	// 空表示使用默认头像。详情 / 资料卡用这张。
	Avatar string `gorm:"type:mediumtext" json:"avatar,omitempty"`
	// AvatarThumb 同一头像的 64×64 缩略图 data URL（≤16KB）。列表类接口
	// （会话列表 / 成员列表 / 好友列表 / 搜索）只取这一列，避免每个用户
	// 在列表里都传一次 256KB 的 base64（200 人群 ≈ 50MB）。
	AvatarThumb   string  `gorm:"type:text" json:"avatarThumb,omitempty"`
	Email         *string `gorm:"size:254;uniqueIndex" json:"email,omitempty"`
	EmailVerified bool    `json:"-"`
	// SSOSub 聚合登录中心的账号标识（userinfo 的 sub，当前就是聚合侧用户名）。
	// 用可空指针 + 唯一索引：MySQL 唯一索引允许多个 NULL，本站自建账号保持 NULL，
	// 不会被写成空串互相冲突；登录命中时写入，之后优先按它定位本站账号。
	SSOSub *string `gorm:"size:64;uniqueIndex" json:"-"`
	// 两步验证（默认关闭，用户在设置页自行开启）：method 为空串 = 未启用。
	// Secret 为 TOTP 密钥（base32），验证器应用方式落库，邮箱方式不需要。
	// 三个字段都不进 JSON——2FA 状态只经 /api/me/2fa 暴露给本人。
	TwofaSecret  string     `gorm:"size:64;default:''" json:"-"`
	TwofaMethod  string     `gorm:"size:8;default:''" json:"-"` // '' | app | email
	TwofaEnabled bool       `gorm:"default:false" json:"-"`
	Role         string     `gorm:"size:10;default:user" json:"role"` // user | admin
	IsOwner      bool       `gorm:"-" json:"owner"`                   // 站长标记：DB 里 role='owner'，读库时归一为 admin + owner=true
	TokenVersion int64      `gorm:"not null;default:1" json:"-"`
	BannedUntil  *time.Time `json:"bannedUntil,omitempty"`
	BanReason    *string    `gorm:"size:255" json:"banReason,omitempty"`
	// LastLoginIP/LastLoginAt 上一次成功登录的来源：用于「换 IP 段 → 异地登录提醒」。
	// 只留 IP 与时间，不进任何接口的 JSON（所以 json:"-"）。
	LastLoginIP string     `gorm:"size:64" json:"-"`
	LastLoginAt *time.Time `json:"-"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"-"`
}

// AfterFind 读库后归一历史角色：旧 fork 的首任账号 role='owner'（站长），
// 新代码只有 user | admin 两档，统一按管理员处理，避免站长被后台挡在门外。
func (u *User) AfterFind(*gorm.DB) error {
	// 旧 fork 的首任账号 role='owner'（站长）。这里把它归一成「管理员 + 站长标记」，
	// 这样存量鉴权代码（role=='admin'）不用改，而管理面板能用 owner 区分站长与管理员。
	if u.Role == "owner" {
		u.IsOwner = true
		u.Role = "admin"
	}
	return nil
}

// BeforeSave 兜住「站长被整行 Save 降级」：AfterFind 会把 role 归一成 admin，
// 若随后有代码对该实体调用 Save（如资料/头像同步），就会把 role='admin' 写回库，
// 悄悄丢掉站长身份。凡是 IsOwner 的实体，写库前一律还原成 owner。
// 真正的站长转让走 store/ownership.go 的字段级 Update("role","admin")，不经过 Save，
// 因此不会被这里拦住。
func (u *User) BeforeSave(*gorm.DB) error {
	if u.IsOwner {
		u.Role = "owner"
	}
	return nil
}

// IsBanned 当前是否处于封禁期。
func (u *User) IsBanned() bool {
	return u.BannedUntil != nil && u.BannedUntil.After(time.Now())
}

// CallQuotaExempt 管理员与站长不受通话时长限制。
// /api/call/quota、WS 结算与后台「查看通话时长」三处必须同口径，统一收敛到这里，
// 避免角色字面量（admin / owner）分散在各处后漂移。
func (u *User) CallQuotaExempt() bool {
	return u != nil && (u.IsOwner || u.Role == "admin" || u.Role == "owner")
}

// 前端默认头像取色板（与 TDesign 色系协调）。
var AvatarPalette = []string{
	"#0052d9", "#2ba471", "#d54941", "#ed7b2f", "#ca8d04",
	"#4b5b76", "#2f5f8a", "#6f42c1", "#8a3f3f", "#3d7f6f",
}

// PickColor 按 id 取模取头像色。
func PickColor(id uint) string {
	return AvatarPalette[int(id)%len(AvatarPalette)]
}
