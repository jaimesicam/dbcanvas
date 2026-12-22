package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// corereaders_take.go — the take record DBCanvas writes beside a core it aborted (taken-by.txt,
// coretake.go's coreAbortScript): who sent the signal, to which process, and when. The listing
// calls such a core "abort" (not "crash"), the verdict names DBCanvas as the sender even when the
// server's handler re-raised the signal and the core says "sent by itself", and the moment the
// signal was sent bounds the core's time from below.

type coreTakeRecord struct {
	By, Kind string
	PID      int64     // the process the signal was sent to
	Sender   int64     // the shell that sent it
	At       time.Time // when it was sent (sent_ms after the kill, else at= before it, whole seconds)
	Precise  bool      // At is the millisecond stamp taken right after the kill
}

func (r *coreTakeRecord) isAbort() bool {
	return r != nil && r.By == "dbcanvas" && r.Kind == "abort"
}

// parseCoreTakeRecord reads taken-by.txt's key=value lines.
func parseCoreTakeRecord(text string) *coreTakeRecord {
	r := &coreTakeRecord{}
	var atS, sentMs int64
	for _, ln := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(ln), "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		n, _ := strconv.ParseInt(v, 10, 64)
		switch k {
		case "by":
			r.By = v
		case "kind":
			r.Kind = v
		case "pid":
			r.PID = n
		case "sender":
			r.Sender = n
		case "at":
			atS = n
		case "sent_ms":
			sentMs = n
		}
	}
	switch {
	case sentMs > 1e12:
		r.At, r.Precise = time.UnixMilli(sentMs).UTC(), true
	case atS > 1e9:
		r.At = time.Unix(atS, 0).UTC()
	}
	if r.By == "" {
		return nil
	}
	return r
}

// readCoreTakeRecord is the record beside core in dir (dir/core.beside/taken-by.txt), or nil.
func readCoreTakeRecord(dir, core string) *coreTakeRecord {
	if dir == "" || core == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dir, core+".beside", "taken-by.txt"))
	if err != nil || len(b) > 4096 {
		return nil
	}
	return parseCoreTakeRecord(string(b))
}

// coreAbortWriteSlack: how long after DBCanvas's SIGABRT the core is at most taken when nothing
// else bounds it from above (the server's handler prints its stack trace, then re-raises).
const coreAbortWriteSlack = 30 * time.Second

const coreTakeSenderName = "DBCanvas, the abort take"

// coreTakeTimeEnvelope is the record's moment as a time bound, cited to any.process (the reader
// that reads the record beside the core): the core was taken after DBCanvas sent the signal, and
// when no reader gives an upper bound, within coreAbortWriteSlack of it.
func coreTakeTimeEnvelope(t *coreTakeRecord, envs []*coreEnvelope) *coreEnvelope {
	if !t.isAbort() || t.At.IsZero() {
		return nil
	}
	how := "DBCanvas sent SIGABRT (taken-by.txt beside the core)"
	if !t.Precise {
		how = "DBCanvas was about to send SIGABRT (taken-by.txt beside the core, whole seconds)"
	}
	e := &coreEnvelope{Reader: "any.process", Time: []coreTimeBound{{Bound: "lower", TS: t.At.Format(coreTSLayout), Source: how}}}
	hasUpper := false
	for _, x := range envs {
		for _, b := range x.timeOrNil() {
			hasUpper = hasUpper || b.Bound == "upper" || b.Bound == "point"
		}
	}
	if !hasUpper {
		e.Time = append(e.Time, coreTimeBound{Bound: "upper", TS: t.At.Add(coreAbortWriteSlack).Format(coreTSLayout),
			Source: "DBCanvas's SIGABRT + 30 s for the server's handler and the core's writing"})
	}
	return e
}

func (e *coreEnvelope) timeOrNil() []coreTimeBound {
	if e == nil {
		return nil
	}
	return e.Time
}
