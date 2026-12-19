package auth

import (
	"testing"
	"time"

	"github.com/modern-day-team/modern-chat-new/server/internal/service/qrsession"
)

// 扫码登录会话状态机回归：状态流转（待确认→已确认→已消费）与过期/未知票据。
func TestQRSessionFlow(t *testing.T) {
	token, expires, err := qrIssueSession()
	if err != nil {
		t.Fatal(err)
	}
	if expires.IsZero() || !expires.After(time.Now()) {
		t.Fatalf("expires 异常: %v", expires)
	}

	if state, uid := qrTakeSession(token); state != 0 {
		t.Fatalf("未确认时应为 0，got %d (uid=%d)", state, uid)
	}

	if !qrConfirmSession(token, 42) {
		t.Fatal("确认应成功")
	}
	if qrConfirmSession(token, 43) {
		t.Fatal("已确认的会话不能被二次确认（换人抢占）")
	}

	state, uid := qrTakeSession(token)
	if state != 1 || uid != 42 {
		t.Fatalf("确认后应取走登录态 (1,42)，got (%d,%d)", state, uid)
	}
	// 一次性消费：第二个轮询拿不到
	if state, _ := qrTakeSession(token); state != 2 {
		t.Fatalf("已消费后应为 2，got %d", state)
	}
}

func TestQRSessionUnknownToken(t *testing.T) {
	if state, _ := qrTakeSession("no-such-token"); state != 2 {
		t.Fatalf("未知票据应为 2，got %d", state)
	}
	if qrConfirmSession("no-such-token", 1) {
		t.Fatal("未知票据确认应失败")
	}
}

func TestQRSessionExpired(t *testing.T) {
	token, _, err := qrIssueSession()
	if err != nil {
		t.Fatal(err)
	}
	qrsession.Default().ExpireForTest(token)

	if state, _ := qrTakeSession(token); state != 2 {
		t.Fatalf("过期会话应为 2，got %d", state)
	}
	if qrConfirmSession(token, 1) {
		t.Fatal("过期会话确认应失败")
	}
}

func TestQRConfirmThenExpire(t *testing.T) {
	token, _, _ := qrIssueSession()
	if !qrConfirmSession(token, 7) {
		t.Fatal("确认应成功")
	}
	qrsession.Default().ExpireForTest(token)
	// 已确认但过期：桌面轮询同样拿不到（防止过期窗口内换走登录态）
	if state, _ := qrTakeSession(token); state != 2 {
		t.Fatalf("已确认但过期应为 2，got %d", state)
	}
}

// 发起方绑定校验：浏览器 Cookie 或原生端 body 任一命中即可，缺失/不匹配一律拒绝。
func TestQRBindMatches(t *testing.T) {
	cases := []struct {
		name                      string
		sessionBind, cookie, body string
		want                      bool
	}{
		{"Cookie 命中", "b1", "b1", "", true},
		{"body 命中（桌面/native）", "b1", "", "b1", true},
		{"Cookie 与 body 同时命中", "b1", "b1", "b1", true},
		{"body 两侧空格归一", "b1", "", " b1 ", true},
		{"Cookie 不匹配但 body 命中", "b1", "other", "b1", true},
		{"全部不匹配", "b1", "other", "other2", false},
		{"会话无绑定（插件票据）", "", "", "", false},
		{"只有 Cookie 无会话绑定也不放行", "", "b1", "b1", false},
		{"两者缺失", "b1", "", "", false},
	}
	for _, c := range cases {
		if got := qrBindMatches(c.sessionBind, c.cookie, c.body); got != c.want {
			t.Fatalf("%s: qrBindMatches(%q,%q,%q)=%v want %v", c.name, c.sessionBind, c.cookie, c.body, got, c.want)
		}
	}
}

// 带 bind 签发的会话：确认后取回同一 bind，供 qrBindMatches 校验。
func TestQRSessionBoundFlow(t *testing.T) {
	bind := "desktop-bind-1"
	token, _, err := qrIssueBoundSession(bind)
	if err != nil {
		t.Fatal(err)
	}
	if !qrConfirmBound(token, 9, "sid-9", 2) {
		t.Fatal("确认应成功")
	}
	res := qrTakeResult(token)
	if res.State != qrsession.Confirmed || res.Bind != bind || !res.Bound || res.SID != "sid-9" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !qrBindMatches(res.Bind, "", bind) {
		t.Fatal("原生端 body 回传 bind 应放行")
	}
	if qrBindMatches(res.Bind, "", "wrong") {
		t.Fatal("错误 bind 不应放行")
	}
}
