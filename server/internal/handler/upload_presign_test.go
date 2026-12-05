package handler

import (
	"os"
	"strings"
	"testing"
)

func TestPresignKindMax(t *testing.T) {
	const imageMax, fileMax = 5 << 20, 50 << 20
	cases := []struct {
		kind string
		want int64
		ok   bool
	}{
		{"image", imageMax, true},
		{"file", fileMax, true},
		{"video", 0, false},
		{"audio", 0, false},
		{"", 0, false},
	}
	for _, c := range cases {
		got, ok := presignKindMax(c.kind, imageMax, fileMax)
		if ok != c.ok || got != c.want {
			t.Fatalf("presignKindMax(%q) = (%d, %v), want (%d, %v)", c.kind, got, ok, c.want, c.ok)
		}
	}
}

func TestValidatePresignSize(t *testing.T) {
	const imageMax, fileMax = 5 << 20, 50 << 20

	if _, msg := validatePresign("image", imageMax, imageMax, fileMax); msg != "" {
		t.Fatalf("exactly at the limit must pass, got %q", msg)
	}
	if _, msg := validatePresign("image", imageMax+1, imageMax, fileMax); msg == "" {
		t.Fatal("one byte above the image limit must be rejected")
	}
	if _, msg := validatePresign("file", fileMax+1, imageMax, fileMax); msg == "" {
		t.Fatal("one byte above the file limit must be rejected")
	}
	if _, msg := validatePresign("image", 0, imageMax, fileMax); msg == "" {
		t.Fatal("size 0 must be rejected")
	}
	if _, msg := validatePresign("video", 1, imageMax, fileMax); msg == "" {
		t.Fatal("video must not be accepted for presign")
	}
}

// 路由存在性：presign 必须挂在鉴权路由组上，否则任何匿名请求都能拿上传地址。
func TestPresignRouteRegistered(t *testing.T) {
	b, err := os.ReadFile("../router/router.go")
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
