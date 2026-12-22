package main

// pktrecorder.go — the flight recorder (spec 7.7).
//
// A capture with a ring records on every tap into two-second slice files (tcpdump -G).
// Every couple of seconds the app reads each closed slice off the node and deletes it
// there, so a node never holds more than the slice being written; the app keeps the
// slices of the last N seconds per tap and drops older ones. tcpdump starts the next
// slice only when a packet arrives, so on a quiet server the newest slice can hold the
// answer to a slow query for as long as the quiet lasts: once it has not changed for a
// slice, a copy of it is read without deleting it (tcpdump -U writes every packet out)
// and kept as a provisional tail, replaced by the slice itself once it closes. The slices kept so far are
// decoded and merged like a live capture, and the frames that are new since the last
// look are checked against the triggers. When one fires, the recorder keeps everything
// from N seconds before it, records afterS more, then ends; the slices are joined into
// one pcap per tap and decoded as any capture is.
//
// With re-arm, a hit keeps its window [hit-seconds, hit+afterS] as a segment and the
// recorder goes on rolling until maxHits or the wait limit; the capture is every
// segment joined per tap. Segments count toward pktRingMaxBytes per tap. Besides the
// frames, a trigger may watch a tapped node's server log or a Query Runner run
// (pktrectrig.go).

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	pktRingSlice   = 2               // seconds per slice file
	pktRingMaxLife = pktMaxSeconds   // the longest a recorder waits for its trigger
	pktRingPollGap = 2 * time.Second // how often closed slices are read and checked
	pktRingSliceRe = `^[A-Za-z0-9_-]+\.[0-9]+\.cap$`
)

var pktRingSliceName = regexp.MustCompile(pktRingSliceRe)

// pktRingMaxBytes bounds what a recorder keeps per tap, whatever the window: the rolling
// window and, with re-arm, every segment kept. A variable for the tests.
var pktRingMaxBytes = 64 << 20

// pktRingSliceData is one slice file read off a node: its start (from the file name)
// and its bytes, a whole pcap with its own file header.
type pktRingSliceData struct {
	TS   int64
	Data []byte
	// Open marks a provisional copy of the newest slice, read while tcpdump may still add to
	// it; the next copy or the closed slice replaces it. Size is the file's size when read.
	Open bool
	Size int64
}

// pktRecorderInfo is what the page shows of a flight recording.
type pktRecorderInfo struct {
	Ring     pktRing      `json:"ring"`
	Triggers []pktTrigger `json:"triggers"`
	State    string       `json:"state"` // armed | triggered | done
	// Hit is the first trigger that fired: which, when, and the frame that fired it. Hits
	// is every one, in order, each with the window kept around it; a recording that does
	// not re-arm has at most one.
	Hit  *pktRecorderHit  `json:"hit,omitempty"`
	Hits []pktRecorderHit `json:"hits,omitempty"`
	// Kept is the window held so far, in seconds, over every tap.
	KeptS float64 `json:"keptS"`
	// Ended says why the recording ended: hits (the last hit allowed was kept), wait (the
	// wait limit came first), stopped (stopped by hand, or a tap ended), memory (the kept
	// segments reached pktRingMaxBytes on a tap); EndNote says it in words when needed.
	Ended   string `json:"ended,omitempty"`
	EndNote string `json:"endNote,omitempty"`
	// Notes are what the page should know but is not a hit: a Query Runner run that
	// finished without firing, a server log that could no longer be read.
	Notes []string `json:"notes,omitempty"`
	// Cores are the live cores taken at the hits, when the ring asks for them: one per hit, up
	// to pktCoresMax (pktcore.go). Core is the latest of them, as it was when a recording took
	// one only.
	Core  *pktHitCore  `json:"core,omitempty"`
	Cores []pktHitCore `json:"cores,omitempty"`
}

type pktRecorderHit struct {
	Trigger int     `json:"trigger"`
	TS      float64 `json:"ts"`
	What    string  `json:"what"`
	Frame   int     `json:"frame"`
	Tap     string  `json:"tap,omitempty"`
	// From and To are the window kept around the hit, epoch seconds: Seconds before it
	// and AfterS after it.
	From float64 `json:"from,omitempty"`
	To   float64 `json:"to,omitempty"`
}

// maxHits is how many hits a ring keeps before the recording ends.
func (r *pktRing) maxHits() int {
	if r == nil || !r.Rearm || r.MaxHits < 1 {
		return 1
	}
	return r.MaxHits
}

// pktRecorderSupported refuses what is validated but cannot run: a text trigger whose
// filter does not parse. Everything a log or queryrun trigger needs from the capture (a
// tapped node, a run still going) is checked by pktRecorderStart.
func pktRecorderSupported(ring *pktRing, triggers []pktTrigger) error {
	for i, t := range triggers {
		if t.Kind == pktTrigText {
			if _, err := pktParseFilter(t.Filter, nil); err != nil {
				return fmt.Errorf("triggers[%d]: %v", i, err)
			}
		}
	}
	return nil
}

// pktRingListScript lists a tap's slice files. Each line is "<name> <mtime> <size>", then
// "now <epoch>": tcpdump only starts the next file when a packet arrives, so on a quiet node
// the newest slice may never be followed by another, and its mtime says how long it has
// been quiet.
const pktRingListScript = `cd "$DIR" 2>/dev/null || exit 0
for f in "$ID".*.cap; do [ -f "$f" ] && echo "$f $(stat -c '%Y %s' "$f")"; done
echo "now $(date +%s)"; exit 0`

// pktRingTakeScript prints one slice as base64 and deletes it.
const pktRingTakeScript = `f="$DIR/$NAME"; [ -f "$f" ] && base64 -w0 "$f" && rm -f "$f"; exit 0`

// pktRingCopyScript prints the newest slice as base64 and leaves it: tcpdump may still
// write to it.
const pktRingCopyScript = `f="$DIR/$NAME"; [ -f "$f" ] && base64 -w0 "$f"; exit 0`

// pktRingOpenMark names a provisional copy: the slice's start and the file's size.
func pktRingOpenMark(ts, size int64) string { return fmt.Sprintf("%d:%d", ts, size) }

// pktRingTake reads the tap's slice files off the node and deletes them there: all of
// them when all is set (the recording has stopped), else every closed one, and a copy of
// the newest (Open) when it has been quiet for a slice and changed since the copy named
// by openSeen.
func (a *App) pktRingTake(ctx context.Context, containerID, id string, all bool, openSeen string) ([]pktRingSliceData, error) {
	if !pktSafeName.MatchString(id) {
		return nil, fmt.Errorf("invalid capture id")
	}
	res, err := a.engCtx(ctx).Exec(ctx, containerID, []string{"bash", "-c", pktRingListScript},
		[]string{"DIR=" + pktCapDir, "ID=" + id})
	if err != nil {
		return nil, err
	}
	type named struct {
		name            string
		ts, mtime, size int64
	}
	var files []named
	var now int64
	for _, line := range strings.Split(res.Stdout, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "now" {
			now, _ = strconv.ParseInt(f[1], 10, 64)
			continue
		}
		if len(f) != 3 {
			continue
		}
		l := f[0]
		mtime, _ := strconv.ParseInt(f[1], 10, 64)
		size, _ := strconv.ParseInt(f[2], 10, 64)
		if !pktRingSliceName.MatchString(l) || !strings.HasPrefix(l, id+".") {
			continue
		}
		ts, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(l, id+"."), ".cap"), 10, 64)
		if err != nil {
			continue
		}
		files = append(files, named{l, ts, mtime, size})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ts < files[j].ts })
	var open *named
	if n := len(files); !all && n > 0 {
		// tcpdump may still be writing the newest: it is copied, never deleted, and only
		// once it has been quiet for a slice (a reply waiting there for more traffic).
		if last := files[n-1]; now > 0 && now-last.mtime >= pktRingSlice && pktRingOpenMark(last.ts, last.size) != openSeen {
			open = &last
		}
		files = files[:n-1]
	}
	var out []pktRingSliceData
	for _, f := range files {
		r, err := a.engCtx(ctx).Exec(ctx, containerID, []string{"bash", "-c", pktRingTakeScript},
			[]string{"DIR=" + pktCapDir, "NAME=" + f.name})
		if err != nil {
			return out, err
		}
		b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(r.Stdout))
		if err != nil || len(b) < 24 {
			continue
		}
		out = append(out, pktRingSliceData{TS: f.ts, Data: b, Size: f.size})
	}
	if open != nil {
		r, err := a.engCtx(ctx).Exec(ctx, containerID, []string{"bash", "-c", pktRingCopyScript},
			[]string{"DIR=" + pktCapDir, "NAME=" + open.name})
		if err != nil {
			return out, err
		}
		b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(r.Stdout))
		if b = pktPcapWhole(b); err == nil && len(b) >= 24 {
			out = append(out, pktRingSliceData{TS: open.ts, Data: b, Open: true, Size: open.size})
		}
	}
	return out, nil
}

// pktPcapWhole cuts a classic pcap after its last whole record: a copy of a file being
// written may end inside one.
func pktPcapWhole(b []byte) []byte {
	if len(b) < 24 {
		return b
	}
	var order binary.ByteOrder
	switch binary.LittleEndian.Uint32(b) {
	case 0xa1b2c3d4, 0xa1b23c4d:
		order = binary.LittleEndian
	case 0xd4c3b2a1, 0x4d3cb2a1:
		order = binary.BigEndian
	default:
		return b // not a classic pcap: as it is
	}
	off := 24
	for off+16 <= len(b) {
		n := int(order.Uint32(b[off+8:]))
		if n < 0 || n > len(b)-off-16 {
			break
		}
		off += 16 + n
	}
	return b[:off]
}

// ringAdd adds slices just read to a tap's window. A slice read again replaces the copy
// kept of it, in the window or in a hit's segment: a provisional copy of the newest slice
// is replaced by the next copy or by the slice once closed, so no frame is kept twice.
// Called with c.mu held.
func (c *pktCapture) ringAdd(t *pktTap, got []pktRingSliceData) {
	rr := c.recState()
	for _, s := range got {
		found, kept := pktRingReplace(t.ring, s)
		if !found {
			found, kept = pktRingReplace(rr.segs[t.ID], s)
		}
		if !found {
			t.ring, kept = append(t.ring, s), true
		}
		switch {
		case !kept:
		case s.Open:
			t.ringOpen = pktRingOpenMark(s.TS, s.Size)
		case strings.HasPrefix(t.ringOpen, strconv.FormatInt(s.TS, 10)+":"):
			t.ringOpen = ""
		}
	}
}

// pktRingReplace puts s in place of the provisional copy of its slice in list: whether list
// holds that slice, and whether s took its place (a closed slice is never read twice, so a
// late copy of one is dropped).
func pktRingReplace(list []pktRingSliceData, s pktRingSliceData) (found, kept bool) {
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].TS == s.TS {
			if list[i].Open {
				list[i] = s
				return true, true
			}
			return true, false
		}
	}
	return false, false
}

// pktJoinSlices joins slice files into one pcap: the first file's header, then every
// file's records. Slices of one tcpdump share the link type and snap length.
func pktJoinSlices(slices []pktRingSliceData) []byte {
	var out []byte
	for _, s := range slices {
		if len(s.Data) < 24 {
			continue
		}
		if out == nil {
			out = append(out, s.Data...)
			continue
		}
		out = append(out, s.Data[24:]...)
	}
	return out
}

// keepRing drops a tap's slices that start before cutoff (unix seconds), and the oldest
// beyond the byte ceiling, but always keeps the newest.
func (t *pktTap) keepRing(cutoff int64) {
	t.keepRingBudget(cutoff, pktRingMaxBytes)
}

// keepRingBudget is keepRing with a byte budget of its own: what the tap's closed
// segments leave of pktRingMaxBytes.
func (t *pktTap) keepRingBudget(cutoff int64, budget int) {
	for len(t.ring) > 1 && t.ring[0].TS+pktRingSlice < cutoff {
		t.ring = t.ring[1:]
	}
	total := pktSlicesBytes(t.ring)
	for len(t.ring) > 1 && total > budget {
		total -= len(t.ring[0].Data)
		t.ring = t.ring[1:]
	}
}

func pktSlicesBytes(s []pktRingSliceData) int {
	n := 0
	for _, x := range s {
		n += len(x.Data)
	}
	return n
}

// pktRingPoll reads the closed slices of every tap, closes a hit's segment once its
// window has been read, trims the window, publishes the frames kept so far and checks
// the new ones, the server logs and the Query Runner runs against the triggers. It
// returns true once the recording should end: the last hit allowed has its seconds
// after, or the kept segments reached the memory bound.
func (a *App) pktRingPoll(ctx context.Context, c *pktCapture, hosts map[string]pktHost) bool {
	c.mu.Lock()
	rec, ring := c.Recorder, c.ring
	var taps []*pktTap
	for _, t := range c.Taps {
		if t.State == "capturing" {
			taps = append(taps, t)
		}
	}
	c.mu.Unlock()
	if rec == nil || ring == nil {
		return false
	}
	got := map[string][]pktRingSliceData{}
	for _, t := range taps {
		c.mu.Lock()
		seen := t.ringOpen
		c.mu.Unlock()
		got[t.ID], _ = a.pktRingTake(ctx, t.containerID, c.ID+"-"+t.ID, false, seen)
	}
	if c.ringStep(pktNow(), got) {
		return true
	}
	// Decode what is kept and publish it like a live capture (pktlive.go).
	a.pktLiveUpdate(ctx, c, hosts)
	if hit := a.ringCheck(ctx, c, pktNow()); hit != nil {
		end := c.ringFire(*hit, pktNow())
		a.pktCoreAtHit(c, *hit) // a core of the server at the hit, when asked (pktcore.go)
		return end
	}
	return false
}

func pktNow() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// recState is the capture's recorder state, made on first use.
func (c *pktCapture) recState() *pktRecRun {
	if c.recRun == nil {
		c.recRun = &pktRecRun{segs: map[string][]pktRingSliceData{}}
	}
	return c.recRun
}

// ringStep adds the slices just read (per tap ID), closes the last hit's segment once
// its window is over and every slice of it read, then trims each tap's rolling window to
// what its segments leave of the memory bound. It returns true when the recording ends.
func (c *pktCapture) ringStep(now float64, got map[string][]pktRingSliceData) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	rec, ring, rr := c.Recorder, c.ring, c.recState()
	for _, t := range c.Taps {
		if g := got[t.ID]; len(g) > 0 {
			c.ringAdd(t, g)
		}
	}
	if rec.State == "triggered" && len(rec.Hits) > rr.closedHits {
		h := rec.Hits[len(rec.Hits)-1]
		if now >= h.To {
			if len(rec.Hits) >= ring.maxHits() {
				rec.Ended = "hits"
				return true // pktRingFinish keeps the last segment with every slice left
			}
			// The slice holding the window's end is read once it is closed: up to two
			// slices later.
			if now >= h.To+2*pktRingSlice {
				c.closeSegment(h)
				rec.State = "armed"
			}
		}
	}
	over := ""
	for _, t := range c.Taps {
		seg := pktSlicesBytes(rr.segs[t.ID])
		if rec.State == "triggered" && len(rec.Hits) > 0 {
			// Slices that end at or before the window's start are not in it.
			t.keepRingBudget(int64(math.Floor(rec.Hits[len(rec.Hits)-1].From))+1, math.MaxInt)
			if seg+pktSlicesBytes(t.ring) > pktRingMaxBytes && over == "" {
				over = t.Label
			}
		} else {
			// A little more than the window: a log line or a run event can arrive a poll
			// after the moment it names. The slice before the newest stays too: on a quiet
			// server it holds the request whose answer just came in the newest (a slow
			// query), and the answer is only timed against its request.
			cutoff := int64(now) - int64(ring.Seconds) - 2*pktRingSlice
			if n := len(t.ring); n >= 2 && cutoff > t.ring[n-2].TS+pktRingSlice {
				cutoff = t.ring[n-2].TS + pktRingSlice
			}
			t.keepRingBudget(cutoff, pktRingMaxBytes-seg)
			if seg >= pktRingMaxBytes && over == "" {
				over = t.Label
			}
		}
		if len(rr.segs[t.ID]) > 0 {
			t.liveRaw = pktJoinSlices(append(append([]pktRingSliceData{}, rr.segs[t.ID]...), t.ring...))
		} else {
			t.liveRaw = pktJoinSlices(t.ring)
		}
	}
	kept := 0.0
	for _, t := range c.Taps {
		if n := len(t.ring); n > 0 {
			if w := float64(t.ring[n-1].TS - t.ring[0].TS + pktRingSlice); w > kept {
				kept = w
			}
		}
	}
	rec.KeptS = kept
	if over != "" {
		if rec.State == "triggered" && len(rec.Hits) > rr.closedHits {
			// The open segment ends early, at what still fits.
			for _, t := range c.Taps {
				seg := pktSlicesBytes(rr.segs[t.ID])
				for len(t.ring) > 0 && seg+pktSlicesBytes(t.ring) > pktRingMaxBytes {
					t.ring = t.ring[:len(t.ring)-1]
				}
			}
			c.closeSegment(rec.Hits[len(rec.Hits)-1])
		}
		rr.closed = true
		rec.Ended = "memory"
		rec.EndNote = fmt.Sprintf("the segments kept on %s reached %d MB after %d hit(s): the recording stopped there, and the last segment may end early",
			over, pktRingMaxBytes>>20, len(rec.Hits))
		return true
	}
	return false
}

// closeSegment moves every tap's slices of a hit's window [From, To] into its segments:
// older slices are dropped, later ones stay in the rolling window. Frames up to To are
// not checked against the triggers again. Called with c.mu held.
func (c *pktCapture) closeSegment(h pktRecorderHit) {
	rr := c.recState()
	for _, t := range c.Taps {
		c.closeSegmentTap(t, h)
	}
	rr.closedHits++
	if h.To > rr.after {
		rr.after = h.To
	}
}

func (c *pktCapture) closeSegmentTap(t *pktTap, h pktRecorderHit) {
	rr := c.recState()
	var keep, seg []pktRingSliceData
	for _, s := range t.ring {
		switch {
		case float64(s.TS+pktRingSlice) <= h.From:
		case float64(s.TS) <= h.To:
			seg = append(seg, s)
		default:
			keep = append(keep, s)
		}
	}
	if len(seg) > 0 {
		rr.segs[t.ID] = append(rr.segs[t.ID], seg...)
	}
	t.ring = keep
}

// ringCheck looks for the next hit while the recorder is armed: the first new frame that
// fires a trigger, a new server log line that matches, a Query Runner event. The logs
// are read and the run events drained whatever the state, so a re-armed recorder fires
// only on what is new. Of several, the earliest wins.
func (a *App) ringCheck(ctx context.Context, c *pktCapture, now float64) *pktRecorderHit {
	c.mu.Lock()
	rec, rr := c.Recorder, c.recState()
	armed := rec.State == "armed" && !rr.closed
	after := rr.after
	logs, runs := rr.logs, rr.runs
	c.mu.Unlock()

	var cands []pktRecorderHit
	for _, w := range logs {
		lines, err := pktLogFollow(ctx, a, w.containerID, w.engine, &w.cur)
		if err != nil {
			if w.err == "" {
				w.err = err.Error()
				c.recNote(fmt.Sprintf("trigger %d: the server log of %s could not be read: %v", w.trigger+1, w.label, err))
			}
			continue
		}
		w.err = ""
		if !armed {
			continue
		}
		for _, line := range lines {
			line = strings.TrimRight(line, "\r")
			if strings.TrimSpace(line) == "" || !w.re.MatchString(line) {
				continue
			}
			ts := pktLogLineTS(line, w.engine, now)
			if ts <= after {
				continue
			}
			cands = append(cands, pktRecorderHit{Trigger: w.trigger, TS: ts, Tap: w.tap,
				What: w.label + " log: " + pktTrimRunes(strings.TrimSpace(line), 160)})
			break
		}
	}
	for _, w := range runs {
	drain:
		for {
			select {
			case ev := <-w.ch:
				ts := float64(ev.At.UnixNano()) / 1e9
				switch {
				case ev.Kind == "finished":
					c.recNote(fmt.Sprintf("trigger %d: Query Runner run %s finished (%s)", w.trigger+1, w.runID, ev.What))
				case armed && ts > after:
					what := "Query Runner evidence trigger: "
					if ev.Kind == "card-error" {
						what = "Query Runner card error: "
					}
					cands = append(cands, pktRecorderHit{Trigger: w.trigger, TS: ts, What: what + pktTrimRunes(ev.What, 140)})
				}
			default:
				break drain
			}
		}
	}
	c.mu.Lock()
	if rec.State == "armed" && !rr.closed && c.decoded != nil {
		if c.ringChecked == nil {
			c.ringChecked = map[string]bool{}
		}
		if h := pktCheckTriggersSince(c.decoded, c.triggers, c.ringChecked, after); h != nil {
			cands = append(cands, *h)
		}
		// Forget frames that have left the window.
		if len(c.ringChecked) > 200000 {
			c.ringChecked = map[string]bool{}
			for _, p := range c.decoded.Packets {
				c.ringChecked[pktCheckedKey(&p)] = true
			}
		}
	}
	c.mu.Unlock()
	if len(cands) == 0 || !armed {
		return nil
	}
	best := cands[0]
	for _, h := range cands[1:] {
		if h.TS < best.TS {
			best = h
		}
	}
	return &best
}

// ringFire records a hit and its window. It returns true when the recording ends at
// once: the last hit allowed, with nothing to keep after it.
func (c *pktCapture) ringFire(h pktRecorderHit, now float64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	rec, ring := c.Recorder, c.ring
	h.From, h.To = h.TS-float64(ring.Seconds), h.TS+float64(ring.AfterS)
	hits := make([]pktRecorderHit, len(rec.Hits), len(rec.Hits)+1) // the page may be reading the old one
	copy(hits, rec.Hits)
	rec.Hits = append(hits, h)
	if rec.Hit == nil {
		first := h
		rec.Hit = &first
	}
	rec.State = "triggered"
	if ring.AfterS == 0 && len(rec.Hits) >= ring.maxHits() {
		rec.Ended = "hits"
		return true
	}
	return false
}

// recNote adds a note for the page, once.
func (c *pktCapture) recNote(s string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Recorder == nil {
		return
	}
	for _, n := range c.Recorder.Notes {
		if n == s {
			return
		}
	}
	if len(c.Recorder.Notes) < 20 {
		c.Recorder.Notes = append(append([]string{}, c.Recorder.Notes...), s)
	}
}

// pktTrimRunes cuts s to n runes, with an ellipsis when cut.
func pktTrimRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// pktCheckedKey names a frame across re-decodes of a growing window: the frame numbers
// change as slices arrive from each tap, its time and addresses do not.
func pktCheckedKey(p *pktPacket) string {
	return fmt.Sprintf("%.6f|%s|%s|%d", p.TSUnix, p.Src, p.Dst, p.FrameLen)
}

// pktCheckTriggers looks at frames not yet in checked for the first that fires a trigger,
// and adds every frame it looked at to checked. Frames from one tap can arrive after
// later frames from another, so "checked" is by identity, not by time.
func pktCheckTriggers(d *pktDecoded, triggers []pktTrigger, checked map[string]bool) *pktRecorderHit {
	return pktCheckTriggersSince(d, triggers, checked, 0)
}

// pktCheckTriggersSince is pktCheckTriggers for a re-armed recorder: frames at or before
// after belong to a hit's segment already kept, and never fire.
func pktCheckTriggersSince(d *pktDecoded, triggers []pktTrigger, checked map[string]bool, after float64) *pktRecorderHit {
	filters := make([]*pktFilter, len(triggers))
	for i, t := range triggers {
		if t.Kind == pktTrigText {
			filters[i], _ = pktParseFilter(t.Filter, nil)
		}
	}
	retrans := map[int64]int{}
	for i := range d.Packets {
		p := &d.Packets[i]
		key := pktCheckedKey(p)
		if checked[key] {
			if p.hasIssue("TCP retransmission") {
				retrans[int64(p.TSUnix)]++
			}
			continue
		}
		checked[key] = true
		if p.TSUnix <= after {
			continue
		}
		for ti, t := range triggers {
			what := pktTriggerFires(t, p, filters[ti], retrans)
			if what != "" {
				return &pktRecorderHit{Trigger: ti, TS: p.TSUnix, What: what, Frame: p.No, Tap: p.Tap}
			}
		}
	}
	return nil
}

// pktTriggerFires says why a frame fires a trigger, or "".
func pktTriggerFires(t pktTrigger, p *pktPacket, f *pktFilter, retrans map[int64]int) string {
	switch t.Kind {
	case pktTrigError:
		if p.ErrCode == 0 && p.ErrState == "" {
			return ""
		}
		if t.Proto != "" && !pktProtoIs(p.Proto, t.Proto) {
			return ""
		}
		code := strconv.Itoa(p.ErrCode)
		if p.ErrCode == 0 {
			code = p.ErrState
		}
		if t.Code != "" && t.Code != code && !strings.Contains(p.Info, t.Code) {
			return ""
		}
		if t.Class != "" && !strings.HasPrefix(p.ErrState, t.Class) && !strings.Contains(p.Info, t.Class) {
			return ""
		}
		return fmt.Sprintf("%s error %s: %s", p.Proto, code, pktEllipsis(p.Info, 120))
	case pktTrigTCP:
		switch t.Event {
		case "reset":
			if p.hasIssue("TCP reset") {
				return "TCP reset: " + p.Src + " → " + p.Dst
			}
		case "refused":
			for _, is := range p.Issues {
				if strings.HasPrefix(is, "Connection refused") {
					return "connection refused: " + p.Src + " → " + p.Dst
				}
			}
		case "retrans":
			if p.hasIssue("TCP retransmission") {
				s := int64(p.TSUnix)
				retrans[s]++
				if retrans[s] >= t.PerSecond {
					return fmt.Sprintf("%d TCP retransmissions in one second", retrans[s])
				}
			}
		}
	case pktTrigSlow:
		if p.LagMS <= t.ThresholdMs || !pktProtoIs(p.Proto, t.Proto) {
			return ""
		}
		if t.Op != "" && !pktContainsFold(p.Info, t.Op) && !pktContainsFold(p.Command, t.Op) {
			return ""
		}
		return fmt.Sprintf("%s answered in %.1f ms (over %g): %s", p.Proto, p.LagMS, t.ThresholdMs, pktEllipsis(p.Info, 100))
	case pktTrigText:
		if f != nil && !f.Empty() && pktSafeMatchFrame(f, p) {
			return "matches " + t.Filter + ": " + pktEllipsis(p.Info, 100)
		}
	}
	return ""
}

// pktSafeMatchFrame matches a frame without a model: terms that need one (a tap, a
// process) do not match rather than fail.
func pktSafeMatchFrame(f *pktFilter, p *pktPacket) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	return f.MatchFrame(&pktModel{}, p, nil)
}

// pktRingFinish reads a stopped recorder tap's last slices and returns one pcap: the
// tap's segments joined (every hit's window, gaps between them), or, when nothing fired,
// the last seconds before the recording stopped.
func (a *App) pktRingFinish(ctx context.Context, c *pktCapture, t *pktTap, id string) ([]byte, error) {
	got, err := a.pktRingTake(ctx, t.containerID, id, true, "")
	a.engCtx(ctx).Exec(ctx, t.containerID, []string{"bash", "-c", pktCleanScript},
		[]string{"DIR=" + pktCapDir, "ID=" + id})
	buf := c.ringFinishTap(t, got, pktNow())
	if len(buf) == 0 {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("the recorder kept nothing on this node")
	}
	return buf, nil
}

// ringFinishTap is pktRingFinish once the slices are read. Taps finish one by one; the
// recorder is done after the first.
func (c *pktCapture) ringFinishTap(t *pktTap, got []pktRingSliceData, now float64) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	rr := c.recState()
	rr.stop.Do(rr.closeWatches)
	if !rr.closed {
		c.ringAdd(t, got)
	}
	var buf []byte
	rec := c.Recorder
	hits := 0
	if rec != nil {
		hits = len(rec.Hits)
	}
	if hits > rr.closedHits && !rr.closed {
		// The last hit's window is still open: it ends here, with what was read.
		c.closeSegmentTap(t, rec.Hits[hits-1])
	}
	if hits > 0 {
		buf = pktJoinSlices(rr.segs[t.ID])
	} else {
		t.keepRing(int64(now) - int64(c.ring.Seconds))
		buf = pktJoinSlices(t.ring)
	}
	t.ring, t.liveRaw, t.ringOpen = nil, nil, ""
	if rec != nil {
		if rec.Ended == "" {
			rec.Ended = "stopped"
			if hits >= c.ring.maxHits() {
				rec.Ended = "hits"
			} else if st, err := time.Parse(time.RFC3339, c.Start); err == nil && now >= float64(st.Unix()+int64(c.Wanted))-2 {
				rec.Ended = "wait"
			}
		}
		rec.State = "done"
	}
	return buf
}
