package main

// pktrectrig.go — the flight recorder's triggers that are not frames (spec 7.7): a line
// in a tapped node's server log, and a Query Runner run's evidence trigger or first card
// error. Both are checked at start (pktRecorderStart: the node is tapped and its log can
// be read, the run exists and is still going) and then on every poll of the ring
// (pktrecorder.go's ringCheck).
//
// The log is followed, not tailed: each poll reads only the bytes written since the last
// one (at most pktLogFollowCap), from the file the server log readers of the Packets page
// use (pktserverlog.go and its engine siblings), or from the journal for a Valkey node
// that logs there. The reader is a variable so the tests can replace the node.

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// pktLogFollowCap bounds what one poll reads of a server log. A log that grows faster is
// read on at the next poll, from where this one stopped.
const pktLogFollowCap = 256 << 10

// pktRecRun is a flight recording's state beyond what the page sees: the segments kept
// per tap, the logs followed and the runs watched.
type pktRecRun struct {
	segs       map[string][]pktRingSliceData // per tap ID, every closed segment in order
	closedHits int                           // hits whose segment is closed
	after      float64                       // frames and events at or before this are in a closed segment
	closed     bool                          // ended on the memory bound: nothing more is kept
	logs       []*pktLogWatch
	runs       []*pktRunWatch
	stop       sync.Once
}

// pktLogWatch follows one log trigger's node.
type pktLogWatch struct {
	trigger     int
	re          *regexp.Regexp
	tap, label  string // the tap's ID and label
	containerID string
	engine      string
	cur         pktLogCursor
	err         string
}

// pktRunWatch listens to one queryrun trigger's run.
type pktRunWatch struct {
	trigger int
	runID   string
	ch      <-chan qrRunEvent
	cancel  func()
}

func (rr *pktRecRun) closeWatches() {
	for _, w := range rr.runs {
		if w.cancel != nil {
			w.cancel()
		}
	}
}

// pktLogCursor is where a followed log was left: the file (and its inode, so a rotation
// is seen) and the offset in it, or the journal's cursor. Off below 0 is "not read yet":
// the first read starts at the end, so only lines written once the recorder is armed
// can fire.
type pktLogCursor struct {
	Path, Ino string
	Off       int64
	Journal   string
	started   bool
}

// pktLogFollow reads the lines added to the node's server log since cur, and moves cur.
var pktLogFollow = func(ctx context.Context, a *App, containerID, engine string, cur *pktLogCursor) ([]string, error) {
	return a.pktLogFollowNode(ctx, containerID, engine, cur)
}

// pktQueryRunWatch subscribes to a Query Runner run (queryrun_pktwatch.go).
var pktQueryRunWatch = qrWatchRun

// pktRecorderStart checks what the log and queryrun triggers need from the capture and
// sets up following each log from its current end. Called by handlePktStart once the
// taps are resolved, before any starts; an error refuses the capture.
func (a *App) pktRecorderStart(ctx context.Context, c *pktCapture) error {
	if err := pktCoreAtHitCheck(c); err != nil {
		return err
	}
	rr := &pktRecRun{segs: map[string][]pktRingSliceData{}}
	for i, t := range c.triggers {
		switch t.Kind {
		case pktTrigLog:
			var tap *pktTap
			for _, tp := range c.Taps {
				if tp.NodeID == t.Node.NodeID && (t.Node.StackID == 0 || tp.StackID == t.Node.StackID) {
					tap = tp
					break
				}
			}
			if tap == nil {
				return fmt.Errorf("triggers[%d]: the log trigger reads the server log of a node this capture taps; %s is not one of them", i, t.Node.NodeID)
			}
			if _, _, err := pktLogFollowPaths(tap.Engine); err != nil {
				return fmt.Errorf("triggers[%d]: %s: %v", i, tap.Label, err)
			}
			re, err := regexp.Compile(t.Pattern)
			if err != nil {
				return fmt.Errorf("triggers[%d]: pattern is not a regular expression", i)
			}
			w := &pktLogWatch{trigger: i, re: re, tap: tap.ID, label: tap.Label, containerID: tap.containerID,
				engine: tap.Engine, cur: pktLogCursor{Off: -1}}
			if _, err := pktLogFollow(ctx, a, w.containerID, w.engine, &w.cur); err != nil {
				return fmt.Errorf("triggers[%d]: cannot read the server log of %s: %v", i, tap.Label, err)
			}
			rr.logs = append(rr.logs, w)
		case pktTrigQueryRun:
			// Checked now, subscribed once the taps listen (pktRecorderArm).
			_, cancel, err := pktQueryRunWatch(t.RunID)
			if err != nil {
				return fmt.Errorf("triggers[%d]: %v", i, err)
			}
			cancel()
		}
	}
	c.recRun = rr
	return nil
}

// pktRecorderArm subscribes to the queryrun triggers' runs once every tap listens, and
// lets go of them when the capture's context ends. Called by handlePktStart just before
// pktRunTaps; nothing for a capture without a recorder.
func (a *App) pktRecorderArm(ctx context.Context, c *pktCapture) {
	if c.ring == nil {
		return
	}
	c.mu.Lock()
	rr := c.recState()
	triggers := c.triggers
	c.mu.Unlock()
	var runs []*pktRunWatch
	for i, t := range triggers {
		if t.Kind != pktTrigQueryRun {
			continue
		}
		ch, cancel, err := pktQueryRunWatch(t.RunID)
		if err != nil {
			c.recNote(fmt.Sprintf("trigger %d: %v", i+1, err))
			continue
		}
		runs = append(runs, &pktRunWatch{trigger: i, runID: t.RunID, ch: ch, cancel: cancel})
	}
	c.mu.Lock()
	rr.runs = runs
	c.mu.Unlock()
	if len(runs) > 0 {
		go func() {
			<-ctx.Done()
			rr.stop.Do(rr.closeWatches)
		}()
	}
}

// pktLogFollowPaths is where the engine's server log is, as the Packets page's log
// readers look for it, and the journal units for Valkey.
func pktLogFollowPaths(engine string) (paths, units []string, err error) {
	switch engine {
	case pktEngineMySQL:
		return pktServerLogPaths, nil, nil
	case pktEnginePostgres:
		return pktPGLogPaths, nil, nil
	case pktEngineMongoDB:
		return pktMongoLogPaths, nil, nil
	case pktEngineValkey:
		return pktValkeyLogPaths, pktValkeyLogUnits, nil
	}
	return nil, nil, fmt.Errorf("the node has no server log the recorder can follow (a MySQL, PostgreSQL, MongoDB or Valkey node has)")
}

// pktLogFollowScript prints the log's path, inode and the offset read from, a "--" line,
// then at most CAP bytes from there. OFF below 0 reads nothing and reports the end; a
// different file or inode, or a file shorter than OFF (rotated, truncated), is read from
// its start. A Valkey node without a log file is read from the journal after CURSOR.
const pktLogFollowScript = `found=""
for pat in $PATHS; do
  f=$(ls -1t $pat 2>/dev/null | head -n 1)
  if [ -n "$f" ] && [ -f "$f" ] && [ -r "$f" ]; then found="$f"; break; fi
done
if [ -n "$found" ]; then
  size=$(stat -c %s "$found"); ino=$(stat -c %i "$found")
  off="$OFF"
  if [ "$off" -lt 0 ]; then off=$size
  elif [ "$found" != "$LAST" ] || [ "$ino" != "$LASTINO" ] || [ "$size" -lt "$off" ]; then off=0; fi
  echo "PATH=$found"; echo "INO=$ino"; echo "OFF=$off"; echo "--"
  tail -c +$((off+1)) "$found" | head -c "$CAP"
  exit 0
fi
if [ -n "$UNITS" ] && command -v journalctl >/dev/null 2>&1; then
  for unit in $UNITS; do
    if journalctl -u "$unit" -n 1 --no-pager >/dev/null 2>&1; then
      echo "PATH=journal:$unit"; echo "--"
      if [ -z "$CURSOR" ]; then
        journalctl -u "$unit" -n 1 --no-pager -o short --show-cursor 2>/dev/null | tail -n 1
      else
        journalctl -u "$unit" --after-cursor="$CURSOR" --no-pager -o short --show-cursor 2>/dev/null | tail -n 2000 | tail -c "$CAP"
      fi
      exit 0
    fi
  done
fi
echo "no readable server log found (tried: $PATHS)" >&2
exit 1`

// pktLogFollowNode runs pktLogFollowScript on the node.
func (a *App) pktLogFollowNode(ctx context.Context, containerID, engine string, cur *pktLogCursor) ([]string, error) {
	paths, units, err := pktLogFollowPaths(engine)
	if err != nil {
		return nil, err
	}
	res, err := a.engCtx(ctx).Exec(ctx, containerID, []string{"bash", "-c", pktLogFollowScript}, []string{
		"PATHS=" + strings.Join(paths, " "), "UNITS=" + strings.Join(units, " "),
		"OFF=" + strconv.FormatInt(cur.Off, 10), "LAST=" + cur.Path, "LASTINO=" + cur.Ino,
		"CURSOR=" + cur.Journal, "CAP=" + strconv.Itoa(pktLogFollowCap),
	})
	if err != nil {
		return nil, err
	}
	if res.Code != 0 {
		return nil, fmt.Errorf("%s", strings.TrimSpace(res.Stderr+res.Stdout))
	}
	return pktLogFollowParse(res.Stdout, cur), nil
}

// pktLogFollowParse reads pktLogFollowScript's output, moves cur past the whole lines
// returned and returns them. A line cut by the byte cap is read whole at the next poll,
// unless the cap holds no line end at all.
func pktLogFollowParse(out string, cur *pktLogCursor) []string {
	head, body, ok := strings.Cut(out, "--\n")
	if !ok {
		return nil
	}
	first := !cur.started
	cur.started = true
	var off int64
	path, ino := "", ""
	for _, l := range strings.Split(head, "\n") {
		switch {
		case strings.HasPrefix(l, "PATH="):
			path = strings.TrimPrefix(l, "PATH=")
		case strings.HasPrefix(l, "INO="):
			ino = strings.TrimPrefix(l, "INO=")
		case strings.HasPrefix(l, "OFF="):
			off, _ = strconv.ParseInt(strings.TrimPrefix(l, "OFF="), 10, 64)
		}
	}
	if strings.HasPrefix(path, "journal:") {
		if cur.Path != path {
			cur.Journal = ""
		}
		cur.Path, cur.Ino, cur.Off = path, "", 0
		var lines []string
		for _, l := range strings.Split(body, "\n") {
			if c, ok := strings.CutPrefix(l, "-- cursor: "); ok {
				cur.Journal = strings.TrimSpace(c)
				continue
			}
			if l == "" || strings.HasPrefix(l, "-- ") {
				continue
			}
			lines = append(lines, l)
		}
		if first {
			return nil
		}
		return lines
	}
	consumed := strings.LastIndexByte(body, '\n') + 1
	if consumed == 0 && len(body) >= pktLogFollowCap {
		consumed = len(body)
	}
	cur.Path, cur.Ino, cur.Off = path, ino, off+int64(consumed)
	if consumed == 0 || first {
		return nil
	}
	return strings.Split(strings.TrimSuffix(body[:consumed], "\n"), "\n")
}

// pktLogLineTS is when a log line says it was written, or now when it says nothing the
// engine's reader can parse, or something too far from now to be the same clock (a
// Valkey log in local time read as UTC).
func pktLogLineTS(line, engine string, now float64) float64 {
	es := pktAppendLogLine(nil, line, engine)
	if len(es) > 0 && es[0].TS > 0 && math.Abs(es[0].TS-now) < 600 {
		return es[0].TS
	}
	return now
}
