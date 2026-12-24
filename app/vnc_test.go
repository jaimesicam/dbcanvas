package main

import (
	"os"
	"regexp"
	"testing"
)

// VncAuth only carries 8 bytes; `vncpasswd -f` truncates silently. We truncate
// up-front so the password we store (and show in the node panel) is the one that
// actually authenticates.
func TestVNCAuthPassword(t *testing.T) {
	cases := []struct{ in, want string }{
		{"vnc_password", "vnc_pass"}, // the VNC_PASSWORD default
		{"vnc_pass", "vnc_pass"},     // exactly 8 — unchanged
		{"short", "short"},           // shorter than 8 — unchanged
		{"", ""},                     // empty — unchanged
		{"012345678", "01234567"},    // 9 → first 8
	}
	for _, c := range cases {
		if got := vncAuthPassword(c.in); got != c.want {
			t.Errorf("vncAuthPassword(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// The desktop is where the Keycloak pages say to sign in: mongosh opens the page with xdg-open, and
// psql signs in with OAuth from version 18, by a module of its own package.
func TestDesktopImageCanSignIn(t *testing.T) {
	b, err := os.ReadFile("../images/vnc.Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{` xdg-utils\b`, ` percona-mongodb-mongosh `, ` percona-postgresql-client-(1[89]|[2-9]\d) libpq-oauth `, ` firefox;`} {
		if !regexp.MustCompile(want).Match(b) {
			t.Errorf("images/vnc.Dockerfile does not install %q", want)
		}
	}
}
