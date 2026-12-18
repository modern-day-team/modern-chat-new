package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/tencentyun/cos-go-sdk-v5"
)

// COS 浏览器直传凭据签发。
//
// 为什么不用 SDK：cos-go-sdk-v5 只提供 Object.GetPresignedURL（PUT/GET 预签名），
// 没有 POST Object 的表单策略签名 API；而只有 POST policy 才能把
// content-length-range 签进策略里，签完服务端与浏览器都改不了 —— 预签名 PUT
// 只绑定 key/Content-Type，客户端可以声明"小文件"却上传大对象，绕过按类型的大小上限。
// S3 兼容存储（minio-go）早已切到 POST policy，COS 缺这条路径的后果是浏览器上传
// 全部经业务服务器中转，把小带宽实例打满。
//
// 签名算法按腾讯云文档《POST Object》的「签名保护」一节实现：
// https://cloud.tencent.com/document/product/436/14690
//
//	policy        = base64( {"expiration":…, "conditions":[…]} )
//	KeyTime       = startTimestamp;endTimestamp
//	SignKey       = HMAC-SHA1(SecretKey, KeyTime)          → 十六进制小写
//	StringToSign  = sha1(policy 原文 JSON)                  → 十六进制小写
//	q-signature   = HMAC-SHA1(SignKey, StringToSign)       → 十六进制小写
//
// 两个容易踩的点（线上实测确认，也与 cos-js-sdk-v5 的 server/sts.js 示例一致）：
//   - StringToSign 是对**解码后的 policy 原文**做 SHA1，不是对表单里的 base64 文本；
//     没有 "sha1;KeyTime;" 前缀。算错时 COS 会在 403 响应体的 <StringToSign>
//     里回显它算的那个值，正好可以和本地两种候选比对。
//   - policy 的 conditions 里必须有 {"q-sign-time": KeyTime}（注意是 q-sign-time），
//     而表单字段名是 q-key-time，两者取值相同；漏了会 400 InvalidPolicyDocument。
//
// 表单里 policy 放 base64 文本，服务端解码后重算签名并逐条比对 conditions。

// cosPostPolicy 是 COS POST Object 的策略文档。
//
// conditions 元素可以是：
//   - {"field": "value"}          精确匹配（COS 文档示例里 bucket、q-* 用的就是这种）
//   - ["eq", "$field", "value"]   精确匹配的数组写法
//   - ["starts-with", "$field", "prefix"]
//   - ["content-length-range", min, max]
type cosPostPolicy struct {
	Expiration string `json:"expiration"`
	Conditions []any  `json:"conditions"`
}

// cosPolicyBounds 校验 policy 的边界，避免签发一个永远不会被接受的策略
// （例如 min > max、负数），或是绕过调用方给的上限。
var cosPolicyBounds = func(minSize, maxSize int64) error {
	if minSize < 0 || maxSize <= 0 {
		return fmt.Errorf("content-length-range 不合法: %d-%d", minSize, maxSize)
	}
	if minSize > maxSize {
		return fmt.Errorf("content-length-range 下界 %d 大于上界 %d", minSize, maxSize)
	}
	return nil
}

// buildCOSPostPolicy 构造策略文档。固定字段顺序（expiration 在前、conditions 按
// 保守程度排列）让同一个输入产生完全一致的 base64，便于审计与测试。
func buildCOSPostPolicy(bucket, key, contentType string, minSize, maxSize int64, ttl time.Duration, now time.Time, secretID, keyTime string) ([]byte, error) {
	if strings.TrimSpace(bucket) == "" {
		return nil, errors.New("对象存储 bucket 为空")
	}
	if strings.TrimSpace(key) == "" {
		return nil, errors.New("对象存储 key 为空")
	}
	if err := cosPolicyBounds(minSize, maxSize); err != nil {
		return nil, err
	}
	conds := []any{
		// 精确绑定 bucket / key / Content-Type：凭据只能写这一个对象，
		// 且对象元数据里的 Content-Type 就是服务端解析出的白名单类型。
		map[string]string{"bucket": bucket},
		[]any{"eq", "$key", key},
		[]any{"eq", "$Content-Type", contentType},
		// 长度范围直接签进策略：服务端与浏览器都无法把大文件塞进小类型的配额。
		[]any{"content-length-range", minSize, maxSize},
		// 签名相关条件：COS 要求策略里出现 q-sign-algorithm / q-ak / q-sign-time，
		// 缺一即 400 InvalidPolicyDocument（"policy condition q-sign-time is
		// required,but not found"）。注意条件键是 q-sign-time，而表单字段键是
		// q-key-time，两者取值相同——这是 COS POST Object 的既有约定。
		map[string]string{"q-sign-algorithm": "sha1"},
		map[string]string{"q-ak": secretID},
		map[string]string{"q-sign-time": keyTime},
	}
	policy := cosPostPolicy{
		// 毫秒精度格式（与 COS 文档示例一致）。
		Expiration: now.Add(ttl).UTC().Format("2006-01-02T15:04:05.000Z"),
		Conditions: conds,
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// cosKeyTime 生成 q-key-time（签名有效期）：start;end 的 Unix 秒。
func cosKeyTime(now time.Time, ttl time.Duration) string {
	start := now.Unix()
	return strconv.FormatInt(start, 10) + ";" + strconv.FormatInt(start+int64(ttl/time.Second), 10)
}

// cosHMACSHA1Hex 返回 HMAC-SHA1(key, data) 的十六进制小写表示。
func cosHMACSHA1Hex(key, data string) string {
	mac := hmac.New(sha1.New, []byte(key))
	_, _ = io.WriteString(mac, data)
	return hex.EncodeToString(mac.Sum(nil))
}

// cosSHA1Hex 返回 SHA1(data) 的十六进制小写表示。
func cosSHA1Hex(data []byte) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])
}

// cosPostSignature 按文档实现 POST Object 的三步推导，返回所有中间量，
// 便于单测逐段断言；生产代码只用最后一个 q-signature。
//
// 关键细节（与 GET/PUT 的请求签名不同，实测校验过）：
//   - StringToSign 就是 sha1(policy 原文 JSON)，**不再**拼 "sha1;KeyTime;" 前缀；
//   - 表单字段 policy 仍然是同一段 JSON 的 base64，COS 解码后算 sha1 比对。
//
// 走错一步的典型症状是 COS 返回 SignatureDoesNotMatch，且响应里的
// <StringToSign> 正好等于 sha1(policy JSON)，可直接用来定位。
func cosPostSignature(secretKey, keyTime string, policyRaw []byte) (signKey, stringToSign, signature string) {
	signKey = cosHMACSHA1Hex(secretKey, keyTime)
	stringToSign = cosSHA1Hex(policyRaw)
	signature = cosHMACSHA1Hex(signKey, stringToSign)
	return signKey, stringToSign, signature
}

// cosPostEndpoint 返回浏览器 POST 表单的目标地址：桶源站域名的根路径。
// 不能用对象 URL：POST Object 的路径就是 "/"，key 由表单字段决定。
//
// 不能把目标换成 publicBase 之类的 CDN / 加速域名：虽然 policy 里写的是 bucket、
// 签名不覆盖 host，但 CDN 通常只缓存 GET、不接受表单 POST Object，浏览器会收到
// 400 MalformedPOSTRequest / 403 AccessDenied，若在上传途中被提前拒绝还会表现为
// net::ERR_HTTP2_PROTOCOL_ERROR。加速域名只用于生成读取地址（PublicURL）。
// 预签名 PUT 的签名覆盖 host，本来也只能打桶域名。
func (s *COSStorage) cosPostEndpoint() string {
	host := strings.TrimSpace(s.host)
	if host == "" {
		return ""
	}
	host = strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://")
	return "https://" + strings.TrimRight(host, "/") + "/"
}

// PresignPost 为浏览器签发带 content-length-range 的 COS 表单直传凭据。
//
// 返回的表单字段除 policy 与签名四项外，还带上 key / Content-Type 两个值，
// 保证浏览器提交的实际内容与策略签进去的值完全一致（少一个字段 policy 就对不上）。
func (s *COSStorage) PresignPost(ctx context.Context, key, contentType string, minSize, maxSize int64, ttl time.Duration) (string, map[string]string, error) {
	if strings.TrimSpace(s.secretID) == "" || strings.TrimSpace(s.secretKey) == "" {
		return "", nil, ErrPresignNotSupported
	}
	// endpoint 为空说明直传域名没配上：policy 与签名都合法，
	// 但浏览器会在真正上传时以网络错误失败，表现为「presign 成功、上传必然失败」。
	// 在签发阶段就明确判为不支持，让调用方回退服务器中转。
	if s.cosPostEndpoint() == "" {
		return "", nil, ErrPresignNotSupported
	}
	ttl = clampPresignTTL(ttl)
	if ttl%time.Second != 0 {
		ttl = ttl.Truncate(time.Second)
	}
	if ttl < time.Second {
		ttl = time.Second
	}
	clock := time.Now
	if s.now != nil {
		clock = s.now
	}
	// 只取一次时钟：q-key-time 的结束时间与 policy expiration 都由它推导。
	// 若两次取 now() 跨过整秒边界，KeyTime 会早于 expiration 最多约一秒，
	// 签名在这段窗口里提前失效。
	now := clock()
	keyTime := cosKeyTime(now, ttl)

	raw, err := buildCOSPostPolicy(s.bucket, key, contentType, minSize, maxSize, ttl, now, s.secretID, keyTime)
	if err != nil {
		return "", nil, err
	}
	policyBase64 := base64.StdEncoding.EncodeToString(raw)
	_, _, signature := cosPostSignature(s.secretKey, keyTime, raw)

	// 字段既要覆盖 policy 的每一条条件，也要按文档顺序排在 file 之前
	// （前端 FormData 按插入序提交，见 uploadWithProgress.postToPresigned）。
	fields := map[string]string{
		"key":              key,
		"Content-Type":     contentType,
		"policy":           policyBase64,
		"q-sign-algorithm": "sha1",
		"q-ak":             s.secretID,
		"q-key-time":       keyTime,
		"q-signature":      signature,
	}
	return s.cosPostEndpoint(), fields, nil
}

// PresignPut 签发 COS 预签名 PUT 地址，保留给不认 POST policy 的旧客户端。
//
// 注意它不绑定文件长度，新客户端不应使用；上传接口现在只签发 POST policy。
func (s *COSStorage) PresignPut(ctx context.Context, key, contentType string, ttl time.Duration) (string, error) {
	if s.client == nil {
		return "", ErrPresignNotSupported
	}
	ttl = clampPresignTTL(ttl)
	u, err := s.client.Object.GetPresignedURL2(ctx, "PUT", key, ttl,
		&cos.ObjectPutOptions{ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{ContentType: contentType}})
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

// PublicURL 把存储 key 还原为浏览器可访问地址：与 NormalizeURL 同一语义，
// 有 CDN/自定义域名时用 publicBase，否则回退到桶直连域名（publicBase 在构造时已兜底）。
func (s *COSStorage) PublicURL(key string) string {
	base := strings.TrimRight(s.publicBase, "/")
	if base == "" {
		if s.host == "" {
			return key
		}
		base = "https://" + s.host
	}
	return base + "/" + strings.TrimLeft(key, "/")
}

// 编译期断言：COS 存储必须同时支持浏览器直传与公网地址还原。
var (
	_ Presigner   = (*COSStorage)(nil)
	_ PublicURLer = (*COSStorage)(nil)
)
