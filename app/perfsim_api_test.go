package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// Every built-in scenario reads, names only what it needs, and turns into
// JSON the sim accepts once its values are given.
func TestPerfSimLibraryScenariosRead(t *testing.T) {
	lib, err := perfSimLibrary()
	if err != nil {
		t.Fatal(err)
	}
	if len(lib) < 10 {
		t.Fatalf("%d scenarios", len(lib))
	}
	for _, s := range lib {
		if s.Title == "" || s.Description == "" || len(s.Engines) == 0 {
			t.Errorf("%s: title, description and engines are required", s.Name)
		}
		src, err := perfSimLibraryYAML(s.Name)
		if err != nil {
			t.Fatal(err)
		}
		q := "/x?library=" + s.Name
		for k := range s.Vars {
			v := "db-2"
			switch k {
			case "rate", "max":
				v = "500"
			case "p99":
				v = "100ms"
			}
			q += "&set=" + k + "=" + v
		}
		r := httptest.NewRequest("POST", q, nil)
		out, err := perfSimScenarioBody(r)
		if err != nil {
			t.Errorf("%s: %v", s.Name, err)
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(out, &m); err != nil {
			t.Errorf("%s: %v", s.Name, err)
		}
		for _, k := range []string{"engines", "vars", "topologies"} {
			if _, ok := m[k]; ok {
				t.Errorf("%s: %s sent to the sim", s.Name, k)
			}
		}
		// A ${var} the scenario uses must be declared in vars.
		for _, ref := range perfSimVarRef.FindAllStringSubmatch(string(src), -1) {
			if _, ok := s.Vars[ref[1]]; !ok {
				t.Errorf("%s: uses ${%s} without declaring it in vars", s.Name, ref[1])
			}
		}
	}
}

func TestPerfSimScenarioFriendlySpellings(t *testing.T) {
	src := `
name: t
workload: {model: open, rate: 400/s, timeout: 2s, retries: {policy: backoff, max: 3}, shape: {kind: ramp, to: "800", secs: 60}}
objectives: {p99: 50ms, errors: 0.5%, lag: 5s}
steps:
  - {at: 10s, start: netlat, members: ["a,b"], params: {ms: "100"}}
`
	out, err := perfSimScenarioJSON([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Workload struct {
			Rate      float64        `json:"rate"`
			TimeoutMs float64        `json:"timeoutMs"`
			Retry     map[string]any `json:"retry"`
			Shape     map[string]any `json:"shape"`
		} `json:"workload"`
		Objectives map[string]float64 `json:"objectives"`
		Steps      []struct {
			Members []string       `json:"members"`
			Params  map[string]any `json:"params"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if m.Workload.Rate != 400 || m.Workload.TimeoutMs != 2000 || m.Workload.Retry["policy"] != "backoff" || m.Workload.Shape["to"] != 800.0 {
		t.Errorf("workload %+v", m.Workload)
	}
	if m.Objectives["p99Ms"] != 50 || m.Objectives["errPct"] != 0.5 || m.Objectives["lagS"] != 5 {
		t.Errorf("objectives %v", m.Objectives)
	}
	if len(m.Steps[0].Members) != 2 || m.Steps[0].Params["ms"] != 100.0 {
		t.Errorf("step %+v", m.Steps[0])
	}
}

func TestPerfSimScenarioNeedsItsValues(t *testing.T) {
	r := httptest.NewRequest("POST", "/x?library=replica-stop-applier&set=replica=r2", nil)
	_, err := perfSimScenarioBody(r)
	if err == nil || !strings.Contains(err.Error(), "control") {
		t.Errorf("a missing value was not named: %v", err)
	}
	r = httptest.NewRequest("POST", "/x?library=replica-stop-applier&set=replica=r2%27%5D", nil)
	if _, err := perfSimScenarioBody(r); err == nil {
		t.Error("a value that breaks out of its quotes was accepted")
	}
	r = httptest.NewRequest("POST", "/x?library=../etc", nil)
	if _, err := perfSimScenarioBody(r); err == nil {
		t.Error("a path was accepted as a scenario name")
	}
}
