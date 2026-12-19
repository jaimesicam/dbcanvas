package main

// pktexport.go — a capture of several taps as one file for Wireshark.
//
// pcapng can hold several interfaces in one file, each with its own link type, and every
// packet names the interface it was recorded on. So the taps of a capture become one
// interface each (named after the node), and every frame as each tap recorded it is
// written in capture time, with the tap's clock offset applied: opening the file in
// Wireshark shows the same order as the page, and "frame.interface_name" says where.

import (
	"bytes"
	"encoding/binary"
	"math"
	"sort"
)

// pktWritePCAPNG writes the taps' frames as one pcapng file.
func pktWritePCAPNG(taps []*pktTap) []byte {
	var b bytes.Buffer
	le := binary.LittleEndian
	block := func(typ uint32, body []byte) {
		for len(body)%4 != 0 {
			body = append(body, 0)
		}
		total := uint32(12 + len(body))
		binary.Write(&b, le, typ)
		binary.Write(&b, le, total)
		b.Write(body)
		binary.Write(&b, le, total)
	}
	option := func(code uint16, val []byte) []byte {
		out := make([]byte, 4, 4+len(val)+3)
		le.PutUint16(out, code)
		le.PutUint16(out[2:], uint16(len(val)))
		out = append(out, val...)
		for len(out)%4 != 0 {
			out = append(out, 0)
		}
		return out
	}
	// Section header: byte-order magic, version 1.0, section length unknown.
	shb := make([]byte, 16)
	le.PutUint32(shb, 0x1A2B3C4D)
	le.PutUint16(shb[4:], 1)
	le.PutUint16(shb[6:], 0)
	le.PutUint64(shb[8:], math.MaxUint64)
	shb = append(shb, option(4, []byte("DBCanvas Packets"))...) // shb_userappl
	shb = append(shb, 0, 0, 0, 0)                               // opt_endofopt
	block(0x0A0D0D0A, shb)

	type frame struct {
		iface uint32
		ts    float64
		data  []byte
		orig  int
	}
	var frames []frame
	for i, t := range taps {
		if t.decoded == nil {
			continue
		}
		idb := make([]byte, 8)
		le.PutUint16(idb, uint16(t.decoded.LinkType))
		le.PutUint32(idb[4:], 262144)
		name := t.Label
		if t.Iface != "" {
			name += " (" + t.Iface + ")"
		}
		idb = append(idb, option(2, []byte(name))...) // if_name
		idb = append(idb, option(9, []byte{9})...)    // if_tsresol: nanoseconds
		idb = append(idb, 0, 0, 0, 0)
		block(0x00000001, idb)
		off := t.Clock.OffsetUs / 1e6
		for _, p := range t.decoded.Packets {
			if p.off < 0 || p.off+p.cap > len(t.raw) {
				continue
			}
			frames = append(frames, frame{uint32(i), p.TSUnix - off, t.raw[p.off : p.off+p.cap], p.FrameLen})
		}
	}
	sort.SliceStable(frames, func(i, j int) bool { return frames[i].ts < frames[j].ts })
	for _, f := range frames {
		ns := uint64(math.Round(f.ts * 1e9))
		epb := make([]byte, 20, 20+len(f.data)+4)
		le.PutUint32(epb, f.iface)
		le.PutUint32(epb[4:], uint32(ns>>32))
		le.PutUint32(epb[8:], uint32(ns))
		le.PutUint32(epb[12:], uint32(len(f.data)))
		le.PutUint32(epb[16:], uint32(f.orig))
		epb = append(epb, f.data...)
		block(0x00000006, epb)
	}
	return b.Bytes()
}

// pktFileName keeps a label usable as a file name: letters, digits, dot, dash and
// underscore; anything else (the " · " between tap names, spaces) becomes a dash.
func pktFileName(s string) string {
	out := make([]rune, 0, len(s))
	dash := false
	for _, r := range s {
		ok := r == '.' || r == '_' || r == '-' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if ok {
			out = append(out, r)
			dash = false
		} else if !dash {
			out = append(out, '-')
			dash = true
		}
	}
	if len(out) == 0 {
		return "capture"
	}
	return string(out)
}
