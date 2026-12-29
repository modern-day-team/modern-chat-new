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

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// fatalf 取代 testing.TB：dbkit 是普通源码文件，签名里暴露 testing.TB 会让
// 任何误引用的生产代码把 testing 包链进二进制。testing.T 同时满足 fatalf 与
// cleaner，测试里直接传 t 即可。
type fatalf interface {
	Fatalf(format string, args ...any)
}

type cleaner interface {
	Helper()
	Cleanup(func())
}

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
//
// 匹配规则：列表里第一条 Match 命中的预置生效；Match 全部不命中时报错。
// 不要留兜底预置（没有 Match 的 Query 永不命中），否则「忘了预置结果」会被
// 兜底吞掉而静默通过。
type Query struct {
	// Match 判断本次 SQL 是否命中本预置（按列表顺序短路）。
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
	// InTx 表示该下发发生在事务内（Commit/Rollback 都是空实现，事务边界仅
	// 用于断言「这条写语句是否在事务里」，不模拟数据回滚）。
	InTx bool
	// TxID 是事务序号（0 表示不在事务内）。多段写各自被 gorm 默认事务包住时
	// InTx 都是 true，无法区分「同一事务」与「先后两个独立事务」；例如卸载插件
	// 与清理共享 KV 是否同属一个事务，只能靠 TxID 断言。
	TxID int
}

// Calls 按时间顺序记录所有下发（指针语义：Open 返回它，测试断言它）。
type Calls struct {
	mu    sync.Mutex
	list  []Call
	txSeq int
}

// allocTxID 为一次新事务分配递增序号（从 1 开始，0 留给事务外）。
func (c *Calls) allocTxID() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.txSeq++
	return c.txSeq
}

func (c *Calls) record(kind Kind, query string, args []sqldriver.Value, txID int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := make([]sqldriver.Value, len(args))
	for i, a := range args {
		// 深拷贝：database/sql 会复用底层数组，[]byte 元素的内存同样会被
		// 后续调用覆盖，浅拷贝只复制切片头，断言会读到被篡改的参数。
		cp[i] = deepCopyValue(a)
	}
	c.list = append(c.list, Call{Kind: kind, Query: query, Args: cp, InTx: txID > 0, TxID: txID})
}

// deepCopyValue 对 sqldriver.Value 做深拷贝（[]byte 需要复制底层数组，
// 其余类型值语义本身是值拷贝）。
func deepCopyValue(v sqldriver.Value) sqldriver.Value {
	if b, ok := v.([]byte); ok {
		return append([]byte(nil), b...)
	}
	return v
}

// cloneCall 复制一条记录，Args 一并深拷贝。
// All / Queries 承诺返回「副本」——浅拷贝只复制切片头，调用方改 Args 元素会
// 污染内部记录，后续断言就会读到被篡改的参数；record 时已做过深拷贝，这里
// 保持同一口径。
func cloneCall(c Call) Call {
	cp := make([]sqldriver.Value, len(c.Args))
	for i, a := range c.Args {
		cp[i] = deepCopyValue(a)
	}
	c.Args = cp
	return c
}

// All 返回到目前为止的下发记录（副本：调用方改返回值不会影响内部记录）。
func (c *Calls) All() []Call {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Call, len(c.list))
	for i, item := range c.list {
		out[i] = cloneCall(item)
	}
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
			out = append(out, cloneCall(item))
		}
	}
	return out
}

// Open 返回一个不真正连库的 *gorm.DB；命不中任何预置的 SQL 会直接报错，
// 避免「忘了预置结果」被误当成「查不到数据」而静默通过。fatal 为 nil 时
// 打不开库会 panic（生产误引用场景）。
func OpenDB(fatal fatalf, queries []Query) (*gorm.DB, *Calls) {
	calls := &Calls{}
	sqlDB := sql.OpenDB(&connector{queries: queries, calls: calls})
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{
		DisableAutomaticPing: true,
		Logger:               logger.Discard,
	})
	if err != nil {
		// 错误路径也要关掉 sqlDB（OpenDB 已启动 connectionOpener goroutine，
		// 不关会泄漏）；Cleanup 此时还没注册，必须手动关。
		_ = sqlDB.Close()
		if fatal != nil {
			fatal.Fatalf("打开假 gorm 连接失败: %v", err)
		}
		panic(fmt.Sprintf("dbkit: 打开假 gorm 连接失败: %v", err))
	}
	return db, calls
}

// testCleanup 同时满足 fatalf 与 cleaner（testing.T 天然满足）。
type testCleanup interface {
	fatalf
	cleaner
}

// Open 是测试侧的便捷入口：传 t（testing.T 满足 testCleanup）。
func Open(t testCleanup, queries []Query) (*gorm.DB, *Calls) {
	t.Helper()
	db, calls := OpenDB(t, queries)
	t.Cleanup(func() { _ = sqlCloseDB(db) })
	return db, calls
}

// sqlCloseDB 取出底层 *sql.DB 并关闭（gorm.DB 持有它作为 Store）。
func sqlCloseDB(db *gorm.DB) error {
	s, err := db.DB()
	if err != nil {
		return err
	}
	return s.Close()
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
	// txState 指向当前事务（nil = 事务外）。Begin 时新建，Commit/Rollback 清空；
	// 下发记录读它打 InTx 标记。
	txState *txState
}

func (c *conn) Close() error { return nil }

// Prepare 不提供预编译语句：conn 直接实现 ExecerContext / QueryerContext，
// database/sql 的写与查都走这两条连接级路径（execDC / queryDC 都先看连接是否
// 实现对应接口），不会回退到 Prepare。契约测试只关心「下发了什么 SQL、绑了
// 什么参数」，预编译语句用不上，所以这里显式报错——万一将来有人打开 GORM 的
// PrepareStmt，看到的是可读错误而不是 nil 语句解引用。
func (c *conn) Prepare(query string) (sqldriver.Stmt, error) {
	return nil, fmt.Errorf("dbkit: 不支持预编译语句: %s", query)
}

// Begin 支持事务：store 里有「先锁用户行再计数」这类必须在事务内完成的写入。
func (c *conn) Begin() (sqldriver.Tx, error) {
	st := &txState{conn: c, id: c.calls.allocTxID()}
	c.txState = st
	return &tx{state: st}, nil
}

// txID 返回当前事务序号（不在事务中为 0）。
func (c *conn) txID() int {
	if c.txState == nil {
		return 0
	}
	return c.txState.id
}

func (c *conn) BeginTx(context.Context, sqldriver.TxOptions) (sqldriver.Tx, error) {
	return c.Begin()
}

// ExecContext 记录一条写语句：命中预置才返回结果，命不中直接报错
// （「忘了预置结果」必须炸出来，不能被当成「影响 0 行」静默通过）。
func (c *conn) ExecContext(_ context.Context, query string, args []sqldriver.NamedValue) (sqldriver.Result, error) {
	c.calls.record(KindExec, query, valueOf(args), c.txID())
	q, ok := c.match(query)
	if !ok {
		return nil, fmt.Errorf("dbkit: 写语句没有预置结果: %s", query)
	}
	return result{affected: q.Affected, lastID: q.LastInsertID}, nil
}

// QueryContext 记录一条查询：同样命不中即报错。
func (c *conn) QueryContext(_ context.Context, query string, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	c.calls.record(KindQuery, query, valueOf(args), c.txID())
	q, ok := c.match(query)
	if !ok {
		return nil, fmt.Errorf("dbkit: 查询语句没有预置结果: %s", query)
	}
	return &rows{columns: q.Columns, rows: q.Rows}, nil
}

// valueOf 把连接级调用的 NamedValue 摊平成绑定值（顺序即序号顺序）。
func valueOf(args []sqldriver.NamedValue) []sqldriver.Value {
	out := make([]sqldriver.Value, len(args))
	for i, a := range args {
		out[i] = a.Value
	}
	return out
}

func (c *conn) match(query string) (Query, bool) {
	for _, q := range c.queries {
		// Match 为 nil 的预置永不命中（兜底预置会把「忘了预置」吞掉，
		// 显式 Contains / ExecOn 才是常规写法）
		if q.Match == nil {
			continue
		}
		if q.Match(query) {
			return q, true
		}
	}
	return Query{}, false
}

// tx 记录事务边界：Commit/Rollback 是空实现（不模拟数据回滚），但事务内
// 下发的调用会打 InTx 标记，便于断言「这条写发生在事务里」。
//
// txState 连接与事务的共享状态：conn 的 ExecContext / QueryContext 靠它知道
// 自己在不在事务里。
type txState struct {
	conn *conn
	// id 是本次事务的序号（来自 Calls.allocTxID），同一次事务内的下发布标记相同。
	id int
}

type tx struct {
	state *txState
}

func (t *tx) Commit() error {
	t.state.conn.txState = nil
	return nil
}

func (t *tx) Rollback() error {
	t.state.conn.txState = nil
	return nil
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

// 编译期确认这些类型确实满足 database/sql/driver 的接口（接口一旦改名或方法
// 签名变化，这里先炸，而不是等到某个测试莫名失败）。
var (
	_ sqldriver.Connector      = (*connector)(nil)
	_ sqldriver.Driver         = (*driver)(nil)
	_ sqldriver.Conn           = (*conn)(nil)
	_ sqldriver.ExecerContext  = (*conn)(nil)
	_ sqldriver.QueryerContext = (*conn)(nil)
	_ sqldriver.Tx             = (*tx)(nil)
	_ sqldriver.Rows           = (*rows)(nil)
	_ sqldriver.Result         = result{}
)
