package main

// Where one statement ends and the next begins, for the Explorer and the Query Runner alike, so
// that a script means the same in both. The page's splitter (web/src/lib/dbxSplit.js) follows the
// same rules, and both are run against testdata/dexsplit.json: change one, change the other.
//
// A statement ends at the delimiter, which is `;` until a MySQL DELIMITER line changes it, or at a
// client's own terminator (\G, \gx), which is left out of it. What is inside a quote, a comment, a
// dollar-quoted text or a PostgreSQL routine's BEGIN ATOMIC … END is not looked at. What is a quote
// and what is a comment differs by engine; engine "" is for text of an unknown one.

import (
	"regexp"
	"strings"
)

// dexStmt is one statement out of a submission, with the offset it started at so an
// error position reported against the statement can be mapped back to the editor.
type dexStmt struct {
	Text   string
	Offset int
	Verb   string // the leading keyword, upper-cased
}

// dexSplitSQL is dexSplitFor for text whose engine is not known.
func dexSplitSQL(src string) []dexStmt { return dexSplitFor("", src) }

// dexSplitFor splits a submission. The grid needs to know which statement produced which result,
// and a read-only connection has to look at every one: "SELECT 1; DROP TABLE x" is the oldest
// trick there is. A fragment of nothing but comments is no statement.
func dexSplitFor(engine, src string) []dexStmt { return dexSplitWith(engine, src, nil) }

var (
	dexSplitDelimiter = regexp.MustCompile(`(?i)^DELIMITER[ \t]+(\S+)`)
	dexSplitEnds      = map[string]*regexp.Regexp{
		dexMySQL:    regexp.MustCompile(`^\\[Gg]`),
		dexPostgres: regexp.MustCompile(`^\\(gx|g|x)(\s|;|$)`),
		"":          regexp.MustCompile(`^\\(gx|x|[Gg])(\s|;|$)`),
	}
	dexSplitTag = regexp.MustCompile(`^\$([A-Za-z_\x{80}-\x{10ffff}][A-Za-z0-9_\x{80}-\x{10ffff}]*)?\$`)
)

func dexSplitWord(c byte) bool { return dexWordByte(c) || c >= 0x80 }

// dexSplitWith also shows cut every line that is only a `--` comment. One it takes ends the
// statement before it and belongs to none, which is how the Query Runner reads `-- @sleep`.
func dexSplitWith(engine, src string, cut func(line string, before int) bool) []dexStmt {
	var out []dexStmt
	my, pg := engine == dexMySQL || engine == "", engine == dexPostgres
	ends := dexSplitEnds[engine]
	if ends == nil {
		ends = dexSplitEnds[""]
	}
	n, delim := len(src), ";"
	start, code := 0, -1 // where the fragment starts, and its first character that is not a comment
	routine := dexSplitRoutine{on: pg}
	flush := func(end, next int) {
		frag := src[start:end]
		if t := strings.TrimSpace(frag); code >= 0 && t != "" {
			out = append(out, dexStmt{Text: t, Offset: start + len(frag) - len(strings.TrimLeft(frag, " \t\r\n\v\f")), Verb: dexVerbOf(src[code:end])})
		}
		start, code, routine = next, -1, dexSplitRoutine{on: pg}
	}
	see := func(i int) {
		if code < 0 {
			code = i
		}
	}
	lineEnd := func(i int) int {
		if j := strings.IndexByte(src[i:], '\n'); j >= 0 {
			return i + j
		}
		return n
	}
	freshLine := func(i int) bool {
		line := strings.LastIndexByte(src[:i], '\n') + 1
		return start <= line && strings.TrimSpace(src[line:i]) == ""
	}
	for i := 0; i < n; {
		c := src[i]
		switch {
		case my && (c == 'd' || c == 'D') && strings.EqualFold(src[i:min(n, i+9)], "delimiter") && freshLine(i) && dexSplitDelimiter.MatchString(src[i:lineEnd(i)]):
			delim = dexSplitDelimiter.FindStringSubmatch(src[i:lineEnd(i)])[1]
			next := min(n, lineEnd(i)+1)
			flush(i, next)
			i = next
		case strings.HasPrefix(src[i:], delim) && !(delim == ";" && routine.inside()):
			flush(i, i+len(delim))
			i += len(delim)
		case c == '\'' || c == '"' || c == '`' && !pg:
			see(i)
			// PostgreSQL reads a backslash as itself, but for the E'' form.
			escapes := c != '`' && (!pg || c == '\'' && i > 0 && (src[i-1] == 'e' || src[i-1] == 'E') && (i < 2 || !dexSplitWord(src[i-2])))
			i = dexSplitQuoted(src, i, escapes)
		case c == '$' && engine != dexMySQL && (i == 0 || !dexSplitWord(src[i-1])) && dexSplitTag.MatchString(src[i:min(n, i+130)]):
			see(i)
			tag := dexSplitTag.FindString(src[i:min(n, i+130)])
			if k := strings.Index(src[i+len(tag):], tag); k >= 0 {
				i += len(tag) + k + len(tag)
			} else if engine == "" {
				i += len(tag)
			} else {
				i = n
			}
		case c == '-' && strings.HasPrefix(src[i:], "--") && (engine != dexMySQL || i+2 == n || src[i+2] <= ' '):
			end := lineEnd(i)
			if cut != nil && freshLine(i) && cut(src[i:end], len(out)+min(1, code+1)) {
				flush(i, min(n, end+1))
			}
			i = min(n, end+1)
		case c == '#' && !pg && (engine == dexMySQL || i+1 < n && (src[i+1] == ' ' || src[i+1] == '\t')):
			i = lineEnd(i)
		case c == '/' && strings.HasPrefix(src[i:], "/*"):
			if my && (strings.HasPrefix(src[i+2:], "!") || strings.HasPrefix(src[i+2:], "M!")) {
				see(i) // MySQL runs what is in this one
			}
			i = dexSplitComment(src, i, pg)
		case c == '\\' && ends.MatchString(src[i:min(n, i+4)]):
			m := strings.TrimRight(ends.FindString(src[i:min(n, i+4)]), "; \t\r\n\v\f")
			flush(i, i+len(m))
			i += len(m)
		case dexSplitWord(c):
			see(i)
			j := i + 1
			for j < n && dexSplitWord(src[j]) && !(delim != ";" && strings.HasPrefix(src[j:], delim)) {
				j++
			}
			routine.word(src[i:j])
			i = j
		default:
			if c > ' ' {
				see(i)
			}
			routine.bracket(c)
			i++
		}
	}
	flush(n, n)
	return out
}

// dexSplitQuoted is where the quoted run that opens at i ends. A doubled quote is one of its
// characters, and one that is never closed runs to the end of the text.
func dexSplitQuoted(src string, i int, escapes bool) int {
	q := src[i]
	for i++; i < len(src); i++ {
		switch {
		case escapes && src[i] == '\\':
			i++
		case src[i] != q:
		case i+1 < len(src) && src[i+1] == q:
			i++
		default:
			return i + 1
		}
	}
	return len(src)
}

// dexSplitComment is where the block comment at i ends. PostgreSQL's can hold others.
func dexSplitComment(src string, i int, nested bool) int {
	for depth := 0; i < len(src); {
		switch {
		case strings.HasPrefix(src[i:], "/*") && (nested || depth == 0):
			depth++
			i += 2
		case strings.HasPrefix(src[i:], "*/"):
			i += 2
			if depth--; depth == 0 {
				return i
			}
		default:
			i++
		}
	}
	return len(src)
}

// dexSplitRoutine follows a PostgreSQL statement that may hold semicolons of its own, as psql does:
// the body of CREATE FUNCTION … BEGIN ATOMIC … END, and the bracketed actions of CREATE RULE.
type dexSplitRoutine struct {
	on            bool
	words         []string
	parens, depth int
}

func (r *dexSplitRoutine) word(w string) {
	if !r.on {
		return
	}
	w = strings.ToUpper(w)
	if len(r.words) < 4 {
		r.words = append(r.words, w)
	}
	if r.parens > 0 || !r.creates("FUNCTION") && !r.creates("PROCEDURE") {
		return
	}
	switch {
	case w == "BEGIN", w == "CASE" && r.depth > 0:
		r.depth++
	case w == "END" && r.depth > 0:
		r.depth--
	}
}

func (r *dexSplitRoutine) bracket(c byte) {
	if c == '(' {
		r.parens++
	} else if c == ')' && r.parens > 0 {
		r.parens--
	}
}

func (r *dexSplitRoutine) creates(what string) bool {
	w := r.words
	return len(w) > 1 && w[0] == "CREATE" && (w[1] == what || len(w) > 3 && w[1] == "OR" && w[2] == "REPLACE" && w[3] == what)
}

func (r *dexSplitRoutine) inside() bool {
	return r.on && (r.depth > 0 || r.parens > 0 && r.creates("RULE"))
}
