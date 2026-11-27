package main

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestNoStoreAPI(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/stacks/4":
			writeJSON(w, http.StatusGone, map[string]string{"error": "stack 4 (old) was deleted"})
		case "/api/stacks/events":
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusOK)
		}
	})
	h := noStoreAPI(inner)

	for _, tc := range []struct{ path, want string }{
		// A 410 must not be kept: the id comes back after the data folder is replaced.
		{"/api/stacks/4", "no-store"},
		// Nor a 200.
		{"/api/stacks", "no-store"},
		// A handler's own choice still wins.
		{"/api/stacks/events", "no-cache"},
		// The app's own files are not the API's business.
		{"/assets/index.js", ""},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if got := w.Header().Get("Cache-Control"); got != tc.want {
			t.Errorf("%s: Cache-Control = %q, want %q", tc.path, got, tc.want)
		}
	}
}

// A deleted stack's 410 from loadOwnedStack, behind the wrapper, carries no-store too.
func TestDeletedStackGoneIsNotCached(t *testing.T) {
	app := newTestApp(t)
	ann, _ := app.store.CreateUser("ann")
	st, _ := app.store.CreateStack("lab", "4h", nil, []byte(`{}`))
	st, _ = app.store.GetStack(st.ID)
	if err := app.deleteStackRecord(st); err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(st.ID, 10)
	h := noStoreAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("id", id)
		app.loadOwnedStack(w, r)
	}))
	r := withPrincipal(httptest.NewRequest("GET", "/api/stacks/"+id, nil), principal{User: ann})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusGone {
		t.Fatalf("status = %d, want 410: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
}
