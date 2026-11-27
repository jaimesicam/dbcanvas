package main

import (
	"strings"
	"testing"
)

// The sample schema only ever adds: every CREATE is IF NOT EXISTS (the PostgreSQL database is
// checked first in createSampleSchema), nothing drops or alters, and both tables have a primary
// key so a PXC node in strict mode takes them.
func TestSampleTablesOnlyAdd(t *testing.T) {
	for _, eng := range []string{"mysql", "postgres"} {
		sql := strings.ToUpper(sampleTables(eng))
		for _, bad := range []string{"DROP ", "ALTER ", "TRUNCATE ", "DELETE "} {
			if strings.Contains(sql, bad) {
				t.Errorf("%s: sample SQL contains %q", eng, bad)
			}
		}
		if n := strings.Count(sql, "CREATE TABLE IF NOT EXISTS"); n != 2 {
			t.Errorf("%s: %d CREATE TABLE IF NOT EXISTS, want 2", eng, n)
		}
		if strings.Count(sql, "CREATE TABLE") != 2 {
			t.Errorf("%s: a CREATE TABLE without IF NOT EXISTS", eng)
		}
		if strings.Count(sql, "PRIMARY KEY") != 2 {
			t.Errorf("%s: both tables need a primary key", eng)
		}
		if !strings.Contains(sql, "REFERENCES CUSTOMERS(ID)") {
			t.Errorf("%s: orders does not reference customers", eng)
		}
	}
	if !strings.Contains(sampleTables("mysql"), "CREATE DATABASE IF NOT EXISTS "+sampleDB) {
		t.Error("mysql: the database is not created if missing")
	}
}
