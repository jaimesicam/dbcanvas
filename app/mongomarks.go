package main

// Marks: what a person noted on a workspace.
//
// A mark is a stretch of time with a few words and the view it was made in (tab and
// processes): an annotation on the timeline, and a saved view that opens where it was
// made. Marks are kept with the workspace, and a stack read again carries the marks of its
// last reading forward, so the notes survive "Read again".

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

type mdMark struct {
	ID      string   `json:"id"`
	From    float64  `json:"from"`
	To      float64  `json:"to"`
	Text    string   `json:"text"`
	Tab     string   `json:"tab,omitempty"`
	Focus   []string `json:"focus,omitempty"` // process labels
	Finding string   `json:"finding,omitempty"`
	Created string   `json:"created"`
}

func (a *App) handleMDMarkPut(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.mdOwned(w, r)
	if !ok {
		return
	}
	var m mdMark
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&m); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	m.Text = strings.TrimSpace(m.Text)
	if m.Text == "" || len(m.Text) > 4000 {
		writeErr(w, http.StatusBadRequest, "a mark needs a text of up to 4000 characters")
		return
	}
	if m.To < m.From {
		m.From, m.To = m.To, m.From
	}
	if m.From < ws.From-1 || m.To > ws.To+1 || m.To <= 0 {
		writeErr(w, http.StatusBadRequest, "the mark's stretch is outside the capture")
		return
	}
	ws.mu.Lock()
	if m.ID == "" {
		m.ID = fmt.Sprintf("m%x", time.Now().UnixNano())
		m.Created = time.Now().UTC().Format(time.RFC3339)
		ws.Marks = append(ws.Marks, m)
	} else {
		found := false
		for i := range ws.Marks {
			if ws.Marks[i].ID == m.ID {
				m.Created = ws.Marks[i].Created
				ws.Marks[i] = m
				found = true
			}
		}
		if !found {
			ws.mu.Unlock()
			writeErr(w, http.StatusNotFound, "no such mark")
			return
		}
	}
	sort.SliceStable(ws.Marks, func(i, j int) bool { return ws.Marks[i].From < ws.Marks[j].From })
	marks := append([]mdMark(nil), ws.Marks...)
	ws.mu.Unlock()
	ws.save()
	writeJSON(w, http.StatusOK, marks)
}

func (a *App) handleMDMarkDelete(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.mdOwned(w, r)
	if !ok {
		return
	}
	id := r.PathValue("mid")
	ws.mu.Lock()
	kept := ws.Marks[:0]
	for _, m := range ws.Marks {
		if m.ID != id {
			kept = append(kept, m)
		}
	}
	ws.Marks = kept
	marks := append([]mdMark(nil), ws.Marks...)
	ws.mu.Unlock()
	ws.save()
	writeJSON(w, http.StatusOK, marks)
}

// mdCarryMarks gives a stack read again the marks of the owner's last reading of it.
func mdCarryMarks(ws *mdWorkspace) {
	if ws.Source != "stack" || ws.StackID == 0 {
		return
	}
	dir, err := mdDir()
	if err != nil {
		return
	}
	ents, _ := os.ReadDir(dir)
	var prev *mdWorkspace
	for _, e := range ents {
		o := mdGet(e.Name())
		if o == nil || o == ws || o.ID == ws.ID || o.Owner != ws.Owner || o.StackID != ws.StackID || len(o.Marks) == 0 {
			continue
		}
		if prev == nil || o.Created > prev.Created {
			prev = o
		}
	}
	if prev == nil {
		return
	}
	prev.mu.Lock()
	ws.Marks = append([]mdMark(nil), prev.Marks...)
	prev.mu.Unlock()
	ws.save()
}
