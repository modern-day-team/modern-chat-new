package plugin

import (
	"strings"
	"testing"
)

// 这三个纯函数决定了「插件权限变更要不要写审计」「插件数据键是否合法」
// 「manifest 里的依赖/权限列表能否解析」，此前没有任何测试覆盖，
// 改动风险全压在下游接口测试上。

func TestDecodeStringList(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{name: "空串返回 nil", raw: "", want: nil},
		{name: "纯空白返回 nil", raw: "  \n\t ", want: nil},
		{name: "非法 JSON 返回 nil", raw: "{oops", want: nil},
		{name: "空数组", raw: "[]", want: []string{}},
		{name: "正常列表", raw: `["camera","clipboard"]`, want: []string{"camera", "clipboard"}},
		{name: "类型不符返回 nil", raw: `{"a":1}`, want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decodeStringList(tc.raw)
			if len(got) != len(tc.want) {
				t.Fatalf("decodeStringList(%q) = %v，期望 %v", tc.raw, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("decodeStringList(%q) = %v，期望 %v", tc.raw, got, tc.want)
				}
			}
		})
	}
}

// jsonSetEqual 比较「权限集合」是否真的变了：顺序不同不算变更，
// 元素不同或数量不同都算，否则权限收放不会进审计。
func TestJSONSetEqual(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{name: "完全相同", a: `["a","b"]`, b: `["a","b"]`, want: true},
		{name: "顺序不同视为相同", a: `["b","a"]`, b: `["a","b"]`, want: true},
		{name: "元素不同", a: `["a","b"]`, b: `["a","c"]`, want: false},
		{name: "数量不同", a: `["a"]`, b: `["a","b"]`, want: false},
		{name: "空数组对空数组", a: `[]`, b: `[]`, want: true},
		{name: "重复元素不抵消", a: `["a","a"]`, b: `["a","b"]`, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := jsonSetEqual(tc.a, tc.b); got != tc.want {
				t.Fatalf("jsonSetEqual(%q, %q) = %v，期望 %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

func TestValidPluginDataKey(t *testing.T) {
	cases := []struct {
		name string
		key  string
		want bool
	}{
		{name: "空键非法", key: "", want: false},
		{name: "单字符合法", key: "a", want: true},
		{name: "上限边界合法", key: strings.Repeat("k", pluginDataMaxKeyLen), want: true},
		{name: "超一位非法", key: strings.Repeat("k", pluginDataMaxKeyLen+1), want: false},
		// 上限按字符数算：120 个汉字合法，但不该被字节长度卡住
		{name: "汉字按字符计数", key: strings.Repeat("考", pluginDataMaxKeyLen), want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := validPluginDataKey(tc.key); got != tc.want {
				t.Fatalf("validPluginDataKey(len=%d) = %v，期望 %v", len([]rune(tc.key)), got, tc.want)
			}
		})
	}
}
