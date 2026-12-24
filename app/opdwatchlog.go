package main

import (
	"regexp"
	"strconv"
	"strings"
)

// opdwatchlog.go: an operator's log line as the debugger reads it.
//
// k8sReadLine knows the formats: the console one with JSON at the end (the Percona operators), one
// JSON object a line (LOG_STRUCTURED=true, CloudNativePG) and key=value (Crunchy). What is added here
// is the reconcile's own keys, stack traces folded into the line they belong to, where an error came
// from, and an error's text with its variable parts removed. Everything kept is masked.

const (
	opdwRawMax   = 6000 // characters of one line kept, its stack trace included
	opdwValueMax = 1500
	opdwTraceMax = 24 << 10
)

// opdwLine is a line with what only the watcher needs of it.
type opdwLine struct {
	opdLogLine
	kind   string // the kind the controller reconciles
	pod    string // ns/name of the pod that wrote it
	source string // "Starting EventSource": the kind that is watched
	trace  string // the error's stack trace, from its own field
	tail   string // the one on the lines after it
	open   bool   // the lines of a stack trace may follow
	same   string // key's, worked out once
}

// failed says whether the line is about something that went wrong. An operator that goes on after an
// error writes it at the info level as often as not, with the error beside it:
// "reconcile replication error", {"err": "…"}.
func (l *opdwLine) failed() bool {
	return l.Level == k8sLevelError || l.Level != k8sLevelDebug && l.Err != ""
}

// key is the message without what differs from pass to pass.
func (l *opdwLine) key() string {
	if l.same == "" {
		l.same = opdwErrorKey(l.Msg)
	}
	return l.same
}

// opdwReadLine reads one line. ns is when the kubelet got it.
func opdwReadLine(ns int64, text string) opdwLine {
	r := k8sReadLine(text)
	l := opdwLine{opdLogLine: opdLogLine{At: ns / 1e6, Level: orDefault(r.level, k8sLevelInfo)}}
	if r.json == nil {
		l.Raw = opdwCut(k8sMaskLine(text), opdwRawMax)
		l.Msg = opdwCut(l.Raw, 400)
		l.open = strings.HasPrefix(text, "panic:") || strings.HasPrefix(text, "goroutine ")
		return l
	}
	l.Msg = opdwCut(k8sMaskLine(r.json.Message), 1000)
	once := map[string]bool{}
	first := func(k string) bool { was := once[k]; once[k] = true; return !was }
	ns1, name := "", ""
	var rest []k8sLogField
	for _, f := range r.json.Fields {
		// A key can be there twice: the first is the controller's own, a later one the message's.
		switch {
		case f.K == "controller" && first(f.K):
			l.Controller = f.V
		case f.K == "controllerKind" && first(f.K):
			l.kind = f.V
		case f.K == "controllerGroup" && first(f.K):
		case f.K == "reconcileID" && first(f.K):
			l.ReconcileID = f.V
		case f.K == "logger" && first(f.K):
			l.Logger = f.V
		case f.K == "caller" && first(f.K):
			l.Caller = f.V
		case f.K == "source" && strings.HasPrefix(f.V, "kind source: "):
			l.source = f.V[strings.LastIndexAny(f.V, ".* ")+1:]
		case f.K == "errorVerbose" || f.K == "stacktrace":
			// pkg/errors' own trace says where the error was made; zap's only who logged it.
			if l.trace == "" || f.K == "errorVerbose" {
				l.trace = opdwCut(f.V, opdwTraceMax)
			}
		case (f.K == "namespace" || f.K == "Request.Namespace") && first("namespace"):
			ns1 = f.V
			rest = append(rest, f)
		case (f.K == "name" || f.K == "Request.Name") && first("name"):
			name = f.V
			rest = append(rest, f)
		default:
			rest = append(rest, f)
		}
	}
	for _, f := range rest {
		if l.kind != "" && f.K == l.kind {
			// {"name":"cluster1","namespace":"default"}, or ns/name.
			if keys, vals, ok := k8sOrderedJSON(f.V); ok {
				for i, k := range keys {
					if k == "name" && name == "" {
						name = k8sJSONText(vals[i])
					} else if k == "namespace" && ns1 == "" {
						ns1 = k8sJSONText(vals[i])
					}
				}
			} else if a, b, ok := strings.Cut(f.V, "/"); ok && name == "" {
				ns1, name = a, b
			}
			continue
		}
		v := opdwCut(f.V, opdwValueMax)
		if k8sHoldsSecret(f.K) && !k8sNoSecret(f.K, f.V) {
			v = k8sMasked
		} else {
			v = k8sMaskLine(v)
		}
		if (f.K == "error" || f.K == "err") && l.Err == "" {
			l.Err = v
			if f.K == "error" {
				continue
			}
		}
		l.KV = append(l.KV, opdNamed{Name: f.K, Value: v})
	}
	if l.Controller == "" {
		// The manager's own servers name themselves: {"name": "health probe"}.
		name = ""
	}
	// The controller's own namespace and name are said once, in Object.
	if name != "" {
		l.Object = strings.TrimPrefix(ns1+"/"+name, "/")
		drop := map[string]string{"namespace": ns1, "name": name, "Request.Namespace": ns1, "Request.Name": name}
		kv := l.KV[:0]
		for _, f := range l.KV {
			if v, ok := drop[f.Name]; ok && v == f.Value {
				delete(drop, f.Name)
				continue
			}
			kv = append(kv, f)
		}
		l.KV = kv
	}
	raw := text
	if i := strings.Index(raw, `, "errorVerbose": "`); i > 0 {
		raw = raw[:i] + "}"
	} else if i := strings.Index(raw, `,"stacktrace":"`); i > 0 {
		raw = raw[:i] + "}"
	}
	l.Raw = opdwCut(k8sMaskLine(raw), opdwRawMax)
	l.open = l.Level == k8sLevelError || r.level == "" && l.Err != ""
	return l
}

func opdwCut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

var opdwGoFunc = regexp.MustCompile(`^(?:[\w.\-~%]+/)*[\w\-.]+\.(?:\(\*?[^()]+\)\.)?[\w.\[\]·]+(?:\(.*\))?$`)

// opdwTraceLine says whether a line is one of a Go stack trace.
func opdwTraceLine(text string) bool {
	if text == "" {
		return false
	}
	if text[0] == '\t' {
		return true
	}
	return !strings.Contains(text, " ") && strings.Contains(text, ".") && opdwGoFunc.MatchString(text) ||
		strings.HasPrefix(text, "created by ") || strings.HasPrefix(text, "goroutine ") && strings.HasSuffix(text, "]:")
}

// opdwFolder puts the lines of one pod in order and a stack trace into the line above it.
type opdwFolder struct{ last *opdwLine }

// take reads a line. It is nil when the line became part of the one before it.
func (f *opdwFolder) take(ns int64, text string) *opdwLine {
	if f.last != nil && f.last.open {
		if text == "" {
			return nil
		}
		if opdwTraceLine(text) {
			if len(f.last.Raw) < opdwRawMax {
				f.last.Raw += "\n" + k8sMaskLine(text)
			}
			if len(f.last.tail) < opdwTraceMax {
				f.last.tail += text + "\n"
			}
			return nil
		}
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}
	l := opdwReadLine(ns, text)
	f.last = &l
	return f.last
}

// ---------------------------------------------------------------- where an error came from

type opdwOrigin struct {
	Step string // the function Reconcile called
	Func string // the operator's function the error was made in, as Delve takes it
	File string
	Line int
}

var (
	opdwPathLine = regexp.MustCompile(`^\t(\S+):(\d+)(?: |$)`)
	opdwOwnRoot  = regexp.MustCompile(`^/go/src/[^/]+/[^/]+/[^/]+/`)
	opdwGenerics = regexp.MustCompile(`\[\.\.\.\]|\[go\.shape[^\]]*\]`)
)

// opdwOriginOf reads the first stack of a trace: pkg/errors prints the innermost error first.
func opdwOriginOf(trace string) (o opdwOrigin) {
	lines := strings.Split(trace, "\n")
	above := "" // the own function called by the one being read
	for i := 0; i+1 < len(lines); i++ {
		m := opdwPathLine.FindStringSubmatch(lines[i+1])
		if m == nil || lines[i] == "" || lines[i][0] == '\t' {
			if above != "" && !strings.HasPrefix(lines[i], "\t") {
				return o // the next stack: a wrapper's
			}
			continue
		}
		fn, file := opdwGenerics.ReplaceAllString(lines[i], ""), m[1]
		i++
		if strings.Contains(file, "pkg/mod/") || strings.HasPrefix(file, "/usr/local/go/") || strings.Contains(fn, "sigs.k8s.io/controller-runtime/") ||
			!strings.Contains(file, "/") || strings.HasPrefix(fn, "runtime.") {
			if above != "" && o.Step != "" {
				return o
			}
			continue
		}
		fn = fn[strings.LastIndexByte(fn, '/')+1:]
		if cut := strings.Index(fn, "("); cut > 0 && !strings.HasPrefix(fn[cut:], "(*") {
			fn = fn[:cut] // a panic's trace has the arguments
		}
		if o.Func == "" {
			o.Func, o.File = fn, opdwOwnRoot.ReplaceAllString(file, "")
			o.Line, _ = strconv.Atoi(m[2])
		}
		last := fn[strings.LastIndexByte(fn, '.')+1:]
		if last == "Reconcile" || last == "doReconcile" {
			if o.Step == "" {
				o.Step = above
			}
			if last == "Reconcile" {
				if o.Step == "" {
					o.Step = "Reconcile"
				}
				return o
			}
		}
		above = last
	}
	return o
}

// ---------------------------------------------------------------- an error's text

var (
	// What the MongoDB driver knew of each member at that moment.
	opdwTopology = regexp.MustCompile(`(current topology: )\{.*\}`)
	opdwUUID     = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f-]{20,}\b`)
	opdwAddr     = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`)
	opdwQuoted   = regexp.MustCompile(`"[^"]*"`)
	opdwHex      = regexp.MustCompile(`(?i)\b0x[0-9a-f]+\b`)
	opdwDigits   = regexp.MustCompile(`\d+`)
	opdwSpace    = regexp.MustCompile(`\s+`)
	opdwStamp    = regexp.MustCompile(`\b\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d(?:\.\d+)?(?:Z| ?[+-]\d\d:?\d\d)?`)
)

// opdwErrorKey is an error without what differs from one time to the next: two errors with one key
// are one error. The page's errorKey (lib/opdPasses.js) does the same.
func opdwErrorKey(s string) string {
	s = opdwTopology.ReplaceAllString(s, "${1}{…}")
	s = opdwUUID.ReplaceAllString(s, "<id>")
	s = opdwAddr.ReplaceAllString(s, "<address>")
	s = opdwQuoted.ReplaceAllString(s, `"…"`)
	s = opdwHex.ReplaceAllString(s, "<n>")
	s = opdwDigits.ReplaceAllString(s, "<n>")
	return strings.TrimSpace(opdwSpace.ReplaceAllString(s, " "))
}

// opdwErrorText is the same for a reader: names in quotes stay, without their numbers.
func opdwErrorText(s string) string {
	s = opdwTopology.ReplaceAllString(s, "${1}{…}")
	s = opdwStamp.ReplaceAllString(s, "<time>")
	s = opdwUUID.ReplaceAllString(s, "<id>")
	s = opdwAddr.ReplaceAllString(s, "<address>")
	s = opdwHex.ReplaceAllString(s, "<n>")
	s = opdwDigits.ReplaceAllString(s, "<n>")
	return strings.TrimSpace(opdwSpace.ReplaceAllString(s, " "))
}

// opdwSays is a line as one short sentence: its message and the few values that go with it.
func opdwSays(l *opdLogLine) string {
	var kv []string
	for _, f := range l.KV {
		if len(kv) == 3 || f.Name == "err" || len(f.Value) > 60 || f.Value == "" || strings.HasPrefix(f.Value, "{") || f.Name == "version" {
			continue
		}
		kv = append(kv, f.Name+" "+f.Value)
	}
	s := strings.TrimRight(l.Msg, ". ")
	if len(kv) > 0 {
		s += " (" + strings.Join(kv, ", ") + ")"
	}
	if l.Err != "" && !strings.Contains(s, l.Err) {
		s += ": " + opdwCut(l.Err, 200)
	}
	return s
}
