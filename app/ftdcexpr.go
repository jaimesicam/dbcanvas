package main

// Expressions over a capture's metrics: what a chart draws.
//
//	"serverStatus.connections.current"                      a metric, as it stood
//	rate("serverStatus.opcounters.query")                   a counter's change per second
//	rate("…latency") / rate("…ops") / 1000                  arithmetic, bucket by bucket
//	peak("…"), min("…"), max("…")                           the extremes inside each bucket
//	lag(1)                                                  seconds member 1 is behind the furthest member
//
// Metric names are quoted because they hold spaces, dots, colons and brackets. A bucket
// with no data is null in the result, never zero.

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// fsNums is a series for JSON: NaN and infinities become null.
type fsNums []float64

func (v fsNums) MarshalJSON() ([]byte, error) {
	b := make([]byte, 0, len(v)*8+2)
	b = append(b, '[')
	for i, x := range v {
		if i > 0 {
			b = append(b, ',')
		}
		if math.IsNaN(x) || math.IsInf(x, 0) {
			b = append(b, "null"...)
			continue
		}
		if x == math.Trunc(x) && math.Abs(x) < 1e15 {
			b = strconv.AppendInt(b, int64(x), 10)
		} else {
			b = strconv.AppendFloat(b, x, 'g', 6, 64)
		}
	}
	return append(b, ']'), nil
}

type fxNode struct {
	op   byte // 'n' number, 'm' metric, 'f' function, '+', '-', '*', '/', 'u' unary minus
	num  float64
	name string
	fn   string
	args []*fxNode
}

type fxParser struct {
	s   string
	pos int
}

func fxParse(s string) (*fxNode, error) {
	p := &fxParser{s: s}
	n, err := p.expr()
	if err != nil {
		return nil, err
	}
	p.ws()
	if p.pos < len(p.s) {
		return nil, fmt.Errorf("unexpected %q at %d", p.s[p.pos:], p.pos)
	}
	return n, nil
}

func (p *fxParser) ws() {
	for p.pos < len(p.s) && (p.s[p.pos] == ' ' || p.s[p.pos] == '\t' || p.s[p.pos] == '\n') {
		p.pos++
	}
}

func (p *fxParser) expr() (*fxNode, error) {
	l, err := p.term()
	if err != nil {
		return nil, err
	}
	for {
		p.ws()
		if p.pos >= len(p.s) || (p.s[p.pos] != '+' && p.s[p.pos] != '-') {
			return l, nil
		}
		op := p.s[p.pos]
		p.pos++
		r, err := p.term()
		if err != nil {
			return nil, err
		}
		l = &fxNode{op: op, args: []*fxNode{l, r}}
	}
}

func (p *fxParser) term() (*fxNode, error) {
	l, err := p.factor()
	if err != nil {
		return nil, err
	}
	for {
		p.ws()
		if p.pos >= len(p.s) || (p.s[p.pos] != '*' && p.s[p.pos] != '/') {
			return l, nil
		}
		op := p.s[p.pos]
		p.pos++
		r, err := p.factor()
		if err != nil {
			return nil, err
		}
		l = &fxNode{op: op, args: []*fxNode{l, r}}
	}
}

func (p *fxParser) factor() (*fxNode, error) {
	p.ws()
	if p.pos >= len(p.s) {
		return nil, fmt.Errorf("expression ends early")
	}
	c := p.s[p.pos]
	switch {
	case c == '(':
		p.pos++
		n, err := p.expr()
		if err != nil {
			return nil, err
		}
		p.ws()
		if p.pos >= len(p.s) || p.s[p.pos] != ')' {
			return nil, fmt.Errorf("missing )")
		}
		p.pos++
		return n, nil
	case c == '-':
		p.pos++
		n, err := p.factor()
		if err != nil {
			return nil, err
		}
		return &fxNode{op: 'u', args: []*fxNode{n}}, nil
	case c == '"':
		end := p.pos + 1
		for end < len(p.s) && p.s[end] != '"' {
			if p.s[end] == '\\' {
				end++
			}
			end++
		}
		if end >= len(p.s) {
			return nil, fmt.Errorf("unterminated metric name")
		}
		name, err := strconv.Unquote(p.s[p.pos : end+1])
		if err != nil {
			return nil, fmt.Errorf("bad metric name: %v", err)
		}
		p.pos = end + 1
		return &fxNode{op: 'm', name: name}, nil
	case (c >= '0' && c <= '9') || c == '.':
		end := p.pos
		for end < len(p.s) && ((p.s[end] >= '0' && p.s[end] <= '9') || p.s[end] == '.' || p.s[end] == 'e') {
			end++
		}
		f, err := strconv.ParseFloat(p.s[p.pos:end], 64)
		if err != nil {
			return nil, fmt.Errorf("bad number %q", p.s[p.pos:end])
		}
		p.pos = end
		return &fxNode{op: 'n', num: f}, nil
	case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
		end := p.pos
		for end < len(p.s) && ((p.s[end] >= 'a' && p.s[end] <= 'z') || (p.s[end] >= 'A' && p.s[end] <= 'Z')) {
			end++
		}
		fn := strings.ToLower(p.s[p.pos:end])
		p.pos = end
		p.ws()
		if p.pos >= len(p.s) || p.s[p.pos] != '(' {
			return nil, fmt.Errorf("%s needs ( … ); a metric name goes in double quotes", fn)
		}
		p.pos++
		n := &fxNode{op: 'f', fn: fn}
		for {
			p.ws()
			if p.pos < len(p.s) && p.s[p.pos] == ')' {
				p.pos++
				break
			}
			a, err := p.expr()
			if err != nil {
				return nil, err
			}
			n.args = append(n.args, a)
			p.ws()
			if p.pos < len(p.s) && p.s[p.pos] == ',' {
				p.pos++
			}
		}
		switch fn {
		case "rate", "peak", "min", "max", "avg", "last":
			if len(n.args) != 1 || n.args[0].op != 'm' {
				return nil, fmt.Errorf("%s takes one metric name in double quotes", fn)
			}
		case "lag":
			if len(n.args) != 1 || n.args[0].op != 'n' {
				return nil, fmt.Errorf("lag takes a member number")
			}
		case "pctl":
			if len(n.args) != 2 || n.args[0].op != 'm' || n.args[1].op != 'n' {
				return nil, fmt.Errorf(`pctl takes a class and a percentile: pctl("reads", 99)`)
			}
		case "gap":
			if len(n.args) != 0 {
				return nil, fmt.Errorf("gap takes nothing: gap()")
			}
		case "sum":
		default:
			return nil, fmt.Errorf("unknown function %s (rate, peak, min, max, avg, sum, lag, pctl, gap)", fn)
		}
		return n, nil
	}
	return nil, fmt.Errorf("unexpected %q at %d", string(c), p.pos)
}

// metrics lists every metric an expression reads.
func (n *fxNode) metrics(c *fsCapture, out map[string]bool) {
	switch n.op {
	case 'm':
		out[n.name] = true
	case 'f':
		if n.fn == "pctl" {
			for _, name := range fxHistNames(c, n.args[0].name) {
				out[name] = true
			}
			return
		}
		if n.fn == "lag" {
			for _, m := range c.anatomy().Members {
				out["replSetGetStatus.members."+strconv.Itoa(m.Idx)+".optimeDate"] = true
				out["replSetGetStatus.members."+strconv.Itoa(m.Idx)+".state"] = true
			}
			return
		}
		fallthrough
	default:
		for _, a := range n.args {
			a.metrics(c, out)
		}
	}
}

func fxNaN(n int) []float64 {
	v := make([]float64, n)
	for i := range v {
		v[i] = math.NaN()
	}
	return v
}

func (n *fxNode) eval(c *fsCapture, cols map[string]*fsBuckets, size int, stepOf float64) []float64 {
	col := func(name string) *fsBuckets { return cols[name] }
	switch n.op {
	case 'n':
		v := make([]float64, size)
		for i := range v {
			v[i] = n.num
		}
		return v
	case 'm':
		if b := col(n.name); b != nil {
			return b.Avg
		}
		return fxNaN(size)
	case 'u':
		a := n.args[0].eval(c, cols, size, stepOf)
		out := make([]float64, size)
		for i := range out {
			out[i] = -a[i]
		}
		return out
	case '+', '-', '*', '/':
		a, b := n.args[0].eval(c, cols, size, stepOf), n.args[1].eval(c, cols, size, stepOf)
		out := make([]float64, size)
		for i := range out {
			switch n.op {
			case '+':
				out[i] = a[i] + b[i]
			case '-':
				out[i] = a[i] - b[i]
			case '*':
				out[i] = a[i] * b[i]
			case '/':
				if b[i] == 0 {
					out[i] = math.NaN()
				} else {
					out[i] = a[i] / b[i]
				}
			}
		}
		return out
	case 'f':
		switch n.fn {
		case "sum":
			out := fxNaN(size)
			for _, a := range n.args {
				for i, x := range a.eval(c, cols, size, stepOf) {
					if math.IsNaN(x) {
						continue
					}
					if math.IsNaN(out[i]) {
						out[i] = 0
					}
					out[i] += x
				}
			}
			return out
		case "pctl":
			return fxPctl(c, cols, n.args[0].name, n.args[1].num, size)
		case "lag":
			idx := int(n.args[0].num)
			out := fxNaN(size)
			mine := col("replSetGetStatus.members." + strconv.Itoa(idx) + ".optimeDate")
			st := col("replSetGetStatus.members." + strconv.Itoa(idx) + ".state")
			if mine == nil {
				return out
			}
			head := fxNaN(size)
			for i := range head {
				for _, m := range c.anatomy().Members {
					if b := col("replSetGetStatus.members." + strconv.Itoa(m.Idx) + ".optimeDate"); b != nil {
						if v := b.Max[i]; !math.IsNaN(v) && (math.IsNaN(head[i]) || v > head[i]) {
							head[i] = v
						}
					}
				}
			}
			out = fgLag(head, mine.Max, stepOf)
			for i := range out {
				if st != nil && st.Max[i] != 1 && st.Max[i] != 2 {
					out[i] = math.NaN()
				}
			}
			return out
		}
		b := col(n.args[0].name)
		if b == nil {
			return fxNaN(size)
		}
		switch n.fn {
		case "rate":
			if b.Rate != nil {
				return b.Rate
			}
			// A gauge asked for as a rate: difference of bucket maxima, falls ignored, per
			// second (a bucket is stepOf seconds wide).
			out := fxNaN(size)
			prev := math.NaN()
			var prevI int
			for i, v := range b.Max {
				if !math.IsNaN(v) {
					if !math.IsNaN(prev) && v >= prev && i > prevI && stepOf > 0 {
						out[i] = (v - prev) / (float64(i-prevI) * stepOf)
					}
					prev, prevI = v, i
				}
			}
			return out
		case "peak":
			if b.Peak != nil {
				return b.Peak
			}
			return b.Max
		case "min":
			return b.Min
		case "max":
			return b.Max
		default:
			return b.Avg
		}
	}
	return fxNaN(size)
}

// fxSeries is one evaluated expression.
type fxSeries struct {
	Label string `json:"label"`
	Expr  string `json:"expr"`
	Unit  string `json:"unit,omitempty"`
	V     fsNums `json:"v"`
	// Lo and Hi are the lowest and highest sample in each bucket, for a plain metric.
	Lo    fsNums `json:"lo,omitempty"`
	Hi    fsNums `json:"hi,omitempty"`
	Class string `json:"class,omitempty"`
	Err   string `json:"err,omitempty"`
}

type fxRequest struct {
	Label string `json:"label"`
	Expr  string `json:"expr"`
	Unit  string `json:"unit"`
	// Alt are other spellings of the same thing, for servers that name it differently;
	// the first whose metrics this capture carries is used.
	Alt []string `json:"alt,omitempty"`
}

type fxResult struct {
	T      []float64  `json:"t"`
	From   float64    `json:"from"`
	To     float64    `json:"to"`
	Step   float64    `json:"step"`
	Res    string     `json:"res"`
	Series []fxSeries `json:"series"`
}

// series evaluates expressions over a window at n buckets.
// fxGap is the seconds between one sample and the next: the collector's own interval
// where it ran, nothing where there are no samples, and the length of the silence at the
// moment the samples resume.
func fxGap(c *fsCapture, from, step float64, n int) []float64 {
	a := c.anatomy()
	out := make([]float64, n)
	for i := range out {
		t0, t1 := from+float64(i)*step, from+float64(i+1)*step
		out[i] = a.Interval
		if t1 <= a.From || t0 >= a.To {
			out[i] = math.NaN()
		}
	}
	for _, g := range a.Gaps {
		for i := range out {
			t0, t1 := from+float64(i)*step, from+float64(i+1)*step
			switch {
			case g[1] >= t0 && g[1] < t1:
				out[i] = g[1] - g[0]
			case t0 >= g[0] && t1 <= g[1]:
				out[i] = math.NaN()
			}
		}
	}
	return out
}

func (c *fsCapture) series(reqs []fxRequest, from, to float64, n int) (*fxResult, error) {
	cf, ct := c.window()
	if from <= 0 {
		from = cf
	}
	if to <= 0 || to <= from {
		to = ct
	}
	if n < 2 {
		n = 2
	}
	if n > 4000 {
		n = 4000
	}
	// Never finer than the samples themselves.
	if iv := c.anatomy().Interval; iv > 0 && (to-from)/float64(n) < iv {
		n = int(math.Max(2, math.Ceil((to-from)/iv)))
	}
	nodes := make([]*fxNode, len(reqs))
	out := &fxResult{From: from, To: to, Step: (to - from) / float64(n), Series: make([]fxSeries, len(reqs))}
	want := map[string]bool{}
	for i, rq := range reqs {
		out.Series[i] = fxSeries{Label: rq.Label, Expr: rq.Expr, Unit: rq.Unit}
		var node *fxNode
		var perr error
		for k, src := range append([]string{rq.Expr}, rq.Alt...) {
			cand, err := fxParse(src)
			if err != nil {
				if k == 0 {
					perr = err
				}
				continue
			}
			if node == nil {
				node = cand
				out.Series[i].Expr = src
			}
			need := map[string]bool{}
			cand.metrics(c, need)
			all := len(need) > 0
			for m := range need {
				all = all && c.has(m)
			}
			if all {
				node = cand
				out.Series[i].Expr = src
				break
			}
		}
		if node == nil {
			if perr == nil {
				perr = fmt.Errorf("not an expression")
			}
			out.Series[i].Err = perr.Error()
			continue
		}
		nodes[i] = node
		node.metrics(c, want)
	}
	var names []string
	for k := range want {
		if c.has(k) {
			names = append(names, k)
		}
	}
	ts, bk, err := c.buckets(names, from, to, n)
	if err != nil {
		return nil, err
	}
	out.T = ts
	cols := map[string]*fsBuckets{}
	for i := range bk {
		if bk[i].Avg != nil {
			cols[bk[i].Name] = &bk[i]
			out.Res = bk[i].Res
		}
	}
	for i, node := range nodes {
		if node == nil {
			continue
		}
		s := &out.Series[i]
		if node.op == 'f' && node.fn == "gap" {
			s.V = fxGap(c, from, out.Step, n)
			if len(out.T) != n {
				out.T = make([]float64, n)
				for k := range out.T {
					out.T[k] = from + (float64(k)+0.5)*out.Step
				}
			}
			if s.Unit == "" {
				s.Unit = "s"
			}
			continue
		}
		s.V = node.eval(c, cols, n, out.Step)
		if node.op == 'm' {
			if b := cols[node.name]; b != nil {
				s.Class = b.Class
				s.Lo, s.Hi = b.Min, b.Max
				if s.Unit == "" {
					s.Unit = fsUnit(node.name)
				}
			} else {
				s.Err = "this capture has no metric of that name"
			}
		}
		if node.op != 'm' {
			need := map[string]bool{}
			node.metrics(c, need)
			missing := ""
			for m := range need {
				if !c.has(m) {
					missing = m
				}
			}
			if missing != "" && node.op == 'f' && node.fn != "sum" && node.fn != "lag" && node.fn != "pctl" {
				s.Err = "this capture has no metric " + missing
			}
		}
		if node.op == 'f' && node.fn == "pctl" && s.Unit == "" {
			s.Unit = "µs"
		}
		if node.op == 'f' && s.Unit == "" && (node.fn == "rate" || node.fn == "peak") {
			if u := fsUnit(node.args[0].name); u != "" {
				s.Unit = u + "/s"
			} else {
				s.Unit = "/s"
			}
		}
	}
	return out, nil
}

// fsUnit guesses a metric's unit from its name. MongoDB is consistent enough about
// suffixes that this is right far more often than it is wrong, and it is only a label.
func fsUnit(name string) string {
	l := strings.ToLower(name)
	switch {
	case strings.Contains(l, "micros") || strings.Contains(l, "usecs") || strings.HasSuffix(l, "_us") || strings.HasSuffix(l, ".latency"):
		return "µs"
	case strings.Contains(l, "millis") || strings.Contains(l, "msecs") || strings.HasSuffix(l, "_ms") || strings.HasSuffix(l, "pingms"):
		return "ms"
	case strings.HasSuffix(l, "_kb"):
		return "KiB"
	case strings.Contains(l, "bytes") || strings.HasSuffix(l, "size") || strings.Contains(l, "sizebytes") || strings.HasSuffix(l, ".mem.resident") && false:
		return "bytes"
	case strings.HasSuffix(l, "mem.resident") || strings.HasSuffix(l, "mem.virtual"):
		return "MiB"
	case strings.Contains(l, "seconds") || strings.HasSuffix(l, ".uptime"):
		return "s"
	}
	return ""
}

// fxHistNames lists the metrics of one latency histogram: reads, writes, commands or
// transactions.
func fxHistNames(c *fsCapture, class string) []string {
	prefix := "serverStatus.opLatencies." + class + ".histogram."
	var out []string
	for i := range c.Metrics {
		if strings.HasPrefix(c.Metrics[i].Name, prefix) {
			out = append(out, c.Metrics[i].Name)
		}
	}
	return out
}

// fxPctl is a latency percentile per bucket, in microseconds, from the server's own
// histogram. The histogram is a list of (lower bound, count so far) that gains an entry
// the first time a bound is used, so entries are matched by their bound and never by
// their position. The answer is the upper edge of the bound the percentile falls in: the
// server's buckets double, so it is right to within a factor of two and says so by being
// a round number.
func fxPctl(c *fsCapture, cols map[string]*fsBuckets, class string, q float64, size int) []float64 {
	out := fxNaN(size)
	prefix := "serverStatus.opLatencies." + class + ".histogram."
	type slot struct{ micros, count *fsBuckets }
	var slots []slot
	for i := 0; i < 64; i++ {
		m, k := cols[prefix+strconv.Itoa(i)+".micros"], cols[prefix+strconv.Itoa(i)+".count"]
		if m == nil || k == nil {
			if i > 0 {
				break
			}
			continue
		}
		slots = append(slots, slot{m, k})
	}
	if len(slots) == 0 || q <= 0 || q > 100 {
		return out
	}
	prev := map[float64]float64{}
	have := false
	for b := 0; b < size; b++ {
		cur := map[float64]float64{}
		for _, s := range slots {
			if bound, n := s.micros.Max[b], s.count.Max[b]; !math.IsNaN(bound) && !math.IsNaN(n) {
				cur[bound] = n
			}
		}
		if len(cur) == 0 {
			continue
		}
		if have {
			bounds := make([]float64, 0, len(cur))
			total := 0.0
			for bound, n := range cur {
				bounds = append(bounds, bound)
				if d := n - prev[bound]; d > 0 {
					total += d
				}
			}
			sort.Float64s(bounds)
			if total >= 1 {
				need := total * q / 100
				run := 0.0
				for i, bound := range bounds {
					if d := cur[bound] - prev[bound]; d > 0 {
						run += d
					}
					if run >= need {
						upper := bound * 2
						if i+1 < len(bounds) {
							upper = bounds[i+1]
						}
						if bound == 0 && upper == 0 {
							upper = 1
						}
						out[b] = upper
						break
					}
				}
			}
		}
		prev, have = cur, true
	}
	return out
}
