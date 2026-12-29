package user

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	sqldriver "database/sql/driver"

	"github.com/modern-day-team/modern-chat-new/server/internal/dbkit"
	"github.com/modern-day-team/modern-chat-new/server/internal/httpx"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// 用户域 handler 契约测试。
//
// 这个包此前没有任何测试文件：Search 的分词/转义口径与 logout-others 的副作用
// （tv+1、会话撤销、踢线）都只靠人工联调保证。这里用 dbkit 的假库断言
// 「下发的 SQL + 绑定参数」与「写回客户端的 JSON」，不改用接口抽象
// （store 是具体类型，改成接口属于另一件事）。

const testUID uint = 7

// searchQuery 预置 Search 的返回行：列顺序与 store.Search 的 Select 一致。
func searchQuery(rows ...[]sqldriver.Value) dbkit.Query {
	return dbkit.Query{
		Match: func(sql string) bool { return strings.Contains(sql, "FROM `users`") && strings.Contains(sql, "LIKE") },
		Columns: []string{
			"id", "username", "nickname", "avatar_color", "avatar_thumb", "avatar",
		},
		Rows: rows,
	}
}

// bumpTokenVersionQuery 预置 BumpTokenVersion 的 UPDATE。
func bumpTokenVersionQuery(affected int64) dbkit.Query {
	return dbkit.ExecOn("UPDATE `users` SET `token_version`", affected)
}

// newUserTestRouter 挂一个已认证上下文（middleware.UserFrom 需要 c.Set("user")）。
// notifier 可选：必须在路由注册前挂进中间件链，否则 handler 取不到（gin 的 Use
// 只影响其后注册的路由）。
func newUserTestRouter(t *testing.T, queries []dbkit.Query, notifier ...httpx.Notifier) (*gin.Engine, *dbkit.Calls, *UserHandler) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, calls := dbkit.Open(t, queries)
	h := NewUserHandler(store.NewUserStore(db))
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("user", &model.User{ID: testUID})
		if len(notifier) > 0 {
			c.Set("notifier", notifier[0])
		}
		c.Next()
	})
	r.GET("/search", h.Search)
	r.POST("/logout-others", h.LogoutOthers)
	return r, calls, h
}

func doUserRequest(t *testing.T, r *gin.Engine, method, path string) (int, []byte) {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w.Code, w.Body.Bytes()
}

func decodeUserError(t *testing.T, body []byte) string {
	t.Helper()
	var got struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %v, body=%s", err, body)
	}
	return got.Error
}

// 关键词长度是 1–50 个字符（按 rune 计，中文算一个），越界直接 400 且不查库。
func TestSearchKeywordValidation(t *testing.T) {
	cases := []struct {
		name string
		kw   string
	}{
		{"空关键词", ""},
		{"只有空格不是空", " "}, // 空格是合法字符，必须放行（下面单独验证）
		{"超长 51 字", strings.Repeat("测", 51)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, calls, _ := newUserTestRouter(t, []dbkit.Query{searchQuery()})
			code, body := doUserRequest(t, r, http.MethodGet, "/search?kw="+url.QueryEscape(tc.kw))
			if tc.name == "只有空格不是空" {
				// 空格关键词合法：必须真的走到查询（不是空白直接返回）
				if code != http.StatusOK {
					t.Fatalf("status = %d, body = %s", code, body)
				}
				if n := calls.Len(); n != 1 {
					t.Errorf("空格关键词应下发 1 条查询，实际 %d", n)
				}
				if strings.TrimSpace(string(body)) != "[]" {
					t.Errorf("空格关键词应返回空数组，实际 %s", body)
				}
				return
			}
			if code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400（body=%s）", code, body)
			}
			if msg := decodeUserError(t, body); !strings.Contains(msg, "1-50") {
				t.Errorf("error = %q, 应说明长度范围", msg)
			}
			if calls.Len() != 0 {
				t.Errorf("关键词非法时不应查库，实际下发 %d 条", calls.Len())
			}
		})
	}
}

// 50 个字符是边界内，必须放行；LIKE 通配符必须转义成 ! 前缀。
func TestSearchEscapesLikeAndCapsLimit(t *testing.T) {
	r, calls, _ := newUserTestRouter(t, []dbkit.Query{searchQuery()})
	// 50 个 → 合法；同时带 % _ ! 三个需要转义的字符
	kw := strings.Repeat("测", 47) + "%_!"
	code, body := doUserRequest(t, r, http.MethodGet, "/search?kw="+url.QueryEscape(kw))
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	all := calls.Queries()
	if len(all) != 1 {
		t.Fatalf("应只发 1 条查询，实际 %d", len(all))
	}
	q := all[0]
	if !strings.Contains(q.Query, "ESCAPE '!'") {
		t.Errorf("LIKE 缺少 ESCAPE '!'：%s", q.Query)
	}
	if !strings.Contains(q.Query, "ORDER BY id ASC") {
		t.Errorf("搜索结果应按 id 升序稳定排序：%s", q.Query)
	}
	pat := "%" + strings.Repeat("测", 47) + "!%!_!!" + "%"
	if len(q.Args) != 3 {
		t.Fatalf("参数个数 = %d %v, want 3 (两个 LIKE + LIMIT)", len(q.Args), q.Args)
	}
	if q.Args[0] != pat || q.Args[1] != pat {
		t.Errorf("LIKE 参数 = %v, want 两处都是 %q", q.Args[:2], pat)
	}
	if q.Args[2] != int64(20) {
		t.Errorf("LIMIT = %v, want 20（搜人结果上限）", q.Args[2])
	}
}

// 结果形状：数组（不是对象），字段是 UserBrief，且空结果序列化成 [] 而不是 null。
func TestSearchReturnsBriefArray(t *testing.T) {
	r, _, _ := newUserTestRouter(t, []dbkit.Query{searchQuery(
		[]sqldriver.Value{uint64(3), "alice", "爱丽丝", "#e4efff", "/uploads/a_t.jpg", "/uploads/a.jpg"},
		[]sqldriver.Value{uint64(4), "bob", "", "#fff", "", ""},
	)})
	code, body := doUserRequest(t, r, http.MethodGet, "/search?kw=alice")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	var got []struct {
		ID          uint   `json:"id"`
		Username    string `json:"username"`
		Nickname    string `json:"nickname"`
		AvatarColor string `json:"avatarColor"`
		AvatarThumb string `json:"avatarThumb"`
		Avatar      string `json:"avatar"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("响应不是数组: %v, body=%s", err, body)
	}
	if len(got) != 2 {
		t.Fatalf("条数 = %d, want 2（body=%s）", len(got), body)
	}
	if got[0].ID != 3 || got[0].Username != "alice" || got[0].Nickname != "爱丽丝" ||
		got[0].AvatarColor != "#e4efff" || got[0].AvatarThumb != "/uploads/a_t.jpg" ||
		got[0].Avatar != "/uploads/a.jpg" {
		t.Errorf("首行字段不符: %+v", got[0])
	}
	// 空的可选字段走 omitempty：不应出现空串键
	if strings.Contains(string(body), `"avatarThumb":""`) {
		t.Errorf("avatarThumb 为空时应省略: %s", body)
	}
}

// 空结果必须是 []：前端直接 v-for，null 会白屏。
func TestSearchEmptyReturnsArray(t *testing.T) {
	r, _, _ := newUserTestRouter(t, []dbkit.Query{searchQuery()})
	code, body := doUserRequest(t, r, http.MethodGet, "/search?kw=nobody")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if strings.TrimSpace(string(body)) != "[]" {
		t.Errorf("空结果应为 []，实际 %s", body)
	}
}

// fakeRevoker 记录 RevokeAll 是否被调用。
type fakeRevoker struct {
	err  error
	uid  uint
	hits int
}

func (f *fakeRevoker) RevokeAll(uid uint) error {
	f.hits++
	f.uid = uid
	return f.err
}

// kickRecorder 只关心 KickUser。
type kickRecorder struct {
	httpx.NoopNotifier
	uid    uint
	reason string
	hits   int
}

func (k *kickRecorder) KickUser(uid uint, reason string) {
	k.hits++
	k.uid = uid
	k.reason = reason
}

// logout-others 的副作用是三条：tv+1（旧 JWT 全失效）、会话行撤销、既有 WS 连接踢掉。
// 只做前两条时旧连接仍能收发消息，所以这里逐条断言。
func TestLogoutOthersBumpsRevokesAndKicks(t *testing.T) {
	rev := &fakeRevoker{}
	kick := &kickRecorder{}
	r, calls, h := newUserTestRouter(t, []dbkit.Query{bumpTokenVersionQuery(1)}, kick)
	h.SetSessions(rev)

	code, body := doUserRequest(t, r, http.MethodPost, "/logout-others")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if strings.TrimSpace(string(body)) != `{"ok":true}` {
		t.Errorf("响应 = %s, want {\"ok\":true}", body)
	}

	all := calls.All()
	if len(all) != 1 {
		t.Fatalf("应只发 1 条写语句，实际 %d: %+v", len(all), all)
	}
	if all[0].Kind != dbkit.KindExec {
		t.Errorf("tv+1 应是 Exec，实际 %s", all[0].Kind)
	}
	if !strings.Contains(all[0].Query, "token_version + 1") {
		t.Errorf("应做 token_version 自增（不是置零，否则会与历史 token 撞号）：%s", all[0].Query)
	}
	// WHERE 必须限定主键：写错条件会批量改其他用户的 token_version，造成全站登出
	if !strings.Contains(all[0].Query, "WHERE id = ?") && !strings.Contains(all[0].Query, "`id` = ?") {
		t.Errorf("UPDATE 缺少主键限定条件（否则会批量修改其他用户）: %v", all[0].Query)
	}
	if len(all[0].Args) != 1 || all[0].Args[0] != int64(testUID) {
		t.Errorf("参数 = %v, want [%d]", all[0].Args, testUID)
	}
	if rev.hits != 1 || rev.uid != testUID {
		t.Errorf("会话撤销应调用一次且针对本人，实际 hits=%d uid=%d", rev.hits, rev.uid)
	}
	if kick.hits != 1 || kick.uid != testUID || kick.reason == "" {
		t.Errorf("应踢掉本人全部连接并给出原因，实际 %+v", kick)
	}
}

// tv+1 失败（写语句影响 0 行 / DB 报错）：这是最关键的安全路径——若实现
// 吞掉错误继续 revoke/kick 后返回 200，调用方以为「已登出其他设备」，但旧 JWT
// 的 tv 未变、仍通过鉴权。契约：必须返回 5xx，不能宣称成功。
func TestLogoutOthersFailsWhenTokenVersionBumpFails(t *testing.T) {
	// 预置查询 Match 全部不命中：让 UPDATE `users` SET `token_version` 的
	// Exec 没有预置结果，driver 返回错误，handler 必须回 5xx
	rev := &fakeRevoker{}
	kick := &kickRecorder{}
	r, calls, h := newUserTestRouter(t, nil, kick)
	h.SetSessions(rev)
	code, body := doUserRequest(t, r, http.MethodPost, "/logout-others")
	if code < 500 {
		t.Fatalf("tv+1 失败时必须返回 5xx（不能宣称登出成功），实际 %d, body=%s", code, body)
	}
	// 失败响应必须给出错误语义，不能夹带成功标记
	if strings.Contains(string(body), `"ok":true`) {
		t.Errorf("失败响应不应含 ok:true：%s", body)
	}
	if msg := decodeUserError(t, body); msg != "服务器开小差了，请稍后再试" {
		t.Errorf("error = %q，应为统一内部错误文案", msg)
	}
	// 关键副作用：tv 没改成功 → 旧 JWT 仍然有效，所以不能撤销会话、不能踢线
	// （否则用户被踢下线但 token 还能用，与 5xx 自相矛盾）；失败时除那句失败的
	// tv+1 写语句外，不应再下发任何其它语句。
	if rev.hits != 0 {
		t.Errorf("tv+1 失败时不应撤销会话，实际 hits=%d", rev.hits)
	}
	if kick.hits != 0 {
		t.Errorf("tv+1 失败时不应踢线，实际 hits=%d", kick.hits)
	}
	// 用 calls.All() 而不是 calls.Queries()：后者过滤掉写语句，而 dbkit 先记录
	// 再匹配预置，失败的 tv+1 这句本身会被记录，只断言查询列表恒真、发现不了
	// 失败后多下发的写语句。这里要求全部下发只有一条，且它就是失败的 tv+1。
	all := calls.All()
	if len(all) != 1 {
		t.Fatalf("失败路径只应有 tv+1 这一条写语句（且它失败），实际 %d 条：%+v", len(all), all)
	}
	if all[0].Kind != dbkit.KindExec || !strings.Contains(all[0].Query, "UPDATE `users` SET `token_version`") {
		t.Errorf("唯一的下发应是 tv+1 写语句：%+v", all[0])
	}
}

// 会话撤销失败不阻断：tv+1 本身已让旧 token 失效，此时返回 500 会让用户以为没退出成功。
func TestLogoutOthersToleratesRevokeFailure(t *testing.T) {
	kick := &kickRecorder{}
	rev := &fakeRevoker{err: errors.New("db down")}
	r, calls, h := newUserTestRouter(t, []dbkit.Query{bumpTokenVersionQuery(1)}, kick)
	h.SetSessions(rev)

	code, body := doUserRequest(t, r, http.MethodPost, "/logout-others")
	if code != http.StatusOK {
		t.Fatalf("撤销失败不应阻断登出：status = %d, body = %s", code, body)
	}
	if strings.TrimSpace(string(body)) != `{"ok":true}` {
		t.Errorf("响应 = %s", body)
	}
	// tv+1 必须已执行（旧 JWT 已失效的前提），且确实尝试过撤销
	all := calls.All()
	if len(all) != 1 || all[0].Kind != dbkit.KindExec {
		t.Fatalf("撤销失败也应完成 tv+1，实际下发 %+v", all)
	}
	if !strings.Contains(all[0].Query, "token_version + 1") {
		t.Errorf("tv+1 未执行：%s", all[0].Query)
	}
	if rev.hits != 1 || rev.uid != testUID {
		t.Errorf("撤销失败也应尝试撤销会话，实际 hits=%d uid=%d", rev.hits, rev.uid)
	}
	// 撤销失败恰恰是最需要保证其余安全副作用仍执行的路径：tv+1 已让旧 JWT
	// 失效，但已建立的 WS 连接只缓存握手时的 tv，不显式踢线就能继续收发消息
	if kick.hits != 1 || kick.uid != testUID || kick.reason == "" {
		t.Errorf("撤销失败也应踢掉本人全部连接，实际 %+v", kick)
	}
}
