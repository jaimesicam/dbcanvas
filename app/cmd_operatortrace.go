package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// cmd_operatortrace.go: the operator commands that go through the shared session: trace and run.
// They leave the session as they found it, also when they are interrupted.

// opdCLIState is what they read of the session's state.
type opdCLIState struct {
	Status  string          `json:"status"`
	Level   string          `json:"level"`
	Detail  string          `json:"detail"`
	Groups  map[string]bool `json:"groups"`
	Markers []opdMarker     `json:"markers"`
	Stop    *opdStop        `json:"stop"`
	Trace   struct {
		PausedUS int64   `json:"pausedUs"`
		SharePct float64 `json:"sharePct"`
		Tripped  string  `json:"tripped"`
	} `json:"trace"`
	Viewers []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		You  bool   `json:"you"`
	} `json:"viewers"`
	Driver  string `json:"driver"`
	CanStep *bool  `json:"canStep"`
}

func (s *opdCLIState) attached() bool { return s.Status == "running" || s.Status == "stopped" }

// otherDriver is who drives the session when this command does not.
func (s *opdCLIState) otherDriver() string {
	for _, v := range s.Viewers {
		if v.ID == s.Driver && !v.You {
			return firstNonEmpty(v.Name, "somebody else")
		}
	}
	return ""
}

type opdCLIMsg struct {
	Type  string          `json:"type"`
	ID    int             `json:"id"`
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error string          `json:"error"`
	State *opdCLIState    `json:"state"`
	Pass  *opdPass        `json:"pass"`
	Stop  *opdStop        `json:"stop"`
	Text  string          `json:"text"`
	Tone  string          `json:"tone"`
}

// opdCLIConn is the session's socket with one reader. Answers go to who asked; the rest to events.
type opdCLIConn struct {
	conn   *websocket.Conn
	events chan opdCLIMsg

	mu    sync.Mutex
	next  int
	wait  map[int]chan opdCLIMsg
	state *opdCLIState
	err   error
}

func (c ctl) opdDial(ctx context.Context, t k8sCLITarget) (*opdCLIConn, error) {
	conn, resp, err := websocket.Dial(ctx, "ws://dbcanvas"+t.opd("ws", url.Values{"name": {"dbcanvas operator"}}), &websocket.DialOptions{HTTPClient: c.c})
	if err != nil {
		if resp != nil && resp.StatusCode >= 400 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
			var e struct {
				Error string `json:"error"`
			}
			json.Unmarshal(b, &e)
			return nil, &apiError{Status: resp.StatusCode, Msg: firstNonEmpty(e.Error, strings.TrimSpace(string(b)), resp.Status)}
		}
		return nil, err
	}
	conn.SetReadLimit(-1)
	o := &opdCLIConn{conn: conn, events: make(chan opdCLIMsg, 1024), wait: map[int]chan opdCLIMsg{}}
	go o.read()
	return o, nil
}

func (o *opdCLIConn) read() {
	for {
		_, b, err := o.conn.Read(context.Background())
		if err != nil {
			o.mu.Lock()
			o.err = err
			for id, ch := range o.wait {
				close(ch)
				delete(o.wait, id)
			}
			o.mu.Unlock()
			close(o.events)
			return
		}
		var m opdCLIMsg
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		if m.Type == "reply" {
			o.mu.Lock()
			ch := o.wait[m.ID]
			delete(o.wait, m.ID)
			o.mu.Unlock()
			if ch != nil {
				ch <- m
			}
			continue
		}
		if m.State != nil {
			o.mu.Lock()
			o.state = m.State
			o.mu.Unlock()
		}
		if m.Type != "state" && m.Type != "pass" && m.Type != "stop" && m.Type != "notice" {
			continue
		}
		select {
		case o.events <- m:
		default: // nobody reads any more
		}
	}
}

// call sends a command and waits for its answer.
func (o *opdCLIConn) call(ctx context.Context, cmd string, args map[string]any) (json.RawMessage, error) {
	msg := map[string]any{"cmd": cmd}
	for k, v := range args {
		msg[k] = v
	}
	ch := make(chan opdCLIMsg, 1)
	o.mu.Lock()
	if o.err != nil {
		o.mu.Unlock()
		return nil, errOpdCLILost
	}
	o.next++
	id := o.next
	o.wait[id] = ch
	o.mu.Unlock()
	msg["id"] = id
	b, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	if err := o.conn.Write(ctx, websocket.MessageText, b); err != nil {
		return nil, err
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return nil, errOpdCLILost
		}
		if !m.OK {
			return nil, errors.New(firstNonEmpty(m.Error, cmd+" was refused"))
		}
		return m.Data, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

var errOpdCLILost = errors.New("the connection to dbcanvas ended")

func (o *opdCLIConn) now() *opdCLIState {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.state
}

// firstState waits for the state the session sends to a new viewer.
func (o *opdCLIConn) firstState(ctx context.Context) (*opdCLIState, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		select {
		case m, ok := <-o.events:
			if !ok {
				return nil, errOpdCLILost
			}
			if m.State != nil {
				return m.State, nil
			}
		case <-ctx.Done():
			return nil, errors.New("the session does not say what it is doing")
		}
	}
}

// opdCLIUntil is --until: change, error, or n=5.
type opdCLIUntil struct {
	what string
	n    int
}

func opdCLIParseUntil(s string) (opdCLIUntil, error) {
	switch {
	case s == "" || s == "change" || s == "error":
		return opdCLIUntil{what: s}, nil
	case strings.HasPrefix(s, "n="):
		if n, err := strconv.Atoi(s[2:]); err == nil && n > 0 {
			return opdCLIUntil{what: "n", n: n}, nil
		}
	}
	return opdCLIUntil{}, errUsage{fmt.Sprintf("--until takes change, error or n=5 (a number of passes), not %q", s)}
}

func (u opdCLIUntil) reached(p *opdPass, seen int) bool {
	switch u.what {
	case "change":
		return p.Class == "changes"
	case "error":
		return p.Class == "errors" || p.Err != ""
	case "n":
		return seen >= u.n
	}
	return false
}

// opdCLIFollow is one run of trace, or of a recipe.
type opdCLIFollow struct {
	c      ctl
	t      k8sCLITarget
	o      *opdCLIConn
	was    *opdCLIState
	out    io.Writer
	errOut io.Writer

	json, full, keep   bool
	object, controller string
	length             time.Duration
	until              opdCLIUntil
	groups             map[string]bool
	take               bool
	trace              bool // read by markers, not only watched
	stops              bool // a recipe that stops: read the stop, keep it, and let the operator run on

	attachedHere bool
	live         bool // the session has said that it is attached
	changed      bool // the level or the groups are this command's
	unmark       string
	seen         int
	said         map[string]bool
	tripped      string
}

func (f *opdCLIFollow) flags(fs *flag.FlagSet) error {
	f.out, f.errOut, f.said = os.Stdout, os.Stderr, map[string]bool{}
	f.json, f.full, f.keep, f.take = flagBool(fs, "json"), flagBool(fs, "full"), flagBool(fs, "keep"), flagBool(fs, "take")
	f.object, f.controller, f.length = flagString(fs, "object"), flagString(fs, "controller"), flagDuration(fs, "for")
	if f.length < 0 {
		return errUsage{"--for cannot be negative"}
	}
	var err error
	f.until, err = opdCLIParseUntil(flagString(fs, "until"))
	return err
}

// begin attaches when nobody has, and switches trace on.
func (f *opdCLIFollow) begin(ctx context.Context) (err error) {
	if f.o, err = f.c.opdDial(ctx, f.t); err != nil {
		return err
	}
	if f.was, err = f.o.firstState(ctx); err != nil {
		return err
	}
	if !f.trace {
		return nil
	}
	if f.was.CanStep != nil && !*f.was.CanStep {
		return fmt.Errorf("the operator of %s runs its release build, which can be watched and not traced; dbcanvas operator make changes that", f.t.Label)
	}
	if f.was.Status == "stopped" {
		return fmt.Errorf("the operator is stopped in the debugger by %s; it has to run to be traced", firstNonEmpty(f.was.otherDriver(), "its session"))
	}
	if who := f.was.otherDriver(); who != "" {
		if !f.take {
			return fmt.Errorf("%s is driving this operator's session; --take takes over", who)
		}
		if _, err := f.o.call(ctx, "take", nil); err != nil {
			return err
		}
	}
	f.attachedHere, f.changed = !f.was.attached(), true
	if len(f.groups) > 0 {
		if _, err := f.o.call(ctx, "groups", map[string]any{"groups": f.groups}); err != nil {
			return err
		}
	}
	level := "trace"
	if f.stops {
		level = "step"
	}
	// The level attaches the debugger when nobody has.
	if _, err := f.o.call(ctx, "level", map[string]any{"level": level}); err != nil {
		return fmt.Errorf("switch trace on: %w", err)
	}
	return nil
}

// end puts the session back. It works on a context of its own: the command's may be cancelled.
func (f *opdCLIFollow) end() {
	if f.o == nil {
		return
	}
	defer f.o.conn.Close(websocket.StatusNormalClosure, "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	now := f.o.now()
	if f.changed && now != nil && now.Trace.PausedUS > 0 {
		fmt.Fprintf(f.errOut, "The markers paused the operator for %s in total (%.2f %% of the time).\n", opdUS(now.Trace.PausedUS), now.Trace.SharePct)
	}
	if f.unmark != "" && now != nil {
		var ids []string
		for _, m := range now.Markers {
			if m.Group == f.unmark {
				ids = append(ids, m.ID)
			}
		}
		if len(ids) > 0 {
			f.o.call(ctx, "unmark", map[string]any{"ids": ids})
		}
	}
	if f.changed && f.was != nil {
		if (len(f.groups) > 0 || f.unmark != "") && f.was.Groups != nil {
			f.o.call(ctx, "groups", map[string]any{"groups": f.was.Groups})
		}
		switch {
		case !f.attachedHere:
			f.o.call(ctx, "level", map[string]any{"level": firstNonEmpty(f.was.Level, "watch")})
		case now == nil || len(now.Viewers) <= 1: // somebody who came to look keeps it
			f.o.call(ctx, "level", map[string]any{"level": "watch"}) // also leaves the debugger
		}
	}
}

// follow prints passes as they end, until --until, --for or Ctrl-C.
func (f *opdCLIFollow) follow(ctx context.Context) error {
	var limit <-chan time.Time
	if f.length > 0 {
		limit = time.After(f.length)
	}
	for {
		select {
		case <-ctx.Done():
			if f.until.what != "" {
				return errExit{130}
			}
			return nil
		case <-limit:
			if f.until.what != "" {
				fmt.Fprintf(f.errOut, "dbcanvas: %s in %s\n", map[string]string{"change": "no pass changed anything", "error": "no pass failed",
					"n": fmt.Sprintf("only %d of %d passes ended", f.seen, f.until.n)}[f.until.what], opdDur(f.length))
				return errExit{3}
			}
			return nil
		case m, ok := <-f.o.events:
			if !ok {
				return errOpdCLILost
			}
			done, err := f.event(ctx, m)
			if err != nil || done {
				return err
			}
		}
	}
}

func (f *opdCLIFollow) event(ctx context.Context, m opdCLIMsg) (done bool, err error) {
	switch m.Type {
	case "pass":
		return f.pass(m.Pass)
	case "notice":
		if m.Tone != "ok" && m.Text != "" {
			fmt.Fprintln(f.errOut, "note:", k8sCLIText(m.Text, 0))
		}
	case "state":
		if t := m.State; t != nil && t.Trace.Tripped != "" && t.Trace.Tripped != f.tripped {
			f.tripped = t.Trace.Tripped
			fmt.Fprintln(f.errOut, "note: the markers were taken off, they cost the operator too much time:", k8sCLIText(t.Trace.Tripped, 0))
		}
		// The states from before it was attached come first.
		f.live = f.live || m.State != nil && m.State.attached()
		if t := m.State; f.trace && t != nil && f.live && (t.Status == "detached" || t.Status == "watching") {
			return true, errors.New("the debugger was detached: " + firstNonEmpty(k8sCLIText(t.Detail, 0), "no reason given"))
		}
	case "stop":
		if m.Stop == nil {
			return false, nil
		}
		if !f.stops {
			fmt.Fprintf(f.errOut, "note: the operator is stopped %s; no pass ends until it runs again.\n", opdStopPlace(m.Stop))
			return false, nil
		}
		return false, f.stopped(ctx, m.Stop)
	}
	return false, nil
}

func (f *opdCLIFollow) pass(p *opdPass) (done bool, err error) {
	switch {
	case p == nil || p.DurMs < 0 || f.said[p.ID] || f.trace && p.How != "traced":
		return false, nil
	case f.object != "" && p.Object != f.object && !strings.HasSuffix(p.Object, "/"+f.object):
		return false, nil
	case f.controller != "" && p.Controller != f.controller:
		return false, nil
	}
	f.said[p.ID] = true
	f.seen++
	if f.full {
		var whole opdPass
		if err := f.c.do("GET", f.t.opd("pass", url.Values{"id": {p.ID}}), nil, &whole); err != nil {
			fmt.Fprintln(f.errOut, "note: the pass could not be read in full:", err)
		} else if whole.ID != "" {
			p = &whole
		}
	}
	if err := opdCLIPassOut(f.out, p, f.json); err != nil {
		return true, err
	}
	if f.full && !f.json {
		opdCLIWaterfall(f.out, p)
	}
	if f.keep {
		if err := f.c.do("POST", f.t.opd("pass/keep", nil), map[string]any{"src": f.t.Src, "id": p.ID, "on": true}, nil); err != nil {
			fmt.Fprintln(f.errOut, "note: the pass could not be kept:", err)
		}
	}
	return f.until.reached(p, f.seen), nil
}

// stopped reads a stop, keeps it and lets the operator run on: a script does not hold an operator.
func (f *opdCLIFollow) stopped(ctx context.Context, s *opdStop) error {
	if raw, err := f.o.call(ctx, "stop", map[string]any{"n": s.N}); err == nil && len(raw) > 0 {
		var whole opdStop
		if json.Unmarshal(raw, &whole) == nil && whole.N == s.N {
			s = &whole
		}
	}
	if f.json {
		b, _ := json.Marshal(map[string]any{"stop": s})
		fmt.Fprintln(f.out, string(b))
	} else {
		fmt.Fprintf(f.out, "%s  stop %d %s\n", k8sCLITime(s.At), s.N, opdStopPlace(s))
		var b strings.Builder
		opdValueText(&b, s.Values, 1)
		fmt.Fprint(f.out, b.String())
	}
	if _, err := f.o.call(ctx, "stopKeep", map[string]any{"n": s.N, "on": true}); err != nil {
		fmt.Fprintln(f.errOut, "note: the stop could not be kept:", err)
	}
	_, err := f.o.call(ctx, "continue", nil)
	return err
}

// opdCLIWaterfall is what a pass did, under its line.
func opdCLIWaterfall(w io.Writer, p *opdPass) {
	for _, r := range opdWaterfallRows(p) {
		line := fmt.Sprintf("    %9s %9s  %s", r[0], r[1], strings.ReplaceAll(r[3], "\u00a0", " "))
		if r[4] != "" {
			line += "  ERROR " + k8sCLIText(r[4], 120)
		}
		fmt.Fprintln(w, strings.TrimRight(line, " "))
	}
	for _, c := range p.Calls {
		if !opdIsWrite(c) || len(c.Diff) == 0 {
			continue
		}
		fmt.Fprintf(w, "    %s:\n", opdCallText(c))
		for i, l := range strings.Split(opdDiffChanged(c.Diff), "\n") {
			if i == 20 {
				fmt.Fprintln(w, "      and more; dbcanvas operator report --pass has all of it")
				break
			}
			fmt.Fprintln(w, "      "+k8sCLIText(l, 200))
		}
	}
}

// ---------------------------------------------------------------- trace

var opdCLIGroups = []string{"step", "api", "reads", "db", "exec"}

// opdCLIGroupSet turns "api,db" into what the session takes: those on, the others off.
func opdCLIGroupSet(s string) (map[string]bool, error) {
	if s == "" {
		return nil, nil
	}
	out := map[string]bool{}
	for _, g := range opdCLIGroups {
		out[g] = false
	}
	for _, g := range strings.Split(s, ",") {
		g = strings.TrimSpace(g)
		if !slices.Contains(opdCLIGroups, g) {
			return nil, errUsage{fmt.Sprintf("--groups takes %s, not %q", strings.Join(opdCLIGroups, ", "), g)}
		}
		out[g] = true
	}
	return out, nil
}

func cliOpdTrace(args []string) error {
	fs, stack, frame, _, err := opdCLIArgs("operator trace", args, 0)
	if err != nil {
		return err
	}
	f := &opdCLIFollow{trace: true}
	if err := f.flags(fs); err != nil {
		return err
	}
	if f.groups, err = opdCLIGroupSet(flagString(fs, "groups")); err != nil {
		return err
	}
	return withDBCanvas(func(c ctl) (err error) {
		if f.t, err = c.findK8s(stack, frame); err != nil {
			return err
		}
		f.c = c
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		defer f.end()
		if err := f.begin(ctx); err != nil {
			if ctx.Err() != nil {
				return errExit{130}
			}
			return err
		}
		if f.length > 0 {
			fmt.Fprintf(f.errOut, "Tracing the operator of %s for %s. Ctrl-C ends.\n", f.t.Label, opdDur(f.length))
		} else {
			fmt.Fprintf(f.errOut, "Tracing the operator of %s. Ctrl-C ends.\n", f.t.Label)
		}
		return f.follow(ctx)
	})
}

// ---------------------------------------------------------------- recipes

type opdCLIRecipe struct {
	ID       string          `json:"id"`
	Question string          `json:"question"`
	Title    string          `json:"title"`
	Name     string          `json:"name"`
	Says     string          `json:"says"`
	Level    string          `json:"level"`
	Snapshot bool            `json:"snapshot"`
	Trigger  json.RawMessage `json:"trigger"`
	Expect   any             `json:"expect"`
	Unusual  any             `json:"unusual"`
	Versions any             `json:"versions"`
	Why      string          `json:"why"`
	Markers  []opdMarker     `json:"markers"`
}

func (r opdCLIRecipe) title() string { return firstNonEmpty(r.Question, r.Title, r.Name, r.ID) }

// triggerText is what the recipe does to the cluster, "" when it only looks.
func (r opdCLIRecipe) triggerText() string {
	var s string
	if json.Unmarshal(r.Trigger, &s) == nil {
		return s
	}
	var m map[string]any
	if json.Unmarshal(r.Trigger, &m) != nil || len(m) == 0 {
		return ""
	}
	return firstNonEmpty(opdCLIWord(m, "says", "label", "text"), opdCLIWord(m, "action", "id"))
}

func opdCLILines(v any) []string {
	switch x := v.(type) {
	case string:
		if x != "" {
			return []string{x}
		}
	case []any:
		var out []string
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			} else if m, ok := e.(map[string]any); ok {
				out = append(out, opdCLIWord(m, "says", "text", "label"))
			}
		}
		return out
	}
	return nil
}

func (c ctl) opdRecipes(t k8sCLITarget) (raw []byte, l []opdCLIRecipe, err error) {
	if raw, err = c.raw("GET", t.opd("recipes", nil), nil); err != nil {
		return nil, nil, err
	}
	var d struct {
		Recipes []opdCLIRecipe `json:"recipes"`
	}
	if json.Unmarshal(raw, &l) != nil {
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, nil, err
		}
		l = d.Recipes
	}
	return raw, l, nil
}

func cliOpdRecipes(args []string) error {
	fs, stack, frame, _, err := opdCLIArgs("operator recipes", args, 0)
	if err != nil {
		return err
	}
	return withDBCanvas(func(c ctl) error {
		t, err := c.findK8s(stack, frame)
		if err != nil {
			return err
		}
		raw, l, err := c.opdRecipes(t)
		if err != nil {
			return err
		}
		if flagBool(fs, "json") {
			return opdCLIPrint(raw)
		}
		if len(l) == 0 {
			fmt.Println("There is no recipe for this operator.")
			return nil
		}
		var rows [][]string
		for _, r := range l {
			does := firstNonEmpty(k8sCLIText(r.triggerText(), 90), "only looks")
			if r.Why != "" {
				does = "not now: " + k8sCLIText(r.Why, 90)
			}
			rows = append(rows, []string{r.ID, firstNonEmpty(r.Level, "watch"), k8sCLIText(r.title(), 80), does})
		}
		cliTable(os.Stdout, false, []string{"RECIPE", "LEVEL", "QUESTION", "WHAT IT DOES TO THE CLUSTER"}, rows)
		return nil
	})
}

// verdict prints what came of a recipe against what it expected. It is a reading of what was seen, so
// it does not change the exit status.
func (f *opdCLIFollow) verdict(id string, since int64) {
	var d struct {
		Verdict struct {
			Tone string `json:"tone"`
			Says string `json:"says"`
			Rows []struct {
				Tone string `json:"tone"`
				Text string `json:"text"`
				Pass string `json:"pass,omitempty"`
			} `json:"rows"`
		} `json:"verdict"`
	}
	if err := f.c.do("GET", f.t.opd("recipes", url.Values{"id": {id}, "since": {fmt.Sprint(since)}}), nil, &d); err != nil {
		fmt.Fprintln(f.errOut, "note: what came of it could not be read:", err)
		return
	}
	v := d.Verdict
	if v.Says == "" {
		return
	}
	if f.json {
		b, _ := json.Marshal(d)
		fmt.Fprintln(f.out, string(b))
		return
	}
	fmt.Fprintln(f.out)
	for _, l := range wrapWords(k8sCLIText(v.Says, 0), 96, "", "") {
		fmt.Fprintln(f.out, l)
	}
	for _, r := range v.Rows {
		text := k8sCLIText(r.Text, 0)
		if r.Pass != "" {
			text += " (pass " + r.Pass + ")"
		}
		for _, l := range wrapWords(text, 96, "  -", "    ") {
			fmt.Fprintln(f.out, l)
		}
	}
}

func cliOpdRun(args []string) error {
	fs, stack, frame, rest, err := opdCLIArgs("operator run", args, 1)
	if err != nil {
		return err
	}
	f := &opdCLIFollow{}
	if err := f.flags(fs); err != nil {
		return err
	}
	set, err := opdCLISet(flagList(fs, "set"))
	if err != nil {
		return err
	}
	return withDBCanvas(func(c ctl) (err error) {
		if f.t, err = c.findK8s(stack, frame); err != nil {
			return err
		}
		f.c = c
		_, l, err := c.opdRecipes(f.t)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(l, func(r opdCLIRecipe) bool { return strings.EqualFold(r.ID, rest[0]) })
		if i < 0 {
			var ids []string
			for _, r := range l {
				ids = append(ids, r.ID)
			}
			return fmt.Errorf("there is no recipe %q for this operator; there are: %s", rest[0], strings.Join(ids, ", "))
		}
		r := l[i]
		if r.Why != "" {
			return fmt.Errorf("%s cannot run now: %s", r.ID, r.Why)
		}
		level := strings.ToLower(r.Level)
		f.stops = strings.Contains(level, "step")
		f.trace = f.stops || strings.Contains(level, "trace") || len(r.Markers) > 0
		say := func(s string) { fmt.Fprintln(f.errOut, s) }
		list := func(head string, v any) {
			for i, s := range opdCLILines(v) {
				if i == 0 {
					say(head)
				}
				for _, l := range wrapWords(s, 96, "  -", "    ") {
					say(l)
				}
			}
		}
		say(r.title())
		if tr := r.triggerText(); tr != "" {
			say("It changes the cluster: " + tr)
			if !flagBool(fs, "yes") && !opdCLIAsk("Run it on "+f.t.Label+"?") {
				return errOpdNo
			}
		}
		list("Expected:", r.Expect)
		list("Unusual:", r.Unusual)
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		defer f.end()
		if err := f.begin(ctx); err != nil {
			if ctx.Err() != nil {
				return errExit{130}
			}
			return err
		}
		f.unmark = "recipe:" + r.ID
		var began struct {
			Did string `json:"did"`
			At  int64  `json:"at"`
		}
		if err := c.do("POST", f.t.opd("recipes/run", nil), map[string]any{"src": f.t.Src, "id": r.ID, "args": set}, &began); err != nil {
			return err
		}
		if began.Did != "" {
			say(k8sCLIText(began.Did, 0))
		}
		say("")
		err = f.follow(ctx)
		if (r.Snapshot || strings.Contains(level, "snapshot")) && ctx.Err() == nil {
			raw, s, serr := c.opdSnapshot(f.t)
			switch {
			case serr != nil:
				fmt.Fprintln(f.errOut, "note: no snapshot:", serr)
			case f.json:
				var one map[string]any
				json.Unmarshal(raw, &one)
				b, _ := json.Marshal(map[string]any{"snapshot": one})
				fmt.Fprintln(f.out, string(b))
			default:
				fmt.Fprintln(f.out)
				opdCLISnapshot(f.out, f.t, s, false)
			}
		}
		if ctx.Err() == nil && began.At > 0 {
			f.verdict(r.ID, began.At)
		}
		return err
	})
}
