package store

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// E2EEStore 端到端加密的服务端元数据：只存公钥、密文备份与密文信封的路由信息，
// 永远接触不到私钥明文、会话密钥明文或消息正文。
type E2EEStore struct {
	db *gorm.DB
}

func NewE2EEStore(db *gorm.DB) *E2EEStore { return &E2EEStore{db: db} }

// PutIdentity  upsert 用户身份公钥与口令加密的私钥备份。
func (s *E2EEStore) PutIdentity(userID uint, publicKey, backup string) error {
	row := model.E2EEIdentity{UserID: userID, PublicKey: publicKey, Backup: backup, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"public_key", "backup", "updated_at"}),
	}).Create(&row).Error
}

// GetIdentities 批量取公钥（未注册的用户不出现在结果里）。
func (s *E2EEStore) GetIdentities(userIDs []uint) (map[uint]string, error) {
	out := make(map[uint]string, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	var rows []model.E2EEIdentity
	if err := s.db.Select("user_id, public_key").Where("user_id IN ?", userIDs).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.UserID] = r.PublicKey
	}
	return out, nil
}

// GetBackup 取用户的私钥备份 blob（供跨设备恢复）。
func (s *E2EEStore) GetBackup(userID uint) (string, bool, error) {
	var row model.E2EEIdentity
	err := s.db.Select("backup").Where("user_id = ?", userID).First(&row).Error
	if err == gorm.ErrRecordNotFound {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return row.Backup, true, nil
}

// ConvKeyLookup 一次 JOIN 查询得到的取钥上下文：成员角色、会话开关与旧版 wrapped key。
type ConvKeyLookup struct {
	Role          string
	Enabled       bool
	HasLegacy     bool
	FromPublicKey string
	WrappedKey    string
}

// LookupConvKey 一次 JOIN 同时取成员归属、会话开关与旧版会话密钥行，
// 避免 GetConvKey 每次请求依次查 MemberOf + IsEnabled + GetConvKeyFor 三次数据库。
func (s *E2EEStore) LookupConvKey(convID, userID uint) (*ConvKeyLookup, error) {
	var row struct {
		Role          string  `gorm:"column:role"`
		Enabled       bool    `gorm:"column:e2ee_enabled"`
		FromPublicKey *string `gorm:"column:from_public_key"`
		WrappedKey    *string `gorm:"column:wrapped_key"`
	}
	res := s.db.Table("conversation_members AS m").
		Select("m.role, c.e2ee_enabled, k.from_public_key, k.wrapped_key").
		Joins("JOIN conversations AS c ON c.id = m.conversation_id").
		Joins("LEFT JOIN e2ee_conv_keys AS k ON k.conversation_id = m.conversation_id AND k.to_user_id = m.user_id").
		Where("m.conversation_id = ? AND m.user_id = ?", convID, userID).
		Limit(1).
		Find(&row)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, nil
	}
	out := &ConvKeyLookup{Role: row.Role, Enabled: row.Enabled}
	if row.WrappedKey != nil && *row.WrappedKey != "" {
		out.HasLegacy = true
		out.WrappedKey = *row.WrappedKey
		if row.FromPublicKey != nil {
			out.FromPublicKey = *row.FromPublicKey
		}
	}
	return out, nil
}

// PutConvKeys 写入/替换某会话对某成员的会话密钥封装（先删后插，保证唯一）。
func (s *E2EEStore) PutConvKeys(convID uint, fromPublic string, entries []E2EEKeyEntry) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		ids := make([]uint, 0, len(entries))
		for _, e := range entries {
			ids = append(ids, e.ToUserID)
		}
		if len(ids) > 0 {
			if err := tx.Where("conversation_id = ? AND to_user_id IN ?", convID, ids).Delete(&model.E2EEConvKey{}).Error; err != nil {
				return err
			}
		}
		rows := make([]model.E2EEConvKey, 0, len(entries))
		for _, e := range entries {
			rows = append(rows, model.E2EEConvKey{
				ConversationID: convID, ToUserID: e.ToUserID,
				FromPublicKey: fromPublic, WrappedKey: e.WrappedKey, CreatedAt: time.Now(),
			})
		}
		if len(rows) == 0 {
			return nil
		}
		return tx.Create(&rows).Error
	})
}

// E2EEKeyEntry 单成员的会话密钥封装。
type E2EEKeyEntry struct {
	ToUserID   uint
	WrappedKey string
}

// SetEnabled 开启/关闭会话 E2EE。
func (s *E2EEStore) SetEnabled(convID uint, enabled bool) error {
	return s.db.Model(&model.Conversation{}).Where("id = ?", convID).Update("e2ee_enabled", enabled).Error
}

// SetEnabledWithRotate 在同一事务内更新开关并在需要时删除旧托管 CK，
// 避免「删了 CK 但开关更新失败」或反向的中间不一致状态。
// rotate 时必须连同历史版本表一起清空：否则重新开启后新密钥从 key_id=1 重新开始，
// 会与残留的历史版本号冲突，后续轮换归档旧密钥时被 ON CONFLICT DO NOTHING 吞掉导致丢密钥。
func (s *E2EEStore) SetEnabledWithRotate(convID uint, enabled, rotate bool) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Conversation{}).Where("id = ?", convID).Update("e2ee_enabled", enabled).Error; err != nil {
			return err
		}
		if !rotate {
			return nil
		}
		if err := tx.Where("conversation_id = ?", convID).Delete(&model.E2EEConvSecret{}).Error; err != nil {
			return err
		}
		return tx.Where("conversation_id = ?", convID).Delete(&model.E2EEConvSecretVersion{}).Error
	})
}

// IsEnabled 会话是否启用 E2EE。
func (s *E2EEStore) IsEnabled(convID uint) (bool, error) {
	var conv model.Conversation
	err := s.db.Select("e2ee_enabled").Where("id = ?", convID).First(&conv).Error
	if err != nil {
		return false, err
	}
	return conv.E2EEEnabled, nil
}

// PutConvSecret 写入（覆盖）会话托管密钥（保持 key_id=1，兼容旧调用）。
func (s *E2EEStore) PutConvSecret(convID uint, wrapped string) error {
	row := model.E2EEConvSecret{ConversationID: convID, KeyID: 1, WrappedKey: wrapped}
	now := time.Now()
	row.CreatedAt = now
	row.UpdatedAt = now
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "conversation_id"}},
		DoUpdates: clause.Assignments(map[string]any{"wrapped_key": wrapped, "updated_at": now}),
	}).Create(&row).Error
}

// InsertConvSecretIfAbsent 仅在不存在时写入会话托管密钥，并返回最终落库的封装值：
// 并发首次生成时只有一个写入成功，其余请求拿到同一个胜出值，不会互相覆盖。
func (s *E2EEStore) InsertConvSecretIfAbsent(convID uint, wrapped string) (string, error) {
	var winner string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		row := model.E2EEConvSecret{ConversationID: convID, KeyID: 1, WrappedKey: wrapped}
		now := time.Now()
		row.CreatedAt = now
		row.UpdatedAt = now
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "conversation_id"}},
			DoNothing: true,
		}).Create(&row).Error; err != nil {
			return err
		}
		var got model.E2EEConvSecret
		if err := tx.Where("conversation_id = ?", convID).First(&got).Error; err != nil {
			return err
		}
		winner = got.WrappedKey
		return nil
	})
	return winner, err
}

// GetConvSecret 读取当前会话托管密钥；无记录返回 ("", false, nil)。
func (s *E2EEStore) GetConvSecret(convID uint) (string, bool, error) {
	wrapped, _, ok, err := s.GetConvSecretVersion(convID)
	return wrapped, ok, err
}

// GetConvSecretVersion 读取当前会话托管密钥及其 key_id。
func (s *E2EEStore) GetConvSecretVersion(convID uint) (string, uint, bool, error) {
	var row model.E2EEConvSecret
	err := s.db.Where("conversation_id = ?", convID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", 0, false, nil
	}
	if err != nil {
		return "", 0, false, err
	}
	keyID := row.KeyID
	if keyID == 0 {
		keyID = 1
	}
	return row.WrappedKey, keyID, true, nil
}

// ConvSecretVersion 历史密钥版本行。
type ConvSecretVersion struct {
	KeyID      uint
	WrappedKey string
}

// ListConvSecretVersions 读取会话全部历史密钥版本（不含当前密钥）。
func (s *E2EEStore) ListConvSecretVersions(convID uint) ([]ConvSecretVersion, error) {
	var rows []model.E2EEConvSecretVersion
	if err := s.db.Where("conversation_id = ?", convID).Order("key_id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]ConvSecretVersion, 0, len(rows))
	for _, r := range rows {
		out = append(out, ConvSecretVersion{KeyID: r.KeyID, WrappedKey: r.WrappedKey})
	}
	return out, nil
}

// ErrConvSecretVersionConflict 轮换时当前行 key_id 已被其他实例修改（乐观锁冲突）。
var ErrConvSecretVersionConflict = errors.New("会话密钥版本冲突")

// RotateConvSecret 在同一事务内把旧当前密钥封存进版本表并条件更新为新密钥：
// 新版本号按「当前 + 历史最大版本」计算，避免历史版本号回退冲突；仅当主行
// key_id 与 wrapped_key 都仍匹配旧值时才更新，防止覆盖并发轮换或主密钥重封的结果。
func (s *E2EEStore) RotateConvSecret(convID, oldKeyID uint, oldWrapped, newWrapped string) (uint, error) {
	var newKeyID uint
	err := s.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		var maxID uint
		if err := tx.Model(&model.E2EEConvSecretVersion{}).
			Where("conversation_id = ?", convID).
			Select("COALESCE(MAX(key_id), 0)").Scan(&maxID).Error; err != nil {
			return err
		}
		archiveID := oldKeyID
		var existing model.E2EEConvSecretVersion
		err := tx.Where("conversation_id = ? AND key_id = ?", convID, oldKeyID).First(&existing).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
		case err != nil:
			return err
		case existing.WrappedKey != oldWrapped:
			// 兼容历史残留（旧版本号被另一把密钥占用）：把当前密钥改存到新的空闲版本号。
			archiveID = maxID + 1
			maxID = archiveID
		}
		old := model.E2EEConvSecretVersion{
			ConversationID: convID, KeyID: archiveID, WrappedKey: oldWrapped, CreatedAt: now,
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&old).Error; err != nil {
			return err
		}
		newKeyID = maxID + 1
		if newKeyID <= oldKeyID {
			newKeyID = oldKeyID + 1
		}
		res := tx.Model(&model.E2EEConvSecret{}).
			Where("conversation_id = ? AND key_id = ? AND wrapped_key = ?", convID, oldKeyID, oldWrapped).
			Updates(map[string]any{"key_id": newKeyID, "wrapped_key": newWrapped, "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrConvSecretVersionConflict
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return newKeyID, nil
}

// RewrapConvSecret 仅把仍等于 oldWrapped 的当前/历史封装替换为 newWrapped（主密钥轮换惰性重封）。
// 条件更新避免覆盖并发轮换后的新封装；返回 nil 即表示旧值已不存在或已替换。
func (s *E2EEStore) RewrapConvSecret(convID uint, oldWrapped, newWrapped string) error {
	if oldWrapped == newWrapped {
		return nil
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		if err := tx.Model(&model.E2EEConvSecret{}).
			Where("conversation_id = ? AND wrapped_key = ?", convID, oldWrapped).
			Updates(map[string]any{"wrapped_key": newWrapped, "updated_at": now}).Error; err != nil {
			return err
		}
		return tx.Model(&model.E2EEConvSecretVersion{}).
			Where("conversation_id = ? AND wrapped_key = ?", convID, oldWrapped).
			Update("wrapped_key", newWrapped).Error
	})
}

// DeleteConvSecret 删除会话托管密钥与历史版本（用于重新开启且无历史密文时的安全轮换）。
func (s *E2EEStore) DeleteConvSecret(convID uint) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("conversation_id = ?", convID).Delete(&model.E2EEConvSecret{}).Error; err != nil {
			return err
		}
		return tx.Where("conversation_id = ?", convID).Delete(&model.E2EEConvSecretVersion{}).Error
	})
}

// HasEncryptedMessages 会话是否已有加密版本信封消息（enc1./enc2. …，决定能否安全轮换 CK）。
// 用 LIMIT 1 的存在性查询，避免 COUNT(*) 扫全表；前缀必须精确匹配信封，
// 不能宽泛到 LIKE 'enc%'（普通明文如 "encounter" 会误判为已有密文）。
func (s *E2EEStore) HasEncryptedMessages(convID uint) (bool, error) {
	var exists []int
	err := s.db.Model(&model.Message{}).
		Select("1").
		Where("conversation_id = ? AND (content LIKE ? OR content LIKE ?)", convID, "enc1.%", "enc2.%").
		Limit(1).
		Find(&exists).Error
	return len(exists) > 0, err
}

// AddProtectedURLs 记录加密会话引用的媒体 URL（GC 保护集）。
func (s *E2EEStore) AddProtectedURLs(convID uint, urls []string) error {
	rows := make([]model.E2EEProtectedURL, 0, len(urls))
	for _, u := range urls {
		rows = append(rows, model.E2EEProtectedURL{URL: u, ConversationID: convID, CreatedAt: time.Now()})
	}
	if len(rows) == 0 {
		return nil
	}
	return s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
}

// ProtectedURLs 全部受保护 URL（GC 用）。
func (s *E2EEStore) ProtectedURLs() ([]string, error) {
	var urls []string
	err := s.db.Model(&model.E2EEProtectedURL{}).Pluck("url", &urls).Error
	return urls, err
}
