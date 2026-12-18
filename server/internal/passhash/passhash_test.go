package passhash

import (
	"encoding/base64"
	"strings"
	"testing"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

// TestHashAndVerify Argon2id 往返：正确口令通过、错误口令不通过、格式可解析。
func TestHashAndVerify(t *testing.T) {
	h, err := Hash("correct horse battery staple")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if !strings.HasPrefix(h, "$argon2id$") {
		t.Fatalf("哈希前缀不对：%s", h)
	}
	// 必须是 PHC 六段结构，否则别的语言/工具无法解析。
	if n := len(strings.Split(h, "$")); n != 6 {
		t.Fatalf("PHC 段数 = %d，期望 6：%s", n, h)
	}
	ok, err := Verify(h, "correct horse battery staple")
	if err != nil || !ok {
		t.Fatalf("Verify 正确口令 = %v, %v", ok, err)
	}
	ok, err = Verify(h, "wrong")
	if err != nil || ok {
		t.Fatalf("Verify 错误口令 = %v, %v", ok, err)
	}
	if NeedsRehash(h) {
		t.Fatal("刚生成的哈希不该需要升级")
	}
}

// TestSaltIsRandom 同一个口令两次哈希必须不同（盐随机）。
func TestSaltIsRandom(t *testing.T) {
	a, err := Hash("same-password")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Hash("same-password")
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("两次哈希相同，盐没有随机化")
	}
	if !Check(a, "same-password") || !Check(b, "same-password") {
		t.Fatal("加盐后的两个哈希都应能校验通过")
	}
}

// TestBcryptStillVerifies 历史 bcrypt 账号必须继续能登录，并且被标记为待升级。
func TestBcryptStillVerifies(t *testing.T) {
	legacy, err := bcrypt.GenerateFromPassword([]byte("legacy-password"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	if !Check(string(legacy), "legacy-password") {
		t.Fatal("bcrypt 口令应校验通过")
	}
	if Check(string(legacy), "nope") {
		t.Fatal("bcrypt 错误口令不该通过")
	}
	if !NeedsRehash(string(legacy)) {
		t.Fatal("bcrypt 哈希应被标记为待升级")
	}
}

// TestNeedsRehashOnParamChange 参数与当前常量不一致的 Argon2id 哈希应被标记升级。
func TestNeedsRehashOnParamChange(t *testing.T) {
	// 用更低的参数生成（模拟未来或历史参数）。
	salt := []byte("0123456789abcdef")
	key := argon2.IDKey([]byte("pw"), salt, 1, 8*1024, 1, 32)
	h := "$argon2id$v=19$m=8192,t=1,p=1$" +
		b64(salt) + "$" + b64(key)
	if !Check(h, "pw") {
		t.Fatal("低参数哈希仍应能校验通过")
	}
	if !NeedsRehash(h) {
		t.Fatal("参数与当前常量不同的哈希应被标记升级")
	}
}

// TestMalformedHashesAreRejected 各种畸形哈希必须 fail-closed，不能 panic。
func TestMalformedHashesAreRejected(t *testing.T) {
	cases := []string{
		"",
		"plaintext-password",
		"$argon2id$",
		"$argon2id$v=19$m=0,t=2,p=1$c2FsdA$aGFzaA",     // m=0 会让 IDKey panic，必须提前挡掉
		"$argon2id$v=19$m=19456,t=2,p=0$c2FsdA$aGFzaA", // p=0 同理
		"$argon2id$v=19$m=19456,t=2$c2FsdA$aGFzaA",     // 缺 p
		"$argon2id$v=19$m=19456,t=2,p=1$!!!$aGFzaA",    // 盐非法 base64
		"$argon2id$v=19$m=19456,t=2,p=1$c2FsdA$",       // 摘要为空
		"$argon2id$v=16$m=19456,t=2,p=1$c2FsdA$aGFzaA", // 版本不兼容
		"$2a$not-a-real-bcrypt-hash",
	}
	for _, h := range cases {
		if Check(h, "any") {
			t.Fatalf("畸形哈希被误判为通过：%q", h)
		}
		if NeedsRehash(h) && h == "" {
			t.Fatalf("空哈希不该标记为待升级：%q", h)
		}
	}
}

// TestDummyIsStableAndUnmatchable 时序抹平用的哈希必须稳定，且不匹配常见口令。
func TestDummyIsStableAndUnmatchable(t *testing.T) {
	a := Dummy()
	if a == "" {
		t.Fatal("Dummy 为空")
	}
	if !strings.HasPrefix(a, "$argon2id$") {
		t.Fatalf("Dummy 应是 Argon2id 哈希：%s", a)
	}
	if b := Dummy(); a != b {
		t.Fatal("Dummy 每次调用应返回同一值（惰性缓存）")
	}
	for _, guess := range []string{"", "password", "123456", "modernchat-timing-equalizer"} {
		if Check(a, guess) {
			t.Fatalf("Dummy 不应匹配 %q", guess)
		}
	}
}

func b64(b []byte) string {
	return base64.RawStdEncoding.EncodeToString(b)
}
