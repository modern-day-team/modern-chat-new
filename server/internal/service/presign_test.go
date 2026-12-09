package service

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
)

var presignKeyRe = regexp.MustCompile(`^\d{4}/\d{2}/[a-z0-9]+\.(png|jpg|gif|webp|mp3|m4a|aac|ogg|opus|wav|webm|mp4|mov|m4v|pdf|bin|txt|zip)$`)

func TestPresignKeyFromName(t *testing.T) {
	key, contentType, err := PresignKey("my photo.PNG", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !presignKeyRe.MatchString(key) {
		t.Fatalf("key %q does not match the 年/月/随机串 rule", key)
	}
	if !strings.HasSuffix(key, ".png") {
		t.Fatalf("key %q should keep the lower-cased extension", key)
	}
	if contentType != "image/png" {
		t.Fatalf("contentType = %q, want image/png", contentType)
	}
}

func TestPresignKeyStripsPathAndName(t *testing.T) {
	key, _, err := PresignKey("../../etc/passwd.png", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(key, "..") || strings.Contains(key, "passwd") || strings.Contains(key, "etc") {
		t.Fatalf("key %q must not contain client path or filename", key)
	}
}

func TestPresignKeyRejectsUnknownExtension(t *testing.T) {
	if _, _, err := PresignKey("payload.exe", "application/octet-stream"); err == nil {
		t.Fatal("expected an error for a non-whitelisted extension")
	}
}

func TestPresignKeySupportsMedia(t *testing.T) {
	cases := []struct {
		name        string
		contentType string
		wantExt     string
		wantType    string
	}{
		{"clip.MP4", "video/mp4", ".mp4", "video/mp4"},
		{"voice.webm", "audio/webm", ".webm", "audio/webm"},
		{"voice.m4a", "audio/mp4", ".m4a", "audio/mp4"},
		{"sticker.png", "image/png", ".png", "image/png"},
	}
	for _, c := range cases {
		key, contentType, err := PresignKey(c.name, c.contentType)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", c.name, err)
		}
		if !strings.HasSuffix(key, c.wantExt) || contentType != c.wantType {
			t.Fatalf("%s: key=%q type=%q, want ext=%s type=%s", c.name, key, contentType, c.wantExt, c.wantType)
		}
	}
}

func TestPresignKeyUsesContentTypeWhenNameHasNoExtension(t *testing.T) {
	key, contentType, err := PresignKey("blob", "image/jpeg")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasSuffix(key, ".jpg") {
		t.Fatalf("key %q should get .jpg from image/jpeg", key)
	}
	if contentType != "image/jpeg" {
		t.Fatalf("contentType = %q, want image/jpeg", contentType)
	}
}

func TestPresignKeyRequiresType(t *testing.T) {
	if _, _, err := PresignKey("blob", ""); err == nil {
		t.Fatal("expected an error when neither extension nor content type is known")
	}
}

func TestClampPresignTTL(t *testing.T) {
	if got := clampPresignTTL(0); got != DefaultPresignTTL {
		t.Fatalf("clampPresignTTL(0) = %v, want %v", got, DefaultPresignTTL)
	}
	if got := clampPresignTTL(30 * 24 * time.Hour); got != MaxPresignTTL {
		t.Fatalf("clampPresignTTL(30d) = %v, want %v", got, MaxPresignTTL)
	}
	if got := clampPresignTTL(5 * time.Minute); got != 5*time.Minute {
		t.Fatalf("clampPresignTTL(5m) = %v, want 5m", got)
	}
}

func TestLocalStoragePresignUnsupported(t *testing.T) {
	var l LocalStorage
	_, err := l.PresignPut(context.Background(), "2026/01/abc.jpg", "image/jpeg", time.Minute)
	if !errors.Is(err, ErrPresignNotSupported) {
		t.Fatalf("err = %v, want ErrPresignNotSupported", err)
	}
	_, _, err = l.PresignPost(context.Background(), "2026/01/abc.jpg", "image/jpeg", 1, 1<<20, time.Minute)
	if !errors.Is(err, ErrPresignNotSupported) {
		t.Fatalf("PresignPost err = %v, want ErrPresignNotSupported", err)
	}
}

func TestLocalStoragePublicURL(t *testing.T) {
	var l LocalStorage
	l.baseURL = "/media"
	if got := l.PublicURL("/2026/01/abc.jpg"); got != "/media/2026/01/abc.jpg" {
		t.Fatalf("PublicURL = %q", got)
	}
}
