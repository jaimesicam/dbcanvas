package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// opdoperator.go: an operator as its Deployment says it is. Which operator, which release, whether
// it runs under Delve, and the release spec to put back. Everything here is read from what kubectl
// returned; nothing asks the cluster.

const (
	opdDebugVolume = "dbcanvas-debug"
	// opdReleaseAnn holds the Deployment's spec as it was before the debugger. On the object rather
	// than in DBCanvas's database: it outlives a restart, and anybody can read it with kubectl.
	opdReleaseAnn = "dbcanvas.io/release-spec"
)

// opdOperatorDeploy is one operator's Deployment.
type opdOperatorDeploy struct {
	Op        string            `json:"operator"` // pxc | ps | psmdb | pg | cnpg | pgo | everest
	Version   string            `json:"version"`  // from the image's tag; "" when it names no release
	Namespace string            `json:"namespace"`
	Name      string            `json:"name"`
	Container string            `json:"container"`
	Image     string            `json:"image"`
	Args      []string          `json:"-"` // the operator's own arguments
	Selector  map[string]string `json:"-"`
	Replicas  int               `json:"replicas"`
	OLM       bool              `json:"olm,omitempty"`
	Patched   bool              `json:"patched,omitempty"` // it runs under DBCanvas's Delve
	Release   *opdReleaseSpec   `json:"-"`                 // as saved, nil when nothing was
	Strategy  json.RawMessage   `json:"-"`
	Template  json.RawMessage   `json:"-"`
}

func (o opdOperatorDeploy) ref() string { return o.Namespace + "/" + o.Name }

// opdReleaseSpec is what the debugger changes in a Deployment, as it was.
type opdReleaseSpec struct {
	Template json.RawMessage `json:"template"`
	Strategy json.RawMessage `json:"strategy,omitempty"`
	Replicas int             `json:"replicas"`
}

type opdRawDeploy struct {
	Metadata struct {
		Name        string            `json:"name"`
		Namespace   string            `json:"namespace"`
		Labels      map[string]string `json:"labels"`
		Annotations map[string]string `json:"annotations"`
		Owners      []struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		} `json:"ownerReferences"`
	} `json:"metadata"`
	Spec struct {
		Replicas *int            `json:"replicas"`
		Strategy json.RawMessage `json:"strategy"`
		Template json.RawMessage `json:"template"`
		Selector struct {
			MatchLabels map[string]string `json:"matchLabels"`
		} `json:"selector"`
	} `json:"spec"`
}

type opdRawTemplate struct {
	Spec struct {
		Containers []struct {
			Name    string   `json:"name"`
			Image   string   `json:"image"`
			Command []string `json:"command"`
			Args    []string `json:"args"`
			Env     []struct {
				Name string `json:"name"`
			} `json:"env"`
		} `json:"containers"`
		Volumes []struct {
			Name string `json:"name"`
		} `json:"volumes"`
	} `json:"spec"`
}

// opdImageOperator says which operator an image is, and its release when the tag names one.
func opdImageOperator(image string) (op, version string) {
	ref, _, _ := strings.Cut(image, "@")
	repo, tag := ref, ""
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		repo, tag = ref[:i], ref[i+1:]
	}
	base := repo[strings.LastIndex(repo, "/")+1:]
	for o, r := range k3dOperatorRepos {
		if base == r {
			op = o
		}
	}
	switch {
	case op != "":
	case base == "cloudnative-pg":
		op = "cnpg"
	case base == "postgres-operator" && strings.Contains(repo, "crunchydata"):
		op = "pgo"
	case base == "everest-operator" || base == "openeverest-operator":
		op = "everest"
	default:
		return "", ""
	}
	tag = strings.TrimPrefix(tag, "v")
	if regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(tag) {
		version = tag
	}
	return op, version
}

// opdReadOperator reads a Deployment; ok is false when it is not an operator's.
func opdReadOperator(raw json.RawMessage) (o opdOperatorDeploy, ok bool) {
	var d opdRawDeploy
	var t opdRawTemplate
	if json.Unmarshal(raw, &d) != nil || json.Unmarshal(d.Spec.Template, &t) != nil {
		return o, false
	}
	o = opdOperatorDeploy{Namespace: d.Metadata.Namespace, Name: d.Metadata.Name, Selector: d.Spec.Selector.MatchLabels,
		Replicas: 1, Strategy: d.Spec.Strategy, Template: d.Spec.Template}
	if d.Spec.Replicas != nil {
		o.Replicas = *d.Spec.Replicas
	}
	for _, c := range t.Spec.Containers {
		if c.Name == k3dDebugWatchdog {
			continue
		}
		op, ver := opdImageOperator(c.Image)
		if op == "" {
			continue
		}
		// A database's own Deployment can carry its operator's image in a side container; the
		// operator is the container that is not told to run something else.
		o.Op, o.Version, o.Container, o.Image = op, ver, c.Name, c.Image
		o.Args = opdOperatorArgs(c.Command, c.Args)
		break
	}
	if o.Op == "" {
		return o, false
	}
	for _, v := range t.Spec.Volumes {
		o.Patched = o.Patched || v.Name == opdDebugVolume
	}
	for _, w := range d.Metadata.Owners {
		o.OLM = o.OLM || w.Kind == "ClusterServiceVersion"
	}
	for k := range d.Metadata.Labels {
		o.OLM = o.OLM || strings.HasPrefix(k, "olm.owner") || strings.HasPrefix(k, "olm.managed")
	}
	if s := d.Metadata.Annotations[opdReleaseAnn]; s != "" {
		var r opdReleaseSpec
		if json.Unmarshal([]byte(s), &r) == nil && len(r.Template) > 0 {
			o.Release = &r
		}
	}
	return o, true
}

// opdOperatorArgs are the arguments the operator was started with, less leader election, which the
// debugger decides. Under Delve the arguments are the ones that were given to dlv behind "--".
func opdOperatorArgs(command, args []string) []string {
	all := append([]string(nil), args...)
	if len(command) > 0 {
		all = append(append([]string(nil), command[1:]...), args...)
		if strings.HasSuffix(command[0], "/dlv") {
			i := slices.Index(all, "--")
			if i < 0 {
				return nil
			}
			all = all[i+1:]
		}
	}
	var out []string
	for i := 0; i < len(all); i++ {
		name, _, eq := strings.Cut(strings.TrimLeft(all[i], "-"), "=")
		if strings.HasPrefix(all[i], "-") && (name == "leader-elect" || name == "enable-leader-election") {
			// "--leader-elect false" is not how Go's flags read a bool, but somebody may have written it.
			if !eq && i+1 < len(all) && (all[i+1] == "true" || all[i+1] == "false") {
				i++
			}
			continue
		}
		out = append(out, all[i])
	}
	return out
}

// opdOperatorsIn finds the operators in `kubectl get deployments -A -o json`, the ones that can be
// debugged first.
func opdOperatorsIn(list []byte) ([]opdOperatorDeploy, error) {
	var l struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(list, &l); err != nil {
		return nil, fmt.Errorf("read the cluster's Deployments: %w", err)
	}
	out := []opdOperatorDeploy{}
	for _, raw := range l.Items {
		if o, ok := opdReadOperator(raw); ok {
			out = append(out, o)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := opdRefusal(out[i]) == "", opdRefusal(out[j]) == ""; a != b {
			return a
		}
		return out[i].ref() < out[j].ref()
	})
	return out, nil
}

// opdOperatorRefusal says why an operator can never be made debuggable, "" when it can.
func opdOperatorRefusal(op string) string {
	const watch = " Its passes can still be watched, which needs no debug build."
	switch op {
	case "cnpg":
		return "CloudNativePG is installed from its Helm chart, and DBCanvas has no debug build for it." + watch
	case "pgo":
		return "Crunchy Postgres for Kubernetes is installed from its Helm chart, and DBCanvas has no debug build for it." + watch
	case "everest":
		return "OpenEverest installs its database operators through OLM, a manager that puts back any change to them, so they cannot be restarted under a debugger." + watch
	case "":
		return "No database operator was found on this cluster."
	}
	if !k3dDebuggableOperator(op) {
		return k3dOperatorLabel(op) + " has no debug build in DBCanvas." + watch
	}
	return ""
}

// opdRefusal is opdOperatorRefusal for the operator as it is installed.
func opdRefusal(o opdOperatorDeploy) string {
	if why := opdOperatorRefusal(o.Op); why != "" {
		return why
	}
	switch {
	case o.OLM:
		return "The operator was installed through OLM, a manager that puts back any change to it, so it cannot be restarted under a debugger. Its passes can still be watched."
	case o.Version == "":
		return "The operator runs " + o.Image + ", which names no release, so its source cannot be found to build it."
	case o.Replicas == 0 && !o.Patched:
		return "The operator's Deployment is scaled to 0. Scale it to 1 first."
	}
	return ""
}

// opdRelease is the spec to go back to: the one that was saved, or, for an operator put under Delve
// before DBCanvas saved it, the newest revision that had no debugger.
func opdRelease(o opdOperatorDeploy, replicaSets []byte) (opdReleaseSpec, error) {
	if o.Release != nil {
		r := *o.Release
		t, err := opdKeepImage(r.Template, o)
		r.Template = t
		return r, err
	}
	var l struct {
		Items []struct {
			Metadata struct {
				Annotations map[string]string `json:"annotations"`
				Owners      []struct {
					Kind string `json:"kind"`
					Name string `json:"name"`
				} `json:"ownerReferences"`
			} `json:"metadata"`
			Spec struct {
				Template json.RawMessage `json:"template"`
			} `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal(replicaSets, &l); err != nil {
		return opdReleaseSpec{}, fmt.Errorf("read the operator's earlier revisions: %w", err)
	}
	best, rev := json.RawMessage(nil), -1
	for _, rs := range l.Items {
		mine := false
		for _, w := range rs.Metadata.Owners {
			mine = mine || (w.Kind == "Deployment" && w.Name == o.Name)
		}
		n, err := strconv.Atoi(rs.Metadata.Annotations["deployment.kubernetes.io/revision"])
		if !mine || err != nil || n <= rev || opdTemplatePatched(rs.Spec.Template) {
			continue
		}
		best, rev = rs.Spec.Template, n
	}
	if best == nil {
		return opdReleaseSpec{}, fmt.Errorf("the operator's release settings were not saved, and no earlier revision of %s is left to restore", o.ref())
	}
	// The hash label belongs to the ReplicaSet, which puts its own on.
	var m map[string]any
	if err := json.Unmarshal(best, &m); err != nil {
		return opdReleaseSpec{}, err
	}
	if md, _ := m["metadata"].(map[string]any); md != nil {
		if ls, _ := md["labels"].(map[string]any); ls != nil {
			delete(ls, "pod-template-hash")
		}
	}
	t, _ := json.Marshal(m)
	t, err := opdKeepImage(t, o)
	return opdReleaseSpec{Template: t, Strategy: o.Strategy, Replicas: o.Replicas}, err
}

func opdTemplatePatched(template json.RawMessage) bool {
	var t opdRawTemplate
	json.Unmarshal(template, &t)
	for _, v := range t.Spec.Volumes {
		if v.Name == opdDebugVolume {
			return true
		}
	}
	return false
}

// opdKeepImage gives a saved template the image the operator runs now: somebody may have upgraded
// it since, and going back to the release build must not undo that.
func opdKeepImage(template json.RawMessage, o opdOperatorDeploy) (json.RawMessage, error) {
	var t opdRawTemplate
	if err := json.Unmarshal(template, &t); err != nil {
		return nil, fmt.Errorf("the saved release settings cannot be read: %w", err)
	}
	for i, c := range t.Spec.Containers {
		if c.Name != o.Container || c.Image == o.Image || o.Image == "" {
			continue
		}
		var m map[string]any
		json.Unmarshal(template, &m)
		m["spec"].(map[string]any)["containers"].([]any)[i].(map[string]any)["image"] = o.Image
		return json.Marshal(m)
	}
	return template, nil
}

// opdDebugPatch is the strategic-merge patch that puts an operator under Delve: k3dDebugPatchJSON's
// pod, plus one replica, the Recreate strategy, and the release spec saved in an annotation.
//
// Recreate, because leader election goes off: a rolling update would run the release's operator and
// the debugged one side by side for some seconds, both of them acting on the cluster.
func opdDebugPatch(o opdOperatorDeploy, opArgs []string) (string, error) {
	prof, ok := k3dDebugProfiles[o.Op]
	if !ok {
		return "", fmt.Errorf("no debug profile for operator %q", o.Op)
	}
	prof.Container = o.Container
	prof.Env = opdLeaderEnv(prof.Env, o.Template, o.Container)
	var m map[string]any
	if err := json.Unmarshal([]byte(k3dDebugPatchJSON(k3dOperatorRepos[o.Op], o.Image, prof, append(append([]string(nil), o.Args...), opArgs...))), &m); err != nil {
		return "", err
	}
	spec := m["spec"].(map[string]any)
	spec["replicas"] = 1
	spec["strategy"] = map[string]any{"$retainKeys": []string{"type"}, "type": "Recreate"}
	if !o.Patched && o.Release == nil {
		rel, err := json.Marshal(opdReleaseSpec{Template: o.Template, Strategy: o.Strategy, Replicas: o.Replicas})
		if err != nil {
			return "", err
		}
		m["metadata"] = map[string]any{"annotations": map[string]string{opdReleaseAnn: string(rel)}}
	}
	b, err := json.Marshal(m)
	return string(b), err
}

// opdLeaderEnv adds the switch of leader election that the Deployment itself sets, whatever its
// name in this release. A variable wins over --leader-elect in the operators that read both, and an
// operator that still elects ends itself at the first stop that outlasts its lease.
func opdLeaderEnv(env [][2]string, template json.RawMessage, container string) [][2]string {
	var t opdRawTemplate
	json.Unmarshal(template, &t)
	out := slices.Clone(env)
	for _, c := range t.Spec.Containers {
		if c.Name != container {
			continue
		}
		for _, e := range c.Env {
			if strings.HasSuffix(e.Name, "LEADER_ELECTION_ENABLED") && !slices.ContainsFunc(out, func(x [2]string) bool { return x[0] == e.Name }) {
				out = append(out, [2]string{e.Name, "false"})
			}
		}
	}
	return out
}

// opdRestorePatches put the release back, as JSON patches so that nothing of the debugger's is
// merged in. The strategy comes second, after the rollout: until the debugged operator, which holds
// no lease, is gone, the release's must not start.
func opdRestorePatches(r opdReleaseSpec, annotated bool) (first, second string) {
	type op struct {
		Op    string `json:"op"`
		Path  string `json:"path"`
		Value any    `json:"value,omitempty"`
	}
	a, _ := json.Marshal([]op{
		{"replace", "/spec/strategy", map[string]string{"type": "Recreate"}},
		{"replace", "/spec/template", r.Template},
	})
	var then []op
	if len(r.Strategy) > 0 {
		then = append(then, op{"replace", "/spec/strategy", r.Strategy})
	}
	if r.Replicas > 1 {
		then = append(then, op{"replace", "/spec/replicas", r.Replicas})
	}
	if annotated {
		then = append(then, op{Op: "remove", Path: "/metadata/annotations/" + strings.ReplaceAll(opdReleaseAnn, "/", "~1")})
	}
	if len(then) > 0 {
		b, _ := json.Marshal(then)
		second = string(b)
	}
	return string(a), second
}

// opdSelector renders match labels for kubectl's -l.
func opdSelector(labels map[string]string) string {
	var out []string
	for k, v := range labels {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}
