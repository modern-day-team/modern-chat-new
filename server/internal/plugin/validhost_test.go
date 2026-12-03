package plugin

import "testing"

// ValidHost 校验域名白名单（允许 "*.example.com" 通配子域）。
// 这是插件出站请求的信任边界：拒绝本机/私网名字与 IP 字面量，防 SSRF。
// 覆盖：合法域名、通配符、边界长度、异常（IP/localhost/私网/非法字符/空串）。

func TestValidHost_LegalDomains(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		// 常规合法域名
		{"api.example.com", true},
		{"example.com", true},
		{"sub.domain.example.com", true},
		// 单字符标签
		{"a.com", true},
		{"a.b.c", true},
		// 通配子域
		{"*.example.com", true},
		{"*.a.b.com", true},
		// 允许数字与连字符
		{"api-1.example.com", true},
		{"123.example.com", true},
		{"a1.b2.c3.com", true},
		// 大小写不敏感（内部会 ToLower）
		{"API.Example.COM", true},
		{"*.Example.COM", true},
		// 前后空白会被 TrimSpace
		{"  api.example.com  ", true},
	}
	for _, tc := range cases {
		if got := ValidHost(tc.host); got != tc.want {
			t.Fatalf("ValidHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

func TestValidHost_RejectsLocalhostAndLocal(t *testing.T) {
	// 本机/私网名字：插件不能借宿主网络位置访问用户内网
	// 明确拒绝项（localhost / local 及其子域、通配形式）
	for _, host := range []string{
		"localhost",
		"*.localhost",
		"sub.localhost",
		"local",
		"*.local",
		"host.local",
	} {
		if ValidHost(host) {
			t.Fatalf("ValidHost(%q) 应拒绝（本机/local 名字）", host)
		}
	}
	// 对比：以 .com 结尾的 localhost.com 是合法公网域名，应通过
	if !ValidHost("localhost.com") {
		t.Fatal("localhost.com 应合法（非本机名字）")
	}
}

func TestValidHost_RejectsIPLiterals(t *testing.T) {
	// IP 字面量一律拒绝：无法与域名做稳定白名单比较，且可用十进制/八进制绕过私网判断
	for _, host := range []string{
		"127.0.0.1",
		"192.168.1.1",
		"10.0.0.1",
		"172.16.0.1",
		"8.8.8.8", // 公网 IP 也拒绝
		"0.0.0.0",
		"255.255.255.255",
	} {
		if ValidHost(host) {
			t.Fatalf("ValidHost(%q) 应拒绝（IP 字面量）", host)
		}
	}
}

func TestValidHost_RejectsInvalidChars(t *testing.T) {
	// 非法字符 / 非法结构
	for _, host := range []string{
		"",
		"-bad-",          // 标签以连字符开头/结尾
		"bad_domain",     // 下划线不在白名单字符集
		"bad domain",     // 空格（未 Trim 的内部空格）
		"bad..com",       // 连续点
		".leading.com",   // 标签以点开头
		"trailing.",      // 以点结尾
		"http://x.com",   // 带协议
		"user@host.com",  // 带用户信息
		"host.com:8080",  // 带端口
		"中文.com",        // 非 ASCII
	} {
		if ValidHost(host) {
			t.Fatalf("ValidHost(%q) 应拒绝（非法字符/结构）", host)
		}
	}
}

func TestValidHost_LengthBoundary(t *testing.T) {
	// 域名最长 253 字符：构造一个恰好 253 字符的合法域名应通过
	// 单标签最长 63 字符，这里用多标签拼到 253。
	buildHost := func(n int) string {
		// 用 "a" 填充，每段最多 63，用点分隔
		var sb []byte
		remaining := n
		for remaining > 0 {
			seg := 63
			if seg > remaining {
				seg = remaining
			}
			sb = append(sb, []byte(repeatChar('a', seg))...)
			remaining -= seg
			if remaining > 0 {
				sb = append(sb, '.')
				remaining-- // 点也算一个字符
			}
		}
		return string(sb)
	}

	// 恰好 253：合法
	host253 := buildHost(253)
	if len(host253) != 253 {
		t.Fatalf("构造域名长度应为 253，got %d", len(host253))
	}
	if !ValidHost(host253) {
		t.Fatal("253 字符合法域名应通过")
	}

	// 254 字符：超长应拒绝
	host254 := buildHost(254)
	if len(host254) != 254 {
		t.Fatalf("构造域名长度应为 254，got %d", len(host254))
	}
	if ValidHost(host254) {
		t.Fatal("254 字符域名应因超长被拒绝")
	}
}

func TestValidHost_WildcardOnly(t *testing.T) {
	// 纯 "*" 不是合法域名（缺少基础域名）
	if ValidHost("*") {
		t.Fatal("纯 * 应被拒绝")
	}
	// "*.com"：通配后基础是 com，合法
	if !ValidHost("*.com") {
		t.Fatal("*.com 应合法")
	}
}

// repeatChar 生成 n 个相同字符，避免引入 strings.Repeat 的额外导入说明。
func repeatChar(c byte, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = c
	}
	return string(b)
}
