package main

// Query Runner — the request: a scenario of cards, each a group of sessions running a
// Setup, a Body and a Teardown, with rules for when it starts, when it runs and when it
// stops. Validation refuses anything out of range with the card and field it is about;
// nothing is clamped silently.

import (
	"fmt"
	"regexp"
	"strings"
)

const (
	qrMaxCards      = 16
	qrMaxThreads    = 64
	qrMaxTimeLimitS = 3600
	qrMaxKeep       = 100
)

type qrTxn struct {
	Mode      string `json:"mode,omitempty" yaml:"mode,omitempty"`           // "" none | "iteration"
	Isolation string `json:"isolation,omitempty" yaml:"isolation,omitempty"` // "" server default | read uncommitted | read committed | repeatable read | serializable
	End       string `json:"end,omitempty" yaml:"end,omitempty"`             // commit (default) | rollback
}

type qrPace struct {
	PerS    float64 `json:"perS,omitempty" yaml:"perS,omitempty"`       // target iterations per second for the whole card
	ThinkMs int     `json:"thinkMs,omitempty" yaml:"thinkMs,omitempty"` // pause after each iteration, per session
}

type qrStart struct {
	// Kind: "" or "run" with the run; "delay" after DelayMs; "card" after card Card's
	// Event; "gate" when the card's run condition first opens.
	Kind         string `json:"kind,omitempty" yaml:"kind,omitempty"`
	DelayMs      int    `json:"delayMs,omitempty" yaml:"delayMs,omitempty"`
	Card         string `json:"card,omitempty" yaml:"card,omitempty"`   // the other card's id
	Event        string `json:"event,omitempty" yaml:"event,omitempty"` // starts | running | finishes
	MinRunningMs int    `json:"minRunningMs,omitempty" yaml:"minRunningMs,omitempty"`
}

type qrMetric struct {
	SQL   string  `json:"sql" yaml:"sql"`
	Op    string  `json:"op" yaml:"op"` // > >= < <= = !=
	Value float64 `json:"value" yaml:"value"`
}

type qrGateV2 struct {
	Enabled bool `json:"enabled" yaml:"enabled"`
	// What to look for: "text" (the statement's text, the default), "state" (MySQL
	// STATE, PostgreSQL wait_event) or "metric".
	On        string    `json:"on,omitempty" yaml:"on,omitempty"`
	Pattern   string    `json:"pattern,omitempty" yaml:"pattern,omitempty"`
	Condition string    `json:"condition,omitempty" yaml:"condition,omitempty"` // match (default) | no_match
	MinAgeMs  int       `json:"minAgeMs,omitempty" yaml:"minAgeMs,omitempty"`
	Metric    *qrMetric `json:"metric,omitempty" yaml:"metric,omitempty"`
	PollMs    int       `json:"pollMs,omitempty" yaml:"pollMs,omitempty"`
	// Check is kept from the first version: "every" gates each iteration, "once" is
	// read as a start rule (start kind "gate").
	Check string `json:"check,omitempty" yaml:"check,omitempty"`
}

type qrStop struct {
	GateCloses bool   `json:"gateCloses,omitempty" yaml:"gateCloses,omitempty"`
	AfterCard  string `json:"afterCard,omitempty" yaml:"afterCard,omitempty"`
	OnError    bool   `json:"onError,omitempty" yaml:"onError,omitempty"`
	ErrorPct   int    `json:"errorPct,omitempty" yaml:"errorPct,omitempty"`
}

// qrCardSpec is one card as the page and a scenario file write it.
type qrCardSpec struct {
	ID       string `json:"id" yaml:"id"`
	Label    string `json:"label,omitempty" yaml:"label,omitempty"`
	StackID  int64  `json:"stackId,omitempty" yaml:"stackId,omitempty"`
	NodeID   string `json:"nodeId,omitempty" yaml:"nodeId,omitempty"`
	Database string `json:"database,omitempty" yaml:"database,omitempty"`
	// Account is the name of the account the card's sessions connect as, "" for the server's usual
	// one. It is one of those DBCanvas holds a password for on that server; the password is looked up
	// at the run and is in no request, view or file.
	Account      string   `json:"account,omitempty" yaml:"account,omitempty"`
	SetupSQL     string   `json:"setupSQL,omitempty" yaml:"setupSQL,omitempty"`
	SQL          string   `json:"sql" yaml:"sql"`
	TeardownSQL  string   `json:"teardownSQL,omitempty" yaml:"teardownSQL,omitempty"`
	Txn          qrTxn    `json:"txn,omitempty" yaml:"txn,omitempty"`
	Threads      int      `json:"threads" yaml:"threads"`
	Count        int64    `json:"count" yaml:"count"` // iterations across all threads; 0 = until a stop rule or the time limit
	TimeLimitS   int      `json:"timeLimitS" yaml:"timeLimitS"`
	Pace         qrPace   `json:"pace,omitempty" yaml:"pace,omitempty"`
	Start        qrStart  `json:"start,omitempty" yaml:"start,omitempty"`
	Gate         qrGateV2 `json:"gate,omitempty" yaml:"gate,omitempty"`
	Stop         qrStop   `json:"stop,omitempty" yaml:"stop,omitempty"`
	KeepResults  int      `json:"keepResults,omitempty" yaml:"keepResults,omitempty"`
	LeaveRunning bool     `json:"leaveRunning,omitempty" yaml:"leaveRunning,omitempty"`
	Skip         bool     `json:"skip,omitempty" yaml:"skip,omitempty"`
}

// qrProblem is one validation failure, addressed to a card's field.
type qrProblem struct {
	Card    string `json:"card,omitempty"`
	Field   string `json:"field"`
	Message string `json:"message"`
	Warning bool   `json:"warning,omitempty"`
}

type qrProblems []qrProblem

func (p qrProblems) Error() string {
	var b []string
	for _, x := range p {
		if x.Warning {
			continue
		}
		if x.Card != "" {
			b = append(b, fmt.Sprintf("%s.%s: %s", x.Card, x.Field, x.Message))
		} else {
			b = append(b, fmt.Sprintf("%s: %s", x.Field, x.Message))
		}
	}
	return strings.Join(b, "; ")
}

func (p qrProblems) blocking() bool {
	for _, x := range p {
		if !x.Warning {
			return true
		}
	}
	return false
}

var (
	qrCardIDRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
	qrIsolations = map[string]string{
		"read uncommitted": "READ UNCOMMITTED", "read committed": "READ COMMITTED",
		"repeatable read": "REPEATABLE READ", "serializable": "SERIALIZABLE",
	}
	qrMetricOps = map[string]bool{">": true, ">=": true, "<": true, "<=": true, "=": true, "!=": true}
)

// qrFromV1 reads the first version's request, one query per card started together,
// as cards. Its "once" gate was a start rule, and its "every" gate a run condition.
func qrFromV1(qs []qrQuerySpec) []qrCardSpec {
	out := make([]qrCardSpec, 0, len(qs))
	for i, q := range qs {
		c := qrCardSpec{
			ID: fmt.Sprintf("q%d", i+1), Label: fmt.Sprintf("Query %d", i+1),
			StackID: q.StackID, NodeID: q.NodeID, Database: q.Database, SQL: q.SQL,
			Threads: q.Threads, Count: q.Count, TimeLimitS: q.TimeLimitS,
		}
		if q.Gate.Enabled {
			cond := q.Gate.Condition
			if cond == "" {
				cond = "no_match"
			}
			c.Gate = qrGateV2{Enabled: true, Pattern: q.Gate.Pattern, Condition: cond, PollMs: q.Gate.PollMs, Check: q.Gate.Check}
			if q.Gate.Check == "once" {
				c.Start = qrStart{Kind: "gate"}
			}
		}
		out = append(out, c)
	}
	return out
}

// qrQuerySpec is the first version's query, still accepted on POST /api/queryrun/runs.
type qrQuerySpec struct {
	StackID    int64  `json:"stackId"`
	NodeID     string `json:"nodeId"`
	Database   string `json:"database"`
	SQL        string `json:"sql"`
	Count      int64  `json:"count"`
	Threads    int    `json:"threads"`
	TimeLimitS int    `json:"timeLimitS"`
	Gate       struct {
		Enabled   bool   `json:"enabled"`
		Pattern   string `json:"pattern"`
		Condition string `json:"condition"`
		Check     string `json:"check"`
		PollMs    int    `json:"pollMs"`
	} `json:"gate"`
}

// qrValidate checks a scenario's cards. It does not resolve targets (the run does, so
// a missing node is reported against the card's server field there).
func qrValidate(cards []qrCardSpec) qrProblems {
	var p qrProblems
	add := func(card, field, f string, a ...any) {
		p = append(p, qrProblem{Card: card, Field: field, Message: fmt.Sprintf(f, a...)})
	}
	if len(cards) == 0 {
		add("", "cards", "add at least one card")
		return p
	}
	if len(cards) > qrMaxCards {
		add("", "cards", "at most %d cards (this has %d)", qrMaxCards, len(cards))
	}
	ids := map[string]int{}
	active := 0
	for i, c := range cards {
		if !qrCardIDRe.MatchString(c.ID) {
			add(c.ID, "id", "card %d needs an id of letters, digits, - or _", i+1)
			continue
		}
		if _, dup := ids[c.ID]; dup {
			add(c.ID, "id", "two cards have the id %q", c.ID)
		}
		ids[c.ID] = i
		if !c.Skip {
			active++
		}
	}
	if active == 0 {
		add("", "cards", "every card is skipped")
	}
	labels := map[string]bool{}
	for _, c := range cards {
		id := c.ID
		if l := strings.TrimSpace(c.Label); l != "" {
			if labels[strings.ToLower(l)] {
				add(id, "label", "another card is labelled %q", l)
			}
			labels[strings.ToLower(l)] = true
			if len(l) > 40 {
				add(id, "label", "at most 40 characters")
			}
		}
		if c.Skip {
			continue
		}
		if c.StackID == 0 || c.NodeID == "" {
			add(id, "server", "choose a server")
		}
		if len(c.Account) > 128 || strings.ContainsFunc(c.Account, func(r rune) bool { return r < ' ' }) {
			add(id, "account", "not the name of an account")
		}
		for _, part := range []struct{ field, text string }{{"setupSQL", c.SetupSQL}, {"sql", c.SQL}, {"teardownSQL", c.TeardownSQL}} {
			steps, err := qrParseScript(part.text)
			if err != nil {
				add(id, part.field, "%v", err)
				continue
			}
			if err := qrCheckPlaceholders(part.text); err != nil {
				add(id, part.field, "%v", err)
			}
			if part.field == "sql" {
				n := 0
				for _, s := range steps {
					if s.SQL != "" {
						n++
					}
				}
				if n == 0 {
					add(id, "sql", "the Body needs at least one statement")
				}
			}
		}
		if c.Threads < 1 || c.Threads > qrMaxThreads {
			add(id, "threads", "between 1 and %d (got %d)", qrMaxThreads, c.Threads)
		}
		if c.Count < 0 {
			add(id, "count", "0 (until the time limit) or more (got %d)", c.Count)
		}
		if c.TimeLimitS < 1 || c.TimeLimitS > qrMaxTimeLimitS {
			add(id, "timeLimitS", "between 1 and %d seconds (got %d)", qrMaxTimeLimitS, c.TimeLimitS)
		}
		switch c.Txn.Mode {
		case "", "none", "iteration":
		default:
			add(id, "txn.mode", "none or iteration (got %q)", c.Txn.Mode)
		}
		if c.Txn.Isolation != "" {
			if _, ok := qrIsolations[strings.ToLower(c.Txn.Isolation)]; !ok {
				add(id, "txn.isolation", "read uncommitted, read committed, repeatable read or serializable")
			}
		}
		if c.Txn.End != "" && c.Txn.End != "commit" && c.Txn.End != "rollback" {
			add(id, "txn.end", "commit or rollback")
		}
		if c.Pace.PerS < 0 || c.Pace.PerS > 100000 {
			add(id, "pace.perS", "between 0 and 100000 per second")
		}
		if c.Pace.ThinkMs < 0 || c.Pace.ThinkMs > 600000 {
			add(id, "pace.thinkMs", "between 0 and 600000 ms")
		}
		if c.Pace.PerS > 0 && c.Pace.ThinkMs > 0 {
			add(id, "pace", "a target rate or a think time, not both")
		}
		if c.KeepResults < 0 || c.KeepResults > qrMaxKeep {
			add(id, "keepResults", "between 0 and %d iterations", qrMaxKeep)
		}
		// Start rule.
		switch c.Start.Kind {
		case "", "run":
		case "delay":
			if c.Start.DelayMs < 0 || c.Start.DelayMs > qrMaxTimeLimitS*1000 {
				add(id, "start.delayMs", "between 0 and %d ms", qrMaxTimeLimitS*1000)
			}
		case "card":
			j, ok := ids[c.Start.Card]
			switch {
			case c.Start.Card == "":
				add(id, "start.card", "choose the card to start after")
			case !ok:
				add(id, "start.card", "no card %q", c.Start.Card)
			case c.Start.Card == id:
				add(id, "start.card", "a card cannot start after itself")
			case cards[j].Skip:
				p = append(p, qrProblem{Card: id, Field: "start.card", Message: fmt.Sprintf("%s is skipped in this run, so this card will not start", qrLabelOf(cards[j])), Warning: true})
			}
			switch c.Start.Event {
			case "starts", "finishes":
			case "running":
				if c.Start.MinRunningMs < 0 || c.Start.MinRunningMs > qrMaxTimeLimitS*1000 {
					add(id, "start.minRunningMs", "between 0 and %d ms", qrMaxTimeLimitS*1000)
				}
			default:
				add(id, "start.event", "starts, running or finishes")
			}
		case "gate":
			if !c.Gate.Enabled {
				add(id, "start.kind", "starts when its run condition opens, but it has none")
			}
		default:
			add(id, "start.kind", "with the run, after a delay, after a card, or when the run condition opens")
		}
		// Gate.
		if c.Gate.Enabled {
			switch c.Gate.On {
			case "", "text", "state":
				if strings.TrimSpace(c.Gate.Pattern) == "" {
					add(id, "gate.pattern", "a pattern is needed (an empty one matches everything)")
				} else if _, err := regexp.Compile(c.Gate.Pattern); err != nil {
					add(id, "gate.pattern", "not a valid pattern: %v", err)
				}
			case "metric":
				if c.Gate.Metric == nil || strings.TrimSpace(c.Gate.Metric.SQL) == "" {
					add(id, "gate.metric.sql", "the SQL that returns one number")
				} else if !qrMetricOps[c.Gate.Metric.Op] {
					add(id, "gate.metric.op", "one of > >= < <= = !=")
				}
			default:
				add(id, "gate.on", "text, state or metric")
			}
			if c.Gate.Condition != "" && c.Gate.Condition != "match" && c.Gate.Condition != "no_match" {
				add(id, "gate.condition", "match or no_match")
			}
			if c.Gate.PollMs != 0 && (c.Gate.PollMs < 100 || c.Gate.PollMs > 60000) {
				add(id, "gate.pollMs", "between 100 and 60000 ms")
			}
			if c.Gate.MinAgeMs < 0 {
				add(id, "gate.minAgeMs", "0 or more")
			}
		}
		// Stop rules.
		if c.Stop.AfterCard != "" {
			if _, ok := ids[c.Stop.AfterCard]; !ok {
				add(id, "stop.afterCard", "no card %q", c.Stop.AfterCard)
			} else if c.Stop.AfterCard == id {
				add(id, "stop.afterCard", "a card cannot stop after itself")
			}
		}
		if c.Stop.GateCloses && !c.Gate.Enabled {
			add(id, "stop.gateCloses", "stops when its run condition closes, but it has none")
		}
		if c.Stop.ErrorPct < 0 || c.Stop.ErrorPct > 100 {
			add(id, "stop.errorPct", "between 0 and 100")
		}
	}
	// A cycle of start rules would leave every card in it waiting.
	for _, c := range cards {
		seen := map[string]bool{c.ID: true}
		cur := c
		for cur.Start.Kind == "card" {
			j, ok := ids[cur.Start.Card]
			if !ok {
				break
			}
			if seen[cards[j].ID] {
				add(c.ID, "start.card", "%s already starts after this card (a cycle)", qrLabelOf(cards[j]))
				break
			}
			seen[cards[j].ID] = true
			cur = cards[j]
		}
	}
	return p
}

func qrLabelOf(c qrCardSpec) string {
	if l := strings.TrimSpace(c.Label); l != "" {
		return l
	}
	return c.ID
}
