package ws

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCachedConnStateSharesSessionLookup(t *testing.T) {
	h := NewHub(nil)
	key := connStateKey{uid: 7, sid: "sid-7", tv: 3}
	var calls atomic.Int64
	load := func() (string, error) {
		calls.Add(1)
		return "", nil
	}

	_, firstAt := h.cachedConnState(key, load)
	for i := 0; i < 7; i++ {
		_, checkedAt := h.cachedConnState(key, load)
		if !checkedAt.Equal(firstAt) {
			t.Fatalf("缓存命中应复用真实查库时刻：got %v, want %v", checkedAt, firstAt)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("同 uid/sid/tv 的 8 次复核应只查库 1 次，实际 %d", got)
	}
}

func TestCachedConnStateSeparatesSessions(t *testing.T) {
	h := NewHub(nil)
	var calls atomic.Int64
	load := func() (string, error) {
		calls.Add(1)
		return "", nil
	}
	h.cachedConnState(connStateKey{uid: 7, sid: "sid-a", tv: 3}, load)
	h.cachedConnState(connStateKey{uid: 7, sid: "sid-b", tv: 3}, load)
	h.cachedConnState(connStateKey{uid: 7, sid: "sid-a", tv: 4}, load)
	if got := calls.Load(); got != 3 {
		t.Fatalf("不同 sid / token_version 必须独立复核，实际查库 %d 次", got)
	}
}

func TestCachedConnStateCoalescesConcurrentMisses(t *testing.T) {
	h := NewHub(nil)
	key := connStateKey{uid: 9, sid: "sid-9", tv: 1}
	var calls atomic.Int64
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			h.cachedConnState(key, func() (string, error) {
				calls.Add(1)
				time.Sleep(10 * time.Millisecond)
				return "", nil
			})
		}()
	}
	close(start)
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("并发 miss 应合并为 1 次查询，实际 %d", got)
	}
}

func TestCachedConnStateDoesNotCacheErrors(t *testing.T) {
	h := NewHub(nil)
	key := connStateKey{uid: 11, sid: "sid-11", tv: 1}
	var calls atomic.Int64
	load := func() (string, error) {
		calls.Add(1)
		return "", errors.New("db unavailable")
	}
	for i := 0; i < 2; i++ {
		if result, _ := h.cachedConnState(key, load); result.err == nil {
			t.Fatal("应返回查询错误")
		}
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("查询失败不能缓存，实际查库 %d 次", got)
	}
}

func TestCachedConnStateCachesExplicitRejection(t *testing.T) {
	h := NewHub(nil)
	key := connStateKey{uid: 13, sid: "sid-13", tv: 1}
	var calls atomic.Int64
	load := func() (string, error) {
		calls.Add(1)
		return "账号已被封禁", nil
	}
	h.cachedConnState(key, load)
	result, _ := h.cachedConnState(key, load)
	if result.reason != "账号已被封禁" {
		t.Fatalf("应保留拒绝原因，got %q", result.reason)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("明确拒绝结果应在 TTL 内共享，实际查库 %d 次", got)
	}
}

func TestConnStateFlightsPanicWakesWaitersAndCleansUp(t *testing.T) {
	g := newConnStateFlights()
	key := connStateKey{uid: 15, sid: "sid-15", tv: 1}
	entered := make(chan struct{})
	release := make(chan struct{})
	leaderDone := make(chan struct{})
	leaderResult := make(chan connStateResult, 1)
	var calls atomic.Int64

	go func() {
		defer close(leaderDone)
		result, _ := g.Do(key, func() (connStateResult, time.Time) {
			calls.Add(1)
			close(entered)
			<-release
			panic("lookup panic")
		})
		leaderResult <- result
	}()
	<-entered

	const waiters = 16
	results := make(chan connStateResult, waiters)
	var ready sync.WaitGroup
	var done sync.WaitGroup
	ready.Add(waiters)
	done.Add(waiters)
	for i := 0; i < waiters; i++ {
		go func() {
			defer done.Done()
			defer func() {
				if r := recover(); r != nil {
					results <- connStateResult{err: errors.New("waiter unexpectedly became leader")}
				}
			}()
			ready.Done()
			result, _ := g.Do(key, func() (connStateResult, time.Time) {
				calls.Add(1)
				panic("waiter became leader")
			})
			results <- result
		}()
	}
	ready.Wait()
	// 让 16 个 waiter 都进入 <-c.done；leader 释放后它们必须被唤醒。
	time.Sleep(50 * time.Millisecond)
	close(release)

	finished := make(chan struct{})
	go func() {
		done.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("conn state flight panic 后等待者永久阻塞")
	}
	close(results)

	if got := calls.Load(); got != 1 {
		t.Fatalf("panic 后只应执行一次查询，实际 %d 次", got)
	}
	<-leaderDone
	gotLeader := <-leaderResult
	if gotLeader.err == nil {
		t.Fatal("leader 也应收到控制面错误，不能把 panic 当复核成功")
	}
	if !strings.Contains(gotLeader.err.Error(), "panic") {
		t.Fatalf("leader 错误应说明 panic，实际 %v", gotLeader.err)
	}
	for result := range results {
		if result.err == nil {
			t.Fatal("waiters 应收到控制面错误，而不是被当作复核成功")
		}
	}

	var nextCalls atomic.Int64
	result, checkedAt := g.Do(key, func() (connStateResult, time.Time) {
		nextCalls.Add(1)
		return connStateResult{}, time.Now()
	})
	if result.err != nil {
		t.Fatalf("panic 清理后下一次查询应成功：%v", result.err)
	}
	if checkedAt.IsZero() {
		t.Fatal("下一次查询应返回真实 checkedAt")
	}
	if got := nextCalls.Load(); got != 1 {
		t.Fatalf("panic 清理后应允许新 flight，实际执行 %d 次", got)
	}
}
