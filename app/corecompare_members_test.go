package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// testdata/corecompare/galera: three PXC members, each core taken a few seconds after a network
// partition left every node non-Primary alone; grastate says -1 (running nodes) and the commit
// monitors say 48211, 48215, 48209.

func galeraMember(t *testing.T, name string) coreCompareInput {
	return coreCompareInput{Side: coreCompareSide{ID: "5~lc-" + name + "~core.mysqld.2291", Name: "core.mysqld.2291", StackID: 5, NodeID: "lc-" + name,
		CoreDir: "/srv/dbcanvas/lab-" + name + "/cores", Engine: "mysql"}, Envs: loadCompareFixture(t, "galera/"+name)}
}

// patchGrastate sets the in-memory grastate of a member.
func patchGrastate(t *testing.T, in coreCompareInput, uuid string, seqno int64, safe int) {
	for _, e := range in.Envs {
		if e.Reader != "galera.state" {
			continue
		}
		for i, raw := range e.Sections {
			var s map[string]any
			_ = json.Unmarshal(raw, &s)
			if !strings.HasPrefix(s["title"].(string), "grastate: memory") {
				continue
			}
			for _, r := range s["rows"].([]any) {
				row := r.(map[string]any)
				switch row["field"] {
				case "uuid":
					if uuid != "" {
						row["memory"] = uuid
					}
				case "seqno":
					row["memory"] = seqno
				case "safe_to_bootstrap":
					row["memory"] = safe
				}
			}
			e.Sections[i], _ = json.Marshal(s)
		}
	}
}

func galeraThree(t *testing.T) []coreCompareInput {
	return []coreCompareInput{galeraMember(t, "pxc-01"), galeraMember(t, "pxc-02"), galeraMember(t, "pxc-03")}
}

func TestCompareMembersPartition(t *testing.T) {
	c, err := compareMembers(galeraThree(t))
	if err != nil {
		t.Fatal(err)
	}
	if c.Answer.Text != "Bootstrap from pxc-02: highest seqno 48215 (from its last committed)." || c.Answer.Node != "pxc-02" || c.Answer.Core != "5~lc-pxc-02~core.mysqld.2291" {
		t.Fatalf("answer: %+v", c.Answer)
	}
	if c.SpreadS == nil || *c.SpreadS != 4 {
		t.Fatalf("spread: %v", c.SpreadS)
	}
	if strings.Join(c.Peers, ",") != "pxc-01,pxc-02,pxc-03" {
		t.Fatalf("peers: %v", c.Peers)
	}
	m := c.Members[0]
	if m.Name != "pxc-01" || m.UUID != "2ede90ae-fb91-11f1-8dbd-672fd645a6bf" || m.Seqno == nil || *m.Seqno != -1 || *m.LastCommitted != 48211 ||
		m.ViewStatus != "non-Primary" || len(m.Peers) != 3 || m.Peers[1].LastHeard != "41.2 s ago" || m.FileSeqno != "-1" {
		t.Fatalf("member: %+v", m)
	}
	w := strings.Join(c.Warnings, "\n")
	if !strings.Contains(w, "--wsrep-recover") || !strings.Contains(w, "pxc-02 has safe_to_bootstrap=0") || strings.Contains(w, "UUIDs differ") {
		t.Fatalf("warnings: %s", w)
	}
}

func TestCompareMembersCleanStop(t *testing.T) {
	ins := galeraThree(t)
	for i, in := range ins {
		safe := 0
		if i == 2 {
			safe = 1
		}
		patchGrastate(t, in, "", 48215, safe)
	}
	c, err := compareMembers(ins)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Answer.Equal || c.Answer.Text != "All equal at seqno 48215: any member can bootstrap; pxc-03 has safe_to_bootstrap=1." {
		t.Fatalf("answer: %+v", c.Answer)
	}
	// One member ahead: grastate's seqno wins over the commit monitor.
	patchGrastate(t, ins[0], "", 48216, 0)
	c, _ = compareMembers(ins)
	if c.Answer.Node != "pxc-01" || !strings.Contains(c.Answer.Text, "highest seqno 48216 (from its grastate)") {
		t.Fatalf("answer: %+v", c.Answer)
	}
}

func TestCompareMembersUUIDsAndGaps(t *testing.T) {
	ins := galeraThree(t)
	patchGrastate(t, ins[1], "99999999-fb91-11f1-8dbd-672fd645a6bf", -1, 0)
	// pxc-03's gcomm reader has not run.
	var keep []*coreEnvelope
	for _, e := range ins[2].Envs {
		if e.Reader != "galera.gcomm" {
			keep = append(keep, e)
		}
	}
	ins[2].Envs = keep
	c, err := compareMembers(ins)
	if err != nil {
		t.Fatal(err)
	}
	w := strings.Join(c.Warnings, "\n")
	if !strings.Contains(w, "The cluster UUIDs differ") || !strings.Contains(w, "pxc-03: galera.gcomm not read yet") {
		t.Fatal(w)
	}
	// pxc-02 is of another history: the answer weighs pxc-01 and pxc-03 only.
	if c.Answer.Node != "pxc-01" || !strings.Contains(c.Answer.Text, "among the 2 members compared") {
		t.Fatalf("answer: %+v", c.Answer)
	}
	if _, err := compareMembers(ins[:1]); err == nil {
		t.Fatal("one core compared")
	}
	ins[0].Side.Engine = "postgres"
	ins[0].Envs = nil
	if _, err := compareMembers(ins); err == nil || !strings.Contains(err.Error(), "Galera") {
		t.Fatalf("a postgres core: %v", err)
	}
}

func TestCompareMembersEndpointValidation(t *testing.T) {
	a := &App{}
	for _, tc := range []struct{ q, want string }{
		{"", "names 2 to 9 cores"},
		{"5~lc-1~core.1", "names 2 to 9 cores"},
		{"5~lc-1~core.1,5~lc-1~core.1", "named twice"},
		{"5~lc-1~core.1,nonsense", "cores: a core is named"},
	} {
		r := httptest.NewRequest("GET", "/api/gdb/compare?cores="+tc.q, nil)
		w := httptest.NewRecorder()
		a.handleCoreCompareMembers(w, r)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%q: %d %s", tc.q, w.Code, w.Body.String())
		}
	}
}

// Each member says when its core was taken, and its own row of the peer matrix is "this node"
// (no last heard from itself); PXC re-test 4, C3 and C4.
func TestCompareMembersTakenAndSelfRow(t *testing.T) {
	c, err := compareMembers(galeraThree(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range c.Members {
		if m.Taken == "" || m.TakenFrom == "" || m.Taken != m.Core.At {
			t.Errorf("%s: taken %q from %q", m.Name, m.Taken, m.TakenFrom)
		}
		selfs := 0
		for _, p := range m.Peers {
			if p.Self {
				selfs++
				if p.Link != "this node" || p.LastHeard != "" {
					t.Errorf("%s self row: %+v", m.Name, p)
				}
			}
		}
		if selfs != 1 {
			t.Errorf("%s: %d self rows", m.Name, selfs)
		}
	}
	// All non-Primary (the whole cluster failed): no member is named as having left.
	if w := strings.Join(c.Warnings, "\n"); strings.Contains(w, "had left the cluster") {
		t.Errorf("warnings: %s", w)
	}
}

func membersAt(name, status string, conf int64, pos int64, taken string) coreMember {
	p, cf := pos, conf
	return coreMember{Name: name, ViewStatus: status, ViewConfID: &cf, Position: &p, PositionFrom: "last committed", Taken: taken, UUID: "u"}
}

// A member that left the Primary component while the others stayed, and one far behind though
// Primary, are named; three Primary members of one view are said to differ by the commits between
// their cores (PXC re-test 4, C2).
func TestCompareMembersStanding(t *testing.T) {
	// The isolated case: pxc-3 non-Primary since 08:18:23.630, 535 behind.
	out := &coreMembersCompare{Members: []coreMember{
		membersAt("pxc-1", "Primary", 6, 8851, "2026-12-22T08:19:02.3Z"),
		membersAt("pxc-2", "Primary", 6, 8860, "2026-12-22T08:19:03.2Z"),
		membersAt("pxc-3", "non-Primary", -1, 8325, "2026-12-22T08:19:01.2Z"),
	}}
	out.Members[2].NonPrimarySince = "2026-12-22T08:18:23.630Z"
	w := strings.Join(coreMembersStandingLines(out, &out.Members[1], ""), "\n")
	if !strings.Contains(w, "pxc-3 is non-Primary since 08:18:23.630 UTC and 535 behind the highest (pxc-2 at 8860)") {
		t.Errorf("non-Primary: %s", w)
	}
	if strings.Contains(w, "pxc-1") || strings.Contains(w, "one view") {
		t.Errorf("pxc-1 is 9 behind in 0.9 s, in step: %s", w)
	}

	// The healthy case: three Primary in view 5, 302 / 314 / 323 over 2.3 s.
	sp := 2.3
	out = &coreMembersCompare{SpreadS: &sp, Members: []coreMember{
		membersAt("pxc-1", "Primary", 5, 302, "2026-12-22T08:08:17.6Z"),
		membersAt("pxc-2", "Primary", 5, 314, "2026-12-22T08:08:18.6Z"),
		membersAt("pxc-3", "Primary", 5, 323, "2026-12-22T08:08:19.9Z"),
	}}
	w = strings.Join(coreMembersStandingLines(out, &out.Members[2], ""), "\n")
	if !strings.Contains(w, "All 3 members were Primary in one view (id 5)") || !strings.Contains(w, "not lag") || strings.Contains(w, "behind") {
		t.Errorf("healthy: %s", w)
	}

	// A Primary member far behind: 5000 behind while the others moved 21 in 2.3 s.
	*out.Members[0].Position = 323 - 5000
	w = strings.Join(coreMembersStandingLines(out, &out.Members[2], ""), "\n")
	if !strings.Contains(w, "pxc-1 is 5000 behind the highest (pxc-3 at 323) though it was Primary") || strings.Contains(w, "one view") {
		t.Errorf("far behind: %s", w)
	}
}
