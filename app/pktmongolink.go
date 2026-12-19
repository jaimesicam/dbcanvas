package main

// pktmongolink.go — the MongoDB fields that tie one message to another.
//
// A sharded write is five or six messages on as many connections: the client's insert to
// mongos, mongos's insert to the shard primary, the primary's oplog batch to each
// secondary, each secondary's replSetUpdatePosition back, the primary's reply, mongos's
// reply. None of them shares a TCP connection with another, and on a mongos↔shard or
// replication connection that is older than the capture there is not even a request to
// pair a reply with. What ties them together is in the documents themselves:
//
//	lsid.id                     the client's session, copied by mongos to every shard request
//	$client.mongos.client       the client connection's ip:port, on every routed command —
//	                            the exact link from a shard request back to the client
//	$client.mongos.host         which mongos process (two on one host differ only by port)
//	comment                     copied by mongos when the client sets one
//	shardVersion.v              the placement version: the part that changes on a migration
//	operationTime / opTime      a write's optime = its oplog entry's ts
//	oplog entry ts, lsid, txn   on the oplog connection's exhaust batches
//	optimes[].durableOpTime     what a secondary has made durable: what w:majority waits on
//	sessionId                   a chunk migration's id ("rs1_rs2_<oid>") on every
//	                            _recvChunk*, _migrateClone, _transferMods between the shards
//	min / max (migratedChunk)   the chunk a moveRange, _configsvrMoveRange, _shardsvrMoveRange
//	                            and _configsvrCommitChunkMigration are about
//	$match {_id: ns}            the namespace a routing refresh (aggregate config.collections,
//	                            find config.cache.collections) reads after a StaleConfig
//
// The decoder puts these on the line a person reads (so "which mongos, for which client"
// is visible without a hex dump) and, unformatted, in pktPacket.keys for the chain's link
// rules (pktchain_mongo.go).

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

// pktSetKey records a link key on a packet. A frame holding several messages keeps
// every value, comma-joined.
func pktSetKey(p *pktPacket, k, v string) {
	if v == "" {
		return
	}
	if p.keys == nil {
		p.keys = map[string]string{}
	}
	if old := p.keys[k]; old != "" && old != v {
		for _, x := range strings.Split(old, ",") {
			if x == v {
				return
			}
		}
		p.keys[k] = old + "," + v
		return
	}
	p.keys[k] = v
}

// mongoOpTime is an oplog position: a BSON Timestamp's seconds and increment.
type mongoOpTime struct{ Secs, Inc uint32 }

func (o mongoOpTime) zero() bool { return o.Secs == 0 && o.Inc == 0 }

// Less orders two optimes.
func (o mongoOpTime) Less(b mongoOpTime) bool {
	return o.Secs < b.Secs || (o.Secs == b.Secs && o.Inc < b.Inc)
}

// String is how an optime is shown: MongoDB's own (seconds, increment).
func (o mongoOpTime) String() string { return fmt.Sprintf("(%d,%d)", o.Secs, o.Inc) }

// Key is the optime as a link key, "secs:inc".
func (o mongoOpTime) Key() string { return fmt.Sprintf("%d:%d", o.Secs, o.Inc) }

// mongoParseOpTimeKey reads a Key back.
func mongoParseOpTimeKey(s string) (mongoOpTime, bool) {
	a, b, ok := strings.Cut(s, ":")
	if !ok {
		return mongoOpTime{}, false
	}
	x, err1 := strconv.ParseUint(a, 10, 32)
	y, err2 := strconv.ParseUint(b, 10, 32)
	if err1 != nil || err2 != nil {
		return mongoOpTime{}, false
	}
	return mongoOpTime{uint32(x), uint32(y)}, true
}

// mongoTimestamp reads a BSON Timestamp element; an OpTime document {ts, t} is read
// through its ts.
func mongoTimestamp(e bsonElem) (mongoOpTime, bool) {
	switch e.Type {
	case bsonTimestmp:
		if len(e.Raw) >= 8 {
			return mongoOpTime{Inc: binary.LittleEndian.Uint32(e.Raw), Secs: binary.LittleEndian.Uint32(e.Raw[4:])}, true
		}
	case bsonDoc:
		if ts, ok := bsonGet(bsonSub(e), "ts"); ok {
			return mongoTimestamp(ts)
		}
	}
	return mongoOpTime{}, false
}

// mongoShortVersion renders a placement version Timestamp(major, minor) as v(major,minor).
func mongoShortVersion(e bsonElem) string {
	if o, ok := mongoTimestamp(e); ok {
		return fmt.Sprintf("(%d,%d)", o.Secs, o.Inc)
	}
	return bsonValue(e, 0)
}

// mongoShardVersion renders a shardVersion (or vReceived / vWanted): v, the placement
// version that a chunk migration bumps, first; then t, the collection's timestamp, and
// the epoch's tail. Only v differs between a stale request and the current routing table,
// so showing t alone (as this did before) made a stale request and its retry look the same.
func mongoShardVersion(e bsonElem) string {
	switch e.Type {
	case bsonDoc:
		sub := bsonSub(e)
		var parts []string
		if v, ok := bsonGet(sub, "v"); ok {
			parts = append(parts, "v"+mongoShortVersion(v))
		}
		if t, ok := bsonGet(sub, "t"); ok {
			parts = append(parts, "t"+mongoShortVersion(t))
		}
		if ep, ok := bsonGet(sub, "e"); ok && ep.Type == bsonObjectID && len(ep.Raw) >= 12 {
			parts = append(parts, "e …"+hex.EncodeToString(ep.Raw[9:12]))
		}
		if len(parts) > 0 {
			return strings.Join(parts, " ")
		}
	case bsonArray:
		// Before 5.0: [Timestamp version, ObjectId epoch].
		sub := bsonSub(e)
		if len(sub) > 0 {
			return "v" + mongoShortVersion(sub[0])
		}
	}
	return "present"
}

// mongoLsid is a session id's UUID as hex, "" when absent.
func mongoLsid(doc []bsonElem) string {
	e, ok := bsonPath(doc, "lsid", "id")
	if !ok || e.Type != bsonBinary || len(e.Raw) < 5 {
		return ""
	}
	n := int(int32(binary.LittleEndian.Uint32(e.Raw)))
	if n <= 0 || 5+n > len(e.Raw) {
		return ""
	}
	return hex.EncodeToString(e.Raw[5 : 5+n])
}

// mongoShortLsid is the first 8 hex digits, which is how a session is told apart on one line.
func mongoShortLsid(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// mongoWriteConcern renders a writeConcern document: "majority", "3", "1, j"; and
// whether the server filled it in (provenance implicitDefault / clientSupplied …).
func mongoWriteConcern(doc []bsonElem) (w string, implicit bool, ok bool) {
	e, has := bsonGet(doc, "writeConcern")
	if !has {
		return "", false, false
	}
	sub := bsonSub(e)
	if we, ok2 := bsonGet(sub, "w"); ok2 {
		if s := bsonStr(we); s != "" {
			w = s
		} else if n, ok3 := bsonInt(we); ok3 {
			w = strconv.FormatInt(n, 10)
		}
	}
	if j, ok2 := bsonGet(sub, "j"); ok2 {
		if v, _ := bsonInt(j); v != 0 {
			w += ", j"
		}
	}
	prov := bsonStr(mustGet(sub, "provenance"))
	return w, prov == "implicitDefault" || prov == "customDefault", true
}

// mongoRoutingNotes is what a command carries about where it came from: the session, the
// client's comment, and on a routed command the mongos and the client connection behind
// it. It also records them as link keys.
func mongoRoutingNotes(p *pktPacket, cmd string, doc []bsonElem) string {
	var notes []string
	if e, ok := bsonGet(doc, "shardVersion"); ok {
		notes = append(notes, "shardVersion "+mongoShardVersion(e))
	} else if e, ok := bsonGet(doc, "databaseVersion"); ok {
		if sub := bsonSub(e); len(sub) > 0 {
			if lm, ok2 := bsonGet(sub, "lastMod"); ok2 {
				if v, ok3 := bsonInt(lm); ok3 {
					notes = append(notes, fmt.Sprintf("databaseVersion %d", v))
				}
			}
		}
	}
	routed := false
	if mg, ok := bsonPath(doc, "$client", "mongos"); ok {
		sub := bsonSub(mg)
		host, client := bsonStr(mustGet(sub, "host")), bsonStr(mustGet(sub, "client"))
		if host != "" || client != "" {
			routed = true
			n := "via mongos " + host
			if client != "" {
				n += " for client " + client
			}
			notes = append(notes, strings.TrimSpace(n))
			pktSetKey(p, "mongos.client", client)
			pktSetKey(p, "mongos.host", host)
		}
	}
	lsid := mongoLsid(doc)
	pktSetKey(p, "lsid", lsid)
	txn := ""
	if e, ok := bsonGet(doc, "txnNumber"); ok {
		if v, ok2 := bsonInt(e); ok2 {
			txn = fmt.Sprintf(" txn %d", v)
			if st, ok3 := bsonGet(doc, "stmtIds"); ok3 {
				var ids []string
				for _, s := range bsonSub(st) {
					if n, ok4 := bsonInt(s); ok4 {
						ids = append(ids, strconv.FormatInt(n, 10))
					}
				}
				if len(ids) > 0 && len(ids) <= 4 {
					txn += " stmt " + strings.Join(ids, ",")
				}
			}
		}
	}
	// The session is shown where it links something: on a routed command (to the client's
	// command at mongos) and on a write (to its oplog entry). On every find of an idle shell
	// it would only be noise.
	if lsid != "" && (routed || txn != "") {
		notes = append(notes, "lsid "+mongoShortLsid(lsid)+txn)
	}
	if w, implicit, ok := mongoWriteConcern(doc); ok && w != "" && mongoIsWrite(cmd) {
		n := "w:" + w
		if implicit {
			n += " (implicit default)"
		}
		notes = append(notes, n)
		pktSetKey(p, "wc", w)
	}
	mongoMigrationKeys(p, cmd, doc)
	if e, ok := bsonGet(doc, "comment"); ok {
		c := bsonValue(e, 1)
		notes = append(notes, "comment "+pktEllipsis(c, 60))
		if s := bsonStr(e); s != "" {
			pktSetKey(p, "comment", s)
		}
	}
	if len(notes) == 0 {
		return ""
	}
	return " [" + strings.Join(notes, "; ") + "]"
}

// mongoIsWrite reports a command that writes documents, and so has a write concern and
// an oplog entry.
func mongoIsWrite(cmd string) bool {
	switch cmd {
	case "insert", "update", "delete", "findAndModify", "findandmodify", "bulkWrite":
		return true
	}
	return false
}

// mongoOplogBatch summarises a batch from local.oplog.rs: what each entry did, to which
// namespace, at which optime, for which session. The entries' optimes go into the keys,
// because an entry's ts is the write's operationTime on the primary's reply.
func mongoOplogBatch(p *pktPacket, batch []bsonElem) string {
	if len(batch) == 0 {
		return "no new entries"
	}
	var shown []string
	noops := 0
	for _, be := range batch {
		ent := bsonSub(be)
		op := bsonStr(mustGet(ent, "op"))
		ns := bsonStr(mustGet(ent, "ns"))
		ts, hasTS := mongoTimestamp(mustGet(ent, "ts"))
		if hasTS {
			pktSetKey(p, "oplog.ts", ts.Key())
		}
		lsid := mongoLsid(ent)
		pktSetKey(p, "lsid", lsid)
		if op == "n" {
			noops++
			continue
		}
		if len(shown) >= 3 {
			continue
		}
		s := op
		switch op {
		case "i":
			s = "insert"
		case "u":
			s = "update"
		case "d":
			s = "delete"
		case "c":
			s = "command"
		}
		if ns != "" {
			s += " " + ns
		}
		if hasTS {
			s += " ts" + ts.String()
		}
		if lsid != "" {
			s += " lsid " + mongoShortLsid(lsid)
		}
		if v, ok := bsonInt(mustGet(ent, "txnNumber")); ok {
			s += fmt.Sprintf(" txn %d", v)
		}
		if v, ok := bsonGet(ent, "stmtId"); ok {
			if n, ok2 := bsonInt(v); ok2 {
				s += fmt.Sprintf(" stmt %d", n)
			}
		}
		shown = append(shown, s)
	}
	out := fmt.Sprintf("%d entr%s", len(batch), map[bool]string{true: "y", false: "ies"}[len(batch) == 1])
	if len(shown) > 0 {
		out += ": " + strings.Join(shown, ", ")
		if real := len(batch) - noops; real > len(shown) {
			out += fmt.Sprintf(", +%d more", real-len(shown))
		}
	}
	if noops > 0 {
		out += fmt.Sprintf(" (%d no-op)", noops)
	}
	return out
}

// mongoReplPositions renders a replSetUpdatePosition's optimes per member: W(ritten),
// A(pplied), D(urable), collapsed when equal. These are the facts write concern waits on;
// folding them into "{…8 fields}" hid the one thing the message is for. Each member's
// durable optime also goes into the keys as rp.d.<memberId>, its applied as rp.a.<memberId>.
func mongoReplPositions(p *pktPacket, doc []bsonElem) string {
	e, ok := bsonGet(doc, "optimes")
	if !ok {
		return ""
	}
	var parts []string
	n := 0
	for _, me := range bsonSub(e) {
		sub := bsonSub(me)
		id, hasID := bsonInt(mustGet(sub, "memberId"))
		if !hasID {
			continue
		}
		n++
		w, _ := mongoTimestamp(mustGet(sub, "writtenOpTime"))
		a, _ := mongoTimestamp(mustGet(sub, "appliedOpTime"))
		d, _ := mongoTimestamp(mustGet(sub, "durableOpTime"))
		pktSetKey(p, fmt.Sprintf("rp.d.%d", id), d.Key())
		pktSetKey(p, fmt.Sprintf("rp.a.%d", id), a.Key())
		pktSetKey(p, fmt.Sprintf("rp.w.%d", id), w.Key())
		var s string
		switch {
		case w == a && a == d:
			s = "W/A/D " + d.String()
		case w == a:
			s = "W/A " + a.String() + " D " + d.String()
		case a == d:
			s = "W " + w.String() + " A/D " + d.String()
		default:
			s = "W " + w.String() + " A " + a.String() + " D " + d.String()
		}
		parts = append(parts, fmt.Sprintf("m%d %s", id, s))
	}
	pktSetKey(p, "rp.members", strconv.Itoa(n))
	return strings.Join(parts, "; ")
}

// mongoSASLPayload is a SASL command's binary payload.
func mongoSASLPayload(doc []bsonElem) []byte {
	e, ok := bsonGet(doc, "payload")
	if !ok {
		return nil
	}
	switch e.Type {
	case bsonBinary:
		if len(e.Raw) >= 5 {
			n := int(int32(binary.LittleEndian.Uint32(e.Raw)))
			if n >= 0 && 5+n <= len(e.Raw) {
				return e.Raw[5 : 5+n]
			}
		}
	case bsonString:
		// Some drivers send the payload base64 in a string.
		if b, err := base64.StdEncoding.DecodeString(bsonStr(e)); err == nil {
			return b
		}
	}
	return nil
}

// mongoGSSAPIService reads the service principal out of a GSSAPI initial token: the
// GSS-API wrapper [APPLICATION 0] { mech OID, 0x0100, AP-REQ }, and in the AP-REQ the
// ticket's sname. The ticket is the KDC's TGS-REP to the same client, so the name is what
// ties this saslStart to the client's earlier TGS-REQ — mongod never talks to the KDC.
func mongoGSSAPIService(b []byte) string {
	tag, body, _, ok := berNext(b)
	if !ok || tag != 0x60 {
		return ""
	}
	t, _, rest, ok := berNext(body) // the mechanism OID
	if !ok || t != 0x06 || len(rest) < 2 {
		return ""
	}
	if rest[0] != 0x01 || rest[1] != 0x00 { // TOK_ID AP-REQ
		return ""
	}
	tag, ap, _, ok := berNext(rest[2:])
	if !ok || tag != 0x6e {
		return ""
	}
	st, seq, _, ok := berNext(ap)
	if !ok || st != 0x30 {
		return ""
	}
	f := krbFields(seq)
	v, ok := f[3]
	if !ok {
		return ""
	}
	_, tk := krbInner(v)
	_, tseq, _, ok := berNext(tk)
	if !ok {
		return ""
	}
	tf := krbFields(tseq)
	sn := krbPrincipal(tf, 2)
	if sn == "" {
		return ""
	}
	if realm := krbStrField(tf, 1); realm != "" {
		sn += "@" + realm
	}
	return sn
}

// mongoGSSAPIUser reads the authorization identity a client puts in its last GSSAPI
// step: an RFC 4121 wrap token (0x05 0x04, 16-byte header) without confidentiality,
// whose plaintext is the 4-byte security-layer word and then the principal, e.g.
// kuser01@EXAMPLE.NET. In such a token EC is the length of the trailing checksum and RRC
// how far the data after the header was rotated right; both are undone first, or the
// checksum's bytes read as part of the name.
func mongoGSSAPIUser(b []byte) string {
	if len(b) < 16+4+3 || b[0] != 0x05 || b[1] != 0x04 {
		return ""
	}
	if b[2]&0x02 != 0 { // Sealed: encrypted
		return ""
	}
	ec := int(binary.BigEndian.Uint16(b[4:]))
	rrc := int(binary.BigEndian.Uint16(b[6:]))
	data := append([]byte(nil), b[16:]...)
	if rrc > 0 && len(data) > 0 {
		r := rrc % len(data)
		data = append(data[r:], data[:r]...)
	}
	if ec > len(data)-4 {
		return ""
	}
	name := data[4 : len(data)-ec]
	for _, c := range name {
		if c <= 0x20 || c >= 0x7f {
			return ""
		}
	}
	s := string(name)
	if !strings.Contains(s, "@") || len(s) < 3 {
		return ""
	}
	return s
}

// mongoMigrationCommands are the commands of a chunk migration, in the order they run.
var mongoMigrationCommands = map[string]bool{
	"moveRange": true, "moveChunk": true, "_configsvrMoveRange": true, "_shardsvrMoveRange": true,
	"_recvChunkStart": true, "_recvChunkStatus": true, "_migrateClone": true, "_transferMods": true,
	"_getNextSessionMods": true, "_recvChunkCommit": true, "_configsvrCommitChunkMigration": true,
	"_recvChunkReleaseCritSec": true, "_recvChunkAbort": true,
}

// mongoMigrationKeys records what ties a chunk migration's commands together, and the
// namespace a routing refresh reads:
//
//	mig.session  sessionId, on the commands between donor and recipient
//	mig.range    the chunk's bounds, on the commands that name it (min/max, or
//	             migratedChunk.min/max on the config server's commit)
//	mig.from / mig.to  the shards, where the command names them
//	refresh.ns   the collection whose routing a config.collections aggregate or a
//	             config.cache.collections find reads
func mongoMigrationKeys(p *pktPacket, cmd string, doc []bsonElem) {
	if mongoMigrationCommands[cmd] {
		if s := bsonStr(mustGet(doc, "sessionId")); s != "" {
			pktSetKey(p, "mig.session", s)
		}
		lo, okLo := bsonGet(doc, "min")
		hi, okHi := bsonGet(doc, "max")
		if mc, ok := bsonGet(doc, "migratedChunk"); ok {
			sub := bsonSub(mc)
			lo, okLo = bsonGet(sub, "min")
			hi, okHi = bsonGet(sub, "max")
		}
		if okLo && okHi {
			pktSetKey(p, "mig.range", strings.ReplaceAll(bsonValue(lo, 3)+".."+bsonValue(hi, 3), ",", ";"))
		}
		for k, f := range map[string]string{"mig.from": "fromShard", "mig.to": "toShard"} {
			if s := bsonStr(mustGet(doc, f)); s != "" {
				pktSetKey(p, k, s)
			}
		}
	}
	db := bsonStr(mustGet(doc, "$db"))
	coll := bsonStr(doc[0])
	var id string
	switch {
	case db == "config" && coll == "collections" && cmd == "aggregate":
		if pl, ok := bsonGet(doc, "pipeline"); ok {
			if st := bsonSub(pl); len(st) > 0 {
				if mt, ok := bsonGet(bsonSub(st[0]), "$match"); ok {
					id = bsonStr(mustGet(bsonSub(mt), "_id"))
				}
			}
		}
	case db == "config" && coll == "cache.collections" && cmd == "find":
		if f, ok := bsonGet(doc, "filter"); ok {
			id = bsonStr(mustGet(bsonSub(f), "_id"))
		}
	}
	pktSetKey(p, "refresh.ns", id)
}
