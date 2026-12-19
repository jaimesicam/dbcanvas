package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const pktTestSecret = "s3cret-Pa55"

func TestPktBuildActionKeepsThePasswordOffTheCommandLine(t *testing.T) {
	for _, engine := range []string{pktEngineMySQL, pktEnginePostgres, pktEngineMongoDB, pktEngineValkey} {
		sp := pktActionSpec{Kind: pktActLogin, Engine: engine, User: "testuser01", Password: pktTestSecret}
		run, err := pktBuildAction(sp, "ps-01.example.net", 3306)
		if err != nil {
			t.Fatalf("%s: %v", engine, err)
		}
		if !strings.HasPrefix(string(run.Stdin), pktTestSecret+"\n") {
			t.Errorf("%s: the password is not the first line of standard input", engine)
		}
		for _, kv := range run.Env {
			if strings.Contains(kv, pktTestSecret) {
				t.Errorf("%s: the password is in the environment: %s", engine, kv)
			}
		}
		if strings.Contains(run.Script, pktTestSecret) || strings.Contains(run.Display, pktTestSecret) {
			t.Errorf("%s: the password is in the script or the shown command", engine)
		}
		if !strings.Contains(run.Display, "ps-01.example.net") {
			t.Errorf("%s: display %q", engine, run.Display)
		}
	}
}

func TestPktBuildActionShapes(t *testing.T) {
	run, _ := pktBuildAction(pktActionSpec{Kind: pktActLogin, Engine: pktEngineMySQL, User: "u"}, "h", 3306)
	if run.Display != "mysql -h h -P 3306 -u u --ssl-mode=DISABLED -e 'SELECT CURRENT_USER()'" {
		t.Errorf("mysql display %q", run.Display)
	}
	run, _ = pktBuildAction(pktActionSpec{Kind: pktActStatement, Engine: pktEnginePostgres, User: "u", TLS: true, Statement: "SELECT 1"}, "h", 5432)
	if run.Display != `psql "host=h port=5432 user=u dbname=postgres sslmode=require" -X -A -t -c 'SELECT 1'` {
		t.Errorf("psql display %q", run.Display)
	}
	run, _ = pktBuildAction(pktActionSpec{Kind: pktActStatement, Engine: pktEngineValkey, Statement: "SET a 1\nGET a\n", Follow: true}, "h", 6379)
	if string(run.Stdin) != "\nSET a 1\nGET a\n" || !strings.Contains(run.Display, " -c") {
		t.Errorf("valkey: stdin %q display %q", run.Stdin, run.Display)
	}
	run, _ = pktBuildAction(pktActionSpec{Kind: pktActCommand, Command: "patronictl list"}, "", 0)
	if run.Display != "patronictl list" || run.Env[0] != "CMD=patronictl list" {
		t.Errorf("command %+v", run)
	}
	for _, c := range []struct {
		sp   pktActionSpec
		want string
	}{
		{pktActionSpec{Kind: pktActLogin, Engine: pktEngineMySQL, Password: "a\nb"}, "line break"},
		{pktActionSpec{Kind: pktActStatement, Engine: pktEngineMySQL}, "needs a statement"},
		{pktActionSpec{Kind: pktActCommand}, "needs a command"},
		{pktActionSpec{Kind: "dance"}, "login, statement, command or none"},
		{pktActionSpec{Kind: pktActLogin, Engine: "oracle"}, "no client"},
	} {
		if _, err := pktBuildAction(c.sp, "h", 1); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.sp, err, c.want)
		}
	}
	if _, err := pktBuildAction(pktActionSpec{Kind: pktActLogin, Engine: pktEngineMySQL}, "", 0); err == nil {
		t.Errorf("a login with no server")
	}
}

// The scripts themselves, run by a local bash against stub clients that print what they
// were given: the password must arrive in the client's own variable and never in argv.
func TestPktActionScriptsHandThePasswordToTheClient(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	stub := func(name, body string) {
		os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/bash\n"+body+"\n"), 0o755)
	}
	// mysql reads the password from the option file it is given (--defaults-file), which
	// a password in the node's own ~/.my.cnf cannot override; the stub prints it from there.
	stub("mysql", `[ "$1" = --version ] && { echo "mysql  Ver 8.4"; exit 0; }
f=""; case "$1" in --defaults-file=*) f=${1#--defaults-file=};; esac
echo "PWD=$(sed -n 's/^password="\(.*\)"$/\1/p' "$f" 2>/dev/null) FILE=$f ARGS=$*"`)
	stub("psql", `echo "PWD=$PGPASSWORD HOST=$PGHOST USER=$PGUSER SSL=$PGSSLMODE ARGS=$*"`)
	stub("valkey-cli", `echo "PWD=$REDISCLI_AUTH ARGS=$*"; cat`)
	stub("mongosh", `echo "PWD=$DBCANVAS_PW ARGS=$1 $2 $3 $4 $5"`)
	for engine, want := range map[string][]string{
		pktEngineMySQL:    {"PWD=" + pktTestSecret, "-u testuser01", "--enable-cleartext-plugin", "-e SELECT CURRENT_USER()"},
		pktEnginePostgres: {"PWD=" + pktTestSecret, "USER=testuser01", "SSL=disable", "-c SELECT current_user"},
		pktEngineValkey:   {"PWD=" + pktTestSecret, "--user testuser01", "PING"},
		pktEngineMongoDB:  {"PWD=" + pktTestSecret, "--host h"},
	} {
		run, err := pktBuildAction(pktActionSpec{Kind: pktActLogin, Engine: engine, User: "testuser01", Password: pktTestSecret}, "h", 1234)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-c", run.Script)
		cmd.Env = append([]string{"PATH=" + dir + ":/usr/bin:/bin"}, run.Env...)
		cmd.Stdin = strings.NewReader(string(run.Stdin))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", engine, err, out)
		}
		for _, w := range want {
			if !strings.Contains(string(out), w) {
				t.Errorf("%s: %q not in %q", engine, w, out)
			}
		}
		if args := string(out)[strings.Index(string(out), "ARGS="):]; strings.Contains(args, pktTestSecret) {
			t.Errorf("%s: the password is in argv: %s", engine, args)
		}
		if i := strings.Index(string(out), "FILE="); i >= 0 {
			f := strings.Fields(string(out)[i+5:])[0]
			if _, err := os.Stat(f); err == nil {
				t.Errorf("%s: the option file %s is left behind", engine, f)
			}
		}
	}
}

func TestPktActionOutputIsMaskedAndCut(t *testing.T) {
	if got := pktMaskSecret("ERROR 1045: Access denied (password s3cret-Pa55)", pktTestSecret); strings.Contains(got, pktTestSecret) {
		t.Errorf("not masked: %s", got)
	}
	long := strings.Repeat("0123456789abcdef\n", 600)
	cut, truncated := pktCutOutput(long)
	if !truncated || len(cut) > pktActionMaxOutput || !strings.HasSuffix(cut, "\n") {
		t.Errorf("cut to %d bytes, truncated %v", len(cut), truncated)
	}
	if s, tr := pktCutOutput("short"); s != "short" || tr {
		t.Errorf("short output changed")
	}
}

func TestPktActionEngineOfAProxy(t *testing.T) {
	doc := designDoc{Frames: []designFrame{{ID: "f", Type: "patroni"}},
		Nodes: []designNode{{ID: "h", Type: "haproxy"}, {ID: "b", Type: "pgbouncer"}, {ID: "x", Type: "proxysql"}},
		Edges: []designEdge{{From: edgeEnd{Node: "f"}, To: edgeEnd{Node: "h"}}}}
	for id, want := range map[string]string{"h": pktEnginePostgres, "b": pktEnginePostgres, "x": pktEngineMySQL} {
		for _, n := range doc.Nodes {
			if n.ID == id {
				if got := pktActionEngineOf(doc, n); got != want {
					t.Errorf("%s: %s, want %s", n.Type, got, want)
				}
			}
		}
	}
}

func TestPktRecorderValidation(t *testing.T) {
	ok := []pktTrigger{{Kind: pktTrigError, Proto: "ldap", Code: "49"}, {Kind: pktTrigTCP, Event: "retrans", PerSecond: 5},
		{Kind: pktTrigSlow, Proto: "ldap", ThresholdMs: 100}, {Kind: pktTrigLog, Node: &pktNodeRef{NodeID: "n"}, Pattern: "MY-0[0-9]+"}}
	if err := pktValidateRecorder(&pktRing{Seconds: 60}, ok); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		ring *pktRing
		trig []pktTrigger
	}{
		{nil, ok},
		{&pktRing{Seconds: 1}, ok},
		{&pktRing{Seconds: 60}, nil},
		{&pktRing{Seconds: 60}, []pktTrigger{{Kind: pktTrigTCP, Event: "retrans"}}},
		{&pktRing{Seconds: 60}, []pktTrigger{{Kind: pktTrigLog, Node: &pktNodeRef{NodeID: "n"}, Pattern: "("}}},
		{&pktRing{Seconds: 60}, []pktTrigger{{Kind: "moon"}}},
	} {
		if err := pktValidateRecorder(c.ring, c.trig); err == nil {
			t.Errorf("accepted %+v %+v", c.ring, c.trig)
		}
	}
}

func TestPktTryItSpecAndWatchdog(t *testing.T) {
	s := pktTryItSpec(netemSpec{}, 200, nil)
	if s.LatencyMS != 200 || !s.AllTraffic {
		t.Errorf("a node without conditions gets the delay on everything: %+v", s)
	}
	design := clampNetem(50, 0, 1, 0, false, []int{3306})
	s = pktTryItSpec(design, 200, nil)
	if s.LatencyMS != 250 || s.AllTraffic || s.LossPct != 1 || len(s.Ports) != 1 {
		t.Errorf("the design's conditions are kept, the delay added: %+v", s)
	}
	if s := pktTryItSpec(design, 990, nil); s.LatencyMS != netemMaxLatencyMS {
		t.Errorf("capped: %d", s.LatencyMS)
	}
	script := pktTryItWatchdog(design.netemEnv(""), 260)
	for _, w := range []string{"sleep 260", "export NETEM='delay 50ms loss 1%'", "export PORTS='3306'", "nohup setsid sh " + pktTryItDir + "/tryit-watchdog.sh"} {
		if !strings.Contains(script, w) {
			t.Errorf("watchdog lacks %q", w)
		}
	}
	if _, err := exec.LookPath("sh"); err == nil {
		if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
			t.Errorf("watchdog does not parse: %v %s", err, out)
		}
	}
	// An empty design restores to nothing: SPEC empty clears the qdisc.
	if script := pktTryItWatchdog(netemSpec{}.netemEnv(""), 10); !strings.Contains(script, "export SPEC=''") {
		t.Errorf("restore of an unshaped node does not clear")
	}
}
