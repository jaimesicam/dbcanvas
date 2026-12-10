package main

import (
	"fmt"
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// datagen_pattern.go — strings from a regular-expression-like pattern, and the CHECK
// constraints the Data Generator can satisfy.
//
// The pattern language is the part of regular expressions people use to describe an
// identifier: literals, escapes (\d \w \s \. …), classes ([A-Z0-9_], [^,]), groups with
// alternation ((EU|US)-), and the quantifiers ? * + {n} {n,m}. Anchors are accepted and
// ignored. An open-ended quantifier (* +) stops at 8 repetitions. It is what the Pattern
// generator, the postal-code and phone formats and a CHECK (col ~ '…') use.

type patNode struct {
	kind     byte // 'l' literal, 'c' class, 'g' group (alternatives)
	lit      string
	class    []rune
	alts     [][]patNode
	min, max int
}

var patCache sync.Map // pattern → []patNode

// parsePattern compiles a pattern, or says why it cannot.
func parsePattern(p string) ([]patNode, error) {
	if v, ok := patCache.Load(p); ok {
		return v.([]patNode), nil
	}
	rs := []rune(p)
	i := 0
	nodes, err := parseAlts(rs, &i, false)
	if err != nil {
		return nil, fmt.Errorf("pattern %q: %v", p, err)
	}
	if len(nodes) != 1 {
		// Top-level alternation: wrap as one group.
		nodes = []patNode{{kind: 'g', alts: nodes2alts(nodes), min: 1, max: 1}}
	} else {
		nodes = nodes[0].alts[0]
	}
	patCache.Store(p, nodes)
	return nodes, nil
}

func nodes2alts(n []patNode) [][]patNode {
	var out [][]patNode
	for _, x := range n {
		out = append(out, x.alts[0])
	}
	return out
}

// parseAlts parses alternatives until ')' (inGroup) or the end; each alternative is
// returned as a single-alternative group node.
func parseAlts(rs []rune, i *int, inGroup bool) ([]patNode, error) {
	var alts []patNode
	var cur []patNode
	for *i < len(rs) {
		c := rs[*i]
		switch c {
		case '|':
			alts = append(alts, patNode{kind: 'g', alts: [][]patNode{cur}})
			cur = nil
			*i++
			continue
		case ')':
			if !inGroup {
				return nil, fmt.Errorf("unbalanced )")
			}
			alts = append(alts, patNode{kind: 'g', alts: [][]patNode{cur}})
			return alts, nil
		case '^', '$':
			*i++
			continue
		case '(':
			*i++
			if *i+1 < len(rs) && rs[*i] == '?' && rs[*i+1] == ':' {
				*i += 2
			}
			sub, err := parseAlts(rs, i, true)
			if err != nil {
				return nil, err
			}
			if *i >= len(rs) || rs[*i] != ')' {
				return nil, fmt.Errorf("unclosed (")
			}
			*i++
			n := patNode{kind: 'g', alts: nodes2alts(sub), min: 1, max: 1}
			if err := quant(rs, i, &n); err != nil {
				return nil, err
			}
			cur = append(cur, n)
			continue
		case '[':
			*i++
			cls, err := parseClass(rs, i)
			if err != nil {
				return nil, err
			}
			n := patNode{kind: 'c', class: cls, min: 1, max: 1}
			if err := quant(rs, i, &n); err != nil {
				return nil, err
			}
			cur = append(cur, n)
			continue
		case '\\':
			*i++
			if *i >= len(rs) {
				return nil, fmt.Errorf("trailing \\")
			}
			n := escapeNode(rs[*i])
			*i++
			if err := quant(rs, i, &n); err != nil {
				return nil, err
			}
			cur = append(cur, n)
			continue
		case '.':
			*i++
			n := patNode{kind: 'c', class: classRunes("a-zA-Z0-9"), min: 1, max: 1}
			if err := quant(rs, i, &n); err != nil {
				return nil, err
			}
			cur = append(cur, n)
			continue
		default:
			*i++
			n := patNode{kind: 'l', lit: string(c), min: 1, max: 1}
			if err := quant(rs, i, &n); err != nil {
				return nil, err
			}
			cur = append(cur, n)
		}
	}
	if inGroup {
		return nil, fmt.Errorf("unclosed (")
	}
	alts = append(alts, patNode{kind: 'g', alts: [][]patNode{cur}})
	return alts, nil
}

func escapeNode(c rune) patNode {
	switch c {
	case 'd':
		return patNode{kind: 'c', class: classRunes("0-9"), min: 1, max: 1}
	case 'w':
		return patNode{kind: 'c', class: classRunes("a-zA-Z0-9_"), min: 1, max: 1}
	case 's':
		return patNode{kind: 'l', lit: " ", min: 1, max: 1}
	case 'D':
		return patNode{kind: 'c', class: classRunes("a-zA-Z"), min: 1, max: 1}
	case 'W', 'S':
		return patNode{kind: 'c', class: []rune("-_.,"), min: 1, max: 1}
	}
	return patNode{kind: 'l', lit: string(c), min: 1, max: 1}
}

func classRunes(spec string) []rune {
	rs := []rune(spec)
	var out []rune
	for i := 0; i < len(rs); i++ {
		if i+2 < len(rs) && rs[i+1] == '-' {
			for c := rs[i]; c <= rs[i+2]; c++ {
				out = append(out, c)
			}
			i += 2
			continue
		}
		out = append(out, rs[i])
	}
	return out
}

func parseClass(rs []rune, i *int) ([]rune, error) {
	neg := false
	if *i < len(rs) && rs[*i] == '^' {
		neg = true
		*i++
	}
	var spec []rune
	for *i < len(rs) && rs[*i] != ']' {
		if rs[*i] == '\\' && *i+1 < len(rs) {
			*i++
			switch rs[*i] {
			case 'd':
				spec = append(spec, []rune("0-9")...)
			case 'w':
				spec = append(spec, []rune("a-zA-Z0-9_")...)
			case 's':
				spec = append(spec, ' ')
			default:
				spec = append(spec, rs[*i])
			}
			*i++
			continue
		}
		spec = append(spec, rs[*i])
		*i++
	}
	if *i >= len(rs) {
		return nil, fmt.Errorf("unclosed [")
	}
	*i++ // ]
	set := classRunes(string(spec))
	if neg {
		ex := map[rune]bool{}
		for _, c := range set {
			ex[c] = true
		}
		var out []rune
		for _, c := range classRunes("a-zA-Z0-9") {
			if !ex[c] {
				out = append(out, c)
			}
		}
		set = out
	}
	if len(set) == 0 {
		return nil, fmt.Errorf("empty class")
	}
	return set, nil
}

// quant reads an optional quantifier after a node.
func quant(rs []rune, i *int, n *patNode) error {
	if *i >= len(rs) {
		return nil
	}
	switch rs[*i] {
	case '?':
		n.min, n.max = 0, 1
		*i++
	case '*':
		n.min, n.max = 0, 8
		*i++
	case '+':
		n.min, n.max = 1, 8
		*i++
	case '{':
		end := strings.IndexRune(string(rs[*i:]), '}')
		if end < 0 {
			return fmt.Errorf("unclosed {")
		}
		body := string(rs[*i+1 : *i+end])
		*i += end + 1
		lo, hi, found := strings.Cut(body, ",")
		a, err := strconv.Atoi(strings.TrimSpace(lo))
		if err != nil {
			return fmt.Errorf("bad quantifier {%s}", body)
		}
		b := a
		if found {
			if strings.TrimSpace(hi) == "" {
				b = a + 8
			} else if b, err = strconv.Atoi(strings.TrimSpace(hi)); err != nil {
				return fmt.Errorf("bad quantifier {%s}", body)
			}
		}
		if a < 0 || b < a || b > 1000 {
			return fmt.Errorf("bad quantifier {%s}", body)
		}
		n.min, n.max = a, b
	}
	// A lazy or possessive marker changes nothing for generation.
	if *i < len(rs) && (rs[*i] == '?' || rs[*i] == '+') && n.max != 1 {
		*i++
	}
	return nil
}

// genPatternStr produces one string matching the compiled pattern.
func genPatternStr(r *rand.Rand, nodes []patNode) string {
	var b strings.Builder
	var walk func([]patNode)
	walk = func(ns []patNode) {
		for _, n := range ns {
			reps := n.min
			if n.max > n.min {
				reps += r.Intn(n.max - n.min + 1)
			}
			for k := 0; k < reps; k++ {
				switch n.kind {
				case 'l':
					b.WriteString(n.lit)
				case 'c':
					b.WriteRune(n.class[r.Intn(len(n.class))])
				case 'g':
					walk(n.alts[r.Intn(len(n.alts))])
				}
			}
		}
	}
	walk(nodes)
	return b.String()
}

// patternString is genPatternStr from the pattern's text; "" when it does not compile.
func patternString(r *rand.Rand, p string) string {
	nodes, err := parsePattern(p)
	if err != nil {
		return ""
	}
	return genPatternStr(r, nodes)
}

// ------------------------------------------------------------- CHECK constraints

// dgCheck is what a CHECK constraint says about one column, in the forms the generator can
// honour. Expr is the constraint as the server wrote it, shown in the template.
type dgCheck struct {
	Name    string   `json:"name,omitempty"`
	Expr    string   `json:"expr"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	MinExcl bool     `json:"minExclusive,omitempty"`
	MaxExcl bool     `json:"maxExclusive,omitempty"`
	Values  []string `json:"values,omitempty"`
	Pattern string   `json:"pattern,omitempty"`
	// Handled is true when every clause of the constraint was understood; false means the
	// generator may still produce a value the constraint refuses (the test insert says so).
	Handled bool `json:"handled"`
}

var (
	reCastSuffix  = regexp.MustCompile(`::[a-zA-Z_ ]+(\(\d+(,\d+)?\))?(\[\])?`)
	reNumParen    = regexp.MustCompile(`\((-?[0-9.]+)\)`)
	reIdentParen  = regexp.MustCompile(`(^|[^A-Za-z0-9_$])\(([A-Za-z_][A-Za-z0-9_$]*)\)`)
	reCharsetPfx  = regexp.MustCompile(`_utf8mb[34]|_latin1|_binary`)
	reCmp         = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_$]*)\s*(>=|<=|<>|!=|>|<|=)\s*(-?[0-9.]+)$`)
	reCmpRev      = regexp.MustCompile(`^(-?[0-9.]+)\s*(>=|<=|>|<)\s*([A-Za-z_][A-Za-z0-9_$]*)$`)
	reBetween     = regexp.MustCompile(`(?i)^([A-Za-z_][A-Za-z0-9_$]*)\s+between\s+(-?[0-9.]+)\s+and\s+(-?[0-9.]+)$`)
	reIn          = regexp.MustCompile(`(?i)^([A-Za-z_][A-Za-z0-9_$]*)\s+in\s*\((.*)\)$`)
	reAnyArray    = regexp.MustCompile(`(?i)^([A-Za-z_][A-Za-z0-9_$]*)\s*=\s*any\s*\(\s*\(?\s*array\s*\[(.*)\]\s*\)?\s*\)$`)
	reRegexPG     = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_$]*)\s*~\*?\s*'((?:[^']|'')*)'$`)
	reRegexMy     = regexp.MustCompile(`(?i)^(?:regexp_like\s*\(\s*([A-Za-z_][A-Za-z0-9_$]*)\s*,\s*'((?:[^']|'')*)'.*\)|([A-Za-z_][A-Za-z0-9_$]*)\s+(?:regexp|rlike)\s+'((?:[^']|'')*)')$`)
	reQuotedLit   = regexp.MustCompile(`'((?:[^']|'')*)'`)
	reEqLit       = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_$]*)\s*=\s*'((?:[^']|'')*)'$`)
	reEqLitRev    = regexp.MustCompile(`^'((?:[^']|'')*)'\s*=\s*([A-Za-z_][A-Za-z0-9_$]*)$`)
	reIdentInExpr = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_$]*`)
)

// normalizeCheck strips what the servers add around a CHECK expression: the CHECK keyword,
// casts, quoting of identifiers, charset introducers and redundant parentheses.
func normalizeCheck(expr string) string {
	s := strings.TrimSpace(expr)
	if strings.HasPrefix(strings.ToUpper(s), "CHECK") {
		s = strings.TrimSpace(s[5:])
	}
	if i := strings.Index(strings.ToUpper(s), " NOT VALID"); i > 0 {
		s = s[:i]
	}
	s = reCastSuffix.ReplaceAllString(s, "")
	s = reCharsetPfx.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "`", "")
	s = strings.ReplaceAll(s, `"`, "")
	for i := 0; i < 4; i++ {
		s = reNumParen.ReplaceAllString(s, "$1")
		s = reIdentParen.ReplaceAllString(s, "$1$2")
	}
	return stripParens(s)
}

// stripParens removes parentheses that wrap the whole expression.
func stripParens(s string) string {
	for {
		s = strings.TrimSpace(s)
		if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
			return s
		}
		depth := 0
		wraps := true
		for i, c := range s {
			switch c {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 && i != len(s)-1 {
					wraps = false
				}
			}
			if !wraps {
				break
			}
		}
		if !wraps {
			return s
		}
		s = s[1 : len(s)-1]
	}
}

// splitAnd splits on top-level AND, keeping a BETWEEN … AND … together.
func splitAnd(s string) []string {
	var out []string
	depth := 0
	last := 0
	up := strings.ToUpper(s)
	between := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		case '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j >= 0 {
				i += j + 1
			}
			continue
		}
		if depth != 0 {
			continue
		}
		if strings.HasPrefix(up[i:], " BETWEEN ") {
			between++
		}
		if strings.HasPrefix(up[i:], " AND ") {
			if between > 0 {
				between--
				continue
			}
			out = append(out, stripParens(s[last:i]))
			last = i + 5
		}
	}
	return append(out, stripParens(s[last:]))
}

// orEqValues reads status = 'a' OR status = 'b' (one column, string literals only).
func orEqValues(cl string) (string, []string) {
	parts := splitTop(cl, " OR ")
	if len(parts) < 2 {
		return "", nil
	}
	col := ""
	var vals []string
	for _, p := range parts {
		m := reEqLit.FindStringSubmatch(stripParens(p))
		if m == nil || (col != "" && !strings.EqualFold(m[1], col)) {
			return "", nil
		}
		col = m[1]
		vals = append(vals, strings.ReplaceAll(m[2], "''", "'"))
	}
	return col, vals
}

func orEqColumn(cl string) string { c, _ := orEqValues(cl); return c }

// splitTop splits on a keyword (" OR ") outside parentheses and quotes.
func splitTop(s, sep string) []string {
	var out []string
	depth, last := 0, 0
	up := strings.ToUpper(s)
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		case '\'':
			if j := strings.IndexByte(s[i+1:], '\''); j >= 0 {
				i += j + 1
			}
			continue
		}
		if depth == 0 && strings.HasPrefix(up[i:], sep) {
			out = append(out, s[last:i])
			last = i + len(sep)
		}
	}
	return append(out, s[last:])
}

func quotedList(s string) []string {
	var out []string
	for _, m := range reQuotedLit.FindAllStringSubmatch(s, -1) {
		out = append(out, strings.ReplaceAll(m[1], "''", "'"))
	}
	return out
}

// parseChecks reads a CHECK expression into what it says about each column it constrains.
// A domain's check names the value VALUE; pass col="VALUE" and it is reported under that
// name. A constraint whose clauses name two columns (end_date >= start_date) is returned
// under every column it names, unhandled.
func parseChecks(name, expr string) map[string]*dgCheck {
	out := map[string]*dgCheck{}
	get := func(col string) *dgCheck {
		col = strings.ToLower(col)
		if c, ok := out[col]; ok {
			return c
		}
		c := &dgCheck{Name: name, Expr: strings.TrimSpace(expr), Handled: true}
		out[col] = c
		return c
	}
	f := func(v string) *float64 { x, _ := strconv.ParseFloat(v, 64); return &x }
	norm := normalizeCheck(expr)
	for _, cl := range splitAnd(norm) {
		cl = strings.TrimSpace(cl)
		switch {
		case reBetween.MatchString(cl):
			m := reBetween.FindStringSubmatch(cl)
			c := get(m[1])
			c.Min, c.Max = f(m[2]), f(m[3])
		case reCmp.MatchString(cl):
			m := reCmp.FindStringSubmatch(cl)
			c := get(m[1])
			switch m[2] {
			case ">=":
				c.Min = f(m[3])
			case ">":
				c.Min, c.MinExcl = f(m[3]), true
			case "<=":
				c.Max = f(m[3])
			case "<":
				c.Max, c.MaxExcl = f(m[3]), true
			case "=":
				c.Values = []string{m[3]}
			default:
				c.Handled = false
			}
		case reCmpRev.MatchString(cl):
			m := reCmpRev.FindStringSubmatch(cl)
			c := get(m[3])
			switch m[2] {
			case "<=":
				c.Min = f(m[1])
			case "<":
				c.Min, c.MinExcl = f(m[1]), true
			case ">=":
				c.Max = f(m[1])
			case ">":
				c.Max, c.MaxExcl = f(m[1]), true
			}
		case reAnyArray.MatchString(cl):
			m := reAnyArray.FindStringSubmatch(cl)
			get(m[1]).Values = quotedList(m[2])
		case reIn.MatchString(cl):
			m := reIn.FindStringSubmatch(cl)
			vals := quotedList(m[2])
			if len(vals) == 0 {
				for _, p := range strings.Split(m[2], ",") {
					vals = append(vals, strings.TrimSpace(p))
				}
			}
			get(m[1]).Values = vals
		case reEqLit.MatchString(cl):
			// PostgreSQL stores a one-value IN ('paid') as status = 'paid'.
			m := reEqLit.FindStringSubmatch(cl)
			get(m[1]).Values = []string{strings.ReplaceAll(m[2], "''", "'")}
		case reEqLitRev.MatchString(cl):
			m := reEqLitRev.FindStringSubmatch(cl)
			get(m[2]).Values = []string{strings.ReplaceAll(m[1], "''", "'")}
		case orEqColumn(cl) != "":
			col, vals := orEqValues(cl)
			get(col).Values = vals
		case reRegexPG.MatchString(cl):
			m := reRegexPG.FindStringSubmatch(cl)
			get(m[1]).Pattern = strings.ReplaceAll(m[2], "''", "'")
		case reRegexMy.MatchString(cl):
			m := reRegexMy.FindStringSubmatch(cl)
			col, p := m[1], m[2]
			if col == "" {
				col, p = m[3], m[4]
			}
			get(col).Pattern = strings.ReplaceAll(p, "''", "'")
		default:
			// Not understood: mark every identifier it names as constrained, unhandled.
			for _, id := range reIdentInExpr.FindAllString(cl, -1) {
				switch strings.ToUpper(id) {
				case "AND", "OR", "NOT", "NULL", "IS", "IN", "TRUE", "FALSE", "LENGTH", "CHAR_LENGTH", "LOWER", "UPPER", "COALESCE":
					continue
				}
				get(id).Handled = false
			}
		}
	}
	return out
}

// mergeCheck combines a second constraint on a column into the first.
func mergeCheck(a, b *dgCheck) *dgCheck {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	out := *a
	out.Expr = a.Expr + " AND " + b.Expr
	if b.Min != nil && (out.Min == nil || *b.Min > *out.Min) {
		out.Min, out.MinExcl = b.Min, b.MinExcl
	}
	if b.Max != nil && (out.Max == nil || *b.Max < *out.Max) {
		out.Max, out.MaxExcl = b.Max, b.MaxExcl
	}
	if len(b.Values) > 0 {
		out.Values = b.Values
	}
	if b.Pattern != "" {
		out.Pattern = b.Pattern
	}
	out.Handled = a.Handled && b.Handled
	return &out
}
