package store

import (
	sqldriver "database/sql/driver"
	"fmt"
	"testing"

	"github.com/modern-day-team/modern-chat-new/server/internal/dbkit"
)

// ReadCursors 从 user_conversations 读出会话各成员的已读游标，
// key 为字符串形式的用户 ID，value 为 last_read_message_id（空值按 0）。
func TestConversationStoreReadCursors(t *testing.T) {
	db, calls := dbkit.Open(t, []dbkit.Query{
		dbkit.Contains("FROM `user_conversations`", []string{"user_id", "cursor"},
			[]sqldriver.Value{int64(2), int64(98)},
			[]sqldriver.Value{int64(3), int64(0)},
		),
	})
	got, err := NewConversationStore(db).ReadCursors(3)
	if err != nil {
		t.Fatalf("ReadCursors: %v", err)
	}
	if len(got) != 2 || got["2"] != 98 || got["3"] != 0 {
		t.Fatalf("cursors = %v, want map[2:98 3:0]", got)
	}
	if calls.Len() != 1 {
		t.Fatalf("期望 1 次查询，实际 %d", calls.Len())
	}
	if q := calls.All()[0]; len(q.Args) != 1 || fmt.Sprint(q.Args[0]) != "3" {
		t.Fatalf("查询参数应为会话 id 3，实际 %v", q.Args)
	}
}
