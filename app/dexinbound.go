package main

// Database Explorer: statements that open in it from the other tools.
//
// The pages send a statement over by themselves (web/src/lib/dbxOpen.js). What they cannot know is
// kept here: a captured packet's statement as it was sent, with the values of a prepared one (the
// packet list shows it on one line and shortened), and the card a Query Runner session belongs to.

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/bson"
)

const (
	dexInTextMax  = 64 << 10
	dexInValueMax = 4 << 10
)

// dexInStmt is a statement as one packet carried it. The decoders fill it in.
type dexInStmt struct {
	engine, db, text string
	cut              bool
	params           []dexInParam
	oids             []uint32 // PostgreSQL: the parameter types the client declared
	n                int      // MySQL: how many parameters it takes
	types            []uint16 // MySQL: their types, sent with the first execution only
	cmds             []string // Valkey: a pipeline's commands
	doc              []byte   // MongoDB: the command document
	seqs             []dexInSeq
}

// dexInSeq is one of OP_MSG's document sequences: the documents of an insert travel beside it.
type dexInSeq struct {
	name string
	docs []byte
}

// dexInParam is one bound value. A nil Value with no Type is one that could not be read.
type dexInParam struct {
	Value *string `json:"value"`
	Type  string  `json:"type,omitempty"` // number | text | null
}

// dexInView is what the packet's detail carries of it. MongoDB's Text is the command as extended
// JSON, which the page writes as shell text.
type dexInView struct {
	Engine   string       `json:"engine"`
	Text     string       `json:"text"`
	Database string       `json:"database,omitempty"`
	Params   []dexInParam `json:"params,omitempty"`
	Cut      bool         `json:"cut,omitempty"`
	Masked   bool         `json:"masked,omitempty"`
	Binary   bool         `json:"binary,omitempty"` // it holds bytes that are not text
}

func dexInSQL(engine, db string, sql []byte) *dexInStmt {
	s := &dexInStmt{engine: engine, db: db, cut: len(sql) > dexInTextMax}
	s.text = strings.TrimSpace(strings.TrimRight(string(sql[:min(len(sql), dexInTextMax)]), "\x00"))
	return s
}

// dexInPacket is a packet's statement, nil when it has none that could be run.
func dexInPacket(p *pktPacket) *dexInView {
	s := p.stmt
	if s == nil {
		return nil
	}
	v := &dexInView{Engine: s.engine, Database: s.db, Text: s.text, Params: s.params, Cut: s.cut}
	if s.engine == dexMongoDB {
		if v.Text, v.Database = s.command(); v.Text == "" {
			return nil
		}
	}
	if s.engine == dexValkey { // each command on its own: AUTH is known by its place in the line
		lines := make([]string, len(s.cmds))
		for i, c := range s.cmds {
			lines[i] = dexMaskText(dexValkey, c)
			v.Masked = v.Masked || lines[i] != c
		}
		v.Text = strings.Join(lines, "\n")
	}
	if v.Text == "" {
		return nil
	}
	if !utf8.ValidString(v.Text) {
		v.Binary, v.Text = !v.Cut, strings.ToValidUTF8(v.Text, "\uFFFD")
	}
	if s.engine != dexValkey {
		shown := dexMaskText(s.engine, v.Text)
		v.Masked, v.Text = shown != v.Text, shown
	}
	return v
}

// keep copies what it points at out of the stream's buffer, unless it is too large to be of use.
func (s *dexInStmt) keep() bool {
	n := len(s.doc)
	for _, q := range s.seqs {
		n += len(q.docs)
	}
	if len(s.doc) == 0 || n > dexInTextMax {
		return false
	}
	s.doc = append([]byte(nil), s.doc...)
	for i := range s.seqs {
		s.seqs[i].docs = append([]byte(nil), s.seqs[i].docs...)
	}
	return true
}

// dexInMongoOwn is what a driver or a member adds to a command; dexInMongoSkip the commands nobody
// runs by hand: logins, and those that name a cursor of their own connection.
var (
	dexInMongoOwn = map[string]bool{"$db": true, "lsid": true, "$clusterTime": true, "$configTime": true, "$topologyTime": true,
		"txnNumber": true, "autocommit": true, "startTransaction": true, "$readPreference": true, "$audit": true, "$client": true, "$replData": true,
		"$oplogQueryData": true, "$gleStats": true, "$configServerState": true, "apiVersion": true, "apiStrict": true, "apiDeprecationErrors": true,
		"shardVersion": true, "databaseVersion": true, "mayBypassWriteBlocking": true, "maxTimeMSOpOnly": true, "clientOperationKey": true}
	dexInMongoSkip = map[string]bool{"saslStart": true, "saslContinue": true, "authenticate": true, "getMore": true, "killCursors": true,
		"abortTransaction": true, "commitTransaction": true, "endSessions": true, "hello": true, "isMaster": true, "ismaster": true}
)

// command is the MongoDB command as extended JSON, its document sequences back in their places, and
// its database.
func (s *dexInStmt) command() (text, db string) {
	var all, d bson.D
	if bson.Unmarshal(s.doc, &all) != nil || len(all) == 0 || dexInMongoSkip[all[0].Key] || strings.HasPrefix(all[0].Key, "replSet") {
		return "", ""
	}
	for _, e := range all {
		if e.Key == "$db" {
			db, _ = e.Value.(string)
		}
		if !dexInMongoOwn[e.Key] {
			d = append(d, e)
		}
	}
	for _, q := range s.seqs {
		list := bson.A{}
		for b := q.docs; len(b) >= 5; {
			n := int(int32(binary.LittleEndian.Uint32(b)))
			var one bson.D
			if n < 5 || n > len(b) || bson.Unmarshal(b[:n], &one) != nil {
				break
			}
			list, b = append(list, one), b[n:]
		}
		d = append(d, bson.E{Key: q.name, Value: list})
	}
	out, err := bson.MarshalExtJSON(d, true, false)
	if err != nil {
		return "", ""
	}
	return string(out), db
}

// dexInValkey is a command as the console takes it.
func dexInValkey(prev *dexInStmt, args []string) *dexInStmt {
	var b strings.Builder
	for i, a := range args {
		if i > 0 {
			b.WriteByte(' ')
		}
		if a == "" || strings.ContainsAny(a, " \t\r\n\"'\\#") {
			b.WriteString(`"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(a) + `"`)
		} else {
			b.WriteString(a)
		}
		if b.Len() > dexInTextMax {
			break
		}
	}
	s := &dexInStmt{engine: dexValkey}
	size := b.Len()
	if prev != nil && prev.engine == dexValkey { // a pipeline: one command a line
		s.cmds = prev.cmds
		for _, c := range s.cmds {
			size += len(c)
		}
		if prev.cut || size > dexInTextMax {
			prev.cut = true
			return prev
		}
	}
	line := b.String()
	if len(line) > dexInTextMax {
		line, s.cut = line[:dexInTextMax], true
	}
	s.cmds = append(s.cmds, line)
	return s
}

func dexInText(b []byte) dexInParam {
	if len(b) > dexInValueMax || !utf8.Valid(b) {
		return dexInParam{}
	}
	v := string(b)
	return dexInParam{Value: &v, Type: "text"}
}

func dexInNumber(v string) dexInParam { return dexInParam{Value: &v, Type: "number"} }

// dexInExecute is a COM_STMT_EXECUTE: the prepared text with the values it was run with. Without
// them when the block does not read as expected: a wrong value is worse than none.
func dexInExecute(st *dexInStmt, arg []byte, attrs bool) *dexInStmt {
	out := &dexInStmt{engine: st.engine, db: st.db, text: st.text, cut: st.cut}
	if len(arg) < 9 {
		return out
	}
	n, b := st.n, arg[9:]
	if attrs && arg[4]&8 != 0 { // query attributes are counted with the parameters, after them
		v, w, ok := pktLenEncInt(b)
		if !ok || int(v) < n || v > 65535 {
			return out
		}
		n, b = int(v), b[w:]
	}
	nb := (n + 7) / 8
	if n == 0 || len(b) < nb+1 {
		return out
	}
	nulls, bound := b[:nb], b[nb]
	b = b[nb+1:]
	if bound == 1 {
		types := make([]uint16, n)
		for i := range types {
			if len(b) < 2 {
				return out
			}
			types[i], b = binary.LittleEndian.Uint16(b), b[2:]
			if attrs {
				l, w, ok := pktLenEncInt(b)
				if !ok || l > uint64(len(b)-w) {
					return out
				}
				b = b[w+int(l):]
			}
		}
		st.types = types
	}
	if len(st.types) < st.n {
		return out
	}
	var ps []dexInParam
	for i := 0; i < st.n; i++ {
		if nulls[i/8]&(1<<(i%8)) != 0 {
			ps = append(ps, dexInParam{Type: "null"})
			continue
		}
		p, w, ok := dexInMySQLValue(st.types[i], b)
		if !ok {
			return out
		}
		ps, b = append(ps, p), b[w:]
	}
	out.params = ps
	return out
}

func dexInMySQLValue(typ uint16, b []byte) (p dexInParam, width int, ok bool) {
	unsigned := typ&0x8000 != 0
	size := map[byte]int{0x01: 1, 0x02: 2, 0x0d: 2, 0x03: 4, 0x09: 4, 0x08: 8, 0x04: 4, 0x05: 8}[byte(typ)]
	if len(b) < size {
		return p, 0, false
	}
	switch byte(typ) {
	case 0x01, 0x02, 0x0d, 0x03, 0x09, 0x08:
		var u uint64
		for i := size - 1; i >= 0; i-- {
			u = u<<8 | uint64(b[i])
		}
		if unsigned {
			return dexInNumber(strconv.FormatUint(u, 10)), size, true
		}
		shift := 64 - 8*size
		return dexInNumber(strconv.FormatInt(int64(u<<shift)>>shift, 10)), size, true
	case 0x04:
		f := math.Float32frombits(binary.LittleEndian.Uint32(b))
		return dexInNumber(strconv.FormatFloat(float64(f), 'g', -1, 32)), size, true
	case 0x05:
		return dexInNumber(strconv.FormatFloat(math.Float64frombits(binary.LittleEndian.Uint64(b)), 'g', -1, 64)), size, true
	case 0x06:
		return dexInParam{Type: "null"}, 0, true
	case 0x07, 0x0a, 0x0b, 0x0c: // timestamp, date, time, datetime: a length, then the parts sent
		if len(b) < 1 || len(b) < 1+int(b[0]) {
			return p, 0, false
		}
		d := append(append([]byte{}, b[1:1+int(b[0])]...), make([]byte, 12)...)
		n := int(b[0])
		var v string
		if byte(typ) == 0x0b {
			sign := ""
			if d[0] == 1 {
				sign = "-"
			}
			v = fmt.Sprintf("%s%02d:%02d:%02d", sign, int(binary.LittleEndian.Uint32(d[1:]))*24+int(d[5]), d[6], d[7])
			if n > 8 {
				v += fmt.Sprintf(".%06d", binary.LittleEndian.Uint32(d[8:]))
			}
		} else {
			v = fmt.Sprintf("%04d-%02d-%02d", binary.LittleEndian.Uint16(d), d[2], d[3])
			if byte(typ) != 0x0a {
				v += fmt.Sprintf(" %02d:%02d:%02d", d[4], d[5], d[6])
			}
			if n > 7 {
				v += fmt.Sprintf(".%06d", binary.LittleEndian.Uint32(d[7:]))
			}
		}
		return dexInParam{Value: &v, Type: "text"}, 1 + n, true
	}
	l, w, ok := pktLenEncInt(b)
	if !ok || l > uint64(len(b)-w) {
		return p, 0, false
	}
	return dexInText(b[w : w+int(l)]), w + int(l), true
}

// dexInParse is a PostgreSQL Parse: the text, then the types its client declared.
func dexInParse(db string, body []byte) *dexInStmt {
	sql, rest := body, []byte(nil)
	if i := bytesIndexZero(body); i >= 0 {
		sql, rest = body[:i], body[i+1:]
	}
	s := dexInSQL(dexPostgres, db, sql)
	if len(rest) >= 2 {
		n := int(binary.BigEndian.Uint16(rest))
		for rest = rest[2:]; n > 0 && len(rest) >= 4; n-- {
			s.oids, rest = append(s.oids, binary.BigEndian.Uint32(rest)), rest[4:]
		}
	}
	return s
}

// dexInBind is the statement with a Bind's values. One sent in binary is read only when its type was
// declared: four bytes are an int or a float or four letters.
func dexInBind(st *dexInStmt, b []byte) *dexInStmt {
	out := &dexInStmt{engine: st.engine, db: st.db, text: st.text, cut: st.cut}
	if len(b) < 2 {
		return out
	}
	nf := int(binary.BigEndian.Uint16(b))
	if b = b[2:]; len(b) < nf*2+2 {
		return out
	}
	formats := b[:nf*2]
	b = b[nf*2:]
	n := int(binary.BigEndian.Uint16(b))
	b = b[2:]
	var ps []dexInParam
	for i := 0; i < n; i++ {
		if len(b) < 4 {
			return out
		}
		l := int(int32(binary.BigEndian.Uint32(b)))
		if b = b[4:]; l < 0 {
			ps = append(ps, dexInParam{Type: "null"})
			continue
		}
		if l > len(b) {
			return out
		}
		v := b[:l]
		b = b[l:]
		bin := false
		if nf == 1 {
			bin = formats[1] == 1
		} else if i < nf {
			bin = formats[i*2+1] == 1
		}
		oid := uint32(0)
		if i < len(st.oids) {
			oid = st.oids[i]
		}
		ps = append(ps, dexInPGValue(v, bin, oid))
	}
	out.params = ps
	return out
}

func dexInPGValue(v []byte, bin bool, oid uint32) dexInParam {
	if !bin || oid == 25 || oid == 1043 || oid == 1042 || oid == 19 {
		return dexInText(v)
	}
	switch {
	case oid == 16 && len(v) == 1:
		return dexInText([]byte(strconv.FormatBool(v[0] != 0)))
	case oid == 21 && len(v) == 2:
		return dexInNumber(strconv.Itoa(int(int16(binary.BigEndian.Uint16(v)))))
	case oid == 23 && len(v) == 4:
		return dexInNumber(strconv.Itoa(int(int32(binary.BigEndian.Uint32(v)))))
	case oid == 20 && len(v) == 8:
		return dexInNumber(strconv.FormatInt(int64(binary.BigEndian.Uint64(v)), 10))
	case oid == 701 && len(v) == 8:
		return dexInNumber(strconv.FormatFloat(math.Float64frombits(binary.BigEndian.Uint64(v)), 'g', -1, 64))
	case oid == 2950 && len(v) == 16:
		h := hex.EncodeToString(v)
		return dexInText([]byte(h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]))
	}
	return dexInParam{}
}

// dexInCard is a run's scenario and the card's name, from the token its statements carry
// (<run>-<card>). Runs that are no longer in memory have ended, and so have their sessions.
func dexInCard(token string) (run, card string) {
	qrRuns.Lock()
	defer qrRuns.Unlock()
	for id, r := range qrRuns.m {
		rest, ok := strings.CutPrefix(token, id+"-")
		if !ok {
			continue
		}
		for _, c := range r.cards {
			if c.spec.ID == rest {
				return r.scenario, c.label
			}
		}
	}
	return "", ""
}

// dexInOwners names the DBCanvas tool behind each session of a node's Activity, as the Explorer's
// own page does.
func dexInOwners(s *actSnapshot) {
	for _, x := range s.Sessions {
		if x.Owner != nil {
			continue
		}
		x.Owner = dexOwnerOf(x.Statement)
		for i := len(x.History) - 1; x.Owner == nil && i >= 0; i-- {
			x.Owner = dexOwnerOf(x.History[i])
		}
	}
}

// dexInCoreNode is the id of the node a core on a hidden analysis client was taken from.
func dexInCoreNode(stackID int64, nid, core string) string {
	for _, c := range coreHelpers.collected() {
		if c.StackID == stackID && c.Core == core && coreHelperNodeID(coreHelperKeyOf(c)) == nid {
			return c.SourceNode
		}
	}
	return ""
}

// dexInCite is a log record as an investigation cites it: its message, and what follows it where
// that holds a statement (PostgreSQL's STATEMENT and deadlock lines, InnoDB's transactions).
func dexInCite(e lsEvent) string {
	out := truncate(e.Message, 300)
	for _, s := range []string{"STATEMENT:", "Process ", "MySQL thread id "} {
		if strings.Contains(e.Detail, s) {
			return out + "\n" + truncate(e.Detail, 4000)
		}
	}
	return out
}
