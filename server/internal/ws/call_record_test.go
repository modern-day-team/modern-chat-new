package ws

import (
	"encoding/json"
	"testing"
)

func TestCallRecordPayload(t *testing.T) {
	info := callInfo{callID: "c-1", fromUID: 3, toUID: 7, mediaType: "audio"}
	got, err := callRecordPayload(info, 93)
	if err != nil {
		t.Fatalf("callRecordPayload: %v", err)
	}
	var c callRecordContent
	if err := json.Unmarshal([]byte(got), &c); err != nil {
		t.Fatalf("payload not valid json: %v (%s)", err, got)
	}
	if c.PeerID != 7 || c.CallerID != 3 || c.Seconds != 93 || c.MediaType != "audio" {
		t.Fatalf("unexpected payload: %+v", c)
	}
}

func TestCallRecordPayloadVideo(t *testing.T) {
	info := callInfo{callID: "c-2", fromUID: 5, toUID: 9, mediaType: "video"}
	got, _ := callRecordPayload(info, 3600)
	var c callRecordContent
	if err := json.Unmarshal([]byte(got), &c); err != nil {
		t.Fatalf("payload not valid json: %v", err)
	}
	if c.MediaType != "video" || c.Seconds != 3600 {
		t.Fatalf("unexpected payload: %+v", c)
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
