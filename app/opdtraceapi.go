package main

import (
	"net/http"
	"strings"
)

// GET /api/opdebug/pass/compare?src&a&b
func (a *App) handleOpdPassCompare(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	src := strings.TrimSpace(q.Get("src"))
	s, code, err := a.k8sSourceOf(r.Context(), src)
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	var watcher *opdWatcher
	find := func(id string) *opdPass {
		if p := a.opdKeptPass(src, id); p != nil {
			return p
		}
		if watcher == nil {
			if watcher, err = a.opdWatcherFor(s); err != nil {
				watcher = nil
				return nil
			}
		}
		return watcher.Pass(id)
	}
	ids := [2]string{strings.TrimSpace(q.Get("a")), strings.TrimSpace(q.Get("b"))}
	var ps [2]*opdPass
	for i, id := range ids {
		if id == "" {
			writeErr(w, http.StatusBadRequest, "name two passes: a and b")
			return
		}
		if ps[i] = find(id); ps[i] == nil {
			writeErr(w, http.StatusNotFound, "pass "+id+" is not there any more: only the last passes are kept, and those somebody kept")
			return
		}
	}
	writeJSON(w, http.StatusOK, opdComparePasses(ps[0], ps[1]))
}
