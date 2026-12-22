package main

import (
	"context"
	"database/sql"
	"os"
	"testing"
)

// The Explorer's tests against real servers. They run only where one is named:
//
//	DEX_TEST_MYSQL='root@tcp(127.0.0.1:53306)/'  DEX_TEST_PG='postgres://postgres@127.0.0.1:55432/%s'  DEX_TEST_VALKEY=127.0.0.1:56379
//
// dexLive returns an app whose dexOpen reaches that server, and a target for it.
func dexLive(t *testing.T, engine string) (*App, dexTarget) {
	t.Helper()
	env := map[string]string{dexMySQL: "DEX_TEST_MYSQL", dexPostgres: "DEX_TEST_PG", dexValkey: "DEX_TEST_VALKEY"}[engine]
	dsn := os.Getenv(env)
	if dsn == "" {
		t.Skipf("%s is not set", env)
	}
	old := dexOpenStub
	dexOpenStub = func(ctx context.Context, tg dexTarget) (dexAdapter, error) {
		caps := dexCapsFor(tg.Conn.Engine, false)
		switch tg.Conn.Engine {
		case dexMySQL:
			db, err := sql.Open("mysql", dsn+"?parseTime=true&sql_mode=%27%27")
			if err != nil {
				return nil, err
			}
			db.SetMaxOpenConns(4)
			return &dexMySQLAdapter{db: db, caps: caps}, nil
		case dexPostgres:
			return &dexPGAdapter{t: &dexPGNet{dsn: func(d string) string { return sprintfDSN(dsn, d) }}, defaultDB: "postgres", caps: caps}, nil
		default:
			return &dexValkeyAdapter{addr: dsn, caps: caps}, nil
		}
	}
	t.Cleanup(func() { dexOpenStub = old })
	return newTestApp(t), dexTarget{Conn: dexConnection{ID: "1~n~x", Engine: engine, Transport: "network", Kind: engine}}
}

func sprintfDSN(dsn, database string) string {
	out := ""
	for i := 0; i < len(dsn); i++ {
		if dsn[i] == '%' && i+1 < len(dsn) && dsn[i+1] == 's' {
			out += database
			i++
			continue
		}
		out += string(dsn[i])
	}
	return out
}

func dexLiveSession(t *testing.T, a *App, tg dexTarget, db string) *dexSession {
	t.Helper()
	s, err := a.dexSessionOpen(context.Background(), tg, db, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.end("the test ended") })
	return s
}
