package main

// Database Explorer — a notebook as a write-up: Markdown, or one HTML file with nothing outside it.
//
// An export leaves the lab. Passwords are masked (dexnotebook_mask.go), an address is replaced by a
// token that is the same everywhere in the text, and a host is written only when it is a node of a
// stack the notebook ran on.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const dexNbExportRows = 50

type dexNbExport struct {
	Notebook  dexNotebook `json:"notebook"`
	Format    string      `json:"format"` // md | html | json
	Timings   bool        `json:"timings"`
	StackFile bool        `json:"stackFile"`

	lab    []dexConnection // every endpoint of the stacks it ran on that are still there
	stacks []Stack
	files  map[string]string // stack name to its stack file
}

func (a *App) handleDexNotebookExport(w http.ResponseWriter, r *http.Request) {
	var in dexNbExport
	if !a.dexNbDecode(w, r, &in) {
		return
	}
	if in.Format == "" {
		in.Format = "md"
	}
	if in.Format != "md" && in.Format != "html" && in.Format != "json" {
		writeErr(w, http.StatusBadRequest, "the format is md, html or json")
		return
	}
	if _, err := dexNbTidy(&in.Notebook); err != nil {
		a.dexNbErr(w, err)
		return
	}
	name := stackFileName(strings.ToLower(in.Notebook.Title))
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.%s"`, name, in.Format))
	if in.Format == "json" { // the notebook's own file, to import or run elsewhere
		in.Notebook.ID, in.Notebook.Rev = "", 0
		writeJSON(w, http.StatusOK, in.Notebook)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	seen := map[int64]bool{}
	for i := range in.Notebook.Cells {
		c := &in.Notebook.Cells[i]
		ids := []string{c.ConnectionID}
		for _, s := range c.Servers {
			ids = append(ids, s.ConnectionID)
		}
		for _, id := range ids {
			ref, err := dexParseID(id)
			if err != nil || seen[ref.StackID] {
				continue
			}
			seen[ref.StackID] = true
			st, err := a.store.GetStack(ref.StackID)
			if err != nil {
				continue
			}
			in.stacks = append(in.stacks, st)
			exact := map[string]string{} // as the server printed it, where it was asked
			deps, _ := a.store.ListDeployments(st.ID)
			for _, d := range deps {
				var cfg map[string]any
				json.Unmarshal(d.Config, &cfg)
				exact[d.NodeID] = cfgString(cfg, "serverVersion")
			}
			for _, t := range a.dexStackTargets(ctx, st) {
				if v := exact[t.Conn.NodeID]; v != "" && !isProxyConnKind(t.Conn.Kind) {
					t.Conn.Version = v
				}
				in.lab = append(in.lab, t.Conn)
			}
			if in.StackFile {
				if b, err := dexNbStackFile(st); err == nil {
					if in.files == nil {
						in.files = map[string]string{}
					}
					in.files[st.Name] = string(b)
				}
			}
		}
	}
	if in.Format == "html" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(in.html()))
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Write([]byte(in.markdown()))
}

// ---------------------------------------------------------------- hosts and addresses

var (
	dexReHostArg = regexp.MustCompile(`(?i)(\b(?:MASTER_HOST|SOURCE_HOST|host|hostaddr|hostname|report_host)\s*=\s*['"]?)([A-Za-z0-9][\w.-]*)`)
	dexReURIHost = regexp.MustCompile(`(\b[A-Za-z][\w+.-]*://(?:[^\s/@'"]*@)?)([A-Za-z0-9][\w.-]*)`)
)

// dexNbScrub returns the function that takes hosts and addresses from outside the lab out of a text.
func (x *dexNbExport) scrub() func(string) string {
	known := map[string]bool{"localhost": true}
	add := func(s string) {
		if s = strings.ToLower(s); s != "" {
			known[s] = true
			known[strings.SplitN(s, ".", 2)[0]] = true
		}
	}
	for _, c := range x.lab {
		add(c.Label)
		add(c.Host)
	}
	for _, st := range x.stacks { // the nodes that are not databases too, and those not running
		doc := buildDoc(st)
		for _, n := range doc.Nodes {
			add(n.Label)
		}
		for _, h := range stackHostnames(doc) {
			add(h)
		}
	}
	for _, c := range x.Notebook.Cells {
		if i := strings.LastIndex(c.Connection, " · "); i >= 0 {
			add(c.Connection[i+len(" · "):])
		}
	}
	tok := map[string]string{}
	token := func(kind, v string) string {
		k := kind + v
		if tok[k] == "" {
			n := 1
			for have := range tok {
				if strings.HasPrefix(have, kind) {
					n++
				}
			}
			tok[k] = fmt.Sprintf("%s-%d", kind, n)
		}
		return tok[k]
	}
	domain := "." + strings.ToLower(envOr("DOMAIN", "example.net"))
	host := func(re *regexp.Regexp, s string) string {
		return re.ReplaceAllStringFunc(s, func(m string) string {
			sm := re.FindStringSubmatch(m)
			h := strings.ToLower(sm[2])
			if known[h] || strings.HasSuffix(h, domain) || caseIPv4Re.MatchString(h) {
				return m
			}
			return sm[1] + token("host", h)
		})
	}
	return func(s string) string {
		s = host(dexReURIHost, host(dexReHostArg, s))
		return caseIPv4Re.ReplaceAllStringFunc(s, func(ip string) string {
			if strings.HasPrefix(ip, "127.") || ip == "0.0.0.0" || strings.HasPrefix(ip, "255.") {
				return ip
			}
			for _, o := range strings.Split(ip, ".") {
				if n, _ := strconv.Atoi(o); n > 255 {
					return ip // a version or a number, not an address
				}
			}
			return token("address", ip)
		})
	}
}

// ---------------------------------------------------------------- the document

// The export is built once as blocks, and written as Markdown or as HTML.
type dexNbBlock struct {
	kind  string // h1 h2 h3 p note code table chart picture
	text  string
	lang  string
	head  []string
	rows  [][]string
	chart *dexNbChart
	// picture is an SVG drawing; text is the same in words.
	picture string
	marks   map[[2]int]bool // table: the cells that were marked as different
	as      bool            // text is kept as it is: a stack file, whose addresses are the lab's own
}

// dexShownCell is dexCellText for a column: a time is written as the clients print it, not in the
// form the page's data carries.
func dexShownCell(c dexColumn, v any) string {
	s := dexCellText(v)
	if c.SemanticType != dexSemDateTime && c.SemanticType != dexSemDate {
		return s
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	if c.SemanticType == dexSemDate {
		return t.Format(time.DateOnly)
	}
	s = strings.TrimSuffix(strings.TrimRight(t.Format("2006-01-02 15:04:05.000000"), "0"), ".")
	if strings.EqualFold(c.DatabaseType, "timestamptz") {
		s += "+00"
	}
	return s
}

func dexCellText(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case dexBigNum:
		return x.Text
	case dexBinary:
		return fmt.Sprintf("0x%s (%d bytes)", x.Hex, x.Len)
	case map[string]any: // the two above, back from JSON
		switch x["__dbx"] {
		case "bignum":
			return dexStr(x["text"])
		case "binary":
			return fmt.Sprintf("0x%s (%s bytes)", dexStr(x["hex"]), dexCellText(x["len"]))
		}
	case []byte, bool, time.Time:
		return dexStr(x)
	}
	j, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(j)
}

func (x *dexNbExport) blocks() []dexNbBlock {
	nb := x.Notebook
	scrub := x.scrub()
	var out []dexNbBlock
	add := func(b dexNbBlock) {
		if !b.as {
			b.text = scrub(b.text)
		}
		for _, r := range b.rows {
			for i := range r {
				r[i] = scrub(r[i])
			}
		}
		out = append(out, b)
	}
	add(dexNbBlock{kind: "h1", text: nb.Title})
	x.labBlocks(add)
	x.settings(add)
	byID := map[string]int{}
	for i, c := range nb.Cells {
		byID[c.ID] = i + 1
	}
	for i, c := range nb.Cells {
		if c.Kind == dexCellNote {
			add(dexNbBlock{kind: "note", text: c.Text})
			continue
		}
		title := c.Title
		if title == "" {
			title = map[string]string{dexCellQuery: "Statement", dexCellChart: "Chart", dexCellCheck: "Check " + c.Ref,
				dexCellRun: "Query Runner run", dexCellWatch: "Watch", dexCellKept: firstNonEmpty(c.From, "Kept")}[c.Kind]
		}
		add(dexNbBlock{kind: "h3", text: fmt.Sprintf("%d. %s", i+1, title)})
		switch c.Kind {
		case dexCellQuery, dexCellCheck, dexCellKept, dexCellWatch:
			if c.Picture != "" {
				add(dexNbBlock{kind: "picture", lang: "mermaid", text: c.Text, picture: c.Picture})
			} else if c.Text != "" {
				if c.Measured {
					add(dexNbBlock{kind: "p", text: "The plan, measured by running this (a write is rolled back):"})
				} else if c.Explain {
					add(dexNbBlock{kind: "p", text: "The plan of:"})
				}
				add(dexNbBlock{kind: "code", lang: dexNbLang(c), text: c.Text})
			}
			if c.Kind == dexCellKept && c.Result == nil && c.Connection != "" {
				add(dexNbBlock{kind: "p", text: "Seen" + dexNbOn(c.Connection, c.Database) + "."})
			}
			x.values(add, c)
			x.locks(add, c)
			for _, p := range c.Plans {
				add(dexNbBlock{kind: "p", text: p.Label + ":"})
				add(dexNbBlock{kind: "code", lang: "text", text: p.Text})
			}
			if c.Watch != nil {
				x.watch(add, c.Watch)
			}
			if c.Result == nil && c.Watch == nil && c.Kind != dexCellKept {
				add(dexNbBlock{kind: "p", text: "Not run" + dexNbOn(c.Connection, c.Database) + "."})
			}
			x.result(add, c.Engine, c.Result)
			x.result(add, c.Engine, c.Other)
		case dexCellChart:
			if c.Chart == nil || len(c.Chart.Points) == 0 {
				add(dexNbBlock{kind: "p", text: "Not drawn yet."})
				break
			}
			if n := byID[c.Chart.From]; n > 0 {
				t := fmt.Sprintf("The result of %d.", n)
				if c.Chart.Note != "" {
					t += " " + capitalize(c.Chart.Note) + "."
				}
				add(dexNbBlock{kind: "p", text: t})
			}
			var rows [][]string
			head, series := []string{"", "Value"}, false
			for _, p := range c.Chart.Points {
				series = series || p.Series != ""
			}
			if series {
				head = []string{"", "Series", "Value"}
			}
			for _, p := range c.Chart.Points {
				y := ""
				if p.Y != nil {
					y = dexCellText(*p.Y)
				}
				if series {
					rows = append(rows, []string{p.X, p.Series, y})
				} else {
					rows = append(rows, []string{p.X, y})
				}
			}
			add(dexNbBlock{kind: "chart", chart: c.Chart, head: head, rows: rows})
		case dexCellRun:
			x.run(add, c)
		}
	}
	names := make([]string, 0, len(x.files))
	for name := range x.files {
		names = append(names, name)
	}
	sort.Strings(names)
	for i, name := range names {
		if i == 0 {
			add(dexNbBlock{kind: "h2", text: "Make this lab"})
		}
		file := stackFileName(name) + ".yaml"
		add(dexNbBlock{kind: "p", text: fmt.Sprintf("Save this as %s and run: dbcanvas up -f %s --wait", file, file)})
		add(dexNbBlock{kind: "code", lang: "yaml", text: x.files[name], as: true})
	}
	return out
}

func dexNbLang(c dexNbCell) string {
	if c.Lang != "" {
		return c.Lang
	}
	switch c.Engine {
	case dexMongoDB:
		if strings.HasPrefix(strings.TrimSpace(c.Text), "{") {
			return "json"
		}
		return "js"
	case dexValkey:
		return "text"
	}
	return "sql"
}

func dexNbOn(conn, db string) string {
	if conn == "" {
		return ""
	}
	if db != "" {
		db = ", database " + db
	}
	return " on " + conn + db
}

// labBlocks is the lab: the servers of its stacks, or those the cells name when it is gone.
func (x *dexNbExport) labBlocks(add func(dexNbBlock)) {
	var rows [][]string
	version := map[string]string{}
	for _, c := range x.Notebook.Cells {
		if r := c.Result; r != nil && r.Version != "" {
			version[c.ConnectionID] = r.Version
		}
	}
	for _, c := range x.lab {
		rows = append(rows, []string{c.StackName, c.Label, strings.TrimSpace(c.Product + " " + dexNbVersion(dexNbExact(c.Version, version[c.ID]))), c.Role})
	}
	if len(rows) > 0 && len(x.stacks) > 0 {
		defer func() {
			for _, l := range dexNbTopology(x.stacks) {
				add(dexNbBlock{kind: "p", text: l})
			}
		}()
	}
	if len(rows) == 0 {
		seen := map[string]bool{}
		for _, c := range x.Notebook.Cells {
			for _, r := range []*dexNbResult{c.Result, c.Other} {
				if r == nil || r.Connection == "" || seen[r.Connection] {
					continue
				}
				seen[r.Connection] = true
				stack, node, _ := strings.Cut(r.Connection, " · ")
				rows = append(rows, []string{stack, node, strings.TrimSpace(r.Product + " " + dexNbVersion(r.Version)), ""})
			}
		}
	}
	if len(rows) > 0 {
		add(dexNbBlock{kind: "h2", text: "The lab"})
		add(dexNbBlock{kind: "table", head: []string{"Stack", "Server", "Version", "Role"}, rows: rows})
	}
}

func (x *dexNbExport) result(add func(dexNbBlock), engine string, r *dexNbResult) {
	if r == nil {
		return
	}
	line := "Ran" + dexNbOn(r.Connection, r.Database)
	if v := strings.TrimSpace(r.Product + " " + dexNbVersion(r.Version)); v != "" {
		line += " (" + v + ")"
	}
	if x.Timings {
		if t, err := time.Parse(time.RFC3339, r.At); err == nil {
			line += " at " + t.UTC().Format("2006-01-02 15:04:05") + " UTC"
		}
		line += fmt.Sprintf(", %s ms", strconv.FormatFloat(r.DurationMs, 'f', 1, 64))
	}
	if r.Connection != "" {
		add(dexNbBlock{kind: "p", text: line + "."})
	}
	for si, s := range r.Sets {
		if len(r.Sets) > 1 && s.Statement != "" {
			add(dexNbBlock{kind: "code", lang: "sql", text: s.Statement})
		}
		if len(s.Columns) == 0 {
			t := s.Message
			if s.AffectedRows > 0 {
				t = fmt.Sprintf("%d %s", s.AffectedRows, plural(int(s.AffectedRows), "row changed", "rows changed"))
			}
			add(dexNbBlock{kind: "p", text: strings.TrimSuffix(firstNonEmpty(t, "Done, with no result"), ".") + "."})
			continue
		}
		// One column of text is a plan or a status page: it reads as it was printed.
		if len(s.Columns) == 1 && (s.Kind == dexSetExplain || len(s.Rows) == 1 && strings.Contains(dexCellText(s.Rows[0][0]), "\n")) {
			var lines []string
			for _, row := range s.Rows {
				lines = append(lines, dexCellText(row[0]))
			}
			add(dexNbBlock{kind: "code", lang: "text", text: strings.Join(lines, "\n")})
			continue
		}
		if dexNbWide(s) {
			n := min(len(s.Rows), dexNbVerticalRows)
			add(dexNbBlock{kind: "code", lang: "text", text: dexNbVertical(engine, s.Columns, s.Rows[:n])})
			if all := max(s.RowCount, len(s.Rows)); all > n {
				add(dexNbBlock{kind: "p", text: fmt.Sprintf("The first %d of %d rows.", n, all)})
			}
			continue
		}
		b := dexNbBlock{kind: "table", marks: map[[2]int]bool{}}
		if si == 0 {
			for _, m := range r.Marks {
				b.marks[m] = true
			}
		}
		for _, c := range s.Columns {
			b.head = append(b.head, c.Name)
		}
		for i, row := range s.Rows {
			if i == dexNbExportRows {
				break
			}
			var cells []string
			for k, v := range row {
				var c dexColumn
				if k < len(s.Columns) {
					c = s.Columns[k]
				}
				cells = append(cells, dexCut(dexShownCell(c, v), 300))
			}
			b.rows = append(b.rows, cells)
		}
		add(b)
		if n := max(s.RowCount, len(s.Rows)); n > len(b.rows) {
			add(dexNbBlock{kind: "p", text: fmt.Sprintf("The first %d of %d rows.", len(b.rows), n)})
		} else if len(b.rows) == 0 {
			add(dexNbBlock{kind: "p", text: "No rows."})
		}
	}
	if r.Error != nil {
		add(dexNbBlock{kind: "code", lang: "text", text: firstNonEmpty(r.Error.Display, r.Error.Message)})
	}
	for _, w := range r.Warnings { // a check's notes beside its rows are here too
		add(dexNbBlock{kind: "p", text: w})
	}
}

func (x *dexNbExport) run(add func(dexNbBlock), c dexNbCell) {
	if c.Run == nil {
		add(dexNbBlock{kind: "p", text: "The run " + c.Ref + " was not read."})
		return
	}
	r := c.Run
	t := "Outcome: " + r.Outcome
	if r.Message != "" {
		t += ". " + strings.TrimSuffix(r.Message, ".")
	}
	if r.Scenario != "" {
		t = "Scenario " + r.Scenario + ". " + t
	}
	add(dexNbBlock{kind: "p", text: t + "."})
	b := dexNbBlock{kind: "table", head: []string{"Card", "Server", "Sessions", "Runs", "Failed"}}
	if x.Timings {
		b.head = append(b.head, "p50 ms", "p95 ms")
	}
	b.head = append(b.head, "Errors", "Waited for")
	for _, k := range r.Cards {
		row := []string{k.Label, k.Server, strconv.Itoa(k.Sessions), strconv.FormatInt(k.Completed, 10), strconv.FormatInt(k.Failed, 10)}
		if x.Timings {
			row = append(row, strconv.FormatFloat(k.P50Ms, 'f', 1, 64), strconv.FormatFloat(k.P95Ms, 'f', 1, 64))
		}
		b.rows = append(b.rows, append(row, k.Errors, k.Waits))
	}
	add(b)
	for _, k := range r.Cards {
		if k.SQL != "" {
			add(dexNbBlock{kind: "p", text: k.Label + ":"})
			add(dexNbBlock{kind: "code", lang: "sql", text: k.SQL})
		}
	}
	for _, e := range r.Expect {
		add(dexNbBlock{kind: "p", text: e})
	}
}

// ---------------------------------------------------------------- Markdown

func (x *dexNbExport) markdown() string {
	var b strings.Builder
	cell := func(s string) string {
		return strings.NewReplacer("|", `\|`, "\r", "", "\n", "<br>").Replace(s)
	}
	for _, k := range x.blocks() {
		switch k.kind {
		case "h1":
			b.WriteString("# " + k.text)
		case "h2":
			b.WriteString("## " + k.text)
		case "h3":
			b.WriteString("### " + k.text)
		case "code", "picture":
			fence := "```"
			for strings.Contains(k.text, fence) {
				fence += "`"
			}
			b.WriteString(fence + k.lang + "\n" + strings.TrimRight(k.text, "\n") + "\n" + fence)
		case "table", "chart":
			b.WriteString("| " + strings.Join(dexMap(k.head, cell), " | ") + " |\n|" + strings.Repeat(" --- |", len(k.head)))
			for i, r := range k.rows {
				out := dexMap(r, cell)
				for j := range out {
					if k.marks[[2]int{i, j}] && strings.TrimSpace(out[j]) != "" {
						out[j] = "**" + out[j] + "**"
					}
				}
				b.WriteString("\n| " + strings.Join(out, " | ") + " |")
			}
		default:
			b.WriteString(strings.TrimSpace(k.text))
		}
		b.WriteString("\n\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

func dexMap(in []string, f func(string) string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = f(s)
	}
	return out
}

// ---------------------------------------------------------------- HTML

const dexNbCSS = `:root{color-scheme:light dark;--fg:#1c2330;--mut:#5b6575;--bg:#fff;--box:#f4f6f9;--line:#d9dee6;--bar:#2a78d6}
@media(prefers-color-scheme:dark){:root{--fg:#e5e9f0;--mut:#9aa5b5;--bg:#12161d;--box:#1b212b;--line:#2c3541;--bar:#3987e5}}
body{font:15px/1.55 system-ui,sans-serif;color:var(--fg);background:var(--bg);max-width:980px;margin:2rem auto;padding:0 1rem}
h1{font-size:1.6rem}h2{font-size:1.2rem;margin-top:2rem}h3{font-size:1rem;margin-top:1.6rem}
pre{background:var(--box);border:1px solid var(--line);border-radius:6px;padding:.7rem;overflow:auto;font-size:13px}
code{font-family:ui-monospace,Menlo,Consolas,monospace}
.t{overflow:auto}table{border-collapse:collapse;font-size:13px}th,td{border:1px solid var(--line);padding:.25rem .5rem;text-align:left;vertical-align:top;white-space:pre-wrap}th{background:var(--box)}.m{background:color-mix(in srgb,#e0a100 22%,transparent);font-weight:600}
svg text{fill:var(--fg);font-size:12px}svg .b{fill:var(--bar)}svg .l{stroke:var(--bar);fill:none;stroke-width:2}svg .a{stroke:var(--line)}`

func (x *dexNbExport) html() string {
	var b strings.Builder
	e := html.EscapeString
	fmt.Fprintf(&b, "<!doctype html>\n<html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>%s</title><style>%s</style></head><body>\n", e(x.scrub()(x.Notebook.Title)), dexNbCSS)
	table := func(k dexNbBlock) {
		b.WriteString(`<div class="t"><table><tr>`)
		for _, h := range k.head {
			b.WriteString("<th>" + e(h) + "</th>")
		}
		b.WriteString("</tr>")
		for i, r := range k.rows {
			b.WriteString("<tr>")
			for j, c := range r {
				if k.marks[[2]int{i, j}] {
					b.WriteString(`<td class="m">` + e(c) + "</td>")
					continue
				}
				b.WriteString("<td>" + e(c) + "</td>")
			}
			b.WriteString("</tr>")
		}
		b.WriteString("</table></div>\n")
	}
	for _, k := range x.blocks() {
		switch k.kind {
		case "h1", "h2", "h3":
			fmt.Fprintf(&b, "<%s>%s</%s>\n", k.kind, e(k.text), k.kind)
		case "code":
			b.WriteString("<pre><code>" + e(strings.TrimRight(k.text, "\n")) + "</code></pre>\n")
		case "table":
			table(k)
		case "chart":
			b.WriteString(dexNbSVG(k))
		case "picture":
			// As an image, so that nothing in the drawing can run or fetch anything.
			fmt.Fprintf(&b, "<img alt=\"%s\" style=\"max-width:100%%\" src=\"data:image/svg+xml;base64,%s\">\n", e(dexCut(k.text, 60)), base64.StdEncoding.EncodeToString([]byte(k.picture)))
		case "note":
			b.WriteString(dexNbNote(k.text))
		default:
			b.WriteString("<p>" + e(k.text) + "</p>\n")
		}
	}
	b.WriteString("</body></html>\n")
	return b.String()
}

// dexNbSVG draws a chart's points: a line for a line or an area, bars for the rest.
func dexNbSVG(k dexNbBlock) string {
	var spec struct {
		Type string `json:"type"`
	}
	json.Unmarshal(k.chart.Spec, &spec)
	pts := k.chart.Points
	top, low := 0.0, 0.0
	many := map[string]bool{}
	for _, p := range pts {
		many[p.Series] = true
		if p.Y != nil {
			top, low = math.Max(top, *p.Y), math.Min(low, *p.Y)
		}
	}
	if top == low {
		top = low + 1
	}
	var b strings.Builder
	e := html.EscapeString
	if (spec.Type == "line" || spec.Type == "area") && len(pts) > 1 && len(many) == 1 {
		const w, h = 900.0, 220.0
		fmt.Fprintf(&b, `<svg viewBox="0 0 960 270" role="img" width="100%%"><line class="a" x1="50" y1="230" x2="950" y2="230"/><text x="0" y="16">%s</text><text x="0" y="230">%s</text><polyline class="l" points="`, e(dexCellText(top)), e(dexCellText(low)))
		for i, p := range pts {
			if p.Y != nil {
				fmt.Fprintf(&b, "%.1f,%.1f ", 50+w*float64(i)/float64(len(pts)-1), 10+h*(top-*p.Y)/(top-low))
			}
		}
		fmt.Fprintf(&b, `"/><text x="50" y="250">%s</text><text x="950" y="250" text-anchor="end">%s</text></svg>`+"\n", e(pts[0].X), e(pts[len(pts)-1].X))
		return b.String()
	}
	if len(pts) > 60 {
		pts = pts[:60]
	}
	fmt.Fprintf(&b, `<svg viewBox="0 0 960 %d" role="img" width="100%%">`, len(pts)*22+8)
	for i, p := range pts {
		name := p.X
		if p.Series != "" {
			name += ", " + p.Series
		}
		v, label := 0.0, "none"
		if p.Y != nil {
			v, label = *p.Y, dexCellText(*p.Y)
		}
		w := 560 * math.Max(v, 0) / math.Max(top, 1e-300)
		fmt.Fprintf(&b, `<text x="250" y="%d" text-anchor="end">%s</text><rect class="b" x="260" y="%d" width="%.1f" height="16" rx="2"/><text x="%.1f" y="%d">%s</text>`,
			i*22+17, e(dexCut(name, 34)), i*22+4, w, 266+w, i*22+17, e(label))
	}
	b.WriteString("</svg>\n")
	return b.String()
}

var (
	dexReMdCode = regexp.MustCompile("`([^`]+)`")
	dexReMdBold = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	dexReMdEm   = regexp.MustCompile(`\*([^*\s][^*]*)\*`)
	dexReMdLink = regexp.MustCompile(`\[([^\]]+)\]\(((?:https?://|mailto:)[^)\s]+)\)`)
	dexReMdItem = regexp.MustCompile(`^\s*(?:[-*]|(\d+)\.)\s+(.*)$`)
	dexReMdHead = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
)

// dexNbNote renders a note as the page does (web/src/lib/scratch/markdown.jsx): headings, lists,
// quotes, code, bold, italic and links. The text is escaped first, so a note cannot add markup.
func dexNbNote(src string) string {
	inline := func(s string) string {
		s = html.EscapeString(s)
		// Code is set aside, so what is in it is not read as bold or as a link.
		var code []string
		s = dexReMdCode.ReplaceAllStringFunc(s, func(m string) string {
			code = append(code, "<code>"+m[1:len(m)-1]+"</code>")
			return fmt.Sprintf("\x00%d\x00", len(code)-1)
		})
		s = dexReMdLink.ReplaceAllString(s, `<a href="$2" rel="noopener noreferrer">$1</a>`)
		s = dexReMdEm.ReplaceAllString(dexReMdBold.ReplaceAllString(s, "<strong>$1</strong>"), "<em>$1</em>")
		for i, c := range code {
			s = strings.Replace(s, fmt.Sprintf("\x00%d\x00", i), c, 1)
		}
		return s
	}
	var b strings.Builder
	list, para := "", []string{}
	flush := func() {
		if len(para) > 0 {
			b.WriteString("<p>" + inline(strings.Join(para, "\n")) + "</p>\n")
			para = para[:0]
		}
		if list != "" {
			b.WriteString("</" + list + ">\n")
			list = ""
		}
	}
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if strings.HasPrefix(l, "```") {
			flush()
			var body []string
			for i++; i < len(lines) && !strings.HasPrefix(lines[i], "```"); i++ {
				body = append(body, lines[i])
			}
			b.WriteString("<pre><code>" + html.EscapeString(strings.Join(body, "\n")) + "</code></pre>\n")
			continue
		}
		if h := dexReMdHead.FindStringSubmatch(l); h != nil {
			flush()
			n := min(len(h[1])+1, 6) // the notebook's title is the page's only h1
			fmt.Fprintf(&b, "<h%d>%s</h%d>\n", n, inline(h[2]), n)
			continue
		}
		if m := dexReMdItem.FindStringSubmatch(l); m != nil {
			kind := "ul"
			if m[1] != "" {
				kind = "ol"
			}
			if list != kind {
				flush()
				b.WriteString("<" + kind + ">")
				list = kind
			}
			b.WriteString("<li>" + inline(m[2]) + "</li>")
			continue
		}
		switch t := strings.TrimSpace(l); {
		case t == "":
			flush()
		case t == "---":
			flush()
			b.WriteString("<hr>\n")
		case strings.HasPrefix(t, ">"):
			flush()
			b.WriteString("<blockquote>" + inline(strings.TrimSpace(t[1:])) + "</blockquote>\n")
		default:
			if list != "" {
				flush()
			}
			para = append(para, l)
		}
	}
	flush()
	return b.String()
}
