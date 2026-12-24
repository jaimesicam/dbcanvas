package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// opsPbLab opens a capture of the lab: testdata/opslab first, then the shared folder; skipped when neither has it.
func opsPbLab(t testing.TB, name, when string) *opsCase {
	t.Helper()
	for _, dir := range []string{"testdata/opslab", opsLabPath("")} {
		data, err := os.ReadFile(filepath.Join(dir, name+".tar.gz"))
		if err != nil {
			continue
		}
		f, err := readOpArchive(data)
		if err != nil {
			t.Fatal(err)
		}
		c, err := opsOpen("dump:1", f, when)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	t.Skip("no capture " + name)
	return nil
}

func opsDump(c *opsCase) string {
	var s strings.Builder
	t0 := time.Now()
	probs := c.Problems()
	fmt.Fprintf(&s, "at %s, %d findings, %d problems in %s\n", c.At, len(c.Findings()), len(probs), time.Since(t0))
	why := map[string]string{}
	for _, p := range probs {
		fmt.Fprintf(&s, "\n### %s | %s | %s | now %v | %s\n  id %s\n  sig %s\n  clause: %s\n  rank: %s\n  since %s (%s)\n  detail: %s\n  test %+v make %s\n", p.Severity, p.Title, p.Stake, p.Now, p.Cluster, p.ID, p.Sig, p.Clause, p.Rank,
			time.UnixMilli(p.Since).UTC().Format(time.RFC3339), p.SinceHow, p.Detail, p.Test, p.MakeIt)
		for _, st := range p.Steps {
			fmt.Fprintf(&s, "  %s [%s %s] %s | %s\n", st.Role, st.Trust, st.Rule, st.Title, st.Detail)
			for _, e := range st.Evidence {
				mark := ""
				for _, x := range e.Excerpt {
					if x.N == e.Line {
						mark = x.Mark
					}
				}
				fmt.Fprintf(&s, "      - %s  <%s:%d> %s\n", e.Claim, e.File, e.Line, truncate(mark, 140))
			}
		}
		for _, a := range p.Alts {
			fmt.Fprintf(&s, "  alt %s | %s | %s\n", a.What, a.Why, a.Cmd)
		}
		for _, n := range p.Next {
			fmt.Fprintf(&s, "  next %s | %s | %s | %s\n", n.Title, n.Text, n.Cmd, n.Doc)
		}
		for _, n := range p.Ask {
			fmt.Fprintf(&s, "  ask %+v\n", n)
		}
		for _, id := range p.Explains {
			why[id] = p.ID
		}
	}
	s.WriteString("\nfindings:\n")
	for _, f := range c.Findings() {
		fmt.Fprintf(&s, "  %-8s %s | %s | by %s | %d cites | %s\n", f.Severity, f.ID, f.Title, orDefault(why[f.ID], "-"), len(f.Evidence), truncate(f.Detail, 160))
	}
	return s.String()
}

func TestOpsProblemDump(t *testing.T) {
	out := os.Getenv("OPS_DUMP")
	if out == "" {
		t.Skip("OPS_DUMP=<folder> writes every capture's problems there")
	}
	for _, n := range opsFixtures {
		os.WriteFile(filepath.Join(out, n+".txt"), []byte(opsDump(opsFixture(t, n))), 0o644)
	}
	l, _ := filepath.Glob(opsLabPath("*.tar.gz"))
	for _, f := range l {
		n := strings.TrimSuffix(filepath.Base(f), ".tar.gz")
		os.WriteFile(filepath.Join(out, n+".txt"), []byte(opsDump(opsPbLab(t, n, ""))), 0o644)
	}
}
