package service

import (
	"errors"
	"testing"

	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// 好友业务规则单测：用假仓储覆盖冲突判定、拒绝记录复活方向、双人记录收编、
// 空数组兜底与哨兵错误映射，不连数据库。

type fakeFriendRepo struct {
	accepted  []model.FriendItemView
	requests  []model.FriendRequestView
	outgoing  []model.FriendOutgoingView
	byID      map[uint]*model.Friend
	pending   map[int8][]model.Friend
	created   []*model.Friend
	saved     []*model.Friend
	acceptedA []uint // EnsureAccepted(a, b) 的 a
	acceptedB []uint
	closed    []uint // ClosePendingBetween 的 keepID
	deleted   [][2]uint
	createErr error
	saveErr   error
}

func newFakeFriendRepo() *fakeFriendRepo {
	return &fakeFriendRepo{byID: map[uint]*model.Friend{}, pending: map[int8][]model.Friend{}}
}

func (f *fakeFriendRepo) AcceptedByUser(uint) ([]model.FriendItemView, error) { return f.accepted, nil }
func (f *fakeFriendRepo) PendingFromUser(uint) ([]model.FriendOutgoingView, error) {
	return f.outgoing, nil
}
func (f *fakeFriendRepo) PendingToUser(uint) ([]model.FriendRequestView, error) {
	return f.requests, nil
}
func (f *fakeFriendRepo) PendingBetween(_, _ uint, status int8) ([]model.Friend, error) {
	return f.pending[status], nil
}
func (f *fakeFriendRepo) ByID(id uint) (*model.Friend, error) { return f.byID[id], nil }
func (f *fakeFriendRepo) Create(row *model.Friend) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.created = append(f.created, row)
	return nil
}
func (f *fakeFriendRepo) Save(row *model.Friend) error {
	if f.saveErr != nil {
		return f.saveErr
	}
	f.saved = append(f.saved, row)
	return nil
}
func (f *fakeFriendRepo) EnsureAccepted(a, b uint) error {
	f.acceptedA = append(f.acceptedA, a)
	f.acceptedB = append(f.acceptedB, b)
	return nil
}
func (f *fakeFriendRepo) ClosePendingBetween(_, _, keepID uint) error {
	f.closed = append(f.closed, keepID)
	return nil
}
func (f *fakeFriendRepo) DeleteBetween(a, b uint) error {
	f.deleted = append(f.deleted, [2]uint{a, b})
	return nil
}

type fakeFriendUsers struct {
	byName map[string]*model.User
}

func (f *fakeFriendUsers) ByUsername(name string) (*model.User, error) { return f.byName[name], nil }

type fakeFriendBlocks struct {
	blocked bool
	err     error
}

func (f *fakeFriendBlocks) BlockedEither(_, _ uint) (bool, error) { return f.blocked, f.err }

func TestFriendListNormalization(t *testing.T) {
	svc := NewFriendService(newFakeFriendRepo(), &fakeFriendUsers{}, nil)
	rows, err := svc.List(1)
	if err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("nil list should normalize to empty slice: %#v %v", rows, err)
	}
	reqs, err := svc.Requests(1)
	if err != nil || reqs == nil || len(reqs) != 0 {
		t.Fatalf("nil requests should normalize to empty slice: %#v %v", reqs, err)
	}
}

func TestFriendApplyValidation(t *testing.T) {
	users := &fakeFriendUsers{byName: map[string]*model.User{
		"self":   {ID: 1},
		"target": {ID: 2},
	}}
	svc := NewFriendService(newFakeFriendRepo(), users, nil)

	if _, err := svc.Apply(1, "missing"); !errors.Is(err, ErrFriendUserNotFound) {
		t.Fatalf("missing user should map to ErrFriendUserNotFound, got %v", err)
	}
	if _, err := svc.Apply(1, "self"); !errors.Is(err, ErrFriendSelf) {
		t.Fatalf("self should map to ErrFriendSelf, got %v", err)
	}

	blocked := NewFriendService(newFakeFriendRepo(), users, &fakeFriendBlocks{blocked: true})
	if _, err := blocked.Apply(1, "target"); !errors.Is(err, ErrFriendBlocked) {
		t.Fatalf("blocked pair should map to ErrFriendBlocked, got %v", err)
	}
}

func TestFriendApplyConflictAndRevive(t *testing.T) {
	users := &fakeFriendUsers{byName: map[string]*model.User{"target": {ID: 2}}}
	repo := newFakeFriendRepo()
	svc := NewFriendService(repo, users, nil)

	// 待申请 / 已通过都拒绝重复
	repo.pending[0] = []model.Friend{{ID: 10, UserID: 2, FriendID: 1}}
	if _, err := svc.Apply(1, "target"); !errors.Is(err, ErrFriendConflict) {
		t.Fatalf("pending should map to ErrFriendConflict, got %v", err)
	}
	repo.pending[0] = nil
	repo.pending[1] = []model.Friend{{ID: 10, UserID: 1, FriendID: 2}}
	if _, err := svc.Apply(1, "target"); !errors.Is(err, ErrFriendConflict) {
		t.Fatalf("accepted should map to ErrFriendConflict, got %v", err)
	}
	repo.pending[1] = nil

	// 反方向被拒绝的记录不能复活（否则落进申请人的自己列表）
	repo.pending[2] = []model.Friend{{ID: 11, UserID: 2, FriendID: 1, Status: 2}}
	if _, err := svc.Apply(1, "target"); err != nil {
		t.Fatalf("reverse rejected row should fall through to create: %v", err)
	}
	if len(repo.saved) != 0 {
		t.Fatalf("reverse rejected row must not be revived: %#v", repo.saved)
	}
	if len(repo.created) != 1 || repo.created[0].UserID != 1 || repo.created[0].FriendID != 2 {
		t.Fatalf("should create a fresh request: %#v", repo.created)
	}

	// 本方向被拒绝的记录复活为待申请
	repo.created = nil
	repo.pending[2] = []model.Friend{{ID: 12, UserID: 1, FriendID: 2, Status: 2}}
	if _, err := svc.Apply(1, "target"); err != nil {
		t.Fatal(err)
	}
	if len(repo.saved) != 1 || repo.saved[0].ID != 12 || repo.saved[0].Status != 0 {
		t.Fatalf("own rejected row should be revived to status 0: %#v", repo.saved)
	}
	if len(repo.created) != 0 {
		t.Fatalf("revived row should not create a duplicate: %#v", repo.created)
	}
}

// 本方向已有待处理申请时，重复 Apply 幂等成功且不新建记录。
func TestFriendApplyIdempotent(t *testing.T) {
	users := &fakeFriendUsers{byName: map[string]*model.User{"target": {ID: 2}}}
	repo := newFakeFriendRepo()
	svc := NewFriendService(repo, users, nil)

	repo.pending[0] = []model.Friend{{ID: 10, UserID: 1, FriendID: 2}}
	if _, err := svc.Apply(1, "target"); err != nil {
		t.Fatalf("own pending should be idempotent success, got %v", err)
	}
	if len(repo.created) != 0 {
		t.Fatalf("idempotent apply must not create a new row: %#v", repo.created)
	}
}

// Outgoing 透出我发出的待处理申请；Withdraw 置为已拒绝，非本人/已处理返回哨兵。
func TestFriendOutgoingAndWithdraw(t *testing.T) {
	repo := newFakeFriendRepo()
	repo.outgoing = []model.FriendOutgoingView{{ID: 5, To: model.UserBrief{ID: 2}}}
	repo.byID[5] = &model.Friend{ID: 5, UserID: 1, FriendID: 2, Status: 0}
	svc := NewFriendService(repo, &fakeFriendUsers{byName: map[string]*model.User{}}, nil)

	out, err := svc.Outgoing(1)
	if err != nil {
		t.Fatalf("outgoing err: %v", err)
	}
	if len(out) != 1 || out[0].ID != 5 || out[0].To.ID != 2 {
		t.Fatalf("unexpected outgoing: %#v", out)
	}

	if err := svc.Withdraw(1, 5); err != nil {
		t.Fatalf("withdraw own pending: %v", err)
	}
	if len(repo.saved) != 1 || repo.saved[0].Status != 2 {
		t.Fatalf("withdraw should set status 2: %#v", repo.saved)
	}

	// 已处理（status=2）后再撤回应为哨兵
	if err := svc.Withdraw(1, 5); !errors.Is(err, ErrFriendRequestGone) {
		t.Fatalf("withdraw handled request: %v", err)
	}
	// 非本人撤回应为哨兵
	repo.byID[6] = &model.Friend{ID: 6, UserID: 1, FriendID: 3, Status: 0}
	if err := svc.Withdraw(2, 6); !errors.Is(err, ErrFriendRequestGone) {
		t.Fatalf("withdraw by non-owner: %v", err)
	}
}

func TestFriendApplyDuplicateKey(t *testing.T) {
	repo := newFakeFriendRepo()
	repo.createErr = gorm.ErrDuplicatedKey
	svc := NewFriendService(repo, &fakeFriendUsers{byName: map[string]*model.User{"target": {ID: 2}}}, nil)
	if _, err := svc.Apply(1, "target"); !errors.Is(err, ErrFriendConflict) {
		t.Fatalf("duplicate key should map to ErrFriendConflict, got %v", err)
	}
}

func TestFriendHandleRejectAndAccept(t *testing.T) {
	repo := newFakeFriendRepo()
	svc := NewFriendService(repo, &fakeFriendUsers{}, nil)

	// 不存在 / 不是发给我的 / 已处理：统一 ErrFriendRequestGone
	repo.byID[1] = &model.Friend{ID: 1, UserID: 2, FriendID: 3, Status: 0}
	if _, err := svc.Handle(1, 1, true); !errors.Is(err, ErrFriendRequestGone) {
		t.Fatalf("not addressed to me should map to ErrFriendRequestGone, got %v", err)
	}
	repo.byID[1] = &model.Friend{ID: 1, UserID: 2, FriendID: 1, Status: 1}
	if _, err := svc.Handle(1, 1, true); !errors.Is(err, ErrFriendRequestGone) {
		t.Fatalf("already handled should map to ErrFriendRequestGone, got %v", err)
	}

	// 拒绝：仅置 status=2，不收编反向
	repo.byID[2] = &model.Friend{ID: 2, UserID: 2, FriendID: 1, Status: 0}
	applicant, err := svc.Handle(1, 2, false)
	if err != nil || applicant != 2 {
		t.Fatalf("reject should return applicant id: %d %v", applicant, err)
	}
	if len(repo.saved) != 1 || repo.saved[0].Status != 2 {
		t.Fatalf("rejected row should have status 2: %#v", repo.saved)
	}
	if len(repo.acceptedA) != 0 {
		t.Fatal("reject should not ensure accepted")
	}

	// 同意：本记录 0→1 + 反向收编 + 清理其它待处理
	repo.byID[3] = &model.Friend{ID: 3, UserID: 2, FriendID: 1, Status: 0}
	applicant, err = svc.Handle(1, 3, true)
	if err != nil || applicant != 2 {
		t.Fatalf("accept should return applicant id: %d %v", applicant, err)
	}
	if len(repo.acceptedA) != 1 || repo.acceptedA[0] != 1 || repo.acceptedB[0] != 2 {
		t.Fatalf("reverse row not ensured: %v %v", repo.acceptedA, repo.acceptedB)
	}
	if len(repo.closed) != 1 || repo.closed[0] != 3 {
		t.Fatalf("pending cleanup not called with keepID: %v", repo.closed)
	}
}

func TestFriendRemoveValidation(t *testing.T) {
	repo := newFakeFriendRepo()
	svc := NewFriendService(repo, &fakeFriendUsers{}, nil)
	if err := svc.Remove(1, 1); !errors.Is(err, ErrFriendSelfDelete) {
		t.Fatalf("self delete should map to ErrFriendSelfDelete, got %v", err)
	}
	if err := svc.Remove(1, 2); err != nil {
		t.Fatal(err)
	}
	if len(repo.deleted) != 1 || repo.deleted[0] != [2]uint{1, 2} {
		t.Fatalf("delete not delegated: %v", repo.deleted)
	}
}
