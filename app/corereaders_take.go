package main

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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

// The record of a collected core is on its analysis client, in /coredumps/<core>.beside/ (the
// collection carries the beside directory there), not on DBCanvas's host: cdt7 on a VM listed an
// abort core as "crash" because only the host path was read. coreTakeRecordsLoad reads every
// record of a client in one exec and keeps them for a while; coreTakeRecordFor looks a core up.

const coreTakeRecordsTTL = 30 * time.Second

type coreTakeRecordsAt struct {
	m  map[string]*coreTakeRecord
	at time.Time
}

var coreTakeRecords sync.Map // container → coreTakeRecordsAt

// A record in one of $D's directories is named by its whole path, one in $M by the core's name.
const coreTakeRecordsScript = `for f in "$M"/*.beside/taken-by.txt $(for d in ${D:-}; do printf '%s ' "$d"/*.beside/taken-by.txt; done); do
  [ -f "$f" ] || continue
  d=${f%/taken-by.txt}
  printf '@@CORE %s\n' "${d#"$M"/}"
  head -c 4096 "$f"
  echo
done`

// parseCoreTakeRecords reads coreTakeRecordsScript's output: core name → record.
func parseCoreTakeRecords(out string) map[string]*coreTakeRecord {
	m := map[string]*coreTakeRecord{}
	for _, part := range strings.Split(out, "@@CORE ")[1:] {
		name, body, _ := strings.Cut(part, "\n")
		name = strings.TrimSuffix(strings.TrimSpace(name), ".beside")
		if name == "" {
			continue
		}
		if r := parseCoreTakeRecord(body); r != nil {
			m[name] = r
		}
	}
	return m
}

// coreTakeRecordsLoad reads the take records on tgt's analysis client, at most every TTL.
func (a *App) coreTakeRecordsLoad(ctx context.Context, tgt gdbTarget) {
	if tgt.ContainerID == "" {
		return
	}
	if v, ok := coreTakeRecords.Load(tgt.ContainerID); ok && time.Since(v.(coreTakeRecordsAt).at) < coreTakeRecordsTTL {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := a.engCtx(ctx).Exec(ctx, tgt.ContainerID, []string{"sh", "-c", coreTakeRecordsScript},
		[]string{"M=" + gdbCoreMount, "D=" + strings.Join(coreTakeRecordDirs(tgt), " ")})
	if err != nil {
		return
	}
	coreTakeRecords.Store(tgt.ContainerID, coreTakeRecordsAt{m: parseCoreTakeRecords(res.Stdout), at: time.Now()})
}

// coreTakeRecordFor is a core's take record: beside it on the host (an upload, a test), else as
// last read from its analysis client.
func coreTakeRecordFor(tgt gdbTarget, core string) *coreTakeRecord {
	if r := readCoreTakeRecord(coreFileOf(tgt, core)); r != nil {
		return r
	}
	if v, ok := coreTakeRecords.Load(tgt.ContainerID); ok {
		m := v.(coreTakeRecordsAt).m
		if r := m[core]; r != nil {
			return r
		}
		// not linked in yet: by its directory (two servers' cores can have one file name)
		dir, file := coreFileOf(tgt, core)
		if rel, err := coreHelperRel(path.Join(dir, file)); tgt.Hidden && err == nil {
			return m[coreHelperRoot+"/"+rel]
		}
	}
	return nil
}

// coreTakeRecordOn reads the client's records first when they are not fresh (the verdict).
func (a *App) coreTakeRecordOn(ctx context.Context, tgt gdbTarget, core string) *coreTakeRecord {
	if r := readCoreTakeRecord(coreFileOf(tgt, core)); r != nil {
		return r
	}
	a.coreTakeRecordsLoad(ctx, tgt)
	return coreTakeRecordFor(tgt, core)
}

// coreTakeRecordDirs are the host directories of a hidden client's collected cores, as the client
// sees them under its read-only mount root: a core not yet linked into /coredumps (not analysed
// yet) has its record there.
func coreTakeRecordDirs(tgt gdbTarget) []string {
	if !tgt.Hidden {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, c := range coreHelpers.collected() {
		if c.StackID != tgt.StackID || coreHelperNodeID(coreHelperKeyOf(c)) != tgt.NodeID || c.CoreDir == "" {
			continue
		}
		rel, err := coreHelperRel(c.CoreDir)
		if err != nil || !coreSafePath.MatchString("/"+rel) || seen[rel] {
			continue
		}
		seen[rel] = true
		out = append(out, coreHelperRoot+"/"+rel)
	}
	return out
}
