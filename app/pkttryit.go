package main

// pkttryit.go — Try it (spec 8.6): add a delay on one node and capture again.
//
// A chain's sensitivity line predicts what a slower dependency would cost ("the login
// makes eight round trips to intranet-01: 200 ms more there is 1.6 s more here"). Try it
// measures it: DBCanvas adds the delay to the node with tc, repeats the capture with the
// same taps, action and duration, removes the delay, and links the two captures so
// Compare can lay them side by side.
//
// The stack's design is never changed. The delay is applied to the running node for
// this run only, on top of whatever network conditions the design already gives it, and
// put back to exactly those afterwards. As with Query Runner faults (qrWatchdog), the
// node is told to put itself right: a watchdog script started on the node restores the
// design's conditions after the capture's longest possible life, even if DBCanvas is
// stopped or loses the node in between. Each run is confirmed with the node's name
// typed (decision D7).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"
)

// pktTryItInfo is the Try it record on the capture that was taken with the delay.
type pktTryItInfo struct {
	StackID   int64   `json:"stackId"`
	NodeID    string  `json:"nodeId"`
	Node      string  `json:"node"`
	DelayMs   int     `json:"delayMs"`
	Applied   string  `json:"applied"` // what was on the node during the run, as describeNetem says it
	Restored  string  `json:"restored,omitempty"`
	State     string  `json:"state"` // applied | removed | failed
	AppliedAt float64 `json:"appliedAt,omitempty"`
	RemovedAt float64 `json:"removedAt,omitempty"`
	Error     string  `json:"error,omitempty"`
}

// pktTryItBody is POST /captures/{id}/tryit.
type pktTryItBody struct {
	Node    pktNodeRef `json:"node"`
	DelayMs int        `json:"delayMs"`
	Confirm string     `json:"confirm"`
	// Password is the action's password again: it is not kept after a run.
	Password string `json:"password,omitempty"`
	// Ports limits the delay to these ports; empty delays every packet the node sends
	// (on a node whose design already sets conditions, their scope is kept).
	Ports []int  `json:"ports,omitempty"`
	Chain string `json:"chain,omitempty"` // the chain whose sensitivity line asked for it, for the page
}

// pktTryItBusy holds the nodes with a Try it delay on, so two runs never stack delays.
var pktTryItBusy = struct {
	sync.Mutex
	m map[string]string
}{m: map[string]string{}}

const pktTryItDir = pktCapDir

// pktTryItSpec is the node's conditions for the run: the design's, with the delay
// added to their latency.
func pktTryItSpec(design netemSpec, delayMs int, ports []int) netemSpec {
	s := design
	s.LatencyMS = design.LatencyMS + delayMs
	if s.LatencyMS > netemMaxLatencyMS {
		s.LatencyMS = netemMaxLatencyMS
	}
	if design.Empty() {
		s.AllTraffic, s.Ports = len(ports) == 0, normalisePorts(ports)
	}
	return s
}

// pktNetemEnvLines is a netem environment as shell assignments for the watchdog file.
func pktNetemEnvLines(env []string) string {
	var b strings.Builder
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		fmt.Fprintf(&b, "export %s=%s\n", k, shellQuote(v))
	}
	return b.String()
}

// pktTryItWatchdog writes and starts, detached from the exec, a script that puts the
// design's conditions back after holdS. Starting a new one replaces an old one.
//
// The watchdog is found again by its pid file, never by `pkill -f <its path>`: this
// script runs as `sh -c <script>`, so its own command line holds that path and pkill
// would kill the shell running it, which then fails with no output.
func pktTryItWatchdog(restoreEnv []string, holdS int) string {
	w := pktTryItDir + "/tryit-watchdog.sh"
	return fmt.Sprintf(`set -e
command -v tc >/dev/null 2>&1 || { (dnf -y -q install iproute-tc || { apt-get update -qq && apt-get install -y -qq iproute2; }) >/dev/null 2>&1 || true; }
command -v tc >/dev/null 2>&1 || { echo "tc is not installed on this node and could not be installed"; exit 127; }
mkdir -p %[2]s
if [ -f %[1]s.pid ]; then kill "$(cat %[1]s.pid)" 2>/dev/null || true; fi
cat > %[1]s <<'DBCANVAS_PKT_WD'
sleep %[3]d
rm -f "$0" "$0.pid"
%[4]s%[5]s
DBCANVAS_PKT_WD
nohup setsid sh %[1]s >/dev/null 2>&1 </dev/null &
echo $! > %[1]s.pid
echo watchdog`, w, pktTryItDir, holdS, pktNetemEnvLines(restoreEnv), netemScript)
}

// pktTryItUndoWatchdog stops the watchdog once the conditions are back.
const pktTryItUndoWatchdog = `W="` + pktTryItDir + `/tryit-watchdog.sh"; if [ -f "$W.pid" ]; then kill "$(cat "$W.pid")" 2>/dev/null; fi; rm -f "$W" "$W.pid"; true`

func (a *App) handlePktTryIt(w http.ResponseWriter, r *http.Request) {
	c, ok := a.pktOwned(w, r)
	if !ok {
		return
	}
	var body pktTryItBody
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	c.mu.Lock()
	state, source, start, firstAction := c.State, c.Source, c.start, c.Action
	c.mu.Unlock()
	if source != "node" || (len(start.Taps) == 0 && start.NodeID == "") {
		writeErr(w, http.StatusBadRequest, "Try it repeats a capture DBCanvas took; this one was uploaded")
		return
	}
	if state != "ready" && state != "error" {
		writeErr(w, http.StatusConflict, "the capture is still running: Try it repeats it once it has ended")
		return
	}
	if body.DelayMs < 1 || body.DelayMs > netemMaxLatencyMS {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("delayMs is 1 to %d", netemMaxLatencyMS))
		return
	}
	st, dep, err := a.qrNodeDeployment(body.Node.StackID, body.Node.NodeID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var node designNode
	for _, n := range buildDoc(st).Nodes {
		if n.ID == body.Node.NodeID {
			node = n
		}
	}
	if node.ID == "" {
		writeErr(w, http.StatusBadRequest, "the stack has no node "+body.Node.NodeID)
		return
	}
	if strings.TrimSpace(body.Confirm) != node.Label {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("type the node's name, %s, to add a delay to it for this run", node.Label))
		return
	}
	if firstAction != nil && firstAction.PasswordGiven && body.Password == "" {
		writeErr(w, http.StatusBadRequest, "give the action's password again: it is not kept after a run")
		return
	}
	key := fmt.Sprintf("%d/%s", st.ID, node.ID)
	pktTryItBusy.Lock()
	if other, busy := pktTryItBusy.m[key]; busy {
		pktTryItBusy.Unlock()
		writeErr(w, http.StatusConflict, fmt.Sprintf("%s already has a Try it delay on, for capture %s", node.Label, other))
		return
	}
	pktTryItBusy.m[key] = c.ID
	pktTryItBusy.Unlock()
	release := func() {
		pktTryItBusy.Lock()
		delete(pktTryItBusy.m, key)
		pktTryItBusy.Unlock()
	}

	eng := a.depEngine(st, node.ID)
	dev := ""
	if isLimaID(dep.ContainerID) {
		dev = vmStackDev
	}
	design := nodeNetemSpec(node)
	run := pktTryItSpec(design, body.DelayMs, body.Ports)
	seconds := pktClamp(start.Seconds, 1, pktMaxSeconds, 20)
	hold := seconds + 120 + 60

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	ctx = withEngine(ctx, eng)
	info := &pktTryItInfo{StackID: st.ID, NodeID: node.ID, Node: node.Label, DelayMs: body.DelayMs,
		Applied: describeNetem(run), Restored: describeNetem(design)}
	res, err := eng.Exec(ctx, dep.ContainerID, []string{"sh", "-c", pktTryItWatchdog(design.netemEnv(dev), hold)}, nil)
	if err == nil && res.Code != 0 {
		err = fmt.Errorf("%s", lastLines(strings.TrimSpace(res.Stdout+res.Stderr), 300))
	}
	if err != nil {
		release()
		writeErr(w, http.StatusBadGateway, node.Label+": could not start the watchdog that removes the delay: "+err.Error())
		return
	}
	restore := func() error {
		rctx, rcancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer rcancel()
		rctx = withEngine(rctx, eng)
		_, err := applyNetem(rctx, eng, dep.ContainerID, design)
		if err == nil {
			eng.Exec(rctx, dep.ContainerID, []string{"sh", "-c", pktTryItUndoWatchdog}, nil)
		}
		return err
	}
	if _, err := applyNetem(ctx, eng, dep.ContainerID, run); err != nil {
		restore()
		release()
		writeErr(w, http.StatusBadGateway, node.Label+": "+err.Error())
		return
	}
	info.State, info.AppliedAt = "applied", float64(time.Now().UnixNano())/1e9

	// The same capture again: the request that started the first one, with the password
	// given now.
	again := start
	if start.Action != nil {
		act := *start.Action
		act.Password = body.Password
		again.Action = &act
	}
	newID, status, msg := a.pktStartInternal(r, again)
	if newID == "" {
		rerr := restore()
		release()
		if rerr != nil {
			msg += "; and the delay could not be removed (" + rerr.Error() + "): the watchdog on the node removes it within " + strconv.Itoa(hold) + " s"
		}
		writeErr(w, status, "the capture could not start again: "+msg)
		return
	}
	nc := pktGet(newID)
	nc.mu.Lock()
	nc.ComparedWith, nc.TryIt = c.ID, info
	nc.mu.Unlock()
	c.mu.Lock()
	c.ComparedWith = newID
	c.mu.Unlock()

	// Remove the delay as soon as the taps have stopped: decoding needs no delay.
	go func() {
		defer release()
		deadline := time.Now().Add(time.Duration(hold) * time.Second)
		for time.Now().Before(deadline) {
			nc.mu.Lock()
			s := nc.State
			nc.mu.Unlock()
			if s != "capturing" {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		err := restore()
		nc.mu.Lock()
		defer nc.mu.Unlock()
		ti := *nc.TryIt
		ti.RemovedAt = float64(time.Now().UnixNano()) / 1e9
		if err != nil {
			ti.State, ti.Error = "failed", "the delay could not be removed: "+err.Error()+"; the watchdog on the node removes it within "+strconv.Itoa(hold)+" s"
		} else {
			ti.State = "removed"
		}
		nc.TryIt = &ti
	}()

	writeJSON(w, http.StatusAccepted, map[string]any{"id": newID, "comparedWith": c.ID, "tryIt": info})
}

// pktStartInternal starts a capture with the same handler the browser uses, as the same
// caller, so a repeated capture goes through every check a new one does. It returns the
// new capture's id, or the status and message the handler answered.
func (a *App) pktStartInternal(r *http.Request, body pktStartBody) (string, int, string) {
	b, err := json.Marshal(body)
	if err != nil {
		return "", http.StatusInternalServerError, err.Error()
	}
	req := r.Clone(context.WithoutCancel(r.Context()))
	req.Body = io.NopCloser(bytes.NewReader(b))
	req.ContentLength = int64(len(b))
	rec := httptest.NewRecorder()
	a.handlePktStart(rec, req)
	var out struct {
		ID    string `json:"id"`
		Error string `json:"error"`
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code >= 300 || out.ID == "" {
		msg := out.Error
		if msg == "" {
			msg = strings.TrimSpace(rec.Body.String())
		}
		return "", rec.Code, msg
	}
	return out.ID, rec.Code, ""
}
