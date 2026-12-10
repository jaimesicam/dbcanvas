package main

import (
	"strings"
)

// datagen_lit.go — turning the generators' SQL literals back into plain values, for the bulk
// paths (COPY, LOAD DATA) and for writing rows to a CSV or NDJSON file. A literal that is an
// expression (ST_GeomFromText(…), ARRAY[…], DEFAULT) has no plain value: the caller falls back
// to INSERT, or writes it as SQL text.

// litKind is what a literal holds.
type litKind int

const (
	litExpr   litKind = iota // not a plain value
	litNull                  // NULL
	litNumber                // 42, -1.5, 1e9
	litBool                  // true, false
	litString                // '…', with any ::cast after it
)

// litValue reads one literal: its kind and its text (unquoted, unescaped).
func litValue(engine, lit string) (litKind, string) {
	s := strings.TrimSpace(lit)
	switch strings.ToUpper(s) {
	case "NULL":
		return litNull, ""
	case "TRUE", "FALSE":
		return litBool, strings.ToLower(s)
	case "", "DEFAULT":
		return litExpr, s
	}
	if isNumberLit(s) {
		return litNumber, s
	}
	body := s
	if (s[0] == 'B' || s[0] == 'b') && len(s) > 1 && s[1] == '\'' {
		if engine == "mysql" {
			return litExpr, s // a MySQL BIT value is not its text
		}
		body = s[1:]
	}
	if body[0] != '\'' {
		return litExpr, s
	}
	var b strings.Builder
	i := 1
	for ; i < len(body); i++ {
		ch := body[i]
		if ch == '\'' {
			if i+1 < len(body) && body[i+1] == '\'' {
				b.WriteByte('\'')
				i++
				continue
			}
			break
		}
		if ch == '\\' && engine == "mysql" && i+1 < len(body) {
			i++
			switch body[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '0':
				b.WriteByte(0)
			default:
				b.WriteByte(body[i])
			}
			continue
		}
		b.WriteByte(ch)
	}
	if i >= len(body) {
		return litExpr, s // not closed
	}
	rest := body[i+1:]
	if rest != "" && !(strings.HasPrefix(rest, "::") && !strings.ContainsAny(rest, " ()'")) {
		return litExpr, s // something after the string other than a cast
	}
	return litString, b.String()
}

func isNumberLit(s string) bool {
	digits := false
	for i, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits = true
		case r == '-' || r == '+':
			if i != 0 && s[i-1] != 'e' && s[i-1] != 'E' {
				return false
			}
		case r == '.' || r == 'e' || r == 'E':
		default:
			return false
		}
	}
	return digits
}

// csvRows writes rows of literals as CSV for COPY (FORMAT csv) or LOAD DATA (fields enclosed
// by ", escaped by nothing): every value quoted, NULL unquoted — empty for PostgreSQL, the
// word NULL for MySQL. ok is false when a literal has no plain value.
func csvRows(engine string, rows [][]string) (string, bool) {
	var b strings.Builder
	for _, row := range rows {
		for j, lit := range row {
			if j > 0 {
				b.WriteByte(',')
			}
			k, v := litValue(engine, lit)
			switch k {
			case litExpr:
				return "", false
			case litNull:
				if engine == "mysql" {
					b.WriteString("NULL")
				}
			default:
				if engine == "mysql" && k == litBool {
					v = map[string]string{"true": "1", "false": "0"}[v]
				}
				b.WriteByte('"')
				b.WriteString(strings.ReplaceAll(v, `"`, `""`))
				b.WriteByte('"')
			}
		}
		b.WriteByte('\n')
	}
	return b.String(), true
}
