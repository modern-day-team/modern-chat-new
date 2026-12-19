package service

import (
	"errors"
	"testing"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// 会话生命周期业务规则单测：用假仓储覆盖单聊准入、建群校验、邀请有效性、
// 退群约束与收件箱预览规则，不连数据库。

type fakeConvStore struct {
	byID          map[uint]*model.Conversation
	members       map[uint]map[uint]*model.ConversationMember
	invites       map[string]*model.ConversationInvite
	created       []*model.Conversation
	addedMembers  [][]model.ConversationMember
	removed       [][2]uint
	memberIDs     []uint
	latestID      uint64
	latestAt      time.Time
	ensureConv    *model.Conversation
	ensureCreated bool
}

func newFakeConvStore() *fakeConvStore {
	return &fakeConvStore{
		byID:    map[uint]*model.Conversation{},
		members: map[uint]map[uint]*model.ConversationMember{},
		invites: map[string]*model.ConversationInvite{},
	}
}

func (f *fakeConvStore) Create(c *model.Conversation) error {
	c.ID = 100
	f.created = append(f.created, c)
	return nil
}
func (f *fakeConvStore) ByID(id uint) (*model.Conversation, error) { return f.byID[id], nil }
func (f *fakeConvStore) MemberOf(convID, userID uint) (*model.ConversationMember, error) {
	if set := f.members[convID]; set != nil {
		return set[userID], nil
	}
	return nil, nil
}
func (f *fakeConvStore) AddMembers(rows []model.ConversationMember) error {
	f.addedMembers = append(f.addedMembers, rows)
	return nil
}
func (f *fakeConvStore) RemoveMember(convID, userID uint) error {
	f.removed = append(f.removed, [2]uint{convID, userID})
	return nil
}
func (f *fakeConvStore) EnsureSingle(_, _ uint) (*model.Conversation, bool, error) {
	conv := f.ensureConv
	if conv == nil {
		conv = &model.Conversation{ID: 1, Type: 1}
	}
	return conv, f.ensureCreated, nil
}
func (f *fakeConvStore) LatestVisibleMessage(uint) (uint64, time.Time, error) {
	return f.latestID, f.latestAt, nil
}
func (f *fakeConvStore) InviteByToken(token string) (*model.ConversationInvite, error) {
	return f.invites[token], nil
}
func (f *fakeConvStore) MemberUserIDs(uint) ([]uint, error) { return f.memberIDs, nil }

type fakeConvUsers struct{ byID map[uint]*model.User }

func (f *fakeConvUsers) ByID(id uint) (*model.User, error) { return f.byID[id], nil }

type fakeConvFriends struct{ accepted bool }

func (f *fakeConvFriends) PendingBetween(_, _ uint, _ int8) ([]model.Friend, error) {
	if f.accepted {
		return []model.Friend{{ID: 1}}, nil
	}
	return nil, nil
}

type fakeConvBlocks struct{ blocked bool }

func (f *fakeConvBlocks) BlockedEither(_, _ uint) (bool, error) { return f.blocked, nil }

type fakeConvMessages struct {
	upserted []model.UserConversation
	removed  [][2]uint
}

func (f *fakeConvMessages) UpsertInbox(rows []model.UserConversation) error {
	f.upserted = append(f.upserted, rows...)
	return nil
}
func (f *fakeConvMessages) RemoveInbox(userID, convID uint) error {
	f.removed = append(f.removed, [2]uint{userID, convID})
	return nil
}

func TestConvCreateSingleValidation(t *testing.T) {
	convs := newFakeConvStore()
	users := &fakeConvUsers{byID: map[uint]*model.User{2: {ID: 2}}}
	friends := &fakeConvFriends{accepted: true}
	svc := NewConversationService(convs, users, friends, nil, &fakeConvMessages{})

	if _, _, _, err := svc.CreateSingle(1, 1); !errors.Is(err, ErrConvSelfChat) {
		t.Fatalf("self should map to ErrConvSelfChat, got %v", err)
	}
	if _, _, _, err := svc.CreateSingle(1, 3); !errors.Is(err, ErrConvUserNotFound) {
		t.Fatalf("missing user should map to ErrConvUserNotFound, got %v", err)
	}
	noFriend := NewConversationService(convs, users, &fakeConvFriends{}, nil, &fakeConvMessages{})
	if _, _, _, err := noFriend.CreateSingle(1, 2); !errors.Is(err, ErrConvNotFriend) {
		t.Fatalf("non-friend should map to ErrConvNotFriend, got %v", err)
	}
	blocked := NewConversationService(convs, users, friends, &fakeConvBlocks{blocked: true}, &fakeConvMessages{})
	if _, _, _, err := blocked.CreateSingle(1, 2); !errors.Is(err, ErrConvBlocked) {
		t.Fatalf("blocked should map to ErrConvBlocked, got %v", err)
	}

	conv, created, target, err := svc.CreateSingle(1, 2)
	if err != nil || conv == nil || target.ID != 2 {
		t.Fatalf("valid single should succeed: %v %+v", err, conv)
	}
	if created {
		t.Fatal("EnsureSingle default created=false should be preserved")
	}
}

func TestConvCreateGroupValidation(t *testing.T) {
	convs := newFakeConvStore()
	msgs := &fakeConvMessages{}
	svc := NewConversationService(convs, &fakeConvUsers{}, &fakeConvFriends{}, nil, msgs)

	for _, name := range []string{"", "   ", "1234567890123456789012345678901"} {
		if _, err := svc.CreateGroup(1, name); !errors.Is(err, ErrConvGroupName) {
			t.Fatalf("invalid name %q should map to ErrConvGroupName, got %v", name, err)
		}
	}

	conv, err := svc.CreateGroup(1, "  测试群  ")
	if err != nil || conv == nil {
		t.Fatalf("create group failed: %v", err)
	}
	if len(convs.created) != 1 || *convs.created[0].Name != "测试群" {
		t.Fatalf("name should be trimmed: %#v", convs.created)
	}
	if len(convs.addedMembers) != 1 || convs.addedMembers[0][0].Role != "owner" {
		t.Fatalf("creator should be owner: %#v", convs.addedMembers)
	}
	if len(msgs.upserted) != 1 || msgs.upserted[0].UserID != 1 {
		t.Fatalf("inbox not initialised: %#v", msgs.upserted)
	}
}

func TestConvValidateInvite(t *testing.T) {
	convs := newFakeConvStore()
	svc := NewConversationService(convs, &fakeConvUsers{}, &fakeConvFriends{}, nil, &fakeConvMessages{})

	if _, err := svc.ValidateInvite("short"); !errors.Is(err, ErrConvInviteNotFound) {
		t.Fatalf("bad length should map to ErrConvInviteNotFound, got %v", err)
	}
	if _, err := svc.ValidateInvite("12345678901234567890123456789012"); !errors.Is(err, ErrConvInviteNotFound) {
		t.Fatalf("missing invite should map to ErrConvInviteNotFound, got %v", err)
	}

	expired := time.Now().Add(-time.Hour)
	convs.invites["12345678901234567890123456789012"] = &model.ConversationInvite{
		Token: "12345678901234567890123456789012", ExpiresAt: &expired,
	}
	if _, err := svc.ValidateInvite("12345678901234567890123456789012"); !errors.Is(err, ErrConvInviteExpired) {
		t.Fatalf("expired invite should map to ErrConvInviteExpired, got %v", err)
	}

	convs.invites["12345678901234567890123456789012"] = &model.ConversationInvite{
		Token: "12345678901234567890123456789012",
	}
	inv, err := svc.ValidateInvite("12345678901234567890123456789012")
	if err != nil || inv == nil {
		t.Fatalf("permanent invite should be valid: %v", err)
	}
}

func TestConvLeaveValidation(t *testing.T) {
	convs := newFakeConvStore()
	msgs := &fakeConvMessages{}
	svc := NewConversationService(convs, &fakeConvUsers{}, &fakeConvFriends{}, nil, msgs)
	convs.memberIDs = []uint{3, 4}
	convs.byID[1] = &model.Conversation{ID: 1, Type: 2}

	if _, err := svc.Leave(1, 1); !errors.Is(err, ErrConvNotFound) {
		t.Fatalf("non-member should map to ErrConvNotFound, got %v", err)
	}
	convs.members[1] = map[uint]*model.ConversationMember{
		1: {ConversationID: 1, UserID: 1, Role: "owner"},
	}
	if _, err := svc.Leave(1, 1); !errors.Is(err, ErrConvOwnerCannotLeave) {
		t.Fatalf("owner should map to ErrConvOwnerCannotLeave, got %v", err)
	}

	convs.members[1][2] = &model.ConversationMember{ConversationID: 1, UserID: 2, Role: "member"}
	ids, err := svc.Leave(1, 2)
	if err != nil || len(ids) != 2 || ids[0] != 3 {
		t.Fatalf("leave should return remaining members: %v %v", ids, err)
	}
	if len(convs.removed) != 1 || convs.removed[0] != [2]uint{1, 2} {
		t.Fatalf("member not removed: %v", convs.removed)
	}
	if len(msgs.removed) != 1 || msgs.removed[0] != [2]uint{2, 1} {
		t.Fatalf("inbox not removed: %v", msgs.removed)
	}

	// 单聊与系统会话不允许退出（单聊退出会让 direct_key 永久占用无法重建）。
	convs.byID[2] = &model.Conversation{ID: 2, Type: 1}
	convs.members[2] = map[uint]*model.ConversationMember{
		2: {ConversationID: 2, UserID: 2, Role: "member"},
	}
	if _, err := svc.Leave(2, 2); !errors.Is(err, ErrConvLeaveForbidden) {
		t.Fatalf("single conversation leave should map to ErrConvLeaveForbidden, got %v", err)
	}
	convs.byID[3] = &model.Conversation{ID: 3, Type: 3}
	convs.members[3] = map[uint]*model.ConversationMember{
		2: {ConversationID: 3, UserID: 2, Role: "member"},
	}
	if _, err := svc.Leave(3, 2); !errors.Is(err, ErrConvLeaveForbidden) {
		t.Fatalf("system conversation leave should map to ErrConvLeaveForbidden, got %v", err)
	}
}

func TestConvInitInboxesPreview(t *testing.T) {
	convs := newFakeConvStore()
	convs.latestID = 42
	convs.latestAt = time.Unix(1700000000, 0)
	msgs := &fakeConvMessages{}
	svc := NewConversationService(convs, &fakeConvUsers{}, &fakeConvFriends{}, nil, msgs)

	if err := svc.InitInboxes(1, 2, 3); err != nil {
		t.Fatal(err)
	}
	if len(msgs.upserted) != 2 {
		t.Fatalf("two inbox rows expected: %#v", msgs.upserted)
	}
	for _, row := range msgs.upserted {
		if row.LastMessageID == nil || *row.LastMessageID != 42 || row.LastReadMessageID != 42 {
			t.Fatalf("latest preview and read cursor should be set: %#v", row)
		}
	}
}
