package middleware

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	jwt "github.com/golang-jwt/jwt/v5"
)

const fastPathSecret = "test-secret-not-for-production"

// signWithClaims 用规范头签发一枚 token（与 IssueToken 同形态），
// 便于构造过期 / 缺字段 / 越界等边界载荷。
func signWithClaims(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(fastPathSecret))
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return tok
}

// TestParseTokenFastPathIsApplicable 断言真正签发的 token 命中了快路径。
// 如果将来 jwt 库改了头部序列化，这条会失败并提示需要更新 hs256HeaderJSON。
func TestParseTokenFastPathIsApplicable(t *testing.T) {
	for _, tc := range []struct {
		uid uint
		tv  int64
		sid string
	}{
		{1, 0, "0123456789abcdef0123456789abcdef"},
		{42, 3, "deadbeefdeadbeefdeadbeefdeadbeef"},
		{999999, 17, ""},
	} {
		tok, err := IssueTokenWithSID(tc.uid, tc.tv, fastPathSecret, tc.sid)
		if err != nil {
			t.Fatalf("IssueTokenWithSID: %v", err)
		}
		if _, _, ok := parseHS256Fast(tok, fastPathSecret); !ok {
			t.Fatalf("uid=%d 的 token 未命中快路径，请检查 hs256HeaderJSON", tc.uid)
		}
	}
}

// TestParseTokenFastPathMatchesLib 差分测试：快路径与通用解析器对同一批 token
// 必须给出一致的 uid / tv / sid。
func TestParseTokenFastPathMatchesLib(t *testing.T) {
	for _, uid := range []uint{1, 7, 65535, 1 << 20} {
		for _, tv := range []int64{0, 1, 99} {
			tok, err := IssueTokenWithSID(uid, tv, fastPathSecret, "abcd")
			if err != nil {
				t.Fatal(err)
			}
			fast, fastErr, ok := parseHS256Fast(tok, fastPathSecret)
			slow, slowErr := parseTokenViaLib(tok, fastPathSecret)
			if !ok {
				t.Fatalf("uid=%d tv=%d 未命中快路径", uid, tv)
			}
			if fastErr != nil || slowErr != nil {
				t.Fatalf("uid=%d tv=%d 均应解析成功: fast=%v slow=%v", uid, tv, fastErr, slowErr)
			}
			if *fast != *slow {
				t.Fatalf("uid=%d tv=%d 快慢路径结果不一致: %+v vs %+v", uid, tv, *fast, *slow)
			}
		}
	}
}

// TestParseTokenFastPathRejects 安全边界：所有这些 token 都必须被拒绝，
// 且不能回退到慢路径（否则伪造 token 可放大 CPU 开销）。
func TestParseTokenFastPathRejects(t *testing.T) {
	valid, err := IssueTokenWithSID(7, 3, fastPathSecret, "sid-7")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(valid, ".")

	// 篡改载荷但保留原签名：签名校验必须拦住。
	tamperedPayload := parts[0] + "." +
		base64.RawURLEncoding.EncodeToString([]byte(`{"uid":7,"tv":3,"sid":"sid-7","exp":9999999999}`)) +
		"." + parts[2]

	// alg=none：头部不是规范 HS256 头 → 快路径不适用，由通用解析器拒绝。
	noneHeader := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	algNone := noneHeader + "." + parts[1] + "."

	expired := signWithClaims(t, jwt.MapClaims{
		"uid": 7, "tv": 3, "sid": "sid-7",
		"iat": time.Now().Add(-2 * time.Hour).Unix(),
		"exp": time.Now().Add(-time.Hour).Unix(),
	})
	noUID := signWithClaims(t, jwt.MapClaims{"tv": 3, "sid": "s", "exp": time.Now().Add(time.Hour).Unix()})
	noTV := signWithClaims(t, jwt.MapClaims{"uid": 7, "sid": "s", "exp": time.Now().Add(time.Hour).Unix()})
	noExp := signWithClaims(t, jwt.MapClaims{"uid": 7, "tv": 3, "sid": "s"})
	notYet := signWithClaims(t, jwt.MapClaims{
		"uid": 7, "tv": 3, "exp": time.Now().Add(time.Hour).Unix(),
		"nbf": time.Now().Add(time.Hour).Unix(),
	})

	futureIat := signWithClaims(t, jwt.MapClaims{
		"uid": 7, "tv": 3, "sid": "sid-7",
		"iat": time.Now().Add(time.Hour).Unix(),
		"exp": time.Now().Add(2 * time.Hour).Unix(),
	})
	longSig := parts[0] + "." + parts[1] + "." + strings.Repeat("A", 64)

	cases := map[string]string{
		"空 token":     "",
		"无点分隔":        "not-a-jwt",
		"只有两段":        parts[0] + "." + parts[1],
		"签名段为空":       parts[0] + "." + parts[1] + ".",
		"错误密钥签发的等价载荷": tamperedPayload,
		"篡改载荷":        tamperedPayload,
		"alg=none":    algNone,
		"已过期":         expired,
		"缺 uid":       noUID,
		"缺 tv":        noTV,
		"缺 exp":       noExp,
		"nbf 未到":      notYet,
		"iat 在未来":     futureIat,
		"签名段超长":       longSig,
	}
	for name, tok := range cases {
		if cl, err := ParseToken(tok, fastPathSecret); err == nil {
			t.Fatalf("%s：应拒绝，实际解析出 %+v", name, *cl)
		}
	}
	// 换密钥：同一 token 用别的 secret 校验必须失败。
	if _, err := ParseToken(valid, "another-secret"); err == nil {
		t.Fatal("错误 secret 应拒绝")
	}
	// 空 secret 不得被当作「无需校验」。
	if _, err := ParseToken(valid, ""); err == nil {
		t.Fatal("空 secret 应拒绝")
	}
}

// TestParseTokenFallsBackForNonCanonicalHeader 非规范头（例如带 kid）仍由通用
// 解析器处理，保持历史 / 外部签发 token 的兼容性。
func TestParseTokenFallsBackForNonCanonicalHeader(t *testing.T) {
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"uid": 7, "tv": 3, "sid": "sid-7", "exp": time.Now().Add(time.Hour).Unix(),
	})
	tok.Header["kid"] = "legacy"
	signed, err := tok.SignedString([]byte(fastPathSecret))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := parseHS256Fast(signed, fastPathSecret); ok {
		t.Fatal("带 kid 的 token 不应命中快路径")
	}
	cl, err := ParseToken(signed, fastPathSecret)
	if err != nil {
		t.Fatalf("回退路径应解析成功: %v", err)
	}
	if cl.UID != 7 || cl.TV != 3 || cl.SID != "sid-7" {
		t.Fatalf("回退路径 claims 错误: %+v", *cl)
	}
}

// BenchmarkParseToken 是鉴权热路径的护栏：每一次已认证请求都要跑一遍。
// 改动 ParseToken 时用 -benchmem 对比 ns/op 与 allocs/op，退化即视为回归。
func BenchmarkParseToken(b *testing.B) {
	token, err := IssueTokenWithSID(42, 3, fastPathSecret, "0123456789abcdef0123456789abcdef")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ParseToken(token, fastPathSecret); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkParseTokenViaLib 保留慢路径基线，便于对照快路径收益。
func BenchmarkParseTokenViaLib(b *testing.B) {
	token, err := IssueTokenWithSID(42, 3, fastPathSecret, "0123456789abcdef0123456789abcdef")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := parseTokenViaLib(token, fastPathSecret); err != nil {
			b.Fatal(err)
		}
	}
}

// 快路径返回的过期错误必须能通过 errors.Is 识别为 jwt.ErrTokenExpired，
// 与通用解析器的错误语义保持一致（调用方可能按库的哨兵值分支）。
func TestParseTokenFastPathSentinelCompat(t *testing.T) {
	expired := signWithClaims(t, jwt.MapClaims{
		"uid": 7, "tv": 3, "sid": "sid-7",
		"iat": time.Now().Add(-2 * time.Hour).Unix(),
		"exp": time.Now().Add(-time.Hour).Unix(),
	})
	_, err := ParseToken(expired, fastPathSecret)
	if err == nil {
		t.Fatal("过期 token 应被拒绝")
	}
	if !errors.Is(err, jwt.ErrTokenExpired) {
		t.Fatalf("过期错误应可 errors.Is(jwt.ErrTokenExpired)，实际 %v", err)
	}
}
