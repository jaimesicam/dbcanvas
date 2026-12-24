package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// opscaptureapi.go: the endpoints of Capture now.
//
//	GET  /api/opsummary/capture/options     the clusters, the options, and the command they make
//	POST /api/opsummary/capture/kubeconfig  what a pasted kubeconfig holds, and whether it can be used
//	POST /api/opsummary/capture             start one
//	GET  /api/opsummary/capture?job=        how it goes

func init() {
	opsRoutes = append(opsRoutes,
		apiRoute{Method: "GET", Path: "/api/opsummary/capture/options", Group: gOpSum, Handler: m((*App).handleOpsCaptureOptions),
			Summary: "The clusters a cluster-dump can be captured from, with each one's job, and the collector's options. ?src=, ?ns=a,b, ?resource=, ?nosummaries=1, ?lines=, ?noextra=1: the command they make and what is done to the archive afterwards; ?namespaces=1: also the cluster's namespaces."},
		apiRoute{Method: "POST", Path: "/api/opsummary/capture/kubeconfig", Group: gOpSum, Auth: authAdmin, ReadOnly: true, Handler: m((*App).handleOpsCaptureKubeconfig),
			Summary: "What a kubeconfig holds, for a capture: {\"kubeconfig\", \"context\", \"try\"} → its contexts, and with try its version and namespaces. Nothing of it is stored."},
		apiRoute{Method: "POST", Path: "/api/opsummary/capture", Group: gOpSum, Handler: m((*App).handleOpsCaptureStart),
			Summary: "Start a cluster-dump capture: {\"src\": \"live:<stack>/<frame>\" | \"kc:<id>\" | \"kubeconfig\", \"options\": {\"namespaces\", \"resource\", \"noSummaries\", \"logLines\", \"noExtra\"}}; with src kubeconfig also \"kubeconfig\", \"context\" and \"name\". A kubeconfig is used for this capture and never stored."},
		apiRoute{Method: "GET", Path: "/api/opsummary/capture", Group: gOpSum, Handler: m((*App).handleOpsCaptureStatus),
			Summary: "How a capture goes: ?job= as the start answered it. status idle, running, done or error; message; the kept capture's id as dump; warnings."})
}

type opsCaptureCluster struct {
	Src       string        `json:"src"`
	Kind      string        `json:"kind"` // k3d | kubeadm | kubeconfig
	Label     string        `json:"label"`
	Stack     string        `json:"stack,omitempty"`
	Operators []string      `json:"operators"`
	Server    string        `json:"server,omitempty"`
	Extra     bool          `json:"extra"` // the supplement can be read
	Job       *captureState `json:"job"`
}

type opsCaptureCommand struct {
	Version string   `json:"version"` // of percona-toolkit
	Line    string   `json:"line"`
	After   []string `json:"after"` // what DBCanvas does to the archive then, in words
}

// opsJobKey is the place of a job in App.captures.
func opsJobKey(id string) string {
	if ref, ok := strings.CutPrefix(id, "live:"); ok {
		if st, fid, ok := strings.Cut(ref, "/"); ok {
			if n, err := strconv.ParseInt(st, 10, 64); err == nil {
				return k8sCollectKey(n, fid)
			}
		}
	}
	return captureKey(0, id, k8sCollectKind)
}

func (a *App) opsCaptureClusters(ctx context.Context) []opsCaptureCluster {
	out := []opsCaptureCluster{}
	for _, t := range a.k8sTargets(ctx) {
		c := opsCaptureCluster{Src: t.Src, Kind: t.Kind, Label: t.Label, Stack: t.StackName, Operators: t.Operators, Extra: true, Job: a.opsJob(opsJobKey(t.Src))}
		if len(c.Operators) == 0 && t.Operator != "" {
			c.Operators = []string{t.Operator}
		}
		out = append(out, c)
	}
	list, _ := a.store.K8sClusters()
	for _, k := range list {
		out = append(out, opsCaptureCluster{Src: k.Src, Kind: "kubeconfig", Label: k.Name, Server: k.Server, Job: a.opsJob(opsJobKey(k.Src))})
	}
	for i := range out {
		out[i].Operators = opsSome(out[i].Operators)
	}
	return out
}

func (a *App) handleOpsCaptureOptions(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	q := r.URL.Query()
	src := q.Get("src")
	v := opsCollector37
	if seen := opsCollectorSeen.Load(); seen != nil {
		v = *seen
	}
	out := map[string]any{"collector": map[string]any{"version": v.Version, "guessed": v.guessed},
		"limits": map[string]int{"logLines": opsLogLinesMax, "namespaces": opsNamespacesMax, "previousLines": opsExtraLogLines, "minutes": int(k8sCollectTimeout.Minutes())}}
	clusters := []opsCaptureCluster{}
	if q.Get("clusters") != "0" {
		clusters = a.opsCaptureClusters(r.Context())
	}
	out["clusters"] = clusters
	res := []map[string]string{}
	for _, x := range opsResources {
		res = append(res, map[string]string{"id": x[0], "label": x[1]})
	}
	out["resources"] = res

	o := opsCaptureOptions{Namespaces: strings.Split(q.Get("ns"), ","), Resource: q.Get("resource"), NoSummaries: q.Get("nosummaries") == "1", NoExtra: q.Get("noextra") == "1"}
	var err error
	if s := q.Get("lines"); s != "" {
		if o.LogLines, err = strconv.Atoi(s); err != nil {
			o.LogLines = -1
		}
	}
	if o, err = opsCheckOptions(o); err != nil {
		out["problem"] = err.Error()
	}
	operator := q.Get("operator")
	var t *opsCaptureTarget
	if src != "" && src != "kubeconfig" {
		if t, err = a.opsTargetOf(r.Context(), src); err != nil {
			writeErr(w, http.StatusNotFound, err.Error())
			return
		}
		operator = t.Operator
	}
	commands := []opsCaptureCommand{}
	if out["problem"] == nil {
		for _, c := range []opsCollector{v, opsCollector36} {
			if c.Modern == v.Modern && c.Version != v.Version {
				continue // the installed one is of that kind already
			}
			commands = append(commands, opsCaptureCommand{Version: c.Version, Line: opsCollectLine(c, o, operator), After: opsAfterwards(c, o)})
		}
	}
	out["commands"] = commands
	if t != nil && q.Get("namespaces") == "1" {
		out["namespaces"], out["namespacesSay"] = opsNamespacesOf(r.Context(), t)
	}
	writeJSON(w, http.StatusOK, out)
}

// opsNamespacesOf lists a cluster's namespaces to choose from, the system's last, or says why not.
func opsNamespacesOf(ctx context.Context, t *opsCaptureTarget) ([]string, string) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	out := []string{}
	api, err := t.connect(ctx)
	if err != nil {
		return out, k8sPlainErr(err)
	}
	defer api.close()
	x := &opsExtraRead{ctx: ctx, api: api, info: &opsCaptureInfo{}}
	err = x.list(k8sResource{"", "v1", "namespaces", "Namespace"}, opsPartial, func(raw json.RawMessage) bool {
		var n struct{ Metadata struct{ Name string } }
		if json.Unmarshal(raw, &n) == nil && n.Metadata.Name != "" {
			out = append(out, n.Metadata.Name)
		}
		return len(out) < 2000
	})
	if err != nil {
		if k8sAPICode(err) == http.StatusForbidden {
			return out, "this access may not list the namespaces, so type their names"
		}
		return out, k8sPlainErr(err)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := isSystemNamespace(out[i]), isSystemNamespace(out[j]); a != b {
			return b
		}
		return out[i] < out[j]
	})
	return out, ""
}

// opsReachable asks a cluster given by a kubeconfig for its version, before a container is made for it.
func opsReachable(ctx context.Context, t *opsCaptureTarget) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	api, err := t.connect(ctx)
	if err != nil {
		return "", err
	}
	defer api.close()
	b, err := api.get(ctx, "/version")
	if err != nil {
		return "", k8sConnectErr(err, t.server)
	}
	var v struct{ GitVersion string }
	if json.Unmarshal(b, &v) != nil || v.GitVersion == "" {
		return "", errors.New("what answers at that address is not a Kubernetes API server")
	}
	return v.GitVersion, nil
}

type opsCaptureIn struct {
	Src        string            `json:"src"`
	Kubeconfig string            `json:"kubeconfig"`
	Context    string            `json:"context"`
	Name       string            `json:"name"`
	Try        bool              `json:"try"`
	Options    opsCaptureOptions `json:"options"`
}

// opsCaptureBody reads a request. What is wrong with it is said without quoting it.
func opsCaptureBody(w http.ResponseWriter, r *http.Request) (in opsCaptureIn, ok bool) {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*k8sKubeconfigMax)).Decode(&in)
	var big *http.MaxBytesError
	switch {
	case errors.As(err, &big), len(in.Kubeconfig) > k8sKubeconfigMax:
		writeErr(w, http.StatusRequestEntityTooLarge, "that is too large to be a kubeconfig")
	case err != nil:
		writeErr(w, http.StatusBadRequest, "invalid request body")
	default:
		in.Name, in.Context = strings.TrimSpace(in.Name), strings.TrimSpace(in.Context)
		if len([]rune(in.Name)) > 80 {
			writeErr(w, http.StatusBadRequest, "the name is longer than 80 characters")
			return in, false
		}
		return in, true
	}
	return in, false
}

func (a *App) handleOpsCaptureKubeconfig(w http.ResponseWriter, r *http.Request) {
	in, ok := opsCaptureBody(w, r)
	if !ok {
		return
	}
	list, current, err := k8sKubeconfigContexts([]byte(in.Kubeconfig))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	in.Context = orDefault(in.Context, current)
	out := map[string]any{"contexts": list, "current": current, "context": in.Context, "namespaces": []string{}}
	t, err := opsGivenTarget("kubeconfig:", in.Name, []byte(in.Kubeconfig), in.Context)
	if err == nil && in.Try {
		if out["version"], err = opsReachable(r.Context(), t); err == nil {
			out["namespaces"], out["namespacesSay"] = opsNamespacesOf(r.Context(), t)
		}
	}
	if err != nil {
		out["problem"] = err.Error()
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleOpsCaptureStart(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	in, ok := opsCaptureBody(w, r)
	if !ok {
		return
	}
	o, err := opsCheckOptions(in.Options)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var t *opsCaptureTarget
	if in.Src == "kubeconfig" {
		if p, ok := principalOf(r); ok && p.Guest != nil {
			writeErr(w, http.StatusForbidden, "only the host can give a kubeconfig")
			return
		}
		a.opsForgetJobs(time.Now())
		id := make([]byte, 6)
		rand.Read(id)
		t, err = opsGivenTarget("kubeconfig:"+hex.EncodeToString(id), in.Name, []byte(in.Kubeconfig), in.Context)
	} else {
		if in.Kubeconfig != "" {
			writeErr(w, http.StatusBadRequest, "a kubeconfig goes with src kubeconfig only")
			return
		}
		t, err = a.opsTargetOf(r.Context(), in.Src)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !t.ours { // said now rather than by a container that cannot reach it either
		if _, err := opsReachable(r.Context(), t); err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	if !a.opsStartCapture(r.Context(), t, o) {
		writeErr(w, http.StatusConflict, errOpsCapturing.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": t.ID, "label": t.Label, "state": a.opsJob(t.key)})
}

// opsForgetJobs drops the ended jobs of kubeconfigs that were given once: nothing asks for them later.
func (a *App) opsForgetJobs(now time.Time) {
	a.captures.Range(func(k, v any) bool {
		key, _ := k.(string)
		if st, ok := v.(*captureState); ok && strings.HasPrefix(key, "0/kubeconfig:") && st.Status != captureRunning {
			if at, err := time.Parse(time.RFC3339, st.Finished); err == nil && now.Sub(at) > time.Hour {
				a.captures.Delete(k)
			}
		}
		return true
	})
}

func (a *App) handleOpsCaptureStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	job := r.URL.Query().Get("job")
	if job == "" {
		writeErr(w, http.StatusBadRequest, "job is missing: the start of a capture answers it")
		return
	}
	writeJSON(w, http.StatusOK, a.opsJob(opsJobKey(job)))
}
