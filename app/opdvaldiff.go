package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// opdvaldiff.go: values against each other: with the previous stop, with the cluster, with a word
// somebody looks for.

// ---------------------------------------------------------------- since the previous stop

// opdMarkChanged marks in now what differs from was. Values are matched by name, so give it the same
// frame's values twice. A lock that was taken and let go is not a change, nor is a value that one of
// the two stops did not load.
func opdMarkChanged(was, now []opdValue) {
	if len(was) == 0 {
		return
	}
	before := make(map[string]*opdValue, len(was))
	for i := range was {
		if _, had := before[was[i].Name]; !had || !was[i].Shadowed {
			before[was[i].Name] = &was[i]
		}
	}
	for i := range now {
		n := &now[i]
		w := before[n.Name]
		if w == nil {
			n.Changed = true
			continue
		}
		if n.Shadowed != w.Shadowed || !opdDiffers(w, n) {
			continue
		}
		n.Changed = true
		if w.Text != n.Text {
			n.Was = w.Text
		}
		opdMarkChanged(w.Kids, n.Kids)
	}
}

func opdDiffers(a, b *opdValue) bool {
	if a.V != nil && b.V != nil {
		return a.Nil != b.Nil || !opdSame(a.V, b.V)
	}
	if a.Raw != "" && b.Raw != "" { // the text of a time has its age in it
		return a.Raw != b.Raw
	}
	if a.Text != b.Text {
		return true
	}
	if len(a.Kids) != len(b.Kids) {
		return len(a.Kids) > 0 && len(b.Kids) > 0
	}
	for i := range a.Kids {
		if a.Kids[i].Name != b.Kids[i].Name || opdDiffers(&a.Kids[i], &b.Kids[i]) {
			return true
		}
	}
	return false
}

// opdSame compares two values as far as both were loaded. Addresses do not count.
func opdSame(a, b *dlvVariable) bool {
	x, y := opdFollow(a), opdFollow(b)
	if x.null || y.null {
		return x.null == y.null
	}
	v, w := x.v, y.v
	if v.Type != w.Type || v.Kind != w.Kind {
		return false
	}
	if v.Unreadable != "" || w.Unreadable != "" {
		return true
	}
	if opdUnset(v) || opdUnset(w) {
		return opdUnset(v) == opdUnset(w)
	}
	if imp, _ := opdSplitType(v.Type); imp == "sync" || imp == "internal/sync" || imp == "sync/atomic" {
		return true
	}
	switch k := v.Kind; {
	case k == dkSlice || k == dkArray || k == dkMap:
		if v.Len != w.Len {
			return false
		}
		if k == dkMap {
			in, twice := map[string]*dlvVariable{}, map[string]bool{}
			for i := 0; i+1 < len(w.Children); i += 2 {
				t := opdKeyText(opdFollow(&w.Children[i]).v)
				twice[t] = in[t] != nil
				in[t] = &w.Children[i+1]
			}
			whole := int64(len(w.Children)/2) == w.Len
			for i := 0; i+1 < len(v.Children); i += 2 {
				t := opdKeyText(opdFollow(&v.Children[i]).v)
				if twice[t] { // keys that read alike (a reflect.Type): which is which is not known
					continue
				}
				o, ok := in[t]
				if !ok && whole && len(w.Children) > 0 || ok && !opdSame(&v.Children[i+1], o) {
					return false
				}
			}
			return true
		}
		for i := 0; i < len(v.Children) && i < len(w.Children); i++ {
			if !opdSame(&v.Children[i], &w.Children[i]) {
				return false
			}
		}
		return true
	case k == dkStruct:
		if x.absent || y.absent || len(v.Children) != len(w.Children) {
			return true
		}
		for i := range v.Children {
			if !opdSame(&v.Children[i], &w.Children[i]) {
				return false
			}
		}
		return true
	case k == dkUnsafe:
		return true
	case k == dkChan:
		return v.Len == w.Len
	}
	return v.Value == w.Value && v.Len == w.Len
}

// ---------------------------------------------------------------- two texts

// opdDiffText compares two texts by line: three lines around each change, "@" where some are left out.
func opdDiffText(a, b string) []opdDiffLine {
	if a == b {
		return nil
	}
	lines, cut := k8sDiff(a, b)
	out := make([]opdDiffLine, 0, len(lines))
	for i, l := range lines {
		op := l.Op
		if op == "fold" {
			if i == len(lines)-1 {
				break
			}
			op = "@"
		}
		out = append(out, opdDiffLine{Op: op, Text: l.Text})
	}
	if cut {
		out = append(out, opdDiffLine{Op: "@", Text: "the rest is left out"})
	}
	return out
}

// opdDocDiff compares two documents as YAML, masked after comparing: a Secret's value that differs
// says so without being shown. Parts one side did not load are left out of both.
func opdDocDiff(before, after any) []opdDiffLine {
	a, b := opdPlainDoc(before), opdPlainDoc(after)
	a, b, _ = opdLoadedOnly(a, b)
	return opdPlainDiff(a, b)
}

func opdPlainDiff(a, b any) []opdDiffLine {
	ma, mb := opdMaskDoc(a), opdMaskDoc(b)
	mb = opdOtherValue(a, b, ma, mb)
	return opdDiffText(opdYAMLReveal(ma), opdYAMLReveal(mb))
}

// opdOtherValue marks the places where two different values are hidden behind the same dots.
func opdOtherValue(a, b, ma, mb any) any {
	switch t := mb.(type) {
	case map[string]any:
		da, _ := a.(map[string]any)
		db, _ := b.(map[string]any)
		na, _ := ma.(map[string]any)
		for k, x := range t {
			if va, ok := da[k]; ok {
				if vb, ok := db[k]; ok {
					t[k] = opdOtherValue(va, vb, na[k], x)
				}
			}
		}
	case []any:
		da, _ := a.([]any)
		db, _ := b.([]any)
		na, _ := ma.([]any)
		for i, x := range t {
			if i < len(da) && i < len(db) && i < len(na) {
				t[i] = opdOtherValue(da[i], db[i], na[i], x)
			}
		}
	case string:
		sa, ok1 := a.(string)
		sb, ok2 := b.(string)
		if s, _ := ma.(string); ok1 && ok2 && s == t && strings.Contains(t, k8sMasked) && sa != sb && sa != k8sMasked && sb != k8sMasked {
			return t + " (another value)"
		}
	}
	return mb
}

// opdPlainDoc copies a document into one form (every number the same type) without what nobody
// compares for: who wrote which field, the version, empty parts.
func opdPlainDoc(doc any) any {
	c := opdPlain(doc)
	m, ok := c.(map[string]any)
	if !ok {
		return c
	}
	if meta, ok := m["metadata"].(map[string]any); ok {
		delete(meta, "managedFields")
		delete(meta, "resourceVersion")
		delete(meta, "selfLink")
		if ann, ok := meta["annotations"].(map[string]any); ok {
			delete(ann, "kubectl.kubernetes.io/last-applied-configuration")
			if len(ann) == 0 {
				delete(meta, "annotations")
			}
		}
	}
	return m
}

func opdPlain(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			if y := opdPlain(x); y != nil {
				out[k] = y
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case []any:
		if len(t) == 0 {
			return nil
		}
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = opdPlain(x)
		}
		return out
	case map[string]string, []string:
		return opdPlain(opdCopyDoc(t))
	case string:
		if t == "" {
			return nil
		}
		return t
	case nil, bool, opdGap:
		return t
	case json.Number:
		if f, err := t.Float64(); err == nil {
			if i, err := strconv.ParseInt(t.String(), 10, 64); err == nil {
				return i
			}
			return opdPlain(f)
		}
		return t
	case float64:
		if t == float64(int64(t)) && t < 1<<53 && t > -(1<<53) {
			return int64(t)
		}
		return t
	case int:
		return int64(t)
	case int32:
		return int64(t)
	}
	return v
}

// opdLoadedOnly takes out of both documents what one of them did not load.
func opdLoadedOnly(a, b any) (any, any, bool) {
	if _, ok := a.(opdGap); ok {
		return nil, nil, true
	}
	if _, ok := b.(opdGap); ok {
		return nil, nil, true
	}
	cut := false
	switch x := a.(type) {
	case map[string]any:
		y, _ := b.(map[string]any)
		if _, open := x["…"].(opdGap); open { // loaded in part: only the keys it has
			delete(x, "…")
			cut = true
			for k := range y {
				if _, ok := x[k]; !ok {
					delete(y, k)
				}
			}
		}
		for k := range x {
			va, vb, c := opdLoadedOnly(x[k], y[k])
			cut = cut || c
			if va == nil {
				delete(x, k)
			} else {
				x[k] = va
			}
			if c && vb == nil {
				delete(y, k)
			}
		}
		if cut && len(x) == 0 {
			a = nil
		}
		if cut && y != nil && len(y) == 0 {
			b = nil
		}
	case []any:
		y, _ := b.([]any)
		if n := len(x); n > 0 {
			if g, ok := x[n-1].(opdGap); ok && strings.HasSuffix(string(g), "more not loaded)") {
				x = x[:n-1]
				if len(y) >= n {
					y = y[:n-1]
				}
				cut = true
			}
		}
		for i := range x {
			if i < len(y) {
				va, vb, c := opdLoadedOnly(x[i], y[i])
				if x[i], y[i] = va, vb; c {
					cut = true
				}
			}
		}
		if y == nil {
			return x, b, cut
		}
		return x, y, cut
	}
	return a, b, cut
}

// ---------------------------------------------------------------- against the cluster

// opdClusterDiff compares the copy of an object the operator holds ("-") with the object in the
// cluster now ("+"), and says in a sentence which is older. live is nil when it is not there.
// inMemory is opdDocReveal's: secrets are compared, and hidden in what is returned.
func opdClusterDiff(inMemory any, live map[string]any, now time.Time) (diff []opdDiffLine, says string) {
	mem, _ := inMemory.(map[string]any)
	if mem == nil {
		return nil, "This value is not a Kubernetes object."
	}
	rv := func(doc map[string]any) string {
		m, _ := doc["metadata"].(map[string]any)
		s, _ := m["resourceVersion"].(string)
		return s
	}
	mine := rv(mem)
	if live == nil {
		if mine == "" {
			return nil, "The operator has built this object and the cluster does not have it."
		}
		return nil, "The object is gone from the cluster. The operator still holds the copy it read before."
	}
	theirs := rv(live)
	a, b, cut := opdLoadedOnly(opdPlainDoc(mem), opdPlainDoc(live))
	diff = opdPlainDiff(a, b)

	var parts []string
	at, by := opdLastWrite(live)
	when := ""
	if !at.IsZero() && !now.IsZero() {
		when = " " + k8sCLIAge(now.Sub(at)) + " ago"
	}
	if by != "" {
		by = " by " + by
	}
	n, m := opdVersionNumber(mine), opdVersionNumber(theirs)
	what := opdDifferWords(a, b)
	switch {
	case mine == "":
		parts = append(parts, "The operator has built this object itself: it does not come from the cluster.")
		if len(diff) > 0 {
			parts = append(parts, "The cluster's fills in what the operator left out; it differs in "+what+".")
		}
	case mine == theirs && len(diff) == 0:
		parts = append(parts, "The operator's copy is the object as it is in the cluster.")
	case mine == theirs:
		parts = append(parts, "The operator has read the current version and changed its copy since: "+what+".")
	case n > m && m > 0:
		parts = append(parts, "The operator's copy is newer than the one DBCanvas has read from the cluster.")
		if len(diff) > 0 {
			parts = append(parts, "It differs in "+what+".")
		}
	default:
		s := "The operator's copy is older: the cluster's was last changed" + when + by
		if when+by == "" {
			s = "The operator's copy is older than the cluster's"
		}
		if len(diff) == 0 {
			s += ", in nothing but its version."
		} else {
			s += ". It differs in " + what + "."
		}
		parts = append(parts, s)
	}
	if cut {
		parts = append(parts, "Parts that were not loaded are not compared.")
	}
	return diff, strings.Join(parts, " ")
}

func opdVersionNumber(s string) uint64 {
	n, _ := strconv.ParseUint(s, 10, 64)
	return n
}

// opdLastWrite is when an object was last written and by whom, from its managed fields.
func opdLastWrite(doc map[string]any) (at time.Time, by string) {
	meta, _ := doc["metadata"].(map[string]any)
	list, _ := meta["managedFields"].([]any)
	for _, x := range list {
		m, _ := x.(map[string]any)
		s, _ := m["time"].(string)
		if t, err := time.Parse(time.RFC3339, s); err == nil && !t.Before(at) {
			who, _ := m["manager"].(string)
			at, by = t, who
			if w := k8sWriterNames[who]; w != "" {
				by = w
			}
		}
	}
	return at, by
}

// opdDifferWords names the first fields that differ, with short values.
func opdDifferWords(a, b any) string {
	ma, mb := opdMaskDoc(a), opdMaskDoc(b)
	mb = opdOtherValue(a, b, ma, mb)
	const most = 3
	changes := k8sPathDiff("", ma, mb, 1000)
	if len(changes) == 0 {
		return "the order of its parts"
	}
	var out []string
	for _, c := range changes {
		if len(out) == most {
			out = append(out, fmt.Sprintf("and %d more", len(changes)-most))
			break
		}
		s := strings.TrimPrefix(c.Key, ".")
		from, to := opdCut(c.From, 40), opdCut(c.To, 40)
		switch {
		case from != "" && to != "":
			s += " (" + from + " here, " + to + " there)"
		case from != "":
			s += " (only here)"
		case to != "":
			s += " (only there)"
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// ---------------------------------------------------------------- search

type opdFound struct {
	Path  string `json:"path"`
	Value string `json:"value"`
	Type  string `json:"type,omitempty"`
}

const opdFoundMax = 200

// opdValueSearch finds the values whose name or text holds q, in any case. It looks through the Kids
// that are there: read with a Depth to search deeper. What is hidden is found by its name only.
func opdValueSearch(values []opdValue, q string) []opdFound {
	out := []opdFound{}
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return out
	}
	var walk func(v *opdValue, path string)
	walk = func(v *opdValue, path string) {
		if len(out) == opdFoundMax {
			return
		}
		hit := strings.Contains(strings.ToLower(v.Name), q)
		if !hit && !v.Secret {
			// A collapsed value shows some of its inside: that is found where it stands.
			if len(v.Kids) == 0 || v.Object != nil || v.Reader == "error" {
				hit = strings.Contains(strings.ToLower(strings.ReplaceAll(v.Text, k8sMasked, "")), q)
			}
		}
		if hit {
			out = append(out, opdFound{Path: path, Value: v.Text, Type: v.Type})
		}
		for i := range v.Kids {
			k := &v.Kids[i]
			seg := k.Seg
			if seg == "" {
				if seg = k.Name; !strings.HasPrefix(seg, "[") {
					seg = "." + seg
				}
			}
			walk(k, path+seg)
		}
	}
	for i := range values {
		walk(&values[i], values[i].Name)
	}
	return out
}
