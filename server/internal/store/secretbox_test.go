package store

import (
	"encoding/base64"
	"strings"
	"testing"
)

// SecretBox 用 AES-256-GCM 加解密落库的密钥类配置。
// 覆盖：核心加解密往返、随机 nonce 不重复、边界（空值）、异常（空主密钥/篡改密文/错误密钥/非法 base64）。

func TestSecretBox_SealOpenRoundTrip(t *testing.T) {
	box, err := NewSecretBox("my-master-secret")
	if err != nil {
		t.Fatalf("NewSecretBox 应成功: %v", err)
	}
	plain := "smtp-password-123"

	sealed, err := box.Seal(plain)
	if err != nil {
		t.Fatalf("Seal 应成功: %v", err)
	}
	// 密文应是 base64 且不同于明文
	if sealed == plain {
		t.Fatal("密文不应等于明文")
	}

	got, err := box.Open(sealed)
	if err != nil {
		t.Fatalf("Open 应成功: %v", err)
	}
	if got != plain {
		t.Fatalf("解密应还原明文，got %q want %q", got, plain)
	}
}

func TestSecretBox_SealUsesRandomNonce(t *testing.T) {
	box, err := NewSecretBox("my-master-secret")
	if err != nil {
		t.Fatalf("NewSecretBox 应成功: %v", err)
	}
	// GCM 每次 Seal 用随机 nonce：同一明文两次加密结果应不同
	s1, err := box.Seal("same-plaintext")
	if err != nil {
		t.Fatalf("Seal1: %v", err)
	}
	s2, err := box.Seal("same-plaintext")
	if err != nil {
		t.Fatalf("Seal2: %v", err)
	}
	if s1 == s2 {
		t.Fatal("同一明文两次加密应因随机 nonce 而不同")
	}
	// 两者都能正确解密
	for i, s := range []string{s1, s2} {
		got, err := box.Open(s)
		if err != nil || got != "same-plaintext" {
			t.Fatalf("第 %d 次密文解密异常: got=%q err=%v", i+1, got, err)
		}
	}
}

func TestSecretBox_EmptyPlaintext(t *testing.T) {
	box, err := NewSecretBox("my-master-secret")
	if err != nil {
		t.Fatalf("NewSecretBox 应成功: %v", err)
	}
	// 空明文也能正常往返（GCM 允许空明文）
	sealed, err := box.Seal("")
	if err != nil {
		t.Fatalf("空明文 Seal 应成功: %v", err)
	}
	got, err := box.Open(sealed)
	if err != nil {
		t.Fatalf("空明文 Open 应成功: %v", err)
	}
	if got != "" {
		t.Fatalf("空明文应还原为空串，got %q", got)
	}
}

func TestSecretBox_NewEmptyMasterKeyFails(t *testing.T) {
	// 异常：空主密钥必须报错
	if _, err := NewSecretBox(""); err == nil {
		t.Fatal("空主密钥应返回错误")
	}
}

func TestSecretBox_OpenInvalidBase64(t *testing.T) {
	box, err := NewSecretBox("my-master-secret")
	if err != nil {
		t.Fatalf("NewSecretBox 应成功: %v", err)
	}
	// 异常：非 base64 输入应报错
	if _, err := box.Open("!!!not-base64!!!"); err == nil {
		t.Fatal("非法 base64 应返回错误")
	}
}

func TestSecretBox_OpenTruncatedCiphertext(t *testing.T) {
	box, err := NewSecretBox("my-master-secret")
	if err != nil {
		t.Fatalf("NewSecretBox 应成功: %v", err)
	}
	// 异常：密文长度不足（<= nonce 大小）应报错
	// 构造一个极短的合法 base64，但长度不足以容纳 nonce + 密文
	short := base64.StdEncoding.EncodeToString([]byte{1, 2, 3})
	if _, err := box.Open(short); err == nil {
		t.Fatal("过短密文应返回错误")
	}
}

func TestSecretBox_OpenWrongMasterKey(t *testing.T) {
	boxA, err := NewSecretBox("master-A")
	if err != nil {
		t.Fatalf("NewSecretBox A 应成功: %v", err)
	}
	boxB, err := NewSecretBox("master-B")
	if err != nil {
		t.Fatalf("NewSecretBox B 应成功: %v", err)
	}

	sealed, err := boxA.Seal("secret-data")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	// 异常：换主密钥后无法解密（对应 JWT_SECRET 更换的场景）
	_, err = boxB.Open(sealed)
	if err == nil {
		t.Fatal("用错误主密钥解密应失败")
	}
	// 错误信息应提示可能是 JWT_SECRET 更换
	if !strings.Contains(err.Error(), "JWT_SECRET") {
		t.Fatalf("解密失败应提示 JWT_SECRET，got %q", err.Error())
	}
}

func TestSecretBox_OpenTamperedCiphertext(t *testing.T) {
	box, err := NewSecretBox("my-master-secret")
	if err != nil {
		t.Fatalf("NewSecretBox 应成功: %v", err)
	}
	sealed, err := box.Seal("integrity-check")
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	// 解码后篡改认证 tag（GCM 末尾 16 字节），再重新编码：
	// 直接改动密文字节（而非翻转 base64 冗余比特），GCM 完整性校验必然失败。
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		t.Fatalf("解码密文失败: %v", err)
	}
	// 翻转最后一个字节，落在认证 tag 上
	raw[len(raw)-1] ^= 0xFF
	tampered := base64.StdEncoding.EncodeToString(raw)

	if _, err := box.Open(tampered); err == nil {
		t.Fatal("篡改后的密文应解密失败（GCM 完整性校验）")
	}
}
