package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// cmd_packets.go — `dbcanvas packets`: a capture recipe from the command line (spec 10.3).
// The recipe's path is bound to two nodes, GET /api/pktinspect/paths proposes its taps, the
// capture runs with the recipe's action, and its expectations give the exit status, the way
// `dbcanvas queryrun run` does:
//
//	0 every expectation was seen · 1 one was not · 2 the capture could not start or failed

func cliPackets(args []string) error {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "recipes":
		return cliPacketsRecipes(args)
	case "show":
		return cliPacketsShow(args)
	case "run":
		return cliPacketsRun(args)
	case "cleanup":
		return cliPacketsCleanup(args)
	}
	return errUsage{"usage: dbcanvas packets recipes|show|run|cleanup … (dbcanvas help lists their arguments)"}
}

func cliPacketsRecipes(args []string) error {
	fs := cmdFlags("packets recipes")
	if _, err := parseInterspersed(fs, args); err != nil {
		return flagErr(err)
	}
	return withDBCanvas(func(c ctl) error {
		b, err := c.raw("GET", "/api/pktinspect/recipes", nil)
		if err != nil {
			return err
		}
		if flagBool(fs, "json") {
			_, err := os.Stdout.Write(b)
			return err
		}
		var list []pktRecipeEntry
		if err := json.Unmarshal(b, &list); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tFOR\tPATH\tACTION\tEXPECT\tTITLE")
		for _, r := range list {
			if r.Problem != "" {
				fmt.Fprintf(tw, "%s\t-\t-\t-\t-\t(does not parse: %s)\n", r.File, r.Problem)
				continue
			}
			path := r.From + " → " + r.To
			if len(r.Include) > 0 {
				path += " + " + strings.Join(r.Include, ",")
			}
			action := r.Action
			if r.Disruptive {
				action += " (changes the cluster)"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n", r.File, strings.Join(r.Engines, " "), path, action, r.Expect, r.Name)
		}
		return tw.Flush()
	})
}

func cliPacketsShow(args []string) error {
	fs := cmdFlags("packets show")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usageErr("packets show")
	}
	return withDBCanvas(func(c ctl) error {
		b, err := c.raw("GET", "/api/pktinspect/recipes/"+url.PathEscape(pos[0])+"?format=yaml", nil)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(b)
		return err
	})
}

// pktCLIRunOpts is what `packets run` was told on its command line.
type pktCLIRunOpts struct {
	Recipe   string
	Stack    string
	From, To string
	User     string
	Password string
	TLS      bool
	Confirm  string
	Include  []string
	Seconds  int
	Quiet    bool
	JSON     bool
	// Prepare makes the directory user and database account the recipe's login needs
	// (pktprepare.go); its generated password is used for the run and printed nowhere.
	// --password is then only for a user that already existed, made by someone else.
	Prepare bool
}

// pktCLIParseRun reads `packets run`'s arguments.
func pktCLIParseRun(args []string) (pktCLIRunOpts, error) {
	fs := cmdFlags("packets run")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return pktCLIRunOpts{}, flagErr(err)
	}
	if len(pos) != 1 {
		return pktCLIRunOpts{}, usageErr("packets run")
	}
	o := pktCLIRunOpts{Recipe: pos[0], Stack: flagString(fs, "stack"), From: flagString(fs, "from"), To: flagString(fs, "to"),
		User: flagString(fs, "user"), Password: flagString(fs, "password"), TLS: flagBool(fs, "tls"),
		Confirm: flagString(fs, "confirm"), Seconds: flagInt(fs, "seconds"), Quiet: flagBool(fs, "quiet"), JSON: flagBool(fs, "json"),
		Prepare: flagBool(fs, "prepare")}

	if s := flagString(fs, "include"); s != "" {
		for _, p := range strings.Split(s, ",") {
			if p = strings.TrimSpace(p); p != "" {
				o.Include = append(o.Include, p)
			}
		}
	}
	if o.Stack == "" || o.From == "" || o.To == "" {
		return o, errUsage{"packets run needs --stack, --from and --to: " + usageLine(cliCommandByName("packets run"))}
	}
	if o.Seconds < 0 || o.Seconds > pktMaxSeconds {
		return o, errUsage{fmt.Sprintf("--seconds is 1 to %d", pktMaxSeconds)}
	}
	return o, nil
}

// pktRequireRoles is the tap role each `requires` entry of a recipe stands for.
var pktRequireRoles = map[string]string{
	"directory": pktPathDirectory, "kdc": pktPathKDC, "dns": pktPathDNS, "vault": pktPathVault,
	"proxy": pktPathProxy, "members": pktPathMember, "etcd": pktPathMember, "config": pktPathConfig, "shards": pktPathShard,
}

func pktPlanHasRole(plan pktPathPlan, role string) *pktPathTap {
	for i, t := range plan.Taps {
		if t.Role == role {
			return &plan.Taps[i]
		}
		for _, r := range t.AlsoRoles {
			if r == role {
				return &plan.Taps[i]
			}
		}
	}
	return nil
}

// pktCLIBuildStart turns a recipe and the taps proposed for its path into the capture
// request. It reaches nothing, so it is what the tests check.
func pktCLIBuildStart(rc pktRecipe, plan pktPathPlan, o pktCLIRunOpts) (pktStartBody, []string, error) {
	var warnings []string
	for _, req := range rc.Path.Requires {
		if pktPlanHasRole(plan, pktRequireRoles[req]) == nil {
			return pktStartBody{}, nil, fmt.Errorf("%s needs %s (%s) on the path, and the design of this stack has none for %s → %s",
				rc.File, req, pktPathIncludes[req], o.From, o.To)
		}
	}
	body := pktStartBody{Recipe: rc.File, Seconds: rc.Seconds}
	if o.Seconds > 0 {
		body.Seconds = o.Seconds
	}
	if body.Seconds == 0 {
		body.Seconds = 30
	}
	for _, t := range plan.Taps {
		if !t.Running {
			warnings = append(warnings, t.Label+" is not running and is left out of the capture")
			continue
		}
		body.Taps = append(body.Taps, pktTapSpec{StackID: t.StackID, NodeID: t.NodeID, Iface: t.Iface, PathFilter: t.Filter, Role: t.Role})
	}
	if len(body.Taps) < 2 {
		return body, warnings, fmt.Errorf("fewer than two running nodes on the path: nothing to follow")
	}
	server := pktPlanHasRole(plan, pktPathServer)
	front := pktPlanHasRole(plan, pktPathProxy)
	if front == nil {
		front = server
	}
	engine := ""
	if front != nil {
		engine = front.Engine
	}
	if engine != "" {
		known := false
		for _, e := range rc.Engines {
			known = known || e == engine
		}
		if !known {
			return body, warnings, fmt.Errorf("%s is for %s; %s speaks %s", rc.File, strings.Join(rc.Engines, ", "), o.To, engine)
		}
	}
	ra := rc.Action
	if ra == nil || ra.Kind == "" || ra.Kind == pktActNone {
		return body, warnings, nil
	}
	role := func(r, def string) *pktPathTap {
		if r == "" {
			r = def
		}
		if r == "database" {
			r = pktPathServer
		}
		return pktPlanHasRole(plan, r)
	}
	on := role(ra.At, pktPathClient)
	if on == nil {
		return body, warnings, fmt.Errorf("the action runs on the %s, and the path has none", pktOr(ra.At, pktPathClient))
	}
	act := &pktActionSpec{Kind: ra.Kind, Node: pktNodeRef{StackID: on.StackID, NodeID: on.NodeID}, Engine: engine,
		User: pktOr(o.User, ra.User), Password: o.Password, TLS: ra.TLS || o.TLS, Auth: ra.Auth,
		Statement: ra.statementFor(engine), Command: ra.commandFor(engine), Database: ra.databaseFor(engine),
		Follow: ra.Follow, DelayMs: ra.DelayMs, StopAfterMs: ra.StopAfterMs, TimeoutS: ra.TimeoutS,
		Disruptive: ra.Disruptive, Confirm: o.Confirm}
	if ra.Kind != pktActCommand {
		var target *pktPathTap
		if ra.Target != "" {
			target = role(ra.Target, "")
		} else {
			target = front
		}
		if target == nil {
			return body, warnings, fmt.Errorf("the action connects to the %s, and the path has none", ra.Target)
		}
		act.Target = &pktNodeRef{StackID: target.StackID, NodeID: target.NodeID}
		if target.Engine != "" {
			act.Engine = target.Engine
		}
		act.Statement, act.Database = ra.statementFor(act.Engine), ra.databaseFor(act.Engine)
	}
	if act.Disruptive && o.Confirm == "" {
		affected := on.Label
		if act.Target != nil {
			for _, t := range plan.Taps {
				if t.NodeID == act.Target.NodeID {
					affected = t.Label
				}
			}
		}
		return body, warnings, fmt.Errorf("%s changes the cluster: confirm it for this run with --confirm %s", rc.File, affected)
	}
	body.Action = act
	return body, warnings, nil
}

// pktCLIReadPassword is --password, or a line of standard input for "-".
func pktCLIReadPassword(p string) (string, error) {
	if p != "-" {
		return p, nil
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", fmt.Errorf("--password -: no line on standard input")
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func cliPacketsRun(args []string) error {
	o, err := pktCLIParseRun(args)
	if err != nil {
		return err
	}
	if o.Password, err = pktCLIReadPassword(o.Password); err != nil {
		return errUsage{err.Error()}
	}
	code := 0
	err = withDBCanvas(func(c ctl) error {
		var rc pktRecipe
		if err := c.do("GET", "/api/pktinspect/recipes/"+url.PathEscape(o.Recipe), nil, &rc); err != nil {
			return err
		}
		st, err := c.findStack(o.Stack)
		if err != nil {
			return err
		}
		from, err := c.findNode(st, o.From)
		if err != nil {
			return err
		}
		to, err := c.findNode(st, o.To)
		if err != nil {
			return err
		}
		include := o.Include
		if len(include) == 0 {
			include = rc.Path.Include
		}
		q := url.Values{"stackId": {fmt.Sprint(st.ID)}, "from": {from.ID}, "to": {to.ID}}
		if len(include) > 0 {
			q.Set("include", strings.Join(include, ","))
		}
		var plan pktPathPlan
		if err := c.do("GET", "/api/pktinspect/paths?"+q.Encode(), nil, &plan); err != nil {
			return err
		}
		var prep *pktPrepResult
		if o.Prepare {
			pr := pktPrepBody{Recipe: rc.File, StackID: st.ID, From: from.ID, To: to.ID, User: o.User, Create: true, Include: o.Include}
			var res pktPrepResult
			if err := c.do("POST", "/api/pktinspect/prepare", pr, &res); err != nil {
				code = 2
				return err
			}
			// The password is the run's, and goes no further than the start body. A user
			// Packets did not make keeps its own: --password gives it.
			if res.Password != "" {
				o.Password = res.Password
			}
			res.Password = ""
			o.User = res.LoginUser
			prep = &res
			if !o.JSON {
				fmt.Fprint(os.Stderr, pktCLIPrepText(res))
			}
			if err := pktCLIPrepBlocking(res); err != nil {
				code = 2
				return err
			}
		}
		o.From, o.To = from.Label, to.Label
		body, warnings, err := pktCLIBuildStart(rc, plan, o)
		for _, w := range append(plan.Notes, warnings...) {
			fmt.Fprintln(os.Stderr, "note:", w)
		}
		if err != nil {
			return err
		}
		if !o.Quiet && !o.JSON {
			fmt.Printf("%s: %s → %s on %s, %d taps\n", rc.Name, from.Label, to.Label, st.Name, len(body.Taps))
			for _, t := range plan.Taps {
				if t.Running {
					fmt.Printf("  %-10s %-16s %s\n", t.Role, t.Label, t.Filter)
				}
			}
		}
		var started pktCapture
		err = c.do("POST", "/api/pktinspect/captures", body, &started)
		if body.Action != nil {
			body.Action.Password = ""
		}
		o.Password = ""
		if err != nil {
			code = 2
			return err
		}
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt)
		defer signal.Stop(sig)
		var cur pktCapture
		for {
			select {
			case <-sig:
				fmt.Fprintln(os.Stderr, "\nstopping the capture…")
				c.raw("POST", "/api/pktinspect/captures/"+started.ID+"/stop", nil)
				signal.Stop(sig)
			case <-time.After(time.Second):
			}
			cur = pktCapture{}
			if err := c.do("GET", "/api/pktinspect/captures/"+started.ID, nil, &cur); err != nil {
				code = 2
				return err
			}
			if !o.Quiet && !o.JSON {
				fmt.Println(pktCLIProgress(cur))
			}
			if cur.State == "ready" || cur.State == "error" {
				break
			}
		}
		if cur.State == "error" {
			code = 2
			return fmt.Errorf("the capture failed: %s", cur.Error)
		}
		var rep pktExpectReport
		if err := c.do("GET", "/api/pktinspect/captures/"+started.ID+"/expect", nil, &rep); err != nil {
			code = 2
			return err
		}
		if o.JSON {
			doc := map[string]any{"capture": cur, "expect": rep}
			if prep != nil {
				doc["prepare"] = prep
			}
			out, _ := json.MarshalIndent(doc, "", "  ")
			os.Stdout.Write(append(out, '\n'))
		} else {
			fmt.Println()
			fmt.Print(pktCLIReport(rc, cur, rep))
		}
		if rep.Fail > 0 {
			code = 1
		}
		return nil
	})
	if err != nil {
		if code == 0 {
			code = 2
		}
		fmt.Fprintln(os.Stderr, "dbcanvas:", err)
		return errExit{code}
	}
	if code != 0 {
		return errExit{code}
	}
	return nil
}

// pktCLIProgress is one line a second: the capture's state, each tap's frames, and the
// action's state.
func pktCLIProgress(c pktCapture) string {
	parts := []string{c.State}
	for _, t := range c.Taps {
		// The node's own count only arrives when tcpdump exits; while it runs, the frames
		// decoded so far are the count.
		parts = append(parts, fmt.Sprintf("%s %d", t.Label, max(t.NodePackets, t.Packets)))
	}
	if a := c.Action; a != nil {
		parts = append(parts, "action "+a.State)
	}
	return strings.Join(parts, " │ ")
}

// pktCLIReport is the report printed at the end: the capture, the action, and every
// expectation, expected against seen.
func pktCLIReport(rc pktRecipe, c pktCapture, rep pktExpectReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", rc.Name)
	fmt.Fprintf(&b, "Capture %s: %d frames across %d taps (%s).\n", c.ID, c.Summary.Packets, len(c.Taps), c.Label)
	if a := c.Action; a != nil {
		fmt.Fprintf(&b, "\nAction on %s: %s\n", a.Node, a.Command)
		dur := ""
		if a.EndedAt > 0 && a.StartedAt > 0 {
			dur = fmt.Sprintf(" after %.0f ms", (a.EndedAt-a.StartedAt)*1000)
		}
		fmt.Fprintf(&b, "  %s, exit %d%s\n", a.State, a.Exit, dur)
		if a.Error != "" {
			fmt.Fprintf(&b, "  %s\n", a.Error)
		}
		if out := strings.TrimSpace(a.Output); out != "" {
			for _, l := range strings.Split(out, "\n") {
				fmt.Fprintf(&b, "  | %s\n", l)
			}
		}
		if len(a.SecretSeenAt) > 0 {
			fmt.Fprintf(&b, "  the password crossed the wire in the clear: seen at %s\n", strings.Join(a.SecretSeenAt, ", "))
		}
	}
	fmt.Fprintf(&b, "\nExpected against seen (%d of %d seen):\n", rep.Pass, rep.Pass+rep.Fail)
	for _, r := range rep.Results {
		mark := "✗"
		switch r.State {
		case "pass":
			mark = "✓"
		case "unknown":
			mark = "?"
		}
		approx := ""
		if r.Approximate {
			approx = " (from packets)"
		}
		fmt.Fprintf(&b, "  %s %s\n      seen: %s%s\n", mark, r.Expect, r.Seen, approx)
	}
	var hosts []string
	for _, h := range c.Hosts {
		if h.Name != "" {
			hosts = append(hosts, h.Name+" "+h.IP)
		}
	}
	sort.Strings(hosts)
	if len(hosts) > 0 {
		fmt.Fprintf(&b, "\nHosts: %s\n", strings.Join(hosts, ", "))
	}
	fmt.Fprintf(&b, "\nOpen it on the Packets page, capture %s.\n", c.ID)
	return b.String()
}

// pktCLIPrepText is what --prepare and packets cleanup print: each thing the login needs
// and its state. It never holds a password.
func pktCLIPrepText(res pktPrepResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "prepare %s for %s (%s, %s):\n", res.User, res.Recipe, res.Engine, res.Auth)
	for _, it := range res.Items {
		line := fmt.Sprintf("  %-8s %s", it.State, it.What)
		if it.Node != "" {
			line += " on " + it.Node
		}
		if it.Note != "" {
			line += ": " + it.Note
		}
		fmt.Fprintln(&b, line)
	}
	for _, n := range res.Notes {
		fmt.Fprintln(&b, "  note:", n)
	}
	if len(res.Removable) > 0 {
		fmt.Fprintf(&b, "  made by Packets, removed by `dbcanvas packets cleanup %s` with the same --stack, --from, --to and --user\n", res.Recipe)
	}
	return b.String()
}

// pktCLIPrepBlocking is the error that stops a run after --prepare: something the login
// needs is missing and could not be made.
func pktCLIPrepBlocking(res pktPrepResult) error {
	var bad []string
	for _, it := range res.Items {
		if it.State == "cannot" || it.State == "error" || it.State == "missing" {
			bad = append(bad, it.What)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return fmt.Errorf("the login cannot pass yet: %s (see above)", strings.Join(bad, "; "))
}

// cliPacketsCleanup removes what --prepare (or the page's Prepare) made for a recipe's
// login: only what carries the Packets label.
func cliPacketsCleanup(args []string) error {
	fs := cmdFlags("packets cleanup")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usageErr("packets cleanup")
	}
	stack, fromN, toN := flagString(fs, "stack"), flagString(fs, "from"), flagString(fs, "to")
	if stack == "" || fromN == "" || toN == "" {
		return errUsage{"packets cleanup needs --stack, --from and --to: " + usageLine(cliCommandByName("packets cleanup"))}
	}
	return withDBCanvas(func(c ctl) error {
		st, err := c.findStack(stack)
		if err != nil {
			return err
		}
		from, err := c.findNode(st, fromN)
		if err != nil {
			return err
		}
		to, err := c.findNode(st, toN)
		if err != nil {
			return err
		}
		var res pktPrepResult
		if err := c.do("POST", "/api/pktinspect/prepare/cleanup", pktPrepBody{Recipe: pos[0], StackID: st.ID, From: from.ID, To: to.ID,
			User: flagString(fs, "user")}, &res); err != nil {
			return err
		}
		if flagBool(fs, "json") {
			out, _ := json.MarshalIndent(res, "", "  ")
			_, err := os.Stdout.Write(append(out, '\n'))
			return err
		}
		fmt.Print(pktCLIPrepText(res))
		return nil
	})
}
