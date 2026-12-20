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

// lookupFakeConfig 控制假驱动返回的结果；默认由各用例显式给出列与行。
type lookupFakeConfig struct {
	columns []string
	rows    [][]sqldriver.Value
	err     error
}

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

// 嵌入 sqldriver.Stmt 继承 Exec 等方法，测试只关心 Query/Close/NumInput。
type lookupFakeStmt struct {
	sqldriver.Stmt
	query string
	cfg   lookupFakeConfig
}

func (s *lookupFakeStmt) Close() error  { return nil }
func (s *lookupFakeStmt) NumInput() int { return -1 }
func (s *lookupFakeStmt) Query(args []sqldriver.Value) (sqldriver.Rows, error) {
	if !strings.Contains(s.query, "LEFT JOIN e2ee_conv_keys") {
		return nil, errors.New("missing legacy join: " + s.query)
	}
	if len(args) < 2 || args[0] != int64(7) || args[1] != int64(9) {
		return nil, fmt.Errorf("unexpected args: %v", args)
	}
	if s.cfg.err != nil {
		return nil, s.cfg.err
	}
	return &lookupFakeRows{columns: s.cfg.columns, rows: s.cfg.rows}, nil
}

type lookupFakeConn struct {
	cfg lookupFakeConfig
}

func (c *lookupFakeConn) Prepare(query string) (sqldriver.Stmt, error) {
	return &lookupFakeStmt{query: query, cfg: c.cfg}, nil
}
func (c *lookupFakeConn) Close() error                 { return nil }
func (c *lookupFakeConn) Begin() (sqldriver.Tx, error) { return nil, errors.New("no tx") }

type lookupFakeDriver struct{}

func (d *lookupFakeDriver) Open(string) (sqldriver.Conn, error) { return &lookupFakeConn{}, nil }

type lookupFakeConnector struct {
	cfg lookupFakeConfig
}

func (c lookupFakeConnector) Connect(context.Context) (sqldriver.Conn, error) {
	return &lookupFakeConn{cfg: c.cfg}, nil
}
func (lookupFakeConnector) Driver() sqldriver.Driver { return &lookupFakeDriver{} }

func newLookupFakeDB(t *testing.T, cfg lookupFakeConfig) *gorm.DB {
	t.Helper()
	sqlDB := sql.OpenDB(lookupFakeConnector{cfg: cfg})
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

func lookupFakeColumns() []string {
	return []string{"role", "e2ee_enabled", "from_public_key", "wrapped_key"}
}

func TestLookupConvKeySingleJoin(t *testing.T) {
	s := NewE2EEStore(newLookupFakeDB(t, lookupFakeConfig{
		columns: lookupFakeColumns(),
		rows: [][]sqldriver.Value{
			{"admin", true, "sender-pub", "wrapped-blob"},
		},
	}))
	got, err := s.LookupConvKey(7, 9)
	if err != nil {
		t.Fatalf("LookupConvKey: %v", err)
	}
	if got == nil || got.Role != "admin" || !got.Enabled || !got.HasLegacy ||
		got.FromPublicKey != "sender-pub" || got.WrappedKey != "wrapped-blob" {
		t.Fatalf("unexpected lookup: %+v", got)
	}
}

func TestLookupConvKeyNotMember(t *testing.T) {
	s := NewE2EEStore(newLookupFakeDB(t, lookupFakeConfig{columns: lookupFakeColumns()}))
	got, err := s.LookupConvKey(7, 9)
	if err != nil {
		t.Fatalf("LookupConvKey: %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil for non-member, got %+v", got)
	}
}

func TestLookupConvKeyEmptyLegacyKey(t *testing.T) {
	cases := []struct {
		name    string
		wrapped sqldriver.Value
	}{
		{name: "wrapped key 为 NULL", wrapped: nil},
		{name: "wrapped key 为空串", wrapped: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := NewE2EEStore(newLookupFakeDB(t, lookupFakeConfig{
				columns: lookupFakeColumns(),
				rows: [][]sqldriver.Value{
					{"member", true, "sender-pub", tc.wrapped},
				},
			}))
			got, err := s.LookupConvKey(7, 9)
			if err != nil {
				t.Fatalf("LookupConvKey: %v", err)
			}
			if got == nil || got.Role != "member" || !got.Enabled {
				t.Fatalf("unexpected lookup: %+v", got)
			}
			if got.HasLegacy || got.FromPublicKey != "" || got.WrappedKey != "" {
				t.Fatalf("empty legacy key should not set legacy fields: %+v", got)
			}
		})
	}
}

func TestLookupConvKeyQueryError(t *testing.T) {
	sentinel := errors.New("query boom")
	s := NewE2EEStore(newLookupFakeDB(t, lookupFakeConfig{err: sentinel}))
	got, err := s.LookupConvKey(7, 9)
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil result on error, got %+v", got)
	}
}
