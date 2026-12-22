package main

// Database Explorer — the SQL that is shared between MySQL, PostgreSQL and
// ClickHouse: how a statement is split and classified, how a read-only connection
// refuses one, and how a driver's rows become the engine-neutral result envelope.
//
// The classifier is not a security boundary and is not the only thing standing
// between a PMM database and an UPDATE. PMM's connections are read-only *at the
// server*: PostgreSQL runs them inside BEGIN READ ONLY, which refuses a write with
// SQLSTATE 25006, and ClickHouse runs them with readonly=1, which refuses one with
// error 164. Both were verified against a running PMM Server rather than assumed.
// What the classifier adds is a better refusal — one that names the statement and
// happens before anything is sent — and defence in depth if a future transport ever
// loses one of those server-side controls. It is never the only control.

import (
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// dexErrorPos turns a position in one statement (characters, from 1; 0 is unknown) into one in the
// text that was submitted, counted as the editor counts (UTF-16 units, from 1). at is where the
// statement starts in the trimmed text; added is how much was put in front of it (EXPLAIN …).
func dexErrorPos(src string, at, pos, added int) int {
	pos -= max(0, added)
	if pos <= 0 {
		return 0
	}
	at += len(src) - len(strings.TrimLeftFunc(src, unicode.IsSpace))
	for ; pos > 1 && at < len(src); pos-- {
		_, n := utf8.DecodeRuneInString(src[at:])
		at += n
	}
	return dexTextPos(src, at)
}

// dexCountsRows says a statement answers with a count and no rows. The drivers give the count only
// when they are not asked for rows.
func dexCountsRows(stmt string) bool {
	switch dexVerbOf(dexStripLeadingComments(stmt)) {
	case "INSERT", "UPDATE", "DELETE", "REPLACE", "MERGE":
		return !dexHasWord(strings.ToUpper(stmt), "RETURNING")
	}
	return false
}

// dexReStores matches a statement whose own text the server keeps, to its last character: MySQL's
// routines, triggers and events. A tag on it would stay in the object.
var dexReStores = regexp.MustCompile(`(?is)^(?:\s|--[^\n]*\n|#[^\n]*\n|/\*[^!M].*?\*/|/\*M?!\d*)*(?:create|alter)\s+(?:or\s+replace\s+)?(?:definer\s*=\s*(?:'[^']*'|"[^"]*"|` + "`[^`]*`" + `|[\w$.%-]+|\s*@\s*|\(\s*\))+\s+)?(?:aggregate\s+)?(?:procedure|function|trigger|event|package)\b`)

// dexReStoresDump is the same as mysqldump writes it: /*!50003 CREATE*/ /*!50017 DEFINER=…*/ …
var dexReStoresDump = regexp.MustCompile(`(?i)^\s*/\*!\d+\s+CREATE\s*\*/`)

// dexTagged puts the Explorer's tag in a comment after a statement: after, so an error position
// still counts from the statement's own first character, and on a line of its own, so a trailing
// "--" comment does not swallow it.
func dexTagged(stmt, tag string) string {
	if tag == "" || dexReStores.MatchString(stmt) || dexReStoresDump.MatchString(stmt) {
		return stmt
	}
	return stmt + "\n/* " + tag + " */"
}

// dexReRunComment is the opening of a comment that MySQL runs, where a statement starts with one:
// /*!40101 SET …*/ is a SET.
var dexReRunComment = regexp.MustCompile(`^((?:\s|--[^\n]*\n|/\*[^!M][^*]*\*/)*)/\*M?!\d*`)

// dexVerbOf is the leading keyword of a statement, with leading comments and any
// CTE preamble skipped — a WITH … SELECT is a read, and a WITH … DELETE is not.
func dexVerbOf(s string) string {
	s = dexStripLeadingComments(dexReRunComment.ReplaceAllString(s, "$1"))
	f := dexFirstWord(s)
	if f != "WITH" {
		return f
	}
	// Walk to the statement the CTE feeds. The data-modifying keyword may be
	// anywhere inside a WITH, so the strongest verb present decides.
	up := strings.ToUpper(s)
	for _, v := range []string{"INSERT", "UPDATE", "DELETE", "MERGE"} {
		if dexHasWord(up, v) {
			return v
		}
	}
	return "SELECT"
}

func dexStripLeadingComments(s string) string {
	for {
		s = strings.TrimLeft(s, " \t\r\n")
		switch {
		case strings.HasPrefix(s, "--"), strings.HasPrefix(s, "#"):
			if i := strings.IndexByte(s, '\n'); i >= 0 {
				s = s[i+1:]
				continue
			}
			return ""
		case strings.HasPrefix(s, "/*"):
			if i := strings.Index(s[2:], "*/"); i >= 0 {
				s = s[2+i+2:]
				continue
			}
			return ""
		}
		return s
	}
}

func dexFirstWord(s string) string {
	s = strings.TrimLeft(s, " \t\r\n(")
	i := 0
	for i < len(s) && (s[i] == '_' || (s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z')) {
		i++
	}
	return strings.ToUpper(s[:i])
}

// dexHasWord reports whether up (already upper-cased) contains word as a whole word.
func dexHasWord(up, word string) bool {
	from := 0
	for {
		i := strings.Index(up[from:], word)
		if i < 0 {
			return false
		}
		i += from
		before := byte(' ')
		if i > 0 {
			before = up[i-1]
		}
		after := byte(' ')
		if i+len(word) < len(up) {
			after = up[i+len(word)]
		}
		if !dexWordByte(before) && !dexWordByte(after) {
			return true
		}
		from = i + len(word)
	}
}

func dexWordByte(c byte) bool {
	return c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// dexReadVerbs are the statements a read-only connection allows. Everything absent
// is refused, which is the right default: a list of what is permitted cannot be
// out-flanked by a keyword nobody thought of, whereas a list of what is forbidden
// can. SET is not on it — a read-only session that can change its own settings is
// not read-only — and neither is CALL, whose body is opaque.
var dexReadVerbs = map[string]bool{
	"SELECT": true, "WITH": true, "SHOW": true, "EXPLAIN": true, "DESCRIBE": true,
	"DESC": true, "TABLE": true, "VALUES": true, "EXISTS": true,
}

// dexReadOnlyRefusal returns the refusal for a submission a read-only connection
// must not run, or nil. It reports the first offending statement by name, which is
// what makes the message useful: "rejected: DROP" says what to remove.
func dexReadOnlyRefusal(engine, src string) *dexError {
	stmts := dexSplitFor(engine, src)
	if len(stmts) == 0 {
		return nil
	}
	for _, st := range stmts {
		if dexReadVerbs[st.Verb] {
			continue
		}
		verb := st.Verb
		if verb == "" {
			verb = "this statement"
		}
		return &dexError{
			Engine: engine, Code: "DBX_READONLY", Name: "ReadOnly",
			Message: fmt.Sprintf("%s is not allowed on a read-only connection", verb),
			Detail: "This connection exposes PMM's internal databases for inspection. " +
				"They are read-only here, and the database itself refuses writes on this session as well.",
			Display: fmt.Sprintf("REFUSED: %s is not allowed on a read-only connection", verb),
		}
	}
	// A read-only connection also refuses several statements in one submission even
	// when each is a read. It gains nothing (the editor can run them one at a time)
	// and it is the shape every attempt to smuggle a write past a classifier takes.
	if len(stmts) > 1 {
		return &dexError{
			Engine: engine, Code: "DBX_MULTI", Name: "ReadOnly",
			Message: "a read-only connection runs one statement at a time",
			Detail:  "Several statements were submitted together. Run them individually.",
			Display: "REFUSED: a read-only connection runs one statement at a time",
		}
	}
	return nil
}

// dexIsDestructive reports whether a statement would change data or schema. The
// editor uses it to require a deliberate second click rather than to refuse: an
// ordinary lab database is meant to be written to, but nothing here should run a
// DROP because a keystroke landed in the wrong pane.
func dexIsDestructive(verb string) bool {
	switch verb {
	case "DROP", "TRUNCATE", "DELETE", "UPDATE", "ALTER", "RENAME", "REPLACE",
		"GRANT", "REVOKE", "KILL", "SHUTDOWN", "RESET", "FLUSH":
		return true
	}
	return false
}

// ---------------------------------------------------------------- rows → envelope

// dexSemanticOf maps a database type name to the semantic type the grid renders by.
// One function for all three SQL engines, because the shapes overlap far more than
// they differ and the differences that matter (ClickHouse's UInt64, PostgreSQL's
// jsonb, MySQL's BLOB) are all named distinctly enough to catch here.
func dexSemanticOf(dbType string) string {
	t := strings.ToUpper(strings.TrimSpace(dbType))
	// Strip modifiers: NULLABLE(X), LOWCARDINALITY(X), ARRAY(X), VARCHAR(20), X[].
	for {
		switch {
		case strings.HasPrefix(t, "NULLABLE("), strings.HasPrefix(t, "LOWCARDINALITY("):
			if i := strings.IndexByte(t, '('); i >= 0 && strings.HasSuffix(t, ")") {
				t = t[i+1 : len(t)-1]
				continue
			}
		case strings.HasPrefix(t, "ARRAY("), strings.HasSuffix(t, "[]"):
			return dexSemArray
		}
		break
	}
	if i := strings.IndexByte(t, '('); i > 0 {
		t = t[:i]
	}
	t = strings.TrimSpace(t)
	// The MySQL driver reports an unsigned column as "UNSIGNED BIGINT", with the
	// modifier in front; PostgreSQL and ClickHouse spell the same thing as part of
	// the type name. Without stripping it, a perfectly ordinary integer column reads
	// as a string: left-aligned in the grid, sorted as text, and not offered as a
	// chart's value axis.
	for _, mod := range []string{"UNSIGNED ", "SIGNED ", "ZEROFILL "} {
		t = strings.TrimPrefix(t, mod)
	}
	for _, mod := range []string{" UNSIGNED", " SIGNED", " ZEROFILL"} {
		t = strings.TrimSuffix(t, mod)
	}
	t = strings.TrimSpace(t)
	switch {
	case t == "JSON" || t == "JSONB":
		return dexSemJSON
	case t == "BOOL" || t == "BOOLEAN" || t == "BIT":
		return dexSemBool
	case strings.Contains(t, "TIMESTAMP") || t == "DATETIME" || t == "DATETIME64":
		return dexSemDateTime
	case t == "DATE" || t == "DATE32":
		return dexSemDate
	case t == "TIME" || t == "TIMETZ":
		return dexSemTime
	case strings.HasPrefix(t, "INT") && t != "INTERVAL" || strings.HasPrefix(t, "UINT") ||
		t == "BIGINT" || t == "SMALLINT" || t == "TINYINT" || t == "MEDIUMINT" ||
		t == "SERIAL" || t == "BIGSERIAL" || t == "INT2" || t == "INT4" || t == "INT8" ||
		t == "YEAR":
		return dexSemInteger
	case strings.HasPrefix(t, "FLOAT") || strings.HasPrefix(t, "DOUBLE") ||
		strings.HasPrefix(t, "DECIMAL") || strings.HasPrefix(t, "NUMERIC") ||
		t == "REAL" || t == "MONEY" || t == "FLOAT4" || t == "FLOAT8":
		return dexSemNumber
	case strings.Contains(t, "BLOB") || strings.Contains(t, "BINARY") || t == "BYTEA" ||
		t == "VARBINARY" || t == "FIXEDSTRING":
		return dexSemBinary
	case t == "":
		return dexSemUnknown
	}
	return dexSemString
}

// dexBinPreview is how many bytes of a binary value are rendered as hex inline. The
// rest is still carried, base64-encoded, so "copy cell" gives the whole thing.
const dexBinPreview = 32

// dexCell converts one driver value to something JSON can carry without lying about
// it. Three cases earn their own wrapper:
//
//   - NULL becomes a JSON null, and never an empty string. Every grid that conflates
//     the two makes an empty VARCHAR indistinguishable from a missing value, which is
//     precisely the distinction someone opens a database client to check.
//   - []byte becomes dexBinary unless the column is textual, because a BLOB rendered
//     as UTF-8 is at best unreadable and at worst mistaken for the real contents.
//   - A uint64 past 2^53 becomes dexBigNum, because JSON.parse would round it and the
//     grid would display a number the database does not hold.
func dexCell(v any, sem string) any {
	switch x := v.(type) {
	case nil:
		return nil
	case []byte:
		if sem == dexSemBinary {
			return dexBinaryCell(x)
		}
		if !dexLooksTextual(x) {
			return dexBinaryCell(x)
		}
		return string(x)
	case time.Time:
		return dexFormatTime(x)
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return dexBigNum{Marker: "bignum", Text: strconv.FormatFloat(x, 'g', -1, 64)}
		}
		return x
	case float32:
		return dexFloat32(float64(x))
	case uint64:
		if x > 1<<53 {
			return dexBigNum{Marker: "bignum", Text: strconv.FormatUint(x, 10)}
		}
		return float64(x)
	case int64:
		if x > 1<<53 || x < -(1<<53) {
			return dexBigNum{Marker: "bignum", Text: strconv.FormatInt(x, 10)}
		}
		return x
	case bool, string, int, int32, uint32:
		return x
	}
	return fmt.Sprintf("%v", v)
}

func dexBinaryCell(b []byte) dexBinary {
	h := b
	if len(h) > dexBinPreview {
		h = h[:dexBinPreview]
	}
	return dexBinary{Marker: "binary", Base64: base64.StdEncoding.EncodeToString(b), Len: len(b), Hex: hex.EncodeToString(h)}
}

// dexLooksTextual decides whether a driver's []byte is text. MySQL hands back every
// string column as bytes, so without this every VARCHAR in the grid would render as
// a base64 blob.
func dexLooksTextual(b []byte) bool {
	if len(b) == 0 {
		return true
	}
	if len(b) > 1<<20 {
		return false
	}
	for _, c := range b {
		if c == 0 {
			return false
		}
		if c < 0x09 || (c > 0x0d && c < 0x20) {
			return false
		}
	}
	return true
}

// dexFormatTime renders a timestamp one way everywhere, so two columns from two
// engines in the same grid do not disagree about what a moment looks like. UTC and
// RFC3339-with-milliseconds: unambiguous, sortable as text, and the same string the
// server would print.
func dexFormatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	if t.Nanosecond()%1e6 != 0 { // the database holds microseconds: keep them when there are any
		return t.UTC().Format("2006-01-02T15:04:05.000000Z07:00")
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z07:00")
}

// dexFloat32 is a single-precision value as the float64 that prints the same digits: 0.1, not
// the 0.10000000149011612 a plain conversion gives.
func dexFloat32(x float64) float64 {
	f, err := strconv.ParseFloat(strconv.FormatFloat(x, 'g', -1, 32), 64)
	if err != nil {
		return x
	}
	return f
}

// dexScanRows drains a *sql.Rows into a result set, stopping at limit and reporting
// truncation rather than silently returning fewer rows than exist. The extra row it
// reads past the limit is what makes "truncated" honest — without it, a result of
// exactly `limit` rows is indistinguishable from a result that was cut.
func dexScanRows(rows *sql.Rows, limit int) (dexResultSet, error) {
	sc, err := newDexScanner(rows)
	if err != nil {
		return dexResultSet{}, err
	}
	set := dexResultSet{Kind: dexSetRows, Rows: [][]any{}, Columns: sc.cols}
	for rows.Next() {
		if len(set.Rows) >= limit {
			set.Truncated = true
			break
		}
		row, err := sc.row(rows)
		if err != nil {
			return set, err
		}
		set.Rows = append(set.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return set, err
	}
	set.RowCount = len(set.Rows)
	return set, nil
}

// dexScanner reads the rows of a result one at a time, as cells.
type dexScanner struct {
	cols []dexColumn
	vecs []bool
}

func newDexScanner(rows *sql.Rows) (*dexScanner, error) {
	cts, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	sc := &dexScanner{vecs: make([]bool, len(cts))}
	for i, ct := range cts {
		dbt := ct.DatabaseTypeName()
		sc.vecs[i] = strings.EqualFold(dbt, "VECTOR")
		col := dexColumn{Name: ct.Name(), DatabaseType: dbt, SemanticType: dexSemanticOf(dbt)}
		if col.SemanticType == dexSemDateTime {
			if _, scale, ok := ct.DecimalSize(); ok {
				col.Decimals = int(scale)
			}
		}
		sc.cols = append(sc.cols, col)
	}
	return sc, nil
}

func (sc *dexScanner) row(rows *sql.Rows) ([]any, error) {
	hold, ptr := make([]any, len(sc.cols)), make([]any, len(sc.cols))
	for i := range hold {
		ptr[i] = &hold[i]
	}
	if err := rows.Scan(ptr...); err != nil {
		return nil, err
	}
	row := make([]any, len(sc.cols))
	for i, v := range hold {
		b, isBytes := v.([]byte)
		if isBytes && sc.vecs[i] {
			if s, ok := dexVectorText(b); ok {
				row[i] = s
				continue
			}
		}
		if x, ok := v.(float64); ok && sc.cols[i].DatabaseType == "FLOAT4" {
			v = float32(x)
		}
		if isBytes && sc.cols[i].DatabaseType == "BIT" {
			row[i] = dexBinaryCell(b) // MySQL sends BIT(8) 0x41 as the byte "A"
			continue
		}
		row[i] = dexCell(v, sc.cols[i].SemanticType)
	}
	return row, nil
}

// dexVectorText renders a MySQL VECTOR value, which the server sends as its stored form
// (little-endian float32s, four bytes each), as the text TO_VECTOR() reads: [0.1,0.2,0.3].
// Each element is written in the fewest digits that read back as the same float32, so a
// copied cell pasted into a query finds the same vector. ok is false when the bytes are
// not whole floats, and the value is then shown as binary like any other.
func dexVectorText(b []byte) (string, bool) {
	if len(b)%4 != 0 {
		return "", false
	}
	var s strings.Builder
	s.WriteByte('[')
	for i := 0; i < len(b); i += 4 {
		if i > 0 {
			s.WriteByte(',')
		}
		f := math.Float32frombits(binary.LittleEndian.Uint32(b[i:]))
		s.WriteString(strconv.FormatFloat(float64(f), 'g', -1, 32))
	}
	s.WriteByte(']')
	return s.String(), true
}

// dexIsVectorType says whether a MySQL column type (vector(3)) is a VECTOR: a value
// written to one goes through TO_VECTOR(), since the grid edits it as its text form.
func dexIsVectorType(engine, colType string) bool {
	t := strings.ToLower(strings.TrimSpace(colType))
	return engine == dexMySQL && (t == "vector" || strings.HasPrefix(t, "vector("))
}

// dexTextSet builds a one-column result set out of lines of text — what a textual
// EXPLAIN is, and what a SHOW CREATE TABLE returns.
func dexTextSet(col string, lines []string) dexResultSet {
	set := dexResultSet{
		Kind:    dexSetExplain,
		Columns: []dexColumn{{Name: col, SemanticType: dexSemString}},
		Rows:    make([][]any, 0, len(lines)),
	}
	for _, l := range lines {
		set.Rows = append(set.Rows, []any{l})
	}
	set.RowCount = len(set.Rows)
	return set
}

// dexJSONSet carries a structured plan: a single JSON payload the Explain view can
// render as a tree, plus a text rendering so the result is readable even before a
// richer visualiser exists.
func dexJSONSet(raw json.RawMessage) dexResultSet {
	var buf strings.Builder
	var v any
	if json.Unmarshal(raw, &v) == nil {
		enc := json.NewEncoder(&buf)
		enc.SetIndent("", "  ")
		enc.Encode(v)
	} else {
		buf.Write(raw)
	}
	set := dexTextSet("QUERY PLAN", strings.Split(strings.TrimRight(buf.String(), "\n"), "\n"))
	set.Payload = raw
	return set
}

// dexQuoteIdent quotes an identifier for an engine. Used only for identifiers this
// process read out of the database's own catalogue and for the ones a user picked in
// the tree — never to assemble a predicate out of a value, which is what
// dexRowIdentity uses placeholders for.
func dexQuoteIdent(engine, name string) string {
	switch engine {
	case dexMySQL:
		return "`" + strings.ReplaceAll(name, "`", "``") + "`"
	default: // postgres, clickhouse
		return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
	}
}

// dexQuoteLiteral quotes a string literal for an engine. It is used only where an
// engine has no placeholder available — ClickHouse over the exec transport, MySQL's
// SHOW statements, and the catalogue queries that name a schema — and the values
// reaching it are object names chosen from the tree, never free-form user input.
//
// The escaping is not the same everywhere and pretending otherwise is how a name
// with an apostrophe in it becomes a syntax error at best. PostgreSQL with
// standard_conforming_strings on (the default since 9.1) treats a backslash as an
// ordinary character and only doubles the quote; MySQL and ClickHouse treat a
// backslash as an escape, so it has to be doubled too.
func dexQuoteLiteral(engine, s string) string {
	if engine == dexPostgres {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	return "'" + strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(s) + "'"
}
