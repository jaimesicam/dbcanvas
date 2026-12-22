package main

// pkttrigger.go — the flight recorder's settings (spec 7.7), as data.
//
// A problem that happens once an hour cannot be caught by starting a capture at the right
// moment. A capture with a ring records continuously on every tap into rotating files and
// keeps the last N seconds, until a trigger fires; then it keeps the seconds before and
// after and ends, or re-arms. This file defines what a request may say and checks it; the
// recorder itself is pktrecorder.go, and the log and queryrun triggers pktrectrig.go.

import (
	"fmt"
	"regexp"
	"strings"
)

// pktRing is the rolling window a flight recorder keeps.
type pktRing struct {
	// Seconds is how much is kept before a trigger: the last N seconds of every tap.
	Seconds int `json:"seconds"`
	// AfterS is how long it goes on recording after the trigger fires.
	AfterS int `json:"afterS,omitempty"`
	// Rearm keeps each trigger's window as a segment and starts a new window instead of
	// ending the capture; MaxHits (1 to 100) is how many hits end it.
	Rearm   bool `json:"rearm,omitempty"`
	MaxHits int  `json:"maxHits,omitempty"`
	// CoreAtHit takes a live core of a tapped database server at a hit, with the core writer
	// (never an abort), one per hit up to pktCoresMax, none while the last is still being taken: CoreNode, or the tap of the hit, or the first tapped server
	// (pktcore.go; core dump spec section 3, "At a moment").
	CoreAtHit bool        `json:"coreAtHit,omitempty"`
	CoreNode  *pktNodeRef `json:"coreNode,omitempty"`
}

// Trigger kinds (the table of 7.7).
const (
	pktTrigError    = "error"    // an engine error of a class, an LDAP or Kerberos result, a TLS alert
	pktTrigTCP      = "tcp"      // a reset, a refused connection, retransmissions per second
	pktTrigSlow     = "slow"     // an exchange of a protocol over a threshold
	pktTrigText     = "text"     // a message matches a filter (8.9)
	pktTrigLog      = "log"      // the node's server log gets a matching line
	pktTrigQueryRun = "queryrun" // a Query Runner run's evidence trigger or first card error
)

// pktTrigger is one condition that ends (or marks) a flight recording.
type pktTrigger struct {
	Kind string `json:"kind"`
	// error: Proto (mysql, postgres, mongodb, valkey, ldap, kerberos, tls) and Class or
	// Code; any of them empty matches any.
	Proto string `json:"proto,omitempty"`
	Class string `json:"class,omitempty"` // an engine's error class, e.g. "40P01", "NotWritablePrimary"
	Code  string `json:"code,omitempty"`  // a code or result number: "1045", "49", "KDC_ERR_C_PRINCIPAL_UNKNOWN"
	// tcp: Event is reset, refused or retrans; PerSecond is the retransmission threshold.
	Event     string `json:"event,omitempty"`
	PerSecond int    `json:"perSecond,omitempty"`
	// slow: an exchange of Proto (and Op, when given) taking longer than ThresholdMs.
	Op          string  `json:"op,omitempty"`
	ThresholdMs float64 `json:"thresholdMs,omitempty"`
	// text: a filter in the page's filter language (8.9).
	Filter string `json:"filter,omitempty"`
	// log: a regular expression over the server log of Node (a tapped node).
	Pattern string      `json:"pattern,omitempty"`
	Node    *pktNodeRef `json:"node,omitempty"`
	// queryrun: the run whose evidence trigger or first card error fires this one.
	RunID string `json:"runId,omitempty"`
}

// pktValidateRecorder checks a ring and its triggers.
func pktValidateRecorder(ring *pktRing, triggers []pktTrigger) error {
	if ring == nil {
		return fmt.Errorf("triggers need a ring: how many seconds to keep before one fires")
	}
	if ring.Seconds < 5 || ring.Seconds > pktMaxSeconds {
		return fmt.Errorf("ring: keep between 5 and %d seconds", pktMaxSeconds)
	}
	if ring.AfterS < 0 || ring.AfterS > 600 {
		return fmt.Errorf("ring: afterS is 0 to 600 seconds")
	}
	if ring.MaxHits < 0 || ring.MaxHits > 100 {
		return fmt.Errorf("ring: maxHits is 0 to 100")
	}
	if ring.Rearm && ring.MaxHits < 1 {
		return fmt.Errorf("ring: re-arming needs maxHits, 1 to 100: how many hits to keep before the recording ends")
	}
	if len(triggers) == 0 {
		return fmt.Errorf("a ring needs at least one trigger")
	}
	if len(triggers) > 16 {
		return fmt.Errorf("at most 16 triggers")
	}
	for i, t := range triggers {
		field := fmt.Sprintf("triggers[%d]", i)
		switch t.Kind {
		case pktTrigError:
			if t.Proto == "" && t.Class == "" && t.Code == "" {
				return fmt.Errorf("%s: an error trigger names a protocol, a class or a code", field)
			}
		case pktTrigTCP:
			switch t.Event {
			case "reset", "refused":
			case "retrans":
				if t.PerSecond <= 0 {
					return fmt.Errorf("%s: retransmissions need perSecond above 0", field)
				}
			default:
				return fmt.Errorf("%s: event is reset, refused or retrans", field)
			}
		case pktTrigSlow:
			if t.Proto == "" || t.ThresholdMs <= 0 {
				return fmt.Errorf("%s: a slow trigger names a protocol and a threshold in ms", field)
			}
		case pktTrigText:
			if strings.TrimSpace(t.Filter) == "" || len(t.Filter) > 500 {
				return fmt.Errorf("%s: a text trigger needs a filter of at most 500 characters", field)
			}
		case pktTrigLog:
			if t.Node == nil || t.Node.NodeID == "" {
				return fmt.Errorf("%s: a log trigger names the node whose log it reads", field)
			}
			if _, err := regexp.Compile(t.Pattern); err != nil || t.Pattern == "" || len(t.Pattern) > 500 {
				return fmt.Errorf("%s: pattern is not a regular expression of at most 500 characters", field)
			}
		case pktTrigQueryRun:
			if t.RunID == "" {
				return fmt.Errorf("%s: a Query Runner trigger names the run", field)
			}
		default:
			return fmt.Errorf("%s: kind is error, tcp, slow, text, log or queryrun", field)
		}
	}
	return nil
}
