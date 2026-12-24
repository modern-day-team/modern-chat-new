package service

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAvatarStorageIsPublic 头像存储必须落到 dataDir/avatars，且返回 /avatars/ 前缀，
// 这样它才能被 /avatars 公开路由（不挂登录态中间件）读到。
func TestAvatarStorageIsPublic(t *testing.T) {
	dir := t.TempDir()
	s, err := NewAvatarStorage(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Kind(); got != "local" {
		t.Fatalf("kind = %q, want local", got)
	}

	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte("x"), 64)...)
	url, err := s.Save("image", png, MaxImageBytes)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if !strings.HasPrefix(url, "/avatars/") {
		t.Fatalf("avatar url = %q, want /avatars/ prefix", url)
	}
	if !s.Owns(url) {
		t.Fatalf("Owns(%q) = false, want true", url)
	}

	rel := strings.TrimPrefix(url, "/avatars/")
	if _, err := os.Stat(filepath.Join(dir, "avatars", filepath.FromSlash(rel))); err != nil {
		t.Fatalf("saved avatar missing: %v", err)
	}
	// 不能落进受登录态保护的 uploads 目录
	if _, err := os.Stat(filepath.Join(dir, "uploads")); !os.IsNotExist(err) {
		t.Fatalf("avatar storage must not create uploads dir, err=%v", err)
	}

	// 普通上传存储反过来不认识 /avatars/ 前缀，两者互不串味
	up, err := NewLocalStorage(dir)
	if err != nil {
		t.Fatal(err)
	}
	if up.Owns(url) {
		t.Fatalf("uploads storage should not own avatar url %q", url)
	}
}
