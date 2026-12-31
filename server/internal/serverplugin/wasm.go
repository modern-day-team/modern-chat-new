package serverplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"golang.org/x/time/rate"

	"github.com/modern-day-team/modern-chat-new/server/internal/plugin"
	"github.com/modern-day-team/modern-chat-new/server/internal/service/qrsession"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

const (
	wasmTimeout     = 8 * time.Second
	wasmMaxInput    = 1 << 20
	wasmMaxOutput   = 2 << 20
	wasmMaxHostResp = 2 << 20

	// 宿主业务调用的输入边界：payload ≤32KB，关键词 ≤50 字符，
	// 消息正文 ≤5000 字符（与 messages.content 的 TEXT 上限一致），推送正文 ≤200 字符。
	hostMaxPayloadBytes = 32 * 1024
	hostMaxKeywordChars = 50
	hostMaxContentRunes = 5000
	hostMaxPushRunes    = 200
)

// 编译缓存跨请求复用：每个请求仍创建独立 Runtime 以保证隔离与 8s 超时关闭，
// 但相同 WASM 字节码只编译一次，避免公开路由被反复编译打满 CPU。
var (
	wasmCompileCache  = wazero.NewCompilationCache()
	wasmRuntimeConfig = wazero.NewRuntimeConfig().
				WithCompilationCache(wasmCompileCache).
		// 单实例内存上限 256 MiB：模块可声明到 4 GiB，16 并发足以打爆进程。
		WithMemoryLimitPages(4096).
		WithCloseOnContextDone(true)
	// wasmSem 限制同时进入 WASM 的请求数，防止慢模块把 goroutine/内存打满。
	wasmSem = make(chan struct{}, 16)
	// wasmQueue 限制等待执行的请求数；有界队列 + 超时避免无上限堆积 1MB body。
	wasmQueue        = make(chan struct{}, 64)
	wasmQueueTimeout = 3 * time.Second
	// qrStartLimiters 按插件限制 auth.qr.start 的签发速率：qrsession 是内存票据，
	// 不设限时一个插件路由就能把票据表刷爆（每条 10 分钟有效）。
	qrStartLimiters sync.Map // pluginID -> *rate.Limiter
)

// dbQueryLimiters 按插件限制 db.query 的调用速率：数据库是共享资源，
// 不设限时一个插件靠高频查询就能拖垮整站。
var dbQueryLimiters sync.Map // pluginID*rate.Limiter

// allowDBQuery 每个插件 60 次/分钟、突发 10 的查询预算。
func allowDBQuery(pluginID uint) bool {
	v, _ := dbQueryLimiters.LoadOrStore(pluginID, rate.NewLimiter(rate.Limit(1), 10))
	return v.(*rate.Limiter).Allow()
}

// allowQRStart 每个插件 10 次/分钟、突发 5 的票据签发预算。
func allowQRStart(pluginID uint) bool {
	v, _ := qrStartLimiters.LoadOrStore(pluginID, rate.NewLimiter(rate.Limit(10.0/60.0), 5))
	return v.(*rate.Limiter).Allow()
}

// ForgetPluginLimiters 删除某插件的限流器状态（插件卸载后调用，避免 sync.Map 残留）。
func ForgetPluginLimiters(pluginID uint) {
	qrStartLimiters.Delete(pluginID)
	dbQueryLimiters.Delete(pluginID)
}

// hostOps 是 WASM 宿主支持的全部 mc_call op，须与 dispatchHostCall 的 switch 同步。
// 导出给测试自检：新增 op 必须进这个清单，避免实现了却漏登记。
var hostOps = []string{
	"kv.get", "kv.set", "kv.delete", "kv.keys",
	"http.request", "ai.chat",
	"auth.qr.start", "auth.qr.confirm", "auth.qr.invalidate",
	"message.send", "conv.list", "conv.members", "user.get", "user.search", "notification.push", "db.query",
}

// WASMUser 请求上下文里的当前登录用户；公开路由为 nil。
type WASMUser struct {
	ID       uint   `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

type wasmUserKey struct{}

func currentWASMUser(ctx context.Context) *WASMUser {
	u, _ := ctx.Value(wasmUserKey{}).(*WASMUser)
	return u
}

// WASMRequest 是传给 WASM 插件的统一请求信封。
type WASMRequest struct {
	Kind    string            `json:"kind"` // http / event / job
	Plugin  string            `json:"plugin"`
	Method  string            `json:"method,omitempty"`
	Path    string            `json:"path,omitempty"`
	Query   string            `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    json.RawMessage   `json:"body,omitempty"`
	User    *WASMUser         `json:"user,omitempty"`
	Event   string            `json:"event,omitempty"`
	Payload json.RawMessage   `json:"payload,omitempty"`
}

// WASMResponse 是 WASM 插件返回的 HTTP 响应。
type WASMResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    json.RawMessage   `json:"body,omitempty"`
}

// ValidateWASM 在上传时编译一次，拒绝损坏或非 WASM 的文件。
func ValidateWASM(ctx context.Context, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().WithCloseOnContextDone(true))
	defer rt.Close(ctx)
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		return err
	}
	if _, err := rt.CompileModule(ctx, data); err != nil {
		return fmt.Errorf("WASM 编译失败: %w", err)
	}
	return nil
}

// HandleWASM 调用插件 WASM 的 `_start`，stdin 传请求信封，stdout 收响应 JSON。
func (r *Runtime) HandleWASM(ctx context.Context, pluginName string, req WASMRequest) (WASMResponse, error) {
	snap, _ := r.snap.Load().(*snapshot)
	if snap == nil || snap.wasm[pluginName] == nil {
		return WASMResponse{}, fmt.Errorf("wasm plugin %s not enabled", pluginName)
	}
	wp := snap.wasm[pluginName]
	req.Plugin = pluginName
	if req.Kind == "" {
		req.Kind = "http"
	}
	// 先占排队名额，队列满直接 503；再带超时等待执行槽，避免 goroutine 无界堆积。
	select {
	case wasmQueue <- struct{}{}:
		defer func() { <-wasmQueue }()
	default:
		return WASMResponse{}, fmt.Errorf("插件请求过多，请稍后再试")
	}
	select {
	case wasmSem <- struct{}{}:
		defer func() { <-wasmSem }()
	case <-ctx.Done():
		return WASMResponse{}, ctx.Err()
	case <-time.After(wasmQueueTimeout):
		return WASMResponse{}, fmt.Errorf("插件执行队列繁忙，请稍后再试")
	}
	// 宿主调用可读取当前用户；公开路由 req.User 为 nil，auth.qr.confirm 会拒绝。
	ctx = context.WithValue(ctx, wasmUserKey{}, req.User)
	raw, err := json.Marshal(req)
	if err != nil {
		return WASMResponse{}, err
	}
	out, err := r.invokeWASM(ctx, wp, raw)
	if err != nil {
		return WASMResponse{}, err
	}
	var res WASMResponse
	if err := json.Unmarshal(out, &res); err != nil {
		return WASMResponse{}, fmt.Errorf("wasm 返回不是合法 JSON: %w", err)
	}
	if res.Status == 0 {
		res.Status = http.StatusOK
	}
	if res.Status < 100 || res.Status > 599 {
		return WASMResponse{}, fmt.Errorf("wasm 返回状态码非法: %d", res.Status)
	}
	return res, nil
}

func (r *Runtime) invokeWASM(ctx context.Context, wp *wasmPlugin, input []byte) ([]byte, error) {
	if len(input) > wasmMaxInput {
		return nil, fmt.Errorf("wasm 输入超过 1MB")
	}
	ctx, cancel := context.WithTimeout(ctx, wasmTimeout)
	defer cancel()
	rt := wazero.NewRuntimeWithConfig(ctx, wasmRuntimeConfig)
	defer rt.Close(ctx)
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		return nil, err
	}

	b := rt.NewHostModuleBuilder("env")
	b.NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(func(_ context.Context, mod api.Module, stack []uint64) {
		stack[0] = r.wasmHostCall(ctx, wp, mod, stack)
	}), []api.ValueType{
		api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32,
		api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32,
	}, []api.ValueType{api.ValueTypeI32}).Export("mc_call")
	if _, err := b.Instantiate(ctx); err != nil {
		return nil, err
	}
	compiled, err := rt.CompileModule(ctx, wp.wasm)
	if err != nil {
		return nil, fmt.Errorf("编译 wasm 失败: %w", err)
	}
	var stdout limitedBuffer
	stdout.limit = wasmMaxOutput
	var stderr limitedBuffer
	stderr.limit = 64 << 10
	_, err = rt.InstantiateModule(ctx, compiled, wazero.NewModuleConfig().
		WithName("").
		WithStdin(bytes.NewReader(input)).
		WithStdout(&stdout).
		WithStderr(&stderr))
	if err != nil {
		return nil, fmt.Errorf("wasm 异常退出: %w (%s)", err, stderr.String())
	}
	if stdout.Len() == 0 {
		return nil, fmt.Errorf("wasm 没有返回数据")
	}
	return stdout.Bytes(), nil
}

// wasmMaxOpLen 宿主调用名长度上限（最长 op 名约 20 字节，留足余量）。
const wasmMaxOpLen = 64

func (r *Runtime) wasmHostCall(ctx context.Context, wp *wasmPlugin, mod api.Module, stack []uint64) uint64 {
	mem := mod.Memory()
	opPtr, opLen := uint32(stack[0]), uint32(stack[1])
	reqPtr, reqLen := uint32(stack[2]), uint32(stack[3])
	outPtr, outCap := uint32(stack[4]), uint32(stack[5])
	// 先限制长度再读取：否则 guest 可声明接近 256MiB 的 opLen/reqLen，
	// 下面的 string()/json.Unmarshal 会在宿主堆上复制同样大小的数据绕过 WASM 内存上限。
	if opLen > wasmMaxOpLen || reqLen > wasmMaxInput {
		return ^uint64(0)
	}
	opBytes, ok := mem.Read(opPtr, opLen)
	if !ok {
		return ^uint64(0)
	}
	reqBytes, ok := mem.Read(reqPtr, reqLen)
	if !ok {
		return ^uint64(0)
	}
	out, err := r.dispatchHostCall(ctx, wp, string(opBytes), reqBytes)
	if err != nil {
		slog.Warn("server plugin host call failed", "plugin", wp.name, "op", string(opBytes), "err", err.Error())
		out, _ = json.Marshal(map[string]string{"error": err.Error()})
	}
	if uint32(len(out)) > outCap || !mem.Write(outPtr, out) {
		// 返回 i32 -1：1<<63 的低 32 位是 0，guest 会误认为成功。
		return ^uint64(0)
	}
	return uint64(len(out))
}

func validKVKey(key string) bool {
	n := len([]rune(key))
	return n >= 1 && n <= 120
}

// requireWASMUser 要求宿主调用发生在已登录用户上下文。
// 公开路由（req.User=nil）调用消息/会话/用户类 op 一律拒绝，避免匿名枚举与冒发。
func requireWASMUser(ctx context.Context) (*WASMUser, error) {
	u := currentWASMUser(ctx)
	if u == nil || u.ID == 0 {
		return nil, fmt.Errorf("该宿主调用需要登录用户")
	}
	return u, nil
}

// validJSONObject 校验可选 payload 是 JSON object；空表示未提供，合法。
func validJSONObject(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var obj map[string]json.RawMessage
	return json.Unmarshal(raw, &obj) == nil && obj != nil
}

// hostSafeMsgType 与 WS 主链路口径一致：小写字母/数字/下划线/连字符，1-32 字符。
func hostSafeMsgType(s string) bool {
	if len(s) == 0 || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b != '-' && b != '_' && (b < '0' || b > '9') && (b < 'a' || b > 'z') {
			return false
		}
	}
	return true
}

func (r *Runtime) dispatchHostCall(ctx context.Context, wp *wasmPlugin, op string, raw []byte) ([]byte, error) {
	switch op {
	case "kv.get":
		if wp.kv == nil {
			return nil, fmt.Errorf("kv 未启用")
		}
		var in struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		if !validKVKey(in.Key) {
			return nil, fmt.Errorf("kv key 需为 1-120 个字符")
		}
		v, err := wp.kv.Get(wp.id, in.Key)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"value": v})
	case "kv.set":
		if wp.kv == nil {
			return nil, fmt.Errorf("kv 未启用")
		}
		var in struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		if !validKVKey(in.Key) || len(in.Value) > 64*1024 {
			return nil, fmt.Errorf("kv key 需为 1-120 个字符且 value ≤64KB")
		}
		// 单插件最多 5000 个键：value 已限 64KB，但没有键数上限时反复写新键
		// 仍可把 DB 撑到任意大小；更新已有键不受限制。
		if err := wp.kv.SetLimited(wp.id, in.Key, in.Value, 5000); err != nil {
			if errors.Is(err, store.ErrServerPluginKVLimit) {
				return nil, fmt.Errorf("kv 键数量已达上限（5000）")
			}
			return nil, err
		}
		return []byte(`{"ok":true}`), nil
	case "kv.delete":
		if wp.kv == nil {
			return nil, fmt.Errorf("kv 未启用")
		}
		var in struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		if !validKVKey(in.Key) {
			return nil, fmt.Errorf("kv key 需为 1-120 个字符")
		}
		return []byte(`{"ok":true}`), wp.kv.Delete(wp.id, in.Key)
	case "kv.keys":
		if wp.kv == nil {
			return nil, fmt.Errorf("kv 未启用")
		}
		keys, err := wp.kv.Keys(wp.id)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"keys": keys})
	case "http.request":
		return r.hostHTTP(ctx, wp, raw)
	case "ai.chat":
		if !wp.permissions["ai:chat"] {
			return nil, fmt.Errorf("缺少 ai:chat 权限")
		}
		return r.hostAIChat(ctx, wp, raw)
	case "auth.qr.start":
		if !wp.permissions["auth:qr"] {
			return nil, fmt.Errorf("缺少 auth:qr 权限")
		}
		if !allowQRStart(wp.id) {
			return nil, fmt.Errorf("扫码登录发起过于频繁，请稍后再试")
		}
		token, expires, err := qrsession.Default().Issue()
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"token": token, "expiresAt": expires.UTC().Format(time.RFC3339)})
	case "auth.qr.confirm":
		if !wp.permissions["auth:qr"] {
			return nil, fmt.Errorf("缺少 auth:qr 权限")
		}
		u := currentWASMUser(ctx)
		if u == nil || u.ID == 0 {
			return nil, fmt.Errorf("确认扫码票据需要登录")
		}
		var in struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		ok := qrsession.Default().Confirm(in.Token, u.ID)
		return json.Marshal(map[string]bool{"ok": ok})
	case "auth.qr.invalidate":
		if !wp.permissions["auth:qr"] {
			return nil, fmt.Errorf("缺少 auth:qr 权限")
		}
		var in struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		qrsession.Default().Invalidate(in.Token)
		return []byte(`{"ok":true}`), nil
	case "message.send":
		if !wp.permissions["server:message"] {
			return nil, fmt.Errorf("缺少 server:message 权限")
		}
		u, err := requireWASMUser(ctx)
		if err != nil {
			return nil, err
		}
		var in struct {
			ConvID  uint            `json:"convId"`
			Content string          `json:"content"`
			MsgType string          `json:"msgType"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		if in.ConvID == 0 {
			return nil, fmt.Errorf("convId 不合法")
		}
		if n := len([]rune(in.Content)); n < 1 || n > hostMaxContentRunes {
			return nil, fmt.Errorf("消息内容需为 1-%d 个字符", hostMaxContentRunes)
		}
		if in.MsgType == "" {
			in.MsgType = "text"
		}
		if !hostSafeMsgType(in.MsgType) {
			return nil, fmt.Errorf("msgType 不合法")
		}
		if len(in.Payload) > hostMaxPayloadBytes {
			return nil, fmt.Errorf("payload 超过 32KB")
		}
		if !validJSONObject(in.Payload) {
			return nil, fmt.Errorf("payload 必须是 JSON object")
		}
		if r.host.MessageSender == nil {
			return nil, fmt.Errorf("发送消息能力未配置")
		}
		if err := r.host.MessageSender(u.ID, in.ConvID, in.Content, in.MsgType, in.Payload); err != nil {
			return nil, err
		}
		return []byte(`{"ok":true}`), nil
	case "conv.list":
		if !wp.permissions["server:conv"] {
			return nil, fmt.Errorf("缺少 server:conv 权限")
		}
		u, err := requireWASMUser(ctx)
		if err != nil {
			return nil, err
		}
		if r.host.ConvLister == nil {
			return nil, fmt.Errorf("会话列表能力未配置")
		}
		rows, err := r.host.ConvLister(u.ID)
		if err != nil {
			return nil, err
		}
		if rows == nil {
			rows = []ConvBrief{}
		}
		return json.Marshal(map[string]any{"conversations": rows})
	case "conv.members":
		if !wp.permissions["server:conv"] {
			return nil, fmt.Errorf("缺少 server:conv 权限")
		}
		u, err := requireWASMUser(ctx)
		if err != nil {
			return nil, err
		}
		var in struct {
			ConvID uint `json:"convId"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		if in.ConvID == 0 {
			return nil, fmt.Errorf("convId 不合法")
		}
		if r.host.ConvMembers == nil {
			return nil, fmt.Errorf("会话成员能力未配置")
		}
		rows, err := r.host.ConvMembers(u.ID, in.ConvID)
		if err != nil {
			return nil, err
		}
		if rows == nil {
			rows = []MemberBrief{}
		}
		return json.Marshal(map[string]any{"members": rows})
	case "user.get":
		if !wp.permissions["server:user"] {
			return nil, fmt.Errorf("缺少 server:user 权限")
		}
		if _, err := requireWASMUser(ctx); err != nil {
			return nil, err
		}
		var in struct {
			UserID uint `json:"userId"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		if in.UserID == 0 {
			return nil, fmt.Errorf("userId 不合法")
		}
		if r.host.UserLookup == nil {
			return nil, fmt.Errorf("用户查询能力未配置")
		}
		user, err := r.host.UserLookup(in.UserID)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"user": user})
	case "user.search":
		if !wp.permissions["server:user"] {
			return nil, fmt.Errorf("缺少 server:user 权限")
		}
		if _, err := requireWASMUser(ctx); err != nil {
			return nil, err
		}
		var in struct {
			Kw    string `json:"kw"`
			Limit int    `json:"limit"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		kw := []rune(strings.TrimSpace(in.Kw))
		if len(kw) == 0 || len(kw) > hostMaxKeywordChars {
			return nil, fmt.Errorf("kw 需为 1-%d 个字符", hostMaxKeywordChars)
		}
		if in.Limit == 0 {
			in.Limit = 20
		}
		if in.Limit < 1 || in.Limit > 50 {
			return nil, fmt.Errorf("limit 需在 1-50 之间")
		}
		if r.host.UserSearch == nil {
			return nil, fmt.Errorf("用户搜索能力未配置")
		}
		rows, err := r.host.UserSearch(string(kw), in.Limit)
		if err != nil {
			return nil, err
		}
		if rows == nil {
			rows = []UserBrief{}
		}
		return json.Marshal(map[string]any{"users": rows})
	case "db.query":
		if !allowDBQuery(wp.id) {
			r.auditDBDenied(ctx, wp.manifest.Name, "rate limited")
			return nil, fmt.Errorf("db.query rate limit exceeded")
		}
		if !wp.permissions["db.read"] || wp.dbProxy == nil {
			r.auditDBDenied(ctx, wp.manifest.Name, "capability not granted")
			return nil, fmt.Errorf("db.query capability not granted")
		}
		var req DBQueryRequest
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&req); err != nil {
			return nil, fmt.Errorf("db.query invalid params: %w", err)
		}
		resp, err := wp.dbProxy.Query(ctx, req)
		if err != nil {
			// 审计里不写原始错误信息：解析器报错会回显 SQL 片段（含字面量）。
			r.auditDBDenied(ctx, wp.manifest.Name, redactSQL(err.Error()))
			return nil, err
		}
		r.auditDBQuery(ctx, wp.manifest.Name, req.SQL, resp.Count)
		encoded, err := json.Marshal(resp)
		if err != nil {
			return nil, err
		}
		return encoded, nil
	case "notification.push":
		if !wp.permissions["server:message"] {
			return nil, fmt.Errorf("缺少 server:message 权限")
		}
		u, err := requireWASMUser(ctx)
		if err != nil {
			return nil, err
		}
		var in struct {
			Title string `json:"title"`
			Body  string `json:"body"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		if in.Title == "" {
			in.Title = "ModernChat"
		}
		if len([]rune(in.Title)) > 64 || len([]rune(in.Body)) < 1 || len([]rune(in.Body)) > hostMaxPushRunes {
			return nil, fmt.Errorf("title ≤64 且 body 需为 1-%d 个字符", hostMaxPushRunes)
		}
		if r.host.NotificationPusher == nil {
			return nil, fmt.Errorf("推送能力未配置")
		}
		// 只能给自己推：不给插件指定任意 userId 的能力。
		if err := r.host.NotificationPusher(u.ID, in.Title, in.Body); err != nil {
			return nil, err
		}
		return []byte(`{"ok":true}`), nil
	default:
		return nil, fmt.Errorf("未知宿主调用 %q（可用 op: %s）", op, strings.Join(hostOps, ", "))
	}
}

func (r *Runtime) hostHTTP(ctx context.Context, wp *wasmPlugin, raw []byte) ([]byte, error) {
	var in struct {
		Method  string            `json:"method"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
		Body    json.RawMessage   `json:"body"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	if err := checkEndpoint(in.URL, wp.manifest.AllowedHosts); err != nil {
		return nil, err
	}
	status, body, err := plugin.SafeRequestWithHosts(in.Method, in.URL, in.Body, in.Headers, wasmMaxHostResp, wp.manifest.AllowedHosts)
	if err != nil {
		return nil, err
	}
	// JSON / 空响应保持原结构（兼容现有插件），非 JSON 文本/二进制改为字符串返回，
	// 否则 json.RawMessage 会在序列化阶段直接失败，普通 HTTP 接口根本无法使用。
	var bodyVal any = string(body)
	if len(body) > 0 && json.Valid(body) {
		bodyVal = json.RawMessage(body)
	}
	return json.Marshal(map[string]any{"status": status, "body": bodyVal})
}

func (r *Runtime) hostAIChat(ctx context.Context, wp *wasmPlugin, raw []byte) ([]byte, error) {
	if !r.ai.Enabled() {
		return nil, fmt.Errorf("AI 代理未配置")
	}
	var in struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	if len(in.Messages) == 0 || len(in.Messages) > 40 {
		return nil, fmt.Errorf("messages 数量需为 1-40")
	}
	total := 0
	for _, m := range in.Messages {
		if m.Role != "system" && m.Role != "user" && m.Role != "assistant" {
			return nil, fmt.Errorf("非法消息角色 %q", m.Role)
		}
		if len(m.Content) > 32*1024 {
			return nil, fmt.Errorf("单条消息超过 32KB")
		}
		total += len(m.Content)
	}
	if total > 96*1024 {
		return nil, fmt.Errorf("消息上下文超过 96KB")
	}
	reqBody, _ := json.Marshal(map[string]any{
		"model":       r.ai.Model,
		"messages":    in.Messages,
		"temperature": 0.7,
		"stream":      false,
	})
	timeout := r.ai.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	status, body, err := plugin.SafeRequestWithAuthTimeout(http.MethodPost, r.ai.BaseURL, reqBody,
		map[string]string{"Authorization": "Bearer " + r.ai.APIKey, "Content-Type": "application/json"},
		wasmMaxHostResp, timeout, r.ai.AllowPrivate)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("AI 上游返回 %d", status)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("AI 响应解析失败: %w", err)
	}
	if len(out.Choices) == 0 {
		return nil, fmt.Errorf("AI 没有返回内容")
	}
	return json.Marshal(map[string]string{"content": out.Choices[0].Message.Content})
}

// limitedBuffer 限制插件 stdout 体积，避免恶意 WASM 用日志撑爆内存。
type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit > 0 && b.buf.Len()+len(p) > b.limit {
		return 0, io.ErrShortWrite
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *limitedBuffer) Len() int       { return b.buf.Len() }
func (b *limitedBuffer) String() string { return b.buf.String() }
