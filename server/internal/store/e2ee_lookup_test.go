package store

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type lookupFakeRows struct {
	columns []string
	rows    [][]sqldriver.Value
	idx     int
}

func (r *lookupFakeRows) Columns() []string { return r.columns }
func (r *lookupFakeRows) Close() error      { return nil }
func (r *lookupFakeRows) Next(dest []sqldriver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

type lookupFakeStmt struct {
	query string
}

func (s *lookupFakeStmt) Close() error  { return nil }
func (s *lookupFakeStmt) NumInput() int { return -1 }
func (s *lookupFakeStmt) Exec([]sqldriver.Value) (sqldriver.Result, error) {
	return nil, errors.New("read only")
}
func (s *lookupFakeStmt) Query(args []sqldriver.Value) (sqldriver.Rows, error) {
	if !strings.Contains(s.query, "LEFT JOIN e2ee_conv_keys") {
		return nil, errors.New("missing legacy join: " + s.query)
	}
	if len(args) < 2 || args[0] != int64(7) || args[1] != int64(9) {
		return nil, fmt.Errorf("unexpected args: %v", args)
	}
	return &lookupFakeRows{
		columns: []string{"role", "e2ee_enabled", "from_public_key", "wrapped_key"},
		rows: [][]sqldriver.Value{
			{"admin", true, "sender-pub", "wrapped-blob"},
		},
	}, nil
}

type lookupFakeConn struct{}

func (c *lookupFakeConn) Prepare(query string) (sqldriver.Stmt, error) {
	return &lookupFakeStmt{query: query}, nil
}
func (c *lookupFakeConn) Close() error                 { return nil }
func (c *lookupFakeConn) Begin() (sqldriver.Tx, error) { return nil, errors.New("no tx") }

type lookupFakeDriver struct{}

func (d *lookupFakeDriver) Open(string) (sqldriver.Conn, error) { return &lookupFakeConn{}, nil }

func newLookupFakeDB(t *testing.T) *gorm.DB {
	t.Helper()
	sqlDB := sql.OpenDB(lookupFakeConnector{})
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: sqlDB, SkipInitializeWithVersion: true}), &gorm.Config{
		DisableAutomaticPing: true,
		Logger:               logger.Discard,
	})
	if err != nil {
		t.Fatalf("open fake db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return db
}

type lookupFakeConnector struct{}

func (lookupFakeConnector) Connect(context.Context) (sqldriver.Conn, error) {
	return &lookupFakeConn{}, nil
}
func (lookupFakeConnector) Driver() sqldriver.Driver { return &lookupFakeDriver{} }

func TestLookupConvKeySingleJoin(t *testing.T) {
	s := NewE2EEStore(newLookupFakeDB(t))
	got, err := s.LookupConvKey(7, 9)
	if err != nil {
		t.Fatalf("LookupConvKey: %v", err)
	}
	if got == nil || got.Role != "admin" || !got.Enabled || !got.HasLegacy ||
		got.FromPublicKey != "sender-pub" || got.WrappedKey != "wrapped-blob" {
		t.Fatalf("unexpected lookup: %+v", got)
	}
}
