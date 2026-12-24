package main

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
	"time"
)

// opspdf.go: a small PDF writer: headings, paragraphs, lists, commands, excerpts and tables on A4, with
// page numbers and an outline. It uses the fonts every reader of PDF has (Helvetica and Courier), so
// nothing is embedded; they hold the Western European letters, and any other letter is written as "?".

const (
	opsPDFWide   = 595.0
	opsPDFHigh   = 842.0
	opsPDFLeft   = 48.0
	opsPDFTop    = 52.0
	opsPDFBottom = 56.0
)

const (
	opsFontPlain = iota + 1
	opsFontBold
	opsFontCode
)

// The widths of the letters from 32 on, in thousandths of the size (Adobe's metrics, WinAnsi).
var (
	opsPDFWidthsPlain = [224]int{
		278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278, 556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278,
		584, 584, 584, 556, 1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778, 667, 778, 722, 667, 611, 722, 667, 944,
		667, 667, 611, 278, 278, 278, 469, 556, 333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556, 556, 556, 333, 500,
		278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584, 350, 556, 350, 222, 556, 333, 1000, 556, 556, 333, 1000, 667, 333, 1000, 350, 611, 350,
		350, 222, 222, 333, 333, 350, 556, 1000, 333, 1000, 500, 333, 944, 350, 500, 667, 278, 333, 556, 556, 556, 556, 260, 556, 333, 737, 370, 556,
		584, 333, 737, 333, 400, 584, 333, 333, 333, 556, 537, 278, 333, 333, 365, 556, 834, 834, 834, 611, 667, 667, 667, 667, 667, 667, 1000, 722,
		667, 667, 667, 667, 278, 278, 278, 278, 722, 722, 778, 778, 778, 778, 778, 584, 778, 722, 722, 722, 722, 667, 667, 611, 556, 556, 556, 556,
		556, 556, 889, 500, 556, 556, 556, 556, 278, 278, 278, 278, 556, 556, 556, 556, 556, 556, 556, 584, 611, 556, 556, 556, 556, 500, 556, 500,
	}
	opsPDFWidthsBold = [224]int{
		278, 333, 474, 556, 556, 889, 722, 238, 333, 333, 389, 584, 278, 333, 278, 278, 556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 333, 333,
		584, 584, 584, 611, 975, 722, 722, 722, 722, 667, 611, 778, 722, 278, 556, 722, 611, 833, 722, 778, 667, 778, 722, 667, 611, 722, 667, 944,
		667, 667, 611, 333, 278, 333, 584, 556, 333, 556, 611, 556, 611, 556, 333, 611, 611, 278, 278, 556, 278, 889, 611, 611, 611, 611, 389, 556,
		333, 611, 556, 778, 556, 556, 500, 389, 280, 389, 584, 350, 556, 350, 278, 556, 500, 1000, 556, 556, 333, 1000, 667, 333, 1000, 350, 611, 350,
		350, 278, 278, 500, 500, 350, 556, 1000, 333, 1000, 556, 333, 944, 350, 500, 667, 278, 333, 556, 556, 556, 556, 280, 556, 333, 737, 370, 556,
		584, 333, 737, 333, 400, 584, 333, 333, 333, 611, 556, 278, 333, 333, 365, 556, 834, 834, 834, 611, 722, 722, 722, 722, 722, 722, 1000, 722,
		667, 667, 667, 667, 278, 278, 278, 278, 722, 722, 778, 778, 778, 778, 778, 584, 778, 722, 722, 722, 722, 667, 667, 611, 556, 556, 556, 556,
		556, 556, 889, 556, 556, 556, 556, 556, 278, 278, 278, 278, 611, 611, 611, 611, 611, 611, 611, 584, 611, 611, 611, 611, 611, 556, 611, 556,
	}
)

// opsPDFHigh80 are the letters Windows-1252 has where Latin-1 has none.
var opsPDFHigh80 = map[rune]byte{'€': 0x80, '‚': 0x82, 'ƒ': 0x83, '„': 0x84, '…': 0x85, '†': 0x86, '‡': 0x87, 'ˆ': 0x88, '‰': 0x89, 'Š': 0x8a, '‹': 0x8b,
	'Œ': 0x8c, 'Ž': 0x8e, '‘': 0x91, '’': 0x92, '“': 0x93, '”': 0x94, '•': 0x95, '–': 0x96, '—': 0x97, '˜': 0x98, '™': 0x99, 'š': 0x9a, '›': 0x9b, 'œ': 0x9c, 'ž': 0x9e, 'Ÿ': 0x9f}
var opsPDFInstead = strings.NewReplacer("→", "->", "←", "<-", "≥", ">=", "≤", "<=", "≠", "!=", "≈", "~", "−", "-", "✓", "ok", "✗", "x", "\u00a0", " ", "\u202f", " ", "\u200b", "", "\t", "    ")

// opsPDFText is a text in the fonts' own encoding.
func opsPDFText(s string) string {
	s = opsPDFInstead.Replace(s)
	out := make([]byte, 0, len(s))
	for _, r := range s {
		switch c, ok := opsPDFHigh80[r]; {
		case ok:
			out = append(out, c)
		case r >= 32 && r < 127, r >= 0xa0 && r <= 0xff:
			out = append(out, byte(r))
		case r < 32 || r == 127:
		default:
			out = append(out, '?')
		}
	}
	return string(out)
}

func opsPDFWidth(font int, size float64, s string) float64 {
	n := 0
	for i := 0; i < len(s); i++ {
		switch {
		case font == opsFontCode:
			n += 600
		case s[i] < 32:
		case font == opsFontBold:
			n += opsPDFWidthsBold[s[i]-32]
		default:
			n += opsPDFWidthsPlain[s[i]-32]
		}
	}
	return float64(n) * size / 1000
}

type opsPDFSeg struct {
	font int
	dim  bool
	t    string // encoded
}

// opsPDFWrap breaks runs into lines of at most width. A word that is wider than a line is cut.
func opsPDFWrap(runs []opsOutRun, size, width float64) (lines [][]opsPDFSeg) {
	var line []opsPDFSeg
	at := 0.0
	put := func(font int, dim bool, t string) {
		if n := len(line); n > 0 && line[n-1].font == font && line[n-1].dim == dim {
			line[n-1].t += t
		} else {
			line = append(line, opsPDFSeg{font, dim, t})
		}
		at += opsPDFWidth(font, size, t)
	}
	end := func() {
		if n := len(line); n > 0 {
			line[n-1].t = strings.TrimRight(line[n-1].t, " ")
		}
		lines, line, at = append(lines, line), nil, 0
	}
	for _, r := range runs {
		font := opsFontPlain
		switch {
		case r.Code:
			font = opsFontCode
		case r.Bold:
			font = opsFontBold
		}
		for i, para := range strings.Split(r.T, "\n") {
			if i > 0 {
				end()
			}
			for _, w := range strings.SplitAfter(opsPDFText(para), " ") {
				if w == "" || strings.TrimSpace(w) == "" && at == 0 {
					continue
				}
				if at > 0 && at+opsPDFWidth(font, size, strings.TrimRight(w, " ")) > width {
					end()
				}
				for opsPDFWidth(font, size, strings.TrimRight(w, " ")) > width {
					n := 1
					for n < len(w) && opsPDFWidth(font, size, w[:n+1]) <= width {
						n++
					}
					put(font, r.Dim, w[:n])
					end()
					w = w[n:]
				}
				put(font, r.Dim, w)
			}
		}
	}
	if len(line) > 0 || len(lines) == 0 {
		end()
	}
	return lines
}

type opsPDFMark struct {
	level, page int
	y           float64
	t           string
}

type opsPDF struct {
	pages []*bytes.Buffer
	y     float64 // from the top
	marks []opsPDFMark
}

func (p *opsPDF) out(f string, a ...any) { fmt.Fprintf(p.pages[len(p.pages)-1], f+"\n", a...) }

func (p *opsPDF) page() { p.pages, p.y = append(p.pages, &bytes.Buffer{}), opsPDFTop }

// room begins a page when less than h is left on this one.
func (p *opsPDF) room(h float64) bool {
	if p.y+h <= opsPDFHigh-opsPDFBottom || p.y == opsPDFTop {
		return false
	}
	p.page()
	return true
}

func (p *opsPDF) space(h float64) {
	if p.y > opsPDFTop {
		p.y += h
	}
}

var opsPDFEscape = strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`, "\r", `\r`)

// segs writes one line with its base at y.
func (p *opsPDF) segs(l []opsPDFSeg, x, y, size float64) {
	for _, s := range l {
		grey := 0.1
		if s.dim {
			grey = 0.42
		}
		p.out("BT /F%d %.2f Tf %.2f g %.2f %.2f Td (%s) Tj ET", s.font, size, grey, x, opsPDFHigh-y, opsPDFEscape.Replace(s.t))
		x += opsPDFWidth(s.font, size, s.t)
	}
}

func (p *opsPDF) rect(x, y, w, h float64, colour string) {
	p.out("%s rg %.2f %.2f %.2f %.2f re f", colour, x, opsPDFHigh-y-h, w, h)
}

func (p *opsPDF) text(runs []opsOutRun, size, x, width, lead float64) {
	for _, l := range opsPDFWrap(runs, size, width) {
		p.room(lead)
		p.segs(l, x, p.y+size, size)
		p.y += lead
	}
}

const opsPDFWithin = opsPDFWide - 2*opsPDFLeft

func (p *opsPDF) heading(b opsOutBlock) {
	size := []float64{17, 13.5, 11}[min(max(b.Level, 1), 3)-1]
	for i := range b.Runs {
		b.Runs[i].Bold = true
	}
	p.space(size * 0.7)
	p.room(size*1.3 + 44) // not alone at the foot of a page
	t := ""
	for _, r := range b.Runs {
		t += r.T
	}
	p.marks = append(p.marks, opsPDFMark{b.Level, len(p.pages) - 1, p.y, t})
	p.text(b.Runs, size, opsPDFLeft, opsPDFWithin, size*1.3)
	p.y += 3
}

func (p *opsPDF) codeBlock(b opsOutBlock) {
	const size, lead = 7.6, 10.2
	type row struct {
		n    string
		t    string
		mark bool
	}
	var rows []row
	for _, l := range b.Lines {
		rows = append(rows, row{fmt.Sprint(l.N), l.Text, l.Mark != ""})
	}
	if b.Lines == nil {
		for _, l := range strings.Split(b.Text, "\n") {
			rows = append(rows, row{"", l, false})
		}
	}
	gutter := 8.0
	if b.Lines != nil {
		gutter = 44
	}
	most := int((opsPDFWithin - gutter - 6) / (0.6 * size))
	p.room(min(float64(len(rows)), 4)*lead + 6)
	for _, r := range rows {
		t := opsPDFText(r.t)
		for first := true; first || t != ""; first = false {
			cut := min(len(t), most)
			p.room(lead)
			colour := "0.955 0.96 0.97"
			if r.mark {
				colour = "1 0.93 0.72"
			}
			p.rect(opsPDFLeft, p.y, opsPDFWithin, lead+0.3, colour)
			if first && r.n != "" {
				p.segs([]opsPDFSeg{{opsFontCode, true, r.n}}, opsPDFLeft+gutter-8-opsPDFWidth(opsFontCode, size, r.n), p.y+size, size)
			}
			p.segs([]opsPDFSeg{{opsFontCode, false, t[:cut]}}, opsPDFLeft+gutter, p.y+size, size)
			p.y += lead
			t = t[cut:]
		}
	}
	p.y += 6
}

// opsPDFColumns shares the width out: a narrow column keeps what it needs, the others share the rest by
// what they hold.
func opsPDFColumns(head []string, rows [][]string, size, pad, width float64) []float64 {
	n := len(head)
	want, out := make([]float64, n), make([]float64, n)
	for i := range head {
		want[i] = opsPDFWidth(opsFontBold, size, opsPDFText(head[i])) + 2*pad
	}
	for _, r := range rows {
		for i := 0; i < n && i < len(r); i++ {
			want[i] = max(want[i], min(1600, opsPDFWidth(opsFontPlain, size, opsPDFText(r[i]))+2*pad+0.5))
		}
	}
	left, open := width, n
	set := make([]bool, n)
	for again := true; again; {
		again = false
		for i := range want {
			if !set[i] && want[i] <= left/float64(open) {
				out[i], set[i], again = want[i], true, true
				left -= want[i]
				if open--; open == 0 {
					return out
				}
			}
		}
	}
	sum := 0.0
	for i := range want {
		if !set[i] {
			sum += want[i]
		}
	}
	// Half in equal parts, half by what they hold: a long text does not squeeze a name to nothing.
	for i := range want {
		if !set[i] {
			out[i] = left/2/float64(open) + left/2*want[i]/sum
		}
	}
	return out
}

func (p *opsPDF) tableBlock(b opsOutBlock) {
	const size, lead, pad = 7.8, 10.0, 3.5
	cols := opsPDFColumns(b.Head, b.Rows, size, pad, opsPDFWithin)
	cells := func(r []string, bold bool) (out [][][]opsPDFSeg, high int) {
		for i := range cols {
			t := ""
			if i < len(r) {
				t = r[i]
			}
			l := opsPDFWrap([]opsOutRun{{T: t, Bold: bold}}, size, cols[i]-2*pad)
			out, high = append(out, l), max(high, len(l))
		}
		return out, high
	}
	line := func(row [][][]opsPDFSeg, i int) {
		x := opsPDFLeft
		for c := range cols {
			if i < len(row[c]) {
				p.segs(row[c][i], x+pad, p.y+size+1, size)
			}
			x += cols[c]
		}
		p.y += lead
	}
	head, headHigh := cells(b.Head, true)
	top := func() {
		p.rect(opsPDFLeft, p.y, opsPDFWithin, float64(headHigh)*lead+4, "0.92 0.93 0.95")
		p.y += 1.5
		for i := 0; i < headHigh; i++ {
			line(head, i)
		}
		p.y += 2.5
	}
	page := opsPDFHigh - opsPDFBottom - opsPDFTop
	p.room(float64(headHigh+3) * lead)
	top()
	for _, r := range b.Rows {
		row, high := cells(r, false)
		if h := float64(high)*lead + 4; h < page/2 && p.room(h) {
			top()
		}
		p.y += 1.5
		for i := 0; i < high; i++ {
			if p.room(lead) {
				top()
			}
			line(row, i)
		}
		p.y += 2
		p.out("0.86 G 0.4 w %.2f %.2f m %.2f %.2f l S", opsPDFLeft, opsPDFHigh-p.y, opsPDFLeft+opsPDFWithin, opsPDFHigh-p.y)
	}
	p.y += 8
}

// PDF writes the document.
func (d *opsOutDoc) PDF() []byte {
	p := &opsPDF{}
	p.page()
	blocks := d.masked()
	for i, b := range blocks {
		switch b.Kind {
		case opsOutBlockHead:
			p.heading(b)
		case opsOutBlockPara:
			p.text(b.Runs, 9.6, opsPDFLeft, opsPDFWithin, 13)
			p.y += 5
		case opsOutBlockItem:
			if i+1 < len(blocks) && blocks[i+1].Kind == opsOutBlockCode {
				p.room(13*float64(len(opsPDFWrap(b.Runs, 9.6, opsPDFWithin-18))) + 46) // its excerpt begins on the same page
			}
			p.room(13)
			p.segs([]opsPDFSeg{{opsFontPlain, true, opsPDFText(strings.Replace(b.Mark, "-", "•", 1))}}, opsPDFLeft+3, p.y+9.6, 9.6)
			p.text(b.Runs, 9.6, opsPDFLeft+18, opsPDFWithin-18, 13)
			p.y += 2.5
		case opsOutBlockCode:
			p.codeBlock(b)
		case opsOutBlockTable:
			p.tableBlock(b)
		}
	}
	p.space(8)
	p.text([]opsOutRun{opsDim(d.lastLine())}, 8, opsPDFLeft, opsPDFWithin, 11)
	title := opsPDFText(opsOutText(d.Title))
	for i, pg := range p.pages {
		n := fmt.Sprintf("Page %d of %d", i+1, len(p.pages))
		t := title
		for opsPDFWidth(opsFontPlain, 8, t) > opsPDFWithin-80 {
			t = t[:len(t)-1]
		}
		at := &opsPDF{pages: []*bytes.Buffer{pg}}
		at.segs([]opsPDFSeg{{opsFontPlain, true, t}}, opsPDFLeft, opsPDFHigh-30, 8)
		at.segs([]opsPDFSeg{{opsFontPlain, true, n}}, opsPDFWide-opsPDFLeft-opsPDFWidth(opsFontPlain, 8, n), opsPDFHigh-30, 8)
	}
	return p.file(title, d.Now)
}

// file writes the objects: the catalogue, the fonts, the pages, the outline.
func (p *opsPDF) file(title string, now time.Time) []byte {
	var b bytes.Buffer
	at := map[int]int{}
	obj := func(n int, body string) { at[n] = b.Len(); fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", n, body) }
	b.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	const catalog, pages, info, outline, font, first = 1, 2, 3, 4, 4, 8 // the fonts are 5, 6 and 7
	pageOf := func(i int) int { return first + 2*i }
	markOf := func(i int) int { return first + 2*len(p.pages) + i }
	str := func(s string) string { return "(" + opsPDFEscape.Replace(s) + ")" }

	more := ""
	if len(p.marks) > 0 {
		more = fmt.Sprintf(" /Outlines %d 0 R /PageMode /UseOutlines", outline)
	}
	obj(catalog, fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R /Lang (en)%s >>", pages, more))
	var kids strings.Builder
	for i := range p.pages {
		fmt.Fprintf(&kids, "%d 0 R ", pageOf(i))
	}
	obj(pages, fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", len(p.pages), strings.TrimSpace(kids.String())))
	made := ""
	if !now.IsZero() {
		made = " /CreationDate (D:" + now.UTC().Format("20060102150405") + "Z)"
	}
	obj(info, "<< /Title "+str(title)+" /Producer (DBCanvas)"+made+" >>")
	for i, name := range []string{"Helvetica", "Helvetica-Bold", "Courier"} {
		obj(font+1+i, "<< /Type /Font /Subtype /Type1 /BaseFont /"+name+" /Encoding /WinAnsiEncoding >>")
	}
	for i, pg := range p.pages {
		obj(pageOf(i), fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 %.0f %.0f] /Resources << /Font << /F1 5 0 R /F2 6 0 R /F3 7 0 R >> >> /Contents %d 0 R >>",
			pages, opsPDFWide, opsPDFHigh, pageOf(i)+1))
		var z bytes.Buffer
		w := zlib.NewWriter(&z)
		w.Write(pg.Bytes())
		w.Close()
		obj(pageOf(i)+1, fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream", z.Len(), z.String()))
	}
	p.outline(obj, outline, markOf, pageOf, str)
	size := markOf(len(p.marks))
	start := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", size)
	for n := 1; n < size; n++ {
		if o, ok := at[n]; ok {
			fmt.Fprintf(&b, "%010d 00000 n \n", o)
		} else {
			b.WriteString("0000000000 65535 f \n")
		}
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root %d 0 R /Info %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", size, catalog, info, start)
	return b.Bytes()
}

// outline writes the headings as the reader's table of contents, each under the last one above it.
func (p *opsPDF) outline(obj func(int, string), root int, markOf, pageOf func(int) int, str func(string) string) {
	if len(p.marks) == 0 {
		return
	}
	kids := map[int][]int{} // -1: the root
	up := make([]int, len(p.marks))
	for i, m := range p.marks {
		up[i] = -1
		for j := i - 1; j >= 0; j-- {
			if p.marks[j].level < m.level {
				up[i] = j
				break
			}
		}
		kids[up[i]] = append(kids[up[i]], i)
	}
	ends := func(i int) string {
		l := kids[i]
		if len(l) == 0 {
			return ""
		}
		return fmt.Sprintf(" /First %d 0 R /Last %d 0 R /Count %d", markOf(l[0]), markOf(l[len(l)-1]), len(l))
	}
	obj(root, "<< /Type /Outlines"+ends(-1)+" >>")
	for i, m := range p.marks {
		parent := root
		if up[i] >= 0 {
			parent = markOf(up[i])
		}
		s := fmt.Sprintf("<< /Title %s /Parent %d 0 R /Dest [%d 0 R /XYZ 0 %.0f null]", str(opsPDFText(m.t)), parent, pageOf(m.page), opsPDFHigh-m.y+6)
		l := kids[up[i]]
		for k, j := range l {
			if j == i && k > 0 {
				s += fmt.Sprintf(" /Prev %d 0 R", markOf(l[k-1]))
			}
			if j == i && k+1 < len(l) {
				s += fmt.Sprintf(" /Next %d 0 R", markOf(l[k+1]))
			}
		}
		// A closed entry counts its own as a negative number.
		obj(markOf(i), s+strings.Replace(ends(i), "/Count ", "/Count -", 1)+" >>")
	}
}
