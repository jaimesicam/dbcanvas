package main

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// opsstill.go: "Is it still true?" The questions a problem's opsTest can be, and how each is answered.
//
// A kind of test says what it looks at (asks: objects and their fields, a log, a certificate's date) and
// what the answer means (judge). The same asks are answered from the capture ("then"), from a running
// cluster, and from what a customer pastes back after running the script made of them (opsstillrun.go,
// opsstillscript.go). So the three cannot disagree about what a value means.
//
// Everything here only reads. No Secret's value is asked for: its name, the names of its keys, and the
// expiry date of a certificate.

// What a check answers.
const (
	stillTrue    = "still"
	stillChanged = "changed"
	stillFixed   = "fixed"
	stillUnknown = "unknown"
)

// stillField is a value to read: a path as opsObj.Get takes it, with [*] for every item of a list, [a.b/c] for
// a key with dots, and | between places of which one is filled.
type stillField struct{ Key, Path string }

// stillAsk is one read-only look.
type stillAsk struct {
	As     string // its name within the test
	Do     string // "" an object or a list; keys | setting | cert | log | disk | db | crash
	Kind   string
	Group  string
	NS     string
	Name   string // "": every object of the kind in the namespace, or the ones Sel picks
	Sel    string
	Each   string // the rows are the items of this list inside the object
	Fields []stillField
	Text   string   // setting: its name; cert: the entry; log: the text
	Mins   int      // log: how far back
	Pods   []string // db, crash: "pod/container/engine"
}

// What came back for an ask.
const (
	stillFound    = "found"
	stillAbsent   = "absent"   // it is not there
	stillNoKind   = "nokind"   // the cluster does not know that kind
	stillRefused  = "refused"  // it could not be read: Why
	stillNotAsked = "notasked" // left out on purpose: Why
)

type stillGot struct {
	State string
	Why   string
	Rows  []map[string]string
}

func (g stillGot) row() map[string]string {
	if len(g.Rows) == 0 {
		return map[string]string{}
	}
	return g.Rows[0]
}
func (g stillGot) gone() bool { return g.State == stillAbsent || g.State == stillNoKind }

type stillGots map[string]stillGot

// stillIn is what a judge reads.
type stillIn struct {
	a      map[string]string
	then   stillGots
	now    stillGots
	thenAt time.Time
	nowAt  time.Time
}

type stillSaid struct{ Answer, Then, Now, Say string }

type stillKind struct {
	need  []string
	what  string // what it looks at; {arg} is filled in
	asks  func(c *opsCase, a map[string]string) []stillAsk
	judge func(in *stillIn) stillSaid
}

func (in *stillIn) ago(t time.Time) string {
	if t.IsZero() || in.nowAt.IsZero() {
		return "at an unknown time"
	}
	if d := in.nowAt.Sub(t); d >= time.Second {
		return whyDur(d) + " ago"
	}
	return "just now"
}

// long is how long something has been so.
func (in *stillIn) long(t time.Time) string { return whyDur(whyMax(time.Second, in.nowAt.Sub(t))) }

// could answers for a look that brought nothing: what is not there, or cannot be read.
func (in *stillIn) could(as, what, then string) (stillSaid, bool) {
	switch g := in.now[as]; g.State {
	case stillFound:
		return stillSaid{}, true
	case stillAbsent, stillNoKind:
		return stillSaid{stillChanged, then, "not there", what + " is not there any more."}, false
	default:
		return stillSaid{stillUnknown, then, "not read", "Cannot tell: " + orDefault(whyTail(g.Why), "there is no answer about "+what) + "."}, false
	}
}

func stillNum(s string) int { n, _ := strconv.Atoi(strings.TrimSpace(s)); return n }

// stillSays joins a value read in the capture, or says it is not in it.
func stillSays(g stillGot, s string) string {
	switch {
	case g.State == stillFound:
		return s
	case g.gone():
		return "not there"
	}
	return "not in the capture"
}

var stillPods = []stillField{{"phase", "status.phase"}, {"reason", "status.reason"}, {"uid", "metadata.uid"}, {"deleting", "metadata.deletionTimestamp"},
	{"ready", "status.conditions[type=Ready].status"}, {"readyAt", "status.conditions[type=Ready].lastTransitionTime"},
	{"sched", "status.conditions[type=PodScheduled].status"}, {"schedWhy", "status.conditions[type=PodScheduled].message"}}
var stillConts = []stillField{{"name", "name"}, {"ready", "ready"}, {"restarts", "restartCount"}, {"wait", "state.waiting.reason"}, {"runs", "state.running.startedAt"},
	{"term", "state.terminated.reason"}, {"termAt", "state.terminated.finishedAt"}, {"last", "lastState.terminated.reason"}, {"lastAt", "lastState.terminated.finishedAt"}}

func stillPodAsks(ns, pod string) []stillAsk {
	return []stillAsk{{As: "pod", Kind: "Pod", NS: ns, Name: pod, Fields: stillPods},
		{As: "cont", Kind: "Pod", NS: ns, Name: pod, Each: "status.containerStatuses", Fields: stillConts},
		{As: "init", Kind: "Pod", NS: ns, Name: pod, Each: "status.initContainerStatuses", Fields: stillConts}}
}

// stillPod is a pod in the words of the page.
type stillPod struct {
	ready    bool
	word     string // CrashLoopBackOff, Unschedulable, "running and ready"
	uid      string
	restarts int
	last     string // the reason of the last exit
	lastAt   time.Time
	runs     time.Time // the container has run since
	readyAt  time.Time
}

var stillWaits = map[string]bool{"PodInitializing": true, "ContainerCreating": true, "": true}

func stillPodOf(g stillGots, container, reason string) stillPod {
	r := g["pod"].row()
	p := stillPod{ready: r["ready"] == "True" && r["deleting"] == "", uid: r["uid"], readyAt: whyTime(r["readyAt"])}
	trouble, waits := "", ""
	for i, rows := range [][]map[string]string{g["init"].Rows, g["cont"].Rows} {
		for _, c := range rows {
			if container != "" && c["name"] != container {
				continue
			}
			w := c["wait"]
			if w == "" && c["ready"] != "true" && !(i == 0 && c["term"] == "Completed") {
				w = c["term"]
			}
			if stillWaits[w] {
				waits = orDefault(waits, w)
			} else if trouble == "" || strings.EqualFold(w, reason) {
				trouble = w
			}
			p.restarts += stillNum(c["restarts"])
			end, at := c["last"], whyTime(c["lastAt"])
			if t := whyTime(c["termAt"]); t.After(at) {
				end, at = c["term"], t
			}
			if at.IsZero() {
				continue
			}
			mine, had := strings.EqualFold(end, reason), strings.EqualFold(p.last, reason)
			if p.lastAt.IsZero() || mine && !had || mine == had && at.After(p.lastAt) {
				p.last, p.lastAt, p.runs = end, at, whyTime(c["runs"])
			}
		}
	}
	switch {
	case r["deleting"] != "":
		p.word = "Terminating"
	case r["sched"] == "False":
		p.word = "Unschedulable"
	case r["phase"] == "Failed" && r["reason"] != "":
		p.word = r["reason"]
	case trouble != "":
		p.word = trouble
	case p.ready:
		p.word = "running and ready"
	case r["phase"] == "Succeeded":
		p.word = "Completed"
	case waits != "":
		p.word = waits
	default:
		p.word = orDefault(strings.ToLower(r["phase"]), "in no known state") + ", not ready"
	}
	return p
}

func (p stillPod) text() string {
	s := p.word
	if p.restarts > 0 {
		s += ", " + whyCount(p.restarts, "restart", "restarts")
	}
	if p.last != "" && !strings.EqualFold(p.last, p.word) {
		s += ", last ended " + p.last
	}
	return s
}

var stillPulls = map[string]bool{"errimagepull": true, "imagepullbackoff": true, "invalidimagename": true, "imageinspecterror": true, "errimageneverpull": true, "registryunavailable": true}
var stillEnds = map[string]bool{"oomkilled": true, "crashloopbackoff": true, "error": true, "starterror": true, "containercannotrun": true, "deadlineexceeded": true}

func stillSameReason(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	return a == b || stillPulls[a] && stillPulls[b]
}

func stillPodReason(in *stillIn) stillSaid {
	reason, name := in.a["reason"], in.a["pod"]
	was, is := stillPodOf(in.then, in.a["container"], reason), stillPodOf(in.now, in.a["container"], reason)
	then := stillSays(in.then["pod"], was.text())
	if s, ok := in.could("pod", "Pod "+name, then); !ok {
		return s
	}
	ends := stillEnds[strings.ToLower(reason)]
	loop := strings.EqualFold(reason, "CrashLoopBackOff") || strings.EqualFold(reason, "Error")
	sameEnd := loop || stillSameReason(is.last, reason)
	more := is.restarts
	if is.uid == was.uid && is.uid != "" {
		more -= was.restarts
	}
	quiet := time.Duration(math.MaxInt64)
	if !is.lastAt.IsZero() {
		quiet = in.nowAt.Sub(is.lastAt)
	}
	count := whyCount(is.restarts, "restart", "restarts")
	lasted := fmt.Sprintf("%s now, %d in the capture; it last ended %s, %s.", count, was.restarts, orDefault(is.last, "for no given reason"), in.ago(is.lastAt))
	said := func(answer, say string) stillSaid { return stillSaid{answer, then, is.text(), say} }
	switch {
	case stillSameReason(is.word, reason) && !is.lastAt.IsZero():
		return said(stillTrue, "It is still "+is.word+": "+lasted)
	case stillSameReason(is.word, reason):
		return said(stillTrue, "It is still "+is.word+".")
	case ends && sameEnd && (strings.EqualFold(is.word, "CrashLoopBackOff") || more > 0 && quiet < time.Hour || quiet < 10*time.Minute):
		return said(stillTrue, "It goes on: "+lasted)
	case !is.ready && is.word != "Completed":
		return said(stillChanged, "It is not "+reason+" now, but "+is.word+".")
	case ends && quiet < time.Hour:
		return said(stillChanged, "It runs now, but it ended ("+orDefault(is.last, "no reason given")+") "+in.ago(is.lastAt)+": too early to call it fixed.")
	case ends && !is.runs.IsZero():
		return said(stillFixed, "It has run for "+in.long(is.runs)+" without ending again.")
	}
	return said(stillFixed, "It is "+is.word+".")
}

func stillPodReady(in *stillIn) stillSaid {
	was, is := stillPodOf(in.then, "", ""), stillPodOf(in.now, "", "")
	then := stillSays(in.then["pod"], was.text())
	if s, ok := in.could("pod", "Pod "+in.a["pod"], then); !ok {
		return s
	}
	switch {
	case is.ready:
		say := "It is ready."
		if !is.readyAt.IsZero() {
			say = "It has been ready for " + in.long(is.readyAt) + "."
		}
		return stillSaid{stillFixed, then, is.text(), say}
	case is.word == "Completed":
		return stillSaid{stillChanged, then, is.text(), "It has finished: it is not meant to be ready."}
	case in.then["pod"].State == stillFound && !was.ready && is.word != was.word:
		return stillSaid{stillTrue, then, is.text(), "It is still not ready: " + is.word + " now, " + was.word + " in the capture."}
	}
	return stillSaid{stillTrue, then, is.text(), "It is still not ready: " + is.word + "."}
}

// ---------------------------------------------------------------- workloads

func stillScaleAsk(a map[string]string) []stillAsk {
	f := []stillField{{"want", "spec.replicas"}, {"ready", "status.readyReplicas"}, {"updated", "status.updatedReplicas"}, {"made", "status.replicas"},
		{"current", "status.currentRevision"}, {"update", "status.updateRevision"}, {"moves", "status.conditions[type=Progressing].reason"}}
	if strings.EqualFold(a["kind"], "DaemonSet") {
		f = []stillField{{"want", "status.desiredNumberScheduled"}, {"ready", "status.numberReady"}, {"updated", "status.updatedNumberScheduled"}, {"made", "status.currentNumberScheduled"}}
	}
	return []stillAsk{{As: "work", Kind: a["kind"], Group: a["group"], NS: a["ns"], Name: a["name"], Fields: f}}
}

func stillShort(in *stillIn) stillSaid {
	text := func(g stillGot) string {
		return fmt.Sprintf("%d of %d ready", stillNum(g.row()["ready"]), stillNum(g.row()["want"]))
	}
	then := stillSays(in.then["work"], text(in.then["work"]))
	if s, ok := in.could("work", in.a["kind"]+" "+in.a["name"], then); !ok {
		return s
	}
	g := in.now["work"]
	want, ready, now := stillNum(g.row()["want"]), stillNum(g.row()["ready"]), text(g)
	switch {
	case want == 0:
		return stillSaid{stillChanged, then, now, "It is scaled to 0 now, so nothing of it runs."}
	case ready >= want:
		return stillSaid{stillFixed, then, now, "All " + strconv.Itoa(want) + " are ready."}
	case now != then && in.then["work"].State == stillFound:
		return stillSaid{stillTrue, then, now, fmt.Sprintf("It is still short: %s now, %s in the capture.", now, then)}
	}
	return stillSaid{stillTrue, then, now, "It is still short: " + now + "."}
}

func stillRollout(in *stillIn) stillSaid {
	read := func(g stillGot) (text string, done bool) {
		r := g.row()
		want, updated := stillNum(r["want"]), stillNum(r["updated"])
		// A StatefulSet that is updated by deleting its pods keeps its old "current" revision, so the count speaks first.
		done = updated >= want && stillNum(r["made"]) <= max(want, updated) || r["current"] != "" && r["current"] == r["update"]
		if r["current"] != "" && r["current"] == r["update"] {
			updated = want
		}
		return fmt.Sprintf("%d of %d on the new revision", updated, want), done
	}
	then, _ := read(in.then["work"])
	then = stillSays(in.then["work"], then)
	if s, ok := in.could("work", in.a["kind"]+" "+in.a["name"], then); !ok {
		return s
	}
	now, done := read(in.now["work"])
	switch {
	case done:
		return stillSaid{stillFixed, then, now, "The rollout is finished."}
	case now != then && in.then["work"].State == stillFound:
		return stillSaid{stillChanged, then, now, "It has moved: " + now + ", and it is not finished."}
	}
	return stillSaid{stillTrue, then, now, "The rollout still stands: " + now + "."}
}

func stillSpread(in *stillIn) stillSaid {
	least := max(2, stillNum(in.a["min"]))
	read := func(g stillGot) (string, int, int) {
		nodes := map[string]bool{}
		for _, r := range g.Rows {
			if r["node"] != "" {
				nodes[r["node"]] = true
			}
		}
		return whyCount(len(g.Rows), "pod", "pods") + " on " + whyCount(len(nodes), "node", "nodes"), len(nodes), len(g.Rows)
	}
	then, _, _ := read(in.then["pods"])
	then = stillSays(in.then["pods"], then)
	if s, ok := in.could("pods", "The pods of "+in.a["name"], then); !ok {
		return s
	}
	now, n, pods := read(in.now["pods"])
	switch {
	case pods == 0:
		return stillSaid{stillChanged, then, now, "It has no pods now."}
	case n >= least:
		return stillSaid{stillFixed, then, now, "Its pods are on " + whyCount(n, "node", "nodes") + " now."}
	}
	if n > 1 {
		return stillSaid{stillTrue, then, now, "Still " + now + "."}
	}
	return stillSaid{stillTrue, then, now, "Still " + now + ": losing it takes all of them."}
}

// ---------------------------------------------------------------- storage, nodes, budgets

func stillClaim(in *stillIn) stillSaid {
	was, is := in.then["claim"].row()["phase"], in.now["claim"].row()["phase"]
	then := stillSays(in.then["claim"], was)
	if s, ok := in.could("claim", "Claim "+in.a["claim"], then); !ok {
		return s
	}
	switch {
	case is == "Bound":
		return stillSaid{stillFixed, then, is, "It is bound to volume " + orDefault(in.now["claim"].row()["volume"], "of its own") + "."}
	case is != was && was != "":
		return stillSaid{stillChanged, then, is, "It is " + opsStateSaid(is) + " now and not " + opsStateSaid(was) + "."}
	}
	return stillSaid{stillTrue, then, is, "It is still " + is + "."}
}

func stillDisk(in *stillIn) stillSaid {
	limit := stillNum(in.a["percent"])
	if limit <= 0 {
		limit = 85
	}
	read := func(g stillGot) (string, float64) {
		u, _ := strconv.ParseFloat(g.row()["used"], 64)
		c, _ := strconv.ParseFloat(g.row()["cap"], 64)
		if c <= 0 {
			return "not measured", -1
		}
		return fmt.Sprintf("%.0f%% of %s", 100*u/c, whyBytes(int64(c))), 100 * u / c
	}
	then, _ := read(in.then["disk"])
	if in.then["disk"].State != stillFound {
		then = "not in the capture"
	}
	if s, ok := in.could("disk", "Claim "+in.a["claim"], then); !ok {
		return s
	}
	now, p := read(in.now["disk"])
	switch {
	case p < 0:
		return stillSaid{stillUnknown, then, now, "Cannot tell: the node does not measure this volume. A pod has to be using it."}
	case p < float64(limit):
		return stillSaid{stillFixed, then, now, fmt.Sprintf("It is %s full, under %d%%.", now, limit)}
	}
	return stillSaid{stillTrue, then, now, "It is still " + now + " full."}
}

func stillNode(in *stillIn) stillSaid {
	typ := in.a["type"]
	read := func(g stillGot) (string, bool) {
		r := g.row()
		if strings.EqualFold(typ, "Unschedulable") {
			if r["cordoned"] == "true" {
				return "cordoned", true
			}
			return "open for pods", false
		}
		s := typ + " is " + orDefault(r["status"], "not said")
		if r["reason"] != "" {
			s += " (" + r["reason"] + ")"
		}
		if strings.EqualFold(typ, "Ready") {
			return s, r["status"] != "True"
		}
		return s, r["status"] != "" && r["status"] != "False"
	}
	then, _ := read(in.then["node"])
	then = stillSays(in.then["node"], then)
	if s, ok := in.could("node", "Node "+in.a["node"], then); !ok {
		return s
	}
	now, bad := read(in.now["node"])
	since := ""
	if at := whyTime(in.now["node"].row()["since"]); !at.IsZero() && !strings.EqualFold(typ, "Unschedulable") {
		since = ", for " + in.long(at)
	}
	if bad {
		return stillSaid{stillTrue, then, now, "Still so: " + now + since + "."}
	}
	return stillSaid{stillFixed, then, now, k8sUpper(now) + since + "."}
}

func stillBudget(in *stillIn) stillSaid {
	text := func(g stillGot) string {
		r := g.row()
		return fmt.Sprintf("%d allowed, %d healthy of %d wanted", stillNum(r["allowed"]), stillNum(r["healthy"]), stillNum(r["desired"]))
	}
	then := stillSays(in.then["budget"], text(in.then["budget"]))
	if s, ok := in.could("budget", "Disruption budget "+in.a["name"], then); !ok {
		return s
	}
	now := text(in.now["budget"])
	if n := stillNum(in.now["budget"].row()["allowed"]); n > 0 {
		return stillSaid{stillFixed, then, now, "It allows " + whyCount(n, "pod", "pods") + " to be moved now."}
	}
	return stillSaid{stillTrue, then, now, "It still allows no pod to be moved: " + now + "."}
}

// ---------------------------------------------------------------- memory

var stillSizeRe = regexp.MustCompile(`(?i)^["']?([\d.]+)\s*([KMGT]?)(i?B)?["']?$`)

// stillBytes reads a database's own way of writing a size. A bare number is bytes, except where the
// setting counts in something else: PostgreSQL's in pages of 8 kB, MongoDB's cache in GB.
func stillBytes(setting, v string) int64 {
	m := stillSizeRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return 0
	}
	f, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	if m[2] == "" && m[3] == "" {
		switch s := strings.ToLower(setting); {
		case strings.Contains(s, "shared_buffers"):
			f *= 8192
		case strings.HasSuffix(s, "sizegb"):
			f *= 1 << 30
		}
	}
	for i := strings.Index(" KMGT", strings.ToUpper(m[2])); i > 0 && m[2] != ""; i-- {
		f *= 1024
	}
	return int64(f)
}

// stillValue is what follows the = or : of a line of configuration.
func stillValue(line string) string {
	i := strings.IndexAny(line, "=:")
	if i < 0 {
		return ""
	}
	v, _, _ := strings.Cut(line[i+1:], "#")
	return strings.Trim(strings.TrimSpace(v), `"',`)
}

func stillMemory(in *stillIn) stillSaid {
	share, _ := strconv.ParseFloat(in.a["share"], 64)
	if share <= 0 {
		share = 0.75
	}
	setting := in.a["setting"]
	read := func(g stillGots) (text string, set, limit int64, fresh bool) {
		limit = k8sBytes(g["work"].row()["limit"])
		set, _ = strconv.ParseInt(in.a["bytes"], 10, 64)
		for as, s := range g {
			if !strings.HasPrefix(as, "set") {
				continue
			}
			lines := strings.Split(strings.TrimSpace(s.row()["line"]), "\n")
			if b := stillBytes(setting, stillValue(lines[len(lines)-1])); b > 0 {
				set, fresh = b, true
			}
		}
		l := "no memory limit"
		if limit > 0 {
			l = "a limit of " + whyBytes(limit)
		}
		return setting + " " + whyBytes(set) + ", " + l, set, limit, fresh
	}
	then, wasSet, wasLimit, wasFresh := read(in.then)
	then = stillSays(in.then["work"], then)
	if s, ok := in.could("work", in.a["kind"]+" "+in.a["name"], then); !ok {
		return s
	}
	now, set, limit, fresh := read(in.now)
	unset, from := wasFresh && !fresh, ""
	for as, g := range in.now {
		unset = unset && (!strings.HasPrefix(as, "set") || g.State == stillFound || g.gone())
	}
	if unset {
		return stillSaid{stillFixed, then, strings.Replace(now, whyBytes(set), "not set", 1), setting + " is not set any more, so the database sizes it itself."}
	}
	if !fresh {
		from = " The setting is the one read in the capture."
	}
	switch {
	case set <= 0:
		return stillSaid{stillUnknown, then, now, "Cannot tell: the size of " + setting + " is not known."}
	case limit <= 0:
		return stillSaid{stillChanged, then, now, "Container " + in.a["container"] + " has no memory limit now, so nothing holds it to one." + from}
	case float64(set) < share*float64(limit):
		return stillSaid{stillFixed, then, now, fmt.Sprintf("%s is %d%% of the limit now.%s", setting, 100*set/limit, from)}
	}
	say := fmt.Sprintf("%s still asks for %d%% of the limit.", setting, 100*set/limit)
	if in.then["work"].State == stillFound && (set != wasSet || limit != wasLimit) {
		say = fmt.Sprintf("The figures changed, and %s is still %d%% of the limit.", setting, 100*set/limit)
	}
	return stillSaid{stillTrue, then, now, say + from}
}

// ---------------------------------------------------------------- Secrets, images, certificates

func stillSecret(in *stillIn) stillSaid {
	key, name := in.a["key"], in.a["name"]
	text := func(g stillGots) string {
		if g["secret"].State == stillFound && key != "" && g["keys"].State == stillFound && !slices.Contains(strings.Fields(g["keys"].row()["keys"]), key) {
			return "there, without the key " + key
		}
		return stillSays(g["secret"], "there")
	}
	then, now := text(in.then), text(in.now)
	switch g := in.now["secret"]; {
	case g.gone():
		return stillSaid{stillTrue, then, now, "Secret " + name + " is still not there."}
	case g.State != stillFound:
		s, _ := in.could("secret", "Secret "+name, then)
		return s
	case now != "there":
		return stillSaid{stillChanged, then, now, "Secret " + name + " is there, and has no key " + key + "."}
	}
	since := ""
	if at := whyTime(in.now["secret"].row()["created"]); !at.IsZero() {
		since = ", made " + in.ago(at)
	}
	return stillSaid{stillFixed, then, now, "Secret " + name + " is there" + since + "."}
}

func stillObject(in *stillIn) stillSaid {
	what := in.a["kind"] + " " + in.a["name"]
	then := stillSays(in.then["obj"], "there")
	g, gone := in.now["obj"], in.a["want"] == "absent"
	switch {
	case !g.gone() && g.State != stillFound:
		s, _ := in.could("obj", what, then)
		return s
	case g.State == stillFound && gone:
		return stillSaid{stillTrue, then, "there", what + " is still there."}
	case g.State == stillFound:
		return stillSaid{stillFixed, then, "there", what + " is there now."}
	case gone:
		return stillSaid{stillFixed, then, "not there", what + " is gone."}
	case g.State == stillNoKind:
		return stillSaid{stillTrue, then, "not there", "This cluster does not know the kind " + in.a["kind"] + "."}
	}
	return stillSaid{stillTrue, then, "not there", what + " is still not there."}
}

func stillImage(in *stillIn) stillSaid {
	image := in.a["image"]
	short := func(s string) string { return s[strings.LastIndexByte(s, '/')+1:] }
	type seen struct{ failing, pulled, waiting, other []string }
	read := func(g stillGots) (s seen) {
		for _, r := range g["pods"].Rows {
			images := strings.Fields(r["images"] + " " + r["inits"])
			failing := false
			for _, w := range strings.Fields(r["wait"] + " " + r["iwait"]) {
				failing = failing || stillPulls[strings.ToLower(w)]
			}
			mine := slices.Contains(images, image)
			if failing && mine && len(images) > 1 && r["why"]+r["iwhy"] != "" && !strings.Contains(r["why"]+r["iwhy"], image) {
				mine, failing = true, false // another image of the same pod
			}
			switch {
			case mine && failing:
				s.failing = append(s.failing, r["name"])
			case failing:
				s.other = append(s.other, r["name"])
			case mine && (r["ready"] == "True" || r["phase"] == "Running" || r["phase"] == "Succeeded"):
				s.pulled = append(s.pulled, r["name"])
			case mine:
				s.waiting = append(s.waiting, r["name"])
			}
		}
		return s
	}
	text := func(s seen) string {
		switch {
		case len(s.failing) > 0:
			return "not pulled by " + whyList(s.failing, 3)
		case len(s.pulled) > 0:
			return "pulled by " + whyList(s.pulled, 3)
		case len(s.waiting) > 0:
			return whyList(s.waiting, 3) + " waiting"
		}
		return "no pod asks for it"
	}
	then := stillSays(in.then["pods"], text(read(in.then)))
	if s, ok := in.could("pods", "The namespace "+in.a["ns"], then); !ok {
		return s
	}
	s := read(in.now)
	now := text(s)
	asks := in.now["work"].row()["images"]
	moved := in.now["work"].State == stillFound && !slices.Contains(strings.Fields(asks), image)
	switch {
	case len(s.failing) > 0 && moved:
		return stillSaid{stillChanged, then, now, in.a["name"] + " asks for another image now, and " + whyList(s.failing, 3) + " still waits for the old one."}
	case len(s.failing) > 0:
		return stillSaid{stillTrue, then, now, short(image) + " still cannot be pulled by " + whyList(s.failing, 3) + "."}
	case len(s.other) > 0:
		return stillSaid{stillChanged, then, now, "Another image cannot be pulled now, by " + whyList(s.other, 3) + "."}
	case len(s.pulled) > 0:
		return stillSaid{stillFixed, then, now, short(image) + " was pulled: " + whyList(s.pulled, 3) + whyRuns(len(s.pulled)) + " with it."}
	case moved:
		return stillSaid{stillFixed, then, now, in.a["name"] + " asks for another image now, and no pod fails to pull."}
	}
	return stillSaid{stillChanged, then, now, k8sUpper(now) + ": nothing shows yet whether it can be pulled."}
}

func whyRuns(n int) string {
	if n == 1 {
		return " runs"
	}
	return " run"
}

// stillDate reads the ways openssl and Go write a certificate's end.
func stillDate(s string) time.Time {
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "notAfter="))
	for _, f := range []string{"Jan _2 15:04:05 2006 MST", "Jan 2 15:04:05 2006 MST", time.RFC3339} {
		if t, err := time.Parse(f, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func stillCert(in *stillIn) stillSaid {
	least := 30
	if in.a["days"] != "" { // 0: only an expired one counts
		least = stillNum(in.a["days"])
	}
	read := func(g stillGot, at time.Time) (string, time.Time, int) {
		end := stillDate(g.row()["notAfter"])
		if end.IsZero() {
			return "no date", end, 0
		}
		d := int(math.Floor(end.Sub(at).Hours() / 24))
		if d < -1 {
			return "expired " + whyCount(-d-1, "day", "days") + " ago", end, d
		}
		if d < 0 {
			return "expired less than a day ago", end, d
		}
		return whyCount(d, "day", "days") + " left", end, d
	}
	then, was, _ := read(in.then["cert"], in.thenAt)
	then = stillSays(in.then["cert"], then)
	if s, ok := in.could("cert", "Secret "+in.a["secret"], then); !ok {
		return s
	}
	now, end, days := read(in.now["cert"], in.nowAt)
	renews, issuer := "", in.a["issuer"]
	if issuer != "" {
		switch g := in.now["issuer"]; {
		case g.State == stillFound && g.row()["ready"] == "True":
			renews = "yes"
		case g.State == stillFound:
			renews = "Issuer " + issuer + " is there and not ready."
		case g.gone():
			renews = "Issuer " + issuer + " is not there."
		}
	}
	switch {
	case end.IsZero():
		return stillSaid{stillUnknown, then, now, "Cannot tell: Secret " + in.a["secret"] + " has no certificate under " + orDefault(in.a["entry"], "tls.crt") + "."}
	case days >= least:
		say := "It is good for " + whyCount(days, "day", "days") + "."
		if !was.IsZero() && end.After(was) {
			say = "It was renewed: good for " + whyCount(days, "day", "days") + "."
		}
		return stillSaid{stillFixed, then, now, say}
	case days >= 0 && renews == "yes":
		return stillSaid{stillFixed, then, now + ", its issuer is ready", "Issuer " + issuer + " is there and ready, so it will be renewed: " + now + "."}
	case !was.IsZero() && end.After(was):
		return stillSaid{stillChanged, then, now, "It was renewed, for a short time only: " + now + "."}
	}
	say := "Not renewed: " + now + "."
	if renews != "" && renews != "yes" {
		say += " " + renews
	}
	return stillSaid{stillTrue, then, now, say}
}

// ---------------------------------------------------------------- custom resources

var stillGoodStates = map[string]bool{"ready": true, "cluster in healthy state": true, "succeeded": true, "completed": true, "healthy": true}

func stillState(in *stillIn) stillSaid {
	read := func(g stillGot) (word, msg string) {
		r := g.row()
		word = firstNonEmpty(r["state"], r["status"], r["phase"])
		if word == "" && r["inst"] != "" { // Crunchy's says no state, only counts
			want, ready := 0, 0
			for _, n := range strings.Fields(r["inst"]) {
				want += stillNum(n)
			}
			for _, n := range strings.Fields(r["instReady"]) {
				ready += stillNum(n)
			}
			if word = fmt.Sprintf("%d of %d instances ready", ready, want); ready >= want && want > 0 {
				word = "ready"
			}
		}
		msg = strings.TrimSpace(firstNonEmpty(r["message"], r["messages"]))
		var list []string // kubectl prints a list as JSON
		if json.Unmarshal([]byte(msg), &list) == nil {
			for i := range list {
				list[i] = strings.Trim(list[i], " ;")
			}
			msg = strings.Join(list, "; ")
		}
		return word, whyCut(msg, 160)
	}
	what := in.a["kind"] + " " + in.a["name"]
	was, _ := read(in.then["cr"])
	then := stillSays(in.then["cr"], orDefault(was, "no state"))
	if s, ok := in.could("cr", what, then); !ok {
		return s
	}
	is, msg := read(in.now["cr"])
	if msg != "" {
		msg = " It says: " + strings.TrimSuffix(msg, ".") + "."
	}
	switch {
	case is == "":
		return stillSaid{stillUnknown, then, "no state", "Cannot tell: " + what + " gives no state. Its operator has not written one."}
	case stillGoodStates[strings.ToLower(is)]:
		return stillSaid{stillFixed, then, is, "It is " + opsStateSaid(is) + "."}
	case was != "" && !strings.EqualFold(is, was):
		return stillSaid{stillChanged, then, is, "It is " + opsStateSaid(is) + " now and not " + opsStateSaid(was) + "." + msg}
	}
	return stillSaid{stillTrue, then, is, "It is still " + opsStateSaid(is) + "." + msg}
}

func stillFieldIs(in *stillIn) stillSaid {
	is := func(v, list string) bool {
		for _, w := range strings.Split(list, "|") {
			if w == "-" && v == "" || w != "-" && strings.EqualFold(v, w) {
				return true
			}
		}
		return false
	}
	show := func(v string) string { return whyCut(orDefault(v, "not set"), 120) }
	was, now := in.then["cr"].row()["value"], in.now["cr"].row()["value"]
	then, p := stillSays(in.then["cr"], show(was)), in.a["path"]
	if s, ok := in.could("cr", in.a["kind"]+" "+in.a["name"], then); !ok {
		return s
	}
	bad := now == was
	if in.a["bad"] != "" {
		bad = is(now, in.a["bad"])
	} else if in.a["good"] != "" {
		bad = !is(now, in.a["good"])
	}
	switch {
	case bad && now != was && in.then["cr"].State == stillFound:
		return stillSaid{stillTrue, then, show(now), p + " is " + show(now) + " now, which is no better."}
	case bad:
		return stillSaid{stillTrue, then, show(now), p + " is still " + show(now) + "."}
	case in.a["bad"] == "" && in.a["good"] == "":
		return stillSaid{stillChanged, then, show(now), p + " is " + show(now) + " now and not " + show(was) + "."}
	}
	return stillSaid{stillFixed, then, show(now), p + " is " + show(now) + " now."}
}

// ---------------------------------------------------------------- backups and jobs

func stillBackup(in *stillIn) stillSaid {
	type runs struct {
		ok, last         map[string]string
		okAt, lastAt     time.Time
		n                int
		lastOK, lastRuns bool
		names            map[string]bool
	}
	begun := func(r map[string]string) time.Time { // the collector leaves out when an object was made
		if t := whyTime(r["created"]); !t.IsZero() {
			return t
		}
		return whyTime(r["start"])
	}
	at := func(r map[string]string) time.Time {
		if t := whyTime(strings.Fields(r["done"] + " -")[0]); !t.IsZero() {
			return t
		}
		return begun(r)
	}
	good := func(r map[string]string) bool {
		s := strings.ToLower(strings.TrimSpace(r["state"]))
		return s == "succeeded" || s == "ready" || s == "completed"
	}
	read := func(g stillGot) (s runs) {
		rows := []map[string]string{}
		for _, r := range g.Rows {
			if cl := in.a["cluster"]; cl == "" || strings.TrimSpace(r["cluster"]) == "" || slices.Contains(strings.Fields(r["cluster"]), cl) {
				rows = append(rows, r)
			}
		}
		if sch := in.a["schedule"]; sch != "" { // only where the operator says which schedule asked for a run
			named := slices.DeleteFunc(slices.Clone(rows), func(r map[string]string) bool { return !slices.Contains(strings.Fields(r["by"]), sch) })
			if len(named) > 0 {
				rows = named
			}
		}
		s.n, s.names = len(rows), map[string]bool{}
		for _, r := range rows {
			s.names[r["name"]] = true
			if t := at(r); good(r) && t.After(s.okAt) {
				s.ok, s.okAt = r, t
			}
			if t := begun(r); s.last == nil || t.After(s.lastAt) {
				s.last, s.lastAt = r, t
			}
		}
		s.lastOK = s.last != nil && good(s.last)
		s.lastRuns = s.last != nil && (backupRunning(s.last["state"]) || s.last["state"] == "")
		return s
	}
	text := func(s runs, now time.Time) string {
		if s.ok == nil {
			return "none of " + whyCount(s.n, "backup", "backups") + " succeeded"
		}
		return "last success " + whyDur(whyMax(time.Second, now.Sub(s.okAt))) + " before"
	}
	was, is := read(in.then["runs"]), read(in.now["runs"])
	then := stillSays(in.then["runs"], text(was, in.thenAt)+" the capture")
	if was.ok == nil && in.then["runs"].State == stillFound {
		then = text(was, in.thenAt)
	}
	if s, ok := in.could("runs", "The kind "+in.a["kind"], then); !ok {
		return s
	}
	now := "none of " + whyCount(is.n, "backup", "backups") + " succeeded"
	if is.ok != nil {
		now = "last success " + in.ago(is.okAt)
	}
	hours := stillNum(in.a["hours"])
	stale := hours > 0 && is.ok != nil && in.nowAt.Sub(is.okAt) > time.Duration(hours)*time.Hour
	newer := is.ok != nil && is.okAt.After(was.okAt)
	last, ran := "", is.last != nil && !was.names[is.last["name"]] // ran: something was tried since the capture
	if is.last != nil {
		last = "the newest, " + is.last["name"] + ", is " + orDefault(strings.TrimSpace(is.last["state"]), "without a state")
	}
	secret := ""
	if name := in.a["secret"]; name != "" && in.now["secret"].State == stillFound && in.then["secret"].State != stillFound {
		secret = "Secret " + name + " is there now"
		if t := whyTime(in.now["secret"].row()["created"]); !t.IsZero() {
			secret += ", made " + in.ago(t)
		}
	}
	switch {
	case is.ok != nil && !stale && (newer || is.lastOK) && !(is.last != nil && backupFailed(is.last["state"])):
		return stillSaid{stillFixed, then, now, "Backup " + is.ok["name"] + " succeeded " + in.ago(is.okAt) + "."}
	case newer && !stale:
		return stillSaid{stillChanged, then, now, "Backup " + is.ok["name"] + " succeeded " + in.ago(is.okAt) + ", but " + last + "."}
	case is.lastRuns && ran:
		return stillSaid{stillChanged, then, now, "A backup is running: " + last + "."}
	case secret != "" && !ran:
		return stillSaid{stillChanged, then, now, secret + ", and no backup has run yet."}
	case is.n == 0:
		return stillSaid{stillTrue, then, now, "There is still no backup at all."}
	case stale:
		return stillSaid{stillTrue, then, now, fmt.Sprintf("The last success is %s, more than %d h.", in.ago(is.okAt), hours)}
	}
	say := "No backup has succeeded since the capture"
	if was.ok == nil && is.ok == nil {
		say = "No backup has succeeded yet"
	}
	return stillSaid{stillTrue, then, now, say + ": " + last + "."}
}

func stillJob(in *stillIn) stillSaid {
	read := func(g stillGot) string {
		r := g.row()
		switch {
		case r["complete"] == "True":
			return "complete"
		case r["failed"] == "True":
			return "failed"
		case stillNum(r["active"]) > 0 && stillNum(r["tries"]) > 0:
			return "running, " + whyCount(stillNum(r["tries"]), "try", "tries") + " failed"
		case stillNum(r["active"]) > 0:
			return "running"
		}
		return "not started"
	}
	was, now := read(in.then["job"]), read(in.now["job"])
	then := stillSays(in.then["job"], was)
	if s, ok := in.could("job", "Job "+in.a["name"], then); !ok {
		return s
	}
	switch {
	case now == "complete":
		return stillSaid{stillFixed, then, now, "It is complete."}
	case now != was && in.then["job"].State == stillFound:
		return stillSaid{stillChanged, then, now, "It is " + now + " now; it was " + was + "."}
	case now == "failed" && in.now["job"].row()["why"] != "":
		return stillSaid{stillTrue, then, now, "It has failed (" + in.now["job"].row()["why"] + ") and will not be tried again."}
	}
	return stillSaid{stillTrue, then, now, "It is still " + now + "."}
}

// ---------------------------------------------------------------- the operator's log

func stillLog(in *stillIn) stillSaid {
	then := "not in the capture"
	if g := in.then["log"]; g.State == stillFound {
		then = whyCount(stillNum(g.row()["count"]), "time", "times") + " in the log"
	}
	name := in.a["name"]
	if s, ok := in.could("work", "Deployment "+name, then); !ok && in.now["work"].gone() {
		return s
	}
	if w := in.now["work"]; w.State == stillFound && stillNum(w.row()["ready"]) == 0 {
		return stillSaid{stillChanged, then, "the operator is down", "Deployment " + name + " has no ready pod, so the operator says nothing now."}
	}
	if s, ok := in.could("log", "The log of "+name, then); !ok {
		return s
	}
	mins := stillMins(in.a)
	n := stillNum(in.now["log"].row()["count"])
	now := fmt.Sprintf("%s in %d min", whyCount(n, "time", "times"), mins)
	if n == 0 {
		return stillSaid{stillFixed, then, now, fmt.Sprintf("The operator has not logged it in the last %d min.", mins)}
	}
	last := ""
	if t := whyTime(in.now["log"].row()["last"]); !t.IsZero() {
		last = ", last " + in.ago(t)
	}
	return stillSaid{stillTrue, then, now, "The operator logged it " + now + last + "."}
}

func stillMins(a map[string]string) int {
	if n := stillNum(a["minutes"]); n > 0 && n <= 24*60 {
		return n
	}
	return 30
}

// ---------------------------------------------------------------- the database's own word

// stillCrashed is what a member of a fully crashed PXC cluster ends its log with, while it waits for
// somebody to say which one to start from. Its pod is ready all that time.
const stillCrashed = "FULL_PXC_CLUSTER_CRASH"

// stillNoServer says that the client ran and found no server, which is an answer; a refused exec is none.
func stillNoServer(err string) bool {
	return strings.Contains(err, "ERROR 200") || strings.Contains(err, "Can't connect")
}

// stillMembers reads who serves: from the databases where they were asked, else from readiness.
func stillMembers(g stillGots, serves func(map[string]string) bool) (n, all int, asked bool, bad []string) {
	all = len(g["pods"].Rows)
	if g["db"].State == stillFound {
		ok, answered := 0, 0
		for _, r := range g["db"].Rows {
			if r["err"] == "" || stillNoServer(r["err"]) {
				answered++
			}
			if r["err"] == "" && serves(r) {
				ok++
			} else {
				bad = append(bad, r["name"])
			}
		}
		if answered > 0 {
			return ok, max(all, len(g["db"].Rows)), true, bad
		}
	}
	bad = nil
	waits := map[string]bool{}
	for _, r := range g["crash"].Rows {
		waits[r["name"]] = stillNum(r["waits"]) > 0
	}
	for _, r := range g["pods"].Rows {
		if r["ready"] == "True" && !waits[r["name"]] {
			n++
		} else {
			bad = append(bad, r["name"])
		}
	}
	return n, all, false, bad
}

func stillGalera(in *stillIn) stillSaid {
	in1 := func(r map[string]string) bool {
		s := strings.ToLower(r["state"])
		for _, w := range []string{"waiting", "down", "stopped", "crash"} { // the page's own words for a member that does not run
			if strings.Contains(s, w) {
				return false
			}
		}
		return s != "" && !strings.HasPrefix(s, "not in the cluster") && !strings.HasPrefix(s, "initialized") && !strings.HasPrefix(s, "disconnected")
	}
	read := func(g stillGots) (string, int, int, bool, []string) {
		n, all, asked, bad := stillMembers(g, in1)
		word := " in the primary component"
		if !asked {
			if word = " ready"; strings.Contains(fmt.Sprint(g["crash"].Rows), "waits:1") {
				word = " ready and not waiting after a full crash"
			}
		}
		return fmt.Sprintf("%d of %d%s", n, all, word), n, all, asked, bad
	}
	then, was, had, thenAsked, _ := read(in.then)
	if !thenAsked && had > 0 { // readiness alone does not tell: the problem is that none of them served
		then, was = fmt.Sprintf("0 of %d in the primary component", had), 0
	}
	then = stillSays(in.then["pods"], then)
	if s, ok := in.could("pods", "The members of "+in.a["cluster"], then); !ok {
		return s
	}
	now, n, all, asked, bad := read(in.now)
	how := ""
	if !asked { // the operator's readiness check asks wsrep for this, but not after a crash of all members
		how = " Read from the pods: a member is ready while it is in the primary component, and also while it waits after a full crash, which its log says."
	}
	switch {
	case all == 0:
		return stillSaid{stillChanged, then, now, "The cluster has no database pods now."}
	case !asked && n > 0 && len(in.now["crash"].Rows) < all:
		return stillSaid{stillUnknown, then, now, "Cannot tell: the pods are ready, and so they are while they wait after a full crash. Neither the databases nor their logs could be read."}
	case n == all:
		return stillSaid{stillFixed, then, now, "All " + whyCount(n, "member", "members") + " serve." + how}
	case n == 0:
		return stillSaid{stillTrue, then, now, "Still no member serves: " + now + "." + how}
	case n == was:
		return stillSaid{stillTrue, then, now, "Still " + now + "; not " + whyList(bad, 3) + "." + how}
	}
	return stillSaid{stillChanged, then, now, k8sUpper(now) + "; not " + whyList(bad, 3) + "." + how}
}

func stillPrimary(in *stillIn) stillSaid {
	// "" with known false: nobody could say.
	read := func(g stillGots) (name string, known bool) {
		if g["db"].State == stillFound {
			for _, r := range g["db"].Rows {
				known = known || r["err"] == ""
				if r["role"] == "primary" {
					return r["name"], true
				}
			}
		}
		if known {
			return "", true
		}
		labels := false
		for _, r := range g["pods"].Rows {
			w := strings.ToLower(strings.TrimSpace(r["role"] + r["is"]))
			labels = labels || w != ""
			if (w == "primary" || w == "master" || w == "true") && r["ready"] == "True" {
				return r["name"], true
			}
		}
		down := len(g["pods"].Rows) > 0
		for _, r := range g["pods"].Rows {
			down = down && r["ready"] != "True"
		}
		return "", labels || down
	}
	say := func(name string, known bool) string {
		switch {
		case name != "":
			return name
		case known:
			return "no primary"
		}
		return "not known"
	}
	then := stillSays(in.then["pods"], say(read(in.then)))
	if s, ok := in.could("pods", "The members of "+in.a["cluster"], then); !ok {
		return s
	}
	name, known := read(in.now)
	switch {
	case name != "":
		return stillSaid{stillFixed, then, name, name + " is the primary."}
	case len(in.now["pods"].Rows) == 0:
		return stillSaid{stillChanged, then, "no pods", "The cluster has no database pods now."}
	case known:
		return stillSaid{stillTrue, then, "no primary", "Still no member is the primary."}
	}
	return stillSaid{stillUnknown, then, "not known", "Cannot tell: only the databases can say which of them is the primary, and they were not asked or did not answer."}
}

func stillMember(in *stillIn) stillSaid {
	read := func(g stillGots) (text string, ok, known bool) {
		if len(g["db"].Rows) == 0 || g["db"].State != stillFound {
			return "not asked", false, false
		}
		r := g["db"].row()
		if r["err"] != "" {
			return "no answer", false, false
		}
		parts := []string{}
		for _, k := range []string{"role", "state", "lag"} {
			if r[k] != "" {
				parts = append(parts, r[k])
			}
		}
		text = strings.Join(parts, ", ")
		st := strings.ToLower(r["state"])
		serves := st == "" || st == "synced" || st == "online" || st == "streaming" || st == "primary" || st == "secondary" || strings.HasPrefix(st, "donor")
		return text, serves && r["role"] != "" && r["lag"] != "replication stopped" && !strings.HasSuffix(r["lag"], "behind"), true
	}
	was, wasOK, wasKnown := read(in.then)
	then := was
	if !wasKnown {
		then = "not in the capture"
	}
	if s, ok := in.could("pod", "Pod "+in.a["pod"], then); !ok {
		return s
	}
	now, ok, known := read(in.now)
	pod := stillPodOf(in.now, "", "")
	switch {
	case !known && !pod.ready:
		return stillSaid{stillTrue, then, pod.text(), "It does not serve: the pod is " + pod.word + "."}
	case !known:
		why := "its database was not asked"
		if e := in.now["db"].row()["err"]; e != "" {
			why = "its database did not answer: " + strings.TrimSuffix(e, ".")
		} else if w := in.now["db"].Why; w != "" {
			why += ": " + whyTail(w)
		}
		return stillSaid{stillUnknown, then, now, "Cannot tell: the pod is ready, and " + why + "."}
	case ok:
		return stillSaid{stillFixed, then, now, "It serves: " + now + "."}
	case !wasKnown || wasOK: // the capture's word for it was no reason to doubt the problem
		return stillSaid{stillTrue, then, now, "It does not serve: the database says " + now + "."}
	case now != was:
		return stillSaid{stillChanged, then, now, "The database says " + now + " now; it said " + was + "."}
	}
	return stillSaid{stillTrue, then, now, "The database still says " + now + "."}
}

// ---------------------------------------------------------------- the registry

var stillImages = []stillField{{"name", "metadata.name"}, {"phase", "status.phase"}, {"ready", "status.conditions[type=Ready].status"},
	{"images", "spec.containers[*].image"}, {"inits", "spec.initContainers[*].image"},
	{"wait", "status.containerStatuses[*].state.waiting.reason"}, {"iwait", "status.initContainerStatuses[*].state.waiting.reason"},
	{"why", "status.containerStatuses[*].state.waiting.message"}, {"iwhy", "status.initContainerStatuses[*].state.waiting.message"}}

var stillMemberFields = []stillField{{"name", "metadata.name"}, {"phase", "status.phase"}, {"ready", "status.conditions[type=Ready].status"},
	{"role", "metadata.labels[postgres-operator.crunchydata.com/role]"}, {"is", "metadata.labels[mysql.percona.com/primary]"}}

func stillObjAsk(as string, a map[string]string, f ...stillField) stillAsk {
	return stillAsk{As: as, Kind: a["kind"], Group: a["group"], NS: a["ns"], Name: a["name"], Fields: append([]stillField{{"uid", "metadata.uid"}, {"created", "metadata.creationTimestamp"}}, f...)}
}

func stillSecretAsk(ns, name string) stillAsk {
	return stillAsk{As: "secret", Kind: "Secret", NS: ns, Name: name, Fields: []stillField{{"created", "metadata.creationTimestamp"}}}
}

var stillKinds map[string]stillKind

func init() { // the asks of one kind are used by another
	stillKinds = map[string]stillKind{
		"pod-reason": {need: []string{"ns", "pod", "reason"}, what: "the containers of pod {pod}, their restarts and how they last ended", judge: stillPodReason,
			asks: func(_ *opsCase, a map[string]string) []stillAsk { return stillPodAsks(a["ns"], a["pod"]) }},
		"pod-ready": {need: []string{"ns", "pod"}, what: "whether pod {pod} is ready", judge: stillPodReady,
			asks: func(_ *opsCase, a map[string]string) []stillAsk { return stillPodAsks(a["ns"], a["pod"]) }},
		"workload-short": {need: []string{"kind", "ns", "name"}, what: "how many pods of {kind} {name} are ready", judge: stillShort,
			asks: func(_ *opsCase, a map[string]string) []stillAsk { return stillScaleAsk(a) }},
		"rollout-stuck": {need: []string{"kind", "ns", "name"}, what: "how many pods of {kind} {name} are on the new revision", judge: stillRollout,
			asks: func(_ *opsCase, a map[string]string) []stillAsk { return stillScaleAsk(a) }},
		"nodes-used": {need: []string{"kind", "ns", "name"}, what: "the nodes the pods of {name} are on", judge: stillSpread,
			asks: func(c *opsCase, a map[string]string) []stillAsk {
				return []stillAsk{{As: "pods", Kind: "Pod", NS: a["ns"], Sel: stillSelector(c, a), Fields: []stillField{{"name", "metadata.name"}, {"node", "spec.nodeName"}}}}
			}},
		"claim-phase": {need: []string{"ns", "claim"}, what: "whether claim {claim} is bound", judge: stillClaim,
			asks: func(_ *opsCase, a map[string]string) []stillAsk {
				return []stillAsk{{As: "claim", Kind: "PersistentVolumeClaim", NS: a["ns"], Name: a["claim"], Fields: []stillField{{"phase", "status.phase"}, {"volume", "spec.volumeName"}}}}
			}},
		"disk-use": {need: []string{"ns", "claim"}, what: "how full the volume of claim {claim} is, as its node measures it", judge: stillDisk,
			asks: func(_ *opsCase, a map[string]string) []stillAsk {
				return []stillAsk{{As: "disk", Do: "disk", Kind: "PersistentVolumeClaim", NS: a["ns"], Name: a["claim"]}}
			}},
		"node-condition": {need: []string{"node", "type"}, what: "{type} of node {node}", judge: stillNode,
			asks: func(_ *opsCase, a map[string]string) []stillAsk {
				cond := "status.conditions[type=" + a["type"] + "]."
				return []stillAsk{{As: "node", Kind: "Node", Name: a["node"], Fields: []stillField{{"cordoned", "spec.unschedulable"}, {"status", cond + "status"}, {"reason", cond + "reason"}, {"since", cond + "lastTransitionTime"}}}}
			}},
		"budget-disruptions": {need: []string{"ns", "name"}, what: "how many pods disruption budget {name} allows to move", judge: stillBudget,
			asks: func(_ *opsCase, a map[string]string) []stillAsk {
				return []stillAsk{{As: "budget", Kind: "PodDisruptionBudget", NS: a["ns"], Name: a["name"], Fields: []stillField{{"allowed", "status.disruptionsAllowed"}, {"healthy", "status.currentHealthy"}, {"desired", "status.desiredHealthy"}}}}
			}},
		"memory-limit-against-setting": {need: []string{"kind", "ns", "name", "container", "setting"}, what: "{setting} against the memory limit of container {container}", judge: stillMemory,
			asks: func(_ *opsCase, a map[string]string) []stillAsk {
				at := "spec.template.spec.containers"
				if strings.EqualFold(a["kind"], "Pod") {
					at = "spec.containers"
				}
				out := []stillAsk{stillObjAsk("work", a, stillField{"limit", at + "[name=" + a["container"] + "].resources.limits.memory"})}
				for i, n := range strings.Split(a["config"], ",") {
					if n = strings.TrimSpace(n); n != "" {
						out = append(out, stillAsk{As: "set" + strconv.Itoa(i), Do: "setting", Kind: "ConfigMap", NS: a["ns"], Name: n, Text: a["setting"]})
					}
				}
				return out
			}},
		"secret-exists": {need: []string{"ns", "name"}, what: "whether Secret {name} is there (its name, never its value)", judge: stillSecret,
			asks: func(_ *opsCase, a map[string]string) []stillAsk {
				out := []stillAsk{stillSecretAsk(a["ns"], a["name"])}
				if a["key"] != "" {
					out = append(out, stillAsk{As: "keys", Do: "keys", Kind: "Secret", NS: a["ns"], Name: a["name"]})
				}
				return out
			}},
		"object-exists": {need: []string{"kind", "name"}, what: "whether {kind} {name} is there", judge: stillObject,
			asks: func(_ *opsCase, a map[string]string) []stillAsk { return []stillAsk{stillObjAsk("obj", a)} }},
		"image-pullable": {need: []string{"ns", "image"}, what: "whether the pods that need {image} have it", judge: stillImage,
			asks: func(_ *opsCase, a map[string]string) []stillAsk {
				out := []stillAsk{{As: "pods", Kind: "Pod", NS: a["ns"], Fields: stillImages}}
				if a["kind"] != "" && a["name"] != "" {
					at := "spec.template.spec."
					if strings.EqualFold(a["kind"], "Pod") {
						at = "spec."
					}
					out = append(out, stillObjAsk("work", a, stillField{"images", at + "containers[*].image|" + at + "initContainers[*].image"}))
				}
				return out
			}},
		"certificate-days": {need: []string{"ns", "secret"}, what: "when the certificate in Secret {secret} ends", judge: stillCert,
			asks: func(_ *opsCase, a map[string]string) []stillAsk {
				out := []stillAsk{{As: "cert", Do: "cert", Kind: "Secret", NS: a["ns"], Name: a["secret"], Text: orDefault(a["entry"], "tls.crt")}}
				if a["issuer"] != "" {
					q := stillAsk{As: "issuer", Kind: orDefault(a["issuerKind"], "Issuer"), Group: "cert-manager.io", NS: a["ns"], Name: a["issuer"], Fields: []stillField{{"ready", "status.conditions[type=Ready].status"}}}
					if q.Kind == "ClusterIssuer" {
						q.NS = ""
					}
					out = append(out, q)
				}
				return out
			}},
		"cr-state": {need: []string{"kind", "ns", "name"}, what: "the state of {kind} {name}", judge: stillState,
			asks: func(_ *opsCase, a map[string]string) []stillAsk {
				return []stillAsk{stillObjAsk("cr", a, stillField{"state", "status.state"}, stillField{"status", "status.status"}, stillField{"phase", "status.phase"}, stillField{"message", "status.message"},
					stillField{"messages", "status.messages[*]"}, stillField{"inst", "status.instances[*].replicas"}, stillField{"instReady", "status.instances[*].readyReplicas"})}
			}},
		"cr-field": {need: []string{"kind", "name", "path"}, what: "{path} of {kind} {name}", judge: stillFieldIs,
			asks: func(_ *opsCase, a map[string]string) []stillAsk {
				return []stillAsk{stillObjAsk("cr", a, stillField{"value", a["path"]})}
			}},
		"backup-newest-success": {need: []string{"kind", "ns"}, what: "the newest backup that succeeded", judge: stillBackup,
			asks: func(_ *opsCase, a map[string]string) []stillAsk {
				out := []stillAsk{{As: "runs", Kind: a["kind"], Group: a["group"], NS: a["ns"], Fields: []stillField{{"name", "metadata.name"}, {"created", "metadata.creationTimestamp"}, {"start", "status.start"},
					{"cluster", "spec.pxcCluster|spec.clusterName|spec.psmdbCluster|spec.pgCluster|spec.dbClusterName|spec.cluster.name"}, {"state", "status.state|status.phase"}, {"done", "status.completed|status.completedAt|status.stoppedAt"},
					{"by", "metadata.labels.ancestor|metadata.labels[percona.com/backup-ancestor]"}}}}
				if a["secret"] != "" {
					out = append(out, stillSecretAsk(a["ns"], a["secret"]))
				}
				return out
			}},
		"job-state": {need: []string{"ns", "name"}, what: "whether Job {name} is complete", judge: stillJob,
			asks: func(_ *opsCase, a map[string]string) []stillAsk {
				return []stillAsk{{As: "job", Kind: "Job", NS: a["ns"], Name: a["name"], Fields: []stillField{{"active", "status.active"}, {"tries", "status.failed"},
					{"complete", "status.conditions[type=Complete].status"}, {"failed", "status.conditions[type=Failed].status"}, {"why", "status.conditions[type=Failed].reason"}}}}
			}},
		"operator-error-again": {need: []string{"ns", "name", "text"}, what: "the operator's log of the last minutes, for the same message", judge: stillLog,
			asks: func(_ *opsCase, a map[string]string) []stillAsk {
				return []stillAsk{{As: "work", Kind: "Deployment", NS: a["ns"], Name: a["name"], Fields: []stillField{{"ready", "status.readyReplicas"}}},
					{As: "log", Do: "log", Kind: "Deployment", NS: a["ns"], Name: a["name"], Text: a["text"], Mins: stillMins(a)}}
			}},
		"galera-primary": {need: []string{"ns", "cluster"}, what: "the members of {cluster} that are in the primary component", judge: stillGalera, asks: stillClusterAsks},
		"db-primary":     {need: []string{"ns", "cluster"}, what: "which member of {cluster} is the primary", judge: stillPrimary, asks: stillClusterAsks},
		"db-member": {need: []string{"ns", "pod"}, what: "what the database in pod {pod} says of itself", judge: stillMember,
			asks: func(c *opsCase, a map[string]string) []stillAsk {
				out := stillPodAsks(a["ns"], a["pod"])
				for _, cl := range c.Moment.dbClusters() {
					for _, p := range cl.pods {
						if p.it.Metadata.Name == a["pod"] && cl.ns == a["ns"] {
							if t := stillDBPod(p); t != "" {
								out = append(out, stillAsk{As: "db", Do: "db", Kind: "Pod", NS: a["ns"], Name: a["pod"], Pods: []string{t}})
							}
						}
					}
				}
				return out
			}},
	}
}

// stillSelector is a workload's own label selector, as the capture has it.
func stillSelector(c *opsCase, a map[string]string) string {
	m, _ := c.Obj(a["kind"], a["ns"], a["name"]).Get("spec.selector.matchLabels").(map[string]any)
	var out []string
	for k, v := range m {
		out = append(out, k+"="+opsText1(v))
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// stillDBPod names the container and the statement a pod is asked with, "" for one that is not asked.
func stillDBPod(p k8sDBPod) string {
	ask, ok := k8sDBScripts[p.kind]
	if !ok || p.kind == "proxy" {
		return ""
	}
	for _, ct := range k8sPodSpecOf(p.it).Containers {
		if slices.Contains(ask.containers, ct.Name) {
			return p.it.Metadata.Name + "/" + ct.Name + "/" + p.kind
		}
	}
	return ""
}

func stillClusterAsks(c *opsCase, a map[string]string) []stillAsk {
	pods := stillAsk{As: "pods", Kind: "Pod", NS: a["ns"], Fields: stillMemberFields, Sel: instLabel + "=" + a["cluster"] + "," + compLabel + "=pxc"}
	db := stillAsk{As: "db", Do: "db", Kind: "Pod", NS: a["ns"], Name: a["cluster"]}
	for _, cl := range c.Moment.dbClusters() {
		if cl.ns != a["ns"] || cl.name != a["cluster"] {
			continue
		}
		for _, p := range cl.pods {
			if t := stillDBPod(p); t != "" {
				db.Pods = append(db.Pods, t)
			}
			l := p.it.Metadata.Labels
			switch {
			case p.kind == "proxy" || p.kind == "mongos" || p.kind == "config":
			case l["cnpg.io/cluster"] != "":
				pods.Sel = "cnpg.io/cluster=" + cl.name + ",cnpg.io/podRole=instance"
				pods.Fields = append(slices.Clone(stillMemberFields[:3]), stillField{"role", "metadata.labels[cnpg.io/instanceRole]"})
			case l[pgoLabel+"cluster"] != "":
				pods.Sel = pgoLabel + "cluster=" + cl.name + "," + pgoLabel + "data=postgres"
			default:
				pods.Sel = instLabel + "=" + cl.name + "," + compLabel + "=" + l[compLabel]
			}
		}
	}
	switch {
	case len(db.Pods) == 0:
		return []stillAsk{pods}
	case strings.HasSuffix(db.Pods[0], "/pxc"):
		return []stillAsk{pods, db, {As: "crash", Do: "crash", Kind: "Pod", NS: a["ns"], Name: a["cluster"], Pods: db.Pods}}
	}
	return []stillAsk{pods, db}
}

// ---------------------------------------------------------------- a problem's test

var (
	stillNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\-]*$`)
	stillPathRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.\-\[\]=/*]*$`)
	stillWordRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.\-/:@,|]*$`)
	stillCertRe = regexp.MustCompile(`(?i)^[a-z0-9._\-]+\.(crt|pem|cert)$`)
)

// stillTest is a problem's test, checked: the values go into commands and a script.
type stillTest struct {
	kind stillKind
	name string
	a    map[string]string
	asks []stillAsk
}

func (t *stillTest) what() string {
	s := t.kind.what
	for k, v := range t.a {
		s = strings.ReplaceAll(s, "{"+k+"}", v)
	}
	return s
}

// stillTestOf is a problem's own test, or the plain one of its object. The error is a sentence.
func stillTestOf(c *opsCase, p *opsProblem) (*stillTest, error) {
	t := p.Test
	if t == nil || t.Kind == "" {
		if t = stillPlain(p.Obj); t == nil {
			return nil, fmt.Errorf("no single look at the cluster answers this one")
		}
	}
	k, ok := stillKinds[t.Kind]
	if !ok {
		return nil, fmt.Errorf("this version does not know the test %q", t.Kind)
	}
	a := map[string]string{}
	for key, v := range t.Args {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		good := false
		switch key {
		case "text", "bad", "good":
			good = len(v) <= 300 && !strings.ContainsAny(v, "\n\r\x00")
		case "path":
			good = stillPathRe.MatchString(v)
		case "image", "config", "key", "setting":
			good = stillWordRe.MatchString(v)
		case "entry":
			good = stillCertRe.MatchString(v) && !strings.Contains(strings.ToLower(v), "key")
		default:
			good = stillNameRe.MatchString(v)
		}
		if !good {
			return nil, fmt.Errorf("the test's %s cannot be asked for: %s", key, whyCut(v, 60))
		}
		a[key] = v
	}
	for _, n := range k.need {
		if a[n] == "" {
			return nil, fmt.Errorf("the test %s was given no %s", t.Kind, n)
		}
	}
	if a["group"] == "" && a["kind"] != "" {
		if o := c.Obj(a["kind"], a["ns"], orDefault(a["name"], "-")); o != nil {
			a["group"] = k8sGroupOf(o.k3dRawItem)
		} else if l := c.Kind(a["kind"]); len(l) > 0 {
			a["group"] = k8sGroupOf(l[0].k3dRawItem)
		}
	}
	return &stillTest{kind: k, name: t.Kind, a: a, asks: k.asks(c, a)}, nil
}

// stillPlain asks an object the obvious question.
func stillPlain(o *opsRef) *opsTest {
	if o == nil || o.Name == "" {
		return nil
	}
	is := func(kind string, kv ...string) *opsTest {
		a := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			a[kv[i]] = kv[i+1]
		}
		return &opsTest{Kind: kind, Args: a}
	}
	switch strings.ToLower(o.Kind) {
	case "pod":
		return is("pod-ready", "ns", o.NS, "pod", o.Name)
	case "statefulset", "deployment", "daemonset", "replicaset":
		return is("workload-short", "kind", o.Kind, "ns", o.NS, "name", o.Name)
	case "persistentvolumeclaim":
		return is("claim-phase", "ns", o.NS, "claim", o.Name)
	case "node":
		return is("node-condition", "node", o.Name, "type", "Ready")
	case "poddisruptionbudget":
		return is("budget-disruptions", "ns", o.NS, "name", o.Name)
	case "secret":
		return is("secret-exists", "ns", o.NS, "name", o.Name)
	case "job":
		return is("job-state", "ns", o.NS, "name", o.Name)
	}
	if low := strings.ToLower(o.Kind); k8sIsDatabaseKind(o.Kind) || strings.HasSuffix(low, "backup") || strings.HasSuffix(low, "restore") {
		return is("cr-state", "kind", o.Kind, "ns", o.NS, "name", o.Name)
	}
	return nil
}
