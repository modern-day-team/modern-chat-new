package chat

import (
	sqldriver "database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/dbkit"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// GET /api/conversations/:id/read-cursors 的契约测试：
// 成员可拿到各成员已读游标；非成员 403 且不泄露游标；会话不存在 404；非法 id 400。

func readCursorsConvQuery() dbkit.Query {
	return dbkit.Contains("FROM `conversations`", []string{"id", "type"},
		[]sqldriver.Value{int64(3), int64(1)})
}

func readCursorsMemberQuery() dbkit.Query {
	return dbkit.Contains("FROM `conversation_members`", []string{"id", "conversation_id", "user_id", "role"},
		[]sqldriver.Value{int64(7), int64(3), int64(3), "member"})
}

func readCursorsQuery() dbkit.Query {
	return dbkit.Contains("FROM `user_conversations`", []string{"user_id", "cursor"},
		[]sqldriver.Value{int64(2), int64(98)},
		[]sqldriver.Value{int64(3), int64(98)},
	)
}

func newReadCursorsRouter(t *testing.T, uid uint, queries []dbkit.Query) (*gin.Engine, *dbkit.Calls) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, calls := dbkit.Open(t, queries)
	h := NewConversationHandler(nil, nil, store.NewConversationStore(db), nil, nil, nil, nil)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("user", &model.User{ID: uid})
		c.Next()
	})
	r.GET("/conversations/:id/read-cursors", h.ReadCursors)
	return r, calls
}

func getReadCursors(r *gin.Engine, path string) (int, string) {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w.Code, w.Body.String()
}

func TestReadCursorsReturnsMemberCursors(t *testing.T) {
	r, _ := newReadCursorsRouter(t, 3, []dbkit.Query{
		readCursorsConvQuery(), readCursorsMemberQuery(), readCursorsQuery(),
	})
	code, body := getReadCursors(r, "/conversations/3/read-cursors")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", code, body)
	}
	var resp struct {
		Cursors map[string]uint64 `json:"cursors"`
	}
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v body=%s", err, body)
	}
	if len(resp.Cursors) != 2 || resp.Cursors["2"] != 98 || resp.Cursors["3"] != 98 {
		t.Fatalf("cursors = %v, want map[2:98 3:98]", resp.Cursors)
	}
}

func TestReadCursorsRejectsNonMember(t *testing.T) {
	r, calls := newReadCursorsRouter(t, 9, []dbkit.Query{
		readCursorsConvQuery(),
		dbkit.Contains("FROM `conversation_members`", []string{"id", "conversation_id", "user_id", "role"}),
	})
	code, body := getReadCursors(r, "/conversations/3/read-cursors")
	if code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403, body=%s", code, body)
	}
	// 非成员不得读到任何人的已读游标：不能下发 user_conversations 查询
	for _, q := range calls.All() {
		if strings.Contains(q.Query, "user_conversations") {
			t.Fatalf("非成员不应查询已读游标: %s", q.Query)
		}
	}
}

func TestReadCursorsNotFoundAndBadID(t *testing.T) {
	r, _ := newReadCursorsRouter(t, 3, []dbkit.Query{
		dbkit.Contains("FROM `conversations`", []string{"id", "type"}),
	})
	if code, body := getReadCursors(r, "/conversations/3/read-cursors"); code != http.StatusNotFound {
		t.Fatalf("会话不存在 status = %d, want 404, body=%s", code, body)
	}

	r2, calls2 := newReadCursorsRouter(t, 3, nil)
	if code, body := getReadCursors(r2, "/conversations/abc/read-cursors"); code != http.StatusBadRequest {
		t.Fatalf("非法 id status = %d, want 400, body=%s", code, body)
	}
	if calls2.Len() != 0 {
		t.Fatalf("非法 id 不应触发任何查询，实际 %d 次", calls2.Len())
	}
}
