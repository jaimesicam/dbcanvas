package main

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// A YAML-only scenario (JSON, which is also YAML): members, items, loans.
const lendingScenario = `{"apiVersion": "dbcanvas/v1", "kind": "DataScenario", "name": "lending", "title": "Lending",
 "tables": [
  {"name": "members", "rows": 200, "columns": [
    {"name": "id", "type": "id"},
    {"name": "full_name", "type": "string(100)", "gen": "fullname"},
    {"name": "email", "type": "string(255)", "unique": true, "gen": "template", "template": "{full_name|nospace}{id}@{domain}"},
    {"name": "card_no", "type": "string(12)", "unique": true, "gen": "pattern", "pattern": "LB-[0-9]{9}"},
    {"name": "joined_at", "type": "timestamp", "gen": "recent", "from": "-8y"},
    {"name": "status", "type": "enum", "values": {"active": 85, "suspended": 5, "expired": 10}}]},
  {"name": "items", "rows": 50, "fixed": true, "columns": [
    {"name": "id", "type": "id"},
    {"name": "title", "type": "string(80)", "gen": "sentence"},
    {"name": "price", "type": "decimal(8,2)", "gen": "range", "min": 5, "max": 80}]},
  {"name": "loans", "rows": 1000, "columns": [
    {"name": "id", "type": "id"},
    {"name": "item_id", "type": "ref", "ref": "items.id", "distribution": "zipf"},
    {"name": "member_id", "type": "ref", "ref": "members.id", "distribution": "zipf"},
    {"name": "loaned_at", "type": "timestamp", "gen": "recent", "from": "-3y", "after": "members.joined_at"},
    {"name": "due_at", "type": "timestamp", "expr": "loaned_at + 21d"},
    {"name": "returned_at", "type": "timestamp", "nullable": true, "nullPct": 3, "expr": "max(loaned_at + 1d, loaned_at + normal(14d, 6d))"},
    {"name": "fee", "type": "decimal(6,2)", "expr": "round(item_id.price * 0.05, 2)"},
    {"name": "channel", "type": "string(10)", "expr": "oneof('desk', 'kiosk', 'app')"}],
   "constraints": [{"noOverlap": {"key": "item_id", "from": "loaned_at", "to": "returned_at"}}],
   "indexes": [["member_id", "loaned_at"]]}],
 "mongodb": {"collections": [{"name": "members", "from": "members"}, {"name": "items", "from": "items"}, {"name": "loans", "from": "loans"}]}}`

func TestYAMLOnlyScenario(t *testing.T) {
	d, err := parseScenario([]byte(lendingScenario))
	if err != nil {
		t.Fatal(err)
	}
	if !d.generic || d.byName["members"].Rows != "200 × scale" || d.byName["items"].Rows != "50, fixed" {
		t.Fatalf("generic %v, rows %q %q", d.generic, d.byName["members"].Rows, d.byName["items"].Rows)
	}
	asOf := time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC)
	s := &memSink{rows: map[string][]scnRow{}}
	g := newScnGen(d, 5, asOf, 1, s, context.Background())
	if err := g.run(); err != nil {
		t.Fatal(err)
	}
	if len(s.rows["members"]) != 200 || len(s.rows["items"]) != 50 || len(s.rows["loans"]) < 300 {
		t.Fatalf("rows: %d members, %d items, %d loans", len(s.rows["members"]), len(s.rows["items"]), len(s.rows["loans"]))
	}
	members, items := map[int64]scnRow{}, map[int64]scnRow{}
	status := map[string]int{}
	for _, m := range s.rows["members"] {
		members[toInt64(m["id"])] = m
		status[m["status"].(string)]++
		if !strings.Contains(m["email"].(string), "@") || !strings.HasPrefix(m["card_no"].(string), "LB-") || len(m["card_no"].(string)) != 12 {
			t.Fatalf("member %v", m)
		}
	}
	if status["active"] < 140 || status["suspended"] > 30 {
		t.Fatalf("status weights not followed: %v", status)
	}
	for _, it := range s.rows["items"] {
		items[toInt64(it["id"])] = it
	}
	spans := map[int64][][2]time.Time{}
	for _, l := range s.rows["loans"] {
		m, it := members[toInt64(l["member_id"])], items[toInt64(l["item_id"])]
		at := l["loaned_at"].(time.Time)
		if at.Before(m["joined_at"].(time.Time)) || !l["due_at"].(time.Time).Equal(at.Add(21*24*time.Hour)) {
			t.Fatalf("loan %v of member %v", l, m)
		}
		if want := cents((int64(it["price"].(cents))*5 + 50) / 100); absC(l["fee"].(cents)-want) > 1 {
			t.Fatalf("fee %v for price %v", l["fee"], it["price"])
		}
		end := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
		if r, ok := l["returned_at"].(time.Time); ok {
			end = r
			if !r.After(at) {
				t.Fatalf("returned before loaned: %v", l)
			}
		}
		for _, sp := range spans[toInt64(l["item_id"])] {
			if at.Before(sp[1]) && sp[0].Before(end) {
				t.Fatalf("item %v lent twice at once", l["item_id"])
			}
		}
		spans[toInt64(l["item_id"])] = append(spans[toInt64(l["item_id"])], [2]time.Time{at, end})
		if ch := l["channel"].(string); ch != "desk" && ch != "kiosk" && ch != "app" {
			t.Fatalf("channel %q", ch)
		}
	}
	// The same seed gives the same rows.
	s2 := &memSink{rows: map[string][]scnRow{}}
	if err := newScnGen(d, 5, asOf, 1, s2, context.Background()).run(); err != nil {
		t.Fatal(err)
	}
	if len(s2.rows["loans"]) != len(s.rows["loans"]) || s2.rows["members"][7]["email"] != s.rows["members"][7]["email"] {
		t.Fatal("not reproducible")
	}
}

func absC(c cents) cents {
	if c < 0 {
		return -c
	}
	return c
}

func TestYAMLOnlyScenarioRefusals(t *testing.T) {
	for bad, want := range map[string]string{
		`"gen": "planet"`:                    "unknown gen",
		`"expr": "later + 1d"`:               "comes after this column",
		`"expr": "loaned_at + 3q"`:           "unknown unit",
		`"gen": "recent", "from": "someday"`: "is not a time",
		`"expr": "frobnicate(1)"`:            "unknown function",
	} {
		js := strings.Replace(lendingScenario, `"gen": "recent", "from": "-3y", "after": "members.joined_at"`, bad, 1)
		js = strings.Replace(js, `"expr": "oneof('desk', 'kiosk', 'app')"}]`, `"expr": "oneof('desk', 'kiosk', 'app')"}, {"name": "later", "type": "timestamp"}]`, 1)
		if _, err := parseScenario([]byte(js)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", bad, err, want)
		}
	}
	noCount := strings.Replace(lendingScenario, `"rows": 50,`, `"rows": "fifty",`, 1)
	if _, err := parseScenario([]byte(noCount)); err == nil || !strings.Contains(err.Error(), "rows must be a count") {
		t.Errorf("rows as text: %v", err)
	}
	embed := strings.Replace(lendingScenario, `{"name": "loans", "from": "loans"}`, `{"name": "loans", "from": "loans", "embed": [{"table": "members", "as": "m", "key": "id"}]}`, 1)
	if _, err := parseScenario([]byte(embed)); err == nil || !strings.Contains(err.Error(), "embedding needs") {
		t.Errorf("embed: %v", err)
	}
}

func TestScenarioExpressions(t *testing.T) {
	asOf := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	g := &scnGen{r: newRandSrc(1), asOf: asOf}
	vals := map[string]any{"a": 2.0, "t": asOf, "n": nil, "s": "x"}
	for src, want := range map[string]any{
		"a * 3 + 1":        7.0,
		"-(a - 5) / 3":     1.0,
		"t + 1d - 12h":     asOf.Add(12 * time.Hour),
		"(t + 2w) - t":     14 * 24 * time.Hour,
		"n + 1d":           nil,
		"s + 'y'":          "xy",
		"round(10 / 3, 2)": 3.33,
		"max(t, t + 1h)":   asOf.Add(time.Hour),
		"now()":            asOf,
	} {
		e, err := parseScnExpr(src)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		got, err := e.eval(func(n string) any { return vals[n] }, g)
		if err != nil || got != want {
			t.Errorf("%s = %v (%v), want %v", src, got, err, want)
		}
	}
	if _, err := parseScnExpr("t + 'a'"); err != nil {
		t.Fatal(err)
	}
	e, _ := parseScnExpr("t + 'a'")
	if _, err := e.eval(func(n string) any { return vals[n] }, g); err == nil {
		t.Error("a time plus a string should not evaluate")
	}
	for _, bad := range []string{"1 +", "(1", "normal(1)", "'open", "a $ b"} {
		if _, err := parseScnExpr(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestUserScenarioFolder(t *testing.T) {
	dir := t.TempDir()
	userScenarioDir = dir
	defer func() { userScenarioDir = "" }()
	if _, err := saveUserScenario([]byte(lendingScenario), false); err != nil {
		t.Fatal(err)
	}
	if _, err := saveUserScenario([]byte(lendingScenario), false); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("saved twice: %v", err)
	}
	if _, err := saveUserScenario([]byte(strings.Replace(lendingScenario, `"name": "lending"`, `"name": "library"`, 1)), false); err == nil {
		t.Fatal("took a built-in name")
	}
	d, err := scenarioByName("lending")
	if err != nil || !d.User {
		t.Fatalf("lending: %v %v", d, err)
	}
	os.WriteFile(dir+"/broken.yaml", []byte("{"), 0o644)
	defs, _ := scenarios()
	builtin, _ := builtinScenarios()
	if len(defs) != len(builtin)+1 {
		t.Fatalf("%d scenarios, %d built in", len(defs), len(builtin))
	}
	if err := deleteUserScenario("lending"); err != nil {
		t.Fatal(err)
	}
	if err := deleteUserScenario("library"); err == nil {
		t.Fatal("deleted a built-in scenario")
	}
}

// A scenario of your own without a mongodb: section is for MySQL and PostgreSQL, and a run on
// MongoDB is refused rather than the import.
func TestYAMLOnlyScenarioEngines(t *testing.T) {
	sqlOnly := `{"apiVersion": "dbcanvas/v1", "kind": "DataScenario", "name": "cli_check", "title": "CLI check", "database": "cli_check",
	  "tables": [
	    {"name": "shelves", "rows": 50, "columns": [{"name": "id", "type": "id"}, {"name": "label", "type": "string(20)", "unique": true, "gen": "pattern", "pattern": "SH-[0-9]{6}"}]},
	    {"name": "boxes", "rows": 200, "columns": [{"name": "id", "type": "id"}, {"name": "shelf_id", "type": "ref", "ref": "shelves.id", "distribution": "zipf"},
	      {"name": "weight_kg", "type": "decimal(6,2)", "gen": "range", "min": 1, "max": 40}]}]}`
	d, err := parseScenario([]byte(sqlOnly))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(d.Engines, ",") != "mysql,postgres" {
		t.Fatalf("engines %v", d.Engines)
	}
	if d.runsOn("postgres") != nil || d.runsOn("mysql") != nil {
		t.Fatal("refused a SQL engine")
	}
	if err := d.runsOn("mongodb"); err == nil || !strings.Contains(err.Error(), "written for MySQL and PostgreSQL, not MongoDB") {
		t.Fatalf("mongodb: %v", err)
	}
	full, err := parseScenario([]byte(lendingScenario))
	if err != nil || !slices.Contains(full.Engines, "mongodb") {
		t.Fatalf("lending: %v %v", err, full.Engines)
	}
	bad := strings.Replace(sqlOnly, `"database": "cli_check",`, `"database": "cli_check", "engines": ["oracle"],`, 1)
	if _, err := parseScenario([]byte(bad)); err == nil || !strings.Contains(err.Error(), "not mysql, postgres or mongodb") {
		t.Fatalf("oracle: %v", err)
	}
}
