package store

import (
	"testing"

	"github.com/modern-day-team/modern-chat-new/server/internal/model"
)

// planClaim 决定 Claim 领取到的行如何更新：pending 不动 attempts；
// 租约过期的 processing 递增 attempts；达到重试上限的转死信且不再返回。
func TestPlanClaim(t *testing.T) {
	events := []model.MessageOutbox{
		{ID: 1, Status: outboxStatusPending, Attempts: 0},
		{ID: 2, Status: outboxStatusProcessing, Attempts: 0},
		{ID: 3, Status: outboxStatusProcessing, Attempts: 2},
		{ID: 4, Status: outboxStatusProcessing, Attempts: outboxMaxAttempts - 2},
		{ID: 5, Status: outboxStatusProcessing, Attempts: outboxMaxAttempts - 1},
	}
	keep, pendingIDs, staleIDs, deadIDs := planClaim(events)

	if len(pendingIDs) != 1 || pendingIDs[0] != 1 {
		t.Fatalf("pendingIDs = %v, want [1]", pendingIDs)
	}
	if len(staleIDs) != 3 || staleIDs[0] != 2 || staleIDs[1] != 3 || staleIDs[2] != 4 {
		t.Fatalf("staleIDs = %v, want [2 3 4]", staleIDs)
	}
	// attempts=9 → 回收后第 10 次，达到上限，转入死信。
	if len(deadIDs) != 1 || deadIDs[0] != 5 {
		t.Fatalf("deadIDs = %v, want [5]", deadIDs)
	}
	if len(keep) != 4 {
		t.Fatalf("len(keep) = %d, want 4", len(keep))
	}
	for _, ev := range keep {
		if ev.ID == 5 {
			t.Fatalf("死信行不应返回给调用方: %#v", keep)
		}
	}
}

// 租约回收使 attempts 真正增长：反复回收（模拟 worker 每次领取后崩溃）最终转死信。
func TestPlanClaimLeaseLoopEventuallyDeadLetters(t *testing.T) {
	attempts := 0
	for round := 1; round <= outboxMaxAttempts+2; round++ {
		ev := model.MessageOutbox{ID: 9, Status: outboxStatusProcessing, Attempts: attempts}
		keep, _, staleIDs, deadIDs := planClaim([]model.MessageOutbox{ev})
		if attempts+1 >= outboxMaxAttempts {
			if len(deadIDs) != 1 || len(staleIDs) != 0 || len(keep) != 0 {
				t.Fatalf("round %d: attempts=%d 应转死信，got keep=%d stale=%v dead=%v", round, attempts, len(keep), staleIDs, deadIDs)
			}
			return
		}
		if len(staleIDs) != 1 || len(keep) != 1 {
			t.Fatalf("round %d: 应重新领取并递增 attempts，got keep=%d stale=%v dead=%v", round, len(keep), staleIDs, deadIDs)
		}
		attempts++
	}
	t.Fatalf("循环 %d 轮后仍未进入死信（attempts=%d）", outboxMaxAttempts+2, attempts)
}
