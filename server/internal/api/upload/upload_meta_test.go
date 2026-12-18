package upload

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

type ownedMetaStorage struct {
	*fakeStorageWithInspector
	keys []string
}

func (s *ownedMetaStorage) Owns(raw string) bool {
	return !strings.Contains(raw, "..") && strings.HasPrefix(raw, "https://cdn.example.com/")
}

func (s *ownedMetaStorage) StatObject(ctx context.Context, key string) (service.ObjectStat, error) {
	s.keys = append(s.keys, key)
	return s.fakeStorageWithInspector.StatObject(ctx, key)
}

func metaStorageForTest(size int64, statErr error) *ownedMetaStorage {
	return &ownedMetaStorage{&fakeStorageWithInspector{&fakeStorage{statSize: size, statErr: statErr}}, nil}
}

func TestUploadMetaReturnsOwnedObjectSize(t *testing.T) {
	st := metaStorageForTest(123456, nil)
	h := newTestUploadHandler(st, store.DefaultOps())
	target := "/api/upload/meta?url=" + url.QueryEscape("https://cdn.example.com/2026/12/a%20b.mp4")
	c, w := newTestContext(http.MethodGet, target, "")
	h.Meta(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	if got := decodeBody(t, w)["size"]; got != float64(123456) {
		t.Fatalf("size = %v, want 123456", got)
	}
	if !reflect.DeepEqual(st.keys, []string{"2026/12/a b.mp4"}) {
		t.Fatalf("object keys = %#v", st.keys)
	}
}

func TestUploadMetaRejectsForeignOrLocalURL(t *testing.T) {
	st := metaStorageForTest(123, nil)
	h := newTestUploadHandler(st, store.DefaultOps())
	for _, raw := range []string{
		"", "https://evil.example/x.mp4", "/uploads/2026/12/a.mp4", "https://cdn.example.com/../x",
		"https://cdn.example.com/%2e%2e/x", "https://cdn.example.com/2026/%2e%2e/x", "https://cdn.example.com/2026/%252e%252e/x", "https://cdn.example.com/a%5c..%5cb.mp4",
		"https://cdn.example.com/%2Fetc%2Fpasswd", "https://cdn.example.com/2026//x.mp4", "https://cdn.example.com/a%00.mp4",
	} {
		c, w := newTestContext(http.MethodGet, "/api/upload/meta?url="+url.QueryEscape(raw), "")
		h.Meta(c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("url=%q status=%d body=%s", raw, w.Code, w.Body.String())
		}
	}
	if len(st.keys) != 0 {
		t.Fatalf("unexpected object fetch: %v", st.keys)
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
	h := newTestUploadHandler(metaStorageForTest(0, http.ErrHandlerTimeout), store.DefaultOps())
	c, w := newTestContext(http.MethodGet, "/api/upload/meta?url="+url.QueryEscape("https://cdn.example.com/a.mp4"), "")
	h.Meta(c)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}
