package main

import (
	"strings"
	"testing"
)

// data: takes the short form and a map, and both reach parseStackFile through up's flags too.
func TestStackFileData(t *testing.T) {
	sf, err := parseStackFile([]byte(`
apiVersion: dbcanvas/v1
kind: Stack
name: lab
nodes: ["ps"]
data:
  - ps-01=library:scale=5,seed=42
  - {node: pg-01, scenario: ecommerce, scale: 0.5, db: shop, asOf: "2026-12-01"}
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(sf.Data) != 2 || sf.Data[0] != (stackData{Node: "ps-01", Scenario: "library", Scale: 5, Seed: 42}) ||
		sf.Data[1] != (stackData{Node: "pg-01", Scenario: "ecommerce", Scale: 0.5, Database: "shop", AsOf: "2026-12-01"}) {
		t.Fatalf("%+v", sf.Data)
	}
	if got := sf.Data[0].String(); got != "library on ps-01 (scale 5, seed 42)" {
		t.Errorf("%q", got)
	}
	raw, err := composeStackFile("lab", []string{"ps"}, "", nil, "ps-01=hr:seed=7")
	if err != nil {
		t.Fatal(err)
	}
	if sf, err := parseStackFile(raw); err != nil || len(sf.Data) != 1 || sf.Data[0].Scenario != "hr" || sf.Data[0].Seed != 7 {
		t.Fatalf("%v %+v", err, sf.Data)
	}
	for _, bad := range []string{"ps-01", "ps-01=library:size=5", "ps-01=library:scale=x", "=library", "ps-01=library:asOf=yesterday"} {
		if _, err := parseDataShort(bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
	if _, err := parseStackFile([]byte("name: lab\nnodes: [ps]\ndata: {node: ps-01}\n")); err == nil || !strings.Contains(err.Error(), "data is a list") {
		t.Errorf("a map for data: %v", err)
	}
}
