// Package migrations 把版本化 SQL 嵌入二进制，避免生产部署依赖进程工作目录。
package migrations

import "embed"

// FS 包含全部 up/down 迁移脚本。golang-migrate 的 iofs source 直接消费它。
//
//go:embed *.sql
var FS embed.FS

// ExpectedVersion 是代码对应的最新迁移版本。启动时会与 schema_migrations
// 的实际版本比对，防止“迁移文件缺失但服务看起来正常”的静默降级。
const ExpectedVersion uint = 41
