package store

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// 站长（owner）体系相关错误。
//
// 站点角色分三档：站长（唯一，DB 里 role 存 'owner'）、管理员（'admin'）、用户（'user'）。
// 站长只能通过「转让 + 对方确认」变更，避免误操作把站点弄成无主状态或出现两个站长。
var (
	ErrOwnerOnly        = errors.New("只有站长可以执行该操作")
	ErrOwnerImmutable   = errors.New("站长角色不能在这里调整，请使用「转让站长」")
	ErrSelfRoleChange   = errors.New("不能调整自己的角色")
	ErrTransferNotFound = errors.New("转让请求不存在或已被处理")
	ErrTransferExpired  = errors.New("转让请求已过期，请让站长重新发起")
	ErrTransferTarget   = errors.New("不能把站长转让给自己或已经是站长的账号")
)

// OwnershipTransferTTL 转让请求的有效期：过期自动失效，需要站长重新发起。
const OwnershipTransferTTL = 7 * 24 * time.Hour

// OwnershipTransfer 站长转让请求：站长发起，目标账号确认后才真正换人。
type OwnershipTransfer struct {
	ID         uint       `gorm:"primaryKey" json:"id"`
	CreatedAt  time.Time  `gorm:"index" json:"createdAt"`
	FromUserID uint       `gorm:"index" json:"fromUserId"`
	ToUserID   uint       `gorm:"index" json:"toUserId"`
	Status     string     `gorm:"size:16;default:pending" json:"status"` // pending / accepted / declined / cancelled / expired
	Note       string     `gorm:"size:200" json:"note"`
	ExpiresAt  *time.Time `gorm:"index" json:"expiresAt"`
	DecidedAt  *time.Time `json:"decidedAt"`
}

// TableName 固定表名，避免 GORM 复数化规则变化。
func (OwnershipTransfer) TableName() string { return "ownership_transfers" }

// AutoMigrateOwnership 建转让表（幂等，作为 SQL 迁移之外的兜底）。
func (s *UserStore) AutoMigrateOwnership() error {
	return s.db.AutoMigrate(&OwnershipTransfer{})
}

// RawRole 读数据库里的原始角色值（不做 owner→admin 归一），用于判断站长身份。
func (s *UserStore) RawRole(id uint) (string, error) {
	var role string
	err := s.db.Model(&model.User{}).Where("id = ?", id).Pluck("role", &role).Error
	return role, err
}



// ListStaff 列出站长与管理员（按 id 升序），供站长选择转让对象。
func (s *UserStore) ListStaff(out *[]model.User) error {
	return s.db.Where("role IN ?", []string{"owner", "admin"}).Order("id").Find(out).Error
}

// CreateTransfer 站长发起转让：同一时刻只保留一条 pending（旧的自动作废）。
func (s *UserStore) CreateTransfer(from, to uint) (*OwnershipTransfer, error) {
	now := time.Now()
	expires := now.Add(OwnershipTransferTTL)
	t := &OwnershipTransfer{FromUserID: from, ToUserID: to, Status: "pending", ExpiresAt: &expires}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&OwnershipTransfer{}).
			Where("from_user_id = ? AND status = ?", from, "pending").
			Updates(map[string]any{"status": "cancelled", "decided_at": now}).Error; err != nil {
			return err
		}
		return tx.Create(t).Error
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

// PendingTransfersFor 列出「转给我」的待确认请求（新的在前）。
func (s *UserStore) PendingTransfersFor(userID uint) ([]OwnershipTransfer, error) {
	var out []OwnershipTransfer
	err := s.db.Where("to_user_id = ? AND status = ?", userID, "pending").
		Order("id DESC").Find(&out).Error
	return out, err
}

// OutgoingTransfer 返回我发起的待确认请求；没有则返回 nil。
func (s *UserStore) OutgoingTransfer(fromID uint) (*OwnershipTransfer, error) {
	var out OwnershipTransfer
	err := s.db.Where("from_user_id = ? AND status = ?", fromID, "pending").
		Order("id DESC").Take(&out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TransferByID 按 ID 取转让记录。
func (s *UserStore) TransferByID(id uint) (*OwnershipTransfer, error) {
	var out OwnershipTransfer
	if err := s.db.Where("id = ?", id).Take(&out).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &out, nil
}

// RespondTransfer 目标账号回应转让：accept=true 时在同一事务里换人
// （原站长降为管理员并失效旧会话，目标升为站长）。
func (s *UserStore) RespondTransfer(id, toUserID uint, accept bool) (*OwnershipTransfer, error) {
	var t OwnershipTransfer
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("id = ? AND to_user_id = ? AND status = ?", id, toUserID, "pending").
			Take(&t).Error; err != nil {
			return ErrTransferNotFound
		}
		now := time.Now()
		if t.ExpiresAt != nil && now.After(*t.ExpiresAt) {
			if err := tx.Model(&OwnershipTransfer{}).Where("id = ?", t.ID).
				Updates(map[string]any{"status": "expired", "decided_at": now}).Error; err != nil {
				return err
			}
			return ErrTransferExpired
		}
		if !accept {
			return tx.Model(&OwnershipTransfer{}).Where("id = ?", t.ID).
				Updates(map[string]any{"status": "declined", "decided_at": now}).Error
		}
		if err := tx.Model(&model.User{}).Where("id = ?", t.FromUserID).
			Update("role", "admin").Error; err != nil {
			return err
		}
		if err := tx.Model(&model.User{}).Where("id = ?", t.ToUserID).
			Update("role", "owner").Error; err != nil {
			return err
		}
		if err := tx.Model(&model.User{}).Where("id = ?", t.FromUserID).
			UpdateColumn("token_version", gorm.Expr("token_version + 1")).Error; err != nil {
			return err
		}
		return tx.Model(&OwnershipTransfer{}).Where("id = ?", t.ID).
			Updates(map[string]any{"status": "accepted", "decided_at": now}).Error
	})
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// CancelTransfer 站长撤回自己发起的待确认请求。
func (s *UserStore) CancelTransfer(id, fromID uint) error {
	now := time.Now()
	res := s.db.Model(&OwnershipTransfer{}).
		Where("id = ? AND from_user_id = ? AND status = ?", id, fromID, "pending").
		Updates(map[string]any{"status": "cancelled", "decided_at": now})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrTransferNotFound
	}
	return nil
}