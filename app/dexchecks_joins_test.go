package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestDexJoinsOf(t *testing.T) {
	cols := " o.code o.id o.cid c.code c.id c.name l.oid l.code "
	has := func(_, t, c string) bool { return strings.Contains(cols, " "+strings.ToLower(t+"."+c)+" ") }
	for _, x := range []struct{ text, want string }{
		{"SELECT * FROM `o` JOIN `c` ON `o` . `code` = `c` . `code`", "o.code=c.code"},
		{"SELECT * FROM `s` . `o` AS `x` INNER JOIN `c` `y` ON ( `y` . `code` = `x` . `code` ) WHERE `x` . `id` = ?", "c.code=o.code"},
		{"SELECT * FROM `o` , `c` WHERE `o` . `code` = `c` . `name` AND `c` . `id` > ?", "o.code=c.name"},
		{"SELECT `cid` FROM `o` JOIN `c` ON `cid` = `name`", "o.cid=c.name"},
		{"SELECT * FROM `o` JOIN `c` ON `code` = `name`", ""}, // code is in both
		{"SELECT * FROM `o` JOIN `c` USING ( `code` )", "o.code=c.code"},
		{"SELECT * FROM `o` JOIN `c` ON `o` . `id` = `c` . `id` + ?", ""},
		{"SELECT * FROM `o` `x` WHERE EXISTS ( SELECT ? FROM `c` `x` WHERE `x` . `code` = `o` . `code` )", ""}, // x is two tables
		{"SELECT * FROM `o` WHERE `code` IN ( SELECT `name` FROM `c` WHERE `c` . `code` = `o` . `code` )", "c.code=o.code"},
		{"UPDATE `o` JOIN `l` ON `l` . `code` = `o` . `code` SET `o` . `cid` = `l` . `oid`", "l.code=o.code o.cid=l.oid"},
		{"SELECT * FROM `o` JOIN `c` ON `o` . `code` = `c` . `co", ""},
	} {
		var got []string
		for _, j := range dexJoinsOf(x.text, "s", has) {
			got = append(got, fmt.Sprintf("%s.%s=%s.%s", j[0].table, j[0].column, j[1].table, j[1].column))
		}
		if strings.Join(got, " ") != x.want {
			t.Errorf("%s: %v, want %s", x.text, got, x.want)
		}
	}
}

func TestDexJoinedCollationsLive(t *testing.T) {
	a, tg := dexLive(t, dexMySQL)
	ctx := context.Background()
	ad, _ := a.dexOpen(ctx, tg)
	defer ad.Close()
	db := ad.(*dexMySQLAdapter).db
	do := func(ss ...string) {
		for _, s := range ss {
			if _, err := db.Exec(s); err != nil {
				t.Fatalf("%s: %v", s, err)
			}
		}
	}
	do("DROP DATABASE IF EXISTS results_joins", "CREATE DATABASE results_joins")
	defer db.Exec("DROP DATABASE results_joins")
	do("CREATE TABLE results_joins.customer (id INT PRIMARY KEY, code VARCHAR(20) CHARACTER SET utf8mb4, note VARCHAR(9) CHARACTER SET utf8mb4)",
		"CREATE TABLE results_joins.orders (id INT PRIMARY KEY, buyer VARCHAR(20) CHARACTER SET latin1, note VARCHAR(9) CHARACTER SET latin1, KEY (buyer))",
		"SELECT o.id FROM results_joins.orders o JOIN results_joins.customer c ON c.code = o.buyer",
		"SELECT o.id FROM results_joins.orders o JOIN results_joins.customer c ON c.code = o.buyer")
	s, _ := dexCheckAsk(ctx, ad, dexMySQL)
	for _, table := range []string{"", "customer"} {
		m := dexNotesBy(dexSchemaNotes(ctx, ad, s, "results_joins", "", table))
		first := "orders.buyer is latin1_swedish_ci and is joined with customer.code"
		if table != "" {
			first = "customer.code is utf8mb4_0900_ai_ci and is joined with orders.buyer"
		}
		dexWant(t, m, "mysql-joined-collations", first, " times so far.", "SHOW CREATE TABLE")
		if strings.Contains(m["mysql-joined-collations"], "note") {
			t.Errorf("a column that is not joined: %s", m["mysql-joined-collations"])
		}
	}
}
