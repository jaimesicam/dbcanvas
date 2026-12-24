package mysqlx

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"perfsim/internal/core"
)

// fakeServer answers every statement with no rows. As a proxy it behaves as
// ProxySQL does after a SET it does not track: the connection is locked to the
// writers' hostgroup, and a read on it is refused.
type fakeServer struct {
	proxy bool
	mu    sync.Mutex
	sets  int
}

type fakeConn struct {
	s      *fakeServer
	locked bool
}

type noRows struct{}

func (noRows) Columns() []string         { return []string{"a"} }
func (noRows) Close() error              { return nil }
func (noRows) Next([]driver.Value) error { return io.EOF }

func (s *fakeServer) Connect(context.Context) (driver.Conn, error) { return &fakeConn{s: s}, nil }
func (s *fakeServer) Driver() driver.Driver                        { return nil }

func (c *fakeConn) Prepare(string) (driver.Stmt, error) { return nil, fmt.Errorf("not used") }
func (c *fakeConn) Begin() (driver.Tx, error)           { return nil, fmt.Errorf("not used") }
func (c *fakeConn) Close() error                        { return nil }

func (c *fakeConn) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	if strings.HasPrefix(q, "SET SESSION") {
		c.s.mu.Lock()
		c.s.sets++
		c.s.mu.Unlock()
		c.locked = true
	}
	return driver.RowsAffected(0), nil
}

func (c *fakeConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	if c.s.proxy && c.locked {
		return nil, &mysql.MySQLError{Number: 9006, Message: "connection is locked to hostgroup 10 but trying to reach hostgroup 11"}
	}
	return noRows{}, nil
}

// TestSessionSettingsStayOffTheWorkload: what the sim sets for a session of its
// own neither reaches the proxy the workload goes through nor stays on a pooled
// connection.
func TestSessionSettingsStayOffTheWorkload(t *testing.T) {
	for _, known := range []bool{true, false} { // whether the writer is one of the members
		proxy, member := &fakeServer{proxy: true}, &fakeServer{}
		e := &Engine{mdb: map[string]*sql.DB{"db-01": sql.OpenDB(member)}}
		if known {
			e.writerID = "db-01"
		}
		w := sql.OpenDB(proxy)
		w.SetMaxOpenConns(1) // the next read gets the connection just used
		e.writer.Store(w)
		ctx := context.Background()
		read := func(after string) {
			t.Helper()
			if err := e.Exec(ctx, core.Op{Kind: core.OpPoint, Key: 1}); err != nil {
				t.Fatalf("writer known %v: a read after %s: %v", known, after, err)
			}
		}
		if _, err := e.Datasets(ctx); err != nil {
			t.Fatalf("writer known %v: datasets: %v", known, err)
		}
		read("listing the prepared tables")
		run, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		core.NewJob(run, core.Params{"mode": "disk"}, func(ctx context.Context, j *core.Job) { e.runTempTables(ctx, j) })
		<-run.Done()
		cancel()
		time.Sleep(50 * time.Millisecond)
		read("the temporary tables dial")
		if known && (proxy.sets != 0 || member.sets == 0) {
			t.Fatalf("SET SESSION: %d through the proxy, %d on the member", proxy.sets, member.sets)
		}
	}
}
