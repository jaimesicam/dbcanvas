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
