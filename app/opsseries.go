package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"time"
)

// opsseries.go: a capture every N minutes for some hours, for a fault that develops. The series is a
// row; its captures carry its number and their place in it, so Compare reads them as a strip.

const opsRunsSchema = `
CREATE TABLE IF NOT EXISTS ops_runs (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  stack_id   INTEGER NOT NULL,
  frame_id   TEXT NOT NULL,
  cluster    TEXT NOT NULL DEFAULT '',
  every_min  INTEGER NOT NULL,
  started_at TEXT NOT NULL,
  until_at   TEXT NOT NULL,
  next_at    TEXT NOT NULL,
  n          INTEGER NOT NULL DEFAULT 0,  -- captures begun
  skipped    INTEGER NOT NULL DEFAULT 0,  -- one was still running
  failed     INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  ended_at   TEXT NOT NULL DEFAULT '',
  end_why    TEXT NOT NULL DEFAULT ''
);`

const (
	opsRunEveryMin = 2 // minutes: a capture of a small cluster takes one
	opsRunHoursMax = 7 * 24
	opsRunMost     = 300 // captures
)

type opsCaptureRun struct {
	ID        int64     `json:"id"`
	StackID   int64     `json:"stackId"`
	FrameID   string    `json:"frameId"`
	Cluster   string    `json:"cluster"`
	Every     int       `json:"every"` // minutes
	StartedAt string    `json:"startedAt"`
	Until     string    `json:"until"`
	Next      string    `json:"next,omitempty"` // while it runs
	N         int       `json:"n"`
	Of        int       `json:"of"` // how many it comes to
	Skipped   int       `json:"skipped,omitempty"`
	Failed    int       `json:"failed,omitempty"`
	LastError string    `json:"lastError,omitempty"`
	EndedAt   string    `json:"endedAt,omitempty"`
	EndWhy    string    `json:"endWhy,omitempty"`
	Dumps     []k8sDump `json:"dumps"` // oldest first
}

func opsTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func (s *Store) opsRuns(where string, args ...any) ([]*opsCaptureRun, error) {
	rows, err := s.db.Query(`SELECT id, stack_id, frame_id, cluster, every_min, started_at, until_at, next_at, n, skipped, failed, last_error, ended_at, end_why
		FROM ops_runs `+where+` ORDER BY id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*opsCaptureRun{}
	for rows.Next() {
		r := &opsCaptureRun{Dumps: []k8sDump{}}
		if err := rows.Scan(&r.ID, &r.StackID, &r.FrameID, &r.Cluster, &r.Every, &r.StartedAt, &r.Until, &r.Next, &r.N, &r.Skipped, &r.Failed,
			&r.LastError, &r.EndedAt, &r.EndWhy); err != nil {
			return nil, err
		}
		r.Of = opsRunCount(r.Every, opsTime(r.Until).Sub(opsTime(r.StartedAt)))
		if r.EndedAt != "" {
			r.Next = ""
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// opsRunCount is how many captures a series comes to: the first at once, the last at its end.
func opsRunCount(every int, span time.Duration) int {
	return int(span/(time.Duration(every)*time.Minute)) + 1
}

// opsRunDumps are the captures of a series that are kept, oldest first.
func (a *App) opsRunDumps(runID int64) ([]k8sDump, error) {
	l, err := a.store.k8sDumpsWhere(`WHERE b.run_id=? AND `+k8sDumpKept, runID)
	sort.SliceStable(l, func(i, j int) bool { return l[i].RunN < l[j].RunN })
	return opsSome(l), err
}

// opsRunsTick takes the captures that are due and ends the series that are over. A time that passed
// while DBCanvas was not running is not made up for.
func (a *App) opsRunsTick(now time.Time) {
	l, err := a.store.opsRuns(`WHERE ended_at=''`)
	if err != nil {
		log.Printf("series: %v", err)
		return
	}
	for _, r := range l {
		until, next := opsTime(r.Until), opsTime(r.Next)
		if next.After(until) || r.N+r.Skipped >= r.Of {
			a.opsRunEnd(r, now, "done")
			continue
		}
		if now.Before(next) {
			continue
		}
		every := time.Duration(r.Every) * time.Minute
		if now.After(until.Add(every)) {
			a.opsRunEnd(r, now, "DBCanvas was not running when it was due to end")
			continue
		}
		// The times stay where they were put: the start and every N minutes from it.
		missed := int(now.Sub(next) / every)
		next = next.Add(time.Duration(missed+1) * every)
		n := r.N + 1
		id := r.ID
		started, err := a.opsCaptureFor(r.StackID, r.FrameID, opsCaptureWhy{Trigger: fmt.Sprintf("Series: every %s, number %d", k8sCount(r.Every, "minute", "minutes"), n), Run: id, N: n},
			func(_ *k8sDump, err error) {
				if err != nil {
					a.store.db.Exec(`UPDATE ops_runs SET failed=failed+1, last_error=? WHERE id=?`, err.Error(), id)
				}
			})
		switch {
		case err != nil && a.k8sSourceGone(fmt.Sprintf("live:%d/%s", r.StackID, r.FrameID)):
			a.opsRunEnd(r, now, "its stack is gone")
			continue
		case err != nil:
			_, err = a.store.db.Exec(`UPDATE ops_runs SET n=n+1, skipped=skipped+?, failed=failed+1, last_error=?, next_at=? WHERE id=?`, missed, err.Error(), next.Format(time.RFC3339), id)
		case !started:
			_, err = a.store.db.Exec(`UPDATE ops_runs SET skipped=skipped+?, next_at=? WHERE id=?`, missed+1, next.Format(time.RFC3339), id)
		default:
			_, err = a.store.db.Exec(`UPDATE ops_runs SET n=n+1, skipped=skipped+?, next_at=? WHERE id=?`, missed, next.Format(time.RFC3339), id)
		}
		if err != nil {
			log.Printf("series: %v", err)
		}
	}
}

func (a *App) opsRunEnd(r *opsCaptureRun, now time.Time, why string) {
	res, err := a.store.db.Exec(`UPDATE ops_runs SET ended_at=?, end_why=? WHERE id=? AND ended_at=''`, now.UTC().Format(time.RFC3339), why, r.ID)
	if err != nil {
		log.Printf("series: %v", err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 || why == "stopped" {
		return
	}
	body := fmt.Sprintf("%s: %s begun", r.Cluster, k8sCount(r.N, "capture", "captures"))
	if r.Failed > 0 {
		body += fmt.Sprintf(", %d of them failed (%s)", r.Failed, r.LastError)
	}
	if why != "done" {
		body += ". It ended because " + why
	}
	severity := "success"
	if r.Failed > 0 || why != "done" {
		severity = "warning"
	}
	a.notifyStack(r.StackID, "capture.series", severity, "The series of captures is over", body+". Open Operator Summary to compare them.", "")
}

// ---------------------------------------------------------------- endpoints

func (a *App) opsRunList() ([]*opsCaptureRun, error) {
	l, err := a.store.opsRuns("")
	if err != nil {
		return nil, err
	}
	dumps, err := a.store.AllK8sDumps()
	if err != nil {
		return nil, err
	}
	by := map[int64][]k8sDump{}
	for _, d := range dumps {
		if d.RunID > 0 {
			by[d.RunID] = append(by[d.RunID], d)
		}
	}
	for _, r := range l {
		if r.Dumps = opsSome(by[r.ID]); len(r.Dumps) > 1 {
			sort.SliceStable(r.Dumps, func(i, j int) bool { return r.Dumps[i].RunN < r.Dumps[j].RunN })
		}
	}
	return l, nil
}

func (a *App) opsRunAnswer(w http.ResponseWriter, more map[string]any) {
	l, err := a.opsRunList()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := map[string]any{"runs": l}
	for k, v := range more {
		out[k] = v
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleOpsRuns(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.opsSignedIn(w, r); ok {
		a.opsRunAnswer(w, nil)
	}
}

func (a *App) handleOpsRunStart(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.opsSignedIn(w, r); !ok {
		return
	}
	var b struct {
		Src   string  `json:"src"`
		Every int     `json:"every"` // minutes
		Hours float64 `json:"hours"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&b) != nil {
		writeErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	stack, frame, ok := opsLiveSrc(b.Src)
	span := time.Duration(b.Hours * float64(time.Hour)).Round(time.Minute)
	switch {
	case !ok:
		writeErr(w, http.StatusBadRequest, "src is a running cluster of a stack: live:<stack>/<frame>")
		return
	case b.Every < opsRunEveryMin || b.Every > 24*60:
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("every is from %d minutes to a day", opsRunEveryMin))
		return
	case !(b.Hours > 0) || b.Hours > opsRunHoursMax || span < time.Duration(b.Every)*time.Minute:
		writeErr(w, http.StatusBadRequest, "a series lasts at least as long as from one capture to the next, and at most a week")
		return
	case opsRunCount(b.Every, span) > opsRunMost:
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("that comes to %d captures; a series holds up to %d", opsRunCount(b.Every, span), opsRunMost))
		return
	}
	st, err := a.store.GetStack(stack)
	if err != nil {
		writeErr(w, http.StatusNotFound, "that stack is not here any more")
		return
	}
	found := false
	for _, f := range buildDoc(st).Frames {
		if f.ID == frame && (f.Type == "k3d" || f.Type == "kubeadm") {
			found = true
			if !k8sCaptureTakes(f.Type == "kubeadm") {
				writeErr(w, http.StatusConflict, errK8sCaptureTakes.Error())
				return
			}
		}
	}
	if !found {
		writeErr(w, http.StatusNotFound, "there is no such Kubernetes cluster in that stack")
		return
	}
	if on, err := a.store.opsRuns(`WHERE ended_at='' AND stack_id=? AND frame_id=?`, stack, frame); err != nil || len(on) > 0 {
		writeErr(w, http.StatusConflict, "a series runs on this cluster already; stop it first")
		return
	}
	now := time.Now().UTC().Truncate(time.Second)
	res, err := a.store.db.Exec(`INSERT INTO ops_runs (stack_id, frame_id, cluster, every_min, started_at, until_at, next_at) VALUES (?,?,?,?,?,?,?)`,
		stack, frame, a.opsClusterLabel(b.Src), b.Every, now.Format(time.RFC3339), now.Add(span).Format(time.RFC3339), now.Format(time.RFC3339))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	id, _ := res.LastInsertId()
	a.opsRunAnswer(w, map[string]any{"id": id})
}

func (a *App) handleOpsRunStop(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.opsSignedIn(w, r); !ok {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("rid"), 10, 64)
	l, err := a.store.opsRuns(`WHERE id=? AND ended_at=''`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(l) == 0 {
		writeErr(w, http.StatusNotFound, "that series is over already")
		return
	}
	a.opsRunEnd(l[0], time.Now(), "stopped")
	a.opsRunAnswer(w, nil)
}

func init() {
	opsRoutes = append(opsRoutes,
		apiRoute{Method: "GET", Path: "/api/opsummary/runs", Group: gOpSum, Handler: m((*App).handleOpsRuns),
			Summary: "The series of captures, running and over, each with its captures from the oldest on."},
		apiRoute{Method: "POST", Path: "/api/opsummary/runs", Group: gOpSum, Handler: m((*App).handleOpsRunStart),
			Summary: "Take a capture of a cluster every so many minutes: {\"src\": \"live:<stack>/<frame>\", \"every\": minutes, \"hours\"}. The first is taken at once."},
		apiRoute{Method: "POST", Path: "/api/opsummary/runs/{rid}/stop", Group: gOpSum, Handler: m((*App).handleOpsRunStop),
			Summary: "Stop a series of captures. Those it took stay, and one that is being taken is finished."},
	)
}
