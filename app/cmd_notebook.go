package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

// cmd_notebook.go — `dbcanvas notebook`: a Database Explorer notebook run from the command line, so
// a write-up is a file and a line that proves it again on another stack. The cells run in order,
// each connection on one session, and stop at the first that fails, as Run all does on the page.
// A check only reads, so the cells after one that failed still run:
//
//	0 every cell ran · 1 a cell failed · 2 the notebook could not run

func cliNotebook(args []string) error {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "ls":
		return cliNotebookList(args)
	case "run":
		return cliNotebookRun(args)
	}
	return errUsage{"usage: dbcanvas notebook ls|run … (dbcanvas help lists their arguments)"}
}

func cliNotebookList(args []string) error {
	fs := cmdFlags("notebook ls")
	if _, err := parseInterspersed(fs, args); err != nil {
		return flagErr(err)
	}
	return withDBCanvas(func(c ctl) error {
		var list []dexNbEntry
		if err := c.do("GET", "/api/dbexplorer/notebooks", nil, &list); err != nil {
			return err
		}
		if flagBool(fs, "json") {
			return printJSON(list)
		}
		if len(list) == 0 {
			fmt.Println("No notebooks. Make one on the Database Explorer's Notebook page.")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tCELLS\tCHANGED\tTITLE")
		for _, n := range list {
			title := n.Title
			if n.Problem != "" {
				title += " (" + n.Problem + ")"
			}
			fmt.Fprintf(tw, "%s\t%d\t%s\t%s\n", n.ID, n.Cells, n.UpdatedAt, title)
		}
		return tw.Flush()
	})
}

// notebookRef reads a notebook: a file, - for standard input, or the id or title of a kept one.
func (c ctl) notebookRef(ref string) (dexNotebook, error) {
	var nb dexNotebook
	if ref == "-" || fileExists(ref) {
		var b []byte
		var err error
		if ref == "-" {
			b, err = readAllStdin()
		} else {
			b, err = os.ReadFile(ref)
		}
		if err != nil {
			return nb, err
		}
		if err := json.Unmarshal(b, &nb); err != nil || nb.Cells == nil {
			return nb, fmt.Errorf("%s is not a notebook file", ref)
		}
		return nb, nil
	}
	var list []dexNbEntry
	if err := c.do("GET", "/api/dbexplorer/notebooks", nil, &list); err != nil {
		return nb, err
	}
	for _, n := range list {
		if n.ID == ref || strings.EqualFold(n.Title, ref) {
			return nb, c.do("GET", "/api/dbexplorer/notebooks/"+url.PathEscape(n.ID), nil, &nb)
		}
	}
	var ships []dexNotebook
	if err := c.do("GET", "/api/dbexplorer/notebooks/builtin", nil, &ships); err != nil {
		return nb, err
	}
	for _, n := range ships {
		if n.ID == ref || strings.EqualFold(n.Title, ref) {
			return n, nil
		}
	}
	return nb, fmt.Errorf("there is no notebook file or notebook %q", ref)
}

func cliNotebookRun(args []string) error {
	fs := cmdFlags("notebook run")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usageErr("notebook run")
	}
	format, out := "md", flagString(fs, "o")
	switch {
	case flagBool(fs, "json"):
		format = "json"
	case strings.HasSuffix(out, ".html"):
		format = "html"
	case strings.HasSuffix(out, ".json"):
		format = "json"
	}
	code := 0
	err = withDocker(func(c ctl) error {
		nb, err := c.notebookRef(pos[0])
		if err != nil {
			return err
		}
		conns := map[string]*dexConnection{}
		if stack := flagString(fs, "stack"); stack != "" {
			st, err := c.findStack(stack)
			if err != nil {
				return err
			}
			var d struct {
				Targets map[string]*dexConnection `json:"targets"`
			}
			if err := c.do("POST", "/api/dbexplorer/notebooks/targets", map[string]any{"notebook": nb, "stackId": st.ID}, &d); err != nil {
				return err
			}
			conns = d.Targets
			// Both ids are kept as keys until every cell has moved: a stack can hold another's ids.
			moved := map[string]*dexConnection{}
			for i := range nb.Cells {
				c := &nb.Cells[i]
				asks := dexNbAsks(c)
				for _, s := range asks {
					if s.ConnectionID != "" && conns[s.ConnectionID] == nil {
						return fmt.Errorf("%s has nothing to stand in for %s", st.Name, firstNonEmpty(s.Connection, strings.TrimPrefix(s.ConnectionID, ":")))
					}
				}
				if len(asks) == 0 || asks[0].ConnectionID == "" && len(c.Servers) == 0 {
					continue
				}
				to := func(id string) dexNbServer {
					t := conns[id]
					if t == nil {
						return dexNbServer{}
					}
					moved[t.ID] = t
					return dexNbServer{t.ID, t.StackName + " · " + t.Label, t.Engine}
				}
				if s := to(asks[0].ConnectionID); s.ConnectionID != "" {
					c.ConnectionID, c.Connection = s.ConnectionID, s.Connection
				}
				for id, s := range c.Servers {
					c.Servers[id] = to(s.ConnectionID)
				}
			}
			conns = moved
		} else {
			var d struct {
				Stacks []dexConnGroup `json:"stacks"`
			}
			if err := c.do("GET", "/api/dbexplorer/connections", nil, &d); err != nil {
				return err
			}
			for _, s := range d.Stacks {
				for _, g := range s.Groups {
					for i := range g.Connections {
						conns[g.Connections[i].ID] = &g.Connections[i]
					}
				}
			}
		}
		if !dexNbRunCLI(c, &nb, conns, func(line string) { fmt.Fprintln(os.Stderr, line) }) {
			code = 1
		}
		b, err := c.raw("POST", "/api/dbexplorer/notebooks/export", map[string]any{"notebook": nb, "format": format,
			"timings": flagBool(fs, "timings"), "stackFile": flagBool(fs, "stack-file")})
		if err != nil {
			return err
		}
		if out == "" {
			_, err = os.Stdout.Write(b)
			return err
		}
		if err := os.WriteFile(out, b, 0o644); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "Wrote", out)
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "dbcanvas:", err)
		return errExit{2}
	}
	if code != 0 {
		return errExit{code}
	}
	return nil
}

// apiDoer is what a run needs of ctl, so a test can answer in its place.
type apiDoer interface {
	do(method, path string, body, out any) error
}

// dexNbRunCLI runs a notebook's cells in order and keeps their results in it. It returns false
// when one failed, with the cells after it as they were written, without results.
func dexNbRunCLI(c apiDoer, nb *dexNotebook, conns map[string]*dexConnection, say func(string)) bool {
	sessions := map[string]string{} // connection (and database, on PostgreSQL) to its session
	defer func() {
		for _, id := range sessions {
			if id != "" {
				c.do("DELETE", "/api/dbexplorer/sessions/"+id, nil, nil)
			}
		}
	}()
	runs := func(c *dexNbCell) bool {
		return c.Kind == dexCellQuery || c.Kind == dexCellCheck || c.Kind == dexCellWatch || c.Kind == dexCellRun && (c.Spec != nil || c.Scenario != "")
	}
	for i := range nb.Cells {
		c := &nb.Cells[i]
		c.Other = nil
		if runs(c) {
			c.Result, c.Watch, c.Run = nil, nil, nil
		}
		// A chart is drawn by the page: the old picture would be of another run.
		if ch := c.Chart; ch != nil {
			ch.Points = nil
		}
	}
	versions := map[string]string{}
	version := func(conn *dexConnection) string {
		v, asked := versions[conn.ID]
		if !asked {
			var d struct {
				Connection dexConnection `json:"connection"`
			}
			c.do("GET", "/api/dbexplorer/connections/"+url.PathEscape(conn.ID), nil, &d)
			v = firstNonEmpty(d.Connection.Version, conn.Version)
			versions[conn.ID] = v
		}
		return v
	}
	ok := true
	for i := range nb.Cells {
		cell := &nb.Cells[i]
		if !runs(cell) {
			continue
		}
		name := fmt.Sprintf("%d. %s", i+1, dexCut(strings.Join(strings.Fields(firstNonEmpty(cell.Title, cell.Text, cell.Scenario, cell.Ref, "Query Runner run")), " "), 60))
		conn := conns[cell.ConnectionID]
		fail := func(why string) bool {
			say(name + ": " + why)
			ok = false
			return cell.Kind == dexCellCheck // goes on
		}
		why := ""
		text, missing := dexNbFill(cell)
		switch {
		case conn == nil && cell.Kind != dexCellRun:
			why = firstNonEmpty(cell.Connection, "its connection") + " is not running, and nothing stands in for it"
			if cell.ConnectionID == "" {
				why = "it has no connection: name a stack with --stack"
			}
		case dexNbMasked(cell):
			why = "a password in it is masked: write it in the file to run the cell"
		case len(missing) > 0 && cell.Kind != dexCellCheck && cell.Kind != dexCellRun:
			why = ":" + strings.Join(missing, ", :") + " has no value"
		}
		if why != "" {
			if !fail(why) {
				return false
			}
			continue
		}
		if cell.Kind == dexCellRun {
			if err := dexNbRunScenario(c, cell); err != nil {
				return fail(err.Error())
			}
			say(name + ": " + cell.Run.Outcome)
			for _, e := range cell.Run.Expect {
				if strings.HasPrefix(e, "Failed") {
					return fail(e)
				}
			}
			if cell.Run.Outcome == "failed" || cell.Run.Outcome == "stopped" {
				return fail(firstNonEmpty(cell.Run.Message, "the run "+cell.Run.Outcome))
			}
			continue
		}
		res, err := dexNbRunCell(c, cell, text, conn, sessions)
		if err != nil {
			if !fail(err.Error()) {
				return false
			}
			continue
		}
		r := &dexNbResult{At: time.Now().UTC().Format(time.RFC3339), Connection: conn.StackName + " · " + conn.Label, Product: conn.Product,
			Version: version(conn), Database: cell.Database, DurationMs: res.DurationMs, Sets: res.Sets, Warnings: res.Warnings, Error: res.Error}
		if res.Session != nil {
			r.Server = res.Session.Server
		}
		cell.Result = r
		if res.Error != nil {
			if !fail(firstNonEmpty(res.Error.Display, res.Error.Message)) {
				return false
			}
			continue
		}
		if cell.Watch != nil {
			say(fmt.Sprintf("%s: %d readings", name, cell.Watch.Readings))
			continue
		}
		say(name + ": " + strconv.FormatFloat(res.DurationMs, 'f', 1, 64) + " ms")
	}
	return ok
}

// dexNbRunScenario starts a Query Runner cell and waits for its end. Ctrl-C ends this command and
// the run stops by its own limits.
func dexNbRunScenario(c apiDoer, cell *dexNbCell) error {
	var d struct {
		RunID string `json:"runId"`
	}
	if err := c.do("POST", "/api/dbexplorer/notebooks/runs", map[string]any{"cell": cell}, &d); err != nil {
		return err
	}
	cell.Ref = d.RunID
	for {
		var run dexNbRun
		if err := c.do("GET", "/api/dbexplorer/notebooks/runs/"+d.RunID, nil, &run); err != nil {
			return err
		}
		if run.Phase == "finished" {
			cell.Run = &run
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// dexNbWatchCLI reads a watch cell's statement for as long as it says.
func dexNbWatchCLI(c apiDoer, cell *dexNbCell, req map[string]any) (dexResult, error) {
	every, dur := dexNbWatchTimes(cell)
	var w dexNbWatcher
	var first, last int64
	start := time.Now()
	for {
		var d struct {
			Result dexResult    `json:"result"`
			At     int64        `json:"at"`
			Error  *dexError    `json:"error"`
			Ses    *dexSessInfo `json:"session"`
		}
		if err := c.do("POST", "/api/dbexplorer/sample", req, &d); err != nil {
			return d.Result, err
		}
		if d.Error != nil {
			d.Result.Error = d.Error
		}
		if d.Result.Error != nil {
			return d.Result, nil
		}
		w.add(dexNbWatchTable(d.Result))
		if first == 0 {
			first = d.At
		}
		last = d.At
		d.Result.Session = d.Ses
		cell.Watch = w.result(every, dur, float64(last-first)/1000)
		if time.Since(start)+time.Duration(every)*time.Second > time.Duration(dur)*time.Second {
			return d.Result, nil
		}
		time.Sleep(time.Duration(every) * time.Second)
	}
}

func dexNbRunCell(c apiDoer, cell *dexNbCell, text string, conn *dexConnection, sessions map[string]string) (dexResult, error) {
	if cell.Kind == dexCellCheck {
		var d struct {
			Error     *dexError `json:"error"`
			Statement string    `json:"statement"`
			Reason    string    `json:"reason"`
			Result    dexResult `json:"result"`
			Notes     []struct {
				Row  int    `json:"row"`
				Text string `json:"text"`
			} `json:"notes"`
		}
		err := c.do("POST", "/api/dbexplorer/checks/run", map[string]any{"connectionId": conn.ID, "checkId": cell.Ref, "database": cell.Database}, &d)
		if d.Error != nil {
			d.Result.Error = d.Error
		}
		if d.Statement != "" {
			cell.Text = d.Statement
		}
		if d.Reason != "" {
			// It does not apply here, or was never tried here: neither is a failure.
			d.Result.Warnings, d.Result.Error = append(d.Result.Warnings, d.Reason), nil
		}
		for _, n := range d.Notes {
			d.Result.Warnings = append(d.Result.Warnings, fmt.Sprintf("Row %d: %s", n.Row+1, n.Text))
		}
		return d.Result, err
	}
	key := conn.ID
	if conn.Engine == dexPostgres {
		key += "|" + cell.Database
	}
	ses, open := sessions[key]
	if !open {
		var d struct {
			Session *dexSessInfo `json:"session"`
			Error   *dexError    `json:"error"`
		}
		if err := c.do("POST", "/api/dbexplorer/sessions", map[string]any{"connectionId": conn.ID, "database": cell.Database}, &d); err != nil {
			return dexResult{}, err
		}
		if d.Error != nil {
			return dexResult{Error: d.Error}, nil
		}
		if d.Session != nil { // none where a connection cannot be held: each cell is then its own
			ses = d.Session.ID
		}
		sessions[key] = ses
	}
	req, err := dexCLIRequest(*conn, text, cell.Database, cell.Limit)
	if err != nil {
		return dexResult{}, err
	}
	req["schema"], req["explain"], req["sessionId"], req["timeoutS"] = cell.Schema, cell.Explain, ses, dexMaxTimeoutS
	if cell.Kind == dexCellWatch {
		return dexNbWatchCLI(c, cell, req)
	}
	if cell.Measured { // a write is run and rolled back
		req["confirm"], req["explain"] = true, false
		var d struct {
			Result dexResult `json:"result"`
			Error  *dexError `json:"error"`
		}
		err = c.do("POST", "/api/dbexplorer/plan/measure", req, &d)
		if d.Error != nil {
			d.Result.Error = d.Error
		}
		return d.Result, err
	}
	var res dexResult
	err = c.do("POST", "/api/dbexplorer/query", req, &res)
	return res, err
}
