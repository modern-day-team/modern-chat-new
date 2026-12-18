package service

import "testing"

// 浏览器直传方式必须是「确定的」：AWS/MinIO/COS 保证支持表单 POST policy，
// 其余 S3 兼容厂商不保证，只能走预签名 PUT；未知/空 ID 按自建（custom）处理。
func TestDirectUploadMethodFor(t *testing.T) {
	cases := []struct {
		provider string
		want     DirectUploadMethod
	}{
		{"cos", DirectMethodPOST},
		{"aws", DirectMethodPOST},
		{"minio", DirectMethodPOST},
		{"custom", DirectMethodPOST},
		{"oss", DirectMethodPUT},
		{"obs", DirectMethodPUT},
		{"bos", DirectMethodPUT},
		{"tos", DirectMethodPUT},
		{"ks3", DirectMethodPUT},
		{"ucloud", DirectMethodPUT},
		// 空串 / 未知 ID：按 custom 处理
		{"", DirectMethodPOST},
		{"unknown-vendor", DirectMethodPOST},
		// 大小写与首尾空格都要能容忍
		{" COS ", DirectMethodPOST},
		{"Oss", DirectMethodPUT},
	}
	for _, c := range cases {
		if got := DirectUploadMethodFor(c.provider); got != c.want {
			t.Errorf("DirectUploadMethodFor(%q) = %q, want %q", c.provider, got, c.want)
		}
	}
}

// S3Storage 的直传方式要跟着提供商走，COSStorage 恒为 POST。
func TestStorageDirectUploadMethod(t *testing.T) {
	if got := (&S3Storage{provider: "oss"}).DirectUploadMethod(); got != DirectMethodPUT {
		t.Fatalf("S3Storage{oss}.DirectUploadMethod() = %q, want PUT", got)
	}
	if got := (&S3Storage{provider: "minio"}).DirectUploadMethod(); got != DirectMethodPOST {
		t.Fatalf("S3Storage{minio}.DirectUploadMethod() = %q, want POST", got)
	}
	if got := (&S3Storage{}).DirectUploadMethod(); got != DirectMethodPOST {
		t.Fatalf("S3Storage{}.DirectUploadMethod() = %q, want POST", got)
	}
	if got := (&COSStorage{}).DirectUploadMethod(); got != DirectMethodPOST {
		t.Fatalf("COSStorage{}.DirectUploadMethod() = %q, want POST", got)
	}
}
