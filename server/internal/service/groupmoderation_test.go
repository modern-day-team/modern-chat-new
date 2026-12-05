package service

import (
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

type fakeGroupConv struct {
	convs    map[uint]*model.Conversation
	members  map[uint]map[uint]*model.ConversationMember
	removed  []uint
	roles    []string
	mutes    []*time.Time
	muteAll  []bool
	renames  []string
	avatars  []string
	announce []string
}

func newFakeGroupConv() *fakeGroupConv {
	return &fakeGroupConv{
		convs:   map[uint]*model.Conversation{},
		members: map[uint]map[uint]*model.ConversationMember{},
	}
}

func (f *fakeGroupConv) group(id uint) *model.Conversation {
	c := &model.Conversation{ID: id, Type: 2}
	f.convs[id] = c
	return c
}

func (f *fakeGroupConv) add(convID, userID uint, role string) {
	if f.members[convID] == nil {
		f.members[convID] = map[uint]*model.ConversationMember{}
	}
	f.members[convID][userID] = &model.ConversationMember{
		ConversationID: convID, UserID: userID, Role: role,
	}
}

func (f *fakeGroupConv) ByID(id uint) (*model.Conversation, error) { return f.convs[id], nil }

func (f *fakeGroupConv) MemberOf(convID, userID uint) (*model.ConversationMember, error) {
	return f.members[convID][userID], nil
}

func (f *fakeGroupConv) MemberUserIDs(convID uint) ([]uint, error) {
	ids := make([]uint, 0, len(f.members[convID]))
	for id := range f.members[convID] {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids, nil
}

func (f *fakeGroupConv) RemoveMember(convID, userID uint) error {
	f.removed = append(f.removed, userID)
	delete(f.members[convID], userID)
	return nil
}

func (f *fakeGroupConv) SetMemberRole(convID, userID uint, role string) error {
	f.roles = append(f.roles, role)
	f.members[convID][userID].Role = role
	return nil
}

func (f *fakeGroupConv) SetOwner(convID, newOwnerID, oldOwnerID uint) error {
	f.members[convID][newOwnerID].Role = "owner"
	f.members[convID][oldOwnerID].Role = "member"
	id := newOwnerID
	f.convs[convID].OwnerID = &id
	return nil
}

func (f *fakeGroupConv) SetMute(convID, userID uint, until *time.Time) error {
	f.mutes = append(f.mutes, until)
	f.members[convID][userID].MuteUntil = until
	return nil
}

func (f *fakeGroupConv) SetMuteAll(convID uint, muted bool) error {
	f.muteAll = append(f.muteAll, muted)
	f.convs[convID].MuteAll = muted
	return nil
}

func (f *fakeGroupConv) Rename(convID uint, name string) error {
	f.renames = append(f.renames, name)
	return nil
}

func (f *fakeGroupConv) SetAvatar(convID uint, avatar string) error {
	f.avatars = append(f.avatars, avatar)
	return nil
}

func (f *fakeGroupConv) SetAnnouncement(convID, byUserID uint, content string) error {
	f.announce = append(f.announce, content)
	return nil
}

type fakeGroupInbox struct{ removed []uint }

func (f *fakeGroupInbox) RemoveInbox(userID, convID uint) error {
	f.removed = append(f.removed, userID)
	return nil
}

func groupService() (*GroupModerationService, *fakeGroupConv, *fakeGroupInbox) {
	convs, inbox := newFakeGroupConv(), &fakeGroupInbox{}
	return NewGroupModerationService(convs, inbox), convs, inbox
}

func TestGroupModerationKickRoleMatrix(t *testing.T) {
	tests := []struct {
		name   string
		caller string
		target string
		want   error
	}{
		{"owner kicks admin", "owner", "admin", nil},
		{"owner kicks member", "owner", "member", nil},
		{"admin kicks member", "admin", "member", nil},
		{"admin cannot kick admin", "admin", "admin", ErrGroupAdminPeer},
		{"owner cannot kick owner", "owner", "owner", ErrGroupKickOwner},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, convs, inbox := groupService()
			convs.group(1)
			convs.add(1, 1, tt.caller)
			convs.add(1, 2, tt.target)
			_, err := svc.Kick(1, 1, 2)
			if !errors.Is(err, tt.want) {
				t.Fatalf("Kick err = %v, want %v", err, tt.want)
			}
			if tt.want == nil {
				if len(convs.removed) != 1 || convs.removed[0] != 2 {
					t.Fatalf("RemoveMember calls = %v", convs.removed)
				}
				if len(inbox.removed) != 1 || inbox.removed[0] != 2 {
					t.Fatalf("RemoveInbox calls = %v", inbox.removed)
				}
			} else if len(convs.removed) != 0 {
				t.Fatalf("business error must not write: %v", convs.removed)
			}
		})
	}
}

func TestGroupModerationKickSelfAndMissing(t *testing.T) {
	svc, convs, _ := groupService()
	convs.group(1)
	convs.add(1, 1, "owner")
	if _, err := svc.Kick(1, 1, 1); !errors.Is(err, ErrGroupSelfKick) {
		t.Fatalf("self kick err = %v", err)
	}
	if _, err := svc.Kick(1, 1, 99); !errors.Is(err, ErrGroupTargetNotMember) {
		t.Fatalf("missing target err = %v", err)
	}
	if _, err := svc.Kick(99, 1, 2); !errors.Is(err, ErrGroupNotFound) {
		t.Fatalf("missing conv err = %v", err)
	}
	if _, err := svc.Kick(1, 99, 2); !errors.Is(err, ErrGroupNotMember) {
		t.Fatalf("non-member caller err = %v", err)
	}
}

func TestGroupModerationMute(t *testing.T) {
	now := time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)
	svc, convs, _ := groupService()
	convs.group(1)
	convs.add(1, 1, "admin")
	convs.add(1, 2, "admin")
	convs.add(1, 3, "member")
	convs.add(1, 4, "owner")

	if _, _, err := svc.Mute(1, 1, 1, 5, now); !errors.Is(err, ErrGroupSelfMute) {
		t.Fatalf("self mute err = %v", err)
	}
	if _, _, err := svc.Mute(1, 1, 3, 43201, now); !errors.Is(err, ErrGroupMuteMinutes) {
		t.Fatalf("minutes bound err = %v", err)
	}
	if _, _, err := svc.Mute(1, 1, 2, 5, now); !errors.Is(err, ErrGroupMuteAdminPeer) {
		t.Fatalf("admin peer err = %v", err)
	}
	if _, _, err := svc.Mute(1, 1, 4, 5, now); !errors.Is(err, ErrGroupMuteOwner) {
		t.Fatalf("owner mute err = %v", err)
	}
	until, ids, err := svc.Mute(1, 1, 3, 10, now)
	if err != nil {
		t.Fatalf("mute err = %v", err)
	}
	if until == nil || !until.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("until = %v", until)
	}
	if len(ids) != 4 || len(convs.mutes) != 1 || convs.mutes[0] == nil {
		t.Fatalf("ids=%v mutes=%v", ids, convs.mutes)
	}
	until, _, err = svc.Mute(1, 1, 3, 0, now)
	if err != nil || until != nil {
		t.Fatalf("unmute until=%v err=%v", until, err)
	}
}

func TestGroupModerationSetAdminAndTransfer(t *testing.T) {
	svc, convs, _ := groupService()
	convs.group(1)
	convs.add(1, 1, "owner")
	convs.add(1, 2, "member")
	convs.add(1, 3, "owner")

	if _, err := svc.SetAdmin(1, 1, 1, true); !errors.Is(err, ErrGroupSelfRole) {
		t.Fatalf("self role err = %v", err)
	}
	if _, err := svc.SetAdmin(1, 1, 3, false); !errors.Is(err, ErrGroupRoleOwner) {
		t.Fatalf("owner role err = %v", err)
	}
	if _, err := svc.SetAdmin(1, 1, 2, true); err != nil || convs.members[1][2].Role != "admin" {
		t.Fatalf("set admin err=%v role=%s", err, convs.members[1][2].Role)
	}
	if _, err := svc.Transfer(1, 1, 1); !errors.Is(err, ErrGroupTransferSelf) {
		t.Fatalf("transfer self err = %v", err)
	}
	if _, err := svc.Transfer(1, 1, 99); !errors.Is(err, ErrGroupTargetNotMember) {
		t.Fatalf("transfer missing err = %v", err)
	}
	if _, err := svc.Transfer(1, 1, 2); err != nil {
		t.Fatalf("transfer err = %v", err)
	}
	if convs.members[1][2].Role != "owner" || convs.members[1][1].Role != "member" {
		t.Fatalf("roles after transfer: %s / %s", convs.members[1][2].Role, convs.members[1][1].Role)
	}
}

func TestGroupModerationConfigRules(t *testing.T) {
	svc, convs, _ := groupService()
	convs.group(1)
	convs.add(1, 1, "owner")
	convs.add(1, 2, "member")

	if _, err := svc.Rename(1, 1, "  "); !errors.Is(err, ErrGroupName) {
		t.Fatalf("rename empty err = %v", err)
	}
	if _, err := svc.Rename(1, 1, string(make([]rune, 31))); !errors.Is(err, ErrGroupName) {
		t.Fatalf("rename long err = %v", err)
	}
	if _, err := svc.Rename(1, 2, "name"); !errors.Is(err, ErrGroupOwnerOnly) {
		t.Fatalf("non-owner rename err = %v", err)
	}
	if _, err := svc.SetAnnouncement(1, 1, string(make([]rune, 501))); !errors.Is(err, ErrGroupAnnouncementLong) {
		t.Fatalf("announcement long err = %v", err)
	}
	if _, err := svc.SetAvatar(1, 1, "https://evil.example/a.png", func(string) bool { return false }); !errors.Is(err, ErrGroupAvatarURL) {
		t.Fatalf("avatar url err = %v", err)
	}
	if _, err := svc.SetMuteAll(1, 2, true); !errors.Is(err, ErrGroupManagerOnly) {
		t.Fatalf("member mute all err = %v", err)
	}
	if _, err := svc.SetMuteAll(1, 1, true); err != nil || !convs.convs[1].MuteAll {
		t.Fatalf("mute all err=%v value=%v", err, convs.convs[1].MuteAll)
	}
	if _, err := svc.SetAvatar(1, 1, " /uploads/g/1.png ", func(string) bool { return true }); err != nil {
		t.Fatalf("avatar err = %v", err)
	}
	if len(convs.avatars) != 1 || convs.avatars[0] != "/uploads/g/1.png" {
		t.Fatalf("avatar stored = %v", convs.avatars)
	}
	convs.group(2) // 单聊（type=2 是群；这里改成单聊验证边界）
	convs.convs[2].Type = 1
	convs.add(2, 1, "owner")
	if _, err := svc.SetAnnouncement(2, 1, "hi"); !errors.Is(err, ErrGroupAnnouncementOnly) {
		t.Fatalf("announcement on non-group err = %v", err)
	}
}
