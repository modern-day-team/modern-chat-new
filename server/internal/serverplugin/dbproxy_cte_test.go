package serverplugin

import (
	"slices"
	"strings"
	"testing"
)

// TestNonRecursiveCTEBodySeesRealTable 覆盖「非递归 CTE 的定义体里，
// 同名表必须被当作真实表收集」这条规则：
// WITH secrets AS (SELECT * FROM secrets) SELECT * FROM secrets
// 里定义体内的 secrets 是真实表（白名单必须校验它），而不是派生表。
func TestNonRecursiveCTEBodySeesRealTable(t *testing.T) {
	got, err := parseReadOnlySQL("WITH secrets AS (SELECT * FROM secrets) SELECT * FROM secrets")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	joined := strings.Join(got.tables, ",")
	if !strings.Contains(joined, "secrets") {
		t.Errorf("CTE 定义体里的真实表 secrets 必须被收集，got %q", joined)
	}
}

// TestRecursiveCTEBodySeesItself 递归 CTE 允许在定义体内引用自己。
func TestRecursiveCTEBodySeesItself(t *testing.T) {
	got, err := parseReadOnlySQL("WITH RECURSIVE t AS (SELECT id FROM messages UNION ALL SELECT id FROM t) SELECT * FROM t")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	joined := strings.Join(got.tables, ",")
	if !strings.Contains(joined, "messages") {
		t.Errorf("递归 CTE 里真实表 messages 必须被收集，got %q", joined)
	}
	if slices.Contains(got.tables, "t") {
		t.Errorf("递归 CTE 自身不应被当作真实表，got %q", got.tables)
	}
}

// TestCTEChainBodyVisibility 后声明的 CTE 在先声明的 CTE 定义体内不可见。
func TestCTEChainBodyVisibility(t *testing.T) {
	got, err := parseReadOnlySQL("WITH a AS (SELECT * FROM b), b AS (SELECT * FROM messages) SELECT * FROM a")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	joined := strings.Join(got.tables, ",")
	if !strings.Contains(joined, "b") {
		t.Errorf("a 的定义体里的表 b 必须被收集，got %q", joined)
	}
	if !strings.Contains(joined, "messages") {
		t.Errorf("b 的定义体里的表 messages 必须被收集，got %q", joined)
	}
}
