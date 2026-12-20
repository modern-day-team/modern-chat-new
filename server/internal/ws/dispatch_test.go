package ws

import (
	"fmt"
	"strings"
	"testing"
)

func TestValidChatCard(t *testing.T) {
	owns := func(s string) bool { return strings.HasPrefix(s, "/uploads/") }
	good := `{"v":1,"title":"群聊","items":[{"n":"张三","t":"2026-11-23T10:00:00Z","m":"text","c":"你好"},{"n":"李四","t":"2026-11-23T10:01:00Z","m":"image","c":"/uploads/a.webp"}]}`
	if !validChatCard(good, []string{"敏感词"}, owns) {
		t.Fatal("valid card should pass")
	}
	// 敏感词藏在 nickname、正文、标题里都要拦住
	for _, raw := range []string{
		strings.Replace(good, "张三", "敏感词", 1),
		strings.Replace(good, "你好", "敏感词", 1),
		strings.Replace(good, "群聊", "敏感词", 1),
	} {
		if validChatCard(raw, []string{"敏感词"}, owns) {
			t.Fatalf("blocked word should be rejected in %s", raw)
		}
	}
	// 快照里的媒体外链：与媒体消息一样必须拦
	badURL := strings.Replace(good, "/uploads/a.webp", "https://evil.example/x.png", 1)
	if validChatCard(badURL, nil, owns) {
		t.Fatal("external media should be rejected")
	}
	if validChatCard("{broken", nil, owns) {
		t.Fatal("malformed JSON should be rejected")
	}
	if validChatCard(`{"v":2,"items":[]}`, nil, owns) {
		t.Fatal("wrong version should be rejected")
	}
	var many strings.Builder
	many.WriteString(`{"v":1,"title":"x","items":[`)
	for i := 0; i <= maxCardItems; i++ {
		if i > 0 {
			many.WriteByte(',')
		}
		fmt.Fprintf(&many, `{"n":"n","t":"t","m":"text","c":"c"}`)
	}
	many.WriteString("]}")
	if validChatCard(many.String(), nil, owns) {
		t.Fatalf("more than %d items should be rejected", maxCardItems)
	}
}

func TestValidPlainContentLength(t *testing.T) {
	invalidUTF8 := string([]byte{0xff, 'a'})
	cases := []struct {
		name string
		raw  string
		max  int
		want bool
	}{
		{name: "empty", raw: "", max: 10, want: false},
		{name: "single ascii", raw: "a", max: 1, want: true},
		{name: "single cjk", raw: "你", max: 1, want: true},
		{name: "ascii", raw: "hello", max: 5, want: true},
		{name: "cjk boundary", raw: "你好", max: 2, want: true},
		{name: "cjk over", raw: "你好", max: 1, want: false},
		{name: "invalid utf8 boundary", raw: invalidUTF8, max: 2, want: true},
		{name: "invalid utf8 over", raw: invalidUTF8, max: 1, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := validPlainContentLength(tc.raw, tc.max); got != tc.want {
				t.Fatalf("validPlainContentLength(%q, %d) = %v, want %v", tc.raw, tc.max, got, tc.want)
			}
		})
	}
}

var contentLengthBenchOK bool

func BenchmarkValidPlainContentLength(b *testing.B) {
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{name: "ascii_1000", raw: strings.Repeat("a", 1000)},
		{name: "cjk_1000", raw: strings.Repeat("你", 1000)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			if !validPlainContentLength(tc.raw, 1000) {
				b.Fatal("benchmark input must be valid")
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				contentLengthBenchOK = validPlainContentLength(tc.raw, 1000)
			}
		})
	}
}

func TestIsSafeMsgType(t *testing.T) {
	good := []string{"text", "weather", "image-v2", "a_b", "chatcard"}
	for _, s := range good {
		if !isSafeMsgType(s) {
			t.Errorf("%q should be safe", s)
		}
	}
	bad := []string{"", "With Upper", "emoji😀", "sql;drop"}
	for _, s := range bad {
		if isSafeMsgType(s) {
			t.Errorf("%q should be rejected", s)
		}
	}
}

func TestUkey(t *testing.T) {
	if ukey(0) != "u0" {
		t.Fatalf("ukey(0) = %s", ukey(0))
	}
	if ukey(42) != "u42" {
		t.Fatalf("ukey(42) = %s", ukey(42))
	}
	// 稳定性（先落到变量：同一表达式两侧直接比较会被 staticcheck 判为恒等）
	first, second := ukey(123456789), ukey(123456789)
	if first != second {
		t.Fatal("ukey should be stable")
	}
}

func TestWithoutID(t *testing.T) {
	got := withoutID([]uint{1, 2, 3, 2}, 2)
	if len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Fatalf("withoutID = %v", got)
	}
	if len(withoutID(nil, 1)) != 0 {
		t.Fatal("nil input should give empty")
	}
}

func TestHubOnlineAndToUsersNoPanic(t *testing.T) {
	hub := NewHub(nil)
	if hub.Online(1) {
		t.Fatal("empty hub should report offline")
	}
	// 不应 panic（无连接时 ToUsers 为 no-op）
	hub.ToUsers([]uint{1, 2}, ginH{"type": "ping"})
	client := &Client{UserID: 1, send: make(chan []byte, 1)}
	hub.Register(client)
	if !hub.Online(1) {
		t.Fatal("registered client should be online")
	}
	hub.ToUsers([]uint{1}, ginH{"type": "message", "id": 1})
	if len(client.send) != 1 {
		t.Fatal("frame should be queued")
	}
	hub.Unregister(client)
	if hub.Online(1) {
		t.Fatal("after unregister should be offline")
	}
}

// E2EE 密文以 enc1. 前缀自描述；普通文本/其它前缀不得误判。
func TestIsEncryptedContent(t *testing.T) {
	for _, s := range []string{"enc1.AAAA", "enc1."} {
		if !isEncryptedContent(s) {
			t.Fatalf("应为密文: %q", s)
		}
	}
	for _, s := range []string{"", "普通消息", "enc0.AAAA", "/uploads/a.png"} {
		if isEncryptedContent(s) {
			t.Fatalf("不应为密文: %q", s)
		}
	}
}

func TestFirstOtherMemberID(t *testing.T) {
	cases := []struct {
		name   string
		member []uint
		self   uint
		want   uint
	}{
		{name: "peer after self", member: []uint{7, 9}, self: 7, want: 9},
		{name: "peer before self", member: []uint{9, 7}, self: 7, want: 9},
		{name: "self only", member: []uint{7}, self: 7, want: 0},
		{name: "empty", member: nil, self: 7, want: 0},
		{name: "skip zero id", member: []uint{0, 9}, self: 7, want: 9},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := firstOtherMemberID(tc.member, tc.self); got != tc.want {
				t.Fatalf("firstOtherMemberID(%v, %d) = %d, want %d", tc.member, tc.self, got, tc.want)
			}
		})
	}
}

// resolveMentions 决定谁会被 @ 提醒（以及给谁推送）：越权/自助/重复/超量
// 都必须在这里挡掉，否则一条消息能把全群拉进提醒列表。
func TestResolveMentions(t *testing.T) {
	members := []uint{1, 2, 3, 4}
	cases := []struct {
		name  string
		asked []uint
		want  []uint
	}{
		{name: "空请求返回 nil", asked: nil, want: nil},
		{name: "过滤非成员", asked: []uint{2, 9}, want: []uint{2}},
		{name: "过滤发送者自己", asked: []uint{1, 2}, want: []uint{2}},
		{name: "过滤 0", asked: []uint{0, 2}, want: []uint{2}},
		{name: "去重并保持入参顺序", asked: []uint{3, 2, 3}, want: []uint{3, 2}},
		{name: "全部非法返回空切片", asked: []uint{1, 0, 99}, want: []uint{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveMentions(members, 1, tc.asked)
			if len(got) != len(tc.want) {
				t.Fatalf("resolveMentions(%v) = %v, want %v", tc.asked, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("resolveMentions(%v) = %v, want %v", tc.asked, got, tc.want)
				}
			}
		})
	}

	t.Run("上限 20 人", func(t *testing.T) {
		var all []uint
		var asked []uint
		for i := uint(2); i <= 40; i++ {
			all = append(all, i)
			asked = append(asked, i)
		}
		got := resolveMentions(all, 1, asked)
		if len(got) != 20 {
			t.Fatalf("期望截断到 20 人，实际 %d", len(got))
		}
		if got[0] != 2 || got[19] != 21 {
			t.Fatalf("截断后应保留前 20 个且顺序不变，实际 %v", got)
		}
	})
}

// hitBlockedWord 是敏感词闸门：空词表必须放行，空串条目不能「匹配一切」。
func TestHitBlockedWord(t *testing.T) {
	cases := []struct {
		name    string
		words   []string
		content string
		want    bool
	}{
		{name: "空词表放行", words: nil, content: "任意内容", want: false},
		{name: "空串条目不匹配", words: []string{""}, content: "任意内容", want: false},
		{name: "命中单个敏感词", words: []string{"违禁"}, content: "这里含违禁词", want: true},
		{name: "命中第二个敏感词", words: []string{"甲", "违禁"}, content: "违禁", want: true},
		{name: "未命中", words: []string{"违禁"}, content: "正常聊天", want: false},
		{name: "区分大小写", words: []string{"BadWord"}, content: "badword", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hitBlockedWord(tc.words, tc.content); got != tc.want {
				t.Fatalf("hitBlockedWord(%v, %q) = %v, want %v", tc.words, tc.content, got, tc.want)
			}
		})
	}
}
