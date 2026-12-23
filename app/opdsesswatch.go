package main

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// opdsesswatch.go: stop when a value changes. The processor watches a few bytes of memory and halts a
// thread that writes to them. Three things keep that from being an answer by itself:
//
//   - the value is a variable of a function, so it is found again by the goroutine and by how far up
//     its stack the function is, not by the frame's number, which changes with every call;
//   - on arm64 the thread halts before it writes, and the same bytes are written over with the same
//     value now and then (Go moves a stack that has to grow). So the instruction is run, and only a
//     value that reads differently is a stop;
//   - on arm64 a write wider than the watched bytes (a pair of registers, a block that is cleared)
//     reports where the write begins. Delve does not find its watch by that address and gives the
//     command up with an error. The operator stands still all the same: see watchMissed.

type opdWatchAt struct {
	g    int64
	fn   string
	up   int // the function's place in the stack, counted from the goroutine's first
	text string
}

var opdWatchMissRE = regexp.MustCompile(`could not find hardware breakpoint for address (?:0x)?([0-9a-f]+)`)

// opdWatchCovers says whether a write that begins at an address can have touched the watched bytes. The
// widest one clears a block of 64.
func opdWatchCovers(write, watched uint64) bool { return write <= watched && watched-write < 64 }

// watchScope finds the function that holds the value, and notes it the first time.
func (s *opdSession) watchScope(ctx context.Context, c *dlvClient, m *opdMarker) (dlvScope, error) {
	if m.at == nil || m.Frame != nil {
		s.mu.Lock()
		stop := s.stop
		s.mu.Unlock()
		i := 0
		if m.Frame != nil {
			i = *m.Frame
		}
		if stop == nil || i < 0 || i >= len(stop.Frames) {
			return dlvScope{}, errors.New("a value can only be watched from a stop, in a function that has it")
		}
		m.at = &opdWatchAt{g: stop.Goroutine, fn: stop.Frames[i].Name, up: len(stop.Frames) - i}
		m.Frame = nil
		return dlvScope{GoroutineID: stop.Goroutine, Frame: i}, nil
	}
	fr, err := c.stacktrace(ctx, m.at.g, opdStackDepth, nil)
	if err != nil {
		return dlvScope{}, err
	}
	i := len(fr) - m.at.up
	if i < 0 || i >= len(fr) || fr[i].fn() != m.at.fn {
		return dlvScope{}, errors.New("the function that holds the value has returned")
	}
	return dlvScope{GoroutineID: m.at.g, Frame: i}, nil
}

func (s *opdSession) watchText(ctx context.Context, c *dlvClient, sc dlvScope, expr string) string {
	v, err := c.eval(ctx, sc, expr, opdLoadFrame)
	if err != nil {
		return "?"
	}
	r := opdRead(v, s.readOpts())
	if r.Nil {
		return "nil"
	}
	return opdShortText(orDefault(r.Text, r.Raw))
}

func (s *opdSession) placeWatch(ctx context.Context, c *dlvClient, m *opdMarker) (dlvBreakpoint, error) {
	sc, err := s.watchScope(ctx, c, m)
	if err != nil {
		return dlvBreakpoint{}, err
	}
	bp, err := c.createWatchpoint(ctx, sc, m.Watch)
	if err == nil {
		m.at.text = s.watchText(ctx, c, sc, m.Watch)
	}
	return bp, err
}

// watchHit runs the instruction that writes and compares. It returns nil when the value is the same.
func (s *opdSession) watchHit(ctx context.Context, c *dlvClient, m *opdMarker, th *dlvThread) *opdStop {
	stop := &opdStop{Reason: "watch", Marker: m.ID, Goroutine: th.GoroutineID, Detail: m.Watch + " was written"}
	if m.at == nil {
		return stop
	}
	if _, err := c.command(ctx, "switchThread", map[string]any{"threadID": th.ID}); err != nil {
		return stop
	}
	if _, err := c.command(ctx, "stepInstruction", nil); err != nil {
		return stop
	}
	return s.watchCompare(ctx, c, m, stop)
}

func (s *opdSession) watchCompare(ctx context.Context, c *dlvClient, m *opdMarker, stop *opdStop) *opdStop {
	sc, err := s.watchScope(ctx, c, m)
	if err != nil {
		return nil // Delve says by itself when the value goes out of scope
	}
	was, now := m.at.text, s.watchText(ctx, c, sc, m.Watch)
	if was == now {
		return nil
	}
	m.at.text = now
	stop.Detail = m.Watch + " was " + was + ", is " + now
	return stop
}

// watchMissed goes on from the error Delve gives for a write it could not match with a watch. ok says
// that it was one; the stop is nil when the value did not change.
func (s *opdSession) watchMissed(ctx context.Context, c *dlvClient, failed error) (st dlvState, stop *opdStop, ok bool) {
	x := opdWatchMissRE.FindStringSubmatch(failed.Error())
	if x == nil {
		return st, nil, false
	}
	at, _ := strconv.ParseUint(x[1], 16, 64)
	st, err := c.state(ctx)
	if err != nil || st.Exited || st.Running {
		return st, nil, false
	}
	// Where the watches are now: a stack that grew has taken them along.
	where := map[int]uint64{}
	bps, _ := c.listBreakpoints(ctx)
	for _, b := range bps {
		where[b.ID] = b.Addr
		if b.Addr == 0 && len(b.Addrs) > 0 {
			where[b.ID] = b.Addrs[0]
		}
	}
	s.mu.Lock()
	var m *opdMarker
	for id, b := range s.armed {
		if b.m.Watch == "" {
			continue
		}
		if m == nil || opdWatchCovers(at, where[id]) { // one of them it was
			m = b.m
		}
	}
	s.mu.Unlock()
	if m == nil {
		return st, nil, false
	}
	// Off first: the thread would halt at the same instruction again.
	s.removeBP(ctx, c, m)
	// Delve does not say which thread it was. The one that runs the function's goroutine can be stepped;
	// one that waits in the kernel cannot, and is not the one that wrote.
	i := slices.IndexFunc(st.Threads, func(th dlvThread) bool { return m.at != nil && th.GoroutineID == m.at.g })
	if i >= 0 {
		_, err := c.command(ctx, "switchThread", map[string]any{"threadID": st.Threads[i].ID})
		if err == nil {
			_, err = c.command(ctx, "stepInstruction", nil)
		}
		if err == nil {
			was := m.at.text
			stop = s.watchCompare(ctx, c, m, &opdStop{Reason: "watch", Marker: m.ID, Goroutine: m.at.g})
			if s.place(ctx, c, m) {
				if stop == nil {
					m.at.text = was
				}
				return st, stop, true
			}
		}
	}
	s.mu.Lock()
	s.markers = slices.DeleteFunc(s.markers, func(o *opdMarker) bool { return o == m })
	s.mu.Unlock()
	s.logf("warn", "", "%s is not watched any more: its memory was written in a way this processor cannot tell apart", m.Watch)
	s.notice("warn", "%s is not watched any more: its memory was written in a way this processor cannot tell apart.", m.Watch)
	return st, stop, true
}

// opdWatchError is Delve's refusal in plain words.
func opdWatchError(err error) string {
	t := err.Error()
	switch {
	case strings.Contains(t, "can not watch variable of type"):
		return "the processor watches at most 8 bytes: choose a number, a pointer or a yes/no field of it"
	case strings.Contains(t, "exhausted"), strings.Contains(t, "no space left"), strings.Contains(t, "too many"):
		return "the processor cannot watch more values at once: remove another first"
	case strings.Contains(t, "not implemented"), strings.Contains(t, "not supported"):
		return "this processor cannot watch values"
	case strings.Contains(t, "can not watch"), strings.Contains(t, "invalid interface"):
		return "this value has no fixed place in memory, so it cannot be watched"
	case strings.Contains(t, "could not find symbol"):
		return "the selected function has no variable of that name"
	}
	return opdMarkerError(err)
}
