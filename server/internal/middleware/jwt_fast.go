package middleware

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	jwt "github.com/golang-jwt/jwt/v5"
)

// 本文件是 ParseToken 的快路径。
//
// 背景：ParseToken 位于每一条已认证请求的热路径上（REST 中间件、/uploads 媒体
// 鉴权、WS 握手），此前统一走 github.com/golang-jwt/jwt/v5 的通用解析器。
// 通用解析器要兼容任意算法与任意 claims 结构：头部按 JSON 解码后再按 alg 选
// 算法、claims 解到 map[string]any（每个字段一次 interface 装箱 + float64 转换）、
// 且把 alg 的判断权交给调用方（留下「算法混淆」的发挥空间）。
// 实测单次解析 6.4µs / 2824 B / 59 次分配，对 /uploads 这类本身只有几十微秒的
// 请求是可观的固定开销。
//
// 本项目只签发一种 token：HS256 + 固定的五个短 claims（uid / tv / sid / iat / exp）。
// 因此这里用「头部段与规范头逐字节相等」作为适用范围判定，命中就自己完成
// base64 解码 + HMAC 常数时间比较 + 一次结构化 JSON 解码；头部不是规范形态时
// 原样交给库处理，兼容性零损失。
//
// 安全性要点：
//   - 只接受 HS256，签名必须与 secret 匹配（hmac.Equal 常数时间比较）；
//   - 头部段必须与规范头逐字节相等，直接排除 alg=none / alg=RS256 等混淆尝试；
//
// tv / nbf / iat 用指针接收，以区分「缺失」与「0」；uid / exp 用值类型并显式拒绝零值，缺字段即判非法（通用解析器对缺失字段会静默取零值）；
//   - exp 校验语义与库一致：now >= exp 视为过期。
const (
	// hs256HeaderJSON 是 jwt 库为本项目签发的 token 写出的头部（键序固定、无空格）。
	// 改动它只会让存量 token 落到慢路径（仍可验证通过，只是慢），不会失效。
	hs256HeaderJSON = `{"alg":"HS256","typ":"JWT"}`

	// maxClaimPayload 快路径的 claims 段上限。本项目 claims 固定为 5 个短字段
	// （实测 67 字节），512 字节足够容纳更长的 sid 与未来新增字段；
	// 超过则直接判为非法 token（返回 errTokenMalformed，不回退通用解析器）。
	maxClaimPayload = 512
)

var (
	// hs256HeaderSeg 是规范头的 base64url 编码，用于零成本逐字节比对。
	hs256HeaderSeg = []byte(base64.RawURLEncoding.EncodeToString([]byte(hs256HeaderJSON)))

	errTokenMalformed = errors.New("token 格式非法")
	errTokenSignature = errors.New("token 签名无效")
	errTokenExpired   = fmt.Errorf("token 已过期: %w", jwt.ErrTokenExpired)
	errTokenClaims    = errors.New("token 载荷非法")
)

// hs256Claims 是快路径的结构化载荷。
//
// 字段类型的选择注意两件事：
//   - tv 用指针：0 是合法版本号，必须区分「字段缺失」与「值为 0」；
//   - uid / exp 用值类型并单独校验非零：数据库主键从 1 开始，exp 本项目必设，
//     「缺字段」与「零值」在这两个字段上等价，省下的指针分配全在热路径上。
//   - nbf 本项目从不签发（保留指针，出现时才分配）。
type hs256Claims struct {
	UID uint   `json:"uid"`
	TV  *int64 `json:"tv"`
	SID string `json:"sid"`
	Exp int64  `json:"exp"`
	Nbf *int64 `json:"nbf"`
	Iat *int64 `json:"iat"`
}

// nowUnix 抽成变量便于测试构造过期 / 未生效的边界。
var nowUnix = func() int64 { return time.Now().Unix() }

// parseHS256Fast 尝试走快路径。
// applicable=false 表示「不是本项目的 token 形态」，调用方应回退到通用解析器；
// applicable=true 时 err 即为最终结论（不再回退，避免伪造 token 反复触发慢路径）。
func parseHS256Fast(tokenStr, secret string) (cl *Claims, err error, applicable bool) {
	if secret == "" || len(tokenStr) < len(hs256HeaderSeg)+8 {
		return nil, nil, false
	}
	// 只做一次 string→[]byte 转换：后续解码都切片复用这份副本，
	// 避免每段各一次分配。
	raw := []byte(tokenStr)
	sigIdx := bytes.LastIndexByte(raw, '.')
	if sigIdx <= 0 || sigIdx == len(raw)-1 {
		return nil, nil, false
	}
	hdrIdx := bytes.IndexByte(raw[:sigIdx], '.')
	if hdrIdx <= 0 {
		return nil, nil, false
	}
	if !bytes.Equal(raw[:hdrIdx], hs256HeaderSeg) {
		// 非规范头：可能是其它工具签发的同密钥 token，保守起见交给库处理。
		return nil, nil, false
	}

	// 先校验签名段长度：base64 解码按输入长度写入目标缓冲，
	// 长度不符时必须在解码前拒绝，避免越界写。
	sigSeg := raw[sigIdx+1:]
	if len(sigSeg) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
		return nil, errTokenSignature, true
	}
	var sig [sha256.Size]byte
	if n, decErr := base64.RawURLEncoding.Decode(sig[:], sigSeg); decErr != nil || n != sha256.Size {
		return nil, errTokenSignature, true
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(raw[:sigIdx])
	if !hmac.Equal(mac.Sum(nil), sig[:]) {
		return nil, errTokenSignature, true
	}

	payload := raw[hdrIdx+1 : sigIdx]
	if len(payload) == 0 || len(payload) > base64.RawURLEncoding.EncodedLen(maxClaimPayload) {
		return nil, errTokenMalformed, true
	}
	var buf [maxClaimPayload]byte
	n, decErr := base64.RawURLEncoding.Decode(buf[:], payload)
	if decErr != nil {
		return nil, errTokenMalformed, true
	}
	var fc hs256Claims
	if jsonErr := json.Unmarshal(buf[:n], &fc); jsonErr != nil {
		return nil, errTokenClaims, true
	}
	if fc.UID == 0 || fc.TV == nil || fc.Exp == 0 {
		return nil, errTokenClaims, true
	}
	now := nowUnix()
	if fc.Iat != nil && now < *fc.Iat {
		return nil, errTokenClaims, true
	}
	if now >= fc.Exp {
		return nil, errTokenExpired, true
	}
	// nbf 本项目从不签发，但一旦出现就必须遵守（与库的校验口径一致）。
	if fc.Nbf != nil && now < *fc.Nbf {
		return nil, errTokenClaims, true
	}
	return &Claims{UID: fc.UID, TV: *fc.TV, SID: fc.SID}, nil, true
}

// parseTokenViaLib 通用路径：只在本项目 token 形态之外的情况使用
// （规范头不匹配），保留对历史 / 外部签发 token 的完整兼容。
func parseTokenViaLib(tokenStr, secret string) (*Claims, error) {
	tok, err := jwt.Parse(tokenStr, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, jwt.ErrSignatureInvalid
		}
		return []byte(secret), nil
	})
	if err != nil || !tok.Valid {
		return nil, err
	}
	claims, ok := tok.Claims.(jwt.MapClaims)
	if !ok {
		return nil, jwt.ErrTokenInvalidClaims
	}
	uidF, okU := claims["uid"].(float64)
	tvF, okT := claims["tv"].(float64)
	if !okU || !okT {
		return nil, jwt.ErrTokenInvalidClaims
	}
	sid, _ := claims["sid"].(string) // 老 token 无 sid，容错为空
	return &Claims{UID: uint(uidF), TV: int64(tvF), SID: sid}, nil
}
