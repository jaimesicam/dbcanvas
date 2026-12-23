package pagerpanic

import (
	"fmt"
	"math/rand"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Env is what DBCanvas knows about the cluster a game plays against.
type Env struct {
	ControlPlane string   `json:"controlPlane"` // host name of the control plane
	Workers      []string `json:"workers"`      // host names of the workers, in order
	CNI          string   `json:"cni"`          // "calico" or "flannel"
	Version      string   `json:"version"`      // vX.Y.Z
	// Nodes are each node's facts by host name, probed by the systems check; a host with no
	// entry has not been probed and meets no node requirement.
	Nodes map[string]NodeFacts `json:"nodes,omitempty"`
	// Addons are the bank add-ons installed and ready on the cluster.
	Addons []string `json:"addons,omitempty"`
}

// NodeFacts is what the systems check found on one node.
type NodeFacts struct {
	Runtime  string `json:"runtime"` // "container" or "vm"
	AppArmor bool   `json:"apparmor"`
	Seccomp  bool   `json:"seccomp"`
}

// Runtimes a node runs as.
const (
	RuntimeContainer = "container"
	RuntimeVM        = "vm"
)

// HasAddon reports whether the add-on is installed and ready.
func (env Env) HasAddon(name string) bool {
	for _, a := range env.Addons {
		if a == name {
			return true
		}
	}
	return false
}

// Instance is one drawing of a task: its vars chosen, ready to run.
type Instance struct {
	ID     string            `json:"id"`
	TaskID string            `json:"task"`
	Seed   int64             `json:"seed"`
	Worker string            `json:"worker"`
	Vars   map[string]string `json:"vars"`
	At     int64             `json:"at,omitempty"` // when it was set up (ms)
}

var tmplRe = regexp.MustCompile(`\{\{\s*([a-z_][a-z0-9_]*)((?:\s+[^\s}]+)*)\s*\}\}`)

// Instantiate chooses a task's random values. The same seed gives the same values, which
// is what lets a game be replayed.
func (t Task) Instantiate(seed int64, env Env) (Instance, error) {
	rng := rand.New(rand.NewSource(seed))
	inst := Instance{TaskID: t.ID, Seed: seed, Vars: map[string]string{}}
	inst.Vars["control_plane"] = env.ControlPlane
	if len(env.Workers) > 0 {
		// {{worker}} is drawn from the workers that meet the task's node requirements
		// (apparmor, seccomp, vm); with none, from every worker.
		pool := env.Workers
		if t.targets()["worker"] {
			if ok := env.workersMeeting(t.nodeRequires()); len(ok) > 0 {
				pool = ok
			}
		}
		inst.Worker = pool[rng.Intn(len(pool))]
		inst.Vars["worker"] = inst.Worker
		for i, w := range env.Workers {
			inst.Vars[fmt.Sprintf("worker_%d", i+1)] = w
		}
		// other_worker is a worker that is not {{worker}}, for tasks that move pods; one
		// from the same pool when there is one.
		inst.Vars["other_worker"] = inst.Worker
		for _, w := range append(append([]string(nil), pool...), env.Workers...) {
			if w != inst.Worker {
				inst.Vars["other_worker"] = w
				break
			}
		}
	}
	// Vars may use one another, in any order; resolve them in rounds, sorted so the
	// random draws happen in the same order every time.
	names := make([]string, 0, len(t.Vars))
	for k := range t.Vars {
		names = append(names, k)
	}
	sort.Strings(names)
	pending := map[string]string{}
	for _, k := range names {
		pending[k] = t.Vars[k]
	}
	for len(pending) > 0 {
		progress := false
		for _, k := range names {
			v, ok := pending[k]
			if !ok || !refsResolved(v, inst.Vars) {
				continue
			}
			out, err := expand(v, inst.Vars, rng)
			if err != nil {
				return inst, fmt.Errorf("var %s: %v", k, err)
			}
			inst.Vars[k] = out
			delete(pending, k)
			progress = true
		}
		if !progress {
			var left []string
			for k := range pending {
				left = append(left, k)
			}
			sort.Strings(left)
			return inst, fmt.Errorf("vars %s refer to each other or to a var that does not exist", strings.Join(left, ", "))
		}
	}
	inst.ID = fmt.Sprintf("%s-%x", t.ID, uint32(seed))
	return inst, nil
}

func refsResolved(v string, vars map[string]string) bool {
	for _, m := range tmplRe.FindAllStringSubmatch(v, -1) {
		if isGenerator(m[1]) {
			continue
		}
		if _, ok := vars[m[1]]; !ok {
			return false
		}
	}
	return true
}

func isGenerator(name string) bool { return name == "rand" || name == "pick" || name == "int" }

const randAlphabet = "abcdefghijkmnpqrstuvwxyz23456789"

func expand(s string, vars map[string]string, rng *rand.Rand) (string, error) {
	var err error
	out := tmplRe.ReplaceAllStringFunc(s, func(m string) string {
		p := tmplRe.FindStringSubmatch(m)
		name, args := p[1], strings.Fields(p[2])
		switch name {
		case "rand":
			n := 4
			if len(args) > 0 {
				if v, e := strconv.Atoi(args[0]); e == nil && v > 0 && v <= 32 {
					n = v
				}
			}
			b := make([]byte, n)
			for i := range b {
				b[i] = randAlphabet[rng.Intn(len(randAlphabet))]
			}
			return string(b)
		case "pick":
			if len(args) == 0 {
				err = fmt.Errorf("{{pick}} needs at least one choice")
				return m
			}
			return args[rng.Intn(len(args))]
		case "int":
			if len(args) != 2 {
				err = fmt.Errorf("{{int lo hi}} needs two numbers")
				return m
			}
			lo, e1 := strconv.Atoi(args[0])
			hi, e2 := strconv.Atoi(args[1])
			if e1 != nil || e2 != nil || hi < lo {
				err = fmt.Errorf("{{int %s %s}}: two numbers, low first", args[0], args[1])
				return m
			}
			return strconv.Itoa(lo + rng.Intn(hi-lo+1))
		}
		v, ok := vars[name]
		if !ok {
			err = fmt.Errorf("{{%s}} is not a var of this task", name)
			return m
		}
		return v
	})
	return out, err
}

// render fills a string from the vars. Generators are not allowed here: a value that
// changed every time it was rendered would make a check disagree with its setup.
func render(s string, vars map[string]string) (string, error) {
	var err error
	out := tmplRe.ReplaceAllStringFunc(s, func(m string) string {
		p := tmplRe.FindStringSubmatch(m)
		if isGenerator(p[1]) {
			err = fmt.Errorf("{{%s}} can only be used in vars", p[1])
			return m
		}
		v, ok := vars[p[1]]
		if !ok {
			err = fmt.Errorf("{{%s}} is not a var of this task", p[1])
			return m
		}
		return v
	})
	return out, err
}

// Render fills a string with the instance's vars.
func (inst Instance) Render(s string) (string, error) { return render(s, inst.Vars) }

// Hosts resolves a step's or check's "on" to host names.
func (inst Instance) Hosts(on string, env Env) ([]string, error) {
	switch on {
	case "", "control-plane":
		return []string{env.ControlPlane}, nil
	case "worker":
		if inst.Worker == "" {
			return nil, fmt.Errorf("the cluster has no worker")
		}
		return []string{inst.Worker}, nil
	case "workers":
		return env.Workers, nil
	case "all-nodes":
		return append([]string{env.ControlPlane}, env.Workers...), nil
	}
	n, _ := strconv.Atoi(strings.TrimPrefix(on, "worker-"))
	if n < 1 || n > len(env.Workers) {
		return nil, fmt.Errorf("%s: the cluster has %d worker(s)", on, len(env.Workers))
	}
	return []string{env.Workers[n-1]}, nil
}

// StepTimeout is a step's own timeout, or the default.
func StepTimeout(d Duration, def time.Duration) time.Duration {
	if d.Duration > 0 {
		return d.Duration
	}
	return def
}

// ---------------------------------------------------------------- requirements

type require struct {
	kind  string // "cni", "workers", "k8s", "node" (a node fact), "addon"
	cni   string
	n     int    // workers: at least n; k8s: at least minor n
	fact  string // node: "apparmor", "seccomp" or "vm"
	addon string // addon: the bank add-on's name
}

func parseRequire(r string) (require, error) {
	switch r {
	case "calico", "flannel":
		return require{kind: "cni", cni: r}, nil
	case "apparmor", "seccomp", "vm":
		return require{kind: "node", fact: r}, nil
	}
	if v, ok := strings.CutPrefix(r, "workers>="); ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return require{}, fmt.Errorf("write it as workers>=2")
		}
		return require{kind: "workers", n: n}, nil
	}
	if v, ok := strings.CutPrefix(r, "k8s>=1."); ok {
		n, err := strconv.Atoi(v)
		if err != nil {
			return require{}, fmt.Errorf("write it as k8s>=1.30")
		}
		return require{kind: "k8s", n: n}, nil
	}
	if v, ok := strings.CutPrefix(r, "addon:"); ok {
		if !idRe.MatchString(v) {
			return require{}, fmt.Errorf("write it as addon:metrics-server")
		}
		return require{kind: "addon", addon: v}, nil
	}
	return require{}, fmt.Errorf("unknown requirement (calico, flannel, workers>=N, k8s>=1.N, apparmor, seccomp, vm, addon:NAME)")
}

// has reports whether a probed node has a node fact.
func (f NodeFacts) has(fact string) bool {
	switch fact {
	case "apparmor":
		return f.AppArmor
	case "seccomp":
		return f.Seccomp
	case "vm":
		return f.Runtime == RuntimeVM
	}
	return false
}

// hostMeets reports whether a host has every node fact in reqs. An unprobed host has none.
func (env Env) hostMeets(host string, reqs []require) bool {
	f, ok := env.Nodes[host]
	for _, q := range reqs {
		if !ok || !f.has(q.fact) {
			return false
		}
	}
	return true
}

func (env Env) workersMeeting(reqs []require) []string {
	var out []string
	for _, w := range env.Workers {
		if env.hostMeets(w, reqs) {
			out = append(out, w)
		}
	}
	return out
}

// nodeRequires are the task's requirements on its nodes (apparmor, seccomp, vm).
func (t Task) nodeRequires() []require {
	var out []require
	for _, r := range t.Requires {
		if q, err := parseRequire(r); err == nil && q.kind == "node" {
			out = append(out, q)
		}
	}
	return out
}

var (
	workerRefRe  = regexp.MustCompile(`\{\{\s*worker\s*\}\}`)
	workerNRefRe = regexp.MustCompile(`\{\{\s*worker_([0-9]+)\s*\}\}`)
)

// targets are the nodes a task's node requirements apply to: every node its steps,
// checks and monitor run on, and the workers its scripts name ({{worker}}, {{worker_N}}).
// The control plane counts only when nothing else does, or through all-nodes: a task that
// works on a worker runs its kubectl on the control plane without needing the feature
// there. Keys are "control-plane", "worker", "worker-N", "workers" and "all-nodes".
func (t Task) targets() map[string]bool {
	out := map[string]bool{}
	add := func(on string) {
		if on != "" && on != "control-plane" {
			out[on] = true
		}
	}
	for _, ss := range [][]Step{t.Setup, t.Solve, t.Cleanup} {
		for _, s := range ss {
			add(s.On)
		}
	}
	for _, c := range t.Check {
		add(c.On)
	}
	if t.Monitor != nil {
		add(t.Monitor.On)
	}
	for _, s := range t.textFields() {
		if workerRefRe.MatchString(s) {
			out["worker"] = true
		}
		for _, m := range workerNRefRe.FindAllStringSubmatch(s, -1) {
			out["worker-"+m[1]] = true
		}
	}
	if len(out) == 0 {
		out["control-plane"] = true
	}
	return out
}

// describeNodeNeed is what a set of node requirements asks of where ("a worker"), for a
// reason a player can act on.
func describeNodeNeed(reqs []require, where string) string {
	var feats []string
	vm := false
	for _, q := range reqs {
		switch q.fact {
		case "apparmor":
			feats = append(feats, "AppArmor")
		case "seccomp":
			feats = append(feats, "seccomp")
		case "vm":
			vm = true
		}
	}
	msg := ""
	switch {
	case len(feats) == 0:
		msg = "needs " + where + " to run as a VM"
	case vm:
		msg = "needs " + strings.Join(feats, " and ") + " on " + where + " that runs as a VM"
	default:
		msg = "needs " + strings.Join(feats, " and ") + " on " + where
	}
	return msg + ": run the Kubeadm nodes as VMs"
}

// nodesMeet checks node requirements against the nodes they apply to.
func (env Env) nodesMeet(reqs []require, targets map[string]bool) (bool, string) {
	if len(reqs) == 0 {
		return true, ""
	}
	keys := make([]string, 0, len(targets))
	for k := range targets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch k {
		case "control-plane":
			if !env.hostMeets(env.ControlPlane, reqs) {
				return false, describeNodeNeed(reqs, "the control plane")
			}
		case "worker":
			if len(env.workersMeeting(reqs)) == 0 {
				return false, describeNodeNeed(reqs, "a worker")
			}
		case "workers", "all-nodes":
			hosts := env.Workers
			where := "every worker"
			if k == "all-nodes" {
				hosts = append([]string{env.ControlPlane}, env.Workers...)
				where = "every node"
			}
			if len(hosts) == 0 {
				return false, describeNodeNeed(reqs, where)
			}
			for _, h := range hosts {
				if !env.hostMeets(h, reqs) {
					return false, describeNodeNeed(reqs, where)
				}
			}
		default: // worker-N
			n, _ := strconv.Atoi(strings.TrimPrefix(k, "worker-"))
			if n < 1 || n > len(env.Workers) || !env.hostMeets(env.Workers[n-1], reqs) {
				return false, describeNodeNeed(reqs, k)
			}
		}
	}
	return true, ""
}

// meets checks requirements against the cluster; node requirements apply to targets.
func (env Env) meets(requires []string, targets map[string]bool) (bool, string) {
	var nodeReqs []require
	for _, r := range requires {
		q, err := parseRequire(r)
		if err != nil {
			return false, err.Error()
		}
		switch q.kind {
		case "cni":
			if env.CNI != q.cni {
				return false, "needs the " + q.cni + " pod network"
			}
		case "workers":
			if len(env.Workers) < q.n {
				return false, fmt.Sprintf("needs %d workers", q.n)
			}
		case "k8s":
			minor := 0
			if p := strings.Split(strings.TrimPrefix(env.Version, "v"), "."); len(p) >= 2 {
				minor, _ = strconv.Atoi(p[1])
			}
			if minor < q.n {
				return false, fmt.Sprintf("needs Kubernetes 1.%d or newer", q.n)
			}
		case "addon":
			if !env.HasAddon(q.addon) {
				return false, "needs the " + q.addon + " add-on"
			}
		case "node":
			nodeReqs = append(nodeReqs, q)
		}
	}
	return env.nodesMeet(nodeReqs, targets)
}

// Supports says whether the cluster can run the task, and if not, why.
func (t Task) Supports(env Env) (bool, string) {
	return env.meets(t.Requires, t.targets())
}

// ---------------------------------------------------------------- judging a check

// Judge says whether a check's output meets what it expects, and describes what was
// wanted for the debrief. vars fill the expectation (a recorded UID, say).
func (c Check) Judge(out string, exit int, inst Instance) (ok bool, want string, err error) {
	got := strings.TrimSpace(out)
	e := c.Expect
	r := func(p *string) (string, error) { return inst.Render(*p) }
	switch {
	case e.Equals != nil:
		w, err := r(e.Equals)
		return err == nil && got == strings.TrimSpace(w), fmt.Sprintf("%q", w), err
	case e.Contains != nil:
		w, err := r(e.Contains)
		return err == nil && strings.Contains(got, w), fmt.Sprintf("contains %q", w), err
	case e.Regex != nil:
		w, err := r(e.Regex)
		if err != nil {
			return false, "", err
		}
		re, err := regexp.Compile(w)
		if err != nil {
			return false, "", err
		}
		return re.MatchString(got), "matches /" + w + "/", nil
	case e.Exit != nil:
		return exit == *e.Exit, fmt.Sprintf("exit %d", *e.Exit), nil
	case e.NonEmpty:
		return got != "", "any output", nil
	case e.Empty:
		return got == "", "no output", nil
	case e.Min != nil || e.Max != nil:
		v, perr := strconv.ParseFloat(got, 64)
		var parts []string
		if e.Min != nil {
			parts = append(parts, fmt.Sprintf("≥ %g", *e.Min))
		}
		if e.Max != nil {
			parts = append(parts, fmt.Sprintf("≤ %g", *e.Max))
		}
		want = strings.Join(parts, " and ")
		if perr != nil {
			return false, want, nil
		}
		ok = (e.Min == nil || v >= *e.Min) && (e.Max == nil || v <= *e.Max)
		return ok, want, nil
	}
	return exit == 0, "exit 0", nil
}
