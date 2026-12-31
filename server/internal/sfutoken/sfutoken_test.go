package sfutoken

import (
	"strings"
	"testing"
	"time"
)

func TestSignVerifyRoundTrip(t *testing.T) {
	tok, err := Sign("s3cret", "call-abc", 42, time.Minute)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if !strings.Contains(tok, ".") {
		t.Fatalf("token missing dot: %q", tok)
	}
	c, err := Verify("s3cret", tok)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if c.Room != "call-abc" || c.UID != 42 {
		t.Fatalf("unexpected claims: %+v", c)
	}
}

func TestVerifyRejects(t *testing.T) {
	tok, err := Sign("s3cret", "call-abc", 1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	// 换密钥：签名不匹配
	if _, err := Verify("other", tok); err != ErrBadSignature {
		t.Fatalf("want ErrBadSignature, got %v", err)
	}
	// 篡改载荷
	parts := strings.SplitN(tok, ".", 2)
	if _, err := Verify("s3cret", parts[0]+"x."+parts[1]); err != ErrBadSignature {
		t.Fatalf("want ErrBadSignature on tamper, got %v", err)
	}
	// 过期：用极短 ttl 让令牌立即过期
	expired, err := Sign("s3cret", "call-abc", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, err := Verify("s3cret", expired); err != ErrExpired {
		t.Fatalf("want ErrExpired, got %v", err)
	}
	// 缺 room
	if _, err := Sign("s3cret", "", 1, time.Minute); err == nil {
		t.Fatal("want error for empty room")
	}
	if _, err := Sign("", "call-abc", 1, time.Minute); err == nil {
		t.Fatal("want error for empty secret")
	}
	if _, err := Verify("s3cret", "garbage"); err != ErrMalformed {
		t.Fatalf("want ErrMalformed, got %v", err)
	}
}

func TestRoomURL(t *testing.T) {
	cases := []struct{ base, tok, want string }{
		{"wss://video.example.com/websocket", "t", "wss://video.example.com/websocket?token=t"},
		{"wss://video.example.com/ws", "t", "wss://video.example.com/ws?token=t"},
		{"wss://video.example.com/ws?x=1", "t", "wss://video.example.com/ws?x=1&token=t"},
		{"wss://video.example.com/ws", "", "wss://video.example.com/ws"},
	}
	for _, c := range cases {
		if got := RoomURL(c.base, c.tok); got != c.want {
			t.Fatalf("RoomURL(%q,%q)=%q want %q", c.base, c.tok, got, c.want)
		}
	}
}
