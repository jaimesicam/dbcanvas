package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"time"
)

// opdebugrpc.go: a client for Delve's own protocol (JSON-RPC, API version 2).
//
// The Operator Debugger spoke DAP, the editors' protocol, until it needed more than one level. DAP
// answers a logpoint with a formatted line of text, lists goroutines without what they wait for, and
// has no way to load a value to a chosen depth in one request. Delve's own API has all three, serves
// them on the same port (it looks at the first byte of a connection), and returns values as a tree
// with types and kinds, which is what lets the page show a time as a time and an object as YAML.
//
// Only the part that is used is declared, with the wire names of Delve 1.2x (service/api/types.go).

type dlvFunction struct {
	Name string `json:"name"`
}

type dlvLocation struct {
	PC       uint64       `json:"pc"`
	File     string       `json:"file"`
	Line     int          `json:"line"`
	Function *dlvFunction `json:"function,omitempty"`
	PCs      []uint64     `json:"pcs,omitempty"`
}

func (l dlvLocation) fn() string {
	if l.Function == nil {
		return ""
	}
	return l.Function.Name
}

// dlvVariable is one value. Kind is reflect.Kind. Children of a struct are its fields, of a map its
// keys and values in turn, of a pointer or an interface the one value behind it. OnlyAddr says the
// value was not loaded: load it with an expression on Addr and Type.
type dlvVariable struct {
	Name       string        `json:"name"`
	Addr       uint64        `json:"addr"`
	OnlyAddr   bool          `json:"onlyAddr"`
	Type       string        `json:"type"`
	RealType   string        `json:"realType"`
	Flags      int           `json:"flags"`
	Kind       int           `json:"kind"`
	Value      string        `json:"value"`
	Len        int64         `json:"len"`
	Cap        int64         `json:"cap"`
	Children   []dlvVariable `json:"children"`
	Base       uint64        `json:"base"`
	Unreadable string        `json:"unreadable"`
	DeclLine   int64         `json:"DeclLine"`
}

type dlvLoadConfig struct {
	FollowPointers     bool
	MaxVariableRecurse int
	MaxStringLen       int
	MaxArrayValues     int
	MaxStructFields    int
}

type dlvStackframe struct {
	dlvLocation
	Locals    []dlvVariable
	Arguments []dlvVariable
	Bottom    bool `json:"Bottom,omitempty"`
	Err       string
}

type dlvGoroutine struct {
	ID             int64             `json:"id"`
	CurrentLoc     dlvLocation       `json:"currentLoc"`
	UserCurrentLoc dlvLocation       `json:"userCurrentLoc"`
	GoStatementLoc dlvLocation       `json:"goStatementLoc"`
	StartLoc       dlvLocation       `json:"startLoc"`
	ThreadID       int               `json:"threadID"`
	Status         uint64            `json:"status"`
	WaitSince      int64             `json:"waitSince"`
	WaitReason     int64             `json:"waitReason"`
	Unreadable     string            `json:"unreadable"`
	Labels         map[string]string `json:"labels,omitempty"`
}

type dlvBreakpoint struct {
	ID            int               `json:"id"`
	Name          string            `json:"name"`
	Addr          uint64            `json:"addr"`
	Addrs         []uint64          `json:"addrs"`
	File          string            `json:"file"`
	Line          int               `json:"line"`
	FunctionName  string            `json:"functionName,omitempty"`
	Cond          string            `json:"Cond"`
	HitCond       string            `json:"HitCond"`
	HitCondPerG   bool              `json:"HitCondPerG"`
	Tracepoint    bool              `json:"continue"`
	TraceReturn   bool              `json:"traceReturn"`
	Goroutine     bool              `json:"goroutine"`
	Stacktrace    int               `json:"stacktrace"`
	Variables     []string          `json:"variables,omitempty"`
	LoadArgs      *dlvLoadConfig    `json:"LoadArgs"`
	LoadLocals    *dlvLoadConfig    `json:"LoadLocals"`
	WatchExpr     string            `json:"WatchExpr"`
	WatchType     int               `json:"WatchType"`
	HitCount      map[string]uint64 `json:"hitCount"`
	TotalHitCount uint64            `json:"totalHitCount"`
	Disabled      bool              `json:"disabled"`
}

type dlvBreakpointInfo struct {
	Stacktrace []dlvStackframe `json:"stacktrace,omitempty"`
	Goroutine  *dlvGoroutine   `json:"goroutine,omitempty"`
	Variables  []dlvVariable   `json:"variables,omitempty"`
	Arguments  []dlvVariable   `json:"arguments,omitempty"`
	Locals     []dlvVariable   `json:"locals,omitempty"`
}

type dlvThread struct {
	ID             int                `json:"id"`
	PC             uint64             `json:"pc"`
	File           string             `json:"file"`
	Line           int                `json:"line"`
	Function       *dlvFunction       `json:"function,omitempty"`
	GoroutineID    int64              `json:"goroutineID"`
	Breakpoint     *dlvBreakpoint     `json:"breakPoint,omitempty"`
	BreakpointInfo *dlvBreakpointInfo `json:"breakPointInfo,omitempty"`
	ReturnValues   []dlvVariable      `json:"ReturnValues"`
	CallReturn     bool               `json:"CallReturn"`
}

type dlvState struct {
	Pid               int
	Running           bool
	CurrentThread     *dlvThread      `json:"currentThread,omitempty"`
	SelectedGoroutine *dlvGoroutine   `json:"currentGoroutine,omitempty"`
	Threads           []dlvThread     `json:"Threads"`
	NextInProgress    bool            `json:"NextInProgress"`
	WatchOutOfScope   []dlvBreakpoint `json:"WatchOutOfScope"`
	Exited            bool            `json:"exited"`
	ExitStatus        int             `json:"exitStatus"`
}

type dlvScope struct {
	GoroutineID  int64
	Frame        int
	DeferredCall int
}

// ---------------------------------------------------------------- the connection

type dlvReply struct {
	ID     uint64          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

// dlvClient is one connection. Safe for concurrent use: Delve answers a blocking command (continue)
// on its own time and keeps serving the others, so a halt can be sent while a continue is waiting.
type dlvClient struct {
	took  [48]time.Duration // the last short calls, a ring
	tookN int
	conn  net.Conn
	wmu   sync.Mutex
	mu    sync.Mutex
	seq   uint64
	wait  map[uint64]chan dlvReply
	done  chan struct{}
	err   error
}

func dlvDial(ctx context.Context, dial dialFunc, addr string) (*dlvClient, error) {
	conn, err := dial(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	c := &dlvClient{conn: conn, wait: map[uint64]chan dlvReply{}, done: make(chan struct{})}
	go c.read()
	return c, nil
}

func (c *dlvClient) read() {
	dec := json.NewDecoder(bufio.NewReaderSize(c.conn, 1<<16))
	var err error
	for {
		var r dlvReply
		if err = dec.Decode(&r); err != nil {
			break
		}
		c.mu.Lock()
		ch := c.wait[r.ID]
		delete(c.wait, r.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- r
		}
	}
	c.mu.Lock()
	if c.err == nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
		c.err = err
	}
	c.mu.Unlock()
	c.conn.Close()
	close(c.done)
}

func (c *dlvClient) Done() <-chan struct{} { return c.done }

func (c *dlvClient) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *dlvClient) Close() error { return c.conn.Close() }

// call runs one method of Delve's RPCServer.
func (c *dlvClient) call(ctx context.Context, method string, in, out any) error {
	t0 := time.Now()
	wait, err := c.send(method, in)
	if err != nil {
		return err
	}
	err = wait(ctx, out)
	switch method { // the quickest of these is little more than the way there and back
	case "Eval", "ListFunctionArgs", "State":
		c.mu.Lock()
		c.took[c.tookN%len(c.took)] = time.Since(t0)
		c.tookN++
		c.mu.Unlock()
	}
	return err
}

// way is how long a question to Delve and its answer are on their way, by the quickest of the last
// ones: Delve itself needs a tenth of a millisecond for a small one. 0 until there were a few.
func (c *dlvClient) way() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tookN < 5 {
		return 0
	}
	return slices.Min(c.took[:min(c.tookN, len(c.took))])
}

// send writes a request and returns how to wait for its answer. When it returns the request is on
// the wire: Delve reads a connection in order, so a halt sent after a continue finds it running.
func (c *dlvClient) send(method string, in any) (wait func(ctx context.Context, out any) error, err error) {
	ch := make(chan dlvReply, 1)
	c.mu.Lock()
	c.seq++
	id := c.seq
	c.wait[id] = ch
	c.mu.Unlock()
	buf, err := json.Marshal(map[string]any{"method": "RPCServer." + method, "params": []any{in}, "id": id})
	if err != nil {
		return nil, err
	}
	c.wmu.Lock()
	c.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	_, err = c.conn.Write(append(buf, '\n'))
	c.wmu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("the debugger connection ended: %w", err)
	}
	return func(ctx context.Context, out any) error {
		select {
		case r := <-ch:
			if len(r.Error) > 0 && string(r.Error) != "null" {
				var s string
				if json.Unmarshal(r.Error, &s) != nil {
					s = string(r.Error)
				}
				return errors.New(s)
			}
			if out == nil || len(r.Result) == 0 || string(r.Result) == "null" {
				return nil
			}
			return json.Unmarshal(r.Result, out)
		case <-ctx.Done():
			c.mu.Lock()
			delete(c.wait, id)
			c.mu.Unlock()
			return ctx.Err()
		case <-c.done:
			return errors.New("the debugger connection ended")
		}
	}, nil
}

// ---------------------------------------------------------------- the methods

// state does not wait: a running operator answers Running at once.
func (c *dlvClient) state(ctx context.Context) (dlvState, error) {
	var out struct{ State dlvState }
	err := c.call(ctx, "State", map[string]any{"NonBlocking": true}, &out)
	return out.State, err
}

// answers says whether Delve is there at all: this it answers in a moment, whatever the operator does.
func (c *dlvClient) answers(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, opdHealthEvery)
	defer cancel()
	return c.call(ctx, "State", map[string]any{"NonBlocking": true}, nil) == nil
}

// command runs one execution command and returns when the operator stops again: for continue that is
// the next marker. halt answers at once.
func (c *dlvClient) command(ctx context.Context, name string, args map[string]any) (dlvState, error) {
	in := map[string]any{"name": name}
	for k, v := range args {
		in[k] = v
	}
	var out struct{ State dlvState }
	err := c.call(ctx, "Command", in, &out)
	return out.State, err
}

func (c *dlvClient) createBreakpoint(ctx context.Context, bp dlvBreakpoint, locExpr string) (dlvBreakpoint, error) {
	var out struct{ Breakpoint dlvBreakpoint }
	err := c.call(ctx, "CreateBreakpoint", map[string]any{"Breakpoint": bp, "LocExpr": locExpr}, &out)
	return out.Breakpoint, err
}

func (c *dlvClient) clearBreakpoint(ctx context.Context, id int) error {
	return c.call(ctx, "ClearBreakpoint", map[string]any{"Id": id}, nil)
}

func (c *dlvClient) listBreakpoints(ctx context.Context) ([]dlvBreakpoint, error) {
	var out struct{ Breakpoints []dlvBreakpoint }
	err := c.call(ctx, "ListBreakpoints", map[string]any{"All": false}, &out)
	return out.Breakpoints, err
}

// createWatchpoint stops when the value of an expression is written. Delve needs the expression in
// scope and a hardware register free.
func (c *dlvClient) createWatchpoint(ctx context.Context, sc dlvScope, expr string) (dlvBreakpoint, error) {
	var out dlvBreakpoint // the reply is the breakpoint itself, not a field of it
	err := c.call(ctx, "CreateWatchpoint", map[string]any{"Scope": sc, "Expr": expr, "Type": 2}, &out)
	return out, err
}

func (c *dlvClient) stacktrace(ctx context.Context, g int64, depth int, full *dlvLoadConfig) ([]dlvStackframe, error) {
	var out struct{ Locations []dlvStackframe }
	err := c.call(ctx, "Stacktrace", map[string]any{"Id": g, "Depth": depth, "Full": full != nil, "Cfg": full}, &out)
	return out.Locations, err
}

func (c *dlvClient) goroutines(ctx context.Context, start, count int) ([]dlvGoroutine, int, error) {
	var out struct {
		Goroutines []dlvGoroutine
		Nextg      int
	}
	err := c.call(ctx, "ListGoroutines", map[string]any{"Start": start, "Count": count}, &out)
	return out.Goroutines, out.Nextg, err
}

func (c *dlvClient) locals(ctx context.Context, sc dlvScope, cfg dlvLoadConfig) ([]dlvVariable, error) {
	var out struct{ Variables []dlvVariable }
	err := c.call(ctx, "ListLocalVars", map[string]any{"Scope": sc, "Cfg": cfg}, &out)
	return out.Variables, err
}

func (c *dlvClient) args(ctx context.Context, sc dlvScope, cfg dlvLoadConfig) ([]dlvVariable, error) {
	var out struct{ Args []dlvVariable }
	err := c.call(ctx, "ListFunctionArgs", map[string]any{"Scope": sc, "Cfg": cfg}, &out)
	return out.Args, err
}

func (c *dlvClient) eval(ctx context.Context, sc dlvScope, expr string, cfg dlvLoadConfig) (dlvVariable, error) {
	var out struct{ Variable *dlvVariable }
	err := c.call(ctx, "Eval", map[string]any{"Scope": sc, "Expr": expr, "Cfg": cfg}, &out)
	if err == nil && out.Variable == nil {
		err = errors.New("the debugger returned no value")
	}
	if err != nil {
		return dlvVariable{}, err
	}
	return *out.Variable, nil
}

func (c *dlvClient) set(ctx context.Context, sc dlvScope, symbol, value string) error {
	return c.call(ctx, "Set", map[string]any{"Scope": sc, "Symbol": symbol, "Value": value}, nil)
}

func (c *dlvClient) findLocation(ctx context.Context, loc string) ([]dlvLocation, error) {
	var out struct{ Locations []dlvLocation }
	err := c.call(ctx, "FindLocation", map[string]any{"Scope": dlvScope{GoroutineID: -1}, "Loc": loc}, &out)
	return out.Locations, err
}

func (c *dlvClient) functions(ctx context.Context, filter string) ([]string, error) {
	var out struct{ Funcs []string }
	err := c.call(ctx, "ListFunctions", map[string]any{"Filter": filter}, &out)
	return out.Funcs, err
}

func (c *dlvClient) returnLocations(ctx context.Context, fn string) ([]uint64, error) {
	var out struct{ Addrs []uint64 }
	err := c.call(ctx, "FunctionReturnLocations", map[string]any{"FnName": fn}, &out)
	return out.Addrs, err
}

func (c *dlvClient) version(ctx context.Context) (string, error) {
	var out struct{ DelveVersion, Backend, TargetGoVersion string }
	err := c.call(ctx, "GetVersion", map[string]any{}, &out)
	return out.DelveVersion, err
}
