package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// currentJob 返回当前任务（加锁读取，避免与后台更新流程竞争）。
func currentJob(t *testing.T, u *Updater) UpdateJob {
	t.Helper()
	u.jobsMu.Lock()
	defer u.jobsMu.Unlock()
	if u.jobID == "" {
		t.Fatal("expected a started job")
	}
	for _, j := range u.jobs {
		if j.ID == u.jobID {
			return j
		}
	}
	t.Fatalf("job %q not found", u.jobID)
	return UpdateJob{}
}

// TestBeginJobSourceUsesBuiltSHA 源码任务的基线必须取「已构建 commit」记录。
// 一次性工作区方案下安装目录不再 git pull，其 HEAD 长期停在旧位置，
// 若从安装目录取基线，后台任务列表会一直显示同一个过期编号。
func TestBeginJobSourceUsesBuiltSHA(t *testing.T) {
	dir := t.TempDir()
	u := NewUpdater(dir, "0", ReleaseSource{})
	u.SetLogDir(dir)

	const built = "1111111111111111111111111111111111111111"
	u.markBuiltSHA(built)

	u.beginJob("manual", "source")
	if got := currentJob(t, u).FromSHA; got != built {
		t.Fatalf("FromSHA=%q, want built sha %q", got, built)
	}
}

// TestBeginJobSourceFallsBackToGitHEAD 无构建记录时回退到安装目录 git HEAD；
// 两者都没有时基线留空，而不是写入一个错误编号。
func TestBeginJobSourceFallsBackToGitHEAD(t *testing.T) {
	dir := t.TempDir()
	u := NewUpdater(dir, "0", ReleaseSource{})
	u.SetLogDir(dir)

	u.beginJob("manual", "source")
	if got := currentJob(t, u).FromSHA; got != "" {
		t.Fatalf("FromSHA=%q, want empty when no built sha and no git repo", got)
	}
}

// TestSetJobTargetRecordsTargetSHA 源码更新算出的目标 commit 必须写入当前任务，
// 任务结束时不得被安装目录的旧 HEAD 覆盖。
func TestSetJobTargetRecordsTargetSHA(t *testing.T) {
	dir := t.TempDir()
	u := NewUpdater(dir, "0", ReleaseSource{})
	u.SetLogDir(dir)

	u.beginJob("manual", "source")
	u.setJobTarget("2222222222222222222222222222222222222222")
	u.finishJob()

	job := currentJob(t, u)
	if job.ToSHA != "2222222222222222222222222222222222222222" {
		t.Fatalf("ToSHA=%q, want recorded target sha", job.ToSHA)
	}
	if job.Result != "success" {
		t.Fatalf("Result=%q, want success", job.Result)
	}
}

// TestSetJobTargetPersistsToIndex 目标 commit 必须落盘，进程重启后仍可回看。
func TestSetJobTargetPersistsToIndex(t *testing.T) {
	dir := t.TempDir()
	u := NewUpdater(dir, "0", ReleaseSource{})
	u.SetLogDir(dir)

	u.beginJob("manual", "source")
	u.setJobTarget("3333333333333333333333333333333333333333")

	data, err := os.ReadFile(filepath.Join(dir, updateJobsFile))
	if err != nil {
		t.Fatalf("read jobs index: %v", err)
	}
	if !strings.Contains(string(data), "3333333333333333333333333333333333333333") {
		t.Fatalf("jobs index missing target sha: %s", string(data))
	}
}

// TestLoadJobsSettlesRestartingJobs 进程重启后（服务已拉起并加载索引），
// 停留在「重启中」的任务应结算为成功，否则历史列表永远显示未完成。
func TestLoadJobsSettlesRestartingJobs(t *testing.T) {
	dir := t.TempDir()
	u := NewUpdater(dir, "0", ReleaseSource{})
	u.SetLogDir(dir)

	u.beginJob("manual", "source")
	u.jobsMu.Lock()
	u.jobs[0].Result = "restarting"
	u.persistJobsLocked()
	u.jobsMu.Unlock()

	u2 := NewUpdater(dir, "0", ReleaseSource{})
	u2.SetLogDir(dir)
	u2.jobsMu.Lock()
	if len(u2.jobs) != 1 {
		u2.jobsMu.Unlock()
		t.Fatalf("expected 1 reloaded job, got %d", len(u2.jobs))
	}
	if u2.jobs[0].Result != "success" {
		u2.jobsMu.Unlock()
		t.Fatalf("Result=%q, want success after reload", u2.jobs[0].Result)
	}
	u2.jobsMu.Unlock()

	// 结算结果必须写回索引文件，避免下次启动重复处理。
	data, err := os.ReadFile(filepath.Join(dir, updateJobsFile))
	if err != nil {
		t.Fatalf("read jobs index: %v", err)
	}
	if strings.Contains(string(data), `"restarting"`) {
		t.Fatalf("jobs index still contains restarting: %s", string(data))
	}
}
