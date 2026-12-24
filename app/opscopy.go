package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"
)

// opscopy.go: a stack file that builds a copy of a captured cluster (spec section 12): a K3D frame
// with the same operator and release, the nearest Kubernetes DBCanvas has, and the captured custom
// resource, changed only where this machine or this stack cannot be what the customer's cluster was.
// Every change is listed with its reason, in the answer and at the top of the file.
//
// Two things are never in a copy: a Secret's value (a capture has none, and a configuration line that
// holds a password is left out), and an address outside the stack.

// opsCopyOptions is what the dialog lets a person choose. Zero values take the capture's.
type opsCopyOptions struct {
	Name     string `json:"name"`
	Nodes    int    `json:"nodes"`
	CPUs     int    `json:"cpus"`
	MemoryGB int    `json:"memoryGb"`
	// StorageGB is the most a database volume gets.
	StorageGB int  `json:"storageGb"`
	Backup    bool `json:"backup"`
	Monitor   bool `json:"monitor"`
	PerfSim   bool `json:"perfsim"`
	Delve     bool `json:"delve"`
	Vault     bool `json:"vault"`
}

// opsCopyCan says which of the options mean something for this cluster, and why not.
type opsCopyCan struct {
	Backup  string `json:"backup"` // "" it can; otherwise the reason it cannot
	Monitor string `json:"monitor"`
	PerfSim string `json:"perfsim"`
	Delve   string `json:"delve"`
	Vault   string `json:"vault"`
}

// opsChange is one difference between the captured cluster and its copy.
type opsChange struct {
	Key   string   `json:"key"`
	Kind  string   `json:"kind"` // changed | removed | added | kept (worth knowing)
	What  string   `json:"what"`
	Was   string   `json:"was,omitempty"`
	Now   string   `json:"now,omitempty"`
	Why   string   `json:"why"`
	Paths []string `json:"paths,omitempty"` // fields of the custom resource
}

// opsCopy is GET /api/opsummary/copy.
type opsCopy struct {
	OK       bool           `json:"ok"`
	Why      string         `json:"why,omitempty"` // a sentence, when it cannot be copied
	Cluster  string         `json:"cluster"`
	Label    string         `json:"label,omitempty"`
	Operator string         `json:"operator,omitempty"`
	Version  string         `json:"version,omitempty"`
	K8s      string         `json:"k8s,omitempty"`
	Name     string         `json:"name,omitempty"` // of the stack
	Says     string         `json:"says,omitempty"` // the copy in a sentence
	Options  opsCopyOptions `json:"options"`
	Can      opsCopyCan     `json:"can"`
	Changes  []opsChange    `json:"changes"`
	File     string         `json:"file,omitempty"`
	Issues   []issue        `json:"issues"`
	Copies   []opsCopyAt    `json:"copies"` // stacks already made from this cluster
}

const (
	opsCopyLabel       = "opsummary.copy" // on the stack: dump-<id>
	opsCopyStorageGB   = 5
	opsCopyPlaceholder = "-HERE" // what the shipped examples end their names with
)

// opsMachine is what the Docker host has; zero when it is not known.
type opsMachine struct {
	CPUs  int
	MemGB int
}

// opsCopier rewrites one custom resource.
type opsCopier struct {
	c       *opsCase
	cl      *opsCluster
	o       *opsObj
	op      string
	opt     opsCopyOptions
	machine opsMachine
	spec    map[string]any
	changes []*opsChange
	byKey   map[string]*opsChange
	copies  int  // the largest number of pods that have to stand apart
	cloud   bool // the capture backs up to an object store that is not a placeholder
	needGB  int  // what a setting of the capture needs a volume to hold
}

func (b *opsCopier) note(key, kind, what, was, now, why string, paths ...string) {
	if ch := b.byKey[key]; ch != nil {
		for _, p := range paths {
			if len(ch.Paths) < 40 {
				ch.Paths = append(ch.Paths, p)
			}
		}
		if was != "" && !strings.Contains(", "+ch.Was+", ", ", "+was+", ") && len(ch.Was) < 160 {
			ch.Was = strings.TrimPrefix(ch.Was+", "+was, ", ")
		}
		if now != "" && !strings.Contains(", "+ch.Now+", ", ", "+now+", ") && len(ch.Now) < 160 {
			ch.Now = strings.TrimPrefix(ch.Now+", "+now, ", ")
		}
		return
	}
	ch := &opsChange{Key: key, Kind: kind, What: what, Was: was, Now: now, Why: why, Paths: paths}
	b.byKey[key] = ch
	b.changes = append(b.changes, ch)
}

// ---------------------------------------------------------------- versions

var opsVersionRe = regexp.MustCompile(`(\d+)\.(\d+)(?:\.(\d+))?`)

func opsCpVer(s string) (v [3]int, ok bool) {
	m := opsVersionRe.FindStringSubmatch(s)
	if m == nil {
		return v, false
	}
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v, true
}

// opsNearest is the version of a list closest to the wanted one: itself, else the same minor with the
// nearest patch, else the nearest minor (the newer of two as near), at its newest patch.
func opsNearest(list []string, want string) (string, bool) {
	for _, v := range list {
		if v == want {
			return v, true
		}
	}
	w, ok := opsCpVer(want)
	if !ok {
		return "", false
	}
	best, bestD := "", [3]int{math.MaxInt32}
	for _, s := range list {
		v, ok := opsCpVer(s)
		if !ok {
			continue
		}
		minor := (v[0]-w[0])*100 + v[1] - w[1]
		d := [3]int{max(minor, -minor), 0, 0}
		if minor == 0 {
			d[1] = max(v[2]-w[2], w[2]-v[2])
			if v[2] < w[2] {
				d[2] = 1
			}
		} else {
			if minor < 0 {
				d[1] = 1
			}
			d[2] = 10000 - v[2]
		}
		if d[0] < bestD[0] || d[0] == bestD[0] && (d[1] < bestD[1] || d[1] == bestD[1] && d[2] < bestD[2]) {
			best, bestD = s, d
		}
	}
	return best, best != ""
}

// opsCNPGChart is the chart minor that ships an operator minor, for a capture without Helm's label:
// chart 0.21 is operator 1.23, 0.22 is 1.24, 0.23 is 1.25; 0.24 and 0.25 are both 1.26; from there one
// chart minor is one operator minor again.
func opsCNPGChart(operator string) string {
	v, ok := opsCpVer(operator)
	if !ok || v[0] != 1 {
		return ""
	}
	switch {
	case v[1] <= 25:
		return fmt.Sprintf("0.%d.99", v[1]-2)
	case v[1] == 26 && v[2] == 0:
		return "0.24.99"
	}
	return fmt.Sprintf("0.%d.99", v[1]-1)
}

// opsServerVersion is the Kubernetes release of the capture's nodes.
func (c *opsCase) opsServerVersion() string {
	for _, n := range c.Kind("Node") {
		if v := n.Str("status.nodeInfo.kubeletVersion"); v != "" {
			return v
		}
	}
	return ""
}

// opsCopyVersion resolves the operator's release: what the capture ran and what DBCanvas has.
func (b *opsCopier) version() (was, now string, why string) {
	was = b.cl.Version
	if _, ok := opsCpVer(was); !ok {
		was = b.o.Str("spec.crVersion")
	}
	var list []string
	switch b.op {
	case "cnpg", "pgo", "everest":
		chart, app := k3dChartOperator[b.op], ""
		for _, d := range b.c.Kind("Deployment") {
			n := d.Metadata.Name
			mine := b.op == "cnpg" && (strings.Contains(n, "cloudnative-pg") || strings.Contains(n, "cnpg")) ||
				b.op == "pgo" && (n == "pgo" || strings.HasPrefix(n, "pgo-") || strings.Contains(n, "postgres-operator")) ||
				b.op == "everest" && d.Metadata.Namespace == everestNamespace && strings.HasPrefix(n, "everest-")
			if !mine {
				continue
			}
			for _, ct := range opsList(d.Get("spec.template.spec.containers")) {
				if _, t := splitImage(opsText1(ct["image"])); app == "" {
					if _, ok := opsCpVer(t); ok {
						app = strings.TrimPrefix(t, "v")
					}
				}
			}
			if l := d.Metadata.Labels["helm.sh/chart"]; l != "" {
				if i := strings.LastIndex(l, "-"); i > 0 {
					if _, ok := opsCpVer(l[i+1:]); ok {
						chart = "found"
						was = l[i+1:]
					}
				}
			}
		}
		if chart != "found" {
			if app != "" {
				was = app
			}
			if b.op == "cnpg" {
				was = opsCNPGChart(was)
			}
		}
		list = loadChartCatalog()[k3dChartOperator[b.op]].Versions
		if len(list) == 0 { // the catalogue was never made: Helm decides
			return was, strings.TrimSuffix(was, ".99"), ""
		}
		usable := list[:0:0]
		for _, v := range list {
			if b.op != "everest" || everestBrokenVersions[v] == "" {
				usable = append(usable, v)
			}
		}
		list = usable
	default:
		if v, ok := opsCpVer(was); ok {
			was = fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2])
		}
		list = loadOperatorCatalog()[b.op].Versions
	}
	now, ok := opsNearest(list, was)
	if !ok {
		if len(list) == 0 {
			return was, "", "DBCanvas has no list of this operator's releases. Run dbcanvas versions update, then try again."
		}
		return was, "", "The capture does not say which release of the operator ran, and the custom resource names none."
	}
	return was, now, ""
}

// ---------------------------------------------------------------- the walk over the custom resource

var (
	// Fields that name a Secret of the captured cluster. The operator makes its own on the copy, or
	// does without.
	opsSecretField = regexp.MustCompile(`(?:[sS]ecret(?:s)?Names?|[sS]ecret(?:Key)?Ref|^imagePullSecrets|^envVarsSecret|^secret|[a-z]Secret|CASecret|TLSSecret|^envFrom)$`)
	opsConfigField = regexp.MustCompile(`^(?:configMap(?:Key)?Ref|configMap|databaseInitSQL|postInitApplicationSQLRefs|postInitSQLRefs|postInitTemplateSQLRefs)$`)

	opsPlaceFields = map[string]bool{"nodeSelector": true, "tolerations": true, "nodeAffinity": true, "podAffinity": true,
		"priorityClassName": true, "runtimeClassName": true, "schedulerName": true, "podSchedulingPolicyName": true}
	opsNetFields  = map[string]bool{"loadBalancerSourceRanges": true, "loadBalancerClass": true, "loadBalancerIP": true, "ipSourceRanges": true}
	opsVolFields  = map[string]bool{"volumeName": true, "dataSourceRef": true}
	opsSideFields = map[string]bool{"sidecars": true, "sidecarVolumes": true, "sidecarPVCs": true}
	opsLinkFields = map[string]bool{"replicationChannels": true, "externalNodes": true, "splitHorizons": true, "externalClusters": true,
		"standby": true, "multiCluster": true, "clusterServiceDNSSuffix": true, "replsetOverrides": true}
	opsAccounts = regexp.MustCompile(`^(?:default|percona-[a-z-]+-operator.*)$`)

	// Registries anybody can pull from.
	opsPublic = regexp.MustCompile(`^(?:docker\.io|index\.docker\.io|registry-1\.docker\.io|ghcr\.io|quay\.io|registry\.k8s\.io|registry\.developers\.crunchydata\.com|gcr\.io|public\.ecr\.aws|mirror\.gcr\.io)/`)
)

func opsCpShort(v any) string {
	s := opsText1(v)
	if len(s) > 90 {
		s = s[:87] + "…"
	}
	return k8sMaskText(s)
}

// walk rewrites a value in place and answers with it; drop says the field goes.
func (b *opsCopier) walk(v any, key, p string) (out any, drop bool) {
	switch x := v.(type) {
	case map[string]any:
		if b.field(x, key, p) {
			return nil, true
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		had := len(x) > 0
		for _, k := range keys {
			q := strings.TrimPrefix(p+"."+k, ".")
			if b.remove(x, k, q, key) {
				delete(x, k)
				continue
			}
			n, gone := b.walk(x[k], k, q)
			if gone {
				delete(x, k)
			} else {
				x[k] = n
			}
		}
		return x, had && len(x) == 0
	case []any:
		var l []any
		for i, it := range x {
			q := fmt.Sprintf("%s[%d]", p, i)
			if m, ok := it.(map[string]any); ok && opsText1(m["name"]) != "" {
				q = p + "[name=" + opsText1(m["name"]) + "]"
			}
			if n, gone := b.walk(it, "", q); !gone {
				l = append(l, n)
			}
		}
		return l, len(x) > 0 && len(l) == 0
	case string:
		return b.text(x, key, p)
	}
	return v, false
}

// field looks at a map as a whole: an environment variable from a Secret, a volume on the host.
func (b *opsCopier) field(m map[string]any, key, p string) (drop bool) {
	if strings.Contains(p, ".env[") || strings.HasPrefix(p, "env[") {
		if m["valueFrom"] != nil {
			b.note("env", "removed", "Environment variables read from a Secret or a ConfigMap", opsText1(m["name"]), "",
				"The capture does not hold their values.", p)
			return true
		}
		if n, v := opsText1(m["name"]), opsText1(m["value"]); strings.Contains(v, k8sMasked) || k8sHoldsSecret(n) && !k8sNoSecret(n, v) {
			b.note("literal", "removed", "Values that look like a password", n, "", "A copy never holds a secret of the captured cluster.", p)
			return true
		}
	}
	if h, ok := m["hostPath"]; ok && h != nil {
		delete(m, "hostPath")
		m["persistentVolumeClaim"] = map[string]any{"resources": map[string]any{"requests": map[string]any{"storage": fmt.Sprintf("%dGi", b.volumeGB())}}}
		b.note("hostpath", "changed", "Volumes in a directory of the node", opsCpShort(opsAt(h, "path")), "a volume claim",
			"The directory is not there on a K3D node.", p)
	}
	return false
}

// remove says whether a field goes, and notes why. parent is the key it stands under.
func (b *opsCopier) remove(m map[string]any, k, p, parent string) bool {
	v := m[k]
	switch x := v.(type) {
	case nil:
		return true
	case map[string]any:
		if len(x) == 0 {
			return false
		}
	case []any:
		if len(x) == 0 {
			return false
		}
	}
	switch {
	case k == "vaultSecretName": // vaultNote says it
		return true
	case k == "requiredDuringSchedulingIgnoredDuringExecution" && parent == "podAntiAffinity" && b.copies > b.opt.Nodes:
		b.note("apart", "changed", "One pod per node", "required", "none", fmt.Sprintf("The copy has %s for %d pods that must stand apart; with the rule some would never be scheduled.", opsCpNodes(b.opt.Nodes), b.copies), p)
		return true
	case k == "storageClassName" || k == "storageClass" || k == "class" && parent == "storage":
		b.note("class", "changed", "Storage class", opsCpShort(v), "K3D's own (local-path)", "The class exists only on the captured cluster.", p)
		return true
	case opsPlaceFields[k]:
		b.note("place", "removed", "Rules about which nodes a pod may use", k, "", "K3D's nodes have none of these labels, taints or classes: a pod asking for them would never be scheduled.", p)
		return true
	case opsNetFields[k]:
		b.note("net", "removed", "Load balancer settings of the captured network", k, "", "They would shut this stack's own network out.", p)
		return true
	case k == "annotations" && (strings.HasPrefix(strings.ToLower(parent), "expose") || strings.Contains(strings.ToLower(parent), "service")):
		b.note("net", "removed", "Load balancer settings of the captured network", "annotations", "", "They would shut this stack's own network out.", p)
		return true
	case opsVolFields[k], k == "selector" && (parent == "persistentVolumeClaim" || strings.HasSuffix(parent, "ClaimSpec")),
		k == "dataSource" && (parent == "persistentVolumeClaim" || strings.HasSuffix(parent, "ClaimSpec") || parent == ""):
		b.note("source", "removed", "Where the data came from", k, "", "The volume, the snapshot or the cluster it names is not here. The copy starts empty.", p)
		return true
	case opsSideFields[k]:
		b.note("sidecar", "removed", "Containers added beside the operator's", k, "", "What they need (Secrets, ConfigMaps, other services) is not in the capture.", p)
		return true
	case opsLinkFields[k] && !(k == "standby" && opsText1(opsAt(v, "enabled")) != "true"),
		b.op == "cnpg" && p == "replica":
		b.note("link", "removed", "Links to other clusters and other networks", k, "", "The other end is not part of this copy.", p)
		return true
	case b.op == "cnpg" && (p == "certificates" || p == "backup" || p == "plugins"):
		if p == "certificates" {
			b.note("tls", "removed", "Certificates and their issuer", k, "", "They are Secrets of the captured cluster. The operator makes its own.", p)
		} else {
			b.note("backup", "changed", "Where backups go", k, "", "", p)
		}
		return true
	case b.op == "cnpg" && p == "bootstrap" && opsAt(v, "initdb") == nil:
		b.note("source", "removed", "Where the data came from", "bootstrap", "", "The volume, the snapshot or the cluster it names is not here. The copy starts empty.", p)
		return true
	case b.op == "pg" && p == "backups.pgbackrest.restore" || b.op == "pgo" && p == "backups.pgbackrest.restore":
		if opsText1(opsAt(v, "enabled")) == "true" {
			b.note("restore", "removed", "A restore that was asked for in the custom resource", "", "", "There is no backup to restore on the copy.", p)
			return true
		}
	case k == "issuerConf" || k == "customTLSSecret" || k == "customReplicationTLSSecret" || k == "customRootCATLSSecret":
		b.note("tls", "removed", "Certificates and their issuer", k, "", "They are Secrets of the captured cluster. The operator makes its own.", p)
		return true
	case b.op == "psmdb" && p == "secrets":
		b.note("secrets", "changed", "Secrets", b.secretNames(v), "made anew by DBCanvas and the operator", "A Secret is never copied; a capture holds only its name.", p)
		return true
	case k == "serviceAccountName" || k == "serviceAccount":
		if s := opsText1(v); !opsAccounts.MatchString(s) {
			b.note("account", "removed", "Service accounts of the captured cluster", s, "the operator's own", "The account is not made on the copy.", p)
			return true
		}
	case opsConfigField.MatchString(k):
		b.note("config", "removed", "Settings read from a ConfigMap by name", k, "", "The copy has no such ConfigMap. What the capture holds of it is in the capture's Configuration tab.", p)
		return true
	case b.op != "cnpg" && opsStorageCred(p):
		return false // looked at with the backup storages
	case opsSecretField.MatchString(k):
		b.note("secrets", "changed", "Secrets", b.secretNames(v), "made anew by DBCanvas and the operator", "A Secret is never copied; a capture holds only its name.", p)
		return true
	case (k == "topologyKey" || k == "antiAffinityTopologyKey") && opsText1(v) != "none":
		return false
	}
	return false
}

func opsStorageCred(p string) bool {
	return strings.HasPrefix(p, "backup.storages.")
}

// secretNames are the names inside a value that refers to Secrets.
func (b *opsCopier) secretNames(v any) string {
	switch x := v.(type) {
	case string:
		if x == k8sMasked { // a name the capture's mask took for a password
			return ""
		}
		return x
	case map[string]any:
		if n := opsText1(x["name"]); n != "" {
			return n
		}
		var l []string
		for _, k := range crSortedKeys(x) {
			if s, ok := x[k].(string); ok {
				l = append(l, s)
			}
		}
		return strings.Join(l, ", ")
	case []any:
		var l []string
		for _, it := range x {
			if s := b.secretNames(it); s != "" {
				l = append(l, s)
			}
		}
		return strings.Join(l, ", ")
	}
	return ""
}

// text looks at a string: an image, a topology key, a configuration with a password in it.
func (b *opsCopier) text(s, key, p string) (any, bool) {
	switch {
	case key == "image" || key == "imageName" || strings.HasSuffix(key, "Image") && !strings.Contains(s, "\n"):
		return b.image(s, p), false
	case key == "antiAffinityTopologyKey" && s != "none":
		if b.copies > b.opt.Nodes {
			b.note("apart", "changed", "One pod per "+opsCpTopology(s), s, "none", fmt.Sprintf("The copy has %s for %d pods that must stand apart; with the rule some would never be scheduled.", opsCpNodes(b.opt.Nodes), b.copies), p)
			return "none", false
		}
		if s != "kubernetes.io/hostname" {
			b.note("zone", "changed", "Zones", s, "kubernetes.io/hostname", "K3D's nodes are in no zone; one pod per node is the nearest rule.", p)
			return "kubernetes.io/hostname", false
		}
	case key == "topologyKey" && s != "kubernetes.io/hostname":
		b.note("zone", "changed", "Zones", s, "kubernetes.io/hostname", "K3D's nodes are in no zone; one pod per node is the nearest rule.", p)
		return "kubernetes.io/hostname", false
	case key == "whenUnsatisfiable" && s == "DoNotSchedule" && b.copies > b.opt.Nodes:
		b.note("spread", "changed", "How pods are spread", s, "ScheduleAnyway", fmt.Sprintf("The copy has %s.", opsCpNodes(b.opt.Nodes)), p)
		return "ScheduleAnyway", false
	case key == "platform" && strings.EqualFold(s, "openshift"):
		b.note("platform", "changed", "Platform", s, "kubernetes", "K3D is plain Kubernetes. What OpenShift adds (its security contexts, its routes) is not reproduced.", p)
		return "kubernetes", false
	}
	if strings.Contains(s, "\n") {
		return b.config(s, p), false
	}
	if key != "" && k8sHoldsSecret(key) && !k8sNoSecret(key, s) && !strings.HasSuffix(key, "TopologyKey") && key != "topologyKey" ||
		strings.Contains(s, k8sMasked) || k8sMaskLine(s) != s {
		b.note("literal", "removed", "Values that look like a password", key, "", "A copy never holds a secret of the captured cluster.", p)
		return nil, true
	}
	return s, false
}

func opsCpTopology(k string) string {
	if k == "kubernetes.io/hostname" {
		return "node"
	}
	return "zone"
}

func opsCpNodes(n int) string {
	if n == 1 {
		return "1 node"
	}
	return fmt.Sprintf("%d nodes", n)
}

// config is a configuration text without the lines that hold a password.
func (b *opsCopier) config(s, p string) string {
	lines := strings.Split(s, "\n")
	out := lines[:0:0]
	for _, l := range lines {
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			k, v, ok = strings.Cut(l, ":")
		}
		k, v = strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"'`)
		if strings.Contains(l, k8sMasked) || k8sMaskLine(l) != l || ok && k8sHoldsSecret(k) && !k8sNoSecret(k, v) {
			b.note("literal", "removed", "Values that look like a password", k, "", "A copy never holds a secret of the captured cluster.", p)
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// image maps an image to one this machine can pull.
func (b *opsCopier) image(s, p string) string {
	repo, tag := splitImage(s)
	host, rest, ok := strings.Cut(repo, "/")
	private := ok && (strings.ContainsAny(host, ".:") || host == "localhost") && !opsPublic.MatchString(repo+"/")
	if private {
		parts := strings.Split(rest, "/")
		name := parts[len(parts)-1]
		org := ""
		for _, o := range []string{"percona", "crunchydata", "cloudnative-pg", "perconalab"} {
			if strings.Contains(rest, o+"/") {
				org = o
			}
		}
		if org == "" && b.op != "cnpg" && b.op != "pgo" {
			org = "percona"
		}
		to := map[string]string{"crunchydata": "registry.developers.crunchydata.com/crunchydata/", "cloudnative-pg": "ghcr.io/cloudnative-pg/"}[org]
		if to == "" && org != "" {
			to = "docker.io/" + org + "/"
		}
		if to == "" {
			b.note("registry-kept", "kept", "Images from a private registry", repo, "", "DBCanvas does not know their public name. If this machine cannot pull them, change them in the file.", p)
			return s
		}
		now := to + name
		if strings.HasPrefix(tag, "sha256:") {
			now += "@" + tag
		} else if tag != "" {
			now += ":" + tag
		}
		b.note("registry", "changed", "Images from a private registry", repo, to+name, "The copy pulls the public image of the same name and tag.", p)
		s = now
	}
	if good := b.badImages()[s]; good != "" {
		b.note("badimage", "changed", "An image that could not be pulled", s, good, "The copy starts healthy, on the image the other pods run. Make it happen brings the failure back.", p)
		return good
	} else if _, bad := b.badImages()[s]; bad {
		b.note("badimage-kept", "kept", "An image that could not be pulled", s, "", "The capture has no pod on another image to take instead. Unless the tag exists by now, the copy fails in the same way.", p)
	}
	return s
}

// badImages are the images no pod could pull, each with what the pods beside it run ("" when none).
func (b *opsCopier) badImages() map[string]string {
	return opsMemo(b.c, "copy-badimages", func() map[string]string {
		bad, good := map[string]string{}, map[string]string{}
		for _, pod := range b.c.Kind("Pod") {
			for _, list := range []string{"status.containerStatuses", "status.initContainerStatuses"} {
				for _, s := range opsList(pod.Get(list)) {
					img := ""
					for _, spec := range []string{"spec.containers", "spec.initContainers"} {
						if v := pod.Str(spec + "[name=" + opsText1(s["name"]) + "].image"); v != "" {
							img = v
						}
					}
					repo, _ := splitImage(img)
					switch opsText1(opsAt(s, "state.waiting.reason")) {
					case "ImagePullBackOff", "ErrImagePull", "InvalidImageName":
						if _, ok := bad[img]; !ok {
							bad[img] = ""
						}
						continue
					}
					if s["state"] != nil && opsText1(s["imageID"]) != "" {
						good[repo] = img
					}
				}
			}
		}
		for img := range bad {
			repo, _ := splitImage(img)
			bad[img] = good[repo]
		}
		return bad
	})
}

// ---------------------------------------------------------------- pods, memory and disk

// opsCpSet is one set of pods the custom resource asks for.
type opsCpSet struct {
	path   string
	m      map[string]any
	pods   int
	data   bool   // holds the database
	config string // the field with its configuration text
}

func opsCpInt(v any, def int) int {
	if n, err := strconv.ParseFloat(opsText1(v), 64); err == nil {
		return int(n)
	}
	return def
}

func opsCpOn(m any, p string) bool { return opsText1(opsAt(m, p)) == "true" }

// sets lists them for the operator.
func (b *opsCopier) sets() (out []opsCpSet) {
	add := func(p, sizeKey string, def int, data bool, config string) {
		if m, ok := opsAt(b.spec, p).(map[string]any); ok {
			out = append(out, opsCpSet{p, m, opsCpInt(m[sizeKey], def), data, config})
		}
	}
	switch b.op {
	case "pxc":
		add("pxc", "size", 3, true, "configuration")
		for _, k := range []string{"haproxy", "proxysql"} {
			if opsCpOn(b.spec, k+".enabled") {
				add(k, "size", 3, false, "")
			}
		}
	case "ps":
		add("mysql", "size", 3, true, "configuration")
		for _, k := range []string{"proxy.haproxy", "proxy.router", "orchestrator"} {
			if opsCpOn(b.spec, k+".enabled") {
				add(k, "size", 3, false, "")
			}
		}
	case "psmdb":
		for i, rs := range opsList(b.spec["replsets"]) {
			p := fmt.Sprintf("replsets[%d]", i)
			add(p, "size", 3, true, "configuration")
			for _, k := range []string{"nonvoting", "hidden", "arbiter"} {
				if opsCpOn(rs, k+".enabled") {
					add(p+"."+k, "size", 1, k != "arbiter", "configuration")
				}
			}
		}
		if opsCpOn(b.spec, "sharding.enabled") {
			add("sharding.configsvrReplSet", "size", 3, true, "configuration")
			add("sharding.mongos", "size", 3, false, "")
		}
	case "pg", "pgo":
		for i := range opsList(b.spec["instances"]) {
			add(fmt.Sprintf("instances[%d]", i), "replicas", 1, true, "")
		}
		add("proxy.pgBouncer", "replicas", 1, false, "")
		add("backups.pgbackrest.repoHost", "-", 1, false, "")
	case "cnpg":
		out = append(out, opsCpSet{"", b.spec, opsCpInt(b.spec["instances"], 3), true, ""})
	case "everest":
		add("engine", "replicas", 3, true, "config")
		add("proxy", "replicas", 3, false, "")
	}
	return out
}

func opsCPU(v any) (float64, bool) {
	s := opsText1(v)
	if s == "" {
		return 0, false
	}
	if strings.HasSuffix(s, "m") {
		f, err := strconv.ParseFloat(strings.TrimSuffix(s, "m"), 64)
		return f, err == nil
	}
	f, err := strconv.ParseFloat(s, 64)
	return f * 1000, err == nil
}

func opsMemOf(v any) (float64, bool) {
	n, ok := parseQuantity(opsText1(v))
	return float64(n), ok
}

const opsMi, opsGi = float64(1 << 20), float64(1 << 30)

func opsMiText(v float64) string {
	if n := math.Round(v / opsMi); math.Mod(n, 1024) == 0 {
		return fmt.Sprintf("%dGi", int(n/1024))
	} else {
		return fmt.Sprintf("%dMi", int(n))
	}
}

// res is the resources map of a set and where its request and limit stand. Everest has one number for both.
func (b *opsCopier) res(s opsCpSet) (request, limit map[string]any) {
	r, _ := s.m["resources"].(map[string]any)
	if b.op == "everest" {
		return r, nil
	}
	request, _ = r["requests"].(map[string]any)
	limit, _ = r["limits"].(map[string]any)
	return request, limit
}

// asks is what every pod together asks a scheduler for.
func (b *opsCopier) asks() (cpu, mem float64) {
	for _, s := range b.sets() {
		req, lim := b.res(s)
		if v, ok := opsCPU(req["cpu"]); ok {
			cpu += v * float64(s.pods)
		} else if v, ok := opsCPU(lim["cpu"]); ok {
			cpu += v * float64(s.pods)
		}
		if v, ok := opsMemOf(req["memory"]); ok {
			mem += v * float64(s.pods)
		} else if v, ok := opsMemOf(lim["memory"]); ok {
			mem += v * float64(s.pods)
		}
	}
	return cpu, mem
}

// size chooses the cluster's CPUs and memory where the person did not.
func (b *opsCopier) size() {
	cpu, mem := b.asks()
	minCPU, minMem := 4, 8
	switch {
	case b.op == "everest":
		minCPU, minMem = 6, 10
	case b.op == "psmdb" && opsCpOn(b.spec, "sharding.enabled"), b.op == "ps" && opsText1(opsAt(b.spec, "mysql.clusterType")) == "async":
		minCPU, minMem = 8, 12
	}
	maxCPU, maxMem := minCPU, minMem
	if b.machine.CPUs > 0 && b.machine.MemGB > 0 {
		maxCPU, maxMem = max(2, b.machine.CPUs*7/10), max(4, b.machine.MemGB*6/10)
	}
	if b.opt.CPUs <= 0 {
		b.opt.CPUs = min(max(minCPU, int(math.Ceil(cpu/700))), maxCPU)
	}
	if b.opt.MemoryGB <= 0 {
		b.opt.MemoryGB = min(max(minMem, int(math.Ceil(mem/opsGi/0.7))), maxMem)
	}
}

// fit lowers requests until the pods can be scheduled, and limits that are larger than a pod's share
// of the copy, with the database's own memory setting in the same proportion: a setting larger than
// its limit stays larger than its limit.
func (b *opsCopier) fit() {
	sets := b.sets()
	pods := 0
	for _, s := range sets {
		if s.data {
			pods += s.pods
		}
	}
	share := max(float64(b.opt.MemoryGB)*opsGi*0.8/float64(max(1, pods)), 512*opsMi)
	share = math.Floor(share/(64*opsMi)) * 64 * opsMi
	for _, s := range sets {
		if !s.data {
			continue
		}
		req, lim := b.res(s)
		where, was := lim, 0.0
		if b.op == "everest" {
			where = req
		}
		if v, ok := opsMemOf(where["memory"]); ok {
			was = v
		}
		ratio := 1.0
		if was > share {
			ratio = share / was
			b.note("limit", "changed", "Memory limit of the database's pods", opsText1(where["memory"]), opsMiText(share),
				"More than a pod's share of the copy's memory.", s.path+".resources")
			where["memory"] = opsMiText(share)
			if v, ok := opsMemOf(req["memory"]); ok && v > share {
				req["memory"] = opsMiText(share)
			}
		} else if was == 0 {
			// Nothing stops a pod without a limit but the node: its setting has to fit by itself.
			if v := b.setting(s, 1, true); v > share {
				ratio = share / v
			}
		}
		if ratio < 1 {
			b.setting(s, ratio, false)
		}
		if was == 0 && b.op == "psmdb" && b.setting(s, 1, true) == 0 {
			// mongod without a limit sizes its cache from the whole machine, once per member.
			gb := psmdbCacheSizeGB(b.opt.MemoryGB, opsCpOn(b.spec, "sharding.enabled"))
			conf := crYAMLMap(s.m["configuration"])
			crMap(conf, "storage", "wiredTiger", "engineConfig")["cacheSizeGB"] = gb
			if y, err := yaml.Marshal(conf); err == nil {
				s.m["configuration"] = string(y)
				b.note("cache", "added", "mongod's cache size", "", fmt.Sprintf("%g GB", gb), "The capture sets no memory limit and no cache, so each member would size its cache from this whole machine.", s.path+".configuration")
			}
		}
	}

	cpu, mem := b.asks()
	for _, x := range []struct {
		key, what  string
		sum, has   float64
		floor      float64
		text       func(float64) string
		read       func(any) (float64, bool)
		everything string
	}{
		{"cpu", "CPU requests", cpu, float64(b.opt.CPUs) * 1000 * 0.7, 50, func(v float64) string { return fmt.Sprintf("%dm", int(v)) }, opsCPU, fmt.Sprintf("%d CPUs", b.opt.CPUs)},
		{"memory", "Memory requests", mem, float64(b.opt.MemoryGB) * opsGi * 0.7, 128 * opsMi, opsMiText, opsMemOf, fmt.Sprintf("%d GiB", b.opt.MemoryGB)},
	} {
		if x.sum <= x.has {
			continue
		}
		f := x.has / x.sum
		for _, s := range sets {
			req, lim := b.res(s)
			v, ok := x.read(req[x.key])
			if !ok {
				if v, ok = x.read(lim[x.key]); !ok {
					continue
				}
			}
			now := max(x.floor, math.Floor(v*f))
			if x.key == "memory" {
				now = max(x.floor, math.Floor(now/opsMi)*opsMi)
			}
			if now >= v {
				continue
			}
			was := opsText1(req[x.key])
			if was == "" {
				was = opsText1(lim[x.key])
			}
			if req == nil {
				req = crMap(s.m, "resources", "requests")
				if b.op == "everest" {
					req = crMap(s.m, "resources")
				}
			}
			req[x.key] = x.text(now)
			b.note("fit-"+x.key, "changed", x.what, was, x.text(now), "The pods together asked for more than the copy's "+x.everything+", so some would never be scheduled.", s.path+".resources")
		}
	}
}

var (
	opsPoolSetting  = regexp.MustCompile(`(?im)^(\s*(?:loose[_-])?innodb[_-]buffer[_-]pool[_-]size\s*=\s*)(\d+)\s*([KMGT]?)B?\s*$`)
	opsPGSetting    = regexp.MustCompile(`(?im)^(\s*shared_buffers\s*=\s*)'?(\d+)\s*(kB|MB|GB)'?\s*$`)
	opsCacheSetting = regexp.MustCompile(`(?m)^(\s*cacheSizeGB\s*:\s*)([\d.]+)\s*$`)
	opsDiskSetting  = regexp.MustCompile(`(?i)(innodb[_-]redo[_-]log[_-]capacity|innodb[_-]log[_-]file[_-]size|gcache\.size|max_wal_size|wal_keep_size)["']?\s*[=:]\s*["']?(\d+)\s*([KMGT]?)i?B?`)
)

func opsCpUnit(n, unit string) float64 {
	f, _ := strconv.ParseFloat(n, 64)
	return f * map[string]float64{"": 1, "K": 1 << 10, "M": 1 << 20, "G": 1 << 30, "T": 1 << 40}[strings.ToUpper(strings.TrimSuffix(strings.ToUpper(unit), "B"))]
}

// setting reads the database's memory setting of a set in bytes (0: none), and lowers it by ratio.
func (b *opsCopier) setting(s opsCpSet, ratio float64, read bool) float64 {
	was := 0.0
	say := func(name, old, now, p string) {
		b.note("setting", "changed", "The database's memory setting ("+name+")", old, now,
			"Lowered in the same proportion as the memory it had to fit in, so that the two stand to each other as in the capture.", p)
	}
	if s.config != "" {
		text, _ := s.m[s.config].(string)
		for _, re := range []*regexp.Regexp{opsPoolSetting, opsPGSetting, opsCacheSetting} {
			text = re.ReplaceAllStringFunc(text, func(l string) string {
				m := re.FindStringSubmatch(l)
				if re == opsCacheSetting {
					gb, _ := strconv.ParseFloat(m[2], 64)
					was = gb * opsGi
					if read {
						return l
					}
					now := strconv.FormatFloat(max(0.25, math.Floor(gb*ratio*100)/100), 'f', -1, 64)
					say("cacheSizeGB", m[2], now, s.path+"."+s.config)
					return m[1] + now
				}
				was = opsCpUnit(m[2], m[3])
				if read {
					return l
				}
				now := fmt.Sprintf("%dM", int(was*ratio/opsMi))
				if re == opsPGSetting {
					now += "B"
				}
				say(strings.TrimRight(strings.TrimSpace(m[1]), " ="), m[2]+m[3], now, s.path+"."+s.config)
				return m[1] + now
			})
		}
		if !read && text != "" {
			s.m[s.config] = text
		}
	}
	p := map[string]string{"pg": "patroni.dynamicConfiguration.postgresql.parameters", "pgo": "patroni.dynamicConfiguration.postgresql.parameters", "cnpg": "postgresql.parameters"}[b.op]
	if m, ok := opsAt(b.spec, p).(map[string]any); p != "" && ok {
		if x := regexp.MustCompile(`^(\d+)\s*(kB|MB|GB)$`).FindStringSubmatch(opsText1(m["shared_buffers"])); x != nil {
			was = opsCpUnit(x[1], x[2])
			if now := fmt.Sprintf("%dMB", int(was*ratio/opsMi)); !read {
				say("shared_buffers", x[0], now, p+".shared_buffers")
				m["shared_buffers"] = now
			}
		}
	}
	return was
}

// volumeGB is what a database volume gets at most: the option, or room for the redo and write-ahead
// logs the capture is configured to keep.
func (b *opsCopier) volumeGB() int { return max(b.opt.StorageGB, b.needGB) }

func (b *opsCopier) disk() {
	raw, _ := json.Marshal(b.spec)
	for _, m := range opsDiskSetting.FindAllStringSubmatch(string(raw), -1) {
		if gb := int(math.Ceil(opsCpUnit(m[2], m[3]) * 2 / opsGi)); gb > b.needGB && gb > b.opt.StorageGB {
			b.needGB = min(gb, 100)
		}
	}
	var walk func(v any, p string)
	walk = func(v any, p string) {
		switch x := v.(type) {
		case map[string]any:
			for _, k := range crSortedKeys(x) {
				q := strings.TrimPrefix(p+"."+k, ".")
				if s := opsText1(x[k]); (k == "storage" && strings.HasSuffix(p, "requests") || k == "size" && strings.HasSuffix(strings.ToLower(p), "storage")) && s != "" {
					has, ok := parseQuantity(s)
					if most := int64(b.volumeGB()) << 30; ok && has > most {
						x[k] = fmt.Sprintf("%dGi", b.volumeGB())
						why := "The copy starts empty and shares this machine's disk."
						if b.needGB > b.opt.StorageGB {
							why += fmt.Sprintf(" Not lower, because the configuration keeps up to %d GiB of logs.", b.needGB/2)
						}
						b.note("storage", "changed", "Volume sizes", s, opsText1(x[k]), why, q)
					}
					continue
				}
				if k == "limits" && x["requests"] != nil && opsAt(x[k], "storage") != nil {
					delete(x[k].(map[string]any), "storage")
				}
				walk(x[k], q)
			}
		case []any:
			for i, it := range x {
				if s, ok := it.(string); ok && s == "ReadWriteMany" {
					x[i] = "ReadWriteOnce"
					b.note("rwx", "changed", "Volumes shared between nodes", s, "ReadWriteOnce", "K3D's storage has no shared volumes.", p)
				}
				walk(it, fmt.Sprintf("%s[%d]", p, i))
			}
		}
	}
	walk(b.spec, "")
}

// ---------------------------------------------------------------- what is particular to an operator

func opsPlaceholder(st map[string]any) bool {
	for _, p := range []string{"s3.bucket", "gcs.bucket", "azure.container"} {
		if strings.Contains(opsText1(opsAt(st, p)), opsCopyPlaceholder) {
			return true
		}
	}
	return opsText1(opsAt(st, "azure.credentialsSecret")) == "azure-secret" && opsText1(opsAt(st, "azure.container")) == "test"
}

// backups points the storages at this stack's SeaweedFS, or takes them away.
func (b *opsCopier) backups() {
	to := "SeaweedFS, storage \"" + crStorageName + "\""
	why := "The copy must not write to the captured cluster's store, and has no keys for it."
	if !b.opt.Backup {
		to, why = "", "The copy has no object store, and no keys for the captured one."
	}
	switch b.op {
	case "pxc", "ps", "psmdb":
		sts, _ := opsAt(b.spec, "backup.storages").(map[string]any)
		gone := map[string]bool{}
		for _, name := range crSortedKeys(sts) {
			st, _ := sts[name].(map[string]any)
			if t := opsText1(st["type"]); t == "filesystem" || t == "" && st["volume"] != nil {
				if st["filesystem"] == nil {
					continue
				}
			}
			if opsPlaceholder(st) {
				b.note("placeholder", "kept", "Example backup storages", name, "", "They are the operator's shipped examples, not a real store, and were the same in the capture.", "backup.storages."+name)
				continue
			}
			where := firstNonEmpty(opsText1(opsAt(st, "s3.endpointUrl")), opsText1(opsAt(st, "s3.bucket")), opsText1(opsAt(st, "gcs.bucket")), opsText1(opsAt(st, "azure.container")), name)
			b.note("backup", map[bool]string{true: "changed", false: "removed"}[b.opt.Backup], "Where backups go", name+" ("+opsCpShort(where)+")", to, why, "backup.storages."+name)
			delete(sts, name)
			gone[name] = true
		}
		if sts != nil && len(sts) == 0 {
			delete(crMap(b.spec, "backup"), "storages")
		}
		bk, _ := b.spec["backup"].(map[string]any)
		for _, k := range []string{"schedule", "tasks"} {
			var left []any
			for _, s := range opsList(bk[k]) {
				if gone[opsText1(s["storageName"])] {
					if !b.opt.Backup {
						b.note("schedule", "removed", "Backup schedules", opsText1(s["name"]), "", "Their storage is not on the copy.", "backup."+k)
						continue
					}
					b.note("schedule", "changed", "Backup schedules", opsText1(s["name"])+" to "+opsText1(s["storageName"]), "the same times, to "+to, why, "backup."+k)
					s["storageName"] = crStorageName
				}
				left = append(left, s)
			}
			if bk[k] != nil {
				bk[k] = left
				if len(left) == 0 {
					delete(bk, k)
				}
			}
		}
		if pitr, ok := bk["pitr"].(map[string]any); ok {
			if gone[opsText1(pitr["storageName"])] && b.opt.Backup {
				b.note("pitr", "changed", "Point-in-time recovery", "to "+opsText1(pitr["storageName"]), "to "+to, why, "backup.pitr")
				pitr["storageName"] = crStorageName
			}
			if opsCpOn(pitr, "enabled") && !b.opt.Backup {
				pitr["enabled"] = false
				b.note("pitr", "changed", "Point-in-time recovery", "on", "off", "There is no store to upload the logs to.", "backup.pitr")
			}
			if !b.opt.Backup && gone[opsText1(pitr["storageName"])] {
				delete(pitr, "storageName")
			}
		}
	case "pg", "pgo":
		br, _ := opsAt(b.spec, "backups.pgbackrest").(map[string]any)
		if br == nil {
			return
		}
		var left []any
		for _, r := range opsList(br["repos"]) {
			cloud := ""
			for _, k := range []string{"s3", "gcs", "azure"} {
				if r[k] != nil {
					cloud = firstNonEmpty(opsText1(opsAt(r[k], "endpoint")), opsText1(opsAt(r[k], "bucket")), opsText1(opsAt(r[k], "container")), k)
					delete(r, k)
				}
			}
			name := opsText1(r["name"])
			if cloud == "" {
				left = append(left, r)
				continue
			}
			switch {
			case name == pgBackRestRepo && b.opt.Backup:
				b.note("backup", "changed", "Where backups go", name+" ("+opsCpShort(cloud)+")", "SeaweedFS, repository repo1", why, "backups.pgbackrest.repos[name="+name+"]")
				left = append(left, r)
			case name == pgBackRestRepo || len(opsList(br["repos"])) == 1:
				r["volume"] = map[string]any{"volumeClaimSpec": map[string]any{"accessModes": []any{"ReadWriteOnce"},
					"resources": map[string]any{"requests": map[string]any{"storage": fmt.Sprintf("%dGi", b.volumeGB())}}}}
				b.note("backup", "changed", "Where backups go", name+" ("+opsCpShort(cloud)+")", "a volume of the copy", why, "backups.pgbackrest.repos[name="+name+"]")
				left = append(left, r)
			default:
				b.note("backup2", "removed", "Further backup repositories", name+" ("+opsCpShort(cloud)+")", "", "DBCanvas has one store for a cluster, and it is repo1.", "backups.pgbackrest.repos[name="+name+"]")
			}
		}
		br["repos"] = left
		if br["configuration"] != nil {
			b.note("secrets", "changed", "Secrets", b.secretNames(opsAt(br, "configuration[0].secret")), "made anew by DBCanvas and the operator", "A Secret is never copied; a capture holds only its name.", "backups.pgbackrest.configuration")
			delete(br, "configuration")
		}
		if g, ok := br["global"].(map[string]any); ok {
			for _, k := range crSortedKeys(g) {
				if regexp.MustCompile(`^repo\d+-(?:s3|gcs|azure|storage|cipher|path|host)`).MatchString(k) {
					delete(g, k)
					b.note("pgbackrest", "removed", "pgBackRest's settings of the captured store", k, "", "They describe the store and its encryption, which the copy does not have.", "backups.pgbackrest.global")
				}
			}
			if len(g) == 0 {
				delete(br, "global")
			}
		}
	case "cnpg":
		if ch := b.byKey["backup"]; ch != nil {
			if b.opt.Backup {
				ch.Now, ch.Why = "SeaweedFS, through the barman-cloud plugin", why
			} else {
				ch.Kind, ch.Why = "removed", why
			}
		}
	case "everest":
		for _, k := range []string{"backup", "monitoring"} {
			if v := b.spec[k]; v != nil && (k == "monitoring" || opsCpOn(v, "enabled") || opsAt(v, "schedules") != nil) {
				b.note("everest-"+k, "removed", map[string]string{"backup": "Backups", "monitoring": "Monitoring"}[k], "", "",
					"They name a store or a server kept in Everest itself. Add one in Everest's settings on the copy, then turn this on there.", k)
				delete(b.spec, k)
			}
		}
	}
}

// clouds says whether the capture backs up to a real object store.
func (b *opsCopier) clouds() bool {
	switch b.op {
	case "pxc", "ps", "psmdb":
		sts, _ := opsAt(b.spec, "backup.storages").(map[string]any)
		for _, st := range sts {
			if m, _ := st.(map[string]any); (m["s3"] != nil || m["gcs"] != nil || m["azure"] != nil) && !opsPlaceholder(m) {
				return true
			}
		}
	case "pg", "pgo":
		for _, r := range opsList(opsAt(b.spec, "backups.pgbackrest.repos")) {
			if r["s3"] != nil || r["gcs"] != nil || r["azure"] != nil {
				return true
			}
		}
	case "cnpg":
		return opsAt(b.spec, "backup.barmanObjectStore") != nil || strings.Contains(opsText1(b.spec["plugins"]), "barman")
	}
	return false
}

// handMade carries a configuration the operator takes from a ConfigMap somebody made, which the custom
// resource itself does not show.
func (b *opsCopier) handMade() {
	name, ns := b.o.Metadata.Name, b.o.Metadata.Namespace
	try := func(cm, key, p string) {
		o := b.c.Obj("ConfigMap", ns, cm)
		at, ok := opsAt(b.spec, p).(map[string]any)
		if p == "" {
			at, ok = b.spec, true
		}
		if o == nil || !ok || opsText1(at["configuration"]) != "" || len(o.Metadata.OwnerReferences) > 0 {
			return
		}
		data, _ := o.Get("data").(map[string]any)
		if text := opsText1(data[key]); strings.TrimSpace(text) != "" {
			at["configuration"] = text
			b.note("handmade", "changed", "Settings from ConfigMap "+cm, "a ConfigMap", "the custom resource's configuration field", "Somebody made the ConfigMap by hand. The operator reads both the same way, and the copy needs no extra object.", strings.TrimPrefix(p+".configuration", "."))
		}
	}
	switch b.op {
	case "pxc":
		try(name+"-pxc", "init.cnf", "pxc")
		try(name+"-haproxy", "haproxy.cfg", "haproxy")
		try(name+"-proxysql", "proxysql.cnf", "proxysql")
	case "ps":
		try(name+"-mysql", "my.cnf", "mysql")
	case "psmdb":
		for i, rs := range opsList(b.spec["replsets"]) {
			try(name+"-"+opsText1(rs["name"])+"-mongod", "mongod.conf", fmt.Sprintf("replsets[%d]", i))
		}
		try(name+"-cfg-mongod", "mongod.conf", "sharding.configsvrReplSet")
		try(name+"-mongos", "mongos.conf", "sharding.mongos")
	}
}

// particular is the rest: what the operator would do by itself, encryption, directories.
func (b *opsCopier) particular(was, now string) {
	if up, ok := b.spec["upgradeOptions"].(map[string]any); ok {
		if a := opsText1(up["apply"]); a != "" && !strings.EqualFold(a, "disabled") && !strings.EqualFold(a, "never") {
			up["apply"] = "disabled"
			b.note("upgrade", "changed", "Automatic upgrades", a, "disabled", "The copy has to stay on the captured version.", "upgradeOptions.apply")
		}
	}
	if s := opsText1(b.spec["crVersion"]); s != "" && now != "" && b.op != "cnpg" && b.op != "pgo" && b.op != "everest" {
		if cv, ok := opsCpVer(s); ok {
			if nv, ok := opsCpVer(now); ok && (cv[0] > nv[0] || cv[0] == nv[0] && (cv[1] > nv[1] || cv[1] == nv[1] && cv[2] > nv[2])) {
				b.spec["crVersion"] = now
				b.note("crversion", "changed", "crVersion", s, now, "It cannot be newer than the operator.", "crVersion")
			}
		}
	}
	if a, ok := opsAt(b.spec, "storageScaling.autoscaling").(map[string]any); ok && opsCpOn(a, "enabled") {
		a["enabled"] = false
		b.note("autogrow", "changed", "Volumes that grow by themselves", "on", "off", "K3D's local volumes cannot grow.", "storageScaling.autoscaling")
	}
	if b.op == "psmdb" {
		if opsCpOn(b.spec, "unmanaged") {
			b.spec["unmanaged"] = false
			b.note("unmanaged", "changed", "Unmanaged cluster", "true", "false", "The site that manages it is not part of this copy.", "unmanaged")
		}
		for _, s := range b.sets() {
			conf := crYAMLMap(s.m["configuration"])
			sec, _ := conf["security"].(map[string]any)
			changed := false
			for _, k := range []string{"vault", "kmip", "ldap"} {
				if sec[k] == nil {
					continue
				}
				delete(sec, k)
				changed = true
				if k == "ldap" {
					b.note("ldap", "removed", "The LDAP servers in mongod's configuration", "", "", "The directory is outside the stack, and mongod does not start when it cannot reach it.", s.path+".configuration")
				} else {
					b.vaultNote("security."+k, s.path+".configuration")
				}
			}
			if changed {
				if len(sec) == 0 {
					delete(conf, "security")
				}
				if y, err := yaml.Marshal(conf); err == nil {
					s.m["configuration"] = string(y)
					if len(conf) == 0 {
						delete(s.m, "configuration")
					}
				}
			}
		}
	}
	if e, ok := opsAt(b.spec, "extensions.pg_tde").(map[string]any); ok {
		if opsCpOn(e, "enabled") {
			b.vaultNote("extensions.pg_tde", "extensions.pg_tde")
		}
		delete(crMap(b.spec, "extensions"), "pg_tde")
	}
}

func (b *opsCopier) vaultNote(was, p string) {
	if b.opt.Vault {
		b.note("vault", "changed", "Encryption at rest", was, "keys in the stack's OpenBao node", "The captured key store is outside the stack.", p)
		return
	}
	b.note("vault", "removed", "Encryption at rest", was, "", "The captured key store is outside the stack. Turn on Encryption at rest to give the copy an OpenBao node.", p)
}

// vaulted says whether the capture names a key store.
func (b *opsCopier) vaulted() bool {
	if b.o.Str("spec.vaultSecretName") != "" || b.o.Str("spec.secrets.vault") != "" || b.o.Str("spec.extensions.pg_tde.enabled") == "true" {
		return true
	}
	return b.op == "psmdb" && strings.Contains(b.o.Str("spec.replsets"), "vault:")
}

// ---------------------------------------------------------------- the file

var opsNameRe = regexp.MustCompile(`[^a-z0-9-]+`)

// opsCopyKind says why a cluster cannot be copied, "" when it can.
func opsCopyKind(cl *opsCluster, o *opsObj) string {
	if cl == nil {
		return "Pick a cluster first: a copy is made of one cluster."
	}
	if o == nil {
		return "Namespace " + cl.NS + " has no database custom resource in this capture, so there is nothing a copy could be built from."
	}
	if cl.Engine == "" || !k3dDeployableOperator[cl.Engine] {
		return "DBCanvas does not deploy the operator behind " + o.Kind + ", so it cannot build a copy of " + cl.Label + "."
	}
	if cl.Engine == "pg" && strings.HasPrefix(o.APIVersion, "pg.percona.com/") {
		return cl.Label + " runs version 1 of the Percona Operator for PostgreSQL. DBCanvas deploys version 2 and newer, whose custom resource is another one."
	}
	if _, ok := o.Get("spec").(map[string]any); !ok {
		return "The capture does not hold the spec of " + cl.Label + ", so there is nothing a copy could be built from."
	}
	return ""
}

// opsCopyOf builds the copy. opt nil takes the defaults for the cluster.
func opsCopyOf(c *opsCase, pick string, opt *opsCopyOptions, m opsMachine) *opsCopy {
	out := &opsCopy{Cluster: pick, Changes: []opsChange{}, Issues: []issue{}, Copies: []opsCopyAt{}}
	cl := c.Cluster(pick)
	var o *opsObj
	if cl != nil {
		o = c.ByRef(cl.Obj)
		// The PostgresCluster a PerconaPGCluster makes, or a cluster Everest makes: the copy is of what
		// somebody wrote.
		for o != nil {
			up := ""
			for _, ref := range o.Metadata.OwnerReferences {
				// By name too: the newer collector leaves uids off.
				if above := c.Obj(ref.Kind, o.Metadata.Namespace, ref.Name); above != nil && k8sIsDatabaseKind(ref.Kind) {
					up = above.Metadata.Namespace + "/" + above.Kind + "/" + above.Metadata.Name
				}
			}
			next := c.Cluster(up)
			if next == nil || next == cl {
				break
			}
			cl, o = next, c.ByRef(next.Obj)
			pick, out.Cluster = cl.ID, cl.ID
		}
		out.Label = cl.Label
	}
	if out.Why = opsCopyKind(cl, o); out.Why != "" {
		return out
	}
	b := &opsCopier{c: c, cl: cl, o: o, op: cl.Engine, machine: m, byKey: map[string]*opsChange{}}
	raw, _ := json.Marshal(o.Get("spec"))
	json.Unmarshal(raw, &b.spec)
	b.cloud = b.clouds()
	pmm := opsCpOn(b.spec, "pmm.enabled")
	encrypted := b.vaulted()

	// ---- what can be chosen
	out.Operator = k3dOperatorLabel(b.op)
	if b.op == "cnpg" || b.op == "pgo" {
		out.Can.Monitor = "This operator has no PMM client."
	}
	if b.op == "everest" {
		out.Can.Backup, out.Can.Monitor = "Everest keeps its own list of backup storages. Add SeaweedFS there.", "Everest keeps its own list of monitoring servers. Add PMM there."
		out.Can.PerfSim = "Performance Sim does not drive a database made by OpenEverest."
	}
	if !k3dDebuggableOperator(b.op) {
		out.Can.Delve = "DBCanvas runs the four Percona operators under Delve, not " + out.Operator + "."
	}
	if b.op != "pxc" && b.op != "psmdb" && b.op != "pg" {
		out.Can.Vault = "DBCanvas has no encryption at rest for " + out.Operator + "."
	} else if !encrypted {
		out.Can.Vault = "The captured cluster uses no key server, such as Vault or OpenBao."
	}
	if opt == nil {
		b.opt = opsCopyOptions{Backup: b.cloud, Monitor: pmm}
	} else {
		b.opt = *opt
	}
	b.opt.Backup = b.opt.Backup && out.Can.Backup == ""
	b.opt.Monitor = b.opt.Monitor && out.Can.Monitor == ""
	b.opt.PerfSim = b.opt.PerfSim && out.Can.PerfSim == ""
	b.opt.Delve = b.opt.Delve && out.Can.Delve == ""
	b.opt.Vault = b.opt.Vault && out.Can.Vault == ""
	if b.opt.StorageGB <= 0 {
		b.opt.StorageGB = opsCopyStorageGB
	}
	b.opt.StorageGB = min(b.opt.StorageGB, 500)

	// ---- versions
	was, now, why := b.version()
	if why != "" {
		out.Why = why
		return out
	}
	out.Version = now
	wasK := c.opsServerVersion()
	k3s := loadK3SCatalog()
	list := k3s.Versions
	if len(list) == 0 {
		list = []string{k3s.Latest}
	}
	kube, ok := opsNearest(list, wasK)
	if !ok {
		kube = k3s.Latest
	}
	out.K8s = kube

	// ---- nodes
	nodes := 0
	for _, n := range c.Kind("Node") {
		if !strings.Contains(n.Str("spec.taints"), "node-role.kubernetes.io") {
			nodes++
		}
	}
	if nodes == 0 {
		nodes = len(c.Kind("Node"))
	}
	if b.opt.Nodes <= 0 {
		b.opt.Nodes = nodes
	}
	b.opt.Nodes = min(max(1, b.opt.Nodes), 3)
	for _, s := range b.sets() {
		b.copies = max(b.copies, s.pods)
	}

	// ---- the head of the list: what the copy is
	if was != now && !strings.HasSuffix(was, ".99") {
		b.note("operator", "changed", "Operator release", firstNonEmpty(was, "not in the capture"), now, "DBCanvas does not have the captured release; this is the nearest. A setting this release does not know is left out and named in the deploy log.")
	} else if was != now {
		b.note("operator", "changed", "Operator release", "operator "+b.cl.Version, "Helm chart "+now, "The chart whose operator is of the captured minor release. Its patch release can differ.")
	}
	if wv, _ := opsCpVer(wasK); wasK == "" {
		b.note("kube", "changed", "Kubernetes", "not in the capture", kube, "The capture has no nodes, so DBCanvas's newest is used.")
	} else if kv, _ := opsCpVer(kube); wv != kv {
		b.note("kube", "changed", "Kubernetes", wasK, kube, "The nearest release DBCanvas has for K3D.")
	} else {
		b.note("kube", "changed", "Kubernetes", wasK, kube, "The same release, as K3s in containers.")
	}
	if nodes != b.opt.Nodes {
		b.note("nodes", "changed", "Nodes", fmt.Sprint(nodes), fmt.Sprint(b.opt.Nodes), "A K3D cluster here has one to three nodes, all on this machine.")
	}

	// ---- the custom resource
	b.handMade()
	b.backups()
	if b.opt.Backup && !b.cloud {
		b.note("backup-new", "added", "An object store", "", "SeaweedFS, storage \""+crStorageName+"\"", "Asked for here: the captured cluster backs up to no object store.")
	}
	if v, gone := b.walk(b.spec, "", ""); !gone {
		b.spec, _ = v.(map[string]any)
	}
	if b.op == "cnpg" { // backup and plugins are found on the walk
		b.backups()
	}
	b.particular(was, now)
	if s := b.o.Str("spec.vaultSecretName"); s != "" {
		b.vaultNote("Secret "+s, "vaultSecretName")
	}
	switch {
	case pmm && b.opt.Monitor:
		b.note("pmm", "changed", "PMM server", b.o.Str("spec.pmm.serverHost"), "the stack's own PMM", "The captured server is outside the stack. The client's image is the one this operator release ships.", "pmm")
	case pmm:
		b.note("pmm", "removed", "PMM", b.o.Str("spec.pmm.serverHost"), "", "The captured server is outside the stack, and the copy has none.", "pmm")
	case b.opt.Monitor:
		b.note("pmm", "added", "PMM", "", "the stack's own PMM", "Asked for here: the captured cluster is not monitored with PMM.")
	}
	if p, ok := b.spec["pmm"].(map[string]any); ok {
		p["enabled"] = false // the deploy turns it on, with the stack's own server
		if p["serverHost"] != nil {
			p["serverHost"] = "monitoring-service" // what the releases ship; it stands for none
		}
		if b.op == "pg" && p["secret"] == nil {
			p["secret"] = opsCopyName(b.o.Metadata.Name) + "-pmm-secret" // required by the resource's schema, also with PMM off; nothing reads it then
		}
	}
	b.size()
	b.fit()
	b.disk()
	if opsCpOn(b.spec, "pause") || opsCpOn(b.spec, "shutdown") {
		b.note("paused", "kept", "The cluster is paused", "", "", "It was paused in the capture, and the copy starts without a database pod. Set pause to false to start it.")
	}
	if fin := o.Metadata.Finalizers; len(fin) > 0 {
		var l []string
		for _, f := range fin {
			if strings.Contains(f, "delete") {
				l = append(l, f)
			}
		}
		if len(l) > 0 {
			b.note("finalizers", "changed", "Finalizers", strings.Join(l, ", "), "those the operator's release ships", "They only decide what a deletion takes with it.")
		}
	}
	b.note("secrets", "changed", "Secrets", "", "made anew by DBCanvas and the operator", "A Secret is never copied; a capture holds only its name.")
	b.note("data", "removed", "Data", "", "", "A capture holds none. The copy starts empty, and what depends on the size of the data or its load does not show by itself.")

	// ---- the design
	crName := opsCopyName(o.Metadata.Name)
	if crName != o.Metadata.Name {
		b.note("name", "changed", "The cluster's name", o.Metadata.Name, crName, "DBCanvas keeps a cluster's name to 22 letters, digits and hyphens.")
	}
	ns := cl.NS
	if !validNamespace(ns) || b.op == "everest" && (ns == "default" || everestReservedNamespaces[ns]) {
		ns = everestDefaultDBNamespace
	}
	name := b.opt.Name
	if name == "" {
		name = "copy-" + crName
	}
	b.opt.Name = name
	specs := []composeNodeSpec{{Kind: "k3d", Name: crName, Count: b.opt.Nodes}}
	if b.opt.Backup {
		specs = append(specs, composeNodeSpec{Kind: "seaweedfs", TLS: b.op == "pg" || b.op == "pgo", Cert: b.op == "pg" || b.op == "pgo"})
	}
	if b.opt.Monitor {
		specs = append(specs, composeNodeSpec{Kind: "pmm"})
	}
	if b.opt.Vault {
		specs = append(specs, composeNodeSpec{Kind: "openbao"})
	}
	doc, pos, _, _, err := buildCompose(composeSpec{Name: name, Nodes: specs})
	if err != nil {
		out.Why = "DBCanvas could not lay out the stack: " + err.Error()
		return out
	}
	copyOf := c.opsCopyOrigin(cl)
	for i := range doc.Frames {
		f := &doc.Frames[i]
		if f.Type != "k3d" {
			continue
		}
		f.K3DOperator, f.K3DOperatorVer, f.K3DK3SVersion, f.K3DNamespace = b.op, now, kube, ns
		f.K3DCPUs, f.K3DMemoryGB = b.opt.CPUs, b.opt.MemoryGB
		f.K3DCopyOf = copyOf
		f.K3DDebug, f.K3DDebugNoPublish = b.opt.Delve, true
		b.frame(f)
		for _, n := range doc.Nodes {
			switch n.Type {
			case "openbao":
				f.OpenBaoNodeID = n.ID
			case "seaweedfs":
				f.SeaweedFSNodeID = n.ID
			case "pmm":
				f.PMMNodeID = n.ID
			}
		}
		if b.opt.Vault {
			f.K3DVaultEncryption, f.K3DPGTDE = b.op != "pg", b.op == "pg"
		}
		f.K3DCRSpec, _ = json.Marshal(b.spec)
		if b.opt.PerfSim {
			id := "perfsim-01"
			doc.Nodes = append(doc.Nodes, designNode{ID: id, Type: "perfsim", Label: id})
			x, y := 0.0, 0.0
			for _, p := range pos {
				x, y = max(x, p[0]), max(y, p[1])
			}
			pos[id] = [2]float64{x + 420, 66}
			doc.Edges = append(doc.Edges, designEdge{ID: "e-" + f.ID + "-" + id, From: edgeEnd{Node: f.ID, Port: "right"}, To: edgeEnd{Node: id, Port: "left"}, Type: "directional"})
		}
	}
	design, err := designJSON(doc, pos)
	if err != nil {
		out.Why = "DBCanvas could not write the stack: " + err.Error()
		return out
	}
	labels := map[string]string{}
	if c.Dump != nil {
		labels[opsCopyLabel] = fmt.Sprintf("dump-%d", c.Dump.ID)
	}
	file, err := encodeStackFile(Stack{Name: name, TTL: "8h", Labels: labels, Design: design})
	if err != nil {
		out.Why = "DBCanvas could not write the stack: " + err.Error()
		return out
	}
	for _, ch := range b.changes {
		out.Changes = append(out.Changes, *ch)
	}
	out.OK, out.Name, out.Options = true, name, b.opt
	out.Says = b.says(now, kube)
	out.File = opsCopyHead(out, copyOf) + string(file)
	return out
}

// opsCopyOrigin names the captured cluster in one line, for the frame and the file.
func (c *opsCase) opsCopyOrigin(cl *opsCluster) string {
	s := cl.Label
	if c.Dump != nil {
		s += fmt.Sprintf(" in capture %d", c.Dump.ID)
	}
	if !c.At.IsZero() {
		s += " of " + c.At.UTC().Format("2006-01-02 15:04") + " UTC"
	}
	return s
}

// opsCopyName is a name k3dCRName leaves as it is.
func opsCopyName(s string) string {
	s = strings.Trim(opsNameRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 22 {
		s = strings.Trim(s[:22], "-")
	}
	if s == "" {
		s = "cluster1"
	}
	return s
}

// frame fills the frame's own options with what the custom resource says, so that the node panels and
// the checks before a deploy read the same cluster.
func (b *opsCopier) frame(f *designFrame) {
	exp := func(paths ...string) string {
		for _, p := range paths {
			if s := strings.ToLower(opsText1(opsAt(b.spec, p))); k3dExposeTypes[s] != "" {
				return s
			}
		}
		return "clusterip"
	}
	switch b.op {
	case "pxc":
		f.K3DProxy = "haproxy"
		if opsCpOn(b.spec, "proxysql.enabled") {
			f.K3DProxy = "proxysql"
		}
		f.K3DExposePXC, f.K3DExposeHAProxy, f.K3DExposeProxySQL = exp("pxc.expose.type"), exp("haproxy.exposePrimary.type", "haproxy.serviceType"), exp("proxysql.expose.type", "proxysql.serviceType")
		if bk, ok := opsAt(b.spec, "backup.pitr").(map[string]any); ok && b.opt.Backup && opsCpOn(bk, "enabled") {
			f.K3DPITR, f.K3DPITRSeconds = true, opsCpInt(bk["timeBetweenUploads"], 0)
		}
	case "ps":
		f.K3DClusterType, f.K3DProxy = psClusterType(opsText1(opsAt(b.spec, "mysql.clusterType"))), "haproxy"
		if opsCpOn(b.spec, "proxy.router.enabled") {
			f.K3DProxy = "router"
		}
		f.K3DExposeMySQL, f.K3DExposeHAProxy, f.K3DExposeRouter = exp("mysql.exposePrimary.type", "mysql.expose.type"), exp("proxy.haproxy.expose.type"), exp("proxy.router.expose.type")
	case "psmdb":
		f.K3DSharding = opsCpOn(b.spec, "sharding.enabled")
		f.K3DExposeReplset, f.K3DExposeMongos = exp("replsets[0].expose.type", "replsets[0].expose.exposeType"), exp("sharding.mongos.expose.type", "sharding.mongos.expose.exposeType")
	case "pg":
		f.K3DExposePG, f.K3DExposePGBouncer = exp("expose.type"), exp("proxy.pgBouncer.expose.type")
	case "pgo":
		f.K3DExposePG, f.K3DExposePGBouncer = exp("service.type"), exp("proxy.pgBouncer.service.type")
		f.K3DPGOVersion = opsText1(b.spec["postgresVersion"])
		n := 0
		for _, i := range opsList(b.spec["instances"]) {
			n += opsCpInt(i["replicas"], 1)
		}
		f.K3DPGOInstances, f.K3DPGOStorageGB = min(max(1, n), 5), b.volumeGB()
	case "cnpg":
		f.K3DCNPGInstances, f.K3DCNPGStorageGB = min(max(1, opsCpInt(b.spec["instances"], 3)), 5), b.volumeGB()
		if _, tag := splitImage(opsText1(b.spec["imageName"])); tag != "" {
			f.K3DCNPGVersion, _, _ = strings.Cut(strings.SplitN(tag, "-", 2)[0], ".")
		}
		for _, p := range b.c.Kind("Pooler") {
			if p.Metadata.Namespace == b.o.Metadata.Namespace && p.Str("spec.cluster.name") == b.o.Metadata.Name {
				f.K3DCNPGPooler, f.K3DCNPGPoolerInstances, f.K3DCNPGPoolerMode = true, min(max(1, opsCpInt(p.Get("spec.instances"), 1)), 5), p.Str("spec.pgbouncer.poolMode")
			}
		}
	case "everest":
		if k := map[string]string{"pxc": "pxc", "psmdb": "psmdb", "postgresql": "pg"}[opsText1(opsAt(b.spec, "engine.type"))]; k != "" {
			f.K3DEverestOperators = []string{k}
		}
	}
	// cert-manager changes who makes the certificates, so the copy has it when the capture had.
	if b.op != "everest" && b.op != "cnpg" && b.op != "pgo" {
		for _, d := range b.c.Kind("Deployment") {
			if d.Metadata.Name != "cert-manager" {
				continue
			}
			f.K3DCertManager = true
			_, tag := splitImage(d.Str("spec.template.spec.containers[0].image"))
			list := loadChartCatalog()[certManagerChart].Versions
			f.K3DCertManagerVer, _ = opsNearest(list, tag)
			b.note("certmanager", "added", "cert-manager", tag, firstNonEmpty(f.K3DCertManagerVer, "DBCanvas's newest"), "It was on the captured cluster, and the operator makes its certificates through it.")
		}
	}
}

func (b *opsCopier) says(ver, kube string) string {
	var parts []string
	for _, s := range b.sets() {
		if s.data {
			parts = append(parts, fmt.Sprintf("%d %s", s.pods, map[bool]string{true: "member", false: "members"}[s.pods == 1]))
			break
		}
	}
	db := ""
	for _, p := range []string{"pxc.image", "mysql.image", "image", "imageName"} {
		if s := opsText1(opsAt(b.spec, p)); s != "" && db == "" {
			_, db = splitImage(s)
		}
	}
	s := "A K3D cluster with " + k3dOperatorLabel(b.op) + " " + ver
	if db != "" && !strings.HasPrefix(db, "sha256:") {
		s += ", database image " + db
	}
	s += " and the captured custom resource"
	if len(parts) > 0 {
		s += " (" + parts[0] + ")"
	}
	return s + ", on Kubernetes " + kube + ", " + opsCpNodes(b.opt.Nodes) + ", " + fmt.Sprintf("%d CPUs and %d GiB of memory.", b.opt.CPUs, b.opt.MemoryGB) + " Secrets are generated, not copied."
}

// opsCopyHead is the note at the top of the file.
func opsCopyHead(p *opsCopy, copyOf string) string {
	var w strings.Builder
	line := func(s string) { w.WriteString("# " + strings.ReplaceAll(s, "\n", " ") + "\n") }
	line("A copy of " + copyOf + ", written by Operator Summary.")
	line("It is not the captured cluster: storage, node sizes, network and data differ.")
	line("Deploy it with: dbcanvas up -f FILE")
	w.WriteString("#\n")
	line("What was changed, and why:")
	for _, ch := range p.Changes {
		s := "- " + ch.What
		switch {
		case ch.Was != "" && ch.Now != "":
			s += ": " + ch.Was + " -> " + ch.Now
		case ch.Now != "":
			s += ": " + ch.Now
		case ch.Was != "":
			s += ": " + ch.Was
		}
		if ch.Kind == "removed" {
			s += " (removed)"
		} else if ch.Kind == "kept" {
			s += " (kept)"
		}
		line(s + ". " + ch.Why)
		if n := len(ch.Paths); n > 0 {
			l := ch.Paths
			if n > 6 {
				l = append(append([]string{}, l[:6]...), fmt.Sprintf("and %d more", n-6))
			}
			line("  spec: " + strings.Join(l, ", "))
		}
	}
	w.WriteString("\n")
	return w.String()
}

// ---------------------------------------------------------------- serving

func (a *App) opsMachine(ctx context.Context) opsMachine {
	if a == nil || a.docker == nil {
		return opsMachine{}
	}
	cpus, mem := a.engCtx(ctx).HostResources(ctx)
	return opsMachine{CPUs: cpus, MemGB: int(mem >> 30)}
}

// opsFreeName is a stack name nobody has.
func (a *App) opsFreeName(name string) string {
	for i := 1; ; i++ {
		s := name
		if i > 1 {
			s = fmt.Sprintf("%s-%d", name, i)
		}
		if a.store.StackIDByName(s) == 0 {
			return s
		}
	}
}

func opsCopyQuery(q url.Values) *opsCopyOptions {
	if q.Get("options") != "1" { // the first look: the cluster's own defaults
		return nil
	}
	n := func(k string) int { v, _ := strconv.Atoi(q.Get(k)); return max(0, v) }
	on := func(k string) bool { return q.Get(k) == "1" || q.Get(k) == "true" }
	return &opsCopyOptions{Name: strings.TrimSpace(q.Get("name")), Nodes: n("nodes"), CPUs: n("cpus"), MemoryGB: n("memoryGb"), StorageGB: n("storageGb"),
		Backup: on("backup"), Monitor: on("monitor"), PerfSim: on("perfsim"), Delve: on("delve"), Vault: on("vault")}
}

func (a *App) handleOpsCopy(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	opt := opsCopyQuery(r.URL.Query())
	pick, m := c.opsPick(r), a.opsMachine(r.Context())
	if opt == nil { // what the problem needs to be made to happen comes with it
		if p := a.opsProblemByID(c, r.URL.Query().Get("problem")); p != nil {
			if pick == "all" && c.Cluster(p.Cluster) != nil {
				pick = p.Cluster
			}
			if first := opsCopyOf(c, pick, nil, m); first.OK {
				o := first.Options
				switch opsMakeOf(p) {
				case "oom":
					o.PerfSim = first.Can.PerfSim == ""
				case "backup-fail":
					o.Backup = first.Can.Backup == ""
				case "node-lost":
					o.Nodes = max(2, o.Nodes)
				}
				o.CPUs, o.MemoryGB = 0, 0
				opt = &o
			}
		}
	}
	if opt != nil && opt.Name != "" {
		opt.Name = a.opsFreeName(opt.Name)
	}
	p := opsCopyOf(c, pick, opt, m)
	if p.OK && (opt == nil || opt.Name == "") {
		if free := a.opsFreeName(p.Name); free != p.Name {
			o := p.Options
			o.Name = free
			p = opsCopyOf(c, pick, &o, m)
		}
	}
	if p.OK {
		if sf, err := parseStackFile([]byte(p.File)); err != nil {
			p.Issues = append(p.Issues, issue{Level: "error", Message: err.Error()})
		} else if plan, _, err := a.planStackFile(r.Context(), sf); err != nil {
			p.Issues = append(p.Issues, issue{Level: "error", Message: err.Error()})
		} else {
			p.Issues = plan.Issues
		}
		p.Copies = a.opsCopiesOf(c, p.Cluster)
	}
	writeJSON(w, http.StatusOK, p)
}

// opsIsCopyFile says whether a stack file builds a copy: a K3D frame that says of what.
func opsIsCopyFile(sf stackFile) bool {
	var doc designDoc
	if json.Unmarshal(sf.Design, &doc) != nil {
		return false
	}
	for _, f := range doc.Frames {
		if f.Type == "k3d" && strings.TrimSpace(f.K3DCopyOf) != "" {
			return true
		}
	}
	return false
}

// handleOpsCopyMake creates the stack from the file that was shown, as it may have been edited since,
// and deploys it only when asked.
func (a *App) handleOpsCopyMake(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var body struct {
		File   string `json:"file"`
		Deploy bool   `json:"deploy"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	sf, err := parseStackFile([]byte(body.File))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "The stack file cannot be read: "+err.Error())
		return
	}
	if !opsIsCopyFile(sf) {
		writeErr(w, http.StatusBadRequest, "This stack file is not a copy of a captured cluster: its K3D cluster has no k3dCopyOf. Apply it with dbcanvas up -f instead.")
		return
	}
	if a.store.StackIDByName(sf.Name) != 0 {
		writeErr(w, http.StatusConflict, "There is a stack called "+sf.Name+" already. Change the name in the file, or open that one.")
		return
	}
	if code, why := a.tokenMayApply(r, &sf); why != "" {
		writeErr(w, code, why)
		return
	}
	plan, _, err := a.planStackFile(r.Context(), sf)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Deploy && !plan.OK {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "The copy cannot be deployed yet: " + opsCpFirstError(plan.Issues), "issues": plan.Issues})
		return
	}
	if plan, err = a.applyStackFile(r.Context(), sf); err != nil {
		if errors.Is(err, ErrStackNameTaken) {
			writeErr(w, http.StatusConflict, "There is a stack called "+sf.Name+" already. Change the name in the file, or open that one.")
			return
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	a.recordStackCreator(r, plan.StackID)
	out := map[string]any{"stackId": plan.StackID, "name": sf.Name, "deployed": false, "issues": plan.Issues}
	if body.Deploy {
		dreq := r.Clone(r.Context())
		dreq.Body = http.NoBody
		dreq.SetPathValue("id", fmt.Sprint(plan.StackID))
		if code, b := lsCall(a.handleDeployStack, dreq); code >= 300 {
			out["problem"] = "The stack is made, but its deployment did not start: " + lsAPIError(b)
		} else {
			out["deployed"] = true
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func opsCpFirstError(l []issue) string {
	for _, i := range l {
		if i.Level == "error" {
			return i.Message
		}
	}
	return "see the messages"
}

func init() {
	opsRoutes = append(opsRoutes,
		apiRoute{Method: "GET", Path: "/api/opsummary/copy", Group: gOpSum, Handler: m((*App).handleOpsCopy),
			Summary: "A stack file that builds a copy of a captured cluster, with every change made and why: ?src=, ?cluster=, ?problem= for what that problem needs. With ?options=1: name, nodes (1 to 3), cpus, memoryGb, storageGb, backup, monitor, perfsim, delve, vault."},
		apiRoute{Method: "POST", Path: "/api/opsummary/copy", Group: gOpSum, Handler: m((*App).handleOpsCopyMake),
			Summary: "Create the stack of a copy from its stack file: {\"file\", \"deploy\"}. It is deployed only with deploy true."})
}
