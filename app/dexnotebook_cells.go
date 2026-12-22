package main

// Database Explorer — the notebook's cells that are more than a statement and its result: values
// for a statement's :name parameters, a Watch, and what other pages keep. The page and
// `dbcanvas notebook run` both run cells; Query Runner cells are in dexnotebook_runs.go.

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
)

const (
	dexNbWatchLines = 60  // lines kept of a watch
	dexNbWatchKeep  = 120 // readings kept of a line
	dexNbWatchForS  = 1800
)

// dexNbLock is one lock wait as the waiting panel or Activity showed it.
type dexNbLock struct {
	dexWaitView
	Statement string `json:"statement,omitempty"` // what the waiting session runs
}

// dexNbPlan is a plan as the server gave it, and which one it is.
type dexNbPlan struct {
	Label string `json:"label"`
	Text  string `json:"text"`
}

// dexNbWatch is what a watch read: a line for each number it followed.
type dexNbWatch struct {
	EveryS   int              `json:"everyS"`
	ForS     int              `json:"forS"`
	Readings int              `json:"readings"`
	TookS    float64          `json:"tookS"`
	Lines    []dexNbWatchLine `json:"lines"`
	More     int              `json:"more,omitempty"` // numbers not kept
}

type dexNbWatchLine struct {
	Row    string    `json:"row,omitempty"`
	Column string    `json:"column"`
	First  float64   `json:"first"`
	Last   float64   `json:"last"`
	PerS   *float64  `json:"perS,omitempty"`
	Values []float64 `json:"values"`
}

// ---------------------------------------------------------------- :name parameters

// dexNbParams finds the :name parameters of a statement as lib/dbxTokens.js does: not in a string,
// a comment or a quoted name, and neither ::cast nor := nor a slice.
func dexNbParams(engine, src string) [][2]int {
	switch engine {
	case dexMongoDB:
		return dexParamsMongo(src)
	case dexValkey:
		return dexParamsValkey(src)
	}
	pg := engine == dexPostgres
	word := func(c byte) bool {
		return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
	}
	start := func(c byte) bool { return word(c) && c != '$' && (c < '0' || c > '9') }
	at := func(i int) byte {
		if i >= 0 && i < len(src) {
			return src[i]
		}
		return 0
	}
	quoted := func(i int, backslash bool) int {
		for j := i + 1; j < len(src); j++ {
			if backslash && src[j] == '\\' {
				j++
				continue
			}
			if src[j] == src[i] {
				if at(j+1) == src[i] {
					j++
					continue
				}
				return j + 1
			}
		}
		return len(src)
	}
	line := func(i int) int {
		if j := strings.IndexByte(src[i:], '\n'); j >= 0 {
			return i + j
		}
		return len(src)
	}
	var out [][2]int
	for i := 0; i < len(src); {
		c, d := src[i], at(i+1)
		switch {
		case c == '-' && d == '-' && (engine != dexMySQL || at(i+2) <= ' '), c == '#' && !pg && (engine == dexMySQL || d <= ' '):
			i = line(i)
		case c == '/' && d == '*':
			depth, j := 1, i+2
			for ; j < len(src) && depth > 0; j++ {
				if src[j] == '*' && at(j+1) == '/' {
					depth--
					j++
				} else if pg && src[j] == '/' && at(j+1) == '*' {
					depth++
					j++
				}
			}
			i = j
		case c == '\'':
			i = quoted(i, !pg || (at(i-1) == 'e' || at(i-1) == 'E') && !word(at(i-2)))
		case c == '"':
			i = quoted(i, !pg)
		case c == '`' && !pg:
			i = quoted(i, false)
		case c == '$' && engine != dexMySQL && !word(at(i-1)):
			tag := dexNbDollar.FindString(src[i:])
			if tag == "" {
				i++
			} else if j := strings.Index(src[i+len(tag):], tag); j >= 0 {
				i += j + 2*len(tag)
			} else {
				i = len(src)
			}
		case c == ':' && d == ':':
			i += 2
		case c == ':' && start(d) && !word(at(i-1)) && (i == 0 || !strings.ContainsRune(":[]\"`", rune(at(i-1)))):
			j := i + 2
			for j < len(src) && word(src[j]) && src[j] != '$' && src[j] < 0x80 {
				j++
			}
			out = append(out, [2]int{i, j})
			i = j
		default:
			i++
		}
	}
	return out
}

var (
	dexNbDollar = regexp.MustCompile(`^\$[A-Za-z0-9_]*\$`)
	dexNbNumber = regexp.MustCompile(`^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$`)
)

// dexNbLiteral writes a value in as lib/dbxParams.js paramLiteral does. bare: MongoDB's list goes in
// without its brackets.
func dexNbLiteral(engine string, v any, typ string, bare bool) string {
	mongo, valkey := engine == dexMongoDB, engine == dexValkey
	text := ""
	switch x := v.(type) {
	case nil:
		typ = firstNonEmpty(typ, "null")
	case bool:
		text, typ = strconv.FormatBool(x), firstNonEmpty(typ, "bool")
	default:
		text = dexCellText(v)
	}
	trim := strings.TrimSpace(text)
	if typ == "" && dexNbNumber.MatchString(trim) {
		typ = "number"
	}
	switch typ {
	case "null":
		if valkey {
			return `""`
		} else if mongo {
			return "null"
		}
		return "NULL"
	case "bool":
		on := "FALSE"
		switch strings.ToLower(trim) {
		case "true", "t", "1", "yes", "on":
			on = "TRUE"
		}
		if mongo || valkey {
			return strings.ToLower(on)
		}
		return on
	case "number":
		if dexNbNumber.MatchString(trim) {
			// A plain number in MongoDB's text is a double, which has no room for a long id.
			if n, err := strconv.ParseInt(trim, 10, 64); mongo && err == nil && (n > 1<<53-1 || n < -(1<<53-1)) {
				return `NumberLong("` + trim + `")`
			}
			return trim
		}
	case "list":
		var items []string
		for _, x := range strings.Split(text, ",") {
			if x = strings.TrimSpace(x); x == "" {
				continue
			}
			if n := len(x); n > 1 && x[0] == x[n-1] && (x[0] == '\'' || x[0] == '"') {
				items = append(items, dexNbLiteral(engine, x[1:n-1], "text", false))
			} else {
				items = append(items, dexNbLiteral(engine, x, "", false))
			}
		}
		switch {
		case mongo && !bare:
			return "[" + strings.Join(items, ", ") + "]"
		case valkey:
			return strings.Join(items, " ")
		case len(items) == 0 && !mongo:
			return "NULL"
		}
		return strings.Join(items, ", ")
	}
	if mongo || valkey {
		return dexParamsQuote(engine, text)
	}
	text = strings.ReplaceAll(text, "'", "''")
	if engine != dexPostgres {
		text = strings.ReplaceAll(text, `\`, `\\`)
	}
	return "'" + text + "'"
}

// dexNbFill puts a cell's values in its statement, and names the parameters that have none.
func dexNbFill(c *dexNbCell) (string, []string) {
	if c.Engine == "" {
		return c.Text, nil
	}
	var b strings.Builder
	var missing []string
	at := 0
	for _, p := range dexNbParams(c.Engine, c.Text) {
		name := c.Text[p[0]+1 : p[1]]
		v, ok := c.Params[name]
		if !ok && c.ParamTypes[name] != "null" {
			missing = append(missing, name)
			continue
		}
		b.WriteString(c.Text[at:p[0]])
		inside := strings.HasSuffix(strings.TrimRight(c.Text[:p[0]], " \t\r\n"), "[") && strings.HasPrefix(strings.TrimLeft(c.Text[p[1]:], " \t\r\n"), "]")
		lit := dexNbLiteral(c.Engine, v, c.ParamTypes[name], inside)
		if strings.HasPrefix(lit, "-") && strings.HasSuffix(b.String(), "-") {
			lit = " " + lit // "--" would start a comment
		}
		b.WriteString(lit)
		at = p[1]
	}
	return b.String() + c.Text[at:], missing
}

// ---------------------------------------------------------------- masking

// dexNbMaskExtras masks what a cell holds beside its text and results. typed gets the parameters
// and the cards as they were written, where that changed them.
func dexNbMaskExtras(c *dexNbCell, typed map[string]string) {
	keep := func(key string, read func() any, mask func()) {
		was, _ := json.Marshal(read())
		mask()
		if now, _ := json.Marshal(read()); string(now) != string(was) && !dexIsMasked(string(was)) {
			typed[c.ID+key] = string(was)
		}
	}
	keep("/params", func() any { return c.Params }, func() {
		for k, v := range c.Params {
			if dexReSecretCol.MatchString(k) && v != nil && dexStr(v) != "" {
				c.Params[k] = dexMask
			} else if s, ok := v.(string); ok {
				c.Params[k] = dexMaskText(c.Engine, s)
			}
		}
	})
	keep("/spec", func() any { return c.Spec }, func() {
		if c.Spec == nil {
			return
		}
		for i := range c.Spec.Cards {
			k := &c.Spec.Cards[i]
			k.SetupSQL, k.SQL, k.TeardownSQL = dexMaskText("", k.SetupSQL), dexMaskText("", k.SQL), dexMaskText("", k.TeardownSQL)
		}
		c.Spec.CleanupSQL = dexMaskText("", c.Spec.CleanupSQL)
	})
	for i := range c.Locks {
		l := &c.Locks[i]
		l.Queries, l.Notes, l.Timeout = nil, nil, nil
		l.Statement, l.Sentence, l.State = dexMaskText(c.Engine, l.Statement), dexMaskText(c.Engine, l.Sentence), dexMaskText(c.Engine, l.State)
		who := l.Maybe
		if l.Holder != nil {
			who = append([]dexWaitHolder{*l.Holder}, who...)
		}
		for j := range who {
			who[j].Statement, who[j].History = dexMaskText(c.Engine, who[j].Statement), nil
		}
		if l.Holder != nil {
			l.Holder, who = &who[0], who[1:]
		}
		l.Maybe = who
	}
	for i := range c.Plans {
		c.Plans[i].Text = dexMaskText(c.Engine, c.Plans[i].Text)
	}
	if w := c.Watch; w != nil {
		if n := len(w.Lines) - dexNbWatchLines; n > 0 {
			w.More, w.Lines = w.More+n, w.Lines[:dexNbWatchLines]
		}
		for i := range w.Lines {
			l := &w.Lines[i]
			l.Row, l.Values = dexMaskText(c.Engine, dexCut(l.Row, 200)), dexNbThin(l.Values, dexNbWatchKeep)
		}
	}
	if len(c.Picture) > 2<<20 {
		c.Picture = "" // its text stays
	}
}

// dexNbUnmask puts back what this machine knows a cell held, while the file still says the same.
func dexNbUnmask(c *dexNbCell, typed map[string]string) {
	same := func(a, b any) bool {
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		return string(x) == string(y)
	}
	if t := typed[c.ID+"/params"]; t != "" {
		x := dexNbCell{Engine: c.Engine}
		json.Unmarshal([]byte(t), &x.Params)
		dexNbMaskExtras(&x, map[string]string{})
		if same(x.Params, c.Params) {
			json.Unmarshal([]byte(t), &c.Params)
		}
	}
	if t := typed[c.ID+"/spec"]; t != "" {
		var x dexNbCell
		json.Unmarshal([]byte(t), &x.Spec)
		dexNbMaskExtras(&x, map[string]string{})
		if same(x.Spec, c.Spec) {
			c.Spec = nil
			json.Unmarshal([]byte(t), &c.Spec)
		}
	}
}

// dexNbMasked: running the cell would send a mask to the server.
func dexNbMasked(c *dexNbCell) bool {
	switch c.Kind {
	case dexCellQuery, dexCellWatch:
		p, _ := json.Marshal(c.Params)
		return dexIsMasked(c.Text) || dexIsMasked(string(p))
	case dexCellRun:
		s, _ := json.Marshal(c.Spec)
		return dexIsMasked(string(s))
	}
	return false
}

// ---------------------------------------------------------------- watch

// dexNbThin keeps n values of many, evenly spread, the first and the last among them.
func dexNbThin(v []float64, n int) []float64 {
	if len(v) <= n {
		return v
	}
	out := make([]float64, n)
	for i := range out {
		out[i] = v[i*(len(v)-1)/(n-1)]
	}
	return out
}

func dexNbNum(v any) (float64, bool) {
	switch v.(type) {
	case nil, bool:
		return 0, false
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(dexCellText(v)), 64)
	return f, err == nil && f-f == 0 // not Inf or NaN, which JSON cannot carry
}

// dexNbWatchTable shapes a result for watching: one document (serverStatus) is a line per field.
func dexNbWatchTable(res dexResult) ([]string, [][]any) {
	for _, s := range res.Sets {
		if len(s.Documents) == 1 {
			var doc any
			if json.Unmarshal(s.Documents[0], &doc) == nil {
				var rows [][]any
				dexNbFlat("", doc, &rows)
				return []string{"field", "value"}, rows
			}
		}
		if len(s.Columns) > 0 {
			var names []string
			for _, c := range s.Columns {
				names = append(names, c.Name)
			}
			return names, s.Rows
		}
	}
	return nil, nil
}

func dexNbFlat(path string, v any, out *[][]any) {
	m, ok := v.(map[string]any)
	if !ok {
		*out = append(*out, []any{path, v})
		return
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if len(m) == 1 && strings.HasPrefix(k, "$") { // {"$numberLong": "5"}
			*out = append(*out, []any{path, m[k]})
			return
		}
		p := k
		if path != "" {
			p = path + "." + k
		}
		dexNbFlat(p, m[k], out)
	}
}

// dexNbWatcher gathers a watch's readings into lines, the way the page does (measure/lib.js): a
// row is told apart by the first column whose values are all different, text before numbers.
type dexNbWatcher struct {
	key   int
	names []string
	lines map[string]*dexNbWatchLine
	order []string
	n     int
}

// dexNbWatchKey is that column, -1 where a row is told by its position.
func dexNbWatchKey(names []string, rows [][]any) int {
	key := -1
	for c := 0; len(rows) > 1 && c < len(names); c++ {
		seen, text := map[string]bool{}, false
		for _, r := range rows {
			seen[dexCellText(r[c])] = true
			if _, num := dexNbNum(r[c]); !num && r[c] != nil {
				text = true
			}
		}
		if len(seen) == len(rows) && (key < 0 || text) {
			key = c
			if text {
				break
			}
		}
	}
	return key
}

func (w *dexNbWatcher) add(names []string, rows [][]any) {
	if w.lines == nil {
		w.names, w.lines, w.key = names, map[string]*dexNbWatchLine{}, dexNbWatchKey(names, rows)
	}
	if strings.Join(names, "\x00") != strings.Join(w.names, "\x00") {
		return // another result: its numbers are not these
	}
	w.n++
	for i, r := range rows {
		row := ""
		if w.key >= 0 {
			row = dexCellText(r[w.key])
		} else if len(rows) > 1 {
			row = fmt.Sprintf("row %d", i+1)
		} else { // one row (SHOW STATUS LIKE one name) is called by its own text
			for _, v := range r {
				if s, ok := v.(string); ok && s != "" {
					if _, num := dexNbNum(v); !num {
						row = s
						break
					}
				}
			}
		}
		for c, v := range r {
			f, ok := dexNbNum(v)
			if c == w.key || !ok || c >= len(names) {
				continue
			}
			id := row + "\x00" + names[c]
			l := w.lines[id]
			if l == nil {
				l = &dexNbWatchLine{Row: row, Column: names[c], First: f}
				w.lines[id] = l
				w.order = append(w.order, id)
			}
			l.Last, l.Values = f, append(l.Values, f)
		}
	}
}

// result is the watch: the numbers that moved first, then the rest, as many as are kept.
func (w *dexNbWatcher) result(every, dur int, took float64) *dexNbWatch {
	out := &dexNbWatch{EveryS: every, ForS: dur, Readings: w.n, TookS: took, Lines: []dexNbWatchLine{}}
	for _, moved := range []bool{true, false} {
		for _, id := range w.order {
			l := *w.lines[id]
			m := false
			for _, v := range l.Values {
				m = m || v != l.First
			}
			if m != moved {
				continue
			}
			if len(out.Lines) == dexNbWatchLines {
				out.More++
				continue
			}
			if took > 0 && len(l.Values) > 1 {
				per := (l.Last - l.First) / took
				l.PerS = &per
			}
			l.Values = dexNbThin(l.Values, dexNbWatchKeep)
			out.Lines = append(out.Lines, l)
		}
	}
	return out
}

// dexNbWatchTimes is a watch cell's interval and duration, in seconds, within what a run allows.
func dexNbWatchTimes(c *dexNbCell) (every, dur int) {
	every, dur = c.EveryS, c.ForS
	if every <= 0 {
		every = 2
	}
	if dur <= 0 {
		dur = 60
	}
	return min(every, 300), min(dur, dexNbWatchForS)
}

// dexNbCheckText turns a saved query's MongoDB shell text into the command a check holds, and the
// database it names itself.
func dexNbCheckText(text string) (string, string, error) {
	stmts, err := dexShParse(text)
	if err != nil {
		return "", "", err
	}
	if len(stmts) != 1 {
		return "", "", fmt.Errorf("a check is one statement")
	}
	op, derr := dexShCommand(stmts[0], dexDefaultLimit)
	if derr != nil {
		return "", "", derr
	}
	if len(op.Cmd) == 0 {
		return "", "", fmt.Errorf("it is not a statement the server runs")
	}
	j, err := bson.MarshalExtJSON(op.Cmd, false, false)
	return string(j), op.DB, err
}
