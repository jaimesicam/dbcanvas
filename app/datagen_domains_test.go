package main

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// Every email address and URL the Data Generator writes is on a made-up host under a
// documentation domain (example.com, .net, .org, .edu), for SQL and MongoDB alike, and the
// hosts vary rather than repeating one name.
func TestDataGeneratorUsesExampleDomainsOnly(t *testing.T) {
	allowed := regexp.MustCompile(`^[a-z]+\.example\.(com|net|org|edu)$`)
	hostOf := func(v, gen string) string {
		v = strings.Trim(v, "'")
		if gen == genEmail {
			_, h, _ := strings.Cut(v, "@")
			return h
		}
		u, err := url.Parse(v)
		if err != nil {
			t.Fatalf("%q is not a URL: %v", v, err)
		}
		return u.Host
	}
	seen := map[string]bool{}
	for _, gen := range []string{genEmail, genURL} {
		sql := &genCtx{rng: newRand(7), engine: "postgres"}
		mongo := &genCtx{rng: newRand(7), engine: "mongodb", uniq: "test"}
		for i := 0; i < 500; i++ {
			col := dgColumn{Name: "c", DataType: "text", UDT: "text"}
			for _, v := range []string{
				colGen{col: col, gen: gen}.valueRaw(sql),
				func() string { v, _ := mongoValue(dgColumn{UDT: "string"}, gen, nil, mongo); return v.(string) }(),
			} {
				h := hostOf(v, gen)
				if !allowed.MatchString(h) {
					t.Fatalf("%s %q is on %q, not a host under example.com/.net/.org/.edu", gen, v, h)
				}
				seen[h] = true
			}
		}
	}
	if len(seen) < 20 {
		t.Errorf("only %d distinct hosts in 2,000 values", len(seen))
	}
}
