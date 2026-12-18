// Package passhash 统一口令哈希策略。
//
// 新口令一律写成 Argon2id（PHC 字符串），历史 bcrypt 哈希仍然可以校验，
// 并在用户下次成功登录时在线升级（见 NeedsRehash）。这样既不用强制全体
// 用户改密，也不会把旧站迁移过来的 bcrypt 账号锁在门外。
//
// 为什么还要留 bcrypt：本项目 0.14 之前的所有账号、以及旧站迁移导入的
// 账号都是 bcrypt，`service.migrate` 遇到已经是 bcrypt 的旧哈希会原样保留。
// 直接换成只认 Argon2id 会让这些账号永久无法登录。
package passhash

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

// 参数取 OWASP 口令存储建议中的一档：19 MiB 内存 / 2 轮 / 1 线程。
//
// 不取更激进的 64 MiB：登录接口虽然按 IP 限流（10 次/分钟），但同时登录的
// 用户会真正并发占用内存，64 MiB × N 在小内存 VPS 上会把进程 OOM 掉。
// 哈希参数的下限是安全性，上限是「这台机器扛得住」——19 MiB 已经让
// 离线爆破的代价远高于 bcrypt cost 10。
const (
	argonMemory  uint32 = 19 * 1024 // KiB
	argonTime    uint32 = 2
	argonThreads uint8  = 1
	argonSaltLen        = 16
	argonKeyLen  uint32 = 32

	// argonPrefix 是 PHC 字符串前缀；Verify 据此区分算法。
	argonPrefix = "$argon2id$"
)

// ErrInvalidHash 表示哈希串既不是本包产出的 Argon2id，也无法按 bcrypt 解析。
// 调用方应当把它当作「不匹配」处理（fail-closed），而不是放行。
var ErrInvalidHash = errors.New("passhash: 无法识别的口令哈希格式")

// Hash 生成 Argon2id 哈希，格式为 $argon2id$v=19$m=19456,t=2,p=1$<salt>$<hash>。
func Hash(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("%s$v=%d$m=%d,t=%d,p=%d$%s$%s",
		strings.TrimSuffix(argonPrefix, "$"),
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

// Verify 校验口令。返回是否匹配；哈希格式无法识别时返回 ErrInvalidHash。
//
// 注意 bcrypt 的 72 字节截断：更长的口令在 bcrypt 账号上只比较前 72 字节，
// 这是历史行为，不能靠这里修复——在线升级成 Argon2id 之后截断自然消失。
func Verify(hash, password string) (bool, error) {
	switch {
	case strings.HasPrefix(hash, argonPrefix):
		return verifyArgon2id(hash, password)
	case isBcrypt(hash):
		// 用比较失败即返回的方式，避免把错误类型暴露给调用方区分账号存在性。
		return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil, nil
	case hash == "":
		return false, ErrInvalidHash
	default:
		return false, ErrInvalidHash
	}
}

// Check 是 Verify 的便捷包装：无法识别的哈希按不匹配处理，适合放在
// 「校验失败就拒绝」的调用点（登录、二次认证、改密前再认证）。
func Check(hash, password string) bool {
	ok, err := Verify(hash, password)
	return err == nil && ok
}

// NeedsRehash 报告一个**已经校验通过**的哈希是否应当升级成当前参数。
// 调用方只在登录成功后调用，失败不影响本次登录。
func NeedsRehash(hash string) bool {
	if !strings.HasPrefix(hash, argonPrefix) {
		// bcrypt（含旧站迁移来的）与任何非 Argon2id 格式都该升级。
		return isBcrypt(hash)
	}
	m, t, p, ok := parseArgonParams(hash)
	if !ok {
		return true
	}
	return m != argonMemory || t != argonTime || p != argonThreads
}

// Dummy 返回一个用于抹平时序差异的哈希（用户不存在时也走一遍等价计算）。
//
// 惰性生成并缓存：它是恒定路径上的常量，没必要每次请求重新算一次
// 19 MiB 的 Argon2id。口令源使用**每次进程启动都不同的随机串**，
// 而不是写死的常量——写死的字符串一旦被用户当成密码设上去，
// 这个「永远不匹配」的假设就悄悄失效了。
func Dummy() string {
	dummyOnce.Do(func() {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return
		}
		if h, err := Hash(base64.RawURLEncoding.EncodeToString(buf)); err == nil {
			dummyHash = h
		}
	})
	return dummyHash
}

var (
	dummyOnce sync.Once
	dummyHash string
)

// verifyArgon2id 按哈希串里记录的参数重算并与摘要做定长时间比较。
// 不回退到当前常量——否则历史参数生成的哈希会全部验不过。
func verifyArgon2id(hash, password string) (bool, error) {
	parts := strings.Split(hash, "$")
	// ["", "argon2id", "v=19", "m=...,t=...,p=...", salt, key]
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, ErrInvalidHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil {
		return false, ErrInvalidHash
	}
	if version != argon2.Version {
		// 版本不同意味着算法输出不兼容；按不匹配处理并提示需要重新设置口令。
		return false, ErrInvalidHash
	}
	mem, iter, par, ok := parseParams(parts[3])
	if !ok {
		return false, ErrInvalidHash
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return false, ErrInvalidHash
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false, ErrInvalidHash
	}
	got := argon2.IDKey([]byte(password), salt, iter, mem, par, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

func parseArgonParams(hash string) (mem, iter uint32, par uint8, ok bool) {
	parts := strings.Split(hash, "$")
	if len(parts) < 4 {
		return 0, 0, 0, false
	}
	return parseParams(parts[3])
}

// parseParams 解析 "m=19456,t=2,p=1"。
func parseParams(s string) (mem, iter uint32, par uint8, ok bool) {
	for _, kv := range strings.Split(s, ",") {
		k, v, found := strings.Cut(kv, "=")
		if !found {
			return 0, 0, 0, false
		}
		n, err := strconv.ParseUint(v, 10, 32)
		if err != nil {
			return 0, 0, 0, false
		}
		switch k {
		case "m":
			mem = uint32(n)
		case "t":
			iter = uint32(n)
		case "p":
			if n == 0 || n > 255 {
				return 0, 0, 0, false
			}
			par = uint8(n)
		default:
			return 0, 0, 0, false
		}
	}
	// 参数为 0 会让 argon2.IDKey 直接 panic 或产出无意义结果，一律视为非法。
	if mem == 0 || iter == 0 || par == 0 {
		return 0, 0, 0, false
	}
	return mem, iter, par, true
}

// isBcrypt 识别 $2a$ / $2b$ / $2y$ 前缀。
func isBcrypt(hash string) bool {
	return strings.HasPrefix(hash, "$2a$") || strings.HasPrefix(hash, "$2b$") || strings.HasPrefix(hash, "$2y$")
}
