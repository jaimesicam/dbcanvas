package main

// pktrecorder.go — the flight recorder (spec 7.7).
//
// A capture with a ring records on every tap into two-second slice files (tcpdump -G).
// Every couple of seconds the app reads each closed slice off the node and deletes it
// there, so a node never holds more than the slice being written; the app keeps the
// slices of the last N seconds per tap and drops older ones. The slices kept so far are
// decoded and merged like a live capture, and the frames that are new since the last
// look are checked against the triggers. When one fires, the recorder keeps everything
// from N seconds before it, records afterS more, then ends; the slices are joined into
// one pcap per tap and decoded as any capture is.
//
// Not built yet, and refused rather than ignored: re-arming after a trigger, and the
// triggers on a server log line or a Query Runner run.

import (
	"context"
	"encoding/base64"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	pktRingSlice    = 2               // seconds per slice file
	pktRingMaxBytes = 64 << 20        // per tap, whatever the window
	pktRingMaxLife  = pktMaxSeconds   // the longest a recorder waits for its trigger
	pktRingPollGap  = 2 * time.Second // how often closed slices are read and checked
	pktRingSliceRe  = `^[A-Za-z0-9_-]+\.[0-9]+\.cap$`
)

var pktRingSliceName = regexp.MustCompile(pktRingSliceRe)

// pktRingSliceData is one slice file read off a node: its start (from the file name)
// and its bytes, a whole pcap with its own file header.
type pktRingSliceData struct {
	TS   int64
	Data []byte
}

// pktRecorderInfo is what the page shows of a flight recording.
type pktRecorderInfo struct {
	Ring     pktRing      `json:"ring"`
	Triggers []pktTrigger `json:"triggers"`
	State    string       `json:"state"` // armed | triggered | done
	// Hit is the trigger that fired: which, when, and the frame that fired it.
	Hit *pktRecorderHit `json:"hit,omitempty"`
	// Kept is the window held so far, in seconds, over every tap.
	KeptS float64 `json:"keptS"`
}

type pktRecorderHit struct {
	Trigger int     `json:"trigger"`
	TS      float64 `json:"ts"`
	What    string  `json:"what"`
	Frame   int     `json:"frame"`
	Tap     string  `json:"tap,omitempty"`
}

// pktRecorderSupported refuses what is validated but not built.
func pktRecorderSupported(ring *pktRing, triggers []pktTrigger) error {
	if ring.Rearm {
		return fmt.Errorf("ring: re-arming after a trigger is not available yet; the recording ends at the first one")
	}
	for i, t := range triggers {
		switch t.Kind {
		case pktTrigLog, pktTrigQueryRun:
			return fmt.Errorf("triggers[%d]: the %s trigger is not available yet; use an error, tcp, slow or text trigger", i, t.Kind)
		case pktTrigText:
			if _, err := pktParseFilter(t.Filter, nil); err != nil {
				return fmt.Errorf("triggers[%d]: %v", i, err)
			}
		}
	}
	return nil
}

// pktRingListScript lists a tap's slice files, oldest first.
// Each line is "<name> <mtime>", then "now <epoch>", so a slice that has been idle longer
// than a slice is known to be closed: tcpdump only starts the next file when a packet
// arrives, so on a quiet node the newest slice may never be followed by another.
const pktRingListScript = `cd "$DIR" 2>/dev/null || exit 0
for f in "$ID".*.cap; do [ -f "$f" ] && echo "$f $(stat -c %Y "$f")"; done
echo "now $(date +%s)"; exit 0`

// pktRingTakeScript prints one slice as base64 and deletes it.
const pktRingTakeScript = `f="$DIR/$NAME"; [ -f "$f" ] && base64 -w0 "$f" && rm -f "$f"; exit 0`

// pktRingTake reads the tap's slice files off the node, all but the one being written
// unless all is set (the recording has stopped), and deletes them there.
func (a *App) pktRingTake(ctx context.Context, containerID, id string, all bool) ([]pktRingSliceData, error) {
	if !pktSafeName.MatchString(id) {
		return nil, fmt.Errorf("invalid capture id")
	}
	res, err := a.engCtx(ctx).Exec(ctx, containerID, []string{"bash", "-c", pktRingListScript},
		[]string{"DIR=" + pktCapDir, "ID=" + id})
	if err != nil {
		return nil, err
	}
	type named struct {
		name      string
		ts, mtime int64
	}
	var files []named
	var now int64
	for _, line := range strings.Split(res.Stdout, "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		if f[0] == "now" {
			now, _ = strconv.ParseInt(f[1], 10, 64)
			continue
		}
		l := f[0]
		mtime, _ := strconv.ParseInt(f[1], 10, 64)
		if !pktRingSliceName.MatchString(l) || !strings.HasPrefix(l, id+".") {
			continue
		}
		ts, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(l, id+"."), ".cap"), 10, 64)
		if err != nil {
			continue
		}
		files = append(files, named{l, ts, mtime})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ts < files[j].ts })
	if n := len(files); !all && n > 0 && (now == 0 || now-files[n-1].mtime <= pktRingSlice) {
		files = files[:n-1] // tcpdump may still be writing the newest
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
		out = append(out, pktRingSliceData{TS: f.ts, Data: b})
	}
	return out, nil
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
	for len(t.ring) > 1 && t.ring[0].TS+pktRingSlice < cutoff {
		t.ring = t.ring[1:]
	}
	total := 0
	for _, s := range t.ring {
		total += len(s.Data)
	}
	for len(t.ring) > 1 && total > pktRingMaxBytes {
		total -= len(t.ring[0].Data)
		t.ring = t.ring[1:]
	}
}

// pktRingPoll reads the closed slices of every tap, trims the window, publishes the
// frames kept so far and checks the new ones against the triggers. It returns true once
// the recording should end: a trigger fired and afterS has passed.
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
	now := time.Now()
	if rec.State == "triggered" && rec.Hit != nil && float64(now.UnixNano())/1e9 >= rec.Hit.TS+float64(ring.AfterS) {
		return true
	}
	cutoff := now.Unix() - int64(ring.Seconds)
	if rec.Hit != nil {
		cutoff = int64(rec.Hit.TS) - int64(ring.Seconds)
	}
	for _, t := range taps {
		got, _ := a.pktRingTake(ctx, t.containerID, c.ID+"-"+t.ID, false)
		c.mu.Lock()
		t.ring = append(t.ring, got...)
		t.keepRing(cutoff)
		t.liveRaw = pktJoinSlices(t.ring)
		c.mu.Unlock()
	}
	// Decode what is kept and publish it like a live capture (pktlive.go).
	a.pktLiveUpdate(ctx, c, hosts)

	c.mu.Lock()
	defer c.mu.Unlock()
	kept := 0.0
	for _, t := range c.Taps {
		if n := len(t.ring); n > 0 {
			if w := float64(t.ring[n-1].TS - t.ring[0].TS + pktRingSlice); w > kept {
				kept = w
			}
		}
	}
	rec.KeptS = kept
	if rec.State != "armed" || c.decoded == nil {
		return false
	}
	if c.ringChecked == nil {
		c.ringChecked = map[string]bool{}
	}
	hit := pktCheckTriggers(c.decoded, c.triggers, c.ringChecked)
	// Forget frames that have left the window.
	if len(c.ringChecked) > 200000 {
		c.ringChecked = map[string]bool{}
		for _, p := range c.decoded.Packets {
			c.ringChecked[pktCheckedKey(&p)] = true
		}
	}
	if hit != nil {
		rec.State, rec.Hit = "triggered", hit
		if ring.AfterS == 0 {
			return true
		}
	}
	return false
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

// pktRingFinish reads a stopped recorder tap's last slices, trims the window to the
// seconds before the trigger (or before now, when none fired) and returns one pcap.
func (a *App) pktRingFinish(ctx context.Context, c *pktCapture, t *pktTap, id string) ([]byte, error) {
	got, err := a.pktRingTake(ctx, t.containerID, id, true)
	a.engCtx(ctx).Exec(ctx, t.containerID, []string{"bash", "-c", pktCleanScript},
		[]string{"DIR=" + pktCapDir, "ID=" + id})
	c.mu.Lock()
	defer c.mu.Unlock()
	t.ring = append(t.ring, got...)
	cutoff := time.Now().Unix() - int64(c.ring.Seconds)
	if c.Recorder != nil && c.Recorder.Hit != nil {
		cutoff = int64(c.Recorder.Hit.TS) - int64(c.ring.Seconds)
	}
	t.keepRing(cutoff)
	buf := pktJoinSlices(t.ring)
	t.ring, t.liveRaw = nil, nil
	if c.Recorder != nil {
		c.Recorder.State = "done"
	}
	if len(buf) == 0 {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("the recorder kept nothing on this node")
	}
	return buf, nil
}
