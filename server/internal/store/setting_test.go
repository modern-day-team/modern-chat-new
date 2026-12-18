package store

import "testing"

// 注册邮箱验证的默认值必须是「开」，但只有显式 "false" 才关闭：
// 两者口径不同，写反了会让升级后的站点突然放开验证（安全回退）。
func TestOpsFromRequireEmailVerify(t *testing.T) {
	cases := []struct {
		name string
		raw  map[string]string
		want bool
	}{
		{"未配置默认开", map[string]string{}, true},
		{"显式开", map[string]string{KeySiteRequireEmailVerify: "true"}, true},
		{"显式关", map[string]string{KeySiteRequireEmailVerify: "false"}, false},
		{"脏值保持默认开", map[string]string{KeySiteRequireEmailVerify: "0"}, true},
		{"空串保持默认开", map[string]string{KeySiteRequireEmailVerify: "  "}, true},
	}
	for _, c := range cases {
		if got := OpsFrom(c.raw).RequireEmailVerify; got != c.want {
			t.Fatalf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// 通话开关默认开，只有显式 false 才关闭（升级不突然禁用）。
func TestOpsFromCallEnabled(t *testing.T) {
	cases := []struct {
		name string
		raw  map[string]string
		want bool
	}{
		{"未配置默认开", map[string]string{}, true},
		{"显式开", map[string]string{KeySiteCallEnabled: "true"}, true},
		{"显式关", map[string]string{KeySiteCallEnabled: "false"}, false},
		{"脏值保持默认开", map[string]string{KeySiteCallEnabled: "0"}, true},
		{"空串保持默认开", map[string]string{KeySiteCallEnabled: "  "}, true},
	}
	for _, c := range cases {
		if got := OpsFrom(c.raw).CallEnabled; got != c.want {
			t.Fatalf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if !knownKeys[KeySiteCallEnabled] {
		t.Fatal("callEnabled key must be whitelisted or settings.Save will skip it")
	}
}

// Invalidate 必须同时推进配置版本，供 /api/site 等响应缓存立即失效。
// （Save 需要 DB，这里只验证不依赖 DB 的 Invalidate 路径。）
func TestSettingStoreRevisionInvalidate(t *testing.T) {
	s := &SettingStore{}
	before := s.Revision()
	s.Invalidate()
	s.Invalidate()
	if got := s.Revision(); got != before+2 {
		t.Fatalf("revision = %d, want %d", got, before+2)
	}
}

// 邀请码开关方向相反：默认关、只有显式 "true" 才打开。
func TestOpsFromRequireInviteCode(t *testing.T) {
	if OpsFrom(map[string]string{}).RequireInviteCode {
		t.Fatal("未配置时邀请码应为关闭")
	}
	if !OpsFrom(map[string]string{KeySiteRequireInviteCode: "true"}).RequireInviteCode {
		t.Fatal("显式 true 时应开启")
	}
}

// 中转回退开关：默认关（配了对象存储就必须直传），只有显式 "true" 才允许中转。
func TestOpsFromAllowRelayFallback(t *testing.T) {
	cases := []struct {
		name string
		raw  map[string]string
		want bool
	}{
		{"未配置", map[string]string{}, false},
		{"显式 true", map[string]string{KeyStorageAllowRelayFallback: "true"}, true},
		{"显式 TRUE 容忍大小写", map[string]string{KeyStorageAllowRelayFallback: " TRUE "}, true},
		{"显式 false", map[string]string{KeyStorageAllowRelayFallback: "false"}, false},
		{"脏值", map[string]string{KeyStorageAllowRelayFallback: "yes-please"}, false},
		{"空串", map[string]string{KeyStorageAllowRelayFallback: ""}, false},
	}
	for _, c := range cases {
		if got := OpsFrom(c.raw).AllowRelayFallback; got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if knownKeys[KeyStorageAllowRelayFallback] != true {
		t.Fatal("allowRelayFallback key must be whitelisted or settings.Save will skip it")
	}
	if DefaultOps().AllowRelayFallback {
		t.Fatal("DefaultOps 里中转回退必须默认关闭")
	}
}
