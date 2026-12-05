package service

import (
	"testing"
)

// TestIPLocationString 归属地与运营商的拼接口径（登录通知正文里直接用）。
func TestIPLocationString(t *testing.T) {
	cases := map[IPLocation]string{
		{}:                            "",
		{Region: "中国 北京"}:             "中国 北京",
		{ISP: "中国电信"}:                 "中国电信",
		{Region: "中国 北京", ISP: "中国联通"}: "中国 北京 · 中国联通",
	}
	for loc, want := range cases {
		if got := loc.String(); got != want {
			t.Fatalf("IPLocation%+v.String() = %q, want %q", loc, got, want)
		}
	}
}

// TestNormalizeISP 接口常返回英文公司名，要收成用户看得懂的中文；认不出的原样保留。
func TestNormalizeISP(t *testing.T) {
	cases := map[string]string{
		"ZEN-ECN":                                   "ZEN-ECN",
		"IDC, China Telecommunications Corporation": "中国电信",
		"CHINANET":                                  "中国电信",
		"CHINA UNICOM":                              "中国联通",
		"CMNET":                                     "中国移动",
		"GOOGLE":                                    "Google",
		"Amazon.com, Inc.":                          "Amazon",
		"":                                          "",
		"未知":                                        "",
	}
	for raw, want := range cases {
		if got := normalizeISP(raw); got != want {
			t.Fatalf("normalizeISP(%q) = %q, want %q", raw, got, want)
		}
	}
}

// TestCleanRegion 接口用空格分隔省市，还可能返回「保留」占位值。
func TestCleanRegion(t *testing.T) {
	cases := map[string]string{
		"中国 江苏 南京":     "中国 江苏 南京",
		"保留 保留 保留":     "",
		"中国 北京":        "中国 北京",
		"  中国   广东 深圳 ": "中国 广东 深圳",
		"":              "",
	}
	for raw, want := range cases {
		if got := cleanRegion(raw); got != want {
			t.Fatalf("cleanRegion(%q) = %q, want %q", raw, got, want)
		}
	}
}

// TestIsReservedIP 内网/回环/非法地址不查归属地（省一次外网请求）。
func TestIsReservedIP(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "192.168.1.9", "172.16.0.5", "not-an-ip", ""} {
		if !isReservedIP(ip) {
			t.Fatalf("%q 应视为保留地址", ip)
		}
	}
	for _, ip := range []string{"114.114.114.114", "8.8.8.8", "2408:8207::1"} {
		if isReservedIP(ip) {
			t.Fatalf("%q 不应视为保留地址", ip)
		}
	}
}

// TestLookupIPLocationReservedIsEmpty 保留地址直接返回空，且不会阻塞登录通知。
func TestLookupIPLocationReservedIsEmpty(t *testing.T) {
	if got := LookupIPLocation("127.0.0.1"); got.String() != "" {
		t.Fatalf("回环地址不应查到归属地：%q", got.String())
	}
}