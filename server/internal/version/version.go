// Package version 构建版本信息：优先编译期 -ldflags，缺省时读取同名环境变量。
// 这样本地 go run / 直接启动二进制也能在 /api/version 显示真实版本，而不只是 dev·unknown。
package version

import "os"

// 以下变量由构建脚本注入；未注入时 Current 会读取 VERSION / COMMIT / BUILD_TIME 环境变量。
// Version 保留产品要求的 V 前缀（后台与 /api/version 展示口径），Commit 必须是合法十六进制
// 短 SHA（暂用 main 上的真实提交占位），实际部署值一律由 ldflags 注入覆盖。
var (
	Version   = "V0.13.1"
	Commit    = "e5fb7e0"
	BuildTime = "unknown"
)

func envOr(current, fallback, key string) string {
	if current != "" && current != fallback {
		return current
	}
	if v := os.Getenv(key); v != "" {
		return v
	}
	return current
}

// Info GET /api/version 的响应体。
type Info struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildTime string `json:"buildTime"`
}

// Current 当前构建信息。
func Current() Info {
	return Info{
		Version:   envOr(Version, "dev", "VERSION"),
		Commit:    envOr(Commit, "unknown", "COMMIT"),
		BuildTime: envOr(BuildTime, "unknown", "BUILD_TIME"),
	}
}
