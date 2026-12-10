package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// datagen_scn_expr.go — the small expression language of a YAML-only scenario's columns,
// evaluated in Go (never sent as SQL). Values are numbers, durations, times, strings and
// NULL; NULL in an operation gives NULL.
//
//	loaned_at + 21d                      a time plus a duration (s, m, h, d, w, y)
//	loaned_at + normal(14d, 6d)          a duration drawn from a normal distribution
//	price * quantity                     arithmetic on numbers
//	oneof('red', 'green', 'blue')        one of the arguments
//	uniform(1, 10), round(x, 2), min(a, b), max(a, b), now()
//	members.joined_at                    a column of the parent row a reference points to

type scnExpr interface {
	eval(get func(string) any, g *scnGen) (any, error)
	names() []string
}

type exprNum float64
type exprDur time.Duration
type exprStr string
type exprName string
type exprNeg struct{ x scnExpr }
type exprBin struct {
	op   byte
	a, b scnExpr
}
type exprCall struct {
	fn   string
	args []scnExpr
}

func (e exprNum) eval(func(string) any, *scnGen) (any, error) { return float64(e), nil }
func (e exprNum) names() []string                             { return nil }
func (e exprDur) eval(func(string) any, *scnGen) (any, error) { return time.Duration(e), nil }
func (e exprDur) names() []string                             { return nil }
func (e exprStr) eval(func(string) any, *scnGen) (any, error) { return string(e), nil }
func (e exprStr) names() []string                             { return nil }
func (e exprName) eval(get func(string) any, _ *scnGen) (any, error) {
	switch x := get(string(e)).(type) {
	case int64:
		return float64(x), nil
	case int:
		return float64(x), nil
	case cents:
		return float64(x) / 100, nil
	case scnDec1:
		return float64(x) / 10, nil
	case scnDec4:
		return float64(x) / 10000, nil
	default:
		return x, nil
	}
}
func (e exprName) names() []string { return []string{string(e)} }
func (e exprNeg) eval(get func(string) any, g *scnGen) (any, error) {
	v, err := e.x.eval(get, g)
	switch x := v.(type) {
	case float64:
		return -x, err
	case time.Duration:
		return -x, err
	case nil:
		return nil, err
	}
	return nil, fmt.Errorf("cannot negate %s", exprKind(v))
}
func (e exprNeg) names() []string { return e.x.names() }
func (e exprBin) names() []string { return append(e.a.names(), e.b.names()...) }
func (e exprCall) names() []string {
	var out []string
	for _, a := range e.args {
		out = append(out, a.names()...)
	}
	return out
}

func exprKind(v any) string {
	switch v.(type) {
	case float64:
		return "a number"
	case time.Duration:
		return "a duration"
	case time.Time:
		return "a time"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	}
	return fmt.Sprintf("%T", v)
}

func (e exprBin) eval(get func(string) any, g *scnGen) (any, error) {
	a, err := e.a.eval(get, g)
	if err != nil {
		return nil, err
	}
	b, err := e.b.eval(get, g)
	if err != nil {
		return nil, err
	}
	if a == nil || b == nil {
		return nil, nil
	}
	bad := fmt.Errorf("cannot %c %s and %s", e.op, exprKind(a), exprKind(b))
	switch x := a.(type) {
	case float64:
		switch y := b.(type) {
		case float64:
			switch e.op {
			case '+':
				return x + y, nil
			case '-':
				return x - y, nil
			case '*':
				return x * y, nil
			case '/':
				if y == 0 {
					return nil, fmt.Errorf("division by zero")
				}
				return x / y, nil
			}
		case time.Duration:
			if e.op == '*' {
				return time.Duration(x * float64(y)), nil
			}
		}
	case time.Duration:
		switch y := b.(type) {
		case time.Duration:
			switch e.op {
			case '+':
				return x + y, nil
			case '-':
				return x - y, nil
			case '/':
				if y == 0 {
					return nil, fmt.Errorf("division by zero")
				}
				return float64(x) / float64(y), nil
			}
		case float64:
			switch e.op {
			case '*':
				return time.Duration(float64(x) * y), nil
			case '/':
				if y == 0 {
					return nil, fmt.Errorf("division by zero")
				}
				return time.Duration(float64(x) / y), nil
			}
		case time.Time:
			if e.op == '+' {
				return y.Add(x), nil
			}
		}
	case time.Time:
		switch y := b.(type) {
		case time.Duration:
			switch e.op {
			case '+':
				return x.Add(y), nil
			case '-':
				return x.Add(-y), nil
			}
		case time.Time:
			if e.op == '-' {
				return x.Sub(y), nil
			}
		}
	case string:
		if y, ok := b.(string); ok && e.op == '+' {
			return x + y, nil
		}
	}
	return nil, bad
}

func (e exprCall) eval(get func(string) any, g *scnGen) (any, error) {
	var args []any
	for _, a := range e.args {
		v, err := a.eval(get, g)
		if err != nil {
			return nil, err
		}
		args = append(args, v)
	}
	r := g.r
	switch e.fn {
	case "now":
		return g.asOf, nil
	case "oneof":
		return args[r.Intn(len(args))], nil
	case "normal", "uniform":
		switch a := args[0].(type) {
		case float64:
			b, ok := args[1].(float64)
			if !ok {
				break
			}
			if e.fn == "normal" {
				return a + b*r.NormFloat64(), nil
			}
			return a + (b-a)*r.Float64(), nil
		case time.Duration:
			b, ok := args[1].(time.Duration)
			if !ok {
				break
			}
			if e.fn == "normal" {
				return a + time.Duration(float64(b)*r.NormFloat64()), nil
			}
			return a + time.Duration(float64(b-a)*r.Float64()), nil
		}
		return nil, fmt.Errorf("%s takes two numbers or two durations", e.fn)
	case "round":
		x, ok := args[0].(float64)
		if !ok {
			return nil, fmt.Errorf("round takes a number")
		}
		p := 1.0
		if len(args) == 2 {
			n, _ := args[1].(float64)
			p = math.Pow(10, n)
		}
		return math.Round(x*p) / p, nil
	case "min", "max":
		var best any
		for _, a := range args {
			if a == nil {
				continue
			}
			if best == nil || exprLess(a, best) == (e.fn == "min") {
				best = a
			}
		}
		return best, nil
	}
	return nil, fmt.Errorf("unknown function %s", e.fn)
}

func exprLess(a, b any) bool {
	switch x := a.(type) {
	case float64:
		y, _ := b.(float64)
		return x < y
	case time.Duration:
		y, _ := b.(time.Duration)
		return x < y
	case time.Time:
		y, _ := b.(time.Time)
		return x.Before(y)
	case string:
		y, _ := b.(string)
		return x < y
	}
	return false
}

var exprArity = map[string][2]int{"now": {0, 0}, "oneof": {1, 64}, "normal": {2, 2}, "uniform": {2, 2}, "round": {1, 2}, "min": {2, 64}, "max": {2, 64}}

// parseScnExpr parses an expression (see the top of the file).
func parseScnExpr(s string) (scnExpr, error) {
	p := &exprParser{s: s}
	e, err := p.sum()
	if err != nil {
		return nil, err
	}
	p.space()
	if p.i < len(p.s) {
		return nil, fmt.Errorf("unexpected %q at %d", p.s[p.i:], p.i+1)
	}
	return e, nil
}

type exprParser struct {
	s string
	i int
}

func (p *exprParser) space() {
	for p.i < len(p.s) && p.s[p.i] == ' ' {
		p.i++
	}
}

func (p *exprParser) sum() (scnExpr, error) {
	a, err := p.product()
	if err != nil {
		return nil, err
	}
	for {
		p.space()
		if p.i >= len(p.s) || p.s[p.i] != '+' && p.s[p.i] != '-' {
			return a, nil
		}
		op := p.s[p.i]
		p.i++
		b, err := p.product()
		if err != nil {
			return nil, err
		}
		a = exprBin{op, a, b}
	}
}

func (p *exprParser) product() (scnExpr, error) {
	a, err := p.unary()
	if err != nil {
		return nil, err
	}
	for {
		p.space()
		if p.i >= len(p.s) || p.s[p.i] != '*' && p.s[p.i] != '/' {
			return a, nil
		}
		op := p.s[p.i]
		p.i++
		b, err := p.unary()
		if err != nil {
			return nil, err
		}
		a = exprBin{op, a, b}
	}
}

func (p *exprParser) unary() (scnExpr, error) {
	p.space()
	if p.i < len(p.s) && p.s[p.i] == '-' {
		p.i++
		x, err := p.unary()
		return exprNeg{x}, err
	}
	return p.atom()
}

func (p *exprParser) atom() (scnExpr, error) {
	p.space()
	if p.i >= len(p.s) {
		return nil, fmt.Errorf("the expression ends too soon")
	}
	c := rune(p.s[p.i])
	switch {
	case c == '(':
		p.i++
		e, err := p.sum()
		if err != nil {
			return nil, err
		}
		p.space()
		if p.i >= len(p.s) || p.s[p.i] != ')' {
			return nil, fmt.Errorf("a ( is not closed")
		}
		p.i++
		return e, nil
	case c == '\'':
		end := strings.IndexByte(p.s[p.i+1:], '\'')
		if end < 0 {
			return nil, fmt.Errorf("a quoted string is not closed")
		}
		v := p.s[p.i+1 : p.i+1+end]
		p.i += end + 2
		return exprStr(v), nil
	case unicode.IsDigit(c) || c == '.':
		j := p.i
		for j < len(p.s) && (unicode.IsDigit(rune(p.s[j])) || p.s[j] == '.') {
			j++
		}
		n, err := strconv.ParseFloat(p.s[p.i:j], 64)
		if err != nil {
			return nil, fmt.Errorf("%q is not a number", p.s[p.i:j])
		}
		k := j
		for k < len(p.s) && unicode.IsLetter(rune(p.s[k])) {
			k++
		}
		p.i = k
		if unit := p.s[j:k]; unit != "" {
			d, ok := scnUnit[unit]
			if !ok {
				return nil, fmt.Errorf("unknown unit %q (s, m, h, d, w or y)", unit)
			}
			return exprDur(time.Duration(n * float64(d))), nil
		}
		return exprNum(n), nil
	case unicode.IsLetter(c) || c == '_':
		j := p.i
		for j < len(p.s) && (unicode.IsLetter(rune(p.s[j])) || unicode.IsDigit(rune(p.s[j])) || p.s[j] == '_' || p.s[j] == '.') {
			j++
		}
		name := p.s[p.i:j]
		p.i = j
		p.space()
		if p.i < len(p.s) && p.s[p.i] == '(' {
			ar, ok := exprArity[name]
			if !ok {
				return nil, fmt.Errorf("unknown function %s (normal, uniform, oneof, round, min, max, now)", name)
			}
			p.i++
			var args []scnExpr
			p.space()
			if p.i < len(p.s) && p.s[p.i] == ')' {
				p.i++
			} else {
				for {
					a, err := p.sum()
					if err != nil {
						return nil, err
					}
					args = append(args, a)
					p.space()
					if p.i < len(p.s) && p.s[p.i] == ',' {
						p.i++
						continue
					}
					if p.i < len(p.s) && p.s[p.i] == ')' {
						p.i++
						break
					}
					return nil, fmt.Errorf("%s( is not closed", name)
				}
			}
			if len(args) < ar[0] || len(args) > ar[1] {
				return nil, fmt.Errorf("%s takes %d to %d arguments", name, ar[0], ar[1])
			}
			return exprCall{name, args}, nil
		}
		return exprName(name), nil
	}
	return nil, fmt.Errorf("unexpected %q at %d", string(c), p.i+1)
}
