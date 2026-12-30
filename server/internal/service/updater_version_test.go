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

// 发布口径版本比较：预发行版视为同主体正式版之后的新构建（本项目由合并进
// main 自动递增 pre.NNN 产生），跨主体仍按数字段比较。
func TestCompareReleaseVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v1.2.3", "1.2.3", 0},
		{"v1.2.4", "v1.2.3", 1},
		{"1.10.0", "1.9.9", 1},
		{"v0.16.0261226-pre.001", "v0.16.0261226-pre.000", 1},
		{"v0.16.0261226-pre.010", "v0.16.0261226-pre.009", 1},
		{"v0.16.0261226-pre.000", "v0.16.0261226", 1},
		{"v0.16.0261226", "v0.16.0261226-pre.000", -1},
		{"v0.17.0", "v0.16.0261226-pre.999", 1},
		{"v0.16.0261226-pre.999", "v0.17.0", -1},
		{"v0.16.0261226-pre.002", "v0.16.0261226-pre.2", 0},
	}
	for _, c := range cases {
		if got := compareReleaseVersion(c.a, c.b); got != c.want {
			t.Errorf("compareReleaseVersion(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
		if got := compareReleaseVersion(c.b, c.a); got != -c.want {
			t.Errorf("compareReleaseVersion(%q,%q)=%d want %d", c.b, c.a, got, -c.want)
		}
	}
}

// isNewerRelease：稳定版通道允许「预发行版 → 同主体正式版」回切，其余按
// compareReleaseVersion 口径。
func TestIsNewerRelease(t *testing.T) {
	cases := []struct {
		channel, remote, local string
		want                   bool
	}{
		{"stable", "v0.17.0", "v0.16.0", true},
		{"stable", "v0.16.0", "v0.16.0", false},
		{"stable", "v0.16.0", "v0.16.0-pre.003", true}, // 稳定版通道允许从同主体预发行版切回正式版
		{"beta", "v0.16.0-pre.004", "v0.16.0-pre.003", true},
		{"beta", "v0.16.0-pre.003", "v0.16.0-pre.003", false},
		{"beta", "v0.16.0", "v0.16.0-pre.003", false}, // 尝鲜版上同主体预发行版本就是最新
	}
	for _, c := range cases {
		if got := isNewerRelease(c.channel, c.remote, c.local); got != c.want {
			t.Errorf("isNewerRelease(%q,%q,%q)=%v want %v", c.channel, c.remote, c.local, got, c.want)
		}
	}
}

// pickLatestRelease 在候选列表中忽略 draft / 非法 tag，选出最高版本。
func TestPickLatestRelease(t *testing.T) {
	list := []releaseInfo{
		{TagName: "v0.16.0261226-pre.002", Prerelease: true},
		{TagName: "v0.16.0261226", Prerelease: false},
		{TagName: "v0.16.0261226-pre.003", Prerelease: true},
		{TagName: "latest", Prerelease: true},
		{TagName: "v9.9.9", Draft: true, Prerelease: true},
	}
	got, ok := pickLatestRelease(list)
	if !ok || got.TagName != "v0.16.0261226-pre.003" {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
	if _, ok := pickLatestRelease([]releaseInfo{{TagName: "v1.0.0", Draft: true}}); ok {
		t.Fatal("draft-only list should have no candidate")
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
