package admin

import (
	sqldriver "database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/dbkit"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// 后台群聊接口测试。
//
// 本机没有 MySQL、go.mod 里也没有 sqlite 驱动，所以用 dbkit 的假驱动：GORM 照常
// 拼 SQL 并把结果扫描进 struct，我们断言
//   1. 生成的 SQL 与绑定参数（type=2 过滤、LIKE 转义、游标、无 admin_deleted 过滤）；
//   2. 最终的 JSON 形状严格等于 docs/architecture/旧站迁移方案.md §8。
//
// 真实的 MySQL 语法/索引行为仍然需要集成环境验证（见汇报中的遗留风险）。

var adminGroupsTestNow = time.Date(2026, 11, 1, 8, 30, 0, 0, time.UTC)

func newAdminGroupsTestRouter(t *testing.T, queries []dbkit.Query) (*gin.Engine, *dbkit.Calls) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, calls := dbkit.Open(t, queries)
	h := NewAdminGroupsHandler(store.NewConversationStore(db), store.NewMessageStore(db))
	r := gin.New()
	r.GET("/groups", h.Groups)
	r.GET("/groups/:id", h.GroupDetail)
	r.GET("/groups/:id/messages", h.GroupMessages)
	return r, calls
}

func doAdminGroupsRequest(t *testing.T, r *gin.Engine, path string) (int, []byte) {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	r.ServeHTTP(w, req)
	return w.Code, w.Body.Bytes()
}

func decodeError(t *testing.T, body []byte) string {
	t.Helper()
	var got struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %v, body=%s", err, body)
	}
	return got.Error
}

// 以下 dbkit.Query 构造器按 SQL 特征区分 store 里的各条查询。

func countQuery(total int64) dbkit.Query {
	return dbkit.Query{
		Match:   func(sql string) bool { return strings.HasPrefix(strings.TrimSpace(sql), "SELECT count(*)") },
		Columns: []string{"count(*)"},
		Rows:    [][]sqldriver.Value{{total}},
	}
}

func groupListQuery(rows ...[]sqldriver.Value) dbkit.Query {
	return dbkit.Query{
		Match: func(sql string) bool {
			return strings.Contains(sql, "FROM conversations c") && !strings.Contains(sql, "c.id = ?")
		},
		Columns: []string{"id", "name", "owner_id", "owner_name", "member_count", "message_count", "created_at"},
		Rows:    rows,
	}
}

func groupDetailQuery(rows ...[]sqldriver.Value) dbkit.Query {
	return dbkit.Query{
		Match: func(sql string) bool {
			return strings.Contains(sql, "FROM conversations c") && strings.Contains(sql, "c.id = ?")
		},
		Columns: []string{"id", "name", "owner_id", "owner_name", "member_count", "message_count", "created_at", "announcement"},
		Rows:    rows,
	}
}

func groupMembersQuery(rows ...[]sqldriver.Value) dbkit.Query {
	return dbkit.Query{
		Match:   func(sql string) bool { return strings.Contains(sql, "FROM conversation_members cm") },
		Columns: []string{"user_id", "username", "nickname", "role", "joined_at"},
		Rows:    rows,
	}
}

func conversationByIDQuery(rows ...[]sqldriver.Value) dbkit.Query {
	return dbkit.Query{
		Match:   func(sql string) bool { return strings.Contains(sql, "FROM `conversations`") },
		Columns: []string{"id", "type", "name", "owner_id", "created_at", "announcement"},
		Rows:    rows,
	}
}

func groupMessagesQuery(rows ...[]sqldriver.Value) dbkit.Query {
	return dbkit.Query{
		Match:   func(sql string) bool { return strings.Contains(sql, "FROM messages m") },
		Columns: []string{"id", "sender_id", "sender_name", "content", "msg_type", "created_at", "is_recalled", "admin_deleted"},
		Rows:    rows,
	}
}

func assertArgs(t *testing.T, what string, got, want []sqldriver.Value) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s 参数个数 = %d %v, want %d %v", what, len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s 参数[%d] = %#v, want %#v（全部参数 %v）", what, i, got[i], want[i], got)
		}
	}
}

// 列表：SQL 过滤 type=2、LIKE 转义、分页参数、JSON 形状。
func TestAdminGroupsList(t *testing.T) {
	r, calls := newAdminGroupsTestRouter(t, []dbkit.Query{
		countQuery(2),
		groupListQuery([]sqldriver.Value{int64(3), "测试群", int64(1), "群主甲", int64(2), int64(5), adminGroupsTestNow}),
	})

	code, body := doAdminGroupsRequest(t, r, "/groups?q="+url.QueryEscape("50%_")+"&page=3&size=50")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}

	got := calls.All()
	if len(got) != 2 {
		t.Fatalf("应只发 2 条查询（COUNT + 列表），实际 %d: %+v", len(got), got)
	}
	// 关键词里的 % 和 _ 必须转义，否则会变成通配符。
	pattern := "%50!%!_%"
	assertArgs(t, "COUNT", got[0].Args, []sqldriver.Value{int64(2), pattern})
	assertArgs(t, "列表", got[1].Args, []sqldriver.Value{int64(2), pattern, int64(50), int64(100)})
	if !strings.Contains(got[1].Query, "ORDER BY c.id DESC") {
		t.Errorf("列表应按 id 倒序: %s", got[1].Query)
	}
	// likeEscape 用 ! 作转义符，所有 LIKE 必须显式带 ESCAPE '!'，否则 % / _ 不会被转义。
	if !strings.Contains(got[0].Query, "ESCAPE '!'") || !strings.Contains(got[1].Query, "ESCAPE '!'") {
		t.Errorf("LIKE 条件缺少 ESCAPE '!': count=%s list=%s", got[0].Query, got[1].Query)
	}

	var resp struct {
		Total int64 `json:"total"`
		Items []struct {
			ID           uint      `json:"id"`
			Name         string    `json:"name"`
			OwnerID      uint      `json:"ownerId"`
			OwnerName    string    `json:"ownerName"`
			MemberCount  int       `json:"memberCount"`
			MessageCount int       `json:"messageCount"`
			CreatedAt    time.Time `json:"createdAt"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("JSON 解析失败: %v, body = %s", err, body)
	}
	if resp.Total != 2 || len(resp.Items) != 1 {
		t.Fatalf("total=%d items=%d, want 2/1（body=%s）", resp.Total, len(resp.Items), body)
	}
	item := resp.Items[0]
	if item.ID != 3 || item.Name != "测试群" || item.OwnerID != 1 || item.OwnerName != "群主甲" ||
		item.MemberCount != 2 || item.MessageCount != 5 || !item.CreatedAt.Equal(adminGroupsTestNow) {
		t.Errorf("列表行字段不符: %+v", item)
	}
}

// 空列表必须序列化成 []，不能是 null（前端表格直接 v-for）。
func TestAdminGroupsListEmptyReturnsArray(t *testing.T) {
	r, _ := newAdminGroupsTestRouter(t, []dbkit.Query{
		countQuery(0),
		groupListQuery(),
	})

	code, body := doAdminGroupsRequest(t, r, "/groups")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if !strings.Contains(string(body), `"items":[]`) || !strings.Contains(string(body), `"total":0`) {
		t.Errorf("空列表应返回 {\"total\":0,\"items\":[]}, got %s", body)
	}
}

// 分页边界：page>=1、size 1..100 默认 20，超大 page 不能让 OFFSET 溢出成负数。
func TestAdminGroupsPaginationClamp(t *testing.T) {
	cases := []struct {
		name string
		path string
		want []sqldriver.Value // 列表查询的绑定参数（type, size[, offset]）
	}{
		{"默认", "/groups", []sqldriver.Value{int64(2), int64(20)}},
		{"page=0 兜底为 1", "/groups?page=0", []sqldriver.Value{int64(2), int64(20)}},
		{"page 非数字", "/groups?page=abc", []sqldriver.Value{int64(2), int64(20)}},
		{"size=0 回退默认", "/groups?size=0", []sqldriver.Value{int64(2), int64(20)}},
		{"size=101 回退默认", "/groups?size=101", []sqldriver.Value{int64(2), int64(20)}},
		{"size 上限 100", "/groups?page=2&size=100", []sqldriver.Value{int64(2), int64(100), int64(100)}},
		{"负 page 兜底为 1", "/groups?page=-3", []sqldriver.Value{int64(2), int64(20)}},
		{"超大 page 不溢出", "/groups?page=9223372036854775807&size=20",
			[]sqldriver.Value{int64(2), int64(20), int64(9223372036854775780)}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, calls := newAdminGroupsTestRouter(t, []dbkit.Query{countQuery(0), groupListQuery()})
			code, body := doAdminGroupsRequest(t, r, tc.path)
			if code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", code, body)
			}
			got := calls.All()
			if len(got) != 2 {
				t.Fatalf("列表应发 2 条查询，实际 %d", len(got))
			}
			assertArgs(t, "列表", got[1].Args, tc.want)
		})
	}
}

// 详情：顶层对象 + 成员列表 + 公告，两条查询。
func TestAdminGroupDetail(t *testing.T) {
	r, calls := newAdminGroupsTestRouter(t, []dbkit.Query{
		groupDetailQuery([]sqldriver.Value{int64(3), "测试群", int64(1), "群主甲", int64(2), int64(5), adminGroupsTestNow, "群公告"}),
		groupMembersQuery(
			[]sqldriver.Value{int64(1), "owner1", "群主甲", "owner", adminGroupsTestNow},
			[]sqldriver.Value{int64(2), "u2", "", "member", adminGroupsTestNow.Add(time.Hour)},
		),
	})

	code, body := doAdminGroupsRequest(t, r, "/groups/3")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	got := calls.All()
	if len(got) != 2 {
		t.Fatalf("详情应只发 2 条查询（群 + 成员），实际 %d", len(got))
	}
	assertArgs(t, "群详情", got[0].Args, []sqldriver.Value{int64(3), int64(2), int64(1)})
	assertArgs(t, "成员", got[1].Args, []sqldriver.Value{int64(3)})

	var resp struct {
		ID           uint      `json:"id"`
		Name         string    `json:"name"`
		OwnerID      uint      `json:"ownerId"`
		OwnerName    string    `json:"ownerName"`
		MemberCount  int       `json:"memberCount"`
		MessageCount int       `json:"messageCount"`
		CreatedAt    time.Time `json:"createdAt"`
		Announcement string    `json:"announcement"`
		Members      []struct {
			UserID   uint      `json:"userId"`
			Username string    `json:"username"`
			Nickname string    `json:"nickname"`
			Role     string    `json:"role"`
			JoinedAt time.Time `json:"joinedAt"`
		} `json:"members"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("JSON 解析失败: %v, body = %s", err, body)
	}
	if resp.ID != 3 || resp.Name != "测试群" || resp.OwnerID != 1 || resp.OwnerName != "群主甲" ||
		resp.MemberCount != 2 || resp.MessageCount != 5 || !resp.CreatedAt.Equal(adminGroupsTestNow) ||
		resp.Announcement != "群公告" {
		t.Errorf("群详情字段不符: %+v", resp)
	}
	if len(resp.Members) != 2 {
		t.Fatalf("members = %d, want 2（body=%s）", len(resp.Members), body)
	}
	if m := resp.Members[0]; m.UserID != 1 || m.Username != "owner1" || m.Nickname != "群主甲" ||
		m.Role != "owner" || !m.JoinedAt.Equal(adminGroupsTestNow) {
		t.Errorf("成员[0]字段不符: %+v", m)
	}
	if m := resp.Members[1]; m.UserID != 2 || m.Username != "u2" || m.Nickname != "" || m.Role != "member" {
		t.Errorf("成员[1]字段不符: %+v", m)
	}
}

// 不存在 / 非群聊：详情返回 404，且不再查成员表。
func TestAdminGroupDetailNotFound(t *testing.T) {
	r, calls := newAdminGroupsTestRouter(t, []dbkit.Query{groupDetailQuery()})

	code, body := doAdminGroupsRequest(t, r, "/groups/404")
	if code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if msg := decodeError(t, body); msg != "群聊不存在" {
		t.Errorf("error = %q, want 群聊不存在", msg)
	}
	if n := calls.Len(); n != 1 {
		t.Errorf("404 时不应再查成员表，实际查询 %d 条", n)
	}
}

// 消息：游标 + 搜索 + hasMore + 被管理员删除的消息不过滤。
func TestAdminGroupMessages(t *testing.T) {
	r, calls := newAdminGroupsTestRouter(t, []dbkit.Query{
		conversationByIDQuery([]sqldriver.Value{int64(3), int64(2), "测试群", int64(1), adminGroupsTestNow, ""}),
		groupMessagesQuery(
			[]sqldriver.Value{int64(905), int64(2), "xmh", "hello", "text", adminGroupsTestNow, int64(0), int64(0)},
			[]sqldriver.Value{int64(904), int64(3), "其它人", "被管理员删除的内容", "text", adminGroupsTestNow, int64(0), int64(1)},
			[]sqldriver.Value{int64(903), int64(2), "xmh", "撤回的消息", "text", adminGroupsTestNow, int64(1), int64(0)},
		),
	})

	code, body := doAdminGroupsRequest(t, r, "/groups/3/messages?before=900&size=2&q="+url.QueryEscape("xmh"))
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	got := calls.All()
	if len(got) != 2 {
		t.Fatalf("应发 2 条查询（会话校验 + 消息），实际 %d", len(got))
	}
	msgQuery := got[1]
	if !strings.Contains(msgQuery.Query, "m.id < ?") {
		t.Errorf("游标条件缺失: %s", msgQuery.Query)
	}
	if !strings.Contains(msgQuery.Query, "m.content LIKE ? ESCAPE '!' OR u.username LIKE ? ESCAPE '!'") {
		t.Errorf("搜索应同时匹配内容与发送者用户名，且 LIKE 带 ESCAPE: %s", msgQuery.Query)
	}
	// admin_deleted_at 只能出现在 SELECT 表达式里；WHERE 里不能再过滤，否则管理员看不到被删内容。
	if n := strings.Count(msgQuery.Query, "admin_deleted_at"); n != 1 {
		t.Errorf("admin_deleted_at 出现 %d 次，应只在 SELECT 里出现 1 次: %s", n, msgQuery.Query)
	}
	assertArgs(t, "消息", msgQuery.Args,
		[]sqldriver.Value{int64(3), int64(900), "%xmh%", "%xmh%", int64(3)})

	var resp struct {
		Items []struct {
			ID           uint      `json:"id"`
			SenderID     uint      `json:"senderId"`
			SenderName   string    `json:"senderName"`
			Content      string    `json:"content"`
			MsgType      string    `json:"msgType"`
			CreatedAt    time.Time `json:"createdAt"`
			IsRecalled   bool      `json:"isRecalled"`
			AdminDeleted bool      `json:"adminDeleted"`
		} `json:"items"`
		HasMore bool `json:"hasMore"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("JSON 解析失败: %v, body = %s", err, body)
	}
	if len(resp.Items) != 2 || !resp.HasMore {
		t.Fatalf("items=%d hasMore=%v, want 2/true（body=%s）", len(resp.Items), resp.HasMore, body)
	}
	if m := resp.Items[0]; m.ID != 905 || m.SenderID != 2 || m.SenderName != "xmh" ||
		m.Content != "hello" || m.MsgType != "text" || m.IsRecalled || m.AdminDeleted {
		t.Errorf("消息[0]字段不符: %+v", m)
	}
	if m := resp.Items[1]; m.ID != 904 || !m.AdminDeleted || m.Content != "被管理员删除的内容" {
		t.Errorf("被管理员删除的消息应原样返回且 adminDeleted=true: %+v", m)
	}
}

// 单聊不能通过后台群聊接口读到消息。
func TestAdminGroupMessagesRejectsNonGroup(t *testing.T) {
	r, calls := newAdminGroupsTestRouter(t, []dbkit.Query{
		conversationByIDQuery([]sqldriver.Value{int64(7), int64(1), "", int64(0), adminGroupsTestNow, ""}),
	})

	code, body := doAdminGroupsRequest(t, r, "/groups/7/messages")
	if code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if msg := decodeError(t, body); msg != "群聊不存在" {
		t.Errorf("error = %q, want 群聊不存在", msg)
	}
	if n := calls.Len(); n != 1 {
		t.Errorf("非群聊时不应再查消息表，实际查询 %d 条", n)
	}
}

func TestAdminGroupMessagesNotFound(t *testing.T) {
	r, _ := newAdminGroupsTestRouter(t, []dbkit.Query{conversationByIDQuery()})

	code, body := doAdminGroupsRequest(t, r, "/groups/9/messages")
	if code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if msg := decodeError(t, body); msg != "群聊不存在" {
		t.Errorf("error = %q, want 群聊不存在", msg)
	}
}

// :id 非法（非数字 / 0）直接 400，不查库。
func TestAdminGroupInvalidID(t *testing.T) {
	for _, path := range []string{"/groups/abc", "/groups/0", "/groups/-1", "/groups/1.5"} {
		r, calls := newAdminGroupsTestRouter(t, nil)
		code, body := doAdminGroupsRequest(t, r, path)
		if code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400（body=%s）", path, code, body)
			continue
		}
		if msg := decodeError(t, body); msg != "群聊 id 不合法" {
			t.Errorf("%s: error = %q", path, msg)
		}
		if n := calls.Len(); n != 0 {
			t.Errorf("%s: 非法 id 不应查库，实际查询 %d 条", path, n)
		}
	}
}
