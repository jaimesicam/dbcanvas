package main

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// opdtracebudget.go: what tracing may cost. A marker stops every thread of the operator for a
// moment, so a marker on a hot line slows it without anybody noticing. The budget counts the pauses
// of the last five minutes and says which markers to switch off when they add up to too much. Five,
// because the work comes in bursts: a PostgreSQL cluster that gets a setting and a pod runs forty
// passes with forty writes each in half a minute, which stands still for 17 s, and then nothing
// happens for a while. What is switched off comes back by itself once the time it took is made up
// for. A marker on a hot line is told by its rate, over the last ten seconds.

const (
	opdBudgetWindow = 5 * time.Minute
	opdBudgetShort  = 10 * time.Second // for the hit rate
	opdBudgetRate   = 500              // hits a second
	opdFloorMost    = 10 * time.Millisecond
	opdBudgetShare  = 0.1 // of the operator's time, where Delve is near
)

// opdBudgetBack is how long a marker that cost too much stays off at least; twice as long each time.
var opdBudgetBack = time.Minute

// opdFloor is what a marker costs beside the reading of it: Delve halts every thread, tells us, hears
// that it may go on, steps over the marker and lets the threads run. None of that can be timed from
// here, but it is in every stretch between two markers, and many of those have next to nothing else in
// them (a step that has nothing to do, entry to return). So the short ones say what it is.
type opdFloor struct {
	gaps [96]time.Duration // about one pass: how busy the machine is changes it
	n    int
	is   time.Duration
}

func (f *opdFloor) add(d time.Duration) {
	f.gaps[f.n%len(f.gaps)] = d
	if f.n++; f.n < 40 || f.n%16 != 0 {
		return
	}
	l := slices.Clone(f.gaps[:min(f.n, len(f.gaps))])
	slices.Sort(l)
	f.is = min(l[len(l)/20], opdFloorMost) // not the very shortest: two threads can halt as one runs on
}

// cost is the floor once enough was seen, and the way to Delve and back until then.
func (f *opdFloor) cost(way time.Duration) time.Duration { return max(f.is, way) }

// opdBudgetFor is the share the markers may take by themselves, by how long an answer from Delve is
// on its way. Measured next to Delve on one machine, a marker that reads nothing still costs 2.3 to 3 ms:
// that is Delve halting the threads and letting them go. With the reading, an operator that does nothing special
// (PSMDB, 92 markers a pass, a pass each 5 s) stands still for 7 % of the time, so a limit of 2 % would end
// every trace. The way through a relay (macOS) comes on top.
func opdBudgetFor(way time.Duration) float64 {
	if way <= 500*time.Microsecond {
		return opdBudgetShare
	}
	return min(0.2, math.Round((opdBudgetShare+0.02*way.Seconds()*1000)*100)/100)
}

type opdBudget struct {
	Max  float64 // share of wall time the markers may take
	Rate float64 // hits a second

	mu    sync.Mutex
	since time.Time
	hits  []opdBudgetHit
	sum   time.Duration
	from  int             // index of the first hit of the last ten seconds
	trips int             // since somebody asked for all of them
	back  time.Duration   // how long the ones named last stay off
	seen  []opdBudgetSeen // the counts per marker, sampled, so that the last seconds can be told apart
}

type opdBudgetHit struct {
	at time.Time
	d  time.Duration
}

type opdBudgetSeen struct {
	at time.Time
	n  map[string]uint64
}

func newOpdBudget() *opdBudget { return &opdBudget{Max: opdBudgetShare, Rate: opdBudgetRate} }

func (b *opdBudget) SetMax(share float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if share > 0 && share <= 1 {
		b.Max = share
	}
}

// Limit is the share the markers may take.
func (b *opdBudget) Limit() float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Max
}

func (b *opdBudget) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resetLocked()
	b.trips = 0
}

// Back is how long the markers that were named last stay off.
func (b *opdBudget) Back() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.back
}

// backLocked is the time until what was spent is, over the whole time since, no more than the limit.
func (b *opdBudget) backLocked(now time.Time) time.Duration {
	d := opdBudgetBack << min(b.trips, 3)
	b.trips++
	if b.Max > 0 && len(b.hits) > 0 {
		d = max(d, b.hits[0].at.Add(time.Duration(float64(b.sum)/b.Max)).Sub(now))
	}
	return d.Round(time.Second)
}

func (b *opdBudget) resetLocked() {
	b.hits, b.sum, b.seen, b.since, b.from = nil, 0, nil, time.Time{}, 0
}

func (b *opdBudget) dropLocked(now time.Time) {
	i := 0
	for i < len(b.hits) && now.Sub(b.hits[i].at) > opdBudgetWindow {
		b.sum -= b.hits[i].d
		i++
	}
	b.hits, b.from = b.hits[i:], max(0, b.from-i)
	for b.from < len(b.hits) && now.Sub(b.hits[b.from].at) > opdBudgetShort {
		b.from++
	}
	for len(b.seen) > 1 && now.Sub(b.seen[1].at) >= opdBudgetShort {
		b.seen = b.seen[1:]
	}
}

// spanLocked is the wall time the hits in the window are measured against.
func (b *opdBudget) spanLocked(now time.Time) time.Duration {
	if b.since.IsZero() {
		return 0
	}
	return opdBudgetWindow // from the start on: what five minutes may cost can be spent at once
}

// Share is the part of the wall time of the last five minutes that went into markers, 0 to 1.
func (b *opdBudget) Share(now time.Time) float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.dropLocked(now)
	if span := b.spanLocked(now); span > 0 {
		return min(1, float64(b.sum)/float64(span))
	}
	return 0
}

// Hit counts one pause. When the markers have become too expensive it names the ones to switch off,
// the busiest first and no more than are needed, and says so in a sentence.
//
// counts is called before the budget is locked: it locks the session, and the session asks for the
// share while it is locked. The other order held both for ever, and the operator with them.
func (b *opdBudget) Hit(now time.Time, d time.Duration, counts func() map[string]uint64) (off []string, says string) {
	var cur map[string]uint64
	if counts != nil {
		cur = counts()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.since.IsZero() {
		b.since = now.Add(-d)
	}
	b.hits = append(b.hits, opdBudgetHit{now, d})
	b.sum += d
	b.dropLocked(now)
	if counts != nil && (len(b.seen) == 0 || now.Sub(b.seen[len(b.seen)-1].at) >= time.Second) {
		b.seen = append(b.seen, opdBudgetSeen{now, cur})
	}
	share, rate := float64(b.sum)/float64(b.spanLocked(now)), float64(len(b.hits)-b.from)/opdBudgetShort.Seconds()
	// need: the part of the hits that has to go to be at half the limit again.
	need, why := 0.0, ""
	if b.Max > 0 && share > b.Max {
		need = 1 - b.Max/2/share
		why = fmt.Sprintf("stopped the operator for %s in the last five minutes, and the limit is %s %% of its time", opdTraceMs(b.sum.Microseconds()), opdTraceNum(b.Max*100))
	}
	if b.Rate > 0 && rate > b.Rate {
		need = max(need, 1-b.Rate/2/rate)
		if why == "" {
			why = fmt.Sprintf("were reached %.0f times a second in the last ten seconds, and the limit is %.0f", rate, b.Rate)
		}
	}
	if why == "" || counts == nil {
		return nil, ""
	}
	var was map[string]uint64
	if len(b.seen) > 0 && now.Sub(b.seen[0].at) >= time.Second {
		was = b.seen[0].n
	}
	type row struct {
		id string
		n  uint64
	}
	var rows []row
	var total uint64
	for id, n := range cur {
		if w := was[id]; w <= n {
			n -= w
		}
		if n > 0 {
			rows = append(rows, row{id, n})
			total += n
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].n != rows[j].n {
			return rows[i].n > rows[j].n
		}
		return rows[i].id < rows[j].id
	})
	var gone uint64
	for _, r := range rows {
		if len(off) > 0 && float64(gone) >= need*float64(total) {
			break
		}
		if slices.Contains(off, r.id) {
			continue
		}
		off = append(off, r.id)
		gone += r.n
		// A function's entry and its returns go together: one without the other tells nothing.
		if other := opdTraceOther(r.id); cur[other] > 0 {
			off = append(off, other)
			for _, o := range rows {
				if o.id == other {
					gone += o.n
				}
			}
		}
	}
	if len(off) == 0 {
		return nil, ""
	}
	var names []string
	for _, id := range off {
		if n := opdMarkerWords(id); !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	one := "were"
	if len(names) == 1 && !strings.HasPrefix(names[0], "the markers") {
		one = "was"
	}
	if n := len(names) - 2; n > 0 {
		names = append(names[:2], fmt.Sprintf("%d more", n))
	}
	what := opdTraceAnd(names)
	says = fmt.Sprintf("The trace markers %s. %s, reached most often, %s switched off; the others stay.", why, opdUpper1(what), one)
	b.back = b.backLocked(now)
	b.resetLocked()
	return off, says
}

func opdTraceOther(id string) string {
	if s, ok := strings.CutSuffix(id, "@return"); ok {
		return s
	}
	return id + "@return"
}

// opdMarkerWords is a marker's id as a person would name the place.
func opdMarkerWords(id string) string {
	for _, p := range []string{"fn:", "src:", "watch:"} {
		id = strings.TrimPrefix(id, p)
	}
	id = strings.TrimSuffix(id, "@return")
	for _, p := range opdTraceWhy {
		if p.Func == id {
			return "the markers that say why a pass ran"
		}
	}
	for _, p := range opdTraceFixed {
		if p.Func == id {
			return map[string]string{"api": "the marker on API writes", "reads": "the marker on API reads", "db": "the marker on SQL statements"}[p.Group] + " (" + opdTraceFuncName(id) + ")"
		}
	}
	for _, n := range opdTraceNamed {
		if n.re.MatchString(id) {
			switch n.p.Kind {
			case "mongo":
				return "the marker on MongoDB commands"
			case "exec":
				return "the marker on commands in pods"
			}
			return "the marker on database calls (" + opdTraceFuncName(id) + ")"
		}
	}
	return opdTraceShort(strings.TrimSuffix(id, "@return"))
}
