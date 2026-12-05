package service

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/modern-day-team/modern-chat-new/server/internal/config"
)

func TestNormalizeEmail(t *testing.T) {
	cases := map[string]string{
		"  User@Example.COM ": "user@example.com",
		"a@b.com":             "a@b.com",
		"":                    "",
	}
	for in, want := range cases {
		if got := NormalizeEmail(in); got != want {
			t.Fatalf("NormalizeEmail(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResetTargetNeverContainsToken(t *testing.T) {
	for _, link := range []string{
		"https://chat.example.com/forgot?token=abc123",
		"https://chat.example.com/reset/abc123",
		"not a url with abc123",
	} {
		got := resetTarget(link)
		if strings.Contains(got, "abc123") || strings.Contains(got, "?") {
			t.Fatalf("resetTarget(%q) 娉勯湶浜嗕护鐗屾垨鏌ヨ涓? %q", link, got)
		}
	}
}

func TestBuildResetMessage(t *testing.T) {
	m := NewMailer(config.SMTPConfig{Host: "smtp.qq.com", Port: "465", From: "no-reply@example.com"})
	link := "https://chat.example.com/forgot?token=abc123"
	token := "abc123"
	msg := string(buildResetMessage(m.Config(), "user@example.com", link, token))

	// 蹇呭澶村瓧娈?	for _, want := range []string{
		"From: ModernChat <no-reply@example.com>",
		"To: <user@example.com>",
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Transfer-Encoding: base64",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("缂哄皯澶村瓧娈?%q锛歕n%s", want, msg)
		}
	}

	// 涓婚鍚腑鏂囷紝蹇呴』鎸?RFC 2047 缂栫爜锛圙o 鐨?BEncoding 杈撳嚭灏忓啓 b锛屾爣璁板ぇ灏忓啓涓嶆晱鎰燂級
	subjLower := strings.ToLower(msg)
	if !strings.Contains(subjLower, "subject: =?utf-8?") {
		t.Fatalf("涓婚鏈寜 RFC 2047 缂栫爜锛歕n%s", msg)
	}

	// 姝ｆ枃锛歜ase64 瑙ｇ爜鍚庡簲鍖呭惈閲嶇疆閾炬帴
	sep := strings.Index(msg, "\r\n\r\n")
	if sep < 0 {
		t.Fatalf("缂哄皯澶撮儴涓庢鏂囩殑鍒嗛殧绌鸿锛歕n%s", msg)
	}
	body := strings.TrimSpace(msg[sep+4:])
	// RFC 2045锛歜ase64 姣忚涓嶈秴杩?76 瀛楃
	for _, line := range strings.Split(body, "\r\n") {
		if len(line) > 76 {
			t.Fatalf("base64 琛岄暱搴︿负 %d锛岃秴杩?76锛?s", len(line), line)
		}
	}
	dec, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(body, "\r\n", ""))
	if err != nil {
		t.Fatalf("姝ｆ枃涓嶆槸鍚堟硶 base64: %v", err)
	}
	if !strings.Contains(string(dec), link) {
		t.Fatalf("瑙ｇ爜鍚庣殑姝ｆ枃搴斿寘鍚噸缃摼鎺ワ紝got %q", dec)
	}
	// 閾炬帴涓嶅彲鐐规椂鐨勫厹搴曪細姝ｆ枃蹇呴』鍚屾椂缁欏嚭浠ょ墝鍘熸枃
	if !strings.Contains(string(dec), token) {
		t.Fatalf("瑙ｇ爜鍚庣殑姝ｆ枃搴斿寘鍚护鐗屽師鏂囷紝got %q", dec)
	}
}

// TestSendResetLinkWithoutSMTP 鏈厤缃?SMTP 鏃跺彧鎵撴棩蹇楋細涓嶅緱 panic銆佷笉寰楀鍙戙€?func TestSendResetLinkWithoutSMTP(t *testing.T) {
	m := NewMailer(config.SMTPConfig{})
	m.SendResetLink("user@example.com", "tester", "https://chat.example.com/forgot?token=t", "t")
}

// TestSendResetLinkDialFailure 鏈嶅姟绔笉鍙揪鏃跺け璐ュ彧璁版棩蹇楋紝涓?panic銆佷笉褰卞搷璋冪敤鏂广€?func TestSendResetLinkDialFailure(t *testing.T) {
	m := NewMailer(config.SMTPConfig{
		Host: "127.0.0.1", Port: "1", User: "u", Pass: "p", From: "no-reply@example.com",
	})
	m.SendResetLink("user@example.com", "tester", "https://chat.example.com/forgot?token=t", "t")
}

