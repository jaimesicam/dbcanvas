package main

import "net/http"

// handleK8sWhy is the reading of one object, now or at a moment.
func (a *App) handleK8sWhy(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	uid := r.URL.Query().Get("uid")
	if uid == "" {
		writeErr(w, http.StatusBadRequest, "uid is missing")
		return
	}
	m, err := s.Moment(r.Context(), k8sAt(r, "at"))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	y := k8sWhyOf(m, uid)
	if y == nil {
		writeErr(w, http.StatusNotFound, "that object is not in the cluster at this moment")
		return
	}
	writeJSON(w, http.StatusOK, y)
}
