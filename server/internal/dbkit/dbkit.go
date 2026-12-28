// Package dbkit 提供「不连真实数据库」的 *gorm.DB，供 handler / store 契约测试使用。
//
// 本机与 CI 都不保证有 MySQL，go.mod 里也没有 sqlite 驱动，所以用
// database/sql/driver 实现一个假驱动：GORM 照常拼 SQL、database/sql 照常扫描
// 结果，测试据此断言两件事——
//  1. 下发的 SQL 形状与绑定参数（过滤条件、分页、越权相关的 where 子句）；
//  2. 最终写回客户端的 JSON 形状。
//
// 真实的 MySQL 语法与索引行为仍需集成环境验证（`-tags integration`）。
//
// 仅供测试导入：生产代码不 import 本包，未被引用即不会链接进二进制。
// 此前这套打桩是 api/admin 的包内私有代码，api/plugin 与 api/user 想用只能复制
// 一份（等于制造新的重复），故上提到这里（设计文档 §14.6 阶段二的前置动作）。
package dbkit

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Kind 是一次下发的类型，供断言区分「查」与「写」。
type Kind string

const (
	KindQuery Kind = "query"
	KindExec  Kind = "exec"
)

// Query 一条「SQL 特征 → 预置结果」。
//
// 同一个 Query 既可能被当作查询（Columns/Rows），也可能被当作写语句（Affected /
// LastInsertID）——由 database/sql 最终走 Query 还是 Exec 决定，并记录在 Call.Kind 上。
type Query struct {
	// Match 判断本次 SQL 是否命中本预置。为 nil 时按 Contains 处理。
	Match   func(sql string) bool
	Columns []string
	Rows    [][]sqldriver.Value
	// Affected / LastInsertID 是该 SQL 被当作 Exec 执行时的返回值（默认 0）。
	Affected     int64
	LastInsertID int64
}

// Contains 按子串命中构造 Query（最常用形态）。
func Contains(fragment string, columns []string, rows ...[]sqldriver.Value) Query {
	return Query{
		Match:   func(q string) bool { return strings.Contains(q, fragment) },
		Columns: columns,
		Rows:    rows,
	}
}

// ExecOn 按子串命中构造一条写语句的预置结果。
func ExecOn(fragment string, affected int64) Query {
	return Query{
		Match:    func(q string) bool { return strings.Contains(q, fragment) },
		Affected: affected,
	}
}

// Call 是一次实际下发的记录。
type Call struct {
	Kind  Kind
	Query string
	Args  []sqldriver.Value
}

// Calls 按时间顺序记录所有下发（指针语义：Open 返回它，测试断言它）。
type Calls struct {
	mu   sync.Mutex
	list []Call
}

func (c *Calls) record(kind Kind, query string, args []sqldriver.Value) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// 复制参数切片：database/sql 会复用底层数组，直接保存会在下一次调用被改掉。
	cp := make([]sqldriver.Value, len(args))
	copy(cp, args)
	c.list = append(c.list, Call{Kind: kind, Query: query, Args: cp})
}

// All 返回到目前为止的下发记录（副本）。
func (c *Calls) All() []Call {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Call, len(c.list))
	copy(out, c.list)
	return out
}

// Len 返回下发次数。
func (c *Calls) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.list)
}

// Queries 只返回查询类下发（Exec 会被过滤掉），便于断言「查了几次」。
func (c *Calls) Queries() []Call {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Call, 0, len(c.list))
	for _, item := range c.list {
		if item.Kind == KindQuery {
			out = append(out, item)
		}
	}
	return out
}

// Open 返回一个不真正连库的 *gorm.DB；命不中任何预置的 SQL 会直接报错，
// 避免「忘了预置结果」被误当成「查不到数据」而静默通过。
func Open(t testing.TB, queries []Query) (*gorm.DB, *Calls) {
	t.Helper()
	calls := &Calls{}
	sqlDB := sql.OpenDB(&connector{queries: queries, calls: calls})
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{
		DisableAutomaticPing: true,
		Logger:               logger.Discard,
	})
	if err != nil {
		t.Fatalf("打开假 gorm 连接失败: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db, calls
}

// ===== database/sql/driver 的最小实现 =====

type connector struct {
	queries []Query
	calls   *Calls
}

func (c *connector) Connect(context.Context) (sqldriver.Conn, error) {
	return &conn{queries: c.queries, calls: c.calls}, nil
}

func (c *connector) Driver() sqldriver.Driver { return &driver{queries: c.queries, calls: c.calls} }

type driver struct {
	queries []Query
	calls   *Calls
}

func (d *driver) Open(string) (sqldriver.Conn, error) {
	return &conn{queries: d.queries, calls: d.calls}, nil
}

type conn struct {
	queries []Query
	calls   *Calls
}

func (c *conn) Prepare(query string) (sqldriver.Stmt, error) {
	return &stmt{query: query, queries: c.queries, calls: c.calls}, nil
}

func (c *conn) Close() error { return nil }

// Begin 支持事务：store 里有「先锁用户行再计数」这类必须在事务内完成的写入。
func (c *conn) Begin() (sqldriver.Tx, error) { return &tx{}, nil }

func (c *conn) BeginTx(context.Context, sqldriver.TxOptions) (sqldriver.Tx, error) {
	return &tx{}, nil
}

type tx struct{}

func (t *tx) Commit() error   { return nil }
func (t *tx) Rollback() error { return nil }

type stmt struct {
	query   string
	queries []Query
	calls   *Calls
}

func (s *stmt) Close() error  { return nil }
func (s *stmt) NumInput() int { return -1 }

func (s *stmt) Exec(args []sqldriver.Value) (sqldriver.Result, error) {
	s.calls.record(KindExec, s.query, args)
	q, ok := s.match()
	if !ok {
		return nil, fmt.Errorf("dbkit: 写语句没有预置结果: %s", s.query)
	}
	return result{affected: q.Affected, lastID: q.LastInsertID}, nil
}

func (s *stmt) Query(args []sqldriver.Value) (sqldriver.Rows, error) {
	s.calls.record(KindQuery, s.query, args)
	q, ok := s.match()
	if !ok {
		return nil, fmt.Errorf("dbkit: 查询语句没有预置结果: %s", s.query)
	}
	return &rows{columns: q.Columns, rows: q.Rows}, nil
}

func (s *stmt) match() (Query, bool) {
	for _, q := range s.queries {
		match := q.Match
		if match == nil {
			return q, true
		}
		if match(s.query) {
			return q, true
		}
	}
	return Query{}, false
}

type result struct {
	affected int64
	lastID   int64
}

func (r result) LastInsertId() (int64, error) { return r.lastID, nil }
func (r result) RowsAffected() (int64, error) { return r.affected, nil }

type rows struct {
	columns []string
	rows    [][]sqldriver.Value
	i       int
}

func (r *rows) Columns() []string { return r.columns }
func (r *rows) Close() error      { return nil }

func (r *rows) Next(dest []sqldriver.Value) error {
	if r.i >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.i])
	r.i++
	return nil
}
