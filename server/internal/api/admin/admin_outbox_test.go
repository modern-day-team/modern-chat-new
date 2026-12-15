package admin

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

type fakeOutbox struct {
	failed []model.MessageOutbox
	replay func(uint64) (bool, error)
}

func (f *fakeOutbox) ListFailed(limit int) ([]model.MessageOutbox, error) {
	if limit > 0 && limit < len(f.failed) {
		return f.failed[:limit], nil
	}
	return f.failed, nil
}
func (f *fakeOutbox) Replay(id uint64) (bool, error) { return f.replay(id) }

func TestFailedOutboxViewHidesPayload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &AdminHandler{outbox: &fakeOutbox{failed: []model.MessageOutbox{{
		ID: 7, MessageID: 99, ConversationID: 3, ClientMsgID: "c-1",
		Status: "failed", Attempts: 10, LastError: "boom",
		RecipientsJSON: "[1,2,3]", PluginPayload: "secret-payload",
		CreatedAt: time.Unix(0, 0).UTC(), UpdatedAt: time.Unix(1, 0).UTC(),
	}}}}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/admin/outbox/failed", nil)
	h.FailedOutbox(c)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := w.Body.String()
	if want := `"conversationId":3`; !contains(body, want) {
		t.Fatalf("missing %s in %s", want, body)
	}
	if contains(body, "secret-payload") || contains(body, "recipientsJson") {
		t.Fatalf("response leaks payload/members: %s", body)
	}
}

func TestReplayOutboxValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &AdminHandler{outbox: &fakeOutbox{replay: func(id uint64) (bool, error) { return id == 5, nil }}}

	// 非法 id
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "abc"}}
	c.Request = httptest.NewRequest(http.MethodPost, "/api/admin/outbox/abc/replay", nil)
	h.ReplayOutbox(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid id status = %d", w.Code)
	}

	// 超出 32 位的 id（2^32）：入口直接拒绝，避免转 uint 时截断
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "4294967296"}}
	c.Request = httptest.NewRequest(http.MethodPost, "/api/admin/outbox/4294967296/replay", nil)
	h.ReplayOutbox(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("overflow id status = %d", w.Code)
	}

	// 非 failed 行：幂等 replayed=false
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "6"}}
	c.Request = httptest.NewRequest(http.MethodPost, "/api/admin/outbox/6/replay", nil)
	h.ReplayOutbox(c)
	if w.Code != http.StatusOK || !contains(w.Body.String(), `"replayed":false`) {
		t.Fatalf("non-failed replay: status=%d body=%s", w.Code, w.Body.String())
	}

	// failed 行：replayed=true
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "id", Value: "5"}}
	c.Request = httptest.NewRequest(http.MethodPost, "/api/admin/outbox/5/replay", nil)
	h.ReplayOutbox(c)
	if w.Code != http.StatusOK || !contains(w.Body.String(), `"replayed":true`) {
		t.Fatalf("failed replay: status=%d body=%s", w.Code, w.Body.String())
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
