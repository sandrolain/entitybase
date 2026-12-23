package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/store/storetest"
)

func factory(t *testing.T) *DB {
	t.Helper()
	d, e := Open(context.Background(), filepath.Join(t.TempDir(), "db.sqlite"), Options{ReadPoolSize: 4})
	if e != nil {
		t.Fatal(e)
	}
	return d
}
func TestConformance(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store { return factory(t) })
}
func TestPanicRollback(t *testing.T) {
	d := factory(t)
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic")
			}
		}()
		_ = d.WithTx(context.Background(), func(tx store.Tx) error {
			_ = tx.AppendAudit(context.Background(), store.AuditEntry{ID: "panic", Action: "x"})
			panic("stop")
		})
	}()
	got, e := d.ListAudit(context.Background(), 10)
	if e != nil || len(got) != 0 {
		t.Fatalf("rollback after panic failed: %v %#v", e, got)
	}
}
func TestConcurrentWrites(t *testing.T) {
	d := factory(t)
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	var wg sync.WaitGroup
	errs := make(chan error, 30)
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- d.WithTx(context.Background(), func(tx store.Tx) error {
				return tx.AppendAudit(context.Background(), store.AuditEntry{ID: fmt.Sprint(i), Action: "x"})
			})
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
}

func TestReadOnlyAndPragmasAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db.sqlite")
	d, e := Open(context.Background(), path, Options{Synchronous: "FULL", ReadPoolSize: 3})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = d.reader.Exec("CREATE TABLE forbidden(x)"); e == nil {
		t.Fatal("read pool accepted write")
	}
	connections := []*sql.Conn{}
	for i := 0; i < 3; i++ {
		c, ce := d.reader.Conn(context.Background())
		if ce != nil {
			t.Fatal(ce)
		}
		connections = append(connections, c)
	}
	defer func() {
		for _, c := range connections {
			if ce := c.Close(); ce != nil {
				t.Error(ce)
			}
		}
	}()
	for _, db := range []*sql.DB{d.writer} {
		var fk int
		if e = db.QueryRow("PRAGMA foreign_keys").Scan(&fk); e != nil {
			t.Fatal(e)
		}
		if fk != 1 {
			t.Fatalf("foreign_keys=%d", fk)
		}
		var syncMode string
		if e = db.QueryRow("PRAGMA synchronous").Scan(&syncMode); e != nil {
			t.Fatal(e)
		}
		if syncMode != "2" {
			t.Fatalf("synchronous=%s", syncMode)
		}
	}
	for _, c := range connections {
		var fk, busy int
		var journal string
		var syncMode int
		if e = c.QueryRowContext(context.Background(), "PRAGMA foreign_keys").Scan(&fk); e != nil {
			t.Fatal(e)
		}
		if e = c.QueryRowContext(context.Background(), "PRAGMA busy_timeout").Scan(&busy); e != nil {
			t.Fatal(e)
		}
		if e = c.QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&journal); e != nil {
			t.Fatal(e)
		}
		if e = c.QueryRowContext(context.Background(), "PRAGMA synchronous").Scan(&syncMode); e != nil {
			t.Fatal(e)
		}
		if fk != 1 || busy != 5000 || journal != "wal" || syncMode != 2 {
			t.Fatalf("reader pragma mismatch: fk=%d busy=%d journal=%s sync=%d", fk, busy, journal, syncMode)
		}
	}
	if e = d.Close(); e != nil {
		t.Fatal(e)
	}
	d, e = Open(context.Background(), path, Options{Synchronous: "FULL", ReadPoolSize: 3})
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	var n int
	if e = d.reader.QueryRow("SELECT count(*) FROM schema_migrations").Scan(&n); e != nil {
		t.Fatal(e)
	}
	if n != 1 {
		t.Fatalf("migration count=%d", n)
	}
}

func TestRelativeAndEscapedPaths(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, path := range []string{"relative/db.sqlite", filepath.Join(t.TempDir(), "a b?c#d.sqlite")} {
		d, e := Open(context.Background(), path, Options{})
		if e != nil {
			t.Fatalf("Open(%q): %v", path, e)
		}
		if e = d.Ping(context.Background()); e != nil {
			t.Fatal(e)
		}
		if e = d.Close(); e != nil {
			t.Fatal(e)
		}
	}
}

func TestErrorMappings(t *testing.T) {
	d := factory(t)
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx := context.Background()
	if _, e := d.writer.ExecContext(ctx, "CREATE TABLE parent(id INTEGER PRIMARY KEY); CREATE TABLE child(id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES parent(id)); CREATE TABLE unique_values(value TEXT UNIQUE); INSERT INTO unique_values VALUES('x')"); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		name, query string
		args        []any
		want        error
	}{{"unique", "INSERT INTO unique_values VALUES(?)", []any{"x"}, store.ErrConflict}, {"foreign key", "INSERT INTO child(parent_id) VALUES(?)", []any{8}, store.ErrReferenced}} {
		_, e := d.writer.ExecContext(ctx, tc.query, tc.args...)
		if !errors.Is(mapError(e), tc.want) {
			t.Fatalf("%s mapping: %v", tc.name, e)
		}
	}
	if got := mapError(errors.New("constraint failed: check")); errors.Is(got, store.ErrConflict) {
		t.Fatalf("unrelated constraint mapped: %v", got)
	}
	path := filepath.Join(t.TempDir(), "busy.sqlite")
	first, e := Open(ctx, path, Options{BusyTimeout: time.Millisecond})
	if e != nil {
		t.Fatal(e)
	}
	second, e := Open(ctx, path, Options{BusyTimeout: time.Millisecond})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = first.writer.ExecContext(ctx, "BEGIN IMMEDIATE"); e != nil {
		t.Fatal(e)
	}
	e = second.WithTx(ctx, func(store.Tx) error { return nil })
	if !errors.Is(e, store.ErrConflict) {
		t.Fatalf("busy mapping: %v", e)
	}
	if _, e = first.writer.ExecContext(ctx, "ROLLBACK"); e != nil {
		t.Fatal(e)
	}
	if e = first.Close(); e != nil {
		t.Fatal(e)
	}
	if e = second.Close(); e != nil {
		t.Fatal(e)
	}
}
