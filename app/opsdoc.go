package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// opsdoc.go: a document as blocks, so that the case note, the report and a comparison are written once
// and come out as Markdown and as PDF (opspdf.go). Every text of it goes through the mask on its way
// out, whatever part it came from.

type opsOutRun struct {
	T    string
	Bold bool
	Dim  bool
	Code bool
}

const (
	opsOutBlockHead  = "head"
	opsOutBlockPara  = "para"
	opsOutBlockItem  = "item"
	opsOutBlockCode  = "code"
	opsOutBlockTable = "table"
)

type opsOutBlock struct {
	Kind  string
	Level int         // of a heading, 1 to 3
	Mark  string      // of an item: "1." or "-"
	Runs  []opsOutRun // heading, paragraph, item
	Lang  string      // code
	Text  string      // code
	Lines []opsLine
	Head  []string
	Rows  [][]string
}

type opsOutDoc struct {
	Title  string
	Blocks []opsOutBlock
	Now    time.Time // when it was written, for the last line
}

func opsT(s string) opsOutRun    { return opsOutRun{T: s} }
func opsBold(s string) opsOutRun { return opsOutRun{T: s, Bold: true} }
func opsDim(s string) opsOutRun  { return opsOutRun{T: s, Dim: true} }
func opsCode(s string) opsOutRun { return opsOutRun{T: s, Code: true} }

func (d *opsOutDoc) add(b opsOutBlock) { d.Blocks = append(d.Blocks, b) }

func (d *opsOutDoc) head(level int, s string) {
	d.add(opsOutBlock{Kind: opsOutBlockHead, Level: level, Runs: []opsOutRun{opsT(s)}})
}

// opsOutRunsOf leaves out the runs with nothing in them; empty when none is left.
func opsOutRunsOf(l []opsOutRun) (out []opsOutRun) {
	for _, r := range l {
		if r.T != "" {
			out = append(out, r)
		}
	}
	return out
}

func (d *opsOutDoc) para(l ...opsOutRun) {
	if l = opsOutRunsOf(l); len(l) > 0 {
		d.add(opsOutBlock{Kind: opsOutBlockPara, Runs: l})
	}
}

func (d *opsOutDoc) item(mark string, l ...opsOutRun) {
	if l = opsOutRunsOf(l); len(l) > 0 {
		d.add(opsOutBlock{Kind: opsOutBlockItem, Mark: mark, Runs: l})
	}
}

func (d *opsOutDoc) code(lang, text string) {
	if strings.TrimSpace(text) != "" {
		d.add(opsOutBlock{Kind: opsOutBlockCode, Lang: lang, Text: strings.Trim(text, "\n")})
	}
}

func (d *opsOutDoc) table(head []string, rows [][]string) {
	if len(rows) > 0 {
		d.add(opsOutBlock{Kind: opsOutBlockTable, Head: head, Rows: rows})
	}
}

// opsOutBlank is a place somebody has to fill in: --from-literal=AWS_ACCESS_KEY_ID=…
var opsOutBlank = regexp.MustCompile(`=…(\s|$)`)

// opsOutText masks a text that leaves, line by line. A blank in a command stays one.
func opsOutText(s string) string {
	if s == "" {
		return s
	}
	if !strings.Contains(s, "=…") {
		return k8sMaskLog(s)
	}
	return strings.ReplaceAll(k8sMaskLog(opsOutBlank.ReplaceAllString(s, "\u2254$1")), "\u2254", "=…")
}

// opsOutJSON is v as JSON with every text of it masked.
func opsOutJSON(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	// Token by token, so that the fields keep the order of the types.
	var out strings.Builder
	type level struct {
		obj bool
		n   int
	}
	var in []level
	for dec.More() || len(in) > 0 {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if d, ok := t.(json.Delim); ok && (d == '}' || d == ']') {
			out.WriteByte(byte(d))
			in = in[:len(in)-1]
			continue
		}
		key := false
		if len(in) > 0 {
			l := &in[len(in)-1]
			switch {
			case l.obj && l.n%2 == 1:
				out.WriteByte(':')
			case l.n > 0:
				out.WriteByte(',')
			}
			key = l.obj && l.n%2 == 0
			l.n++
		}
		switch x := t.(type) {
		case json.Delim:
			out.WriteByte(byte(x))
			in = append(in, level{obj: x == '{'})
		case string:
			if !key {
				x = opsOutText(x)
			}
			q, _ := json.Marshal(x)
			out.Write(q)
		case json.Number:
			out.WriteString(x.String())
		default:
			q, _ := json.Marshal(x)
			out.Write(q)
		}
	}
	return json.RawMessage(out.String()), nil
}

// masked is the document with every text masked: what the writers write.
func (d *opsOutDoc) masked() []opsOutBlock {
	out := make([]opsOutBlock, len(d.Blocks))
	for i, b := range d.Blocks {
		runs := make([]opsOutRun, len(b.Runs))
		for j, r := range b.Runs {
			r.T = opsOutText(r.T)
			runs[j] = r
		}
		lines := b.Lines[:0:0] // nil stays nil: a command, not an excerpt
		if b.Lines != nil {
			lines = make([]opsLine, len(b.Lines))
		}
		for j, l := range b.Lines {
			l.Text, l.Mark = opsOutText(l.Text), opsOutText(l.Mark)
			lines[j] = l
		}
		rows := make([][]string, len(b.Rows))
		for j, r := range b.Rows {
			rows[j] = make([]string, len(r))
			for k, c := range r {
				rows[j][k] = opsOutText(c)
			}
		}
		b.Runs, b.Lines, b.Rows, b.Text = runs, lines, rows, opsOutText(b.Text)
		out[i] = b
	}
	return out
}

func (d *opsOutDoc) lastLine() string {
	s := "Written by DBCanvas"
	if !d.Now.IsZero() {
		s += " on " + d.Now.UTC().Format("2006-01-02 15:04") + " UTC"
	}
	return s + " from a pt-k8s-debug-collector capture. Times are UTC. Secrets appear by name only."
}

// ---------------------------------------------------------------- Markdown

func opsOutRunsMD(l []opsOutRun) string {
	var b strings.Builder
	for _, r := range l {
		lead := r.T[:len(r.T)-len(strings.TrimLeft(r.T, " "))]
		tail := r.T[len(strings.TrimRight(r.T, " ")):]
		t := strings.TrimSpace(r.T)
		if t == "" {
			b.WriteString(r.T)
			continue
		}
		switch {
		case r.Code && !strings.Contains(t, "`"):
			t = "`" + strings.Join(strings.Fields(t), " ") + "`"
		case r.Bold:
			t = "**" + opdMDText(t) + "**"
		default:
			t = opdMDText(t)
		}
		b.WriteString(lead + t + tail)
	}
	return b.String()
}

// opsOutLines is an excerpt as text: the line numbers, and a mark at the line that is cited.
func opsOutLines(l []opsLine) string {
	var b strings.Builder
	for _, x := range l {
		sign := " "
		if x.Mark != "" {
			sign = ">"
		}
		fmt.Fprintf(&b, "%s %6d  %s\n", sign, x.N, x.Text)
	}
	return b.String()
}

// Markdown writes the document. Commands stand between the items and not inside them: case systems that
// know a little Markdown show those, and few show a block inside a list.
func (d *opsOutDoc) Markdown() string {
	var b opdMD
	was := ""
	for _, x := range d.masked() {
		if was == opsOutBlockItem && x.Kind != opsOutBlockItem {
			b.line("")
		}
		switch x.Kind {
		case opsOutBlockHead:
			b.line("%s %s\n", strings.Repeat("#", x.Level), opsOutRunsMD(x.Runs))
		case opsOutBlockPara:
			b.line("%s\n", opsOutRunsMD(x.Runs))
		case opsOutBlockItem:
			b.line("%s %s", x.Mark, opsOutRunsMD(x.Runs))
		case opsOutBlockCode:
			if x.Lines != nil {
				x.Lang, x.Text = "text", opsOutLines(x.Lines)
			}
			b.fence(x.Lang, x.Text)
		case opsOutBlockTable:
			b.table(x.Head, x.Rows)
		}
		was = x.Kind
	}
	if was == opsOutBlockItem {
		b.line("")
	}
	b.line("---\n\n%s", d.lastLine())
	return b.String()
}
