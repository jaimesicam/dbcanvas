package main

import (
	"errors"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestQRParseScriptSplitsAndPauses(t *testing.T) {
	steps, err := qrParseScript("BEGIN;\nSELECT 'a;b' FROM t /* x; y */ LIMIT 1;\n-- @sleep 2s\n-- a comment; with a semicolon\nCOMMIT")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range steps {
		if s.Sleep > 0 {
			got = append(got, "sleep "+s.Sleep.String())
		} else {
			got = append(got, s.SQL)
		}
	}
	want := []string{"BEGIN", "SELECT 'a;b' FROM t /* x; y */ LIMIT 1", "sleep 2s", "-- a comment; with a semicolon\nCOMMIT"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("steps = %q\nwant %q", got, want)
	}
}

func TestQRParseScriptDelimiter(t *testing.T) {
	src := "DROP PROCEDURE IF EXISTS p;\nDELIMITER //\nCREATE PROCEDURE p() BEGIN SELECT 1; SELECT ';//'; END//\nDELIMITER ;\nCALL p();"
	steps, err := qrParseScript(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 3 || !strings.HasPrefix(steps[1].SQL, "CREATE PROCEDURE") || !strings.HasSuffix(steps[1].SQL, "END") || steps[2].SQL != "CALL p()" {
		t.Fatalf("steps = %+v", steps)
	}
	if steps[1].Verb != "CREATE" {
		t.Fatalf("verb = %q", steps[1].Verb)
	}
}

func TestQRParseScriptRefusesUnknownDirective(t *testing.T) {
	if _, err := qrParseScript("-- @wait 2s\nSELECT 1"); err == nil {
		t.Fatal("unknown directive accepted")
	}
	if _, err := qrParseScript("-- @sleep forever\nSELECT 1"); err == nil {
		t.Fatal("bad duration accepted")
	}
	if steps, err := qrParseScript("-- just a note\n"); err != nil || len(steps) != 0 {
		t.Fatalf("comment-only script = %+v, %v", steps, err)
	}
}

func TestQRPlaceholders(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	got := qrFill("UPDATE t SET v=v+1 WHERE id = {{thread}} AND n = {{ iteration }} AND r = {{rand 5 5}}", 3, 42, rng)
	if got != "UPDATE t SET v=v+1 WHERE id = 3 AND n = 42 AND r = 5" {
		t.Fatalf("fill = %q", got)
	}
	for _, bad := range []string{"{{user}}", "{{rand 5}}", "{{rand 9 1}}", "{{rand a b}}"} {
		if qrCheckPlaceholders("SELECT "+bad) == nil {
			t.Fatalf("%s accepted", bad)
		}
	}
	if err := qrCheckPlaceholders("SELECT {{rand 1 100}}, {{thread}}"); err != nil {
		t.Fatal(err)
	}
}

func TestQRClassify(t *testing.T) {
	cases := []struct {
		err   error
		class string
		code  string
	}{
		{&mysql.MySQLError{Number: 1213}, qrClassDeadlock, "1213"},
		{&mysql.MySQLError{Number: 1205}, qrClassLockTimeout, "1205"},
		{&mysql.MySQLError{Number: 1062}, qrClassDuplicate, "1062"},
		{&mysql.MySQLError{Number: 1146}, qrClassSyntax, "1146"},
		{&mysql.MySQLError{Number: 1317}, qrClassCut, "1317"},
		{&mysql.MySQLError{Number: 1053}, qrClassConnLost, "1053"},
		{&pgconn.PgError{Code: "40P01"}, qrClassDeadlock, "40P01"},
		{&pgconn.PgError{Code: "55P03"}, qrClassLockTimeout, "55P03"},
		{&pgconn.PgError{Code: "40001"}, qrClassSerialize, "40001"},
		{&pgconn.PgError{Code: "23505"}, qrClassDuplicate, "23505"},
		{&pgconn.PgError{Code: "08006"}, qrClassConnLost, "08006"},
		{&pgconn.PgError{Code: "42P01"}, qrClassSyntax, "42P01"},
		{errors.New("driver: bad connection"), qrClassConnLost, ""},
		{errors.New("boom"), qrClassOther, ""},
	}
	for _, c := range cases {
		class, code := qrClassify(c.err)
		if class != c.class || code != c.code {
			t.Errorf("%v: %s %s, want %s %s", c.err, class, code, c.class, c.code)
		}
	}
}

func qrTestCard(id string) qrCardSpec {
	return qrCardSpec{ID: id, StackID: 1, NodeID: "n", SQL: "SELECT 1", Threads: 1, TimeLimitS: 10}
}

func TestQRValidateRefusesOutOfRange(t *testing.T) {
	c := qrTestCard("a")
	c.Threads, c.Count, c.TimeLimitS = 0, -5, 99999
	c.Gate = qrGateV2{Enabled: true, Pattern: ""}
	p := qrValidate([]qrCardSpec{c})
	fields := map[string]bool{}
	for _, x := range p {
		if x.Card != "a" {
			t.Fatalf("problem without its card: %+v", x)
		}
		fields[x.Field] = true
	}
	for _, f := range []string{"threads", "count", "timeLimitS", "gate.pattern"} {
		if !fields[f] {
			t.Errorf("no problem on %s: %+v", f, p)
		}
	}
	c = qrTestCard("a")
	c.Threads = 100
	if !qrValidate([]qrCardSpec{c}).blocking() {
		t.Fatal("100 threads accepted")
	}
}

func TestQRValidateStartRules(t *testing.T) {
	a, b := qrTestCard("a"), qrTestCard("b")
	a.Start = qrStart{Kind: "card", Card: "b", Event: "starts"}
	b.Start = qrStart{Kind: "card", Card: "a", Event: "finishes"}
	p := qrValidate([]qrCardSpec{a, b})
	if !strings.Contains(p.Error(), "cycle") {
		t.Fatalf("cycle not refused: %v", p)
	}
	b.Start = qrStart{}
	b.Skip = true
	p = qrValidate([]qrCardSpec{a, b})
	if p.blocking() || len(p) != 1 || !p[0].Warning {
		t.Fatalf("start after a skipped card should only warn: %+v", p)
	}
	a.Start = qrStart{Kind: "card", Card: "zz", Event: "starts"}
	if !qrValidate([]qrCardSpec{a}).blocking() {
		t.Fatal("unknown start card accepted")
	}
	a.Start = qrStart{Kind: "gate"}
	if !qrValidate([]qrCardSpec{a}).blocking() {
		t.Fatal("start on gate without a gate accepted")
	}
}

func TestQRValidateDuplicateIDs(t *testing.T) {
	if !qrValidate([]qrCardSpec{qrTestCard("a"), qrTestCard("a")}).blocking() {
		t.Fatal("duplicate ids accepted")
	}
}

func TestQRFromV1(t *testing.T) {
	var q qrQuerySpec
	q.StackID, q.NodeID, q.SQL, q.Threads, q.TimeLimitS = 1, "n", "SELECT 1", 4, 10
	q.Gate.Enabled, q.Gate.Pattern, q.Gate.Check = true, "ALTER", "once"
	cards := qrFromV1([]qrQuerySpec{q})
	if len(cards) != 1 || cards[0].Start.Kind != "gate" || cards[0].Gate.Condition != "no_match" || cards[0].ID != "q1" {
		t.Fatalf("converted = %+v", cards)
	}
	if p := qrValidate(cards); p.blocking() {
		t.Fatalf("converted card invalid: %v", p)
	}
}

func TestQRHistogramQuantiles(t *testing.T) {
	h := qrHist{}
	for i := 1; i <= 100; i++ {
		h[qrBucketOf(time.Duration(i)*time.Millisecond)]++
	}
	p50, p95 := h.quantile(.5), h.quantile(.95)
	if p50 < 50 || p50 > 50*1.1 || p95 < 95 || p95 > 95*1.1 {
		t.Fatalf("p50 %v p95 %v", p50, p95)
	}
	if qrBucketOf(0) != 0 || qrBucketOf(time.Hour) != qrNumBuckets-1 {
		t.Fatal("bucket bounds")
	}
}

func TestQRSeriesTotalsFromSeconds(t *testing.T) {
	t0 := time.Now()
	r := newQRRecorder(t0, 1)
	r.done(t0.Add(100*time.Millisecond), 2*time.Millisecond, "ok", "")
	r.done(t0.Add(1100*time.Millisecond), 4*time.Millisecond, "ok", "")
	r.done(t0.Add(1200*time.Millisecond), 1*time.Millisecond, "error", qrClassDeadlock)
	r.done(t0.Add(2100*time.Millisecond), 1*time.Millisecond, "cut", "")
	secs := r.seconds(0)
	if len(secs) != 3 {
		t.Fatalf("seconds = %d", len(secs))
	}
	all := qrSumSeconds(secs, 0, -1)
	if all.Completed != 2 || all.Failed != 1 || all.Cut != 1 || all.Errors[qrClassDeadlock] != 1 {
		t.Fatalf("totals = %+v", all)
	}
	one := qrSumSeconds(secs, 1, 1)
	if one.Completed != 1 || one.Failed != 1 {
		t.Fatalf("range totals = %+v", one)
	}
}

func TestQRSegmentsMergeAndClose(t *testing.T) {
	t0 := time.Now()
	r := newQRRecorder(t0, 1)
	r.seg(0, "waiting", "x", t0)
	r.seg(0, "running", "", t0.Add(500*time.Millisecond))
	r.seg(0, "running", "", t0.Add(600*time.Millisecond)) // same state: no new segment
	r.closeSegs(t0.Add(time.Second))
	s := r.segments(0)[0]
	if len(s) != 2 || s[0].End != 500 || s[1].Start != 500 || s[1].End != 1000 {
		t.Fatalf("segments = %+v", s)
	}
}

func TestQRDSNWithoutDB(t *testing.T) {
	got := qrDSNWithoutDB(qrTargetConn{engine: "mysql", dsn: "u:p@tcp(h:3306)/qr_lab?parseTime=true"})
	if got != "u:p@tcp(h:3306)/?parseTime=true" {
		t.Fatalf("dsn = %q", got)
	}
}

func TestQRWaitState(t *testing.T) {
	for _, st := range []string{"Waiting for table metadata lock", "row lock wait (updating)", "Waiting for table flush"} {
		if !qrWaitState("mysql", st) {
			t.Errorf("%q is a wait", st)
		}
	}
	for _, st := range []string{"User sleep", "executing", "Sending data", ""} {
		if qrWaitState("mysql", st) {
			t.Errorf("%q is not a wait", st)
		}
	}
	if !qrWaitState("postgres", "active Lock:transactionid") || qrWaitState("postgres", "active") || qrWaitState("postgres", "idle in transaction Client:ClientRead") {
		t.Error("postgres wait states")
	}
}
