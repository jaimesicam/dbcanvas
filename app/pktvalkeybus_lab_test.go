package main

import (
	"os"
	"strings"
	"testing"
)

// The Valkey lab (dbcanvas-notes/packets-lab-2026-12-19/valkey): a cluster PUBLISH fans
// out as light bus messages, which are shorter than the bus header, and a replica's
// header carries its primary's slot bitmap.
func TestPktValkeyBusLab(t *testing.T) {
	read := func(name string) *pktDecoded {
		b, err := os.ReadFile("testdata/packets-lab/valkey/" + name)
		if err != nil {
			t.Fatal(err)
		}
		d, err := pktDecode(b, pktDecodeOpts{Engine: "valkey", ServerPort: 6379})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := read("s6-pubsub-cluster-vkc-2.cap")
	light, lost := 0, 0
	for _, p := range d.Packets {
		if strings.Contains(p.Info, "PUBLISH (light), channel \"news\"") {
			light++
		}
		if strings.Contains(p.Info, "[framing lost]") {
			lost++
		}
	}
	if light == 0 {
		t.Errorf("no light PUBLISH decoded")
	}
	if lost != 0 {
		t.Errorf("%d frames lost framing", lost)
	}
	d = read("idle-bus-vkc-1.cap")
	replicas, claims := 0, 0
	for _, p := range d.Packets {
		if strings.Contains(p.Info, "replica of") {
			replicas++
		}
		if strings.Contains(p.Info, "claims") {
			claims++
		}
	}
	if replicas == 0 || claims == 0 {
		t.Errorf("replicas %d, primaries claiming slots %d: want both", replicas, claims)
	}
	t.Logf("light %d, replicas %d, claims %d", light, replicas, claims)
}
