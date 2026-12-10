package core

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"log"
	"net/http"
	"strconv"
	"time"
)

// State is what the browser polls once a second. Points after since are sent,
// so the first poll (since=0) fills the timeline and later ones add one second.
type State struct {
	Ready     bool                `json:"ready"`
	InitErr   string              `json:"initErr,omitempty"`
	Now       int64               `json:"now"`
	Info      TargetInfo          `json:"info"`
	Threads   int                 `json:"threads"`
	Members   []Member            `json:"members"`
	Points    []Point             `json:"points"`
	Bands     []Band              `json:"bands"`
	Events    []Event             `json:"events"`
	Active    []ActiveState       `json:"active"`
	Baseline  *Baseline           `json:"baseline"`
	Datasets  []Dataset           `json:"datasets"`
	Prep      *prepState          `json:"prep"`
	TableSets *tableSetState      `json:"tableSets"`
	Recording *int64              `json:"recording"`
	Runs      []RunSummary        `json:"runs"`
	Dials     []Dial              `json:"dials"`
	Params    map[string]Params   `json:"params"`
	Targets   map[string][]string `json:"targets"`
	// Added with the load engine.
	Workload   WorkloadSpec    `json:"workload"`
	Profiles   []Profile       `json:"profiles"`
	Objectives Objectives      `json:"objectives"`
	Impacts    []Impact        `json:"impacts"`
	Scenario   *ScenarioResult `json:"scenario,omitempty"`
	LastErr    string          `json:"lastErr,omitempty"`
	Version    string          `json:"version"`
}

type ActiveState struct {
	ID      string    `json:"id"`
	Label   string    `json:"label"`
	Targets []string  `json:"targets"`
	Start   int64     `json:"start"`
	Hold    int       `json:"hold"`
	Params  Params    `json:"params"`
	Status  RunStatus `json:"status"`
	Color   int       `json:"color"`
	Seq     int       `json:"seq"`
}

func (h *Hub) State(since int64) State {
	h.mu.Lock()
	defer h.mu.Unlock()
	info, dials := h.info, h.dials
	if h.ready {
		// Both are cheap and change with the topology (a failover moves the writer).
		info, dials = h.eng.Info(), h.allDials()
	}
	s := State{Ready: h.ready, InitErr: h.initErr, Now: time.Now().Unix(), Info: info,
		Threads: h.settings.Threads, Members: h.members, Baseline: h.baseline, Datasets: h.datasets,
		Prep: h.prep, TableSets: h.tableSetStateLocked(), Runs: h.runs, Dials: dials, Params: h.settings.Params, Targets: h.settings.Targets,
		Bands: append([]Band(nil), h.bands...)}
	for _, p := range h.points {
		if p.T > since {
			s.Points = append(s.Points, p)
		}
	}
	ev := h.events
	if len(ev) > 80 {
		ev = ev[len(ev)-80:]
	}
	s.Events = append([]Event(nil), ev...)
	for _, a := range h.active {
		s.Active = append(s.Active, ActiveState{ID: a.dial.ID, Label: a.label, Targets: a.targets, Start: a.start.Unix(),
			Hold: a.hold, Params: a.params, Status: a.run.Status(), Color: a.band.Color, Seq: a.band.Seq})
	}
	if h.recording != nil {
		t := h.recording.start.Unix()
		s.Recording = &t
	}
	s.Workload, s.Profiles, s.Objectives, s.Version = h.work.Spec(), Profiles, h.settings.Objectives, Version
	s.Impacts = h.impactsLocked()
	s.LastErr = h.lastErr
	scen := h.scen
	h.mu.Unlock()
	if scen != nil {
		r := scen.result()
		r.Scenario = nil
		s.Scenario = &r
	}
	h.mu.Lock()
	return s
}

// Routes is the sim's HTTP API and its embedded dashboard.
func (h *Hub) Routes(static fs.FS) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		writeJSON(w, h.State(since))
	})
	mux.HandleFunc("POST /api/dials/{id}/start", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Params  Params   `json:"params"`
			Targets []string `json:"targets"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			httpErr(w, 400, "invalid request body")
			return
		}
		if err := h.Start(r.PathValue("id"), in.Params, in.Targets); err != nil {
			httpErr(w, 409, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/dials/{id}/params", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Params Params `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			httpErr(w, 400, "invalid request body")
			return
		}
		if err := h.Update(r.PathValue("id"), in.Params); err != nil {
			httpErr(w, 409, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/dials/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		if err := h.Stop(r.PathValue("id"), "user"); err != nil {
			httpErr(w, 409, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/stop-all", func(w http.ResponseWriter, r *http.Request) {
		n := h.StopAll("all")
		if n > 0 {
			h.event("warn", "Stop all: every stressor off, every lock and pause released")
		}
		writeJSON(w, map[string]int{"stopped": n})
	})
	mux.HandleFunc("POST /api/threads", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Threads int `json:"threads"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			httpErr(w, 400, "invalid request body")
			return
		}
		h.SetThreads(in.Threads)
		writeJSON(w, map[string]int{"threads": h.work.Threads()})
	})
	mux.HandleFunc("POST /api/baseline", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, h.SetBaseline()) })
	mux.HandleFunc("POST /api/workload", func(w http.ResponseWriter, r *http.Request) {
		var in WorkloadSpec
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			httpErr(w, 400, "invalid request body")
			return
		}
		got, err := h.SetWorkload(in)
		if err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		writeJSON(w, got)
	})
	mux.HandleFunc("POST /api/objectives", func(w http.ResponseWriter, r *http.Request) {
		var in Objectives
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			httpErr(w, 400, "invalid request body")
			return
		}
		if err := h.SetObjectives(in); err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		writeJSON(w, in)
	})
	mux.HandleFunc("POST /api/scenarios/run", func(w http.ResponseWriter, r *http.Request) {
		var in Scenario
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			httpErr(w, 400, "scenario: "+err.Error())
			return
		}
		res, err := h.RunScenario(in)
		if err != nil {
			httpErr(w, 409, err.Error())
			return
		}
		writeJSON(w, res)
	})
	mux.HandleFunc("POST /api/scenarios/check", func(w http.ResponseWriter, r *http.Request) {
		var in Scenario
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			httpErr(w, 400, "scenario: "+err.Error())
			return
		}
		if _, err := h.validateScenario(&in); err != nil {
			httpErr(w, 400, err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true, "scenario": in})
	})
	mux.HandleFunc("GET /api/scenarios/current", func(w http.ResponseWriter, r *http.Request) {
		s := h.ScenarioState()
		if s == nil {
			httpErr(w, 404, "no scenario has run")
			return
		}
		writeJSON(w, s)
	})
	mux.HandleFunc("POST /api/scenarios/stop", func(w http.ResponseWriter, r *http.Request) {
		if err := h.StopScenario(); err != nil {
			httpErr(w, 409, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		ev := h.EventsSince(since)
		if ev == nil {
			ev = []Event{}
		}
		writeJSON(w, ev)
	})
	mux.HandleFunc("GET /api/runs", func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		runs := append([]RunSummary{}, h.runs...)
		h.mu.Unlock()
		writeJSON(w, runs)
	})
	mux.HandleFunc("GET /api/heatmap", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, h.Heatmap())
	})
	mux.HandleFunc("POST /api/datasets/prepare", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			GB float64 `json:"gb"`
			PK bool    `json:"pk"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			httpErr(w, 400, "invalid request body")
			return
		}
		if err := h.Prepare(in.GB, in.PK); err != nil {
			httpErr(w, 409, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/datasets/cancel", func(w http.ResponseWriter, r *http.Request) {
		h.CancelPrepare()
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/datasets/{name}/drop", func(w http.ResponseWriter, r *http.Request) {
		if err := h.Drop(r.PathValue("name")); err != nil {
			httpErr(w, 409, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/tablesets", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			DB     string `json:"db"`
			Tables int    `json:"tables"`
			Rows   int    `json:"rows"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			httpErr(w, 400, "invalid request body")
			return
		}
		if err := h.CreateTableSet(in.DB, in.Tables, in.Rows); err != nil {
			httpErr(w, 409, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/tablesets/{db}/drop", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Mode string `json:"mode"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if err := h.DropTableSet(r.PathValue("db"), in.Mode); err != nil {
			httpErr(w, 409, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/tablesets/cancel", func(w http.ResponseWriter, r *http.Request) {
		h.CancelTableSet()
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/sessions", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		ss, err := h.Sessions(ctx)
		if err != nil {
			httpErr(w, 502, err.Error())
			return
		}
		if ss == nil {
			ss = []Session{}
		}
		writeJSON(w, ss)
	})
	mux.HandleFunc("POST /api/record/start", func(w http.ResponseWriter, r *http.Request) {
		if err := h.RecordStart(); err != nil {
			httpErr(w, 409, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/record/stop", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name string `json:"name"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		s, err := h.RecordStop(in.Name)
		if err != nil {
			httpErr(w, 409, err.Error())
			return
		}
		writeJSON(w, s)
	})
	mux.HandleFunc("GET /api/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		b, err := h.RunJSON(r.Context(), r.PathValue("id"))
		if err != nil {
			httpErr(w, 404, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("download") != "" {
			w.Header().Set("Content-Disposition", `attachment; filename="perfsim-run-`+r.PathValue("id")+`.json"`)
		}
		w.Write(b)
	})
	// A run as a page, and two runs compared. The runs can come in the body
	// (DBCanvas sends them from its archive, from any stack) or by id from
	// this sim's own.
	mux.HandleFunc("GET /api/runs/{id}/report", func(w http.ResponseWriter, r *http.Request) {
		run, err := h.loadRun(r.Context(), r.PathValue("id"))
		if err != nil {
			httpErr(w, http.StatusNotFound, err.Error())
			return
		}
		var other *Run
		if vs := r.URL.Query().Get("vs"); vs != "" {
			if other, err = h.loadRun(r.Context(), vs); err != nil {
				httpErr(w, http.StatusNotFound, err.Error())
				return
			}
			run, other = other, run // ?vs= is the reference: it is A
		}
		writeReport(w, run, other)
	})
	mux.HandleFunc("POST /api/report", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ A, B *Run }
		if err := json.NewDecoder(io.LimitReader(r.Body, 256<<20)).Decode(&in); err != nil || in.A == nil {
			httpErr(w, http.StatusBadRequest, "send {\"a\": run, \"b\": run (optional)}")
			return
		}
		writeReport(w, in.A, in.B)
	})
	mux.HandleFunc("POST /api/compare", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ A, B *Run }
		if err := json.NewDecoder(io.LimitReader(r.Body, 256<<20)).Decode(&in); err != nil || in.A == nil || in.B == nil {
			httpErr(w, http.StatusBadRequest, "send {\"a\": run, \"b\": run}")
			return
		}
		writeJSON(w, CompareRuns(in.A, in.B))
	})
	mux.HandleFunc("GET /api/compare", func(w http.ResponseWriter, r *http.Request) {
		a, err := h.loadRun(r.Context(), r.URL.Query().Get("a"))
		if err != nil {
			httpErr(w, http.StatusNotFound, "a: "+err.Error())
			return
		}
		b, err := h.loadRun(r.Context(), r.URL.Query().Get("b"))
		if err != nil {
			httpErr(w, http.StatusNotFound, "b: "+err.Error())
			return
		}
		writeJSON(w, CompareRuns(a, b))
	})
	mux.HandleFunc("DELETE /api/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := h.DeleteRun(r.Context(), r.PathValue("id")); err != nil {
			httpErr(w, 409, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/conditions/sync", h.cond.syncHandler)
	mux.Handle("GET /", http.FileServerFS(static))
	return noCache(mux)
}

func writeJSON(w http.ResponseWriter, v any) {
	// Encoded first, so a value JSON cannot carry (NaN, an infinity) is an
	// error naming it rather than a 200 with an empty body.
	b, err := json.Marshal(v)
	if err != nil {
		log.Printf("perfsim: encoding a response: %v", err)
		httpErr(w, http.StatusInternalServerError, "could not encode the answer: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(append(b, '\n'))
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// noCache keeps a browser from showing a dashboard from before a redeploy.
func noCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func writeReport(w http.ResponseWriter, a, b *Run) {
	page, err := RunReportHTML(a, b)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(page)
}
