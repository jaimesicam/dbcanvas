package main

import "testing"

// "Create a sample schema" is the starter scenario, into the database the sample always had.
func TestSampleIsTheStarterScenario(t *testing.T) {
	d, err := scenarioByName("starter")
	if err != nil {
		t.Fatal(err)
	}
	if d.Database != sampleDB {
		t.Errorf("starter's database is %q, want %q", d.Database, sampleDB)
	}
	for _, name := range []string{"customers", "orders"} {
		if d.byName[name] == nil {
			t.Errorf("starter has no %s table", name)
		}
	}
}
