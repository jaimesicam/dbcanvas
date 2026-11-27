package main

// Tool runs that outlive the session: a finished Benchmark or Query Runner run is
// written here, so its figures are still there after a reload or a restart and a run
// made today can be compared with one made last week on the same stack.

import (
	"encoding/json"
	"sort"
	"time"
)

const toolRunsSchema = `
CREATE TABLE IF NOT EXISTS tool_runs (
  id          TEXT PRIMARY KEY,
  kind        TEXT NOT NULL,                -- 'bench' | 'queryrun'
  stack_id    INTEGER NOT NULL DEFAULT 0,
  finished_at TEXT NOT NULL,
  data        TEXT NOT NULL                 -- the run as its tool shows it (JSON)
);
CREATE INDEX IF NOT EXISTS tool_runs_by_kind ON tool_runs(kind, finished_at);`

// toolRunsKept is how many runs of each kind are kept; the oldest go first.
const toolRunsKept = 200

// SaveToolRun stores (or replaces) one finished run and trims the oldest of its kind.
func (s *Store) SaveToolRun(kind, id string, stackID int64, finished time.Time, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`INSERT INTO tool_runs(id, kind, stack_id, finished_at, data) VALUES(?,?,?,?,?)
	  ON CONFLICT(id) DO UPDATE SET stack_id=excluded.stack_id, finished_at=excluded.finished_at, data=excluded.data`,
		id, kind, stackID, finished.UTC().Format(time.RFC3339Nano), string(b)); err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM tool_runs WHERE kind = ? AND id NOT IN
	  (SELECT id FROM tool_runs WHERE kind = ? ORDER BY finished_at DESC LIMIT ?)`, kind, kind, toolRunsKept)
	return err
}

// ToolRuns is the stored runs of a kind, newest first, each as the JSON it was saved as.
func (s *Store) ToolRuns(kind string) ([]json.RawMessage, error) {
	rows, err := s.db.Query(`SELECT data FROM tool_runs WHERE kind = ? ORDER BY finished_at DESC LIMIT ?`, kind, toolRunsKept)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []json.RawMessage
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(d))
	}
	return out, rows.Err()
}

// DeleteToolRun removes one stored run. Removing one that is not there is not an error.
func (s *Store) DeleteToolRun(kind, id string) error {
	_, err := s.db.Exec(`DELETE FROM tool_runs WHERE kind = ? AND id = ?`, kind, id)
	return err
}

// stackNameOf is a stack's name for a run's label, or "" when it is gone.
func (a *App) stackNameOf(id int64) string {
	if a == nil || a.store == nil || id == 0 {
		return ""
	}
	st, err := a.store.GetStack(id)
	if err != nil {
		return ""
	}
	return st.Name
}

// mergeRuns is the stored runs with the ones still in memory, newest first: a run in
// memory wins over its stored copy, which may be from before it finished.
func mergeRuns[T any](live []T, idOf func(T) string, startOf func(T) string, stored []json.RawMessage) []T {
	seen := map[string]bool{}
	out := make([]T, 0, len(live)+len(stored))
	for _, r := range live {
		seen[idOf(r)] = true
		out = append(out, r)
	}
	for _, raw := range stored {
		var r T
		if json.Unmarshal(raw, &r) != nil || seen[idOf(r)] {
			continue
		}
		seen[idOf(r)] = true
		out = append(out, r)
	}
	// Newest first by start time.
	at := func(r T) time.Time { t, _ := time.Parse(time.RFC3339, startOf(r)); return t }
	sort.SliceStable(out, func(i, j int) bool { return at(out[i]).After(at(out[j])) })
	if len(out) > toolRunsKept {
		out = out[:toolRunsKept]
	}
	return out
}
