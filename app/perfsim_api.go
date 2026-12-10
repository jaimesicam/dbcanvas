package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"sigs.k8s.io/yaml"
)

// perfsim_api.go — Performance Sim through DBCanvas.
//
// The sim serves its own dashboard and API on its container's port. These
// routes reach the same API over the stack network, behind DBCanvas's
// authentication and token scopes, so a script (or `dbcanvas perfsim`) drives
// a sim the way it drives everything else: by stack and node, with a token.
//
// Three more things live here:
//   - scenarios: a person writes YAML; the sim takes JSON. DBCanvas converts,
//     accepts a few friendlier spellings (timeout: 2s, rate: 400/s, p99: 50ms),
//     and keeps a library of built-in scenarios (perfsim_scenarios/*.yaml).
//   - events: what the sim does (a stressor on or off, a scenario's steps and
//     outcome, a workload change) is copied into the stack's history, so the
//     cluster's timeline says what was being done to it.
//   - runs: every run the sim records is copied into the data folder, so it
//     outlives the sim, the database it was saved in, and the stack.

//go:embed perfsim_scenarios/*.yaml
var perfSimScenarioFS embed.FS

// perfSimNodeFor resolves a running Performance Sim node from the path.
func (a *App) perfSimNodeFor(w http.ResponseWriter, r *http.Request) (Stack, designNode, Deployment, bool) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return st, designNode{}, Deployment{}, false
	}
	doc := buildDoc(st)
	nid := r.PathValue("nid")
	for _, n := range doc.Nodes {
		if n.ID != nid {
			continue
		}
		if n.Type != "perfsim" {
			writeErr(w, http.StatusBadRequest, n.Label+" is not a Performance Sim node")
			return st, n, Deployment{}, false
		}
		dep, err := a.store.GetDeployment(st.ID, n.ID)
		if err != nil || dep.State != DeployRunning || dep.ContainerID == "" {
			writeErr(w, http.StatusConflict, "the Performance Sim "+n.Label+" is not running")
			return st, n, dep, false
		}
		return st, n, dep, true
	}
	writeErr(w, http.StatusNotFound, "no node "+nid+" in this stack")
	return st, designNode{}, Deployment{}, false
}

// perfSimDo calls the sim's own API over the stack network.
func (a *App) perfSimDo(ctx context.Context, st Stack, dep Deployment, method, path string, body []byte, timeout time.Duration) (int, []byte, error) {
	ip, err := a.dialEngine(st.ID, dep.ContainerID).ContainerIP(ctx, dep.ContainerID, networkName(st.ID))
	if err != nil || ip == "" {
		return 0, nil, fmt.Errorf("the sim has no address on the stack network")
	}
	u := "http://" + net.JoinHostPort(ip, strconv.Itoa(perfSimPort)) + path
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, _ := http.NewRequestWithContext(ctx, method, u, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.stackHTTPClient(st.ID, dep.ContainerID, timeout).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	return resp.StatusCode, b, err
}

// perfSimProxy forwards a request to the sim's own endpoint simPath, in which
// {dial} is replaced by the path's dial.
func perfSimProxy(method, simPath string) func(*App) http.HandlerFunc {
	return func(a *App) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			st, _, dep, ok := a.perfSimNodeFor(w, r)
			if !ok {
				return
			}
			p := strings.ReplaceAll(simPath, "{dial}", r.PathValue("dial"))
			if q := r.URL.RawQuery; q != "" {
				p += "?" + q
			}
			var body []byte
			if method != http.MethodGet {
				b, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
				if err != nil {
					writeErr(w, http.StatusBadRequest, "could not read the request")
					return
				}
				if len(bytes.TrimSpace(b)) == 0 {
					b = []byte("{}")
				}
				body = b
			}
			code, out, err := a.perfSimDo(r.Context(), st, dep, method, p, body, 30*time.Second)
			if err != nil {
				writeErr(w, http.StatusBadGateway, "the sim did not answer: "+err.Error())
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			w.Write(out)
		}
	}
}

// ---------------------------------------------------------------- scenarios

type perfSimLibEntry struct {
	Name        string            `json:"name"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Vars        map[string]string `json:"vars,omitempty"`
	Engines     []string          `json:"engines,omitempty"`
	Topologies  []string          `json:"topologies,omitempty"`
	Needs       string            `json:"needs,omitempty"`
}

// perfSimLibrary lists the built-in scenarios.
func perfSimLibrary() ([]perfSimLibEntry, error) {
	ents, err := perfSimScenarioFS.ReadDir("perfsim_scenarios")
	if err != nil {
		return nil, err
	}
	var out []perfSimLibEntry
	for _, e := range ents {
		b, err := perfSimScenarioFS.ReadFile("perfsim_scenarios/" + e.Name())
		if err != nil {
			return nil, err
		}
		var meta perfSimLibEntry
		if err := yaml.Unmarshal(b, &meta); err != nil {
			return nil, fmt.Errorf("%s: %v", e.Name(), err)
		}
		if meta.Name == "" {
			meta.Name = strings.TrimSuffix(e.Name(), ".yaml")
		}
		out = append(out, meta)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func perfSimLibraryYAML(name string) ([]byte, error) {
	if !regexp.MustCompile(`^[a-z0-9-]+$`).MatchString(name) {
		return nil, fmt.Errorf("no scenario %q", name)
	}
	b, err := perfSimScenarioFS.ReadFile("perfsim_scenarios/" + name + ".yaml")
	if err != nil {
		return nil, fmt.Errorf("no built-in scenario %q (dbcanvas perfsim scenarios lists them)", name)
	}
	return b, nil
}

// perfSimScenarioJSON turns a scenario as a person writes it (YAML or JSON)
// into the sim's JSON. The library-only keys (engines, topologies, needs) are
// dropped; friendlier spellings are turned into the sim's fields.
func perfSimScenarioJSON(src []byte) ([]byte, error) {
	j, err := yaml.YAMLToJSON(src)
	if err != nil {
		return nil, fmt.Errorf("scenario: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(j, &m); err != nil {
		return nil, fmt.Errorf("scenario: %v", err)
	}
	if m == nil {
		return nil, errors.New("scenario: empty")
	}
	for _, k := range []string{"engines", "topologies", "needs", "vars", "apiVersion", "kind"} {
		delete(m, k)
	}
	if w, ok := m["workload"].(map[string]any); ok {
		if err := perfSimFriendlyWorkload(w); err != nil {
			return nil, err
		}
	}
	if o, ok := m["objectives"].(map[string]any); ok {
		if err := perfSimFriendlyObjectives(o); err != nil {
			return nil, err
		}
	}
	if steps, ok := m["steps"].([]any); ok {
		for _, s := range steps {
			st, ok := s.(map[string]any)
			if !ok {
				continue
			}
			if p, ok := st["params"].(map[string]any); ok {
				perfSimNumbers(p)
			}
			if ms, ok := st["members"].([]any); ok {
				var out []any
				for _, x := range ms {
					if s, ok := x.(string); ok && strings.Contains(s, ",") {
						for _, part := range strings.Split(s, ",") {
							out = append(out, strings.TrimSpace(part))
						}
						continue
					}
					out = append(out, x)
				}
				st["members"] = out
			}
			if w, ok := st["workload"].(map[string]any); ok {
				if err := perfSimFriendlyWorkload(w); err != nil {
					return nil, err
				}
			}
			if o, ok := st["objectives"].(map[string]any); ok {
				if err := perfSimFriendlyObjectives(o); err != nil {
					return nil, err
				}
			}
		}
	}
	return json.Marshal(m)
}

// perfSimNumbers turns strings that are numbers into numbers, in the parts of
// a scenario where every value is one (a ${var} put into YAML is read back as
// a string).
func perfSimNumbers(m map[string]any) {
	for k, v := range m {
		switch x := v.(type) {
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
				m[k] = f
			}
		case map[string]any:
			perfSimNumbers(x)
		}
	}
}

func perfSimFriendlyWorkload(w map[string]any) error {
	if v, ok := w["rate"].(string); ok {
		f, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), "/s"), 64)
		if err != nil {
			return fmt.Errorf("workload rate %q: a number of operations a second, such as 400 or 400/s", v)
		}
		w["rate"] = f
	}
	if v, ok := w["timeout"]; ok {
		ms, err := perfSimMillis(v)
		if err != nil {
			return fmt.Errorf("workload timeout: %v", err)
		}
		w["timeoutMs"] = ms
		delete(w, "timeout")
	}
	if v, ok := w["pause"]; ok {
		ms, err := perfSimMillis(v)
		if err != nil {
			return fmt.Errorf("workload pause: %v", err)
		}
		w["pauseMs"] = ms
		delete(w, "pause")
	}
	if v, ok := w["retries"]; ok {
		w["retry"] = v
		delete(w, "retries")
	}
	for _, k := range []string{"threads", "pool", "queue", "seed", "timeoutMs", "pauseMs"} {
		if v, ok := w[k].(string); ok {
			f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				return fmt.Errorf("workload %s %q: a number", k, v)
			}
			w[k] = f
		}
	}
	if sh, ok := w["shape"].(map[string]any); ok {
		perfSimNumbers(sh)
	}
	if ks, ok := w["keys"].(map[string]any); ok {
		for _, k := range []string{"theta", "hotKeysPct", "hotOpsPct"} {
			if v, ok := ks[k].(string); ok {
				if f, err := strconv.ParseFloat(v, 64); err == nil {
					ks[k] = f
				}
			}
		}
	}
	return nil
}

func perfSimFriendlyObjectives(o map[string]any) error {
	for from, to := range map[string]string{"p99": "p99Ms", "errors": "errPct", "lag": "lagS"} {
		v, ok := o[from]
		if !ok {
			continue
		}
		delete(o, from)
		switch to {
		case "p99Ms":
			ms, err := perfSimMillis(v)
			if err != nil {
				return fmt.Errorf("objectives p99: %v", err)
			}
			o[to] = ms
		case "lagS":
			ms, err := perfSimMillis(v)
			if err != nil {
				return fmt.Errorf("objectives lag: %v", err)
			}
			o[to] = float64(ms) / 1000
		case "errPct":
			s := strings.TrimSuffix(strings.TrimSpace(fmt.Sprint(v)), "%")
			f, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return fmt.Errorf("objectives errors %v: a percentage such as 0.1%%", v)
			}
			o[to] = f
		}
	}
	return nil
}

// perfSimMillis reads 2s, 250ms, 1m or a bare number of milliseconds.
func perfSimMillis(v any) (int, error) {
	switch x := v.(type) {
	case float64:
		return int(x), nil
	case string:
		s := strings.TrimSpace(x)
		if n, err := strconv.ParseFloat(s, 64); err == nil {
			return int(n), nil
		}
		d, err := time.ParseDuration(s)
		if err != nil {
			return 0, fmt.Errorf("%q is not a duration", x)
		}
		return int(d.Milliseconds()), nil
	}
	return 0, fmt.Errorf("%v is not a duration", v)
}

// handlePerfSimScenarios lists the built-in scenarios.
func (a *App) handlePerfSimScenarios(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	lib, err := perfSimLibrary()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, lib)
}

// handlePerfSimScenario returns one built-in scenario's YAML.
func (a *App) handlePerfSimScenario(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	b, err := perfSimLibraryYAML(r.PathValue("name"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/yaml")
	w.Write(b)
}

// perfSimScenarioBody reads a scenario from the request: ?library=NAME, or
// YAML or JSON in the body.
func perfSimScenarioBody(r *http.Request) ([]byte, error) {
	var src []byte
	if name := r.URL.Query().Get("library"); name != "" {
		b, err := perfSimLibraryYAML(name)
		if err != nil {
			return nil, err
		}
		src = b
	} else {
		b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			return nil, errors.New("could not read the scenario")
		}
		src = b
	}
	if len(bytes.TrimSpace(src)) == 0 {
		return nil, errors.New("no scenario: send YAML or JSON, or ?library=NAME")
	}
	// Values for ${name}, so a library scenario can be pointed at this stack's
	// members without editing it: ?set=replica=ps-repl-2. They are put into the
	// text before it is read, so a value can be a number, a duration or a
	// member, wherever the scenario uses it.
	for _, set := range r.URL.Query()["set"] {
		k, v, ok := strings.Cut(set, "=")
		if !ok || !perfSimVarName.MatchString(k) {
			return nil, fmt.Errorf("set %q: expected name=value", set)
		}
		if strings.ContainsAny(v, "\n\r\"'{}[]#") {
			return nil, fmt.Errorf("set %s: the value may not contain quotes, brackets, # or new lines", k)
		}
		src = bytes.ReplaceAll(src, []byte("${"+k+"}"), []byte(v))
	}
	out, err := perfSimScenarioJSON(src)
	if err != nil {
		return nil, err
	}
	if left := perfSimVarRef.FindAllStringSubmatch(string(out), -1); len(left) > 0 {
		seen, names := map[string]bool{}, []string{}
		for _, l := range left {
			if !seen[l[1]] {
				seen[l[1]] = true
				names = append(names, l[1]+"=…")
			}
		}
		return nil, fmt.Errorf("the scenario needs values for %s (give them with set, e.g. --set %s)", strings.Join(names, ", "), names[0])
	}
	return out, nil
}

var (
	perfSimVarName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*$`)
	perfSimVarRef  = regexp.MustCompile(`\$\{([a-zA-Z][a-zA-Z0-9_]*)\}`)
)

func (a *App) handlePerfSimScenarioRun(w http.ResponseWriter, r *http.Request) {
	a.perfSimScenarioSend(w, r, "/api/scenarios/run")
}

func (a *App) handlePerfSimScenarioCheck(w http.ResponseWriter, r *http.Request) {
	a.perfSimScenarioSend(w, r, "/api/scenarios/check")
}

func (a *App) perfSimScenarioSend(w http.ResponseWriter, r *http.Request, simPath string) {
	st, _, dep, ok := a.perfSimNodeFor(w, r)
	if !ok {
		return
	}
	body, err := perfSimScenarioBody(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	code, out, err := a.perfSimDo(r.Context(), st, dep, "POST", simPath, body, 30*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "the sim did not answer: "+err.Error())
		return
	}
	if code == http.StatusNotFound {
		writeErr(w, http.StatusConflict, "this Performance Sim predates scenarios: redeploy the node to run its current image")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	w.Write(out)
}

// ---------------------------------------------------------------- runs

// perfSimRunDir is where a sim's runs are kept: <data>/perfsim/runs/<stack id>/<node id>.
func perfSimRunDir(stackID int64, nodeID string) (string, error) {
	dir, err := dataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "perfsim", "runs", strconv.FormatInt(stackID, 10), filepath.Base(nodeID)), nil
}

var perfSimRunID = regexp.MustCompile(`^[0-9]{1,20}$`)

type perfSimRunSummary struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Start     int64   `json:"start"`
	End       int64   `json:"end"`
	PeakLag   float64 `json:"peakLag"`
	PeakP99   float64 `json:"peakP99"`
	LowWQ     float64 `json:"lowWq"`
	BaseWQ    float64 `json:"baseWq"`
	Stressors string  `json:"stressors"`
	MaxMs     float64 `json:"maxMs,omitempty"`
	P99       float64 `json:"p99,omitempty"`
	Result    string  `json:"result,omitempty"`
	Archived  bool    `json:"archived"`
}

func (a *App) handlePerfSimRuns(w http.ResponseWriter, r *http.Request) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return
	}
	nid := r.PathValue("nid")
	dir, err := perfSimRunDir(st.ID, nid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	byID := map[string]perfSimRunSummary{}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		id := strings.TrimSuffix(e.Name(), ".json")
		if !perfSimRunID.MatchString(id) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var s perfSimRunSummary
		if json.Unmarshal(b, &s) == nil {
			s.Archived = true
			byID[s.ID] = s
		}
	}
	// The sim's own list adds runs not archived yet (just finished).
	if dep, err := a.store.GetDeployment(st.ID, nid); err == nil && dep.State == DeployRunning && dep.ContainerID != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		if code, b, err := a.perfSimDo(ctx, st, dep, "GET", "/api/runs", nil, 5*time.Second); err == nil && code == 200 {
			var list []perfSimRunSummary
			if json.Unmarshal(b, &list) == nil {
				for _, s := range list {
					if _, ok := byID[s.ID]; !ok {
						byID[s.ID] = s
					}
				}
			}
		}
		cancel()
	}
	out := make([]perfSimRunSummary, 0, len(byID))
	for _, s := range byID {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start > out[j].Start })
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handlePerfSimRun(w http.ResponseWriter, r *http.Request) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return
	}
	nid, rid := r.PathValue("nid"), r.PathValue("rid")
	b, code, err := a.perfSimRunBytes(r.Context(), st, nid, rid)
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Query().Get("download") != "" {
		w.Header().Set("Content-Disposition", `attachment; filename="perfsim-run-`+rid+`.json"`)
	}
	w.Write(b)
}

// perfSimRunBytes is one run as JSON: DBCanvas's archived copy, or the sim's.
func (a *App) perfSimRunBytes(ctx context.Context, st Stack, nid, rid string) ([]byte, int, error) {
	if !perfSimRunID.MatchString(rid) {
		return nil, http.StatusBadRequest, fmt.Errorf("invalid run id %q", rid)
	}
	dir, _ := perfSimRunDir(st.ID, nid)
	if b, err := os.ReadFile(filepath.Join(dir, rid+".json")); err == nil {
		return b, 200, nil
	}
	dep, derr := a.store.GetDeployment(st.ID, nid)
	if derr != nil || dep.State != DeployRunning {
		return nil, http.StatusNotFound, fmt.Errorf("no run %s", rid)
	}
	code, out, err := a.perfSimDo(ctx, st, dep, "GET", "/api/runs/"+rid, nil, 30*time.Second)
	if err != nil || code != 200 {
		return nil, http.StatusNotFound, fmt.Errorf("no run %s", rid)
	}
	return out, 200, nil
}

// perfSimRenderer is a running sim to draw a report or a comparison with: the
// node's own, or another sim of the stack — the runs come from DBCanvas's
// archive, so the sim that recorded them need not be there any more.
func (a *App) perfSimRenderer(st Stack, nid string) (Deployment, bool) {
	if dep, err := a.store.GetDeployment(st.ID, nid); err == nil && dep.State == DeployRunning && dep.ContainerID != "" {
		return dep, true
	}
	var doc designDoc
	json.Unmarshal(st.Design, &doc)
	for _, n := range doc.Nodes {
		if n.Type != "perfsim" {
			continue
		}
		if dep, err := a.store.GetDeployment(st.ID, n.ID); err == nil && dep.State == DeployRunning && dep.ContainerID != "" {
			return dep, true
		}
	}
	return Deployment{}, false
}

// perfSimTwoRuns reads the runs a request names, a and (optionally) b, as
// {"a": run, "b": run}.
func (a *App) perfSimTwoRuns(ctx context.Context, st Stack, nid, ra, rb string) ([]byte, int, error) {
	ja, code, err := a.perfSimRunBytes(ctx, st, nid, ra)
	if err != nil {
		return nil, code, err
	}
	body := map[string]json.RawMessage{"a": ja}
	if rb != "" {
		jb, code, err := a.perfSimRunBytes(ctx, st, nid, rb)
		if err != nil {
			return nil, code, err
		}
		body["b"] = jb
	}
	out, _ := json.Marshal(body)
	return out, 200, nil
}

// handlePerfSimReport answers one run as a self-contained HTML page, or with
// ?vs=RUN the two compared (vs is the reference, A).
func (a *App) handlePerfSimReport(w http.ResponseWriter, r *http.Request) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return
	}
	nid, rid, vs := r.PathValue("nid"), r.PathValue("rid"), r.URL.Query().Get("vs")
	ra, rb := rid, ""
	if vs != "" {
		ra, rb = vs, rid
	}
	body, code, err := a.perfSimTwoRuns(r.Context(), st, nid, ra, rb)
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	dep, ok := a.perfSimRenderer(st, nid)
	if !ok {
		writeErr(w, http.StatusConflict, "reports are drawn by a running Performance Sim: deploy one in this stack (the runs themselves are kept)")
		return
	}
	code, out, err := a.perfSimDo(r.Context(), st, dep, "POST", "/api/report", body, 60*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "the sim did not answer: "+err.Error())
		return
	}
	if code != 200 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		w.Write(out)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.URL.Query().Get("download") != "" {
		name := "perfsim-report-" + rid
		if vs != "" {
			name = "perfsim-compare-" + vs + "-" + rid
		}
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.html"`)
	}
	w.Write(out)
}

// handlePerfSimCompare answers run b measured against run a, as JSON.
func (a *App) handlePerfSimCompare(w http.ResponseWriter, r *http.Request) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return
	}
	nid, q := r.PathValue("nid"), r.URL.Query()
	if q.Get("a") == "" || q.Get("b") == "" {
		writeErr(w, http.StatusBadRequest, "name both runs: ?a=RUN&b=RUN (b is measured against a)")
		return
	}
	body, code, err := a.perfSimTwoRuns(r.Context(), st, nid, q.Get("a"), q.Get("b"))
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	dep, ok := a.perfSimRenderer(st, nid)
	if !ok {
		writeErr(w, http.StatusConflict, "comparisons are worked out by a running Performance Sim: deploy one in this stack (the runs themselves are kept)")
		return
	}
	code, out, err := a.perfSimDo(r.Context(), st, dep, "POST", "/api/compare", body, 60*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "the sim did not answer: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	w.Write(out)
}

// ---------------------------------------------------------------- harvest

// perfSimHarvestState is what has been copied from each sim, by stack/node:
// the last event and which runs are archived.
var perfSimHarvestState = struct {
	sync.Mutex
	lastEvent map[string]int64
	lastRuns  map[string]time.Time
	container map[string]string // the sim's container the cursor belongs to
}{lastEvent: map[string]int64{}, lastRuns: map[string]time.Time{}, container: map[string]string{}}

type perfSimEvent struct {
	T     int64  `json:"t"`
	Level string `json:"level"`
	Text  string `json:"text"`
	Kind  string `json:"kind"`
	Seq   int64  `json:"seq"`
}

// perfSimHarvest copies a sim's new events into the stack's history and its
// new runs into the data folder. It runs after each successful sync poll.
func (a *App) perfSimHarvest(ctx context.Context, st Stack, dep Deployment) {
	key := fmt.Sprintf("%d/%s", st.ID, dep.NodeID)
	perfSimHarvestState.Lock()
	since, seen := perfSimHarvestState.lastEvent[key]
	lastRuns := perfSimHarvestState.lastRuns[key]
	// A new container (the sim redeployed) counts its events from 1 again,
	// below the cursor, so asking for those after it would return nothing
	// for as long as it ran: start over, and copy everything it has.
	if c, ok := perfSimHarvestState.container[key]; ok && c != dep.ContainerID {
		since, seen = 0, true
	}
	perfSimHarvestState.container[key] = dep.ContainerID
	perfSimHarvestState.Unlock()

	code, b, err := a.perfSimDo(ctx, st, dep, "GET", "/api/events?since="+strconv.FormatInt(since, 10), nil, 5*time.Second)
	if err == nil && code == 200 {
		var evs []perfSimEvent
		if json.Unmarshal(b, &evs) == nil {
			top := since
			for _, e := range evs {
				if e.Seq > top {
					top = e.Seq
				}
			}
			if len(evs) > 0 && evs[0].Seq <= since {
				// The sim restarted and counts from 1 again.
				top = 0
			}
			// On DBCanvas's own start, the sim's history so far is not news:
			// take the cursor without copying, so a restart does not repeat it.
			if seen {
				sev := map[string]string{"ok": "success", "bad": "error", "warn": "warning"}
				for _, e := range evs {
					if e.Seq <= since {
						continue
					}
					s := sev[e.Level]
					if s == "" {
						s = "info"
					}
					a.store.AddLiveEvent(st.ID, liveEvent{NodeID: dep.NodeID, At: e.T, Kind: "action", Severity: s,
						Title: "Performance Sim: " + e.Text, Actor: "perfsim"})
				}
			}
			perfSimHarvestState.Lock()
			perfSimHarvestState.lastEvent[key] = top
			perfSimHarvestState.Unlock()
		}
	} else if code == http.StatusNotFound {
		// A sim from before events existed: nothing to copy.
		perfSimHarvestState.Lock()
		perfSimHarvestState.lastEvent[key] = 0
		perfSimHarvestState.Unlock()
	}

	if time.Since(lastRuns) < 10*time.Second {
		return
	}
	perfSimHarvestState.Lock()
	perfSimHarvestState.lastRuns[key] = time.Now()
	perfSimHarvestState.Unlock()
	code, b, err = a.perfSimDo(ctx, st, dep, "GET", "/api/runs", nil, 5*time.Second)
	if err != nil || code != 200 {
		return
	}
	var list []perfSimRunSummary
	if json.Unmarshal(b, &list) != nil {
		return
	}
	dir, err := perfSimRunDir(st.ID, dep.NodeID)
	if err != nil {
		return
	}
	for _, s := range list {
		if !perfSimRunID.MatchString(s.ID) {
			continue
		}
		path := filepath.Join(dir, s.ID+".json")
		if _, err := os.Stat(path); err == nil {
			continue
		}
		code, run, err := a.perfSimDo(ctx, st, dep, "GET", "/api/runs/"+s.ID, nil, 30*time.Second)
		if err != nil || code != 200 {
			continue
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			log.Printf("perfsim runs: %v", err)
			return
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, run, 0o600); err == nil {
			os.Rename(tmp, path)
		}
	}
}
