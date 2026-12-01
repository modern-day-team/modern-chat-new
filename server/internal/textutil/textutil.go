// Package textutil 提供与业务无关的纯文本工具。
//
// 放在独立叶子包里，是为了让 store 与 service 两层共用同一份实现，
// 而不必让其中一层反向依赖另一层。
package textutil

import "unicode/utf8"

// TruncateRunes 按字符（而非字节）截断，避免切坏中文等多字节字符。
// n <= 0 时返回空串；字符串本身不超过 n 个字符时原样返回。
func TruncateRunes(s string, n int) string {
	if n <= 0 || s == "" {
		return ""
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
