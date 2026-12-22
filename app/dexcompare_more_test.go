package main

import (
	"context"
	"database/sql"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

const dexPGMoreLeft = `
CREATE SCHEMA app;
CREATE TYPE app.kind AS ENUM ('a','b');
CREATE DOMAIN app.pos AS int CHECK (VALUE > 0);
CREATE TYPE app.addr AS (street text COLLATE "C", no app.pos, kind app.kind);
CREATE TYPE app.only_l AS (a app.addr);
COMMENT ON TYPE app.addr IS 'where';
CREATE FUNCTION app.gap(a float8, b float8) RETURNS float8 LANGUAGE sql IMMUTABLE AS 'SELECT a - b';
CREATE TYPE app.fr AS RANGE (subtype = float8, subtype_diff = app.gap);
CREATE TABLE app.t (id int PRIMARY KEY, a int, b int, at app.addr);
CREATE TABLE app.log (id int, "order" int, "user" int DEFAULT 3);
CREATE VIEW app.v AS SELECT id, a FROM app.t;
CREATE RULE quiet AS ON DELETE TO app.t DO ALSO INSERT INTO app.log VALUES (old.id);
CREATE RULE into_t AS ON INSERT TO app.v DO INSTEAD INSERT INTO app.t (id, a) VALUES (new.id, new.a);
CREATE STATISTICS app.ab (dependencies) ON a, b FROM app.t;
CREATE STATISTICS app.both_s (ndistinct) ON a, b FROM app.t;
CREATE FUNCTION app.tf() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END';
CREATE TRIGGER off BEFORE INSERT ON app.t FOR EACH ROW EXECUTE FUNCTION app.tf();
CREATE TRIGGER rep BEFORE UPDATE ON app.t FOR EACH ROW EXECUTE FUNCTION app.tf();
CREATE TRIGGER iv INSTEAD OF UPDATE ON app.v FOR EACH ROW EXECUTE FUNCTION app.tf();
ALTER TABLE app.t DISABLE TRIGGER off;
ALTER TABLE app.t ENABLE REPLICA TRIGGER rep;
ALTER TABLE app.t DISABLE RULE quiet;
CREATE FOREIGN DATA WRAPPER fixa_w; CREATE SERVER s1 FOREIGN DATA WRAPPER fixa_w; CREATE SERVER s2 FOREIGN DATA WRAPPER fixa_w;
CREATE FOREIGN TABLE app.f (id int OPTIONS (column_name 'x') NOT NULL, n text COLLATE "C", CONSTRAINT p CHECK (id > 0)) SERVER s1 OPTIONS (table_name 'it''s', "Batch" '10');
CREATE FOREIGN TABLE app.moved (id int) SERVER s2;
CREATE TRIGGER ft BEFORE INSERT ON app.moved FOR EACH ROW EXECUTE FUNCTION app.tf();
COMMENT ON FOREIGN TABLE app.f IS 'far';
CREATE PUBLICATION "some" FOR TABLE app.t, app.log WITH (publish = 'insert, update');
CREATE PUBLICATION every FOR ALL TABLES;
CREATE PUBLICATION "none" WITH (publish_via_partition_root = true);
`

const dexPGMoreRight = `
CREATE SCHEMA app;
CREATE TYPE app.kind AS ENUM ('a','b');
CREATE TYPE app.addr AS (street text, no bigint, old int);
CREATE TYPE app.only_r AS (k app.kind);
CREATE DOMAIN app.dom_r AS app.only_r;
CREATE TABLE app.t (id int PRIMARY KEY, a int, b int);
CREATE TABLE app.log (id int);
CREATE VIEW app.v AS SELECT id, a, b FROM app.t;
CREATE RULE quiet AS ON DELETE TO app.t DO NOTHING;
CREATE RULE into_t AS ON INSERT TO app.v DO INSTEAD INSERT INTO app.t (id, a) VALUES (new.id, new.a);
CREATE RULE old_rule AS ON UPDATE TO app.log DO INSTEAD NOTHING;
CREATE STATISTICS app.both_s (mcv) ON a, b FROM app.t;
CREATE FUNCTION app.tf() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END';
CREATE TRIGGER off BEFORE INSERT ON app.t FOR EACH ROW EXECUTE FUNCTION app.tf();
CREATE TRIGGER rep BEFORE UPDATE ON app.t FOR EACH ROW EXECUTE FUNCTION app.tf();
CREATE TRIGGER gone_iv INSTEAD OF DELETE ON app.v FOR EACH ROW EXECUTE FUNCTION app.tf();
ALTER TABLE app.t ENABLE ALWAYS TRIGGER off;
CREATE FOREIGN DATA WRAPPER fixa_w; CREATE SERVER s1 FOREIGN DATA WRAPPER fixa_w; CREATE SERVER s2 FOREIGN DATA WRAPPER fixa_w;
CREATE FOREIGN TABLE app.f (id bigint OPTIONS (column_name 'y', extra '1'), n text, more int) SERVER s1 OPTIONS (table_name 'x', gone '1');
CREATE FOREIGN TABLE app.moved (id int) SERVER s1;
CREATE FOREIGN TABLE app.far (id int) SERVER s1;
CREATE TRIGGER ft BEFORE INSERT ON app.moved FOR EACH ROW EXECUTE FUNCTION app.tf();
CREATE PUBLICATION "some" FOR TABLE app.log WITH (publish_via_partition_root = true);
CREATE PUBLICATION every FOR TABLE app.t;
CREATE PUBLICATION "none" FOR TABLE app.t;
CREATE PUBLICATION old_pub;
`

// Column lists, row filters and schemas of a publication, from PostgreSQL 15.
const (
	dexPGMoreLeft15  = `CREATE PUBLICATION narrow FOR TABLE app.t (id, a) WHERE (id > 5); CREATE PUBLICATION sch FOR TABLE app.t, TABLES IN SCHEMA app; CREATE PUBLICATION sch2 FOR TABLE app.t;`
	dexPGMoreRight15 = `CREATE PUBLICATION narrow FOR TABLE app.t (id); CREATE PUBLICATION sch FOR TABLE app.t; CREATE PUBLICATION sch2 FOR TABLES IN SCHEMA app;`
)

func TestDexComparePGMoreLive(t *testing.T) {
	a, tg := dexLive(t, dexPostgres)
	ctx := context.Background()
	var ad dexAdapter
	open := func() {
		if ad != nil {
			ad.Close()
		}
		var err error
		if ad, err = a.dexOpen(ctx, tg); err != nil {
			t.Fatal(err)
		}
	}
	open()
	defer func() { ad.Close() }()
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
	const l, r = "fixa_cmp_l", "fixa_cmp_r"
	clean := func() {
		for _, db := range []string{l, r} {
			_ = run("DROP DATABASE IF EXISTS "+db+" WITH (FORCE)", "")
		}
		open() // the pool's own connections to them are gone
	}
	defer clean()
	side := func(db, schema, only string) *dexCmpSide {
		t.Helper()
		s, err := dexCmpReadSide(ctx, ad, &dexCmpSide{Engine: dexPostgres, Database: db, Schema: schema, only: only})
		if err != nil {
			t.Fatal(err)
		}
		if len(s.unread) > 0 {
			t.Fatal(s.unread, s.notes)
		}
		return s
	}
	v, _ := ad.Version(ctx)
	recent := !regexp.MustCompile(`(^| )1[34]\.`).MatchString(v)
	for _, dir := range []string{"right", "left"} {
		clean()
		for db, ddl := range map[string]string{l: dexPGMoreLeft, r: dexPGMoreRight} {
			must("CREATE DATABASE "+db, "")
			must(ddl, db)
		}
		if recent {
			must(dexPGMoreLeft15, l)
			must(dexPGMoreRight15, r)
		}
		res := dexCmpRun(side(l, "", ""), side(r, "", ""))
		list, on := res.ToRight, r
		if dir == "left" {
			list, on = res.ToLeft, l
		} else {
			t.Log(v, dexCmpText(res))
		}
		if dir == "right" {
			for _, want := range []string{"disabled", "fires only while changes are replicated", "OPTIONS (SET column_name 'x', DROP extra", "ALTER PUBLICATION"} {
				if !strings.Contains(strings.ReplaceAll(dexCmpText(res), "DROP extra, SET column_name 'x'", "SET column_name 'x', DROP extra"), want) {
					t.Errorf("no %q", want)
				}
			}
		}
		for _, s := range list {
			// PostgreSQL does not change an attribute's type while a column uses the type.
			if dir == "left" && strings.Contains(s.SQL, "ALTER ATTRIBUTE") {
				must("ALTER TABLE app.t DROP COLUMN IF EXISTS at", on)
			}
			if !strings.HasSuffix(s.SQL, "DROP COLUMN at;") {
				must(s.SQL, on)
			}
		}
		for _, d := range dexCmpRun(side(l, "", ""), side(r, "", "")).Diffs {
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

	// One table: itself and what is on it, and nothing else.
	clean()
	must("CREATE DATABASE "+l, "")
	must(dexPGMoreLeft, l)
	for schema, name := range map[string]string{"": "app.t", "app": "t"} {
		s := side(l, schema, "t")
		var kinds []string
		for _, o := range s.objs {
			kinds = append(kinds, o.Kind)
		}
		if got := strings.Join(kinds, " "); s.objs[0].Name != name || got != "table trigger trigger rule statistics statistics" {
			t.Errorf("%q: %s %s", schema, s.objs[0].Name, got)
		}
	}

	// A snapshot from before these were read does not call them missing.
	f := dexSnapOf(side(l, "app", ""))
	f.V, f.Name = 1, "old one"
	var kept []dexCmpObj
	for _, o := range f.Objects {
		if o.Kind != "rule" && o.Kind != "foreign table" && o.Kind != "statistics" && !strings.Contains(o.Kind, " type") {
			if o.Kind == "trigger" {
				o.Items = nil
			}
			kept = append(kept, o)
		}
	}
	f.Objects = kept
	res := dexCmpRun(f.side(), side(l, "app", ""))
	if len(res.Diffs) != 0 || !strings.Contains(strings.Join(res.Notes, " "), "The snapshot old one was saved before") {
		t.Errorf("%s %v", dexCmpText(res), res.Notes)
	}
}

// What one side could not read is not missing there, and is not dropped on the other.
func TestDexCmpUnread(t *testing.T) {
	l := &dexCmpSide{Engine: dexMySQL, Database: "d", objs: []dexCmpObj{{Kind: "view", Name: "v", Base: "v", Def: "x", Norm: "x"}, {Kind: "table", Name: "t", Items: []dexCmpItem{{Kind: "index", Name: "i", Def: "KEY i"}}}}}
	r := &dexCmpSide{Engine: dexMySQL, Database: "d", objs: []dexCmpObj{{Kind: "table", Name: "t"}}}
	r.skip("view", "")
	r.skip("index", "t")
	if res := dexCmpRun(l, r); len(res.Diffs) != 0 || len(res.ToLeft) != 0 {
		t.Errorf("%+v", res)
	}
}

// Set DEX_TEST_MARIADB to a server to run it.
func TestDexCompareMariaDBLive(t *testing.T) {
	dsn := os.Getenv("DEX_TEST_MARIADB")
	if dsn == "" {
		t.Skip("DEX_TEST_MARIADB is not set")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1) // USE holds
	defer db.Close()
	ctx := context.Background()
	ad := &dexMySQLAdapter{db: db, caps: dexCapsFor(dexMySQL, false)}
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s\n%v", q, err)
		}
	}
	defer func() { exec("DROP DATABASE IF EXISTS fixa_l"); exec("DROP DATABASE IF EXISTS fixa_r") }()
	build := func(name string, qs ...string) {
		exec("DROP DATABASE IF EXISTS " + name)
		exec("CREATE DATABASE " + name)
		exec("USE " + name)
		for _, q := range qs {
			exec(q)
		}
	}
	compare := func() dexCmpResult {
		t.Helper()
		var s [2]*dexCmpSide
		for i, n := range []string{"fixa_l", "fixa_r"} {
			var err error
			if s[i], err = dexCmpRead(ctx, ad, dexTarget{Conn: dexConnection{Engine: dexMySQL, Label: "m"}}, n, ""); err != nil || len(s[i].unread) > 0 {
				t.Fatal(err, s[i])
			}
		}
		return dexCmpRun(s[0], s[1])
	}
	for _, dir := range []string{"right", "left"} {
		build("fixa_l", "CREATE SEQUENCE same", "CREATE SEQUENCE both_s START WITH 4 INCREMENT BY 5 CACHE 10 CYCLE COMMENT='it''s'", "CREATE SEQUENCE only_l",
			"CREATE TABLE t (id bigint NOT NULL DEFAULT nextval(only_l) PRIMARY KEY, a int)", "CREATE TABLE u (id bigint NOT NULL DEFAULT nextval(same) PRIMARY KEY) PAGE_COMPRESSED=1")
		build("fixa_r", "CREATE SEQUENCE same", "CREATE SEQUENCE both_s ENGINE=MyISAM", "CREATE SEQUENCE only_r",
			"CREATE TABLE t (id bigint NOT NULL DEFAULT nextval(only_r) PRIMARY KEY, a int)", "CREATE TABLE u (id bigint NOT NULL DEFAULT nextval(same) PRIMARY KEY)")
		res := compare()
		if res.Same["sequence"] != 1 {
			t.Errorf("%v", res.Same)
		}
		list := res.ToRight
		if dir == "left" {
			list = res.ToLeft
		} else {
			t.Log(dexCmpText(res), res.Notes)
		}
		for _, s := range list {
			if !strings.HasPrefix(s.SQL, "--") {
				exec(s.SQL)
			}
		}
		for _, d := range compare().Diffs {
			for _, i := range d.Items {
				if i.Name != "PAGE_COMPRESSED" { // no statement unsets it by its name alone
					t.Errorf("made like the other (%s), %s still differs: %+v", dir, d.Name, i)
				}
			}
			if len(d.Items) == 0 {
				t.Errorf("made like the other (%s), it still differs: %+v", dir, d)
			}
		}
	}
}
