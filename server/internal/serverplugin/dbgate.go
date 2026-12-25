package serverplugin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// dbGateConfig 保存站长对 db.read 的授权配置，供加载阶段闸门读取。
type dbGateConfig struct {
	mu   sync.RWMutex
	auth *DBAuthorization
	// audit 记录 db.read 相关的审计事件；未注入时仅写应用日志。
	audit DBAuditSink
}

// DBAuthorization 是站长对 db.read 能力的授权配置。
// 默认零值即「全部拒绝」：没有任何表在 allow 内，插件声明 db.read 也无法加载。
type DBAuthorization struct {
	// DB 是只读账号的数据库句柄（仅 SELECT 权限）。
	DB *sql.DB
	// AllowTables 是站长授权的表名白名单（逗号分隔的表名，按字面匹配）。
	AllowTables []string
}

// BuildAllow 把站长配置的白名单编译成精确匹配器。
// 表名按字面量处理（不做正则解释）：含 . * 等元字符时也只匹配字面表名，
// 避免配置里的特殊字符被当成正则而匹配到预期之外的表。
func (a *DBAuthorization) BuildAllow() (*regexp.Regexp, error) {
	if a == nil || len(a.AllowTables) == 0 {
		return nil, nil
	}
	parts := make([]string, 0, len(a.AllowTables))
	for _, t := range a.AllowTables {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		parts = append(parts, regexp.QuoteMeta(t))
	}
	if len(parts) == 0 {
		return nil, nil
	}
	re, err := regexp.Compile("(?i)^(" + strings.Join(parts, "|") + ")$")
	if err != nil {
		return nil, fmt.Errorf("invalid db allow table pattern: %w", err)
	}
	return re, nil
}

// gateDBRead 是加载阶段的 db.read 授权闸门。
// 规则：
//   - 插件未声明 db.read → 直接放行（不分配 dbProxy）。
//   - 声明了 db.read 但未声明 db 配置或 tables 为空 → 拒绝加载。
//   - 站长未授权任何表（allow 为空）或面板未启用 db.read → 拒绝加载。
//   - 插件声明的表不在站长白名单内 → 拒绝加载。
func (r *Runtime) gateDBRead(m *Manifest) error {
	if !hasPermission(m, "db.read") {
		return nil
	}
	if m.DB == nil || len(m.DB.tableSet()) == 0 {
		return errors.New("capability db.read granted but no tables declared")
	}
	r.dbGate.mu.Lock()
	auth := r.dbGate.auth
	r.dbGate.mu.Unlock()
	if auth == nil || auth.DB == nil {
		return errors.New("capability db.read not authorized by site admin")
	}
	allow, err := auth.BuildAllow()
	if err != nil {
		return err
	}
	if allow == nil {
		return errors.New("capability db.read has empty table allowlist (site admin authorization required)")
	}
	for t := range m.DB.tableSet() {
		if !allow.MatchString(t) {
			return fmt.Errorf("db.read table %q is not in site admin allowlist", t)
		}
	}
	r.auditDBGrant(context.Background(), m.Name, m.DB.Tables)
	return nil
}

// buildDBProxy 为通过授权闸门的插件构造只读数据库代理。
// 未授权或配置不完整时返回 nil（调用 db.query 会得到 capability not granted）。
func (r *Runtime) buildDBProxy(m *Manifest) *DBProxy {
	if !hasPermission(m, "db.read") || m.DB == nil {
		return nil
	}
	r.dbGate.mu.Lock()
	auth := r.dbGate.auth
	r.dbGate.mu.Unlock()
	if auth == nil || auth.DB == nil {
		return nil
	}
	allow, err := auth.BuildAllow()
	if err != nil || allow == nil {
		return nil
	}
	tables := make([]string, 0, len(m.DB.tableSet()))
	for t := range m.DB.tableSet() {
		if allow.MatchString(t) {
			tables = append(tables, t)
		}
	}
	return NewDBProxy(auth.DB, allow, m.DB.EffectiveMaxRows(), m.DB.EffectiveTimeout(), tables)
}

// hasPermission 判断 manifest 是否声明了某个权限。
func hasPermission(m *Manifest, perm string) bool {
	if m == nil {
		return false
	}
	for _, p := range m.Permissions {
		if p == perm {
			return true
		}
	}
	return false
}
