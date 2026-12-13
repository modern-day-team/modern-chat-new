package chat

import "testing"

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
