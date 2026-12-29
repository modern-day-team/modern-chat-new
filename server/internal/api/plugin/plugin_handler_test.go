package plugin

import (
	sqldriver "database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
	"github.com/modern-day-team/modern-chat-new/server/internal/dbkit"
	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// 插件域 handler 契约测试。
//
// 这个包此前只有三个纯函数用例（decodeStringList / jsonSetEqual /
// validPluginDataKey），真正决定「谁能拿到谁的插件代码」「下架的插件能不能
// 被重新启用」的 handler 分支没有覆盖。这里用 dbkit 的假库断言 SQL 与参数，
// 以及写回客户端的 JSON / 状态码。

const (
	pluginTestUID      uint = 7
	pluginTestPluginID uint = 21
)

var pluginTestNow = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// pluginByIDQuery 预置 PluginStore.ByID 的返回（SELECT * FROM `plugins` WHERE ...）。
func pluginByIDQuery(rows ...[]sqldriver.Value) dbkit.Query {
	return dbkit.Query{
		Match: func(sql string) bool {
			return strings.Contains(sql, "FROM `plugins`") && strings.Contains(sql, "`plugins`.`id` = ?")
		},
		Columns: []string{
			"id", "name", "version", "description", "code_text", "permissions",
			"allowed_hosts", "engines", "dependencies", "enabled", "global_disabled",
			"installed_by", "created_at",
		},
		Rows: rows,
	}
}

// pluginByUserQuery 预置 PluginStore.ByUser / Active 的返回（列表，不带 code_text）。
func pluginByUserQuery(rows ...[]sqldriver.Value) dbkit.Query {
	return dbkit.Query{
		Match: func(sql string) bool {
			return strings.Contains(sql, "FROM `plugins`") && strings.Contains(sql, "installed_by = ?")
		},
		Columns: []string{
			"id", "name", "version", "description", "permissions",
			"allowed_hosts", "engines", "dependencies", "enabled", "global_disabled",
			"installed_by", "created_at",
		},
		Rows: rows,
	}
}

// pluginSaveQuery 预置 PluginStore.Save 的 UPDATE。
func pluginSaveQuery(affected int64) dbkit.Query {
	return dbkit.ExecOn("UPDATE `plugins`", affected)
}

// setArg 从 gorm Save() 生成的全列 UPDATE 里按列名取绑定参数。
//
// 不能只断言「参数里出现过 true / false」：plugins 行里 global_disabled 也是
// 布尔列（常与 enabled 同为 false），handler 把 enabled 误写成另一个值时用例
// 照样通过。按 SET 子句的列顺序定位下标，才能真正校验落库值。
func setArg(t *testing.T, c dbkit.Call, column string) any {
	t.Helper()
	const setSep = " SET "
	i := strings.Index(c.Query, setSep)
	w := strings.Index(c.Query, " WHERE ")
	if i < 0 || w < i {
		t.Fatalf("不是 gorm Save 形状的语句（缺 SET/WHERE 子句）：%s", c.Query)
	}
	idx := -1
	for k, col := range strings.Split(c.Query[i+len(setSep):w], ",") {
		name := col
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			name = name[:eq]
		}
		if strings.TrimSpace(strings.Trim(name, "`")) == column {
			idx = k
			break
		}
	}
	if idx < 0 {
		t.Fatalf("Save 语句的 SET 子句没有 %s 列：%s", column, c.Query)
	}
	if idx >= len(c.Args) {
		t.Fatalf("绑定参数个数 %d 少于 %s 列的下标 %d：%v", len(c.Args), column, idx, c.Args)
	}
	return c.Args[idx]
}

// pluginDeleteQuery 预置 PluginStore.Delete 的 DELETE。
func pluginDeleteQuery(affected int64) dbkit.Query {
	return dbkit.ExecOn("DELETE FROM `plugins`", affected)
}

// pluginRow 拼一行 plugins 记录（列顺序与 pluginByIDQuery 的 Columns 一致，含 code_text）。
// 布尔列用 int64 0/1：MySQL 里是 TINYINT，database/sql 按 int64 → bool 转换。
func pluginRow(id uint, name, version string, enabled, globalDisabled bool, owner uint, deps string) []sqldriver.Value {
	return []sqldriver.Value{
		uint64(id), name, version, "描述", "function __mcActivate(api){}", `["message:read"]`,
		`[]`, `{"sdk":"5"}`, deps, b2i(enabled), b2i(globalDisabled), uint64(owner), pluginTestNow,
	}
}

// pluginListRow 拼一行「列表查询」结果：列表不取 code_text，列比 pluginRow 少一列。
func pluginListRow(id uint, name, version string, enabled, globalDisabled bool, owner uint, deps string) []sqldriver.Value {
	return []sqldriver.Value{
		uint64(id), name, version, "描述", `["message:read"]`,
		`[]`, `{"sdk":"5"}`, deps, b2i(enabled), b2i(globalDisabled), uint64(owner), pluginTestNow,
	}
}

func b2i(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

func newPluginTestRouter(t *testing.T, queries []dbkit.Query) (*gin.Engine, *dbkit.Calls, *PluginHandler, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, calls := dbkit.Open(t, queries)
	plugins := store.NewPluginStore(db)
	audits := store.NewAuditStore(db)
	h := NewPluginHandler(config.Config{PluginMaxSize: 1 << 20}, plugins, audits)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("user", &model.User{ID: pluginTestUID})
		c.Next()
	})
	r.GET("/plugins", h.List)
	r.GET("/plugins/active", h.Active)
	r.GET("/plugins/:id/code", h.Code)
	r.PATCH("/plugins/:id/enabled", h.SetEnabled)
	r.DELETE("/plugins/:id", h.Remove)
	return r, calls, h, db
}

func doPluginRequest(t *testing.T, r *gin.Engine, method, path, body string) (int, []byte, http.Header) {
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
	return w.Code, w.Body.Bytes(), w.Header()
}

func decodePluginError(t *testing.T, body []byte) string {
	t.Helper()
	var got struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("响应不是合法 JSON: %v, body=%s", err, body)
	}
	return got.Error
}

// ===== Code：源码下发是越权面最直接的一处 =====

// 源码只给安装者本人：别人的插件一律 404（不能靠 403 泄露「这个 id 存在」）。
func TestPluginCodeRejectsOtherUsersPlugin(t *testing.T) {
	r, _, _, _ := newPluginTestRouter(t, []dbkit.Query{
		pluginByIDQuery(pluginRow(pluginTestPluginID, "weather", "1.0.0", true, false, pluginTestUID+1, "")),
	})
	code, body, _ := doPluginRequest(t, r, http.MethodGet, "/plugins/21/code", "")
	if code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404（body=%s）", code, body)
	}
	if msg := decodePluginError(t, body); msg != "插件不存在" {
		t.Errorf("error = %q, want 插件不存在", msg)
	}
}

// 不存在的插件同样是 404（与「不是你的」不可区分）。
func TestPluginCodeNotFound(t *testing.T) {
	r, _, _, _ := newPluginTestRouter(t, []dbkit.Query{pluginByIDQuery()})
	code, body, _ := doPluginRequest(t, r, http.MethodGet, "/plugins/21/code", "")
	if code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404（body=%s）", code, body)
	}
}

// 全局下架的插件连源码都不能下发（否则下架只挡了「启用」，代码照跑）。
func TestPluginCodeRejectsGlobalDisabled(t *testing.T) {
	r, _, _, _ := newPluginTestRouter(t, []dbkit.Query{
		pluginByIDQuery(pluginRow(pluginTestPluginID, "weather", "1.0.0", true, true, pluginTestUID, "")),
	})
	code, body, _ := doPluginRequest(t, r, http.MethodGet, "/plugins/21/code", "")
	if code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403（body=%s）", code, body)
	}
	if msg := decodePluginError(t, body); msg != "插件已被站长下架" {
		t.Errorf("error = %q", msg)
	}
}

// 正常下发：Content-Type 是 JS。测试路由未挂 gzip 中间件，所以这里断言的
// 是 handler 不自行设置 Content-Encoding（真实 gzip 行为由集成环境验证）。
func TestPluginCodeReturnsSource(t *testing.T) {
	r, _, _, _ := newPluginTestRouter(t, []dbkit.Query{
		pluginByIDQuery(pluginRow(pluginTestPluginID, "weather", "1.0.0", true, false, pluginTestUID, "")),
	})
	code, body, hdr := doPluginRequest(t, r, http.MethodGet, "/plugins/21/code", "")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if ct := hdr.Get("Content-Type"); ct != "text/javascript; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if !strings.Contains(string(body), "__mcActivate") {
		t.Errorf("响应体应是插件源码: %s", body)
	}
	if enc := hdr.Get("Content-Encoding"); enc != "" {
		t.Errorf("handler 不应自行设置 Content-Encoding（gzip 中间件会覆盖）：%q", enc)
	}
}

// :id 非法（非数字 / 0）直接 400 且不查库。
func TestPluginCodeRejectsInvalidID(t *testing.T) {
	for _, id := range []string{"abc", "0", "-1", "1.5"} {
		r, calls, _, _ := newPluginTestRouter(t, nil)
		code, body, _ := doPluginRequest(t, r, http.MethodGet, "/plugins/"+id+"/code", "")
		if code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400（body=%s）", id, code, body)
			continue
		}
		if msg := decodePluginError(t, body); msg != "插件 id 不合法" {
			t.Errorf("%s: error = %q", id, msg)
		}
		if n := calls.Len(); n != 0 {
			t.Errorf("%s: 非法 id 不应查库，实际 %d 条", id, n)
		}
	}
}

// ===== SetEnabled：依赖门禁与全局下架 =====

// 启用时依赖未就绪必须拒绝（403），且不能写库——否则插件会在运行时对着 undefined 崩。
func TestPluginSetEnabledRejectsUnmetDependency(t *testing.T) {
	r, calls, _, _ := newPluginTestRouter(t, []dbkit.Query{
		// 本人装了一个依赖 base 的插件；依赖查询（ByUser）返回空 = base 未安装
		pluginByIDQuery(pluginRow(pluginTestPluginID, "kit", "1.0.0", false, false, pluginTestUID, `["base@^1.0.0"]`)),
		pluginByUserQuery(),
	})
	code, body, _ := doPluginRequest(t, r, http.MethodPatch, "/plugins/21/enabled", `{"enabled":true}`)
	if code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403（body=%s）", code, body)
	}
	if msg := decodePluginError(t, body); !strings.Contains(msg, "依赖未就绪") || !strings.Contains(msg, "未安装") {
		t.Errorf("error = %q，应说明依赖未就绪且缺失", msg)
	}
	for _, c := range calls.All() {
		if c.Kind == dbkit.KindExec {
			t.Errorf("依赖未就绪时不应写库：%+v", c)
		}
	}
}

// 依赖已安装但没启用，同样不能启用。
func TestPluginSetEnabledRejectsDisabledDependency(t *testing.T) {
	r, calls, _, _ := newPluginTestRouter(t, []dbkit.Query{
		pluginByIDQuery(pluginRow(pluginTestPluginID, "kit", "1.0.0", false, false, pluginTestUID, `["base@^1.0.0"]`)),
		pluginByUserQuery(pluginListRow(3, "base", "1.0.0", false, false, pluginTestUID, "")),
	})
	code, body, _ := doPluginRequest(t, r, http.MethodPatch, "/plugins/21/enabled", `{"enabled":true}`)
	if code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403（body=%s）", code, body)
	}
	if msg := decodePluginError(t, body); !strings.Contains(msg, "未启用") {
		t.Errorf("error = %q，应指出依赖装了但没启用", msg)
	}
	for _, c := range calls.All() {
		if c.Kind == dbkit.KindExec {
			t.Errorf("依赖未启用时不应写库：%+v", c)
		}
	}
}

// 依赖版本不满足：提示里带上已安装版本，否则作者只看到「未就绪」无从下手。
func TestPluginSetEnabledRejectsDependencyVersionMismatch(t *testing.T) {
	r, calls, _, _ := newPluginTestRouter(t, []dbkit.Query{
		pluginByIDQuery(pluginRow(pluginTestPluginID, "kit", "1.0.0", false, false, pluginTestUID, `["base@^2.0.0"]`)),
		pluginByUserQuery(pluginListRow(3, "base", "1.0.0", true, false, pluginTestUID, "")),
	})
	code, body, _ := doPluginRequest(t, r, http.MethodPatch, "/plugins/21/enabled", `{"enabled":true}`)
	if code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403（body=%s）", code, body)
	}
	if msg := decodePluginError(t, body); !strings.Contains(msg, "已安装 1.0.0") {
		t.Errorf("error = %q，应带出已安装版本", msg)
	}
	for _, c := range calls.All() {
		if c.Kind == dbkit.KindExec {
			t.Errorf("依赖版本不符时不应写库：%+v", c)
		}
	}
}

// 依赖满足 → 启用成功并落库，响应是 PluginView。
func TestPluginSetEnabledSucceedsWithDependency(t *testing.T) {
	r, calls, _, _ := newPluginTestRouter(t, []dbkit.Query{
		pluginByIDQuery(pluginRow(pluginTestPluginID, "kit", "1.0.0", false, false, pluginTestUID, `["base@^1.0.0"]`)),
		pluginByUserQuery(pluginListRow(3, "base", "1.0.0", true, false, pluginTestUID, "")),
		pluginSaveQuery(1),
	})
	code, body, _ := doPluginRequest(t, r, http.MethodPatch, "/plugins/21/enabled", `{"enabled":true}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	var view struct {
		ID      uint   `json:"id"`
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.Unmarshal(body, &view); err != nil {
		t.Fatalf("响应不是 PluginView: %v, body=%s", err, body)
	}
	if view.ID != pluginTestPluginID || view.Name != "kit" || !view.Enabled {
		t.Errorf("响应字段不符: %+v", view)
	}
	var execs []dbkit.Call
	for _, c := range calls.All() {
		if c.Kind == dbkit.KindExec {
			execs = append(execs, c)
			if !strings.Contains(c.Query, "UPDATE `plugins`") {
				t.Errorf("应更新 plugins 行：%s", c.Query)
			}
		}
	}
	if len(execs) != 1 {
		t.Fatalf("应写库 1 次，实际 %d", len(execs))
	}
	// 响应里的 enabled=true 来自内存结构，不能证明落库值正确：按列名定位
	// enabled 的绑定参数，必须是 true
	if got := setArg(t, execs[0], "enabled"); got != true {
		t.Errorf("启用 UPDATE 的 enabled 绑定参数 = %v, want true（参数 %v）", got, execs[0].Args)
	}
}

// 落库失败必须返回 5xx，不能宣称启用成功：否则调用方以为已启用，重启后插件
// 又变回停用（与停用路径「忘了 Save 仍返回 200」是同一类契约风险）。
func TestPluginSetEnabledFailsWhenSaveFails(t *testing.T) {
	r, calls, _, _ := newPluginTestRouter(t, []dbkit.Query{
		pluginByIDQuery(pluginRow(pluginTestPluginID, "kit", "1.0.0", false, false, pluginTestUID, `["base@^1.0.0"]`)),
		// 依赖已就绪（启用的前置门禁照常通过），但不预置 UPDATE `plugins` 的写
		// 结果：假驱动命中不到预置会直接报错，等价于落库失败
		pluginByUserQuery(pluginListRow(3, "base", "1.0.0", true, false, pluginTestUID, "")),
	})
	code, body, _ := doPluginRequest(t, r, http.MethodPatch, "/plugins/21/enabled", `{"enabled":true}`)
	if code < 500 {
		t.Fatalf("落库失败必须返回 5xx（不能宣称启用成功），实际 %d, body=%s", code, body)
	}
	if strings.Contains(string(body), `"enabled":true`) {
		t.Errorf("落库失败时响应不应宣称 enabled=true：%s", body)
	}
	// 依赖门禁过了、写语句确实下发过（但没落成）
	wrote := false
	for _, c := range calls.All() {
		if c.Kind == dbkit.KindExec && strings.Contains(c.Query, "UPDATE `plugins`") {
			wrote = true
		}
	}
	if !wrote {
		t.Error("应尝试下发 UPDATE plugins（失败路径也要走到写库）")
	}
}

// 全局下架的插件不能被本人重新启用（下架是站长权限，用户不能自己绕过去）。
func TestPluginSetEnabledRejectsGlobalDisabled(t *testing.T) {
	r, calls, _, _ := newPluginTestRouter(t, []dbkit.Query{
		pluginByIDQuery(pluginRow(pluginTestPluginID, "weather", "1.0.0", false, true, pluginTestUID, "")),
	})
	code, body, _ := doPluginRequest(t, r, http.MethodPatch, "/plugins/21/enabled", `{"enabled":true}`)
	if code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403（body=%s）", code, body)
	}
	if msg := decodePluginError(t, body); msg != "插件已被站长下架" {
		t.Errorf("error = %q", msg)
	}
	if n := calls.Len(); n != 1 {
		t.Errorf("只应查一次插件行，实际 %d 条", n)
	}
}

// 停用不需要依赖检查（依赖坏了也要能把插件关掉）。
func TestPluginSetEnabledDisableSkipsDependencyCheck(t *testing.T) {
	r, calls, _, _ := newPluginTestRouter(t, []dbkit.Query{
		pluginByIDQuery(pluginRow(pluginTestPluginID, "kit", "1.0.0", true, false, pluginTestUID, `["base@^9.0.0"]`)),
		pluginSaveQuery(1),
	})
	code, body, _ := doPluginRequest(t, r, http.MethodPatch, "/plugins/21/enabled", `{"enabled":false}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	// 停用不查依赖清单
	for _, c := range calls.All() {
		if c.Kind == dbkit.KindQuery && strings.Contains(c.Query, "installed_by = ?") {
			t.Errorf("停用不应查依赖清单：%s", c.Query)
		}
	}
	// 但必须落库：只验证状态码的话，handler 在 enabled=false 分支直接返回成功
	// 却忘记 Save，用例照样通过，掩盖「停用未持久化、重启后插件仍启用」。
	var execs []dbkit.Call
	for _, c := range calls.All() {
		if c.Kind != dbkit.KindExec {
			continue
		}
		execs = append(execs, c)
		if !strings.Contains(c.Query, "UPDATE `plugins` SET") {
			t.Errorf("停用应更新 plugins 行：%s", c.Query)
		}
	}
	if len(execs) != 1 {
		t.Fatalf("停用应写库 1 次，实际 %d", len(execs))
	}
	// 必须按列名定位 enabled 的绑定参数：这一行里 global_disabled 也是 false，
	// 只断言「参数里出现过 false」的话，handler 把 enabled 误写成 true（停用
	// 实际没生效）用例照样通过。
	if got := setArg(t, execs[0], "enabled"); got != false {
		t.Errorf("停用 UPDATE 的 enabled 绑定参数 = %v, want false（参数 %v）", got, execs[0].Args)
	}
}

// 非本人的插件不能启用（404，不泄露存在性），且不能写库。
func TestPluginSetEnabledRejectsOtherUsersPlugin(t *testing.T) {
	r, calls, _, _ := newPluginTestRouter(t, []dbkit.Query{
		pluginByIDQuery(pluginRow(pluginTestPluginID, "kit", "1.0.0", false, false, pluginTestUID+1, "")),
	})
	code, body, _ := doPluginRequest(t, r, http.MethodPatch, "/plugins/21/enabled", `{"enabled":true}`)
	if code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404（body=%s）", code, body)
	}
	for _, c := range calls.All() {
		if c.Kind == dbkit.KindExec {
			t.Errorf("非本人插件不应写库（越权写门禁）：%+v", c)
		}
	}
}

// ===== Remove：删除必须带 installed_by 条件（越权删除） =====

func TestPluginRemoveScopesDeleteToOwner(t *testing.T) {
	r, calls, _, _ := newPluginTestRouter(t, []dbkit.Query{pluginDeleteQuery(1)})
	code, body, _ := doPluginRequest(t, r, http.MethodDelete, "/plugins/21", "")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	all := calls.All()
	if len(all) != 1 || all[0].Kind != dbkit.KindExec {
		t.Fatalf("应只发 1 条删除语句，实际 %+v", all)
	}
	if !strings.Contains(all[0].Query, "installed_by = ?") {
		t.Errorf("删除必须带 installed_by 条件（否则可越权删别人的插件）：%s", all[0].Query)
	}
	if len(all[0].Args) != 2 || all[0].Args[0] != int64(pluginTestPluginID) || all[0].Args[1] != int64(pluginTestUID) {
		t.Errorf("参数 = %v, want [%d %d]", all[0].Args, pluginTestPluginID, pluginTestUID)
	}
}

// 删除影响 0 行（不存在 / 不是本人的）→ 404，且不能继续清理共享数据。
func TestPluginRemoveNotFoundDoesNotTouchData(t *testing.T) {
	r, calls, h, db := newPluginTestRouter(t, []dbkit.Query{pluginDeleteQuery(0)})
	// 注入 PluginDataStore：若 handler 继续清数据，这里会多出一条 DELETE
	h.SetPluginData(store.NewPluginDataStore(db))
	code, body, _ := doPluginRequest(t, r, http.MethodDelete, "/plugins/21", "")
	if code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404（body=%s）", code, body)
	}
	if msg := decodePluginError(t, body); msg != "插件不存在" {
		t.Errorf("error = %q", msg)
	}
	if n := calls.Len(); n != 1 {
		t.Errorf("未删到行时不应再清插件数据，实际 %d 条下发", n)
	}
}

// 删除成功（影响力 >0 行）时必须顺手清掉该插件的共享 KV，且清理只按 plugin_id
// 定位：这里断言的是最容易写错作用域的正向路径——若 handler 清数据时漏了
// plugin_id 过滤（删全表）或干脆不清，404 那条用例发现不了。
func TestPluginRemoveClearsSharedDataScopedToPlugin(t *testing.T) {
	r, calls, h, db := newPluginTestRouter(t, []dbkit.Query{
		pluginDeleteQuery(1),
		dbkit.ExecOn("DELETE FROM `plugin_user_data`", 1),
	})
	h.SetPluginData(store.NewPluginDataStore(db))
	code, body, _ := doPluginRequest(t, r, http.MethodDelete, "/plugins/21", "")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if strings.TrimSpace(string(body)) != `{"ok":true}` {
		t.Errorf("响应 = %s", body)
	}
	all := calls.All()
	if len(all) != 2 {
		t.Fatalf("应下发 2 条写语句（删插件 + 清共享数据），实际 %d: %+v", len(all), all)
	}
	if all[0].Kind != dbkit.KindExec || !strings.Contains(all[0].Query, "DELETE FROM `plugins`") {
		t.Fatalf("第一条应是删除插件行：%+v", all[0])
	}
	if all[1].Kind != dbkit.KindExec || !strings.Contains(all[1].Query, "DELETE FROM `plugin_user_data`") {
		t.Fatalf("第二条应是清理该插件的共享数据（必须发生在删除成功之后）：%+v", all[1])
	}
	if !strings.Contains(all[1].Query, "plugin_id = ?") || strings.Contains(all[1].Query, "installed_by") {
		t.Errorf("清理共享数据必须按 plugin_id 限定：%s", all[1].Query)
	}
	if len(all[1].Args) != 1 || all[1].Args[0] != int64(pluginTestPluginID) {
		t.Errorf("清理参数 = %v, want [%d]", all[1].Args, pluginTestPluginID)
	}
}

// 卸载时清理共享 KV 是「尽力而为」：handler 先删插件行并提交，成功后再清
// plugin_user_data；第二步失败只记 warning，不回滚、仍返回卸载成功。这条用例固定
// 该取舍：不让「插件已删、数据残留但返回成功」被静默掩盖，也避免将来改成事务或
// 失败返回 5xx 时契约漂移无人察觉（届时需同步改本断言与相关文档）。
func TestPluginRemoveCleanupFailureStillReturnsOK(t *testing.T) {
	// 只预置删除插件行的写语句；不预置 plugin_user_data 的清理语句，dbkit 对未命中
	// 预置的写语句返回错误，正好模拟第二步清理失败。
	r, calls, h, db := newPluginTestRouter(t, []dbkit.Query{pluginDeleteQuery(1)})
	h.SetPluginData(store.NewPluginDataStore(db))
	code, body, _ := doPluginRequest(t, r, http.MethodDelete, "/plugins/21", "")
	if code != http.StatusOK {
		t.Fatalf("清理失败不应影响卸载结果：status = %d, body = %s", code, body)
	}
	if strings.TrimSpace(string(body)) != `{"ok":true}` {
		t.Errorf("响应 = %s", body)
	}
	all := calls.All()
	if len(all) != 2 {
		t.Fatalf("仍应尝试清理共享数据（共 2 条语句），实际 %d: %+v", len(all), all)
	}
	for i, c := range all {
		if c.Kind != dbkit.KindExec {
			t.Errorf("第 %d 条应为写语句：%+v", i, c)
		}
	}
	if !strings.Contains(all[1].Query, "plugin_user_data") {
		t.Errorf("第二条应是清理共享数据的语句：%s", all[1].Query)
	}
	// 两条写各自被 gorm 的默认事务包住，但 TxID 不同 = 不是同一个事务：删除插件行
	// 已提交，第二步清理失败无法回滚它（残留是当前已知取舍，不是不漏测的假设）。
	if all[0].TxID == 0 || all[1].TxID == 0 {
		t.Errorf("两条写语句都应各自在事务内（gorm 默认事务）：%+v", all)
	}
	if all[0].TxID == all[1].TxID {
		t.Errorf("两次写不应共享同一个事务（清理失败不能回滚已提交的卸载）：%+v", all)
	}
}

// ===== List / Active：形状与查询条件 =====

func TestPluginListReturnsViewArray(t *testing.T) {
	r, calls, _, _ := newPluginTestRouter(t, []dbkit.Query{
		pluginByUserQuery(pluginListRow(pluginTestPluginID, "weather", "1.0.0", true, false, pluginTestUID, "")),
	})
	code, body, _ := doPluginRequest(t, r, http.MethodGet, "/plugins", "")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	var got []map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("响应不是数组: %v, body=%s", err, body)
	}
	if len(got) != 1 {
		t.Fatalf("条数 = %d, want 1（body=%s）", len(got), body)
	}
	if got[0]["name"] != "weather" || got[0]["enabled"] != true {
		t.Errorf("字段不符: %v", got[0])
	}
	// code_text 是 MEDIUMTEXT，列表查询必须省略（View 也会丢掉它）
	all := calls.Queries()
	if len(all) != 1 || !strings.Contains(all[0].Query, "installed_by = ?") {
		t.Fatalf("列表应只查一次本人插件：%+v", all)
	}
	// 绑定参数必须就是当前用户：只断言 SQL 形状的话，handler 把用户 id 传错
	// （或传 0）假驱动仍会返回预置行，用例照样通过，掩盖「列表越权返回他人插件」
	if len(all[0].Args) != 1 || all[0].Args[0] != int64(pluginTestUID) {
		t.Errorf("列表参数 = %v, want [%d]（installed_by 绑定当前用户）", all[0].Args, pluginTestUID)
	}
	if strings.Contains(all[0].Query, "code_text") {
		t.Errorf("列表查询不应取 code_text（≤1MB 的 MEDIUMTEXT 纯读放大）：%s", all[0].Query)
	}
}

// 空列表必须是 []（前端直接 v-for）。
func TestPluginListEmptyReturnsArray(t *testing.T) {
	r, _, _, _ := newPluginTestRouter(t, []dbkit.Query{pluginByUserQuery()})
	code, body, _ := doPluginRequest(t, r, http.MethodGet, "/plugins", "")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if strings.TrimSpace(string(body)) != "[]" {
		t.Errorf("空列表应为 []，实际 %s", body)
	}
}

// Active 只取「启用且未被全局下架」的：下架后即使 enabled 还是 true 也不能下发。
func TestPluginActiveFiltersEnabledAndNotDisabled(t *testing.T) {
	r, calls, _, _ := newPluginTestRouter(t, []dbkit.Query{
		pluginByUserQuery(pluginListRow(pluginTestPluginID, "weather", "1.0.0", true, false, pluginTestUID, "")),
	})
	code, body, _ := doPluginRequest(t, r, http.MethodGet, "/plugins/active", "")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if strings.TrimSpace(string(body)) == "[]" {
		t.Fatalf("应有 1 条启用插件，body=%s", body)
	}
	qs := calls.Queries()
	if len(qs) == 0 {
		t.Fatal("没有下发查询（Active 可能直接返回了空列表）")
	}
	q := qs[0]
	if !strings.Contains(q.Query, "enabled = ?") || !strings.Contains(q.Query, "global_disabled = ?") {
		t.Errorf("启用清单必须同时过滤 enabled 与 global_disabled：%s", q.Query)
	}
	// 绑定参数必须是 [userID true false]：只断言 SQL 片段的话，store 把
	// global_disabled 绑成 true（或用户 id 传错）用例仍会通过，掩盖「已全局
	// 下架的插件仍被下发」这类安全回归
	if len(q.Args) != 3 || q.Args[0] != int64(pluginTestUID) ||
		q.Args[1] != true || q.Args[2] != false {
		t.Errorf("Active 参数 = %v, want [%d true false]", q.Args, pluginTestUID)
	}
	if strings.Contains(q.Query, "code_text") {
		t.Errorf("启用清单不应取 code_text：%s", q.Query)
	}
}
