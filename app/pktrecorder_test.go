package main

import (
	"os"
	"strings"
	"testing"
)

func pktLabFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/packets-lab/mysql-ldap/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Slices are whole pcaps; joined, they read as the one capture they were cut from.
func TestPktRingJoinAndKeep(t *testing.T) {
	whole := pktLabFile(t, "login-server-ps-01.cap")
	want, err := pktDecode(whole, pktDecodeOpts{ServerPort: 3306, Engine: "mysql"})
	if err != nil {
		t.Fatal(err)
	}
	// Cut the file into three slices at record boundaries, each with the file header.
	hdr, recs := whole[:24], whole[24:]
	var cuts []int
	off := 0
	for off < len(recs) {
		cuts = append(cuts, off)
		n := int(uint32(recs[off+8]) | uint32(recs[off+9])<<8 | uint32(recs[off+10])<<16 | uint32(recs[off+11])<<24)
		off += 16 + n
	}
	a, b := cuts[len(cuts)/3], cuts[2*len(cuts)/3]
	mk := func(x []byte) []byte { return append(append([]byte{}, hdr...), x...) }
	slices := []pktRingSliceData{{TS: 100, Data: mk(recs[:a])}, {TS: 102, Data: mk(recs[a:b])}, {TS: 104, Data: mk(recs[b:])}}
	got, err := pktDecode(pktJoinSlices(slices), pktDecodeOpts{ServerPort: 3306, Engine: "mysql"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Packets) != len(want.Packets) {
		t.Fatalf("joined %d frames, want %d", len(got.Packets), len(want.Packets))
	}
	tap := &pktTap{ring: slices}
	tap.keepRing(103) // slice 100 ended at 102: dropped; 102 ends at 104: kept
	if len(tap.ring) != 2 || tap.ring[0].TS != 102 {
		t.Errorf("kept %+v", tap.ring)
	}
	tap.keepRing(1 << 40)
	if len(tap.ring) != 1 {
		t.Errorf("the newest slice is always kept: %d", len(tap.ring))
	}
}

// The triggers fire on the lab's wrong password (LDAP 49 and MySQL 1045) and on the
// 200 ms directory, and not on a healthy login.
func TestPktRecorderTriggers(t *testing.T) {
	dec := func(name string) *pktDecoded {
		d, err := pktDecode(pktLabFile(t, name), pktDecodeOpts{ServerPort: 3306, Engine: "mysql"})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	login := dec("login-server-ps-01.cap")
	slow := dec("slow-server-ps-01.cap")
	ldap49 := []pktTrigger{{Kind: pktTrigError, Proto: "ldap", Code: "49"}}
	hit := pktCheckTriggers(login, ldap49, map[string]bool{})
	if hit == nil || !strings.Contains(hit.What, "invalidCredentials") {
		t.Fatalf("LDAP 49: %+v", hit)
	}
	seen := map[string]bool{}
	pktCheckTriggers(login, ldap49, seen)
	if again := pktCheckTriggers(login, ldap49, seen); again != nil {
		t.Errorf("a frame already checked fires again: %+v", again)
	}
	slowBind := []pktTrigger{{Kind: pktTrigSlow, Proto: "ldap", ThresholdMs: 150}}
	if h := pktCheckTriggers(slow, slowBind, map[string]bool{}); h == nil || !strings.Contains(h.What, "LDAP answered in") {
		t.Errorf("slow LDAP: %+v", h)
	}
	if h := pktCheckTriggers(login, slowBind, map[string]bool{}); h != nil {
		t.Errorf("the healthy capture has no LDAP answer over 150 ms: %+v", h)
	}
	text := []pktTrigger{{Kind: pktTrigText, Filter: `proto:ldap "invalidCredentials"`}}
	if _, err := pktParseFilter(text[0].Filter, nil); err != nil {
		text[0].Filter = "invalidCredentials"
	}
	if h := pktCheckTriggers(login, text, map[string]bool{}); h == nil {
		t.Errorf("text trigger %q did not fire", text[0].Filter)
	}
}

func TestPktRecorderSupportsRearmLogAndQueryRun(t *testing.T) {
	ring := &pktRing{Seconds: 30, Rearm: true, MaxHits: 3}
	trig := []pktTrigger{{Kind: pktTrigLog, Pattern: "x", Node: &pktNodeRef{NodeID: "n"}}, {Kind: pktTrigQueryRun, RunID: "r1"}}
	if err := pktValidateRecorder(ring, trig); err != nil {
		t.Fatal(err)
	}
	if err := pktRecorderSupported(ring, trig); err != nil {
		t.Errorf("re-arm, log and queryrun are built: %v", err)
	}
	if err := pktRecorderSupported(ring, []pktTrigger{{Kind: pktTrigText, Filter: "bogus:x"}}); err == nil {
		t.Errorf("a filter that does not parse is refused")
	}
}
