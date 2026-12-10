package main

import (
	"testing"

	"sigs.k8s.io/yaml"
)

// A template is found by its table's shape, a second save under the same name replaces the
// first, and it survives a round trip through its YAML export.
func TestDataGenTemplates(t *testing.T) {
	s, err := OpenStore(t.TempDir() + "/tpl.db")
	if err != nil {
		t.Fatal(err)
	}
	cols := []dgColumn{{Name: "id", DataType: "bigint"}, {Name: "email", DataType: "varchar(255)"}}
	sig := templateSignature("postgres", cols)
	if sig == templateSignature("mysql", cols) || sig == templateSignature("postgres", cols[:1]) {
		t.Fatal("the signature must depend on the engine and the columns")
	}
	if sig != templateSignature("postgres", []dgColumn{{Name: "id", DataType: "BIGINT"}, {Name: "email", DataType: "varchar(255)"}}) {
		t.Fatal("the signature must not depend on the type's case")
	}
	tpl := dgTemplate{Name: "people", Engine: "postgres", Signature: sig, Table: "app.users",
		Columns: []dgColConfig{{Name: "email", Generator: "email"}, {Name: "id", Generator: "default"}}, Rows: 5000}
	if err := tpl.validate(); err != nil {
		t.Fatal(err)
	}
	first, err := s.SaveDataGenTemplate(tpl)
	if err != nil {
		t.Fatal(err)
	}
	tpl.Rows = 7000
	second, err := s.SaveDataGenTemplate(tpl)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Fatalf("the same name and shape should replace: %s then %s", first.ID, second.ID)
	}
	list, _ := s.DataGenTemplates("postgres", sig)
	if len(list) != 1 || list[0].Rows != 7000 {
		t.Fatalf("list %+v", list)
	}
	if other, _ := s.DataGenTemplates("postgres", templateSignature("postgres", cols[:1])); len(other) != 0 {
		t.Fatalf("another shape should not see it: %+v", other)
	}
	got, ok, _ := s.DataGenTemplate(first.ID)
	got.ID, got.UpdatedAt = "", ""
	b, err := yaml.Marshal(got)
	if err != nil || !ok {
		t.Fatal(err)
	}
	var back dgTemplate
	if err := yaml.UnmarshalStrict(b, &back); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if back.Name != "people" || back.Kind != dgTemplateKind || len(back.Columns) != 2 || back.Columns[0].Generator != "email" {
		t.Fatalf("round trip: %+v", back)
	}
	if ok, _ := s.DeleteDataGenTemplate(first.ID); !ok {
		t.Fatal("delete")
	}
	bad := dgTemplate{Name: "x", Engine: "oracle", Signature: sig, Columns: tpl.Columns}
	if bad.validate() == nil {
		t.Fatal("an unknown engine should be refused")
	}
}
