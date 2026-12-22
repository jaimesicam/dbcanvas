package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// dexSchemaPair lines two databases up as if each were the same one on another member.
func dexSchemaPair(t *testing.T, ad dexAdapter, engine string, dbs [2]string, schema, table string) ([]dexRow, []dexSchemaMember) {
	t.Helper()
	ms := make([]dexSchemaMember, 2)
	facts, ok := make([][]dexFact, 2), []bool{true, true}
	for i, db := range dbs {
		var err error
		if ms[i], err = dexReadSchema(context.Background(), ad, dexTarget{Conn: dexConnection{Engine: engine, Label: "m" + fmt.Sprint(i)}}, db, schema, table); err != nil {
			t.Fatal(err)
		}
		facts[i] = ms[i].facts
	}
	rows := dexLineUp(facts, ok)
	dexSchemaRows(rows, ms, ok)
	kept := []dexRow{}
	for _, r := range dexCollapse(rows) {
		if r.Differs {
			kept = append(kept, r)
		}
	}
	return kept, ms
}

func dexSchemaDiffers(t *testing.T, rows []dexRow, want ...string) {
	t.Helper()
	got := map[string]string{}
	for _, r := range rows {
		got[strings.TrimSpace(r.Name+" "+r.Sub)] = dexText(r.Cells[0]) + " | " + dexText(r.Cells[1])
	}
	for _, w := range want {
		if _, ok := got[w]; !ok {
			t.Errorf("%q is called the same", w)
		}
		delete(got, w)
	}
	for k, v := range got {
		t.Errorf("%q differs, unexpected: %s", k, v)
	}
}

func TestDexSchemaMembersMySQLLive(t *testing.T) {
	a, tg := dexLive(t, dexMySQL)
	ctx := context.Background()
	ad, err := a.dexOpen(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	defer ad.Close()
	conn, err := ad.(*dexMySQLAdapter).db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s\n%v", q, err)
		}
	}
	dbs := [2]string{"fixa_m0", "fixa_m1"}
	defer func() { exec("DROP DATABASE IF EXISTS fixa_m0"); exec("DROP DATABASE IF EXISTS fixa_m1") }()
	const ddl = `CREATE TABLE p (id int PRIMARY KEY);
CREATE TABLE t (id int NOT NULL, a int, b varchar(20), g int GENERATED ALWAYS AS (a + 1) STORED, PRIMARY KEY (id), KEY seen (a), KEY fx ((lower(b))), CONSTRAINT fk FOREIGN KEY (a) REFERENCES p (id), CONSTRAINT ck CHECK (a > 0));
CREATE TABLE parts (id int NOT NULL PRIMARY KEY) PARTITION BY HASH (id) PARTITIONS 2;
CREATE TABLE more (id int PRIMARY KEY, x int, y int);
CREATE VIEW v AS SELECT id FROM t;
CREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.b = 'a';
CREATE PROCEDURE pr() SELECT 1;
CREATE EVENT ev ON SCHEDULE EVERY 1 DAY DISABLE DO SET PASSWORD = 'first';`
	build := func(edit ...string) {
		for i, db := range dbs {
			exec("DROP DATABASE IF EXISTS " + db)
			exec("CREATE DATABASE " + db)
			exec("USE " + db)
			q := ddl
			if i == 1 {
				q = strings.NewReplacer(edit...).Replace(q)
			}
			for _, s := range dexSplitSQL(q) {
				exec(s.Text)
			}
		}
	}
	build()
	rows, ms := dexSchemaPair(t, ad, dexMySQL, dbs, "", "")
	dexSchemaDiffers(t, rows)
	if n := strings.Join(ms[0].side.notes, " "); !strings.Contains(n, "DEFINER") {
		t.Error(n)
	}
	build("(a + 1)", "(a + 2)", "KEY seen (a)", "KEY seen (a) INVISIBLE", "(lower(b))", "(upper(b))", "REFERENCES p (id)", "REFERENCES p (id) ON DELETE RESTRICT", "a > 0", "a > 1", "PARTITIONS 2", "PARTITIONS 3",
		"SELECT id FROM t", "SELECT a FROM t", "NEW.b = 'a'", "NEW.b = 'b'", "SELECT 1;", "SELECT 2;", "'first'", "'other'", "x int, y int", "y int, z int, x int")
	rows, _ = dexSchemaPair(t, ad, dexMySQL, dbs, "", "")
	dexSchemaDiffers(t, rows, "t column g", "t index seen", "t index fx", "t foreign key fk", "t constraint ck", "t trigger tr", "parts option PARTITIONS", "v definition", "procedure pr", "event ev",
		"more column z", "more column order")
	for _, r := range rows {
		c := dexText(r.Cells[0]) + dexText(r.Cells[1])
		if strings.Contains(c, "first") {
			t.Errorf("a password is shown: %s", c)
		}
		if r.Name == "event ev" && r.Reading == "" {
			t.Error("two that read the same say nothing")
		}
		if r.Sub == dexSchemaOrder && c != "id, x, yid, y, x" {
			t.Errorf("%q", c)
		}
	}
	rows, ms = dexSchemaPair(t, ad, dexMySQL, dbs, "", "t")
	dexSchemaDiffers(t, rows, "t column g", "t index seen", "t index fx", "t foreign key fk", "t constraint ck", "t trigger tr")
	if n := ms[0].side.notes; len(n) != 1 || !strings.HasPrefix(n[0], "Not compared: the account a trigger") {
		t.Error(n)
	}
	rows, _ = dexSchemaPair(t, ad, dexMySQL, dbs, "", "nothing")
	dexSchemaDiffers(t, rows)
}

func TestDexSchemaMembersPGLive(t *testing.T) {
	a, tg := dexLive(t, dexPostgres)
	ctx := context.Background()
	ad, err := a.dexOpen(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { ad.Close() }()
	must := func(q, db string) {
		t.Helper()
		res, err := ad.Query(ctx, dexQueryRequest{SQL: q, Database: db})
		if err == nil && res.Error != nil {
			err = res.Error
		}
		if err != nil {
			t.Fatalf("%s\n%v", q, err)
		}
	}
	dbs := [2]string{"fixa_p0", "fixa_p1"}
	clean := func() {
		for _, db := range dbs {
			must("DROP DATABASE IF EXISTS "+db+" WITH (FORCE)", "")
		}
		ad.Close()
		if ad, err = a.dexOpen(ctx, tg); err != nil {
			t.Fatal(err)
		}
	}
	defer clean()
	const ddl = `CREATE TYPE mood AS ENUM ('a','b');
CREATE TABLE t (id int GENERATED ALWAYS AS IDENTITY PRIMARY KEY, n text COLLATE "C", g int GENERATED ALWAYS AS (1 + 1) STORED, k int);
CREATE INDEX i ON t (n);
CREATE VIEW v AS SELECT id FROM t;
CREATE FUNCTION tf() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END';
CREATE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW EXECUTE FUNCTION tf();
CREATE TRIGGER on_off BEFORE UPDATE ON t FOR EACH ROW EXECUTE FUNCTION tf();
ALTER TABLE t ENABLE ROW LEVEL SECURITY;
CREATE POLICY po ON t USING (id > 0);
GRANT SELECT ON t TO PUBLIC;
`
	build := func(more string, edit ...string) {
		clean()
		for i, db := range dbs {
			must("CREATE DATABASE "+db, "")
			q := ddl
			if i == 1 {
				q = strings.NewReplacer(edit...).Replace(q) + more
			}
			must(q, db)
		}
	}
	build("")
	rows, _ := dexSchemaPair(t, ad, dexPostgres, dbs, "", "")
	dexSchemaDiffers(t, rows)
	build("ALTER TABLE t DISABLE TRIGGER on_off; CREATE TABLE extra (id int); CREATE INDEX extra_i ON extra (id);", "ALWAYS AS IDENTITY", "BY DEFAULT AS IDENTITY", ` COLLATE "C"`, "", "1 + 1", "1 + 2", "SELECT id FROM t", "SELECT k FROM t",
		"tr BEFORE INSERT", "tr AFTER INSERT", "id > 0", "id > 1", "GRANT SELECT", "GRANT INSERT", "'a','b'", "'b','a'")
	rows, ms := dexSchemaPair(t, ad, dexPostgres, dbs, "", "")
	table := []string{"t column id", "t column n", "t column g", "t trigger tr", "t trigger on_off, state", "t policy po", "t privilege PUBLIC"}
	whole := []string{"public.extra", "public.v definition", "type public.mood"}
	for _, w := range table {
		whole = append(whole, "public."+w)
	}
	dexSchemaDiffers(t, rows, whole...)
	if n := strings.Join(ms[0].side.notes, " "); !strings.Contains(n, "aggregates") || strings.Contains(n, "pick") {
		t.Error(n)
	}
	rows, ms = dexSchemaPair(t, ad, dexPostgres, dbs, "public", "t")
	dexSchemaDiffers(t, rows, table...)
	if n := strings.Join(ms[0].side.notes, " "); !strings.Contains(n, "replica identity") {
		t.Error(n)
	}
}

// A part that one member could not read is not missing there.
func TestDexSchemaUnread(t *testing.T) {
	side := func(objs ...dexCmpObj) dexSchemaMember {
		m := dexSchemaMember{side: &dexCmpSide{objs: objs}}
		m.line()
		return m
	}
	table := dexCmpObj{Kind: "table", Name: "t", Items: []dexCmpItem{{Kind: "policy", Name: "p", Norm: "x"}, {Kind: "column", Name: "a", Norm: "int"}}}
	bare := dexCmpObj{Kind: "table", Name: "t", Items: []dexCmpItem{{Kind: "column", Name: "a", Norm: "int"}}}
	ms := []dexSchemaMember{side(table, dexCmpObj{Kind: "view", Name: "v", Norm: "q"}), side(bare)}
	ms[1].side.skip("view", "v")
	ms[1].side.skip("policy", "")
	rows := dexLineUp([][]dexFact{ms[0].facts, ms[1].facts}, []bool{true, true})
	apart := dexSchemaRows(rows, ms, []bool{true, true})
	for _, r := range rows {
		if r.Differs || r.Name == "v" && dexText(r.Cells[1]) != dexSchemaNot {
			t.Errorf("%+v", r)
		}
	}
	if !apart["t"] || !apart["v"] {
		t.Error("what was not read counts as the same", apart)
	}
}

// Set DEX_TEST_MONGO to a server without accounts to run it.
func dexMongoLive(t *testing.T) (*mongo.Client, *dexMongoAdapter) {
	uri := os.Getenv("DEX_TEST_MONGO")
	if uri == "" {
		t.Skip("DEX_TEST_MONGO is not set")
	}
	c, err := mongo.Connect(context.Background(), options.Client().ApplyURI(uri).SetDirect(true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Disconnect(context.Background()) })
	return c, &dexMongoAdapter{client: c, caps: dexCapsFor(dexMongoDB, false)}
}

func TestDexSchemaMembersMongoLive(t *testing.T) {
	c, ad := dexMongoLive(t)
	ctx := context.Background()
	dbs := [2]string{"fixa_m0", "fixa_m1"}
	for i, n := range dbs {
		db := c.Database(n)
		_ = db.Drop(ctx)
		defer db.Drop(ctx)
		for _, cmd := range []bson.D{
			{{Key: "create", Value: "c"}, {Key: "validator", Value: bson.D{{Key: "a", Value: bson.D{{Key: "$gt", Value: i}}}}}},
			{{Key: "create", Value: "cap"}, {Key: "capped", Value: true}, {Key: "size", Value: 4096 * (i + 1)}},
			{{Key: "create", Value: "same"}},
			{{Key: "create", Value: "v"}, {Key: "viewOn", Value: "c"}, {Key: "pipeline", Value: bson.A{bson.D{{Key: "$limit", Value: i + 1}}}}},
			{{Key: "createIndexes", Value: "c"}, {Key: "indexes", Value: bson.A{bson.D{{Key: "key", Value: bson.D{{Key: "a", Value: 1}}}, {Key: "name", Value: "a"}, {Key: "sparse", Value: i == 1}}}}},
		} {
			if err := db.RunCommand(ctx, cmd).Err(); err != nil {
				t.Fatal(cmd, err)
			}
		}
	}
	rows, ms := dexSchemaPair(t, ad, dexMongoDB, dbs, "", "")
	dexSchemaDiffers(t, rows, "c option validator", "c index a", "cap option size", "v definition")
	if n := strings.Join(ms[0].side.notes, " "); !strings.Contains(n, "Sharding is not compared") {
		t.Error(n)
	}
	rows, ms = dexSchemaPair(t, ad, dexMongoDB, dbs, "", "c")
	dexSchemaDiffers(t, rows, "c option validator", "c index a")
	if len(ms[0].side.objs) != 1 {
		t.Error("more than one collection was read")
	}
}

// Through the page's own call: the same server twice is the same, and says what it ran and left out.
func TestDexMembersSchemaCallLive(t *testing.T) {
	for _, c := range []struct{ engine, conn, db, q, note string }{
		{dexMySQL, "x1", "fixa_call", "&name=t", "DEFINER"}, {dexPostgres, "p1", "fixa_call", "&name=t&schema=public", "replica identity"}} {
		t.Run(c.engine, func(t *testing.T) {
			app, st := membersLive(t, c.engine)
			db := dexObsDB(t, c.engine)
			_, _ = db.Exec("DROP DATABASE IF EXISTS " + c.db)
			if _, err := db.Exec("CREATE DATABASE " + c.db); err != nil {
				t.Fatal(err)
			}
			defer db.Exec("DROP DATABASE " + c.db)
			ad, err := app.dexOpen(context.Background(), dexTarget{Conn: dexConnection{Engine: c.engine}})
			if err != nil {
				t.Fatal(err)
			}
			_, _ = ad.Query(context.Background(), dexQueryRequest{SQL: "CREATE TABLE t (id int PRIMARY KEY)", Database: c.db})
			ad.Close()
			base := fmt.Sprintf("/api/dbexplorer/connections/%d~n~%s/members/schema?database=%s", st.ID, c.conn, c.db)
			for _, q := range []string{"", c.q} {
				r := membersCall(t, app, "GET", base+q, "")
				rows, _ := r["rows"].([]any)
				if r["error"] != nil || len(rows) != 0 || r["same"] == nil || !strings.Contains(dexStr(r["note"]), c.note) && q != "" || !strings.HasPrefix(dexStr(r["note"]), "Not compared:") {
					t.Errorf("%q: %v", q, r)
				}
				qs, _ := r["queries"].([]any)
				if len(qs) < 3 || strings.Contains(fmt.Sprint(qs), "dbcanvas-dex") || q != "" && c.engine == dexMySQL && !strings.Contains(fmt.Sprint(qs), "SHOW CREATE TABLE") {
					t.Errorf("%q: %v", q, qs)
				}
			}
		})
	}
}
