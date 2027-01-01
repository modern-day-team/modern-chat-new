package ws

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCallRecordPayload(t *testing.T) {
	info := callInfo{callID: "c-1", fromUID: 3, toUID: 7, mediaType: "audio"}
	got, err := callRecordPayload(info, "张三", 93)
	if err != nil {
		t.Fatalf("callRecordPayload: %v", err)
	}
	var c callRecordContent
	if err := json.Unmarshal([]byte(got), &c); err != nil {
		t.Fatalf("payload not valid json: %v (%s)", err, got)
	}
	if c.PeerID != 7 || c.CallerName != "张三" || c.Seconds != 93 || c.MediaType != "audio" {
		t.Fatalf("unexpected payload: %+v", c)
	}
	// 契约：通话记录里不再出现发起方 uid（callerId），改为可读的 callerName
	if strings.Contains(got, "callerId") {
		t.Fatalf("payload 不应再包含 callerId：%s", got)
	}
}

func TestCallRecordPayloadVideo(t *testing.T) {
	info := callInfo{callID: "c-2", fromUID: 5, toUID: 9, mediaType: "video"}
	got, _ := callRecordPayload(info, "李四", 3600)
	var c callRecordContent
	if err := json.Unmarshal([]byte(got), &c); err != nil {
		t.Fatalf("payload not valid json: %v", err)
	}
	if c.MediaType != "video" || c.Seconds != 3600 || c.CallerName != "李四" {
		t.Fatalf("unexpected payload: %+v", c)
	}
}

// 通话记录的 client_msg_id 必须放得进 VARCHAR(36)（messages / message_outbox 两处），
// 否则写库报 Data too long for column 'client_msg_id'，通话记录永远丢失。
func TestCallRecordClientMsgIDFitsColumn(t *testing.T) {
	cases := []string{
		"550e8400-e29b-41d4-a716-446655440000", // 前端 uuid()：36 位
		"c-1",
		"m1abc2def-xyz",
		"", // 空 callId 也要给一个合法长度的键
	}
	for _, id := range cases {
		got := callRecordClientMsgID(id)
		if got == "" {
			t.Fatalf("callId %q 生成了空键", id)
		}
		if len(got) > 36 {
			t.Fatalf("callId %q 生成的键 %q 长度 %d 超过 36", id, got, len(got))
		}
		if again := callRecordClientMsgID(id); again != got {
			t.Fatalf("同一 callId 必须生成同一键：%q vs %q", got, again)
		}
	}
}

func TestCallRecordClientMsgIDIsUniquePerCall(t *testing.T) {
	a := callRecordClientMsgID("550e8400-e29b-41d4-a716-446655440000")
	b := callRecordClientMsgID("550e8400-e29b-41d4-a716-446655440001")
	if a == b {
		t.Fatalf("不同 callId 不应得到同一个键：%q", a)
	}
	// 常规 36 位 UUID 会被压成 "call" + 32 位十六进制（恰好 36 位，完整保留 id）
	if len(a) != 36 || a[:4] != "call" {
		t.Fatalf("UUID 键应以 call 开头且长度 36，实际 %q（%d 位）", a, len(a))
	}
	if want := "call550e8400e29b41d4a716446655440000"; a != want {
		t.Fatalf("UUID 键应保持原 id 去连字符后的形式，期望 %q 实际 %q", want, a)
	}
}

// 未接听的通话不应写记录：writeCallRecord 依赖 acceptedAt 与时长，
// 这里锁住「acceptedAt 为零 / 时长不足 1 秒」两个前置判断的语义。
func TestCallRecordSkipsUnaccepted(t *testing.T) {
	info := callInfo{callID: "c-3", fromUID: 1, toUID: 2, mediaType: "audio"}
	if !info.acceptedAt.IsZero() {
		t.Fatal("expected zero acceptedAt for a fresh callInfo")
	}
	// 时长 < 1 秒也不写（与 recordCallUsage 同一口径）
	if !shouldSkipCallRecord(info, 0) {
		t.Fatal("0-second call must be skipped")
	}
}
