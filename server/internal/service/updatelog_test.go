package service

import (
	"fmt"
	"testing"
)

// newTestUpdater 构造一个绑定到临时数据目录的 Updater，任务索引与日志都落在
// t.TempDir() 下的独立目录，测试之间互不干扰。
func newTestUpdater(t *testing.T) *Updater {
	t.Helper()
	dir := t.TempDir()
	u := NewUpdater(dir, "0", ReleaseSource{})
	u.SetLogDir(dir)
	return u
}

// TestLogWindowNoJob 无任务时返回空窗口，More=false。
func TestLogWindowNoJob(t *testing.T) {
	u := newTestUpdater(t)
	w := u.LogWindow(0, 0)
	if w.Start != 0 || w.End != 0 || w.Total != 0 || w.More {
		t.Fatalf("empty window mismatch: %+v", w)
	}
	if len(w.Lines) != 0 {
		t.Fatalf("expected no lines, got %d", len(w.Lines))
	}
}

// TestLogWindowEmptyFile 有任务但日志文件为空时仍是空窗口。
func TestLogWindowEmptyFile(t *testing.T) {
	u := newTestUpdater(t)
	u.beginJob("manual", "release")
	w := u.LogWindow(0, 0)
	if w.Start != 0 || w.End != 0 || w.Total != 0 || w.More || len(w.Lines) != 0 {
		t.Fatalf("empty-file window mismatch: %+v", w)
	}
}

// TestLogWindowTailDefault 80 行时默认窗口 = 最后 30 行（Start=50,End=80,Total=80,More=true）。
func TestLogWindowTailDefault(t *testing.T) {
	u := newTestUpdater(t)
	u.beginJob("manual", "release")
	for i := 0; i < 80; i++ {
		u.appendJobLine(fmt.Sprintf("line-%02d", i))
	}

	w := u.LogWindow(0, 0) // before=0 取最新；limit=0 默认 30
	if w.Start != 50 || w.End != 80 || w.Total != 80 || !w.More {
		t.Fatalf("tail window mismatch: %+v", w)
	}
	if len(w.Lines) != 30 {
		t.Fatalf("expected 30 lines, got %d", len(w.Lines))
	}
	if w.Lines[0] != "line-50" || w.Lines[len(w.Lines)-1] != "line-79" {
		t.Fatalf("tail window content mismatch: first=%q last=%q", w.Lines[0], w.Lines[len(w.Lines)-1])
	}
}

// TestLogWindowBeforePaging before=50 取更早 30 行（Start=20,End=50）。
func TestLogWindowBeforePaging(t *testing.T) {
	u := newTestUpdater(t)
	u.beginJob("manual", "release")
	for i := 0; i < 80; i++ {
		u.appendJobLine(fmt.Sprintf("line-%02d", i))
	}

	w := u.LogWindow(50, 0)
	if w.Start != 20 || w.End != 50 || w.Total != 80 || !w.More {
		t.Fatalf("before=50 window mismatch: %+v", w)
	}
	if len(w.Lines) != 30 || w.Lines[0] != "line-20" || w.Lines[len(w.Lines)-1] != "line-49" {
		t.Fatalf("before=50 content mismatch: %+v", w.Lines)
	}
}

// TestLogWindowBeforeStartClamp before=20 → Start=0 且 More=false。
func TestLogWindowBeforeStartClamp(t *testing.T) {
	u := newTestUpdater(t)
	u.beginJob("manual", "release")
	for i := 0; i < 80; i++ {
		u.appendJobLine(fmt.Sprintf("line-%02d", i))
	}

	w := u.LogWindow(20, 0)
	if w.Start != 0 || w.End != 20 || w.Total != 80 || w.More {
		t.Fatalf("before=20 window mismatch: %+v", w)
	}
	if len(w.Lines) != 20 || w.Lines[0] != "line-00" || w.Lines[len(w.Lines)-1] != "line-19" {
		t.Fatalf("before=20 content mismatch: %+v", w.Lines)
	}
}

// TestNormalizeWindowLimitClamp limit=0→默认 30；limit=500→clamp 到 100；负值按实现口径
// 视为 <=0，同样回退默认 30。
func TestNormalizeWindowLimitClamp(t *testing.T) {
	all := make([]string, 150)
	for i := range all {
		all[i] = fmt.Sprintf("l-%d", i)
	}

	// limit=0 → 默认 30
	if w := normalizeWindow(all, 0, 0); w.End != 150 || w.Start != 120 || len(w.Lines) != 30 {
		t.Fatalf("limit=0 expected default 30: %+v", w)
	}
	// limit=500 → clamp 100
	if w := normalizeWindow(all, 0, 500); w.End != 150 || w.Start != 50 || len(w.Lines) != 100 {
		t.Fatalf("limit=500 expected clamp 100: %+v", w)
	}
	// 负值按实现口径：limit<=0 走默认 30
	if w := normalizeWindow(all, 0, -5); w.End != 150 || w.Start != 120 || len(w.Lines) != 30 {
		t.Fatalf("limit=-5 expected default 30: %+v", w)
	}
}

// TestJobsIndexPrune 写入 55 条任务后索引只保留 50 条（淘汰最旧），重载索引后仍能
// 按 id 读取历史窗口。
func TestJobsIndexPrune(t *testing.T) {
	u := newTestUpdater(t)
	for i := 0; i < 55; i++ {
		u.beginJob("manual", "release")
		u.appendJobLine(fmt.Sprintf("job-line-%d", i))
	}

	if len(u.jobs) != maxUpdateJobs {
		t.Fatalf("expected %d jobs after prune, got %d", maxUpdateJobs, len(u.jobs))
	}
	if u.jobs[0].ID != "6" || u.jobs[len(u.jobs)-1].ID != "55" {
		t.Fatalf("prune kept wrong ids: first=%q last=%q", u.jobs[0].ID, u.jobs[len(u.jobs)-1].ID)
	}

	// 最旧（id=1）已被淘汰：历史窗口不可读。
	if _, ok := u.JobLogWindow("1", 0, 0); ok {
		t.Fatalf("expected pruned job id=1 to be unreadable")
	}

	// 模拟进程重启：新 Updater 重新加载索引文件。
	dir := t.TempDir()
	u2 := NewUpdater(dir, "0", ReleaseSource{})
	u2.SetLogDir(dir)
	for i := 0; i < 55; i++ {
		u2.beginJob("manual", "release")
		u2.appendJobLine(fmt.Sprintf("job-line-%d", i))
	}
	u3 := NewUpdater(dir, "0", ReleaseSource{})
	u3.SetLogDir(dir)
	if len(u3.jobs) != maxUpdateJobs {
		t.Fatalf("reloaded job count mismatch: %d", len(u3.jobs))
	}

	// 重载后按 id 读取最近任务的历史窗口。
	w, ok := u3.JobLogWindow("55", 0, 0)
	if !ok {
		t.Fatalf("expected job id=55 readable after reload")
	}
	if w.Total != 1 || len(w.Lines) != 1 || w.Lines[0] != "job-line-54" {
		t.Fatalf("history window mismatch: %+v", w)
	}
}
