package main

import (
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// pktViewCapture registers the slow lab run as a ready capture of three taps.
func pktViewCapture(t *testing.T) *pktCapture {
	t.Helper()
	taps := pktLabTaps(t, "slow", "node")
	names := map[string]string{"10.112.1.2": "intranet-01", "10.112.1.3": "ps-01", "10.112.1.4": "ps-02"}
	hosts := map[string]pktHost{}
	for ip, n := range names {
		hosts[ip] = pktHost{IP: ip, Name: n}
	}
	d := pktMerge(taps, hosts)
	c := &pktCapture{ID: "view-test-" + strconv.Itoa(len(pktList())), State: "ready", Source: "node", Taps: taps,
		Hosts: pktHostsSeen(d, hosts, taps), decoded: d, mu: &sync.Mutex{}}
	pktRemember(c)
	return c
}

func TestPktViewEndpoints(t *testing.T) {
	app := newTestApp(t)
	u, _ := app.ensureOwner()
	c := pktViewCapture(t)
	do := func(fn string, query string, cid string, out any) int {
		w := httptest.NewRecorder()
		r := withPrincipal(httptest.NewRequest("GET", "/x?"+query, nil), principal{User: u})
		r.SetPathValue("id", c.ID)
		if cid != "" {
			r.SetPathValue("cid", cid)
		}
		switch fn {
		case "exchanges":
			app.handlePktExchanges(w, r)
		case "chains":
			app.handlePktChains(w, r)
		case "chain":
			app.handlePktChain(w, r)
		case "findings":
			app.handlePktFindings(w, r)
		case "overview":
			app.handlePktOverview(w, r)
		case "ladder":
			app.handlePktLadder(w, r)
		}
		if w.Code == 200 && out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatalf("%s: %v", fn, err)
			}
		}
		return w.Code
	}

	var ex struct {
		Exchanges []pktExchange `json:"exchanges"`
		Matched   int           `json:"matched"`
	}
	if code := do("exchanges", "filter=proto:ldap+slower:150ms+-%22connection%22&limit=3", "", &ex); code != 200 || ex.Matched != 8 || len(ex.Exchanges) != 3 {
		t.Fatalf("exchanges: %d, %d matched, %d returned", code, ex.Matched, len(ex.Exchanges))
	}
	if code := do("exchanges", "filter=colour:red", "", nil); code != 400 {
		t.Fatalf("bad filter answered %d", code)
	}

	var ch struct {
		Chains []struct {
			ID       int    `json:"id"`
			Label    string `json:"label"`
			Findings int    `json:"findings"`
		} `json:"chains"`
	}
	if do("chains", "", "", &ch); len(ch.Chains) != 2 || ch.Chains[0].Findings == 0 {
		t.Fatalf("chains %+v", ch.Chains)
	}

	var det pktChainDetail
	if code := do("chain", "delay=intranet-01:200", "0", &det); code != 200 || det.Time.Buckets[0].Host != "intranet-01" ||
		det.Time.Buckets[0].Note == "" || len(det.Tree) == 0 || len(det.RoundTrips) == 0 {
		t.Fatalf("chain detail: %d %+v", code, det.Time.Buckets)
	}
	if code := do("chain", "", "99", nil); code != 404 {
		t.Fatalf("missing chain answered %d", code)
	}

	var fd struct {
		Findings []pktFinding `json:"findings"`
		Issues   []any        `json:"issues"`
	}
	if do("findings", "", "", &fd); len(fd.Findings) == 0 || len(fd.Issues) == 0 {
		t.Fatalf("findings %d, issues %d", len(fd.Findings), len(fd.Issues))
	}

	var ov struct {
		Lanes []pktLane `json:"lanes"`
	}
	if do("overview", "buckets=50", "", &ov); len(ov.Lanes) != 3 || len(ov.Lanes[0].Counts) != 50 {
		t.Fatalf("overview lanes %+v", ov.Lanes)
	}

	var ld struct {
		Rows      []pktLadderRow `json:"rows"`
		Lifelines []pktLifeline  `json:"lifelines"`
	}
	if do("ladder", "level=chain&open=0", "", &ld); len(ld.Rows) < 10 || ld.Rows[0].Kind != "chain" || !ld.Rows[0].Open {
		t.Fatalf("ladder chain level: %d rows", len(ld.Rows))
	}
	if len(ld.Lifelines) != 3 || ld.Lifelines[0].Name != "ps-02" || ld.Lifelines[1].Name != "ps-01" || ld.Lifelines[2].Name != "intranet-01" {
		t.Fatalf("lifelines %+v", ld.Lifelines)
	}
	for _, lvl := range []string{"exchange", "message", "frame"} {
		ld.Rows = nil
		if code := do("ladder", "level="+lvl, "", &ld); code != 200 || len(ld.Rows) == 0 {
			t.Fatalf("ladder %s: %d, %d rows", lvl, code, len(ld.Rows))
		}
		for i := 1; i < len(ld.Rows) && lvl != "exchange"; i++ {
			if ld.Rows[i].T < ld.Rows[i-1].T {
				t.Fatalf("ladder %s out of time order at %d", lvl, i)
			}
		}
	}
	secret := false
	do("ladder", "level=message&filter=proto:ldap", "", &ld)
	for _, r := range ld.Rows {
		secret = secret || r.Secret
	}
	if !secret {
		t.Fatal("no LDAP message row flagged as carrying a secret")
	}
}

// A closed chain's row brings the lifelines of every host it touched: the directory is on
// the Ladder before the login is opened.
func TestPktLadderClosedChainShowsItsHosts(t *testing.T) {
	m := pktLabModel(t, "slow")
	rows, _ := m.ladderRows("chain", pktViewQuery{Limit: 50, To: 1e18}, nil)
	var names []string
	for _, l := range m.lifelines(rows) {
		names = append(names, l.Name)
	}
	if strings.Join(names, " ") != "ps-02 ps-01 intranet-01" {
		t.Errorf("lifelines of the closed login chain: %v", names)
	}
}
