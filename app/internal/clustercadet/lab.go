package clustercadet

import (
	"errors"
	"fmt"
	"math/rand"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Every lab script runs as root on the control plane with this kubeconfig, unless a check
// says it runs on another node.
const Kubeconfig = "/etc/kubernetes/admin.conf"

// LabLabel marks every namespace a lab creates, with the instance as its value, so a reset
// and the leftover sweep delete exactly what labs made.
const LabLabel = "clustercadet.lab"

var placeholderRe = regexp.MustCompile(`\{\{\s*([a-z][a-z0-9_]*)\s*\}\}`)

// LessonNSPrefix starts the namespaces lessons and their exercises work in.
const LessonNSPrefix = "cc-learn-"

// builtins are the placeholders every lab can use.
var builtins = map[string]bool{"instance": true, "control_plane": true, "worker1": true, "worker2": true, "worker3": true}

// Cluster is what a lab is drawn against.
type Cluster struct {
	ControlPlane string
	Workers      []string
}

// Instance is one lab drawn for one rep: its variables are fixed by the seed.
type Instance struct {
	ID   string            `json:"id"`
	Lab  string            `json:"lab"`
	Seed int64             `json:"seed"`
	Vars map[string]string `json:"vars"`
	// Story and Site are set when the instance is a story site (or finale step).
	Story string `json:"story,omitempty"`
	Site  string `json:"site,omitempty"`
	// At is when it was set up (ms).
	At int64 `json:"at,omitempty"`
}

// Draw picks the lab's variables for a seed. Variable values may use the built-ins (for
// example a node variable of "{{worker1}}" or "{{worker2}}").
func Draw(l *LabFile, id string, seed int64, c Cluster) (Instance, error) {
	inst := Instance{ID: id, Lab: l.ID, Seed: seed, Vars: map[string]string{"instance": id, "control_plane": c.ControlPlane}}
	for i, w := range c.Workers {
		inst.Vars["worker"+strconv.Itoa(i+1)] = w
	}
	r := rand.New(rand.NewSource(seed))
	keys := make([]string, 0, len(l.Variables))
	for k := range l.Variables {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		// Values this cluster cannot fill in ({{worker2}} on two nodes) are left out.
		var vals []string
		var lastErr error
		for _, v := range l.Variables[k] {
			out, err := inst.Render(v)
			if err != nil {
				lastErr = err
				continue
			}
			vals = append(vals, out)
		}
		if len(vals) == 0 {
			return inst, fmt.Errorf("variable %s: %v", k, lastErr)
		}
		inst.Vars[k] = vals[r.Intn(len(vals))]
	}
	return inst, nil
}

// Render fills the placeholders of s. A built-in the cluster lacks (worker2 on a two-node
// cluster) is an error, so a lab never runs half-filled.
func (inst Instance) Render(s string) (string, error) {
	var missing []string
	out := placeholderRe.ReplaceAllStringFunc(s, func(m string) string {
		k := placeholderRe.FindStringSubmatch(m)[1]
		v, ok := inst.Vars[k]
		if !ok || v == "" {
			missing = append(missing, k)
		}
		return v
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("this cluster has no value for %s", strings.Join(missing, ", "))
	}
	return out, nil
}

func (inst Instance) renderAll(list []string) ([]string, error) {
	out := make([]string, 0, len(list))
	for _, s := range list {
		r, err := inst.Render(s)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// sq quotes s for bash.
func sq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// ---------------------------------------------------------------- checks

// Check is one check of a lab: a name the learner sees and exactly one primitive.
type Check struct {
	Name string `yaml:"name" json:"name"`
	// Explain says why the check matters and the usual cause when it fails; shown in the
	// debrief next to a failed check.
	Explain  string        `yaml:"explain" json:"explain,omitempty"`
	Exists   *ObjectRef    `yaml:"exists" json:"exists,omitempty"`
	Absent   *ObjectRef    `yaml:"absent" json:"absent,omitempty"`
	JSONPath *JSONPathRef  `yaml:"jsonpath" json:"jsonpath,omitempty"`
	Ready    *ObjectRef    `yaml:"ready" json:"ready,omitempty"`
	CanI     *CanIRef      `yaml:"can_i" json:"can_i,omitempty"`
	NodeCmd  *NodeCmdRef   `yaml:"node_cmd" json:"node_cmd,omitempty"`
	File     *FileRef      `yaml:"file" json:"file,omitempty"`
	History  *HistoryCheck `yaml:"history" json:"history,omitempty"`
}

// ObjectRef names an API object.
type ObjectRef struct {
	Kind string `yaml:"kind" json:"kind"`
	Name string `yaml:"name" json:"name"`
	NS   string `yaml:"ns" json:"ns,omitempty"`
}

// JSONPathRef compares a field of an object.
type JSONPathRef struct {
	ObjectRef `yaml:",inline" json:",inline"`
	Path      string `yaml:"path" json:"path"`
	Equals    string `yaml:"equals" json:"equals"`
}

// CanIRef asks the API server whether a subject may do something.
type CanIRef struct {
	As       string `yaml:"as" json:"as"`
	Verb     string `yaml:"verb" json:"verb"`
	Resource string `yaml:"resource" json:"resource"`
	NS       string `yaml:"ns" json:"ns,omitempty"`
	Expect   string `yaml:"expect" json:"expect"` // yes | no
}

// NodeCmdRef runs a command on a node: it passes when it exits 0 (and, with expect, prints
// exactly that).
type NodeCmdRef struct {
	On     string `yaml:"on" json:"on,omitempty"` // a host, or a placeholder; the control plane by default
	Run    string `yaml:"run" json:"run"`
	Expect string `yaml:"expect" json:"expect,omitempty"`
}

// FileRef checks a file on a node.
type FileRef struct {
	On       string `yaml:"on" json:"on,omitempty"`
	Path     string `yaml:"path" json:"path"`
	Contains string `yaml:"contains" json:"contains,omitempty"`
}

// HistoryCheck is reserved for the Faster way tip; it never decides a pass.
type HistoryCheck struct {
	Used string `yaml:"used" json:"used"`
}

func (c Check) validate() error {
	if c.Name == "" {
		return errors.New("needs a name")
	}
	n := 0
	for _, set := range []bool{c.Exists != nil, c.Absent != nil, c.JSONPath != nil, c.Ready != nil, c.CanI != nil, c.NodeCmd != nil, c.File != nil, c.History != nil} {
		if set {
			n++
		}
	}
	if n != 1 {
		return errors.New("needs exactly one of exists, absent, jsonpath, ready, can_i, node_cmd, file, history")
	}
	switch {
	case c.Exists != nil && (c.Exists.Kind == "" || c.Exists.Name == ""),
		c.Absent != nil && (c.Absent.Kind == "" || c.Absent.Name == ""),
		c.Ready != nil && (c.Ready.Kind == "" || c.Ready.Name == ""):
		return errors.New("needs a kind and a name")
	case c.JSONPath != nil && (c.JSONPath.Kind == "" || c.JSONPath.Name == "" || !strings.HasPrefix(c.JSONPath.Path, "{")):
		return errors.New("jsonpath needs a kind, a name and a path like {.spec.replicas}")
	case c.CanI != nil && (c.CanI.As == "" || c.CanI.Verb == "" || c.CanI.Resource == "" || (c.CanI.Expect != "yes" && c.CanI.Expect != "no")):
		return errors.New("can_i needs as, verb, resource and expect yes or no")
	case c.NodeCmd != nil && c.NodeCmd.Run == "":
		return errors.New("node_cmd needs run")
	case c.File != nil && !strings.HasPrefix(c.File.Path, "/") && !strings.HasPrefix(c.File.Path, "{{"):
		return errors.New("file needs an absolute path")
	}
	if c.Ready != nil {
		switch strings.ToLower(c.Ready.Kind) {
		case "pod", "po", "deployment", "deploy", "statefulset", "sts", "daemonset", "ds":
		default:
			return errors.New("ready works on a pod, deployment, statefulset or daemonset")
		}
	}
	return nil
}

func nsFlag(ns string) string {
	if ns == "" {
		return ""
	}
	return " -n " + sq(ns)
}

// body is the bash that runs one check: it exits non-zero on failure, and its last line of
// output is the reason shown to the learner.
func (c Check) body(inst Instance) (string, error) {
	r := func(s string) (string, error) { return inst.Render(s) }
	var b strings.Builder
	switch {
	case c.Exists != nil || c.Absent != nil:
		o := c.Exists
		if o == nil {
			o = c.Absent
		}
		kind, err := r(o.Kind)
		if err != nil {
			return "", err
		}
		name, err := r(o.Name)
		if err != nil {
			return "", err
		}
		ns, err := r(o.NS)
		if err != nil {
			return "", err
		}
		get := "kubectl get " + sq(kind) + " " + sq(name) + nsFlag(ns) + " -o name >/dev/null 2>&1"
		where := kind + "/" + name
		if ns != "" {
			where += " in " + ns
		}
		if c.Exists != nil {
			fmt.Fprintf(&b, "%s || { echo %s; exit 1; }\n", get, sq("not found: "+where))
		} else {
			fmt.Fprintf(&b, "if %s; then echo %s; exit 1; fi\n", get, sq("still there: "+where))
		}
	case c.JSONPath != nil:
		o := c.JSONPath
		vals, err := inst.renderAll([]string{o.Kind, o.Name, o.NS, o.Path, o.Equals})
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "v=$(kubectl get %s %s%s -o jsonpath=%s 2>&1) || { echo \"$v\" | tail -n1; exit 1; }\n", sq(vals[0]), sq(vals[1]), nsFlag(vals[2]), sq(vals[3]))
		fmt.Fprintf(&b, "[ \"$v\" = %s ] || { echo \"found ${v:-nothing}, want \"%s; exit 1; }\n", sq(vals[4]), sq(vals[4]))
	case c.Ready != nil:
		o := c.Ready
		vals, err := inst.renderAll([]string{o.Kind, o.Name, o.NS})
		if err != nil {
			return "", err
		}
		switch strings.ToLower(vals[0]) {
		case "pod", "po":
			fmt.Fprintf(&b, "out=$(kubectl wait --for=condition=Ready pod/%s%s --timeout=3s 2>&1) || { echo \"$out\" | tail -n1; exit 1; }\n", sq(vals[1]), nsFlag(vals[2]))
		default:
			fmt.Fprintf(&b, "out=$(kubectl rollout status %s/%s%s --timeout=3s 2>&1) || { echo \"$out\" | tail -n1; exit 1; }\n", sq(vals[0]), sq(vals[1]), nsFlag(vals[2]))
		}
	case c.CanI != nil:
		o := c.CanI
		vals, err := inst.renderAll([]string{o.As, o.Verb, o.Resource, o.NS})
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "out=$(kubectl auth can-i %s %s%s --as=%s 2>/dev/null)\n", sq(vals[1]), sq(vals[2]), nsFlag(vals[3]), sq(vals[0]))
		fmt.Fprintf(&b, "[ \"$out\" = %s ] || { echo \"can-i says ${out:-nothing}, want %s\"; exit 1; }\n", sq(o.Expect), o.Expect)
	case c.NodeCmd != nil:
		run, err := r(c.NodeCmd.Run)
		if err != nil {
			return "", err
		}
		if c.NodeCmd.Expect == "" {
			fmt.Fprintf(&b, "%s\n", run)
		} else {
			want, err := r(c.NodeCmd.Expect)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "out=$( %s ) || exit 1\n[ \"$out\" = %s ] || { echo \"found ${out:-nothing}, want \"%s; exit 1; }\n", run, sq(want), sq(want))
		}
	case c.File != nil:
		vals, err := inst.renderAll([]string{c.File.Path, c.File.Contains})
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "test -e %s || { echo %s; exit 1; }\n", sq(vals[0]), sq("no file "+vals[0]))
		if vals[1] != "" {
			fmt.Fprintf(&b, "grep -qF -- %s %s || { echo %s; exit 1; }\n", sq(vals[1]), sq(vals[0]), sq(vals[0]+" does not contain "+vals[1]))
		}
	case c.History != nil:
		b.WriteString("true\n")
	}
	return b.String(), nil
}

// on is the node a check runs on ("" is the control plane).
func (c Check) on(inst Instance) (string, error) {
	var on string
	switch {
	case c.NodeCmd != nil:
		on = c.NodeCmd.On
	case c.File != nil:
		on = c.File.On
	}
	if on == "" {
		return "", nil
	}
	return inst.Render(on)
}

// CheckScript is one script that runs several checks on one node and prints a line for
// each: "CCCHECK <index> <exit code> <last line of output>".
type CheckScript struct {
	Node    string // "" is the control plane
	Script  string
	Indexes []int
}

const checkMarker = "CCCHECK"

// CheckScripts groups a lab's checks by the node they run on.
func CheckScripts(l *LabFile, inst Instance) ([]CheckScript, []string, error) {
	var names []string
	byNode := map[string]*CheckScript{}
	var order []string
	for i, c := range l.Checks {
		name, err := inst.Render(c.Name)
		if err != nil {
			return nil, nil, err
		}
		names = append(names, name)
		if c.History != nil {
			continue
		}
		node, err := c.on(inst)
		if err != nil {
			return nil, nil, err
		}
		if node == inst.Vars["control_plane"] {
			node = ""
		}
		body, err := c.body(inst)
		if err != nil {
			return nil, nil, err
		}
		cs := byNode[node]
		if cs == nil {
			cs = &CheckScript{Node: node}
			byNode[node] = cs
			order = append(order, node)
		}
		cs.Indexes = append(cs.Indexes, i)
		cs.Script += fmt.Sprintf("out=$( ( set +e\n%s) 2>&1 ); rc=$?\nprintf '%s %d %%d %%s\\n' \"$rc\" \"$(printf '%%s' \"$out\" | tail -n1 | tr -d '\\r' | cut -c1-300)\"\n", body, checkMarker, i)
	}
	var out []CheckScript
	for _, n := range order {
		cs := byNode[n]
		cs.Script = "export KUBECONFIG=" + Kubeconfig + "\n" + cs.Script
		out = append(out, *cs)
	}
	return out, names, nil
}

// CheckResult is one check's outcome.
type CheckResult struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// ParseChecks reads a check script's output into results (indexes into names).
func ParseChecks(out string, results []CheckResult) {
	for _, line := range strings.Split(out, "\n") {
		f := strings.SplitN(strings.TrimSpace(line), " ", 4)
		if len(f) < 3 || f[0] != checkMarker {
			continue
		}
		i, err1 := strconv.Atoi(f[1])
		rc, err2 := strconv.Atoi(f[2])
		if err1 != nil || err2 != nil || i < 0 || i >= len(results) {
			continue
		}
		results[i].OK = rc == 0
		if len(f) == 4 && rc != 0 {
			results[i].Detail = f[3]
		}
		if rc != 0 && results[i].Detail == "" {
			results[i].Detail = "exit " + f[2]
		}
	}
}

// ---------------------------------------------------------------- setup and reset

// SetupScript creates the lab's namespaces (labelled with the instance, refusing one that
// exists and is not a lab's) and runs the lab's setup.
func SetupScript(l *LabFile, inst Instance) (string, error) {
	var b strings.Builder
	b.WriteString("set -e\nexport KUBECONFIG=" + Kubeconfig + "\n")
	nss, err := inst.renderAll(l.Namespaces)
	if err != nil {
		return "", err
	}
	for _, ns := range nss {
		fmt.Fprintf(&b, "if kubectl get ns %s >/dev/null 2>&1; then\n  owner=$(kubectl get ns %s -o jsonpath='{.metadata.labels.clustercadet\\.lab}')\n", sq(ns), sq(ns))
		// A lesson's namespace (cc-learn-*) is Cluster Cadet's even when the learner made it
		// while following the lesson: an exercise starts it afresh.
		if !strings.HasPrefix(ns, LessonNSPrefix) {
			fmt.Fprintf(&b, "  if [ -z \"$owner\" ]; then echo %s >&2; exit 3; fi\n", sq("namespace "+ns+" already exists and was not made by a lab; delete it (kubectl delete ns "+ns+") and start again"))
		}
		fmt.Fprintf(&b, "  kubectl delete ns %s --wait=true --timeout=60s >/dev/null\nfi\n", sq(ns))
		fmt.Fprintf(&b, "kubectl create ns %s >/dev/null\nkubectl label ns %s %s=%s --overwrite >/dev/null\n", sq(ns), sq(ns), LabLabel, sq(inst.ID))
	}
	setup, err := inst.Render(l.Setup)
	if err != nil {
		return "", err
	}
	b.WriteString(setup)
	b.WriteString("\n")
	return b.String(), nil
}

// ResetScript runs the lab's own reset, then deletes the namespaces labelled with the
// instance. Every step runs even when one fails.
func ResetScript(l *LabFile, inst Instance) string {
	var b strings.Builder
	b.WriteString("export KUBECONFIG=" + Kubeconfig + "\n")
	if l != nil && l.Reset != "" {
		if reset, err := inst.Render(l.Reset); err == nil {
			b.WriteString("( set +e\n" + reset + "\n) || true\n")
		}
	}
	fmt.Fprintf(&b, "kubectl delete ns -l %s=%s --wait=false >/dev/null 2>&1 || true\n", LabLabel, sq(inst.ID))
	return b.String()
}

// SolveScript is the lab's reference solution, for the self-test.
func SolveScript(l *LabFile, inst Instance) (string, error) {
	solve, err := inst.Render(l.Solve)
	if err != nil {
		return "", err
	}
	return "set -e\nexport KUBECONFIG=" + Kubeconfig + "\n" + solve + "\n", nil
}

// HealthScript is the preflight: every node Ready, the Pods of kube-system and the other
// system namespaces (Calico, Traefik, local-path) running and ready, every APIService
// available (an unavailable one stops namespace deletion), and lab namespaces of instances no
// longer active swept away. It prints one PROBLEM line per
// problem.
func HealthScript(active []string) string {
	var b strings.Builder
	b.WriteString("export KUBECONFIG=" + Kubeconfig + "\n")
	b.WriteString(`nodes=$(kubectl get nodes --no-headers 2>&1) || { echo "PROBLEM the API server does not answer: $(echo "$nodes" | tail -n1)"; exit 0; }
echo "$nodes" | awk '$2 !~ /^Ready/ {print "PROBLEM node " $1 " is " $2}'
kubectl get pods -n kube-system --no-headers 2>/dev/null | awk '$3 != "Running" && $3 != "Completed" && $3 != "Succeeded" {print "PROBLEM kube-system/" $1 " is " $3}'
kubectl get pods -n kube-system --no-headers 2>/dev/null | awk '{split($2, r, "/"); if ($3 == "Running" && r[1] != r[2]) print "PROBLEM kube-system/" $1 " is running but not ready (" $2 ")"}'
echo "$nodes" | awk '$2 ~ /SchedulingDisabled/ {print "PROBLEM node " $1 " is cordoned"}'
# Two Calico parts do not recover by themselves after the API server was away for a while: the
# operator stays in crash-loop back-off, and the Calico API server keeps a ConfigMap informer
# that never syncs (its APIService then blocks every namespace deletion). Give them a fresh
# Pod; the checks below still report them until they are back.
kubectl -n tigera-operator get pods --no-headers 2>/dev/null | awk '$3 == "CrashLoopBackOff" {print $1}' | xargs -r kubectl -n tigera-operator delete pod --wait=false >/dev/null 2>&1
now=$(date +%s)
kubectl -n calico-system get pods -l apiserver=true -o jsonpath='{range .items[*]}{.metadata.name}{" "}{.status.containerStatuses[0].ready}{" "}{.metadata.creationTimestamp}{"\n"}{end}' 2>/dev/null | while read -r p r t; do
  [ "$r" = false ] && [ $((now - $(date -d "$t" +%s 2>/dev/null || echo $now))) -gt 120 ] && kubectl -n calico-system delete pod "$p" --wait=false >/dev/null 2>&1
done
kubectl get pods -A --no-headers 2>/dev/null | awk '$1 != "kube-system" && $1 ~ /^(.*-system|tigera-operator|traefik|local-path-storage)$/ {split($3, r, "/"); if ($4 != "Running" && $4 != "Completed" && $4 != "Succeeded") print "PROBLEM " $1 "/" $2 " is " $4; else if ($4 == "Running" && r[1] != r[2]) print "PROBLEM " $1 "/" $2 " is running but not ready (" $3 ")"}'
kubectl get apiservices -o jsonpath='{range .items[*]}{.metadata.name}{" "}{.status.conditions[?(@.type=="Available")].status}{"\n"}{end}' 2>/dev/null | awk 'NF && $2 != "True" {print "PROBLEM the API service " $1 " is not available, so namespaces cannot be deleted"}'
for c in etcd kube-apiserver kube-controller-manager kube-scheduler; do
  kubectl get pods -n kube-system -l component=$c --no-headers 2>/dev/null | grep -q Running || echo "PROBLEM no $c pod is running (its static Pod manifest is in /etc/kubernetes/manifests)"
done
B=/root/.clustercadet/baseline
if [ -f "$B/taints.txt" ]; then
  while IFS= read -r line; do
    node=${line%%=*}; want=",${line#*=}"
    for t in $(kubectl get node "$node" -o jsonpath='{range .spec.taints[*]}{.key}:{.effect}{" "}{end}' 2>/dev/null); do
      case "$want" in *",$t,"*) ;; *) echo "PROBLEM node $node has the taint $t, which it did not have at the start" ;; esac
    done
  done < "$B/taints.txt"
fi
`)
	sel := LabLabel
	if len(active) > 0 {
		sel += "," + LabLabel + " notin (" + strings.Join(active, ",") + ")"
	}
	fmt.Fprintf(&b, "kubectl delete ns -l %s --wait=false >/dev/null 2>&1 || true\n", sq(sel))
	return b.String()
}

// ParseHealth reads the health script's output.
func ParseHealth(out string) []string {
	var probs []string
	for _, line := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(strings.TrimSpace(line), "PROBLEM "); ok {
			probs = append(probs, p)
		}
	}
	return probs
}

// View is a lab as the app gets it, its variables filled in.
type View struct {
	Lab        string   `json:"lab"`
	Instance   string   `json:"instance"`
	Title      string   `json:"title"`
	Task       string   `json:"task"`
	Hints      []string `json:"hints,omitempty"`
	Scope      string   `json:"scope"`
	TargetTime int      `json:"targetTime"`
	Solution   struct {
		Imperative []string `json:"imperative,omitempty"`
		YAML       string   `json:"yaml,omitempty"`
		Tip        string   `json:"tip,omitempty"`
	} `json:"solution"`
	Docs   []Link   `json:"docs,omitempty"`
	Checks []string `json:"checks,omitempty"`
	// Explains are the checks' explanations, in the same order (empty when a check has none).
	Explains []string `json:"explains,omitempty"`
	Kind     string   `json:"kind,omitempty"`
	// Steps are the lab's sub-steps, their titles filled in; checks are 1-based.
	Steps []LabStep `json:"steps,omitempty"`
}

// ViewOf renders the parts of a lab the learner sees.
func ViewOf(l *LabFile, inst Instance) (*View, error) {
	v := &View{Lab: l.ID, Instance: inst.ID, Scope: l.Scope, TargetTime: l.TargetTime, Docs: l.Docs, Kind: l.Kind}
	var err error
	if v.Title, err = inst.Render(l.Title); err != nil {
		return nil, err
	}
	if v.Task, err = inst.Render(l.Task); err != nil {
		return nil, err
	}
	if v.Hints, err = inst.renderAll(l.Hints); err != nil {
		return nil, err
	}
	if v.Solution.Imperative, err = inst.renderAll(l.Solution.Imperative); err != nil {
		return nil, err
	}
	if v.Solution.YAML, err = inst.Render(l.Solution.YAML); err != nil {
		return nil, err
	}
	if v.Solution.Tip, err = inst.Render(l.Solution.Tip); err != nil {
		return nil, err
	}
	for _, c := range l.Checks {
		n, err := inst.Render(c.Name)
		if err != nil {
			return nil, err
		}
		v.Checks = append(v.Checks, n)
		x, err := inst.Render(c.Explain)
		if err != nil {
			return nil, err
		}
		v.Explains = append(v.Explains, x)
	}
	if strings.Join(v.Explains, "") == "" {
		v.Explains = nil
	}
	for _, st := range l.Steps {
		t, err := inst.Render(st.Title)
		if err != nil {
			return nil, err
		}
		x, err := inst.Render(st.Expect)
		if err != nil {
			return nil, err
		}
		v.Steps = append(v.Steps, LabStep{Title: t, Checks: append([]int(nil), st.Checks...), Expect: x})
	}
	return v, nil
}

// AddonScript runs an add-on's check or install script on the control plane.
func AddonScript(body string) string {
	return "export KUBECONFIG=" + Kubeconfig + "\n" + body + "\n"
}

// Expected lists what the lab says will happen on the cluster, its variables filled in.
func Expected(l *LabFile, inst Instance) []string {
	var out []string
	add := func(s string) {
		if s, err := inst.Render(s); err == nil && s != "" {
			out = append(out, s)
		}
	}
	add(l.Expect)
	for _, st := range l.Steps {
		add(st.Expect)
	}
	return out
}
