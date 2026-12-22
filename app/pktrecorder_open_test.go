package main

import (
	"context"
	"encoding/base64"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// pktRingNode is a fake node for the flight recorder: the slice files tcpdump has written, their
// mtimes, and the node's clock. It answers the recorder's list, take and copy scripts; a copy of
// the newest slice can be made to end inside a record (tcpdump writing it).
type pktRingNode struct {
	Engine
	mu      sync.Mutex
	now     int64
	files   map[string]*pktRingFile
	copies  int
	partial int // bytes a copy of the newest slice lacks
}

type pktRingFile struct {
	data  []byte
	mtime int64
}

func (n *pktRingNode) Exec(_ context.Context, _ string, cmd []string, env []string) (ExecResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	get := func(k string) string {
		for _, kv := range env {
			if strings.HasPrefix(kv, k+"=") {
				return kv[len(k)+1:]
			}
		}
		return ""
	}
	switch cmd[len(cmd)-1] {
	case pktRingListScript:
		var names []string
		for name := range n.files {
			if strings.HasPrefix(name, get("ID")+".") {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		var b strings.Builder
		for _, name := range names {
			f := n.files[name]
			b.WriteString(name + " " + strconv.FormatInt(f.mtime, 10) + " " + strconv.Itoa(len(f.data)) + "\n")
		}
		b.WriteString("now " + strconv.FormatInt(n.now, 10) + "\n")
		return ExecResult{Stdout: b.String()}, nil
	case pktRingTakeScript:
		f := n.files[get("NAME")]
		if f == nil {
			return ExecResult{}, nil
		}
		delete(n.files, get("NAME"))
		return ExecResult{Stdout: base64.StdEncoding.EncodeToString(f.data)}, nil
	case pktRingCopyScript:
		f := n.files[get("NAME")]
		if f == nil {
			return ExecResult{}, nil
		}
		n.copies++
		return ExecResult{Stdout: base64.StdEncoding.EncodeToString(f.data[:len(f.data)-n.partial])}, nil
	}
	return ExecResult{}, nil // the live read of a plain capture's file, the clean-up
}

// pktRingFrame is a record of a slice file, at base+at seconds.
type pktRingFrame struct {
	at    float64
	frame []byte
}

// pktRingSliceFile is one slice file: a pcap of the frames given.
func pktRingSliceFile(base int64, frames ...pktRingFrame) []byte {
	b := newPcap(pktLinkEther)
	b.t0 = time.Unix(base, 0)
	for _, f := range frames {
		b.frame(time.Duration(f.at*float64(time.Second)), f.frame)
	}
	return b.buf
}

// A slow query on a quiet server: the request is in slice A, its answer in slice B, and nothing
// follows, so tcpdump never closes B. B is read as a provisional copy once quiet for a slice, the
// trigger fires on that poll, the node keeps B until it closes, and the capture holds each frame
// once. With a query longer than the window, A stays while it is the slice before the newest.
func TestPktRingQuietReply(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sleep int64 // seconds between the request and its answer, even
		want  int   // frames in the capture: the hit's window, 5 s before it
	}{{"sleep 4", 4, 4}, {"sleep 14, longer than the window", 14, 2}} {
		t.Run(tc.name, func(t *testing.T) {
			// The trim uses the app's clock: the answer is a second or two before it.
			base := time.Now().Unix() - tc.sleep - 2
			base -= base % 2
			q := append([]byte{comQuery}, []byte("SELECT SLEEP(4)")...)
			sliceA := pktRingSliceFile(base,
				pktRingFrame{0.2, c2s(500, 9100, tcpACK|tcpPSH, mysqlPkt(0, q))},
				pktRingFrame{0.24, s2c(9100, 520, tcpACK, nil)})
			bTS := base + tc.sleep
			sliceB := pktRingSliceFile(base,
				pktRingFrame{float64(tc.sleep) + 0.3, s2c(9100, 520, tcpACK|tcpPSH, okPacket(1, 0, 0))},
				pktRingFrame{float64(tc.sleep) + 0.31, c2s(520, 9111, tcpACK, nil)})

			c := pktTestRecCapture(pktRing{Seconds: 5}, []pktTrigger{{Kind: pktTrigSlow, Proto: "mysql", ThresholdMs: 3000}})
			c.State = "capturing"
			tap := c.Taps[0]
			tap.State, tap.Port = "capturing", 3306
			id := c.ID + "-" + tap.ID
			name := func(ts int64) string { return id + "." + strconv.FormatInt(ts, 10) + ".cap" }
			node := &pktRingNode{files: map[string]*pktRingFile{name(base): {sliceA, base}}, partial: 7}
			a := &App{}
			ctx := withEngine(context.Background(), node)

			// Waiting for the answer: A is the newest, quiet; a copy of it is read once.
			for now := base + 2; now < bTS+2; now += pktRingSlice {
				node.now = now
				if a.pktRingPoll(ctx, c, nil) {
					t.Fatalf("ended at %d before the answer", now-base)
				}
			}
			if node.copies != 1 || node.files[name(base)] == nil {
				t.Fatalf("A while quiet: %d copies, on the node: %v", node.copies, node.files[name(base)] != nil)
			}
			// The answer opens B (A closes); nothing follows. One slice later B is copied, A is
			// taken, and the trigger fires on that poll.
			node.files[name(bTS)] = &pktRingFile{sliceB, bTS}
			node.now = bTS + 1
			if a.pktRingPoll(ctx, c, nil) {
				t.Fatal("fired before B was quiet for a slice")
			}
			node.now = bTS + 2
			if !a.pktRingPoll(ctx, c, nil) {
				t.Fatalf("no hit with the answer quiet in the newest slice: %+v", c.Recorder)
			}
			c.mu.Lock()
			hits := append([]pktRecorderHit{}, c.Recorder.Hits...)
			n := len(tap.ring)
			c.mu.Unlock()
			if len(hits) != 1 || !strings.Contains(hits[0].What, "MySQL answered in") || n != 2 {
				t.Fatalf("hits %+v, %d slices kept", hits, n)
			}
			if node.files[name(bTS)] == nil || node.files[name(base)] != nil {
				t.Fatal("B must stay on the node while tcpdump may write it, A is taken")
			}
			// The recording ends: B is taken whole and replaces its copy, which lacked a record.
			buf, err := a.pktRingFinish(ctx, c, tap, id)
			if err != nil {
				t.Fatal(err)
			}
			d, err := pktDecode(buf, pktDecodeOpts{ServerPort: 3306, Engine: pktEngineMySQL})
			if err != nil {
				t.Fatal(err)
			}
			seen := map[string]bool{}
			for i := range d.Packets {
				k := pktCheckedKey(&d.Packets[i])
				if seen[k] {
					t.Errorf("frame %d twice in the capture", d.Packets[i].No)
				}
				seen[k] = true
			}
			if len(d.Packets) != tc.want {
				t.Errorf("%d frames in the capture, want %d", len(d.Packets), tc.want)
			}
			if len(node.files) != 0 {
				t.Errorf("left on the node: %d", len(node.files))
			}
		})
	}
}

// A provisional copy is replaced by the next copy and by the closed slice, in the window or in a
// hit's segment; a copy of a slice already closed is dropped.
func TestPktRingAddReplacesCopies(t *testing.T) {
	c := pktTestRecCapture(pktRing{Seconds: 5}, []pktTrigger{{Kind: pktTrigTCP, Event: "reset"}})
	tap := c.Taps[0]
	hdr := make([]byte, 24)
	s := func(ts int64, n int, open bool) pktRingSliceData {
		return pktRingSliceData{TS: ts, Data: append(append([]byte{}, hdr...), make([]byte, n)...), Open: open, Size: int64(24 + n)}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ringAdd(tap, []pktRingSliceData{s(100, 1, false), s(102, 2, true)})
	if tap.ringOpen != "102:26" {
		t.Errorf("mark %q", tap.ringOpen)
	}
	c.ringAdd(tap, []pktRingSliceData{s(102, 3, true)})
	c.ringAdd(tap, []pktRingSliceData{s(102, 4, false), s(104, 5, true)})
	if len(tap.ring) != 3 || len(tap.ring[1].Data) != 28 || tap.ring[1].Open || tap.ringOpen != "104:29" {
		t.Fatalf("window: %+v %q", tap.ring, tap.ringOpen)
	}
	c.ringAdd(tap, []pktRingSliceData{s(102, 9, true)}) // a late copy of a closed slice
	if len(tap.ring) != 3 || len(tap.ring[1].Data) != 28 {
		t.Fatalf("a late copy changed the window: %+v", tap.ring)
	}
	// The copy went into a hit's segment: the closed slice replaces it there.
	c.closeSegmentTap(tap, pktRecorderHit{TS: 104.5, From: 99, To: 105})
	c.ringAdd(tap, []pktRingSliceData{s(104, 6, false)})
	seg := c.recState().segs[tap.ID]
	if len(tap.ring) != 0 || len(seg) != 3 || len(seg[2].Data) != 30 || seg[2].Open || tap.ringOpen != "" {
		t.Fatalf("segment: %+v, window %+v, mark %q", seg, tap.ring, tap.ringOpen)
	}
}

func TestPktPcapWhole(t *testing.T) {
	b := pktRingSliceFile(1000, pktRingFrame{0.1, c2s(1, 1, tcpACK, nil)}, pktRingFrame{0.2, s2c(1, 1, tcpACK, []byte("hello"))})
	if got := pktPcapWhole(b); len(got) != len(b) {
		t.Errorf("a whole file cut to %d of %d", len(got), len(b))
	}
	first := 24 + 16 + len(c2s(1, 1, tcpACK, nil))
	for _, cut := range []int{1, 10, 20, len(b) - first - 1} {
		if got := pktPcapWhole(b[:len(b)-cut]); len(got) != first {
			t.Errorf("cut %d: kept %d, want %d", cut, len(got), first)
		}
	}
	if got := pktPcapWhole(b[:20]); len(got) != 20 {
		t.Error("a short file changed")
	}
}
