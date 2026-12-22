package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The lines PXC 8.0 and 5.7 write with wsrep_log_conflicts on, in the order they come in, around a
// transaction ended by an arriving write. The formats are those of the server's own sources
// (WSREP_LOG_CONFLICT, wsrep_kill_victim) and of Galera's certification.cpp.
const dexCertBFLog = `2026-12-22T10:11:11.900000Z 12 [Note] [MY-010000] [Server] an ordinary line
2026-12-22T10:11:12.100001Z 2 [Note] [MY-000000] [InnoDB] *** Priority TRANSACTION:
TRANSACTION 421, ACTIVE 0 sec starting index read
mysql tables in use 1, locked 1
1 lock struct(s), heap size 1128, 0 row lock(s)
MySQL thread id 2, OS thread handle 1, query id 90 Applying batch of row changes (update)
2026-12-22T10:11:12.100009Z 2 [Note] [MY-000000] [InnoDB] *** Victim TRANSACTION:
TRANSACTION 420, ACTIVE 3 sec
2 lock struct(s), heap size 1128, 1 row lock(s), undo log entries 1
MySQL thread id 41, OS thread handle 2, query id 88 172.20.0.1 app
2026-12-22T10:11:12.100012Z 2 [Note] [MY-000000] [InnoDB] *** WAITING FOR THIS LOCK TO BE GRANTED:
RECORD LOCKS space id 5 page no 4 n bits 72 index PRIMARY of table ` + "`shop`.`orders`" + ` trx id 420 lock_mode X locks rec but not gap
2026-12-22T10:11:12.100020Z 2 [Note] [MY-000000] [WSREP] cluster conflict due to high priority abort for threads:
2026-12-22T10:11:12.100021Z 2 [Note] [MY-000000] [WSREP] Winning thread:
   THD: 2, mode: high priority, state: exec, conflict: executing, seqno: 118
   SQL: (null)
2026-12-22T10:11:12.100022Z 2 [Note] [MY-000000] [WSREP] Victim thread:
   THD: 41, mode: local, state: idle, conflict: executing, seqno: -1
   SQL: UPDATE orders SET v = 2 WHERE id = 1
2026-12-22T10:11:12.100023Z 2 [Note] [MY-000000] [WSREP] context: /sql/wsrep.cc:120
`

const dexCertCommitLog = `2026-12-22T10:12:00.000001Z 0 [Note] [MY-000000] [Galera] EXCLUSIVE-EXCLUSIVE trx conflict for key (3,FLAT8)a1b2c3d4: source: 11111111-aaaa-11f0-8000-000000000001 version: 5 local: 1 flags: 1 conn_id: 55 trx_id: 700 tstamp: 1; state: CERTIFYING seqnos (l: 30, g: 131, s: 129, d: 129) <--X--> source: 22222222-bbbb-11f0-8000-000000000002 version: 5 local: 0 flags: 1 conn_id: 19 trx_id: 650 tstamp: 2; state: COMMITTED seqnos (l: 29, g: 130, s: 128, d: 128)
2026-12-22T10:12:00.000020Z 55 [Note] [MY-000000] [WSREP] cluster conflict due to certification failure for threads:
2026-12-22T10:12:00.000021Z 55 [Note] [MY-000000] [WSREP] Victim thread:
   THD: 55, mode: local, state: exec, conflict: must abort, seqno: 131
   SQL: COMMIT
`

// What PXC 8.0.46 wrote for a transaction that lost at its commit (a lab, 2026-12-22): the provider's
// line, then the same conflict twice, with no lock and no table.
const dexCertRealLog = `TRANSACTION 5068, ACTIVE 0 sec
, undo log entries 1
MySQL thread id 1063, OS thread handle 281472226459328, query id 14813 pxc-2 10.112.0.7 admin wsrep: replicating and certifying write set
COMMIT
/* dbcanvas-dex-edc2fcc1cceb62db */
2026-12-22T18:25:18.240476Z 1063 [Note] [MY-000000] [Galera] UP-UP trx conflict for key (2,FLAT8)e6b50585 ca2763a7: source: 245a4b39-fe1d-11f1-91be-5a8fb1993d3a version: 6 local: 1 flags: 65 conn_id: 1063 trx_id: 14807 tstamp: 66041434807988; state:  seqnos (l: 198, g: 159, s: 157, d: 157) WS pa_range: 65535; state history: REPLICATING:0->CERTIFYING:3656 <---> source: 21bf416f-fe1d-11f1-a319-1ebad3b08ac0 version: 6 local: 0 flags: 65 conn_id: 1263 trx_id: 16803 tstamp: 66041434610780; state:  seqnos (l: 197, g: 158, s: 157, d: 157) WS pa_range: 1; state history: REPLICATING:0->CERTIFYING:3656->APPLYING:600
2026-12-22T18:25:18.240486Z 1 [Note] [MY-000000] [WSREP] --------- CONFLICT DETECTED --------
2026-12-22T18:25:18.240499Z 1 [Note] [MY-000000] [WSREP] cluster conflict due to high priority abort for threads:
2026-12-22T18:25:18.240502Z 1 [Note] [MY-000000] [WSREP] Winning thread: 
   THD: 1, mode: high priority, state: exec, conflict: executing, seqno: 158
   SQL: (null)
2026-12-22T18:25:18.240504Z 1 [Note] [MY-000000] [WSREP] Victim thread: 
   THD: 1063, mode: local, state: exec, conflict: cert_failed, seqno: 159
   SQL: COMMIT
/* dbcanvas-dex-edc2fcc1cceb62db */
2026-12-22T18:25:18.240510Z 1 [Note] [MY-000000] [WSREP] cluster conflict due to high priority abort for threads:
2026-12-22T18:25:18.240511Z 1 [Note] [MY-000000] [WSREP] Victim thread: 
   THD: 1063, mode: local, state: exec, conflict: must_abort, seqno: 159
   SQL: COMMIT
`

func TestDexCertRealPXC(t *testing.T) {
	c := dexCertPick(dexCertParse(dexCertRealLog), "1063", time.Date(2026, 12, 22, 18, 25, 0, 0, time.UTC))
	if c == nil || !c.AtCommit || c.SQL != "COMMIT" || c.WriterID != "1263" || !strings.HasPrefix(c.Writer, "21bf416f") {
		t.Errorf("%+v", c)
	}
}

func TestDexCertParse(t *testing.T) {
	all := dexCertParse(dexCertBFLog + dexCertCommitLog)
	if len(all) != 2 {
		t.Fatalf("%+v", all)
	}
	a, b := all[0], all[1]
	if a.AtCommit || a.Victim != "41" || a.Table != "shop.orders" || a.Index != "PRIMARY" || !strings.HasPrefix(a.SQL, "UPDATE orders") || a.At.Format("15:04:05") != "10:11:12" {
		t.Errorf("%+v", a)
	}
	if !b.AtCommit || b.Victim != "55" || b.SQL != "COMMIT" || b.WriterID != "19" || !strings.HasPrefix(b.Writer, "22222222") {
		t.Errorf("%+v", b)
	}
	t0 := a.At.Add(-time.Minute)
	if c := dexCertPick(all, "41", t0); c == nil || c.Victim != "41" {
		t.Errorf("%+v", c)
	}
	if c := dexCertPick(all, "99", t0); c != nil {
		t.Errorf("another session's conflict: %+v", c)
	}
	if c := dexCertPick(all, "41", b.At); c != nil {
		t.Errorf("an old conflict: %+v", c)
	}
	// Another member has the provider's line alone.
	other := dexCertParse(strings.SplitN(dexCertCommitLog, "\n", 2)[0])
	if len(other) != 1 || other[0].Victim != "55" || other[0].Writer == "" {
		t.Errorf("%+v", other)
	}
	// 5.7 writes a one-digit hour with a space, and no error code.
	old := dexCertParse("2026-12-22  9:01:02 41 [Note] WSREP: cluster conflict due to high priority abort for threads:")
	if len(old) != 1 || old[0].At.Format("15:04") != "09:01" {
		t.Errorf("%+v", old)
	}
}

// testdata/dexout/binlog.txt is mysqlbinlog's own output (8.0.46): two transactions, the first with
// its statements kept.
func TestDexBinParse(t *testing.T) {
	b, err := os.ReadFile("testdata/dexout/binlog.txt")
	if err != nil {
		t.Fatal(err)
	}
	all := dexBinParse(strings.Replace(string(b), "server id 1 ", "server id 7 ", -1))
	if len(all) != 2 {
		t.Fatalf("%d transactions: %+v", len(all), all)
	}
	x := all[0]
	if x.Server != 7 || strings.Join(x.Tables, ",") != "shop.orders" || strings.Join(x.Verbs, ",") != "UPDATE,DELETE" || x.Rows != 2 ||
		x.Text != "update orders set v=9 where id=1\ndelete from orders where id=2" || x.At.Unix() != 1797961433 {
		t.Errorf("%+v", x)
	}
	if all[1].Text != "" || all[1].Rows != 1 {
		t.Errorf("%+v", all[1])
	}
	at := x.At
	if p := dexBinPick(all, 1, "shop.orders", at); p != &all[1] {
		t.Errorf("not the last one: %+v", p)
	}
	if dexBinPick(all, 7, "shop.orders", at) != nil || dexBinPick(all, 1, "shop.other", at) != nil || dexBinPick(all, 1, "shop.orders", at.Add(time.Minute)) != nil {
		t.Error("its own write, another table, or one long before")
	}
}

func TestDexCertSay(t *testing.T) {
	all := dexCertParse(dexCertBFLog + dexCertCommitLog)
	members := []dexCertMember{{label: "pxc-2", node: "n2", serverID: 7}}
	say := func(self dexCertMember, c *dexCertConflict, writer string, x *dexBinTrx) string {
		h := &dexErrorHelp{}
		dexCertSay(h, self, members, c, writer, "shop.orders", x)
		return strings.Join(h.Points, "\n")
	}
	self := dexCertMember{label: "pxc-1", logging: true}
	got := say(self, &all[1], "pxc-2", nil)
	for _, w := range []string{"At 10:12:00 UTC on pxc-1", "failed at its commit", "came from pxc-2, connection 19 there"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in %s", w, got)
		}
	}
	got = say(self, &all[0], "", &dexBinTrx{Server: 7, At: all[0].At, Verbs: []string{"UPDATE"}, Rows: 1})
	for _, w := range []string{"index PRIMARY", "The last write to shop.orders from another member before that: pxc-2", "UPDATE of 1 row"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in %s", w, got)
		}
	}
	if got = say(self, &all[0], "", nil); !strings.Contains(got, "cert.log_conflicts") {
		t.Error(got)
	}
	if got = say(dexCertMember{label: "pxc-1"}, nil, "", nil); !strings.Contains(got, "SET GLOBAL wsrep_log_conflicts = ON") {
		t.Error(got)
	}
}

func TestDexOutFigures(t *testing.T) {
	figs, points := dexOutDiskFigures("disk / 100 99 1 99%\ninodes / 1000 5\ndisk /tmp 2097152 0 2097152 0%\ninodes /tmp 1000 999\nnoise\n")
	if len(figs) != 3 || figs[0].Value != "1.0 KiB of 100.0 KiB, 99% used" || len(points) != 2 || figs[2].Value != "2.0 GiB of 2.0 GiB, 0% used" {
		t.Errorf("%+v %v", figs, points)
	}
	figs, points = dexOutMemFigures("limit 1073741824\nused 1060000000\nkilled 2\ntotal 8589934592\navailable 4294967296\nserver 943718400\n")
	if len(figs) != 5 || figs[1].Value != "1.0 GiB" || len(points) != 2 || !strings.Contains(points[1], "2 processes") {
		t.Errorf("%+v %v", figs, points)
	}
	for _, none := range []string{"limit max", "limit 9223372036854771712", "limit "} {
		if figs, _ = dexOutMemFigures(none + "\ntotal 8589934592\n"); len(figs) == 0 || figs[0].Value != "none" {
			t.Errorf("%q: %+v", none, figs)
		}
	}
}

// The scripts themselves, on this machine.
func TestDexOutScripts(t *testing.T) {
	e := &localEngine{rep: strings.NewReplacer()}
	res, err := e.Exec(context.Background(), "", []string{"sh", "-c", dexOutDiskScript}, []string{"DIR=/", "TMPD=/tmp"})
	if figs, _ := dexOutDiskFigures(res.Stdout); err != nil || res.Code != 0 || len(figs) == 0 || !strings.HasPrefix(figs[0].Label, "Free on /") {
		t.Errorf("%v %+v", err, res)
	}
	if _, err := os.Stat("/proc/meminfo"); err != nil {
		t.Skip("the memory script reads /proc, which every node has and this machine has not")
	}
	res, err = e.Exec(context.Background(), "", []string{"sh", "-c", dexOutMemScript}, nil)
	if figs, _ := dexOutMemFigures(res.Stdout); err != nil || res.Code != 0 || len(figs) < 2 {
		t.Errorf("%v %+v", err, res)
	}
}

func TestDexOutShape(t *testing.T) {
	for _, c := range [][3]string{
		{dexMySQL, "SELECT * FROM orders WHERE id = 5 AND s IN (1, 2,3) LIMIT 10 /* dbcanvas-dex-ab */", "SELECT * FROM `orders` WHERE `id` = ? AND `s` IN (...) LIMIT ?"},
		{dexMySQL, "INSERT INTO t (a, b) VALUES (1, 'x'), (2, 'y')", "INSERT INTO `t` ( `a` , `b` ) VALUES (...) /* , ... */"},
		{dexMySQL, "select a from t where b in (1,2) and c='z'", "select a from t where b in(?+) and c=?"},
		{dexPostgres, `SELECT "a" FROM t WHERE b = 'x' AND c > 4`, `SELECT "a" FROM t WHERE b = $1 AND c > $2`},
	} {
		if a, b := dexOutShape(c[0], c[1]), dexOutShape(c[0], c[2]); a != b {
			t.Errorf("%s\n%s", a, b)
		}
	}
	if dexOutShape(dexMySQL, "SELECT a FROM t") == dexOutShape(dexMySQL, "SELECT b FROM t") {
		t.Error("two statements look alike")
	}
}

func TestDexOutQANPath(t *testing.T) {
	now := int64(1_800_000_000_000)
	p := dexOutQANPath("pxc 1", "ABC", now-60_000, now)
	for _, w := range []string{"var-service_name=pxc+1", "filter_by=ABC", "to=now", "from=1799999040000"} {
		if !strings.Contains(p, w) {
			t.Errorf("missing %q in %s", w, p)
		}
	}
	if p = dexOutQANPath("s", "", now-3_600_000, now); strings.Contains(p, "filter_by") || strings.Contains(p, "to=now") {
		t.Error(p)
	}
}

func TestDexOutPMMOf(t *testing.T) {
	doc := designDoc{Nodes: []designNode{{ID: "a", Label: "ps-1", PMMNodeID: "pmm"}, {ID: "b", Label: "pxc-1", FrameID: "f"}, {ID: "c", Label: "aio"}},
		Frames: []designFrame{{ID: "f", PMMNodeID: "pmm2"}}}
	for _, c := range [][3]string{{"a", "pmm", "ps-1"}, {"b", "pmm2", "pxc-1"}, {"c#pg17-1", "", "aio-pg17-1"}} {
		node, _ := aioSplitTarget(c[0])
		if p, s := dexOutPMMOf(doc, dexOutNode{NodeID: c[0], node: node}); p != c[1] || s != c[2] {
			t.Errorf("%v: %q %q", c, p, s)
		}
	}
}

func TestDexOutTaps(t *testing.T) {
	doc := designDoc{Nodes: []designNode{{ID: "p1", Label: "pxc-1", Type: "pxc", FrameID: "f"}, {ID: "p2", Label: "pxc-2", Type: "pxc", FrameID: "f"}, {ID: "ha", Label: "ha", Type: "haproxy"}, {ID: "in", Label: "intranet", Type: "intranet"}},
		Frames: []designFrame{{ID: "f", Label: "pxc", Type: "pxc"}}, Edges: []designEdge{{From: edgeEnd{Node: "ha"}, To: edgeEnd{Node: "f"}}}}
	addr := map[string]string{"p1": "10.0.0.1", "p2": "10.0.0.2", "ha": "10.0.0.9", "in": "10.0.0.8"}
	tg := func(id, node, kind string, port int) dexTarget {
		return dexTarget{Stack: Stack{ID: 1}, DialNodeID: node, Port: port, Conn: dexConnection{ID: id, Kind: kind, Engine: dexMySQL, Label: "x"}}
	}
	taps, _, err := dexOutTaps(tg("1~n~p1", "p1", "pxc", 3306), doc, "", 54321, addr)
	if err != nil || len(taps) != 1 || taps[0].Filter != "port 3306 and port 54321" || taps[0].Role != pktPathServer {
		t.Fatalf("%v %+v", err, taps)
	}
	if _, _, ok := haproxyBackend(doc, "ha"); ok {
		taps, _, err = dexOutTaps(tg("1~hap~ha~read", "ha", "haproxy-read", 5001), doc, "p2", 40000, addr)
		if err != nil || len(taps) != 2 || taps[0].Role != pktPathProxy || !strings.Contains(taps[0].Filter, "port 5001") || !strings.Contains(taps[0].Filter, "10.0.0.2") || strings.Contains(taps[0].Filter, "10.0.0.1") ||
			taps[1].NodeID != "p2" || taps[1].Filter != "port 3306 and port 40000" {
			t.Errorf("%v %+v", err, taps)
		}
	} else {
		t.Error("the test's design has no HAProxy backend")
	}
	taps, _, err = dexOutTaps(tg("1~rtr~f~rw", "p1", "router-rw", 6446), doc, "p2", 40001, addr)
	if err != nil || len(taps) != 2 || taps[0].Role != pktPathProxy || taps[1].NodeID != "p2" {
		t.Errorf("%v %+v", err, taps)
	}
	taps, _, err = dexOutTaps(tg("1~aio~n9~ps84-1", "n9", "mysql", 3310), doc, "", 0, addr)
	if err != nil || len(taps) != 1 || taps[0].NodeID != "n9#ps84-1" || taps[0].Filter != "port 3310" {
		t.Errorf("%v %+v", err, taps)
	}
	for _, x := range taps {
		if err := pktValidatePathFilter(x.Filter); err != nil {
			t.Error(err)
		}
	}
	if got := dexOutLoses("open", []dexSessChange{{Kind: "temp"}, {Kind: "temp"}, {Kind: "set"}}); got != "its open transaction, which is rolled back, 2 temporary tables" {
		t.Error(got)
	}
}

// A Valkey command and a MongoDB operation carry no tag.
func TestDexOutSays(t *testing.T) {
	d := &pktDecoded{Packets: []pktPacket{{No: 1, Query: "CLIENT SETNAME"}, {No: 2, Query: "GET foo", Command: "GET"}, {No: 3, Query: "admin.$cmd", Command: "hello"}, {No: 4, Query: "shop.orders", Command: "find"}}}
	m := &pktModel{}
	for i := 1; i <= 4; i++ {
		m.Exchanges = append(m.Exchanges, &pktExchange{Kind: "command", Frames: []int{i}, Chain: i * 10, Start: 100})
	}
	if c, f, note := dexOutFind(m, d, dexValkey, "t", "get foo", 100); c != 20 || f != 2 || note != "" {
		t.Error(c, f, note)
	}
	if c, f, note := dexOutFind(m, d, dexMongoDB, "t", "db.orders.find({}).limit(3)", 100); c != 40 || f != 4 || note != "" {
		t.Error(c, f, note)
	}
}

func TestDexOutFind(t *testing.T) {
	d := &pktDecoded{Packets: []pktPacket{{No: 1, Query: "SELECT 1"}, {No: 2, Query: "UPDATE t SET a=1\n/* dbcanvas-dex-abc */"}}}
	m := &pktModel{Exchanges: []*pktExchange{{Kind: "connection", Frames: []int{1, 2}, Chain: 9}, {Kind: "command", Frames: []int{1}, Chain: 3, Start: 100, DurMS: 5}, {Kind: "command", Frames: []int{2}, Chain: 4, Start: 101, DurMS: 1}}}
	if c, f, note := dexOutFind(m, d, dexMySQL, "dbcanvas-dex-abc", "", 100); c != 4 || f != 2 || note != "" {
		t.Error(c, f, note)
	}
	if c, f, note := dexOutFind(m, d, dexMySQL, "dbcanvas-dex-zzz", "", 100); c != 3 || f != 1 || note == "" {
		t.Error(c, f, note)
	}
	if c, _, note := dexOutFind(&pktModel{}, &pktDecoded{}, dexMySQL, "x", "", 0); c != -1 || !strings.Contains(note, "Nothing was recorded") {
		t.Error(c, note)
	}
}

// ---- the local servers ----

func TestDexOutSeenLive(t *testing.T) {
	for _, engine := range []string{dexMySQL, dexPostgres, dexValkey} {
		t.Run(engine, func(t *testing.T) {
			a, tg := dexLive(t, engine)
			s := dexLiveSession(t, a, tg, "")
			ctx := context.Background()
			side, err := a.dexOpen(ctx, tg)
			if err != nil {
				t.Fatal(err)
			}
			defer side.Close()
			port, enc := dexOutSeen(ctx, side, s.serverID)
			if port < 1024 || engine != dexValkey && enc == nil {
				t.Errorf("port %d encrypted %v", port, enc)
			}
		})
	}
}

func TestDexOutServerIDLive(t *testing.T) {
	ctx := context.Background()
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			a, tg := dexLive(t, engine)
			tbl, db := "outbound_id", ""
			if engine == dexPostgres { // the extension goes in a database of the test's own
				own := dexLiveSession(t, a, tg, "")
				own.ad.Query(ctx, dexQueryRequest{SQL: "DROP DATABASE IF EXISTS outbound_t"})
				if res, err := own.ad.Query(ctx, dexQueryRequest{SQL: "CREATE DATABASE outbound_t"}); err != nil || res.Error != nil {
					t.Fatal(err, res.Error)
				}
				t.Cleanup(func() { own.ad.Query(ctx, dexQueryRequest{SQL: "DROP DATABASE outbound_t WITH (FORCE)"}) })
				db = "outbound_t"
			}
			s := dexLiveSession(t, a, tg, db)
			run := func(sql string) dexResult {
				return a.dexSessionQuery(ctx, s, dexQueryRequest{SQL: sql, Database: s.DB, Limit: 10})
			}
			if engine == dexMySQL {
				run("CREATE DATABASE IF NOT EXISTS outbound_t")
				run("USE outbound_t")
				db = "outbound_t"
				defer run("DROP DATABASE outbound_t")
			}
			run("CREATE TABLE " + tbl + " (id int, v varchar(9))")
			defer run("DROP TABLE " + tbl)
			if engine == dexPostgres {
				if res := run("CREATE EXTENSION pg_stat_statements"); res.Error != nil {
					t.Skip(res.Error)
				}
			}
			stmt := "SELECT v FROM " + tbl + " WHERE id = 41 AND v IN ('a', 'b')"
			if res := run(stmt); res.Error != nil {
				t.Fatal(res.Error)
			}
			ad, _ := a.dexOpen(ctx, tg)
			defer ad.Close()
			r, err := dexReaderOn(ctx, ad, db)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			id := dexOutServerID(ctx, r, engine, db, stmt)
			if id == "" {
				t.Fatal("no id")
			}
			if engine == dexMySQL {
				if d := r.val(ctx, "SELECT DIGEST FROM performance_schema.events_statements_summary_by_digest WHERE DIGEST_TEXT LIKE '%outbound_id%' AND DIGEST_TEXT LIKE 'SELECT `v`%'"); d != id {
					t.Errorf("%s is not the server's %s", id, d)
				}
				set, _ := r.read(ctx, "SELECT DIGEST, DIGEST_TEXT FROM performance_schema.events_statements_summary_by_digest WHERE SCHEMA_NAME = 'outbound_t'")
				if m := dexOutMatch(engine, stmt, set.Rows); m != id {
					t.Errorf("by its text: %q", m)
				}
			}
		})
	}
}

// D12: a card's account is looked up among those DBCanvas holds, and only its name travels.
func TestQueryRunCardAccount(t *testing.T) {
	a := newTestApp(t)
	st, err := a.store.CreateStack("s", "2h", nil, []byte(`{"nodes":[{"id":"n1","type":"mysql","label":"ps-1"}],"frames":[],"edges":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	sec := json.RawMessage(`{"rootUser":"root","rootPassword":"r","adminUser":"admin","adminPassword":"p1","appUser":"app","appPassword":"sekret2"}`)
	if err := a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "n1", State: DeployRunning, ContainerID: "c", Secrets: sec}); err != nil {
		t.Fatal(err)
	}
	card := qrCardSpec{ID: "a", StackID: st.ID, NodeID: "n1", SQL: "SELECT 1", Threads: 1, TimeLimitS: 1, Account: "app"}
	run, problems := a.qrNewRun(qrScenario{Name: "x", Cards: []qrCardSpec{card}})
	if problems.blocking() {
		t.Fatal(problems)
	}
	got := run.cards[0].target
	if got.user != "admin" || got.as != "app" || got.asPass != "sekret2" {
		t.Errorf("the run's own account %q, the card's %q", got.user, got.as)
	}
	view, _ := json.Marshal(run.snapshot(0, true))
	file, err := qrScenarioYAML(run.scenarioSpec())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(view)+string(file), "sekret2") {
		t.Error("a password is shown")
	}
	if !strings.Contains(string(file), "account: app") || !strings.Contains(string(view), `"account":"app"`) {
		t.Errorf("the account's name is missing:\n%s\n%s", file, view)
	}
	back, err := qrParseScenario(file)
	if err != nil || back.Cards[0].Account != "app" {
		t.Errorf("%v %+v", err, back.Cards)
	}
	card.Account = "root"
	if _, problems = a.qrNewRun(qrScenario{Name: "x", Cards: []qrCardSpec{card}}); len(problems) != 1 || problems[0].Field != "account" || strings.Contains(problems[0].Message, "sekret") {
		t.Errorf("%+v", problems)
	}
	card.Account = "admin" // the usual one, by its name
	if run, problems = a.qrNewRun(qrScenario{Name: "x", Cards: []qrCardSpec{card}}); problems.blocking() || run.cards[0].target.as != "" {
		t.Errorf("%+v", problems)
	}
	r := withPrincipal(httptest.NewRequest("GET", "/api/queryrun/accounts?nodeId=n1&stackId="+strconv.FormatInt(st.ID, 10), nil), principal{User: User{ID: 1}})
	w := httptest.NewRecorder()
	a.handleQueryRunAccounts(w, r)
	if s := w.Body.String(); !strings.Contains(s, `"name":"app"`) || strings.Contains(s, "sekret") {
		t.Error(s)
	}
}

// The session a capture replaces: its settings are made again in the new one, its transaction is not.
func TestDexOutPlainSessionLive(t *testing.T) {
	a, tg := dexLive(t, dexMySQL)
	s := dexLiveSession(t, a, tg, "")
	ctx := context.Background()
	for _, q := range []string{"SET SESSION sort_buffer_size = 1048576", "BEGIN"} {
		if res := a.dexSessionQuery(ctx, s, dexQueryRequest{SQL: q, Limit: 1}); res.Error != nil {
			t.Fatal(res.Error)
		}
	}
	n, err := a.dexOutPlainSession(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	defer n.end("the test ended")
	if !n.Target.NoTLS || n.ID == s.ID || s.info().Closed == "" {
		t.Error("the session was not replaced")
	}
	res := a.dexSessionQuery(ctx, n, dexQueryRequest{SQL: "SELECT @@sort_buffer_size", Limit: 1})
	if res.Error != nil || dexStr(res.Sets[0].Rows[0][0]) != "1048576" || n.info().Tx.State != "none" || len(n.info().Changes) != 1 {
		t.Errorf("%+v %+v", res, n.info())
	}
	go a.dexSessionQuery(ctx, n, dexQueryRequest{SQL: "SELECT SLEEP(1)", Limit: 1})
	time.Sleep(300 * time.Millisecond)
	if _, err := a.dexOutPlainSession(ctx, n); err == nil {
		t.Error("a running statement's session was replaced")
	}
}

// An error about disk or memory is answered from the node even when the server does not answer.
func TestDexOutFiguresWithoutANode(t *testing.T) {
	a := newTestApp(t)
	h := &dexErrorHelp{}
	a.dexOutNodeFigures(context.Background(), h, dexTarget{K8s: &k8sEndpoint{}}, "", "disk")
	if len(h.Points) != 1 || !strings.Contains(h.Points[0], "a pod") {
		t.Errorf("%+v", h)
	}
}
