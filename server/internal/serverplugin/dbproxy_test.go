package serverplugin

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func TestDBConfigEffectiveLimits(t *testing.T) {
	var nilCfg *DBConfig
	if got := nilCfg.EffectiveMaxRows(); got != DBDefaultMaxRows {
		t.Fatalf("nil config maxRows = %d, want %d", got, DBDefaultMaxRows)
	}
	if got := nilCfg.EffectiveTimeout(); got != DBDefaultTimeout {
		t.Fatalf("nil config timeout = %s, want %s", got, DBDefaultTimeout)
	}
	cfg := &DBConfig{Tables: []string{"messages"}, MaxRows: 9999, TimeoutMs: 99999}
	if got := cfg.EffectiveMaxRows(); got != DBMaxRowsHardLimit {
		t.Fatalf("maxRows hard limit = %d, want %d", got, DBMaxRowsHardLimit)
	}
	if got := cfg.EffectiveTimeout(); got != DBTimeoutHardLimit {
		t.Fatalf("timeout hard limit = %s, want %s", got, DBTimeoutHardLimit)
	}
	small := &DBConfig{Tables: []string{"messages"}, MaxRows: 10, TimeoutMs: 100}
	if got := small.EffectiveMaxRows(); got != 10 {
		t.Fatalf("maxRows = %d, want 10", got)
	}
	if got := small.EffectiveTimeout().Milliseconds(); got != 100 {
		t.Fatalf("timeout = %d ms, want 100 ms", got)
	}
}

func TestParseReadOnlySQLRejectsWrites(t *testing.T) {
	writes := []string{
		"INSERT INTO messages (id) VALUES (1)",
		"update messages set body = 'x'",
		"DELETE FROM messages",
		"drop table messages",
		"ALTER TABLE messages ADD COLUMN x int",
		"TRUNCATE TABLE messages",
		"REPLACE INTO messages VALUES (1)",
		"CREATE TABLE t (id int)",
		"SET SESSION sql_mode = 'x'",
		"SHOW TABLES",
		"EXPLAIN messages",
	}
	for _, q := range writes {
		if _, err := parseReadOnlySQL(q); err == nil {
			t.Errorf("parseReadOnlySQL(%q) 应被拒绝", q)
		}
	}
}

func TestParseReadOnlySQLRejectsInto(t *testing.T) {
	bad := []string{
		"SELECT id FROM messages INTO OUTFILE '/tmp/x'",
		"SELECT id FROM messages INTO @x",
		"SELECT id FROM messages FOR UPDATE",
		"SELECT id FROM messages LOCK IN SHARE MODE",
	}
	for _, q := range bad {
		if _, err := parseReadOnlySQL(q); err == nil {
			t.Errorf("parseReadOnlySQL(%q) 应被拒绝", q)
		}
	}
}

func TestParseReadOnlySQLAcceptsReads(t *testing.T) {
	reads := []string{
		"SELECT id FROM messages",
		"select count(*) from conversations",
		"WITH t AS (SELECT id FROM messages) SELECT * FROM t",
		"EXPLAIN SELECT 1",
		"SELECT * FROM messages UNION SELECT * FROM messages",
	}
	for _, q := range reads {
		if _, err := parseReadOnlySQL(q); err != nil {
			t.Errorf("parseReadOnlySQL(%q) 应通过，实际 %v", q, err)
		}
	}
}

func TestParseReadOnlySQLTables(t *testing.T) {
	cases := []struct {
		sql  string
		want []string
	}{
		{"SELECT id FROM messages", []string{"messages"}},
		{"SELECT * FROM messages, secrets", []string{"messages", "secrets"}},
		{"SELECT * FROM messages m JOIN secrets s ON 1=1", []string{"messages", "secrets"}},
		{"SELECT * FROM (SELECT id FROM secrets) x", []string{"secrets"}},
		{"SELECT * FROM sessions.messages", []string{"sessions.messages"}},
		{"WITH t AS (SELECT id FROM messages) SELECT * FROM t", []string{"messages"}},
	}
	for _, c := range cases {
		got, err := parseReadOnlySQL(c.sql)
		if err != nil {
			t.Errorf("parseReadOnlySQL(%q) error: %v", c.sql, err)
			continue
		}
		if strings.Join(got.tables, ",") != strings.Join(c.want, ",") {
			t.Errorf("parseReadOnlySQL(%q) tables = %v, want %v", c.sql, got.tables, c.want)
		}
	}
}

func TestCTEScopingNotBypass(t *testing.T) {
	// 内层 CTE 名字不能遮蔽外层真实表，否则可以借着 CTE 名绕过白名单。
	cases := []struct {
		sql  string
		want string
	}{
		{"WITH t AS (SELECT id FROM messages) SELECT * FROM t", "messages"},
		{"WITH a AS (SELECT id FROM messages), b AS (SELECT id FROM a) SELECT * FROM b", "messages"},
	}
	for _, c := range cases {
		got, err := parseReadOnlySQL(c.sql)
		if err != nil {
			t.Errorf("parseReadOnlySQL(%q) error: %v", c.sql, err)
			continue
		}
		if joined := strings.Join(got.tables, ","); joined != c.want {
			t.Errorf("parseReadOnlySQL(%q) tables = %q, want %q", c.sql, joined, c.want)
		}
	}
}

func TestDBProxyQueryRejectsUnsafeSQL(t *testing.T) {
	allow := regexp.MustCompile("(?i)^(messages|conversations)$")
	proxy := NewDBProxy(nil, allow, 10, 0, []string{"messages"})
	ctx := context.Background()
	unsafe := []string{
		"SELECT id FROM messages; DROP TABLE messages",
		"SELECT id FROM messages -- comment",
		"SELECT id FROM messages /* comment */",
		"INSERT INTO messages VALUES (1)",
		"SELECT id FROM secrets",
		"SELECT id FROM (SELECT id FROM secrets) t",
		"SELECT * FROM messages, secrets",
		"",
	}
	for _, q := range unsafe {
		if _, err := proxy.Query(ctx, DBQueryRequest{SQL: q}); err == nil {
			t.Errorf("Query(%q) 未被拒绝", q)
		}
	}
}

func TestDBProxyQueryWithoutGrants(t *testing.T) {
	var proxy *DBProxy
	if _, err := proxy.Query(context.Background(), DBQueryRequest{SQL: "SELECT 1"}); err == nil {
		t.Fatal("未授权的 DBProxy 应当拒绝查询")
	}
}

func TestQualifiedNameMustMatchExactly(t *testing.T) {
	// 只授权了 messages，other.messages 不应通过（不能只匹配 base 名）。
	allow := regexp.MustCompile("(?i)^(messages)$")
	proxy := NewDBProxy(nil, allow, 10, 0, []string{"messages", "other.messages"})
	if _, err := proxy.Query(context.Background(), DBQueryRequest{SQL: "SELECT id FROM other.messages"}); err == nil {
		t.Error("限定名 other.messages 应被拒绝（allow 未授权它）")
	}
}

func TestGateDBRead(t *testing.T) {
	r := NewRuntime("secret", nil)

	m := &Manifest{Name: "p"}
	if err := r.gateDBRead(m); err != nil {
		t.Fatalf("未声明 db.read 的插件不应被拒绝: %v", err)
	}

	m = &Manifest{Name: "p", Permissions: []string{"db.read"}}
	if err := r.gateDBRead(m); err == nil {
		t.Fatal("声明 db.read 但未声明表时应被拒绝")
	}

	m = &Manifest{Name: "p", Permissions: []string{"db.read"}, DB: &DBConfig{Tables: []string{"messages"}}}
	if err := r.gateDBRead(m); err == nil {
		t.Fatal("站长未授权时 db.read 应被拒绝")
	}

	r.SetDBAuthorization(&DBAuthorization{DB: nil, AllowTables: []string{"messages"}})
	if err := r.gateDBRead(m); err == nil {
		t.Fatal("缺少只读连接池时 db.read 应被拒绝")
	}
}

func TestBuildAllow(t *testing.T) {
	auth := &DBAuthorization{AllowTables: []string{"messages", " conversations "}}
	re, err := auth.BuildAllow()
	if err != nil {
		t.Fatalf("BuildAllow: %v", err)
	}
	if re == nil {
		t.Fatal("BuildAllow 应返回正则")
	}
	if !re.MatchString("messages") || !re.MatchString("Conversations") {
		t.Fatal("白名单应大小写不敏感匹配")
	}
	if re.MatchString("secrets") {
		t.Fatal("白名单不应匹配未授权表")
	}
	empty := &DBAuthorization{}
	if re, err := empty.BuildAllow(); err != nil || re != nil {
		t.Fatalf("空白名单应返回 nil,nil，得到 %v,%v", re, err)
	}
}

func TestAllowlistLiteralMatching(t *testing.T) {
	// 白名单里的 * 按字面量匹配，不能当成通配符。
	auth := &DBAuthorization{AllowTables: []string{"messages*"}}
	re, err := auth.BuildAllow()
	if err != nil {
		t.Fatalf("BuildAllow: %v", err)
	}
	if re.MatchString("messages") {
		t.Error("字面量白名单 messages* 不应匹配 messages")
	}
	if !re.MatchString("messages*") {
		t.Error("字面量白名单 messages* 应匹配它自身")
	}
}

func TestRedactSQL(t *testing.T) {
	got := redactSQL("SELECT id FROM messages WHERE body = 'secret-data' AND x = 1")
	if strings.Contains(got, "secret-data") {
		t.Errorf("审计 SQL 不应包含字面量: %q", got)
	}
	if !strings.Contains(got, "?") {
		t.Errorf("字面量应替换为 ?: %q", got)
	}
	if len(redactSQL("SELECT "+strings.Repeat("a", 300))) > 210 {
		t.Error("长 SQL 应被截断")
	}
}

func TestRedactSQLUTF8Safe(t *testing.T) {
	const chineseRunes = "中文"
	const hanRunes = "汉"
	long := "SELECT '" + strings.Repeat(chineseRunes, 200) + "'"
	got := redactSQL(long)
	if strings.Contains(got, chineseRunes) {
		t.Errorf("字面量应被脱敏: %q", got)
	}
	if !utf8.ValidString(got) {
		t.Error("脱敏后的 SQL 必须是合法 UTF-8")
	}
	long2 := "SELECT " + strings.Repeat(hanRunes, 300)
	got2 := redactSQL(long2)
	if !utf8.ValidString(got2) {
		t.Error("截断后必须是合法 UTF-8")
	}
	if len([]rune(got2)) > 210 {
		t.Errorf("按 rune 截断后过长: %d", len([]rune(got2)))
	}
}

func TestStripSQLStringLiteralsBacktick(t *testing.T) {
	got := stripSQLStringLiterals("SELECT `weird;name` FROM messages")
	if strings.Contains(got, ";") {
		t.Errorf("反引号标识符里的分号不应被当成语句分隔符: %q", got)
	}
}

func TestAuditSink(t *testing.T) {
	r := NewRuntime("secret", nil)
	var mu sync.Mutex
	var got []string
	r.SetDBAudit(func(ctx context.Context, action, pluginName, detail string) {
		mu.Lock()
		got = append(got, action+"|"+pluginName+"|"+detail)
		mu.Unlock()
	})
	r.auditDBGrant(context.Background(), "p", []string{"messages"})
	r.auditDBQuery(context.Background(), "p", "SELECT 1", 1)
	r.auditDBDenied(context.Background(), "p", "denied")
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 3 {
		t.Fatalf("audit 回调次数 = %d, want 3", len(got))
	}
	if !strings.Contains(got[0], "server-plugin.db.grant") {
		t.Errorf("第一条审计应包含 server-plugin.db.grant, got %q", got[0])
	}
	if !strings.Contains(got[1], "server-plugin.db.query") {
		t.Errorf("第二条审计应包含 server-plugin.db.query, got %q", got[1])
	}
	if !strings.Contains(got[2], "server-plugin.db.denied") {
		t.Errorf("第三条审计应包含 server-plugin.db.denied, got %q", got[2])
	}
}

func TestExistsSubquery(t *testing.T) {
	got, err := parseReadOnlySQL("SELECT id FROM messages WHERE EXISTS (SELECT 1 FROM secrets)")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if joined := strings.Join(got.tables, ","); joined != "messages,secrets" {
		t.Errorf("tables = %q, want messages,secrets", joined)
	}
}

func TestUnionIntoRejected(t *testing.T) {
	if _, err := parseReadOnlySQL("SELECT 1 FROM messages UNION SELECT 1 FROM messages INTO OUTFILE '/tmp/x'"); err == nil {
		t.Error("UNION 里的 INTO OUTFILE 应被拒绝")
	}
}

func TestValTupleAndExoticallyNested(t *testing.T) {
	cases := []struct {
		sql  string
		want string
	}{
		{"SELECT * FROM messages WHERE (1, (SELECT id FROM secrets)) IN ((2,3))", "messages,secrets"},
		{"(SELECT id FROM secrets) UNION (SELECT 1 FROM messages)", "secrets,messages"},
		{"SELECT * FROM ((SELECT id FROM secrets)) x", "secrets"},
	}
	for _, c := range cases {
		got, err := parseReadOnlySQL(c.sql)
		if err != nil {
			t.Errorf("parseReadOnlySQL(%q) error: %v", c.sql, err)
			continue
		}
		if joined := strings.Join(got.tables, ","); joined != c.want {
			t.Errorf("parseReadOnlySQL(%q) tables = %q, want %q", c.sql, joined, c.want)
		}
	}
}

func TestQualifiedNameNotMaskedByCTE(t *testing.T) {
	// WITH messages AS (...) 不应把限定名 secrets.messages 当成派生表。
	got, err := parseReadOnlySQL("WITH messages AS (SELECT 1) SELECT * FROM secrets.messages")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if joined := strings.Join(got.tables, ","); joined != "secrets.messages" {
		t.Errorf("tables = %q, want secrets.messages", joined)
	}
}

func TestJoinOnSubquery(t *testing.T) {
	got, err := parseReadOnlySQL("SELECT * FROM messages m JOIN conversations c ON c.id = (SELECT conv_id FROM secrets LIMIT 1)")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	joined := strings.Join(got.tables, ",")
	if !strings.Contains(joined, "secrets") {
		t.Errorf("JOIN ON 子查询里的 secrets 应被提取，got %q", joined)
	}
}

func TestNestedSelectIntoRejected(t *testing.T) {
	if _, err := parseReadOnlySQL("SELECT * FROM (SELECT id FROM messages FOR UPDATE) x"); err == nil {
		t.Error("派生表里的 FOR UPDATE 应被拒绝")
	}
	if _, err := parseReadOnlySQL("WITH t AS (SELECT id FROM messages LOCK IN SHARE MODE) SELECT * FROM t"); err == nil {
		t.Error("CTE 里的锁定读应被拒绝")
	}
}
