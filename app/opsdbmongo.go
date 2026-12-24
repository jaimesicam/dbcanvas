package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// opsdbmongo.go: MongoDB's own view of itself. Three places speak: the operator's status (what
// rs.status() said when the operator last asked), the mongod log (the member's own changes of state, and
// what the driver saw of every other member) and pt-mongodb-summary. They are of different moments, so
// each state says where it was read, and a state from before a member stopped is not given as its state.

// ---------------------------------------------------------------- the log

// opsMongoRec is a record of a mongod log and the line it is on.
type opsMongoRec struct {
	lsMongoRecord
	File string
	N    int
}

func (r *opsMongoRec) at() int64 { return int64(r.TS * 1000) }

// opsMongoSaid is what one member's log says about replication.
type opsMongoSaid struct {
	Own      *opsMongoRec            // its last change of state
	Topo     map[string]*opsMongoRec // the last topology that had a primary, by replica set
	Won      *opsMongoRec            // the last election it won
	Wins     int
	Build    *opsMongoRec
	Fatal    *opsMongoRec // the last record of severity F, or one that ends the start
	Rollback *opsMongoRec
}

// The log collector wraps each record of mongod's file: {"file":…,"log":"{…}"}; stdout has them bare.
var opsMongoMarks = [][]byte{[]byte(`REPL`), []byte(`ELECTION`), []byte(`ROLLBACK`), []byte(`RSM Topology Change`), []byte(`Build Info`), []byte(`initAndListen`),
	[]byte(`"s":"F"`), []byte(`\"s\":\"F\"`)}

// opsMongoLine reads a line of either form. nil for anything that is no record of mongod.
func opsMongoLine(l []byte) *lsMongoRecord {
	if len(l) < 2 || l[0] != '{' {
		return nil
	}
	if bytes.Contains(l, []byte(`"log":"{`)) {
		var w struct{ Log string }
		if json.Unmarshal(l, &w) != nil {
			return nil
		}
		l = []byte(strings.TrimSpace(w.Log))
	}
	if rs := lsFoldMongo(l); len(rs) == 1 && rs[0].ID != 0 {
		return &rs[0]
	}
	return nil
}

func opsMongoLog(c *opsCase, pod *opsObj) *opsMongoSaid {
	return opsMemo(c, "mongolog/"+pod.Metadata.Namespace+"/"+pod.Metadata.Name, func() *opsMongoSaid {
		s := &opsMongoSaid{Topo: map[string]*opsMongoRec{}}
		newer := func(a **opsMongoRec, r *opsMongoRec) {
			if *a == nil || r.TS >= (*a).TS {
				*a = r
			}
		}
		for _, file := range opsEngPodLogs(c, pod, "logs", "mongod", "mongos") {
			opsEngEachLine(c.Files[file], func(n int, l []byte) {
				if len(l) == 0 || l[0] != '{' {
					return
				}
				if !slices.ContainsFunc(opsMongoMarks, func(m []byte) bool { return bytes.Contains(l, m) }) || bytes.Contains(l, []byte("Slow query")) {
					return
				}
				lr := opsMongoLine(l)
				if lr == nil {
					return
				}
				r := &opsMongoRec{*lr, file, n}
				if r.Level == "F" || r.ID == 20557 || strings.Contains(r.Msg, "initAndListen") {
					newer(&s.Fatal, r)
				}
				if r.Comp == "ROLLBACK" {
					newer(&s.Rollback, r)
				}
				switch r.ID {
				case 21358:
					newer(&s.Own, r)
				case 21450:
					s.Wins++
					newer(&s.Won, r)
				case 23403:
					newer(&s.Build, r)
				case 4333213:
					if t := opsMongoTopoOf(r); t.primary() != "" {
						p := s.Topo[t.Set]
						newer(&p, r)
						s.Topo[t.Set] = p
					}
				}
			})
		}
		return s
	})
}

// opsMongoTopo is what the driver inside mongod knew of a replica set at one moment.
type opsMongoTopo struct {
	Set     string
	Members map[string]opsMongoTopoMember // by short host name
}

type opsMongoTopoMember struct {
	Type string // RSPrimary, RSSecondary, RSOther, Unknown …
	Sec  int64  // the last write it had, seconds
	Inc  int64
}

func (t opsMongoTopo) primary() string {
	for n, m := range t.Members {
		if m.Type == "RSPrimary" && m.Sec > 0 {
			return n
		}
	}
	return ""
}

func opsMongoTopoOf(r *opsMongoRec) opsMongoTopo {
	t := opsMongoTopo{Set: r.str("replicaSet"), Members: map[string]opsMongoTopoMember{}}
	var d struct {
		Servers map[string]struct {
			Type   string `json:"type"`
			OpTime struct {
				TS struct {
					V struct{ T, I int64 } `json:"$timestamp"`
				} `json:"ts"`
			} `json:"opTime"`
		} `json:"servers"`
	}
	if json.Unmarshal(r.Attr["newTopologyDescription"], &d) != nil {
		return t
	}
	for h, s := range d.Servers {
		t.Members[lsMongoShortHost(h)] = opsMongoTopoMember{s.Type, s.OpTime.TS.V.T, s.OpTime.TS.V.I}
	}
	return t
}

// ---------------------------------------------------------------- pt-mongodb-summary

// opsMongoSum is a pt-mongodb-summary report, by the host it is about. The collector reaches each pod
// through a port-forward, and a report has been seen under another pod's folder: the host it names is
// believed, not the folder.
type opsMongoSum struct {
	File    string
	Host    string
	Lines   map[string]int
	Facts   map[string]string
	Members map[string]string // short host → the state it gives, where it gives one
	MLines  map[string]int
	Err     string
	ErrLine int
}

var opsMongoStates = map[string]bool{"PRIMARY": true, "SECONDARY": true, "ARBITER": true, "RECOVERING": true, "STARTUP": true, "STARTUP2": true, "ROLLBACK": true, "REMOVED": true, "DOWN": true, "UNKNOWN": true}

func opsMongoSumOf(file string, data []byte) *opsMongoSum {
	s := &opsMongoSum{File: file, Lines: map[string]int{}, Facts: map[string]string{}, Members: map[string]string{}, MLines: map[string]int{}}
	section := ""
	opsEngEachLine(data, func(n int, b []byte) {
		l := string(b)
		if strings.HasPrefix(l, "# ") {
			section = strings.TrimSpace(strings.Trim(l, "# "))
			return
		}
		if s.Err == "" && (strings.Contains(l, "level=error") || strings.HasPrefix(l, "stderr:")) {
			s.Err, s.ErrLine = strings.TrimPrefix(l, "stderr: "), n
		}
		if section == "Instances" {
			if f := strings.Fields(l); len(f) >= 3 && strings.Contains(f[1], ":") && opsMongoStates[f[2]] {
				s.Members[lsMongoShortHost(f[1])], s.MLines[lsMongoShortHost(f[1])] = f[2], n
			}
			return
		}
		k, v, ok := strings.Cut(l, "|")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if ok && v != "" && s.Facts[k] == "" {
			s.Facts[k], s.Lines[k] = v, n
		}
	})
	s.Host = lsMongoShortHost(s.Facts["Hostname"])
	return s
}

func opsMongoSums(c *opsCase) map[string]*opsMongoSum {
	return opsMemo(c, "mongosums", func() map[string]*opsMongoSum {
		out := map[string]*opsMongoSum{}
		for _, p := range c.Kind("Pod") {
			d, ok := k8sDBPodOf(p.k3dRawItem)
			if !ok || d.kind != "mongo" && d.kind != "config" && d.kind != "mongos" {
				continue
			}
			file := p.Metadata.Namespace + "/" + p.Metadata.Name + "/summary.txt"
			if len(c.Files[file]) == 0 {
				continue
			}
			s := opsMongoSumOf(file, c.Files[file])
			key := p.Metadata.Namespace + "/" + s.Host
			// The one in its own folder wins over the same host's in another's.
			if s.Host != "" && (out[key] == nil || s.Host == p.Metadata.Name) {
				out[key] = s
			}
			out["folder:"+file] = s
		}
		return out
	})
}

// ---------------------------------------------------------------- versions, memory, data

func opsMongoKind(pod *opsObj) (k8sDBPod, bool) {
	if pod == nil {
		return k8sDBPod{}, false
	}
	p, ok := k8sDBPodOf(pod.k3dRawItem)
	return p, ok && (p.kind == "mongo" || p.kind == "config" || p.kind == "mongos")
}

// opsRunMongo is the version a member runs, by its own word.
func opsRunMongo(c *opsCase, pod *opsObj) (string, opsCite, bool) {
	if _, ok := opsMongoKind(pod); !ok {
		return "", opsCite{}, false
	}
	if s := opsMongoSums(c)[pod.Metadata.Namespace+"/"+pod.Metadata.Name]; s != nil && s.Facts["Version"] != "" {
		v := s.Facts["Version"]
		return v, c.engCite(s.File, s.Lines["Version"], v, pod.Metadata.Name+" runs "+v+", says pt-mongodb-summary."), true
	}
	if b := opsMongoLog(c, pod).Build; b != nil {
		var i struct{ Version string }
		if json.Unmarshal(b.Attr["buildInfo"], &i); i.Version != "" {
			ct := c.engCite(b.File, b.N, i.Version, pod.Metadata.Name+" wrote its version when it started: "+i.Version+".")
			ct.At = b.at()
			return i.Version, ct, true
		}
	}
	return "", opsCite{}, false
}

var opsMongoCacheConf = regexp.MustCompile(`(?m)^\s*(?:storage\.wiredTiger\.engineConfig\.)?cacheSizeGB\s*:\s*["']?([0-9.]+)`)

// opsMemMongo is the size of WiredTiger's cache: what mongod was started with, what its configuration
// file says, or the default mongod works out for itself. A mongos has none.
func opsMemMongo(c *opsCase, pod *opsObj) (int64, opsCite, bool) {
	p, ok := opsMongoKind(pod)
	if !ok || p.kind == "mongos" {
		return 0, opsCite{}, false
	}
	gb := func(s string) (int64, bool) {
		f, err := strconv.ParseFloat(s, 64)
		return int64(f * (1 << 30)), err == nil && f > 0
	}
	i := slices.IndexFunc(opsList(pod.Get("spec.containers")), func(m map[string]any) bool { return opsText1(m["name"]) == "mongod" })
	if i < 0 {
		return 0, opsCite{}, false
	}
	base := fmt.Sprintf("spec.containers[%d]", i)
	// A setting on the command line wins over the configuration file.
	for _, field := range []string{"args", "command"} {
		l, _ := pod.Get(base + "." + field).([]any)
		for j, a := range l {
			s := opsText1(a)
			v, ok := strings.CutPrefix(s, "--wiredTigerCacheSizeGB=")
			if !ok && s == "--wiredTigerCacheSizeGB" && j+1 < len(l) {
				v, ok = opsText1(l[j+1]), true
			}
			if n, good := gb(v); ok && good {
				return n, c.Cite(pod, fmt.Sprintf("%s.%s[%d]", base, field, j), "mongod is started with a WiredTiger cache of "+v+" GiB; without a value in the custom resource the operator works it out from the memory limit."), true
			}
		}
	}
	ns := pod.Metadata.Namespace
	suffix := map[bool]string{true: "mongod", false: p.set + "-mongod"}[p.set == ""]
	if cm := c.Obj("ConfigMap", ns, p.cluster+"-"+suffix); cm != nil {
		data, _ := cm.Get("data").(map[string]any)
		for k, v := range data {
			if m := opsMongoCacheConf.FindStringSubmatch(opsText1(v)); m != nil {
				if n, ok := gb(m[1]); ok {
					ct := c.Cite(cm, "data", "The configuration file mongod reads ("+k+") sets a WiredTiger cache of "+m[1]+" GiB.")
					if cm.Line > 0 {
						ct = c.CiteText(cm.File, "cacheSizeGB", ct.Claim, cm.Line)
						ct.Obj = cm.Ref()
					}
					return n, ct, true
				}
			}
		}
	}
	if cr := c.Obj("PerconaServerMongoDB", ns, p.cluster); cr != nil {
		at := "spec.replsets[name=" + p.set + "].configuration"
		if p.kind == "config" {
			at = "spec.sharding.configsvrReplSet.configuration"
		}
		if m := opsMongoCacheConf.FindStringSubmatch(cr.Str(at)); m != nil {
			if n, ok := gb(m[1]); ok {
				return n, c.Cite(cr, at, "The custom resource's configuration sets a WiredTiger cache of "+m[1]+" GiB."), true
			}
		}
	}
	// mongod's own default: half of the memory above 1 GiB, 256 MiB at least. It counts the container's
	// limit where there is one, the node's memory where there is none.
	def := func(mem int64) int64 { return max(256<<20, (mem-1<<30)/2) }
	if q := pod.Str(base + ".resources.limits.memory"); q != "" {
		if mem, ok := parseQuantity(q); ok {
			n := def(mem)
			return n, c.Cite(pod, base+".resources.limits.memory", "No cache size is set. mongod's default under a limit of "+q+" is "+k8sMemText(n)+": half of the memory above 1 GiB, 256 MiB at least."), true
		}
	}
	if node := c.Obj("Node", "", pod.Str("spec.nodeName")); node != nil {
		if mem, ok := parseQuantity(node.Str("status.capacity.memory")); ok {
			n := def(mem)
			return n, c.Cite(node, "status.capacity.memory", "No cache size and no memory limit are set, so mongod counts the whole node: its default is "+k8sMemText(n)+", half of the node's memory above 1 GiB."), true
		}
	}
	return 0, opsCite{}, false
}

// opsDataMongo is the size of the data directory. pt-mongodb-summary has no such section and the
// collector runs no df, so there is none to give.
func opsDataMongo(c *opsCase, pod *opsObj) (int64, opsCite, bool) { return 0, opsCite{}, false }

// ---------------------------------------------------------------- the view

type opsMongoSet struct {
	name, kind string // "replica set" | "shard" | "config servers"
	want       int    // members the custom resource asks for, 0 unknown
	members    []int  // indexes into the view's
	up         []string
	primary    string
	was        string // the last primary known, that is not running
	unknown    int
	newest     string // the member with the newest write known
	newestAt   int64
	tie        bool
}

func opsDBMongo(c *opsCase, cl *opsCluster) *opsDBView {
	if cl == nil || cl.Engine != "" && cl.Engine != "psmdb" {
		return nil
	}
	cr := c.ByRef(cl.Obj)
	pods := opsEngDBPods(c, cl, "mongo", "config", "mongos")
	if cr == nil && len(pods) == 0 {
		return nil
	}
	name := cl.NS
	if cr != nil {
		name = cr.Metadata.Name
	} else if len(pods) > 0 {
		name = pods[0].cluster
	}
	v := &opsDBView{Cluster: cl.ID, Engine: "psmdb", Title: "MongoDB " + name, Members: []opsMember{}}
	paused := cr.Str("spec.pause") == "true"
	sharded := cr.Str("spec.sharding.enabled") == "true"
	sums := opsMongoSums(c)

	// The newest topology of each set, whoever wrote it.
	topo := map[string]*opsMongoRec{}
	for _, p := range pods {
		for set, r := range opsMongoLog(c, c.engObj(p.it)).Topo {
			if topo[set] == nil || r.TS > topo[set].TS {
				topo[set] = r
			}
		}
	}

	sets := map[string]*opsMongoSet{}
	var order []*opsMongoSet
	setOf := func(n, kind string) *opsMongoSet {
		if sets[n] == nil {
			sets[n] = &opsMongoSet{name: n, kind: kind}
			order = append(order, sets[n])
		}
		return sets[n]
	}
	dataKind := "replica set"
	if sharded {
		dataKind = "shard"
	}
	if cr != nil {
		if sharded {
			s := setOf("cfg", "config servers")
			s.want = opsEngInt(cr, "spec.sharding.configsvrReplSet.size")
		}
		for i, r := range opsList(cr.Get("spec.replsets")) {
			s := setOf(firstNonEmpty(opsText1(r["name"]), fmt.Sprintf("rs%d", i)), dataKind)
			at := fmt.Sprintf("spec.replsets[%d].", i)
			s.want = opsEngInt(cr, at+"size")
			for _, extra := range []string{"arbiter", "nonvoting", "hidden"} {
				if cr.Str(at+extra+".enabled") == "true" {
					s.want += opsEngInt(cr, at+extra+".size")
				}
			}
		}
	}

	seen := map[string]bool{}
	for _, p := range pods {
		o := c.engObj(p.it)
		seen[o.Metadata.Name] = true
		if p.kind == "mongos" {
			v.Members = append(v.Members, opsMongoRouter(c, o))
			continue
		}
		kind := dataKind
		if p.kind == "config" {
			kind = "config servers"
		}
		s := setOf(p.set, kind)
		m, up := opsMongoMember(c, cr, o, p, sums, topo[p.set])
		s.members = append(s.members, len(v.Members))
		if up {
			s.up = append(s.up, o.Metadata.Name)
		}
		switch {
		case m.State == "PRIMARY":
			s.primary = opsEngComma(s.primary, o.Metadata.Name)
		case m.State == "unknown":
			s.unknown++
		case !up && opsEngCell(m, "Last known") == "PRIMARY":
			s.was = o.Metadata.Name
		}
		v.Members = append(v.Members, m)
	}
	// Members the operator's status names that have no pod here: outside this Kubernetes cluster, or gone.
	if cr != nil {
		rs, _ := cr.Get("status.replsets").(map[string]any)
		for _, set := range opsEngKeys(rs) {
			ms, _ := cr.Get("status.replsets." + set + ".members").(map[string]any)
			for _, n := range opsEngKeys(ms) {
				if seen[n] {
					continue
				}
				at := "status.replsets." + set + ".members." + n + ".stateStr"
				if strings.Contains(n, ".") { // an external member is keyed by its address
					at = "status.replsets." + set + ".members"
				}
				m0, _ := ms[n].(map[string]any)
				st := firstNonEmpty(opsText1(m0["stateStr"]), "unknown")
				s := setOf(set, dataKind)
				s.members = append(s.members, len(v.Members))
				v.Members = append(v.Members, opsMember{Name: n, State: st, Tone: "warn", Pod: "no pod of this name", Group: set,
					How:   "The operator's status. No pod of this name is in the capture: the member is outside this Kubernetes cluster, or its pod is gone.",
					Cites: []opsCite{c.Cite(cr, at, "The operator last saw "+n+" as "+st+".")}})
			}
		}
	}

	for _, s := range order {
		opsMongoNewest(v, s, topo[s.name])
		v.Groups = append(v.Groups, opsMongoGroup(c, v, s, paused, topo[s.name]))
	}
	if g, ok := opsMongoRouters(cr, v, sharded); ok {
		v.Groups = append(v.Groups, g)
	}
	v.Facts = opsMongoFacts(c, cr, pods, topo)
	opsMongoLead(c, v, cr, order, paused, name)
	restoring := false
	if cr != nil {
		for _, r := range opsEngBackupRuns(c, "PerconaServerMongoDBRestore", cl.NS, func(b *opsObj) bool { return b.Str("spec.clusterName") == cr.Metadata.Name }) {
			if r.state == "running" && r.said != "" {
				restoring = true
				v.Facts = append(v.Facts, opsFact{Label: "A restore is running", Value: r.o.Metadata.Name + ", " + r.said, Tone: "warn", Hint: "Members stop and start while it runs: what is down now may be down on purpose.", Cite: opsEngCiteP(c.Cite(r.o, r.path, "The restore "+r.o.Metadata.Name+" is "+r.said+"."))})
				v.Lead += " A restore is running: " + r.o.Metadata.Name + "."
			}
		}
	}
	if !paused && !restoring {
		v.Recover = opsMongoRecover(c, cl, cr, v, order, topo)
	}

	lagless := false
	for _, m := range v.Members {
		lagless = lagless || m.State == "SECONDARY" && m.Lag == ""
	}
	if lagless {
		v.Note = opsEngJoinSaid(v.Note, "The operator does not write replication lag, and no log in this capture has the members' last writes side by side since each was started. On the cluster, rs.printSecondaryReplicationInfo() gives it.")
	}
	for f, s := range sums {
		if file, ok := strings.CutPrefix(f, "folder:"); ok && s.Host != "" && strings.HasPrefix(file, cl.NS+"/") {
			if folder := strings.Split(file, "/")[1]; folder != s.Host && seen[folder] {
				v.Note = opsEngJoinSaid(v.Note, "Some pt-mongodb-summary reports are filed under another pod than the one they are about; each is read for the host it names.")
				break
			}
		}
	}
	return v
}

func opsEngInt(o *opsObj, p string) int {
	n, _ := o.Num(p)
	return int(n)
}

func opsEngKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func opsEngCell(m opsMember, label string) string {
	for _, c := range m.Cells {
		if c.Label == label {
			return c.Value
		}
	}
	return ""
}

func opsMongoTone(state string, ready bool) string {
	switch state {
	case "PRIMARY", "SECONDARY", "ARBITER":
		if ready {
			return "good"
		}
		return "warn"
	case "STARTUP", "STARTUP2", "RECOVERING", "ROLLBACK":
		return "warn"
	case "unknown", "UNKNOWN":
		return "none"
	}
	return "bad"
}

func opsMongoMember(c *opsCase, cr, o *opsObj, p k8sDBPod, sums map[string]*opsMongoSum, topo *opsMongoRec) (opsMember, bool) {
	n := o.Metadata.Name
	w := opsEngPodWordOf(o, "mongod")
	m := opsMember{Obj: o.Ref(), Name: n, Pod: w.Word, Group: p.set}
	podCite := c.Cite(o, w.Path, n+" is "+w.Word+".")

	// What the operator wrote. Its status has no time of its own.
	var opCite opsCite
	op := ""
	if cr != nil {
		at := "status.replsets." + p.set + ".members." + n + ".stateStr"
		if op = cr.Str(at); op != "" {
			opCite = c.Cite(cr, at, "The operator last saw "+n+" as "+op+".")
		}
	}
	// What pt-mongodb-summary read from rs.status(), at the capture.
	var ptCite opsCite
	pt := ""
	for _, k := range opsSortedSums(sums) {
		if s := sums[k]; s.Members[n] != "" && strings.HasPrefix(s.File, o.Metadata.Namespace+"/") {
			pt, ptCite = s.Members[n], c.engCite(s.File, s.MLines[n], s.Members[n], "pt-mongodb-summary saw "+n+" as "+s.Members[n]+".")
			break
		}
	}
	// What the member wrote itself, if this process wrote it.
	log := opsMongoLog(c, o)
	var logCite opsCite
	own, ownOld := "", ""
	if r := log.Own; r != nil {
		st := r.str("newState")
		logCite = c.engCite(r.File, r.N, st, n+" went from "+r.str("oldState")+" to "+st+" at "+c.engClock(r.at())+".")
		logCite.At = r.at()
		if w.Started == 0 || r.at() >= w.Started-5000 {
			own = st
		} else {
			ownOld = st
		}
	}

	switch {
	case !w.Up:
		m.State, m.Tone = "not running", "bad"
		m.How = "The pod's status: mongod is not running."
		if strings.Contains(w.Word, "PodInitializing") || strings.Contains(w.Word, "ContainerCreating") {
			m.State, m.Tone = "not started", "warn"
			m.How = "The pod's status: mongod has not started yet."
		}
		m.Cites = append(m.Cites, podCite)
		if last := firstNonEmpty(op, own, ownOld); last != "" && !strings.HasPrefix(last, "(") {
			m.Cells = append(m.Cells, opsFact{Label: "Last known", Value: last, Hint: "From before it stopped: it is not its state now."})
			if op != "" {
				m.How += " The operator's status still has " + op + ", from when it last could ask."
				m.Cites = append(m.Cites, opCite)
			} else {
				m.How += " Its log had it as " + last + " before."
				m.Cites = append(m.Cites, logCite)
			}
		}
	case pt != "":
		m.State, m.How = pt, "pt-mongodb-summary, run by the collector at the capture."
		m.Cites = append(m.Cites, ptCite)
	case own != "" && op != "" && own != op:
		// The log has a time and this process wrote it; the status is of the operator's last look.
		m.State, m.At = own, log.Own.at()
		m.How = "Its own log, at " + c.engClock(m.At) + ". The operator's status says " + op + ": it is of another moment."
		m.Cites = append(m.Cites, logCite, opCite)
	case op != "":
		m.State, m.How = op, "The operator's status, as it last asked the replica set."
		m.Cites = append(m.Cites, opCite)
		if own != "" {
			m.How = "The operator's status, and the member's own log agrees (its last change of state, at " + c.engClock(log.Own.at()) + ")."
			m.Cites = append(m.Cites, logCite)
		}
	case own != "":
		m.State, m.At = own, log.Own.at()
		m.How = "Its own log: the last change of state, at " + c.engClock(m.At) + "."
		m.Cites = append(m.Cites, logCite)
	default:
		m.State = "unknown"
		m.How = "Not in the capture: the operator's status does not name this member and its log has no change of state since it started."
	}
	if strings.HasPrefix(m.State, "(") { // "(not reachable/healthy)"
		m.State = strings.Trim(m.State, "()")
		m.How += " The other members could not reach it."
	}
	if m.Tone == "" {
		m.Tone = opsMongoTone(m.State, w.Ready)
		m.Cites = append(m.Cites, podCite)
	}
	switch comp := o.Metadata.Labels[compLabel]; {
	case comp == "arbiter" || comp == "hidden":
		m.Role = comp
	case comp == "nonVoting":
		m.Role = "non-voting"
	case m.State == "PRIMARY" || m.State == "SECONDARY":
		m.Role = strings.ToLower(m.State)
	}

	// The last writes side by side, as the driver of one member saw them.
	if topo != nil && w.Up {
		t := opsMongoTopoOf(topo)
		pn := t.primary()
		if me, ok := t.Members[n]; ok && me.Sec > 0 {
			pos := fmt.Sprintf("%s #%d", c.engClock(me.Sec*1000), me.Inc)
			fresh := topo.at() >= w.Started // it is about the process that runs now
			if fresh {
				m.Pos = pos
			}
			ct := c.engCite(topo.File, topo.N, n, "The last write of every member, as seen at "+c.engClock(topo.at())+".")
			ct.At = topo.at()
			if n != pn && fresh {
				lag := max(0, t.Members[pn].Sec-me.Sec)
				m.Lag = fmt.Sprintf("%d s, at %s", lag, c.engClock(topo.at()))
				if lag > 10 {
					m.Tone = opsDBWorse(m.Tone, "warn")
				}
			}
			f := opsFact{Label: "Last write", Value: pos, Hint: "Read at " + c.engClock(topo.at()) + " from the log's line about the replica set, so it is of that moment, not of the capture.", Cite: &ct}
			if !fresh {
				f.Hint += " The member was started again after it."
			}
			m.Cells = append(m.Cells, f)
		}
	}
	if ver, ct, ok := opsRunMongo(c, o); ok {
		m.Version = ver
		m.Cites = append(m.Cites, ct)
	}
	if n, ct, ok := opsMemMongo(c, o); ok {
		m.Cells = append(m.Cells, opsFact{Label: "WiredTiger cache", Value: k8sMemText(n), Cite: &ct})
	}
	if r := log.Fatal; r != nil {
		ct := c.engCite(r.File, r.N, r.Msg, n+" wrote: "+r.Msg)
		ct.At = r.at()
		f := opsFact{Label: "Last fatal error", Value: r.Msg + ", at " + c.engClock(r.at()), Tone: "warn", Cite: &ct}
		if !w.Up {
			f.Tone = "bad"
		}
		if e := firstNonEmpty(r.str("error"), r.str("reason")); e != "" {
			f.Hint = k8sMaskLog(truncate(e, 300))
		}
		m.Cells = append(m.Cells, f)
	}
	if r := log.Rollback; r != nil {
		ct := c.engCite(r.File, r.N, r.Msg, n+" rolled back writes: "+r.Msg)
		ct.At = r.at()
		m.Cells = append(m.Cells, opsFact{Label: "Rollback", Value: "at " + c.engClock(r.at()), Tone: "warn", Hint: "Writes the primary had not replicated were taken out of this member. They are kept as files under its data directory.", Cite: &ct})
	}
	return m, w.Up
}

func opsSortedSums(m map[string]*opsMongoSum) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func opsMongoRouter(c *opsCase, o *opsObj) opsMember {
	w := opsEngPodWordOf(o, "mongos")
	m := opsMember{Obj: o.Ref(), Name: o.Metadata.Name, Role: "mongos", Pod: w.Word, Group: "mongos", State: "routing", Tone: "good",
		How:   "A mongos keeps no state of its own: this is inferred from its pod being ready or not.",
		Cites: []opsCite{c.Cite(o, w.Path, o.Metadata.Name+" is "+w.Word+".")}}
	switch {
	case !w.Up:
		m.State, m.Tone = "not running", "bad"
	case !w.Ready:
		m.State, m.Tone = "not ready", "warn"
	}
	if ver, ct, ok := opsRunMongo(c, o); ok {
		m.Version = ver
		m.Cites = append(m.Cites, ct)
	}
	return m
}

func opsMongoRouters(cr *opsObj, v *opsDBView, sharded bool) (opsDBGroup, bool) {
	n, ready := 0, 0
	for _, m := range v.Members {
		if m.Role == "mongos" {
			n++
			if m.State == "routing" {
				ready++
			}
		}
	}
	if n == 0 && !sharded {
		return opsDBGroup{}, false
	}
	want := max(n, opsEngInt(cr, "spec.sharding.mongos.size"))
	g := opsDBGroup{Name: "mongos", Kind: "routers", Tone: "good", Text: fmt.Sprintf("%d of %d %s ready: clients come in here", ready, want, plural(want, "router", "routers"))}
	if ready == 0 {
		g.Tone, g.Text = "bad", fmt.Sprintf("none of %d routers is ready: clients cannot come in", want)
	} else if ready < want {
		g.Tone = "warn"
	}
	return g, true
}

func opsMongoNewest(v *opsDBView, s *opsMongoSet, topo *opsMongoRec) {
	if topo == nil {
		return
	}
	t := opsMongoTopoOf(topo)
	best := opsMongoTopoMember{}
	for _, i := range s.members {
		m, ok := t.Members[v.Members[i].Name]
		if !ok || m.Sec == 0 || v.Members[i].Role == "arbiter" {
			continue
		}
		switch {
		case m.Sec > best.Sec || m.Sec == best.Sec && m.Inc > best.Inc:
			best, s.newest, s.tie = m, v.Members[i].Name, false
		case m.Sec == best.Sec && m.Inc == best.Inc:
			s.tie = true
		}
	}
	s.newestAt = topo.at()
}

// size is how many members the set has: what was asked for, or what is there.
func (s *opsMongoSet) size() int     { return max(s.want, len(s.members)) }
func (s *opsMongoSet) majority() int { return s.size()/2 + 1 }

func opsMongoGroup(c *opsCase, v *opsDBView, s *opsMongoSet, paused bool, topo *opsMongoRec) opsDBGroup {
	g := opsDBGroup{Name: s.name, Kind: s.kind, Tone: "good"}
	upText := fmt.Sprintf("%d of %d members running", len(s.up), s.size())
	switch {
	case paused:
		g.Tone, g.Text = "none", "paused on purpose, "+upText
	case s.primary != "" && strings.Contains(s.primary, ", "):
		g.Tone, g.Text = "bad", "two members are read as primary ("+s.primary+"): the readings are of different moments, or the set is split"
	case s.primary != "":
		g.Text = s.primary + " is the primary, " + upText
		if len(s.up) < s.size() {
			g.Tone = "warn"
			if len(s.up) == s.majority() && s.size() > 1 {
				g.Text += "; one more loss stops writes"
			}
		}
		for _, i := range s.members {
			g.Tone = opsDBWorse(g.Tone, map[string]string{"warn": "warn", "bad": "warn"}[v.Members[i].Tone])
		}
	case len(s.members) == 0:
		g.Tone, g.Text = "bad", "no member is in the capture"
	case len(s.up) == 0:
		g.Tone, g.Text = "bad", "no member runs: nothing can be read or written"
	case len(s.up) < s.majority():
		g.Tone, g.Text = "bad", upText+", fewer than the majority of "+strconv.Itoa(s.majority())+": no primary can be elected, no writes"
	case s.was != "":
		g.Tone, g.Text = "bad", "no running member is known to be the primary: the last one, "+s.was+", is not running. "+upText+", enough to elect another"
	case s.unknown > 0:
		g.Tone, g.Text = "warn", "the capture does not say which member is the primary, "+upText
	default:
		g.Tone, g.Text = "bad", "no primary, "+upText+": reads only"
	}
	return g
}

func opsMongoLead(c *opsCase, v *opsDBView, cr *opsObj, order []*opsMongoSet, paused bool, name string) {
	state := cr.Str("status.state")
	for _, g := range v.Groups {
		v.Tone = opsDBWorse(v.Tone, g.Tone)
	}
	switch {
	case paused:
		v.Tone, v.Lead = "none", name+" is paused on purpose: the custom resource has pause: true."
		return
	case len(order) == 0:
		v.Tone, v.Lead = "none", "No replica set of "+name+" is in the capture."
		return
	}
	var bad, warn []string
	for _, g := range v.Groups {
		switch g.Tone {
		case "bad":
			bad = append(bad, g.Name+": "+g.Text)
		case "warn":
			warn = append(warn, g.Name+": "+g.Text)
		}
	}
	switch {
	case len(bad) > 0:
		v.Lead = strings.Join(bad, ". ") + "."
	case len(warn) > 0:
		v.Lead = strings.Join(warn, ". ") + "."
	case len(order) == 1:
		s := order[0]
		v.Lead = fmt.Sprintf("%s takes the writes of %s; %d of %d members are up.", s.primary, s.name, len(s.up), s.size())
	default:
		shards := 0
		for _, s := range order {
			if s.kind == "shard" {
				shards++
			}
		}
		v.Lead = fmt.Sprintf("Every one of the %d replica sets has a primary: %d %s and the config servers.", len(order), shards, plural(shards, "shard", "shards"))
		if shards == 0 || shards == len(order) {
			v.Lead = fmt.Sprintf("Every one of the %d replica sets has a primary.", len(order))
		}
	}
	if state != "" && opsDBStateTone(state) != "good" && v.Tone == "good" {
		v.Tone = "warn"
		v.Lead += " The operator still calls the resource " + state + "."
	}
}

// ---------------------------------------------------------------- facts

func opsMongoFacts(c *opsCase, cr *opsObj, pods []k8sDBPod, topo map[string]*opsMongoRec) (out []opsFact) {
	if cr != nil {
		st := opsDBCRState(cr)
		f := opsFact{Label: "The operator says", Value: firstNonEmpty(st, "nothing yet"), Tone: opsDBStateTone(st), Cite: opsEngCiteP(c.Cite(cr, "status.state", "The custom resource's state is "+firstNonEmpty(st, "not written")+"."))}
		if m := cr.Str("status.message"); m != "" {
			f.Hint = k8sMaskText(truncate(m, 400))
		} else if e := "status.conditions[type=error]"; opsDBStateTone(st) != "good" && cr.Str(e+".message") != "" {
			f.Hint = "Its last error, at " + c.engClock(opsMS(cr.Str(e+".lastTransitionTime"))) + ": " + k8sMaskText(truncate(cr.Str(e+".message"), 400))
			f.Cite = opsEngCiteP(c.Cite(cr, e+".message", "The operator's last error."))
		}
		out = append(out, f)
		rs, _ := cr.Get("status.replsets").(map[string]any)
		for _, n := range opsEngKeys(rs) {
			at := "status.replsets." + n + ".message"
			if m := cr.Str(at); m != "" {
				out = append(out, opsFact{Label: "What holds " + n + " back", Value: k8sMaskText(truncate(m, 300)), Tone: "warn", Cite: opsEngCiteP(c.Cite(cr, at, "The operator wrote this about "+n+"."))})
			}
		}
		if s := cr.Str("status.mongoVersion"); s != "" {
			out = append(out, opsFact{Label: "MongoDB", Value: s, Cite: opsEngCiteP(c.Cite(cr, "status.mongoVersion", "The operator found version "+s+"."))})
		}
	}
	// The last election of each set, by the member that won it.
	won := map[string]*opsMongoRec{}
	who := map[string]string{}
	wins := map[string]int{}
	for _, p := range pods {
		if s := opsMongoLog(c, c.engObj(p.it)); s.Won != nil {
			wins[p.set] += s.Wins
			if won[p.set] == nil || s.Won.TS > won[p.set].TS {
				won[p.set], who[p.set] = s.Won, p.it.Metadata.Name
			}
		}
	}
	sets := []string{}
	for s := range won {
		sets = append(sets, s)
	}
	sort.Strings(sets)
	for _, s := range sets {
		r := won[s]
		ct := c.engCite(r.File, r.N, "Election succeeded", who[s]+" won the election at "+c.engClock(r.at())+".")
		ct.At = r.at()
		f := opsFact{Label: "Last election of " + s, Value: who[s] + ", term " + r.str("term") + ", at " + c.engClock(r.at()), Cite: &ct, Hint: "The logs of this capture hold one election."}
		if wins[s] > 1 {
			f.Hint = fmt.Sprintf("The logs of this capture hold %d elections.", wins[s])
			if wins[s] > 3 {
				f.Tone = "warn"
			}
		}
		out = append(out, f)
	}
	return append(out, opsMongoPBM(c, cr, pods)...)
}

var opsPBMError = regexp.MustCompile(`^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)\.\d+\+0000 E (.*)$`)

func opsMongoPBM(c *opsCase, cr *opsObj, pods []k8sDBPod) (out []opsFact) {
	if cr == nil {
		return nil
	}
	if cr.Str("spec.backup.enabled") != "true" {
		return []opsFact{{Label: "Backups (PBM)", Value: "off", Tone: "none", Cite: opsEngCiteP(c.Cite(cr, "spec.backup.enabled", "Backups are not enabled in the custom resource."))}}
	}
	up, agents := 0, 0
	for _, p := range pods {
		if p.kind == "mongos" {
			continue
		}
		for _, ct := range k8sPodStatusOf(p.it).ContainerStatuses {
			if ct.Name == "backup-agent" {
				agents++
				if ct.State.Running != nil && ct.Ready {
					up++
				}
			}
		}
	}
	stores, _ := cr.Get("spec.backup.storages").(map[string]any)
	f := opsFact{Label: "Backups (PBM)", Tone: "good", Value: strings.TrimSpace("PBM " + cr.Str("status.backupVersion")), Cite: opsEngCiteP(c.Cite(cr, "status.backupVersion", "The version of Percona Backup for MongoDB the operator found."))}
	if agents > 0 {
		f.Value += fmt.Sprintf(", %d of %d agents running", up, agents)
		if up < agents {
			f.Tone = "warn"
		}
	}
	if len(stores) == 0 {
		f.Tone, f.Hint = "none", "No storage is configured, so no backup can be taken. The agents say so in their logs every few seconds; that is not a fault of its own."
		f.Cite = opsEngCiteP(c.Cite(cr, "spec.backup", "Backups are enabled and no storage is named."))
	} else if s := cr.Str("status.conditions[type=PBMReady].status"); s != "" {
		if s == "True" {
			f.Hint = "Its configuration is applied."
		} else {
			f.Tone, f.Hint = "warn", "The operator could not apply PBM's configuration: "+k8sMaskText(firstNonEmpty(cr.Str("status.conditions[type=PBMReady].message"), cr.Str("status.conditions[type=PBMReady].reason"), "no reason given"))
		}
		f.Cite = opsEngCiteP(c.Cite(cr, "status.conditions[type=PBMReady].status", "The operator's condition PBMReady is "+s+"."))
	}
	out = append(out, f)
	if len(stores) == 0 {
		return out
	}

	// The last error of any agent, when it is among the last things that agent wrote.
	var last struct {
		file, text, pod string
		n               int
		at              int64
	}
	for _, p := range pods {
		o := c.engObj(p.it)
		for _, file := range opsEngPodLogs(c, o, "backup-agent") {
			opsEngEachLine(c.Files[file], func(n int, l []byte) {
				if len(l) < 33 || !bytes.Contains(l[:33], []byte(" E ")) {
					return
				}
				if m := opsPBMError.FindSubmatch(l); m != nil {
					if t := opsMS(string(m[1]) + "Z"); t >= last.at {
						last.file, last.n, last.at, last.text, last.pod = file, n, t, string(m[2]), o.Metadata.Name
					}
				}
			})
		}
	}
	if last.at > 0 {
		ct := c.engCite(last.file, last.n, last.text, "The backup agent of "+last.pod+" wrote this at "+c.engClock(last.at)+".")
		ct.At = last.at
		e := opsFact{Label: "Last error of a backup agent", Value: k8sMaskLog(truncate(last.text, 200)), Cite: &ct, Tone: "none", Hint: last.pod + ", " + opsEngAge(last.at, c.At.UnixMilli()) + " before the capture."}
		if c.At.UnixMilli()-last.at < 5*60000 {
			e.Tone = "warn"
		}
		out = append(out, e)
	}

	runs := opsEngBackupRuns(c, "PerconaServerMongoDBBackup", cr.Metadata.Namespace, func(b *opsObj) bool {
		return firstNonEmpty(b.Str("spec.clusterName"), b.Str("spec.psmdbCluster")) == cr.Metadata.Name
	})
	out = append(out, opsEngBackupFacts(c, runs, "Last backup")...)
	pitr := opsFact{Label: "Point-in-time recovery", Value: "off", Tone: "none", Cite: opsEngCiteP(c.Cite(cr, "spec.backup.pitr.enabled", "Whether the oplog is kept between backups."))}
	if cr.Str("spec.backup.pitr.enabled") == "true" {
		pitr.Value, pitr.Tone = "on", "good"
		var best *opsObj
		for _, r := range runs {
			if t := opsMS(r.o.Str("status.latestRestorableTime")); t > 0 && (best == nil || t > opsMS(best.Str("status.latestRestorableTime"))) {
				best = r.o
			}
		}
		if best == nil {
			pitr.Hint = "No backup says yet up to when it can be restored."
		} else {
			t := opsMS(best.Str("status.latestRestorableTime"))
			pitr.Value = "on, reached " + c.engClock(t)
			pitr.Hint = opsEngAge(t, c.At.UnixMilli()) + " before the capture. The operator writes this time on a backup, and not at every step of the oplog."
			pitr.Cite = opsEngCiteP(c.Cite(best, "status.latestRestorableTime", "The newest time that can be restored, as the operator last wrote it."))
		}
	}
	return append(out, pitr)
}

// ---------------------------------------------------------------- when no member serves

const opsMongoForceDoc = "https://www.mongodb.com/docs/manual/tutorial/reconfigure-replica-set-with-unavailable-members/"

func opsMongoShell(ns, pod, js string) string {
	return fmt.Sprintf(`kubectl -n %s exec %s -c mongod -- sh -c 'mongosh --quiet "mongodb://localhost:27017/admin" -u "$MONGODB_CLUSTER_ADMIN_USER" -p "$MONGODB_CLUSTER_ADMIN_PASSWORD" --eval "%s"'`, ns, pod, js)
}

func opsMongoRecover(c *opsCase, cl *opsCluster, cr *opsObj, v *opsDBView, order []*opsMongoSet, topo map[string]*opsMongoRec) *opsRecovery {
	var s *opsMongoSet
	others := []string{}
	for _, x := range order {
		if x.primary != "" || len(x.members) == 0 || x.unknown > 0 && x.was == "" && len(x.up) >= x.majority() {
			continue
		}
		if s == nil || len(x.up) < len(s.up) {
			if s != nil {
				others = append(others, s.name)
			}
			s = x
		} else {
			others = append(others, x.name)
		}
	}
	if s == nil {
		return nil
	}
	ns := cl.NS
	r := &opsRecovery{}
	var down []string
	first := ""
	for _, i := range s.members {
		m := v.Members[i]
		if first == "" && m.Obj != nil {
			first = m.Name
		}
		if m.Obj != nil && !slices.Contains(s.up, m.Name) {
			down = append(down, m.Name)
		}
	}
	const status = `rs.status().members.forEach(m => print(m.name, m.stateStr, m.optimeDate))`
	if len(s.up) >= s.majority() {
		r.Why = fmt.Sprintf("%s has no primary that is known to run, but %d of %d members run: that is a majority, and they elect one by themselves in about ten seconds. If they do not, one of them says why.", s.name, len(s.up), s.size())
		r.Steps = append(r.Steps,
			opsNext{Title: "Ask the replica set who leads now", Text: "The capture is one moment, and may have been taken in the middle of an election.", Cmd: opsMongoShell(ns, s.up[0], status)},
			opsNext{Title: "If there is still no primary, read why no member stands", Cmd: fmt.Sprintf("kubectl -n %s logs %s --all-containers --tail=5000 | grep -E 'ELECTION|REPL'", ns, s.up[0])})
	} else {
		r.Needed = true
		from := ""
		switch {
		case s.newest != "" && !s.tie:
			r.From = s.newest
			from = fmt.Sprintf(" %s had the newest write when it was last read, at %s, so it is the one to keep.", r.From, c.engClock(s.newestAt))
		case s.newest != "":
			from = " Several members had the same newest write when they were last read, at " + c.engClock(s.newestAt) + ": any of them will do."
		case s.was != "":
			r.From = s.was
			from = " " + s.was + " was the primary when the operator last looked, so it most likely has the newest writes. The capture has no position that proves it."
		default:
			from = " The capture does not say which member has the newest writes: compare them before anything is forced."
		}
		r.Why = fmt.Sprintf("%d of %d members of %s run; %d are needed to elect a primary. The data is on each member's own volume, so the way back is to get the pods running, not to make a new set.%s", len(s.up), s.size(), s.name, s.majority(), from)
	}
	if len(down) > 0 {
		r.Steps = append(r.Steps,
			opsNext{Title: "Find what keeps " + opsEngNames(down) + " down", Text: "The end of the last run is in the previous log; the reason a pod cannot start is in its events.",
				Cmd: fmt.Sprintf("kubectl -n %s describe pod %s\nkubectl -n %s logs %s -c mongod --previous", ns, down[0], ns, down[0])},
			opsNext{Title: "Remove the cause in the custom resource, not on the pod or the StatefulSet", Text: "The operator puts back what is changed beneath it. Keep the claims: they hold the data.",
				Cmd: fmt.Sprintf("kubectl -n %s edit psmdb %s\nkubectl -n %s get pvc", ns, opsEngNameOr(cr, "CLUSTER"), ns)})
	}
	if r.Needed {
		check := firstNonEmpty(r.From, append(slices.Clone(s.up), first)[0])
		if len(s.up) > 0 {
			check = s.up[0]
		}
		r.Steps = append(r.Steps,
			opsNext{Title: "Once a majority runs, see that a primary was elected", Cmd: opsMongoShell(ns, check, status)},
			opsNext{Title: "Only if the other members cannot come back: make a member that is left the whole set",
				Text: "This throws away every write the lost members had and this one does not. Take a copy of its volume first. Pick the member with the newest optimeDate, and keep in the configuration only the members that are up. When the primary is there, the operator adds the others again.",
				Cmd:  opsMongoShell(ns, firstNonEmpty(r.From, check), `cfg = rs.conf(); cfg.members = cfg.members.filter(m => m.host.startsWith(\"`+firstNonEmpty(r.From, check)+`.\")); rs.reconfig(cfg, {force: true})`), Doc: opsMongoForceDoc})
		if cr != nil {
			for _, b := range opsEngBackupRuns(c, "PerconaServerMongoDBBackup", ns, func(b *opsObj) bool { return b.Str("spec.clusterName") == cr.Metadata.Name }) {
				if b.state == "succeeded" {
					r.Steps = append(r.Steps, opsNext{Title: "If no volume can be read: restore the newest backup, " + b.o.Metadata.Name, Text: "It ended at " + c.engClock(b.at) + ". What was written after it is lost unless point-in-time recovery has the oplog.",
						Cmd: fmt.Sprintf("kubectl -n %s apply -f - <<EOF\napiVersion: psmdb.percona.com/v1\nkind: PerconaServerMongoDBRestore\nmetadata:\n  name: restore-%s\nspec:\n  clusterName: %s\n  backupName: %s\nEOF", ns, b.o.Metadata.Name, cr.Metadata.Name, b.o.Metadata.Name)})
					break
				}
			}
		}
	}
	if len(others) > 0 {
		r.Why += " The same goes for " + opsEngNames(others) + "."
	}
	return r
}

func opsEngNameOr(o *opsObj, def string) string {
	if o == nil {
		return def
	}
	return o.Metadata.Name
}
