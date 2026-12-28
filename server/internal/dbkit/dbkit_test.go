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
	rows.Close()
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
	rows.Close()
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
