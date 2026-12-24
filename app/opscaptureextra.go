package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// opscaptureextra.go: what the collector leaves out, read from the API server of a cluster DBCanvas
// runs (the layout is in opsextra.go). It never fails a capture: what cannot be read is a warning in
// capture.json.
//
// All of it is GETs, but one: `df` runs in each database pod, because how full a volume is stands nowhere
// in Kubernetes. It is beside the layout of opsextra.go:
//
//	dbcanvas-extra/<ns>/<pod>/df.txt   df -kP of the directories where the pod's claims are mounted, the
//	                                   first claim's last. A volume of K3D's local-path is a directory of
//	                                   the node, so its numbers are the node's disk

// Its bounds. Variables for the tests.
var (
	opsExtraTime     = 90 * time.Second // all of it
	opsExtraLogs     = 200              // containers
	opsExtraLogLines = 5000             // of one log
	opsExtraLogBytes = 2 << 20          // of one log, as kept
	opsExtraLogRead  = 64 << 20         // of one log, as read
	opsExtraAllLogs  = 32 << 20
	opsExtraDisks    = 60    // pods
	opsExtraObjsMax  = 20000 // of one kind of file
	opsExtraFields   = 300   // of one manager
)

const opsStepDisks = "disks" // the step of df.txt

const opsPartial = "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1, application/json"

// opsNoFields are kinds that nobody edits by hand: who made them is enough.
var opsNoFields = map[string]bool{"Pod": true, "ReplicaSet": true, "Job": true, "EndpointSlice": true, "PersistentVolume": true, "Node": true}

// opsReadExtra reads the supplement. info gets the steps, the facts of the logs and the warnings.
// kubectl runs one on the cluster, for df; nil goes without.
func opsReadExtra(ctx context.Context, connect func(context.Context) (*k8sAPI, error), kubectl func(context.Context, ...string) (string, error), info *opsCaptureInfo, scrub func(string) string) map[string][]byte {
	ctx, cancel := context.WithTimeout(ctx, opsExtraTime)
	defer cancel()
	files := map[string][]byte{}
	api, err := connect(ctx)
	if err != nil {
		info.Warnings = append(info.Warnings, "Previous logs, Services, field managers and the names in Secrets were not read: "+opsOneLine(scrub(k8sPlainErr(err)))+".")
		return files
	}
	defer api.close()
	x := &opsExtraRead{ctx: ctx, api: api, kubectl: kubectl, info: info, files: files}
	type step struct {
		name, what string
		do         func() (n int, say string, err error)
	}
	steps := []step{
		{opsStepVersions, "The versions", x.versions},
		{opsStepPrevious, "The logs of containers before their restart", x.previous},
		{opsStepServices, "The Services", x.services},
		{opsStepObjects, "Field managers and creation times", x.objects},
		{opsStepSecrets, "The names in Secrets", x.secrets},
	}
	if kubectl != nil {
		steps = append(steps, step{opsStepDisks, "How full the volumes are", x.disks})
	}
	for _, s := range steps {
		t0 := time.Now()
		n, say, err := opsGuard(s.do)
		st := opsExtraStep{Name: s.name, State: "done", N: n, Say: say}
		if err != nil {
			st.State, st.Say = "failed", opsOneLine(scrub(k8sPlainErr(err)))
			if ctx.Err() != nil {
				st.Say = fmt.Sprintf("the %d seconds for all of it were over", int(opsExtraTime.Seconds()))
			}
			if n > 0 {
				st.State = "partly"
			}
			info.Warnings = append(info.Warnings, "Could not all be read: "+strings.ToLower(s.what[:1])+s.what[1:]+". "+k8sUpper(st.Say)+".")
		} else if say != "" {
			st.State = "partly"
			info.Warnings = append(info.Warnings, "Not all in the capture: "+strings.ToLower(s.what[:1])+s.what[1:]+". "+k8sUpper(say)+".")
		}
		st.MS = time.Since(t0).Milliseconds()
		info.Steps = append(info.Steps, st)
	}
	return files
}

// opsGuard turns a panic into an error: an object this code did not expect must not cost the capture.
func opsGuard(do func() (int, string, error)) (n int, say string, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("DBCanvas failed on an answer: %v", p)
		}
	}()
	return do()
}

func opsOneLine(s string) string { return strings.TrimRight(strings.Join(strings.Fields(s), " "), ".") }

type opsExtraRead struct {
	ctx     context.Context
	api     *k8sAPI
	kubectl func(context.Context, ...string) (string, error)
	info    *opsCaptureInfo
	files   map[string][]byte
}

func (x *opsExtraRead) wants(ns string) bool {
	return ns == "" || len(x.info.Options.Namespaces) == 0 || slices.Contains(x.info.Options.Namespaces, ns)
}

// list reads every item of a resource, a page at a time.
func (x *opsExtraRead) list(r k8sResource, accept string, each func(json.RawMessage) bool) error {
	next := ""
	for {
		b, err := x.api.read(x.ctx, r.path()+"?limit=500"+next, accept)
		if err != nil {
			return err
		}
		var l struct {
			Metadata struct {
				Continue string `json:"continue"`
			} `json:"metadata"`
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(b, &l); err != nil {
			return fmt.Errorf("the API server's list of %s cannot be read", r.Plural)
		}
		clear(b) // the items are copies; a page of Secrets does not stay in memory
		for _, it := range l.Items {
			if !each(it) {
				return nil
			}
		}
		if l.Metadata.Continue == "" {
			return nil
		}
		next = "&continue=" + url.QueryEscape(l.Metadata.Continue)
	}
}

const opsAnyJSON = "application/json"

func (x *opsExtraRead) versions() (int, string, error) {
	v := opsExtraVersions{DBCanvas: appVersion}
	b, err := x.api.get(x.ctx, "/version")
	if err != nil {
		return 0, "", err
	}
	var s struct{ GitVersion, Platform string }
	json.Unmarshal(b, &s)
	v.Kubernetes, v.Platform = s.GitVersion, s.Platform
	x.files[opsExtraDir+"versions.json"] = opsExtraJSON(v)
	return 1, "", nil
}

// ---------------------------------------------------------------- logs

type opsExtraPod struct {
	Metadata struct{ Name, Namespace string }
	Spec     struct {
		Volumes []struct {
			Name                  string
			PersistentVolumeClaim *struct{ ClaimName string }
		}
		Containers []struct {
			Name         string
			VolumeMounts []struct{ Name, MountPath string }
		}
	}
	Status struct {
		Phase                                                                string
		ContainerStatuses, InitContainerStatuses, EphemeralContainerStatuses []struct {
			Name         string
			RestartCount int
			LastState    struct {
				Terminated *struct {
					Reason     string
					ExitCode   int
					FinishedAt string
				}
			}
		}
	}
}

func (x *opsExtraRead) previous() (int, string, error) {
	var logs []opsExtraLog
	err := x.list(k8sResource{"", "v1", "pods", "Pod"}, opsAnyJSON, func(raw json.RawMessage) bool {
		var p opsExtraPod
		if json.Unmarshal(raw, &p) != nil || !x.wants(p.Metadata.Namespace) {
			return true
		}
		for _, c := range slices.Concat(p.Status.InitContainerStatuses, p.Status.ContainerStatuses, p.Status.EphemeralContainerStatuses) {
			if c.RestartCount == 0 && c.LastState.Terminated == nil {
				continue
			}
			l := opsExtraLog{NS: p.Metadata.Namespace, Pod: p.Metadata.Name, Container: c.Name, Restarts: c.RestartCount}
			if t := c.LastState.Terminated; t != nil {
				l.Reason, l.ExitCode, l.FinishedAt = t.Reason, t.ExitCode, t.FinishedAt
			}
			logs = append(logs, l)
		}
		return true
	})
	if err != nil {
		return 0, "", err
	}
	sort.SliceStable(logs, func(i, j int) bool {
		if a, b := isSystemNamespace(logs[i].NS), isSystemNamespace(logs[j].NS); a != b {
			return b
		}
		return logs[i].Restarts > logs[j].Restarts
	})
	say := ""
	if len(logs) > opsExtraLogs {
		say = fmt.Sprintf("%d containers restarted, and the logs of the %d with the most restarts were read", len(logs), opsExtraLogs)
		logs = logs[:opsExtraLogs]
	}
	lines := opsExtraLogLines
	if n := x.info.Options.LogLines; n > 0 && n < lines {
		lines = n
	}
	text := make([][]byte, len(logs))
	slots := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i := range logs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			var err error
			if text[i], logs[i].Cut, err = x.oldLog(logs[i], lines); err != nil {
				logs[i].Error = opsOldLogErr(err)
			}
		}()
	}
	wg.Wait()
	n, total := 0, 0
	for i := range logs {
		l := &logs[i]
		if l.Error == "" && total+len(text[i]) > opsExtraAllLogs {
			l.Error = fmt.Sprintf("left out: the previous logs together are over %s", humanBytes(float64(opsExtraAllLogs)))
			say = l.Error
		}
		if l.Error != "" {
			l.Cut = false
			continue
		}
		total += len(text[i])
		l.File = opsExtraDir + "previous/" + l.NS + "/" + l.Pod + "/" + l.Container + ".log"
		l.Lines = strings.Count(string(text[i]), "\n")
		if k := len(text[i]); k > 0 && text[i][k-1] != '\n' {
			l.Lines++
		}
		x.files[l.File] = text[i]
		n++
	}
	x.info.Previous = append(x.info.Previous, logs...)
	return n, say, x.ctx.Err()
}

func (x *opsExtraRead) oldLog(l opsExtraLog, lines int) ([]byte, bool, error) {
	q := url.Values{"container": {l.Container}, "previous": {"true"}, "tailLines": {fmt.Sprint(lines + 1)}}
	ctx, cancel := context.WithTimeout(x.ctx, 30*time.Second)
	defer cancel()
	body, err := x.api.stream(ctx, "/api/v1/namespaces/"+url.PathEscape(l.NS)+"/pods/"+url.PathEscape(l.Pod)+"/log?"+q.Encode())
	if err != nil {
		return nil, false, err
	}
	defer body.Close()
	b, cut, err := opsTail(bufio.NewReaderSize(io.LimitReader(body, int64(opsExtraLogRead)), 64<<10), lines, opsExtraLogBytes)
	if err != nil {
		return nil, false, err
	}
	return []byte(k8sMaskLog(string(b))), cut, nil
}

// opsOldLogErr says why there is no previous log. That a node has thrown it away is common.
func opsOldLogErr(err error) string {
	switch s := err.Error(); {
	case strings.Contains(s, "previous terminated container"), strings.Contains(s, "unable to retrieve container logs"):
		return "the node does not keep it any more"
	case k8sAPICode(err) == 404:
		return "the pod is gone"
	default:
		return opsOneLine(k8sMaskText(lastLines(k8sPlainErr(err), 200)))
	}
}

// ---------------------------------------------------------------- volumes

// opsDiskAsk is the df of a pod: the container that mounts the most of its claims, and where.
func opsDiskAsk(p *opsExtraPod) (container string, paths []string) {
	for _, c := range p.Spec.Containers {
		var at []string
		for _, v := range p.Spec.Volumes {
			if v.PersistentVolumeClaim == nil {
				continue
			}
			for _, m := range c.VolumeMounts {
				if m.Name == v.Name && strings.HasPrefix(m.MountPath, "/") {
					at = append([]string{m.MountPath}, at...)
					break
				}
			}
		}
		if len(at) > len(paths) {
			container, paths = c.Name, at
		}
	}
	return container, paths
}

func (x *opsExtraRead) disks() (int, string, error) {
	type ask struct {
		ns, pod, container string
		paths              []string
		out                string
		err                error
	}
	var asks []*ask
	err := x.list(k8sResource{"", "v1", "pods", "Pod"}, opsAnyJSON, func(raw json.RawMessage) bool {
		var p opsExtraPod
		if json.Unmarshal(raw, &p) != nil || !x.wants(p.Metadata.Namespace) || p.Status.Phase != "Running" || isSystemNamespace(p.Metadata.Namespace) {
			return true
		}
		if c, paths := opsDiskAsk(&p); c != "" {
			asks = append(asks, &ask{ns: p.Metadata.Namespace, pod: p.Metadata.Name, container: c, paths: paths})
		}
		return true
	})
	if err != nil {
		return 0, "", err
	}
	say := ""
	if len(asks) > opsExtraDisks {
		say = fmt.Sprintf("%d pods have volumes, and %d were asked", len(asks), opsExtraDisks)
		asks = asks[:opsExtraDisks]
	}
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, a := range asks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			ctx, cancel := context.WithTimeout(x.ctx, 10*time.Second)
			defer cancel()
			a.out, a.err = x.kubectl(ctx, append([]string{"exec", "-n", a.ns, a.pod, "-c", a.container, "--request-timeout=8s", "--", "df", "-kP"}, a.paths...)...)
		}()
	}
	wg.Wait()
	n, silent := 0, []string{}
	for _, a := range asks {
		if a.err != nil || !strings.Contains(a.out, "%") {
			silent = append(silent, a.pod)
			continue
		}
		x.files[opsExtraDir+a.ns+"/"+a.pod+"/df.txt"] = []byte(k8sMaskLog(a.out))
		n++
	}
	if len(silent) > 0 && say == "" {
		say = "df did not answer in " + k8sSomeOf(silent, 4)
	}
	return n, say, x.ctx.Err()
}

// ---------------------------------------------------------------- objects

// whole writes the objects of a kind as they are, masked and without their managers.
func (x *opsExtraRead) whole(r k8sResource, file string) (n int, say string, err error) {
	items := []json.RawMessage{}
	err = x.list(r, opsAnyJSON, func(raw json.RawMessage) bool {
		it, err := k8sKeepItem(raw, r.apiVersion(), r.Kind)
		if err != nil || !x.wants(it.Metadata.Namespace) {
			return true
		}
		if len(items) >= opsExtraObjsMax {
			say = fmt.Sprintf("there are more than %d %s", opsExtraObjsMax, r.Plural)
			return false
		}
		var doc map[string]any
		dec := json.NewDecoder(strings.NewReader(string(it.Raw)))
		dec.UseNumber()
		if dec.Decode(&doc) != nil {
			return true
		}
		if m, ok := doc["metadata"].(map[string]any); ok {
			delete(m, "managedFields")
		}
		items = append(items, mustJSON(doc))
		return true
	})
	if err != nil {
		return 0, "", err
	}
	x.files[opsExtraDir+file] = opsExtraJSON(map[string]any{"items": items})
	return len(items), say, nil
}

func (x *opsExtraRead) services() (int, string, error) {
	n, say, err := x.whole(k8sResource{"", "v1", "services", "Service"}, "services.json")
	if err != nil {
		return 0, "", err
	}
	m, say2, err := x.whole(k8sResource{"discovery.k8s.io", "v1", "endpointslices", "EndpointSlice"}, "endpointslices.json")
	return n + m, orDefault(say, say2), err
}

func (x *opsExtraRead) objects() (int, string, error) {
	kinds := []k8sResource{}
	for _, r := range k8sWatched {
		if r.Kind != "Event" && r.Kind != "Lease" {
			kinds = append(kinds, r)
		}
	}
	custom, _, err := x.api.discover(x.ctx)
	if err != nil {
		return 0, "", err
	}
	items, refused, full := []opsExtraObj{}, []string{}, false
	for _, r := range append(custom, kinds...) {
		err := x.list(r, opsPartial, func(raw json.RawMessage) bool {
			o, ok := opsExtraObjOf(raw, r)
			if !ok || !x.wants(o.NS) {
				return true
			}
			if full = len(items) >= opsExtraObjsMax; full {
				return false
			}
			items = append(items, o)
			return true
		})
		if err != nil {
			if k8sAPICode(err) == 404 {
				continue // this cluster does not serve it
			}
			if x.ctx.Err() != nil {
				return len(items), "", err
			}
			refused = append(refused, r.Plural)
		}
		if full {
			break
		}
	}
	x.files[opsExtraDir+"objects.json"] = opsExtraJSON(map[string]any{"items": items})
	switch {
	case full:
		return len(items), fmt.Sprintf("there are more than %d objects", opsExtraObjsMax), nil
	case len(refused) > 0:
		return len(items), "the API server did not give " + k8sSomeOf(refused, 4), nil
	}
	return len(items), "", nil
}

func opsExtraObjOf(raw json.RawMessage, r k8sResource) (o opsExtraObj, ok bool) {
	var doc struct {
		Metadata struct {
			Name, Namespace, UID, CreationTimestamp, DeletionTimestamp string
			Generation                                                 int64
			ManagedFields                                              []whyManaged
		}
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Metadata.Name == "" {
		return o, false
	}
	m := &doc.Metadata
	o = opsExtraObj{APIVersion: r.apiVersion(), Kind: r.Kind, NS: m.Namespace, Name: m.Name, UID: m.UID, Created: m.CreationTimestamp, Deleting: m.DeletionTimestamp, Generation: m.Generation}
	for _, f := range m.ManagedFields {
		w := opsExtraManager{Manager: f.Manager, Operation: f.Operation, Subresource: f.Subresource, Time: f.Time}
		if f.Subresource == "" && !opsNoFields[r.Kind] {
			w.Fields = opsFieldPaths(f.FieldsV1)
			if n := len(w.Fields); n > opsExtraFields {
				w.Fields, w.More = w.Fields[:opsExtraFields], n-opsExtraFields
			}
		}
		o.Managers = append(o.Managers, w)
	}
	return o, true
}

// ---------------------------------------------------------------- Secrets

// opsHidden reads a Secret's value and keeps only whether there is one.
type opsHidden struct{ empty bool }

func (h *opsHidden) UnmarshalJSON(b []byte) error {
	h.empty = len(b) <= 2 || string(b) == "null"
	return nil
}

func (x *opsExtraRead) secrets() (n int, say string, err error) {
	items := []opsExtraSecret{}
	err = x.list(k8sResource{"", "v1", "secrets", "Secret"}, opsAnyJSON, func(raw json.RawMessage) bool {
		defer clear(raw)
		var s struct {
			Metadata struct{ Name, Namespace, CreationTimestamp string }
			Type     string
			Data     map[string]opsHidden
		}
		if json.Unmarshal(raw, &s) != nil || s.Metadata.Name == "" || !x.wants(s.Metadata.Namespace) {
			return true
		}
		if len(items) >= opsExtraObjsMax {
			say = fmt.Sprintf("there are more than %d Secrets", opsExtraObjsMax)
			return false
		}
		o := opsExtraSecret{NS: s.Metadata.Namespace, Name: s.Metadata.Name, Type: s.Type, Created: s.Metadata.CreationTimestamp, Keys: []string{}}
		for k, v := range s.Data {
			o.Keys = append(o.Keys, k)
			if v.empty {
				o.Empty = append(o.Empty, k)
			}
		}
		sort.Strings(o.Keys)
		sort.Strings(o.Empty)
		items = append(items, o)
		return true
	})
	if err != nil {
		return 0, "", err
	}
	x.files[opsExtraDir+"secrets.json"] = opsExtraJSON(map[string]any{"items": items})
	return len(items), say, nil
}
