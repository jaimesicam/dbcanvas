// The status file as a table.
//
// pt-stalk's "-mysqladmin" member is SHOW GLOBAL STATUS once a second: several hundred
// variables per sample, about 300 KB of padded text each time. This file reads it as a
// stream into a typed table (samples by variables) and keeps all of it: numbers as numbers,
// text by change, a value that never moves once. Each variable has a class from the
// catalogue (statusvars_catalogue.tsv) that says what may be done with it; a variable the
// catalogue does not know is classified from its own samples and listed, never dropped.
package main

import (
	"bufio"
	"bytes"
	_ "embed"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed statusvars_catalogue.tsv
var vsStatusCatalogueTSV string

// vsStatVar is one catalogue entry.
type vsStatVar struct {
	Class string // rate | event | mark | own | level | peak | pos | avg | state | id | fact | time | clock | none
	Note  string // what it is and its use, with what the lab measured
}

// vsStatusCatalogue is the catalogue by variable name, as the server writes it.
var vsStatusCatalogue = sync.OnceValue(func() map[string]vsStatVar {
	out := map[string]vsStatVar{}
	for i, line := range strings.Split(vsStatusCatalogueTSV, "\n") {
		f := strings.SplitN(line, "\t", 3)
		if i == 0 || len(f) < 2 || f[0] == "" {
			continue // the header, a blank line
		}
		v := vsStatVar{Class: f[1]}
		if len(f) == 3 {
			v.Note = f[2]
		}
		out[f[0]] = v
	}
	return out
})

// vsStatusClasses are the classes a catalogue entry may have.
var vsStatusClasses = map[string]bool{
	"rate": true, "event": true, "mark": true, "own": true, "level": true, "peak": true, "pos": true,
	"avg": true, "state": true, "id": true, "fact": true, "time": true, "clock": true, "none": true,
}

// vsStatusForward are the classes that only go up while the server runs and nobody resets
// them. One of these falling between two samples, with no restart and no reset, is not a
// rate of minus something: it is reported (vsStatSurprise).
var vsStatusForward = map[string]bool{"rate": true, "event": true, "mark": true, "own": true, "peak": true, "pos": true}

// vsStatusFalls are forward-only variables for which a fall is part of what they mean, so
// it is neither a surprise nor a rate: a position inside a file starts again when the file
// changes, and a position that reads 0 when there is nothing to point at.
var vsStatusFalls = map[string]struct {
	zero bool   // falls to 0 when there is none (no read view open)
	with string // falls when this variable changes (the file it is a position in)
}{
	"Innodb_oldest_view_low_limit_trx_id": {zero: true},
	"Binlog_snapshot_position":            {with: "Binlog_snapshot_file"},
}

// vsStatusAliases maps a variable's name on older servers to its name in the catalogue.
// Both are kept as written; the alias is used to find a class, and to find a column when
// only the old name is in the file.
var vsStatusAliases = map[string]string{
	"Slave_open_temp_tables":                "Replica_open_temp_tables",
	"Slave_rows_last_search_algorithm_used": "Replica_rows_last_search_algorithm_used",
	"Com_slave_start":                       "Com_replica_start",
	"Com_slave_stop":                        "Com_replica_stop",
	"Com_show_slave_status":                 "Com_show_replica_status",
	"Com_show_slave_hosts":                  "Com_show_replicas",
	"Com_show_master_status":                "Com_show_binary_log_status",
	"Com_change_master":                     "Com_change_replication_source",
}

// vsStatusAliasPrefixes are the renamed families.
var vsStatusAliasPrefixes = [][2]string{
	{"Rpl_semi_sync_master_", "Rpl_semi_sync_source_"},
	{"Rpl_semi_sync_slave_", "Rpl_semi_sync_replica_"},
}

// vsStatusCanonical returns the catalogue's name for a variable, and whether that is
// another name than the one given.
func vsStatusCanonical(name string) (string, bool) {
	if to, ok := vsStatusAliases[name]; ok {
		return to, true
	}
	for _, p := range vsStatusAliasPrefixes {
		if strings.HasPrefix(name, p[0]) {
			return p[1] + name[len(p[0]):], true
		}
	}
	return name, false
}

// vsStatusClassOf is the catalogue's class for a name (through its alias), or "".
func vsStatusClassOf(name string) string {
	cat := vsStatusCatalogue()
	if v, ok := cat[name]; ok {
		return v.Class
	}
	if to, ok := vsStatusCanonical(name); ok {
		return cat[to].Class
	}
	return ""
}

// vsStatusLimit is how much text of one status member is read. A sample is about 300 KB, so
// this is close to an hour at one sample a second; the table it becomes is a few megabytes.
const vsStatusLimit = 1 << 30

// vsStatus is the table: one row per sample, one column per variable.
type vsStatus struct {
	n       int
	t       []int64   // when the sample was taken (the host's clock)
	restart []bool    // Uptime fell between the sample before and this one
	reset   []bool    // the status counters were reset between the sample before and this one
	first   []bool    // the first sample of its file (an iteration)
	gap     []float64 // seconds since the sample before when more than the 1 s asked for
	cols    map[string]*vsStatCol
	names   []string // as first seen in the file

	Files     int   // status members read
	Bytes     int64 // text read
	LongLines int   // lines too long to be a status row, skipped
	// Overlap: samples dropped because two iterations covered the same seconds.
	Overlap int
	// Surprises are forward-only variables that fell with no restart and no reset.
	Surprises []vsStatSurprise

	own *vsOwn // the capture's own load per pair of samples; see Own (statusvars_derive.go)

	// reads: which variables the series and rules asked for, and of which a rate was taken.
	// Kept only while vsStatusTrack is on (the lint of the status-variables spec, S10).
	reads map[string]uint8
}

// vsStatusTrack turns on the record of what is read from a status table (tests only).
var vsStatusTrack bool

const (
	vsReadAny  uint8 = 1 // asked for by name
	vsReadRate uint8 = 2 // differenced into a rate
)

func (s *vsStatus) note(name string, how uint8) {
	if !vsStatusTrack || s == nil {
		return
	}
	if s.reads == nil {
		s.reads = map[string]uint8{}
	}
	s.reads[name] |= how
}

// noteRate records that a rate was taken of a column.
func (s *vsStatus) noteRate(c *vsStatCol) {
	if c != nil {
		s.note(c.Name, vsReadRate)
	}
}

// vsStatCol is one variable over the capture.
type vsStatCol struct {
	Name  string
	Class string
	// Known: the class is the catalogue's. Otherwise it was read from the samples.
	Known bool
	// num holds a number per sample (NaN where the sample has none); nil when the variable
	// never held a number, or when it held the same one in every sample (constant).
	num      []float64
	constant bool
	constV   float64
	nNum     int // samples holding a number
	// text holds the values that are not numbers, as runs of samples.
	text []vsStatRun
}

// vsStatRun is a text value held from sample from to sample to, inclusive.
type vsStatRun struct {
	from, to int
	v        string
}

// vsStatSurprise is a variable that went backwards when its class says it cannot.
type vsStatSurprise struct {
	Var    string  `json:"var"`
	Class  string  `json:"class"`
	T      int64   `json:"t"`
	Sample int     `json:"sample"` // 1-based, the later of the two
	From   float64 `json:"from"`
	To     float64 `json:"to"`
}

// ---- reading ----

// vsStatPart is one status member as read, before the members are put in order.
type vsStatPart struct {
	ts    time.Time
	n     int
	cols  map[string]*vsStatCol
	names []string
	bytes int64
	long  int
}

func vsStatSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\f' || b == '\r' }

func vsStatTrim(b []byte) []byte {
	for len(b) > 0 && vsStatSpace(b[0]) {
		b = b[1:]
	}
	for len(b) > 0 && vsStatSpace(b[len(b)-1]) {
		b = b[:len(b)-1]
	}
	return b
}

// vsStatRow splits "| name | value |" into its two cells. It accepts exactly what the
// pattern ^\|\s*(\w+)\s*\|\s*([^|]*?)\s*\|$ accepts.
func vsStatRow(line []byte) (name, val []byte, ok bool) {
	if len(line) < 3 || line[0] != '|' || line[len(line)-1] != '|' {
		return nil, nil, false
	}
	in := line[1 : len(line)-1]
	k := bytes.IndexByte(in, '|')
	if k < 0 || bytes.IndexByte(in[k+1:], '|') >= 0 {
		return nil, nil, false
	}
	name = vsStatTrim(in[:k])
	if len(name) == 0 {
		return nil, nil, false
	}
	for _, c := range name {
		if !(c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return nil, nil, false
		}
	}
	return name, vsStatTrim(in[k+1:]), true
}

// vsReadStatusPart reads one status member from r, a row at a time. A sample begins at each
// "| Variable_name |" header. What was read before an error is returned with the error.
func vsReadStatusPart(r io.Reader, ts time.Time) (*vsStatPart, error) {
	p := &vsStatPart{ts: ts, cols: map[string]*vsStatCol{}}
	br := bufio.NewReaderSize(r, 1<<20)
	idx := -1
	var rerr error
	for {
		line, err := br.ReadSlice('\n')
		p.bytes += int64(len(line))
		if err == bufio.ErrBufferFull {
			// Longer than any status row: skip to the end of the line.
			p.long++
			for err == bufio.ErrBufferFull {
				line, err = br.ReadSlice('\n')
				p.bytes += int64(len(line))
			}
			if err != nil {
				if err != io.EOF {
					rerr = err
				}
				break
			}
			continue
		}
		if n := len(line); n > 0 && line[n-1] == '\n' {
			line = line[:n-1]
		}
		if n := len(line); n > 0 && line[n-1] == '\r' {
			line = line[:n-1]
		}
		if name, val, ok := vsStatRow(line); ok {
			if string(name) == "Variable_name" {
				idx++
			} else {
				if idx < 0 {
					idx = 0
				}
				p.set(idx, name, val)
			}
		}
		if err != nil {
			if err != io.EOF {
				rerr = err
			}
			break
		}
	}
	p.n = idx + 1
	return p, rerr
}

// dropHead removes the first k samples of the part.
func (p *vsStatPart) dropHead(k int) {
	if k >= p.n {
		k = p.n
	}
	for _, c := range p.cols {
		if len(c.num) > k {
			c.num = c.num[k:]
		} else {
			c.num = nil
		}
		var runs []vsStatRun
		for _, r := range c.text {
			if r.to < k {
				continue
			}
			r.from, r.to = r.from-k, r.to-k
			if r.from < 0 {
				r.from = 0
			}
			runs = append(runs, r)
		}
		c.text = runs
	}
	p.n -= k
}

// set stores one cell. A number goes to the number column; anything else is text. The last
// row of a name in a sample wins.
func (p *vsStatPart) set(i int, name, val []byte) {
	c := p.cols[string(name)]
	if c == nil {
		c = &vsStatCol{Name: string(name)}
		p.cols[c.Name] = c
		p.names = append(p.names, c.Name)
	}
	if v, err := strconv.ParseFloat(string(val), 64); err == nil {
		for len(c.num) <= i {
			c.num = append(c.num, math.NaN())
		}
		c.num[i] = v
		if k := len(c.text) - 1; k >= 0 && c.text[k].to == i {
			if c.text[k].to--; c.text[k].to < c.text[k].from {
				c.text = c.text[:k]
			}
		}
		return
	}
	if i < len(c.num) {
		c.num[i] = math.NaN()
	}
	if k := len(c.text) - 1; k >= 0 {
		last := &c.text[k]
		switch {
		case last.to == i && last.v == string(val):
			return
		case last.to == i: // the same name twice in a sample, with another value
			if last.to--; last.to < last.from {
				c.text = c.text[:k]
			}
		case last.to == i-1 && last.v == string(val):
			last.to = i
			return
		}
	}
	c.text = append(c.text, vsStatRun{from: i, to: i, v: string(val)})
}

// vsBuildStatus puts the members in the order of their file names' stamps, times the
// samples, finds restarts and resets, and gives every variable its class.
func vsBuildStatus(parts []*vsStatPart) *vsStatus {
	s := &vsStatus{cols: map[string]*vsStatCol{}}
	sort.SliceStable(parts, func(i, j int) bool { return parts[i].ts.Before(parts[j].ts) })
	// The Uptime range of the file before, to tell an iteration that overlaps it.
	prevLo, prevHi, havePrev := 0.0, 0.0, false
	for _, p := range parts {
		s.Files++
		s.Bytes += p.bytes
		s.LongLines += p.long
		// pt-stalk starts a collection every --sleep seconds whether or not the one before
		// has ended, so two iterations can cover the same seconds. Those seconds are kept
		// once: the leading samples of this file whose Uptime the file before already has
		// are dropped. (A restart gives an Uptime below the earlier file's first, not
		// inside its range.)
		if up := p.cols["Uptime"]; up != nil && havePrev {
			k := 0
			for k < p.n && k < len(up.num) && up.num[k] == up.num[k] && up.num[k] >= prevLo && up.num[k] <= prevHi {
				k++
			}
			if k > 0 {
				p.dropHead(k)
				s.Overlap += k
			}
		}
		if up := p.cols["Uptime"]; up != nil && p.n > 0 && len(up.num) > 0 && up.num[0] == up.num[0] {
			last := up.num[0]
			for _, v := range up.num {
				if v == v {
					last = v
				}
			}
			prevLo, prevHi, havePrev = up.num[0], last, true
		}
		off := s.n
		for i := 0; i < p.n; i++ {
			s.t = append(s.t, p.ts.Add(time.Duration(i)*time.Second).Unix())
			s.first = append(s.first, i == 0)
		}
		s.n += p.n
		for _, name := range p.names {
			pc := p.cols[name]
			c := s.cols[name]
			if c == nil {
				c = &vsStatCol{Name: name}
				s.cols[name] = c
				s.names = append(s.names, name)
			}
			if len(pc.num) > 0 {
				for len(c.num) < off {
					c.num = append(c.num, math.NaN())
				}
				c.num = append(c.num, pc.num...)
			}
			for _, r := range pc.text {
				if k := len(c.text) - 1; k >= 0 && c.text[k].to == off+r.from-1 && c.text[k].v == r.v {
					c.text[k].to = off + r.to
					continue
				}
				c.text = append(c.text, vsStatRun{from: off + r.from, to: off + r.to, v: r.v})
			}
		}
	}
	s.restart = make([]bool, s.n)
	s.reset = make([]bool, s.n)
	s.gap = make([]float64, s.n)
	for _, c := range s.cols {
		if c.num == nil {
			continue
		}
		for len(c.num) < s.n {
			c.num = append(c.num, math.NaN())
		}
		same := true
		for _, v := range c.num {
			if v == v {
				c.nNum++
			}
			if v != c.num[0] { // also true of a NaN
				same = false
			}
		}
		switch {
		case c.nNum == 0:
			c.num = nil
		case same && s.n > 0:
			c.constant, c.constV, c.num = true, c.num[0], nil
		}
	}
	s.retime()
	s.classify()
	return s
}

// retime places each sample by the server's own Uptime rather than by counting:
// mysqladmin's -i1 is a sleep between requests, so a server that answers late (a stall, a
// lock on the status variables) makes the count drift from the clock, and a restart makes it
// meaningless. Samples of each file are re-timed from that file's first one; a fall in
// Uptime is a restart, and the sample after it is placed Uptime seconds after the last one
// before it (at least — the time the server was down is not in the file).
//
// Uptime_since_flush_status falling while the server did not restart is a reset of the
// status counters (FLUSH STATUS): nothing may be differenced across that pair of samples.
func (s *vsStatus) retime() {
	up, fl := s.cols["Uptime"], s.cols["Uptime_since_flush_status"]
	for i := 1; i < s.n; i++ {
		a, okA := up.at(i - 1)
		b, okB := up.at(i)
		if okA && okB {
			switch {
			case s.first[i]: // a new file (the next iteration) keeps its own clock, from its name
				// Restarted between the two iterations: Uptime fell, to less than the time
				// that has passed since the sample before (the file names' clock).
				s.restart[i] = b < a && b <= float64(s.t[i]-s.t[i-1])+5
			case b < a:
				s.restart[i] = true
				s.t[i] = s.t[i-1] + int64(b) + 1
			case b-a >= 2:
				s.gap[i] = b - a
				s.t[i] = s.t[i-1] + int64(b-a)
			default:
				s.t[i] = s.t[i-1] + int64(math.Max(b-a, 1))
			}
		}
		fa, okFa := fl.at(i - 1)
		fb, okFb := fl.at(i)
		if okFa && okFb && fb < fa && !s.restart[i] {
			s.reset[i] = true
		}
	}
}

// classify gives each variable the catalogue's class, or one read from its samples when the
// catalogue does not have it: text is a state; a number that fell is a level; one that only
// rose is a rate; one that never moved is a fact. It also collects the surprises.
func (s *vsStatus) classify() {
	for _, name := range s.names {
		c := s.cols[name]
		rose, fell := false, false
		if c.num != nil {
			for i := 1; i < s.n; i++ {
				a, b := c.num[i-1], c.num[i]
				if a != a || b != b || s.restart[i] || s.reset[i] || s.t[i] < s.t[i-1] {
					continue
				}
				switch {
				case b > a:
					rose = true
				case b < a:
					fell = true
				}
			}
		}
		if cl := vsStatusClassOf(name); cl != "" {
			c.Class, c.Known = cl, true
		} else {
			switch {
			case len(c.text) > 0:
				c.Class = "state"
			case fell:
				c.Class = "level"
			case rose:
				c.Class = "rate"
			default:
				c.Class = "fact"
			}
		}
		if c.Known && fell && vsStatusForward[c.Class] {
			for i := 1; i < s.n; i++ {
				a, b := c.num[i-1], c.num[i]
				if a != a || b != b || s.restart[i] || s.reset[i] || b >= a || s.t[i] < s.t[i-1] || s.fallExpected(name, i, b) {
					continue
				}
				s.Surprises = append(s.Surprises, vsStatSurprise{Var: name, Class: c.Class, T: s.t[i], Sample: i + 1, From: a, To: b})
			}
		}
	}
	sort.SliceStable(s.Surprises, func(i, j int) bool { return s.Surprises[i].Sample < s.Surprises[j].Sample })
}

// fallExpected says whether the variable falling to b at sample i is one of the falls it
// is known for (vsStatusFalls).
func (s *vsStatus) fallExpected(name string, i int, b float64) bool {
	f, ok := vsStatusFalls[name]
	if !ok {
		return false
	}
	if f.zero && b == 0 {
		return true
	}
	if f.with != "" {
		w := s.cols[f.with]
		x, okX := w.textAt(i - 1)
		y, okY := w.textAt(i)
		return okX && okY && x != y
	}
	return false
}

// ---- asking ----

// N is the number of samples.
func (s *vsStatus) N() int {
	if s == nil {
		return 0
	}
	return s.n
}

// T is when sample i was taken.
func (s *vsStatus) T(i int) int64 { return s.t[i] }

// Restart: the server restarted between sample i-1 and sample i.
func (s *vsStatus) Restart(i int) bool { return s.restart[i] }

// Reset: the status counters were reset between sample i-1 and sample i.
func (s *vsStatus) Reset(i int) bool { return s.reset[i] }

// First: sample i is the first of its file.
func (s *vsStatus) First(i int) bool { return s.first[i] }

// Gap is the seconds between sample i-1 and sample i when the server answered late.
func (s *vsStatus) Gap(i int) float64 { return s.gap[i] }

// Pair says whether a counter may be differenced between sample i-1 and sample i, and the
// seconds between them: not across a restart, a reset, or the wait between iterations.
func (s *vsStatus) Pair(i int) (dt float64, ok bool) {
	if i <= 0 || i >= s.n {
		return 0, false
	}
	dt = float64(s.t[i] - s.t[i-1])
	return dt, dt > 0 && dt <= 5 && !s.restart[i] && !s.reset[i]
}

// Col is the variable's column, by the name given or by the older name it had; nil when the
// file has neither.
func (s *vsStatus) Col(name string) *vsStatCol {
	if s == nil {
		return nil
	}
	if c := s.cols[name]; c != nil {
		s.note(name, vsReadAny)
		return c
	}
	for old, to := range vsStatusAliases {
		if to == name {
			if c := s.cols[old]; c != nil {
				return c
			}
		}
	}
	for _, p := range vsStatusAliasPrefixes {
		if strings.HasPrefix(name, p[1]) {
			if c := s.cols[p[0]+name[len(p[1]):]]; c != nil {
				return c
			}
		}
	}
	return nil
}

// Has says whether the file has the variable.
func (s *vsStatus) Has(name string) bool { return s.Col(name) != nil }

// Names are the variables in the order the server listed them.
func (s *vsStatus) Names() []string {
	if s == nil {
		return nil
	}
	return s.names
}

// at is the number in sample i, and whether the sample has one. Safe on a nil column.
func (c *vsStatCol) at(i int) (float64, bool) {
	if c == nil {
		return 0, false
	}
	if c.constant {
		return c.constV, true
	}
	if c.num == nil || i < 0 || i >= len(c.num) {
		return 0, false
	}
	if v := c.num[i]; v == v {
		return v, true
	}
	return 0, false
}

// val is the number in sample i, or 0 when the sample has none.
func (c *vsStatCol) val(i int) float64 {
	v, _ := c.at(i)
	return v
}

// textAt is the text in sample i, and whether the sample has text for this variable.
func (c *vsStatCol) textAt(i int) (string, bool) {
	if c == nil {
		return "", false
	}
	k := sort.Search(len(c.text), func(k int) bool { return c.text[k].to >= i })
	if k < len(c.text) && c.text[k].from <= i {
		return c.text[k].v, true
	}
	return "", false
}

// Constant: the variable held one number in every sample.
// colMax is the largest value of a numeric column, 0 without one.
func (s *vsStatus) colMax(c *vsStatCol) float64 {
	m := 0.0
	if c == nil {
		return m
	}
	for i := 0; i < s.n; i++ {
		if v, ok := c.at(i); ok && v > m {
			m = v
		}
	}
	return m
}

func (c *vsStatCol) Constant() bool { return c != nil && c.constant }

// IsText: the variable held text in at least one sample.
func (c *vsStatCol) IsText() bool { return c != nil && len(c.text) > 0 }

// Num is the variable's number in sample i, and whether it has one there.
func (s *vsStatus) Num(name string, i int) (float64, bool) { return s.Col(name).at(i) }

// Val is the variable's number in sample i, or 0.
func (s *vsStatus) Val(name string, i int) float64 { return s.Col(name).val(i) }

// Text is the variable's text in sample i, and whether it has text there.
func (s *vsStatus) Text(name string, i int) (string, bool) { return s.Col(name).textAt(i) }

// Class is the variable's class, or "" when the file does not have it.
func (s *vsStatus) Class(name string) string {
	if c := s.Col(name); c != nil {
		return c.Class
	}
	return ""
}

// Unknown lists the variables the catalogue does not have, sorted.
func (s *vsStatus) Unknown() []string {
	var out []string
	for _, name := range s.Names() {
		if !s.cols[name].Known {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// Resets are the sample indexes at which the counters had been reset.
func (s *vsStatus) Resets() []int {
	var out []int
	for i := 0; i < s.N(); i++ {
		if s.reset[i] {
			out = append(out, i)
		}
	}
	return out
}

// vsRateStats is a counter over the capture, for rules to pick the figure that fits what
// they ask: an event is judged by its total, a load by its median, a burst by its peak.
type vsRateStats struct {
	N       int     // seconds measured (pairs of samples that may be differenced)
	Median  float64 // per second
	Peak    float64 // per second
	PeakT   int64
	Total   float64 // the counter's rise over the capture; restarts, resets and falls left out
	ZeroRun float64 // the longest stretch, in seconds, in which it did not move
}

// RateStats reads a counter's rate per second over the capture. ok is false when the file
// does not have the variable as a number in two samples that may be differenced.
func (s *vsStatus) RateStats(name string) (st vsRateStats, ok bool) {
	c := s.Col(name)
	if c == nil {
		return st, false
	}
	var rates []float64
	run := 0.0
	for i := 1; i < s.n; i++ {
		a, okA := c.at(i - 1)
		b, okB := c.at(i)
		if !okA || !okB || s.restart[i] || s.reset[i] {
			run = 0
			continue
		}
		if b < a { // a fall is never a rate: an expected one (vsStatusFalls) or a surprise
			run = 0
			continue
		}
		d := b - a
		st.Total += d
		dt, pair := s.Pair(i)
		if !pair {
			run = 0
			continue
		}
		r := d / dt
		rates = append(rates, r)
		if r > st.Peak || len(rates) == 1 {
			st.Peak, st.PeakT = r, s.t[i]
		}
		if r == 0 {
			if run += dt; run > st.ZeroRun {
				st.ZeroRun = run
			}
		} else {
			run = 0
		}
	}
	if len(rates) == 0 {
		return st, false
	}
	st.N = len(rates)
	sort.Float64s(rates)
	if n := len(rates); n%2 == 1 {
		st.Median = rates[n/2]
	} else {
		st.Median = (rates[n/2-1] + rates[n/2]) / 2
	}
	return st, true
}

// ---- what the capture bar says about the status file ----

// vsStatusFacts is the status file in a few numbers, with what the reader has to know
// before trusting a figure computed from it.
type vsStatusFacts struct {
	Samples   int   `json:"samples"`
	Variables int   `json:"variables"`
	Text      int   `json:"text,omitempty"`     // variables holding text
	Constant  int   `json:"constant,omitempty"` // variables that held one number throughout
	Bytes     int64 `json:"bytes,omitempty"`
	// Unknown: variables the catalogue does not have (another version, a fork, a plugin).
	// They are kept and classified from their samples; no rule judges them.
	Unknown  []string `json:"unknown,omitempty"`
	UnknownN int      `json:"unknownN,omitempty"`
	// Surprises: counters that went backwards with no restart and no reset.
	Surprises []vsStatSurprise `json:"surprises,omitempty"`
	SurpriseN int              `json:"surpriseN,omitempty"`
	// Overlap: samples left out because two iterations covered the same seconds.
	Overlap int `json:"overlap,omitempty"`
}

// vsStatusListMax caps the lists sent to the page; the counts beside them are whole.
const vsStatusListMax = 40

// Facts summarises the table for the capture bar.
func (s *vsStatus) Facts() *vsStatusFacts {
	if s.N() == 0 {
		return nil
	}
	f := &vsStatusFacts{Samples: s.n, Variables: len(s.names), Bytes: s.Bytes, Overlap: s.Overlap}
	for _, c := range s.cols {
		if c.IsText() {
			f.Text++
		}
		if c.constant {
			f.Constant++
		}
	}
	unk := s.Unknown()
	f.UnknownN = len(unk)
	if len(unk) > vsStatusListMax {
		unk = unk[:vsStatusListMax]
	}
	f.Unknown = unk
	f.SurpriseN = len(s.Surprises)
	f.Surprises = s.Surprises
	if len(f.Surprises) > vsStatusListMax {
		f.Surprises = f.Surprises[:vsStatusListMax]
	}
	return f
}

// ---- the table as the page gets it (the Status tab) ----

// vsStatusTable is every variable of every sample, for the page's Status tab: one entry per
// variable, a number per sample (or one, when it never moved), text as runs.
type vsStatusTable struct {
	T []int64 `json:"t"`
	// Void: samples across which nothing may be differenced (a restart or a reset between
	// the sample before and this one, or the wait between two iterations).
	Void []int          `json:"void,omitempty"`
	Vars []vsStatusVarJ `json:"vars"`
}

// vsStatusVarJ is one variable in the table.
type vsStatusVarJ struct {
	Name  string `json:"n"`
	Class string `json:"c"`
	// Unknown: the catalogue does not have it; the class was read from its samples.
	Unknown bool `json:"u,omitempty"`
	// Const: the one number it held; V: a number per sample (null where the sample has none).
	Const *float64   `json:"k,omitempty"`
	V     []*float64 `json:"v,omitempty"`
	// S: text values as [first sample, last sample, text].
	S [][3]any `json:"s,omitempty"`
}

// Table is the table for the page.
func (s *vsStatus) Table() *vsStatusTable {
	if s.N() == 0 {
		return nil
	}
	out := &vsStatusTable{T: s.t}
	for i := 1; i < s.n; i++ {
		if _, ok := s.Pair(i); !ok {
			out.Void = append(out.Void, i)
		}
	}
	for _, name := range s.names {
		c := s.cols[name]
		v := vsStatusVarJ{Name: name, Class: c.Class, Unknown: !c.Known}
		switch {
		case c.constant:
			k := c.constV
			v.Const = &k
		case c.num != nil:
			v.V = make([]*float64, len(c.num))
			for i := range c.num {
				if x := c.num[i]; x == x {
					v.V[i] = &c.num[i]
				}
			}
		}
		for _, r := range c.text {
			v.S = append(v.S, [3]any{r.from, r.to, r.v})
		}
		out.Vars = append(out.Vars, v)
	}
	return out
}

// vsCatalogueJSON is the catalogue as the page asks for it once: class and note by name.
func vsCatalogueJSON() map[string]any {
	vars := map[string]map[string]string{}
	for name, v := range vsStatusCatalogue() {
		vars[name] = map[string]string{"class": v.Class, "note": v.Note}
	}
	return map[string]any{"variables": vars, "aliases": vsStatusAliases, "classes": vsStatusClassNotes}
}

// vsStatusClassNotes says what each class is, for the page's legend.
var vsStatusClassNotes = map[string]string{
	"rate":  "a counter that moves in normal work: read as a rate per second",
	"event": "a counter that should stand still: each step is something that happened",
	"mark":  "a statement that is an action, not load (DDL, FLUSH, KILL, backup locks): a marker on the timeline",
	"own":   "moved mostly by the capture and by monitoring",
	"level": "a quantity now: read as a level, never as a rate",
	"peak":  "a high-water mark since start-up or the last flush",
	"pos":   "a position that only goes forward (a log sequence number, a transaction id)",
	"avg":   "an average since start-up: shown, never judged",
	"state": "text naming a state",
	"id":    "identity of the server, the cluster or its files",
	"fact":  "configuration or capability that does not change while the server runs",
	"time":  "a timestamp",
	"clock": "the server's own clocks: they time the samples",
	"none":  "nothing in a global listing, or a removed feature",
}
