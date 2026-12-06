// Package service 的好友关系业务规则：申请发起/处理的冲突判定、拒绝记录复活方向、
// 双人记录收编与列表空数组兜底。handler 只做参数解析与状态码映射，不再直连 FriendStore。
package service

import (
	"errors"
	"log/slog"

	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// isDuplicateFriend 唯一索引冲突判定。GORM 方言可能返回 ErrDuplicatedKey 或
// 包装后的错误，统一用 errors.Is 识别；测试假仓储也可直接返回该哨兵。
func isDuplicateFriend(err error) bool { return errors.Is(err, gorm.ErrDuplicatedKey) }

// 好友域哨兵错误（handler 映射 HTTP 状态码）。
var (
	ErrFriendUserNotFound = errors.New("用户不存在")
	ErrFriendSelf         = errors.New("不能添加自己为好友")
	ErrFriendBlocked      = errors.New("无法向对方发送好友申请")
	ErrFriendConflict     = errors.New("对方已是好友或申请中")
	ErrFriendRequestGone  = errors.New("申请不存在或已处理")
	ErrFriendSelfDelete   = errors.New("不能删除自己")
)

// friendRepo 消费方定义的窄接口（由 store.FriendStore 实现），单测可用假仓储。
type friendRepo interface {
	AcceptedByUser(userID uint) ([]model.FriendItemView, error)
	PendingToUser(userID uint) ([]model.FriendRequestView, error)
	PendingFromUser(userID uint) ([]model.FriendOutgoingView, error)
	PendingBetween(a, b uint, status int8) ([]model.Friend, error)
	ByID(id uint) (*model.Friend, error)
	Create(f *model.Friend) error
	Save(f *model.Friend) error
	EnsureAccepted(userID, friendID uint) error
	ClosePendingBetween(a, b, keepID uint) error
	DeleteBetween(a, b uint) error
}

// friendUserRepo 按用户名查目标用户（由 store.UserStore 实现）。
type friendUserRepo interface {
	ByUsername(username string) (*model.User, error)
}

// friendBlockRepo 双向拉黑查询（由 store.ModerationStore 实现，可为 nil）。
type friendBlockRepo interface {
	BlockedEither(a, b uint) (bool, error)
}

// FriendService 好友业务规则唯一归属。
type FriendService struct {
	friends friendRepo
	users   friendUserRepo
	blocks  friendBlockRepo
}

func NewFriendService(friends friendRepo, users friendUserRepo, blocks friendBlockRepo) *FriendService {
	return &FriendService{friends: friends, users: users, blocks: blocks}
}

// List 我的好友，结果保证非 nil（空数组而非 null）。
func (s *FriendService) List(meID uint) ([]model.FriendItemView, error) {
	rows, err := s.friends.AcceptedByUser(meID)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []model.FriendItemView{}
	}
	return rows, nil
}

// Requests 收到的好友申请，结果保证非 nil。
func (s *FriendService) Requests(meID uint) ([]model.FriendRequestView, error) {
	rows, err := s.friends.PendingToUser(meID)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []model.FriendRequestView{}
	}
	return rows, nil
}

// Outgoing 我发出的、待处理的好友申请，结果保证非 nil。
func (s *FriendService) Outgoing(meID uint) ([]model.FriendOutgoingView, error) {
	rows, err := s.friends.PendingFromUser(meID)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []model.FriendOutgoingView{}
	}
	return rows, nil
}

// Withdraw 撤回我发出的待处理申请：本记录 0→2（已拒绝）。
// 之后可再次 Apply（会复活本方向 status=2 的记录）。非本人或已处理 → 哨兵。
func (s *FriendService) Withdraw(meID, requestID uint) error {
	f, err := s.friends.ByID(requestID)
	if err != nil {
		return err
	}
	if f == nil || f.UserID != meID || f.Status != 0 {
		return ErrFriendRequestGone
	}
	f.Status = 2
	return s.friends.Save(f)
}

// Apply 发好友申请；拒绝后可重新申请（复活本方向原记录）。
// 返回目标用户 ID 供 handler 记日志。
func (s *FriendService) Apply(meID uint, toUsername string) (uint, error) {
	target, err := s.users.ByUsername(toUsername)
	if err != nil {
		return 0, err
	}
	if target == nil {
		return 0, ErrFriendUserNotFound
	}
	if target.ID == meID {
		return 0, ErrFriendSelf
	}
	if s.blocks != nil {
		blocked, err := s.blocks.BlockedEither(meID, target.ID)
		if err != nil {
			return 0, err
		}
		if blocked {
			return 0, ErrFriendBlocked
		}
	}

	// 已有待申请 / 已通过：拒绝重复（两个方向都查）。
	// 本方向已存在待处理申请时幂等成功（重复点击/重试不报 409）；
	// 反方向待处理（对方申请我，应去「同意」）与已是好友仍按冲突返回。
	for _, status := range []int8{0, 1} {
		rows, err := s.friends.PendingBetween(meID, target.ID, status)
		if err != nil {
			return 0, err
		}
		if len(rows) == 0 {
			continue
		}
		if status == 0 {
			for i := range rows {
				if rows[i].UserID == meID {
					return target.ID, nil
				}
			}
		}
		return 0, ErrFriendConflict
	}

	// 曾被拒绝：只复活 UserID==me 的那条（「我→对方」方向）。
	// PendingBetween 双向匹配且无排序：反向残留（对方曾申请我、被我拒绝）若复活，
	// 会按 friend_id=me 落进我自己的申请列表，对方却收不到任何请求。
	rejected, err := s.friends.PendingBetween(meID, target.ID, 2)
	if err != nil {
		return 0, err
	}
	for i := range rejected {
		if rejected[i].UserID != meID {
			continue
		}
		rejected[i].Status = 0
		if err := s.friends.Save(&rejected[i]); err != nil {
			return 0, err
		}
		return target.ID, nil
	}

	f := &model.Friend{UserID: meID, FriendID: target.ID, Status: 0}
	if err := s.friends.Create(f); err != nil {
		// 唯一索引 (user_id, friend_id) 挡住并发重复申请：按「已是好友或申请中」
		// 返回，而不是 500。与 store 实现细节隔离，handler 不依赖 gorm。
		if isDuplicateFriend(err) {
			return 0, ErrFriendConflict
		}
		return 0, err
	}
	return target.ID, nil
}

// Handle 同意 / 拒绝收到的申请，返回申请人 ID 供 handler 失效广播受众缓存。
func (s *FriendService) Handle(meID, requestID uint, accept bool) (uint, error) {
	f, err := s.friends.ByID(requestID)
	if err != nil {
		return 0, err
	}
	if f == nil || f.FriendID != meID || f.Status != 0 {
		return 0, ErrFriendRequestGone
	}

	if !accept {
		f.Status = 2
		if err := s.friends.Save(f); err != nil {
			return 0, err
		}
		return f.UserID, nil
	}

	// 同意：本记录 0→1，补一条反向记录（upsert 收编互发申请的反向行）。
	f.Status = 1
	if err := s.friends.Save(f); err != nil {
		return 0, err
	}
	if err := s.friends.EnsureAccepted(meID, f.UserID); err != nil {
		return 0, err
	}
	// 收尾：把这对之间其它待处理记录置为已拒绝。两人互发过申请时会留下
	// 第二条 status=0，不清掉的话对方会一直看到「好友申请」，同时又已是好友。
	// 清理失败不阻断主流程（关系已生效），但必须留痕。
	if err := s.friends.ClosePendingBetween(f.UserID, meID, f.ID); err != nil {
		slog.Warn("friend pending cleanup failed", "a", f.UserID, "b", meID, "err", err.Error())
	}
	return f.UserID, nil
}

// Remove 删除好友（双向删除 status=1 记录，单聊保留）。
func (s *FriendService) Remove(meID, friendID uint) error {
	if friendID == meID {
		return ErrFriendSelfDelete
	}
	return s.friends.DeleteBetween(meID, friendID)
}
