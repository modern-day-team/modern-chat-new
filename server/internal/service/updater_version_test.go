package service

import (
	"reflect"
	"testing"
)

// 版本比较与资产挑选共同决定「有没有更新」和「下载哪个包」，判错会把用户引到
// 错误的安装包上，因此用表驱动把口径钉死（重构拆分文件时这些函数位置会变，
// 行为不能变）。

func TestCompareVersion(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want int
	}{
		{"完全相等", "1.2.3", "1.2.3", 0},
		{"v 前缀不影响比较", "v1.2.3", "1.2.3", 0},
		{"补丁号递增", "1.2.4", "1.2.3", 1},
		{"按数值比较而非字典序", "1.10.0", "1.9.9", 1},
		{"段数不足按 0 补齐", "1.2", "1.2.0", 0},
		{"预发布后缀不参与比较", "1.2.3-beta.1", "1.2.3", 0},
		{"构建元数据不参与比较", "1.2.3+build.7", "1.2.3", 0},
		{"大版本优先", "2.0", "1.99.99", 1},
		{"非法段按 0 处理", "1.x.3", "1.0.3", 0},
		{"空串等价于 0", "", "0", 0},
		{"反向比较", "1.2.2", "1.2.3", -1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := compareVersion(c.a, c.b); got != c.want {
				t.Fatalf("compareVersion(%q, %q) = %d，期望 %d", c.a, c.b, got, c.want)
			}
			if got := compareVersion(c.b, c.a); got != -c.want {
				t.Fatalf("compareVersion(%q, %q) = %d，期望 %d（对称性）", c.b, c.a, got, -c.want)
			}
		})
	}
}

func TestVersionParts(t *testing.T) {
	cases := []struct {
		in   string
		want []int
	}{
		{"1.2.3", []int{1, 2, 3}},
		{"v1.2.3", []int{1, 2, 3}},
		{" V2.0 ", []int{2, 0}},
		{"1.2.3-rc1", []int{1, 2, 3}},
		{"1.2.3+build", []int{1, 2, 3}},
		{"", []int{0}},
	}
	for _, c := range cases {
		if got := versionParts(c.in); !reflect.DeepEqual(got, c.want) {
			t.Fatalf("versionParts(%q) = %v，期望 %v", c.in, got, c.want)
		}
	}
}

func TestPickReleaseAsset(t *testing.T) {
	suffix := "-linux-" + goArch() + ".tar.gz"
	otherArch := "arm64"
	if goArch() == "arm64" {
		otherArch = "amd64"
	}

	t.Run("命中与 tag 版本一致的包", func(t *testing.T) {
		assets := []releaseAsset{
			{Name: "modernchat-1.2.2" + suffix},
			{Name: "modernchat-1.2.3" + suffix},
		}
		if got := pickReleaseAsset(assets, "v1.2.3"); got != "modernchat-1.2.3"+suffix {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("tag 不带 v 前缀同样命中", func(t *testing.T) {
		assets := []releaseAsset{{Name: "modernchat-2.0.0" + suffix}}
		if got := pickReleaseAsset(assets, "2.0.0"); got != "modernchat-2.0.0"+suffix {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("无同名包时退回到 modernchat 前缀的 linux 包", func(t *testing.T) {
		assets := []releaseAsset{
			{Name: "checksums" + suffix},
			{Name: "modernchat-1.2.0" + suffix},
		}
		if got := pickReleaseAsset(assets, "v9.9.9"); got != "modernchat-1.2.0"+suffix {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("忽略架构不匹配与其它系统的包", func(t *testing.T) {
		assets := []releaseAsset{
			{Name: "modernchat-1.2.3-linux-" + otherArch + ".tar.gz"},
			{Name: "modernchat-1.2.3-darwin-" + goArch() + ".tar.gz"},
		}
		if got := pickReleaseAsset(assets, "v1.2.3"); got != "" {
			t.Fatalf("期望挑不到包，实际 %q", got)
		}
	})

	t.Run("空资产列表返回空串", func(t *testing.T) {
		if got := pickReleaseAsset(nil, "v1.2.3"); got != "" {
			t.Fatalf("期望空串，实际 %q", got)
		}
	})
}
