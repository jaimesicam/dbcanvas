package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// A capture of several taps written to the data folder comes back with the same frames
// after its decode is dropped from memory, as it would after a restart.
func TestPktStoreRoundTrip(t *testing.T) {
	t.Setenv("DBCANVAS_DATA", t.TempDir())
	taps := pktLabTaps(t, "login", "node")
	c := &pktCapture{ID: "storetest1", Source: "node", State: "decoding", Start: "2026-12-19T03:00:00Z", Taps: taps, mu: &sync.Mutex{}}
	for _, tp := range taps {
		tp.State = "ready"
		tp.Port, tp.Ports = 0, pktKnownPortRoles()
	}
	c.finishTaps(map[string]pktHost{"10.112.1.3": {IP: "10.112.1.3", Name: "ps-01"}})
	pktSave(c) // finishTaps saves in the background too; this waits for it
	want := len(c.snapshot().Packets)
	if _, err := os.Stat(filepath.Join(pktStoreDir(), "storetest1", "t3.pcap")); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.decoded = nil
	for _, tp := range c.Taps {
		tp.raw, tp.decoded = nil, nil
	}
	c.mu.Unlock()
	d := c.snapshot()
	if d == nil || len(d.Packets) != want {
		t.Fatalf("reopened with %v frames, want %d", d, want)
	}
	if d.Packets[0].Seen == nil {
		t.Fatal("reopened capture lost its sightings")
	}
}

// The three taps written as one pcapng file read back with every sighting.
func TestPktPCAPNGExport(t *testing.T) {
	taps := pktLabTaps(t, "login", "node")
	want := 0
	for _, tp := range taps {
		want += len(tp.decoded.Packets)
	}
	pktMerge(taps, nil)
	b := pktWritePCAPNG(taps)
	d, err := pktDecode(b, pktDecodeOpts{PortRoles: pktKnownPortRoles(), NoDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	if d.Format != "pcapng" || len(d.Packets) != want {
		t.Fatalf("format %s, %d frames; want pcapng and %d", d.Format, len(d.Packets), want)
	}
	for i := 1; i < len(d.Packets); i++ {
		if d.Packets[i].TSUnix < d.Packets[i-1].TSUnix {
			t.Fatalf("frame %d out of order", i+1)
		}
	}
}

// A kept capture remembers what started it, so Try it works after a restart.
func TestPktStoredCaptureKeepsItsRequest(t *testing.T) {
	c := &pktCapture{ID: "x1", Source: "node", State: "ready", mu: &sync.Mutex{},
		Request: &pktStartBody{Recipe: "directory-login", Taps: []pktTapSpec{{StackID: 7, NodeID: "n-ps-01"}}}}
	b, err := json.Marshal(c.public())
	if err != nil {
		t.Fatal(err)
	}
	got := pktStoredCapture(b)
	if got == nil || len(got.start.Taps) != 1 || got.start.Recipe != "directory-login" {
		t.Fatalf("reloaded start: %+v", got)
	}
}
