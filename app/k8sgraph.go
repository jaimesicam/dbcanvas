package main

import (
	"encoding/json"
	"sort"
	"strings"
)

// k8sgraph.go: how the objects of a moment relate, read from fields they already carry.

// k8sEdge says From <Type> To, by uid.
type k8sEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Type string `json:"type"`
}

// The relations. Each reads "from <type> to".
const (
	edgeOwns    = "owns"    // owner → object
	edgeRunsOn  = "runs on" // pod → node
	edgeMounts  = "mounts"  // pod → claim → volume; volume → node when it is tied to one
	edgeUses    = "uses"    // pod → ConfigMap or Secret; claim → storage class
	edgeSelects = "selects" // Service, budget or policy → pod its selector matches
	edgeServes  = "serves"  // Service → pod that is a ready endpoint of it
	edgeManages = "manages" // operator Deployment → its custom resource
	edgeMadeBy  = "made by" // Job → backup or restore that asked for it
	edgeActsOn  = "acts on" // backup or restore → the cluster it names
)

// k8sPodSpec is the part of a pod's spec the relations, reasons and bars read.
type k8sPodSpec struct {
	NodeName           string            `json:"nodeName"`
	NodeSelector       map[string]string `json:"nodeSelector"`
	ServiceAccountName string            `json:"serviceAccountName"`
	ImagePullSecrets   []struct {
		Name string `json:"name"`
	} `json:"imagePullSecrets"`
	Volumes []struct {
		Name                  string `json:"name"`
		PersistentVolumeClaim *struct {
			ClaimName string `json:"claimName"`
		} `json:"persistentVolumeClaim"`
		ConfigMap *struct {
			Name     string `json:"name"`
			Optional *bool  `json:"optional"`
		} `json:"configMap"`
		Secret *struct {
			SecretName string `json:"secretName"`
			Optional   *bool  `json:"optional"`
		} `json:"secret"`
		Projected *struct {
			Sources []struct {
				ConfigMap *struct {
					Name string `json:"name"`
				} `json:"configMap"`
				Secret *struct {
					Name string `json:"name"`
				} `json:"secret"`
			} `json:"sources"`
		} `json:"projected"`
	} `json:"volumes"`
	Tolerations []struct {
		Key      string `json:"key"`
		Operator string `json:"operator"`
		Value    string `json:"value"`
		Effect   string `json:"effect"`
	} `json:"tolerations"`
	Affinity       json.RawMessage `json:"affinity"`
	InitContainers []k8sPodCont    `json:"initContainers"`
	Containers     []k8sPodCont    `json:"containers"`
}

type k8sPodCont struct {
	Name      string `json:"name"`
	Image     string `json:"image"`
	Resources struct {
		Requests map[string]string `json:"requests"`
		Limits   map[string]string `json:"limits"`
	} `json:"resources"`
	Env []struct {
		Name      string `json:"name"`
		ValueFrom *struct {
			ConfigMapKeyRef *struct {
				Name string `json:"name"`
			} `json:"configMapKeyRef"`
			SecretKeyRef *struct {
				Name string `json:"name"`
			} `json:"secretKeyRef"`
		} `json:"valueFrom"`
	} `json:"env"`
	EnvFrom []struct {
		ConfigMapRef *struct {
			Name string `json:"name"`
		} `json:"configMapRef"`
		SecretRef *struct {
			Name string `json:"name"`
		} `json:"secretRef"`
	} `json:"envFrom"`
}

func k8sPodSpecOf(it *k3dRawItem) k8sPodSpec {
	return k8sRemember(it, "podspec", func() (s k8sPodSpec) {
		json.Unmarshal(it.Spec, &s)
		return s
	})
}

// k8sSelector is a label selector, either shape: Service's plain map or matchLabels/Expressions.
type k8sSelector struct {
	MatchLabels      map[string]string `json:"matchLabels"`
	MatchExpressions []struct {
		Key      string   `json:"key"`
		Operator string   `json:"operator"`
		Values   []string `json:"values"`
	} `json:"matchExpressions"`
}

// matches says whether labels satisfy the selector. An empty selector matches everything, which
// is what it means for a budget or a policy; a Service without one selects nothing (see graph).
func (s *k8sSelector) matches(labels map[string]string) bool {
	for k, v := range s.MatchLabels {
		if got, ok := labels[k]; !ok || got != v {
			return false
		}
	}
	for _, e := range s.MatchExpressions {
		v, ok := labels[e.Key]
		in := false
		for _, w := range e.Values {
			in = in || w == v
		}
		switch e.Operator {
		case "In":
			if !ok || !in {
				return false
			}
		case "NotIn":
			if ok && in {
				return false
			}
		case "Exists":
			if !ok {
				return false
			}
		case "DoesNotExist":
			if ok {
				return false
			}
		}
	}
	return true
}

// k8sManagedGroups names which operator Deployment writes an API group's custom resources.
var k8sManagedGroups = map[string][]string{
	"pxc.percona.com":                   {"percona-xtradb-cluster-operator", "pxc-operator"},
	"ps.percona.com":                    {"percona-server-mysql-operator", "ps-operator"},
	"psmdb.percona.com":                 {"percona-server-mongodb-operator", "psmdb-operator"},
	"pgv2.percona.com":                  {"percona-postgresql-operator", "pg-operator"},
	"upstream.pgv2.percona.com":         {"percona-postgresql-operator", "pg-operator"},
	"postgresql.cnpg.io":                {"cloudnative-pg", "cnpg-controller-manager"},
	"postgres-operator.crunchydata.com": {"pgo", "percona-postgresql-operator", "pg-operator"},
	"everest.percona.com":               {"everest-operator", "everest-controller-manager"},
	"cert-manager.io":                   {"cert-manager"},
}

func k8sGroupOf(it *k3dRawItem) string {
	g, _, ok := strings.Cut(it.APIVersion, "/")
	if !ok {
		return ""
	}
	return g
}

// graph is every relation between the objects of the moment, sorted and without repeats. An
// object that is named but not present gets no edge; the Why tab says it is missing.
func (m *k8sMoment) graph() []k8sEdge {
	if m.edges != nil {
		return m.edges
	}
	m.index()
	seen := map[k8sEdge]bool{}
	add := func(from, to *k3dRawItem, typ string) {
		if from == nil || to == nil {
			return
		}
		seen[k8sEdge{k8sUID(from), k8sUID(to), typ}] = true
	}
	// Looked for by several objects each: found once.
	var custom, askers []*k3dRawItem
	for i := range m.Items {
		it := &m.Items[i]
		if len(k8sManagedGroups[k8sGroupOf(it)]) > 0 && len(it.Metadata.OwnerReferences) == 0 {
			custom = append(custom, it)
		}
		if k := strings.ToLower(it.Kind); strings.HasSuffix(k, "backup") || strings.HasSuffix(k, "restore") {
			askers = append(askers, it)
		}
	}
	podsByNS := map[string][]*k3dRawItem{}
	for _, p := range m.ofKind("Pod") {
		podsByNS[p.Metadata.Namespace] = append(podsByNS[p.Metadata.Namespace], p)
	}
	for i := range m.Items {
		it := &m.Items[i]
		ns := it.Metadata.Namespace
		for _, ref := range it.Metadata.OwnerReferences {
			owner := m.item(ref.UID)
			if owner == nil {
				if owner = m.find(ref.Kind, ns, ref.Name); owner == nil {
					owner = m.find(ref.Kind, "", ref.Name)
				}
			}
			add(owner, it, edgeOwns)
		}
		switch strings.ToLower(it.Kind) {
		case "pod":
			m.podEdges(it, add)
		case "persistentvolumeclaim":
			type claim struct {
				VolumeName       string `json:"volumeName"`
				StorageClassName string `json:"storageClassName"`
			}
			s := k8sRemember(it, "claim", func() (s claim) { json.Unmarshal(it.Spec, &s); return s })
			add(it, m.find("PersistentVolume", "", s.VolumeName), edgeMounts)
			add(it, m.find("StorageClass", "", s.StorageClassName), edgeUses)
			// A StatefulSet does not own the claims it makes; their name carries it.
			if len(it.Metadata.OwnerReferences) == 0 {
				add(m.claimSet(it), it, edgeOwns)
			}
		case "persistentvolume":
			for _, n := range k8sVolumeNodes(it) {
				add(it, m.find("Node", "", n), edgeMounts)
			}
		case "service":
			sel := k8sRemember(it, "selector", func() k8sSelector {
				var s struct {
					Selector map[string]string `json:"selector"`
				}
				json.Unmarshal(it.Spec, &s)
				return k8sSelector{MatchLabels: s.Selector}
			})
			if len(sel.MatchLabels) == 0 {
				break
			}
			for _, p := range podsByNS[ns] {
				if sel.matches(p.Metadata.Labels) {
					add(it, p, edgeSelects)
				}
			}
		case "poddisruptionbudget", "networkpolicy":
			sel := k8sRemember(it, "selector", func() *k8sSelector {
				var s struct {
					Selector    *k8sSelector `json:"selector"`
					PodSelector *k8sSelector `json:"podSelector"`
				}
				json.Unmarshal(it.Spec, &s)
				if s.Selector == nil {
					return s.PodSelector
				}
				return s.Selector
			})
			if sel == nil {
				break
			}
			for _, p := range podsByNS[ns] {
				if sel.matches(p.Metadata.Labels) {
					add(it, p, edgeSelects)
				}
			}
		case "endpointslice":
			svc := m.find("Service", ns, it.Metadata.Labels["kubernetes.io/service-name"])
			for _, e := range k8sSliceEndpoints(it) {
				if e.Ready && e.Pod != "" {
					add(svc, m.find("Pod", ns, e.Pod), edgeServes)
				}
			}
		case "deployment":
			m.manageEdges(it, custom, add)
		case "job":
			m.madeByEdges(it, askers, add)
		default:
			m.actsOnEdges(it, add)
		}
	}
	out := make([]k8sEdge, 0, len(seen))
	for e := range seen {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.From != b.From {
			return a.From < b.From
		}
		if a.Type != b.Type {
			return a.Type < b.Type
		}
		return a.To < b.To
	})
	m.edges = out
	return out
}

func (m *k8sMoment) podEdges(it *k3dRawItem, add func(from, to *k3dRawItem, typ string)) {
	s, ns := k8sPodSpecOf(it), it.Metadata.Namespace
	add(it, m.find("Node", "", s.NodeName), edgeRunsOn)
	cm := func(name string) { add(it, m.find("ConfigMap", ns, name), edgeUses) }
	sec := func(name string) { add(it, m.find("Secret", ns, name), edgeUses) }
	for _, p := range s.ImagePullSecrets {
		sec(p.Name)
	}
	for _, v := range s.Volumes {
		if v.PersistentVolumeClaim != nil {
			add(it, m.find("PersistentVolumeClaim", ns, v.PersistentVolumeClaim.ClaimName), edgeMounts)
		}
		if v.ConfigMap != nil {
			cm(v.ConfigMap.Name)
		}
		if v.Secret != nil {
			sec(v.Secret.SecretName)
		}
		if v.Projected != nil {
			for _, p := range v.Projected.Sources {
				if p.ConfigMap != nil {
					cm(p.ConfigMap.Name)
				}
				if p.Secret != nil {
					sec(p.Secret.Name)
				}
			}
		}
	}
	for _, c := range append(append([]k8sPodCont{}, s.InitContainers...), s.Containers...) {
		for _, e := range c.Env {
			if e.ValueFrom != nil && e.ValueFrom.ConfigMapKeyRef != nil {
				cm(e.ValueFrom.ConfigMapKeyRef.Name)
			}
			if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
				sec(e.ValueFrom.SecretKeyRef.Name)
			}
		}
		for _, e := range c.EnvFrom {
			if e.ConfigMapRef != nil {
				cm(e.ConfigMapRef.Name)
			}
			if e.SecretRef != nil {
				sec(e.SecretRef.Name)
			}
		}
	}
}

// claimSet is the StatefulSet whose claim template made a claim: "<template>-<set>-<ordinal>".
func (m *k8sMoment) claimSet(claim *k3dRawItem) *k3dRawItem {
	for _, set := range m.ofKind("StatefulSet") {
		if set.Metadata.Namespace != claim.Metadata.Namespace {
			continue
		}
		prefixes := k8sRemember(set, "claimprefix", func() (out []string) {
			var s struct {
				VolumeClaimTemplates []struct {
					Metadata struct {
						Name string `json:"name"`
					} `json:"metadata"`
				} `json:"volumeClaimTemplates"`
			}
			json.Unmarshal(set.Spec, &s)
			for _, t := range s.VolumeClaimTemplates {
				out = append(out, t.Metadata.Name+"-"+set.Metadata.Name+"-")
			}
			return out
		})
		for _, p := range prefixes {
			rest, ok := strings.CutPrefix(claim.Metadata.Name, p)
			if ok && rest != "" && strings.Trim(rest, "0123456789") == "" {
				return set
			}
		}
	}
	return nil
}

// k8sVolumeNodes lists the nodes a volume's affinity ties it to by hostname, none when it is not tied.
func k8sVolumeNodes(pv *k3dRawItem) []string {
	return k8sRemember(pv, "nodes", func() []string { return k8sReadVolumeNodes(pv) })
}

func k8sReadVolumeNodes(pv *k3dRawItem) []string {
	var s struct {
		NodeAffinity struct {
			Required struct {
				NodeSelectorTerms []struct {
					MatchExpressions []struct {
						Key      string   `json:"key"`
						Operator string   `json:"operator"`
						Values   []string `json:"values"`
					} `json:"matchExpressions"`
				} `json:"nodeSelectorTerms"`
			} `json:"required"`
		} `json:"nodeAffinity"`
	}
	json.Unmarshal(pv.Spec, &s)
	var out []string
	for _, t := range s.NodeAffinity.Required.NodeSelectorTerms {
		for _, e := range t.MatchExpressions {
			if e.Key == "kubernetes.io/hostname" && e.Operator == "In" {
				out = append(out, e.Values...)
			}
		}
	}
	return out
}

// k8sSliceAddr is one address of an EndpointSlice.
type k8sSliceAddr struct {
	IP, Pod, Node        string
	Ready, Serving, Term bool
}

func k8sSliceEndpoints(slice *k3dRawItem) []k8sSliceAddr {
	return k8sRemember(slice, "endpoints", func() []k8sSliceAddr { return k8sReadSlice(slice) })
}

func k8sReadSlice(slice *k3dRawItem) []k8sSliceAddr {
	var s struct {
		Endpoints []struct {
			Addresses  []string `json:"addresses"`
			NodeName   string   `json:"nodeName"`
			Conditions struct {
				Ready, Serving, Terminating *bool
			} `json:"conditions"`
			TargetRef *struct{ Kind, Name string } `json:"targetRef"`
		} `json:"endpoints"`
	}
	json.Unmarshal(slice.Raw, &s)
	var out []k8sSliceAddr
	for _, e := range s.Endpoints {
		ep := k8sSliceAddr{Node: e.NodeName, Ready: e.Conditions.Ready == nil || *e.Conditions.Ready}
		ep.Serving = e.Conditions.Serving != nil && *e.Conditions.Serving
		ep.Term = e.Conditions.Terminating != nil && *e.Conditions.Terminating
		if len(e.Addresses) > 0 {
			ep.IP = e.Addresses[0]
		}
		if e.TargetRef != nil && e.TargetRef.Kind == "Pod" {
			ep.Pod = e.TargetRef.Name
		}
		out = append(out, ep)
	}
	return out
}

// manageEdges ties an operator's Deployment to the custom resources of its API groups in the
// namespaces it watches (WATCH_NAMESPACE; empty means all).
func (m *k8sMoment) manageEdges(dep *k3dRawItem, custom []*k3dRawItem, add func(from, to *k3dRawItem, typ string)) {
	name, inst := dep.Metadata.Name, dep.Metadata.Labels["app.kubernetes.io/name"]
	for _, it := range custom {
		mine := false
		for _, n := range k8sManagedGroups[k8sGroupOf(it)] {
			mine = mine || name == n || inst == n || strings.HasSuffix(name, "-"+n)
		}
		if !mine {
			continue
		}
		if watch := k8sWatchedNamespaces(dep); watch == nil || watch[it.Metadata.Namespace] {
			add(dep, it, edgeManages)
		}
	}
}

// k8sWatchVars name the variable that says where an operator looks: the Percona ones and CloudNativePG,
// then Crunchy's.
var k8sWatchVars = map[string]bool{"WATCH_NAMESPACE": true, "WATCH_NAMESPACES": true, "PGO_TARGET_NAMESPACE": true, "PGO_TARGET_NAMESPACES": true}

// k8sWatchedNamespaces is where an operator looks, from its environment; nil means everywhere. The value
// may stand there, or be the operator's own namespace (the Percona bundles), or an annotation that OLM writes.
func k8sWatchedNamespaces(dep *k3dRawItem) map[string]bool {
	return k8sRemember(dep, "watches", func() map[string]bool {
		var s struct {
			Template struct {
				Metadata struct{ Annotations map[string]string } `json:"metadata"`
				Spec     struct {
					Containers []struct {
						Env []struct {
							Name, Value string
							ValueFrom   struct{ FieldRef struct{ FieldPath string } }
						} `json:"env"`
					} `json:"containers"`
				} `json:"spec"`
			} `json:"template"`
		}
		json.Unmarshal(dep.Spec, &s)
		var watch map[string]bool
		for _, c := range s.Template.Spec.Containers {
			for _, e := range c.Env {
				if !k8sWatchVars[e.Name] {
					continue
				}
				switch f := e.ValueFrom.FieldRef.FieldPath; {
				case f == "metadata.namespace":
					e.Value = dep.Metadata.Namespace
				case strings.HasPrefix(f, "metadata.annotations['"):
					e.Value = s.Template.Metadata.Annotations[strings.TrimSuffix(strings.TrimPrefix(f, "metadata.annotations['"), "']")]
				}
				for _, n := range strings.Split(e.Value, ",") {
					if n = strings.TrimSpace(n); n == "" {
						continue
					}
					if watch == nil {
						watch = map[string]bool{}
					}
					watch[n] = true
				}
			}
		}
		return watch
	})
}

// madeByEdges ties a Job to the backup or restore that asked for it, from the labels the
// operators put on it; most also own the Job, which "owns" already says.
func (m *k8sMoment) madeByEdges(job *k3dRawItem, askers []*k3dRawItem, add func(from, to *k3dRawItem, typ string)) {
	for _, set := range []map[string]string{job.Metadata.Labels, job.Metadata.Annotations} {
		for k, v := range set {
			lk := strings.ToLower(k)
			if !strings.Contains(lk, "backup") && !strings.Contains(lk, "restore") {
				continue
			}
			for _, it := range askers {
				if it.Metadata.Name == v && it.Metadata.Namespace == job.Metadata.Namespace {
					add(job, it, edgeMadeBy)
				}
			}
		}
	}
}

// actsOnEdges ties a backup or a restore to the cluster its spec names, whatever the operator
// calls the field.
func (m *k8sMoment) actsOnEdges(it *k3dRawItem, add func(from, to *k3dRawItem, typ string)) {
	kind := strings.ToLower(it.Kind)
	if !strings.Contains(kind, "backup") && !strings.Contains(kind, "restore") {
		return
	}
	name := k8sRemember(it, "actson", func() string {
		var s struct {
			PXCCluster, ClusterName, PGCluster string
			Cluster                            struct{ Name string }
		}
		json.Unmarshal(it.Spec, &s)
		return orDefault(s.PXCCluster, orDefault(s.ClusterName, orDefault(s.PGCluster, s.Cluster.Name)))
	})
	if name == "" {
		return
	}
	for i := range m.Items {
		c := &m.Items[i]
		if c.Metadata.Name != name {
			continue
		}
		ck := strings.ToLower(c.Kind)
		if c.Metadata.Namespace == it.Metadata.Namespace && k8sGroupOf(c) == k8sGroupOf(it) &&
			!strings.Contains(ck, "backup") && !strings.Contains(ck, "restore") {
			add(it, c, edgeActsOn)
		}
	}
}
