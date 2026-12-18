package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 这些断言属于编译期契约：COS 存储必须同时满足浏览器直传与公网地址还原。
var (
	_ = Presigner((*COSStorage)(nil))
	_ = PublicURLer((*COSStorage)(nil))
)

// 测试专用的假凭据，与线上无关；任何断言都不得引用真实密钥。
// 这两个值刻意写成可读的占位串：形似真实凭据的随机串会被 GitHub Push Protection
// 当成泄露的 Secret ID / Secret Key 直接拒绝推送。
const (
	testCOSSecretID  = "test-secret-id-not-a-real-credential"
	testCOSSecretKey = "test-secret-key-not-a-real-credential"
	testCOSBucket    = "examplebucket-1250000000"
	testCOSHost      = "examplebucket-1250000000.cos.ap-chengdu.myqcloud.com"
)

func fixedCOSClock(t *testing.T) func() time.Time {
	t.Helper()
	return func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }
}

// referenceCOSSignature 在测试里独立重算一遍签名（不调用生产 helper），
// 这样生产实现写错时能被发现，而不是自己跟自己一致。
//
// 公式与 COS 线上校验一致：StringToSign 是 sha1(policy 原文 JSON)，
// 不带 "sha1;KeyTime;" 前缀 —— 这一段曾经写错过，见线上 403 的 <StringToSign> 回显。
func referenceCOSSignature(secretKey, keyTime, policyBase64 string) (string, string) {
	signKey := hmac.New(sha1.New, []byte(secretKey))
	signKey.Write([]byte(keyTime))
	signKeyHex := hex.EncodeToString(signKey.Sum(nil))

	raw, err := base64.StdEncoding.DecodeString(policyBase64)
	if err != nil {
		raw = []byte(policyBase64)
	}
	policySum := sha1.Sum(raw)
	stringToSign := hex.EncodeToString(policySum[:])

	mac := hmac.New(sha1.New, []byte(signKeyHex))
	mac.Write([]byte(stringToSign))
	return stringToSign, hex.EncodeToString(mac.Sum(nil))
}

func decodeCOSTestPolicy(t *testing.T, policyBase64 string) map[string]any {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(policyBase64)
	if err != nil {
		t.Fatalf("policy 不是合法 base64: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("policy 不是合法 JSON: %v", err)
	}
	return doc
}

func TestBuildCOSPostPolicyShape(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	keyTime := cosKeyTime(now, 15*time.Minute)
	raw, err := buildCOSPostPolicy(testCOSBucket, "2026/01/abcdef.png", "image/png", 1, 8<<20, 15*time.Minute, now, testCOSSecretID, keyTime)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var policy cosPostPolicy
	if err := json.Unmarshal(raw, &policy); err != nil {
		t.Fatalf("policy JSON 解析失败: %v", err)
	}
	if policy.Expiration != "2026-01-02T03:19:05.000Z" {
		t.Fatalf("expiration = %q", policy.Expiration)
	}

	// 把 conditions 摊平成可断言的集合。
	var haveRange bool
	var haveKey, haveType, haveBucket, haveAk, haveSignTime, haveAlg bool
	for _, cond := range policy.Conditions {
		switch c := cond.(type) {
		case map[string]any:
			if v, ok := c["bucket"]; ok && v == testCOSBucket {
				haveBucket = true
			}
			if v, ok := c["q-ak"]; ok && v == testCOSSecretID {
				haveAk = true
			}
			if v, ok := c["q-sign-time"]; ok && v == keyTime {
				haveSignTime = true
			}
			if v, ok := c["q-sign-algorithm"]; ok && v == "sha1" {
				haveAlg = true
			}
		case []any:
			if len(c) >= 3 && c[0] == "eq" && c[1] == "$key" && c[2] == "2026/01/abcdef.png" {
				haveKey = true
			}
			if len(c) >= 3 && c[0] == "eq" && c[1] == "$Content-Type" && c[2] == "image/png" {
				haveType = true
			}
			if len(c) >= 3 && c[0] == "content-length-range" {
				min, ok1 := c[1].(float64)
				max, ok2 := c[2].(float64)
				if ok1 && ok2 && min == 1 && max == float64(8<<20) {
					haveRange = true
				}
			}
		}
	}
	if !haveBucket || !haveKey || !haveType || !haveAk || !haveSignTime || !haveAlg {
		t.Fatalf("policy 缺少必要条件: bucket=%v key=%v type=%v ak=%v signTime=%v alg=%v",
			haveBucket, haveKey, haveType, haveAk, haveSignTime, haveAlg)
	}
	if !haveRange {
		t.Fatal("policy 必须包含 content-length-range 条件")
	}
}

func TestBuildCOSPostPolicyRejectsBadBounds(t *testing.T) {
	now := time.Now()
	cases := []struct{ min, max int64 }{
		{0, 0},
		{-1, 10},
		{10, 1},
	}
	for _, c := range cases {
		if _, err := buildCOSPostPolicy(testCOSBucket, "a.png", "image/png", c.min, c.max, time.Minute, now, testCOSSecretID, "1;2"); err == nil {
			t.Fatalf("content-length-range %d-%d 应当报错", c.min, c.max)
		}
	}
	if _, err := buildCOSPostPolicy("", "a.png", "image/png", 1, 10, time.Minute, now, testCOSSecretID, "1;2"); err == nil {
		t.Fatal("空 bucket 应当报错")
	}
	if _, err := buildCOSPostPolicy(testCOSBucket, " ", "image/png", 1, 10, time.Minute, now, testCOSSecretID, "1;2"); err == nil {
		t.Fatal("空 key 应当报错")
	}
}

func TestCOSPostSignatureMatchesDocumentedAlgorithm(t *testing.T) {
	keyTime := "1567150692;1567157892"
	policyJSON := `{"expiration":"2019-08-31T12:38:12.000Z","conditions":[["content-length-range",1,10]]}`
	policyBase64 := base64.StdEncoding.EncodeToString([]byte(policyJSON))

	signKey, stringToSign, signature := cosPostSignature(testCOSSecretKey, keyTime, []byte(policyJSON))
	refStringToSign, refSignature := referenceCOSSignature(testCOSSecretKey, keyTime, policyBase64)

	if stringToSign != refStringToSign {
		t.Fatalf("StringToSign = %q, want %q", stringToSign, refStringToSign)
	}
	if signature != refSignature {
		t.Fatalf("q-signature = %q, want %q", signature, refSignature)
	}
	if len(signKey) != 40 || len(signature) != 40 {
		t.Fatalf("SignKey/q-signature 应为 40 位十六进制，得到 %d/%d", len(signKey), len(signature))
	}
	// COS 实际校验的是 sha1(policy 原文 JSON)，不是 sha1(base64 文本)，
	// 也不能带 "sha1;KeyTime;" 前缀（线上 SignatureDoesNotMatch 时
	// 响应体 <StringToSign> 回显的正是下面这个值）。
	if want := cosSHA1Hex([]byte(policyJSON)); stringToSign != want {
		t.Fatalf("StringToSign = %q, want sha1(policy JSON) = %q", stringToSign, want)
	}
	if other := cosSHA1Hex([]byte(policyBase64)); stringToSign == other {
		t.Fatalf("StringToSign 不应等于 sha1(policy base64) = %q", other)
	}
	if strings.ToLower(signature) != signature {
		t.Fatal("q-signature 必须是小写十六进制")
	}
}

// 回归：policy 里必须出现 {"q-sign-time": KeyTime} 条件。
// 漏掉时 COS 直接 400 InvalidPolicyDocument：
// "policy condition q-sign-time is required,but not found."
func TestBuildCOSPostPolicyHasSignTimeCondition(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	keyTime := cosKeyTime(now, 15*time.Minute)
	raw, err := buildCOSPostPolicy(testCOSBucket, "2026/01/abcdef.png", "image/png", 1, 8<<20, 15*time.Minute, now, testCOSSecretID, keyTime)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var doc struct {
		Conditions []any `json:"conditions"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("policy JSON 解析失败: %v", err)
	}
	for _, c := range doc.Conditions {
		if m, ok := c.(map[string]any); ok {
			if v, ok := m["q-sign-time"]; ok && v == keyTime {
				return
			}
		}
	}
	t.Fatalf("policy conditions 必须包含 {\"q-sign-time\": %q}: %s", keyTime, string(raw))
}

func TestCOSPostSignatureChangesWithSecretAndPolicy(t *testing.T) {
	keyTime := "1567150692;1567157892"
	_, _, sigA := cosPostSignature(testCOSSecretKey, keyTime, []byte("policyA"))
	_, _, sigB := cosPostSignature(testCOSSecretKey+"x", keyTime, []byte("policyA"))
	_, _, sigC := cosPostSignature(testCOSSecretKey, keyTime, []byte("policyB"))
	if sigA == sigB || sigA == sigC {
		t.Fatal("更换密钥或 policy 后签名必须变化")
	}
}

func TestCOSStoragePresignPostFields(t *testing.T) {
	s := &COSStorage{
		bucket: testCOSBucket, region: "ap-chengdu", host: testCOSHost,
		publicBase: "https://cdn.example.com",
		secretID:   testCOSSecretID, secretKey: testCOSSecretKey,
		now: fixedCOSClock(t),
	}
	now := s.now()
	postURL, fields, err := s.PresignPost(context.Background(), "2026/01/abcdef.png", "image/png", 1, 8<<20, 15*time.Minute)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// 回归：加速域名（CDN）不接受 POST Object 表单直传，postUrl 必须打桶源站域名；
	// 加速域名只用于 PublicURL 读取地址。
	if want := "https://" + testCOSHost + "/"; postURL != want {
		t.Fatalf("配了加速域名时 postUrl 仍应打桶源站域名, got %q want %q", postURL, want)
	}

	wantKeyTime := strconv.FormatInt(now.Unix(), 10) + ";" + strconv.FormatInt(now.Unix()+int64((15*time.Minute)/time.Second), 10)
	for _, k := range []string{"key", "Content-Type", "policy", "q-sign-algorithm", "q-ak", "q-key-time", "q-signature"} {
		if _, ok := fields[k]; !ok {
			t.Fatalf("表单字段缺少 %q", k)
		}
	}
	if fields["key"] != "2026/01/abcdef.png" || fields["Content-Type"] != "image/png" {
		t.Fatalf("key/Content-Type 字段错误: %q / %q", fields["key"], fields["Content-Type"])
	}
	if fields["q-ak"] != testCOSSecretID || fields["q-sign-algorithm"] != "sha1" {
		t.Fatalf("q-ak/q-sign-algorithm 字段错误")
	}
	if fields["q-key-time"] != wantKeyTime {
		t.Fatalf("q-key-time = %q, want %q", fields["q-key-time"], wantKeyTime)
	}

	doc := decodeCOSTestPolicy(t, fields["policy"])
	if doc["expiration"] != "2026-01-02T03:19:05.000Z" {
		t.Fatalf("policy expiration = %v", doc["expiration"])
	}

	_, wantSig := referenceCOSSignature(testCOSSecretKey, wantKeyTime, fields["policy"])
	if fields["q-signature"] != wantSig {
		t.Fatalf("q-signature 与独立重算不一致")
	}

	// 回归：policy 的条件里必须是 q-sign-time（不是 q-key-time），
	// 且取值与表单字段 q-key-time 相同。
	rawPolicy, err := base64.StdEncoding.DecodeString(fields["policy"])
	if err != nil {
		t.Fatalf("policy base64 解码失败: %v", err)
	}
	var conds struct {
		Conditions []any `json:"conditions"`
	}
	if err := json.Unmarshal(rawPolicy, &conds); err != nil {
		t.Fatalf("policy JSON 解析失败: %v", err)
	}
	haveSign := false
	for _, c := range conds.Conditions {
		m, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if v, ok := m["q-sign-time"]; ok && v == wantKeyTime {
			haveSign = true
		}
		if _, ok := m["q-key-time"]; ok {
			t.Fatal("policy 条件里不应出现 q-key-time，COS 只认 q-sign-time")
		}
	}
	if !haveSign {
		t.Fatalf("policy 条件缺少 {\"q-sign-time\": %q}", wantKeyTime)
	}
}

func TestCOSStoragePresignPostRequiresCredentials(t *testing.T) {
	s := &COSStorage{bucket: testCOSBucket, host: testCOSHost, now: fixedCOSClock(t)}
	if _, _, err := s.PresignPost(context.Background(), "a.png", "image/png", 1, 10, time.Minute); !errors.Is(err, ErrPresignNotSupported) {
		t.Fatalf("缺少凭据时应返回 ErrPresignNotSupported，得到 %v", err)
	}
}

func TestCOSStoragePresignPostWithoutCDNFallsBackToBucket(t *testing.T) {
	s := &COSStorage{
		bucket: testCOSBucket, host: testCOSHost,
		secretID: testCOSSecretID, secretKey: testCOSSecretKey, now: fixedCOSClock(t),
	}
	postURL, _, err := s.PresignPost(context.Background(), "a.png", "image/png", 1, 10, time.Minute)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := "https://" + testCOSHost + "/"; postURL != want {
		t.Fatalf("postUrl 应为桶默认域名, got %q want %q", postURL, want)
	}
}

func TestCOSStoragePresignPostClampsTTL(t *testing.T) {
	s := &COSStorage{
		bucket: testCOSBucket, host: testCOSHost,
		secretID: testCOSSecretID, secretKey: testCOSSecretKey, now: fixedCOSClock(t),
	}
	_, fields, err := s.PresignPost(context.Background(), "a.png", "image/png", 1, 10, 30*24*time.Hour)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	parts := strings.Split(fields["q-key-time"], ";")
	if len(parts) != 2 {
		t.Fatalf("q-key-time 结构错误: %q", fields["q-key-time"])
	}
	start, _ := strconv.ParseInt(parts[0], 10, 64)
	end, _ := strconv.ParseInt(parts[1], 10, 64)
	if end-start != int64(MaxPresignTTL/time.Second) {
		t.Fatalf("超长 ttl 应被压到 MaxPresignTTL，实际跨度 %d 秒", end-start)
	}
}

func TestCOSStoragePublicURL(t *testing.T) {
	s := &COSStorage{host: testCOSHost, publicBase: "https://cdn.example.com/"}
	if got := s.PublicURL("2026/01/a.png"); got != "https://cdn.example.com/2026/01/a.png" {
		t.Fatalf("PublicURL = %q", got)
	}
	fallback := &COSStorage{host: testCOSHost}
	if got := fallback.PublicURL("a.png"); got != "https://"+testCOSHost+"/a.png" {
		t.Fatalf("publicBase 为空时应回退桶直连，得到 %q", got)
	}
}
