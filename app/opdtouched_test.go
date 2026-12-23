package main

import (
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestOpdTouched(t *testing.T) {
	got := opdTouchedOf([]opdCall{
		{Group: "api", Verb: "Get", Kind: "Secret", NS: "default", Name: "s"},
		{Group: "db", Verb: "Query", Host: "pxc-0", Text: "SELECT 1"},
		{Group: "api", Verb: "Get", Kind: "StatefulSet", NS: "default", Name: "pxc"},
		{Group: "api", Verb: "Update", Kind: "StatefulSet", NS: "default", Name: "pxc"},
		{Group: "api", Verb: "Update", Kind: "Service", NS: "default", Name: "same", Noop: true},
		{Group: "api", Verb: "List", Kind: "Pod", NS: "default"},
	})
	want := []opdTouched{{"Secret", "default", "s", false}, {"StatefulSet", "default", "pxc", true}, {"Service", "default", "same", false}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
}

// Every address of the debugger stands in the reference.
func TestOpdRoutesDocumented(t *testing.T) {
	b, err := os.ReadFile("../docs/API_REFERENCE.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, rt := range apiRoutes() {
		if p, ok := strings.CutPrefix(rt.Path, "/api/opdebug/"); ok && !strings.Contains(doc, "/api/opdebug/"+p) && !strings.Contains(doc, "…/"+p) {
			t.Errorf("%s %s is not in docs/API_REFERENCE.md", rt.Method, rt.Path)
		}
	}
}

// Who may do what over the session's socket after it was opened.
func TestOpdMay(t *testing.T) {
	guest := k8sWho{p: principal{Guest: &guestPrincipal{Name: "ann", SessionID: 1 << 40, GuestID: 7, HideSecrets: true}}, a: &App{store: newTestApp(t).store}, r: httptest.NewRequest("GET", "/", nil)}
	if err := guest.opdMay(opdCmd{Cmd: "values"}); err == nil {
		t.Error("a guest who is not in the session any more")
	}
	if who := opdWho(nil, withPrincipal(guest.r, guest.p)); who != "ann (guest)" {
		t.Errorf("a guest is named %q", who)
	}
	read := k8sWho{p: principal{Token: &APIToken{Scope: ScopeRead}}}
	if err := read.opdMay(opdCmd{Cmd: "values"}); err == nil {
		t.Error("a read token")
	}
	owner := k8sWho{p: principal{User: User{Username: "ana"}}}
	if err := owner.opdMay(opdCmd{Cmd: "reveal"}); err != nil {
		t.Error(err)
	}
	for _, rt := range apiRoutes() {
		if strings.HasPrefix(rt.Path, "/api/opdebug/") {
			reads := rt.Method == "GET" && rt.Media != mediaWebSocket || rt.ReadOnly
			if (routeScope(rt) == ScopeRead) != reads || rt.Follows {
				t.Errorf("%s %s takes %s", rt.Method, rt.Path, routeScope(rt))
			}
		}
	}
}
