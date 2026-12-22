package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
)

func TestDexParams(t *testing.T) {
	s := newTestApp(t).store
	keep := func(stmt string, p map[string]dexParamValue) {
		t.Helper()
		if err := s.DexParamsKeep(dexMySQL, stmt, p); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 12 {
		keep("SELECT 1", map[string]dexParamValue{"id": {Value: fmt.Sprint(i)}})
	}
	keep("SELECT 1", map[string]dexParamValue{"id": {Value: "7"}, "empty": {}, "api_token": {Value: "x"}, "bad name": {Value: "x"}})
	keep("CREATE USER u IDENTIFIED BY 'hush'", map[string]dexParamValue{"p": {Value: "hush"}})
	got, err := s.DexParams([]string{"id", "p", "empty", "api_token", "bad name"})
	if err != nil || len(got) != 1 || len(got["id"]) != dexParamKeep || got["id"][0].Value != "7" || got["id"][1].Value != "11" {
		t.Fatalf("%v %+v", err, got)
	}
	if err := s.DexParamsClear(); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.DexParams([]string{"id"}); len(got) != 0 {
		t.Errorf("kept after the history was cleared: %+v", got)
	}
}

// The page (web/src/lib/dbxParams.js) runs the same cases.
func TestDexParamsAgree(t *testing.T) {
	var cases []struct {
		Name, Engine, Src, Want string
		Names                   []string
		Params                  map[string]any
		Types                   map[string]string
	}
	if err := json.Unmarshal(dexMust(os.ReadFile("testdata/dexparams.json")), &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		var names []string
		for _, p := range dexNbParams(c.Engine, c.Src) {
			if n := c.Src[p[0]+1 : p[1]]; !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		if !slices.Equal(names, c.Names) {
			t.Errorf("%s (%s): found %q, want %q", c.Name, c.Engine, names, c.Names)
		}
		if got, _ := dexNbFill(&dexNbCell{Engine: c.Engine, Text: c.Src, Params: c.Params, ParamTypes: c.Types}); got != c.Want {
			t.Errorf("%s (%s):\n got %s\nwant %s", c.Name, c.Engine, got, c.Want)
		}
	}
	// What is written in reads back as the value.
	const odd = "a \"b\" \\ \n\t\x01 'c' \u00e9"
	if a, err := dexSplitCommand("SET k " + dexNbLiteral(dexValkey, odd, "text", false)); err != nil || len(a) != 3 || a[2] != odd {
		t.Errorf("Valkey reads %q, %v", a, err)
	}
	if v := (&dexShParser{src: dexNbLiteral(dexMongoDB, odd, "text", false)}).value(); v != odd {
		t.Errorf("MongoDB reads %q", v)
	}
	// So does the filter box when MongoDB does it (web/src/lib/dbxMongoShape.js), dates and numbers too.
	if _, err := dexShParse(`db.o.find({ $and: [{a: 1}, { $or: [{ $expr: { $regexMatch: { input: { $convert: { input: "$n", to: "string", onError: "", onNull: "" } }, regex: "x\\.", options: "i" } } }, { s: { $regex: "x\\.", $options: "i" } }] }] }).sort({ n: -1 })`); err != nil {
		t.Error(err)
	}
}
