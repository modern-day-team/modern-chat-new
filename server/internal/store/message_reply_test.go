package store

import (
	"strings"
	"testing"
)

// 引用摘要：普通文本截断到 60 字，E2EE 密文必须原样保留（截断后客户端无法解密）。
func TestReplyBriefContent(t *testing.T) {
	cipher := "enc2." + strings.Repeat("A", 200)
	if got := replyBriefContent(cipher, false); got != cipher {
		t.Fatalf("密文引用应原样保留，实际长度 %d", len(got))
	}
	if got := replyBriefContent(cipher, true); got != "" {
		t.Fatalf("已撤回的引用应为空，实际 %q", got)
	}
	short := "先用来测试视频连通性"
	if got := replyBriefContent(short, false); got != short {
		t.Fatalf("短文本不应改动，实际 %q", got)
	}
	long := strings.Repeat("中", 70)
	got := replyBriefContent(long, false)
	if !strings.HasSuffix(got, "…") || len([]rune(got)) != 61 {
		t.Fatalf("超长文本应截断为 60 字 + 省略号，实际 runes=%d", len([]rune(got)))
	}
}
