package ws

import (
	"sync"
	"testing"
	"time"
)

func groupMember(uid uint) groupCallMember {
	return groupCallMember{UserID: uid, Nickname: "u"}
}

func TestGroupCallJoinLeaveLifecycle(t *testing.T) {
	m := newGroupCallManager()

	c1, ok := m.join(10, "call-1", "audio", groupMember(1))
	if !ok || c1 == nil {
		t.Fatal("first join should succeed")
	}
	if !c1.has(1) || len(c1.members) != 1 {
		t.Fatalf("unexpected members after first join: %+v", c1.members)
	}

	c2, ok := m.join(10, "call-1", "audio", groupMember(2))
	if !ok || c2 == nil || c2.id != c1.id || c2.convID != c1.convID {
		t.Fatal("second join should reuse the same call")
	}
	if _, ok := m.join(10, "call-2", "audio", groupMember(3)); ok {
		t.Fatal("a different callId in the same conv must not join")
	}
	if c2.id != "call-1" {
		t.Fatalf("existing call must not be overwritten, got %s", c2.id)
	}

	// 成员摘要快照
	if got := len(c2.snapshotMembers()); got != 2 {
		t.Fatalf("snapshot members = %d, want 2", got)
	}
	if !c2.has(1) || !c2.has(2) || c2.has(3) {
		t.Fatal("membership mismatch")
	}

	// 离开：成员减少但通话仍在
	m.leave(10, 1)
	if left := m.callByConv(10); left == nil || left.has(1) || !left.has(2) {
		t.Fatalf("after leave, call state wrong: %+v", left)
	}
	// 最后一人离开：整路移除
	m.leave(10, 2)
	if left := m.callByConv(10); left != nil {
		t.Fatal("empty call must be removed")
	}
}

func TestGroupCallCallByIDAndRemove(t *testing.T) {
	m := newGroupCallManager()
	m.join(7, "call-7", "audio", groupMember(1))
	if c := m.callByID("call-7"); c == nil || c.convID != 7 {
		t.Fatalf("callByID = %+v", c)
	}
	if c := m.callByID("missing"); c != nil {
		t.Fatal("unknown callId should be nil")
	}
	m.join(7, "call-7", "audio", groupMember(2))
	m.remove(7)
	if m.callByID("call-7") != nil {
		t.Fatal("remove should drop the call")
	}
}

func TestGroupCallCallByConvExpires(t *testing.T) {
	m := newGroupCallManager()
	m.join(9, "call-9", "audio", groupMember(1))
	m.mu.Lock()
	m.calls[9].created = time.Now().Add(-groupCallMaxTTL - time.Second)
	m.mu.Unlock()
	if c := m.callByConv(9); c != nil {
		t.Fatal("expired call must be dropped")
	}
	m.mu.Lock()
	left := len(m.calls)
	m.mu.Unlock()
	if left != 0 {
		t.Fatal("expired entry must be removed from map")
	}
}

func TestGroupCallSnapshotAllDropsExpired(t *testing.T) {
	m := newGroupCallManager()
	m.join(1, "c1", "audio", groupMember(1))
	m.join(2, "c2", "audio", groupMember(2))
	m.mu.Lock()
	m.calls[1].created = time.Now().Add(-groupCallMaxTTL - time.Second)
	m.mu.Unlock()
	all := m.snapshotAll()
	if len(all) != 1 || all[0].convID != 2 {
		t.Fatalf("snapshotAll = %+v, want only conv 2", all)
	}
}

func TestGroupCallMemberLimit(t *testing.T) {
	m := newGroupCallManager()
	for i := 1; i <= groupCallMaxMembers; i++ {
		if _, ok := m.join(5, "big", "audio", groupMember(uint(i))); !ok {
			t.Fatalf("join %d within limit failed", i)
		}
	}
	if _, ok := m.join(5, "big", "audio", groupMember(groupCallMaxMembers+1)); ok {
		t.Fatal("join beyond member limit must be rejected")
	}
}

// 并发 join/leave/查询/广播快照：验证所有 map 访问都在管理器锁内，
// 配合 -race 可捕获漏锁导致的并发 map 读写崩溃。
func TestGroupCallManagerConcurrentAccess(t *testing.T) {
	m := newGroupCallManager()
	var wg sync.WaitGroup
	for i := 1; i <= 16; i++ {
		wg.Add(1)
		go func(uid uint) {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				_, _ = m.join(10, "call-1", "audio", groupMember(uid))
				_ = m.callByID("call-1")
				_ = m.callByConv(10)
				_ = m.snapshotAll()
				_, _, _ = m.leaveByCall("call-1", uid)
			}
		}(uint(i))
	}
	wg.Wait()
}

func TestGroupCallLeaveByCallMismatchKeepsState(t *testing.T) {
	m := newGroupCallManager()
	m.join(3, "call-a", "audio", groupMember(1))
	// callId 不匹配时不能误删同会话的新通话状态。
	if _, removed, _ := m.leaveByCall("call-b", 1); removed {
		t.Fatal("mismatched callId must not remove a member")
	}
	if c := m.callByID("call-a"); c == nil || !c.has(1) {
		t.Fatalf("mismatched callId must keep state: %+v", c)
	}
	member, removed, left := m.leaveByCall("call-a", 1)
	if !removed || left != nil || member.UserID != 1 || member.joinedAt.IsZero() {
		t.Fatalf("leaveByCall: removed=%v left=%+v member=%+v", removed, left, member)
	}
}
