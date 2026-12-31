package service

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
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
	if !e.UsesFallbackMasterKey() {
		t.Fatal("expected fallback master key detection")
	}
	if explicit := NewE2EEEscrow(nil, nil, "0123456789abcdef0123456789abcdef", "jwt"); explicit.UsesFallbackMasterKey() {
		t.Fatal("explicit master key should not be reported as fallback")
	}
	// 先派生再检测也不能误判
	if _, err := e.masterKey(); err != nil {
		t.Fatal(err)
	}
	if !e.UsesFallbackMasterKey() {
		t.Fatal("fallback detection must not depend on masterKey() being called first")
	}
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

func TestE2EEEscrowDecryptMessagesSafeWithoutStore(t *testing.T) {
	e := NewE2EEEscrow(nil, nil, "", "")
	plain := "普通明文"
	cipher := "enc1.AAAA"
	contents := []*string{nil, &plain, &cipher}
	// 未注入存储时 ConvKey 返回 (nil,false,nil)：不应 panic，也不应改写任何内容。
	e.DecryptMessagesIfNeeded(1, contents)
	if plain != "普通明文" || cipher != "enc1.AAAA" {
		t.Fatalf("contents changed unexpectedly: %q / %q", plain, cipher)
	}
	e.DecryptMessageIfNeeded(1, nil)
}

func TestE2EEEscrowConvKeyCache(t *testing.T) {
	e := NewE2EEEscrow(nil, nil, "", "")
	ck := make([]byte, 32)
	if _, err := rand.Read(ck); err != nil {
		t.Fatal(err)
	}
	e.rememberConvKey(7, ck, 1)
	got, err := e.EnsureConvKey(7)
	if err != nil {
		t.Fatalf("EnsureConvKey cached: %v", err)
	}
	if !bytes.Equal(got, ck) {
		t.Fatal("EnsureConvKey did not return cached key")
	}
	got, ok, err := e.ConvKey(7)
	if err != nil || !ok || !bytes.Equal(got, ck) {
		t.Fatalf("ConvKey cached: ok=%v err=%v", ok, err)
	}
	e.InvalidateConvKey(7)
	if _, ok, _ := e.ConvKey(7); ok {
		t.Fatal("ConvKey should miss after invalidation")
	}
	if _, err := e.EnsureConvKey(7); err == nil {
		t.Fatal("EnsureConvKey should fail without store after invalidation")
	}
}

func TestE2EEEscrowConvKeyCacheTTL(t *testing.T) {
	e := NewE2EEEscrow(nil, nil, "", "")
	ck := make([]byte, 32)
	if _, err := rand.Read(ck); err != nil {
		t.Fatal(err)
	}
	e.cacheMu.Lock()
	e.keyCache = map[uint]convKeyCacheEntry{
		9: {key: ck, keyID: 1, expiresAt: time.Now().Add(-time.Second)},
	}
	e.cacheMu.Unlock()
	if _, _, ok := e.cachedConvKey(9); ok {
		t.Fatal("expired cache entry should miss")
	}
	e.cacheMu.RLock()
	_, exists := e.keyCache[9]
	e.cacheMu.RUnlock()
	if exists {
		t.Fatal("expired cache entry should be removed")
	}
}

func TestE2EEEscrowConvKeyCacheEviction(t *testing.T) {
	e := NewE2EEEscrow(nil, nil, "", "")
	ck := make([]byte, 32)
	if _, err := rand.Read(ck); err != nil {
		t.Fatal(err)
	}
	last := uint(convKeyCacheMax + 10)
	for id := uint(1); id <= last; id++ {
		e.rememberConvKey(id, ck, 1)
	}
	e.cacheMu.RLock()
	size := len(e.keyCache)
	e.cacheMu.RUnlock()
	if size > convKeyCacheMax {
		t.Fatalf("cache size %d exceeds max %d", size, convKeyCacheMax)
	}
	if _, _, ok := e.cachedConvKey(last); !ok {
		t.Fatal("most recently stored key should remain cached")
	}
}

func TestE2EEEscrowConvKeyCacheConcurrent(t *testing.T) {
	e := NewE2EEEscrow(nil, nil, "", "")
	ck := make([]byte, 32)
	if _, err := rand.Read(ck); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(base uint) {
			defer wg.Done()
			for i := uint(0); i < 200; i++ {
				id := base + i
				e.rememberConvKey(id, ck, 1)
				_, _ = e.EnsureConvKey(id)
				_, _, _ = e.ConvKey(id)
				e.InvalidateConvKey(id)
			}
		}(uint(g) * 1000)
	}
	wg.Wait()
	e.cacheMu.RLock()
	size := len(e.keyCache)
	e.cacheMu.RUnlock()
	if size > convKeyCacheMax {
		t.Fatalf("cache size %d exceeds max %d", size, convKeyCacheMax)
	}
}

func TestE2EEEscrowMasterKeyCache(t *testing.T) {
	e := NewE2EEEscrow(nil, nil, "", "0123456789abcdef0123456789abcdef")
	first, err := e.masterKey()
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.masterKey()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("masterKey cache returned different keys")
	}
	if _, err := e.aead(); err != nil {
		t.Fatalf("aead cache failed: %v", err)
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

func TestE2EEEscrowDecryptContentEnc2(t *testing.T) {
	e := newTestEscrow(t)
	ck := make([]byte, 32)
	if _, err := rand.Read(ck); err != nil {
		t.Fatal(err)
	}
	aead, err := newGCM(ck)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	keyID := uint(7)
	raw := []byte{2, 0, 0, 0, byte(keyID)}
	raw = append(raw, nonce...)
	raw = append(raw, aead.Seal(nil, nonce, []byte("enc2 hello"), []byte("mc-e2ee|7|msg"))...)
	envelope := "enc2." + base64.RawURLEncoding.EncodeToString(raw)
	if id, ok := EnvelopeKeyID(envelope); !ok || id != keyID {
		t.Fatalf("EnvelopeKeyID: id=%d ok=%v", id, ok)
	}
	got, err := e.DecryptContent(7, ck, envelope)
	if err != nil || got != "enc2 hello" {
		t.Fatalf("enc2 decrypt: got=%q err=%v", got, err)
	}
	if _, ok := EnvelopeKeyID("enc1.AAAA"); ok {
		t.Fatal("enc1 must not expose key id")
	}
}

func randomKey32(t *testing.T) []byte {
	t.Helper()
	ck := make([]byte, 32)
	if _, err := rand.Read(ck); err != nil {
		t.Fatal(err)
	}
	return ck
}

// legacySealForTest 按旧版无前缀格式封存：base64.RawStdEncoding(nonce12 || AES-GCM(master, ck))。
func legacySealForTest(t *testing.T, master []byte, convID uint, ck []byte) string {
	t.Helper()
	aead, err := newGCM(master)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	aad := []byte("mc-escrow-ck|" + strconv.FormatUint(uint64(convID), 10))
	ct := aead.Seal(nil, nonce, ck, aad)
	return base64.RawStdEncoding.EncodeToString(append(nonce, ct...))
}

func TestE2EEEscrowSealV2FormatAndConversationBinding(t *testing.T) {
	e := newTestEscrow(t)
	ck := randomKey32(t)
	wrapped, err := e.sealKey(7, ck)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(wrapped, sealedV2Prefix) {
		t.Fatalf("v2 seal missing prefix: %q", wrapped)
	}
	body := strings.TrimPrefix(wrapped, sealedV2Prefix)
	if strings.ContainsAny(body, "+/=") {
		t.Fatalf("v2 seal must be base64url without padding: %q", body)
	}
	got, needsRewrap, err := e.openKeyMeta(7, wrapped)
	if err != nil || !bytes.Equal(got, ck) || needsRewrap {
		t.Fatalf("v2 open: needsRewrap=%v err=%v", needsRewrap, err)
	}
	if _, _, err := e.openKeyMeta(8, wrapped); err == nil {
		t.Fatal("v2 open should fail for a different conversation id")
	}
	// 同一会话两次封存使用随机 nonce，密文应不同但都能解开。
	wrapped2, err := e.sealKey(7, ck)
	if err != nil {
		t.Fatal(err)
	}
	if wrapped2 == wrapped {
		t.Fatal("two seals of the same key must differ (random nonce)")
	}
	if got, _, err := e.openKeyMeta(7, wrapped2); err != nil || !bytes.Equal(got, ck) {
		t.Fatalf("second seal open: err=%v", err)
	}
}

func TestE2EEEscrowLegacySealStillOpensAndNeedsRewrap(t *testing.T) {
	master := randomKey32(t)
	ck := randomKey32(t)
	e := NewE2EEEscrow(nil, nil, hex.EncodeToString(master), "")
	legacy := legacySealForTest(t, master, 7, ck)
	got, needsRewrap, err := e.openKeyMeta(7, legacy)
	if err != nil || !bytes.Equal(got, ck) || !needsRewrap {
		t.Fatalf("legacy open: needsRewrap=%v err=%v", needsRewrap, err)
	}
	if _, _, err := e.openKeyMeta(8, legacy); err == nil {
		t.Fatal("legacy seal should fail for a different conversation id")
	}
	// openStoredKey 在无存储注入时仍应返回明文（重封失败不影响读取）。
	if got, err := e.openStoredKey(7, legacy); err != nil || !bytes.Equal(got, ck) {
		t.Fatalf("openStoredKey legacy: err=%v", err)
	}
}

func TestE2EEEscrowMasterKeyRingRotation(t *testing.T) {
	oldMaster := randomKey32(t)
	newMaster := randomKey32(t)
	ck := randomKey32(t)

	oldEscrow := NewE2EEEscrow(nil, nil, hex.EncodeToString(oldMaster), "")
	wrapped, err := oldEscrow.sealKey(7, ck)
	if err != nil {
		t.Fatal(err)
	}
	// 新主密钥 + 旧主密钥环：旧封装可解出，但标记需要重封。
	rotated := NewE2EEEscrow(nil, nil, hex.EncodeToString(newMaster), "", hex.EncodeToString(oldMaster))
	got, needsRewrap, err := rotated.openKeyMeta(7, wrapped)
	if err != nil || !bytes.Equal(got, ck) || !needsRewrap {
		t.Fatalf("ring open old seal: needsRewrap=%v err=%v", needsRewrap, err)
	}
	// 重封后使用新主密钥，旧主密钥单独不再可解。
	rewrapped, err := rotated.sealKey(7, ck)
	if err != nil {
		t.Fatal(err)
	}
	if got, needsRewrap, err := rotated.openKeyMeta(7, rewrapped); err != nil || !bytes.Equal(got, ck) || needsRewrap {
		t.Fatalf("open rewrapped: needsRewrap=%v err=%v", needsRewrap, err)
	}
	if _, _, err := oldEscrow.openKeyMeta(7, rewrapped); err == nil {
		t.Fatal("old-only escrow must not open seal rewrapped under the new primary key")
	}
	// 旧主密钥环同样兼容 legacy 无前缀封装。
	legacy := legacySealForTest(t, oldMaster, 7, ck)
	if got, needsRewrap, err := rotated.openKeyMeta(7, legacy); err != nil || !bytes.Equal(got, ck) || !needsRewrap {
		t.Fatalf("ring open legacy: needsRewrap=%v err=%v", needsRewrap, err)
	}
}

func TestE2EEEscrowPreviousMasterKeyConfigValidation(t *testing.T) {
	primary := hex.EncodeToString(randomKey32(t))
	e := NewE2EEEscrow(nil, nil, primary, "", "not-a-valid-key")
	if _, err := e.masterKeys(); err == nil {
		t.Fatal("invalid previous master key must fail")
	}
	// 分隔符与重复项：支持逗号/分号/空白，重复主密钥去重。
	oldKey := randomKey32(t)
	ring := NewE2EEEscrow(nil, nil, primary, "", hex.EncodeToString(oldKey)+", "+hex.EncodeToString(oldKey)+"; "+primary)
	keys, err := ring.masterKeys()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 {
		t.Fatalf("expected primary + one distinct previous key, got %d", len(keys))
	}
}

func TestSplitKeyList(t *testing.T) {
	got := splitKeyList("a,b; c\n\td")
	want := []string{"a", "b", "c", "d"}
	if len(got) != len(want) {
		t.Fatalf("splitKeyList = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("splitKeyList = %v, want %v", got, want)
		}
	}
}
