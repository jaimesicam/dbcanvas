package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// A VECTOR value arrives as little-endian float32s and is shown as the text TO_VECTOR reads.
func TestDexVectorText(t *testing.T) {
	// [0.1,0.2,0.3] as Percona Server 9.7 sends it (HEX(embedding) = CDCCCC3DCDCC4C3E9A99993E).
	b := []byte{0xcd, 0xcc, 0xcc, 0x3d, 0xcd, 0xcc, 0x4c, 0x3e, 0x9a, 0x99, 0x99, 0x3e}
	if s, ok := dexVectorText(b); !ok || s != "[0.1,0.2,0.3]" {
		t.Errorf("got %q %v", s, ok)
	}
	if s, ok := dexVectorText(nil); !ok || s != "[]" {
		t.Errorf("empty: %q %v", s, ok)
	}
	if _, ok := dexVectorText([]byte{1, 2, 3}); ok {
		t.Error("3 bytes is not a vector")
	}
}

// An edit to a VECTOR column goes through TO_VECTOR, on MySQL only.
func TestDexMutationVector(t *testing.T) {
	detail := dexObjectDetail{
		Columns: []dexColumnInfo{{Name: "id", Type: "bigint unsigned", Key: "PRI"}, {Name: "e", Type: "vector(3)"}},
		Indexes: []dexIndexInfo{{Name: "PRIMARY", Columns: []string{"id"}, Unique: true, Primary: true}},
	}
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	m, err := dexBuildMutation(dexMySQL, detail, "`v`.`docs`", dexMutateRequest{Op: "update",
		Values: map[string]json.RawMessage{"e": raw(`"[1,2,3]"`)}, Identity: map[string]json.RawMessage{"id": raw(`7`)}})
	if err != nil {
		t.Fatal(err.Message)
	}
	if m.SQL != "UPDATE `v`.`docs` SET `e` = TO_VECTOR(?) WHERE `id` = ?" {
		t.Errorf("update SQL: %s", m.SQL)
	}
	m, err = dexBuildMutation(dexMySQL, detail, "`v`.`docs`", dexMutateRequest{Op: "insert",
		Values: map[string]json.RawMessage{"id": raw(`8`), "e": raw(`"[1,2,3]"`)}})
	if err != nil {
		t.Fatal(err.Message)
	}
	if m.SQL != "INSERT INTO `v`.`docs` (`id`, `e`) VALUES (?, TO_VECTOR(?))" || !strings.Contains(m.Preview, "TO_VECTOR('[1,2,3]')") {
		t.Errorf("insert: %s / %s", m.SQL, m.Preview)
	}
	// PostgreSQL's numbered placeholders are unchanged.
	m, err = dexBuildMutation(dexPostgres, dexObjectDetail{Columns: []dexColumnInfo{{Name: "a", Type: "int"}, {Name: "b", Type: "text"}}},
		`"public"."t"`, dexMutateRequest{Op: "insert", Values: map[string]json.RawMessage{"a": raw(`1`), "b": raw(`"x"`)}})
	if err != nil || m.SQL != `INSERT INTO "public"."t" ("a", "b") VALUES ($1, $2)` {
		t.Errorf("postgres insert: %v %s", err, m.SQL)
	}
}
