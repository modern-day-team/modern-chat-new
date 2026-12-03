package textutil

import (
	"testing"
	"unicode/utf8"
)

// TruncateRunes 按字符（rune）截断，避免切坏中文等多字节字符。
// 覆盖核心截断、边界（恰好等于/不足）、空串与非法 n 的异常输入。

func TestTruncateRunes_CoreTruncation(t *testing.T) {
	// 常规 ASCII：按字符截断
	if got := TruncateRunes("hello world", 5); got != "hello" {
		t.Fatalf("截断 5 字符应为 hello，got %q", got)
	}
	// 中文等多字节字符：按字符而非字节截断，不能切坏
	if got := TruncateRunes("你好，世界", 2); got != "你好" {
		t.Fatalf("中文截断 2 字符应为 你好，got %q", got)
	}
	// 混排：ASCII + 中文 + emoji（多字节），验证按 rune 计数
	if got := TruncateRunes("a你😀b", 2); got != "a你" {
		t.Fatalf("混排截断 2 字符应为 a你，got %q", got)
	}
}

func TestTruncateRunes_Boundary(t *testing.T) {
	// 长度恰好等于 n：原样返回，不截断
	if got := TruncateRunes("hello", 5); got != "hello" {
		t.Fatalf("长度等于 n 应原样返回，got %q", got)
	}
	// 长度小于 n：原样返回
	if got := TruncateRunes("hi", 10); got != "hi" {
		t.Fatalf("长度小于 n 应原样返回，got %q", got)
	}
	// 截断到 1 字符
	if got := TruncateRunes("abc", 1); got != "a" {
		t.Fatalf("截断 1 字符应为 a，got %q", got)
	}
	// 截断到与长度相同的中文
	if got := TruncateRunes("中文", 2); got != "中文" {
		t.Fatalf("中文长度等于 n 应原样返回，got %q", got)
	}
}

func TestTruncateRunes_EmptyAndInvalidN(t *testing.T) {
	// 空串：任何 n 都返回空串
	if got := TruncateRunes("", 5); got != "" {
		t.Fatalf("空串应返回空串，got %q", got)
	}
	// n <= 0：返回空串（异常/边界输入）
	for _, n := range []int{0, -1, -100} {
		if got := TruncateRunes("hello", n); got != "" {
			t.Fatalf("n=%d 应返回空串，got %q", n, got)
		}
	}
	// 空串 + n<=0 组合
	if got := TruncateRunes("", 0); got != "" {
		t.Fatalf("空串且 n=0 应返回空串，got %q", got)
	}
}

// 回归：任意 n 的截断结果都必须是合法 UTF-8，不残留半个多字节字符。
func TestTruncateRunes_NoBrokenMultibyte(t *testing.T) {
	s := "中文测试文本与emoji😀混合"
	for n := 1; n <= utf8.RuneCountInString(s)+1; n++ {
		got := TruncateRunes(s, n)
		if !utf8.ValidString(got) {
			t.Fatalf("n=%d 截断结果非法 UTF-8: %q", n, got)
		}
	}
}
