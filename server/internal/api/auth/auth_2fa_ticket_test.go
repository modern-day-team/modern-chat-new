package auth

import "testing"

// 登录期发邮箱验证码不应消耗 2FA 票据的校验尝试次数：
// 否则连续点几次「发送验证码」就会把 5 次额度用完，正确验证码也失效。
func TestTwofaEmailCodePeekDoesNotConsumeAttempts(t *testing.T) {
	uid, err := twofaIssueTicket(42)
	if err != nil {
		t.Fatal(err)
	}
	defer twofaDropTicket(uid)
	// 超过 5 次的重复发码只读不写，票据仍然有效且不累计尝试。
	for i := 0; i < 10; i++ {
		got, alive := twofaPeekTicket(uid)
		if !alive || got != 42 {
			t.Fatalf("第 %d 次 peek 失败: uid=%d alive=%v", i+1, got, alive)
		}
	}
	// 校验侧仍有完整的 5 次尝试额度。
	for i := 0; i < twofaTicketMaxTries; i++ {
		if _, alive := twofaTakeTicket(uid); !alive {
			t.Fatalf("第 %d 次 verify 应有效", i+1)
		}
	}
	if _, alive := twofaTakeTicket(uid); alive {
		t.Fatal("第 6 次 verify 应因尝试次数耗尽而失效")
	}
}

func TestTwofaTicketPeekUnknownAndDropped(t *testing.T) {
	if _, alive := twofaPeekTicket("no-such-ticket"); alive {
		t.Fatal("未知票据应无效")
	}
	uid, err := twofaIssueTicket(7)
	if err != nil {
		t.Fatal(err)
	}
	twofaDropTicket(uid)
	if _, alive := twofaPeekTicket(uid); alive {
		t.Fatal("已丢弃票据应无效")
	}
}
