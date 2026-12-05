package handler

import "testing"

// 异地判定：IPv4 前两段（/16）变化才算异地。
func TestIsFreshIP(t *testing.T) {
	cases := []struct {
		prev, cur string
		want      bool
	}{
		{"", "203.0.113.7", false},            // 首次登录不算异地
		{"203.0.113.7", "203.0.113.7", false}, // 同一地址
		{"203.0.113.7", "203.0.9.9", false},   // 同 /16 换网段
		{"203.0.113.7", "198.51.100.7", true}, // 换 /16
		{"203.0.113.7", "203.0.113.8", false},
	}
	for _, c := range cases {
		if got := isFreshIP(c.prev, c.cur); got != c.want {
			t.Fatalf("isFreshIP(%q,%q)=%v want %v", c.prev, c.cur, got, c.want)
		}
	}
}

func TestPrefix16(t *testing.T) {
	if p, ok := prefix16("203.0.113.7"); !ok || p != "203.0" {
		t.Fatalf("prefix16=%q %v", p, ok)
	}
	if _, ok := prefix16("::1"); ok {
		t.Fatal("IPv6 不应返回前缀")
	}
	if _, ok := prefix16("203.0.113"); ok {
		t.Fatal("非四段不应返回前缀")
	}
}

func TestDeviceSummary(t *testing.T) {
	cases := map[string]string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0 Safari/537.36": "Chrome / Windows",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0) AppleWebKit/605.1.15 Version/17.0 Safari/604.1": "Safari / iOS",
		"Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 Chrome/119.0 Mobile Safari/537.36":    "Chrome / Android",
		"Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Edg/120.0 Chrome/120.0":                 "Edge / Windows",
		"MicroMessenger/8.0.40": "微信",
		"":                      "未知设备",
	}
	for ua, want := range cases {
		if got := deviceSummary(ua); got != want {
			t.Fatalf("deviceSummary(%q)=%q want %q", ua, got, want)
		}
	}
}
