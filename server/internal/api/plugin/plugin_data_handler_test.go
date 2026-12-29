package plugin

import (
	sqldriver "database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/dbkit"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// 插件私有 KV（plugin_data）的 handler 契约测试。
//
// 这一层的安全边界是「只能读写自己安装的插件的键」+「全局下架的插件只读」：
// 两者都靠 handler 里的 ownedPlugin / writablePlugin 判定，此前没有任何用例
// 覆盖，越权路径只能靠读代码发现。

// pluginDataRow 预置 plugin_user_data 的查询结果（Get 用）。
func pluginDataQuery(rows ...[]sqldriver.Value) dbkit.Query {
	return dbkit.Query{
		Match:   func(sql string) bool { return strings.Contains(sql, "FROM `plugin_user_data`") },
		Columns: []string{"id", "user_id", "plugin_id", "key", "value", "updated_at"},
		Rows:    rows,
	}
}

// pluginDataDeleteQuery 预置 plugin_user_data 的 DELETE。
func pluginDataDeleteQuery(affected int64) dbkit.Query {
	return dbkit.ExecOn("DELETE FROM `plugin_user_data`", affected)
}

func newPluginDataTestRouter(t *testing.T, queries []dbkit.Query) (*gin.Engine, *dbkit.Calls) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, calls := dbkit.Open(t, queries)
	h := NewPluginDataHandler(store.NewPluginStore(db), store.NewPluginDataStore(db))
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("user", &model.User{ID: pluginTestUID})
		c.Next()
	})
	r.GET("/plugins/:id/data", h.Get)
	r.PUT("/plugins/:id/data", h.Set)
	r.DELETE("/plugins/:id/data", h.Delete)
	r.GET("/plugins/:id/data/keys", h.Keys)
	return r, calls
}

// 别人的插件：读写都必须是 404，且不能下发任何 KV 查询。
func TestPluginDataRejectsOtherUsersPlugin(t *testing.T) {
	other := pluginRow(pluginTestPluginID, "weather", "1.0.0", true, false, pluginTestUID+1, "")
	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"读", http.MethodGet, "/plugins/21/data?key=k", ""},
		{"写", http.MethodPut, "/plugins/21/data", `{"key":"k","value":"v"}`},
		{"删", http.MethodDelete, "/plugins/21/data?key=k", ""},
		{"列键", http.MethodGet, "/plugins/21/data/keys", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, calls := newPluginDataTestRouter(t, []dbkit.Query{pluginByIDQuery(other)})
			code, body := doPluginDataRequest(t, r, tc.method, tc.path, tc.body)
			if code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404（body=%s）", code, body)
			}
			if msg := decodePluginError(t, body); msg != "插件不存在" {
				t.Errorf("error = %q", msg)
			}
			// 只应有一次「查插件归属」，不能碰 plugin_user_data
			for _, c := range calls.All() {
				if strings.Contains(c.Query, "plugin_user_data") {
					t.Errorf("归属校验失败后不应碰插件数据：%s", c.Query)
				}
			}
		})
	}
}

// 全局下架的插件：读允许、写拒绝（403）。下架后还要能读回自己存过的数据。
func TestPluginDataGlobalDisabledIsReadOnly(t *testing.T) {
	disabled := pluginRow(pluginTestPluginID, "weather", "1.0.0", true, true, pluginTestUID, "")

	t.Run("读允许", func(t *testing.T) {
		r, _ := newPluginDataTestRouter(t, []dbkit.Query{
			pluginByIDQuery(disabled),
			pluginDataQuery([]sqldriver.Value{uint64(1), uint64(pluginTestUID), uint64(pluginTestPluginID), "k", "v", pluginTestNow}),
		})
		code, body := doPluginDataRequest(t, r, http.MethodGet, "/plugins/21/data?key=k", "")
		if code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", code, body)
		}
		if !strings.Contains(string(body), `"value":"v"`) {
			t.Errorf("响应应带 value: %s", body)
		}
	})

	t.Run("写拒绝", func(t *testing.T) {
		for _, tc := range []struct {
			method string
			path   string
			body   string
		}{
			{http.MethodPut, "/plugins/21/data", `{"key":"k","value":"v"}`},
			{http.MethodDelete, "/plugins/21/data?key=k", ""},
		} {
			r, calls := newPluginDataTestRouter(t, []dbkit.Query{pluginByIDQuery(disabled)})
			code, body := doPluginDataRequest(t, r, tc.method, tc.path, tc.body)
			if code != http.StatusForbidden {
				t.Fatalf("%s: status = %d, want 403（body=%s）", tc.method, code, body)
			}
			if msg := decodePluginError(t, body); msg != "插件已被站长下架" {
				t.Errorf("%s: error = %q", tc.method, msg)
			}
			for _, c := range calls.All() {
				if c.Kind == dbkit.KindExec {
					t.Errorf("%s: 下架插件不应被写入：%+v", tc.method, c)
				}
			}
		}
	})
}

// key 校验：1–120 个字符（按 rune 计，中文算一个），越界 400 且不读写数据。
// 三个入口各自独立校验（GET 走 query、PUT 走 body 里的 key、DELETE 走 query）：
// 只测 GET 的话，Set / Delete 分支漏用 validPluginDataKey 会让超长或空 key 直接
// 进 SQL，用例却发现不了。
func TestPluginDataKeyValidation(t *testing.T) {
	own := pluginRow(pluginTestPluginID, "weather", "1.0.0", true, false, pluginTestUID, "")
	keys := []struct {
		name string
		key  string
	}{
		{"空 key", ""},
		{"超长 121 字", strings.Repeat("键", 121)},
	}
	reqs := []struct {
		name   string
		method string
		path   func(key string) string
		body   func(t *testing.T, key string) string
	}{
		{
			name:   "GET",
			method: http.MethodGet,
			path:   func(key string) string { return "/plugins/21/data?key=" + url.QueryEscape(key) },
			body:   func(*testing.T, string) string { return "" },
		},
		{
			name:   "PUT",
			method: http.MethodPut,
			path:   func(string) string { return "/plugins/21/data" },
			body: func(t *testing.T, key string) string {
				t.Helper()
				// 用 json.Marshal 而不是字符串拼接：今后若 key 用例加入引号、反斜杠，
				// 拼接出的请求体会变成非法 JSON，400 会被误当作长度校验生效。
				raw, err := json.Marshal(map[string]string{"key": key, "value": "v"})
				if err != nil {
					t.Fatalf("构造 PUT 请求体失败: %v", err)
				}
				return string(raw)
			},
		},
		{
			name:   "DELETE",
			method: http.MethodDelete,
			path:   func(key string) string { return "/plugins/21/data?key=" + url.QueryEscape(key) },
			body:   func(*testing.T, string) string { return "" },
		},
	}
	for _, rq := range reqs {
		for _, tc := range keys {
			t.Run(rq.name+"/"+tc.name, func(t *testing.T) {
				r, calls := newPluginDataTestRouter(t, []dbkit.Query{pluginByIDQuery(own)})
				code, body := doPluginDataRequest(t, r, rq.method, rq.path(tc.key), rq.body(t, tc.key))
				if code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400（body=%s）", code, body)
				}
				if msg := decodePluginError(t, body); !strings.Contains(msg, "1-120") {
					t.Errorf("error = %q，应说明长度范围", msg)
				}
				for _, c := range calls.All() {
					if c.Kind == dbkit.KindExec {
						t.Errorf("key 非法时不应有任何写入：%+v", c)
					}
					if strings.Contains(c.Query, "plugin_user_data") {
						t.Errorf("key 非法时不应碰 plugin_user_data：%s", c.Query)
					}
				}
			})
		}
	}
}

// 120 个字符是边界内，必须放行（中文按字符计，不是按字节）。
func TestPluginDataKeyBoundaryAccepted(t *testing.T) {
	own := pluginRow(pluginTestPluginID, "weather", "1.0.0", true, false, pluginTestUID, "")
	key := strings.Repeat("键", 120)
	r, calls := newPluginDataTestRouter(t, []dbkit.Query{
		pluginByIDQuery(own),
		pluginDataQuery(),
	})
	code, body := doPluginDataRequest(t, r, http.MethodGet, "/plugins/21/data?key="+url.QueryEscape(key), "")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	// 不存在的键返回空串（不是 null / 404）
	if !strings.Contains(string(body), `"value":""`) {
		t.Errorf("不存在的键应返回空 value: %s", body)
	}
	var q dbkit.Call
	for _, c := range calls.All() {
		if strings.Contains(c.Query, "plugin_user_data") {
			q = c
		}
	}
	if q.Query == "" {
		t.Fatal("没有下发 plugin_user_data 查询")
	}
	// 前三个参数是 where 条件；GORM 的 First 还会在末尾补一个 LIMIT 参数
	if len(q.Args) < 3 || q.Args[0] != int64(pluginTestUID) || q.Args[1] != int64(pluginTestPluginID) || q.Args[2] != key {
		t.Errorf("查询参数 = %v, want 前三个为 [%d %d %s]", q.Args, pluginTestUID, pluginTestPluginID, key)
	}
}

// 本人插件的写入成功路径：写语句必须同时限定 user_id 与 plugin_id，
// 绑定参数前两项是当前用户与插件 id（与 Delete 同一作用域边界——写入方向
// 漏绑 user_id 会覆盖到同一 plugin_id+key 下别人的数据）。
func TestPluginDataSetScopesWriteToOwnerAndPlugin(t *testing.T) {
	own := pluginRow(pluginTestPluginID, "weather", "1.0.0", true, false, pluginTestUID, "")
	// Set 走事务：锁用户行 → 计数 → upsert，写语句在事务内
	r, calls := newPluginDataTestRouter(t, []dbkit.Query{
		pluginByIDQuery(own),
		dbkit.Query{Match: func(sql string) bool {
			return strings.Contains(sql, "FROM users") && strings.Contains(sql, "FOR UPDATE")
		}},
		dbkit.Query{Match: func(sql string) bool {
			return strings.Contains(sql, "count(*)") && strings.Contains(sql, "`key` = ?")
		}},
		dbkit.Query{Match: func(sql string) bool {
			return strings.Contains(sql, "count(*)") && !strings.Contains(sql, "`key`")
		}},
		dbkit.ExecOn("INSERT INTO `plugin_user_data`", 1),
	})
	code, body := doPluginDataRequest(t, r, http.MethodPut, "/plugins/21/data", `{"key":"k","value":"v"}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if strings.TrimSpace(string(body)) != `{"ok":true}` {
		t.Errorf("响应 = %s", body)
	}
	// 先取一次快照：All() 每次都重新复制整个记录列表，循环里反复取既浪费又
	// 依赖两次返回的长度一致（期间记录有变化 i 还会越界）
	all := calls.All()
	// 写语句必须限定 user_id + plugin_id，且绑定参数前两项是本人与本插件
	var write *dbkit.Call
	for i := range all {
		if all[i].Kind == dbkit.KindExec {
			write = &all[i]
		}
	}
	if write == nil {
		t.Fatal("没有下发写语句")
	}
	// 「先锁用户行 → 配额计数 → upsert」三步都必须在事务内：只断言状态码与
	// 响应的话，store 去掉 db.Transaction 或用例注释那样「以为在事务里」时，
	// 这些用例照样通过，掩盖并发写入绕过插件 KV 条数与体积上限的竞态。
	if !write.InTx {
		t.Errorf("upsert 必须在事务内: %+v", *write)
	}
	var (
		locked  bool
		counted int
	)
	for _, c := range all {
		switch {
		case c.Kind == dbkit.KindQuery && strings.Contains(c.Query, "FROM users") && strings.Contains(c.Query, "FOR UPDATE"):
			locked = true
			if !c.InTx {
				t.Errorf("锁用户行必须在事务内: %+v", c)
			}
		case c.Kind == dbkit.KindQuery && strings.Contains(c.Query, "count(*)"):
			counted++
			if !c.InTx {
				t.Errorf("配额计数必须在事务内: %+v", c)
			}
		}
	}
	if !locked {
		t.Error("没有下发锁用户行查询（FROM users ... FOR UPDATE）")
	}
	if counted != 2 {
		t.Errorf("应下发 2 次配额计数（本 key 是否已存在 + 该插件键数），实际 %d", counted)
	}
	// upsert 的作用域由列清单 + 参数保证（ON DUPLICATE KEY 的冲突键就是
	// user_id+plugin_id+key 三列），列清单必须带 user_id 与 plugin_id
	if !strings.Contains(write.Query, "`user_id`") || !strings.Contains(write.Query, "`plugin_id`") {
		t.Errorf("写入必须同时写入 user_id 与 plugin_id 列：%s", write.Query)
	}
	if len(write.Args) < 2 || write.Args[0] != int64(pluginTestUID) || write.Args[1] != int64(pluginTestPluginID) {
		t.Errorf("写入参数 = %v, want 前两项 [%d %d]", write.Args, pluginTestUID, pluginTestPluginID)
	}
}

// Delete 必须同时限定 user_id 与 plugin_id（否则能删掉别人的键）。
func TestPluginDataDeleteScopesToOwnerAndPlugin(t *testing.T) {
	own := pluginRow(pluginTestPluginID, "weather", "1.0.0", true, false, pluginTestUID, "")
	r, calls := newPluginDataTestRouter(t, []dbkit.Query{
		pluginByIDQuery(own),
		pluginDataDeleteQuery(1),
	})
	code, body := doPluginDataRequest(t, r, http.MethodDelete, "/plugins/21/data?key=k", "")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if strings.TrimSpace(string(body)) != `{"ok":true}` {
		t.Errorf("响应 = %s", body)
	}
	all := calls.All()
	var del *dbkit.Call
	for i := range all {
		if all[i].Kind == dbkit.KindExec {
			del = &all[i]
			break
		}
	}
	if del == nil {
		t.Fatal("没有下发删除语句")
	}
	if !strings.Contains(del.Query, "user_id = ?") || !strings.Contains(del.Query, "plugin_id = ?") {
		t.Errorf("删除必须同时限定 user_id 与 plugin_id：%s", del.Query)
	}
	if len(del.Args) != 3 || del.Args[0] != int64(pluginTestUID) || del.Args[1] != int64(pluginTestPluginID) || del.Args[2] != "k" {
		t.Errorf("删除参数 = %v, want [%d %d k]", del.Args, pluginTestUID, pluginTestPluginID)
	}
}

// Keys 空结果必须是 []（前端直接遍历），且按 user_id + plugin_id 过滤。
func TestPluginDataKeysEmptyAndScoped(t *testing.T) {
	own := pluginRow(pluginTestPluginID, "weather", "1.0.0", true, false, pluginTestUID, "")
	r, calls := newPluginDataTestRouter(t, []dbkit.Query{
		pluginByIDQuery(own),
		dbkit.Query{
			Match: func(sql string) bool {
				return strings.Contains(sql, "`key`") && strings.Contains(sql, "FROM `plugin_user_data`")
			},
			Columns: []string{"key"},
			Rows:    nil,
		},
	})
	code, body := doPluginDataRequest(t, r, http.MethodGet, "/plugins/21/data/keys", "")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if !strings.Contains(string(body), `"keys":[]`) {
		t.Errorf("空键列表应为 []：%s", body)
	}
	for _, c := range calls.All() {
		if strings.Contains(c.Query, "plugin_user_data") {
			if !strings.Contains(c.Query, "user_id = ?") || !strings.Contains(c.Query, "plugin_id = ?") {
				t.Errorf("键列表必须按 user_id + plugin_id 过滤：%s", c.Query)
			}
		}
	}
}

// :id 非法直接 400，不查库。
func TestPluginDataRejectsInvalidID(t *testing.T) {
	r, calls := newPluginDataTestRouter(t, nil)
	code, body := doPluginDataRequest(t, r, http.MethodGet, "/plugins/abc/data?key=k", "")
	if code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400（body=%s）", code, body)
	}
	if msg := decodePluginError(t, body); msg != "插件 id 不合法" {
		t.Errorf("error = %q", msg)
	}
	if n := calls.Len(); n != 0 {
		t.Errorf("非法 id 不应查库，实际 %d 条", n)
	}
}

func doPluginDataRequest(t *testing.T, r *gin.Engine, method, path, body string) (int, []byte) {
	t.Helper()
	w := httptest.NewRecorder()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	r.ServeHTTP(w, req)
	return w.Code, w.Body.Bytes()
}
