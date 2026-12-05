package service

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// newTestWatcher 构造一个绑定临时数据目录的 SourceWatcher；fetch/localSHA/start
// 在用例内被替换为桩函数，不联网、不启动 ticker、不执行 git。
func newTestWatcher(t *testing.T) (*SourceWatcher, *Updater) {
	t.Helper()
	dir := t.TempDir()
	u := NewUpdater(dir, "0", ReleaseSource{})
	u.SetLogDir(dir)
	w := NewSourceWatcher(u, time.Minute, dir)
	w.SetEnabled(true)
	return w, u
}

// TestSetHostScopedMarksAndDefaultsOn 本机专属机器：标记 hostScoped=true；
// 开关文件不存在时首次启动自动启用并落盘。
func TestSetHostScopedMarksAndDefaultsOn(t *testing.T) {
	dir := t.TempDir()
	u := NewUpdater(dir, "0", ReleaseSource{})
	u.SetLogDir(dir)
	w := NewSourceWatcher(u, time.Minute, dir)

	if st := w.State(); st.HostScoped || st.Enabled {
		t.Fatalf("expected hostScoped=false enabled=false, got %+v", st)
	}

	w.SetHostScoped(true)

	st := w.State()
	if !st.HostScoped {
		t.Fatalf("expected hostScoped=true, got %+v", st)
	}
	if !st.Enabled {
		t.Fatalf("expected auto-enabled on first boot, got %+v", st)
	}
	if _, err := os.Stat(w.enabledPath()); err != nil {
		t.Fatalf("expected enabled file persisted: %v", err)
	}
}

// TestSetHostScopedRespectsPersistedOff 站长手动关闭后再启动：不被「默认开启」覆盖。
func TestSetHostScopedRespectsPersistedOff(t *testing.T) {
	dir := t.TempDir()
	u := NewUpdater(dir, "0", ReleaseSource{})
	u.SetLogDir(dir)
	w := NewSourceWatcher(u, time.Minute, dir)
	w.SetEnabled(false) // 落盘 update-watch.enabled=0
	w.SetHostScoped(true)

	st := w.State()
	if !st.HostScoped {
		t.Fatalf("expected hostScoped=true, got %+v", st)
	}
	if st.Enabled {
		t.Fatalf("expected persisted off to be respected, got %+v", st)
	}
}

// TestSetHostScopedOffIsNoop 非本机专属机器：既不标记也不改动开关。
func TestSetHostScopedOffIsNoop(t *testing.T) {
	w, _ := newTestWatcher(t)
	w.SetEnabled(false)
	w.SetHostScoped(false)

	if st := w.State(); st.HostScoped || st.Enabled {
		t.Fatalf("expected no-op, got %+v", st)
	}
}

// TestWatcherTriggersOnRemoteChange 远端 sha 与本地不同 → 触发一次更新。
func TestWatcherTriggersOnRemoteChange(t *testing.T) {
	w, _ := newTestWatcher(t)
	w.fetch = func(context.Context) (string, error) { return "remote-sha-abcdef", nil }
	w.localSHA = func() (string, error) { return "local-sha-abcdef", nil }
	starts := 0
	w.start = func() bool { starts++; return true }

	w.tick()
	if st := w.State(); st.Result != "triggered" {
		t.Fatalf("expected triggered, got %+v", st)
	}
	if starts != 1 {
		t.Fatalf("expected start called once, got %d", starts)
	}
	if st := w.State(); st.TriggeredSHA != "remote-sha-abcdef" {
		t.Fatalf("triggered sha mismatch: %q", st.TriggeredSHA)
	}

	// 同一 commit 再次检查：已触发过，不再重复触发。
	w.tick()
	if starts != 1 {
		t.Fatalf("expected start still once after repeat, got %d", starts)
	}
	if st := w.State(); st.Result != "skipped" {
		t.Fatalf("expected skipped on repeat, got %+v", st)
	}
}

// TestWatcherNoTriggerOnSameSHA 远端与本地同 sha → up_to_date，不触发。
func TestWatcherNoTriggerOnSameSHA(t *testing.T) {
	w, _ := newTestWatcher(t)
	w.fetch = func(context.Context) (string, error) { return "same-sha-abcdef", nil }
	w.localSHA = func() (string, error) { return "same-sha-abcdef", nil }
	starts := 0
	w.start = func() bool { starts++; return true }

	w.tick()
	if st := w.State(); st.Result != "up_to_date" || !st.UpToDate {
		t.Fatalf("expected up_to_date, got %+v", st)
	}
	if starts != 0 {
		t.Fatalf("expected no trigger, start called %d", starts)
	}
}

// TestWatcherSkipsWhenBusy updater 忙 → 本轮跳过，不触发、不查远端。
func TestWatcherSkipsWhenBusy(t *testing.T) {
	w, u := newTestWatcher(t)
	u.mu.Lock()
	u.busy = true
	u.mu.Unlock()

	fetched := false
	w.fetch = func(context.Context) (string, error) { fetched = true; return "remote", nil }
	w.localSHA = func() (string, error) { return "local", nil }
	starts := 0
	w.start = func() bool { starts++; return true }

	w.tick()
	if st := w.State(); st.Result != "skipped" || !strings.Contains(st.SkipReason, "更新任务进行中") {
		t.Fatalf("expected busy skip, got %+v", st)
	}
	if starts != 0 || fetched {
		t.Fatalf("expected no fetch/trigger while busy: starts=%d fetched=%v", starts, fetched)
	}
}

// TestWatcherCheckFailedOnError 取远端 sha 失败 → check_failed、LastError 非空。
func TestWatcherCheckFailedOnError(t *testing.T) {
	w, _ := newTestWatcher(t)
	w.fetch = func(context.Context) (string, error) { return "", errors.New("network down") }
	w.localSHA = func() (string, error) { return "local", nil }
	starts := 0
	w.start = func() bool { starts++; return true }

	w.tick()
	st := w.State()
	if st.Result != "check_failed" {
		t.Fatalf("expected check_failed, got %+v", st)
	}
	if st.LastError == "" {
		t.Fatalf("expected non-empty LastError")
	}
	if st.UpToDate {
		t.Fatalf("expected UpToDate=false on failure")
	}
	if starts != 0 {
		t.Fatalf("expected no trigger on check failure, got %d", starts)
	}
}

// TestWatcherSkipsWhenDisabled 未启用 → 本轮跳过，不查远端。
func TestWatcherSkipsWhenDisabled(t *testing.T) {
	w, _ := newTestWatcher(t)
	w.SetEnabled(false)
	fetched := false
	w.fetch = func(context.Context) (string, error) { fetched = true; return "remote", nil }
	w.localSHA = func() (string, error) { return "local", nil }
	w.start = func() bool { return true }

	w.tick()
	if st := w.State(); st.Result != "skipped" {
		t.Fatalf("expected skipped when disabled, got %+v", st)
	}
	if fetched {
		t.Fatalf("expected no fetch when disabled")
	}
}
