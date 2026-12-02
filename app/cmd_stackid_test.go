package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// handlerTransport answers a ctl's requests with a handler, without a socket.
type handlerTransport struct{ h http.Handler }

func (t handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	t.h.ServeHTTP(w, r)
	return w.Result(), nil
}

// A stack can be called "12" while another stack has id 12: --id goes by the id alone, and
// STACK still prefers the name.
func TestFindStackByIDIgnoresNames(t *testing.T) {
	stacks := []Stack{{ID: 7, Name: "12"}, {ID: 12, Name: "lab"}}
	c := ctl{c: &http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(stacks)
	})}}}
	if st, err := c.findStackByID(12); err != nil || st.Name != "lab" {
		t.Errorf("findStackByID(12) = %+v, %v; want the stack called lab", st, err)
	}
	if _, err := c.findStackByID(99); err == nil {
		t.Error("findStackByID(99) found a stack")
	}
	if st, err := c.findStack("12"); err != nil || st.ID != 7 {
		t.Errorf(`findStack("12") = %+v, %v; want the stack called 12`, st, err)
	}
}

// rm and down take STACK or --id, never both and never neither; the checks run before the
// service is reached.
func TestStackActionArguments(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"lab", "--id", "3"},
		{"--id", "0"},
		{"--id", "-4"},
		{"lab", "other"},
		{"--id", "x"},
	} {
		for _, name := range []string{"rm", "down"} {
			err := cliStackAction(args, name, "DELETE", "", "%s")
			var u errUsage
			var x errExit
			if !errors.As(err, &u) && !errors.As(err, &x) {
				t.Errorf("%s %v: %v, want a usage error", name, args, err)
			}
		}
	}
}
