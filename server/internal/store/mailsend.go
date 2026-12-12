package store

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// MailSendLog 每一封实际发出的邮件留一行。
//
// 只用于风控计数与「限制到几点」的时间计算——**不存正文、不存验证码/令牌**：
// 这张表会被备份和运维随手 SELECT，存了令牌就等于把账户接管入口摊开。
type MailSendLog struct {
	ID        uint      `gorm:"primaryKey"`
	CreatedAt time.Time `gorm:"index:idx_mail_send_window,priority:1"`
	Email     string    `gorm:"size:254;not null;index:idx_mail_send_window,priority:2"`
	IP        string    `gorm:"size:64"`
	// Kind 邮件用途：code / reset / notice / announce（与 service 的模板用途对齐）
	Kind string `gorm:"size:32"`
}

// TableName 表名固定，便于运维直接查。
func (MailSendLog) TableName() string { return "mail_send_logs" }

// canonicalMailKey 去掉 + 后缀别名，仅用于风控计数；不改变实际投递地址。
func canonicalMailKey(email string) string {
	email = strings.ToLower(strings.TrimSpace(email))
	at := strings.LastIndex(email, "@")
	if at <= 0 {
		return email
	}
	local := email[:at]
	if i := strings.Index(local, "+"); i > 0 {
		local = local[:i]
	}
	return local + email[at:]
}

// MailSendStore 发信风控的数据侧。
type MailSendStore struct{ db *gorm.DB }

func NewMailSendStore(db *gorm.DB) *MailSendStore { return &MailSendStore{db: db} }

// AutoMigrate 建表（幂等）。这张表不参与 golang-migrate 版本号，
// 因为它纯粹是运行期计数，丢了也只是限额窗口重置，不影响业务数据。
func (s *MailSendStore) AutoMigrate() error { return s.db.AutoMigrate(&MailSendLog{}) }

// Guard 发信前的闸门：先看 24 小时日限额（封锁更久、更该先提示），再看发送间隔。
// 返回 nil 表示放行。
func (s *MailSendStore) Guard(ops Ops, email, ip string, now time.Time) (*MailRestriction, error) {
	email = canonicalMailKey(email)
	if email == "" {
		return nil, nil
	}
	if ops.MailDailyLimit > 0 {
		since := now.Add(-MailDailyWindow)
		var count int64
		if err := s.db.Model(&MailSendLog{}).
			Where("email = ? AND created_at >= ?", email, since).
			Count(&count).Error; err != nil {
			return nil, err
		}
		if count >= int64(ops.MailDailyLimit) {
			var first MailSendLog
			err := s.db.Where("email = ? AND created_at >= ?", email, since).
				Order("created_at ASC").First(&first).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
			}
			return ops.CheckMailDaily(count, first.CreatedAt, now), nil
		}
	}
	if ops.MailIntervalSec > 0 && strings.TrimSpace(ip) != "" {
		var last MailSendLog
		err := s.db.Where("email = ? AND ip = ?", email, strings.TrimSpace(ip)).
			Order("created_at DESC").First(&last).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if r := ops.CheckMailInterval(last.CreatedAt, now); r != nil {
			return r, nil
		}
	}
	return nil, nil
}

// Record 记一封**已成功发出**的邮件（失败的发送不占额度，否则重试会被自己卡死）。
func (s *MailSendStore) Record(email, ip, kind string) error {
	return s.db.Create(&MailSendLog{
		Email: canonicalMailKey(email),
		IP:    strings.TrimSpace(ip),
		Kind:  kind,
	}).Error
}

// LastKindAt 同一邮箱最近一次指定用途的发信时间（登录通知去重窗口用）。
func (s *MailSendStore) LastKindAt(email, kind string) (time.Time, error) {
	email = canonicalMailKey(email)
	if email == "" {
		return time.Time{}, nil
	}
	var row MailSendLog
	err := s.db.Where("email = ? AND kind = ?", email, kind).
		Order("created_at DESC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return row.CreatedAt, nil
}

// DuplicateNotice 登录类通知是否落在去重窗口内：窗口内已发过就跳过这一封。
//
// 这是「5 分钟内只发一次」的实现口径：窗口从上一封的发送时间起算，
// 连续登录不会无限延长封锁（不是「最后一次登录 + 5 分钟」）。
func (s *MailSendStore) DuplicateNotice(ops Ops, email, kind string, now time.Time) (bool, error) {
	if ops.MailNoticeDedupMin <= 0 {
		return false, nil
	}
	last, err := s.LastKindAt(email, kind)
	if err != nil || last.IsZero() {
		return false, err
	}
	return now.Sub(last) < time.Duration(ops.MailNoticeDedupMin)*time.Minute, nil
}

// Prune 清理超过 48 小时的计数行（窗口只要 24 小时，留一倍冗余方便排查）。
func (s *MailSendStore) Prune(before time.Time) error {
	return s.db.Where("created_at < ?", before).Delete(&MailSendLog{}).Error
}
