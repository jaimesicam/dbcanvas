package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// opstimeroll.go: what was changed. A rollout is a new revision of a workload, and says what differs
// from the one before. A ConfigMap or a Secret that is replaced in place keeps its creation time, so
// its change is told by one of these, in this order: who wrote its fields last (dbcanvas-extra), its
// resource version between those of two events, or the rollout that carries a new hash of it.

func (r *opsTimeRead) ownerOf(o *opsObj) *opsObj {
	for _, w := range o.Metadata.OwnerReferences {
		if up := r.c.byRef[k8sRefKey(w.Kind, o.Metadata.Namespace, w.Name)]; up != nil && (w.UID == "" || up.Metadata.UID == "" || w.UID == up.Metadata.UID) {
			return up
		}
	}
	return nil
}

type opsTimeRev struct {
	name     string
	n        int
	obj      *opsObj // the ReplicaSet or ControllerRevision; nil when only its pods tell of it
	template map[string]any
	pods     []*opsObj
	at       int64
	trust    string
	cite     *opsCite
}

func opsMap(v any) map[string]any { m, _ := v.(map[string]any); return m }

// revisions are a workload's, oldest first.
func (r *opsTimeRead) revisions(w *opsObj) (out []*opsTimeRev) {
	by := map[string]*opsTimeRev{}
	var pods []*opsObj
	for _, o := range r.children[opsAddr(w)] {
		switch o.Kind {
		case "ReplicaSet":
			n, _ := strconv.Atoi(o.Metadata.Annotations["deployment.kubernetes.io/revision"])
			v := &opsTimeRev{name: o.Metadata.Name, n: n, obj: o, template: opsMap(o.Get("spec.template"))}
			for _, p := range r.children[opsAddr(o)] {
				if p.Kind == "Pod" {
					v.pods = append(v.pods, p)
				}
			}
			out = append(out, v)
		case "ControllerRevision":
			n, _ := strconv.Atoi(opsText1(o.Doc["revision"]))
			v := &opsTimeRev{name: o.Metadata.Name, n: n, obj: o, template: opsMap(o.Get("data.spec.template"))}
			by[v.name] = v
			out = append(out, v)
		case "Pod":
			pods = append(pods, o)
		}
	}
	held := len(pods)
	for _, p := range pods {
		h := p.Metadata.Labels["controller-revision-hash"]
		if h == "" {
			continue
		}
		v := by[h]
		if v == nil {
			v = &opsTimeRev{name: h}
			if h == w.Str("status.updateRevision") {
				v.n = 1
			}
			by[h] = v
			out = append(out, v)
		}
		v.pods = append(v.pods, p)
	}
	for _, v := range out {
		slices.SortStableFunc(v.pods, func(a, b *opsObj) int { return int(r.bornOf(a).at - r.bornOf(b).at) })
		if v.template == nil && len(v.pods) > 0 {
			v.template = v.pods[0].Doc
		}
		if v.obj != nil {
			if b := r.bornOf(v.obj); b.at > 0 {
				v.at, v.trust, v.cite = b.at, b.trust, b.cite
				continue
			}
		}
		if len(v.pods) > 0 {
			p := v.pods[0]
			if len(v.pods) == held { // no pod of another revision is left
				p = r.firstOf(v.pods)
			}
			if p == nil {
				continue // every pod was made again since: when the revision came is lost
			}
			if b := r.bornOf(p); b.at > 0 {
				ct := *b.cite
				ct.Claim = p.Metadata.Name + " was the first pod of revision " + v.name
				v.at, v.trust, v.cite = b.at, opsInferred, &ct
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].n != out[j].n {
			return out[i].n < out[j].n
		}
		return out[i].at < out[j].at
	})
	return out
}

// firstOf is the pod a rollout to a revision began with, when no pod of an older one is left. pods are
// the revision's, oldest first. A StatefulSet makes its pods from 0 up and replaces them from the last
// one down. So when its oldest pod is number 0, either the revision is an earlier one, gone back to, and
// the pods made much later are the rollout's; or all of them were made again since, and nothing tells: nil.
func (r *opsTimeRead) firstOf(pods []*opsObj) *opsObj {
	if !strings.HasSuffix(pods[0].Metadata.Name, "-0") {
		return pods[0]
	}
	for i := 1; i < len(pods); i++ {
		if r.bornOf(pods[i]).at-r.bornOf(pods[i-1]).at > 5*60*1000 {
			return pods[i]
		}
	}
	return nil
}

func (r *opsTimeRead) rollouts(w *opsObj) {
	lane, who := r.laneOf(w), opsTimeWho(w)
	system := isSystemNamespace(w.Metadata.Namespace)
	revs := r.revisions(w)
	for i, v := range revs {
		if v.at == 0 {
			continue
		}
		m := opsMoment{At: v.at, Lane: lane, Kind: "rollout", Tone: "change", Who: who, Trust: v.trust, Obj: w.Ref(), Cite: v.cite, From: "object"}
		if i == 0 {
			if v.obj == nil || len(revs) == 1 && v.trust == opsInferred {
				continue // its first pod: there is nothing before it to differ from
			}
			m.Kind, m.Tone, m.Text = "created", "none", "First revision kept: "+v.name
			r.add(m)
			continue
		}
		changed, hashes := opsTemplateDiff(revs[i-1].template, v.template)
		m.Text = "New revision " + v.name
		if len(changed) > 0 {
			shown := changed[:min(4, len(changed))]
			m.Text += ": " + opsTimeText(strings.Join(shown, "; "))
			if n := len(changed) - len(shown); n > 0 {
				m.Text += fmt.Sprintf("; and %d more", n)
			}
		}
		if v.trust == opsInferred {
			m.Text += ". Told by its first pod: the workload itself does not say when"
		}
		if system {
			m.Tone = "none"
		}
		r.add(m)
		if !system {
			for _, h := range hashes {
				r.replacedBy(w, revs[i-1], v, h)
			}
		}
	}
	if anns := opsMap(w.Get("spec.template.metadata.annotations")); !system {
		const key = "kubectl.kubernetes.io/restartedAt"
		if at := opsTimeAny(opsText1(anns[key])); at > 0 {
			ct := r.c.CiteText(w.File, key, who+" was restarted by hand", max(1, w.Line))
			ct.Obj = w.Ref()
			r.add(opsMoment{At: at, Lane: lane, Kind: "rollout", Tone: "change", Text: "Restarted by hand (kubectl rollout restart)", Who: who, Obj: w.Ref(), Cite: &ct, From: "object"})
		}
	}
}

// opsHashOf is the annotation by which an operator makes a change of a ConfigMap or a Secret start a
// rollout: percona.com/configuration-hash, checksum/config.
func opsHashOf(key string) string {
	k := key[strings.LastIndex(key, "/")+1:]
	if strings.HasPrefix(key, "checksum/") {
		return k
	}
	if s, ok := strings.CutSuffix(k, "-hash"); ok && s != "last-config" {
		return s
	}
	return ""
}

// opsTemplateDiff is what differs between two pod templates, in words, and the hashes among it.
// Values of variables are never told.
func opsTemplateDiff(a, b map[string]any) (out, hashes []string) {
	if a == nil || b == nil {
		return nil, nil
	}
	flat := func(t map[string]any) map[string]string {
		m := map[string]string{}
		for k, v := range opsMap(opsAt(t, "metadata.annotations")) {
			if opsHashOf(k) != "" {
				m["0 "+k] = opsText1(v)
			}
		}
		for _, g := range []string{"initContainers", "containers"} {
			for _, ct := range opsList(opsAt(t, "spec."+g)) {
				of := " of " + opsText1(ct["name"])
				m["1 image"+of] = opsText1(ct["image"])
				for _, side := range []string{"limits", "requests"} {
					for _, what := range []string{"memory", "cpu"} {
						m["2 "+what+" "+strings.TrimSuffix(side, "s")+of] = opsText1(opsAt(ct, "resources."+side+"."+what))
					}
				}
				m["3 the arguments"+of] = opsText1(ct["args"]) + opsText1(ct["command"])
				m["4 the probes"+of] = opsText1(ct["livenessProbe"]) + opsText1(ct["readinessProbe"])
				for _, e := range opsList(ct["env"]) {
					m["5 variable "+opsText1(e["name"])+of] = opsText1(e)
				}
			}
		}
		m["6 where it may run"] = opsText1(opsAt(t, "spec.affinity")) + opsText1(opsAt(t, "spec.nodeSelector")) + opsText1(opsAt(t, "spec.tolerations"))
		return m
	}
	// A pod carries what the cluster filled in, and a template does not: only like is compared.
	if (a["status"] == nil) != (b["status"] == nil) {
		return nil, nil
	}
	fa, fb := flat(a), flat(b)
	keys := map[string]bool{}
	for k := range fa {
		keys[k] = true
	}
	for k := range fb {
		keys[k] = true
	}
	var l []string
	for k := range keys {
		if fa[k] != fb[k] {
			l = append(l, k)
		}
	}
	sort.Strings(l)
	for _, k := range l {
		name := k[2:]
		switch k[0] {
		case '0':
			hashes = append(hashes, name)
			out = append(out, name+" changed")
		case '1', '2':
			out = append(out, name+" "+orDefault(fa[k], "none")+" → "+orDefault(fb[k], "none"))
		default:
			out = append(out, name+" changed")
		}
	}
	return out, hashes
}

// heldBy is the ConfigMap or the Secret a hash of a workload is about, by the volume of that name.
func (r *opsTimeRead) heldBy(w *opsObj, hash string) *opsRef {
	base := opsHashOf(hash)
	if base == "configuration" {
		base = "config"
	}
	for _, exact := range []bool{true, false} {
		for _, v := range opsList(w.Get("spec.template.spec.volumes")) {
			name := opsText1(v["name"])
			if exact && name != base || !exact && !strings.Contains(name, base) {
				continue
			}
			if s := opsText1(opsAt(v, "configMap.name")); s != "" {
				return &opsRef{Kind: "ConfigMap", NS: w.Metadata.Namespace, Name: s}
			}
			if s := opsText1(opsAt(v, "secret.secretName")); s != "" {
				return &opsRef{Kind: "Secret", NS: w.Metadata.Namespace, Name: s}
			}
		}
	}
	return nil
}

const opsHashOfNothing = "d41d8cd98f00b204e9800998ecf8427e" // MD5 of an empty text

func (r *opsTimeRead) replacedBy(w *opsObj, was, v *opsTimeRev, hash string) {
	ref := r.heldBy(w, hash)
	lane, who, what := r.laneOf(w), opsTimeWho(w), "What "+hash+" is made from"
	if ref != nil {
		k := k8sRefKey(ref.Kind, ref.NS, ref.Name)
		if r.replaced[k] {
			return
		}
		r.replaced[k] = true
		lane, who, what = r.refLane(ref), ref.Kind+" "+ref.Name, "It"
	} else {
		ref = w.Ref()
	}
	ct := *v.cite
	ct.Claim = "the rollout that carries a new " + hash
	did := " was replaced in place"
	if old := opsText1(opsMap(opsAt(was.template, "metadata.annotations"))[hash]); old == "" || old == opsHashOfNothing {
		did = " was created or first filled" // the revision before it was made from none
	}
	r.add(opsMoment{At: v.at, Lane: lane, Kind: "change", Tone: "change", Trust: opsInferred, Who: who, Obj: ref, Cite: &ct, From: "rollout",
		Text: what + did + " at or before this: revision " + v.name + " of " + opsTimeWho(w) + " carries a new " + hash + ". No record holds the change itself"})
}

// resourceVersions finds what was replaced in place by the number every write of a cluster gets, which
// only grows. A ConfigMap whose number is above that of an event, or of an object, was last written
// after that event, or after that object was made; below an event's, before it.
func (r *opsTimeRead) resourceVersions() {
	c := r.c
	var objs []*opsObj
	for _, o := range c.Kind("ConfigMap", "Secret") {
		if k := opsAddr(o); r.used[k] && !r.replaced[k] && o.Created() > 0 && o.Metadata.ResourceVersion != "" {
			objs = append(objs, o)
		}
	}
	if len(objs) == 0 {
		return
	}
	type tick struct {
		rv, at int64
		what   string
		event  bool
	}
	var l []tick
	for _, file := range k3dReadArchiveLayout(c.Files).Events {
		for _, raw := range k3dArchiveItems(c.Files, file) {
			if ev, ok := k8sParseEvent(raw); ok && opsMS(ev.Last) > 0 {
				if rv := opsRV(raw); rv > 0 {
					l = append(l, tick{rv, opsMS(ev.Last), "the event " + ev.Reason + " on " + ev.Name, true})
				}
			}
		}
	}
	for _, o := range c.Objs {
		if rv, _ := strconv.ParseInt(o.Metadata.ResourceVersion, 10, 64); rv > 0 && o.Created() > 0 && o.Kind != "Event" {
			l = append(l, tick{rv: rv, at: o.Created(), what: opsTimeWho(o)})
		}
	}
	sort.Slice(l, func(i, j int) bool { return l[i].rv < l[j].rv })
	for _, o := range objs {
		rv, _ := strconv.ParseInt(o.Metadata.ResourceVersion, 10, 64)
		i := sort.Search(len(l), func(i int) bool { return l[i].rv >= rv })
		var low, high tick
		for _, x := range l[:i] {
			if x.at > low.at {
				low = x
			}
		}
		for _, x := range l[i:] {
			if x.event && x.rv > rv {
				high = x
				break
			}
		}
		if low.at <= o.Created()+2000 {
			continue // nothing says that it was written after it was made
		}
		m := opsMoment{At: low.at, Lane: r.laneOf(o), Kind: "change", Tone: "change", Trust: opsInferred, Who: opsTimeWho(o), Obj: o.Ref(), From: "object",
			Text: "Replaced in place at or after this moment: its resource version " + o.Metadata.ResourceVersion + " is above that of " + low.what + ", of this time"}
		if high.at >= low.at {
			m.End = high.at
			m.Text += ", and below that of " + high.what
			if d := high.at - low.at; d > opsRunUp { // so wide a stretch is no time
				m.End = 0
			} else if d > 1000 {
				m.Text += ", " + opsTimeSpan(d) + " later"
			}
		}
		m.Cite = r.cite(o, "metadata.resourceVersion", opsTimeWho(o)+" was written again after it was made")
		r.replaced[opsAddr(o)] = true
		r.add(m)
	}
}

// managers: who wrote an object's fields last, where the capture says so.
func (r *opsTimeRead) managers(o *opsObj, lane, who string) {
	if isSystemNamespace(o.Metadata.Namespace) || !(k8sIsDatabaseKind(o.Kind) || slices.Contains([]string{"ConfigMap", "StatefulSet", "Deployment"}, o.Kind)) {
		return
	}
	type write struct {
		by, at string
		fields []string
	}
	var l []write
	file := opsExtraDir + "objects.json"
	if x := r.x.Obj(o.Kind, o.Metadata.Namespace, o.Metadata.Name); x != nil {
		for _, m := range x.Managers {
			if m.Subresource == "" {
				l = append(l, write{m.Manager, m.Time, m.Fields})
			}
		}
	} else {
		file = o.File
		for _, m := range opsList(o.Get("metadata.managedFields")) {
			if opsText1(m["subresource"]) == "" {
				raw, _ := json.Marshal(m["fieldsV1"])
				l = append(l, write{opsText1(m["manager"]), opsText1(m["time"]), opsFieldPaths(raw)})
			}
		}
	}
	born := r.bornOf(o).at
	for _, w := range l {
		at := opsMS(w.at)
		if at == 0 || born == 0 || at <= born+2000 || strings.HasPrefix(w.by, "kube-") {
			continue
		}
		text := "Last written by " + w.by
		var fields []string
		for _, f := range w.fields {
			if !strings.HasPrefix(f, "metadata.") && !strings.HasPrefix(f, "status") {
				fields = append(fields, f)
			}
		}
		if n := len(fields); n > 0 {
			text += ", which holds " + strings.Join(fields[:min(3, n)], ", ")
			if n > 3 {
				text += fmt.Sprintf(" and %d more fields", n-3)
			}
		}
		from := o.Line
		if file != o.File {
			from = r.extraAt[opsAddr(o)]
		}
		ct := r.c.CiteText(file, w.at, who+" was written by "+w.by, max(1, from))
		ct.Obj = o.Ref()
		if o.Kind == "ConfigMap" {
			text = "Replaced in place. " + text
			r.replaced[opsAddr(o)] = true
		}
		r.add(opsMoment{At: at, Lane: lane, Kind: "change", Tone: "change", Text: text, Who: who, Obj: o.Ref(), Cite: &ct, From: "object"})
	}
}
