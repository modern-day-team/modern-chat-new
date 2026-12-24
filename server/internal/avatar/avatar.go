// Package avatar 定义头像的公开访问规则。
//
// 头像不是敏感内容，但必须能被未携带 Cookie 的其它账号与 CDN 回源读到，
// 所以它独立于受登录态保护的 /uploads 路由，走 /avatars 公开路由。
// 本包只放「哪些头像文件可以被公开」的判定，公开路由与历史头像迁移共用
// 同一份规则，避免把引用改写成路由其实提供不了的地址。
package avatar

import (
	"path/filepath"
	"strings"
)

// ExtWhitelist 公开头像允许的扩展名。
//
// 公开目录里的文件会按扩展名决定 Content-Type；放行 .html/.svg 之类
// 会让可执行内容类型被公开路由直接返回（nosniff 挡不住 text/html 渲染）。
// 头像上传、历史头像迁移与公开路由共用这份白名单，保证「能被公开路由取到」
// 与「能被迁移进公开目录」是同一套判定。
var ExtWhitelist = map[string]bool{
	".webp": true, ".png": true, ".jpg": true, ".jpeg": true, ".gif": true,
}

// IsExt 判断扩展名是否在公开头像白名单内。
func IsExt(ext string) bool {
	return ExtWhitelist[strings.ToLower(ext)]
}

// Ext 返回路径的扩展名（小写，含点）。
func Ext(rel string) string {
	return strings.ToLower(filepath.Ext(rel))
}

// IsSafeRel 校验公开头像的相对路径：只允许安全字符集、合法分段，
// 且扩展名必须在头像白名单内。
//
// 字符集限制：只有字母数字、点、横线、下划线与路径分隔符。用来把请求里的
// filepath 归一成可控字符集，反斜杠、盘符、控制字符、空段、点段一律拒绝。
//
// 公开路由在取文件前调用它；历史头像迁移在改写引用前也调用它——只有两边
// 判定一致，迁移后的 URL 才一定能在公开路由上取到。
func IsSafeRel(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || len(rel) > 256 {
		return false
	}
	if !IsExt(filepath.Ext(rel)) {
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
