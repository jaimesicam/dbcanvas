package main

// pktgaleragcs.go — Galera's group communication on 4567, framed and named.
//
// The format is Galera's own (gcomm), not a documented protocol, so only what the lab
// of 2026-12-19 measured on PXC 8.4 (wsrep API 26, gcomm protocol 1) is read, and a
// message that does not fit is shown by size rather than guessed at:
//
//	NetHeader   u32 LE: length in the low 24 bits, flags in the top byte (0x02 =
//	            CRC32C follows); u32 checksum
//	gmcast      version(1)=0, type(1) (8 = user, i.e. EVS), flags(1), segment(1),
//	            sender UUID(16) — the member's wsrep_gcomm_uuid
//	EVS         byte version | type<<2 | order<<5 (0x85 = USER/SAFE, 0x2d = GAP),
//	            flags, 2 bytes, fifo_seq u64, view (UUID + u32), then per type:
//	  USER      user_type u8 (the GCS message type; 0xff = empty), seq_range u8, pad,
//	            seq u64, aru_seq u64, PC header (u32 type, u32 pc_seq), GCS payload
//	  GAP       seq u64, aru_seq u64, range: the receiver's acknowledgement
//	GCS ACTION  proto(1), act_id(7, BE), size u32, frag_no u32, act_type(1),
//	            pad(3); a WRITESET's first fragment then starts with the write-set
//	            header: 'G', version, header size, flags, pa_range, last_seen u64,
//	            timestamp u64, source UUID, conn_id u64 (the client's server thread
//	            id), trx_id u64
//	GCS FLOW    conf_id u32, stop u32 (1 STOP, 0 CONT)
//
//	GCS LAST    state UUID(16), seqno i64 LE, code i64 LE: the sender's last applied
//	            global seqno, sent now and then; the group's commit cut (what every
//	            member has applied, below which write-sets can be purged) is the lowest
//	            of these, which each member computes (the lab's captures hold no
//	            COMMIT_CUT action, act_type 1)
//
// What is not on the wire is a write-set's own global seqno: it carries last_seen (the
// source's last committed seqno when it replicated; its seqno is at least last_seen + 1,
// and exactly that only when nothing else was in flight) and the EVS seq (the ring-wide
// message number). The seqno is the count of ordered actions delivered, which a decoder
// can only infer from a known starting point it never sees mid-stream; act_id and pc_seq
// are per-sender counters. So write-sets are ordered by EVS seq, and the global seqno is
// shown only where it is on the wire: in each member's LAST (how far it has applied).

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

// pktGaleraMaxMsg bounds a gcomm message; a write-set fragment is at most
// gcs.max_packet_size (64 KB by default), a state message a few KB.
const pktGaleraMaxMsg = 32 << 20

var galeraEVSTypes = map[int]string{1: "USER", 2: "DELEGATE", 3: "GAP", 4: "JOIN", 5: "INSTALL", 6: "LEAVE", 7: "DELAYED_LIST"}
var galeraEVSOrders = map[int]string{0: "DROP", 1: "UNRELIABLE", 2: "FIFO", 3: "AGREED", 4: "SAFE", 5: "LOCAL_CAUSAL"}
var galeraGCSTypes = map[byte]string{0: "ERROR", 1: "ACTION", 2: "LAST", 3: "COMPONENT", 4: "STATE_UUID",
	5: "STATE_MSG", 6: "JOIN", 7: "SYNC", 8: "FLOW", 9: "VOTE", 10: "CAUSAL"}
var galeraGmcastTypes = map[byte]string{1: "handshake", 2: "handshake response", 3: "handshake OK",
	4: "handshake failed", 5: "topology change", 6: "keepalive"}

// pktGaleraGCSDecode frames a direction's bytes into gcomm messages and describes the
// frame by what it completes.
func pktGaleraGCSDecode(p *pktPacket, c *pktConn, dir *pktDirState, payload []byte) {
	dir.buf = append(dir.buf, payload...)
	var infos []string
	keep, n := true, 0
	for len(dir.buf) >= 8 {
		h := binary.LittleEndian.Uint32(dir.buf)
		ln := int(h & 0xffffff)
		if ln < 20 || ln > pktGaleraMaxMsg || (len(dir.buf) >= 9 && dir.buf[8] != 0) {
			// Not at a message boundary (the capture joined mid-message, or this is not
			// gcomm): say so and wait for a segment that starts one.
			dir.buf = nil
			p.Info = fmt.Sprintf("Group communication, %d bytes (not at a message boundary)", len(payload))
			return
		}
		if len(dir.buf) < 8+ln {
			break
		}
		m := dir.buf[8 : 8+ln]
		info, ka := pktGaleraMessage(p, c, m)
		dir.buf = dir.buf[8+ln:]
		n++
		keep = keep && ka
		if info != "" {
			infos = append(infos, info)
		}
	}
	if len(dir.buf) == 0 {
		dir.buf = nil
	}
	switch {
	case len(infos) > 0:
		s := strings.Join(infos, " | ")
		if len(infos) > 4 {
			s = fmt.Sprintf("%s | +%d more", strings.Join(infos[:4], " | "), len(infos)-4)
		}
		if keep {
			s = "Keepalive: " + s
		}
		p.Info = s
	case n == 0 && len(dir.buf) > 0:
		p.Info = fmt.Sprintf("[continuation] %d bytes, %d buffered", len(payload), len(dir.buf))
	default:
		p.Info = fmt.Sprintf("Group communication, %d bytes", len(payload))
	}
}

// pktGaleraMessage describes one gcomm message; keepalive says it is EVS bookkeeping
// (an empty USER, a GAP acknowledgement, a gmcast keepalive) to fold by default.
func pktGaleraMessage(p *pktPacket, c *pktConn, m []byte) (info string, keepalive bool) {
	gtype, flags := m[1], m[2]
	sender := hex.EncodeToString(m[4:8])
	if gtype < 8 {
		name := galeraGmcastTypes[gtype]
		if name == "" {
			name = fmt.Sprintf("type %d", gtype)
		}
		return fmt.Sprintf("gmcast %s from %s", name, sender), gtype == 6
	}
	if flags&0x0f != 0 || len(m) < 52 {
		return fmt.Sprintf("gmcast user message from %s, %d bytes", sender, len(m)), false
	}
	e := m[20]
	et, order := int(e>>2)&7, int(e>>5)
	tname := galeraEVSTypes[et]
	if tname == "" {
		tname = fmt.Sprintf("type %d", et)
	}
	switch et {
	case 1: // USER
		if len(m) < 72 {
			return fmt.Sprintf("EVS USER from %s, %d bytes", sender, len(m)), false
		}
		ut := m[52]
		seq := binary.LittleEndian.Uint64(m[56:])
		aru := binary.LittleEndian.Uint64(m[64:])
		if ut == 0xff {
			return fmt.Sprintf("EVS USER (empty) from %s seq %d aru %d", sender, seq, aru), true
		}
		what := pktGaleraGCS(p, m, ut)
		return fmt.Sprintf("%s (EVS %s/%s seq %d aru %d from %s)", what, tname, galeraEVSOrders[order], seq, aru, sender), false
	case 3: // GAP: the receiver's acknowledgement up to aru
		if len(m) >= 68 {
			return fmt.Sprintf("EVS GAP from %s aru %d (ack)", sender, binary.LittleEndian.Uint64(m[60:])), true
		}
	case 6: // LEAVE
		p.Issues = append(p.Issues, "Galera member leaving — EVS LEAVE from "+sender+"; the others form a new primary component without it")
	case 4, 5:
		// JOIN and INSTALL: membership is being agreed (a member joined, left or was
		// suspected). Several JOIN rounds, then one INSTALL.
	}
	return fmt.Sprintf("EVS %s from %s", tname, sender), false
}

// pktGaleraGCS describes the GCS message inside an EVS USER message.
func pktGaleraGCS(p *pktPacket, m []byte, ut byte) string {
	name := galeraGCSTypes[ut]
	if name == "" {
		name = fmt.Sprintf("GCS type %d", ut)
	}
	g := m[72:]
	if len(g) < 8 {
		return "GCS " + name
	}
	g = g[8:] // PC header: type, pc_seq
	switch ut {
	case 1: // ACTION
		if len(g) < 20 {
			return "GCS ACTION"
		}
		actID := uint64(0)
		for _, b := range g[1:8] {
			actID = actID<<8 | uint64(b)
		}
		size := binary.LittleEndian.Uint32(g[8:])
		frag := binary.LittleEndian.Uint32(g[12:])
		actType := g[16]
		w := g[20:]
		switch {
		case actType == 0 && frag == 0 && len(w) >= 56 && w[0] == 'G':
			lastSeen := binary.LittleEndian.Uint64(w[8:])
			src := hex.EncodeToString(w[24:40])
			conn := binary.LittleEndian.Uint64(w[40:])
			trx := binary.LittleEndian.Uint64(w[48:])
			p.Command = "WRITESET"
			p.Query = fmt.Sprintf("-- galera write-set conn_id %d trx_id %d source %s", conn, trx, src)
			return fmt.Sprintf("Write-set: conn_id %d, trx %d, last_seen %d, %d bytes, source %s", conn, trx, lastSeen, size, src[:8])
		case actType == 0:
			return fmt.Sprintf("Write-set fragment %d of act %d", frag, actID)
		case actType == 1:
			return "GCS commit cut"
		}
		return fmt.Sprintf("GCS action type %d, %d bytes", actType, size)
	case 8: // FLOW
		if len(g) >= 8 {
			if binary.LittleEndian.Uint32(g[4:]) == 1 {
				p.Command = "FC_STOP"
				p.Issues = append(p.Issues, "Galera flow control STOP — a member's receive queue passed gcs.fc_limit; every member pauses replicating until its CONT")
				return "Flow control STOP"
			}
			p.Command = "FC_CONT"
			return "Flow control CONT"
		}
	}
	if ut == 2 && len(g) >= 32 { // LAST: CodeMsg {state UUID, seqno i64 LE, code i64 LE}
		seqno := int64(binary.LittleEndian.Uint64(g[16:]))
		out := fmt.Sprintf("GCS LAST: applied up to seqno %d (cluster %s)", seqno, hex.EncodeToString(g[:4]))
		if code := int64(binary.LittleEndian.Uint64(g[24:])); code != 0 {
			out += fmt.Sprintf(", code %d", code)
		}
		return out
	}
	return "GCS " + name
}

// pktGaleraSender reads the 8-hex-digit sender id a Galera message summary names.
var pktGaleraSender = regexp.MustCompile(`from ([0-9a-f]{8})\b`)

// pktGaleraFinish runs once a capture is decoded:
//
//   - A member's sender id is shown with the address it sends from ("from 1a2b3c4d
//     (10.112.1.5)"), learnt from the frames themselves, so a reader need not map
//     gcomm UUIDs to members by hand; the page shows the address's node name beside it.
//   - Flow control is read per member as pauses: the first STOP of a pause keeps its
//     issue, repeats of it (every member receives each STOP) do not, and the CONT that
//     ends it says how long that member held replication.
func pktGaleraFinish(out *pktDecoded) {
	addr := map[string]string{}
	for i := range out.Packets {
		p := &out.Packets[i]
		if !strings.HasPrefix(p.Proto, "Galera") {
			continue
		}
		if m := pktGaleraSender.FindStringSubmatch(p.Info); m != nil {
			if _, ok := addr[m[1]]; !ok {
				addr[m[1]] = pktHostOf(p.Src)
			}
		}
	}
	type pause struct {
		start float64
		stops int
	}
	paused := map[string]*pause{}
	for i := range out.Packets {
		p := &out.Packets[i]
		if !strings.HasPrefix(p.Proto, "Galera") {
			continue
		}
		m := pktGaleraSender.FindStringSubmatch(p.Info)
		if m == nil {
			continue
		}
		sender := m[1]
		if a := addr[sender]; a != "" {
			p.Info = strings.Replace(p.Info, "from "+sender, "from "+sender+" ("+a+")", 1)
		}
		switch p.Command {
		case "FC_STOP":
			if pp := paused[sender]; pp != nil {
				pp.stops++
				p.Issues = pktDropIssuePrefix(p.Issues, "Galera flow control STOP")
				continue
			}
			paused[sender] = &pause{start: p.TSUnix, stops: 1}
		case "FC_CONT":
			if pp := paused[sender]; pp != nil {
				ms := (p.TSUnix - pp.start) * 1000
				p.Info += fmt.Sprintf(" — replication paused %.1f ms by %s", ms, pktOr(addr[sender], sender))
				p.LagMS = ms
				delete(paused, sender)
			}
		}
	}
}

// pktDropIssuePrefix removes the issues that start with prefix.
func pktDropIssuePrefix(issues []string, prefix string) []string {
	out := issues[:0]
	for _, is := range issues {
		if !strings.HasPrefix(is, prefix) {
			out = append(out, is)
		}
	}
	return out
}
