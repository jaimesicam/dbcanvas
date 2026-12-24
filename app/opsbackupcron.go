package main

import (
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // a schedule can name a zone, and the image has no zone files
)

// opsbackupcron.go: when a schedule was due. It reads cron the way the operators do (robfig/cron): five
// fields, names, ranges, steps, lists, @daily and its like, CRON_TZ=. CloudNativePG puts seconds first.

type opsCron struct {
	sec, min, hour, dom, mon, dow uint64
	domAny, dowAny                bool // "*": the other of the two decides alone
	every                         time.Duration
	loc                           *time.Location
	zone                          string // as the expression names it
}

type opsCronField struct {
	what   string
	lo, hi int
	names  string // from lo on
}

var (
	opsCronSec  = opsCronField{"second", 0, 59, ""}
	opsCronMin  = opsCronField{"minute", 0, 59, ""}
	opsCronHour = opsCronField{"hour", 0, 23, ""}
	opsCronDom  = opsCronField{"day of the month", 1, 31, ""}
	opsCronMon  = opsCronField{"month", 1, 12, "jan feb mar apr may jun jul aug sep oct nov dec"}
	opsCronDow  = opsCronField{"day of the week", 0, 6, "sun mon tue wed thu fri sat"}
)

var opsCronWords = map[string]string{"@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *", "@monthly": "0 0 1 * *", "@weekly": "0 0 * * 0",
	"@daily": "0 0 * * *", "@midnight": "0 0 * * *", "@hourly": "0 * * * *"}

// opsParseCron reads an expression. seconds: CloudNativePG's form, whose first field is the second and
// whose last can be left out.
func opsParseCron(expr string, loc *time.Location, seconds bool) (*opsCron, error) {
	expr = strings.TrimSpace(expr)
	c := &opsCron{loc: loc}
	if c.loc == nil {
		c.loc = time.UTC
	}
	if strings.HasPrefix(expr, "TZ=") || strings.HasPrefix(expr, "CRON_TZ=") {
		tz, rest, _ := strings.Cut(expr, " ")
		_, name, _ := strings.Cut(tz, "=")
		l, err := time.LoadLocation(name)
		if err != nil {
			return nil, fmt.Errorf("%q is not a time zone", name)
		}
		c.loc, c.zone, expr = l, name, strings.TrimSpace(rest)
	}
	if expr == "" {
		return nil, errors.New("the schedule is empty")
	}
	if d, ok := strings.CutPrefix(expr, "@every "); ok {
		n, err := time.ParseDuration(strings.TrimSpace(d))
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("%q is not a length of time", d)
		}
		c.every = max(n, time.Second)
		return c, nil
	}
	if strings.HasPrefix(expr, "@") {
		std, ok := opsCronWords[strings.ToLower(expr)]
		if !ok {
			return nil, fmt.Errorf("%q is not a schedule the operator knows", expr)
		}
		expr, seconds = std, false
	}
	f := strings.Fields(expr)
	want := "five"
	if seconds {
		want = "six"
		if len(f) == 5 {
			f = append(f, "*")
		}
	} else {
		f = append([]string{"0"}, f...)
	}
	if len(f) != 6 {
		n := len(f)
		if !seconds {
			n--
		}
		return nil, fmt.Errorf("it has %d fields and must have %s", n, want)
	}
	var err error
	read := func(i int, d opsCronField) (set uint64, any bool) {
		if err == nil {
			set, any, err = d.read(f[i], seconds)
		}
		return set, any
	}
	c.sec, _ = read(0, opsCronSec)
	c.min, _ = read(1, opsCronMin)
	c.hour, _ = read(2, opsCronHour)
	c.dom, c.domAny = read(3, opsCronDom)
	c.mon, _ = read(4, opsCronMon)
	c.dow, c.dowAny = read(5, opsCronDow)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// read turns "1-5,*/10,mon" into a set. stepAny: "*/2" still counts as "*" for the rule about days, as in
// the older reader CloudNativePG uses.
func (d opsCronField) read(s string, stepAny bool) (set uint64, any bool, err error) {
	num := func(t string) (int, error) {
		if d.names != "" {
			if i := slices.Index(strings.Fields(d.names), strings.ToLower(t)); i >= 0 {
				return i + d.lo, nil
			}
		}
		n, err := strconv.Atoi(t)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("%q is not a %s", t, d.what)
		}
		if n < d.lo || n > d.hi {
			if d.what == opsCronDow.what && n == 7 {
				return 0, errors.New("the operator does not take 7 as a day of the week: Sunday is 0")
			}
			return 0, fmt.Errorf("%d is not a %s: it goes from %d to %d", n, d.what, d.lo, d.hi)
		}
		return n, nil
	}
	for _, part := range strings.Split(s, ",") {
		if part == "" {
			if s == "" || strings.Trim(s, ",") == "" {
				return 0, false, fmt.Errorf("the %s is empty", d.what)
			}
			continue
		}
		rng, stepText, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			if step, err = strconv.Atoi(stepText); err != nil || step <= 0 {
				return 0, false, fmt.Errorf("%q is not a step", part)
			}
		}
		from, to := d.lo, d.hi
		if rng == "*" || rng == "?" {
			any = any || step == 1 || stepAny
		} else {
			a, b, isRange := strings.Cut(rng, "-")
			if from, err = num(a); err != nil {
				return 0, false, err
			}
			if to = from; isRange {
				if to, err = num(b); err != nil {
					return 0, false, err
				}
			} else if hasStep {
				to = d.hi
			}
			if from > to {
				return 0, false, fmt.Errorf("%q runs backwards", part)
			}
		}
		for n := from; n <= to; n += step {
			set |= 1 << n
		}
	}
	return set, any, nil
}

func (c *opsCron) day(t time.Time) bool {
	if c.mon&(1<<int(t.Month())) == 0 {
		return false
	}
	dom, dow := c.dom&(1<<t.Day()) != 0, c.dow&(1<<int(t.Weekday())) != 0
	if c.domAny || c.dowAny {
		return dom && dow
	}
	return dom || dow // both are given: either is enough
}

func opsCronBits(set uint64) (out []int) {
	for ; set != 0; set &= set - 1 {
		out = append(out, bits.TrailingZeros64(set))
	}
	return out
}

// onDay are the times of one day, oldest first. An hour the clocks skip has none.
func (c *opsCron) onDay(y int, m time.Month, d int) (out []int64) {
	if !c.day(time.Date(y, m, d, 12, 0, 0, 0, c.loc)) {
		return nil
	}
	for _, h := range opsCronBits(c.hour) {
		for _, mi := range opsCronBits(c.min) {
			for _, s := range opsCronBits(c.sec) {
				t := time.Date(y, m, d, h, mi, s, 0, c.loc)
				if t.Hour() == h && t.Minute() == mi {
					out = append(out, t.UnixMilli())
				}
			}
		}
	}
	return out
}

// between are the newest n times after from and up to to, oldest first; cut says there were more.
func (c *opsCron) between(from, to time.Time, n int) (out []int64, cut bool) {
	if c.every > 0 {
		return nil, false // it counts from the operator's start, which is not a time of day
	}
	lo, hi := from.UnixMilli(), to.UnixMilli()
	day := to.In(c.loc)
	first := from.In(c.loc).AddDate(0, 0, -1)
	for ; day.After(first); day = day.AddDate(0, 0, -1) {
		l := c.onDay(day.Year(), day.Month(), day.Day())
		for i := len(l) - 1; i >= 0; i-- {
			if l[i] <= lo || l[i] > hi {
				continue
			}
			if len(out) == n {
				cut = true
				break
			}
			out = append(out, l[i])
		}
		if cut {
			break
		}
	}
	slices.Reverse(out)
	return out, cut
}

// next is the first time after t, 0 when there is none in five years (30 February).
func (c *opsCron) next(t time.Time) int64 {
	if c.every > 0 {
		return 0
	}
	d := t.In(c.loc)
	for i := 0; i < 5*366; i++ {
		x := time.Date(d.Year(), d.Month(), d.Day()+i, 12, 0, 0, 0, c.loc)
		for _, at := range c.onDay(x.Year(), x.Month(), x.Day()) {
			if at > t.UnixMilli() {
				return at
			}
		}
	}
	return 0
}

// say is the schedule in words, "" when the expression says it better.
func (c *opsCron) say() string {
	if c.every > 0 {
		return "every " + strings.TrimSuffix(strings.TrimSuffix(c.every.String(), "0s"), "0m") + ", counted from the operator's start"
	}
	one := func(set uint64) (int, bool) { return bits.TrailingZeros64(set), bits.OnesCount64(set) == 1 }
	mi, oneMin := one(c.min)
	h, oneHour := one(c.hour)
	allHours, allMon := bits.OnesCount64(c.hour) == 24, bits.OnesCount64(c.mon) == 12
	allDom, allDow := bits.OnesCount64(c.dom) == 31, bits.OnesCount64(c.dow) == 7
	if bits.OnesCount64(c.sec) != 1 || !allMon {
		return ""
	}
	when := ""
	switch {
	case oneMin && oneHour:
		when = fmt.Sprintf("at %02d:%02d", h, mi)
	case allDom && allDow && oneMin && allHours:
		return fmt.Sprintf("every hour at minute %d", mi)
	case allDom && allDow && allHours:
		if l := opsCronBits(c.min); len(l) > 1 && l[0] == 0 && 60%l[1] == 0 && len(l) == 60/l[1] && l[len(l)-1] == 60-l[1] {
			return fmt.Sprintf("every %d minutes", l[1])
		}
		return ""
	case oneMin:
		l := opsCronBits(c.hour)
		if len(l) > 6 {
			return ""
		}
		var t []string
		for _, x := range l {
			t = append(t, fmt.Sprintf("%02d:%02d", x, mi))
		}
		when = "at " + opsBkAnd(t)
	default:
		return ""
	}
	switch {
	case allDom && allDow:
		return "every day " + when
	case allDom:
		var t []string
		for _, x := range opsCronBits(c.dow) {
			t = append(t, time.Weekday(x).String())
		}
		return "every " + opsBkAnd(t) + " " + when
	case allDow:
		if x, ok := one(c.dom); ok {
			return fmt.Sprintf("on day %d of every month %s", x, when)
		}
	}
	return ""
}

func opsBkAnd(l []string) string {
	if len(l) < 2 {
		return strings.Join(l, "")
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}
