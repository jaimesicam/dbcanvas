package main

import (
	"net/http"
	"time"
)

// opdtouched.go: which objects the operator has just read or written, for Kubernetes States, which lights
// them while the same operator is traced or stopped in the debugger.

type opdTouched struct {
	Kind  string `json:"kind"`
	NS    string `json:"ns,omitempty"`
	Name  string `json:"name"`
	Wrote bool   `json:"wrote"`
}

const opdTouchedFor = 20 * time.Second

// touched is since the stop before this one while the operator is stopped, else of the last seconds.
func (s *opdSession) touched(now time.Time) (attached, stopped bool, out []opdTouched) {
	s.mu.Lock()
	attached, stopped = s.cli != nil, s.stop != nil
	var calls []opdCall
	if stopped {
		calls = s.stop.Since
	}
	tr := s.tracer
	s.mu.Unlock()
	if attached && !stopped && tr != nil {
		from := now.Add(-opdTouchedFor).UnixMilli()
		for _, p := range tr.List() {
			if p.Start+int64(max(p.DurMs, 0)) >= from || p.DurMs < 0 {
				for _, c := range p.Calls {
					if c.Start >= from {
						calls = append(calls, c)
					}
				}
			}
		}
	}
	return attached, stopped, opdTouchedOf(calls)
}

func opdTouchedOf(calls []opdCall) []opdTouched {
	out := []opdTouched{}
	at := map[opdTouched]int{}
	for _, c := range calls {
		if c.Group != "api" || c.Kind == "" || c.Name == "" {
			continue
		}
		o := opdTouched{Kind: c.Kind, NS: c.NS, Name: c.Name}
		i, ok := at[o]
		if !ok {
			i = len(out)
			at[o] = i
			out = append(out, o)
		}
		out[i].Wrote = out[i].Wrote || opdIsWrite(c) && !c.Noop && c.Err == ""
	}
	return out
}

func (a *App) handleOpdTouched(w http.ResponseWriter, r *http.Request) {
	src, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	body := map[string]any{"attached": false, "stopped": false, "objects": []opdTouched{}}
	if s := a.opdLive(src.ID); s != nil { // asking starts nothing
		body["attached"], body["stopped"], body["objects"] = s.touched(time.Now())
	}
	writeJSON(w, http.StatusOK, body)
}
