package main

// Database Explorer — MongoDB shell text, read.
//
// db.orders.find({status: "paid"}).sort({at: -1}).limit(20) is a chain of calls whose arguments
// are literals. That much of JavaScript is read here: objects with unquoted keys, both string
// quotes, regular expressions, ObjectId/ISODate/NumberLong and the other constructors, and plain
// arithmetic (new Date(Date.now() - 86400000)). There are no variables and no functions: a script
// needs mongosh, and the message says so rather than guessing. dexsuggest_shellcmd.go turns a
// chain into the database command mongosh would send.

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// dexShStep is one link of a chain: .orders, or .find(…).
type dexShStep struct {
	Name   string
	Called bool
	Args   []any
	At     int // byte offset of the name
}

// dexShStmt is one statement. Root is "db", "rs", or the word of a shell helper (use, show),
// whose argument is then Word.
type dexShStmt struct {
	Root   string
	Word   string
	Steps  []dexShStep
	Text   string
	Offset int
}

// dexShErr is a reading error with the byte it was met at.
type dexShErr struct {
	At  int
	Msg string
}

func (e *dexShErr) Error() string { return e.Msg }

// dexShNum is a number as typed, before it is given a BSON type: arithmetic works on it, and
// NumberLong(…) does not produce one.
type dexShNum float64

type dexShParser struct {
	src   string
	i     int
	depth int
}

func (p *dexShParser) fail(at int, f string, a ...any) *dexShErr {
	return &dexShErr{At: min(at, len(p.src)), Msg: fmt.Sprintf(f, a...)}
}

// dexShParse reads every statement of a text.
func dexShParse(src string) (out []dexShStmt, err error) {
	p := &dexShParser{src: src}
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*dexShErr)
			if !ok {
				panic(r)
			}
			err = e
		}
	}()
	for {
		p.space()
		for p.peek() == ';' {
			p.i++
			p.space()
		}
		if p.i >= len(p.src) {
			return out, nil
		}
		out = append(out, p.stmt())
	}
}

func (p *dexShParser) peek() byte {
	if p.i < len(p.src) {
		return p.src[p.i]
	}
	return 0
}

// space skips blanks and comments and reports whether a line ended in them.
func (p *dexShParser) space() (newline bool) {
	for p.i < len(p.src) {
		c := p.src[p.i]
		switch {
		case c == '\n':
			newline = true
			p.i++
		case c == ' ' || c == '\t' || c == '\r':
			p.i++
		case strings.HasPrefix(p.src[p.i:], "//"):
			for p.i < len(p.src) && p.src[p.i] != '\n' {
				p.i++
			}
		case strings.HasPrefix(p.src[p.i:], "/*"):
			j := strings.Index(p.src[p.i+2:], "*/")
			if j < 0 {
				panic(p.fail(p.i, "this comment is not closed"))
			}
			p.i += j + 4
		case c == 0xC2 && p.i+1 < len(p.src) && p.src[p.i+1] == 0xA0: // a pasted no-break space
			p.i += 2
		default:
			return newline
		}
	}
	return newline
}

func (p *dexShParser) ident() string {
	at := p.i
	for p.i < len(p.src) {
		r, n := utf8.DecodeRuneInString(p.src[p.i:])
		if !(r == '_' || r == '$' || unicode.IsLetter(r) || p.i > at && unicode.IsDigit(r)) {
			break
		}
		p.i += n
	}
	return p.src[at:p.i]
}

const dexShOnly = "only db.… statements, use and show are read here: a script with variables or functions needs mongosh"

func (p *dexShParser) stmt() dexShStmt {
	at := p.i
	s := dexShStmt{Offset: at, Root: p.ident()}
	switch s.Root {
	case "use", "show":
		for p.i < len(p.src) && (p.src[p.i] == ' ' || p.src[p.i] == '\t') {
			p.i++
		}
		w := p.i
		for p.i < len(p.src) && p.src[p.i] != '\n' && p.src[p.i] != ';' {
			p.i++
		}
		s.Word = strings.Trim(strings.TrimSpace(p.src[w:p.i]), `"'`)
		if s.Word == "" {
			panic(p.fail(at, "%s needs a name after it", s.Root))
		}
		s.Text = strings.TrimSpace(p.src[at:p.i])
		return s
	case "db", "rs":
	case "":
		panic(p.fail(at, "a statement starts with db, for example db.orders.find({})"))
	default:
		panic(p.fail(at, dexShOnly))
	}
	end := p.i
	for {
		nl := p.space()
		c := p.peek()
		switch {
		case c == '.':
			p.i++
			p.space()
			a := p.i
			name := p.ident()
			// A collection may have a dash or a digit where JavaScript would not read a name.
			if name == "" {
				panic(p.fail(a, "a name is missing after the dot"))
			}
			s.Steps = append(s.Steps, dexShStep{Name: name, At: a})
		case c == '[' && !(nl && len(s.Steps) == 0):
			a := p.i
			p.i++
			v, ok := p.expr().(string)
			p.space()
			if !ok || p.peek() != ']' {
				panic(p.fail(a, `a collection in brackets is a quoted name: db["my-orders"]`))
			}
			p.i++
			s.Steps = append(s.Steps, dexShStep{Name: v, At: a})
		case c == '(' && len(s.Steps) > 0 && !s.Steps[len(s.Steps)-1].Called:
			st := &s.Steps[len(s.Steps)-1]
			st.Called, st.Args = true, p.args()
		case c == ';' || c == 0 || nl:
			s.Text = strings.TrimSpace(p.src[at:end])
			return s
		case c == '-' && len(s.Steps) > 0:
			panic(p.fail(p.i, `a collection with a dash in its name is written db["%s-…"]`, s.Steps[len(s.Steps)-1].Name))
		default:
			panic(p.fail(p.i, "this is not expected here: %s", p.near()))
		}
		end = p.i
	}
}

// near is the bit of text an error is about.
func (p *dexShParser) near() string {
	if p.i >= len(p.src) {
		return "the end of the text"
	}
	s := p.src[p.i:]
	if j := strings.IndexByte(s, '\n'); j >= 0 {
		s = s[:j]
	}
	if r := []rune(s); len(r) > 20 {
		s = string(r[:20]) + "…"
	}
	return s
}

// args reads (a, b, …), normalized to BSON.
func (p *dexShParser) args() []any {
	open := p.i
	p.i++
	var out []any
	for {
		p.space()
		if p.peek() == ')' {
			p.i++
			return out
		}
		if p.i >= len(p.src) {
			panic(p.fail(open, "this ( is not closed"))
		}
		out = append(out, dexShBSON(p.expr()))
		p.space()
		switch p.peek() {
		case ',':
			p.i++
		case ')':
		case 0:
			panic(p.fail(open, "this ( is not closed"))
		default:
			panic(p.fail(p.i, "a comma or ) is expected before %s", p.near()))
		}
	}
}

// expr is a value, with + - * / over numbers and dates.
func (p *dexShParser) expr() any {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > 100 {
		panic(p.fail(p.i, "this is nested too deeply"))
	}
	v := p.term()
	for {
		p.space()
		c := p.peek()
		if c != '+' && c != '-' {
			return v
		}
		v = p.arith(v, c, p.term)
	}
}

func (p *dexShParser) term() any {
	v := p.value()
	for {
		p.space()
		c := p.peek()
		if c != '*' && c != '/' {
			return v
		}
		v = p.arith(v, c, p.value)
	}
}

func (p *dexShParser) arith(a any, op byte, right func() any) any {
	at := p.i
	p.i++
	b := right()
	num := func(v any) float64 {
		switch x := v.(type) {
		case dexShNum:
			return float64(x)
		case primitive.DateTime:
			return float64(x)
		}
		panic(p.fail(at, "%c works on numbers and dates only here", op))
	}
	x, y := num(a), num(b)
	switch op {
	case '+':
		return dexShNum(x + y)
	case '-':
		return dexShNum(x - y)
	case '*':
		return dexShNum(x * y)
	}
	return dexShNum(x / y)
}

func (p *dexShParser) value() any {
	p.space()
	at := p.i
	c := p.peek()
	switch {
	case p.i >= len(p.src):
		panic(p.fail(at, "a value is missing at the end"))
	case c == '{':
		return p.object()
	case c == '[':
		p.i++
		out := bson.A{}
		for {
			p.space()
			if p.peek() == ']' {
				p.i++
				return out
			}
			if p.i >= len(p.src) {
				panic(p.fail(at, "this [ is not closed"))
			}
			out = append(out, p.expr())
			p.space()
			switch p.peek() {
			case ',':
				p.i++
			case ']':
			case 0:
				panic(p.fail(at, "this [ is not closed"))
			default:
				panic(p.fail(p.i, "a comma or ] is expected before %s", p.near()))
			}
		}
	case c == '(':
		p.i++
		v := p.expr()
		p.space()
		if strings.HasPrefix(p.src[p.i:], "=>") || p.peek() == ',' {
			panic(p.fail(at, dexShOnly))
		}
		if p.peek() != ')' {
			panic(p.fail(at, "this ( is not closed"))
		}
		p.i++
		return v
	case c == '"' || c == '\'' || c == '`':
		return p.str()
	case c == '/':
		return p.regex()
	case c == '-' || c == '+':
		p.i++
		v, ok := p.value().(dexShNum)
		if !ok {
			panic(p.fail(at, "a number is expected after %c", c))
		}
		if c == '-' {
			v = -v
		}
		return v
	case c >= '0' && c <= '9' || c == '.':
		return p.number()
	}
	name := p.ident()
	if name == "" {
		panic(p.fail(at, "a value is expected before %s", p.near()))
	}
	return p.word(name, at)
}

func (p *dexShParser) number() any {
	at := p.i
	if strings.HasPrefix(p.src[at:], "0x") || strings.HasPrefix(p.src[at:], "0X") {
		p.i += 2
		for p.i < len(p.src) && strings.IndexByte("0123456789abcdefABCDEF", p.src[p.i]) >= 0 {
			p.i++
		}
		n, err := strconv.ParseUint(p.src[at+2:p.i], 16, 64)
		if err != nil {
			panic(p.fail(at, "this is not a number"))
		}
		return dexShNum(n)
	}
	for p.i < len(p.src) {
		c := p.src[p.i]
		if c >= '0' && c <= '9' || c == '.' || c == '_' || c == 'e' || c == 'E' ||
			(c == '+' || c == '-') && (p.src[p.i-1] == 'e' || p.src[p.i-1] == 'E') {
			p.i++
			continue
		}
		break
	}
	f, err := strconv.ParseFloat(strings.ReplaceAll(p.src[at:p.i], "_", ""), 64)
	if err != nil {
		panic(p.fail(at, "this is not a number"))
	}
	return dexShNum(f)
}

func (p *dexShParser) str() string {
	at := p.i
	q := p.src[at]
	p.i++
	var b strings.Builder
	hexRune := func(n int) rune {
		if p.i+n > len(p.src) {
			panic(p.fail(p.i, "this escape is cut short"))
		}
		v, err := strconv.ParseUint(p.src[p.i:p.i+n], 16, 32)
		if err != nil {
			panic(p.fail(p.i, "this escape is not a hexadecimal number"))
		}
		p.i += n
		return rune(v)
	}
	for p.i < len(p.src) {
		c := p.src[p.i]
		switch {
		case c == q:
			p.i++
			return b.String()
		case c == '\n' && q != '`':
			panic(p.fail(at, "this string is not closed"))
		case c == '$' && q == '`' && strings.HasPrefix(p.src[p.i:], "${"):
			panic(p.fail(p.i, dexShOnly))
		case c == '\\' && p.i+1 < len(p.src):
			p.i += 2
			switch e := p.src[p.i-1]; e {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case '0':
				b.WriteByte(0)
			case 'x':
				b.WriteRune(hexRune(2))
			case 'u':
				r := hexRune(4)
				if utf16.IsSurrogate(r) && strings.HasPrefix(p.src[p.i:], `\u`) {
					p.i += 2
					r = utf16.DecodeRune(r, hexRune(4))
				}
				b.WriteRune(r)
			case '\n':
			default:
				b.WriteByte(e)
			}
		default:
			b.WriteByte(c)
			p.i++
		}
	}
	panic(p.fail(at, "this string is not closed"))
}

func (p *dexShParser) regex() any {
	at := p.i
	p.i++
	start, class := p.i, false
	for ; ; p.i++ {
		if p.i >= len(p.src) || p.src[p.i] == '\n' {
			panic(p.fail(at, "this regular expression is not closed"))
		}
		c := p.src[p.i]
		if c == '\\' {
			p.i++
			continue
		}
		if c == '[' {
			class = true
		} else if c == ']' {
			class = false
		} else if c == '/' && !class {
			break
		}
	}
	pat := strings.ReplaceAll(p.src[start:p.i], `\/`, "/")
	p.i++
	return p.makeRegex(pat, p.ident(), at)
}

func (p *dexShParser) makeRegex(pat, flags string, at int) primitive.Regex {
	opts := ""
	for _, f := range "imsux" { // BSON wants the options in alphabetical order
		if strings.ContainsRune(flags, f) {
			opts += string(f)
		}
	}
	if bad := strings.Trim(flags, "imsuxgy"); bad != "" { // g and y mean nothing to a match on the server
		panic(p.fail(at, "a regular expression has no option %s", bad))
	}
	return primitive.Regex{Pattern: pat, Options: opts}
}

func (p *dexShParser) object() any {
	open := p.i
	p.i++
	out := bson.D{}
	for {
		p.space()
		if p.peek() == '}' {
			p.i++
			v, err := dexShExtended(out)
			if err != nil {
				panic(p.fail(open, "%s", err.Error()))
			}
			return v
		}
		at := p.i
		var key string
		switch c := p.peek(); {
		case p.i >= len(p.src):
			panic(p.fail(open, "this { is not closed"))
		case c == '"' || c == '\'':
			key = p.str()
		case c >= '0' && c <= '9':
			for p.peek() >= '0' && p.peek() <= '9' {
				p.i++
			}
			key = p.src[at:p.i]
		default:
			if strings.HasPrefix(p.src[p.i:], "...") {
				panic(p.fail(at, dexShOnly))
			}
			if key = p.ident(); key == "" {
				panic(p.fail(at, "a field name is expected before %s", p.near()))
			}
		}
		p.space()
		if p.peek() == '.' {
			panic(p.fail(at, `a field with a dot in it needs quotes: "%s.…"`, key))
		}
		if p.peek() != ':' {
			if p.i >= len(p.src) {
				panic(p.fail(open, "this { is not closed"))
			}
			panic(p.fail(p.i, "a : is expected after %s", key))
		}
		p.i++
		out = append(out, bson.E{Key: key, Value: p.expr()})
		p.space()
		switch p.peek() {
		case ',':
			p.i++
		case '}':
		case 0:
			panic(p.fail(open, "this { is not closed"))
		default:
			panic(p.fail(p.i, "a comma or } is expected before %s", p.near()))
		}
	}
}

// dexShExtKeys are Extended JSON's type markers. mongosh does not read them, but the builder and
// the documents the grid shows are written that way, so {"$oid": "…"} means an ObjectId here too.
var dexShExtKeys = map[string]bool{"$oid": true, "$date": true, "$numberLong": true, "$numberInt": true,
	"$numberDouble": true, "$numberDecimal": true, "$binary": true, "$uuid": true, "$timestamp": true,
	"$regularExpression": true, "$minKey": true, "$maxKey": true, "$undefined": true, "$symbol": true, "$code": true}

func dexShExtended(d bson.D) (any, error) {
	if code := len(d) == 2 && d[0].Key == "$code" && d[1].Key == "$scope"; !code && (len(d) != 1 || !dexShExtKeys[d[0].Key]) {
		return d, nil
	}
	js, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: dexShBSON(d)}}, false, false)
	if err != nil {
		return nil, err
	}
	var out bson.D
	if err := bson.UnmarshalExtJSON(js, false, &out); err != nil {
		return nil, fmt.Errorf("%s is not written as Extended JSON writes it", d[0].Key)
	}
	return out[0].Value, nil
}

// word is a name where a value belongs: a constant or a constructor.
func (p *dexShParser) word(name string, at int) any {
	switch name {
	case "true":
		return true
	case "false":
		return false
	case "null", "undefined":
		return nil
	case "Infinity":
		return dexShNum(math.Inf(1))
	case "NaN":
		return dexShNum(math.NaN())
	case "new":
		p.space()
		at = p.i
		name = p.ident()
	case "function", "async", "var", "let", "const":
		panic(p.fail(at, dexShOnly))
	}
	p.space()
	for p.peek() == '.' { // Date.now(), NumberLong.MaxValue is not read
		p.i++
		name += "." + p.ident()
		p.space()
	}
	var args []any
	if p.peek() == '(' {
		args = p.args()
	} else if name != "MinKey" && name != "MaxKey" {
		if strings.HasPrefix(p.src[p.i:], "=>") {
			panic(p.fail(at, dexShOnly))
		}
		panic(p.fail(at, "%s is not a value: text needs quotes", name))
	}
	v, err := dexShConstruct(name, args)
	if err != nil {
		panic(p.fail(at, "%s", err.Error()))
	}
	return v
}

func dexShConstruct(name string, args []any) (any, error) {
	arg := func(i int) string {
		if i >= len(args) {
			return ""
		}
		switch x := args[i].(type) {
		case string:
			return x
		case float64:
			return strconv.FormatFloat(x, 'f', -1, 64)
		case int32, int64:
			return fmt.Sprint(x)
		}
		return fmt.Sprint(args[i])
	}
	integer := func(i, bits int) (int64, error) {
		if i >= len(args) {
			return 0, nil
		}
		n, err := strconv.ParseInt(arg(i), 10, bits)
		if err != nil {
			return 0, fmt.Errorf("%s needs a whole number that fits", name)
		}
		return n, nil
	}
	switch name {
	case "ObjectId", "ObjectID":
		if len(args) == 0 {
			return primitive.NewObjectID(), nil
		}
		id, err := primitive.ObjectIDFromHex(arg(0))
		if err != nil {
			return nil, fmt.Errorf("ObjectId needs 24 hexadecimal characters")
		}
		return id, nil
	case "ISODate", "Date":
		return dexShDate(name, args)
	case "Date.now":
		return dexShNum(time.Now().UnixMilli()), nil
	case "NumberLong", "Long", "Long.fromString", "Long.fromNumber":
		return integer(0, 64)
	case "NumberInt", "Int32":
		n, err := integer(0, 32)
		return int32(n), err
	case "Double", "Number", "NumberDouble":
		f, err := strconv.ParseFloat(arg(0), 64)
		if err != nil {
			return nil, fmt.Errorf("%s needs a number", name)
		}
		if name == "Number" {
			return dexShNum(f), nil
		}
		return f, nil
	case "NumberDecimal", "Decimal128", "Decimal128.fromString":
		d, err := primitive.ParseDecimal128(arg(0))
		if err != nil {
			return nil, fmt.Errorf("%s needs a number", name)
		}
		return d, nil
	case "Timestamp":
		if len(args) == 1 {
			if d, ok := args[0].(bson.D); ok { // Timestamp({t: 1, i: 2})
				var t, i uint32
				for _, e := range d {
					n, _ := dexMongoNumber(e.Value)
					if e.Key == "t" {
						t = uint32(n)
					} else if e.Key == "i" {
						i = uint32(n)
					}
				}
				return primitive.Timestamp{T: t, I: i}, nil
			}
		}
		t, err := integer(0, 64)
		if err != nil {
			return nil, err
		}
		i, err := integer(1, 64)
		return primitive.Timestamp{T: uint32(t), I: uint32(i)}, err
	case "UUID":
		b, err := hex.DecodeString(strings.ReplaceAll(arg(0), "-", ""))
		if err != nil || len(b) != 16 {
			return nil, fmt.Errorf("UUID needs 32 hexadecimal characters")
		}
		return primitive.Binary{Subtype: 4, Data: b}, nil
	case "BinData", "Binary.createFromBase64", "HexData":
		sub, err := integer(0, 16)
		if err != nil {
			return nil, err
		}
		var b []byte
		switch name {
		case "HexData":
			b, err = hex.DecodeString(arg(1))
		case "BinData":
			b, err = base64.StdEncoding.DecodeString(arg(1))
		default:
			b, err = base64.StdEncoding.DecodeString(arg(0))
		}
		if err != nil {
			return nil, fmt.Errorf("%s: the data cannot be read", name)
		}
		return primitive.Binary{Subtype: byte(sub), Data: b}, nil
	case "RegExp":
		return (&dexShParser{}).makeRegexArgs(arg(0), arg(1))
	case "MinKey":
		return primitive.MinKey{}, nil
	case "MaxKey":
		return primitive.MaxKey{}, nil
	}
	return nil, fmt.Errorf("%s is not known here: a script needs mongosh", name)
}

func (p *dexShParser) makeRegexArgs(pat, flags string) (v any, err error) {
	defer func() {
		if e, ok := recover().(*dexShErr); ok {
			err = e
		}
	}()
	return p.makeRegex(pat, flags, 0), nil
}

func dexShDate(name string, args []any) (any, error) {
	if len(args) == 0 {
		return primitive.NewDateTimeFromTime(time.Now()), nil
	}
	if s, ok := args[0].(string); ok {
		for _, f := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02T15:04", "2006-01-02T15:04Z07:00",
			"2006-01-02 15:04:05.999999999", "2006-01-02 15:04", "2006-01-02", "2006-01", "2006", "20060102"} {
			if t, err := time.Parse(f, s); err == nil {
				return primitive.NewDateTimeFromTime(t), nil
			}
		}
		return nil, fmt.Errorf("%s cannot read %q as a date: write 2026-01-31 or 2026-01-31T10:00:00Z", name, s)
	}
	if d, ok := args[0].(primitive.DateTime); ok {
		return d, nil
	}
	parts := []int{1970, 0, 1, 0, 0, 0, 0}
	for i, a := range args {
		n, ok := dexMongoNumber(a)
		if !ok || i >= len(parts) {
			return nil, fmt.Errorf("%s needs a date in quotes, or milliseconds", name)
		}
		if len(args) == 1 {
			return primitive.DateTime(n), nil
		}
		parts[i] = int(n)
	}
	// JavaScript counts months from 0. The shell would use its own time zone; here it is UTC.
	return primitive.NewDateTimeFromTime(time.Date(parts[0], time.Month(parts[1]+1), parts[2], parts[3], parts[4], parts[5], parts[6]*1e6, time.UTC)), nil
}

// dexShBSON gives typed numbers the type mongosh does: a whole number that fits 32 bits is an
// int, any other number a double.
func dexShBSON(v any) any {
	switch x := v.(type) {
	case dexShNum:
		f := float64(x)
		if f == math.Trunc(f) && math.Abs(f) <= math.MaxInt32 && !(f == 0 && math.Signbit(f)) {
			return int32(f)
		}
		return f
	case bson.D:
		for i := range x {
			x[i].Value = dexShBSON(x[i].Value)
		}
		return x
	case bson.A:
		for i := range x {
			x[i] = dexShBSON(x[i])
		}
		return x
	}
	return v
}

// dexTextPos is a byte offset as the editor counts it: UTF-16 units, from 1.
func dexTextPos(src string, at int) int {
	return len(utf16.Encode([]rune(src[:max(0, min(at, len(src)))]))) + 1
}
