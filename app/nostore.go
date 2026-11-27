package main

import (
	"net/http"
	"strings"
)

// noStoreAPI marks every /api/ response as one a browser must not keep.
//
// Without it, JSON answers carry no caching instruction at all, and a browser is free to
// keep some of them heuristically — a 410 among them. Stack ids start again at 1 when the
// data folder is replaced, so a kept 410 for an older stack would answer for a new stack
// with the same id, and the window would show a stack the server still lists as deleted.
//
// It sets the header before the handler runs, so a handler that wants something else
// (an event stream's no-cache) still says so with Header().Set.
func noStoreAPI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}
