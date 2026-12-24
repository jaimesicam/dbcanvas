package main

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
)

// opsextra.go: what DBCanvas writes beside the collector's own files, and how it is read back.
//
// Every capture taken by DBCanvas has dbcanvas-extra/capture.json. A capture of a cluster DBCanvas
// runs has the rest too. Everything is JSON, never YAML: a *.yaml below the archive's root is an
// object of the cluster to every reader, and Services would be there twice (percona-toolkit 3.7
// writes them itself, in <ns>/services.yaml). The JSON is indented, one field per line, so a line can
// be cited. A log is as the container wrote it, with passwords masked line by line.
//
//	dbcanvas-extra/capture.json                         opsCaptureInfo: how the capture was taken, with
//	                                                    which options, what was cut, what went wrong, and
//	                                                    for each step of the supplement whether it was read
//	dbcanvas-extra/previous/<ns>/<pod>/<container>.log  the container before the last restart (--previous);
//	                                                    the last lines only. Its facts: Previous in capture.json
//	dbcanvas-extra/services.json                        {"items": [Service, whole]}
//	dbcanvas-extra/endpointslices.json                  {"items": [EndpointSlice, whole]}
//	dbcanvas-extra/objects.json                         {"items": [opsExtraObj]}: uid, creation time and field
//	                                                    managers. percona-toolkit 3.7 strips all three from
//	                                                    every object it writes
//	dbcanvas-extra/secrets.json                         {"items": [opsExtraSecret]}: names and key names. Values
//	                                                    are never written
//	dbcanvas-extra/versions.json                        opsExtraVersions
//
// A file that is missing was not read, or there was nothing: Step(name) says which.

const (
	opsExtraDir    = "dbcanvas-extra/"
	opsExtraFormat = 1
)

// opsCaptureInfo is capture.json.
type opsCaptureInfo struct {
	Format    int               `json:"format"`
	TakenAt   string            `json:"takenAt"`            // RFC 3339: when it began
	EndedAt   string            `json:"endedAt,omitempty"`  // when the collector ended
	Kind      string            `json:"kind"`               // k3d | kubeadm | kubeconfig
	Cluster   string            `json:"cluster"`            // its name here
	Operator  string            `json:"operator,omitempty"` // pxc, psmdb …, when it is known
	Collector string            `json:"collector"`          // "3.7.2"
	Command   string            `json:"command"`            // as it was run, without secrets
	Options   opsCaptureOptions `json:"options"`
	Cut       []string          `json:"cut"`      // what was taken out of the archive afterwards, in words
	Warnings  []string          `json:"warnings"` // what went wrong, in words
	Steps     []opsExtraStep    `json:"steps"`    // of the supplement; empty when there is none
	Previous  []opsExtraLog     `json:"previous"` // the logs under previous/
}

// opsCaptureOptions is what a capture was asked for. The zero value is a whole capture.
type opsCaptureOptions struct {
	Namespaces  []string `json:"namespaces"`            // empty: all
	Resource    string   `json:"resource,omitempty"`    // empty: by the cluster's operator
	NoSummaries bool     `json:"noSummaries,omitempty"` // without pt-mysql-summary, pt-mongodb-summary, pg_gather
	LogLines    int      `json:"logLines,omitempty"`    // the last lines of each container's log; 0: all
	NoExtra     bool     `json:"noExtra,omitempty"`     // without the supplement
}

// The steps of the supplement.
const (
	opsStepPrevious = "previous"
	opsStepServices = "services" // Services and EndpointSlices
	opsStepObjects  = "objects"
	opsStepSecrets  = "secrets"
	opsStepVersions = "versions"
)

type opsExtraStep struct {
	Name  string `json:"name"`
	State string `json:"state"` // done | partly | failed
	N     int    `json:"n"`     // how many were written
	Say   string `json:"say,omitempty"`
	MS    int64  `json:"ms"`
}

// opsExtraLog is one log under previous/, or why there is none.
type opsExtraLog struct {
	NS         string `json:"ns"`
	Pod        string `json:"pod"`
	Container  string `json:"container"`
	Restarts   int    `json:"restarts"`
	Reason     string `json:"reason,omitempty"` // of its last exit: OOMKilled, Error
	ExitCode   int    `json:"exitCode"`
	FinishedAt string `json:"finishedAt,omitempty"`
	File       string `json:"file,omitempty"` // in the archive; empty when it could not be read
	Lines      int    `json:"lines,omitempty"`
	Cut        bool   `json:"cut,omitempty"` // it was longer: these are its last lines
	Error      string `json:"error,omitempty"`
}

// opsExtraObj is what the collector leaves out of an object.
type opsExtraObj struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	NS         string            `json:"ns,omitempty"`
	Name       string            `json:"name"`
	UID        string            `json:"uid,omitempty"`
	Created    string            `json:"created,omitempty"` // RFC 3339
	Deleting   string            `json:"deleting,omitempty"`
	Generation int64             `json:"generation,omitempty"`
	Managers   []opsExtraManager `json:"managers,omitempty"`
}

// opsExtraManager is who wrote which fields, and when last.
type opsExtraManager struct {
	Manager     string   `json:"manager"`   // kubectl-edit, percona-xtradb-cluster-operator, kube-controller-manager
	Operation   string   `json:"operation"` // Apply | Update
	Subresource string   `json:"subresource,omitempty"`
	Time        string   `json:"time,omitempty"`
	Fields      []string `json:"fields,omitempty"` // as opsObj.Get reads them: spec.containers[name=pxc].image. None for the status
	More        int      `json:"more,omitempty"`   // fields left out
}

// opsExtraSecret is a Secret without its values.
type opsExtraSecret struct {
	NS      string   `json:"ns"`
	Name    string   `json:"name"`
	Type    string   `json:"type,omitempty"`
	Created string   `json:"created,omitempty"`
	Keys    []string `json:"keys"`
	Empty   []string `json:"empty,omitempty"` // the keys that hold nothing
}

type opsExtraVersions struct {
	Kubernetes string `json:"kubernetes,omitempty"` // v1.34.1+k3s1
	Platform   string `json:"platform,omitempty"`   // linux/arm64
	Collector  string `json:"collector,omitempty"`
	DBCanvas   string `json:"dbcanvas,omitempty"`
}

// ---------------------------------------------------------------- reading it back

// opsExtra is dbcanvas-extra/ of one capture. All its methods take a nil receiver: a capture from
// somewhere else has none.
type opsExtra struct {
	Info     opsCaptureInfo
	Versions opsExtraVersions
	Objects  []opsExtraObj
	Secrets  []opsExtraSecret
	Services []json.RawMessage
	Slices   []json.RawMessage

	objs    map[string]*opsExtraObj
	secrets map[string]*opsExtraSecret
}

// opsExtraOf reads the supplement of a capture, nil when it has none.
func opsExtraOf(f opFiles) *opsExtra {
	x := &opsExtra{objs: map[string]*opsExtraObj{}, secrets: map[string]*opsExtraSecret{}}
	if json.Unmarshal(f[opsExtraDir+"capture.json"], &x.Info) != nil {
		return nil
	}
	list := func(name string, into any) {
		var l struct {
			Items json.RawMessage `json:"items"`
		}
		if json.Unmarshal(f[opsExtraDir+name], &l) == nil && len(l.Items) > 0 {
			json.Unmarshal(l.Items, into)
		}
	}
	json.Unmarshal(f[opsExtraDir+"versions.json"], &x.Versions)
	list("objects.json", &x.Objects)
	list("secrets.json", &x.Secrets)
	list("services.json", &x.Services)
	list("endpointslices.json", &x.Slices)
	for i := range x.Objects {
		o := &x.Objects[i]
		x.objs[strings.ToLower(o.Kind)+"/"+o.NS+"/"+o.Name] = o
	}
	for i := range x.Secrets {
		x.secrets[x.Secrets[i].NS+"/"+x.Secrets[i].Name] = &x.Secrets[i]
	}
	return x
}

// Obj is an object's uid, creation time and field managers, nil when they were not read.
func (x *opsExtra) Obj(kind, ns, name string) *opsExtraObj {
	if x == nil {
		return nil
	}
	return x.objs[strings.ToLower(kind)+"/"+ns+"/"+name]
}

// Secret is a Secret's key names. nil: it is not there, or Secrets were not read (Read says which).
func (x *opsExtra) Secret(ns, name string) *opsExtraSecret {
	if x == nil {
		return nil
	}
	return x.secrets[ns+"/"+name]
}

// Log is the log of a container before its last restart. With an empty File it could not be read, and
// Error says why.
func (x *opsExtra) Log(ns, pod, container string) *opsExtraLog {
	if x == nil {
		return nil
	}
	for i := range x.Info.Previous {
		if l := &x.Info.Previous[i]; l.NS == ns && l.Pod == pod && l.Container == container {
			return l
		}
	}
	return nil
}

// Step is how a part of the supplement went, nil when it was not tried.
func (x *opsExtra) Step(name string) *opsExtraStep {
	if x == nil {
		return nil
	}
	if i := slices.IndexFunc(x.Info.Steps, func(s opsExtraStep) bool { return s.Name == name }); i >= 0 {
		return &x.Info.Steps[i]
	}
	return nil
}

// Read says whether what is not listed in a part of a namespace is really not there: the step ended
// whole, and the capture was not limited to other namespaces.
func (x *opsExtra) Read(step, ns string) bool {
	s := x.Step(step)
	return s != nil && s.State == "done" && (len(x.Info.Options.Namespaces) == 0 || ns == "" || slices.Contains(x.Info.Options.Namespaces, ns))
}

// opsFieldPaths writes a managedFields entry's fieldsV1 as the paths opsObj.Get reads.
func opsFieldPaths(raw json.RawMessage) []string {
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	var out []string
	var walk func(at string, m map[string]any)
	walk = func(at string, m map[string]any) {
		left := 0
		for k, v := range m {
			if k == "." {
				continue
			}
			left++
			next, p := at, ""
			switch {
			case strings.HasPrefix(k, "f:"):
				if p = k[2:]; next != "" {
					p = "." + p
				}
			case strings.HasPrefix(k, "k:"): // {"name":"pxc"}, {"containerPort":3306,"protocol":"TCP"}
				var by map[string]any
				json.Unmarshal([]byte(k[2:]), &by)
				p = "[" + opsKeyOf(by) + "]"
			case strings.HasPrefix(k, "v:"):
				p = "[=" + strings.Trim(k[2:], `"`) + "]"
			case strings.HasPrefix(k, "i:"):
				p = "[" + k[2:] + "]"
			}
			c, _ := v.(map[string]any)
			walk(next+p, c)
		}
		if left == 0 && at != "" {
			out = append(out, at)
		}
	}
	walk("", doc)
	sort.Strings(out)
	return out
}

// opsKeyOf is a list item's key as Get takes it: one field, the name when there is one.
func opsKeyOf(by map[string]any) string {
	keys := make([]string, 0, len(by))
	for k := range by {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range []string{"name", "type", "uid", "key", "ip"} {
		if _, ok := by[k]; ok {
			return k + "=" + opsText1(by[k])
		}
	}
	if len(keys) == 0 {
		return ""
	}
	return keys[0] + "=" + opsText1(by[keys[0]])
}
