package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

func newTestTerm() *sharedTerm { return &sharedTerm{viewers: map[*termViewer]bool{}} }

func (t *sharedTerm) testViewer(n int) *termViewer {
	v := &termViewer{out: make(chan termMsg, n), cancel: func() {}}
	t.viewers[v] = true
	return v
}

func (t *sharedTerm) testPrint(s string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.keep([]byte(s))
	t.tell(termMsg{websocket.MessageBinary, []byte(s)})
}

// told writes messages as a line: the output as it is, a size as <60x19>.
func told(ms []termMsg) string {
	var b strings.Builder
	for _, m := range ms {
		if m.typ == websocket.MessageBinary {
			b.Write(m.data)
			continue
		}
		var s struct {
			Type       string
			Cols, Rows json.Number
		}
		if err := json.Unmarshal(m.data, &s); err != nil {
			return "not JSON: " + string(m.data)
		}
		if s.Type == "size" {
			b.WriteString("<" + s.Cols.String() + "x" + s.Rows.String() + ">")
		} else {
			b.WriteString("<" + s.Type + ">")
		}
	}
	return b.String()
}

func drain1(v *termViewer) (ms []termMsg) {
	for len(v.out) > 0 {
		ms = append(ms, <-v.out)
	}
	return ms
}

func TestViewersAreToldTheShellsSizeWhereItChanges(t *testing.T) {
	term := newTestTerm()
	driver, viewer := term.testViewer(32), term.testViewer(32)
	var set []string
	ok := func(c, r int) error { set = append(set, termSize{0, c, r}.String()); return nil }

	term.testPrint("a")
	term.resize(60, 19, ok)
	term.testPrint("b")
	term.resize(60, 19, ok) // the same: neither the shell nor anyone is bothered
	term.resize(100, 30, ok)
	term.resize(120, 30, ok)
	term.testPrint("c")
	term.resize(0, 0, ok) // a pane that is not laid out has no size to give
	term.resize(80, 24, func(int, int) error { return errors.New("gone") })

	// The driver too: its terminal changes when the shell does, not when it asks.
	for name, v := range map[string]*termViewer{"the driver": driver, "a viewer": viewer} {
		if got := told(drain1(v)); got != "a<60x19>b<100x30><120x30>c" {
			t.Errorf("%s was sent %q", name, got)
		}
	}
	if got := strings.Join(set, " "); got != "60x19 100x30 120x30" {
		t.Errorf("the shell was given %q", got)
	}
	if got := told(term.replay()); got != "a<60x19>b<120x30>c<live>" {
		t.Errorf("someone arriving late was sent %q", got)
	}
}

func (s termSize) String() string {
	return strings.Trim(told([]termMsg{s.msg()}), "<>")
}

func TestScrollbackKeepsTheSizeOfWhatIsLeft(t *testing.T) {
	term := newTestTerm()
	ok := func(int, int) error { return nil }
	term.resize(60, 19, ok)
	term.testPrint("old")
	term.resize(90, 20, ok)
	term.testPrint(strings.Repeat("x", shareTermScrollback))
	term.resize(120, 30, ok)
	term.testPrint("new")
	if len(term.buf) != shareTermScrollback {
		t.Fatalf("kept %d bytes", len(term.buf))
	}
	want := "<90x20>" + strings.Repeat("x", shareTermScrollback-3) + "<120x30>new<live>"
	if got := told(term.replay()); got != want {
		t.Errorf("replay is %d bytes: %.40q … %q", len(got), got, got[len(got)-30:])
	}
	term.testPrint(strings.Repeat("y", shareTermScrollback+10))
	if got := told(term.replay()); !strings.HasPrefix(got, "<120x30>y") || len(term.sizes) != 1 {
		t.Errorf("after everything scrolled out: %.40q, %d sizes", got, len(term.sizes))
	}
	if !bytes.HasSuffix(term.buf, []byte("yyy")) {
		t.Error("the newest output was dropped")
	}
}

func TestAViewerThatFallsBehindIsLetGo(t *testing.T) {
	term := newTestTerm()
	v := term.testViewer(1)
	ctx, cancel := context.WithCancel(context.Background())
	v.cancel = cancel
	term.testPrint("a")
	term.resize(60, 19, func(int, int) error { return nil })
	if ctx.Err() == nil {
		t.Error("a viewer that missed a size went on as if nothing happened")
	}
}
