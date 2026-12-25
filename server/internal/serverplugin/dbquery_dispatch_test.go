package serverplugin

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// TestDBQueryDispatchDeniedWithoutPermission 未声明 db.read 的插件调用 db.query 必须被拒。
func TestDBQueryDispatchDeniedWithoutPermission(t *testing.T) {
	r := NewRuntime("secret", nil)
	wp := &wasmPlugin{
		id:          900001,
		name:        "no-perm",
		manifest:    &Manifest{Name: "no-perm"},
		permissions: map[string]bool{},
	}
	_, err := r.dispatchHostCall(context.Background(), wp, "db.query", []byte(`{"sql":"SELECT id FROM messages"}`))
	if err == nil {
		t.Fatal("未声明 db.read 时应拒绝 db.query")
	}
	if !strings.Contains(err.Error(), "not granted") {
		t.Errorf("错误应说明未授权，got %v", err)
	}
}

// TestDBQueryDispatchDeniedWithoutProxy 声明了 db.read 但没有 dbProxy 时必须被拒。
func TestDBQueryDispatchDeniedWithoutProxy(t *testing.T) {
	r := NewRuntime("secret", nil)
	wp := &wasmPlugin{
		id:          900002,
		name:        "no-proxy",
		manifest:    &Manifest{Name: "no-proxy"},
		permissions: map[string]bool{"db.read": true},
	}
	_, err := r.dispatchHostCall(context.Background(), wp, "db.query", []byte(`{"sql":"SELECT id FROM messages"}`))
	if err == nil {
		t.Fatal("dbProxy 为 nil 时应拒绝 db.query")
	}
}

// TestDBQueryDispatchSuccessWritesAudit 成功路径要返回数据并写入脱敏审计。
func TestDBQueryDispatchSuccessWritesAudit(t *testing.T) {
	r := NewRuntime("secret", nil)
	drv := &fakeDriver{rows: []map[string]string{{"id": "1"}, {"id": "2"}}}
	db := openFakeDB(t, drv)
	allow := regexp.MustCompile("(?i)^messages$")
	wp := &wasmPlugin{
		id:          900003,
		name:        "ok",
		manifest:    &Manifest{Name: "ok"},
		permissions: map[string]bool{"db.read": true},
	}
	wp.dbProxy = NewDBProxy(db, allow, 10, 0, []string{"messages"})

	var mu sync.Mutex
	var actions []string
	var details []string
	r.SetDBAudit(func(_ context.Context, action, _ string, detail string) {
		mu.Lock()
		actions = append(actions, action)
		details = append(details, detail)
		mu.Unlock()
	})

	out, err := r.dispatchHostCall(context.Background(), wp, "db.query",
		[]byte(`{"sql":"SELECT id FROM messages WHERE body = 'top-secret'"}`))
	if err != nil {
		t.Fatalf("db.query 应成功，got %v", err)
	}
	if !strings.Contains(string(out), `"count":2`) {
		t.Errorf("返回值应包含 count:2，got %s", string(out))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(actions) != 1 || actions[0] != "server-plugin.db.query" {
		t.Fatalf("应写一条 query 审计，got %v", actions)
	}
	if strings.Contains(details[0], "top-secret") {
		t.Errorf("审计 detail 不得回显字面量: %q", details[0])
	}
	if !strings.Contains(details[0], "sql=") || !strings.Contains(details[0], "?") {
		t.Errorf("审计 detail 应是脱敏后的 SQL 摘要: %q", details[0])
	}
}

// TestDBQueryDispatchFailureWritesDeniedAudit 失败路径要写 denied 审计且不回显原始 SQL。
func TestDBQueryDispatchFailureWritesDeniedAudit(t *testing.T) {
	r := NewRuntime("secret", nil)
	drv := &fakeDriver{rows: []map[string]string{{"id": "1"}}}
	db := openFakeDB(t, drv)
	wp := &wasmPlugin{
		id:          900004,
		name:        "deny",
		manifest:    &Manifest{Name: "deny"},
		permissions: map[string]bool{"db.read": true},
	}
	wp.dbProxy = NewDBProxy(db, regexp.MustCompile("(?i)^messages$"), 10, 0, []string{"messages"})

	var mu sync.Mutex
	var actions []string
	var details []string
	r.SetDBAudit(func(_ context.Context, action, _ string, detail string) {
		mu.Lock()
		actions = append(actions, action)
		details = append(details, detail)
		mu.Unlock()
	})

	if _, err := r.dispatchHostCall(context.Background(), wp, "db.query",
		[]byte(`{"sql":"SELECT id FROM secrets WHERE token = 'abc123'"}`)); err == nil {
		t.Fatal("未授权的表应被拒绝")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(actions) != 1 || actions[0] != "server-plugin.db.denied" {
		t.Fatalf("应写一条 denied 审计，got %v", actions)
	}
	if strings.Contains(details[0], "abc123") {
		t.Errorf("denied 审计不得回显字面量: %q", details[0])
	}
}

// TestDBQueryDispatchRateLimited 连续调用超过突发额度后应被限流拒绝。
func TestDBQueryDispatchRateLimited(t *testing.T) {
	r := NewRuntime("secret", nil)
	drv := &fakeDriver{rows: []map[string]string{{"id": "1"}}}
	db := openFakeDB(t, drv)
	wp := &wasmPlugin{
		id:          900005,
		name:        "rate",
		manifest:    &Manifest{Name: "rate"},
		permissions: map[string]bool{"db.read": true},
	}
	wp.dbProxy = NewDBProxy(db, regexp.MustCompile("(?i)^messages$"), 10, 0, []string{"messages"})

	var limited bool
	for i := 0; i < 20; i++ {
		if _, err := r.dispatchHostCall(context.Background(), wp, "db.query",
			[]byte(`{"sql":"SELECT id FROM messages"}`)); err != nil {
			if strings.Contains(err.Error(), "rate limit") {
				limited = true
				break
			}
			t.Fatalf("第 %d 次调用出现非预期错误: %v", i+1, err)
		}
	}
	if !limited {
		t.Error("连续调用超过突发额度后应触发限流")
	}
}
