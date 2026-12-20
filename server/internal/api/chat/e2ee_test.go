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
	key         []byte
	hasKey      bool
	ensureErr   error
	convErr     error
}

func (f *fakeEscrow) GlobalEnabled() bool { return f.global }
func (f *fakeEscrow) EnsureConvKey(uint) ([]byte, error) {
	f.ensureCalls++
	if f.ensureErr != nil {
		return nil, f.ensureErr
	}
	return f.key, nil
}
func (f *fakeEscrow) ConvKey(uint) ([]byte, bool, error) {
	f.convCalls++
	if f.convErr != nil {
		return nil, false, f.convErr
	}
	return f.key, f.hasKey, nil
}

func TestConvKeyForResponseEnabledVsDisabled(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	enc := base64.RawURLEncoding.EncodeToString(key)

	enabled := &fakeEscrow{global: true, key: key}
	h := &E2EEHandler{escrow: enabled}
	got, ok := h.convKeyForResponse(7, true)
	if !ok || got != enc || enabled.ensureCalls != 1 || enabled.convCalls != 0 {
		t.Fatalf("enabled path: ok=%v key=%q ensure=%d conv=%d", ok, got, enabled.ensureCalls, enabled.convCalls)
	}

	disabled := &fakeEscrow{global: false, key: key, hasKey: true}
	h = &E2EEHandler{escrow: disabled}
	got, ok = h.convKeyForResponse(7, false)
	if !ok || got != enc || disabled.ensureCalls != 0 || disabled.convCalls != 1 {
		t.Fatalf("disabled path must read existing key only: ok=%v key=%q ensure=%d conv=%d", ok, got, disabled.ensureCalls, disabled.convCalls)
	}

	missing := &fakeEscrow{key: key, hasKey: false}
	h = &E2EEHandler{escrow: missing}
	if _, ok := h.convKeyForResponse(7, false); ok || missing.ensureCalls != 0 {
		t.Fatalf("disabled without existing key must not generate: ok=%v ensure=%d", ok, missing.ensureCalls)
	}

	failing := &fakeEscrow{key: key, hasKey: true, convErr: errors.New("boom")}
	h = &E2EEHandler{escrow: failing}
	if _, ok := h.convKeyForResponse(7, false); ok {
		t.Fatal("escrow error should not return key")
	}

	noEscrow := &E2EEHandler{}
	if _, ok := noEscrow.convKeyForResponse(7, true); ok {
		t.Fatal("nil escrow should not return key")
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
