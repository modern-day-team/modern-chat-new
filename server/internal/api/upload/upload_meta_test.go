package upload

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

type ownedMetaStorage struct{ *fakeStorageWithInspector }

func (ownedMetaStorage) Owns(raw string) bool {
	return !strings.Contains(raw, "..") && strings.HasPrefix(raw, "https://cdn.example.com/")
}

func TestUploadMetaReturnsOwnedObjectSize(t *testing.T) {
	st := ownedMetaStorage{&fakeStorageWithInspector{&fakeStorage{statSize: 123456}}}
	h := newTestUploadHandler(st, store.DefaultOps())
	target := "/api/upload/meta?url=" + url.QueryEscape("https://cdn.example.com/2026/12/a.mp4")
	c, w := newTestContext(http.MethodGet, target, "")
	h.Meta(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	if got := decodeBody(t, w)["size"]; got != float64(123456) {
		t.Fatalf("size = %v, want 123456", got)
	}
}

func TestUploadMetaRejectsForeignOrLocalURL(t *testing.T) {
	h := newTestUploadHandler(ownedMetaStorage{&fakeStorageWithInspector{&fakeStorage{statSize: 123}}}, store.DefaultOps())
	for _, raw := range []string{"", "https://evil.example/x.mp4", "/uploads/2026/12/a.mp4", "https://cdn.example.com/../x"} {
		c, w := newTestContext(http.MethodGet, "/api/upload/meta?url="+url.QueryEscape(raw), "")
		h.Meta(c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("url=%q status=%d body=%s", raw, w.Code, w.Body.String())
		}
	}
}

func TestUploadMetaRequiresObjectStorageInspector(t *testing.T) {
	h := newTestUploadHandler(plainStorage{}, store.DefaultOps())
	c, w := newTestContext(http.MethodGet, "/api/upload/meta?url="+url.QueryEscape("https://cdn.example.com/a.mp4"), "")
	h.Meta(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestUploadMetaDoesNotLeakStorageErrors(t *testing.T) {
	st := ownedMetaStorage{&fakeStorageWithInspector{&fakeStorage{statErr: http.ErrHandlerTimeout}}}
	h := newTestUploadHandler(st, store.DefaultOps())
	c, w := newTestContext(http.MethodGet, "/api/upload/meta?url="+url.QueryEscape("https://cdn.example.com/a.mp4"), "")
	h.Meta(c)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}
