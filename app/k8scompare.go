package main

import (
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// k8scompare.go: two boards laid over each other: two moments of a recording, two captures, a
// capture and the cluster now, or two clusters.

type k8sComparedObj struct {
	k3dStateObj
	State     string      `json:"state"` // same | changed | added | gone
	WasTone   string      `json:"wasTone,omitempty"`
	Changes   []k8sChange `json:"changes"`
	Recreated bool        `json:"recreated,omitempty"` // the same name, another object
}

type k8sComparedSide struct {
	Src   string `json:"src"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
	At    int64  `json:"at"`
}

type k8sCompared struct {
	A          k8sComparedSide  `json:"a"`
	B          k8sComparedSide  `json:"b"`
	SameSource bool             `json:"sameSource,omitempty"`
	Counts     map[string]int   `json:"counts"`
	Objects    []k8sComparedObj `json:"objects"`
	Entries    []k8sEntry       `json:"entries"`
	LeftOut    []string         `json:"leftOut,omitempty"` // kinds only a capture, or only a watched cluster, ever holds
}

// k8sKindsHeld are the kinds that one of two moments cannot hold, when one is a capture and the other
// a cluster as it is watched: a capture has every kind there is and no Secrets, a watched cluster the
// kinds that are followed. Neither appeared or went.
func k8sKindsHeld(capture, live *k8sMoment) map[string]bool {
	followed := map[string]bool{}
	for _, r := range k8sWatched {
		followed[r.Kind] = true
	}
	inLive, inCapture := map[string]bool{}, map[string]bool{}
	for i := range live.Items {
		inLive[live.Items[i].Kind] = true
	}
	out := map[string]bool{}
	for i := range capture.Items {
		it := &capture.Items[i]
		inCapture[it.Kind] = true
		if !inLive[it.Kind] && !followed[it.Kind] && !k8sKnownGroup(k8sGroupOf(it)) {
			out[it.Kind] = true
		}
	}
	for _, kind := range []string{"Secret", "Lease"} {
		if inLive[kind] && !inCapture[kind] {
			out[kind] = true
		}
	}
	return out
}

// leaveOut takes the objects of these kinds out of a comparison.
func (c *k8sCompared) leaveOut(kinds map[string]bool) {
	if len(kinds) == 0 {
		return
	}
	objs := c.Objects[:0]
	for _, o := range c.Objects {
		if kinds[o.Kind] {
			c.Counts[o.State]--
			continue
		}
		objs = append(objs, o)
	}
	entries := c.Entries[:0]
	for _, e := range c.Entries {
		if !kinds[e.Kind] {
			e.Seq = int64(len(entries) + 1)
			entries = append(entries, e)
		}
	}
	c.Objects, c.Entries, c.LeftOut = objs, entries, slices.Sorted(maps.Keys(kinds))
}

// k8sOwnNoise matches what two objects of one name differ in by being two objects: addresses,
// generated names, hashes, the time of a start.
var k8sOwnNoise = regexp.MustCompile(`(?i)(^Pod IP$|^Cluster IP$|^Started$|^Completed$|^Last scheduled$|^Last successful$|^Terminating since$|^Has to stop by$|^Volume$|clusterIPs?\b|nodePort|podCIDRs?\b|providerID|volumeName|kube-api-access|` +
	`controller-uid|template-hash|revision-hash|\.uid$|resourceVersion|last-applied|config-hash|last-update|bound-by|selected-node|storage-provisioner|k3s\.io/|flannel|^endpoints)`)

func k8sCompare(a, b *k8sMoment) *k8sCompared {
	out := &k8sCompared{Counts: map[string]int{"same": 0, "changed": 0, "added": 0, "gone": 0}, Objects: []k8sComparedObj{}, Entries: []k8sEntry{}}
	at := b.At.UnixMilli()
	matched := map[string]bool{} // uids of a
	add := func(o *k3dStateObj, state string, e k8sEntry) {
		c := k8sComparedObj{k3dStateObj: *o, State: state, WasTone: e.WasTone, Changes: e.Changes}
		if c.Changes == nil {
			c.Changes = []k8sChange{}
		}
		out.Counts[state]++
		out.Objects = append(out.Objects, c)
		if state == "same" {
			return
		}
		e.T, e.UID, e.Kind, e.Namespace, e.Name = at, o.UID, o.Kind, o.Namespace, o.Name
		e.By, e.ByText = "", ""
		out.Entries = append(out.Entries, e)
	}
	objs := b.objects()
	// By uid first: an object that kept its uid must not lose its partner to a namesake.
	partner := make([]*k3dRawItem, len(objs))
	for i := range objs {
		if was := a.item(objs[i].UID); was != nil {
			partner[i], matched[k8sUID(was)] = was, true
		}
	}
	for i := range objs {
		o := &objs[i]
		now, was := b.item(o.UID), partner[i]
		again := false
		if was == nil {
			if was = a.find(o.Kind, o.Namespace, o.Name); was != nil && matched[k8sUID(was)] {
				was = nil
			}
			if was != nil {
				matched[k8sUID(was)], again = true, true
			}
		}
		if was == nil || now == nil {
			add(o, "added", k8sEntry{Op: jAdd, Tone: o.Tone})
			continue
		}
		e, ok := k8sChangesOf(was, now)
		if again {
			kept := e.Changes[:0]
			for _, c := range e.Changes {
				if !k8sOwnNoise.MatchString(c.Key) {
					kept = append(kept, c)
				}
			}
			e.Changes = kept
		}
		// A counter that moved is not a difference anybody compares for.
		if e.Tone, e.WasTone = o.Tone, k3dStateOf(*was).Tone; !ok || e.Quiet || (len(e.Changes) == 0 && e.Tone == e.WasTone) {
			add(o, "same", k8sEntry{WasTone: e.WasTone})
		} else {
			add(o, "changed", e)
		}
		out.Objects[len(out.Objects)-1].Recreated = again && was.Metadata.UID != "" && now.Metadata.UID != ""
	}
	for i := range a.objects() {
		o := &a.objects()[i]
		if !matched[o.UID] {
			add(o, "gone", k8sEntry{Op: jDel, WasTone: o.Tone})
		}
	}
	sort.SliceStable(out.Entries, func(i, j int) bool {
		x, y := &out.Entries[i], &out.Entries[j]
		if x.Kind != y.Kind {
			return x.Kind < y.Kind
		}
		return x.Namespace+"/"+x.Name < y.Namespace+"/"+y.Name
	})
	for i := range out.Entries {
		out.Entries[i].Seq = int64(i + 1)
	}
	return out
}

func (a *App) handleK8sCompare(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var ms [2]*k8sMoment
	var sides [2]k8sComparedSide
	for i, name := range []string{"a", "b"} {
		s, code, err := a.k8sSourceOf(r.Context(), strings.TrimSpace(r.URL.Query().Get(name)))
		if err != nil {
			writeErr(w, code, name+": "+err.Error())
			return
		}
		m, err := s.Moment(r.Context(), k8sAt(r, name+"At"))
		if err != nil {
			writeErr(w, http.StatusBadGateway, s.Label+": "+err.Error())
			return
		}
		ms[i], sides[i] = m, k8sComparedSide{Src: s.ID, Label: s.Label, Kind: s.Kind, At: m.At.UnixMilli()}
	}
	out := k8sCompare(ms[0], ms[1])
	capture := func(i int) bool { return sides[i].Kind == "dump" || sides[i].Kind == "upload" }
	switch {
	case capture(0) && !capture(1):
		out.leaveOut(k8sKindsHeld(ms[0], ms[1]))
	case capture(1) && !capture(0):
		out.leaveOut(k8sKindsHeld(ms[1], ms[0]))
	}
	out.A, out.B = sides[0], sides[1]
	out.SameSource = sides[0].Src == sides[1].Src && sides[0].Kind != "dump" && sides[0].Kind != "upload"
	writeJSON(w, http.StatusOK, out)
}
