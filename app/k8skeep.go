package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// k8skeep.go: keep recording a cluster with nobody watching, over HTTP: the WebSocket's keep
// command for a script (`dbcanvas k8s record`).

// k8sKeepStatus is what a cluster's recorder is doing.
type k8sKeepStatus struct {
	Src       string       `json:"src"`
	Label     string       `json:"label"`
	Running   bool         `json:"running"`         // something records it now
	State     string       `json:"state,omitempty"` // watching | sampling | reconnecting
	Text      string       `json:"text,omitempty"`  // why it is not watching
	Viewers   int          `json:"viewers"`
	Recording k8sRecording `json:"recording"` // from and to are 0 when nothing is recorded
}

func (w *k8sWatcher) keepStatus() k8sKeepStatus {
	w.mu.Lock()
	defer w.mu.Unlock()
	return k8sKeepStatus{Src: w.t.ID, Label: w.t.Label, Running: true, State: w.state, Text: w.text,
		Viewers: len(w.viewers), Recording: w.recordingLocked()}
}

// keepStatusOf reads the state without starting a watcher: what is on disk when none runs.
func (s *k8sSource) keepStatusOf() (k8sKeepStatus, error) {
	if w := k8sWatchRunning(s.ID); w != nil {
		return w.keepStatus(), nil
	}
	out := k8sKeepStatus{Src: s.ID, Label: s.Label, Recording: k8sRecording{Limit: k8sKeepBytes, LimitMs: k8sKeepFor.Milliseconds()}}
	if _, err := os.Stat(filepath.Join(s.target.Dir, "journal.jsonl")); err != nil {
		return out, nil
	}
	j, err := openK8sJournal(s.target.Dir, true)
	if err != nil {
		return out, err
	}
	defer j.close()
	out.Recording.From, out.Recording.To = j.span()
	out.Recording.Entries, out.Recording.Bytes = len(j.all()), j.size()
	return out, nil
}

func (a *App) handleK8sKeepStatus(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	if s.target == nil {
		writeErr(w, http.StatusBadRequest, "only a running cluster is recorded")
		return
	}
	st, err := s.keepStatusOf()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "the recording could not be read: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handleK8sKeep turns keep recording on or off. On answers once the cluster has been read, or
// says in state and text that it does not answer yet; it is kept either way.
func (a *App) handleK8sKeep(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var body struct {
		Src     string `json:"src"`
		On      *bool  `json:"on"`
		Minutes int    `json:"minutes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "the body is not {src, on, minutes}")
		return
	}
	limit := int(k8sKeepMax / time.Minute)
	switch {
	case body.On == nil:
		writeErr(w, http.StatusBadRequest, "on is missing: true to keep recording, false to stop")
		return
	case body.Minutes < 0 || body.Minutes > limit:
		writeErr(w, http.StatusBadRequest, "minutes is between 1 and "+fmtInt(int64(limit))+", or 0 for 2 hours")
		return
	}
	s, code, err := a.k8sSourceOf(r.Context(), strings.TrimSpace(orDefault(body.Src, r.URL.Query().Get("src"))))
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	if s.target == nil {
		writeErr(w, http.StatusBadRequest, "only a running cluster is recorded")
		return
	}
	wt := k8sWatchRunning(s.ID)
	if *body.On && wt == nil {
		if wt, err = a.k8sWatch(*s.target); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if wt != nil {
		wt.keep(*body.On, time.Duration(body.Minutes)*time.Minute)
	}
	if *body.On {
		wt.now(r.Context())
		writeJSON(w, http.StatusOK, wt.keepStatus())
		return
	}
	st, err := s.keepStatusOf()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "the recording could not be read: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}
