package service

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// fakeUserAdmin 模拟 userAdminRepo，覆盖用户治理内核的全部方法。
type fakeUserAdmin struct {
	users        map[uint]*model.User
	byEmail      map[string]*model.User
	banCalls     []banCall
	clearBan     []uint
	pwdCalls     []string
	roleCalls    []roleCall
	tvBumps      []uint
	profileCalls []profileCall
}

type banCall struct {
	ID     uint
	Until  *time.Time
	Reason *string
}

type roleCall struct {
	ID   uint
	Role string
}

type profileCall struct {
	ID       uint
	Nickname *string
	Email    *string
}

func newFakeUserAdmin() *fakeUserAdmin {
	return &fakeUserAdmin{
		users:   map[uint]*model.User{},
		byEmail: map[string]*model.User{},
	}
}

func (f *fakeUserAdmin) add(u *model.User) {
	f.users[u.ID] = u
	if u.Email != nil && *u.Email != "" {
		f.byEmail[*u.Email] = u
	}
}

func (f *fakeUserAdmin) ByID(id uint) (*model.User, error) { return f.users[id], nil }

func (f *fakeUserAdmin) ByEmail(email string) (*model.User, error) { return f.byEmail[email], nil }

func (f *fakeUserAdmin) RawRole(id uint) (string, error) {
	if u, ok := f.users[id]; ok {
		return u.Role, nil
	}
	return "", nil
}

func (f *fakeUserAdmin) UpdateProfile(id uint, nickname *string, email *string) error {
	f.profileCalls = append(f.profileCalls, profileCall{id, nickname, email})
	if nickname != nil {
		f.users[id].Nickname = *nickname
	}
	if email != nil {
		e := *email
		if e == "" {
			f.users[id].Email = nil
			// 从 byEmail 删除
			for k, v := range f.byEmail {
				if v.ID == id {
					delete(f.byEmail, k)
				}
			}
		} else {
			f.users[id].Email = &e
			f.byEmail[e] = f.users[id]
		}
	}
	return nil
}

func (f *fakeUserAdmin) SetBan(id uint, until *time.Time, reason *string) error {
	f.banCalls = append(f.banCalls, banCall{id, until, reason})
	f.users[id].BannedUntil = until
	return nil
}

func (f *fakeUserAdmin) ClearBan(id uint) error {
	f.clearBan = append(f.clearBan, id)
	f.users[id].BannedUntil = nil
	return nil
}

func (f *fakeUserAdmin) SetPasswordAndBumpTV(id uint, hash string) error {
	f.pwdCalls = append(f.pwdCalls, hash)
	// 真实 store 的 SetPasswordAndBumpTV 原子地推进 tv，这里同步模拟。
	f.tvBumps = append(f.tvBumps, id)
	return nil
}

func (f *fakeUserAdmin) SetRole(id uint, role string) (bool, error) {
	f.roleCalls = append(f.roleCalls, roleCall{id, role})
	f.users[id].Role = role
	return true, nil
}

func (f *fakeUserAdmin) BumpTokenVersion(id uint) error {
	f.tvBumps = append(f.tvBumps, id)
	return nil
}

// ---- UpdateProfile ----

func TestUpdateProfileNothingToUpdate(t *testing.T) {
	svc := NewUserAdminService(newFakeUserAdmin())
	_, err := svc.UpdateProfile(1, true, nil, nil)
	if !errors.Is(err, ErrNothingToUpdate) {
		t.Fatalf("want ErrNothingToUpdate, got %v", err)
	}
}

func TestUpdateProfileNotFound(t *testing.T) {
	svc := NewUserAdminService(newFakeUserAdmin())
	_, err := svc.UpdateProfile(999, true, strPtr("新昵称"), nil)
	if !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("want ErrUserNotFound, got %v", err)
	}
}

func TestUpdateProfileAdminNeedsOwner(t *testing.T) {
	fake := newFakeUserAdmin()
	fake.add(&model.User{ID: 2, Role: "admin"})
	svc := NewUserAdminService(fake)
	_, err := svc.UpdateProfile(2, false, strPtr("新昵称"), nil)
	if !errors.Is(err, ErrAdminProfileOnly) {
		t.Fatalf("want ErrAdminProfileOnly, got %v", err)
	}
}

func TestUpdateProfileNicknameTrimAndValidate(t *testing.T) {
	fake := newFakeUserAdmin()
	fake.add(&model.User{ID: 1, Role: "user"})
	svc := NewUserAdminService(fake)
	u, err := svc.UpdateProfile(1, true, strPtr("  你好  "), nil)
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if u.Nickname != "你好" {
		t.Fatalf("nickname = %q, want 你好", u.Nickname)
	}
}

func TestUpdateProfileNicknameTooLong(t *testing.T) {
	fake := newFakeUserAdmin()
	fake.add(&model.User{ID: 1})
	svc := NewUserAdminService(fake)
	_, err := svc.UpdateProfile(1, true, strPtr(strings.Repeat("a", 21)), nil)
	if err == nil || err.Error() != "昵称需为 1-20 个字符" {
		t.Fatalf("want nickname error, got %v", err)
	}
}

func TestUpdateProfileEmailTaken(t *testing.T) {
	fake := newFakeUserAdmin()
	fake.add(&model.User{ID: 1, Role: "user"})
	fake.add(&model.User{ID: 2, Role: "user", Email: strPtr("a@b.com")})
	svc := NewUserAdminService(fake)
	_, err := svc.UpdateProfile(1, true, nil, strPtr("a@b.com"))
	if !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("want ErrEmailTaken, got %v", err)
	}
}

func TestUpdateProfileEmailEmptyUnbinds(t *testing.T) {
	fake := newFakeUserAdmin()
	fake.add(&model.User{ID: 1, Role: "user", Email: strPtr("old@b.com")})
	svc := NewUserAdminService(fake)
	u, err := svc.UpdateProfile(1, true, nil, strPtr(""))
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if u.Email != nil {
		t.Fatalf("email should be nil, got %v", *u.Email)
	}
}

// ---- Ban ----

func TestBanDaysOutOfRange(t *testing.T) {
	svc := NewUserAdminService(newFakeUserAdmin())
	_, err := svc.Ban(1, -1, "", time.Now())
	if !errors.Is(err, ErrBanDays) {
		t.Fatalf("want ErrBanDays, got %v", err)
	}
	_, err = svc.Ban(1, 3651, "", time.Now())
	if !errors.Is(err, ErrBanDays) {
		t.Fatalf("want ErrBanDays, got %v", err)
	}
}

func TestBanOwnerOnly(t *testing.T) {
	fake := newFakeUserAdmin()
	fake.add(&model.User{ID: 1, Role: "admin"})
	svc := NewUserAdminService(fake)
	_, err := svc.Ban(1, 7, "", time.Now())
	if !errors.Is(err, ErrBanOwnerOnly) {
		t.Fatalf("want ErrBanOwnerOnly, got %v", err)
	}
}

func TestBanPermanentIs100Years(t *testing.T) {
	fake := newFakeUserAdmin()
	fake.add(&model.User{ID: 1, Role: "user"})
	svc := NewUserAdminService(fake)
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	until, err := svc.Ban(1, 0, "", now)
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	want := now.AddDate(100, 0, 0)
	if !until.Equal(want) {
		t.Fatalf("until = %v, want %v", until, want)
	}
}

func TestBanWithReason(t *testing.T) {
	fake := newFakeUserAdmin()
	fake.add(&model.User{ID: 1, Role: "user"})
	svc := NewUserAdminService(fake)
	_, err := svc.Ban(1, 7, "违规", time.Now())
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if len(fake.banCalls) != 1 || fake.banCalls[0].Reason == nil || *fake.banCalls[0].Reason != "违规" {
		t.Fatalf("reason not passed: %+v", fake.banCalls)
	}
}

// ---- Unban ----

func TestUnbanNotFound(t *testing.T) {
	svc := NewUserAdminService(newFakeUserAdmin())
	err := svc.Unban(999)
	if !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("want ErrUserNotFound, got %v", err)
	}
}

// ---- ResetPassword ----

func TestResetPasswordNotFound(t *testing.T) {
	svc := NewUserAdminService(newFakeUserAdmin())
	err := svc.ResetPassword(999, "temp", func(string) (string, error) { return "h", nil })
	if !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("want ErrUserNotFound, got %v", err)
	}
}

func TestResetPasswordCallsHashAndBumpTV(t *testing.T) {
	fake := newFakeUserAdmin()
	fake.add(&model.User{ID: 1, Role: "user"})
	svc := NewUserAdminService(fake)
	err := svc.ResetPassword(1, "TempPass123", func(s string) (string, error) { return "hashed:" + s, nil })
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if len(fake.pwdCalls) != 1 || fake.pwdCalls[0] != "hashed:TempPass123" {
		t.Fatalf("hash not called: %+v", fake.pwdCalls)
	}
	if len(fake.tvBumps) != 1 || fake.tvBumps[0] != 1 {
		t.Fatalf("tv not bumped: %+v", fake.tvBumps)
	}
}

// ---- SetRole ----

func TestSetRoleNotOwner(t *testing.T) {
	svc := NewUserAdminService(newFakeUserAdmin())
	_, err := svc.SetRole(1, false, 2, "admin")
	if !errors.Is(err, ErrOwnerOnly) {
		t.Fatalf("want ErrOwnerOnly, got %v", err)
	}
}

func TestSetRoleInvalidRole(t *testing.T) {
	svc := NewUserAdminService(newFakeUserAdmin())
	_, err := svc.SetRole(1, true, 2, "superadmin")
	if !errors.Is(err, ErrRoleInvalid) {
		t.Fatalf("want ErrRoleInvalid, got %v", err)
	}
}

func TestSetRoleSelfChange(t *testing.T) {
	svc := NewUserAdminService(newFakeUserAdmin())
	_, err := svc.SetRole(1, true, 1, "user")
	if !errors.Is(err, ErrSelfRoleChange) {
		t.Fatalf("want ErrSelfRoleChange, got %v", err)
	}
}

func TestSetRoleOwnerImmutable(t *testing.T) {
	fake := newFakeUserAdmin()
	fake.add(&model.User{ID: 2, Role: "admin"})
	// 用 wrapper 覆盖 RawRole：模拟 DB 原始值为 owner
	wrapper := &ownerRoleFake{fakeUserAdmin: fake}
	svc := NewUserAdminService(wrapper)
	_, err := svc.SetRole(1, true, 2, "user")
	if !errors.Is(err, ErrOwnerImmutable) {
		t.Fatalf("want ErrOwnerImmutable, got %v", err)
	}
}

// ownerRoleFake 包装 fakeUserAdmin，仅覆盖 RawRole 返回 owner。
type ownerRoleFake struct {
	*fakeUserAdmin
}

func (o *ownerRoleFake) RawRole(id uint) (string, error) {
	if id == 2 {
		return "owner", nil
	}
	return o.fakeUserAdmin.RawRole(id)
}

func TestSetRoleNoChange(t *testing.T) {
	fake := newFakeUserAdmin()
	fake.add(&model.User{ID: 2, Role: "admin"})
	svc := NewUserAdminService(fake)
	changed, err := svc.SetRole(1, true, 2, "admin")
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if changed {
		t.Fatal("role unchanged should return changed=false")
	}
}

func TestSetRoleChangesAndBumpsTV(t *testing.T) {
	fake := newFakeUserAdmin()
	fake.add(&model.User{ID: 2, Role: "user"})
	svc := NewUserAdminService(fake)
	changed, err := svc.SetRole(1, true, 2, "admin")
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if !changed {
		t.Fatal("should return changed=true")
	}
	if len(fake.roleCalls) != 1 || fake.roleCalls[0].Role != "admin" {
		t.Fatalf("role not set: %+v", fake.roleCalls)
	}
	if len(fake.tvBumps) != 1 || fake.tvBumps[0] != 2 {
		t.Fatalf("tv not bumped: %+v", fake.tvBumps)
	}
}

// ---- 辅助 ----

func strPtr(s string) *string { return &s }
