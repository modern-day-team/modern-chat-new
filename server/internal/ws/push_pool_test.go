package ws

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// runPushJobs 必须执行完全部任务，且并发数不超过 workers 与进程级名额。
func TestRunPushJobsBoundedConcurrency(t *testing.T) {
	const total = 32
	const workers = 4
	jobs := make([]pushJob, total)
	for i := range jobs {
		jobs[i] = pushJob{payload: ginH{"i": i}}
	}

	var current, maxSeen, done atomic.Int32
	var wg sync.WaitGroup
	// 用 4 个名额的 sem 模拟进程级并发上限。
	sem := make(chan struct{}, workers)
	runPushJobs(jobs, workers, sem, func(job pushJob) {
		wg.Add(1)
		defer wg.Done()
		cur := current.Add(1)
		for {
			m := maxSeen.Load()
			if cur <= m || maxSeen.CompareAndSwap(m, cur) {
				break
			}
		}
		time.Sleep(2 * time.Millisecond)
		current.Add(-1)
		done.Add(1)
	})

	wg.Wait()
	if done.Load() != total {
		t.Fatalf("done=%d want %d", done.Load(), total)
	}
	if m := maxSeen.Load(); m > workers {
		t.Fatalf("max concurrency=%d 超过上限 %d", m, workers)
	}
	if len(sem) != 0 {
		t.Fatalf("并发名额未归还: len=%d", len(sem))
	}
}

// 名额被其它批次占满时，本批退化为串行执行，任务不丢、不额外占名额。
func TestRunPushJobsFallsBackToSerialWhenSemFull(t *testing.T) {
	sem := make(chan struct{}, 1)
	sem <- struct{}{} // 名额已被占用

	jobs := []pushJob{{payload: ginH{"i": 1}}, {payload: ginH{"i": 2}}, {payload: ginH{"i": 3}}}
	var current, maxSeen, done atomic.Int32
	runPushJobs(jobs, 4, sem, func(job pushJob) {
		cur := current.Add(1)
		for {
			m := maxSeen.Load()
			if cur <= m || maxSeen.CompareAndSwap(m, cur) {
				break
			}
		}
		time.Sleep(2 * time.Millisecond)
		current.Add(-1)
		done.Add(1)
	})
	if done.Load() != 3 {
		t.Fatalf("done=%d want 3", done.Load())
	}
	if maxSeen.Load() != 1 {
		t.Fatalf("名额已满时应串行执行，max concurrency=%d", maxSeen.Load())
	}
	if len(sem) != 1 {
		t.Fatalf("不应释放别人的名额: len=%d", len(sem))
	}
}
