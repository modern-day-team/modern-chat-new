package dbkit

import (
	"database/sql"
	sqldriver "database/sql/driver"
	"strings"
	"testing"
)

// 事务边界用例：tx 的 Commit/Rollback 是空实现（不模拟数据回滚），但事务内
// 下发的调用必须能被 InTx 标记区分，否则「先锁用户行再计数」这类依赖事务
// 边界的写入无法被契约测试断言。

// txQuery 预置一条 SELECT，用于观察事务内外各自下发什么。
func txQuery(rows ...[]sqldriver.Value) Query {
	return Query{
		Match:   func(q string) bool { return strings.Contains(q, "FROM `tx_probe`") },
		Columns: []string{"id"},
		Rows:    rows,
	}
}

func TestTxMarksStatementsInsideTransaction(t *testing.T) {
	calls := &Calls{}
	db := sql.OpenDB(&connector{queries: []Query{txQuery()}, calls: calls})
	// OpenDB 会启动 connectionOpener goroutine，必须关闭
	t.Cleanup(func() { _ = db.Close() })

	// 事务内查询：应打 InTx 标记
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("开启事务失败: %v", err)
	}
	rows, err := tx.Query("SELECT id FROM `tx_probe` WHERE id = ?", 1)
	if err != nil {
		t.Fatalf("事务内查询失败: %v", err)
	}
	_ = rows.Close()
	if err := tx.Commit(); err != nil {
		t.Fatalf("提交事务失败: %v", err)
	}
	// 事务外查询：不打标记
	out, err := db.Query("SELECT id FROM `tx_probe` WHERE id = ?", 2)
	if err != nil {
		t.Fatalf("事务外查询失败: %v", err)
	}
	out.Close()

	all := calls.All()
	if len(all) != 2 {
		t.Fatalf("应下发 2 条查询，实际 %d: %+v", len(all), all)
	}
	if !all[0].InTx {
		t.Errorf("事务内查询应打 InTx 标记: %+v", all[0])
	}
	if all[1].InTx {
		t.Errorf("事务外查询不应打 InTx 标记: %+v", all[1])
	}
}

// 事务里 Rollback 时，调用记录仍保留（假驱动不模拟数据回滚，只记录边界）。
func TestTxRollbackKeepsCallRecords(t *testing.T) {
	calls := &Calls{}
	db := sql.OpenDB(&connector{queries: []Query{txQuery()}, calls: calls})
	t.Cleanup(func() { _ = db.Close() })

	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("开启事务失败: %v", err)
	}
	rows, err := tx.Query("SELECT id FROM `tx_probe` WHERE id = ?", 1)
	if err != nil {
		t.Fatalf("事务内查询失败: %v", err)
	}
	_ = rows.Close()
	if err := tx.Rollback(); err != nil {
		t.Fatalf("回滚失败: %v", err)
	}
	if n := calls.Len(); n != 1 {
		t.Fatalf("回滚后调用记录应保留（假驱动不模拟数据回滚，仅记录边界），实际 %d 条", n)
	}
	if !calls.All()[0].InTx {
		t.Errorf("事务内查询应带 InTx 标记")
	}
}

// TxID 区分「同一事务」与「先后两个独立事务」：InTx 只能回答在不在事务里，
// 两次写各自被 gorm 默认事务包住时都是 true，需要事务序号才能断言它们不是
// 同一个事务（例如卸载插件与清理共享数据各自提交，清理失败无法回滚卸载）。
func TestTxIDDistinguishesTransactions(t *testing.T) {
	calls := &Calls{}
	db := sql.OpenDB(&connector{queries: []Query{txQuery()}, calls: calls})
	t.Cleanup(func() { _ = db.Close() })

	// 一个事务内下发两条查询
	runTx := func(n int) {
		tx, err := db.Begin()
		if err != nil {
			t.Fatalf("开启事务失败: %v", err)
		}
		for i := 0; i < n; i++ {
			rows, err := tx.Query("SELECT id FROM `tx_probe` WHERE id = ?", i)
			if err != nil {
				t.Fatalf("事务内查询失败: %v", err)
			}
			_ = rows.Close()
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("提交事务失败: %v", err)
		}
	}
	runTx(2)
	runTx(1)

	all := calls.All()
	if len(all) != 3 {
		t.Fatalf("应下发 3 条查询，实际 %d: %+v", len(all), all)
	}
	if all[0].TxID == 0 || all[0].TxID != all[1].TxID {
		t.Errorf("同一事务内的两条查询应带相同非零 TxID: %+v", all[:2])
	}
	if all[2].TxID == 0 || all[2].TxID == all[0].TxID {
		t.Errorf("另一个独立事务应带不同的非零 TxID: %+v", all[2])
	}
	if all[0].InTx != true || all[2].InTx != true {
		t.Errorf("事务内查询的 InTx 应为 true: %+v", all)
	}
}

// 核心不变量：命不中任何预置的 SQL 必须报错，而不是兜底返回空结果——否则
// 「忘了预置结果」会被当成「查不到数据」，期望 404 / 空数组的用例静默通过，
// 这是本包被上提为共享测试基础设施的关键理由（包注释与 Query 文档都这么写）。
func TestUnmatchedSQLReturnsError(t *testing.T) {
	calls := &Calls{}
	db := sql.OpenDB(&connector{queries: []Query{
		// 匹配条件与下面两条 SQL 都不沾边
		Contains("FROM `never_matched`", []string{"id"}),
		// Match 为 nil 的预置永不命中（兜底预置会把「忘了预置」吞掉）
		{Columns: []string{"id"}},
	}, calls: calls})
	// OpenDB 会启动 connectionOpener goroutine，必须关闭
	t.Cleanup(func() { _ = db.Close() })

	if _, err := db.Query("SELECT id FROM `tx_probe` WHERE id = ?", 1); err == nil {
		t.Error("命不中预置的查询必须报错，不能静默返回空结果")
	} else if !strings.Contains(err.Error(), "没有预置结果") {
		t.Errorf("查询报错文案应指出缺少预置结果，实际 %v", err)
	}
	if _, err := db.Exec("UPDATE `tx_probe` SET id = ? WHERE id = ?", 1, 2); err == nil {
		t.Error("命不中预置的写语句必须报错，不能当成「影响 0 行」")
	} else if !strings.Contains(err.Error(), "没有预置结果") {
		t.Errorf("写语句报错文案应指出缺少预置结果，实际 %v", err)
	}
	// 未命中的下发同样要留记录：断言时能看到「到底发了什么却没预置」
	if n := calls.Len(); n != 2 {
		t.Errorf("未命中的下发也应被记录，实际 %d 条", n)
	}
}

// All / Queries 必须返回与内部记录互不干扰的副本（Args 也要深拷贝）：调用方
// 改返回值不能污染内部记录，否则后续断言会读到被篡改的参数。
func TestAllReturnsIndependentCopies(t *testing.T) {
	calls := &Calls{}
	db := sql.OpenDB(&connector{
		queries: []Query{Contains("FROM `tx_probe`", []string{"id"})},
		calls:   calls,
	})
	t.Cleanup(func() { _ = db.Close() })

	rows, err := db.Query("SELECT id FROM `tx_probe` WHERE id = ?", []byte("arg"))
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	_ = rows.Close()

	first := calls.All()
	if len(first) != 1 || len(first[0].Args) != 1 {
		t.Fatalf("应有 1 条带 1 个参数的记录，实际 %+v", first)
	}
	// 篡改返回值的切片元素与字段
	first[0].Args[0] = "tampered"
	first[0].Query = "tampered"
	first[0].InTx = true

	second := calls.All()
	if second[0].Query == "tampered" || second[0].InTx {
		t.Errorf("改返回的 Call 字段不应影响内部记录: %+v", second[0])
	}
	b, ok := second[0].Args[0].([]byte)
	if !ok || string(b) != "arg" {
		t.Errorf("改返回的 Args 元素不应影响内部记录: %#v", second[0].Args)
	}
	// 两次 All 之间也要互不共享底层数组
	second[0].Args[0] = "again"
	if third := calls.All(); strings.Contains(string(third[0].Args[0].([]byte)), "again") {
		t.Errorf("All 的两次返回值共享了底层数组: %#v", third[0].Args)
	}

	// Queries 同样返回深拷贝
	qs := calls.Queries()
	if len(qs) != 1 {
		t.Fatalf("应有 1 条查询记录，实际 %+v", qs)
	}
	qs[0].Args[0] = "tampered"
	if got := calls.Queries()[0].Args[0]; string(got.([]byte)) != "arg" {
		t.Errorf("改 Queries 返回值的 Args 不应影响内部记录: %#v", got)
	}
}
