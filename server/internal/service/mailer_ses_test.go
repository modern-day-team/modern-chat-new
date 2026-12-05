package service

import (
	"sort"
	"testing"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
)

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func assertVars(t *testing.T, name string, got map[string]string, want ...string) {
	t.Helper()
	sort.Strings(want)
	keys := keysOf(got)
	if len(keys) != len(want) {
		t.Fatalf("%s 变量数量 %d，期望 %d：got=%v want=%v", name, len(keys), len(want), keys, want)
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("%s 变量名不一致：got=%v want=%v（模板在腾讯云已过审，变量名必须逐字对应）", name, keys, want)
		}
	}
	for k, v := range got {
		if v == "" {
			t.Fatalf("%s 变量 %q 为空：模板会被填成空白", name, k)
		}
	}
}

// TestSESTemplateVars 模板变量名必须与腾讯云 SES 已过审的正文一致：
//
//	验证码    240868
//	重置密码  240870
//	通知      240871
//	公告      240872
func TestSESTemplateVars(t *testing.T) {
	assertVars(t, "验证码", sesCodeData("a@b.com", "alice", "135790", 10*time.Minute),
		"code", "email", "minutes", "username", "year")

	assertVars(t, "重置密码", sesResetData("a@b.com", "alice", "tok-abc"),
		"token", "email", "minutes", "username", "year")

	assertVars(t, "通知", sesNoticeData("a@b.com", "alice", "系统维护", "今晚 23:00 起维护", "system-9"),
		"noticeTitle", "noticeContent", "noticePath", "username", "email", "time", "year")

	assertVars(t, "公告", sesAnnounceData("a@b.com", "系统维护", "今晚 23:00 起维护", "system-9"),
		"noticeTitle", "noticeContent", "noticePath", "email", "time", "year")
}

// TestSESDisplayNameFallback 注册阶段还没有用户名时，{{username}} 用邮箱前缀兜底，
// 不能是空串（否则邮件里出现「尊敬的 ，」）。
func TestSESDisplayNameFallback(t *testing.T) {
	if got := sesDisplayName("", "alice@example.com"); got != "alice" {
		t.Fatalf("邮箱前缀兜底失败：%q", got)
	}
	if got := sesDisplayName("bob", "alice@example.com"); got != "bob" {
		t.Fatalf("有用户名时应原样使用：%q", got)
	}
}

// TestSESResetMinutes 模板正文写的是「{{minutes}} 分钟内有效」，
// 必须与 password_reset 的真实有效期（15 分钟）一致。
func TestSESResetMinutes(t *testing.T) {
	if got := sesResetData("a@b.com", "alice", "t")["minutes"]; got != "15" {
		t.Fatalf("重置链接有效期应为 15 分钟，got %q", got)
	}
}

// TestSESTriggerType 触发类邮件（验证码/重置）必须走 TriggerType=1，
// 通知/公告走 0；腾讯云按这一区分统计退信与投诉率，混用会被限流。
func TestSESTriggerType(t *testing.T) {
	if got := sesTriggerType(config.SESPurposeCode); got != 1 {
		t.Fatalf("验证码应为触发类，got %d", got)
	}
	if got := sesTriggerType(config.SESPurposeReset); got != 1 {
		t.Fatalf("重置密码应为触发类，got %d", got)
	}
	if got := sesTriggerType(config.SESPurposeNotice); got != 0 {
		t.Fatalf("通知应为群发类，got %d", got)
	}
	if got := sesTriggerType(config.SESPurposeAnnounce); got != 0 {
		t.Fatalf("公告应为群发类，got %d", got)
	}
}

// TestSESTemplateFor 未配置模板时返回空串，调用方据此回退 SMTP/API 通道。
func TestSESTemplateFor(t *testing.T) {
	cfg := config.SESConfig{TemplateCode: "240868", TemplateReset: "240870"}
	if got := cfg.TemplateFor(config.SESPurposeNotice); got != "" {
		t.Fatalf("未配置通知模板应返回空，got %q", got)
	}
	if got := cfg.TemplateFor(config.SESPurposeReset); got != "240870" {
		t.Fatalf("重置模板 ID 不符：%q", got)
	}
}

// TestSESLoginDataVars 固化「账号登录通知」模板（240879）的变量集合：
// 模板已过审，变量名改动会让 SES 直接拒发。
func TestSESLoginDataVars(t *testing.T) {
	data := sesLoginData("someone@example.com", "alice", "203.0.113.7", "Chrome / Windows", "中国 江苏 南京 · 中国电信")
	for _, k := range []string{"username", "email", "loginTime", "loginDevice", "loginLocation", "loginIp", "year"} {
		if _, ok := data[k]; !ok {
			t.Fatalf("缺少变量 %s", k)
		}
	}
	if len(data) != 7 {
		t.Fatalf("变量数量 %d，期望 7", len(data))
	}
	if data["username"] != "alice" || data["loginIp"] != "203.0.113.7" {
		t.Fatalf("取值不对: %v", data)
	}

	// 缺项兜底：模板不允许空值，否则邮件排版会缺行。
	fallback := sesLoginData("bob@example.com", "", "", "", "")
	if fallback["username"] != "bob" {
		t.Fatalf("用户名应回退邮箱前缀，得到 %q", fallback["username"])
	}
	if fallback["loginDevice"] != "未知设备" || fallback["loginLocation"] != "未知地区" || fallback["loginIp"] != "未知" {
		t.Fatalf("兜底文案不对: %v", fallback)
	}
}
