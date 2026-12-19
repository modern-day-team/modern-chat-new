package upload

import (
	"os"
	"strings"
	"testing"
)

func TestPresignKindMax(t *testing.T) {
	const imageMax, audioMax, fileMax, videoMax = 5 << 20, 3 << 20, 50 << 20, 80 << 20
	cases := []struct {
		kind string
		want int64
		ok   bool
	}{
		{"image", imageMax, true},
		{"audio", audioMax, true},
		{"sticker", 2 << 20, true},
		{"file", fileMax, true},
		{"video", videoMax, true},
		{"", 0, false},
	}
	for _, c := range cases {
		got, ok := presignKindMax(c.kind, imageMax, audioMax, fileMax, videoMax)
		if ok != c.ok || got != c.want {
			t.Fatalf("presignKindMax(%q) = (%d, %v), want (%d, %v)", c.kind, got, ok, c.want, c.ok)
		}
	}
}

func TestValidatePresignSize(t *testing.T) {
	const imageMax, audioMax, fileMax, videoMax = 5 << 20, 3 << 20, 50 << 20, 80 << 20

	if _, msg := validatePresign("image", imageMax, imageMax, audioMax, fileMax, videoMax); msg != "" {
		t.Fatalf("exactly at the limit must pass, got %q", msg)
	}
	if _, msg := validatePresign("image", imageMax+1, imageMax, audioMax, fileMax, videoMax); msg == "" {
		t.Fatal("one byte above the image limit must be rejected")
	}
	if _, msg := validatePresign("file", fileMax+1, imageMax, audioMax, fileMax, videoMax); msg == "" {
		t.Fatal("one byte above the file limit must be rejected")
	}
	if _, msg := validatePresign("image", 0, imageMax, audioMax, fileMax, videoMax); msg == "" {
		t.Fatal("size 0 must be rejected")
	}
	if _, msg := validatePresign("video", videoMax+1, imageMax, audioMax, fileMax, videoMax); msg == "" {
		t.Fatal("one byte above the video limit must be rejected")
	}
	if _, msg := validatePresign("video", videoMax, imageMax, audioMax, fileMax, videoMax); msg != "" {
		t.Fatalf("exactly at the video limit must pass, got %q", msg)
	}
}

// 路由存在性：presign 必须挂在鉴权路由组上，否则任何匿名请求都能拿上传地址。
func TestPresignRouteRegistered(t *testing.T) {
	b, err := os.ReadFile("../../router/router.go")
	if err != nil {
		t.Fatalf("read router.go: %v", err)
	}
	src := string(b)
	if !strings.Contains(src, `"/upload/presign"`) {
		t.Fatal(`router.go does not register "/upload/presign"`)
	}
	line := ""
	for _, l := range strings.Split(src, "\n") {
		if strings.Contains(l, "/upload/presign") {
			line = l
			break
		}
	}
	if !strings.Contains(line, "authed.") {
		t.Fatalf("presign route must live in the authed group, got: %s", line)
	}
	if !strings.Contains(line, "uploadH.Presign") {
		t.Fatalf("presign route must point at uploadH.Presign, got: %s", line)
	}
}

// kind 与解析出的 MIME 必须一致，否则可用 image 的小限额签发视频/任意文件。
func TestValidatePresignType(t *testing.T) {
	cases := []struct {
		kind, mime string
		ok         bool
	}{
		{"image", "image/png", true},
		{"sticker", "image/webp", true},
		{"audio", "audio/webm", true},
		{"video", "video/webm", true},
		{"file", "application/pdf", true},
		{"image", "video/mp4", false},
		{"video", "image/gif", false},
		{"audio", "application/octet-stream", false},
		{"image", "image/svg+xml", false},
		{"sticker", "image/svg+xml", false},
		{"file", "text/html", false},
		{"file", "image/svg+xml", false},
		{"file", "application/json", true},
	}
	for _, c := range cases {
		got := validatePresignType(c.kind, c.mime) == ""
		if got != c.ok {
			t.Fatalf("kind=%s mime=%s ok=%v want=%v", c.kind, c.mime, got, c.ok)
		}
	}
}
