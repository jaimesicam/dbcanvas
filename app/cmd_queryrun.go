package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"
	"time"

	"sigs.k8s.io/yaml"
)

// cmd_queryrun.go — `dbcanvas queryrun`: a Query Runner scenario from the command line. The
// run's expectations give the exit status, so a reproduction is a file and a line in a
// script (or a KB article):
//
//	0 every expectation passed · 1 one failed · 2 the run could not start or failed

func cliQueryRun(args []string) error {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "presets", "scenarios":
		return cliQueryRunPresets(args)
	case "show":
		return cliQueryRunShow(args)
	case "run":
		return cliQueryRunRun(args)
	}
	return errUsage{"usage: dbcanvas queryrun presets|show|run … (dbcanvas help lists their arguments)"}
}

func cliQueryRunPresets(args []string) error {
	fs := cmdFlags("queryrun presets")
	if _, err := parseInterspersed(fs, args); err != nil {
		return flagErr(err)
	}
	return withDBCanvas(func(c ctl) error {
		b, err := c.raw("GET", "/api/queryrun/scenarios", nil)
		if err != nil {
			return err
		}
		if flagBool(fs, "json") {
			_, err := os.Stdout.Write(b)
			return err
		}
		var list []qrScenarioEntry
		if err := json.Unmarshal(b, &list); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tKIND\tFOR\tCARDS\tUP TO\tTITLE")
		for _, s := range list {
			kind := "yours"
			if s.Preset {
				kind = "preset"
			}
			engines := strings.Join(s.Engines, " ")
			if engines == "" {
				engines = "-"
			}
			title := s.Title
			if s.Problem != "" {
				title += " (does not parse: " + s.Problem + ")"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%ds\t%s\n", s.Name, kind, engines, strings.Join(s.Labels, ", "), s.DurationS, title)
		}
		return tw.Flush()
	})
}

func cliQueryRunShow(args []string) error {
	fs := cmdFlags("queryrun show")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usageErr("queryrun show")
	}
	return withDBCanvas(func(c ctl) error {
		b, err := c.raw("GET", "/api/queryrun/scenarios/"+url.PathEscape(pos[0])+"?format=yaml", nil)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(b)
		return err
	})
}

// qrCLIScenario reads FILE|NAME as a generic JSON object, so fields this command does not
// know (evidence, faults) reach the server as they were written.
func qrCLIScenario(c ctl, ref string) (map[string]any, error) {
	var src []byte
	switch {
	case ref == "-":
		b, err := readAllStdin()
		if err != nil {
			return nil, err
		}
		src = b
	case strings.ContainsAny(ref, "/.") || fileExists(ref):
		b, err := os.ReadFile(ref)
		if err != nil {
			return nil, err
		}
		src = b
	default:
		b, err := c.raw("GET", "/api/queryrun/scenarios/"+url.PathEscape(ref)+"?format=yaml", nil)
		if err != nil {
			return nil, err
		}
		src = b
	}
	j, err := yaml.YAMLToJSON(src)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", ref, err)
	}
	var sc map[string]any
	if err := json.Unmarshal(j, &sc); err != nil {
		return nil, fmt.Errorf("%s: not a scenario: %v", ref, err)
	}
	return sc, nil
}

// qrCLITarget resolves STACK/NODE to a stack id and a node id.
func qrCLITarget(c ctl, ref string) (int64, string, error) {
	i := strings.LastIndex(ref, "/")
	if i <= 0 || i == len(ref)-1 {
		return 0, "", fmt.Errorf("%q: give the server as STACK/NODE", ref)
	}
	st, err := c.findStack(ref[:i])
	if err != nil {
		return 0, "", err
	}
	n, err := c.findNode(st, ref[i+1:])
	if err != nil {
		return 0, "", err
	}
	return st.ID, n.ID, nil
}

func cliQueryRunRun(args []string) error {
	fs := cmdFlags("queryrun run")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usageErr("queryrun run")
	}
	quiet, asJSON := flagBool(fs, "quiet"), flagBool(fs, "json")
	code := 0
	err = withDBCanvas(func(c ctl) error {
		sc, err := qrCLIScenario(c, pos[0])
		if err != nil {
			return err
		}
		perCard := map[string][2]any{}
		for _, kv := range flagList(fs, "card") {
			id, ref, ok := strings.Cut(kv, "=")
			if !ok {
				return fmt.Errorf("--card %q: give it as ID=STACK/NODE", kv)
			}
			sid, nid, err := qrCLITarget(c, ref)
			if err != nil {
				return err
			}
			perCard[id] = [2]any{sid, nid}
		}
		var def *[2]any
		if s := flagString(fs, "server"); s != "" {
			sid, nid, err := qrCLITarget(c, s)
			if err != nil {
				return err
			}
			def = &[2]any{sid, nid}
		}
		cards, _ := sc["cards"].([]any)
		for _, raw := range cards {
			card, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			id, _ := card["id"].(string)
			if t, ok := perCard[id]; ok {
				card["stackId"], card["nodeId"] = t[0], t[1]
				continue
			}
			if _, has := card["nodeId"]; !has && def != nil {
				card["stackId"], card["nodeId"] = def[0], def[1]
			}
		}
		body := map[string]any{"v": 2, "scenario": sc["name"], "cards": cards}
		for _, k := range []string{"cleanupSQL", "expect", "evidence", "faults"} {
			if v, ok := sc[k]; ok {
				body[k] = v
			}
		}
		var started struct {
			RunID    string      `json:"runId"`
			Warnings []qrProblem `json:"warnings"`
		}
		if err := c.do("POST", "/api/queryrun/runs", body, &started); err != nil {
			code = 2
			return err
		}
		for _, w := range started.Warnings {
			fmt.Fprintln(os.Stderr, "warning:", qrCLIProblem(w))
		}
		// Ctrl-C stops the run (and the statements it has running) before leaving.
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt)
		defer signal.Stop(sig)
		since := 0
		var v qrRunView
		for {
			select {
			case <-sig:
				fmt.Fprintln(os.Stderr, "\nstopping the run…")
				c.raw("POST", "/api/queryrun/runs/"+started.RunID+"/stop", nil)
				signal.Stop(sig)
			case <-time.After(time.Second):
			}
			v = qrRunView{}
			if err := c.do("GET", fmt.Sprintf("/api/queryrun/runs/%s?since=%d", started.RunID, since), nil, &v); err != nil {
				code = 2
				return err
			}
			if !quiet && !asJSON {
				fmt.Println(qrCLIProgress(v))
			}
			if v.Phase == "finished" {
				break
			}
			if n := v.NowMs / 1000; int(n) > since {
				since = int(n)
			}
		}
		if asJSON {
			b, err := c.raw("GET", "/api/queryrun/runs/"+started.RunID, nil)
			if err != nil {
				return err
			}
			os.Stdout.Write(b)
		} else {
			rep, err := c.raw("GET", "/api/queryrun/runs/"+started.RunID+"/report.md", nil)
			if err != nil {
				return err
			}
			fmt.Println()
			os.Stdout.Write(rep)
		}
		_, fail := qrExpectSummary(v.Expect)
		switch {
		case v.Outcome == "failed" || v.Outcome == "stopped":
			code = 2
		case fail > 0:
			code = 1
		}
		if v.Message != "" {
			fmt.Fprintln(os.Stderr, v.Message)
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

func qrCLIProblem(p qrProblem) string {
	s := p.Message
	if p.Field != "" {
		s = p.Field + ": " + s
	}
	if p.Card != "" {
		s = p.Card + "." + s
	}
	return s
}

// qrCLIProgress is one line a second: each card's state and counts.
func qrCLIProgress(v qrRunView) string {
	if v.Phase == "starting" {
		step := "starting"
		if n := len(v.Steps); n > 0 {
			step = v.Steps[n-1]
		}
		return "… " + step
	}
	parts := []string{fmt.Sprintf("%6.1fs", float64(v.NowMs)/1000)}
	for _, c := range v.Cards {
		t := c.Totals
		s := fmt.Sprintf("%s %s %d ok", c.Label, c.Status, t.Completed)
		if t.Failed > 0 {
			s += fmt.Sprintf(" %d failed", t.Failed)
		}
		if t.Cut > 0 {
			s += fmt.Sprintf(" %d cut", t.Cut)
		}
		parts = append(parts, s)
	}
	line := strings.Join(parts, " │ ")
	if v.Phase == "finished" {
		line += " │ " + v.Outcome
	}
	return line
}
