//go:build !embedweb

package webui

import "testing"

// TestAssetsNilWithoutTag 默认构建（无 embedweb 标签）不接管静态资源：
// 绝大多数部署仍由 Nginx 托管前端，进程只提供 /api、/ws 与 /uploads。
func TestAssetsNilWithoutTag(t *testing.T) {
	if Assets() != nil {
		t.Fatal("未使用 embedweb 标签时 Assets() 应为 nil")
	}
}
