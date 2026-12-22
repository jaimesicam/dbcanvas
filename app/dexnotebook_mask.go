package main

// Database Explorer — what is kept and exported without its secrets: the statements of the
// history and of notebooks, and the results a notebook keeps.

import (
	"regexp"
	"strings"
)

const dexMask = "********"

const dexSecretWord = `(?:[\w]*(?:password|passwd|passphrase|secret)|pwd)`

// A quoted SQL string with either way of writing a quote in it, and MySQL's hex form of a hash.
const dexQuoted = `(?:(?:E|N|_\w+)?'(?:[^'\\]|\\.|'')*'|"(?:[^"\\]|\\.|"")*"|0x[0-9a-f]+)`

var (
	// IDENTIFIED BY 'x' [REPLACE 'old'], IDENTIFIED WITH plugin AS 'hash', IDENTIFIED BY PASSWORD 'hash'.
	dexReIdentified = regexp.MustCompile("(?is)(\\bIDENTIFIED\\s+(?:(?:WITH|VIA)\\s+[`'\"\\w-]+\\s+)?(?:BY|AS|USING)\\s*(?:PASSWORD\\s*\\(?\\s*)?)(" + dexQuoted + `)(\s+REPLACE\s+` + dexQuoted + `)?`)
	// PASSWORD 'x', PASSWORD = 'x', PASSWORD('x'), SET PASSWORD FOR u = 'x', SOURCE_PASSWORD='x',
	// "pwd": "x", password: 'x'.
	dexReSecretQuoted = regexp.MustCompile("(?is)(\\b" + dexSecretWord + "[\"'`]?(?:\\s+FOR\\s+\\S+)?(?:\\s*(?:=|:|\\()\\s*|\\s+)(?:PASSWORD\\s*\\(\\s*)?)(" + dexQuoted + `)`)
	// password=x without quotes: a libpq or JDBC connection string.
	dexReSecretBare = regexp.MustCompile(`(?i)(\b` + dexSecretWord + `=)([^\s'",;&)]+)`)
	dexReURISecret  = regexp.MustCompile(`(\b[A-Za-z][\w+.-]*://[^\s:/@'"]*:)([^\s@/'"]+)(@)`)
	// Hashes as servers print them: caching_sha2, sha256_password, mysql_native, MD5 and SCRAM.
	dexReHash = regexp.MustCompile(`\$A\$\d{3}\$[^\s'"]+|\*[0-9A-F]{40}\b|\bmd5[0-9a-f]{32}\b|SCRAM-SHA-(?:1|256)\$[^\s'"]+|\$argon2\w+\$[^\s'"]+`)
	// Valkey: AUTH [user] password, HELLO n AUTH user password, CONFIG SET requirepass, ACL >password.
	dexReVkAuth   = regexp.MustCompile(`(?im)(^\s*AUTH(?:\s+\S+)??\s+)(\S+)\s*$`)
	dexReVkHello  = regexp.MustCompile(`(?i)(\bAUTH2?\s+\S+\s+)(\S+)`)
	dexReVkConfig = regexp.MustCompile(`(?i)(\b(?:requirepass|masterauth|primaryauth|tls-key-file-pass|tls-client-key-file-pass)\s+)(\S+)`)
	dexReVkACL    = regexp.MustCompile(`(^|\s)([<>#!])(\S+)`)

	dexReSecretCol = regexp.MustCompile(`(?i)^(?:` + dexSecretWord + `|authentication_string|auth_string|rolpassword|requirepass|masterauth|primaryauth)$`)
)

// dexMaskText masks the passwords and password hashes in a statement, an error or a value.
func dexMaskText(engine, s string) string {
	if s == "" {
		return s
	}
	if engine == dexValkey {
		s = dexReVkConfig.ReplaceAllString(s, "${1}"+dexMask)
		up := strings.ToUpper(s)
		if strings.HasPrefix(strings.TrimSpace(up), "AUTH") {
			s = dexReVkAuth.ReplaceAllString(s, "${1}"+dexMask)
		} else if strings.Contains(up, "HELLO") || strings.Contains(up, "MIGRATE") {
			s = dexReVkHello.ReplaceAllString(s, "${1}"+dexMask)
		}
		if strings.Contains(up, "SETUSER") {
			s = dexReVkACL.ReplaceAllString(s, "${1}${2}"+dexMask)
		}
	}
	q := func(re *regexp.Regexp) {
		s = re.ReplaceAllString(s, "${1}'"+dexMask+"'")
	}
	q(dexReIdentified)
	s = dexReSecretQuoted.ReplaceAllStringFunc(s, func(m string) string {
		sm := dexReSecretQuoted.FindStringSubmatch(m)
		if len(sm[2]) == 2 {
			return m // an empty value
		}
		if sm[2][0] == '"' {
			return sm[1] + `"` + dexMask + `"`
		}
		return sm[1] + "'" + dexMask + "'"
	})
	s = dexReSecretBare.ReplaceAllStringFunc(s, func(m string) string {
		sm := dexReSecretBare.FindStringSubmatch(m)
		if strings.ContainsAny(sm[2][:1], ":?@$(*") || strings.EqualFold(sm[2], "null") {
			return m // a placeholder, an expression, or masked already
		}
		return sm[1] + dexMask
	})
	s = dexReURISecret.ReplaceAllString(s, "${1}"+dexMask+"${3}")
	return dexReHash.ReplaceAllString(s, dexMask)
}

// dexIsMasked: the text holds a mask, so running it would set the mask as the password.
func dexIsMasked(s string) bool { return strings.Contains(s, dexMask) }

// dexMaskSet masks a result: a column that holds passwords whole, every other cell as text.
func dexMaskSet(engine string, set *dexResultSet) {
	set.Statement = dexMaskText(engine, set.Statement)
	set.Message = dexMaskText(engine, set.Message)
	secret := make([]bool, len(set.Columns))
	for i, c := range set.Columns {
		secret[i] = dexReSecretCol.MatchString(c.Name)
	}
	for _, row := range set.Rows {
		// SHOW VARIABLES, CONFIG GET: the name is in the cell before the value.
		named := len(row) == 2 && dexReSecretCol.MatchString(dexStr(row[0]))
		for i, v := range row {
			if (i < len(secret) && secret[i] || named && i == 1) && v != nil && dexStr(v) != "" {
				row[i] = dexMask
				continue
			}
			if s, ok := v.(string); ok {
				row[i] = dexMaskText(engine, s)
			}
		}
	}
	set.Documents = nil // the rows say the same, flattened
	if len(set.Payload) > 0 {
		set.Payload = []byte(dexMaskText(engine, string(set.Payload)))
	}
}

// dexDigest is a statement with its values taken out, so the runs of one statement are found
// together whatever they were run with: comments and spacing dropped, literals as ?, a list of
// them as one, names and keywords in lower case.
func dexDigest(engine, src string) string {
	if engine == dexValkey {
		return dexValkeyDigest(src)
	}
	var b strings.Builder
	word := func(c byte) bool {
		return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
	}
	last := func() byte {
		if b.Len() == 0 {
			return ' '
		}
		return b.String()[b.Len()-1]
	}
	space := false
	put := func(s string) {
		// A space only where it separates two words.
		if space && word(last()) && word(s[0]) || space && (last() == '?' && word(s[0]) || word(last()) && s[0] == '?') {
			b.WriteByte(' ')
		}
		space = false
		b.WriteString(s)
	}
	n := len(src)
	for i := 0; i < n; {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			space = true
			i++
		case c == '-' && i+1 < n && src[i+1] == '-', c == '#' && engine == dexMySQL:
			for i < n && src[i] != '\n' {
				i++
			}
			space = true
		case c == '/' && i+1 < n && src[i+1] == '*':
			j := strings.Index(src[i+2:], "*/")
			if j < 0 {
				i = n
			} else {
				i += j + 4
			}
			space = true
		case c == '\'' || c == '"' && engine != dexPostgres:
			k, j := i, i+1
			for j < n {
				if src[j] == '\\' && engine != dexPostgres {
					j += 2
					continue
				}
				if src[j] == c {
					if j+1 < n && src[j+1] == c {
						j += 2
						continue
					}
					break
				}
				j++
			}
			i = min(n, j+1)
			// A quoted name in a document is a field, not a value.
			if engine == dexMongoDB && strings.HasPrefix(strings.TrimLeft(src[i:], " \t\n"), ":") {
				put(src[k+1 : j])
				break
			}
			put("?")
		case c >= '0' && c <= '9' && !word(last()) || c >= '0' && c <= '9' && space:
			for i < n && (word(src[i]) || src[i] == '.') {
				i++
			}
			put("?")
		case word(c):
			j := i
			for j < n && word(src[j]) {
				j++
			}
			put(strings.ToLower(src[i:j]))
			i = j
		case c == '`':
			i++
		default:
			put(string(c))
			i++
		}
	}
	out := strings.TrimRight(b.String(), "; ")
	for {
		next := strings.ReplaceAll(strings.ReplaceAll(out, "?,?", "?"), "(?),(?)", "(?)")
		if next == out {
			return out
		}
		out = next
	}
}

// dexValkeyDigest keeps the command and the shape of its key: numbers in it are ids.
func dexValkeyDigest(src string) string {
	f := strings.Fields(src)
	if len(f) == 0 {
		return ""
	}
	out := strings.ToLower(f[0])
	if len(f) > 1 {
		out += " " + regexp.MustCompile(`\d+`).ReplaceAllString(f[1], "?")
	}
	if len(f) > 2 {
		out += " …"
	}
	return out
}
