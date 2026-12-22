package main

import (
	"context"
	"strings"
	"testing"
)

func dexCmpText(res dexCmpResult) string {
	var b strings.Builder
	for _, d := range res.Diffs {
		b.WriteString(d.State + " " + d.Kind + " " + d.Name + "\n")
		for _, i := range d.Items {
			b.WriteString("   " + i.State + " " + i.Kind + " " + i.Name + "\n      < " + i.Left + "\n      > " + i.Right + "\n")
		}
		if len(d.Items) == 0 {
			b.WriteString("      < " + d.Left + "\n      > " + d.Right + "\n")
		}
	}
	for _, s := range res.ToRight {
		b.WriteString(s.SQL + "\n")
	}
	return b.String()
}

const dexMyLeftSchema = `
CREATE TABLE customer (id int NOT NULL AUTO_INCREMENT, email varchar(80) NOT NULL, name varchar(40) COLLATE utf8mb4_bin DEFAULT NULL, note text, PRIMARY KEY (id), UNIQUE KEY email (email)) COMMENT='People; who buy';
CREATE TABLE orders (id bigint NOT NULL, customer_id int NOT NULL, state enum('new','paid','it''s, done') NOT NULL DEFAULT 'new', total decimal(10,2) DEFAULT '0.00', made timestamp NULL DEFAULT CURRENT_TIMESTAMP, twice decimal(11,2) GENERATED ALWAYS AS (total * 2) STORED,
  PRIMARY KEY (id), KEY made (made DESC), KEY byc (customer_id, state), CONSTRAINT o_c FOREIGN KEY (customer_id) REFERENCES customer (id) ON DELETE CASCADE, CONSTRAINT pos CHECK (total >= 0));
CREATE TABLE log (id int NOT NULL, d date NOT NULL, PRIMARY KEY (id, d)) PARTITION BY RANGE (year(d)) (PARTITION p0 VALUES LESS THAN (2020), PARTITION p1 VALUES LESS THAN MAXVALUE);
CREATE VIEW v_b AS SELECT id, email FROM customer;
CREATE VIEW v_a AS SELECT b.id FROM v_b b;
CREATE FUNCTION f(a int) RETURNS int DETERMINISTIC RETURN a + 1;
CREATE TRIGGER t_o BEFORE INSERT ON orders FOR EACH ROW SET NEW.total = 1;
CREATE EVENT e_x ON SCHEDULE EVERY 1 DAY DISABLE DO DELETE FROM log;
`

const dexMyRightSchema = `
CREATE TABLE customer (name varchar(40) DEFAULT NULL, id int NOT NULL AUTO_INCREMENT, email varchar(60) NOT NULL, old int, PRIMARY KEY (id), KEY email (email)) DEFAULT CHARSET=latin1 ROW_FORMAT=DYNAMIC;
CREATE TABLE orders (id bigint NOT NULL, customer_id int NOT NULL, state enum('new','paid') NOT NULL DEFAULT 'new', total decimal(10,2) DEFAULT NULL, made timestamp NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (id), KEY byc2 (customer_id, state), CONSTRAINT o_c FOREIGN KEY (customer_id) REFERENCES customer (id));
CREATE TABLE gone (id int PRIMARY KEY, c int, CONSTRAINT g_c FOREIGN KEY (c) REFERENCES customer (id));
CREATE VIEW v_a AS SELECT 1 AS id;
CREATE VIEW v_old AS SELECT 2 AS id;
CREATE FUNCTION f(a int) RETURNS int DETERMINISTIC RETURN a + 2;
CREATE TRIGGER t_g BEFORE INSERT ON gone FOR EACH ROW SET NEW.c = 1;
`

func TestDexCompareMySQLLive(t *testing.T) {
	a, tg := dexLive(t, dexMySQL)
	ctx := context.Background()
	ad, err := a.dexOpen(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	defer ad.Close()
	db := ad.(*dexMySQLAdapter).db
	conn, err := db.Conn(ctx)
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
	build := func(name, ddl string) {
		exec("DROP DATABASE IF EXISTS " + name)
		exec("CREATE DATABASE " + name)
		exec("USE " + name)
		for _, s := range dexSplitSQL(ddl) {
			exec(s.Text)
		}
	}
	defer func() { // before the adapter closes, which a t.Cleanup would not be
		_, _ = db.Exec("DROP DATABASE IF EXISTS schema_l")
		_, _ = db.Exec("DROP DATABASE IF EXISTS schema_r")
	}()
	compare := func(l, r string) dexCmpResult {
		t.Helper()
		x, err := dexCmpRead(ctx, ad, tg, l, "")
		if err != nil {
			t.Fatal(err)
		}
		y, err := dexCmpRead(ctx, ad, tg, r, "")
		if err != nil {
			t.Fatal(err)
		}
		return dexCmpRun(x, y)
	}
	apply := func(list []dexCmpStmt) {
		t.Helper()
		for _, s := range list {
			q := s.SQL
			if i := strings.Index(q, "DELIMITER ;;\n"); i >= 0 {
				if i > 0 {
					exec(q[:i])
				}
				q = strings.TrimSuffix(q[i+len("DELIMITER ;;\n"):], " ;;\nDELIMITER ;")
			}
			exec(q)
		}
	}
	for _, dir := range []string{"right", "left"} {
		build("schema_l", dexMyLeftSchema)
		build("schema_r", dexMyRightSchema)
		res := compare("schema_l", "schema_r")
		if len(res.Diffs) < 8 {
			t.Fatalf("too few differences:\n%s", dexCmpText(res))
		}
		if dir == "right" {
			t.Log(dexCmpText(res))
			apply(res.ToRight)
		} else {
			apply(res.ToLeft)
		}
		// What is left is one index that has another name on each side, which no statement changes.
		after := compare("schema_l", "schema_r")
		if len(after.Diffs) != 1 || len(after.Diffs[0].Items) != 1 || after.Diffs[0].Items[0].State != dexCmpRenamed || len(after.ToRight) > 1 {
			t.Fatalf("made like the other (%s), it still differs:\n%s", dir, dexCmpText(after))
		}
	}

	build("schema_l", dexMyLeftSchema)
	cat, err := dexReadCatalog(ctx, ad, dexMySQL, "schema_l", "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if cat.Total != 3 || len(cat.Refs) != 1 || cat.Refs[0].From != "orders" || cat.Refs[0].To != "customer" || cat.Refs[0].OnDelete != "CASCADE" || cat.Refs[0].One {
		t.Fatalf("catalogue: %+v", cat)
	}
	one, err := dexReadCatalog(ctx, ad, dexMySQL, "schema_l", "", "customer", 1)
	if err != nil || len(one.Tables) != 1 || one.Tables[0].Name != "customer" || one.Total != 3 {
		t.Fatalf("focused catalogue: %+v %v", one, err)
	}

	find := func(term string, code bool) string {
		t.Helper()
		f, err := dexFind(ctx, ad, dexMySQL, term, code, false)
		if err != nil || len(f.Notes) > 0 {
			t.Fatalf("find %s: %v %v", term, err, f.Notes)
		}
		var out []string
		for _, h := range f.Hits {
			if h.Database == "schema_l" {
				out = append(out, h.Kind+":"+h.Name)
			}
		}
		return strings.Join(out, " ")
	}
	if got := find("customer", false); !strings.Contains(got, "table:customer") || !strings.Contains(got, "column:customer_id") || strings.Contains(got, "view:v_b") {
		t.Errorf("find customer: %s", got)
	}
	if got := find("customer", true); !strings.Contains(got, "view:v_b") {
		t.Errorf("find customer in code: %s", got)
	}
	if got := find("c_stomer", false); got != "" {
		t.Errorf("an underscore is a character, not a wildcard: %s", got)
	}
	if got := find("it's|%", true); got != "" {
		t.Errorf("quote: %s", got)
	}
}

const dexPGLeftSchema = `
CREATE TYPE @.mood AS ENUM ('sad','ok','fine');
CREATE SEQUENCE @.loose INCREMENT BY 5;
CREATE TABLE @.customer (id serial PRIMARY KEY, email text NOT NULL, mood @.mood DEFAULT 'ok', n int DEFAULT 3, "Odd name" varchar(20) COLLATE "C", CONSTRAINT customer_email_key UNIQUE (email));
CREATE TABLE @.orders (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, customer_id int NOT NULL REFERENCES @.customer (id) ON DELETE SET NULL, total numeric(10,2) CHECK (total >= 0), twice numeric GENERATED ALWAYS AS (total * 2) STORED);
CREATE INDEX orders_c ON @.orders (customer_id) WHERE total > 5;
CREATE TABLE @.ev (d date NOT NULL, v int) PARTITION BY RANGE (d);
CREATE TABLE @.ev_1 PARTITION OF @.ev FOR VALUES FROM ('2020-01-01') TO ('2021-01-01');
CREATE INDEX ev_v ON @.ev (v);
CREATE VIEW @.v_b AS SELECT id, email FROM @.customer;
CREATE VIEW @.v_a AS SELECT id FROM @.v_b;
CREATE MATERIALIZED VIEW @.mv AS SELECT id FROM @.customer;
CREATE UNIQUE INDEX mv_id ON @.mv (id);
CREATE FUNCTION @.f(a int) RETURNS int LANGUAGE sql AS 'SELECT a + 1';
CREATE FUNCTION @.tf() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END';
CREATE TRIGGER tr BEFORE INSERT ON @.orders FOR EACH ROW EXECUTE FUNCTION @.tf();
`

const dexPGRightSchema = `
CREATE TYPE @.mood AS ENUM ('sad','fine');
CREATE TABLE @.customer (id int PRIMARY KEY, email varchar(20), mood text, n int DEFAULT 4 NOT NULL, old int, "Odd name" varchar(20));
CREATE TABLE @.orders (id bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, customer_id int NOT NULL REFERENCES @.customer (id), total numeric(10,2), twice numeric) WITH (fillfactor=70);
CREATE INDEX orders_c ON @.orders (customer_id);
CREATE UNLOGGED TABLE @.gone (id serial, c int REFERENCES @.customer (id));
CREATE VIEW @.v_a AS SELECT 'x'::text AS id;
CREATE FUNCTION @.f(a int) RETURNS bigint LANGUAGE sql AS 'SELECT a::bigint';
`

func TestDexComparePostgresLive(t *testing.T) {
	a, tg := dexLive(t, dexPostgres)
	ctx := context.Background()
	ad, err := a.dexOpen(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	defer ad.Close()
	run := func(q string, database string) error {
		// One statement at a time, as the Explorer's own editor would run the script.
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
	const db = "schema_cmp"
	_ = run("DROP DATABASE IF EXISTS "+db+" WITH (FORCE)", "")
	must("CREATE DATABASE "+db, "")
	defer func() { _ = run("DROP DATABASE IF EXISTS "+db+" WITH (FORCE)", "") }()
	build := func(schema, ddl string) {
		must("DROP SCHEMA IF EXISTS "+dexPGIdent(schema)+" CASCADE", db)
		must("CREATE SCHEMA "+dexPGIdent(schema), db)
		must(strings.ReplaceAll(ddl, "@", dexPGIdent(schema)), db)
	}
	compare := func(l, r string) dexCmpResult {
		t.Helper()
		x, err := dexCmpRead(ctx, ad, tg, db, l)
		if err != nil {
			t.Fatal(err)
		}
		y, err := dexCmpRead(ctx, ad, tg, db, r)
		if err != nil {
			t.Fatal(err)
		}
		return dexCmpRun(x, y)
	}
	for _, dir := range []string{"right", "left"} {
		build("l", dexPGLeftSchema)
		build("R side", dexPGRightSchema)
		res := compare("l", "R side")
		if dir == "right" {
			t.Log(dexCmpText(res))
		}
		list := res.ToRight
		if dir == "left" {
			list = res.ToLeft
		}
		for _, s := range list {
			must(s.SQL, db)
		}
		after := compare("l", "R side")
		for _, d := range after.Diffs {
			for _, i := range d.Items {
				// A column goes at the end of a table, and an enum keeps its extra labels.
				if i.State != dexCmpOrder && i.State != dexCmpRenamed {
					t.Errorf("made like the other (%s), %s still differs: %+v", dir, d.Name, i)
				}
			}
			if len(d.Items) == 0 && !(dir == "left" && d.Kind == "type") {
				t.Errorf("made like the other (%s), it still differs: %+v", dir, d)
			}
		}
	}
	build("l", dexPGLeftSchema)
	if res := compare("", ""); len(res.Diffs) != 0 || res.Same["schema"] != 3 {
		t.Errorf("a database against itself: %s %v", dexCmpText(res), res.Same)
	}

	cat, err := dexReadCatalog(ctx, ad, dexPostgres, db, "l", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if cat.Total != 3 || len(cat.Refs) != 1 || cat.Refs[0].From != "orders" || cat.Refs[0].Columns[0] != "customer_id" || cat.Refs[0].RefColumns[0] != "id" || cat.Refs[0].OnDelete != "SET NULL" {
		t.Fatalf("catalogue: %+v", cat)
	}
	if c := cat.Tables[0]; c.Name != "customer" || !c.Columns[0].PK || c.Columns[1].PK {
		t.Fatalf("customer: %+v", c)
	}
	f, err := dexFind(ctx, ad, dexPostgres, "return new", true, false)
	if err != nil || len(f.Notes) > 0 {
		t.Fatal(err, f.Notes)
	}
	found := false
	for _, h := range f.Hits {
		found = found || (h.Kind == "function" && h.Name == "tf" && h.Database == db && strings.Contains(h.Text, "RETURN NEW") && h.Line > 1)
	}
	if !found {
		t.Errorf("code search: %+v", f.Hits)
	}
}

func TestDexFindValkeyLive(t *testing.T) {
	a, tg := dexLive(t, dexValkey)
	ctx := context.Background()
	ad, err := a.dexOpen(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	c, derr := ad.(*dexValkeyAdapter).conn(ctx, 0)
	if derr != nil {
		t.Fatal(derr)
	}
	defer c.Close()
	_, _ = c.do(ctx, "SET", "schema:needle:1", "x")
	defer c.do(ctx, "DEL", "schema:needle:1")
	f, err := dexFind(ctx, ad, dexValkey, "needle", false, false)
	if err != nil || len(f.Hits) != 1 || f.Hits[0].Name != "schema:needle:1" {
		t.Fatalf("%v %+v", err, f)
	}
}

func TestDexMyParseTable(t *testing.T) {
	five := "CREATE TABLE `t` (\n  `id` int(11) unsigned NOT NULL,\n  `flag` tinyint(1) DEFAULT '0',\n  `s` varchar(10) DEFAULT 'a, `b` COLLATE x',\n  PRIMARY KEY (`id`) USING BTREE,\n  CONSTRAINT `t_ibfk_1` FOREIGN KEY (`id`) REFERENCES `u` (`id`)\n) ENGINE=InnoDB AUTO_INCREMENT=9 DEFAULT CHARSET=latin1 COMMENT='a=b, c'\n/*!50100 PARTITION BY HASH (id)\nPARTITIONS 2 */"
	maria := "CREATE TABLE `t` (\n  `id` int unsigned NOT NULL,\n  `flag` tinyint(1) DEFAULT 0,\n  `s` varchar(10) DEFAULT 'a, `b` COLLATE x',\n  PRIMARY KEY (`id`),\n  CONSTRAINT `other` FOREIGN KEY (`id`) REFERENCES `u` (`id`)\n) ENGINE=InnoDB DEFAULT CHARSET=latin1 COLLATE=latin1_swedish_ci COMMENT='a=b, c'\n PARTITION BY HASH (id)\nPARTITIONS 2"
	cs := map[string]string{"s": "latin1_swedish_ci"}
	a, _ := dexMyParseTable(five, "latin1_swedish_ci", cs)
	b, _ := dexMyParseTable(maria, "latin1_swedish_ci", cs)
	d := dexCmpItems(a, b)
	if len(d) != 1 || d[0].State != dexCmpRenamed || d[0].Kind != "foreign key" {
		t.Fatalf("%+v", d)
	}
}

// A column that only follows its table's collation shows it when that is the difference.
func TestDexCmpInheritedCollation(t *testing.T) {
	ddl := "CREATE TABLE `t` (\n  `c` varchar(10) NOT NULL\n) ENGINE=InnoDB"
	a, _ := dexMyParseTable(ddl, "utf8mb4_general_ci", map[string]string{"c": "utf8mb4_general_ci"})
	b, _ := dexMyParseTable(ddl, "utf8mb4_0900_ai_ci", map[string]string{"c": "utf8mb4_0900_ai_ci"})
	for _, d := range dexCmpItems(a, b) {
		if d.Left == d.Right {
			t.Errorf("both sides read %s", d.Left)
		}
	}
}

func TestDexCompareHelpers(t *testing.T) {
	for in, want := range map[string]string{
		"nextval('app.x_seq'::regclass)":       "nextval('b.x_seq'::regclass)",
		"SELECT myapp.x FROM app.t, \"app\".u": "SELECT myapp.x FROM b.t, \"app\".u",
	} {
		if got := dexPGUnqualify(in, "app", "b"); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
	for in, want := range map[string]string{
		"CREATE USER x IDENTIFIED BY 'se''cret' x":   "CREATE USER x IDENTIFIED BY '***' x",
		"MASTER_PASSWORD='a'":                        "MASTER_PASSWORD='***'",
		"SELECT password FROM t WHERE name = 'kept'": "SELECT password FROM t WHERE name = 'kept'",
	} {
		if got := dexMaskSecrets(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
	for path, want := range map[string]string{"customer_id": "customers", "items.productId": "product", "tag_ids": "", "_id": "", "category_id": "categories", "valid": ""} {
		if got := dexMongoGuess(path, []string{"customers", "product", "categories"}); got != want {
			t.Errorf("%s: %q", path, got)
		}
	}
}
