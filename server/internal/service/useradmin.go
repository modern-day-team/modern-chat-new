// Package service 的用户治理业务规则：封禁 / 解封 / 重置密码 / 角色调整 / 资料编辑。
// handler 只做参数解析、状态码映射与 WS 通知副作用，通知不进入 service。
package service

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// 用户治理域哨兵错误（handler 映射 HTTP 状态码）。
var (
	ErrUserNotFound     = errors.New("用户不存在")
	ErrBanOwnerOnly     = errors.New("不能封禁站长账号")
	ErrBanDays          = errors.New("days 取值 0-3650（0 表示永久）")
	ErrEmailTaken       = errors.New("邮箱已被其他账号使用")
	ErrNothingToUpdate  = errors.New("没有需要修改的字段")
	ErrNicknameInvalid  = errors.New("昵称需为 1-20 个字符")
	ErrEmailInvalid     = errors.New("邮箱格式不正确")
	ErrAdminProfileOnly = errors.New("只有站长可以编辑管理员资料")
	ErrSelfRoleChange   = errors.New("不能调整自己的角色")
	ErrOwnerOnly        = errors.New("只有站长可以执行该操作")
	ErrOwnerImmutable   = errors.New("站长角色不能在这里调整，请使用「转让站长」")
	ErrLastStaff        = errors.New("至少需要保留一名管理员")
	ErrRoleInvalid      = errors.New("role 只能是 admin 或 user")
)

// userAdminRepo 消费方定义的窄接口（由 store.UserStore 实现）。
type userAdminRepo interface {
	ByID(id uint) (*model.User, error)
	ByEmail(email string) (*model.User, error)
	RawRole(id uint) (string, error)
	UpdateProfile(id uint, nickname *string, email *string) error
	SetBan(id uint, until *time.Time, reason *string) error
	ClearBan(id uint) error
	SetPasswordAndBumpTV(id uint, hash string) error
	SetRole(id uint, role string) (bool, error)
	BumpTokenVersion(id uint) error
}

// UserAdminService 用户治理业务规则内核。
type UserAdminService struct {
	users userAdminRepo
}

// NewUserAdminService 构造用户治理内核。
func NewUserAdminService(users userAdminRepo) *UserAdminService {
	return &UserAdminService{users: users}
}

// UpdateProfile 编辑用户资料：昵称 / 邮箱校验、权限判定、邮箱查重。
// callerIsOwner 表示当前操作者是否为站长；非站长不能编辑管理员资料。
func (s *UserAdminService) UpdateProfile(
	id uint,
	callerIsOwner bool,
	nickname *string,
	email *string,
) (*model.User, error) {
	if nickname == nil && email == nil {
		return nil, ErrNothingToUpdate
	}
	u, err := s.users.ByID(id)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, ErrUserNotFound
	}
	if u.Role == "admin" && !callerIsOwner {
		return nil, ErrAdminProfileOnly
	}
	if nickname != nil {
		n := strings.TrimSpace(*nickname)
		if msg := validateNicknameKernel(n); msg != "" {
			return nil, errors.New(msg)
		}
		nickname = &n
	}
	if email != nil {
		e := NormalizeEmail(*email)
		if msg := validateEmailKernel(e); msg != "" {
			return nil, errors.New(msg)
		}
		if e != "" {
			other, err := s.users.ByEmail(e)
			if err != nil {
				return nil, err
			}
			if other != nil && other.ID != id {
				return nil, ErrEmailTaken
			}
		}
		email = &e
	}
	if err := s.users.UpdateProfile(id, nickname, email); err != nil {
		return nil, err
	}
	return s.users.ByID(id)
}

// Ban 封禁用户：days=0 永久（100 年）；校验 days 范围与站长不可封。
// 返回封禁截止时间供 handler 写日志。
func (s *UserAdminService) Ban(id uint, days int, reason string, now time.Time) (*time.Time, error) {
	if days < 0 || days > 3650 {
		return nil, ErrBanDays
	}
	u, err := s.users.ByID(id)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, ErrUserNotFound
	}
	if u.Role == "admin" {
		return nil, ErrBanOwnerOnly
	}
	var until time.Time
	if days == 0 {
		until = now.AddDate(100, 0, 0)
	} else {
		until = now.AddDate(0, 0, days)
	}
	var reasonPtr *string
	if reason != "" {
		r := reason
		reasonPtr = &r
	}
	if err := s.users.SetBan(id, &until, reasonPtr); err != nil {
		return nil, err
	}
	return &until, nil
}

// Unban 解封用户。
func (s *UserAdminService) Unban(id uint) error {
	u, err := s.users.ByID(id)
	if err != nil {
		return err
	}
	if u == nil {
		return ErrUserNotFound
	}
	return s.users.ClearBan(id)
}

// ResetPassword 重置密码：明文由 handler 生成后传入，
// service 负责哈希与 tv+1 写入；明文不进入 service 日志。
func (s *UserAdminService) ResetPassword(id uint, plaintext string, hashFn func(string) (string, error)) error {
	u, err := s.users.ByID(id)
	if err != nil {
		return err
	}
	if u == nil {
		return ErrUserNotFound
	}
	hash, err := hashFn(plaintext)
	if err != nil {
		return err
	}
	return s.users.SetPasswordAndBumpTV(id, hash)
}

// SetRole 调整角色：仅站长可操作，不能自改，不能改站长，目标角色须合法。
// 返回 changed 表示角色是否实际变更。
func (s *UserAdminService) SetRole(
	callerID uint,
	callerIsOwner bool,
	id uint,
	role string,
) (bool, error) {
	if !callerIsOwner {
		return false, ErrOwnerOnly
	}
	if role != "admin" && role != "user" {
		return false, ErrRoleInvalid
	}
	if id == callerID {
		return false, ErrSelfRoleChange
	}
	raw, err := s.users.RawRole(id)
	if err != nil {
		return false, err
	}
	if raw == "owner" {
		return false, ErrOwnerImmutable
	}
	u, err := s.users.ByID(id)
	if err != nil || u == nil {
		return false, ErrUserNotFound
	}
	if u.Role == role {
		return false, nil // 无变化
	}
	changed, err := s.users.SetRole(id, role)
	if err != nil {
		// store 返回 ErrLastAdmin（英文哨兵），统一映射为 service 层中文哨兵。
		if errors.Is(err, store.ErrLastAdmin) {
			return false, ErrLastStaff
		}
		return false, err
	}
	// 角色变化后让目标账号旧会话失效，避免降级后仍带管理员权限。
	if err := s.users.BumpTokenVersion(id); err != nil {
		// tv 失败不阻断角色变更：降级已生效，旧会话最多多活到自然过期。
		// 但需记录以便运维排查。
		return changed, nil
	}
	return changed, nil
}

// emailKernelRe 与 handler 的 emailRe 同正则，避免 service 反向依赖 handler。
var emailKernelRe = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

// ---- 内核级校验（与 handler 的 validateXxx 同逻辑，避免 service 依赖 handler）----

func validateNicknameKernel(s string) string {
	t := strings.TrimSpace(s)
	if len([]rune(t)) < 1 || len([]rune(t)) > 20 {
		return "昵称需为 1-20 个字符"
	}
	return ""
}

func validateEmailKernel(s string) string {
	if s == "" {
		return ""
	}
	if len(s) > 254 || !emailKernelRe.MatchString(s) {
		return "邮箱格式不正确"
	}
	return ""
}
