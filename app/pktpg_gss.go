package main

// pktpg_gss.go — the parts of a PostgreSQL connection that are not protocol messages,
// and the PgBouncer details read out of them, as the 2026-12-19 lab captures showed
// them (dbcanvas-notes/packets-lab-2026-12-19/postgresql):
//
//   - GSSAPI encryption. After GSSENCRequest is answered 'G', neither side sends a
//     typed message again: every unit is a 4-byte big-endian length and a GSS token.
//     The first client packet is the Kerberos AP-REQ (inside the GSS-API initial
//     context token), the server's answer the AP-REP; everything after is wrapped,
//     encrypted protocol (StartupMessage included), readable only as sizes.
//   - The server rejecting the ticket. It does not answer with an error token: the
//     backend logs "could not accept GSSAPI security context" (clock skew, a keytab
//     that does not match the KDC) and closes, 1 ms after the AP-REQ (pktPGFinish).
//   - Encrypted connections joined mid-stream (TLS records, not messages), and
//     sslnegotiation=direct (pktpg.go).
//   - PgBouncer's auth_query and the password verifier it returns.

import (
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"time"
)

func pgTime(ts float64) time.Time {
	sec, frac := math.Modf(ts)
	return time.Unix(int64(sec), int64(frac*1e9))
}

func pgKrb(pc *pktPGConn) *pktKrbConn {
	if pc.krb == nil {
		pc.krb = &pktKrbConn{}
	}
	return pc.krb
}

// pgGSSEncDecode reads a GSSENC connection: 4-byte length, token. The first tokens are
// the context exchange; once the server has sent its AP-REP every packet is a wrapped
// protocol message.
func pgGSSEncDecode(p *pktPacket, c *pktConn, pc *pktPGConn, dir *pktDirState, fromClient bool, payload []byte, ts time.Time) {
	p.Proto = "PostgreSQL/GSSENC"
	dir.buf = append(dir.buf, payload...)
	di := 1
	if fromClient {
		di = 0
	}
	var infos []string
	wrapped, wrappedBytes := 0, 0
	for len(dir.buf) >= 4 {
		n := int(binary.BigEndian.Uint32(dir.buf))
		if n <= 0 || n > 16384+64 { // PQ_GSS_MAX_PACKET_SIZE is 16 kB
			p.Status = "Unknown"
			infos = append(infos, fmt.Sprintf("[framing lost] %d bytes that are not a GSS packet", len(dir.buf)))
			dir.buf = nil
			break
		}
		if len(dir.buf) < 4+n {
			break
		}
		tok := dir.buf[4 : 4+n]
		dir.buf = dir.buf[4+n:]
		pc.gssPackets[di]++
		pc.gssBytes[di] += n
		if !pc.gssCtxDone {
			if s := krbGSSToken(p, pgKrb(pc), tok, fromClient, ts); s != "" {
				switch {
				case fromClient && strings.Contains(s, "AP-REQ"):
					pc.gssTokenNo = p.No
					p.Command = "GSS initial token"
				case !fromClient:
					pc.gssReplied = true
					if strings.Contains(s, "AP-REP") {
						pc.gssCtxDone = true
						p.Status = "Success"
					}
				}
				infos = append(infos, fmt.Sprintf("GSSENC packet %d bytes: %s", n, s))
				continue
			}
			if !fromClient {
				pc.gssReplied = true
			}
			// A token that is not a Kerberos context token: the context is done (a
			// capture that missed the AP-REP) or this is another mechanism.
			pc.gssCtxDone = true
		}
		wrapped++
		wrappedBytes += n
	}
	if len(dir.buf) == 0 {
		dir.buf = nil
	}
	if wrapped > 0 {
		what := "wrapped protocol message(s)"
		if fromClient && pc.gssPackets[0] == 2 && wrapped == 1 {
			what = "wrapped message — the StartupMessage, encrypted"
		}
		infos = append(infos, fmt.Sprintf("GSSENC: %d %s, %s (encrypted with the Kerberos session key)", wrapped, what, pktBytes(wrappedBytes)))
		p.Status = "Encrypted"
	}
	switch {
	case len(infos) > 0:
		p.Info = strings.Join(infos, " | ")
	case len(dir.buf) > 0:
		p.Info = fmt.Sprintf("[continuation] GSS packet, %d bytes, %d buffered", len(payload), len(dir.buf))
	}
}

// pgWholeTLSRecords reports whether b is one or more complete TLS records and nothing
// else: an encrypted connection joined mid-stream.
func pgWholeTLSRecords(b []byte) bool {
	if len(b) < 6 {
		return false
	}
	for len(b) > 0 {
		if len(b) < 5 || !pktLooksTLS(b) || b[1] != 3 || b[2] < 1 {
			return false
		}
		n := int(binary.BigEndian.Uint16(b[3:]))
		if n == 0 || 5+n > len(b) {
			return false
		}
		b = b[5+n:]
	}
	return true
}

// pgTLSSizeHint names what a record on an encrypted connection joined mid-stream most
// likely is, from its size. Replication links are the case (DBCanvas deploys Patroni
// with TLS on): a standby's status update is a 39-byte CopyData, 56 bytes as a TLS 1.3
// record; its LSNs are invisible, but that it was sent, and when, is not.
func pgTLSSizeHint(p *pktPacket, fromClient bool, b []byte) {
	for len(b) >= 5 {
		n := int(binary.BigEndian.Uint16(b[3:]))
		if fromClient && b[0] == 0x17 && n == 56 {
			p.Info += " — 56 bytes is a standby status update under TLS 1.3 (its LSNs are encrypted; only its timing is readable)"
			return
		}
		if !fromClient && b[0] == 0x17 && n == 40 {
			p.Info += " — 40 bytes is a primary keepalive under TLS 1.3"
			return
		}
		if 5+n > len(b) {
			return
		}
		b = b[5+n:]
	}
}

// pgIsAuthQuery recognises PgBouncer's auth_query: the default text, or any query that
// reads a password from pg_shadow / pg_authid by user name.
func pgIsAuthQuery(sql string) bool {
	l := strings.ToLower(sql)
	return (strings.Contains(l, "pg_shadow") || strings.Contains(l, "pg_authid") || strings.Contains(l, "user_lookup") || strings.Contains(l, "get_auth")) &&
		(strings.Contains(l, "passwd") || strings.Contains(l, "rolpassword") || strings.Contains(l, "user_lookup") || strings.Contains(l, "get_auth"))
}

// pgFirstParam is the first Bind parameter as text, "" when NULL, binary or absent. b
// starts at the format-code count.
func pgFirstParam(b []byte) string {
	if len(b) < 2 {
		return ""
	}
	nf := int(binary.BigEndian.Uint16(b))
	b = b[2:]
	if len(b) < nf*2+2 {
		return ""
	}
	if nf >= 1 && binary.BigEndian.Uint16(b) != 0 {
		return "" // binary format
	}
	b = b[nf*2:]
	if binary.BigEndian.Uint16(b) == 0 {
		return ""
	}
	b = b[2:]
	if len(b) < 4 {
		return ""
	}
	l := int(int32(binary.BigEndian.Uint32(b)))
	if l <= 0 || l > 256 || len(b) < 4+l {
		return ""
	}
	v := string(b[4 : 4+l])
	if !pktMostlyPrintable([]byte(v)) {
		return ""
	}
	return pktPrintable(v)
}

// pgAuthQueryRow reads PgBouncer's auth_query answer: (usename, passwd). The second
// column is the user's password verifier (SCRAM-SHA-256 or md5), in clear on a server
// connection without TLS — a secret, masked like a password.
func pgAuthQueryRow(p *pktPacket, pc *pktPGConn, body []byte) string {
	if len(body) < 2 {
		return "DataRow (auth_query answer)"
	}
	n := int(binary.BigEndian.Uint16(body))
	off := 2
	var vals [][2]int
	for i := 0; i < n && off+4 <= len(body); i++ {
		l := int(int32(binary.BigEndian.Uint32(body[off:])))
		off += 4
		if l < 0 {
			vals = append(vals, [2]int{off, -1})
			continue
		}
		if off+l > len(body) {
			break
		}
		vals = append(vals, [2]int{off, l})
		off += l
	}
	user := pc.authQueryUser
	if len(vals) < 2 || vals[1][1] < 0 {
		return fmt.Sprintf("DataRow: PgBouncer auth_query answer for %q — no password (NULL): the login will fail", user)
	}
	o, l := vals[1][0], vals[1][1]
	kind := "password verifier"
	switch v := string(body[o : o+l]); {
	case strings.HasPrefix(v, "SCRAM-SHA-256$"):
		kind = "SCRAM-SHA-256 verifier"
	case strings.HasPrefix(v, "md5"):
		kind = "md5 password hash"
	}
	pktMarkSecret(p, body, o, l, "password hash", "PostgreSQL")
	p.Issues = append(p.Issues,
		"PgBouncer auth_query answer in clear — the user's "+kind+" crossed the wire unencrypted (server_tls_sslmode off or prefer without TLS) and is in this capture (masked here)")
	return fmt.Sprintf("DataRow: PgBouncer auth_query answer for %q — %s", user, pktSecretText(kind, l))
}

// pktPGFinish runs once the whole capture has been read: a GSSAPI login whose AP-REQ
// the server never answered, followed by the server closing the connection, is a
// rejected ticket. PostgreSQL sends no error token and no ErrorResponse on that path
// (the GSS context failed before the protocol could say anything), so the client's
// "connection to server … failed:" has an empty reason and the cause is only in the
// server log.
func pktPGFinish(out *pktDecoded, order []*pktConn) {
	want := map[int]*pktPGConn{}
	gaveUp := map[int]bool{}
	for _, c := range order {
		if c.pg != nil && c.pg.gssTokenNo > 0 && !c.pg.gssReplied {
			want[c.idx] = c.pg
		}
		if c.pg != nil && c.pg.gssEnc && c.pg.gssPackets[0] == 0 {
			gaveUp[c.idx] = true
		}
	}
	// The client was told 'G' and closed without sending a token: it could not get a
	// service ticket. The KDC exchange right before says why (an unknown service
	// principal when the host was given as an address, an expired TGT).
	if len(gaveUp) > 0 {
		for i := range out.Packets {
			p := &out.Packets[i]
			if !gaveUp[p.Stream] || p.Dir != "c2s" || !(pktHasFlag(p.Flags, "FIN") || pktHasFlag(p.Flags, "RST")) {
				continue
			}
			p.Issues = pktDedupe(append(p.Issues,
				"The client closed after the server accepted GSS encryption, without sending a Kerberos token — it could not get a service ticket for this server (look at its TGS-REQ: KDC_ERR_S_PRINCIPAL_UNKNOWN when it connected by address, not by the name in the keytab)"))
			delete(gaveUp, p.Stream)
		}
	}
	if len(want) == 0 {
		return
	}
	apAt := map[int]float64{}
	for i := range out.Packets {
		p := &out.Packets[i]
		pc := want[p.Stream]
		if pc == nil {
			continue
		}
		if p.No == pc.gssTokenNo {
			apAt[p.Stream] = p.TSUnix
			continue
		}
		at, ok := apAt[p.Stream]
		if !ok || p.Dir != "s2c" || !(pktHasFlag(p.Flags, "FIN") || pktHasFlag(p.Flags, "RST")) {
			continue
		}
		ms := (p.TSUnix - at) * 1000
		p.Issues = pktDedupe(append(p.Issues, fmt.Sprintf(
			"Server closed the connection %.1f ms after the client's Kerberos AP-REQ, with no GSS reply token — it rejected the ticket. The reason is only in the server log (\"could not accept GSSAPI security context\"): most often clock skew between client and server, or a keytab that does not match the KDC (key version, SPN); the client reports an empty reason",
			ms)))
		delete(apAt, p.Stream)
		delete(want, p.Stream)
	}
}
