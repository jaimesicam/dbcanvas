package main

// pktmerge.go — several taps read as one capture.
//
// Each tap is decoded on its own, with its own ports and roles (pkttaps.go). Merging
// then does three things:
//
//   - A frame recorded at two taps is one frame with two sightings. It is recognised by
//     what the network does not change between two hosts on one segment: addresses,
//     ports, TCP sequence and acknowledgement numbers, payload length, flags and the IPv4
//     identification. Its time is when it left the sender (the sender's sighting) when the
//     sender was tapped; the difference to the receiver's sighting is its transit.
//   - Each tap's clock is put on the capture's. Taps on containers of one Docker host
//     share a clock; any other tap (a VM, an uploaded file) gets an offset estimated from
//     frames both taps saw: a frame cannot arrive before it left, so frames each way bound
//     the offset from both sides (6.6 of the spec).
//   - Connections seen at several taps become one stream; a frame the sender's tap has and
//     the receiver's tap (which saw the rest of that connection) does not, was lost between
//     them.
//
// A capture with one tap is passed through untouched: same packets, same numbers, same
// streams as before this file existed.

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// pktSighting is one tap's record of a frame.
type pktSighting struct {
	Tap string  `json:"tap"`
	TS  float64 `json:"ts"`
}

// pktClock is how a tap's clock was put on the capture's.
type pktClock struct {
	OffsetUs float64 `json:"offsetUs"`
	How      string  `json:"how"`               // reference | shared | matched | none
	BoundUs  float64 `json:"boundUs,omitempty"` // ± error of a matched offset
	Frames   int     `json:"frames,omitempty"`  // frames seen at both this tap and the reference
}

// pktHost is an address seen in a capture, named when it belongs to a node.
type pktHost struct {
	IP      string `json:"ip"`
	Name    string `json:"name,omitempty"`
	StackID int64  `json:"stackId,omitempty"`
	NodeID  string `json:"nodeId,omitempty"`
	Type    string `json:"type,omitempty"`
	Tap     string `json:"tap,omitempty"` // the tap on this host, if any
	Frames  int    `json:"frames"`
}

// pktPeer is a host one tap talked to.
type pktPeer struct {
	IP          string         `json:"ip"`
	Name        string         `json:"name,omitempty"`
	NodeID      string         `json:"nodeId,omitempty"`
	StackID     int64          `json:"stackId,omitempty"`
	Type        string         `json:"type,omitempty"`
	Protos      map[string]int `json:"protos"` // protocol → connections (or datagrams for DNS)
	Connections int            `json:"connections"`
	Frames      int            `json:"frames"`
	Errors      int            `json:"errors"`
	Tapped      bool           `json:"tapped"`
}

// pktHostOf is the address part of "ip:port" as the decoder writes it (or the whole
// string for a frame with no port, such as ICMP over IPv4).
func pktHostOf(addr string) string {
	if !strings.Contains(addr, ":") {
		return addr
	}
	return addr[:strings.LastIndex(addr, ":")]
}

// pktFrameKey identifies one frame across taps, "" for a frame that cannot be matched.
func pktFrameKey(p *pktPacket) string {
	if p.Src == "" || p.Dst == "" {
		return ""
	}
	if p.Flags != "" { // TCP
		return fmt.Sprintf("T|%s|%s|%d|%d|%d|%s|%d", p.Src, p.Dst, p.Seq, p.Ack, p.PayloadLen, p.Flags, p.ipid)
	}
	if p.ipid == 0 {
		return fmt.Sprintf("U|%s|%s|%s", p.Src, p.Dst, p.Info)
	}
	return fmt.Sprintf("U|%s|%s|%d", p.Src, p.Dst, p.ipid)
}

// pktInferAddresses names a tap's own addresses when nobody said them (an uploaded file):
// the host a capture was taken on is an endpoint of almost every frame in it.
func pktInferAddresses(d *pktDecoded) []string {
	count := map[string]int{}
	for i := range d.Packets {
		p := &d.Packets[i]
		count[pktHostOf(p.Src)]++
		count[pktHostOf(p.Dst)]++
	}
	best, n := "", 0
	for ip, c := range count {
		if ip != "" && (c > n || (c == n && ip < best)) {
			best, n = ip, c
		}
	}
	if best == "" {
		return nil
	}
	return []string{best}
}

// pktMerge reads several decoded taps as one capture. hosts names the stack addresses.
func pktMerge(taps []*pktTap, hosts map[string]pktHost) *pktDecoded {
	for _, t := range taps {
		if len(t.Addresses) == 0 {
			for ip, h := range hosts {
				if t.NodeID != "" && h.NodeID == pktNodeOfTarget(t.NodeID) && h.StackID == t.StackID {
					t.Addresses = append(t.Addresses, ip)
				}
			}
			if len(t.Addresses) == 0 {
				t.Addresses = pktInferAddresses(t.decoded)
			}
			sort.Strings(t.Addresses)
		}
		t.Packets = len(t.decoded.Packets)
		if t.Packets > 0 {
			t.FirstTS, t.LastTS = t.decoded.Packets[0].TSUnix, t.decoded.Packets[t.Packets-1].TSUnix
		}
	}
	for _, t := range taps {
		t.Peers = pktPeersOf(t, taps, hosts)
	}
	if len(taps) == 1 {
		taps[0].Clock = pktClock{How: "reference"}
		return taps[0].decoded
	}
	pktAlignClocks(taps)

	owner := map[string]int{} // ip → tap index
	for i, t := range taps {
		for _, ip := range t.Addresses {
			owner[ip] = i
		}
	}

	type entry struct {
		tap int
		idx int
		ts  float64
		key string
	}
	var all []entry
	for ti, t := range taps {
		off := t.Clock.OffsetUs / 1e6
		for i := range t.decoded.Packets {
			p := &t.decoded.Packets[i]
			p.tap = ti
			all = append(all, entry{ti, i, p.TSUnix - off, pktFrameKey(p)})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].ts < all[j].ts })

	type merged struct {
		sightings []entry
		firstTS   float64
	}
	var frames []*merged
	byKey := map[string][]*merged{}
	for _, e := range all {
		var into *merged
		if e.key != "" {
			for _, m := range byKey[e.key] {
				if math.Abs(e.ts-m.firstTS) > 1.0 {
					continue
				}
				dupTap := false
				for _, s := range m.sightings {
					if s.tap == e.tap {
						dupTap = true
					}
				}
				if dupTap {
					// The same frame twice at one tap (`-i any` sees a forwarded frame on
					// both interfaces) is still one frame; anything further apart is a
					// genuine resend and stays a frame of its own.
					if math.Abs(e.ts-m.firstTS) < 0.002 {
						into = m
						e.tap = -1
					}
					continue
				}
				into = m
				break
			}
		}
		if into == nil {
			m := &merged{sightings: []entry{e}, firstTS: e.ts}
			frames = append(frames, m)
			if e.key != "" {
				byKey[e.key] = append(byKey[e.key], m)
			}
			continue
		}
		if e.tap >= 0 {
			into.sightings = append(into.sightings, e)
		}
	}

	out := &pktDecoded{LinkType: taps[0].decoded.LinkType, Format: taps[0].decoded.Format, Engine: taps[0].decoded.Engine}
	for _, t := range taps {
		out.Dropped += t.decoded.Dropped
		out.Truncat += t.decoded.Truncat
		if out.Engine == "" {
			out.Engine = t.decoded.Engine
		}
	}

	richness := func(p *pktPacket) int {
		n := 0
		if p.Command != "" {
			n += 4
		}
		if p.Query != "" {
			n += 2
		}
		if p.ErrCode != 0 || p.ErrState != "" {
			n += 2
		}
		if p.Proto != "TCP" && p.Proto != "IP" && p.Proto != "UDP" {
			n++
		}
		return n
	}

	type streamAgg struct {
		idx       int
		best      pktStream
		bestTap   int
		packets   int
		bytes     int
		start     float64
		end       float64
		queries   int
		errors    int
		seenAt    map[int]bool
		lostCheck []int // merged frame indexes to check for loss
	}
	streams := map[string]*streamAgg{}
	var streamOrder []*streamAgg
	localStream := func(ti, idx int) *pktStream {
		d := taps[ti].decoded
		if idx >= 0 && idx < len(d.Streams) && d.Streams[idx].Index == idx {
			return &d.Streams[idx]
		}
		for i := range d.Streams {
			if d.Streams[i].Index == idx {
				return &d.Streams[i]
			}
		}
		return nil
	}

	for _, m := range frames {
		// Representative: the richest decode, then the sender's tap.
		best := m.sightings[0]
		bp := &taps[best.tap].decoded.Packets[best.idx]
		for _, s := range m.sightings[1:] {
			p := &taps[s.tap].decoded.Packets[s.idx]
			rb, rp := richness(bp), richness(p)
			if rp > rb || (rp == rb && owner[pktHostOf(p.Src)] == s.tap && owner[pktHostOf(bp.Src)] != best.tap) {
				best, bp = s, p
			}
		}
		p := *bp
		p.Tap = taps[best.tap].ID
		p.tap = best.tap
		srcTap, hasSrc := owner[pktHostOf(p.Src)]
		dstTap, hasDst := owner[pktHostOf(p.Dst)]
		var sentAt, arrAt float64
		haveSent, haveArr := false, false
		issues := append([]string(nil), p.Issues...)
		for _, s := range m.sightings {
			sp := &taps[s.tap].decoded.Packets[s.idx]
			p.Seen = append(p.Seen, pktSighting{Tap: taps[s.tap].ID, TS: s.ts})
			if hasSrc && s.tap == srcTap {
				sentAt, haveSent = s.ts, true
			}
			if hasDst && s.tap == dstTap {
				arrAt, haveArr = s.ts, true
			}
			issues = append(issues, sp.Issues...)
		}
		p.TSUnix = m.firstTS
		if haveSent {
			p.TSUnix = sentAt
		}
		if haveSent && haveArr {
			tr := (arrAt - sentAt) * 1e6
			p.TransitUs = &tr
		}
		p.Issues = pktDedupe(issues)
		if len(p.Seen) < 2 {
			p.Seen = nil
		}

		// The stream this frame belongs to, across taps.
		if p.Stream >= 0 {
			ls := localStream(best.tap, p.Stream)
			if ls != nil {
				k := ls.Client + "|" + ls.Server
				sa := streams[k]
				if sa == nil {
					sa = &streamAgg{idx: len(streamOrder), best: *ls, bestTap: best.tap, start: p.TSUnix, seenAt: map[int]bool{}}
					streams[k] = sa
					streamOrder = append(streamOrder, sa)
				}
				for _, s := range m.sightings {
					sa.seenAt[s.tap] = true
					sp := &taps[s.tap].decoded.Packets[s.idx]
					if l := localStream(s.tap, sp.Stream); l != nil {
						if l.Queries > sa.queries {
							sa.queries = l.Queries
						}
						if l.Errors > sa.errors {
							sa.errors = l.Errors
						}
						if l.Packets > sa.best.Packets || (sa.best.User == "" && l.User != "") {
							sa.best, sa.bestTap = *l, s.tap
						}
					}
				}
				sa.packets++
				sa.bytes += p.FrameLen
				if p.TSUnix < sa.start {
					sa.start = p.TSUnix
				}
				if p.TSUnix > sa.end {
					sa.end = p.TSUnix
				}
				p.Stream = sa.idx
				if hasSrc && hasDst && haveSent && !haveArr {
					sa.lostCheck = append(sa.lostCheck, len(out.Packets))
				}
			} else {
				p.Stream = -1
			}
		}
		out.Packets = append(out.Packets, p)
	}

	// A frame its sender's tap recorded and the receiver's tap did not, on a connection
	// the receiver's tap otherwise saw, inside the window in which every tap was
	// listening, on a port the receiver's filter covers: lost between them. Outside that
	// window or that filter the receiver could not have recorded it, and saying "not
	// seen" there is false (the PostgreSQL lab's s3: taps started up to 6 s apart by a
	// serial queue, 456 frames reported lost that no tap could have seen).
	winLo, winHi := pktMergeWindow(taps)
	for _, sa := range streamOrder {
		for _, i := range sa.lostCheck {
			p := &out.Packets[i]
			rt, ok := owner[pktHostOf(p.Dst)]
			if !ok || !sa.seenAt[rt] {
				continue
			}
			r := taps[rt]
			off := r.Clock.OffsetUs / 1e6
			if p.TSUnix < r.FirstTS-off || p.TSUnix > r.LastTS-off {
				continue
			}
			if p.TSUnix < winLo || p.TSUnix > winHi || !pktTapCovers(r, p) {
				continue
			}
			st := owner[pktHostOf(p.Src)]
			p.Issues = pktDedupe(append(p.Issues, fmt.Sprintf("Not seen at %s — lost between %s and %s, or dropped by that tap",
				r.Label, taps[st].Label, r.Label)))
		}
	}

	sort.SliceStable(out.Packets, func(i, j int) bool { return out.Packets[i].TSUnix < out.Packets[j].TSUnix })
	for i := range out.Packets {
		out.Packets[i].No = i + 1
	}
	for _, sa := range streamOrder {
		s := sa.best
		s.Index, s.Packets, s.Bytes, s.StartTS, s.EndTS = sa.idx, sa.packets, sa.bytes, sa.start, sa.end
		s.Queries, s.Errors = sa.queries, sa.errors
		for ti := range sa.seenAt {
			s.Taps = append(s.Taps, taps[ti].ID)
		}
		sort.Strings(s.Taps)
		out.Streams = append(out.Streams, s)
	}
	return out
}

// pktMergeWindow is the span, on the capture's clock, in which every tap was
// listening: from the last tap to start to the first to stop. A tap started when
// tcpdump confirmed it was running (ListeningAt, the app's clock: used only for node
// taps on a shared clock) or at its first frame, whichever is earlier; it stopped at its
// last frame. A tap with no frames does not narrow the window.
func pktMergeWindow(taps []*pktTap) (lo, hi float64) {
	lo, hi = math.Inf(-1), math.Inf(1)
	for _, t := range taps {
		if t.Packets == 0 && t.FirstTS == 0 {
			continue
		}
		off := t.Clock.OffsetUs / 1e6
		start := t.FirstTS
		if t.ListeningAt > 0 && t.ListeningAt < start && t.Source == "node" && !t.VM {
			start = t.ListeningAt
		}
		start -= off
		end := t.LastTS - off
		if start > lo {
			lo = start
		}
		if end < hi {
			hi = end
		}
	}
	return lo, hi
}

// pktTapCovers reports whether a tap's capture filter lets a frame like p through, as
// far as its ports go: the "port N" terms of its BPF filter, which is how every tap
// DBCanvas starts is written (pktBPF). A filter with no port terms, or one this cannot
// read with confidence (a negation, a port range), covers everything.
func pktTapCovers(t *pktTap, p *pktPacket) bool {
	f := strings.ToLower(t.Filter)
	if f == "" || strings.Contains(f, "not ") || strings.Contains(f, "!") || strings.Contains(f, "portrange") {
		return true
	}
	ports := map[int]bool{}
	fs := strings.Fields(strings.NewReplacer("(", " ", ")", " ").Replace(f))
	for i := 0; i+1 < len(fs); i++ {
		if fs[i] != "port" {
			continue
		}
		n := 0
		for _, ch := range fs[i+1] {
			if ch < '0' || ch > '9' {
				n = -1
				break
			}
			n = n*10 + int(ch-'0')
		}
		if n > 0 {
			ports[n] = true
		}
	}
	if len(ports) == 0 {
		return true
	}
	return ports[pktPortOf(p.Src)] || ports[pktPortOf(p.Dst)]
}

// pktAlignClocks puts every tap's clock on the first tap's. Containers of one Docker host
// read one kernel clock, so their offset is zero by construction ("shared"); any other
// pair is measured from frames both saw, bounded from both sides.
func pktAlignClocks(taps []*pktTap) {
	ref := taps[0]
	ref.Clock = pktClock{How: "reference"}
	refAddr := map[string]bool{}
	for _, ip := range ref.Addresses {
		refAddr[ip] = true
	}
	refTS := map[string]float64{}
	for i := range ref.decoded.Packets {
		p := &ref.decoded.Packets[i]
		if k := pktFrameKey(p); k != "" {
			if _, ok := refTS[k]; !ok {
				refTS[k] = p.TSUnix
			}
		}
	}
	for _, t := range taps[1:] {
		mine := map[string]bool{}
		for _, ip := range t.Addresses {
			mine[ip] = true
		}
		lo, hi := math.Inf(-1), math.Inf(1) // bounds on the offset, seconds
		n := 0
		for i := range t.decoded.Packets {
			p := &t.decoded.Packets[i]
			k := pktFrameKey(p)
			r, ok := refTS[k]
			if !ok || k == "" {
				continue
			}
			d := p.TSUnix - r
			if math.Abs(d) > 60 {
				continue
			}
			n++
			switch {
			case refAddr[pktHostOf(p.Src)]: // sent by the reference, received here: offset ≤ d
				if d < hi {
					hi = d
				}
			case mine[pktHostOf(p.Src)]: // sent here, received by the reference: offset ≥ d
				if d > lo {
					lo = d
				}
			}
		}
		shared := ref.Source == "node" && t.Source == "node" && !ref.VM && !t.VM
		switch {
		case shared:
			t.Clock = pktClock{How: "shared", Frames: n}
		case !math.IsInf(lo, 0) && !math.IsInf(hi, 0) && lo <= hi:
			t.Clock = pktClock{How: "matched", OffsetUs: (lo + hi) / 2 * 1e6, BoundUs: (hi - lo) / 2 * 1e6, Frames: n}
		case !math.IsInf(hi, 0):
			t.Clock = pktClock{How: "matched", OffsetUs: hi * 1e6, Frames: n}
		case !math.IsInf(lo, 0):
			t.Clock = pktClock{How: "matched", OffsetUs: lo * 1e6, Frames: n}
		default:
			t.Clock = pktClock{How: "none", Frames: n}
		}
	}
}

// pktNodeOfTarget is the node id of a target that may name an All-in-One instance.
func pktNodeOfTarget(target string) string {
	n, _ := aioSplitTarget(target)
	return n
}

// pktPeersOf is every host one tap talked to, with what it spoke and how much.
func pktPeersOf(t *pktTap, taps []*pktTap, hosts map[string]pktHost) []pktPeer {
	mine := map[string]bool{}
	for _, ip := range t.Addresses {
		mine[ip] = true
	}
	tapped := map[string]bool{}
	for _, o := range taps {
		for _, ip := range o.Addresses {
			tapped[ip] = true
		}
	}
	peers := map[string]*pktPeer{}
	get := func(ip string) *pktPeer {
		p := peers[ip]
		if p == nil {
			p = &pktPeer{IP: ip, Protos: map[string]int{}, Tapped: tapped[ip] && !mine[ip]}
			if h, ok := hosts[ip]; ok {
				p.Name, p.NodeID, p.StackID, p.Type = h.Name, h.NodeID, h.StackID, h.Type
			}
			peers[ip] = p
		}
		return p
	}
	other := func(a, b string) string {
		ha, hb := pktHostOf(a), pktHostOf(b)
		switch {
		case mine[ha] && !mine[hb]:
			return hb
		case mine[hb] && !mine[ha]:
			return ha
		}
		return ""
	}
	for _, s := range t.decoded.Streams {
		ip := other(s.Client, s.Server)
		if ip == "" {
			continue
		}
		p := get(ip)
		p.Connections++
		p.Frames += s.Packets
		p.Errors += s.Errors
		label := s.RoleLabel
		if label == "" {
			label = "TCP"
		}
		p.Protos[label]++
	}
	for i := range t.decoded.Packets {
		pk := &t.decoded.Packets[i]
		if pk.Stream >= 0 {
			continue
		}
		ip := other(pk.Src, pk.Dst)
		if ip == "" {
			continue
		}
		p := get(ip)
		p.Frames++
		// A DNS lookup counts once, by its query.
		if pk.Proto != "DNS" || strings.HasPrefix(pk.Info, "DNS query") {
			p.Protos[pk.Proto]++
		}
	}
	out := make([]pktPeer, 0, len(peers))
	for _, p := range peers {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Frames != out[j].Frames {
			return out[i].Frames > out[j].Frames
		}
		return out[i].IP < out[j].IP
	})
	return out
}

// pktHostsSeen is every address in the capture, named where it is a node.
func pktHostsSeen(d *pktDecoded, hosts map[string]pktHost, taps []*pktTap) []pktHost {
	tapOf := map[string]string{}
	for _, t := range taps {
		for _, ip := range t.Addresses {
			tapOf[ip] = t.ID
		}
	}
	count := map[string]int{}
	for i := range d.Packets {
		p := &d.Packets[i]
		if h := pktHostOf(p.Src); h != "" {
			count[h]++
		}
		if h := pktHostOf(p.Dst); h != "" {
			count[h]++
		}
	}
	out := make([]pktHost, 0, len(count))
	for ip, n := range count {
		h := hosts[ip]
		h.IP, h.Frames, h.Tap = ip, n, tapOf[ip]
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Frames != out[j].Frames {
			return out[i].Frames > out[j].Frames
		}
		return out[i].IP < out[j].IP
	})
	return out
}
