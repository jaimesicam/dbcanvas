package main

// Database Explorer — the parts of a notebook's write-up beside statements and tables: the lab's
// topology and stack file, the settings the cells read or changed, wide results as the clients'
// vertical text, watches and lock waits.

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

const (
	dexNbVerticalRows = 20
	dexNbPageWidth    = 150 // characters: a table wider than this does not fit a page
	dexNbSettingRows  = 40  // settings listed of one cell
)

// ---------------------------------------------------------------- the lab

var dexReExact = regexp.MustCompile(`\d+(?:\.\d+)+(?:-[\w.+~]+)*`)

// dexNbVersion is the number in a server's banner: "PostgreSQL 16.4 on x86_64-pc-linux-gnu, compiled
// by …" is 16.4.
func dexNbVersion(banner string) string {
	return firstNonEmpty(dexReExact.FindString(strings.TrimPrefix(banner, "5.5.5-")), banner)
}

// dexNbExact prefers what the canvas knows when it is the whole version, else what a cell was told.
func dexNbExact(canvas, cell string) string {
	if cell == "" || strings.Count(canvas, ".") > 1 {
		return canvas
	}
	return cell
}

// dexNbTopology says in words what stands where on the canvas: its clusters, what is in front of
// what, what replicates to what, and the nodes that are not databases.
func dexNbTopology(stacks []Stack) []string {
	var out []string
	for _, st := range stacks {
		doc := buildDoc(st)
		name := map[string]string{}
		members := map[string][]string{}
		for _, n := range doc.Nodes {
			name[n.ID] = n.Label
			members[n.FrameID] = append(members[n.FrameID], n.Label)
		}
		var lines, other []string
		for _, f := range doc.Frames {
			name[f.ID] = f.Label
			if len(members[f.ID]) > 0 {
				lines = append(lines, fmt.Sprintf("%s is %s: %s.", f.Label, scProductLabel(f.Type), strings.Join(members[f.ID], ", ")))
			}
		}
		for _, e := range doc.Edges {
			a, b := name[e.From.Node], name[e.To.Node]
			switch {
			case a == "" || b == "":
			case e.Type == "async":
				lines = append(lines, fmt.Sprintf("%s replicates to %s.", a, b))
			case e.Type == "bidir":
				lines = append(lines, fmt.Sprintf("%s and %s replicate to each other.", a, b))
			default:
				lines = append(lines, fmt.Sprintf("%s is behind %s.", a, b))
			}
		}
		for _, n := range doc.Nodes {
			if n.FrameID == "" && scEngineOf(n.Type) == "" && !slices.Contains([]string{"haproxy", "proxysql", "pgbouncer", "aio"}, n.Type) {
				other = append(other, fmt.Sprintf("%s (%s)", n.Label, scProductLabel(n.Type)))
			}
		}
		if len(other) > 0 {
			lines = append(lines, "Also there: "+strings.Join(other, ", ")+".")
		}
		if len(lines) > 0 {
			out = append(out, "In "+st.Name+": "+strings.Join(lines, " "))
		}
	}
	return out
}

// dexNbStackFile is a stack's file without its passwords: an empty one is made anew when the lab
// is deployed.
func dexNbStackFile(st Stack) ([]byte, error) {
	b, err := encodeStackFile(st)
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	found := false
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(n.Content); i += 2 {
				k, v := n.Content[i], n.Content[i+1]
				if v.Kind == yaml.ScalarNode && v.Tag == "!!str" && v.Value != "" && dexReSecretKey.MatchString(k.Value) {
					v.SetString("")
					found = true
				}
			}
		}
		if n.Kind == yaml.ScalarNode && n.Tag == "!!str" {
			if m := dexMaskText("", n.Value); m != n.Value {
				n.SetString(m)
				found = true
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(&doc)
	if !found {
		return b, nil
	}
	var sb strings.Builder
	enc := yaml.NewEncoder(&sb)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	return []byte("# Passwords were left out. An empty one is made anew when the lab is deployed.\n" + sb.String()), nil
}

var dexReSecretKey = regexp.MustCompile(`(?i)(password|passwd|passphrase|secret|token|accesskey|privatekey)$`)

// ---------------------------------------------------------------- settings

var (
	dexReSetPart   = regexp.MustCompile("(?is)^\\s*(?:(GLOBAL|SESSION|LOCAL|PERSIST_ONLY|PERSIST)\\s+|@@(?:(global|session|local|persist_only|persist)\\.)?)?[`\"]?([a-z_][\\w.]*)[`\"]?\\s*(?::=|=|\\bTO\\b)\\s*(.+?)\\s*$")
	dexReSysVar    = regexp.MustCompile("(?i)@@(?:(?:global|session|local|persist)\\.)?`?([a-z_]\\w*)`?")
	dexReShowVar   = regexp.MustCompile(`(?i)^\s*SHOW\s+(?:(?:GLOBAL|SESSION|LOCAL)\s+)?VARIABLES\b`)
	dexRePGShow    = regexp.MustCompile(`(?i)^\s*SHOW\s+([a-z_][\w.]*)\s*$`)
	dexReSetTables = regexp.MustCompile(`(?i)\b(?:pg_settings|pg_file_settings|(?:global|session)_variables|persisted_variables|variables_info)\b`)
	dexReMongoSet  = regexp.MustCompile(`["']?setParameter["']?\s*:\s*[\w().]+\s*,\s*(.+?)\s*\}`)
)

// settings lists what the cells read of the servers' settings, and what they changed.
func (x *dexNbExport) settings(add func(dexNbBlock)) {
	b := dexNbBlock{kind: "table", head: []string{"Setting", "Value", "", "Where", "Cell"}}
	for i := range x.Notebook.Cells {
		c := &x.Notebook.Cells[i]
		if c.Kind == dexCellNote || c.Result == nil || c.Result.Error != nil {
			continue
		}
		list := dexNbSettingsOf(c)
		for k, s := range list {
			if k == dexNbSettingRows {
				b.rows = append(b.rows, []string{fmt.Sprintf("and %d more", len(list)-k), "", "read", c.Result.Connection, strconv.Itoa(i + 1)})
				break
			}
			b.rows = append(b.rows, []string{s.name, s.value, s.did, c.Result.Connection, strconv.Itoa(i + 1)})
		}
	}
	if len(b.rows) > 0 {
		add(dexNbBlock{kind: "h2", text: "Settings read or changed"})
		add(b)
	}
}

type dexNbSetting struct{ name, value, did string }

func dexNbSettingsOf(c *dexNbCell) []dexNbSetting {
	var out []dexNbSetting
	seen := map[string]bool{}
	put := func(name, value, did string) {
		if name != "" && !seen[did+name] {
			seen[did+name] = true
			out = append(out, dexNbSetting{name, dexCut(value, 200), did})
		}
	}
	text, _ := dexNbFill(c)
	stmts := []string{}
	switch c.Engine {
	case dexMySQL, dexPostgres:
		for _, s := range dexSplitSQL(text) {
			stmts = append(stmts, s.Text)
		}
	case dexValkey:
		for _, l := range strings.Split(text, "\n") {
			f, err := dexSplitCommand(l)
			if err != nil || len(f) < 3 || !strings.EqualFold(f[0], "CONFIG") {
				continue
			}
			if strings.EqualFold(f[1], "SET") {
				for i := 2; i+1 < len(f); i += 2 {
					put(f[i], f[i+1], "changed")
				}
			}
		}
		for _, s := range c.Result.Sets {
			if f := strings.Fields(s.Statement); len(f) > 2 && strings.EqualFold(f[0], "CONFIG") && strings.EqualFold(f[1], "GET") {
				for _, r := range s.Rows {
					if len(r) > 1 {
						put(dexCellText(r[len(r)-2]), dexCellText(r[len(r)-1]), "read")
					}
				}
			}
		}
	case dexMongoDB:
		if m := dexReMongoSet.FindStringSubmatch(text); m != nil {
			if k, v, ok := strings.Cut(m[1], ":"); ok {
				put(strings.Trim(k, `"' `), strings.TrimSpace(v), "changed")
			}
		}
	}
	for _, s := range stmts {
		verb := dexVerbOf(s)
		rest := strings.TrimSpace(s)
		if verb == "ALTER" {
			if m := regexp.MustCompile(`(?is)^ALTER\s+SYSTEM\s+SET\s+(.*)$`).FindStringSubmatch(rest); m != nil {
				verb, rest = "SET", "SET "+m[1]
			}
		}
		if verb == "SET" && len(rest) > 3 {
			scope := ""
			for _, p := range dexNbCommas(rest[3:], c.Engine) {
				m := dexReSetPart.FindStringSubmatch(p)
				if m == nil || slices.Contains([]string{"names", "password", "role", "transaction"}, strings.ToLower(m[3])) {
					continue
				}
				if k := strings.ToLower(m[1] + m[2]); k != "" {
					scope = k
				}
				name := m[3]
				if scope != "" && scope != "session" && scope != "local" {
					name += " (" + strings.ReplaceAll(scope, "_", " ") + ")"
				}
				put(name, m[4], "changed")
			}
		}
	}
	for si, s := range c.Result.Sets {
		st := s.Statement
		if st == "" && len(stmts) == len(c.Result.Sets) {
			st = stmts[si]
		}
		cols := map[string]int{}
		for i, col := range s.Columns {
			if _, ok := cols[strings.ToLower(col.Name)]; !ok {
				cols[strings.ToLower(col.Name)] = i
			}
		}
		if len(s.Rows) == 0 || c.Kind == dexCellKept {
			continue
		}
		if m := dexRePGShow.FindStringSubmatch(st); m != nil && c.Engine == dexPostgres && len(s.Columns) == 1 && len(s.Rows) == 1 {
			put(m[1], dexCellText(s.Rows[0][0]), "read")
		}
		for _, m := range dexReSysVar.FindAllStringSubmatch(st, -1) {
			for i, col := range s.Columns { // the column is named as it was asked for
				n := dexReSysVar.FindString(col.Name)
				if strings.EqualFold(col.Name, m[1]) || n == col.Name && strings.EqualFold(n[strings.LastIndexAny(n, "@.")+1:], m[1]) {
					put(m[1], dexCellText(s.Rows[0][i]), "read")
				}
			}
			if verb := dexVerbOf(st); verb == "SELECT" && !seen["read"+m[1]] {
				put(m[1], "", "read")
			}
		}
		if !dexReShowVar.MatchString(st) && !dexReSetTables.MatchString(st) {
			continue
		}
		name, value := -1, -1
		for _, k := range []string{"variable_name", "name", "setting_name"} {
			if i, ok := cols[k]; ok && name < 0 {
				name = i
			}
		}
		for _, k := range []string{"value", "variable_value", "current_value", "setting"} {
			if i, ok := cols[k]; ok && value < 0 {
				value = i
			}
		}
		if name < 0 || value < 0 {
			continue
		}
		for _, r := range s.Rows {
			put(dexCellText(r[name]), dexCellText(r[value]), "read")
		}
	}
	return out
}

// dexNbCommas splits a SET's assignments: at the commas outside quotes and parentheses. In
// PostgreSQL a comma goes on with the value.
func dexNbCommas(s, engine string) []string {
	if engine == dexPostgres {
		return []string{s}
	}
	var out []string
	depth, from, q := 0, 0, byte(0)
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case q != 0:
			if c == '\\' {
				i++
			} else if c == q {
				q = 0
			}
		case c == '\'' || c == '"' || c == '`':
			q = c
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == ',' && depth == 0:
			out = append(out, s[from:i])
			from = i + 1
		}
	}
	return append(out, s[from:])
}

// ---------------------------------------------------------------- wide results

// dexNbWide: the result is wider than a page, so it reads better one value a line.
func dexNbWide(s dexResultSet) bool {
	if len(s.Rows) == 0 || len(s.Columns) < 4 {
		return false
	}
	w := 0
	for i, c := range s.Columns {
		n := utf8.RuneCountInString(c.Name)
		for _, r := range s.Rows[:min(len(s.Rows), dexNbExportRows)] {
			if i < len(r) {
				n = max(n, min(60, utf8.RuneCountInString(dexShownCell(c, r[i]))))
			}
		}
		w += n + 3
	}
	return w > dexNbPageWidth
}

// dexNbVertical writes rows as `mysql … \G` or `psql \x` prints them (lib/dbxText.js toVertical).
func dexNbVertical(engine string, cols []dexColumn, rows [][]any) string {
	var b strings.Builder
	cell := func(i int, r []any) string {
		if i >= len(r) || r[i] == nil && engine == dexPostgres {
			return ""
		}
		return dexCut(dexShownCell(cols[i], r[i]), dexNbMaxCell)
	}
	width := func(s string) int { return utf8.RuneCountInString(s) }
	name, value := 0, 0
	for i, c := range cols {
		name = max(name, width(c.Name))
		for _, r := range rows {
			for _, l := range strings.Split(cell(i, r), "\n") {
				value = max(value, width(l))
			}
		}
	}
	for n, r := range rows {
		if engine != dexPostgres {
			fmt.Fprintf(&b, "*************************** %d. row ***************************\n", n+1)
			for i, c := range cols {
				fmt.Fprintf(&b, "%s%s: %s\n", strings.Repeat(" ", name-width(c.Name)), c.Name, cell(i, r))
			}
			continue
		}
		head := fmt.Sprintf("-[ RECORD %d ]", n+1)
		over := len(head) - name // how far the mark reaches past the names
		head += strings.Repeat("-", max(0, -over))
		over = max(over, 0)
		head += "-+-"[min(over, 3):] + strings.Repeat("-", max(0, value-max(0, over-3)))
		b.WriteString(head + "\n")
		for i, c := range cols {
			lines := strings.Split(cell(i, r), "\n")
			for k, l := range lines {
				h, more := c.Name, ""
				if k > 0 {
					h = ""
				}
				if k < len(lines)-1 {
					more = strings.Repeat(" ", value-width(l)) + "+"
				}
				b.WriteString(strings.TrimRight(h+strings.Repeat(" ", name-width(h))+" | "+l+more, " ") + "\n")
			}
		}
	}
	return b.String()
}

// ---------------------------------------------------------------- the other kinds of cell

// values are the statement's parameters as they were given.
func (x *dexNbExport) values(add func(dexNbBlock), c dexNbCell) {
	var out []string
	seen := map[string]bool{}
	for _, p := range dexNbParams(c.Engine, c.Text) {
		n := c.Text[p[0]+1 : p[1]]
		v, ok := c.Params[n]
		if c.Engine == "" || seen[n] || !ok && c.ParamTypes[n] != "null" {
			continue
		}
		seen[n] = true
		out = append(out, ":"+n+" = "+dexNbLiteral(c.Engine, v, c.ParamTypes[n], false))
	}
	if len(out) > 0 {
		add(dexNbBlock{kind: "p", text: "With " + strings.Join(out, ", ") + "."})
	}
}

func (x *dexNbExport) locks(add func(dexNbBlock), c dexNbCell) {
	if len(c.Locks) == 0 {
		return
	}
	b := dexNbBlock{kind: "table", head: []string{"Session", "Runs", "Waits for", "Held by", "Which"}}
	for _, l := range c.Locks {
		thing, holder, does := "", "Not known", ""
		if t := l.Thing; t != nil {
			thing = t.Text
			if t.Data != "" {
				thing += ": " + t.Data
			}
			if t.Index != "" {
				thing += ", index " + t.Index
			}
			if t.Mode != "" {
				thing += ", asked for " + t.Mode
			}
			if t.Held != "" {
				thing += ", held as " + t.Held
			}
		}
		if h := l.Holder; h != nil {
			holder = strings.TrimSpace(h.ID + " " + h.User)
			switch {
			case h.Statement == "":
				does = "What it ran last is not known"
			case h.Idle:
				does = "Runs nothing. Its last statement: " + h.Statement
			default:
				does = "Runs " + h.Statement
			}
		}
		b.rows = append(b.rows, []string{l.ServerID, l.Statement, thing, holder, does})
	}
	add(b)
}

func (x *dexNbExport) watch(add func(dexNbBlock), w *dexNbWatch) {
	add(dexNbBlock{kind: "p", text: fmt.Sprintf("Read %d %s in %s s, every %d s.", w.Readings, plural(w.Readings, "time", "times"),
		strconv.FormatFloat(math.Round(w.TookS), 'f', -1, 64), w.EveryS)})
	b := dexNbBlock{kind: "table", head: []string{"", "Column", "First", "Last", "Per second", "Readings"}}
	for _, l := range w.Lines {
		per := ""
		if l.PerS != nil {
			per = strconv.FormatFloat(*l.PerS, 'f', 2, 64)
		}
		b.rows = append(b.rows, []string{l.Row, l.Column, dexCellText(l.First), dexCellText(l.Last), per, dexNbBars(l.Values)})
	}
	add(b)
	if w.More > 0 {
		add(dexNbBlock{kind: "p", text: fmt.Sprintf("%d more numbers were read and not kept.", w.More)})
	}
}

// dexNbBars is a small line in text, for a document that has no drawing.
func dexNbBars(v []float64) string {
	v = dexNbThin(v, 24)
	if len(v) < 2 {
		return ""
	}
	lo, hi := slices.Min(v), slices.Max(v)
	if lo == hi {
		return "no change"
	}
	marks := []rune("▁▂▃▄▅▆▇█")
	out := make([]rune, len(v))
	for i, x := range v {
		out[i] = marks[int((x-lo)/(hi-lo)*float64(len(marks)-1)+.5)]
	}
	return string(out)
}
