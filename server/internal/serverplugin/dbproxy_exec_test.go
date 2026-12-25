package serverplugin

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeDriver 是一个最小只读数据库驱动，只用于测试 db.query 的执行路径。
type fakeDriver struct {
	// rows 是每次查询返回的固定行（每行是列名到字符串值的映射）。
	rows []map[string]string
	// lastSQL 记录最后一次执行的 SQL。
	lastSQL string
	// delay 是查询前的人为延迟，用于测试超时。
	delay int
}

func (d *fakeDriver) Open(name string) (driver.Conn, error) {
	return &fakeConn{drv: d}, nil
}

type fakeConn struct {
	drv *fakeDriver
}

func (c *fakeConn) Prepare(query string) (driver.Stmt, error) {
	return &fakeStmt{conn: c, query: query}, nil
}

func (c *fakeConn) Close() error { return nil }

func (c *fakeConn) Begin() (driver.Tx, error) {
	return nil, driver.ErrSkip
}

// QueryContext 让假驱动支持上下文取消，用于验证超时路径。
func (c *fakeConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.drv.lastSQL = query
	if c.drv.delay > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(c.drv.delay) * time.Millisecond):
		}
	}
	cols := []string{}
	if len(c.drv.rows) > 0 {
		for k := range c.drv.rows[0] {
			cols = append(cols, k)
		}
	}
	return &fakeRows{cols: cols, data: c.drv.rows}, nil
}

type fakeStmt struct {
	conn  *fakeConn
	query string
}

func (s *fakeStmt) Close() error { return nil }

func (s *fakeStmt) NumInput() int { return -1 }

func (s *fakeStmt) Exec(args []driver.Value) (driver.Result, error) {
	return nil, driver.ErrSkip
}

func (s *fakeStmt) Query(args []driver.Value) (driver.Rows, error) {
	s.conn.drv.lastSQL = s.query
	if s.conn.drv.delay > 0 {
		time.Sleep(time.Duration(s.conn.drv.delay) * time.Millisecond)
	}
	cols := []string{}
	if len(s.conn.drv.rows) > 0 {
		for k := range s.conn.drv.rows[0] {
			cols = append(cols, k)
		}
	}
	return &fakeRows{cols: cols, data: s.conn.drv.rows}, nil
}

type fakeRows struct {
	cols []string
	data []map[string]string
	pos  int
}

func (r *fakeRows) Columns() []string { return r.cols }

func (r *fakeRows) Close() error { return nil }

func (r *fakeRows) Next(dest []driver.Value) error {
	if r.pos >= len(r.data) {
		return io.EOF
	}
	row := r.data[r.pos]
	r.pos++
	for i, c := range r.cols {
		dest[i] = row[c]
	}
	return nil
}

// openFakeDB 注册并打开一个假数据库。
// sql.Register 不允许重名，所以每个用例用独立名字。
var fakeDriverSeq atomic.Int64

func openFakeDB(t *testing.T, drv *fakeDriver) *sql.DB {
	t.Helper()
	name := "fake-readonly-db-" + strconv.FormatInt(fakeDriverSeq.Add(1), 10)
	sql.Register(name, drv)
	db, err := sql.Open(name, "")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestDBProxyQueryReturnsRows(t *testing.T) {
	drv := &fakeDriver{rows: []map[string]string{
		{"id": "1", "body": "hello"},
		{"id": "2", "body": "world"},
	}}
	db := openFakeDB(t, drv)
	proxy := NewDBProxy(db, regexp.MustCompile("(?i)^messages$"), 10, 0, []string{"messages"})

	resp, err := proxy.Query(context.Background(), DBQueryRequest{SQL: "SELECT id, body FROM messages"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if resp.Count != 2 {
		t.Fatalf("Count = %d, want 2", resp.Count)
	}
	if len(resp.Columns) != 2 {
		t.Fatalf("Columns = %v, want 2 列", resp.Columns)
	}
	if resp.Rows[0]["id"] != "1" {
		t.Errorf("首行 id = %v, want 1", resp.Rows[0]["id"])
	}
	if drv.lastSQL != "SELECT id, body FROM messages" {
		t.Errorf("执行的 SQL = %q", drv.lastSQL)
	}
}

func TestDBProxyQueryTruncatesByMaxRows(t *testing.T) {
	drv := &fakeDriver{rows: []map[string]string{
		{"id": "1"}, {"id": "2"}, {"id": "3"},
	}}
	db := openFakeDB(t, drv)
	proxy := NewDBProxy(db, regexp.MustCompile("(?i)^messages$"), 2, 0, []string{"messages"})

	resp, err := proxy.Query(context.Background(), DBQueryRequest{SQL: "SELECT id FROM messages"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if resp.Count != 2 {
		t.Fatalf("Count = %d, want 2", resp.Count)
	}
	if !resp.Truncated {
		t.Error("超过 maxRows 时应标记 Truncated")
	}
}

func TestDBProxyQueryTruncatesByBytes(t *testing.T) {
	big := strings.Repeat("x", 8*1024)
	rows := make([]map[string]string, 0, 120)
	for i := 0; i < 120; i++ {
		rows = append(rows, map[string]string{"id": "1", "body": big})
	}
	drv := &fakeDriver{rows: rows}
	db := openFakeDB(t, drv)
	proxy := NewDBProxy(db, regexp.MustCompile("(?i)^messages$"), 500, 0, []string{"messages"})

	resp, err := proxy.Query(context.Background(), DBQueryRequest{SQL: "SELECT id, body FROM messages"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if !resp.Truncated {
		t.Error("超过字节上限时应标记 Truncated")
	}
	if resp.Count*len(big) > DBMaxResultBytes {
		t.Errorf("返回字节数 %d 超过上限 %d", resp.Count*len(big), DBMaxResultBytes)
	}
}

func TestDBProxyQueryTimeout(t *testing.T) {
	drv := &fakeDriver{
		rows:  []map[string]string{{"id": "1"}},
		delay: 200,
	}
	db := openFakeDB(t, drv)
	proxy := NewDBProxy(db, regexp.MustCompile("(?i)^messages$"), 10, 30*time.Millisecond, []string{"messages"})

	_, err := proxy.Query(context.Background(), DBQueryRequest{SQL: "SELECT id FROM messages"})
	if err == nil {
		t.Fatal("查询超过 timeoutMs 后应返回超时错误")
	}
	if !strings.Contains(err.Error(), "timeout") {
		t.Errorf("错误信息应说明超时，got %v", err)
	}
}

func TestDBProxyQueryDeniesUnlistedTable(t *testing.T) {
	drv := &fakeDriver{rows: []map[string]string{{"id": "1"}}}
	db := openFakeDB(t, drv)
	proxy := NewDBProxy(db, regexp.MustCompile("(?i)^messages$"), 10, 0, []string{"messages"})

	if _, err := proxy.Query(context.Background(), DBQueryRequest{SQL: "SELECT id FROM secrets"}); err == nil {
		t.Error("未授权的表应被拒绝")
	}
	if drv.lastSQL != "" {
		t.Error("未授权的查询不应到达数据库")
	}
}

func TestDBProxyQueryDeniesWriteStatement(t *testing.T) {
	drv := &fakeDriver{rows: []map[string]string{{"id": "1"}}}
	db := openFakeDB(t, drv)
	proxy := NewDBProxy(db, regexp.MustCompile("(?i)^messages$"), 10, 0, []string{"messages"})

	if _, err := proxy.Query(context.Background(), DBQueryRequest{SQL: "DELETE FROM messages"}); err == nil {
		t.Error("写语句应被拒绝")
	}
	if drv.lastSQL != "" {
		t.Error("写语句不应到达数据库")
	}
}
