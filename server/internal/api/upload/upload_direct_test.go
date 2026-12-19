package upload

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
	"github.com/modern-day-team/modern-chat-new/server/internal/service"
	"github.com/modern-day-team/modern-chat-new/server/internal/store"
)

// fakeStorage 上传测试用的存储替身：同时实现 Presigner / PublicURLer /
// DirectMethodProvider / ObjectInspector，按 fields 控制每种能力的行为。
type fakeStorage struct {
	kind string
	// direct 为空表示不实现 DirectMethodProvider（回落到默认 POST）
	direct service.DirectUploadMethod

	presignPostErr error
	presignPutErr  error
	statSize       int64
	statType       string
	statErr        error
	deleted        []string
	statCalls      int // StatObject 调用次数：用于断言「不该发的 HEAD 一次都没发」
}

func (f *fakeStorage) Save(kind string, data []byte, maxBytes int64) (string, error) {
	return "local", nil
}
func (f *fakeStorage) Owns(url string) bool { return false }
func (f *fakeStorage) Kind() string         { return f.kind }
func (f *fakeStorage) PublicURL(key string) string {
	return "https://cdn.example.com/" + key
}

func (f *fakeStorage) PresignPost(ctx context.Context, key, contentType string, minSize, maxSize int64, ttl time.Duration) (string, map[string]string, error) {
	if f.presignPostErr != nil {
		return "", nil, f.presignPostErr
	}
	return "https://bucket.example.com", map[string]string{
		"key":             key,
		"Content-Type":    contentType,
		"policy":          "cG9saWN5",
		"x-amz-signature": "sig",
	}, nil
}

func (f *fakeStorage) PresignPut(ctx context.Context, key, contentType string, ttl time.Duration) (string, error) {
	if f.presignPutErr != nil {
		return "", f.presignPutErr
	}
	return "https://bucket.example.com/" + key + "?X-Amz-Signature=sig", nil
}

func (f *fakeStorage) DirectUploadMethod() service.DirectUploadMethod { return f.direct }

// --- ObjectInspector：通过组合两个小类型实现「按需实现」，Go 不支持条件方法集 ---

type fakeInspector struct{ f *fakeStorage }

func (i fakeInspector) StatObject(ctx context.Context, key string) (service.ObjectStat, error) {
	i.f.statCalls++
	if i.f.statErr != nil {
		return service.ObjectStat{}, i.f.statErr
	}
	return service.ObjectStat{Key: key, Size: i.f.statSize, ContentType: i.f.statType}, nil
}

func (i fakeInspector) RemoveObject(ctx context.Context, key string) error {
	i.f.deleted = append(i.f.deleted, key)
	return nil
}

// fakeStorageWithInspector 同时具备 ObjectInspector 能力。
type fakeStorageWithInspector struct{ *fakeStorage }

func (f fakeStorageWithInspector) StatObject(ctx context.Context, key string) (service.ObjectStat, error) {
	return fakeInspector{f.fakeStorage}.StatObject(ctx, key)
}
func (f fakeStorageWithInspector) RemoveObject(ctx context.Context, key string) error {
	return fakeInspector{f.fakeStorage}.RemoveObject(ctx, key)
}

// newTestUploadHandler 构造一个不依赖数据库的 handler（ops 由测试直接给定）。
// plainStorage 只实现 Storage（本地磁盘的真实形态：不支持任何直传能力）。
type plainStorage struct{ kind string }

func (p plainStorage) Save(kind string, data []byte, maxBytes int64) (string, error) {
	return "local", nil
}
func (p plainStorage) Owns(url string) bool { return false }
func (p plainStorage) Kind() string         { return p.kind }

func newTestUploadHandler(st service.Storage, ops store.Ops) *UploadHandler {
	h := NewUploadHandler(st, nil)
	h.opsOverride = &ops
	return h
}

// newTestContext 构造带登录用户的 gin 上下文。
func newTestContext(method, target, body string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, target, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	if method == http.MethodGet {
		c.Request.Header.Del("Content-Type")
	}
	c.Set("user", &model.User{ID: 1, Username: "tester"})
	return c, w
}

func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是合法 JSON: %v, body=%s", err, w.Body.String())
	}
	return out
}

// 本地磁盘没有直传能力：必须返回 supported:false，让前端知道只能走 multipart 上传。
func TestPresignLocalStorageNotSupported(t *testing.T) {
	h := newTestUploadHandler(plainStorage{kind: "local"}, store.DefaultOps())
	c, w := newTestContext(http.MethodPost, "/api/upload/presign",
		`{"kind":"image","name":"a.png","size":1024,"contentType":"image/png"}`)
	h.Presign(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	body := decodeBody(t, w)
	if body["supported"] != false {
		t.Fatalf("supported = %v, want false", body["supported"])
	}
}

// POST 厂商（aws/minio/cos/custom）：返回 method=POST + postUrl + postFields。
func TestPresignPostPolicyVendor(t *testing.T) {
	st := &fakeStorage{kind: "s3", direct: service.DirectMethodPOST}
	h := newTestUploadHandler(st, store.DefaultOps())
	c, w := newTestContext(http.MethodPost, "/api/upload/presign",
		`{"kind":"image","name":"a.png","size":1024,"contentType":"image/png"}`)
	h.Presign(c)
	body := decodeBody(t, w)
	if body["supported"] != true {
		t.Fatalf("supported = %v, want true, body=%s", body["supported"], w.Body.String())
	}
	if body["method"] != "POST" {
		t.Fatalf("method = %v, want POST", body["method"])
	}
	if body["postUrl"] == nil || body["postUrl"] == "" {
		t.Fatalf("缺少 postUrl: %s", w.Body.String())
	}
	if _, ok := body["postFields"].(map[string]any); !ok {
		t.Fatalf("缺少 postFields: %s", w.Body.String())
	}
	// 签发的 key 必须登记，confirm 才能认
	if len(h.issued.keys) != 1 {
		t.Fatalf("已签发凭据数 = %d, want 1", len(h.issued.keys))
	}
}

// PUT 厂商（oss/obs/bos/tos/ks3/ucloud）：返回 method=PUT + uploadUrl。
func TestPresignPutVendor(t *testing.T) {
	st := &fakeStorage{kind: "s3", direct: service.DirectMethodPUT}
	h := newTestUploadHandler(st, store.DefaultOps())
	c, w := newTestContext(http.MethodPost, "/api/upload/presign",
		`{"kind":"image","name":"a.png","size":1024,"contentType":"image/png"}`)
	h.Presign(c)
	body := decodeBody(t, w)
	if body["method"] != "PUT" {
		t.Fatalf("method = %v, want PUT, body=%s", body["method"], w.Body.String())
	}
	if u, _ := body["uploadUrl"].(string); !strings.Contains(u, "X-Amz-Signature") {
		t.Fatalf("uploadUrl 异常: %v", body["uploadUrl"])
	}
	if _, ok := body["postFields"]; ok {
		t.Fatalf("PUT 分支不应返回 postFields: %s", w.Body.String())
	}
}

// PUT 签发失败：返回 supported:false，交给前端决定提示或按开关回退。
func TestPresignPutFailureNotSupported(t *testing.T) {
	st := &fakeStorage{kind: "s3", direct: service.DirectMethodPUT, presignPutErr: errors.New("boom")}
	h := newTestUploadHandler(st, store.DefaultOps())
	c, w := newTestContext(http.MethodPost, "/api/upload/presign",
		`{"kind":"image","name":"a.png","size":1024,"contentType":"image/png"}`)
	h.Presign(c)
	if body := decodeBody(t, w); body["supported"] != false {
		t.Fatalf("supported = %v, want false", body["supported"])
	}
	if len(h.issued.keys) != 0 {
		t.Fatalf("签发失败不应登记凭据")
	}
}

// 正常对象：confirm 通过，返回 publicUrl 与真实大小。
func TestConfirmOK(t *testing.T) {
	base := &fakeStorage{kind: "s3", direct: service.DirectMethodPUT, statSize: 2048, statType: "image/png"}
	st := fakeStorageWithInspector{base}
	h := newTestUploadHandler(st, store.DefaultOps())
	key := "2026/12/abc.png"
	h.issued.register(key, "image", 8<<20, 0)

	c, w := newTestContext(http.MethodPost, "/api/upload/confirm", `{"kind":"image","key":"`+key+`","size":2048}`)
	h.Confirm(c)
	body := decodeBody(t, w)
	if w.Code != http.StatusOK || body["ok"] != true {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if body["url"] != "https://cdn.example.com/"+key {
		t.Fatalf("url = %v", body["url"])
	}
	if body["size"].(float64) != 2048 {
		t.Fatalf("size = %v", body["size"])
	}
	if len(base.deleted) != 0 {
		t.Fatalf("正常对象不应被删除: %v", base.deleted)
	}
	// 一次性消费
	if _, state := h.issued.lookup(key); state == issuedFound {
		t.Fatalf("confirm 成功后凭据应作废")
	}
}

// 超限对象：报错并删掉，避免对象存储被当图床。
func TestConfirmTooLargeDeletesObject(t *testing.T) {
	base := &fakeStorage{kind: "s3", direct: service.DirectMethodPUT, statSize: 9 << 20, statType: "image/png"}
	st := fakeStorageWithInspector{base}
	h := newTestUploadHandler(st, store.DefaultOps())
	key := "2026/12/big.png"
	h.issued.register(key, "image", 8<<20, 0)

	c, w := newTestContext(http.MethodPost, "/api/upload/confirm", `{"kind":"image","key":"`+key+`"}`)
	h.Confirm(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body=%s", w.Code, w.Body.String())
	}
	if len(base.deleted) != 1 || base.deleted[0] != key {
		t.Fatalf("超限对象应被删除, deleted=%v", base.deleted)
	}
}

// 实际大小超过申报大小：即便没超类型上限也要删掉，防止「申报 1MB、实传 5MB」白占存储。
// 请求体必须带上与签发时一致的申报大小，否则会在「参数与凭据不一致」处提前拦下、根本到不了 HEAD。
func TestConfirmExceedsDeclaredSize(t *testing.T) {
	base := &fakeStorage{kind: "s3", direct: service.DirectMethodPUT, statSize: 5 << 20, statType: "image/png"}
	st := fakeStorageWithInspector{base}
	h := newTestUploadHandler(st, store.DefaultOps())
	key := "2026/12/liar.png"
	h.issued.register(key, "image", 8<<20, 1<<20)

	body := `{"kind":"image","key":"` + key + `","size":` + strconv.Itoa(1<<20) + `}`
	c, w := newTestContext(http.MethodPost, "/api/upload/confirm", body)
	h.Confirm(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body=%s", w.Code, w.Body.String())
	}
	if len(base.deleted) != 1 || base.deleted[0] != key {
		t.Fatalf("超过申报大小的对象应被删除, deleted=%v", base.deleted)
	}
}

// 类型不符：image 类型下 HEAD 回来是 audio/* 也要删掉。
func TestConfirmTypeMismatchDeletesObject(t *testing.T) {
	base := &fakeStorage{kind: "s3", direct: service.DirectMethodPUT, statSize: 1024, statType: "text/html"}
	st := fakeStorageWithInspector{base}
	h := newTestUploadHandler(st, store.DefaultOps())
	key := "2026/12/x.png"
	h.issued.register(key, "image", 8<<20, 0)

	c, w := newTestContext(http.MethodPost, "/api/upload/confirm", `{"kind":"image","key":"`+key+`"}`)
	h.Confirm(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	if len(base.deleted) != 1 {
		t.Fatalf("类型不符对象应被删除, deleted=%v", base.deleted)
	}
}

// 未签发的 key：任何人都不能拿任意 key 让服务端删对象。
func TestConfirmUnsignedKey(t *testing.T) {
	base := &fakeStorage{kind: "s3", direct: service.DirectMethodPUT, statSize: 1024, statType: "image/png"}
	st := fakeStorageWithInspector{base}
	h := newTestUploadHandler(st, store.DefaultOps())

	c, w := newTestContext(http.MethodPost, "/api/upload/confirm", `{"kind":"image","key":"2026/12/never-issued.png"}`)
	h.Confirm(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	if len(base.deleted) != 0 {
		t.Fatalf("未签发 key 绝不能触发删除: %v", base.deleted)
	}
}

// 存储不支持 HEAD：明确拒绝，不能假装成功。
func TestConfirmStorageWithoutInspector(t *testing.T) {
	st := &fakeStorage{kind: "custom-nohead"}
	h := newTestUploadHandler(st, store.DefaultOps())
	key := "2026/12/abc.png"
	h.issued.register(key, "image", 8<<20, 0)

	c, w := newTestContext(http.MethodPost, "/api/upload/confirm", `{"kind":"image","key":"`+key+`"}`)
	h.Confirm(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body=%s", w.Code, w.Body.String())
	}
}

// 对象不存在（HEAD 报错）：提示重试，且不触发删除。
func TestConfirmObjectMissing(t *testing.T) {
	base := &fakeStorage{kind: "s3", direct: service.DirectMethodPUT, statErr: errors.New("NoSuchKey")}
	st := fakeStorageWithInspector{base}
	h := newTestUploadHandler(st, store.DefaultOps())
	key := "2026/12/abc.png"
	h.issued.register(key, "image", 8<<20, 0)

	c, w := newTestContext(http.MethodPost, "/api/upload/confirm", `{"kind":"image","key":"`+key+`"}`)
	h.Confirm(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	if len(base.deleted) != 0 {
		t.Fatalf("对象不存在时不应再发删除请求: %v", base.deleted)
	}
}

// 配置了对象存储但签名失败：响应必须带 reason=presign_failed，
// 前端靠它把「签名失败」和「本地磁盘不支持直传」区分开（gk-dc431a43）。
func TestPresignFailureCarriesReason(t *testing.T) {
	base := &fakeStorage{kind: "s3", direct: service.DirectMethodPUT, presignPutErr: errors.New("access denied")}
	h := newTestUploadHandler(base, store.DefaultOps())
	c, w := newTestContext(http.MethodPost, "/api/upload/presign",
		`{"kind":"image","name":"a.png","size":1024,"contentType":"image/png"}`)
	h.Presign(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if resp["supported"] != false {
		t.Fatalf("supported = %v, want false", resp["supported"])
	}
	if resp["reason"] != "presign_failed" {
		t.Fatalf("reason = %v, want presign_failed", resp["reason"])
	}
}

// 本地磁盘存储没有 Presigner：reason 必须是 local_storage，前端才会继续走 multipart。
func TestPresignLocalStorageReason(t *testing.T) {
	h := newTestUploadHandler(plainStorage{kind: "local"}, store.DefaultOps())
	c, w := newTestContext(http.MethodPost, "/api/upload/presign",
		`{"kind":"image","name":"a.png","size":1024,"contentType":"image/png"}`)
	h.Presign(c)
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if resp["reason"] != "local_storage" {
		t.Fatalf("reason = %v, want local_storage", resp["reason"])
	}
}

// 申报大小与凭据不一致：直接 400，且不能向对象存储发 HEAD。
func TestConfirmDeclaredSizeMismatchSkipsHead(t *testing.T) {
	base := &fakeStorage{kind: "s3", direct: service.DirectMethodPUT, statSize: 1024, statType: "image/png"}
	st := fakeStorageWithInspector{base}
	h := newTestUploadHandler(st, store.DefaultOps())
	key := "2026/12/size.png"
	h.issued.register(key, "image", 8<<20, 2048)
	c, w := newTestContext(http.MethodPost, "/api/upload/confirm",
		`{"kind":"image","key":"`+key+`","size":1024}`)
	h.Confirm(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body=%s", w.Code, w.Body.String())
	}
	if base.statCalls != 0 {
		t.Fatalf("参数不一致时不应发 HEAD, statCalls=%d", base.statCalls)
	}
}

// 凭据一次性：第一次 confirm 消费掉它，第二次必须报「已失效」，且不会再发 HEAD。
func TestConfirmConsumesCredentialBeforeHead(t *testing.T) {
	base := &fakeStorage{kind: "s3", direct: service.DirectMethodPUT, statSize: 1024, statType: "image/png"}
	st := fakeStorageWithInspector{base}
	h := newTestUploadHandler(st, store.DefaultOps())
	key := "2026/12/once.png"
	h.issued.register(key, "image", 8<<20, 1024)
	body := `{"kind":"image","key":"` + key + `","size":1024}`

	c1, w1 := newTestContext(http.MethodPost, "/api/upload/confirm", body)
	h.Confirm(c1)
	if w1.Code != http.StatusOK {
		t.Fatalf("首次 confirm status = %d, want 200, body=%s", w1.Code, w1.Body.String())
	}
	calls := base.statCalls

	c2, w2 := newTestContext(http.MethodPost, "/api/upload/confirm", body)
	h.Confirm(c2)
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("二次 confirm status = %d, want 400", w2.Code)
	}
	if base.statCalls != calls {
		t.Fatalf("凭据作废后不应再发 HEAD, statCalls=%d want %d", base.statCalls, calls)
	}
}

// 凭据过期：提示「已过期」而不是「已失效」，让用户知道要重新申请预签名。
func TestConfirmExpiredCredentialMessage(t *testing.T) {
	base := &fakeStorage{kind: "s3", direct: service.DirectMethodPUT, statSize: 1024, statType: "image/png"}
	st := fakeStorageWithInspector{base}
	h := newTestUploadHandler(st, store.DefaultOps())
	key := "2026/12/old.png"
	h.issued.registerWithExpiry(key, "image", 8<<20, 0, time.Now().Add(-time.Hour))
	c, w := newTestContext(http.MethodPost, "/api/upload/confirm", `{"kind":"image","key":"`+key+`"}`)
	h.Confirm(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	if !strings.Contains(w.Body.String(), "已过期") {
		t.Fatalf("过期凭据应提示已过期, body=%s", w.Body.String())
	}
}

// HEAD 不返回 Content-Type：按 fail-closed 处理，清理对象并要求重新上传，
// 避免借 PUT 直传写入无法校验类型的可执行内容。
func TestConfirmRejectsMissingContentType(t *testing.T) {
	base := &fakeStorage{kind: "s3", direct: service.DirectMethodPUT, statSize: 1024, statType: ""}
	st := fakeStorageWithInspector{base}
	h := newTestUploadHandler(st, store.DefaultOps())
	key := "2026/12/notype.png"
	h.issued.register(key, "image", 8<<20, 1024)
	c, w := newTestContext(http.MethodPost, "/api/upload/confirm",
		`{"kind":"image","key":"`+key+`","size":1024}`)
	h.Confirm(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body=%s", w.Code, w.Body.String())
	}
	if len(base.deleted) != 1 || base.deleted[0] != key {
		t.Fatalf("类型缺失时应清理对象: %v", base.deleted)
	}
}

// 真实本地存储虽然实现了 Presigner 接口（方法恒返回 ErrPresignNotSupported），
// presign 仍必须按 kind=local 返回 local_storage，前端才能走 multipart 中转。
func TestPresignRealLocalStorageReturnsLocalStorageReason(t *testing.T) {
	st, err := service.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStorage: %v", err)
	}
	h := NewUploadHandler(st, nil)
	c, w := newTestContext(http.MethodPost, "/api/upload/presign",
		`{"kind":"file","name":"a.docx","size":1024,"contentType":"application/vnd.openxmlformats-officedocument.wordprocessingml.document"}`)
	h.Presign(c)
	body := decodeBody(t, w)
	if body["supported"] != false || body["reason"] != "local_storage" {
		t.Fatalf("本地存储 presign 应返回 local_storage, body=%s", w.Body.String())
	}
}

// 容量治理：TTL 内高频签发不能无界增长，超过硬上限后按到期时间淘汰最旧的一批。
func TestIssuedKeysBoundedGrowth(t *testing.T) {
	r := newIssuedKeys()
	for i := 0; i < issuedKeysMaxEntries+500; i++ {
		exp := time.Now().Add(service.DefaultPresignTTL).Add(issuedConfirmGrace).Add(time.Duration(i) * time.Millisecond)
		r.registerWithExpiry("k"+strconv.Itoa(i), "image", 1<<20, 0, exp)
	}
	if len(r.keys) > issuedKeysMaxEntries {
		t.Fatalf("凭据表长度 = %d, want <= %d", len(r.keys), issuedKeysMaxEntries)
	}
	// 最早签发的应已被淘汰，最新签发的必须还在。
	if _, state := r.lookup("k0"); state == issuedFound {
		t.Fatalf("最旧的凭据应被淘汰")
	}
	last := "k" + strconv.Itoa(issuedKeysMaxEntries+499)
	if _, state := r.lookup(last); state != issuedFound {
		t.Fatalf("最新签发的凭据不应被淘汰")
	}
}

// 过期条目在到达清扫水位后被回收。
func TestIssuedKeysSweepsExpired(t *testing.T) {
	r := newIssuedKeys()
	past := time.Now().Add(-time.Hour)
	for i := 0; i < issuedKeysSweepAt; i++ {
		r.registerWithExpiry("old"+strconv.Itoa(i), "image", 1<<20, 0, past)
	}
	if len(r.keys) != issuedKeysSweepAt {
		t.Fatalf("预置条数 = %d, want %d", len(r.keys), issuedKeysSweepAt)
	}
	r.registerWithExpiry("fresh", "image", 1<<20, 0, time.Now().Add(time.Minute))
	if len(r.keys) != 1 {
		t.Fatalf("清扫后条数 = %d, want 1", len(r.keys))
	}
}

// 并发 confirm 抢同一个 key：consume 必须原子，只能有一个拿到凭据。
func TestIssuedKeysConsumeIsAtomic(t *testing.T) {
	r := newIssuedKeys()
	r.registerWithExpiry("only", "image", 1<<20, 0, time.Now().Add(time.Minute))

	const workers = 32
	var wg sync.WaitGroup
	var mu sync.Mutex
	found := 0
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, state := r.consume("only"); state == issuedFound {
				mu.Lock()
				found++
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()
	if found != 1 {
		t.Fatalf("并发 consume 命中数 = %d, want 1", found)
	}
	if len(r.keys) != 0 {
		t.Fatalf("凭据表长度 = %d, want 0", len(r.keys))
	}
}

// 开关关闭且已配置对象存储：服务器拒绝中转上传入口。
func TestUploadRelayBlockedForObjectStorage(t *testing.T) {
	ops := store.DefaultOps()
	ops.AllowRelayFallback = false
	h := newTestUploadHandler(&fakeStorage{kind: "s3"}, ops)
	c, w := newTestContext(http.MethodPost, "/api/upload?kind=image", "")
	h.Upload(c)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403, body=%s", w.Code, w.Body.String())
	}
}

// 开关打开：不再被这条规则拦截（后续因请求体不合法返回 400，不是 403）。
func TestUploadRelayAllowedWhenSwitchOn(t *testing.T) {
	ops := store.DefaultOps()
	ops.AllowRelayFallback = true
	h := newTestUploadHandler(&fakeStorage{kind: "s3"}, ops)
	c, w := newTestContext(http.MethodPost, "/api/upload?kind=image", "")
	h.Upload(c)
	if w.Code == http.StatusForbidden {
		t.Fatalf("开关打开时不应 403, body=%s", w.Body.String())
	}
}

// 本地磁盘永远允许中转（无回归）。
func TestUploadLocalStorageAlwaysAllowed(t *testing.T) {
	ops := store.DefaultOps()
	ops.AllowRelayFallback = false
	h := newTestUploadHandler(plainStorage{kind: "local"}, ops)
	c, w := newTestContext(http.MethodPost, "/api/upload?kind=image", "")
	h.Upload(c)
	if w.Code == http.StatusForbidden {
		t.Fatalf("本地存储不应被中转拦截, body=%s", w.Body.String())
	}
}
