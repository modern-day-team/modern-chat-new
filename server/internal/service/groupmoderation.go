// Package service 的群成员治理业务规则：角色层级、踢人 / 禁言 / 管理员 / 转让 / 群配置。
// handler 只做参数解析、状态码映射与 WS 通知副作用，通知不进入 service。
package service

import (
	"errors"
	"strings"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// 群治理域哨兵错误（handler 映射 HTTP 状态码）。
var (
	ErrGroupNotFound         = errors.New("会话不存在")
	ErrGroupNotMember        = errors.New("无权访问该会话")
	ErrGroupOwnerOnly        = errors.New("无权执行此操作")
	ErrGroupManagerOnly      = errors.New("无权执行此操作")
	ErrGroupTargetNotMember  = errors.New("该用户不在群中")
	ErrGroupAdminPeer        = errors.New("管理员不能移除其他管理员")
	ErrGroupSelfKick         = errors.New("不能移除自己，请使用转让或退群")
	ErrGroupKickOwner        = errors.New("不能移除群主")
	ErrGroupSelfRole         = errors.New("不能调整自己的角色")
	ErrGroupRoleOwner        = errors.New("不能调整群主")
	ErrGroupSelfMute         = errors.New("不能禁言自己")
	ErrGroupMuteOwner        = errors.New("不能禁言群主")
	ErrGroupMuteAdminPeer    = errors.New("管理员不能禁言其他管理员")
	ErrGroupMuteMinutes      = errors.New("禁言时长需为 0-43200 分钟")
	ErrGroupTransferSelf     = errors.New("已是群主")
	ErrGroupName             = errors.New("群名称需为 1-30 个字符")
	ErrGroupAnnouncementLong = errors.New("公告最多 500 字")
	ErrGroupAvatarOnly       = errors.New("只有群聊可以设置头像")
	ErrGroupAnnouncementOnly = errors.New("只有群聊可以设置公告")
	ErrGroupAvatarURL        = errors.New("头像地址不合法")
	ErrGroupPublicRoomRole   = errors.New("公共聊天室按系统权限划分，无需设置管理员")
)

// groupMemberRepo 消费方定义的窄接口（由 store.ConversationStore 实现）。
type groupMemberRepo interface {
	ByID(id uint) (*model.Conversation, error)
	MemberOf(convID, userID uint) (*model.ConversationMember, error)
	MemberUserIDs(convID uint) ([]uint, error)
	RemoveMember(convID, userID uint) error
	SetMemberRole(convID, userID uint, role string) error
	SetOwner(convID, newOwnerID, oldOwnerID uint) error
	SetMute(convID, userID uint, until *time.Time) error
	SetMuteAll(convID uint, muted bool) error
	Rename(convID uint, name string) error
	SetAvatar(convID uint, avatar string) error
	SetAnnouncement(convID, byUserID uint, content string) error
}

type groupInboxRepo interface {
	RemoveInbox(userID, convID uint) error
}

// systemRoleRepo 窄接口：读系统角色原值（users.role：owner=站长 / admin / user）。
// 公共聊天室没有真实群主，其管理权限按系统角色判定，故需要它。
type systemRoleRepo interface {
	RawRole(id uint) (string, error)
}

// GroupModerationService 群成员治理规则唯一归属。
type GroupModerationService struct {
	convs groupMemberRepo
	inbox groupInboxRepo
	users systemRoleRepo
}

func NewGroupModerationService(convs groupMemberRepo, inbox groupInboxRepo) *GroupModerationService {
	return &GroupModerationService{convs: convs, inbox: inbox}
}

// WithSystemRoles 注入系统角色读取器；不注入时退化为纯会话成员角色判定。
func (s *GroupModerationService) WithSystemRoles(users systemRoleRepo) *GroupModerationService {
	s.users = users
	return s
}

// effectiveRole 计算调用者在会话中的有效管理角色。
// 普通群直接取 conversation_members.role；公共聊天室则按系统角色（站长 / 管理员）抬升。
func (s *GroupModerationService) effectiveRole(convID uint, m *model.ConversationMember) string {
	if m == nil {
		return ""
	}
	if m.Role == "owner" || m.Role == "admin" {
		return m.Role
	}
	if s.users == nil {
		return m.Role
	}
	conv, err := s.convs.ByID(convID)
	if err != nil || !store.IsPublicGroup(conv) {
		return m.Role
	}
	if r, err := s.users.RawRole(m.UserID); err == nil {
		if r == "owner" || r == "admin" {
			return r
		}
	}
	return m.Role
}

// memberOf 会话存在且调用者是成员；返回调用者成员行供角色判定。
func (s *GroupModerationService) memberOf(convID, userID uint) (*model.ConversationMember, error) {
	conv, err := s.convs.ByID(convID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, ErrGroupNotFound
	}
	m, err := s.convs.MemberOf(convID, userID)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, ErrGroupNotMember
	}
	return m, nil
}

func (s *GroupModerationService) requireOwner(convID, userID uint) (*model.Conversation, error) {
	conv, err := s.convs.ByID(convID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, ErrGroupNotFound
	}
	m, err := s.convs.MemberOf(convID, userID)
	if err != nil {
		return nil, err
	}
	if s.effectiveRole(convID, m) != "owner" {
		return nil, ErrGroupOwnerOnly
	}
	return conv, nil
}

func (s *GroupModerationService) requireManager(convID, userID uint) (*model.ConversationMember, error) {
	m, err := s.memberOf(convID, userID)
	if err != nil {
		return nil, err
	}
	if role := s.effectiveRole(convID, m); role != "owner" && role != "admin" {
		return nil, ErrGroupManagerOnly
	}
	return m, nil
}

func (s *GroupModerationService) targetMember(convID, userID uint) (*model.ConversationMember, error) {
	m, err := s.convs.MemberOf(convID, userID)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, ErrGroupTargetNotMember
	}
	return m, nil
}

func (s *GroupModerationService) ids(convID uint) ([]uint, error) {
	return s.convs.MemberUserIDs(convID)
}

// SetMuteAll 群全员禁言开关（群主 / 管理员）。返回变更后成员 ID，供 handler 广播。
func (s *GroupModerationService) SetMuteAll(convID, callerID uint, muted bool) ([]uint, error) {
	if _, err := s.requireManager(convID, callerID); err != nil {
		return nil, err
	}
	if err := s.convs.SetMuteAll(convID, muted); err != nil {
		return nil, err
	}
	return s.ids(convID)
}

// SetAvatar 修改群头像。owns 由 handler 注入（storage.Owns 属基础设施，不进 service）。
func (s *GroupModerationService) SetAvatar(convID, callerID uint, avatar string, owns func(string) bool) ([]uint, error) {
	conv, err := s.requireManagerConv(convID, callerID)
	if err != nil {
		return nil, err
	}
	if conv.Type != 2 {
		return nil, ErrGroupAvatarOnly
	}
	avatar = strings.TrimSpace(avatar)
	if avatar != "" && owns != nil && !owns(avatar) {
		return nil, ErrGroupAvatarURL
	}
	if err := s.convs.SetAvatar(convID, avatar); err != nil {
		return nil, err
	}
	return s.ids(convID)
}

// requireManagerConv 与 requireManager 相同，但额外返回会话行供群类型校验。
func (s *GroupModerationService) requireManagerConv(convID, userID uint) (*model.Conversation, error) {
	conv, err := s.convs.ByID(convID)
	if err != nil {
		return nil, err
	}
	if conv == nil {
		return nil, ErrGroupNotFound
	}
	m, err := s.convs.MemberOf(convID, userID)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, ErrGroupNotMember
	}
	if role := s.effectiveRole(convID, m); role != "owner" && role != "admin" {
		return nil, ErrGroupManagerOnly
	}
	return conv, nil
}

// Rename 群主改群名。
func (s *GroupModerationService) Rename(convID, callerID uint, rawName string) ([]uint, error) {
	if _, err := s.requireOwner(convID, callerID); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(rawName)
	if n := len([]rune(name)); n < 1 || n > 30 {
		return nil, ErrGroupName
	}
	if err := s.convs.Rename(convID, name); err != nil {
		return nil, err
	}
	return s.ids(convID)
}

// SetAnnouncement 群主设置 / 撤销公告。
func (s *GroupModerationService) SetAnnouncement(convID, callerID uint, rawContent string) ([]uint, error) {
	conv, err := s.requireOwner(convID, callerID)
	if err != nil {
		return nil, err
	}
	if conv.Type != 2 {
		return nil, ErrGroupAnnouncementOnly
	}
	content := strings.TrimSpace(rawContent)
	if len([]rune(content)) > 500 {
		return nil, ErrGroupAnnouncementLong
	}
	if err := s.convs.SetAnnouncement(convID, callerID, content); err != nil {
		return nil, err
	}
	return s.ids(convID)
}

// Kick 群主 / 管理员移出成员。返回剩余成员 ID（handler 会补上被踢用户）。
func (s *GroupModerationService) Kick(convID, callerID, targetID uint) ([]uint, error) {
	caller, err := s.requireManager(convID, callerID)
	if err != nil {
		return nil, err
	}
	if targetID == callerID {
		return nil, ErrGroupSelfKick
	}
	target, err := s.targetMember(convID, targetID)
	if err != nil {
		return nil, err
	}
	if target.Role == "owner" {
		return nil, ErrGroupKickOwner
	}
	if caller.Role == "admin" && target.Role == "admin" {
		return nil, ErrGroupAdminPeer
	}
	// store 实现支持事务时同事务移除成员与收件箱；测试/最小实现走两步。
	if r, ok := s.convs.(interface {
		RemoveMemberWithInbox(convID, userID uint) error
	}); ok {
		if err := r.RemoveMemberWithInbox(convID, targetID); err != nil {
			return nil, err
		}
	} else {
		if err := s.convs.RemoveMember(convID, targetID); err != nil {
			return nil, err
		}
		if err := s.inbox.RemoveInbox(targetID, convID); err != nil {
			return nil, err
		}
	}
	return s.ids(convID)
}

// SetAdmin 群主设置 / 取消管理员。
func (s *GroupModerationService) SetAdmin(convID, callerID, targetID uint, admin bool) ([]uint, error) {
	conv, err := s.requireOwner(convID, callerID)
	if err != nil {
		return nil, err
	}
	if store.IsPublicGroup(conv) {
		return nil, ErrGroupPublicRoomRole
	}
	if targetID == callerID {
		return nil, ErrGroupSelfRole
	}
	target, err := s.targetMember(convID, targetID)
	if err != nil {
		return nil, err
	}
	if target.Role == "owner" {
		return nil, ErrGroupRoleOwner
	}
	role := "member"
	if admin {
		role = "admin"
	}
	if err := s.convs.SetMemberRole(convID, targetID, role); err != nil {
		return nil, err
	}
	return s.ids(convID)
}

// Mute 禁言成员。minutes=0 解除禁言，now 由 handler 注入保证可测。
func (s *GroupModerationService) Mute(convID, callerID, targetID uint, minutes int, now time.Time) (*time.Time, []uint, error) {
	caller, err := s.requireManager(convID, callerID)
	if err != nil {
		return nil, nil, err
	}
	if targetID == callerID {
		return nil, nil, ErrGroupSelfMute
	}
	if minutes < 0 || minutes > 43200 {
		return nil, nil, ErrGroupMuteMinutes
	}
	target, err := s.targetMember(convID, targetID)
	if err != nil {
		return nil, nil, err
	}
	if target.Role == "owner" {
		return nil, nil, ErrGroupMuteOwner
	}
	if caller.Role == "admin" && target.Role == "admin" {
		return nil, nil, ErrGroupMuteAdminPeer
	}
	var until *time.Time
	if minutes > 0 {
		t := now.Add(time.Duration(minutes) * time.Minute)
		until = &t
	}
	if err := s.convs.SetMute(convID, targetID, until); err != nil {
		return nil, nil, err
	}
	ids, err := s.ids(convID)
	return until, ids, err
}

// Transfer 转让群主。
func (s *GroupModerationService) Transfer(convID, callerID, targetID uint) ([]uint, error) {
	if _, err := s.requireOwner(convID, callerID); err != nil {
		return nil, err
	}
	if targetID == callerID {
		return nil, ErrGroupTransferSelf
	}
	if _, err := s.targetMember(convID, targetID); err != nil {
		return nil, err
	}
	if err := s.convs.SetOwner(convID, targetID, callerID); err != nil {
		return nil, err
	}
	return s.ids(convID)
}
