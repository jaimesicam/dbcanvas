package main

import "testing"

func TestLiteralValues(t *testing.T) {
	for _, c := range []struct {
		engine, lit string
		kind        litKind
		val         string
	}{
		{"postgres", "NULL", litNull, ""},
		{"postgres", "-12.5", litNumber, "-12.5"},
		{"postgres", "1e+06", litNumber, "1e+06"},
		{"postgres", "true", litBool, "true"},
		{"postgres", "'O''Brien'", litString, "O'Brien"},
		{"postgres", `'{"a":1}'::jsonb`, litString, `{"a":1}`},
		{"postgres", "B'0101'", litString, "0101"},
		{"mysql", "b'0101'", litExpr, "b'0101'"},
		{"mysql", `'C:\\temp ''x'''`, litString, `C:\temp 'x'`},
		{"postgres", "ST_GeomFromText('POINT(1 2)', 4326)", litExpr, "ST_GeomFromText('POINT(1 2)', 4326)"},
		{"postgres", "ARRAY[1,2]::int[]", litExpr, "ARRAY[1,2]::int[]"},
		{"postgres", "DEFAULT", litExpr, "DEFAULT"},
		{"postgres", "'a' || 'b'", litExpr, "'a' || 'b'"},
		{"postgres", "'open", litExpr, "'open"},
	} {
		k, v := litValue(c.engine, c.lit)
		if k != c.kind || v != c.val {
			t.Errorf("%s %s: %v %q, want %v %q", c.engine, c.lit, k, v, c.kind, c.val)
		}
	}
	got, ok := csvRows("postgres", [][]string{{"1", "NULL", "'say \"hi\"'", "''"}})
	if !ok || got != "\"1\",,\"say \"\"hi\"\"\",\"\"\n" {
		t.Errorf("postgres csv: %q", got)
	}
	got, ok = csvRows("mysql", [][]string{{"1", "NULL", "true"}})
	if !ok || got != "\"1\",NULL,\"1\"\n" {
		t.Errorf("mysql csv: %q", got)
	}
	if _, ok := csvRows("postgres", [][]string{{"1", "now()"}}); ok {
		t.Error("an expression went into CSV")
	}
}
