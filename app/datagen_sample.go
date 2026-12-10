package main

import (
	"net/http"
	"time"
)

// datagen_sample.go — a sample data set for a node that has nothing to fill yet.
//
// A freshly deployed server has no database of its own, so the page's step 2 had nothing to
// offer. "Create a sample schema" makes dbcanvas_sample with customers and orders — the
// starter scenario (catalog/scenarios/starter.yaml), filled at scale 1 — and opens it.
// When dbcanvas_sample already exists nothing changes: it never drops or alters a database.

const sampleDB = "dbcanvas_sample"

// handleDataGenSampleSchema creates the sample data set, waits for it, and says where it is.
func (a *App) handleDataGenSampleSchema(w http.ResponseWriter, r *http.Request) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return
	}
	nid := r.PathValue("nid")
	c, ok := a.dgConnFor(st, nid)
	if !ok {
		writeErr(w, http.StatusConflict, "node is not running, or is not a database the Data Generator can target")
		return
	}
	d, err := scenarioByName("starter")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	tables := []string{"customers", "orders"}
	t, err := a.scnTarget(r.Context(), c, sampleDB)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if t.Exists && !t.Empty {
		writeJSON(w, http.StatusOK, map[string]any{"database": sampleDB, "tables": tables, "existed": true})
		return
	}
	q := scnRequest{Scenario: "starter", Database: sampleDB, Scale: 1}
	if err := q.normalize(d); err != nil {
		writeDGErr(w, err)
		return
	}
	j := a.startScenario(st, nid, c, d, q, t)
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		if s := j.snapshot(); s.Status != "running" {
			if s.Status != "done" {
				writeErr(w, http.StatusInternalServerError, "creating the sample data set failed: "+s.Message)
				return
			}
			break
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"database": sampleDB, "tables": tables, "jobId": j.ID})
}
