package main

import (
	"math"
	"os"
	"strings"
	"testing"
)

// The lab run of 2026-12-19 (testdata/packets-lab/mysql-ldap): a MySQL login through
// OpenLDAP, tapped on the client (ps-02, 10.112.1.4), the server (ps-01, 10.112.1.3)
// and the directory (intranet-01, 10.112.1.2) at once.
func pktLabTaps(t *testing.T, prefix string, source string) []*pktTap {
	t.Helper()
	files := []struct{ file, label, ip string }{
		{prefix + "-client-ps-02.cap", "ps-02", "10.112.1.4"},
		{prefix + "-server-ps-01.cap", "ps-01", "10.112.1.3"},
		{prefix + "-directory-intranet-01.cap", "intranet-01", "10.112.1.2"},
	}
	var taps []*pktTap
	for i, f := range files {
		buf, err := os.ReadFile("testdata/packets-lab/mysql-ldap/" + f.file)
		if err != nil {
			t.Skip("lab captures not present: " + err.Error())
		}
		d, err := pktDecode(buf, pktDecodeOpts{PortRoles: pktKnownPortRoles(), NoDefault: true})
		if err != nil {
			t.Fatal(err)
		}
		tap := &pktTap{ID: pktTapIDs(3)[i], Label: f.label, Source: source, raw: buf, decoded: d}
		if source == "node" {
			tap.Addresses = []string{f.ip}
		}
		taps = append(taps, tap)
	}
	return taps
}

func TestPktMergeThreeTaps(t *testing.T) {
	taps := pktLabTaps(t, "login", "node")
	sightings := 0
	for _, tp := range taps {
		sightings += len(tp.decoded.Packets)
	}
	d := pktMerge(taps, map[string]pktHost{
		"10.112.1.2": {IP: "10.112.1.2", Name: "intranet-01"},
		"10.112.1.3": {IP: "10.112.1.3", Name: "ps-01"},
		"10.112.1.4": {IP: "10.112.1.4", Name: "ps-02"},
	})
	// Every frame in the three files is between two tapped hosts, so each was recorded
	// twice: 470 sightings, 235 frames.
	if sightings != 470 || len(d.Packets) != 235 {
		t.Fatalf("sightings %d, frames %d; want 470 and 235", sightings, len(d.Packets))
	}
	maxTransit := 0.0
	for i, p := range d.Packets {
		if p.No != i+1 {
			t.Fatalf("frame %d numbered %d", i+1, p.No)
		}
		if len(p.Seen) != 2 {
			t.Fatalf("frame %d (%s → %s %s) seen at %d taps", p.No, p.Src, p.Dst, p.Info, len(p.Seen))
		}
		if p.TransitUs == nil || *p.TransitUs < 0 {
			t.Fatalf("frame %d has no transit, or a negative one: %v", p.No, p.TransitUs)
		}
		maxTransit = math.Max(maxTransit, *p.TransitUs)
		for _, is := range p.Issues {
			if strings.HasPrefix(is, "Not seen at") {
				t.Fatalf("frame %d reported lost: %s", p.No, is)
			}
		}
		if i > 0 && p.TSUnix < d.Packets[i-1].TSUnix {
			t.Fatalf("frames out of order at %d", p.No)
		}
	}
	if maxTransit > 1000 {
		t.Fatalf("transit up to %.0f µs between containers of one host", maxTransit)
	}
	for _, tp := range taps[1:] {
		if tp.Clock.How != "shared" {
			t.Fatalf("%s clock %+v, want shared", tp.Label, tp.Clock)
		}
	}
	// The LDAP connections are one stream each across ps-01 and intranet-01.
	ldap := 0
	for _, s := range d.Streams {
		if strings.HasSuffix(s.Server, ":389") {
			ldap++
			if len(s.Taps) != 2 {
				t.Fatalf("LDAP stream %s seen at %v", s.Client, s.Taps)
			}
		}
	}
	if ldap < 6 {
		t.Fatalf("%d LDAP streams, want the 6 the three LDAP logins opened, at least", ldap)
	}
	// Peers seen from the client: the server and the directory (its DNS).
	peers := map[string]pktPeer{}
	for _, p := range taps[0].Peers {
		peers[p.Name] = p
	}
	if peers["ps-01"].Protos["MySQL"] == 0 || peers["intranet-01"].Protos["DNS"] == 0 {
		t.Fatalf("client's peers: %+v", taps[0].Peers)
	}
}

// Uploaded files carry no addresses and no shared clock: both are worked out.
func TestPktMergeUploadedClocks(t *testing.T) {
	taps := pktLabTaps(t, "slow", "upload")
	// Pretend the directory's file came from a host 2.5 s ahead.
	for i := range taps[2].decoded.Packets {
		taps[2].decoded.Packets[i].TSUnix += 2.5
	}
	d := pktMerge(taps, nil)
	if got := taps[2].Addresses; len(got) != 1 || got[0] != "10.112.1.2" {
		t.Fatalf("inferred addresses %v", got)
	}
	c := taps[2].Clock
	if c.How != "matched" || math.Abs(c.OffsetUs-2.5e6) > 200 || c.BoundUs > 200 {
		t.Fatalf("clock %+v, want an offset of 2.5 s within 200 µs", c)
	}
	for _, p := range d.Packets {
		if p.TransitUs != nil && (*p.TransitUs < -200 || *p.TransitUs > 1000) {
			t.Fatalf("frame %d transit %.0f µs after alignment", p.No, *p.TransitUs)
		}
	}
}

// One tap is passed through untouched: same frames, numbers and streams.
func TestPktMergeOneTapUnchanged(t *testing.T) {
	buf, err := os.ReadFile("testdata/packets-lab/mysql-ldap/login-server-ps-01.cap")
	if err != nil {
		t.Skip(err)
	}
	d, _ := pktDecode(buf, pktDecodeOpts{ServerPort: 3306, Engine: pktEngineMySQL})
	n, s := len(d.Packets), len(d.Streams)
	m := pktMerge([]*pktTap{{ID: "t1", Label: "ps-01", Source: "node", decoded: d}}, nil)
	if m != d || len(m.Packets) != n || len(m.Streams) != s || m.Packets[0].Seen != nil || m.Packets[0].Tap != "" {
		t.Fatal("a single tap was changed by the merge")
	}
}

// A frame the sender's tap has and the receiver's tap does not is lost between them.
func TestPktMergeLostBetweenTaps(t *testing.T) {
	taps := pktLabTaps(t, "login", "node")
	dir := taps[2].decoded
	// Drop one LDAP request from the directory's file, in the middle of the capture.
	drop := -1
	for i, p := range dir.Packets {
		if p.Dst == "10.112.1.2:389" && p.PayloadLen > 50 && p.TSUnix > dir.Packets[0].TSUnix+1 {
			drop = i
			break
		}
	}
	if drop < 0 {
		t.Fatal("no LDAP request to drop")
	}
	dir.Packets = append(dir.Packets[:drop:drop], dir.Packets[drop+1:]...)
	d := pktMerge(taps, nil)
	lost := 0
	for _, p := range d.Packets {
		for _, is := range p.Issues {
			if strings.HasPrefix(is, "Not seen at intranet-01 — lost between ps-01 and intranet-01") {
				lost++
			}
		}
	}
	if lost != 1 {
		t.Fatalf("%d frames reported lost, want 1", lost)
	}
}
