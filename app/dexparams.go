package main

// Database Explorer — the values :name parameters were run with, offered again wherever a statement
// asks for the same name. They are part of the history: kept with it and cleared with it. A run
// whose statement had a password in it leaves none, nor does a parameter named after one.

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// dexParamValue is a value as it was typed, and the type picked for it ("" is by how it reads).
type dexParamValue struct {
	Value string `json:"value"`
	Type  string `json:"type,omitempty"`
}

const (
	dexParamKeep = 8    // values for one name
	dexParamMost = 2000 // values in all
	dexParamLong = 1000 // a longer one is not something to pick from a list
)

var (
	dexParamName   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	dexParamSecret = regexp.MustCompile(`(?i)pass|pwd|secret|token|credential|api_?key|private_?key`)
)

func dexParamRoutes() []apiRoute {
	return []apiRoute{
		{Method: "GET", Path: "/api/dbexplorer/params", Group: gExplorer, Handler: m((*App).handleDexParams),
			Summary: "The last values the :name parameters of statements were run with: ?name=, once or more. Clearing the history clears them."},
	}
}

func (s *Store) dexParamTable() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS dex_param (
  name  TEXT NOT NULL,
  value TEXT NOT NULL,
  type  TEXT NOT NULL DEFAULT '',
  at    TEXT NOT NULL,
  PRIMARY KEY (name, value, type)
)`)
	return err
}

// DexParamsKeep keeps what a run's parameters were. statement is the text with the values in it.
func (s *Store) DexParamsKeep(engine, statement string, params map[string]dexParamValue) error {
	if len(params) == 0 || dexMaskText(engine, statement) != statement {
		return nil
	}
	if err := s.dexParamTable(); err != nil {
		return err
	}
	// Sorted as text, so of one length: RFC3339Nano drops trailing zeros, and a "Z" sorts after a digit.
	at := time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z07:00")
	for name, v := range params {
		if !dexParamName.MatchString(name) || dexParamSecret.MatchString(name) || len(v.Value) > dexParamLong || v.Value == "" || v.Type == "null" {
			continue
		}
		if _, err := s.db.Exec(`INSERT INTO dex_param (name, value, type, at) VALUES (?,?,?,?)
		  ON CONFLICT(name, value, type) DO UPDATE SET at = excluded.at`, name, v.Value, dexCut(v.Type, 16), at); err != nil {
			return err
		}
		s.db.Exec(`DELETE FROM dex_param WHERE name = ? AND rowid NOT IN
		  (SELECT rowid FROM dex_param WHERE name = ? ORDER BY at DESC LIMIT ?)`, name, name, dexParamKeep)
	}
	_, err := s.db.Exec(`DELETE FROM dex_param WHERE rowid NOT IN (SELECT rowid FROM dex_param ORDER BY at DESC LIMIT ?)`, dexParamMost)
	return err
}

func (s *Store) DexParams(names []string) (map[string][]dexParamValue, error) {
	out := map[string][]dexParamValue{}
	if err := s.dexParamTable(); err != nil {
		return nil, err
	}
	for _, name := range names[:min(len(names), 50)] {
		rows, err := s.db.Query("SELECT value, type FROM dex_param WHERE name = ? ORDER BY at DESC", name)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var v dexParamValue
			if rows.Scan(&v.Value, &v.Type) == nil {
				out[name] = append(out[name], v)
			}
		}
		rows.Close()
	}
	return out, nil
}

func (s *Store) DexParamsClear() error {
	if err := s.dexParamTable(); err != nil {
		return err
	}
	_, err := s.db.Exec("DELETE FROM dex_param")
	return err
}

func (a *App) handleDexParams(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	got, err := a.store.DexParams(r.URL.Query()["name"])
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not read the kept values")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"values": got})
}

// ---------------------------------------------------------------- in MongoDB's and Valkey's text

func dexParamsWord(src string, i int) int {
	j := i + 1
	for j < len(src) && (dexWordByte(src[j]) && src[j] != '$') {
		j++
	}
	if j == i+1 || src[i+1] >= '0' && src[i+1] <= '9' {
		return 0
	}
	return j
}

// dexParamsMongo finds the :name parameters of MongoDB's shell text as lib/dbxTokens.js does: one
// stands where a value does, after a : , [ or (.
func dexParamsMongo(src string) [][2]int {
	var out [][2]int
	last := byte(0) // the last character that is not a blank or in a comment
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c <= ' ':
			i++
			continue
		case strings.HasPrefix(src[i:], "//"):
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		case strings.HasPrefix(src[i:], "/*"):
			j := strings.Index(src[i+2:], "*/")
			if j < 0 {
				return out
			}
			i += j + 4
			continue
		case c == '"' || c == '\'' || c == '`':
			for i++; i < len(src) && src[i] != c && !(src[i] == '\n' && c != '`'); i++ {
				if src[i] == '\\' {
					i++
				}
			}
			i++
		case c == '/' && (last == 0 || strings.IndexByte("([{,:", last) >= 0):
			class, j := false, i+1
			for ; j < len(src) && src[j] != '\n' && (src[j] != '/' || class); j++ {
				switch src[j] {
				case '\\':
					j++
				case '[':
					class = true
				case ']':
					class = false
				}
			}
			if i++; j < len(src) && src[j] == '/' {
				i = j + 1
			}
		case c == ':' && last != 0 && strings.IndexByte(":,[(", last) >= 0 && dexParamsWord(src, i) > 0:
			j := dexParamsWord(src, i)
			out = append(out, [2]int{i, j})
			i, c = j, 'a'
		default:
			i++
		}
		last = c
	}
	return out
}

// dexParamsValkey finds those of Valkey's commands: a whole argument that is only :name.
func dexParamsValkey(src string) [][2]int {
	blank := func(i int) bool { return i < 0 || i >= len(src) || strings.IndexByte(" \t\r\n", src[i]) >= 0 }
	var out [][2]int
	lines, _ := dexValkeyLines(src)
	for _, ln := range lines {
		q := byte(0)
		for i := ln.Offset; i < ln.Offset+len(ln.Text); i++ {
			switch c := src[i]; {
			case q != 0:
				if c == '\\' {
					i++
				} else if c == q {
					q = 0
				}
			case c == '"' || c == '\'':
				q = c
			case c == ':' && i > ln.Offset && blank(i-1):
				if j := dexParamsWord(src, i); j > 0 && blank(j) {
					out = append(out, [2]int{i, j})
					i = j - 1
				}
			}
		}
	}
	return out
}

// dexParamsQuote is a text as these two read it: Valkey's console takes the character after a
// backslash as it is, and MongoDB's text has the escapes of JavaScript.
func dexParamsQuote(engine, text string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case c == '\\' || c == '"':
			b.WriteByte('\\')
			b.WriteByte(c)
		case engine == dexValkey || c >= ' ':
			b.WriteByte(c)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\r':
			b.WriteString(`\r`)
		case c == '\t':
			b.WriteString(`\t`)
		default:
			fmt.Fprintf(&b, `\x%02x`, c)
		}
	}
	b.WriteByte('"')
	return b.String()
}
