package main

// pktaction.go — the one action a capture carries (spec 7.4).
//
// A capture of a path is only worth reading if the operation of interest is in it, and a
// person typing a login in another window races the taps starting. So a capture can
// carry an action that DBCanvas runs itself, once every tap reports that tcpdump is
// listening: a login with the engine's own client (mysql, psql, mongosh, valkey-cli), a
// statement or command through it, or any command on a tapped node.
//
// The action runs through the engine's exec, as POST …/nodes/{nid}/exec does, so a
// container node and a VM node are handled alike. Two rules shape the script:
//
//   - The password never appears in argv or in the environment the exec is given. A VM
//     node's exec is an ssh command line ("sudo env K=V … cmd"), so even an environment
//     variable would be visible in ps on the node. It is written to the script's standard
//     input instead, read with `read -r`, and handed to the client the way the client
//     takes it from its own environment (MYSQL_PWD, PGPASSWORD, REDISCLI_AUTH) or, for
//     mongosh, which has no such variable, read by the shell's own JavaScript.
//   - Everything else (host, user, statement) reaches the script as environment
//     variables, and the script is a constant: no quoting of user text into a shell line.
//
// The action's start, end, exit status and output are recorded on the capture, with the
// password replaced wherever it appears in the output.

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Action kinds.
const (
	pktActLogin     = "login"
	pktActStatement = "statement"
	pktActCommand   = "command"
	pktActNone      = "none"
)

const (
	pktActionDefaultTimeoutS = 60
	pktActionMaxTimeoutS     = 600
	pktActionMaxOutput       = 4096
	pktActionMaxText         = 64 << 10
)

// pktNodeRef names a node of a stack.
type pktNodeRef struct {
	StackID int64  `json:"stackId"`
	NodeID  string `json:"nodeId"`
}

// pktActionSpec is the action as the browser (or a recipe) asks for it.
type pktActionSpec struct {
	Kind string `json:"kind"`
	// Node is where it runs: the client node for a login or a statement, any tapped node
	// for a command.
	Node pktNodeRef `json:"node"`
	// Target is what the client connects to: the server, a proxy or a mongos. Host and
	// Port override its name and its service port.
	Target *pktNodeRef `json:"target,omitempty"`
	Host   string      `json:"host,omitempty"`
	Port   int         `json:"port,omitempty"`
	// Engine is the client to use; empty takes the target's.
	Engine   string `json:"engine,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	TLS      bool   `json:"tls"`
	Database string `json:"database,omitempty"`
	// Auth is "" for the engine's own accounts, "ldap" (MongoDB: PLAIN on $external) or
	// "kerberos" (kinit with the password first, then GSSAPI).
	Auth string `json:"auth,omitempty"`
	// Statement is SQL for MySQL and PostgreSQL, a command document (extended JSON) for
	// MongoDB, and one command per line for Valkey (several lines are a pipeline).
	Statement string `json:"statement,omitempty"`
	Command   string `json:"command,omitempty"` // kind command: a shell command line
	// Follow lets valkey-cli follow MOVED and ASK (-c); off, the redirect is the answer.
	Follow   bool `json:"follow,omitempty"`
	TimeoutS int  `json:"timeoutS,omitempty"`
	// DelayMs waits after every tap listens, so the capture holds a quiet stretch first.
	DelayMs int `json:"delayMs,omitempty"`
	// StopAfterMs ends the capture this long after the action ends, instead of at its
	// duration: a login takes a second, a capture of twenty would be mostly idle.
	StopAfterMs int `json:"stopAfterMs,omitempty"`
	// Disruptive marks an action that changes the cluster (a step-down, a failover); it
	// runs only with Confirm set to the label of the node it runs on, as a Query Runner
	// fault does.
	Disruptive bool   `json:"disruptive,omitempty"`
	Confirm    string `json:"confirm,omitempty"`
}

// pktActionResult is the action as recorded on the capture.
type pktActionResult struct {
	Kind      string  `json:"kind"`
	StackID   int64   `json:"stackId,omitempty"`
	NodeID    string  `json:"nodeId,omitempty"`
	Node      string  `json:"node,omitempty"` // its label
	Target    string  `json:"target,omitempty"`
	Engine    string  `json:"engine,omitempty"`
	User      string  `json:"user,omitempty"`
	TLS       bool    `json:"tls"`
	Statement string  `json:"statement,omitempty"`
	Command   string  `json:"command,omitempty"` // what ran, as shown (the password never)
	State     string  `json:"state"`             // waiting | running | done | failed | cut
	StartedAt float64 `json:"startedAt,omitempty"`
	EndedAt   float64 `json:"endedAt,omitempty"`
	Exit      int     `json:"exit"`
	Output    string  `json:"output,omitempty"`
	Truncated bool    `json:"truncated,omitempty"`
	Error     string  `json:"error,omitempty"`
	// SecretChecked says the password was looked for in every tap's bytes once the
	// capture was decoded, and SecretSeenAt names the taps whose bytes held it: the
	// password crossed the wire in the clear there (an LDAP simple bind, MySQL's
	// mysql_clear_password, a Valkey AUTH without TLS).
	PasswordGiven bool     `json:"passwordGiven,omitempty"` // never the password itself
	SecretChecked bool     `json:"secretChecked,omitempty"`
	SecretSeenAt  []string `json:"secretSeenAt,omitempty"`
}

// pktActionRun is what the node is given: a constant script, its environment, and the
// standard input that carries the password.
type pktActionRun struct {
	Script  string
	Env     []string
	Stdin   []byte
	Display string
}

// pktActionPreamble reads the password from the first line of standard input. A
// password with a newline in it is refused before this runs.
const pktActionPreamble = `IFS= read -r PW || true
`

// The password goes in an option file of its own, readable by this user only and removed
// when the client exits: MYSQL_PWD would be overridden by a password in the node's own
// ~/.my.cnf (option files win over the environment), and the login would quietly use
// that account's password instead. --defaults-file reads that file and no other.
const pktMySQLScript = pktActionPreamble + `C=$(command -v mysql || command -v mariadb) || { echo "no mysql client on this node"; exit 127; }
CNF=
if [ -n "$PW" ]; then
  CNF=$(mktemp) && chmod 600 "$CNF" || exit 1
  E=${PW//\\/\\\\}; E=${E//\"/\\\"}
  printf '[client]\npassword="%s"\n' "$E" > "$CNF"
  unset E
  set -- --defaults-file="$CNF"
else
  set --
fi
unset PW
set -- "$@" -h "$H" -P "$P" --connect-timeout=10
[ -n "$U" ] && set -- "$@" -u "$U"
if "$C" --version 2>/dev/null | grep -qi mariadb; then
  if [ "$TLS" = 1 ]; then set -- "$@" --ssl; else set -- "$@" --skip-ssl; fi
else
  if [ "$TLS" = 1 ]; then set -- "$@" --ssl-mode=REQUIRED; else set -- "$@" --ssl-mode=DISABLED; fi
  # An LDAP account (authentication_ldap_simple) asks for the password in the clear;
  # the client refuses unless told it may, and the lab is about seeing that exchange.
  set -- "$@" --enable-cleartext-plugin
fi
[ -n "$DB" ] && set -- "$@" -D "$DB"
"$C" "$@" -e "$Q"
rc=$?
[ -n "$CNF" ] && rm -f "$CNF"
exit $rc
`

const pktPostgresScript = pktActionPreamble + `C=$(command -v psql || ls /usr/pgsql-*/bin/psql /usr/lib/postgresql/*/bin/psql 2>/dev/null | tail -1)
[ -n "$C" ] || { echo "no psql on this node"; exit 127; }
export PGHOST="$H" PGPORT="$P" PGDATABASE="${DB:-postgres}" PGCONNECT_TIMEOUT=10 PGSSLMODE=disable PGGSSENCMODE=disable
[ -n "$U" ] && export PGUSER="$U"
[ "$TLS" = 1 ] && export PGSSLMODE=require
if [ "$AUTH" = kerberos ]; then
  if [ -n "$PW" ]; then printf '%s\n' "$PW" | kinit "$U" >/dev/null || exit $?; fi
else
  [ -n "$PW" ] && export PGPASSWORD="$PW"
fi
unset PW
exec "$C" -X -A -t -c "$Q"
`

// pktMongoJS authenticates from the environment and runs the command document. The
// password is in DBCANVAS_PW, which only this process's environment holds (set by the
// script from standard input, not by the exec).
const pktMongoJS = `const e = process.env;
if (e.U) {
  const ext = e.AUTH === 'ldap' || e.AUTH === 'kerberos';
  const o = { user: e.U };
  if (e.AUTH === 'ldap') o.mechanism = 'PLAIN';
  if (e.AUTH === 'kerberos') o.mechanism = 'GSSAPI'; else o.pwd = e.DBCANVAS_PW;
  db.getSiblingDB(ext ? '$external' : (e.AUTHDB || 'admin')).auth(o);
}
const q = e.Q ? EJSON.parse(e.Q) : { connectionStatus: 1 };
printjson(db.getSiblingDB(e.DB || 'admin').runCommand(q));`

const pktMongoScript = pktActionPreamble + `C=$(command -v mongosh) || { echo "no mongosh on this node"; exit 127; }
if [ "$AUTH" = kerberos ] && [ -n "$PW" ]; then printf '%s\n' "$PW" | kinit "$U" >/dev/null || exit $?; fi
export DBCANVAS_PW="$PW"; unset PW
set -- --quiet --host "$H" --port "$P"
[ "$TLS" = 1 ] && set -- "$@" --tls
exec "$C" "$@" --eval "$JS"
`

// The commands follow the password on standard input, one per line: valkey-cli reads
// them from there when it is not given any, which is also how a pipeline is sent.
const pktValkeyScript = pktActionPreamble + `[ -n "$PW" ] && export REDISCLI_AUTH="$PW" VALKEYCLI_AUTH="$PW"; unset PW
C=$(command -v valkey-cli || command -v redis-cli) || { echo "no valkey-cli on this node"; exit 127; }
set -- -h "$H" -p "$P"
[ -n "$U" ] && set -- "$@" --user "$U"
[ "$TLS" = 1 ] && set -- "$@" --tls
[ "$FOLLOW" = 1 ] && set -- "$@" -c
exec "$C" "$@"
`

const pktCommandScript = pktActionPreamble + `unset PW
exec bash -c "$CMD"
`

// pktActionEngineOf is the client protocol of a node a client connects to: a database
// node's own, or the backend's for a proxy.
func pktActionEngineOf(doc designDoc, n designNode) string {
	switch n.Type {
	case "proxysql":
		if back := pktProxyBackends(doc, n); len(back) > 0 && engineForType(back[0].Type) == "postgres" {
			return pktEnginePostgres
		}
		return pktEngineMySQL
	case "pgbouncer":
		return pktEnginePostgres
	case "haproxy":
		if _, kind, ok := haproxyBackend(doc, n.ID); ok {
			if e := engineForType(kind); e != "" {
				return e
			}
		}
		return pktEngineMySQL
	}
	return pktDBEngineOf(n.Type)
}

// pktBuildAction turns an action into what runs on the node. host and port are the
// target's, already resolved. It runs nothing, so it is what the tests check.
func pktBuildAction(sp pktActionSpec, host string, port int) (pktActionRun, error) {
	var run pktActionRun
	if strings.ContainsAny(sp.Password, "\r\n") {
		return run, fmt.Errorf("the password cannot contain a line break")
	}
	if strings.ContainsAny(sp.User, "\r\n\x00") || strings.ContainsAny(sp.Database, "\r\n\x00") {
		return run, fmt.Errorf("the user and database cannot contain line breaks")
	}
	stdin := []byte(sp.Password + "\n")
	tls := "0"
	if sp.TLS {
		tls = "1"
	}
	env := []string{"H=" + host, "P=" + strconv.Itoa(port), "U=" + sp.User, "DB=" + sp.Database, "TLS=" + tls, "AUTH=" + sp.Auth}
	switch sp.Kind {
	case pktActCommand:
		if strings.TrimSpace(sp.Command) == "" {
			return run, fmt.Errorf("a command action needs a command")
		}
		return pktActionRun{Script: pktCommandScript, Env: []string{"CMD=" + sp.Command}, Stdin: []byte("\n"),
			Display: sp.Command}, nil
	case pktActLogin, pktActStatement:
	default:
		return run, fmt.Errorf("action kind %q: login, statement, command or none", sp.Kind)
	}
	if host == "" || port <= 0 {
		return run, fmt.Errorf("the action needs a server to connect to")
	}
	q := sp.Statement
	if sp.Kind == pktActStatement && strings.TrimSpace(q) == "" {
		return run, fmt.Errorf("a statement action needs a statement")
	}
	switch sp.Engine {
	case pktEngineMySQL:
		if q == "" {
			q = "SELECT CURRENT_USER()"
		}
		run = pktActionRun{Script: pktMySQLScript, Env: append(env, "Q="+q),
			Display: fmt.Sprintf("mysql -h %s -P %d%s %s -e %s", host, port, pktCLIUser("-u", sp.User), pktTLSFlag(sp.TLS, "--ssl-mode=REQUIRED", "--ssl-mode=DISABLED"), shellQuote(q))}
	case pktEnginePostgres:
		if q == "" {
			q = "SELECT current_user"
		}
		if sp.Auth == "kerberos" {
			run.Display = "kinit " + sp.User + " && "
		}
		run = pktActionRun{Script: pktPostgresScript, Env: append(env, "Q="+q),
			Display: run.Display + fmt.Sprintf("psql \"host=%s port=%d%s dbname=%s sslmode=%s\" -X -A -t -c %s", host, port,
				pktCLIUser(" user=", sp.User), pktOr(sp.Database, "postgres"), pktTLSFlag(sp.TLS, "require", "disable"), shellQuote(q))}
	case pktEngineMongoDB:
		env = append(env, "JS="+pktMongoJS)
		if q != "" {
			env = append(env, "Q="+q)
		}
		run = pktActionRun{Script: pktMongoScript, Env: env,
			Display: fmt.Sprintf("mongosh --host %s --port %d%s --eval 'db.runCommand(%s)'", host, port, pktTLSFlag(sp.TLS, " --tls", ""), pktOr(q, "{connectionStatus: 1}"))}
	case pktEngineValkey:
		if q == "" {
			q = "PING"
		}
		follow := "0"
		if sp.Follow {
			follow = "1"
		}
		stdin = append(stdin, []byte(strings.TrimRight(q, "\n")+"\n")...)
		run = pktActionRun{Script: pktValkeyScript, Env: append(env, "FOLLOW="+follow),
			Display: fmt.Sprintf("valkey-cli -h %s -p %d%s%s%s <<< %s", host, port, pktCLIUser(" --user ", sp.User),
				pktTLSFlag(sp.TLS, " --tls", ""), pktTLSFlag(sp.Follow, " -c", ""), shellQuote(q))}
	default:
		return run, fmt.Errorf("no client for engine %q: mysql, postgres, mongodb or valkey", sp.Engine)
	}
	run.Stdin = stdin
	return run, nil
}

func pktCLIUser(flag, user string) string {
	if user == "" {
		return ""
	}
	if strings.HasPrefix(flag, "-") {
		return " " + flag + " " + user
	}
	return flag + user
}

func pktTLSFlag(on bool, yes, no string) string {
	if on {
		return yes
	}
	return no
}

func pktOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// pktMaskSecret replaces every occurrence of the password in a text.
func pktMaskSecret(s, secret string) string {
	if len(secret) < 2 {
		return s
	}
	return strings.ReplaceAll(s, secret, "••••")
}

// pktCutOutput keeps the first few kilobytes of the output, at a line boundary when
// there is one.
func pktCutOutput(s string) (string, bool) {
	if len(s) <= pktActionMaxOutput {
		return s, false
	}
	cut := s[:pktActionMaxOutput]
	if i := strings.LastIndexByte(cut, '\n'); i > pktActionMaxOutput/2 {
		cut = cut[:i+1]
	}
	return cut, true
}

// pktPrepareAction checks the capture request's action, recipe and flight recorder
// settings, and records them on the capture. Called from handlePktStart once the taps
// are resolved and before any starts. The password stays only in c.action, which is
// cleared once the action has run; c.start, kept for Try it, has none.
func (a *App) pktPrepareAction(body *pktStartBody, c *pktCapture) error {
	if body.Ring != nil || len(body.Triggers) > 0 {
		if err := pktValidateRecorder(body.Ring, body.Triggers); err != nil {
			return err
		}
		if err := pktRecorderSupported(body.Ring, body.Triggers); err != nil {
			return err
		}
	}
	if body.Recipe != "" {
		if _, err := pktLoadRecipe(body.Recipe); err != nil {
			return err
		}
		c.Recipe = body.Recipe
	}
	start := *body
	if body.Action != nil {
		sa := *body.Action
		sa.Password = ""
		start.Action = &sa
	}
	c.start = start
	// The copy the capture shows also drops the confirmation (a disruptive action is
	// confirmed again for each run) and masks the password wherever it was typed.
	shown := start
	if body.Action != nil {
		sa := *start.Action
		sa.Confirm = ""
		sa.Statement = pktMaskSecret(sa.Statement, body.Action.Password)
		sa.Command = pktMaskSecret(sa.Command, body.Action.Password)
		shown.Action = &sa
	}
	shown.Taps = append([]pktTapSpec(nil), body.Taps...)
	c.Request = &shown
	sp := body.Action
	if sp == nil || sp.Kind == "" || sp.Kind == pktActNone {
		return nil
	}
	sp.Engine = pktLowerTrim(sp.Engine)
	if sp.TimeoutS <= 0 {
		sp.TimeoutS = pktActionDefaultTimeoutS
	}
	if sp.TimeoutS > pktActionMaxTimeoutS {
		return fmt.Errorf("action: the timeout is at most %d seconds", pktActionMaxTimeoutS)
	}
	if sp.DelayMs < 0 || sp.DelayMs > 60000 || sp.StopAfterMs < 0 || sp.StopAfterMs > 600000 {
		return fmt.Errorf("action: delayMs is 0 to 60000 and stopAfterMs 0 to 600000")
	}
	if len(sp.Statement) > pktActionMaxText || len(sp.Command) > pktActionMaxText {
		return fmt.Errorf("action: the statement or command is over %d KB", pktActionMaxText>>10)
	}
	st, err := a.store.GetStack(sp.Node.StackID)
	if err != nil {
		return fmt.Errorf("action: stack %d not found", sp.Node.StackID)
	}
	doc := buildDoc(st)
	var node, target designNode
	for _, n := range doc.Nodes {
		if n.ID == sp.Node.NodeID {
			node = n
		}
	}
	if node.ID == "" {
		return fmt.Errorf("action: the stack has no node %q", sp.Node.NodeID)
	}
	if dep, err := a.store.GetDeployment(st.ID, node.ID); err != nil || dep.State != DeployRunning || dep.ContainerID == "" {
		return fmt.Errorf("action: %s is not running", node.Label)
	}
	host, port := sp.Host, sp.Port
	if sp.Target != nil && sp.Kind != pktActCommand {
		tdoc := doc
		if sp.Target.StackID != 0 && sp.Target.StackID != st.ID {
			tst, err := a.store.GetStack(sp.Target.StackID)
			if err != nil {
				return fmt.Errorf("action: stack %d not found", sp.Target.StackID)
			}
			tdoc = buildDoc(tst)
		}
		for _, n := range tdoc.Nodes {
			if n.ID == sp.Target.NodeID {
				target = n
			}
		}
		if target.ID == "" {
			return fmt.Errorf("action: the stack has no node %q to connect to", sp.Target.NodeID)
		}
		if host == "" {
			host = fqdnOf(stackHostnames(tdoc)[target.ID], envOr("DOMAIN", "example.net"))
		}
		if port == 0 {
			port = pktServicePort(target.Type)
		}
		if sp.Engine == "" {
			sp.Engine = pktActionEngineOf(tdoc, target)
		}
	}
	// A disruptive action is confirmed with the name of the node it acts on: the server a
	// statement is sent to, or the node a command runs on.
	if sp.Disruptive {
		want := node.Label
		if target.ID != "" {
			want = target.Label
		}
		if strings.TrimSpace(sp.Confirm) != want {
			return fmt.Errorf("action: this action changes the cluster; type the node's name, %s, to confirm it for this run", want)
		}
	}
	run, err := pktBuildAction(*sp, host, port)
	if err != nil {
		return fmt.Errorf("action: %v", err)
	}
	c.action = sp
	res := &pktActionResult{Kind: sp.Kind, StackID: st.ID, NodeID: node.ID, Node: node.Label, Engine: sp.Engine,
		User: sp.User, TLS: sp.TLS, Statement: pktMaskSecret(sp.Statement, sp.Password),
		Command: pktMaskSecret(run.Display, sp.Password), State: "waiting", PasswordGiven: sp.Password != ""}
	if target.ID != "" {
		res.Target = target.Label
	} else if host != "" {
		res.Target = host
	}
	c.Action = res
	c.actionRun = &run
	return nil
}

// pktSetAction replaces the capture's action record (never mutated in place: public()
// hands the pointer to the encoder outside the lock).
func (c *pktCapture) pktSetAction(f func(r *pktActionResult)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Action == nil {
		return
	}
	r := *c.Action
	f(&r)
	c.Action = &r
}

// pktRunAction runs the capture's action, once, on its node. It is started by
// pktRunTaps when every tap is listening, and records what happened on the capture.
func (a *App) pktRunAction(ctx context.Context, c *pktCapture) {
	c.mu.Lock()
	sp, run := c.action, c.actionRun
	c.action, c.actionRun = nil, nil
	c.mu.Unlock()
	if sp == nil || run == nil {
		return
	}
	secret := sp.Password
	if sp.DelayMs > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(sp.DelayMs) * time.Millisecond):
		}
	}
	if ctx.Err() != nil {
		c.pktSetAction(func(r *pktActionResult) { r.State, r.Error = "cut", "the capture ended before the action started" })
		return
	}
	now := func() float64 { return float64(time.Now().UnixNano()) / 1e9 }
	c.pktSetAction(func(r *pktActionResult) { r.State, r.StartedAt = "running", now() })
	res, err := a.pktNodeExec(ctx, sp.Node.StackID, sp.Node.NodeID, run.Script, run.Env, run.Stdin,
		time.Duration(sp.TimeoutS)*time.Second)
	end := now()
	out := pktMaskSecret(strings.TrimSpace(qrQuietSSH(res.Stdout+"\n"+res.Stderr)), secret)
	out, cut := pktCutOutput(out)
	c.pktSetAction(func(r *pktActionResult) {
		r.EndedAt, r.Exit, r.Output, r.Truncated = end, res.Code, out, cut
		switch {
		case err != nil && ctx.Err() != nil:
			r.State, r.Error = "cut", "the capture ended before the action did"
		case err != nil:
			r.State, r.Error = "failed", pktMaskSecret(err.Error(), secret)
		case res.Code == 124:
			r.State, r.Error = "failed", fmt.Sprintf("no answer within %d s", sp.TimeoutS)
		case res.Code != 0:
			r.State = "failed"
		default:
			r.State = "done"
		}
	})
	// The password is looked for in the recorded bytes once they are back, then dropped:
	// it is kept for the run only.
	defer a.pktScanSecret(c, secret)
	if sp.StopAfterMs > 0 && ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(sp.StopAfterMs) * time.Millisecond):
		}
		c.mu.Lock()
		cancel := c.cancel
		c.mu.Unlock()
		if cancel != nil {
			cancel() // pktRunTaps notices, stops every tap and decodes what there is
		}
	}
}

// pktNodeExec runs a script on a node with an environment and a standard input, through
// the engine's exec and the node exec wrapper (a login shell, a timeout on the node).
func (a *App) pktNodeExec(ctx context.Context, stackID int64, nodeID, script string, env []string, stdin []byte, timeout time.Duration) (ExecResult, error) {
	st, dep, err := a.qrNodeDeployment(stackID, nodeID)
	if err != nil {
		return ExecResult{}, err
	}
	eng := a.depEngine(st, nodeID)
	ctx = withEngine(ctx, eng)
	cmd := []string{"/bin/sh", "-c", nodeExecWrapper, "sh", strconv.Itoa(int(timeout.Seconds())), "bash", "-c", script}
	if stdin == nil {
		stdin = []byte("\n")
	}
	return eng.ExecInput(ctx, dep.ContainerID, "", cmd, env, bytes.Clone(stdin))
}

// pktScanSecret waits for the capture to be decoded, then records at which taps the
// password appears in the raw bytes. It holds the password until then and no longer.
func (a *App) pktScanSecret(c *pktCapture, secret string) {
	if len(secret) < 4 {
		return
	}
	go func() {
		deadline := time.Now().Add(time.Duration(pktMaxSeconds+600) * time.Second)
		for time.Now().Before(deadline) {
			c.mu.Lock()
			state := c.State
			c.mu.Unlock()
			if state == "ready" || state == "error" {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		c.mu.Lock()
		var at []string
		needle := []byte(secret)
		for _, t := range c.Taps {
			if t.raw != nil && bytes.Contains(t.raw, needle) {
				at = append(at, t.Label)
			}
		}
		if c.State != "ready" {
			c.mu.Unlock()
			return
		}
		c.mu.Unlock()
		c.pktSetAction(func(r *pktActionResult) { r.SecretChecked, r.SecretSeenAt = true, at })
	}()
}
