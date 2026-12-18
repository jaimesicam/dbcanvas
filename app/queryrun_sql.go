package main

// Query Runner — the text of a card: how a script becomes statements and pauses, how
// its placeholders are filled, and how a driver's error is put in a class.

import (
	"errors"
	"fmt"
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

// qrStep is one step of a script: a statement, or a pause (`-- @sleep 2s`).
type qrStep struct {
	SQL   string        `json:"sql,omitempty"`
	Sleep time.Duration `json:"-"`
	Verb  string        `json:"-"`
}

var (
	qrDelimiterLine = regexp.MustCompile(`(?i)^\s*DELIMITER\s+(\S+)\s*$`)
	qrSleepLine     = regexp.MustCompile(`^\s*--\s*@sleep\s+(\S+)\s*$`)
	qrDirectiveLine = regexp.MustCompile(`^\s*--\s*@(\S+)`)
	qrPlaceholder   = regexp.MustCompile(`\{\{([^{}]*)\}\}`)
)

// qrParseScript splits a Setup, Body or Teardown into steps. Statements are split on
// the delimiter, which is `;` until a MySQL `DELIMITER` line changes it, respecting
// quotes and comments; a `-- @sleep <duration>` line on its own is a pause. The split is
// done here, client side, so that each statement is timed and fails on its own and the
// driver never needs multi-statement mode (it stays off on both engines).
func qrParseScript(src string) ([]qrStep, error) {
	var steps []qrStep
	delim := ";"
	var chunk strings.Builder
	flush := func() {
		if strings.TrimSpace(chunk.String()) == "" {
			chunk.Reset()
			return
		}
		for _, s := range qrSplitDelim(chunk.String(), delim) {
			steps = append(steps, qrStep{SQL: s, Verb: dexVerbOf(s)})
		}
		chunk.Reset()
	}
	for _, line := range strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		if m := qrDelimiterLine.FindStringSubmatch(line); m != nil {
			flush()
			delim = m[1]
			continue
		}
		if m := qrSleepLine.FindStringSubmatch(line); m != nil {
			d, err := qrParseDuration(m[1])
			if err != nil {
				return nil, fmt.Errorf("-- @sleep %s: %v", m[1], err)
			}
			flush()
			steps = append(steps, qrStep{Sleep: d})
			continue
		}
		if m := qrDirectiveLine.FindStringSubmatch(line); m != nil && !strings.HasPrefix(m[1], "sleep") {
			return nil, fmt.Errorf("unknown directive -- @%s (only -- @sleep is understood)", m[1])
		}
		chunk.WriteString(line)
		chunk.WriteByte('\n')
	}
	flush()
	return steps, nil
}

// qrParseDuration reads 500ms, 2s, 1.5s, 3m. A bare number is seconds.
func qrParseDuration(s string) (time.Duration, error) {
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		s = strconv.FormatFloat(f, 'f', -1, 64) + "s"
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("not a duration (use 500ms, 2s or 1m)")
	}
	if d <= 0 || d > time.Hour {
		return 0, fmt.Errorf("must be between 1ms and 1h")
	}
	return d, nil
}

// qrSplitDelim is dexSplitSQL with any delimiter. With `;` it is dexSplitSQL itself, so
// the Explorer and the Query Runner agree on what a statement is.
func qrSplitDelim(src, delim string) []string {
	var out []string
	if delim == ";" {
		for _, s := range dexSplitSQL(src) {
			if t := qrTrimStmt(s.Text); t != "" {
				out = append(out, t)
			}
		}
		return out
	}
	start, i, n := 0, 0, len(src)
	for i < n {
		c := src[i]
		switch {
		case c == '\'' || c == '"' || c == '`':
			q := c
			i++
			for i < n {
				if src[i] == '\\' && q != '`' && i+1 < n {
					i += 2
					continue
				}
				if src[i] == q {
					if i+1 < n && src[i+1] == q {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
		case c == '-' && i+1 < n && src[i+1] == '-':
			for i < n && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && src[i+1] == '*':
			if j := strings.Index(src[i+2:], "*/"); j >= 0 {
				i += 2 + j + 2
			} else {
				i = n
			}
		case strings.HasPrefix(src[i:], delim):
			if t := qrTrimStmt(src[start:i]); t != "" {
				out = append(out, t)
			}
			i += len(delim)
			start = i
		default:
			i++
		}
	}
	if t := qrTrimStmt(src[start:]); t != "" {
		out = append(out, t)
	}
	return out
}

// qrTrimStmt drops surrounding space, and a fragment that is only comments.
func qrTrimStmt(s string) string {
	t := strings.TrimSpace(s)
	if strings.TrimSpace(dexStripLeadingComments(t)) == "" {
		return ""
	}
	return t
}

// qrCheckPlaceholders refuses any placeholder but the three there are.
func qrCheckPlaceholders(src string) error {
	for _, m := range qrPlaceholder.FindAllStringSubmatch(src, -1) {
		if _, _, err := qrPlaceholderKind(m[1]); err != nil {
			return err
		}
	}
	return nil
}

// qrPlaceholderKind reads one placeholder: thread, iteration, or rand a b.
func qrPlaceholderKind(inner string) (kind string, bounds [2]int64, err error) {
	f := strings.Fields(inner)
	switch {
	case len(f) == 1 && (f[0] == "thread" || f[0] == "iteration"):
		return f[0], bounds, nil
	case len(f) == 3 && f[0] == "rand":
		a, e1 := strconv.ParseInt(f[1], 10, 64)
		b, e2 := strconv.ParseInt(f[2], 10, 64)
		if e1 != nil || e2 != nil || a > b {
			return "", bounds, fmt.Errorf("{{%s}}: rand needs two integers, low then high", strings.TrimSpace(inner))
		}
		return "rand", [2]int64{a, b}, nil
	}
	return "", bounds, fmt.Errorf("unknown placeholder {{%s}}: use {{thread}}, {{iteration}} or {{rand a b}}", strings.TrimSpace(inner))
}

// qrFill substitutes the placeholders of one statement. Every value is an integer, so
// nothing needs quoting; a string placeholder would need per-engine quoting.
func qrFill(stmt string, thread, iteration int64, rng *rand.Rand) string {
	if !strings.Contains(stmt, "{{") {
		return stmt
	}
	return qrPlaceholder.ReplaceAllStringFunc(stmt, func(m string) string {
		kind, b, err := qrPlaceholderKind(m[2 : len(m)-2])
		if err != nil {
			return m
		}
		switch kind {
		case "thread":
			return strconv.FormatInt(thread, 10)
		case "iteration":
			return strconv.FormatInt(iteration, 10)
		default:
			return strconv.FormatInt(b[0]+rng.Int63n(b[1]-b[0]+1), 10)
		}
	})
}

// qrRowVerbs are the statements that return rows, read with Query when results are kept.
var qrRowVerbs = map[string]bool{"SELECT": true, "SHOW": true, "WITH": true, "VALUES": true,
	"EXPLAIN": true, "TABLE": true, "DESCRIBE": true, "DESC": true, "CALL": true}

// Error classes (section 7.2 of the spec).
const (
	qrClassDeadlock    = "deadlock"
	qrClassLockTimeout = "lock wait timeout"
	qrClassSerialize   = "serialization"
	qrClassDuplicate   = "duplicate key"
	qrClassConnLost    = "connection lost"
	qrClassSyntax      = "syntax or object"
	qrClassCut         = "cut"
	qrClassOther       = "other"
)

// qrClassify puts a driver error in its class and returns the server's code
// ("1213", "40P01") when there is one.
func qrClassify(err error) (class, code string) {
	var me *mysql.MySQLError
	if errors.As(err, &me) {
		code = strconv.Itoa(int(me.Number))
		switch me.Number {
		case 1213:
			return qrClassDeadlock, code
		case 1205:
			return qrClassLockTimeout, code
		case 1062:
			return qrClassDuplicate, code
		case 1317:
			return qrClassCut, code
		case 2013, 2006, 1053, 1077, 1152, 1158, 1159:
			return qrClassConnLost, code
		case 1064, 1146, 1054, 1049, 1051, 1091, 1060, 1050, 1061, 1007, 1008:
			return qrClassSyntax, code
		}
		return qrClassOther, code
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		code = pe.Code
		switch {
		case code == "40P01":
			return qrClassDeadlock, code
		case code == "55P03":
			return qrClassLockTimeout, code
		case code == "40001":
			return qrClassSerialize, code
		case code == "23505":
			return qrClassDuplicate, code
		case code == "57014":
			return qrClassCut, code
		case strings.HasPrefix(code, "08"), code == "57P01":
			return qrClassConnLost, code
		case strings.HasPrefix(code, "42"):
			return qrClassSyntax, code
		}
		return qrClassOther, code
	}
	msg := err.Error()
	if strings.Contains(msg, "lost connection") || strings.Contains(msg, "bad connection") || strings.Contains(msg, "invalid connection") ||
		strings.Contains(msg, "broken pipe") || strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "unexpected EOF") || strings.Contains(msg, "conn closed") {
		return qrClassConnLost, ""
	}
	return qrClassOther, ""
}
