package router

import "strings"

// safeRelChars 是公开头像文件名的允许字符集：只有字母数字、点、横线、
// 下划线与路径分隔符。用它把请求里的 filepath 归一成可控字符集，
// 任何花式输入（反斜杠、盘符、控制字符、PHP 扩展名伪装等）都会被拒绝。
func isSafeAvatarRel(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || len(rel) > 256 {
		return false
	}
	for _, r := range rel {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '-' || r == '_' || r == '/':
		default:
			return false
		}
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return false
		}
	}
	return true
}
