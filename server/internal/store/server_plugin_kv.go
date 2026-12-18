package store

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// ErrServerPluginKVLimit 表示单插件 KV 键数量已达上限。
var ErrServerPluginKVLimit = errors.New("kv 键数量已达上限")

// ServerPluginKVStore 服务端插件专属持久 KV。
type ServerPluginKVStore struct{ db *gorm.DB }

func NewServerPluginKVStore(db *gorm.DB) *ServerPluginKVStore { return &ServerPluginKVStore{db: db} }

// Get 不存在时返回空串。
func (s *ServerPluginKVStore) Get(pluginID uint, key string) (string, error) {
	var row model.ServerPluginKV
	err := s.db.Where("plugin_id = ? AND `key` = ?", pluginID, key).First(&row).Error
	if err == gorm.ErrRecordNotFound {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return row.Value, nil
}

// Set 覆盖写。
func (s *ServerPluginKVStore) Set(pluginID uint, key, value string) error {
	row := model.ServerPluginKV{PluginID: pluginID, Key: key, Value: value, UpdatedAt: time.Now()}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "plugin_id"}, {Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"}),
	}).Create(&row).Error
}

// SetLimited 在事务内锁住插件行后按上限写入：仅新增键时检查键数，
// 覆盖已有键不占新额度；并发写新键会被串行化，不会一起越过 maxKeys。
func (s *ServerPluginKVStore) SetLimited(pluginID uint, key, value string, maxKeys int64) error {
	now := time.Now()
	return s.db.Transaction(func(tx *gorm.DB) error {
		var locked int
		if err := tx.Raw("SELECT 1 FROM server_plugins WHERE id = ? FOR UPDATE", pluginID).Scan(&locked).Error; err != nil {
			return err
		}
		var existing int64
		if err := tx.Model(&model.ServerPluginKV{}).
			Where("plugin_id = ? AND `key` = ?", pluginID, key).Count(&existing).Error; err != nil {
			return err
		}
		if existing == 0 && maxKeys > 0 {
			var n int64
			if err := tx.Model(&model.ServerPluginKV{}).Where("plugin_id = ?", pluginID).Count(&n).Error; err != nil {
				return err
			}
			if n >= maxKeys {
				return ErrServerPluginKVLimit
			}
		}
		row := model.ServerPluginKV{PluginID: pluginID, Key: key, Value: value, UpdatedAt: now}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "plugin_id"}, {Name: "key"}},
			DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"}),
		}).Create(&row).Error
	})
}

// Count 返回该插件已有键数量（写入上限判断用）。
func (s *ServerPluginKVStore) Count(pluginID uint) (int64, error) {
	var n int64
	err := s.db.Model(&model.ServerPluginKV{}).Where("plugin_id = ?", pluginID).Count(&n).Error
	return n, err
}

// Delete 删除键。
func (s *ServerPluginKVStore) Delete(pluginID uint, key string) error {
	return s.db.Where("plugin_id = ? AND `key` = ?", pluginID, key).Delete(&model.ServerPluginKV{}).Error
}

// Keys 返回键列表（上限 500）。
func (s *ServerPluginKVStore) Keys(pluginID uint) ([]string, error) {
	var keys []string
	err := s.db.Model(&model.ServerPluginKV{}).
		Where("plugin_id = ?", pluginID).
		Order("`key` ASC").Limit(500).Pluck("`key`", &keys).Error
	return keys, err
}

// Clear 删除插件全部 KV（卸载时调用）。
func (s *ServerPluginKVStore) Clear(pluginID uint) error {
	return s.db.Where("plugin_id = ?", pluginID).Delete(&model.ServerPluginKV{}).Error
}
