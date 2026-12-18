package service

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"testing"
)

func newTestEscrow(t *testing.T) *E2EEEscrow {
	t.Helper()
	master := make([]byte, 32)
	if _, err := rand.Read(master); err != nil {
		t.Fatal(err)
	}
	return NewE2EEEscrow(nil, nil, hex.EncodeToString(master), "")
}

func TestE2EEEscrowSealOpenRoundTrip(t *testing.T) {
	e := newTestEscrow(t)
	ck := make([]byte, 32)
	if _, err := rand.Read(ck); err != nil {
		t.Fatal(err)
	}
	wrapped, err := e.sealKey(7, ck)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.openKey(7, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, ck) {
		t.Fatal("openKey did not return the original key")
	}
	if _, err := e.openKey(8, wrapped); err == nil {
		t.Fatal("openKey should fail with a different conversation id (AAD binding)")
	}
}

func TestE2EEEscrowMasterKeyFallback(t *testing.T) {
	e := NewE2EEEscrow(nil, nil, "", "0123456789abcdef0123456789abcdef")
	got, err := e.masterKey()
	if err != nil || len(got) != 32 {
		t.Fatalf("jwt-derived master key: len=%d err=%v", len(got), err)
	}
	if _, err := (&E2EEEscrow{}).masterKey(); err == nil {
		t.Fatal("expected error when no master key and no jwt secret")
	}
	if _, err := decodeMasterKey("not-a-key"); err == nil {
		t.Fatal("expected error for invalid master key")
	}
}

func TestE2EEEscrowGlobalEnabledDefaultsTrue(t *testing.T) {
	e := NewE2EEEscrow(nil, nil, "", "")
	if !e.GlobalEnabled() {
		t.Fatal("GlobalEnabled should default to true without settings")
	}
	var nilEscrow *E2EEEscrow
	if !nilEscrow.GlobalEnabled() {
		t.Fatal("nil escrow GlobalEnabled should be true")
	}
}

func TestE2EEEscrowDecryptContent(t *testing.T) {
	e := newTestEscrow(t)
	ck := make([]byte, 32)
	if _, err := rand.Read(ck); err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(ck)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}

	makeEnvelope := func(plain, purpose string) string {
		ct := aead.Seal(nil, nonce, []byte(plain), []byte("mc-e2ee|7|"+purpose))
		raw := append([]byte{1}, nonce...)
		raw = append(raw, ct...)
		return "enc1." + base64.RawURLEncoding.EncodeToString(raw)
	}

	got, err := e.DecryptContent(7, ck, makeEnvelope("hello e2ee", "msg"))
	if err != nil || got != "hello e2ee" {
		t.Fatalf("msg decrypt: got=%q err=%v", got, err)
	}
	got, err = e.DecryptContent(7, ck, makeEnvelope("edited text", "edit"))
	if err != nil || got != "edited text" {
		t.Fatalf("edit decrypt: got=%q err=%v", got, err)
	}
	if _, err := e.DecryptContent(7, ck, "plain text"); err == nil {
		t.Fatal("expected error for non-enc1 content")
	}
	if _, err := e.DecryptContent(8, ck, makeEnvelope("hello e2ee", "msg")); err == nil {
		t.Fatal("expected error for a different conversation id")
	}
}
