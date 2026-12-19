package main

// pktmysqlrepl.go — the parts of MySQL's classic protocol that a plain client/server
// decoder gets wrong on a real cluster (packets lab of 2026-12-19, mysql/FINDINGS.md):
//
//	capabilities   CLIENT_QUERY_ATTRIBUTES (an 8.4 client puts a parameter block in
//	               front of every COM_QUERY's text) and CLIENT_SESSION_TRACK (an OK
//	               carries session-state data after its info string), both decided by
//	               the handshake of that connection, not by guessing
//	binlog stream  a replica's dump connection, which is usually older than the
//	               capture: recognised by content (0x00, then a 19-byte event header
//	               whose size matches), decoded event by event (GTID, Query with the
//	               client's thread id, Table_map, Rows, Xid with its end position,
//	               Rotate, heartbeats), with the CRC32 trailer stripped
//	semi-sync      every event packet prefixed 0xef <ack_req>, and the replica's ACK
//	               (0xef, binlog position, file name) on the other direction
//	IO-thread      ERR 1236 on the old, half-closed dump connection after a replica
//	restart        reconnected, and the replica kernel's RST: expected, not failures
//	health checks  HTTP on 9200 (the clustercheck / HAProxy httpchk convention)
//
// and the Galera port guard (pktWithGaleraRoles): 4567/4568/4444 never go to the
// MySQL decoder, whatever the caller declared.

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

// More capability flags (include/mysql_com.h).
const (
	capSessionTrack   = 1 << 23 // CLIENT_SESSION_TRACK
	capQueryAttrs     = 1 << 27 // CLIENT_QUERY_ATTRIBUTES
	capDeprecateEOF   = 1 << 24 // CLIENT_DEPRECATE_EOF
	statusSessionStCh = 0x4000  // SERVER_SESSION_STATE_CHANGED
)

// Binlog event types this file reads fields of.
const (
	binlogQuery       = 0x02
	binlogRotate      = 0x04
	binlogFormatDesc  = 0x0f
	binlogXid         = 0x10
	binlogHeartbeat   = 0x1b
	binlogTableMap    = 0x13
	binlogGTID        = 0x21
	binlogAnonGTID    = 0x22
	binlogHeartbeatV2 = 0x29
	binlogGTIDTagged  = 0x2a
)

// semisyncMagic is the byte in front of every event (source → replica) and of every
// ACK (replica → source) once a dump connection runs semi-synchronous replication.
const semisyncMagic = 0xef

// pktMySQLConn is the per-connection MySQL state beyond the byte stream.
type pktMySQLConn struct {
	serverCaps, clientCaps uint32
	haveCaps               bool   // the HandshakeResponse was read: clientCaps is the negotiated set
	threadID               uint32 // from the greeting
	haveThread             bool
	changeUser             bool // a COM_CHANGE_USER re-entered authentication

	// Binlog dump stream.
	semisync    bool   // SET @rpl_semi_sync_replica = 1 was seen, or an 0xef header
	noChecksum  bool   // the FORMAT_DESCRIPTION said binlog_checksum=NONE
	binlogFile  string // from the last ROTATE
	dumpID      uint32 // server_id of COM_REGISTER_SLAVE / COM_BINLOG_DUMP*
	replicaUUID string // SET @replica_uuid
	// expectedClose: the source answered ERR 1236 on this, the replica's old dump
	// connection, after the replica had closed it; the replica's RST is expected too.
	expectedClose bool
}

func (c *pktConn) myState() *pktMySQLConn {
	if c.my == nil {
		c.my = &pktMySQLConn{}
	}
	return c.my
}

// pktWithGaleraRoles adds Galera's three ports to a role map that does not declare
// them (see pktDecode).
func pktWithGaleraRoles(roles map[int]string) map[int]string {
	out := make(map[int]string, len(roles)+3)
	for k, v := range roles {
		out[k] = v
	}
	for port, role := range map[int]string{
		galeraGCSPort: pktRoleGaleraGCS, galeraISTPort: pktRoleGaleraIST, galeraSSTPort: pktRoleGaleraSST,
	} {
		if _, taken := out[port]; !taken {
			out[port] = role
		}
	}
	return out
}

// pktExpectedReset says why a reset on this connection is expected, or "".
func pktExpectedReset(c *pktConn, fromClient bool) string {
	if c.my != nil && c.my.expectedClose && fromClient {
		return "the replica had already closed this dump connection (IO-thread restart); its kernel answers the source's ERR 1236 with RST"
	}
	if (c.role == pktRoleLDAP || c.role == pktRoleLDAPS) && !fromClient && c.ext != nil && c.ext.ldap != nil && c.ext.ldap.lastClientOp == "unbindRequest" && !c.haveSyn {
		return "the directory had already closed this pooled connection (it sat in CLOSE-WAIT on the client); the unbind that retires it draws a RST — not a failure of the login"
	}
	// HAProxy's httpchk (and other load balancers' HTTP checks) on Patroni's REST port
	// read the answer and close with RST rather than FIN, on every check.
	if c.role == pktRolePatroniREST && fromClient && c.s2c.appBytes > 0 {
		return "a health check that got its answer: the load balancer closes check connections with RST — not a failure"
	}
	return ""
}

// ---------------------------------------------------------------- handshake

// pktMySQLGreetingCaps reads the server's capability flags and thread id from a
// greeting body (the bytes after the version string's NUL).
func pktMySQLGreetingCaps(c *pktConn, rest []byte) {
	my := c.myState()
	if len(rest) >= 4 {
		my.threadID, my.haveThread = binary.LittleEndian.Uint32(rest), true
	}
	// conn id(4) auth-data-1(8) filler(1) caps-lo(2) charset(1) status(2) caps-hi(2)
	if len(rest) >= 15 {
		my.serverCaps = uint32(binary.LittleEndian.Uint16(rest[13:]))
	}
	if len(rest) >= 20 {
		my.serverCaps |= uint32(binary.LittleEndian.Uint16(rest[18:])) << 16
	}
}

// ---------------------------------------------------------------- COM_QUERY

// pktQueryText returns the SQL of a COM_QUERY argument and how many query attributes
// preceded it.
//
// With CLIENT_QUERY_ATTRIBUTES negotiated (an 8.4 client to an 8.4 server; not through
// ProxySQL, which does not advertise it), the argument starts with a parameter count
// and a parameter-set count, then — for a non-zero count — a NULL bitmap, the
// new-params-bound flag, each parameter's type and name, and the values. Whether the
// block is there is decided by the connection's handshake. When the handshake was not
// captured, the block is stripped only if it parses exactly and leaves printable SQL:
// SQL text never starts with a control byte, so a wrong guess cannot eat a statement.
func pktQueryText(c *pktConn, arg []byte) (sql []byte, attrs int, ok bool) {
	known := c.my != nil && c.my.haveCaps
	has := known && c.my.clientCaps&capQueryAttrs != 0
	if known && !has {
		return arg, 0, true
	}
	if !known && (len(arg) == 0 || arg[0] >= 0x20 || arg[0] == '\t' || arg[0] == '\n' || arg[0] == '\r') {
		return arg, 0, true
	}
	rest, n, parsed := pktSkipQueryAttrs(arg)
	if parsed && (has || (len(rest) > 0 && pktMostlyPrintable(rest) && rest[0] >= 0x20)) {
		return rest, n, true
	}
	if has {
		// Negotiated but unparsable: show the bytes as they are rather than guess.
		return arg, 0, false
	}
	return arg, 0, true
}

// pktSkipQueryAttrs skips COM_QUERY's attribute block.
func pktSkipQueryAttrs(b []byte) (rest []byte, n int, ok bool) {
	cnt, w, ok1 := pktLenEncInt(b)
	if !ok1 {
		return b, 0, false
	}
	b = b[w:]
	sets, w2, ok2 := pktLenEncInt(b)
	if !ok2 || sets != 1 || cnt > 1024 {
		return b, 0, false
	}
	b = b[w2:]
	if cnt == 0 {
		return b, 0, true
	}
	nb := int(cnt+7) / 8
	if len(b) < nb+1 {
		return b, 0, false
	}
	nulls := b[:nb]
	bound := b[nb]
	b = b[nb+1:]
	if bound != 1 {
		return b, 0, false
	}
	types := make([]uint16, cnt)
	for i := range types {
		if len(b) < 2 {
			return b, 0, false
		}
		types[i] = binary.LittleEndian.Uint16(b)
		b = b[2:]
		l, w, ok := pktLenEncInt(b)
		if !ok || int(l)+w > len(b) {
			return b, 0, false
		}
		b = b[w+int(l):]
	}
	for i, t := range types {
		if nulls[i/8]&(1<<(i%8)) != 0 {
			continue
		}
		sz := pktBinaryValueLen(byte(t), b)
		if sz < 0 || sz > len(b) {
			return b, 0, false
		}
		b = b[sz:]
	}
	return b, int(cnt), true
}

// pktBinaryValueLen is the length of one binary-protocol value of a type, or -1.
func pktBinaryValueLen(t byte, b []byte) int {
	switch t {
	case 0x01: // TINY
		return 1
	case 0x02, 0x0d: // SHORT, YEAR
		return 2
	case 0x03, 0x09, 0x04: // LONG, INT24, FLOAT
		return 4
	case 0x08, 0x05: // LONGLONG, DOUBLE
		return 8
	case 0x07, 0x0a, 0x0c, 0x0b: // TIMESTAMP, DATE, DATETIME, TIME: length byte first
		if len(b) < 1 {
			return -1
		}
		return 1 + int(b[0])
	case 0x06: // NULL
		return 0
	}
	// Strings, decimals, blobs, JSON…: length-encoded.
	l, w, ok := pktLenEncInt(b)
	if !ok {
		return -1
	}
	return w + int(l)
}

// ---------------------------------------------------------------- OK packet

// pktParseOKFor reads an OK packet the way this connection's capabilities shape it:
// with CLIENT_SESSION_TRACK the info is a length-encoded string and, when the status
// says SESSION_STATE_CHANGED, session-tracking data follows it. Without the handshake,
// the status flag decides. state describes the tracked changes ("" for none).
func pktParseOKFor(c *pktConn, msg []byte) (rows int, insertID uint64, warnings int, info, state string) {
	b := msg[1:]
	n, w, ok := pktLenEncInt(b)
	if !ok {
		return 0, 0, 0, "", ""
	}
	rows = int(n)
	b = b[w:]
	if id, w2, ok2 := pktLenEncInt(b); ok2 {
		insertID = id
		b = b[w2:]
	}
	if len(b) < 4 {
		return rows, insertID, 0, "", ""
	}
	status := binary.LittleEndian.Uint16(b)
	warnings = int(binary.LittleEndian.Uint16(b[2:]))
	b = b[4:]
	track := status&statusSessionStCh != 0
	if c.my != nil && c.my.haveCaps {
		track = track || c.my.clientCaps&capSessionTrack != 0
	}
	if !track || len(b) == 0 {
		return rows, insertID, warnings, strings.TrimSpace(string(b)), ""
	}
	l, w3, ok3 := pktLenEncInt(b)
	if !ok3 || w3+int(l) > len(b) {
		return rows, insertID, warnings, strings.TrimSpace(string(b)), ""
	}
	info = strings.TrimSpace(string(b[w3 : w3+int(l)]))
	b = b[w3+int(l):]
	if status&statusSessionStCh == 0 || len(b) == 0 {
		return rows, insertID, warnings, info, ""
	}
	return rows, insertID, warnings, info, pktSessionState(b)
}

// pktSessionState names the session-tracker entries of an OK.
func pktSessionState(b []byte) string {
	total, w, ok := pktLenEncInt(b)
	if !ok || w+int(total) > len(b) {
		return "session state changed"
	}
	b = b[w : w+int(total)]
	var parts []string
	for len(b) > 0 {
		typ := b[0]
		l, w, ok := pktLenEncInt(b[1:])
		if !ok || 1+w+int(l) > len(b) {
			break
		}
		data := b[1+w : 1+w+int(l)]
		b = b[1+w+int(l):]
		switch typ {
		case 0:
			if k, kw, ok := pktLenEncInt(data); ok && kw+int(k) <= len(data) {
				name := string(data[kw : kw+int(k)])
				val := ""
				if v, vw, ok := pktLenEncInt(data[kw+int(k):]); ok && kw+int(k)+vw+int(v) <= len(data) {
					val = string(data[kw+int(k)+vw : kw+int(k)+vw+int(v)])
				}
				parts = append(parts, pktPrintable(name+"="+val))
			}
		case 1:
			if k, kw, ok := pktLenEncInt(data); ok && kw+int(k) <= len(data) {
				parts = append(parts, "schema "+pktPrintable(string(data[kw:kw+int(k)])))
			}
		case 2:
			parts = append(parts, "state changed")
		case 3:
			parts = append(parts, "GTIDs")
		case 4:
			parts = append(parts, "transaction characteristics")
		case 5:
			if k, kw, ok := pktLenEncInt(data); ok && kw+int(k) <= len(data) {
				parts = append(parts, "transaction state "+pktPrintable(string(data[kw:kw+int(k)])))
			}
		}
	}
	if len(parts) == 0 {
		return "session state changed"
	}
	return "session state: " + strings.Join(parts, ", ")
}

// ---------------------------------------------------------------- binlog stream

// pktBinlogPayload finds the event inside a server packet of a dump connection:
// after the 0x00 OK byte, and after the semi-sync 0xef <ack_req> header when there is
// one. ok is false when the packet is not an event.
func pktBinlogPayload(c *pktConn, msg []byte) (ev []byte, semi, ackReq, ok bool) {
	if len(msg) < 20 || msg[0] != 0x00 {
		return nil, false, false, false
	}
	if msg[1] == semisyncMagic && len(msg) >= 22 && msg[2] <= 1 && pktLooksEventHeader(msg[3:]) {
		return msg[3:], true, msg[2] == 1, true
	}
	if pktLooksEventHeader(msg[1:]) {
		return msg[1:], false, false, true
	}
	return nil, false, false, false
}

// pktLooksEventHeader: a 19-byte header whose declared size is the packet's, and a
// type a server sends.
func pktLooksEventHeader(b []byte) bool {
	if len(b) < 19 {
		return false
	}
	if int(binary.LittleEndian.Uint32(b[9:])) != len(b) {
		return false
	}
	return !strings.HasPrefix(pktBinlogEventName(b[4]), "event type")
}

// pktBinlogEvent describes one event and remembers what the stream needs (file name,
// checksum). The texts are short: a transaction is five events in one segment.
func pktBinlogEvent(p *pktPacket, c *pktConn, ev []byte, ackReq bool) string {
	my := c.myState()
	typ := ev[4]
	serverID := binary.LittleEndian.Uint32(ev[5:])
	endPos := binary.LittleEndian.Uint32(ev[13:])
	body := ev[19:]
	if typ == binlogFormatDesc {
		// checksum_alg is the byte before the CRC32 when there is one; with NONE it is
		// the last byte and there is no CRC.
		if len(body) >= 1 && body[len(body)-1] == 0 {
			my.noChecksum = true
		} else if len(body) >= 5 && body[len(body)-5] == 1 {
			my.noChecksum = false
		}
	}
	if !my.noChecksum && typ != binlogFormatDesc && len(body) >= 4 {
		body = body[:len(body)-4]
	}
	what := ""
	switch typ {
	case binlogGTID, binlogAnonGTID, binlogGTIDTagged:
		if typ == binlogGTID && len(body) >= 25 {
			what = fmt.Sprintf("GTID %s:%d", pktUUID(body[1:17]), binary.LittleEndian.Uint64(body[17:]))
			if len(body) >= 42 && body[25] == 2 {
				what += fmt.Sprintf(" (last_committed %d, sequence %d)",
					binary.LittleEndian.Uint64(body[26:]), binary.LittleEndian.Uint64(body[34:]))
			}
		} else {
			what = map[byte]string{binlogGTID: "GTID", binlogAnonGTID: "Anonymous GTID", binlogGTIDTagged: "Tagged GTID"}[typ]
		}
		what += fmt.Sprintf(", end_log_pos %d", endPos)
	case binlogQuery:
		// thread_id(4) exec_time(4) db_len(1) error_code(2) status_vars_len(2) vars db\0 query
		if len(body) >= 13 {
			thread := binary.LittleEndian.Uint32(body)
			dbLen := int(body[8])
			sv := int(binary.LittleEndian.Uint16(body[11:]))
			q := ""
			if off := 13 + sv + dbLen + 1; off <= len(body) {
				q = pktCleanSQL(string(body[off:]))
			}
			what = fmt.Sprintf("Query %s (thread %d)", pktEllipsis(q, 60), thread)
			if p.Query == "" {
				p.Query = "-- binlog: " + q
			}
		} else {
			what = "Query"
		}
	case binlogTableMap:
		// table_id(6) flags(2) db_len(1) db\0 table_len(1) table\0
		if len(body) >= 9 {
			dl := int(body[8])
			if 9+dl+2 <= len(body) {
				db := string(body[9 : 9+dl])
				tl := int(body[9+dl+1])
				if 9+dl+2+tl <= len(body) {
					what = "Table_map " + pktPrintable(db+"."+string(body[9+dl+2:9+dl+2+tl]))
				}
			}
		}
		if what == "" {
			what = "Table_map"
		}
	case binlogXid:
		if len(body) >= 8 {
			what = fmt.Sprintf("Xid %d", binary.LittleEndian.Uint64(body))
		} else {
			what = "Xid"
		}
	case binlogRotate:
		if len(body) >= 8 {
			name := body[8:]
			// The artificial ROTATE that opens a dump has no CRC in some versions: keep
			// only the printable file name.
			for len(name) > 0 && (name[len(name)-1] < 0x20 || name[len(name)-1] > 0x7e) {
				name = name[:len(name)-1]
			}
			my.binlogFile = pktPrintable(string(name))
			what = fmt.Sprintf("Rotate %s@%d", my.binlogFile, binary.LittleEndian.Uint64(body))
		} else {
			what = "Rotate"
		}
	case binlogHeartbeat, binlogHeartbeatV2:
		what = fmt.Sprintf("Heartbeat (source at %d)", endPos)
		if typ == binlogHeartbeatV2 {
			what = "Heartbeat"
		}
	default:
		what = pktBinlogShortName(typ)
	}
	if typ == binlogXid || typ == binlogQuery || strings.HasPrefix(what, "Write_rows") {
		what += fmt.Sprintf(", end_log_pos %d", endPos)
	}
	if ackReq {
		what += ", ACK requested"
	}
	_ = serverID
	return what
}

// pktBinlogShortName is the event's name without the _EVENT suffix, in the case
// mysqlbinlog prints it.
func pktBinlogShortName(t byte) string {
	n := pktBinlogEventName(t)
	if strings.HasPrefix(n, "event type") {
		return n
	}
	n = strings.TrimSuffix(strings.TrimSuffix(n, "_EVENT"), "_LOG")
	parts := strings.Split(strings.ToLower(n), "_")
	for i, s := range parts {
		if s != "" && i == 0 {
			parts[i] = strings.ToUpper(s[:1]) + s[1:]
		}
	}
	return strings.Join(parts, "_")
}

// pktUUID formats 16 bytes the way MySQL prints a server UUID.
func pktUUID(b []byte) string {
	h := hex.EncodeToString(b)
	if len(h) != 32 {
		return h
	}
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// pktDecodeBinlogServer decodes a server packet of a dump connection. ok is false when
// it is not an event (an ERR, say), and the caller carries on.
func pktDecodeBinlogServer(p *pktPacket, c *pktConn, dir *pktDirState, msg []byte) (string, bool) {
	ev, semi, ack, ok := pktBinlogPayload(c, msg)
	if !ok {
		return "", false
	}
	dir.binlog, dir.synced = true, true
	if semi {
		c.myState().semisync = true
	}
	p.Proto = "MySQL"
	if p.Command == "" {
		p.Command = "BINLOG_EVENT"
	}
	return "Binlog: " + pktBinlogEvent(p, c, ev, ack), true
}

// pktSemisyncAck reads a replica's ACK: 0xef, the binlog position (u64) and file name.
func pktSemisyncAck(msg []byte) (file string, pos uint64, ok bool) {
	if len(msg) < 10 || msg[0] != semisyncMagic {
		return "", 0, false
	}
	name := msg[9:]
	if !pktMostlyPrintable(name) {
		return "", 0, false
	}
	for _, b := range name {
		if b < 0x20 || b > 0x7e {
			return "", 0, false
		}
	}
	return string(name), binary.LittleEndian.Uint64(msg[1:]), true
}

// pktReplicaQuery notes what a replica's IO thread says before COM_BINLOG_DUMP*.
func pktReplicaQuery(c *pktConn, sql string) {
	l := strings.ToLower(strings.ReplaceAll(sql, " ", ""))
	if strings.Contains(l, "@rpl_semi_sync_replica=1") || strings.Contains(l, "@rpl_semi_sync_slave=1") {
		c.myState().semisync = true
	}
	if i := strings.Index(l, "@replica_uuid='"); i >= 0 {
		v := l[i+len("@replica_uuid='"):]
		if j := strings.IndexByte(v, '\''); j > 0 {
			c.myState().replicaUUID = v[:j]
		}
	}
}

// ---------------------------------------------------------------- 9200 health checks

// pktRoleMySQLCheck is HTTP on 9200: clustercheck / the replication role check that
// HAProxy's `option httpchk` asks every few seconds. Folded by default.
const (
	pktRoleMySQLCheck = "mysql-check"
	mysqlCheckPort    = 9200
)

// pktMySQLCheckDecode labels one frame of a 9200 check.
func pktMySQLCheckDecode(p *pktPacket, c *pktConn, dir *pktDirState, fromClient bool, payload []byte) {
	p.Proto = "HTTP/check"
	dir.appBytes += len(payload)
	line := pktHTTPFirstLine(payload)
	if fromClient {
		if method, path := pktHTTPRequest(line); method != "" {
			p.Command = method + " " + path
			p.Info = fmt.Sprintf("Health check %s %s — HAProxy asks whether this node has the role", method, path)
			return
		}
		p.Info = fmt.Sprintf("Health check data, %d bytes", len(payload))
		return
	}
	if code, reason := pktHTTPStatus(line); code != 0 {
		// 503 is the check's "no, not this role", not a failure: keep it out of Status's
		// numeric form so the exchange does not read as an HTTP error.
		p.Status = "check " + strconv.Itoa(code)
		verdict := "yes"
		if code != 200 {
			verdict = "no"
		}
		p.Info = fmt.Sprintf("Health check answer: %d %s (%s)", code, reason, verdict)
		if body := pktHTTPBody(payload); body != "" {
			p.Info += " — " + pktEllipsis(pktPrintable(body), 100)
		}
		return
	}
	if body := pktHTTPBody(payload); body != "" {
		p.Info = "Health check answer: " + pktEllipsis(pktPrintable(body), 120)
		return
	}
	p.Info = fmt.Sprintf("Health check data, %d bytes", len(payload))
}

// ---------------------------------------------------------------- errors

// pktMySQLError reports an ERR packet. Two are the normal result of something else
// and are said to be so, without the red:
//
//   - ERR 1236 on a dump connection the replica has already closed (FIN): the IO
//     thread restarted, the new connection registered the same server_id/UUID, and the
//     source tells the old one. The replica's kernel answers with RST.
//   - `select $$`, the probe the 8.4 mysql client sends after connecting: a server
//     answers 1064, ProxySQL 1054.
func pktMySQLError(p *pktPacket, c *pktConn, dir *pktDirState, code int, state, text string) string {
	p.ErrCode = code
	p.Status = fmt.Sprintf("Error %d (%s): %s", code, state, text)
	switch {
	case code == 1236 && dir.binlog && c.clientFin:
		c.myState().expectedClose = true
		p.Expected = "the replica restarted its IO thread: it closed this dump connection and registered again on a new one, so the source ends the old one with 1236"
		p.Issues = append(p.Issues, "Expected error — ERR 1236 on the replica's old, half-closed dump connection after an IO-thread restart (info, not a failure)")
		return fmt.Sprintf("Error %d (expected after an IO-thread restart): %s", code, pktEllipsis(text, 100))
	case (code == 1064 || code == 1054) && strings.TrimSpace(c.pendingQuery) == "select $$":
		p.Expected = "the mysql client's `select $$` probe after connecting (a server answers 1064, ProxySQL 1054)"
		return fmt.Sprintf("Error %d (expected: client probe): %s", code, pktEllipsis(text, 100))
	}
	p.Issues = append(p.Issues, pktErrIssue(code, text))
	c.stream.Errors++
	return fmt.Sprintf("Error %d: %s", code, pktEllipsis(text, 100))
}

// pktFoldBinlogInfos joins a frame's run of binlog events into one line: a
// transaction is GTID, Query BEGIN, Table_map, Rows, Xid in one segment, and the Xid
// (with its end position, the semi-sync ACK's subject) must not fall off the end.
func pktFoldBinlogInfos(infos []string) []string {
	var out []string
	for i := 0; i < len(infos); {
		if !strings.HasPrefix(infos[i], "Binlog: ") {
			out = append(out, infos[i])
			i++
			continue
		}
		j := i
		var parts []string
		for j < len(infos) && strings.HasPrefix(infos[j], "Binlog: ") {
			parts = append(parts, strings.TrimPrefix(infos[j], "Binlog: "))
			j++
		}
		if len(parts) > 8 {
			parts = append(append(parts[:6:6], fmt.Sprintf("+%d more", len(parts)-7)), parts[len(parts)-1])
		}
		out = append(out, "Binlog: "+strings.Join(parts, "; "))
		i = j
	}
	return out
}

// pktBinlogDumpGTID reads COM_BINLOG_DUMP_GTID: flags(2) server_id(4) name_len(4) name
// pos(8) data_size(4) and the GTID set the replica already has.
func pktBinlogDumpGTID(p *pktPacket, c *pktConn, arg []byte) string {
	if len(arg) < 10 {
		return "Binlog dump (GTID auto-position)"
	}
	sid := binary.LittleEndian.Uint32(arg[2:])
	c.myState().dumpID = sid
	nl := int(binary.LittleEndian.Uint32(arg[6:]))
	off := 10 + nl + 8
	set := ""
	if nl >= 0 && off+4 <= len(arg) {
		n := int(binary.LittleEndian.Uint32(arg[off:]))
		if off+4+n <= len(arg) {
			set = pktGTIDSet(arg[off+4 : off+4+n])
		}
	}
	out := fmt.Sprintf("Binlog dump (GTID auto-position), server_id %d", sid)
	if set != "" {
		out += ", has " + set
		p.Query = "-- replication: COM_BINLOG_DUMP_GTID from " + set
	}
	return out
}

// pktGTIDSet decodes a binary GTID set: n_sids, then per sid its UUID and intervals
// (start, end exclusive).
func pktGTIDSet(b []byte) string {
	if len(b) < 8 {
		return ""
	}
	n := binary.LittleEndian.Uint64(b)
	b = b[8:]
	var sets []string
	for i := uint64(0); i < n && i < 64; i++ {
		if len(b) < 24 {
			break
		}
		uuid := pktUUID(b[:16])
		k := binary.LittleEndian.Uint64(b[16:])
		b = b[24:]
		var iv []string
		for j := uint64(0); j < k && len(b) >= 16; j++ {
			s, e := binary.LittleEndian.Uint64(b), binary.LittleEndian.Uint64(b[8:])
			b = b[16:]
			if e == s+1 {
				iv = append(iv, strconv.FormatUint(s, 10))
			} else {
				iv = append(iv, fmt.Sprintf("%d-%d", s, e-1))
			}
		}
		sets = append(sets, uuid+":"+strings.Join(iv, ":"))
	}
	return strings.Join(sets, ",")
}
