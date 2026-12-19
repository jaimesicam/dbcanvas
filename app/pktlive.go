package main

// pktlive.go — reading a capture while it runs.
//
// tcpdump is started with packet-buffered output, so its file grows one whole record at a
// time. While a capture runs, the new bytes of each tap's file are read every couple of
// seconds, decoded with everything read so far, and merged, so the page can show frames
// behind a "now" line instead of a spinner. The final decode is still made from the whole
// file once the capture ends; the live one is replaced by it.
//
// A live read is bounded: past pktLiveMaxBytes per tap the page keeps what it has and
// says the rest arrives at the end, because re-decoding a growing file every two seconds
// stops being cheap long before the capture's own ceiling.

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"
)

const (
	pktLiveEvery    = 2 * time.Second
	pktLiveMaxBytes = 24 << 20
	pktLiveChunk    = 4 << 20
)

// pktFetchRange reads up to max bytes of a capture file from offset off.
func (a *App) pktFetchRange(ctx context.Context, containerID, id string, off, max int) ([]byte, error) {
	if !pktSafeName.MatchString(id) {
		return nil, fmt.Errorf("invalid capture id")
	}
	script := fmt.Sprintf(`tail -c +%d "%s/%s.cap" 2>/dev/null | head -c %d | base64 -w0`, off+1, pktCapDir, id, max)
	res, err := a.engCtx(ctx).Exec(ctx, containerID, []string{"bash", "-c", script}, nil)
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(strings.TrimSpace(res.Stdout))
}

// pktLiveUpdate reads what each running tap added and publishes a merged decode of it.
func (a *App) pktLiveUpdate(ctx context.Context, c *pktCapture, hosts map[string]pktHost) {
	c.mu.Lock()
	var taps []*pktTap
	for _, t := range c.Taps {
		if t.State == "capturing" {
			taps = append(taps, t)
		}
	}
	c.mu.Unlock()
	var views []*pktTap
	for _, t := range taps {
		if len(t.liveRaw) < pktLiveMaxBytes {
			b, err := a.pktFetchRange(ctx, t.containerID, c.ID+"-"+t.ID, len(t.liveRaw), pktLiveChunk)
			if err == nil && len(b) > 0 {
				t.liveRaw = append(t.liveRaw, b...)
			}
		}
		if len(t.liveRaw) < 24 { // not even a file header yet
			continue
		}
		d, err := pktDecode(t.liveRaw, pktDecodeOpts{ServerPort: t.Port, PortRoles: t.Ports, Engine: t.Engine, NoDefault: t.Engine == ""})
		if err != nil {
			continue
		}
		// A copy of the tap for the merge, which writes its clock, addresses and peers.
		v := *t
		v.raw, v.decoded = t.liveRaw, d
		views = append(views, &v)
	}
	if len(views) == 0 {
		return
	}
	d := pktMerge(views, hosts)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.State != "capturing" {
		return // the final decode is on its way, or done
	}
	c.decoded = d
	if len(views) == 1 {
		c.raw = views[0].raw
	}
	for _, v := range views {
		for _, t := range c.Taps {
			if t.ID == v.ID {
				t.raw, t.Packets, t.Peers, t.Addresses = v.raw, v.Packets, v.Peers, v.Addresses
			}
		}
	}
	c.Summary = pktSummarize(d)
	c.Hosts = pktHostsSeen(d, hosts, c.Taps)
	c.Live = true
}
