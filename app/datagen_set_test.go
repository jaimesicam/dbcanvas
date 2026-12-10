package main

import (
	"strings"
	"testing"
)

// setTable builds a table for orderSet with the given foreign keys ("parent" or "parent?"
// for a nullable one), all inside the set.
func setTable(name string, rows int64, parents ...string) *dgSetTablePlan {
	t := &dgSetTablePlan{Schema: "s", Table: name, Rows: rows}
	for _, p := range parents {
		nullable := strings.HasSuffix(p, "?")
		p = strings.TrimSuffix(p, "?")
		t.Parents = append(t.Parents, dgSetEdge{Constraint: name + "_" + p + "_fk", Key: "s." + name + "." + name + "_" + p + "_fk",
			Parent: "s." + p, Columns: []string{p + "_id"}, Nullable: nullable, InSet: true, Ratio: 5})
	}
	return t
}

func setOrder(p *dgSetPlan) string {
	var names []string
	for _, t := range p.Tables {
		names = append(names, t.Table)
	}
	return strings.Join(names, " ")
}

func TestSetOrdersParentsFirstAndSizesByRatio(t *testing.T) {
	// Listed children first on purpose.
	sel := []*dgSetTablePlan{
		setTable("assignments", 0, "employees", "projects"),
		setTable("projects", 0, "departments"),
		setTable("employees", 0, "departments"),
		setTable("departments", 0),
	}
	p := &dgSetPlan{}
	orderSet(p, sel, 20)
	if got := setOrder(p); got != "departments projects employees assignments" {
		t.Fatalf("order %q", got)
	}
	want := map[string]int64{"departments": 20, "projects": 100, "employees": 100, "assignments": 500}
	for _, tb := range p.Tables {
		if tb.Rows != want[tb.Table] {
			t.Errorf("%s: %d rows, want %d", tb.Table, tb.Rows, want[tb.Table])
		}
	}
	if p.Total != 720 {
		t.Errorf("total %d", p.Total)
	}
}

func TestSetBreaksACycleAtTheNullableKey(t *testing.T) {
	sel := []*dgSetTablePlan{
		setTable("departments", 0, "employees?"), // manager_id, nullable
		setTable("employees", 0, "departments"),  // NOT NULL
	}
	p := &dgSetPlan{}
	orderSet(p, sel, 10)
	if got := setOrder(p); got != "departments employees" || len(p.Refused) != 0 {
		t.Fatalf("order %q, refused %v", got, p.Refused)
	}
	if !p.Tables[0].Parents[0].Deferred || p.Tables[1].Parents[0].Deferred {
		t.Fatalf("the nullable key should be the deferred one: %+v", p.Tables)
	}
	if p.Tables[1].Rows != 50 {
		t.Errorf("employees %d rows, want 50", p.Tables[1].Rows)
	}
}

func TestSetRefusesACycleWithNoNullableKey(t *testing.T) {
	sel := []*dgSetTablePlan{setTable("a", 0, "b"), setTable("b", 0, "a"), setTable("c", 0)}
	p := &dgSetPlan{}
	orderSet(p, sel, 10)
	if len(p.Refused) != 2 || p.problem() == "" {
		t.Fatalf("refused %v, problem %q", p.Refused, p.problem())
	}
	if !strings.Contains(p.problem(), "a_b_fk") || !strings.Contains(p.problem(), "b_a_fk") {
		t.Errorf("the problem should name both constraints: %s", p.problem())
	}
}

func TestSetKeepsGivenCountsAndPerKeyRatios(t *testing.T) {
	parent := setTable("customers", 300)
	child := setTable("orders", 0, "customers")
	child.Parents[0].Ratio = 2.5
	p := &dgSetPlan{}
	orderSet(p, []*dgSetTablePlan{child, parent}, 1000)
	if parent.Rows != 300 || child.Rows != 750 {
		t.Fatalf("customers %d, orders %d", parent.Rows, child.Rows)
	}
}
