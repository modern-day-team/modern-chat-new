package chat

import (
	"encoding/base64"
	"errors"
	"testing"
)

// 32 字节 X25519 公钥编码为 43 个 base64url 字符；必须严格拒绝填充/越界字符。
func TestDecodePublicKey(t *testing.T) {
	valid := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" // 43 个 A = 32 字节零
	got, ok := decodePublicKey(valid)
	if !ok || len(got) != 32 {
		t.Fatalf("valid key rejected: ok=%v len=%d", ok, len(got))
	}
	for _, bad := range []string{
		"", "AAAA=", "abc+/", valid[:42], valid + "A", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA@",
	} {
		if _, ok := decodePublicKey(bad); ok {
			t.Fatalf("bad key accepted: %q", bad)
		}
	}
}

type fakeEscrow struct {
	global      bool
	ensureCalls int
	convCalls   int
	rotateCalls int
	key         []byte
	keyID       uint
	hasKey      bool
	ensureErr   error
	convErr     error
	rotateErr   error
	versions    map[uint][]byte
}

func (f *fakeEscrow) GlobalEnabled() bool { return f.global }
func (f *fakeEscrow) EnsureConvKeyVersion(uint) ([]byte, uint, error) {
	f.ensureCalls++
	if f.ensureErr != nil {
		return nil, 0, f.ensureErr
	}
	if f.keyID == 0 {
		f.keyID = 1
	}
	return f.key, f.keyID, nil
}
func (f *fakeEscrow) ConvKeyVersion(uint) ([]byte, uint, bool, error) {
	f.convCalls++
	if f.convErr != nil {
		return nil, 0, false, f.convErr
	}
	if f.keyID == 0 {
		f.keyID = 1
	}
	return f.key, f.keyID, f.hasKey, nil
}
func (f *fakeEscrow) ConvKeyVersions(uint) (map[uint][]byte, uint, error) {
	if len(f.versions) > 0 {
		return f.versions, f.keyID, nil
	}
	return map[uint][]byte{f.keyID: f.key}, f.keyID, nil
}
func (f *fakeEscrow) RotateConvKey(uint) (uint, []byte, error) {
	f.rotateCalls++
	if f.rotateErr != nil {
		return 0, nil, f.rotateErr
	}
	return f.keyID + 1, f.key, nil
}

func TestConvKeyForResponseEnabledVsDisabled(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	enc := base64.RawURLEncoding.EncodeToString(key)

	enabled := &fakeEscrow{global: true, key: key, keyID: 1}
	h := &E2EEHandler{escrow: enabled}
	got, keyID, ok := h.convKeyForResponse(7, true)
	if !ok || got != enc || keyID != 1 || enabled.ensureCalls != 1 || enabled.convCalls != 0 {
		t.Fatalf("enabled path: ok=%v key=%q keyID=%d ensure=%d conv=%d", ok, got, keyID, enabled.ensureCalls, enabled.convCalls)
	}

	disabled := &fakeEscrow{global: false, key: key, hasKey: true}
	h = &E2EEHandler{escrow: disabled}
	got, _, ok = h.convKeyForResponse(7, false)
	if !ok || got != enc || disabled.ensureCalls != 0 || disabled.convCalls != 1 {
		t.Fatalf("disabled path must read existing key only: ok=%v key=%q ensure=%d conv=%d", ok, got, disabled.ensureCalls, disabled.convCalls)
	}

	missing := &fakeEscrow{key: key, hasKey: false}
	h = &E2EEHandler{escrow: missing}
	if _, _, ok := h.convKeyForResponse(7, false); ok || missing.ensureCalls != 0 {
		t.Fatalf("disabled without existing key must not generate: ok=%v ensure=%d", ok, missing.ensureCalls)
	}

	failing := &fakeEscrow{key: key, hasKey: true, convErr: errors.New("boom")}
	h = &E2EEHandler{escrow: failing}
	if _, _, ok := h.convKeyForResponse(7, false); ok {
		t.Fatal("escrow error should not return key")
	}

	noEscrow := &E2EEHandler{}
	if _, _, ok := noEscrow.convKeyForResponse(7, true); ok {
		t.Fatal("nil escrow should not return key")
	}
}

func TestConvKeyRotateGate(t *testing.T) {
	cases := []struct {
		name     string
		convType int8
		role     string
		enabled  bool
		wantCode int
	}{
		{"disabled", 2, "owner", false, 409},
		{"group member forbidden", 2, "member", true, 403},
		{"group admin ok", 2, "admin", true, 0},
		{"group owner ok", 2, "owner", true, 0},
		{"single member ok", 1, "member", true, 0},
	}
	for _, tc := range cases {
		if code, _ := convKeyRotateGate(tc.convType, tc.role, tc.enabled); code != tc.wantCode {
			t.Fatalf("%s: code=%d want %d", tc.name, code, tc.wantCode)
		}
	}
}

func TestShouldRotateConvKey(t *testing.T) {
	cases := []struct {
		was, will, hasEnc bool
		want              bool
	}{
		{false, true, false, true},
		{false, true, true, false},
		{true, true, false, false},
		{true, false, false, false},
		{false, false, false, false},
	}
	for _, tc := range cases {
		if got := shouldRotateConvKey(tc.was, tc.will, tc.hasEnc); got != tc.want {
			t.Fatalf("shouldRotateConvKey(%v,%v,%v)=%v want %v", tc.was, tc.will, tc.hasEnc, got, tc.want)
		}
	}
}

func TestSanitizeProtectedURLs(t *testing.T) {
	got := sanitizeProtectedURLs([]string{
		"/uploads/a/b.png",
		"/uploads/a/b.png",
		"/uploads/../etc/passwd",
		"/uploads//x.png",
		"https://evil.example/x.png",
		"/uploads/c.mp4",
		"/uploads/" + string(make([]byte, 600)),
	})
	if len(got) != 2 || got[0] != "/uploads/a/b.png" || got[1] != "/uploads/c.mp4" {
		t.Fatalf("unexpected sanitize result: %#v", got)
	}
}

// 单聊成员行角色恒为 member（EnsureSingle），关闭 E2EE 不能按群角色拦成 403；
// 群聊仍只允许群主/管理员关闭。
func TestCanDisableE2EE(t *testing.T) {
	cases := []struct {
		convType int8
		role     string
		want     bool
	}{
		{1, "member", true},
		{1, "owner", true},
		{2, "owner", true},
		{2, "admin", true},
		{2, "member", false},
		{2, "", false},
	}
	for _, tc := range cases {
		if got := canDisableE2EE(tc.convType, tc.role); got != tc.want {
			t.Fatalf("canDisableE2EE(%d,%q)=%v want %v", tc.convType, tc.role, got, tc.want)
		}
	}
}
