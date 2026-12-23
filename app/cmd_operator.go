package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// cmd_operator.go: `dbcanvas operator`, the Operator Debugger from the command line. ls and passes
// only watch; trace, snapshot and run go through the session everybody shares on the page
// (cmd_operatortrace.go), so that a script and a person never hold the operator at once.

const opdCLIUse = "usage: dbcanvas operator ls|passes|trace|snapshot|recipes|run|do|make|unmake|report|markers … (dbcanvas help lists their arguments)"

func cliOperator(args []string) error {
	sub := at(args, 0)
	if len(args) > 0 {
		args = args[1:]
	}
	run := map[string]func([]string) error{"ls": cliOpdLs, "list": cliOpdLs, "passes": cliOpdPasses, "trace": cliOpdTrace, "snapshot": cliOpdSnapshot,
		"recipes": cliOpdRecipes, "run": cliOpdRun, "do": cliOpdDo, "make": cliOpdMake, "unmake": cliOpdUnmake, "report": cliOpdReport, "markers": cliOpdMarkers}[sub]
	if run == nil {
		return errUsage{opdCLIUse}
	}
	return run(args)
}

func (t k8sCLITarget) opd(endpoint string, q url.Values) string {
	return strings.Replace(t.path(endpoint, q), "/api/k8sstates/", "/api/opdebug/", 1)
}

// opdCLIArgs parses STACK [FRAME] and what follows them: more is how many arguments that is.
func opdCLIArgs(name string, args []string, more int) (fs *flag.FlagSet, stack, frame string, rest []string, err error) {
	fs = cmdFlags(name)
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return nil, "", "", nil, flagErr(err)
	}
	if len(pos) < 1+more || len(pos) > 2+more {
		return nil, "", "", nil, usageErr(name)
	}
	if len(pos) == 2+more {
		frame = pos[1]
	}
	return fs, pos[0], frame, pos[len(pos)-more:], nil
}

// opdCLIPrint is --json: the API's own answer, indented.
func opdCLIPrint(raw []byte) error {
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	return printJSON(json.RawMessage(raw))
}

// ---------------------------------------------------------------- ls

type opdCLITarget struct {
	Src         string `json:"src"`
	StackID     int64  `json:"stackId"`
	StackName   string `json:"stackName"`
	Label       string `json:"label"`
	Operator    string `json:"operator"`
	OperatorVer string `json:"operatorVer"`
	Level       string `json:"level"`
	Why         string `json:"why"`
	CanMake     bool   `json:"canMake"`
	Making      any    `json:"making"`
	Attached    bool   `json:"attached"`
}

func cliOpdLs(args []string) error {
	fs := cmdFlags("operator ls")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 1 {
		return usageErr("operator ls")
	}
	return withDBCanvas(func(c ctl) error {
		var d struct {
			Targets []json.RawMessage `json:"targets"`
		}
		var only int64
		if len(pos) == 1 {
			st, err := c.findStack(pos[0])
			if err != nil {
				return err
			}
			only = st.ID
		}
		if err := c.do("GET", "/api/opdebug/targets", nil, &d); err != nil {
			return err
		}
		kept, rows := []json.RawMessage{}, [][]string{}
		for _, raw := range d.Targets {
			var t opdCLITarget
			if err := json.Unmarshal(raw, &t); err != nil {
				return err
			}
			if only != 0 && t.StackID != only {
				continue
			}
			kept = append(kept, raw)
			can := "watch"
			if t.Level == "step" {
				can = "watch, trace, step"
			}
			about := t.Why
			making, _ := t.Making.(bool)
			switch {
			case making:
				about = "being made debuggable"
			case t.Attached:
				about = "the debugger is attached"
			case about == "" && t.CanMake:
				about = "dbcanvas operator make adds trace and step"
			}
			rows = append(rows, []string{firstNonEmpty(t.StackName, "-"), firstNonEmpty(t.Label, t.Src), firstNonEmpty(t.Operator, "-"), firstNonEmpty(t.OperatorVer, "-"), can, firstNonEmpty(k8sCLIText(about, 100), "-")})
		}
		if flagBool(fs, "json") {
			return printJSON(map[string]any{"targets": kept})
		}
		if len(rows) == 0 {
			fmt.Println("No operator runs that can be watched.")
			return nil
		}
		cliTable(os.Stdout, false, []string{"STACK", "FRAME", "OPERATOR", "VERSION", "CAN", "ABOUT"}, rows)
		return nil
	})
}

// ---------------------------------------------------------------- passes

type opdCLIPasses struct {
	Passes []*opdPass        `json:"passes"`
	Errors []json.RawMessage `json:"errors"`
	Loops  []json.RawMessage `json:"loops"`
}

// opdCLIPoll is how often --follow asks. It reads what Watch gathers, over plain requests, so that it
// does not count as a viewer of the debugger.
var opdCLIPoll = 2 * time.Second

func cliOpdPasses(args []string) error {
	fs, stack, frame, _, err := opdCLIArgs("operator passes", args, 0)
	if err != nil {
		return err
	}
	class := flagString(fs, "class")
	if class != "" && !slices.Contains([]string{"changes", "errors", "quiet"}, class) {
		return errUsage{fmt.Sprintf("--class is changes, errors or quiet, not %q", class)}
	}
	follow, asJSON := flagBool(fs, "follow"), flagBool(fs, "json")
	return withDBCanvas(func(c ctl) error {
		t, err := c.findK8s(stack, frame)
		if err != nil {
			return err
		}
		q := url.Values{"n": {fmt.Sprint(flagInt(fs, "n"))}}
		for k, v := range map[string]string{"class": class, "controller": flagString(fs, "controller"), "object": flagString(fs, "object")} {
			if v != "" {
				q.Set(k, v)
			}
		}
		if flagBool(fs, "all") || follow {
			q.Set("all", "1")
		}
		raw, err := c.raw("GET", t.opd("passes", q), nil)
		if err != nil {
			return err
		}
		if asJSON && !follow {
			return opdCLIPrint(raw)
		}
		var d opdCLIPasses
		if err := json.Unmarshal(raw, &d); err != nil {
			return err
		}
		if !follow {
			opdCLIPassList(os.Stdout, t, d)
			return nil
		}
		// Following prints oldest first, each pass once, when it has ended.
		seen := map[string]bool{}
		for {
			for i := len(d.Passes) - 1; i >= 0; i-- {
				p := d.Passes[i]
				if p == nil || p.DurMs < 0 && p.How == "traced" || seen[p.ID] {
					continue
				}
				seen[p.ID] = true
				if err := opdCLIPassOut(os.Stdout, p, asJSON); err != nil {
					return err
				}
			}
			time.Sleep(opdCLIPoll)
			d = opdCLIPasses{}
			if err := c.do("GET", t.opd("passes", q), nil, &d); err != nil {
				return err
			}
		}
	})
}

func opdCLIPassOut(w io.Writer, p *opdPass, asJSON bool) error {
	line := ""
	if asJSON {
		b, err := json.Marshal(p)
		if err != nil {
			return err
		}
		line = string(b)
	} else {
		line = opdCLIPassLine(p)
	}
	_, err := fmt.Fprintln(w, line)
	return err
}

func opdCLITook(p *opdPass) string {
	if p.DurMs < 0 {
		return "-"
	}
	return opdMS(p.DurMs)
}

func opdCLIDid(p *opdPass) string {
	did := firstNonEmpty(p.Did, p.Err, "-")
	if p.Class == "errors" {
		did = "ERROR " + firstNonEmpty(p.Err, p.Did)
	}
	if p.Requeue != "" {
		did += ", again " + p.Requeue
	}
	if p.Fold > 1 {
		did += fmt.Sprintf(" (%d passes since %s)", p.Fold, k8sCLITime(p.FoldFrom))
	}
	return k8sCLIText(did, 160)
}

// opdCLIPassLine is one pass as a line: when, over what, how long, what it did, why it ran.
func opdCLIPassLine(p *opdPass) string {
	line := fmt.Sprintf("%s  %-28s  %8s  %s", k8sCLITime(p.Start), k8sCLIText(p.Object, 60), opdCLITook(p), opdCLIDid(p))
	if p.Why.Text != "" {
		line += "  because " + k8sCLIText(p.Why.Text, 100)
		if p.Why.How == "inferred" {
			line += " (inferred)"
		}
	}
	return line
}

func opdCLIPassList(w io.Writer, t k8sCLITarget, d opdCLIPasses) {
	if len(d.Passes) == 0 {
		fmt.Fprintf(w, "No pass of the operator of %s has been seen yet. Watching begins with the first look; ask again in a moment.\n", t.Label)
	} else {
		var rows [][]string
		for _, p := range d.Passes {
			if p == nil {
				continue
			}
			why := firstNonEmpty(k8sCLIText(p.Why.Text, 80), "-")
			if p.Why.Text != "" && p.Why.How == "inferred" {
				why += " (inferred)"
			}
			rows = append(rows, []string{k8sCLITime(p.Start), firstNonEmpty(p.Controller, "-"), firstNonEmpty(p.Object, "-"), opdCLITook(p), opdCLIDid(p), why, p.ID})
		}
		cliTable(w, false, []string{"WHEN", "CONTROLLER", "OBJECT", "TOOK", "DID", "WHY", "ID"}, rows)
	}
	say := func(head string, l []json.RawMessage) {
		for i, raw := range l {
			if i == 0 {
				fmt.Fprintln(w, "\n"+head)
			}
			fmt.Fprintln(w, "  "+opdCLISays(raw))
		}
	}
	say("Errors:", d.Errors)
	say("The same change on every pass:", d.Loops)
}

// opdCLISays is an error group or a loop as a line.
func opdCLISays(raw json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return k8sCLIText(string(raw), 200)
	}
	s := opdCLIWord(m, "says", "text", "message", "msg", "err", "sample", "object")
	if n, ok := m["count"].(float64); ok && n > 1 {
		s += fmt.Sprintf(" (%d times)", int(n))
	}
	return k8sCLIText(s, 300)
}

// opdCLIWord is the first of these keys that holds a text.
func opdCLIWord(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if v != "" {
				return v
			}
		case []any:
			var l []string
			for _, x := range v {
				if s, ok := x.(string); ok {
					l = append(l, s)
				}
			}
			if len(l) > 0 {
				return strings.Join(l, "; ")
			}
		}
	}
	return ""
}

// ---------------------------------------------------------------- snapshot

func cliOpdSnapshot(args []string) error {
	fs, stack, frame, _, err := opdCLIArgs("operator snapshot", args, 0)
	if err != nil {
		return err
	}
	return withDBCanvas(func(c ctl) error {
		t, err := c.findK8s(stack, frame)
		if err != nil {
			return err
		}
		raw, s, err := c.opdSnapshot(t)
		if err != nil {
			return err
		}
		if flagBool(fs, "keep") {
			if err := c.do("POST", t.opd("pass/keep", nil), map[string]any{"src": t.Src, "snapshot": s.ID, "on": true}, nil); err != nil {
				return err
			}
		}
		if flagBool(fs, "json") {
			return opdCLIPrint(raw)
		}
		opdCLISnapshot(os.Stdout, t, s, flagBool(fs, "stacks"))
		return nil
	})
}

// opdSnapshot takes one and reads it whole.
func (c ctl) opdSnapshot(t k8sCLITarget) (json.RawMessage, *opdSnapshot, error) {
	raw, err := c.raw("POST", t.opd("snapshot", nil), map[string]any{"src": t.Src})
	if err != nil {
		return nil, nil, err
	}
	var s opdSnapshot
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, nil, err
	}
	if s.ID == "" {
		return nil, nil, errors.New("the snapshot came back empty")
	}
	if s.Groups == nil {
		if raw, err = c.raw("GET", t.opd("snapshot", url.Values{"id": {s.ID}}), nil); err != nil {
			return nil, nil, err
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, nil, err
		}
	}
	return raw, &s, nil
}

func opdCLISnapshot(w io.Writer, t k8sCLITarget, s *opdSnapshot, stacks bool) {
	fmt.Fprintf(w, "The operator of %s at %s: %d goroutines, paused for %s.\n\n", t.Label, k8sCLITime(s.At), s.Total, opdUS(s.PausedUS))
	for _, l := range wrapWords(firstNonEmpty(k8sCLIText(s.Verdict, 0), "Nothing stands out."), 96, "", "") {
		fmt.Fprintln(w, l)
	}
	var rows [][]string
	for _, g := range s.Groups {
		if g.Folded {
			rows = append(rows, []string{g.Label, fmt.Sprint(g.Total), "-", "-", "-"})
			continue
		}
		for _, r := range g.Rows {
			since := "-"
			if r.SinceMs >= 0 {
				since = opdDur(time.Duration(r.SinceMs) * time.Millisecond)
			}
			name := r.Name
			if r.Object != "" {
				name += " " + r.Object
			}
			if r.Stuck {
				name += " (stuck)"
			}
			rows = append(rows, []string{g.Label, fmt.Sprint(max(r.Count, 1)), k8sCLIText(name, 60), k8sCLIText(firstNonEmpty(r.Wait.Text, r.Wait.Kind, "-"), 80), since})
		}
	}
	if len(rows) > 0 {
		fmt.Fprintln(w)
		cliTable(w, false, []string{"GROUP", "COUNT", "WHICH", "WAITS FOR", "SINCE"}, rows)
	}
	if stacks {
		for _, g := range s.Groups {
			for _, r := range g.Rows {
				fmt.Fprintf(w, "\ngoroutine %d: %s\n", r.ID, k8sCLIText(r.Name, 0))
				for _, f := range r.Frames {
					fmt.Fprintf(w, "  %s  %s\n", f.Name, opdCodePlace(f.File, f.Line))
				}
			}
		}
	}
	for i, n := range s.Next {
		if i == 0 {
			fmt.Fprintln(w, "\nNext:")
		}
		line := n.Label
		if n.Text != "" {
			line += ": " + n.Text
		}
		if n.ID == "kubectl" && n.Arg != "" {
			line += ": " + n.Arg
		}
		fmt.Fprintln(w, "  "+k8sCLIText(line, 0))
	}
	fmt.Fprintf(w, "\nSnapshot %s\n", s.ID)
}

// ---------------------------------------------------------------- do

type opdCLIField struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Hint     string `json:"hint"`
	Now      any    `json:"now"`
	Current  any    `json:"current"`
	Value    any    `json:"value"`
	Default  any    `json:"default"`
	Options  []any  `json:"options"`
	Required *bool  `json:"required"`
	Optional bool   `json:"optional"`
}

type opdCLIAction struct {
	ID     string        `json:"id"`
	Label  string        `json:"label"`
	Says   string        `json:"says"`
	Why    string        `json:"why"`
	Fields []opdCLIField `json:"fields"`
	Args   []opdCLIField `json:"args"`
}

func (a opdCLIAction) fields() []opdCLIField { return append(a.Fields, a.Args...) }

type opdCLIPreview struct {
	Kubectl []string `json:"kubectl"`
	Says    string   `json:"says"`
	Changes any      `json:"changes"`
	Then    []string `json:"then"`
	Warn    string   `json:"warn"`
}

// opdCLISet reads --set name=value.
func opdCLISet(l []string) (map[string]string, error) {
	out := map[string]string{}
	for _, kv := range l {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, errUsage{fmt.Sprintf("--set takes NAME=VALUE, not %q", kv)}
		}
		out[k] = v
	}
	return out, nil
}

// opdCLIAsk asks on standard error. An end of the input is a no.
func opdCLIAsk(what string) bool {
	fmt.Fprint(os.Stderr, what+" [y/N] ")
	l, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && l == "" {
		fmt.Fprintln(os.Stderr)
	}
	l = strings.ToLower(strings.TrimSpace(l))
	return l == "y" || l == "yes"
}

var errOpdNo = errors.New("nothing was changed")

func cliOpdDo(args []string) error {
	fs := cmdFlags("operator do")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 1 || len(pos) > 3 {
		return usageErr("operator do")
	}
	list := flagBool(fs, "list") || len(pos) == 1
	stack, frame, action := pos[0], "", ""
	switch {
	case list && len(pos) > 2:
		return errUsage{"--list takes STACK [FRAME] and no action"}
	case list:
		frame = at(pos, 1)
	case len(pos) == 3:
		frame, action = pos[1], pos[2]
	default:
		action = pos[1]
	}
	set, err := opdCLISet(flagList(fs, "set"))
	if err != nil {
		return err
	}
	asJSON := flagBool(fs, "json")
	return withDBCanvas(func(c ctl) error {
		t, err := c.findK8s(stack, frame)
		if err != nil {
			return err
		}
		raw, err := c.raw("GET", t.opd("do", nil), nil)
		if err != nil {
			return err
		}
		if list && asJSON {
			return opdCLIPrint(raw)
		}
		var d struct {
			Actions []opdCLIAction `json:"actions"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return err
		}
		if list {
			opdCLIActions(os.Stdout, d.Actions)
			return nil
		}
		var ids []string
		var found *opdCLIAction
		for i := range d.Actions {
			ids = append(ids, d.Actions[i].ID)
			if strings.EqualFold(d.Actions[i].ID, action) {
				found = &d.Actions[i]
			}
		}
		if found == nil {
			return fmt.Errorf("there is no action %q; there are: %s", action, strings.Join(ids, ", "))
		}
		var known []string
		for _, f := range found.fields() {
			known = append(known, f.Name)
		}
		for k := range set {
			if len(known) > 0 && !slices.Contains(known, k) {
				return errUsage{fmt.Sprintf("%s takes no %q; it takes: %s", found.ID, k, strings.Join(known, ", "))}
			}
		}
		body := map[string]any{"src": t.Src, "action": found.ID, "args": set}
		praw, err := c.raw("POST", t.opd("do/preview", nil), body)
		if err != nil {
			return err
		}
		if flagBool(fs, "dry-run") && asJSON {
			return opdCLIPrint(praw)
		}
		var p opdCLIPreview
		if err := json.Unmarshal(praw, &p); err != nil {
			return err
		}
		w := io.Writer(os.Stdout)
		if asJSON {
			w = os.Stderr
		}
		if p.Says != "" {
			fmt.Fprintln(w, p.Says)
		}
		if s := opdCLIWord(map[string]any{"changes": p.Changes}, "changes"); s != "" && s != p.Says {
			fmt.Fprintln(w, s)
		}
		for _, l := range p.Then {
			fmt.Fprintln(w, "Then "+k8sCLIText(l, 0))
		}
		if p.Warn != "" {
			fmt.Fprintln(w, "Note: "+p.Warn)
		}
		for _, l := range p.Kubectl {
			fmt.Fprintln(w, "  "+l)
		}
		if flagBool(fs, "dry-run") {
			return nil
		}
		if !flagBool(fs, "yes") && !opdCLIAsk("Run this on "+t.Label+"?") {
			return errOpdNo
		}
		out, err := c.raw("POST", t.opd("do/run", nil), body)
		if err != nil {
			return err
		}
		if asJSON {
			return opdCLIPrint(out)
		}
		var m map[string]any
		json.Unmarshal(out, &m)
		fmt.Println(firstNonEmpty(opdCLIWord(m, "says", "did", "message"), "Done."))
		return nil
	})
}

func opdCLIActions(w io.Writer, l []opdCLIAction) {
	var rows [][]string
	for _, a := range l {
		var fields []string
		for _, f := range a.fields() {
			s := f.Name
			if now := opdCLIAny(f.Now, f.Current); now != "" {
				s += " (now " + now + ")"
			}
			fields = append(fields, s)
		}
		about := firstNonEmpty(a.Says, a.Label)
		if a.Why != "" {
			about = "not now: " + a.Why
		}
		rows = append(rows, []string{a.ID, firstNonEmpty(k8sCLIText(strings.Join(fields, ", "), 80), "-"), k8sCLIText(about, 140)})
	}
	if len(rows) == 0 {
		fmt.Fprintln(w, "Nothing can be done to this operator from here.")
		return
	}
	cliTable(w, false, []string{"ACTION", "--set", "WHAT IT CHANGES"}, rows)
}

func opdCLIAny(l ...any) string {
	for _, v := range l {
		if v != nil {
			if s := fmt.Sprint(v); s != "" {
				return s
			}
		}
	}
	return ""
}

// ---------------------------------------------------------------- make, unmake

func cliOpdMake(args []string) error   { return opdCLIMake("operator make", "make", args) }
func cliOpdUnmake(args []string) error { return opdCLIMake("operator unmake", "unmake", args) }

// opdCLIProgress is how far making is, as GET make says it.
type opdCLIProgress struct {
	Making bool     `json:"making"`
	Status string   `json:"status"` // running | done | failed, "" when nothing was started
	Phase  string   `json:"phase"`
	Pct    int      `json:"pct"`
	Error  string   `json:"error"`
	Log    []string `json:"log"`
}

func opdCLIMake(name, what string, args []string) error {
	fs, stack, frame, _, err := opdCLIArgs(name, args, 0)
	if err != nil {
		return err
	}
	asJSON, wait := flagBool(fs, "json"), flagDuration(fs, "timeout")
	return withDBCanvas(func(c ctl) error {
		t, err := c.findK8s(stack, frame)
		if err != nil {
			return err
		}
		about := "This builds the operator from its source and restarts its pod under the debugger. Probes and leader election are off until it is undone."
		if what == "unmake" {
			about = "This puts the operator's release build back and restarts its pod."
		}
		if !flagBool(fs, "yes") {
			fmt.Fprintln(os.Stderr, about+" The databases go on.")
			if !opdCLIAsk("Go on with " + t.Label + "?") {
				return errOpdNo
			}
		}
		body := map[string]any{"src": t.Src}
		if what == "make" && flagString(fs, "deployment") != "" {
			body["deployment"] = flagString(fs, "deployment")
		}
		raw, err := c.raw("POST", t.opd(what, nil), body)
		if err != nil {
			return err
		}
		if flagBool(fs, "no-wait") {
			if asJSON {
				return opdCLIPrint(raw)
			}
			fmt.Println("Started. dbcanvas operator ls shows when it is ready.")
			return nil
		}
		limit := time.Now().Add(wait)
		last := ""
		for {
			if raw, err = c.raw("GET", t.opd("make", nil), nil); err != nil {
				return err
			}
			var p opdCLIProgress
			if err := json.Unmarshal(raw, &p); err != nil {
				return err
			}
			if p.Phase != last && p.Phase != "" {
				fmt.Fprintf(os.Stderr, "%3d %%  %s\n", p.Pct, p.Phase)
				last = p.Phase
			}
			if !p.Making && p.Status != "running" {
				if asJSON {
					if err := opdCLIPrint(raw); err != nil {
						return err
					}
				}
				if p.Status == "failed" {
					for _, l := range p.Log[max(0, len(p.Log)-10):] {
						fmt.Fprintln(os.Stderr, "  "+l)
					}
					return errors.New(firstNonEmpty(p.Error, "it failed"))
				}
				if !asJSON {
					fmt.Println(map[string]string{"make": "The operator of " + t.Label + " runs under the debugger.", "unmake": "The operator of " + t.Label + " runs its release build again."}[what])
				}
				return nil
			}
			if time.Now().After(limit) {
				fmt.Fprintln(os.Stderr, "dbcanvas: not ready in time; it goes on without this command")
				return errExit{3}
			}
			time.Sleep(opdCLIPoll)
		}
	})
}

// ---------------------------------------------------------------- report

func cliOpdReport(args []string) error {
	fs, stack, frame, _, err := opdCLIArgs("operator report", args, 0)
	if err != nil {
		return err
	}
	q, endpoint, n := url.Values{}, "session/report", 0
	for _, x := range [][3]string{{"pass", "pass/report", "id"}, {"stop", "stop/report", "n"}, {"snapshot", "pass/report", "id"}} {
		if v := flagString(fs, x[0]); v != "" {
			n++
			if x[0] == "snapshot" {
				v = "snapshot:" + strings.TrimPrefix(v, "snapshot:")
			}
			endpoint = x[1]
			q.Set(x[2], v)
		}
	}
	if n > 1 {
		return errUsage{"name one of --pass, --stop and --snapshot, or none for the whole session"}
	}
	return withDBCanvas(func(c ctl) error {
		t, err := c.findK8s(stack, frame)
		if err != nil {
			return err
		}
		b, err := c.raw("GET", t.opd(endpoint, q), nil)
		if err != nil {
			return err
		}
		if flagBool(fs, "json") {
			return printJSON(map[string]any{"src": t.Src, "markdown": string(b)})
		}
		return opdCLIWrite(flagString(fs, "o"), b)
	})
}

func opdCLIWrite(name string, b []byte) error {
	if name == "" || name == "-" {
		_, err := os.Stdout.Write(b)
		return err
	}
	if err := os.WriteFile(name, b, 0o600); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Wrote %s (%s).\n", name, fmtBytes(int64(len(b))))
	return nil
}

// ---------------------------------------------------------------- markers

func cliOpdMarkers(args []string) error {
	fs, stack, frame, _, err := opdCLIArgs("operator markers", args, 0)
	if err != nil {
		return err
	}
	file, out := flagString(fs, "import"), flagString(fs, "o")
	if file != "" && out != "" {
		return errUsage{"-o writes the markers and --import reads them: one at a time"}
	}
	var yaml []byte
	if file == "-" {
		yaml, err = io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
	} else if file != "" {
		yaml, err = os.ReadFile(file)
	}
	if err != nil {
		return err
	}
	return withDBCanvas(func(c ctl) error {
		t, err := c.findK8s(stack, frame)
		if err != nil {
			return err
		}
		if file == "" {
			b, err := c.raw("GET", t.opd("markers/export", nil), nil)
			if err != nil {
				return err
			}
			if flagBool(fs, "json") {
				return printJSON(map[string]any{"src": t.Src, "yaml": string(b)})
			}
			return opdCLIWrite(out, b)
		}
		raw, err := c.raw("POST", t.opd("markers/import", nil), map[string]any{"src": t.Src, "yaml": string(yaml)})
		if err != nil {
			return err
		}
		if flagBool(fs, "json") {
			return opdCLIPrint(raw)
		}
		var d struct {
			Added    int      `json:"added"`
			Warnings []string `json:"warnings"`
			Skipped  []struct {
				Func string `json:"func"`
				Why  string `json:"why"`
			} `json:"skipped"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return err
		}
		fmt.Printf("%d %s added to the session of %s.\n", d.Added, plural(d.Added, "marker", "markers"), t.Label)
		for _, w := range d.Warnings {
			fmt.Fprintln(os.Stderr, "note:", k8sCLIText(w, 0))
		}
		for _, x := range d.Skipped {
			fmt.Fprintf(os.Stderr, "note: %s was left out: %s\n", k8sCLIText(x.Func, 0), k8sCLIText(x.Why, 0))
		}
		return nil
	})
}
