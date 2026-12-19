package store

import (
	"context"
	"errors"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// UserStore 用户与账号。
type UserStore struct {
	db *gorm.DB
	// registerMu 串行化「首任站长选举」。
	// 修复缺陷：原实现先 Count() 判 role、再插记录，并发注册会各自插一个 admin。
	// 本项目为单实例部署（WS Hub 与限流器均为进程内状态），进程级互斥即可保证
	// 选举严格串行；多实例部署时应改为库级约束或分布式锁。
	registerMu sync.Mutex
}

func NewUserStore(db *gorm.DB) *UserStore { return &UserStore{db: db} }

// Count 全表用户数。
func (s *UserStore) Count() (int64, error) {
	var n int64
	err := s.db.Model(&model.User{}).Count(&n).Error
	return n, err
}

// HasUsers 是否已有用户。
//
// 用于「是否首个注册者」这类**只有布尔语义**的判断。不要用 Count()：
// `GET /api/site` 每 30 秒被每个在线客户端轮询一次，而 InnoDB 的 COUNT(*) 要
// 遍历最小索引全部条目，用户越多越慢；EXISTS 命中一行就返回。
func (s *UserStore) HasUsers() (bool, error) {
	var one int
	err := s.db.Raw("SELECT 1 FROM users LIMIT 1").Scan(&one).Error
	if err != nil {
		return false, err
	}
	return one == 1, nil
}

// CreateWithAdminElection 注册时插入用户并完成「首任站长选举」。
//
// 修复缺陷：原实现在事务外先 Count() 判 role、再插记录，两个并发请求可能都判到
// count==0 而各插一个 admin。这里把「判空 → 插入 → 按 id 复判 → 回填头像」放进
// 同一临界区与同一事务：临界区保证同进程内选举严格串行，事务保证失败时不留下
// 半成品用户；复判仍保留，用于兜住历史遗留的多 admin 数据。
func (s *UserStore) CreateWithAdminElection(u *model.User) error {
	s.registerMu.Lock()
	defer s.registerMu.Unlock()

	err := s.db.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&model.User{}).Count(&count).Error; err != nil {
			return err
		}
		u.Role = "user"
		if count == 0 {
			// 首任账号是站长（DB 里 role='owner'；读库时由 AfterFind 归一为 admin + IsOwner）。
			u.Role = "owner"
		}
		if err := tx.Create(u).Error; err != nil {
			return err
		}
		// 兜底：已存在 id 更小的管理账号时本次降级（id 最小者为站长）
		if u.Role == "owner" {
			var smaller int64
			if err := tx.Model(&model.User{}).
				Where("role IN ? AND id < ?", []string{"owner", "admin"}, u.ID).Count(&smaller).Error; err != nil {
				return err
			}
			if smaller > 0 {
				u.Role = "user"
				if err := tx.Model(&model.User{}).Where("id = ?", u.ID).
					Update("role", "user").Error; err != nil {
					return err
				}
			}
		}
		// 头像取色依赖自增 id，创建后回填
		u.AvatarColor = model.PickColor(u.ID)
		return tx.Model(&model.User{}).Where("id = ?", u.ID).
			Update("avatar_color", u.AvatarColor).Error
	})
	if err != nil {
		return err
	}
	// 与读库口径一致：DB 保留 owner，对外模型归一为 admin + owner=true，
	// 避免注册响应里出现前端未识别的 role=owner。
	if u.Role == "owner" {
		u.IsOwner = true
		u.Role = "admin"
	}
	return nil
}

func (s *UserStore) Create(u *model.User) error { return s.db.Create(u).Error }

func (s *UserStore) Save(u *model.User) error { return s.db.Save(u).Error }

// UpdateProfileFields 字段级更新资料列（昵称/头像/邮箱等），不触碰密码/封禁/2FA/角色等安全字段。
func (s *UserStore) UpdateProfileFields(id uint, fields map[string]any) error {
	if len(fields) == 0 {
		return nil
	}
	return s.db.Model(&model.User{}).Where("id = ?", id).Updates(fields).Error
}

// UpdateTwofaSecret 只更新待启用的 TOTP 密钥，避免整行 Save 覆盖并发封禁/改密。
func (s *UserStore) UpdateTwofaSecret(uid uint, secret string) error {
	return s.db.Model(&model.User{}).Where("id = ?", uid).
		Update("twofa_secret", secret).Error
}

// UpdateTwofa 只更新两步验证开关字段，绝不整行写回。
func (s *UserStore) UpdateTwofa(uid uint, enabled bool, method, secret string) error {
	return s.db.Model(&model.User{}).Where("id = ?", uid).Updates(map[string]any{
		"twofa_enabled": enabled,
		"twofa_method":  method,
		"twofa_secret":  secret,
	}).Error
}

func (s *UserStore) ByUsername(username string) (*model.User, error) {
	var u model.User
	err := s.db.Where("username = ?", username).First(&u).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *UserStore) ByID(id uint) (*model.User, error) {
	var u model.User
	err := s.db.First(&u, id).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// SetBan 字段级封禁更新。整行 Save 会覆盖并发修改的头像/邮箱/角色等列；
// token_version 用表达式自增，避免并发封禁互相覆盖撤销计数。
func (s *UserStore) SetBan(id uint, until *time.Time, reason *string) error {
	return s.db.Model(&model.User{}).Where("id = ?", id).Updates(map[string]any{
		"banned_until":  until,
		"ban_reason":    reason,
		"token_version": gorm.Expr("token_version + 1"),
	}).Error
}

// ClearBan 字段级解封。
func (s *UserStore) ClearBan(id uint) error {
	return s.db.Model(&model.User{}).Where("id = ?", id).Updates(map[string]any{
		"banned_until": nil,
		"ban_reason":   nil,
	}).Error
}

// SetPasswordAndBumpTV 重置密码并原子推进 token_version。
func (s *UserStore) SetPasswordAndBumpTV(id uint, hash string) error {
	return s.db.Model(&model.User{}).Where("id = ?", id).Updates(map[string]any{
		"password_hash": hash,
		"token_version": gorm.Expr("token_version + 1"),
	}).Error
}

// UpdatePasswordHash 只改口令哈希，**不**推进 token_version。
//
// 专用于登录成功后的哈希在线升级（bcrypt → Argon2id）：这是不改变凭据
// 语义的内部迁移，推进 token_version 会把用户其他设备全部踢下线，
// 一次例行升级就变成集体掉线。改密场景仍然走 SetPasswordAndBumpTV。
func (s *UserStore) UpdatePasswordHash(id uint, hash string) error {
	return s.db.Model(&model.User{}).Where("id = ?", id).Update("password_hash", hash).Error
}

// ByIDBasic 只取身份与状态列（不含 PasswordHash 与 Avatar）。
// /uploads 媒体鉴权与 WS 连接状态复核这类高频路径只需要 id / 封禁态 /
// token_version，全行拉取等于把 DB 读放大固定在请求速率上。返回值不可用于
// Save（半缺字段会写回零值）或密码校验；这类场景用 ByID。
// ByIDBasic 鉴权热路径专用：跳过 password_hash / avatar / avatar_thumb 大字段。
// 需要整行写回的 handler（如 2FA）必须自行 ByID 重载，禁止直接 Save 本结果。
func (s *UserStore) ByIDBasic(id uint) (*model.User, error) {
	var u model.User
	err := s.db.Omit("password_hash", "avatar", "avatar_thumb").First(&u, id).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// ByIDSession 鉴权热路径：把「用户轻量行 + 会话未撤销」合并成一次 JOIN。
//
// Auth / UploadAuth 原本每请求两次查询（ByIDBasic + ActiveBySID），
// 对每个已登录 REST 请求与每个附件请求都固定放大成两次往返。这里用
// `JOIN user_sessions ON ... AND revoked_at IS NULL` 让「会话已撤销」直接
// 表现为查不到行——撤销仍逐请求校验，语义不变，只是少一次往返。
// 半缺字段与 ByIDBasic 相同（跳过 password_hash / avatar / avatar_thumb），
// 同样不可用于 Save 或密码校验。用户不存在或会话已撤销都返回 (nil, nil)，
// 调用方需要区分提示时可回退 ByIDBasic + ActiveBySID（仅失败路径）。
func (s *UserStore) ByIDSession(id uint, sid string) (*model.User, error) {
	return s.ByIDSessionCtx(context.Background(), id, sid)
}

// ByIDSessionCtx 带 context 的 ByIDSession：客户端断开/超时后数据库查询可被取消，
// 避免鉴权 singleflight 的 leader 请求在连接已断后仍占着查询。
func (s *UserStore) ByIDSessionCtx(ctx context.Context, id uint, sid string) (*model.User, error) {
	if sid == "" {
		return nil, nil
	}
	var u model.User
	err := s.db.WithContext(ctx).Omit("password_hash", "avatar", "avatar_thumb").
		Joins("JOIN user_sessions ON user_sessions.user_id = users.id AND user_sessions.sid = ? AND user_sessions.revoked_at IS NULL", sid).
		Where("users.id = ?", id).
		Take(&u).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *UserStore) ByEmail(email string) (*model.User, error) {
	var u model.User
	err := s.db.Where("email = ?", email).First(&u).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// BySSOSub 按聚合登录标识（userinfo 的 sub）查本站镜像账号；未绑定时返回 (nil, nil)。
// 空 sub 直接返回未命中：库里未绑定账号存 NULL，用空串查会撞上哨兵值。
func (s *UserStore) BySSOSub(sub string) (*model.User, error) {
	if sub == "" {
		return nil, nil
	}
	var u model.User
	err := s.db.Where("sso_sub = ?", sub).First(&u).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// SetSSOSub 绑定聚合登录标识；sub 传空串表示解绑（写 NULL，避免唯一索引互相冲突）。
// 用字段级 Update 而不是整行 Save：不会触发 BeforeSave，也就绝不会碰到 role。
func (s *UserStore) SetSSOSub(id uint, sub string) error {
	var val any
	if sub != "" {
		val = sub
	}
	return s.db.Model(&model.User{}).Where("id = ?", id).Update("sso_sub", val).Error
}

// UpdateProfile 后台管理员编辑用户资料：只允许昵称与邮箱，避免误改账号/角色。
// 邮箱变化时强制清掉 verified 标记，避免把管理员手填的地址当成已验证地址。
func (s *UserStore) UpdateProfile(id uint, nickname *string, email *string) error {
	updates := map[string]any{}
	if nickname != nil {
		updates["nickname"] = *nickname
	}
	if email != nil {
		if *email == "" {
			updates["email"] = nil
		} else {
			updates["email"] = *email
		}
		updates["email_verified"] = false
	}
	if len(updates) == 0 {
		return nil
	}
	return s.db.Model(&model.User{}).Where("id = ?", id).Updates(updates).Error
}

// Search 按用户名或昵称模糊匹配（前缀通配，走不了索引，量级可接受）。
func (s *UserStore) Search(kw string, limit int) ([]model.UserBrief, error) {
	rows := make([]model.UserBrief, 0)
	pat := "%" + likeEscape(kw) + "%"
	err := s.db.Model(&model.User{}).
		Select("id, username, nickname, avatar_color, avatar_thumb, avatar").
		Where("username LIKE ? ESCAPE '!' OR nickname LIKE ? ESCAPE '!'", pat, pat).
		Order("id ASC").
		Limit(limit).
		Scan(&rows).Error
	return rows, err
}

// BumpTokenVersion token_version+1：旧 JWT 全部失效。
// TouchLogin 记录本次登录来源，供下一次登录判定是否异地（IPv4 前两段变化）。
// 只更新这两列，避免整行 Save 覆盖别处并发修改的字段。
func (s *UserStore) TouchLogin(id uint, ip string, at time.Time) error {
	return s.db.Model(&model.User{}).Where("id = ?", id).
		Updates(map[string]any{"last_login_ip": ip, "last_login_at": at}).Error
}

func (s *UserStore) BumpTokenVersion(id uint) error {
	return s.db.Model(&model.User{}).Where("id = ?", id).
		UpdateColumn("token_version", gorm.Expr("token_version + 1")).Error
}

// likeEscape 转义 LIKE 通配符。统一用 ! 作 escape 字符，
// 避开 MySQL 反斜杠转义与 sql_mode=NO_BACKSLASH_ESCAPES 的差异。
func likeEscape(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '!', '%', '_':
			out = append(out, '!', s[i])
		default:
			out = append(out, s[i])
		}
	}
	return string(out)
}

// AdminUserFilter 站长后台的用户列表筛选条件（零值表示不限）。
type AdminUserFilter struct {
	Keyword string // 用户名 / 昵称模糊匹配
	Role    string // "" 全部 / user / admin
	Status  string // "" 全部 / banned 已封禁 / active 正常
}

// ListFiltered 带筛选的分页用户列表（站长后台）。
func (s *UserStore) ListFiltered(f AdminUserFilter, page, pageSize int) ([]model.User, int64, error) {
	q := s.db.Model(&model.User{})
	if f.Keyword != "" {
		pat := "%" + likeEscape(f.Keyword) + "%"
		q = q.Where("username LIKE ? ESCAPE '!' OR nickname LIKE ? ESCAPE '!'", pat, pat)
	}
	if f.Role == "user" {
		q = q.Where("role = ?", f.Role)
	} else if f.Role == "admin" {
		// 站长在 DB 里是 role='owner'，但对外以 admin 身份呈现；
		// 按 admin 筛选时必须把 owner 一并计入，否则概览列表看不到站长。
		q = q.Where("role IN ?", []string{"owner", "admin"})
	}
	switch f.Status {
	case "banned":
		q = q.Where("banned_until IS NOT NULL AND banned_until > ?", time.Now())
	case "active":
		q = q.Where("banned_until IS NULL OR banned_until <= ?", time.Now())
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.User
	err := q.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error
	return rows, total, err
}

// CountToday 今日注册用户数。
func (s *UserStore) CountToday() (int64, error) {
	var n int64
	err := s.db.Model(&model.User{}).Where("created_at >= ?", startOfToday()).Count(&n).Error
	return n, err
}

// CountBanned 当前处于封禁状态的用户数。
func (s *UserStore) CountBanned() (int64, error) {
	var n int64
	err := s.db.Model(&model.User{}).
		Where("banned_until IS NOT NULL AND banned_until > ?", time.Now()).
		Count(&n).Error
	return n, err
}

// ErrLastAdmin 不允许降级最后一名站长。
var ErrLastAdmin = errors.New("cannot demote the last admin")

// SetRole 修改角色，原子地保护最后一名站长。
//
// 修复缺陷：原实现「先 CountByRole 再 Save」不是原子的，两个管理员同时
// 降级对方时都看到 n=2 并各自成功，最终一个站长都不剩。这里在事务内按 id
// 顺序 FOR UPDATE 锁住全部 admin 行：并发请求串行化，第二个会看到只剩一人。
// SetRole 更新账号角色（admin / user）。站长（role=owner）不参与这里调整。
// 若这次改动会把站点最后一名可管理账号降级，则返回 ErrLastAdmin 拒绝操作——
// 注意站长也算「可管理账号」（站长是管理员的超集），否则「站长 + 0 管理员」这种
// 完全合法的状态会被误判成无人可管。
func (s *UserStore) SetRole(id uint, role string) (bool, error) {
	var changed bool
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// 按 id 顺序锁住全部可管理账号，并发降级请求在这里串行化；
		// 不加锁时两个管理员互相降级会各自看到“还有另一个”，最终无人可管。
		var staff []model.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("role IN ?", []string{"owner", "admin"}).
			Order("id").Find(&staff).Error; err != nil {
			return err
		}
		var u model.User
		if err := tx.Where("id = ?", id).Take(&u).Error; err != nil {
			return err
		}
		if u.Role == role {
			return nil
		}
		if role != "admin" {
			var n int64
			if err := tx.Model(&model.User{}).
				Where("role IN ? AND id <> ?", []string{"owner", "admin"}, id).
				Count(&n).Error; err != nil {
				return err
			}
			if n == 0 {
				return ErrLastAdmin
			}
		}
		if err := tx.Model(&model.User{}).Where("id = ?", id).Update("role", role).Error; err != nil {
			return err
		}
		changed = true
		return nil
	})
	return changed, err
}
func (s *UserStore) CountByRole(role string) (int64, error) {
	var n int64
	err := s.db.Model(&model.User{}).Where("role = ?", role).Count(&n).Error
	return n, err
}

// CountManagers 统计管理角色（站长 owner + 管理员 admin）。
// 站点角色分三档，但对外（后台概览/用户筛选）站长仍以 admin 身份呈现，
// 因此「站长数」必须把 owner 计入，否则首个注册账号被补任站长后概览会显示 0。
func (s *UserStore) CountManagers() (int64, error) {
	var n int64
	err := s.db.Model(&model.User{}).Where("role IN ?", []string{"owner", "admin"}).Count(&n).Error
	return n, err
}

// startOfToday 当天 00:00（本地时区），用于「今日」类统计。
func startOfToday() time.Time {
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
}

// AllIDs 全部用户 id（公告广播用）。
func (s *UserStore) AllIDs() ([]uint, error) {
	var ids []uint
	err := s.db.Model(&model.User{}).Order("id ASC").Pluck("id", &ids).Error
	return ids, err
}

// AnnounceRecipient 公告邮件的收件人（只取有邮箱、且未被封禁的账号）。
type AnnounceRecipient struct {
	ID       uint
	Username string
	Email    string
}

// AnnounceRecipients 全站公告发邮件用：只查需要的三列，
// 封禁中的账号跳过（给封禁用户发全站公告没有意义，也容易被判滥用）。
func (s *UserStore) AnnounceRecipients() ([]AnnounceRecipient, error) {
	var out []AnnounceRecipient
	err := s.db.Model(&model.User{}).
		Select("id, username, email").
		Where("email IS NOT NULL AND email <> ''").
		Where("banned_until IS NULL OR banned_until < ?", time.Now()).
		Order("id ASC").
		Scan(&out).Error
	return out, err
}
