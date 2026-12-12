package main

// What the log adds to a finding the metrics made.
//
// The metrics time an event and measure its cost; they cannot say what it was. A process
// that stops shows as samples that end, and whether it was shut down, crashed or was
// killed is in the last lines of its log, or in their absence. A rate of failed commands
// is a number; the log has their names. This file reads just those lines, for just the
// findings that need them.

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
	"time"
)

// mlLineTime reads the time a structured log line was written, or 0.
func mlLineTime(line []byte) float64 {
	i := bytes.Index(line, []byte(`"$date":"`))
	if i < 0 || i > 40 {
		return 0
	}
	rest := line[i+9:]
	j := bytes.IndexByte(rest, '"')
	if j < 19 || j > 40 {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, string(rest[:j]))
	if err != nil {
		return 0
	}
	return float64(t.UnixNano()) / 1e9
}

// mlStart is one "MongoDB starting" line and how the process before it ended.
type mlStart struct {
	At float64 // the new process's first line
	// LastBefore is the time of the last line the previous process wrote, 0 when this is
	// the log's first start.
	LastBefore float64
	// Clean is true when the lines before it are a shutdown; Signal names what asked for
	// it when the log says; Fatal when the last lines include a fatal assertion.
	Clean  bool
	Signal string
	Fatal  bool
}

// mlStarts finds every process start in a log.
func mlStarts(raw []byte) []mlStart {
	var out []mlStart
	marker := []byte(`"id":4615611,`)
	var recent [][]byte // the last lines seen, newest last
	for len(raw) > 0 {
		nl := bytes.IndexByte(raw, '\n')
		line := raw
		if nl >= 0 {
			line, raw = raw[:nl], raw[nl+1:]
		} else {
			raw = nil
		}
		if len(line) == 0 {
			continue
		}
		if bytes.Contains(line, marker) {
			s := mlStart{At: mlLineTime(line)}
			for k := len(recent) - 1; k >= 0; k-- {
				l := recent[k]
				// A new process writes a few lines before it announces itself; they are
				// its own, not the end of the one before.
				lt := mlLineTime(l)
				if lt == 0 || lt > s.At-1.5 {
					continue
				}
				if s.LastBefore == 0 {
					s.LastBefore = lt
				}
				switch {
				case bytes.Contains(l, []byte(`shutdown complete`)) || bytes.Contains(l, []byte(`"msg":"Shutting down`)) || bytes.Contains(l, []byte(`Shutdown: `)):
					s.Clean = true
				case bytes.Contains(l, []byte(`Received signal`)):
					s.Clean = true
					if i := bytes.Index(l, []byte(`"signalName":"`)); i >= 0 {
						rest := l[i+14:]
						if j := bytes.IndexByte(rest, '"'); j > 0 && j < 40 {
							s.Signal = string(rest[:j])
						}
					}
				case bytes.Contains(l, []byte(`"s":"F"`)):
					s.Fatal = true
				}
			}
			out = append(out, s)
			recent = recent[:0]
		}
		if len(recent) == 60 {
			copy(recent, recent[1:])
			recent = recent[:59]
		}
		recent = append(recent, line)
	}
	return out
}

// mlErrNames counts the errors operations ended with, by name, in [from, to].
func mlErrNames(raw []byte, from, to float64) map[string]int {
	out := map[string]int{}
	key := []byte(`"errName":"`)
	for len(raw) > 0 {
		nl := bytes.IndexByte(raw, '\n')
		line := raw
		if nl >= 0 {
			line, raw = raw[:nl], raw[nl+1:]
		} else {
			raw = nil
		}
		i := bytes.Index(line, key)
		if i < 0 {
			continue
		}
		t := mlLineTime(line)
		if t < from || t > to {
			continue
		}
		rest := line[i+len(key):]
		if j := bytes.IndexByte(rest, '"'); j > 0 && j < 80 {
			out[string(rest[:j])]++
		}
	}
	return out
}

// mdLogRaw is a process's log as it was read, or nil.
func (ws *mdWorkspace) logRaw(n *mdNode) []byte {
	if ws.LogBundle == "" || n.LogSrc < 0 {
		return nil
	}
	rec := lsGet(ws.LogBundle)
	if rec == nil {
		return nil
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return rec.raw[n.LogSrc]
}

// mdLogJoin adds what each process's log says to the findings about it.
func mdLogJoin(ws *mdWorkspace, fs []fdFinding) {
	starts := map[string][]mlStart{}
	for i := range fs {
		f := &fs[i]
		if f.Rule != "restart" && f.Rule != "errors" {
			continue
		}
		var node *mdNode
		for k := range ws.Nodes {
			if ws.Nodes[k].Label == f.Node {
				node = &ws.Nodes[k]
			}
		}
		if node == nil {
			continue
		}
		raw := ws.logRaw(node)
		if raw == nil {
			continue
		}
		switch f.Rule {
		case "restart":
			ss, ok := starts[node.Key]
			if !ok {
				ss = mlStarts(raw)
				starts[node.Key] = ss
			}
			for _, s := range ss {
				if s.At < f.From-5 || s.At > f.To+5 || s.LastBefore == 0 {
					continue
				}
				down := s.At - s.LastBefore
				switch {
				case s.Clean:
					how := "an orderly shutdown"
					if s.Signal != "" {
						how += " (" + s.Signal + ")"
					}
					f.Title = "mongod was shut down at " + fgClock(s.LastBefore) + " and started again at " + fgClock(s.At) + " (" + fgDur(down) + " down)"
					f.Detail = "Its log shows " + how + ", the last line at " + fgClock(s.LastBefore) + ", and a new process at " + fgClock(s.At) + ". Somebody or something stopped it on purpose."
				case s.Fatal:
					f.Title = "mongod crashed at " + fgClock(s.LastBefore) + " and was started again at " + fgClock(s.At) + " (" + fgDur(down) + " down)"
					f.Detail = "Its log ends with a fatal assertion at " + fgClock(s.LastBefore) + ": the server stopped itself. The lines just before " + fgClock(s.LastBefore) + " in the Logs tab say what it could not continue from."
				default:
					// Killed mid-work, it wrote nothing at the end: the last thing it is
					// known to have done, in its log or its samples, is the earliest it
					// can have died.
					last := s.LastBefore
					if f.From > last && f.From < s.At {
						last = f.From
					}
					f.Title = "mongod was killed shortly after " + fgClock(last) + " and started again at " + fgClock(s.At) + " (about " + fgDur(s.At-last) + " down)"
					f.Detail = "Its log stops in the middle of ordinary work at " + fgClock(s.LastBefore) + ", with no shutdown line and no assertion, and the next line is a new process at " + fgClock(s.At) + ". A process that ends without a word was killed from outside: kill -9, or the kernel's OOM killer. When exactly is not recorded by the process itself; the other members' loss of contact with it is the closest witness."
					s.LastBefore = last
				}
				f.From = s.LastBefore
				f.Confidence = "measured"
				break
			}
		case "errors":
			names := mlErrNames(raw, f.From, f.To)
			if len(names) == 0 {
				continue
			}
			type kv struct {
				n string
				c int
			}
			var top []kv
			for n, c := range names {
				top = append(top, kv{n, c})
			}
			sort.Slice(top, func(a, b int) bool { return top[a].c > top[b].c })
			var parts []string
			for k, t := range top {
				if k == 4 {
					break
				}
				parts = append(parts, fmt.Sprintf("%s ×%d", t.n, t.c))
			}
			f.Detail = strings.TrimSpace(f.Detail + " The log names the slow ones among them: " + strings.Join(parts, ", ") + ".")
		}
	}
}
