package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"
	"time"
)

// cmd_query.go — `dbcanvas query`, `check` and `members`: the Database Explorer from the command
// line, on the account the Explorer uses. The exit status is 0 when the statement ran, 1 when the
// database refused it.

// connections are a stack's endpoints as the Explorer lists them.
func (c ctl) connections(st Stack) ([]dexConnection, error) {
	var d struct {
		Stacks []dexConnGroup `json:"stacks"`
	}
	if err := c.do("GET", "/api/dbexplorer/connections", nil, &d); err != nil {
		return nil, err
	}
	var out []dexConnection
	for _, s := range d.Stacks {
		if s.StackID != st.ID {
			continue
		}
		for _, g := range s.Groups {
			out = append(out, g.Connections...)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s has no database running", st.Name)
	}
	return out, nil
}

// cliPickConn finds NODE among a stack's endpoints: an endpoint's own name first, then the node's
// name on the canvas (a cluster's member is listed as "cluster · node", a proxy as "node · port"),
// then its id.
func cliPickConn(conns []dexConnection, ref string) (dexConnection, error) {
	var names []string
	for _, same := range []func(a, b string) bool{func(a, b string) bool { return a == b }, strings.EqualFold} {
		for _, c := range conns {
			if same(c.Label, ref) || c.ID == ref {
				return c, nil
			}
		}
		for _, c := range conns {
			at := strings.Split(c.Label, " · ")
			if same(at[len(at)-1], ref) || same(at[0], ref) && !cliIsMember(c) {
				return c, nil
			}
		}
		for _, c := range conns {
			if same(c.NodeID, ref) {
				return c, nil
			}
		}
	}
	for _, c := range conns {
		names = append(names, c.Label)
	}
	return dexConnection{}, fmt.Errorf("there is no database %q in this stack; it has: %s", ref, strings.Join(names, ", "))
}

// cliIsMember: the name before the dot is the cluster's, not the node's.
func cliIsMember(c dexConnection) bool {
	ref, err := dexParseID(c.ID)
	return err == nil && (ref.Shape == dexShapeNode || ref.Shape == dexShapeAIO && dexProxyKind(c.Kind) == "")
}

func (c ctl) connection(stack, node string) (dexConnection, error) {
	st, err := c.findStack(stack)
	if err != nil {
		return dexConnection{}, err
	}
	conns, err := c.connections(st)
	if err != nil {
		return dexConnection{}, err
	}
	return cliPickConn(conns, node)
}

// cliTable prints rows under their names: aligned for reading, or as a Markdown table.
func cliTable(w io.Writer, md bool, head []string, rows [][]string) {
	if md {
		cell := func(s string) string { return strings.NewReplacer("|", `\|`, "\r", "", "\n", "<br>").Replace(s) }
		fmt.Fprintf(w, "| %s |\n|%s\n", strings.Join(dexMap(head, cell), " | "), strings.Repeat(" --- |", len(head)))
		for _, r := range rows {
			fmt.Fprintf(w, "| %s |\n", strings.Join(dexMap(r, cell), " | "))
		}
		return
	}
	cell := func(s string) string {
		return strings.NewReplacer("\t", " ", "\r", "", "\n", `\n`).Replace(s)
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(dexMap(head, cell), "\t"))
	for _, r := range rows {
		fmt.Fprintln(tw, strings.Join(dexMap(r, cell), "\t"))
	}
	tw.Flush()
}

// cliWatch is what --watch read last, for the change per second of each number since.
type cliWatch struct {
	last map[string]cliReading // by the member and the result's place
}

type cliReading struct {
	at    time.Time
	names string
	key   int
	rows  map[string][]any
}

// rates adds a column after each one that has numbers: how much each changed per second since the
// last reading of the same row. It is empty on the first, and where a number did not change.
func (w *cliWatch) rates(what string, at time.Time, names []string, rows [][]any, shown [][]string) ([]string, [][]string) {
	was := w.last[what]
	now := cliReading{at: at, names: strings.Join(names, "\x00"), key: -1, rows: map[string][]any{}}
	same := was.names == now.names && was.rows != nil
	if same {
		now.key = was.key
	} else {
		now.key = dexNbWatchKey(names, rows)
	}
	id := func(i int) string {
		if now.key >= 0 {
			return dexCellText(rows[i][now.key])
		}
		return fmt.Sprint(i)
	}
	num := make([]bool, len(names))
	for i, r := range rows {
		now.rows[id(i)] = r
		for c, v := range r {
			if _, ok := dexNbNum(v); ok && c != now.key {
				num[c] = true
			}
		}
	}
	w.last[what] = now
	secs := at.Sub(was.at).Seconds()
	var outHead []string
	out := make([][]string, len(rows))
	for c := range names {
		outHead = append(outHead, names[c])
		if num[c] {
			outHead = append(outHead, "per s")
		}
		for i, r := range rows {
			out[i] = append(out[i], shown[i][c])
			if !num[c] {
				continue
			}
			rate := ""
			if old, ok := was.rows[id(i)]; same && ok && secs > 0 {
				a, aok := dexNbNum(old[c])
				b, bok := dexNbNum(r[c])
				if aok && bok && a != b {
					rate = cliRate((b - a) / secs)
				}
			}
			out[i] = append(out[i], rate)
		}
	}
	return outHead, out
}

// cliRate is a change per second as the page writes it (fmtRate in measure/lib.js), without commas.
func cliRate(v float64) string {
	digits := 2
	if a := math.Abs(v); a >= 100 || v == math.Trunc(v) {
		digits = 0
	} else if a >= 1 {
		digits = 1
	}
	return fmt.Sprintf("%+.*f/s", digits, v)
}

// cliResult prints a result; false when the database refused the statement. watch is nil for one
// that runs once, and what then names whose result it is.
func cliResult(w io.Writer, md bool, r dexResult, watch *cliWatch, what string) bool {
	at := time.Now()
	for i, s := range r.Sets {
		if i > 0 {
			fmt.Fprintln(w)
		}
		if len(s.Columns) == 0 {
			fmt.Fprintln(w, firstNonEmpty(s.Message, fmt.Sprintf("%d %s", s.AffectedRows, plural(int(s.AffectedRows), "row changed", "rows changed"))))
			continue
		}
		// One value over several lines (SHOW ENGINE INNODB STATUS, a plan) is printed as it is.
		if watch != nil && len(s.Documents) == 1 { // serverStatus: a line for each field
			if names, rows := dexNbWatchTable(dexResult{Sets: []dexResultSet{s}}); len(rows) > 0 {
				s.Columns, s.Rows = []dexColumn{{Name: names[0]}, {Name: names[1]}}, rows
			}
		}
		number := false
		if len(s.Rows) == 1 {
			_, number = dexNbNum(s.Rows[0][0])
		}
		if len(s.Columns) == 1 && len(s.Rows) == 1 && !md && !(watch != nil && number) {
			fmt.Fprintln(w, dexCellText(s.Rows[0][0]))
			continue
		}
		var head []string
		for _, c := range s.Columns {
			head = append(head, c.Name)
		}
		rows := make([][]string, len(s.Rows))
		for j, row := range s.Rows {
			for k, v := range row {
				rows[j] = append(rows[j], dexShownCell(s.Columns[k], v))
			}
		}
		if watch != nil {
			head, rows = watch.rates(fmt.Sprintf("%s\x00%d", what, i), at, head, s.Rows, rows)
		}
		cliTable(w, md, head, rows)
		if s.Truncated {
			fmt.Fprintf(os.Stderr, "The first %d rows; --limit takes more.\n", len(s.Rows))
		}
	}
	for _, x := range r.Warnings {
		fmt.Fprintln(os.Stderr, "warning:", x)
	}
	if r.Error != nil {
		fmt.Fprintln(os.Stderr, firstNonEmpty(r.Error.Display, r.Error.Message))
		return false
	}
	return true
}

// dexCLIRequest is a statement as the Explorer submits it for this engine.
func dexCLIRequest(conn dexConnection, text, database string, limit int) (map[string]any, error) {
	req := map[string]any{"connectionId": conn.ID, "database": database, "limit": limit}
	switch {
	case conn.Engine == dexMongoDB && strings.HasPrefix(strings.TrimSpace(text), "{"):
		var m map[string]any
		if err := json.Unmarshal([]byte(text), &m); err != nil {
			return nil, fmt.Errorf("the request is not valid JSON: %v", err)
		}
		req["mongo"] = m
	case conn.Engine == dexValkey || conn.Engine == dexMongoDB:
		req["command"] = text
	default:
		req["sql"] = text
	}
	return req, nil
}

func cliQuery(args []string) error {
	fs := cmdFlags("query")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 2 && len(pos) != 3 {
		return usageErr("query")
	}
	text := "-"
	if len(pos) == 3 {
		text = pos[2]
	}
	if text == "-" {
		b, err := readAllStdin()
		if err != nil {
			return err
		}
		text = string(b)
	}
	md, asJSON, every := flagBool(fs, "md"), flagBool(fs, "json"), flagInt(fs, "watch")
	failed := false
	err = withDocker(func(c ctl) error {
		conn, err := c.connection(pos[0], pos[1])
		if err != nil {
			return err
		}
		req, err := dexCLIRequest(conn, text, flagString(fs, "db"), flagInt(fs, "limit"))
		if err != nil {
			return err
		}
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt)
		defer signal.Stop(sig)
		var watch *cliWatch
		if every > 0 {
			watch = &cliWatch{last: map[string]cliReading{}}
		}
		for {
			ok, err := c.query(req, flagBool(fs, "all-members"), md, asJSON, watch)
			if err != nil {
				return err
			}
			failed = !ok
			if every <= 0 || failed {
				return nil
			}
			select {
			case <-sig:
				return nil
			case <-time.After(time.Duration(every) * time.Second):
			}
			if !asJSON {
				fmt.Printf("\n%s\n", time.Now().Format("15:04:05"))
			}
		}
	})
	if err == nil && failed {
		return errExit{1}
	}
	return err
}

// query runs one submission, on the node or on every member of its cluster, and prints it.
func (c ctl) query(req map[string]any, all, md, asJSON bool, watch *cliWatch) (bool, error) {
	if !all {
		b, err := c.raw("POST", "/api/dbexplorer/query", req)
		if err != nil {
			return false, err
		}
		var r dexResult
		if err := json.Unmarshal(b, &r); err != nil {
			return false, err
		}
		if asJSON {
			fmt.Println(strings.TrimSpace(string(b)))
			return r.Error == nil, nil
		}
		return cliResult(os.Stdout, md, r, watch, ""), nil
	}
	b, err := c.raw("POST", "/api/dbexplorer/members/run", req)
	if err != nil {
		return false, err
	}
	var d struct {
		Confirm string `json:"confirm"`
		Members []struct {
			Label  string    `json:"label"`
			Result dexResult `json:"result"`
		} `json:"members"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return false, err
	}
	if d.Confirm != "" {
		return false, fmt.Errorf("--all-members only reads: run a statement that changes something on one node")
	}
	ok := true
	if asJSON {
		fmt.Println(strings.TrimSpace(string(b)))
	}
	for i, m := range d.Members {
		if asJSON {
			ok = ok && m.Result.Error == nil
			continue
		}
		if i > 0 {
			fmt.Println()
		}
		if md {
			fmt.Printf("**%s**\n\n", m.Label)
		} else {
			fmt.Printf("== %s\n", m.Label)
		}
		if !cliResult(os.Stdout, md, m.Result, watch, m.Label) {
			ok = false
		}
	}
	return ok, nil
}

func cliCheck(args []string) error {
	fs := cmdFlags("check")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 2 && len(pos) != 3 {
		return usageErr("check")
	}
	md, asJSON := flagBool(fs, "md"), flagBool(fs, "json")
	failed := false
	err = withDocker(func(c ctl) error {
		conn, err := c.connection(pos[0], pos[1])
		if err != nil {
			return err
		}
		var cat struct {
			Checks []struct {
				ID, Category, Title, Answers string
			} `json:"checks"`
		}
		if err := c.do("GET", "/api/dbexplorer/checks?connectionId="+url.QueryEscape(conn.ID), nil, &cat); err != nil {
			return err
		}
		if len(pos) == 2 {
			if asJSON {
				return printJSON(cat.Checks)
			}
			var rows [][]string
			for _, k := range cat.Checks {
				rows = append(rows, []string{k.ID, k.Category, k.Title})
			}
			cliTable(os.Stdout, md, []string{"NAME", "ABOUT", "TITLE"}, rows)
			return nil
		}
		id := ""
		for _, k := range cat.Checks {
			if strings.EqualFold(k.ID, pos[2]) || strings.EqualFold(k.Title, pos[2]) {
				id = k.ID
			}
		}
		if id == "" {
			return fmt.Errorf("there is no check %q for %s; dbcanvas check %s %s lists them", pos[2], conn.Label, pos[0], pos[1])
		}
		b, err := c.raw("POST", "/api/dbexplorer/checks/run", map[string]any{"connectionId": conn.ID, "checkId": id, "database": flagString(fs, "db")})
		if err != nil {
			return err
		}
		var d struct {
			Error  *dexError `json:"error"`
			Result dexResult `json:"result"`
			Reason string    `json:"reason"`
			Notes  []struct {
				Row  int    `json:"row"`
				Text string `json:"text"`
			} `json:"notes"`
		}
		if err := json.Unmarshal(b, &d); err != nil {
			return err
		}
		if d.Error != nil {
			d.Result.Error = d.Error
		}
		if asJSON {
			fmt.Println(strings.TrimSpace(string(b)))
			failed = d.Result.Error != nil
			return nil
		}
		failed = !cliResult(os.Stdout, md, d.Result, nil, "")
		if d.Reason != "" {
			fmt.Println(d.Reason)
		}
		for _, n := range d.Notes {
			fmt.Printf("Row %d: %s\n", n.Row+1, n.Text)
		}
		return nil
	})
	if err == nil && failed {
		return errExit{1}
	}
	return err
}

func cliMembers(args []string) error {
	fs := cmdFlags("members")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 3 {
		return usageErr("members")
	}
	what := map[string]string{"state": "", "settings": "/settings", "users": "/users", "schema": "/schema"}
	suffix, ok := what[pos[2]]
	if !ok {
		return errUsage{fmt.Sprintf("members compares settings, state, users or schema, not %q", pos[2])}
	}
	if pos[2] == "schema" && flagString(fs, "db") == "" {
		return errUsage{"members schema needs a database: --db NAME"}
	}
	md := flagBool(fs, "md")
	return withDocker(func(c ctl) error {
		st, err := c.findStack(pos[0])
		if err != nil {
			return err
		}
		conns, err := c.connections(st)
		if err != nil {
			return err
		}
		conn, err := cliPickConn(conns, pos[1])
		if err != nil {
			// CLUSTER may be the frame's name on the canvas: any of its members will do.
			id, ferr := c.frameNode(st, pos[1])
			if ferr != nil {
				return ferr
			}
			if conn, ferr = cliPickConn(conns, id); id == "" || ferr != nil {
				return err
			}
		}
		b, err := c.raw("GET", "/api/dbexplorer/connections/"+url.PathEscape(conn.ID)+"/members"+suffix+"?database="+url.QueryEscape(flagString(fs, "db")), nil)
		if err != nil {
			return err
		}
		if flagBool(fs, "json") {
			fmt.Println(strings.TrimSpace(string(b)))
			return nil
		}
		return cliMembersTable(os.Stdout, md, b, flagBool(fs, "all"))
	})
}

// cliMembersTable prints a comparison: one line per name, one column per member. Only the lines
// that differ, unless all is set.
func cliMembersTable(w io.Writer, md bool, b []byte, all bool) error {
	var d struct {
		Cluster struct {
			Why     string `json:"why"`
			Members []struct {
				Label string    `json:"label"`
				Role  string    `json:"role"`
				Error *dexError `json:"error"`
			} `json:"members"`
		} `json:"cluster"`
		Error *dexError `json:"error"`
		Note  string    `json:"note"`
		Rows  []struct {
			Name     string    `json:"name"`
			Sub      string    `json:"sub"`
			Cells    []*string `json:"cells"`
			Differs  bool      `json:"differs"`
			Expected string    `json:"expected"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return err
	}
	if d.Error != nil {
		return fmt.Errorf("%s", firstNonEmpty(d.Error.Display, d.Error.Message))
	}
	if d.Cluster.Why != "" {
		return fmt.Errorf("%s", d.Cluster.Why)
	}
	head := []string{"NAME"}
	for _, m := range d.Cluster.Members {
		h := m.Label
		if m.Role != "" {
			h += " (" + m.Role + ")"
		}
		head = append(head, h)
		if m.Error != nil {
			fmt.Fprintf(os.Stderr, "%s did not answer: %s\n", m.Label, firstNonEmpty(m.Error.Display, m.Error.Message))
		}
	}
	head = append(head, "NOTE")
	var rows [][]string
	for _, r := range d.Rows {
		if !all && !r.Differs {
			continue
		}
		line := []string{strings.TrimSpace(r.Name + " " + r.Sub)}
		for _, v := range r.Cells {
			if v == nil {
				line = append(line, "-")
			} else {
				line = append(line, *v)
			}
		}
		rows = append(rows, append(line, r.Expected))
	}
	if len(rows) == 0 {
		fmt.Fprintln(w, "Nothing differs.")
		return nil
	}
	cliTable(w, md, head, rows)
	if d.Note != "" {
		fmt.Fprintln(w, d.Note)
	}
	return nil
}

// frameNode is a node of the cluster frame called ref, "" when there is no such frame.
func (c ctl) frameNode(st Stack, ref string) (string, error) {
	var d struct {
		Design struct {
			Frames []struct{ ID, Label string } `json:"frames"`
			Nodes  []struct {
				ID      string `json:"id"`
				FrameID string `json:"frameId"`
			} `json:"nodes"`
		} `json:"design"`
	}
	if err := c.do(http.MethodGet, fmt.Sprintf("/api/stacks/%d", st.ID), nil, &d); err != nil {
		return "", err
	}
	for _, f := range d.Design.Frames {
		if !strings.EqualFold(f.Label, ref) && f.ID != ref {
			continue
		}
		for _, n := range d.Design.Nodes {
			if n.FrameID == f.ID {
				return n.ID, nil
			}
		}
	}
	return "", nil
}
