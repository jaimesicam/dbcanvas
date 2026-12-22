package main

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The table is the page's as well: web/smoke/dbx-editor.jsx runs dbxSplit.js against it.
func TestDexSplitTable(t *testing.T) {
	raw, err := os.ReadFile("testdata/dexsplit.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name    string
		Engines []string
		Src     string
		Want    []string
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) < 30 {
		t.Fatalf("%d cases, %v", len(cases), err)
	}
	for _, c := range cases {
		for _, e := range c.Engines {
			var got []string
			for _, st := range dexSplitFor(e, c.Src) {
				got = append(got, st.Text)
				if !strings.HasPrefix(c.Src[st.Offset:], st.Text) {
					t.Errorf("%s (%s): %q does not start at %d", c.Name, e, st.Text, st.Offset)
				}
			}
			if !reflect.DeepEqual(got, c.Want) {
				t.Errorf("%s (%s)\n got %q\nwant %q", c.Name, e, got, c.Want)
			}
			// The Query Runner reads the same script as the same statements.
			steps, err := qrParseScriptFor(e, c.Src)
			var qr []string
			for _, s := range steps {
				qr = append(qr, s.SQL)
			}
			if err != nil || !reflect.DeepEqual(qr, c.Want) {
				t.Errorf("%s (%s): the Query Runner reads %q, %v", c.Name, e, qr, err)
			}
		}
	}
}

func TestDexSplitVerbs(t *testing.T) {
	for src, want := range map[string]string{
		"/*!40101 SET NAMES utf8 */": "SET", "# note\nDROP TABLE t": "DROP", "/*!50000 INSERT INTO t */ SELECT 1": "INSERT",
		"/* a */ -- b\n/*! DROP TABLE t */": "DROP", "/* a */ SELECT 1 /*!50000 , 2 */": "SELECT", "(SELECT 1)": "SELECT",
	} {
		if st := dexSplitFor(dexMySQL, src); len(st) != 1 || st[0].Verb != want {
			t.Errorf("%q: %+v, want %s", src, st, want)
		}
	}
	// What a read-only PostgreSQL would run is what it is judged by.
	if e := dexReadOnlyRefusal(dexPostgres, `SELECT 'a\'; DROP TABLE t; --'`); e == nil || !strings.Contains(e.Message, "DROP") {
		t.Errorf("the DROP is not seen: %+v", e)
	}
}

func TestDexSplitPauses(t *testing.T) {
	steps, err := qrParseScriptFor(dexMySQL, "-- @sleep 1s\nSELECT '\n-- @sleep x\n';\n-- @sleep 2s\nSELECT 2\n-- @sleep 3s")
	if err != nil || len(steps) != 5 || steps[0].Sleep == 0 || steps[1].Verb != "SELECT" || steps[2].Sleep.Seconds() != 2 || steps[3].SQL != "SELECT 2" || steps[4].Sleep.Seconds() != 3 {
		t.Fatalf("%+v %v", steps, err)
	}
}

func TestDexSplitLong(t *testing.T) {
	src := "INSERT INTO t VALUES " + strings.Repeat("(1, 'd', data, delta), ", 200000) + "(1)"
	if n := len(dexSplitFor(dexMySQL, src)); n != 1 {
		t.Fatal(n)
	}
}

func TestDexSplitLiveMySQL(t *testing.T) {
	ad := dexSplitLive(t, dexMySQL)
	res, err := ad.Query(context.Background(), dexQueryRequest{Limit: 10, SQL: `CREATE DATABASE IF NOT EXISTS editor_split; USE editor_split;
DROP PROCEDURE IF EXISTS p;
DELIMITER //
CREATE PROCEDURE p(IN n INT)
BEGIN
  DECLARE i INT DEFAULT 0; -- a note;
  WHILE i < n DO SET i = i + 1; END WHILE;
  SELECT i AS total;
END//
DELIMITER ;
CALL p(3); -- done
DROP DATABASE editor_split;
-- nothing after`})
	if err != nil || res.Error != nil || len(res.Sets) != 6 {
		t.Fatalf("%v %+v, %d sets", err, res.Error, len(res.Sets))
	}
	if got := dexStr(res.Sets[4].Rows[0][0]); got != "3" {
		t.Errorf("CALL answered %q", got)
	}
}

func TestDexSplitLivePostgres(t *testing.T) {
	ad := dexSplitLive(t, dexPostgres)
	res, err := ad.Query(context.Background(), dexQueryRequest{Limit: 10, SQL: `CREATE SCHEMA editor_split;
CREATE FUNCTION editor_split.f(a int) RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1; SELECT CASE WHEN a > 1 THEN 5 # 1 END; END;
SELECT editor_split.f(2), 'C:\', E'it\'s;', $$ ; $$;
DROP SCHEMA editor_split CASCADE`})
	if err != nil || res.Error != nil || len(res.Sets) != 4 {
		t.Fatalf("%v %+v, %d sets", err, res.Error, len(res.Sets))
	}
	if r := res.Sets[2].Rows[0]; dexStr(r[0]) != "4" || dexStr(r[1]) != `C:\` || dexStr(r[2]) != "it's;" {
		t.Errorf("answered %v", r)
	}
}

func dexSplitLive(t *testing.T, engine string) dexAdapter {
	a, tg := dexLive(t, engine)
	ad, err := a.dexOpen(context.Background(), tg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ad.Close() })
	return ad
}
