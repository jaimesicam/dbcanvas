package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"sigs.k8s.io/yaml"
)

// cmd_perfsim.go — `dbcanvas perfsim`: Performance Sim from the command line.
// Scenarios run unattended and end with an exit status, so a performance test
// is a file in a repository and a line in a script.
//
//	0 passed · 1 failed · 3 aborted · 4 invalid (the run proves nothing) · 5 stopped

func cliPerfSim(args []string) error {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "scenarios":
		return cliPerfSimScenarios(args)
	case "show":
		return cliPerfSimShow(args)
	case "run":
		return cliPerfSimRun(args)
	case "check":
		return cliPerfSimCheck(args)
	case "status":
		return cliPerfSimStatus(args)
	case "stop":
		return cliPerfSimStop(args)
	case "runs":
		return cliPerfSimRuns(args)
	case "export":
		return cliPerfSimExport(args)
	case "report":
		return cliPerfSimReport(args)
	case "compare":
		return cliPerfSimCompare(args)
	}
	return errUsage{"usage: dbcanvas perfsim scenarios|show|run|check|status|stop|runs|export|report|compare … (dbcanvas help lists their arguments)"}
}

// perfSimBase is the API prefix of one sim.
func perfSimBase(st Stack, n stackNode) string {
	return fmt.Sprintf("/api/stacks/%d/nodes/%s/perfsim", st.ID, url.PathEscape(n.ID))
}

// findSim resolves STACK and the optional SIM: the stack's only Performance
// Sim when SIM is not given.
func (c ctl) findSim(stack, sim string) (Stack, stackNode, error) {
	st, err := c.findStack(stack)
	if err != nil {
		return st, stackNode{}, err
	}
	if sim != "" {
		n, err := c.findNode(st, sim)
		return st, n, err
	}
	var d struct {
		Design struct {
			Nodes []struct {
				ID    string `json:"id"`
				Label string `json:"label"`
				Type  string `json:"type"`
			} `json:"nodes"`
		} `json:"design"`
	}
	if err := c.do("GET", fmt.Sprintf("/api/stacks/%d", st.ID), nil, &d); err != nil {
		return st, stackNode{}, err
	}
	var sims []stackNode
	for _, n := range d.Design.Nodes {
		if n.Type == "perfsim" {
			sims = append(sims, stackNode{n.ID, n.Label})
		}
	}
	switch len(sims) {
	case 0:
		return st, stackNode{}, fmt.Errorf("%s has no Performance Sim node", st.Name)
	case 1:
		return st, sims[0], nil
	}
	var labels []string
	for _, s := range sims {
		labels = append(labels, s.Label)
	}
	return st, stackNode{}, fmt.Errorf("%s has several Performance Sims (%s): name one", st.Name, strings.Join(labels, ", "))
}

func cliPerfSimScenarios(args []string) error {
	fs := cmdFlags("perfsim scenarios")
	if _, err := parseInterspersed(fs, args); err != nil {
		return flagErr(err)
	}
	return withDBCanvas(func(c ctl) error {
		b, err := c.raw("GET", "/api/perfsim/scenarios", nil)
		if err != nil {
			return err
		}
		if flagBool(fs, "json") {
			_, err := os.Stdout.Write(b)
			return err
		}
		var list []perfSimLibEntry
		if err := json.Unmarshal(b, &list); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tFOR\tNEEDS\tTITLE")
		for _, s := range list {
			var vars []string
			for k := range s.Vars {
				vars = append(vars, k)
			}
			sort.Strings(vars)
			needs := strings.Join(vars, ", ")
			if needs == "" {
				needs = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", s.Name, strings.Join(append(s.Engines, s.Topologies...), " "), needs, s.Title)
		}
		return tw.Flush()
	})
}

func cliPerfSimShow(args []string) error {
	fs := cmdFlags("perfsim show")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usageErr("perfsim show")
	}
	return withDBCanvas(func(c ctl) error {
		b, err := c.raw("GET", "/api/perfsim/scenarios/"+url.PathEscape(pos[0]), nil)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(b)
		return err
	})
}

// perfSimScenarioArg reads --scenario: a file (- for standard input), or the
// name of a built-in scenario. It returns the body to send and the query.
func perfSimScenarioArg(ref string, sets []string) (any, string, error) {
	q := url.Values{}
	for _, s := range sets {
		q.Add("set", s)
	}
	var src []byte
	switch {
	case ref == "-":
		b, err := readAllStdin()
		if err != nil {
			return nil, "", err
		}
		src = b
	case strings.ContainsAny(ref, "/.") || fileExists(ref):
		b, err := os.ReadFile(ref)
		if err != nil {
			return nil, "", err
		}
		src = b
	default:
		q.Set("library", ref)
		return nil, "?" + q.Encode(), nil
	}
	j, err := yaml.YAMLToJSON(src)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %v", ref, err)
	}
	enc := ""
	if len(q) > 0 {
		enc = "?" + q.Encode()
	}
	return json.RawMessage(j), enc, nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func readAllStdin() ([]byte, error) {
	var b strings.Builder
	buf := make([]byte, 32<<10)
	for {
		n, err := os.Stdin.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
		if b.Len() > 1<<20 {
			return nil, fmt.Errorf("the scenario on standard input is over 1 MiB")
		}
	}
	return []byte(b.String()), nil
}

func cliPerfSimCheck(args []string) error {
	fs := cmdFlags("perfsim check")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 1 || len(pos) > 2 || flagString(fs, "scenario") == "" {
		return usageErr("perfsim check")
	}
	return withDBCanvas(func(c ctl) error {
		st, n, err := c.findSim(pos[0], at(pos, 1))
		if err != nil {
			return err
		}
		body, q, err := perfSimScenarioArg(flagString(fs, "scenario"), flagList(fs, "set"))
		if err != nil {
			return err
		}
		if _, err := c.raw("POST", perfSimBase(st, n)+"/scenarios/check"+q, perfSimBodyOrEmpty(body)); err != nil {
			return err
		}
		fmt.Println("ok: the scenario is valid for", n.Label)
		return nil
	})
}

func perfSimBodyOrEmpty(b any) any {
	if b == nil {
		return map[string]any{}
	}
	return b
}

func at(s []string, i int) string {
	if i < len(s) {
		return s[i]
	}
	return ""
}

// perfSimResult is the part of a scenario result the command prints.
type perfSimResult struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Why    string `json:"why"`
	Start  int64  `json:"start"`
	End    int64  `json:"end"`
	Seed   uint64 `json:"seed"`
	Step   int    `json:"step"`
	Steps  []struct {
		Index  int    `json:"index"`
		What   string `json:"what"`
		Status string `json:"status"`
		Note   string `json:"note"`
	} `json:"steps"`
	Expect []struct {
		Step   int      `json:"step"`
		Metric string   `json:"metric"`
		Want   string   `json:"want"`
		Got    *float64 `json:"got"` // null when the value never came (Never) or is undefined
		Never  bool     `json:"never"`
		Unit   string   `json:"unit"`
		OK     bool     `json:"ok"`
		Err    string   `json:"err"`
	} `json:"expect"`
	RunID string `json:"runId"`
}

func perfSimExitCode(status string) int {
	switch status {
	case "passed":
		return 0
	case "failed":
		return 1
	case "aborted":
		return 3
	case "invalid":
		return 4
	}
	return 5
}

func cliPerfSimRun(args []string) error {
	fs := cmdFlags("perfsim run")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 1 || len(pos) > 2 || flagString(fs, "scenario") == "" {
		return usageErr("perfsim run")
	}
	return withDBCanvas(func(c ctl) error {
		st, n, err := c.findSim(pos[0], at(pos, 1))
		if err != nil {
			return err
		}
		body, q, err := perfSimScenarioArg(flagString(fs, "scenario"), flagList(fs, "set"))
		if err != nil {
			return err
		}
		var res perfSimResult
		if err := c.do("POST", perfSimBase(st, n)+"/scenarios/run"+q, perfSimBodyOrEmpty(body), &res); err != nil {
			return err
		}
		if !flagBool(fs, "wait") {
			if flagBool(fs, "json") {
				return printJSON(res)
			}
			fmt.Printf("scenario %q started on %s (seed %d); `dbcanvas perfsim status %s %s` follows it\n", res.Name, n.Label, res.Seed, st.Name, n.Label)
			return nil
		}
		fi, _ := os.Stderr.Stat()
		tty := fi != nil && fi.Mode()&os.ModeCharDevice != 0
		printed, blank := 0, 0
		for {
			// A fresh value each time: an answer that decodes to nothing must
			// not leave the last one standing, which would wait forever.
			var cur perfSimResult
			if err := c.do("GET", perfSimBase(st, n)+"/scenarios/current", nil, &cur); err != nil {
				return err
			}
			if cur.Status == "" {
				if blank++; blank >= 5 {
					return fmt.Errorf("the sim gave no answer about the scenario five times running; `dbcanvas perfsim status %s %s` shows what it is doing", st.Name, n.Label)
				}
				time.Sleep(2 * time.Second)
				continue
			}
			blank = 0
			res = cur
			if !flagBool(fs, "json") {
				for ; printed < len(res.Steps); printed++ {
					s := res.Steps[printed]
					if s.Status == "waiting" && res.Status == "running" {
						break
					}
					line := fmt.Sprintf("step %d: %s — %s", s.Index, s.What, s.Status)
					if s.Note != "" {
						line += " (" + s.Note + ")"
					}
					if tty {
						fmt.Fprint(os.Stderr, "\r\033[K")
					}
					fmt.Println(line)
				}
			}
			if res.Status != "running" {
				break
			}
			if tty {
				fmt.Fprintf(os.Stderr, "\r\033[K%s · %s · step %d", res.Name, fmtPerfSimElapsed(res.Start), res.Step)
			}
			time.Sleep(2 * time.Second)
		}
		if tty {
			fmt.Fprint(os.Stderr, "\r\033[K")
		}
		if flagBool(fs, "json") {
			if err := printJSON(res); err != nil {
				return err
			}
		} else {
			printPerfSimResult(res)
		}
		if code := perfSimExitCode(res.Status); code != 0 {
			return errExit{code}
		}
		return nil
	})
}

func fmtPerfSimElapsed(start int64) string {
	return (time.Duration(time.Now().Unix()-start) * time.Second).String()
}

func printPerfSimResult(res perfSimResult) {
	for _, e := range res.Expect {
		mark := "ok  "
		if !e.OK {
			mark = "FAIL"
		}
		where := "end"
		if e.Step > 0 {
			where = fmt.Sprintf("step %d", e.Step)
		}
		got := "—"
		switch {
		case e.Err != "":
			got = e.Err
		case e.Never:
			got = "never"
		case e.Got != nil:
			got = fmt.Sprintf("%.4g%s", *e.Got, e.Unit)
		}
		fmt.Printf("%s %-8s %s %s  (got %s)\n", mark, where, e.Metric, e.Want, got)
	}
	line := fmt.Sprintf("%s: %s in %s, seed %d", res.Name, res.Status, time.Duration(res.End-res.Start)*time.Second, res.Seed)
	if res.Why != "" {
		line += " — " + res.Why
	}
	fmt.Println(line)
	if res.RunID != "" {
		fmt.Println("run", res.RunID, "(dbcanvas perfsim export … "+res.RunID+" keeps it as a file)")
	}
}

func cliPerfSimStatus(args []string) error {
	fs := cmdFlags("perfsim status")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageErr("perfsim status")
	}
	return withDBCanvas(func(c ctl) error {
		st, n, err := c.findSim(pos[0], at(pos, 1))
		if err != nil {
			return err
		}
		now := time.Now().Unix() - 10
		b, err := c.raw("GET", fmt.Sprintf("%s/state?since=%d", perfSimBase(st, n), now), nil)
		if err != nil {
			return err
		}
		if flagBool(fs, "json") {
			_, err := os.Stdout.Write(b)
			return err
		}
		var s struct {
			Ready bool `json:"ready"`
			Info  struct {
				Name, Engine, Flavor, Version, Topology, Writer string
			} `json:"info"`
			Version  string `json:"version"`
			Workload struct {
				Model   string  `json:"model"`
				Threads int     `json:"threads"`
				Rate    float64 `json:"rate"`
				Pool    int     `json:"pool"`
				Profile string  `json:"profile"`
				Seed    uint64  `json:"seed"`
			} `json:"workload"`
			Points []struct {
				WQ, RQ, P99, Max, Errs float64
				Lag                    map[string]float64
			} `json:"points"`
			Active []struct {
				Label string `json:"label"`
				Start int64  `json:"start"`
			} `json:"active"`
			Scenario *perfSimResult `json:"scenario"`
			LastErr  string         `json:"lastErr"`
		}
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if !s.Ready {
			fmt.Printf("%s: not connected to its database yet\n", n.Label)
			return nil
		}
		fmt.Printf("%s → %s (%s %s %s, %s), writer %s; sim %s\n", n.Label, s.Info.Name, s.Info.Engine, s.Info.Flavor, s.Info.Version, s.Info.Topology, s.Info.Writer, s.Version)
		if s.Workload.Model == "open" {
			fmt.Printf("workload: %s, open, %.0f/s, pool %d, seed %d\n", s.Workload.Profile, s.Workload.Rate, s.Workload.Pool, s.Workload.Seed)
		} else {
			fmt.Printf("workload: %s, closed, %d workers, seed %d\n", s.Workload.Profile, s.Workload.Threads, s.Workload.Seed)
		}
		if k := len(s.Points); k > 0 {
			p := s.Points[k-1]
			lag := 0.0
			for _, v := range p.Lag {
				if v > lag {
					lag = v
				}
			}
			fmt.Printf("last second: %.0f writes/s, %.0f reads/s, p99 %.1f ms, max %.1f ms, %.0f errors/s, lag %.1f s\n", p.WQ, p.RQ, p.P99, p.Max, p.Errs, lag)
		}
		for _, a := range s.Active {
			fmt.Printf("on: %s for %s\n", a.Label, fmtPerfSimElapsed(a.Start))
		}
		if s.Scenario != nil {
			fmt.Printf("scenario %q: %s (step %d)\n", s.Scenario.Name, s.Scenario.Status, s.Scenario.Step)
		}
		if s.LastErr != "" {
			fmt.Println("last workload error:", s.LastErr)
		}
		return nil
	})
}

func cliPerfSimStop(args []string) error {
	fs := cmdFlags("perfsim stop")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageErr("perfsim stop")
	}
	return withDBCanvas(func(c ctl) error {
		st, n, err := c.findSim(pos[0], at(pos, 1))
		if err != nil {
			return err
		}
		_, serr := c.raw("POST", perfSimBase(st, n)+"/scenarios/stop", map[string]any{})
		var out struct {
			Stopped int `json:"stopped"`
		}
		if err := c.do("POST", perfSimBase(st, n)+"/stop-all", map[string]any{}, &out); err != nil {
			return err
		}
		if serr == nil {
			fmt.Println("scenario stopped")
		}
		fmt.Printf("%d stressor(s) released\n", out.Stopped)
		return nil
	})
}

func cliPerfSimRuns(args []string) error {
	fs := cmdFlags("perfsim runs")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageErr("perfsim runs")
	}
	return withDBCanvas(func(c ctl) error {
		st, n, err := c.findSim(pos[0], at(pos, 1))
		if err != nil {
			return err
		}
		b, err := c.raw("GET", perfSimBase(st, n)+"/runs", nil)
		if err != nil {
			return err
		}
		if flagBool(fs, "json") {
			_, err := os.Stdout.Write(b)
			return err
		}
		var list []perfSimRunSummary
		if err := json.Unmarshal(b, &list); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tSTARTED\tLENGTH\tRESULT\tP99\tMAX\tPEAK LAG\tNAME")
		for _, r := range list {
			res := r.Result
			if res == "" {
				res = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%.1f ms\t%.0f ms\t%.1f s\t%s\n", r.ID, time.Unix(r.Start, 0).Format("2006-01-02 15:04"),
				time.Duration(r.End-r.Start)*time.Second, res, r.P99, r.MaxMs, r.PeakLag, r.Name)
		}
		return tw.Flush()
	})
}

func cliPerfSimExport(args []string) error {
	fs := cmdFlags("perfsim export")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 2 || len(pos) > 3 {
		return usageErr("perfsim export")
	}
	stack, sim, rid := pos[0], "", pos[len(pos)-1]
	if len(pos) == 3 {
		sim = pos[1]
	}
	return withDBCanvas(func(c ctl) error {
		st, n, err := c.findSim(stack, sim)
		if err != nil {
			return err
		}
		b, err := c.raw("GET", perfSimBase(st, n)+"/runs/"+url.PathEscape(rid), nil)
		if err != nil {
			return err
		}
		out := flagString(fs, "o")
		if out == "" || out == "-" {
			_, err := os.Stdout.Write(b)
			return err
		}
		if err := os.WriteFile(out, b, 0o600); err != nil {
			return err
		}
		fmt.Printf("run %s written to %s (%d bytes)\n", rid, out, len(b))
		return nil
	})
}

func cliPerfSimReport(args []string) error {
	fs := cmdFlags("perfsim report")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 2 || len(pos) > 3 {
		return usageErr("perfsim report")
	}
	stack, sim, rid := pos[0], "", pos[len(pos)-1]
	if len(pos) == 3 {
		sim = pos[1]
	}
	vs := flagString(fs, "vs")
	return withDBCanvas(func(c ctl) error {
		st, n, err := c.findSim(stack, sim)
		if err != nil {
			return err
		}
		p := perfSimBase(st, n) + "/runs/" + url.PathEscape(rid) + "/report"
		if vs != "" {
			p += "?vs=" + url.QueryEscape(vs)
		}
		b, err := c.raw("GET", p, nil)
		if err != nil {
			return err
		}
		out := flagString(fs, "o")
		if out == "-" {
			_, err := os.Stdout.Write(b)
			return err
		}
		if out == "" {
			out = "perfsim-report-" + rid + ".html"
			if vs != "" {
				out = "perfsim-compare-" + vs + "-" + rid + ".html"
			}
		}
		if err := os.WriteFile(out, b, 0o600); err != nil {
			return err
		}
		fmt.Printf("report written to %s\n", out)
		return nil
	})
}

type perfSimCompareRow struct {
	Group  string   `json:"group"`
	Name   string   `json:"name"`
	Unit   string   `json:"unit"`
	A      *float64 `json:"a"`
	B      *float64 `json:"b"`
	Change *float64 `json:"changePct"`
	Better string   `json:"better"`
}

func cliPerfSimCompare(args []string) error {
	fs := cmdFlags("perfsim compare")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 3 || len(pos) > 4 {
		return usageErr("perfsim compare")
	}
	stack, sim := pos[0], ""
	if len(pos) == 4 {
		sim = pos[1]
	}
	ra, rb := pos[len(pos)-2], pos[len(pos)-1]
	return withDBCanvas(func(c ctl) error {
		st, n, err := c.findSim(stack, sim)
		if err != nil {
			return err
		}
		b, err := c.raw("GET", perfSimBase(st, n)+"/compare?a="+url.QueryEscape(ra)+"&b="+url.QueryEscape(rb), nil)
		if err != nil {
			return err
		}
		if flagBool(fs, "json") {
			_, err := os.Stdout.Write(b)
			return err
		}
		var cmp struct {
			A, B struct {
				Name string `json:"name"`
			}
			Rows  []perfSimCompareRow `json:"rows"`
			Notes []string            `json:"notes"`
		}
		if err := json.Unmarshal(b, &cmp); err != nil {
			return fmt.Errorf("could not read the comparison: %v", err)
		}
		fmt.Printf("A %s (%s)  ·  B %s (%s)\n\n", ra, cmp.A.Name, rb, cmp.B.Name)
		num := func(v *float64) string {
			if v == nil {
				return "—"
			}
			return fmt.Sprintf("%.4g", *v)
		}
		fmt.Printf("%-30s %12s %12s %8s  %s\n", "MEASURE", "A", "B", "CHANGE", "BETTER")
		for _, r := range cmp.Rows {
			name := r.Name
			if r.Unit != "" {
				name += " (" + r.Unit + ")"
			}
			ch := ""
			if r.Change != nil {
				ch = fmt.Sprintf("%+.0f%%", *r.Change)
			}
			fmt.Printf("%-30s %12s %12s %8s  %s\n", name, num(r.A), num(r.B), ch, strings.ToUpper(r.Better))
		}
		for _, n := range cmp.Notes {
			fmt.Println("note: " + n)
		}
		return nil
	})
}
