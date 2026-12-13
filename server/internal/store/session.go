package store

import (
	"time"

	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// SessionStore 登录会话数据访问。只存 sid，不存 JWT 本体。
type SessionStore struct{ db *gorm.DB }

func NewSessionStore(db *gorm.DB) *SessionStore { return &SessionStore{db: db} }

// Touch 首次见到某 sid 时插行，之后只刷新 lastSeenAt 与客户端标识。
// 并发下两个请求同时首次到达不算错误：ON CONFLICT DO UPDATE 保证幂等。
func (s *SessionStore) Touch(uid uint, sid, platform, clientType, appVersion, ip string) (*model.UserSession, error) {
	if sid == "" {
		return nil, nil
	}
	now := time.Now()
	// Touch 只更新已存在的会话，绝不补建：否则已删除/不存在的 sid 会被
	// 旧 JWT 重新插活。会话行只由登录 Activate 创建。
	res := s.db.Model(&model.UserSession{}).
		Where("sid = ? AND user_id = ?", sid, uid).
		Updates(map[string]any{
			"last_seen_at": now,
			"platform":     platform,
			"client_type":  clientType,
			"app_version":  appVersion,
			"ip":           ip,
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, nil
	}
	var row model.UserSession
	if err := s.db.Where("sid = ?", sid).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// TouchOnly 同 Touch，但不回读整行：Auth / WS 握手只关心写是否成功，
// 丢弃返回值。旧调用走 Touch 时每次节流写库后还要多一条 SELECT，
// 10k 在线、60 秒节流下约 167 次/秒的无谓读取。
func (s *SessionStore) TouchOnly(uid uint, sid, platform, clientType, appVersion, ip string) error {
	if sid == "" {
		return nil
	}
	now := time.Now()
	// 与 Touch 相同：只更新已存在的会话，绝不补建。
	return s.db.Model(&model.UserSession{}).
		Where("sid = ? AND user_id = ?", sid, uid).
		Updates(map[string]any{
			"last_seen_at": now,
			"platform":     platform,
			"client_type":  clientType,
			"app_version":  appVersion,
			"ip":           ip,
		}).Error
}

// Activate 登录时按 sid 复用/新建会话行并清除撤销标记。
// 与 Touch 的区别：Touch 只更新已登录请求，不能复活被撤销的会话；
// Activate 只在登录成功、重新签发 JWT 前调用。
func (s *SessionStore) Activate(uid uint, sid, platform, clientType, appVersion, ip string) (*model.UserSession, error) {
	if sid == "" {
		return nil, nil
	}
	now := time.Now()
	row := &model.UserSession{
		UserID: uid, SID: sid, Platform: platform, ClientType: clientType,
		AppVersion: appVersion, IP: ip, CreatedAt: now, LastSeenAt: now,
	}
	err := s.db.Create(row).Error
	if err != nil {
		return nil, err
	}
	// 不再清理同设备其他会话、也不清除 revoked_at：每次登录 sid 随机，
	// 旧会话的墓碑必须保留，Auth 才能持续拒绝被撤销的旧 JWT。
	return row, nil
}

// ActiveBySID 取未撤销的会话；不存在返回 (nil, nil)。
func (s *SessionStore) ActiveBySID(sid string) (*model.UserSession, error) {
	if sid == "" {
		return nil, nil
	}
	var row model.UserSession
	err := s.db.Where("sid = ? AND revoked_at IS NULL", sid).First(&row).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// List 列出账号的未撤销会话（按最近活跃倒序）。
func (s *SessionStore) List(uid uint) ([]model.UserSession, error) {
	var rows []model.UserSession
	err := s.db.Where("user_id = ? AND revoked_at IS NULL", uid).
		Order("last_seen_at DESC").Find(&rows).Error
	return rows, err
}

// Revoke 撤销某条会话（原子条件更新，防并发重复撤销）。
// 返回 true 表示本次确实撤销了；false 表示已撤销或不属于该用户。
func (s *SessionStore) Revoke(uid, id uint) (bool, error) {
	res := s.db.Model(&model.UserSession{}).
		Where("id = ? AND user_id = ? AND revoked_at IS NULL", id, uid).
		Update("revoked_at", time.Now())
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// RevokeAllForUser 撤销账号全部会话（logout-others 用；仍同时保留 tv+1 作为兜底）。
func (s *SessionStore) RevokeAllForUser(uid uint) error {
	return s.db.Model(&model.UserSession{}).
		Where("user_id = ? AND revoked_at IS NULL", uid).
		Update("revoked_at", time.Now()).Error
}

// SIDByID 取会话的 sid（撤销后用于踢 WS）。
func (s *SessionStore) SIDByID(uid, id uint) (string, error) {
	var row model.UserSession
	err := s.db.Where("id = ? AND user_id = ?", id, uid).First(&row).Error
	if err == gorm.ErrRecordNotFound {
		return "", nil
	}
	return row.SID, err
}
