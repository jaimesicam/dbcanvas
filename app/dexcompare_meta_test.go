package main

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestDexComparePGMetaLive(t *testing.T) {
	a, tg := dexLive(t, dexPostgres)
	ctx := context.Background()
	ad, err := a.dexOpen(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	defer ad.Close()
	const db = "results_meta"
	run := func(q, database string) error {
		res, err := ad.Query(ctx, dexQueryRequest{SQL: q, Database: database})
		if err == nil && res.Error != nil {
			err = res.Error
		}
		return err
	}
	must := func(q, database string) {
		t.Helper()
		if err := run(q, database); err != nil {
			t.Fatalf("%s\n%v", q, err)
		}
	}
	clean := func() {
		_ = run("DROP DATABASE IF EXISTS "+db+" WITH (FORCE)", "")
		_ = run("DROP ROLE IF EXISTS results_reader", "")
		_ = run("DROP ROLE IF EXISTS results_owner", "")
	}
	clean()
	defer clean()
	must("CREATE DATABASE "+db, "")
	must("CREATE ROLE results_reader", "")
	must("CREATE ROLE results_owner", "")
	left := `CREATE SCHEMA l;
CREATE DOMAIN l.email AS text NOT NULL DEFAULT 'none' CONSTRAINT has_at CHECK (VALUE ~ '@');
CREATE DOMAIN l.gone AS int;
CREATE TABLE l.t (id int PRIMARY KEY, owner_name text, mail l.email);
COMMENT ON TABLE l.t IS 'it''s the table'; COMMENT ON COLUMN l.t.id IS 'the key';
CREATE VIEW l.v AS SELECT id FROM l.t; COMMENT ON VIEW l.v IS 'a view';
CREATE FUNCTION l.f(a int) RETURNS int LANGUAGE sql AS 'SELECT a'; REVOKE EXECUTE ON FUNCTION l.f(int) FROM PUBLIC;
GRANT SELECT, INSERT ON l.t TO results_reader; GRANT UPDATE (owner_name) ON l.t TO results_reader WITH GRANT OPTION;
ALTER TABLE l.t ENABLE ROW LEVEL SECURITY; ALTER TABLE l.t FORCE ROW LEVEL SECURITY;
CREATE POLICY mine ON l.t FOR SELECT TO results_reader USING (owner_name = current_user);
CREATE POLICY only_l ON l.t AS RESTRICTIVE USING (id > 0) WITH CHECK (id > 1);
ALTER TABLE l.t OWNER TO results_owner;`
	right := `CREATE SCHEMA r;
CREATE DOMAIN r.email AS text CONSTRAINT has_at CHECK (VALUE ~ '@@') CONSTRAINT short CHECK (length(VALUE) < 9);
CREATE TABLE r.t (id int PRIMARY KEY, owner_name text, mail r.email);
COMMENT ON TABLE r.t IS 'old'; COMMENT ON COLUMN r.t.mail IS 'to go';
CREATE VIEW r.v AS SELECT id FROM r.t;
CREATE FUNCTION r.f(a int) RETURNS int LANGUAGE sql AS 'SELECT a';
GRANT SELECT, DELETE ON r.t TO results_reader;
CREATE POLICY mine ON r.t FOR ALL TO PUBLIC USING (true);`
	side := func(schema string) *dexCmpSide {
		t.Helper()
		s, err := dexCmpRead(ctx, ad, tg, db, schema)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range s.notes {
			if strings.Contains(n, "could not be read") {
				t.Fatal(n)
			}
		}
		return s
	}
	for _, dir := range []string{"right", "left"} {
		must("DROP SCHEMA IF EXISTS l CASCADE", db)
		must("DROP SCHEMA IF EXISTS r CASCADE", db)
		must(left, db)
		must(right, db)
		res := dexCmpRun(side("l"), side("r"))
		text := dexCmpText(res)
		if dir == "right" {
			t.Log(text)
		}
		list := res.ToRight
		if dir == "left" {
			list = res.ToLeft
		}
		for _, s := range list {
			must(s.SQL, db)
		}
		for _, d := range dexCmpRun(side("l"), side("r")).Diffs {
			for _, i := range d.Items {
				if i.State != dexCmpRenamed && i.State != dexCmpOrder {
					t.Errorf("made like the other (%s), %s %s still differs: %+v", dir, d.Kind, d.Name, i)
				}
			}
			if len(d.Items) == 0 {
				t.Errorf("made like the other (%s), it still differs: %+v", dir, d)
			}
		}
	}

	// A snapshot is the same side, whatever happens to the database afterwards.
	was := dexSnapDir
	dexSnapDir = t.TempDir()
	defer func() { dexSnapDir = was }()
	must("CREATE FUNCTION l.secret() RETURNS text LANGUAGE sql AS $$SELECT 'x' /* password = 'hunter2' */$$", db)
	s := side("l")
	s.masked()
	f := dexSnapOf(s)
	f.Name, f.id = "before", "snap-1"
	if err := f.write(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dexSnapPath("snap-1")); strings.Contains(string(b), "hunter2") || !strings.Contains(string(b), "CREATE POLICY") {
		t.Fatal("the file holds a password, or not the definitions")
	}
	back, err := dexSnapLoad("snap-1")
	if err != nil {
		t.Fatal(err)
	}
	if res := dexCmpRun(back.side(), side("l")); len(res.Diffs) != 0 {
		t.Fatalf("a snapshot against what it was taken of: %s", dexCmpText(res))
	}
	must("ALTER TABLE l.t ADD COLUMN later int", db)
	back, _ = dexSnapLoad("snap-1")
	if res := dexCmpRun(back.side(), side("l")); len(res.Diffs) != 1 || len(res.ToRight) != 1 || !strings.Contains(res.ToRight[0].SQL, "DROP COLUMN later") {
		t.Fatalf("a column added since: %s", dexCmpText(res))
	}
	for _, bad := range []string{"../x", "none", ""} {
		if _, err := dexSnapLoad(bad); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}

func TestDexPGSettleOwners(t *testing.T) {
	side := func(owners ...string) *dexCmpSide {
		s := &dexCmpSide{Engine: dexPostgres}
		for i, o := range owners {
			n := string(rune('a' + i))
			s.objs = append(s.objs, dexCmpObj{Kind: "table", Name: n, Base: n, Items: []dexCmpItem{{Kind: "owner", Def: o, Norm: o}}})
		}
		return s
	}
	l, r := side("app", "app"), side("shop", "shop")
	if res := dexCmpRun(l, r); len(res.Diffs) != 0 || len(res.Notes) != 1 || !strings.Contains(res.Notes[0], "app on the left is shop on the right") {
		t.Fatalf("one name for another: %+v", res)
	}
	if res := dexCmpRun(side("app", "app"), side("app", "shop")); len(res.Diffs) != 1 || res.ToRight[0].SQL != `ALTER TABLE "".b OWNER TO app;` {
		t.Fatalf("one table of another owner: %+v", res)
	}
}

// A binary, a BIT and a geometry cell, written the way the page sends them.
func TestDexStageOddTypesLive(t *testing.T) {
	bin := func(b64 string) map[string]any { return map[string]any{"__dbx": "binary", "b64": b64} }
	t.Run("mysql", func(t *testing.T) {
		a, tg := dexLive(t, dexMySQL)
		s := dexLiveSession(t, a, tg, "")
		const db = "results_odd"
		dexStageSQL(t, a, s, "", "DROP DATABASE IF EXISTS "+db, "CREATE DATABASE "+db)
		defer dexStageSQL(t, a, s, "", "DROP DATABASE "+db)
		dexStageSQL(t, a, s, db, "CREATE TABLE t (id int PRIMARY KEY, b varbinary(8), f bit(12), g geometry, w point SRID 4326, at timestamp NULL)", "INSERT INTO t (id) VALUES (1)")
		up := dexStageChange{Op: "update", Identity: dexStageRaw(map[string]any{"id": "1"}), Values: dexStageRaw(map[string]any{
			"b": bin("AP8="), "f": bin("CAE="), "g": map[string]any{"__dbx": "wkt", "text": "LINESTRING(1 2,3 4)", "srid": 0}, "w": map[string]any{"__dbx": "wkt", "text": "POINT(10 50)", "srid": 4326}})}
		r := a.dexStage(context.Background(), s, dexStageRequest{SessionID: s.ID, Database: db, Object: "t", Changes: []dexStageChange{up}})
		if r.Error != nil {
			t.Fatal(r.Error, r.Statements)
		}
		got := dexStageSQL(t, a, s, db, "SELECT HEX(b), f+0, ST_AsText(g), ST_X(w), ST_Y(w), ST_Longitude(w) FROM t").Sets[0].Rows[0]
		if dexStr(got[0]) != "00FF" || dexStr(got[1]) != "2049" || dexStr(got[2]) != "LINESTRING(1 2,3 4)" || dexStr(got[5]) != "10" {
			t.Fatalf("%v after %s", got, r.Statements)
		}
		// What the review shows can be run.
		dexStageSQL(t, a, s, db, r.Statements...)
		dexStageSQL(t, a, s, db, "UPDATE t SET at = NOW()")
		for set, want := range map[string]string{"SET SESSION time_zone = '+05:30'": "+05:30", "SET SESSION time_zone = 'SYSTEM'": "+00:00"} {
			dexStageSQL(t, a, s, db, set)
			if z := dexStageSQL(t, a, s, db, "SELECT at FROM t").Sets[0].Columns[0].Zone; z != want {
				var sys string
				_ = s.sqlConn().QueryRowContext(context.Background(), "SELECT @@system_time_zone").Scan(&sys)
				if want != "+00:00" || sys == "UTC" {
					t.Errorf("%s: zone %q", set, z)
				}
			}
		}
	})
	t.Run("postgres", func(t *testing.T) {
		a, tg := dexLive(t, dexPostgres)
		s := dexLiveSession(t, a, tg, "")
		dexStageSQL(t, a, s, "", "CREATE TEMPORARY TABLE x (a int)", "DROP TABLE IF EXISTS results_odd", "CREATE TABLE results_odd (id int PRIMARY KEY, b bytea, f bit(4), v varbit, p point)", "INSERT INTO results_odd (id) VALUES (1)")
		defer dexStageSQL(t, a, s, "", "DROP TABLE results_odd")
		up := dexStageChange{Op: "update", Identity: dexStageRaw(map[string]any{"id": "1"}), Values: dexStageRaw(map[string]any{"b": bin("AP8="), "f": "0101", "v": "11", "p": "(1,2)"})}
		r := a.dexStage(context.Background(), s, dexStageRequest{SessionID: s.ID, Database: "postgres", Object: "results_odd", Changes: []dexStageChange{up}})
		if r.Error != nil {
			t.Fatal(r.Error, r.Statements)
		}
		got := dexStageSQL(t, a, s, "", "SELECT encode(b, 'hex'), f::text, v::text, p::text FROM results_odd").Sets[0].Rows[0]
		if dexStr(got[0]) != "00ff" || dexStr(got[1]) != "0101" || dexStr(got[2]) != "11" || dexStr(got[3]) != "(1,2)" {
			t.Fatalf("%v", got)
		}
	})
}
