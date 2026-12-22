package main

import (
	"encoding/binary"
	"os"
	"strings"
	"testing"
	"time"
)

func dexInTestStmts(d *pktDecoded) []*dexInView {
	var out []*dexInView
	for i := range d.Packets {
		if v := dexInPacket(&d.Packets[i]); v != nil && d.Packets[i].Dir == "c2s" {
			out = append(out, v)
		}
	}
	return out
}

func dexInTestValues(v *dexInView) string {
	var out []string
	for _, p := range v.Params {
		switch {
		case p.Value != nil:
			out = append(out, p.Type+" "+*p.Value)
		case p.Type != "":
			out = append(out, p.Type)
		default:
			out = append(out, "unread")
		}
	}
	return strings.Join(out, ", ")
}

// The lab's captures: each engine's statements as their clients sent them, and no login.
func TestDexInLabCaptures(t *testing.T) {
	vk, err := os.ReadFile("testdata/packets-lab/valkey/s1-redirect-intranet.cap")
	if err != nil {
		t.Skip(err)
	}
	vd, err := pktDecode(vk, pktDecodeOpts{Engine: pktEngineValkey, ServerPort: 6379})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		d          *pktDecoded
		text, base string
	}{
		{pgLabDecode(t, "s1-pg-01.cap"), "select pg_backend_pid(), current_user", "postgres"},
		{mysqlLabDecode(t, "1-proxysql-proxysql-01.cap", mysqlLabKnown()), "SELECT 'A1', v FROM lab.t WHERE id=3", ""},
		{mongoLabDecode(t, "s1-sharded-psm-01.cap"), `{"update":"orders","updates":[{"q":{"cust":{"$numberInt":"777"}},"u":{"$set":{"status":"paid"}}}],"comment":"s1-update"}`, "s1"},
		{vd, "SET b v2-b", ""},
	} {
		found := false
		for _, v := range dexInTestStmts(c.d) {
			if v.Text == c.text {
				found = true
				if c.base != "" && c.base != "s1" && v.Database != c.base {
					t.Errorf("%s: database %q", c.text, v.Database)
				}
				if c.base == "s1" && v.Database == "" {
					t.Errorf("%s: no database", c.text)
				}
			}
			if strings.Contains(v.Text, "sasl") || strings.Contains(v.Text, "lsid") {
				t.Errorf("a login or a driver's own field is offered: %s", v.Text)
			}
		}
		if !found {
			t.Errorf("not offered: %s", c.text)
		}
	}
}

func TestDexInMySQLPrepared(t *testing.T) {
	b := newPcap(pktLinkEther)
	b.frame(0, c2s(1, 0, tcpSYN, nil))
	b.frame(time.Millisecond, s2c(1, 2, tcpSYN|tcpACK, nil))
	b.frame(2*time.Millisecond, s2c(2, 2, tcpACK|tcpPSH, greeting("8.0.46")))
	resp := append(make([]byte, 32), []byte("app\x00")...)
	binary.LittleEndian.PutUint32(resp, 0x000a8285)
	at := uint32(2)
	back := uint32(100)
	ms := 3
	send := func(p []byte) {
		b.frame(time.Duration(ms)*time.Millisecond, c2s(at, back, tcpACK|tcpPSH, p))
		at += uint32(len(p))
		ms++
	}
	answer := func(p []byte) {
		b.frame(time.Duration(ms)*time.Millisecond, s2c(back, at, tcpACK|tcpPSH, p))
		back += uint32(len(p))
		ms++
	}
	send(mysqlPkt(1, resp))
	answer(okPacket(2, 0, 0))
	sql := "INSERT INTO t\n  -- the order\n  (a, b, c, d) VALUES (?, ?, ?, ?)"
	send(mysqlPkt(0, append([]byte{comStmtPrepare}, sql...)))
	ok := mysqlPkt(1, []byte{0, 97, 0, 0, 0, 0, 0, 4, 0, 0, 0, 0})
	for i := byte(2); i < 6; i++ {
		ok = append(ok, mysqlPkt(i, []byte{3, 'd', 'e', 'f'})...)
	}
	answer(ok)
	exec := []byte{comStmtExecute, 97, 0, 0, 0, 0, 1, 0, 0, 0,
		0x04, 1, // the third is NULL; types follow
		0x03, 0x00, 0xfd, 0x00, 0x08, 0x00, 0x0c, 0x00,
		0xfe, 0xff, 0xff, 0xff, // -2
		4, 'i', 't', '\'', 's',
		7, 0xea, 0x07, 12, 23, 9, 5, 1} // 2026-12-23 09:05:01
	send(mysqlPkt(0, exec))
	answer(okPacket(1, 1, 0))
	// The second run sends no types: the first one's hold.
	again := append([]byte{comStmtExecute, 97, 0, 0, 0, 0, 1, 0, 0, 0, 0x0e, 0}, 5, 0, 0, 0)
	send(mysqlPkt(0, again))

	var got []string
	for _, v := range dexInTestStmts(decodeCap(t, b)) {
		if len(v.Params) > 0 {
			if v.Text != sql {
				t.Errorf("text %q", v.Text)
			}
			got = append(got, dexInTestValues(v))
		}
	}
	want := []string{"number -2, text it's, null, text 2026-12-23 09:05:01", "number 5, null, null, null"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got %q", got)
	}
}

func TestDexInPostgresBind(t *testing.T) {
	st := dexInParse("shop", append([]byte("SELECT * FROM o WHERE id = $1 AND s = $2 AND n = $3 AND x = $4\x00"), 0, 2, 0, 0, 0, 23, 0, 0, 0, 0))
	if len(st.oids) != 2 || st.db != "shop" {
		t.Fatalf("%+v", st)
	}
	bind := []byte{0, 4, 0, 1, 0, 0, 0, 0, 0, 1, 0, 4}
	bind = append(bind, 0, 0, 0, 4, 0, 0, 0, 42, 0, 0, 0, 4, 'p', 'a', 'i', 'd', 0xff, 0xff, 0xff, 0xff, 0, 0, 0, 2, 0, 1)
	v := dexInPacket(&pktPacket{stmt: dexInBind(st, bind)})
	if got := dexInTestValues(v); got != "number 42, text paid, null, unread" {
		t.Errorf("values %q", got)
	}
	if v := dexInPacket(&pktPacket{stmt: dexInBind(st, bind[:14])}); len(v.Params) != 0 || v.Text == "" {
		t.Errorf("a Bind cut short gives values: %+v", v)
	}
}

func TestDexInMongoAndValkey(t *testing.T) {
	b := newPcap(pktLinkEther)
	b.frame(0, mgC2S(1, 0, tcpSYN, nil))
	b.frame(time.Millisecond, mgS2C(1, 2, tcpSYN|tcpACK, nil))
	b.frame(2*time.Millisecond, mgC2S(2, 2, tcpACK|tcpPSH, mongoMsg(1, 0,
		bdoc(bStr("insert", "orders"), bBool("ordered", true), bInt64("txnNumber", 4), bStr("$db", "shop")), "documents", bdoc(bInt32("a", 1)), bdoc(bStr("password", "s3cret")))))
	l := dexInTestStmts(decodeMongo(t, b))
	if len(l) != 1 || l[0].Database != "shop" || !l[0].Masked || strings.Contains(l[0].Text, "s3cret") ||
		!strings.HasPrefix(l[0].Text, `{"insert":"orders","ordered":true,"documents":[{"a":{"$numberInt":"1"}},`) {
		t.Fatalf("%+v", l)
	}

	s := dexInValkey(nil, []string{"SET", "a b", `q"\`})
	s = dexInValkey(s, []string{"AUTH", "app", "s3cret"})
	v := dexInPacket(&pktPacket{stmt: s})
	line := strings.Split(v.Text, "\n")
	if args, err := dexSplitCommand(line[0]); err != nil || len(args) != 3 || args[1] != "a b" || args[2] != `q"\` {
		t.Errorf("%q reads back as %q %v", line[0], args, err)
	}
	if !v.Masked || strings.Contains(v.Text, "s3cret") {
		t.Errorf("a password is shown: %q", v.Text)
	}
}

// A Query Runner session is named by its card, whatever its id holds.
func TestDexInCard(t *testing.T) {
	run := &qrRun{id: "dexin-1", scenario: "hot row", phase: "finished", cards: []*qrCard{{label: "holder", spec: qrCardSpec{ID: "c-2"}}}}
	qrRegister(run)
	o := dexOwnerOf("/* " + qrMarker + "-dexin-1-c-2 */ UPDATE t SET a = 1")
	if o == nil || o.Card != "holder" || o.Run != "hot row" {
		t.Fatalf("%+v", o)
	}
	if o := dexOwnerOf("/* " + qrMarker + "-gone-c1 */ SELECT 1"); o == nil || o.Card != "" || o.Tool != "queryrun" {
		t.Fatalf("a run that is not here: %+v", o)
	}
}

// The run log keeps whole statements, within its bound: the oldest give up the rest first.
func TestDexInRunLogText(t *testing.T) {
	r := newQRRecorder(time.Now(), 1)
	long := "SELECT '" + strings.Repeat("x", 9000) + "'"
	for i := 0; i < 700; i++ {
		out := "ok"
		if i == 0 {
			out = "error"
		}
		r.stmt(qrStmtLog{Session: 1, Iteration: int64(i), SQL: qrClip(long, 300), Full: qrWhole(long), Outcome: out, Start: int64(i)})
	}
	l := r.statements(0, 0, "")
	total := 0
	for _, s := range append(append([]qrStmtLog{}, r.recent...), r.notable...) {
		total += len(s.Full)
	}
	if total != r.text || total > qrLogText {
		t.Errorf("counted %d, holds %d", r.text, total)
	}
	if l[len(l)-1].Full != long || l[1].Full != "" || l[0].Full != long || !strings.HasSuffix(l[1].SQL, "…") {
		t.Errorf("last %d, second %d, the one that failed %d bytes", len(l[len(l)-1].Full), len(l[1].Full), len(l[0].Full))
	}
	if qrWhole("SELECT 1") != "" {
		t.Error("a short statement is kept twice")
	}
}

// What the page writes for a MongoDB command (web/src/lib/dbxOpen.js; the same texts are checked in
// web/smoke/dbx-inbound.jsx) is shell text the Explorer reads.
func TestDexInShellText(t *testing.T) {
	for _, s := range []string{
		`db.orders.find({ cust: 42, _id: ObjectId("65a1b2c3d4e5f60718293a4b") }).sort({ at: -1 }).limit(5)`,
		`db.getCollection("my-orders").find({ n: NumberLong("1234567890123456789") })`,
		`db.o.aggregate([{ $match: { a: 1 } }])`,
		`db.runCommand({ update: "o", updates: [{ q: { a: 1 }, u: { $set: { b: 2 } }, multi: true, upsert: false }] })`,
		`db.o.find({ at: ISODate("1970-01-01T00:00:00.000Z"), b: { "$binary": { base64: "fj7k", subType: "00" } } })`,
	} {
		l, err := dexShParse(s)
		if err != nil || len(l) != 1 {
			t.Errorf("%s: %v", s, err)
			continue
		}
		if _, e := dexShCommand(l[0], 100); e != nil {
			t.Errorf("%s: %v", s, e)
		}
	}
}

// An error met in a run points to the run's evidence, not to samples of this session.
func TestDexInPastError(t *testing.T) {
	a := &App{}
	h, err := a.dexErrorHelp(t.Context(), dexErrorRequest{Past: true, Error: dexError{Engine: dexMySQL, Code: "1205"}})
	if err != nil || len(h.Points) != 1 || !strings.Contains(h.Points[0], "run's own evidence") || h.Page != "" {
		t.Fatalf("%+v %v", h, err)
	}
}
