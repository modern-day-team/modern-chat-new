package serverplugin

import (
	"context"
	"log/slog"
	"strings"
)

// DBAuditSink 用于记录 db.read 相关的审计事件。
// 由组合根注入实现（通常桥接到 store.AuditStore），未注入时仅写应用日志。
type DBAuditSink func(ctx context.Context, action, pluginName, detail string)

// 审计动作名。
const (
	auditActionDBGrant  = "server-plugin.db.grant"
	auditActionDBQuery  = "server-plugin.db.query"
	auditActionDBDenied = "server-plugin.db.denied"
)

// SetDBAudit 注入 db.read 的审计回调。
func (r *Runtime) SetDBAudit(sink DBAuditSink) {
	r.dbGate.mu.Lock()
	r.dbGate.audit = sink
	r.dbGate.mu.Unlock()
}

// auditDB 写入一条 db.read 审计记录。
func (r *Runtime) auditDB(ctx context.Context, action, pluginName, detail string) {
	r.dbGate.mu.Lock()
	sink := r.dbGate.audit
	r.dbGate.mu.Unlock()
	if sink == nil {
		slog.Info("server plugin db audit", "action", action, "plugin", pluginName, "detail", detail)
		return
	}
	sink(ctx, action, pluginName, detail)
}

// auditDBGrant 在插件加载并授予 db.read 能力时写审计。
func (r *Runtime) auditDBGrant(ctx context.Context, pluginName string, tables []string) {
	r.auditDB(ctx, auditActionDBGrant, pluginName, "tables="+strings.Join(tables, ","))
}

// auditDBQuery 在每次 db.query 成功后写审计。
// 只记录脱敏后的 SQL 摘要与影响行数，绝不回显原始 SQL：
// 原始 SQL 里可能带业务条件（如手机号、订单号），落进审计表就是二次泄露。
func (r *Runtime) auditDBQuery(ctx context.Context, pluginName string, sqlText string, rowCount int) {
	r.auditDB(ctx, auditActionDBQuery, pluginName, "sql="+redactSQL(sqlText)+" rows="+itoa(rowCount))
}

// auditDBDenied 在 db.read 被拒绝时写审计。
func (r *Runtime) auditDBDenied(ctx context.Context, pluginName string, reason string) {
	r.auditDB(ctx, auditActionDBDenied, pluginName, reason)
}

// redactSQL 把 SQL 脱敏成可审计的摘要：
// 只保留结构（关键字、表名与占位符），单引号/双引号包裹的字面量整体替换成 ?，
// 并把连续空白折叠为单个空格后截断，避免把参数里的隐私数据写进审计日志。
// 处理时识别反斜杠转义，避免 'it\'s' 这类字符串把引号配对搞乱。
func redactSQL(sqlText string) string {
	var b strings.Builder
	b.Grow(len(sqlText))
	var quote byte
	escaped := false
	for i := 0; i < len(sqlText); i++ {
		c := sqlText[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch {
		case c == '\'' || c == '"':
			quote = c
			b.WriteByte('?')
		case c >= '0' && c <= '9':
			// 数字字面量也可能是业务标识（手机号、订单号），一并替换。
			b.WriteByte('?')
		default:
			b.WriteByte(c)
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	// 按 rune 截断，避免在多字节 UTF-8 字符中间切断产生非法字节序列
	// （非法 UTF-8 会让审计落库失败，安全审计被静默丢弃）。
	if runes := []rune(out); len(runes) > 200 {
		out = string(runes[:200]) + "..."
	}
	return out
}

// itoa 是 strconv.Itoa 的轻量替代，避免为一个调用引入额外依赖。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
