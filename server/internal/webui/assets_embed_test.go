//go:build embedweb

package webui

import (
	"io/fs"
	"testing"
)

// TestAssetsEmbedded 嵌入构建下必须真的能读到 index.html。
// 这条测试只在 -tags embedweb 且 site/ 已填充时有意义，因此单独加标签：
// CI 的默认构建不跑它，单二进制打包流程用它自检。
func TestAssetsEmbedded(t *testing.T) {
	a := Assets()
	if a == nil {
		// 仓库里只保留 site/.gitkeep 占位，真正的产物由打包流程复制进来。
		// 没填充时跳过而不是失败：这条自检的目的是「打包后确认嵌入真的生效」，
		// 让默认的 -tags embedweb 编译检查也跑得通。
		t.Skip("site/ 未填充（尚未做单二进制打包），跳过嵌入自检")
	}
	if _, err := fs.Stat(a, "index.html"); err != nil {
		t.Fatalf("嵌入的站点缺少 index.html: %v", err)
	}
}
