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
// each connection on one session, and stop at the first that fails, as Run all does on the page:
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
			for i := range nb.Cells {
				if t := conns[nb.Cells[i].ConnectionID]; t != nil {
					nb.Cells[i].ConnectionID, nb.Cells[i].Connection = t.ID, t.StackName+" · "+t.Label
					conns[t.ID] = t
				}
			}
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
	for i := range nb.Cells {
		nb.Cells[i].Other = nil
		if k := nb.Cells[i].Kind; k == dexCellQuery || k == dexCellCheck {
			nb.Cells[i].Result = nil
		}
		// A chart is drawn by the page: the old picture would be of another run.
		if ch := nb.Cells[i].Chart; ch != nil {
			ch.Points = nil
		}
	}
	for i := range nb.Cells {
		cell := &nb.Cells[i]
		if cell.Kind != dexCellQuery && cell.Kind != dexCellCheck {
			continue
		}
		name := fmt.Sprintf("%d. %s", i+1, dexCut(strings.Join(strings.Fields(firstNonEmpty(cell.Title, cell.Text, cell.Ref)), " "), 60))
		conn := conns[cell.ConnectionID]
		fail := func(why string) bool {
			say(name + ": " + why)
			return false
		}
		switch {
		case conn == nil:
			return fail(firstNonEmpty(cell.Connection, "its connection") + " is not running, and nothing stands in for it")
		case dexIsMasked(cell.Text) && cell.Kind == dexCellQuery:
			return fail("a password in it is masked: write it in the file to run the cell")
		}
		res, err := dexNbRunCell(c, cell, conn, sessions)
		if err != nil {
			return fail(err.Error())
		}
		r := &dexNbResult{At: time.Now().UTC().Format(time.RFC3339), Connection: conn.StackName + " · " + conn.Label, Product: conn.Product,
			Version: conn.Version, Database: cell.Database, DurationMs: res.DurationMs, Sets: res.Sets, Warnings: res.Warnings, Error: res.Error}
		if res.Session != nil {
			r.Server = res.Session.Server
		}
		cell.Result = r
		if res.Error != nil {
			return fail(firstNonEmpty(res.Error.Display, res.Error.Message))
		}
		say(name + ": " + strconv.FormatFloat(res.DurationMs, 'f', 1, 64) + " ms")
	}
	return true
}

func dexNbRunCell(c apiDoer, cell *dexNbCell, conn *dexConnection, sessions map[string]string) (dexResult, error) {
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
			d.Result.Warnings = append(d.Result.Warnings, d.Reason)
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
	req, err := dexCLIRequest(*conn, cell.Text, cell.Database, cell.Limit)
	if err != nil {
		return dexResult{}, err
	}
	req["schema"], req["explain"], req["sessionId"], req["timeoutS"] = cell.Schema, cell.Explain, ses, dexMaxTimeoutS
	var res dexResult
	err = c.do("POST", "/api/dbexplorer/query", req, &res)
	return res, err
}
