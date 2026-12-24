package main

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// opsstillrun.go: asking. Of the capture, of a cluster DBCanvas can reach, and of the text a customer sent
// back; which running cluster a capture is of; and the endpoints.

// ---------------------------------------------------------------- fields and kubectl's arguments

// stillAt reads a path and joins what it finds with spaces, as kubectl's jsonpath does.
func stillAt(doc any, paths string) string {
	var found []string
	for _, p := range strings.Split(paths, "|") {
		at := []any{doc}
		for _, s := range opsSteps(p) {
			var next []any
			for _, v := range at {
				if !strings.HasPrefix(s, "[") {
					if m, ok := v.(map[string]any); ok && m[s] != nil {
						next = append(next, m[s])
					}
					continue
				}
				in := strings.Trim(s, "[]")
				key, want, by := strings.Cut(in, "=")
				n, err := strconv.Atoi(in)
				switch x := v.(type) {
				case map[string]any:
					if x[in] != nil {
						next = append(next, x[in])
					}
				case []any:
					for i, it := range x {
						m, _ := it.(map[string]any)
						if in == "*" || by && m != nil && opsText1(m[key]) == want || err == nil && !by && i == n {
							next = append(next, it)
						}
					}
				}
			}
			at = next
		}
		for _, v := range at {
			if t := opsText1(v); t != "" {
				found = append(found, t)
			}
		}
	}
	return strings.Join(found, " ")
}

// stillJSONPath writes a path the way kubectl reads it.
func stillJSONPath(p string) string {
	var b strings.Builder
	for _, s := range opsSteps(p) {
		in := strings.Trim(s, "[]")
		key, want, by := strings.Cut(in, "=")
		_, err := strconv.Atoi(in)
		switch {
		case !strings.HasPrefix(s, "["):
			b.WriteString("." + strings.ReplaceAll(s, ".", `\.`))
		case by:
			b.WriteString(`[?(@.` + key + `=="` + want + `")]`)
		case in == "*" || err == nil:
			b.WriteString("[" + in + "]")
		default:
			b.WriteString("." + strings.ReplaceAll(in, ".", `\.`))
		}
	}
	return b.String()
}

func stillTemplate(q stillAsk) string {
	var b strings.Builder
	for _, f := range q.Fields {
		b.WriteString(`{"` + f.Key + `="}`)
		for i, p := range strings.Split(f.Path, "|") {
			if i > 0 {
				b.WriteString(`{" "}`)
			}
			b.WriteString("{" + stillJSONPath(p) + "}")
		}
		b.WriteString(`{"\n"}`)
	}
	switch {
	case q.Each != "":
		return "{range " + stillJSONPath(q.Each) + `[*]}{"-\n"}` + b.String() + "{end}"
	case q.Name == "":
		return `{range .items[*]}{"-\n"}` + b.String() + "{end}"
	}
	return b.String()
}

// stillResource is what kubectl calls a kind: with its group, so that two of one name are not mixed up.
func stillResource(kind, group string) string {
	for _, r := range k8sWatched {
		if strings.EqualFold(r.Kind, kind) && (group == "" || group == r.Group) {
			return strings.TrimSuffix(r.key(), ".")
		}
	}
	if group == "" {
		return strings.ToLower(kind)
	}
	return strings.ToLower(kind) + "." + group
}

const (
	stillKeysTemplate = `{{range $k, $v := .data}}{{$k}} {{end}}`
	stillDataTemplate = `{{range $k, $v := .data}}{{$v}}{{"\n"}}{{end}}`
)

// stillArgs is the kubectl command of an ask that is one.
func stillArgs(q stillAsk) []string {
	args := []string{"get", stillResource(q.Kind, q.Group)}
	if q.Name != "" {
		args = append(args, q.Name)
	}
	if q.NS != "" {
		args = append(args, "-n", q.NS)
	}
	if q.Sel != "" {
		args = append(args, "-l", q.Sel)
	}
	switch q.Do {
	case "keys":
		return append(args, "-o", "go-template="+stillKeysTemplate)
	case "setting":
		return append(args, "-o", "go-template="+stillDataTemplate)
	case "cert":
		return append(args, "-o", "jsonpath={.data."+strings.ReplaceAll(q.Text, ".", `\.`)+"}")
	}
	return append(args, "-o", "jsonpath="+stillTemplate(q))
}

// stillRows reads "key=value" lines; "-" begins a row. A line that begins with no known key goes on with the
// value before it.
func stillRows(lines []string, keys ...string) []map[string]string {
	var rows []map[string]string
	last := ""
	for _, l := range lines {
		l = strings.TrimRight(l, "\r")
		if strings.TrimSpace(l) == "-" {
			rows, last = append(rows, map[string]string{}), ""
			continue
		}
		if len(rows) == 0 {
			if strings.TrimSpace(l) == "" {
				continue
			}
			rows = append(rows, map[string]string{})
		}
		r := rows[len(rows)-1]
		k, v, ok := strings.Cut(l, "=")
		if ok && slices.Contains(keys, k) {
			if _, more := r[k]; more {
				v = r[k] + "\n" + v
			}
			r[k], last = v, k
		} else if last != "" {
			r[last] += "\n" + l
		}
	}
	for _, r := range rows {
		for k, v := range r {
			r[k] = k8sMaskText(strings.TrimSpace(v))
		}
	}
	return rows
}

func (q stillAsk) keys() []string {
	switch q.Do {
	case "keys":
		return []string{"keys"}
	case "setting":
		return []string{"line"}
	case "cert":
		return []string{"notAfter"}
	case "log":
		return []string{"count", "last"}
	case "disk":
		return []string{"used", "cap"}
	case "db":
		return []string{"name", "raw", "err"}
	case "crash":
		return []string{"name", "waits"}
	}
	out := make([]string, len(q.Fields))
	for i, f := range q.Fields {
		out[i] = f.Key
	}
	return out
}

// stillSettingLines are the lines of a configuration that set one thing: "innodb_buffer_pool_size = 3G",
// "innodb-buffer-pool-size=3G", "cacheSizeGB: 1".
func stillSettingLines(text, setting string) string {
	flat := func(s string) string { return strings.ReplaceAll(strings.ToLower(s), "-", "_") }
	last := ""
	for _, l := range strings.Split(text, "\n") {
		k, _, ok := strings.Cut(strings.Replace(l, ":", "=", 1), "=")
		if ok && strings.TrimPrefix(flat(strings.Trim(strings.TrimSpace(k), `"'`)), "loose_") == flat(setting) {
			last = strings.TrimSpace(l)
		}
	}
	return last
}

// ---------------------------------------------------------------- from a moment

// stillFromMoment answers an ask from objects that are in hand.
func stillFromMoment(m *k8sMoment, q stillAsk) stillGot {
	doc := func(it *k3dRawItem) map[string]any {
		var d map[string]any
		dec := json.NewDecoder(strings.NewReader(string(it.Raw)))
		dec.UseNumber()
		dec.Decode(&d)
		return d
	}
	row := func(d any) map[string]string {
		r := map[string]string{}
		for _, f := range q.Fields {
			r[f.Key] = k8sMaskText(stillAt(d, f.Path))
		}
		return r
	}
	got := stillGot{State: stillFound}
	if q.Name == "" {
		sel := &k8sSelector{MatchLabels: map[string]string{}}
		for _, s := range strings.Split(q.Sel, ",") {
			if k, v, ok := strings.Cut(s, "="); ok {
				sel.MatchLabels[k] = v
			}
		}
		for _, it := range m.ofKind(q.Kind) {
			if (q.NS == "" || it.Metadata.Namespace == q.NS) && (q.Group == "" || k8sGroupOf(it) == q.Group) && sel.matches(it.Metadata.Labels) {
				got.Rows = append(got.Rows, row(doc(it)))
			}
		}
		return got
	}
	it := m.find(q.Kind, q.NS, q.Name)
	if it == nil || q.Group != "" && k8sGroupOf(it) != q.Group {
		return stillGot{State: stillAbsent}
	}
	d := doc(it)
	data, _ := d["data"].(map[string]any)
	switch {
	case q.Do == "keys":
		got.Rows = []map[string]string{{"keys": strings.Join(whySortedKeys(data), " ")}}
	case q.Do == "setting":
		var all []string
		for _, k := range whySortedKeys(data) {
			all = append(all, opsText1(data[k]))
		}
		got.Rows = []map[string]string{{"line": stillSettingLines(strings.Join(all, "\n"), q.Text)}}
	case q.Each != "":
		l, _ := opsAt(d, q.Each).([]any)
		for _, x := range l {
			got.Rows = append(got.Rows, row(x))
		}
	default:
		got.Rows = []map[string]string{row(d)}
	}
	return got
}

// ---------------------------------------------------------------- from the capture

func stillCaptured(c *opsCase, q stillAsk) stillGot {
	none := stillGot{State: stillNotAsked, Why: "it is not in the capture"}
	switch q.Do {
	case "disk":
		return none
	case "cert":
		for _, ct := range c.M.Certs {
			if ct.Namespace == q.NS && ct.Secret == q.Name && ct.Entry == q.Text {
				return stillGot{State: stillFound, Rows: []map[string]string{{"notAfter": ct.NotAfter}}}
			}
		}
		return none
	case "log":
		n, seen := 0, false
		for name, data := range c.Files {
			p := strings.Split(name, "/")
			if len(p) < 3 || p[len(p)-3] != q.NS && p[0] != q.NS || !strings.HasPrefix(p[len(p)-2], q.Name+"-") || !strings.Contains(p[len(p)-1], "log") {
				continue
			}
			seen = true
			n += strings.Count(string(data), q.Text)
		}
		if !seen {
			return none
		}
		return stillGot{State: stillFound, Rows: []map[string]string{{"count": strconv.Itoa(n)}}}
	case "crash":
		got := stillGot{State: stillFound}
		for _, p := range q.Pods {
			f := strings.Split(p, "/")
			for _, name := range []string{q.NS + "/" + f[0] + "/" + f[1] + ".log", q.NS + "/" + f[0] + "/logs.txt"} {
				for file, data := range c.Files {
					if strings.HasSuffix("/"+file, "/"+name) {
						got.Rows = append(got.Rows, map[string]string{"name": f[0], "waits": stillWaiting(string(data))})
					}
				}
			}
		}
		if len(got.Rows) == 0 {
			return none
		}
		return got
	case "db":
		got := stillGot{State: stillFound}
		for _, v := range c.DB() {
			for _, mb := range v.Members {
				for _, p := range q.Pods {
					if pod, _, _ := strings.Cut(p, "/"); mb.Obj != nil && mb.Obj.Name == pod && mb.Obj.NS == q.NS && mb.State != "" {
						role := strings.ToLower(mb.Role)
						if role == "" {
							role = "member"
						}
						got.Rows = append(got.Rows, map[string]string{"name": pod, "role": role, "state": mb.State, "lag": mb.Lag})
					}
				}
			}
		}
		if len(got.Rows) == 0 {
			return none
		}
		return got
	}
	if strings.EqualFold(q.Kind, "Secret") && len(c.Kind("Secret")) == 0 {
		for _, s := range c.Security().Secrets {
			if s.NS == q.NS && s.Name == q.Name && q.Do == "" {
				switch s.State {
				case "present":
					return stillGot{State: stillFound, Rows: []map[string]string{{}}}
				case "absent":
					return stillGot{State: stillAbsent}
				}
			}
		}
		return none
	}
	got := stillFromMoment(c.Moment, q)
	if (got.gone() || len(got.Rows) == 0 && q.Name == "") && len(c.Kind(q.Kind)) == 0 {
		return none // the collector writes no such kind, or the cluster had none: the capture cannot say which
	}
	return got
}

// ---------------------------------------------------------------- from a running cluster

// stillLive asks a cluster. moment is the one Kubernetes States holds of it, nil when it is not watched;
// kubectl nil for a cluster that was added by its kubeconfig, which is read through its API server.
type stillLive struct {
	moment  *k8sMoment
	kubectl func(ctx context.Context, args ...string) (string, error)
	get     func(ctx context.Context, path string) ([]byte, error)
	mayExec bool // a cluster of DBCanvas's own: its databases may be asked too (k8sdbread.go)
}

func (l *stillLive) holds(q stillAsk) bool {
	if l.moment == nil {
		return false
	}
	for _, r := range k8sWatched {
		if strings.EqualFold(r.Kind, q.Kind) && (q.Group == "" || q.Group == r.Group) {
			return true
		}
	}
	return k8sKnownGroup(q.Group) || len(l.moment.ofKind(q.Kind)) > 0
}

func (l *stillLive) ask(ctx context.Context, q stillAsk) stillGot {
	switch q.Do {
	case "cert":
		return l.cert(ctx, q)
	case "log":
		return l.log(ctx, q)
	case "disk":
		return l.disk(ctx, q)
	case "db":
		return l.db(ctx, q)
	case "crash":
		return l.crash(ctx, q)
	}
	if l.holds(q) {
		return stillFromMoment(l.moment, q)
	}
	if l.kubectl == nil {
		return stillGot{State: stillRefused, Why: "DBCanvas does not read the kind " + q.Kind + " on this cluster"}
	}
	out, err := l.kubectl(ctx, stillArgs(q)...)
	if err != nil {
		return stillFailed(err)
	}
	switch q.Do {
	case "keys":
		return stillGot{State: stillFound, Rows: []map[string]string{{"keys": strings.TrimSpace(out)}}}
	case "setting":
		return stillGot{State: stillFound, Rows: []map[string]string{{"line": stillSettingLines(out, q.Text)}}}
	}
	return stillGot{State: stillFound, Rows: stillRows(strings.Split(out, "\n"), q.keys()...)}
}

// stillFailed reads why a look failed. Only the line that says why is kept: the rest can be what was read.
func stillFailed(err error) stillGot {
	s := k8sKubectlErr(err).Error()
	switch {
	case k8sAPICode(err) == http.StatusNotFound, strings.Contains(s, "(NotFound)"):
		return stillGot{State: stillAbsent}
	case strings.Contains(s, "doesn't have a resource type"), strings.Contains(s, "no matches for kind"):
		return stillGot{State: stillNoKind}
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return stillGot{State: stillRefused, Why: "it did not answer in time"}
	}
	return stillGot{State: stillRefused, Why: k8sMaskText(whyCut(s, 200))}
}

func (l *stillLive) cert(ctx context.Context, q stillAsk) stillGot {
	var text string
	if l.kubectl != nil {
		out, err := l.kubectl(ctx, stillArgs(q)...)
		if err != nil {
			return stillFailed(err)
		}
		text = out
	} else {
		b, err := l.get(ctx, "/api/v1/namespaces/"+url.PathEscape(q.NS)+"/secrets/"+url.PathEscape(q.Name))
		if err != nil {
			return stillFailed(err)
		}
		var s struct{ Data map[string]string }
		json.Unmarshal(b, &s)
		text = s.Data[q.Text]
	}
	return stillGot{State: stillFound, Rows: []map[string]string{{"notAfter": stillCertEnd(text)}}}
}

// stillCertEnd is the end of the first certificate in a Secret's entry, "" for none.
func stillCertEnd(b64 string) string {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return ""
	}
	for {
		var b *pem.Block
		if b, raw = pem.Decode(raw); b == nil {
			return ""
		}
		if ct, err := x509.ParseCertificate(b.Bytes); err == nil {
			return ct.NotAfter.UTC().Format(time.RFC3339)
		}
	}
}

func (l *stillLive) log(ctx context.Context, q stillAsk) stillGot {
	pods := l.ask(ctx, stillAsk{As: "p", Kind: "Pod", NS: q.NS, Fields: []stillField{{"name", "metadata.name"}, {"first", "spec.containers[0].name"}}})
	if pods.State != stillFound {
		return pods
	}
	n, last, read, why := 0, "", false, "Deployment "+q.Name+" has no pod"
	for _, p := range pods.Rows {
		if !strings.HasPrefix(p["name"], q.Name+"-") {
			continue
		}
		v := url.Values{"sinceSeconds": {strconv.Itoa(q.Mins * 60)}, "timestamps": {"true"}, "tailLines": {"20000"}, "container": {p["first"]}}
		b, err := l.get(ctx, "/api/v1/namespaces/"+url.PathEscape(q.NS)+"/pods/"+url.PathEscape(p["name"])+"/log?"+v.Encode())
		if err != nil {
			why = "its log cannot be read"
			if g := stillFailed(err); g.Why != "" {
				why += ": " + g.Why
			}
			continue
		}
		read = true
		for _, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, q.Text) {
				n++
				if at, _, _ := strings.Cut(line, " "); at > last {
					last = at
				}
			}
		}
	}
	if !read {
		return stillGot{State: stillRefused, Why: why}
	}
	return stillGot{State: stillFound, Rows: []map[string]string{{"count": strconv.Itoa(n), "last": last}}}
}

func (l *stillLive) disk(ctx context.Context, q stillAsk) stillGot {
	claim := l.ask(ctx, stillAsk{Kind: q.Kind, NS: q.NS, Name: q.Name, Fields: []stillField{{"phase", "status.phase"}}})
	if claim.State != stillFound {
		return claim
	}
	pods := l.ask(ctx, stillAsk{Kind: "Pod", NS: q.NS, Fields: []stillField{{"node", "spec.nodeName"}, {"claims", "spec.volumes[*].persistentVolumeClaim.claimName"}}})
	for _, p := range pods.Rows {
		if p["node"] == "" || !slices.Contains(strings.Fields(p["claims"]), q.Name) {
			continue
		}
		b, err := l.get(ctx, "/api/v1/nodes/"+url.PathEscape(p["node"])+"/proxy/stats/summary")
		if err != nil {
			g := stillFailed(err)
			return stillGot{State: stillRefused, Why: orDefault(g.Why, "node "+p["node"]+" does not give its measurements")}
		}
		return stillGot{State: stillFound, Rows: []map[string]string{stillVolume(b, q.NS, q.Name)}}
	}
	return stillGot{State: stillFound, Rows: []map[string]string{{}}}
}

// stillVolume finds a claim's volume in a kubelet's own summary.
func stillVolume(doc []byte, ns, claim string) map[string]string {
	var s struct {
		Pods []struct {
			Volume []struct {
				UsedBytes, CapacityBytes int64
				PVCRef                   struct{ Name, Namespace string }
			}
		}
	}
	json.Unmarshal(doc, &s)
	for _, p := range s.Pods {
		for _, v := range p.Volume {
			if v.PVCRef.Name == claim && v.PVCRef.Namespace == ns {
				return map[string]string{"used": strconv.FormatInt(v.UsedBytes, 10), "cap": strconv.FormatInt(v.CapacityBytes, 10)}
			}
		}
	}
	return map[string]string{}
}

func (l *stillLive) db(ctx context.Context, q stillAsk) stillGot {
	if !l.mayExec || l.kubectl == nil {
		return stillGot{State: stillNotAsked, Why: "a cluster that was added by its kubeconfig is only looked at, its databases are not asked"}
	}
	rows := make([]map[string]string, len(q.Pods))
	var wg sync.WaitGroup
	slots := make(chan struct{}, k8sDBReadAtATime)
	for i, p := range q.Pods {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			f := strings.Split(p, "/")
			cctx, cancel := context.WithTimeout(ctx, k8sDBReadLimit)
			defer cancel()
			out, err := l.kubectl(cctx, "-n", q.NS, "exec", f[0], "-c", f[1], "--", "sh", "-c", k8sDBScripts[f[2]].script)
			row := map[string]string{"name": f[0], "raw": out}
			if err != nil {
				row["err"] = k8sMaskText(whyCut(k8sLastLine(err.Error()), 160))
				if cctx.Err() != nil {
					row["err"] = "it did not answer in time"
				}
			}
			rows[i] = row
		}()
	}
	wg.Wait()
	return stillGot{State: stillFound, Rows: stillReadDB(rows, q)}
}

// stillCrashTail is how many of a log's last lines are looked at: a member that went on has written more.
const stillCrashTail = 12

func stillWaiting(log string) string {
	l := strings.Split(strings.TrimSpace(log), "\n")
	if strings.Contains(strings.Join(l[max(0, len(l)-stillCrashTail):], "\n"), stillCrashed) {
		return "1"
	}
	return "0"
}

func (l *stillLive) crash(ctx context.Context, q stillAsk) stillGot {
	got := stillGot{State: stillFound}
	for _, p := range q.Pods {
		f := strings.Split(p, "/")
		v := url.Values{"tailLines": {strconv.Itoa(stillCrashTail)}, "container": {f[1]}}
		b, err := l.get(ctx, "/api/v1/namespaces/"+url.PathEscape(q.NS)+"/pods/"+url.PathEscape(f[0])+"/log?"+v.Encode())
		if err == nil {
			got.Rows = append(got.Rows, map[string]string{"name": f[0], "waits": stillWaiting(string(b))})
		}
	}
	return got
}

// stillReadDB turns what the clients printed into role, state and lag.
func stillReadDB(rows []map[string]string, q stillAsk) []map[string]string {
	engine := map[string]string{}
	for _, p := range q.Pods {
		if f := strings.Split(p, "/"); len(f) == 3 {
			engine[f[0]] = f[2]
		}
	}
	out := []map[string]string{}
	for _, r := range rows {
		ask, ok := k8sDBScripts[engine[r["name"]]]
		if !ok {
			continue
		}
		o := map[string]string{"name": r["name"], "err": r["err"]}
		if r["err"] == "" {
			if d, err := ask.read(r["raw"]); err != nil {
				o["err"] = err.Error()
			} else {
				o["role"], o["state"], o["lag"] = d.Role, d.Facts["state"], d.Facts["lag"]
			}
		}
		out = append(out, o)
	}
	return out
}

// ---------------------------------------------------------------- the answers

// opsStillRow is one problem asked again.
type opsStillRow struct {
	Problem  string  `json:"problem"`
	Title    string  `json:"title"`
	Severity string  `json:"severity"`
	Cluster  string  `json:"cluster,omitempty"`
	Obj      *opsRef `json:"obj,omitempty"`
	Test     string  `json:"test,omitempty"` // the kind of test
	Looks    string  `json:"looks,omitempty"`
	Answer   string  `json:"answer"` // still | changed | fixed | unknown
	Then     string  `json:"then"`
	Now      string  `json:"now"`
	Say      string  `json:"say"`
}

// opsStillReport is every problem of a capture asked again.
type opsStillReport struct {
	Src       string         `json:"src"`
	Cluster   string         `json:"cluster"`
	How       string         `json:"how"` // live | paste
	Live      string         `json:"live,omitempty"`
	Label     string         `json:"label,omitempty"`
	Same      string         `json:"same"` // same | another | gone | unknown: is it the capture's cluster
	Note      string         `json:"note,omitempty"`
	Notes     []string       `json:"notes"`
	CheckedAt int64          `json:"checkedAt"`
	Rows      []opsStillRow  `json:"rows"`
	Counts    map[string]int `json:"counts"`
}

// opsStillProblems are the ones worth asking again: not those somebody set aside.
func (a *App) opsStillProblems(c *opsCase, pick string) []*opsProblem {
	out := []*opsProblem{}
	for _, p := range a.opsProblemsFor(c, pick) {
		if p.Aside == nil {
			out = append(out, p)
		}
	}
	return out
}

// stillAnswer asks every problem's test and judges it. ask gives what the cluster says now, by the problem's
// place in the list.
func stillAnswer(c *opsCase, probs []*opsProblem, at time.Time, ask func(i int, q stillAsk) stillGot) []opsStillRow {
	rows := make([]opsStillRow, len(probs))
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, p := range probs {
		rows[i] = opsStillRow{Problem: p.ID, Title: p.Title, Severity: p.Severity, Cluster: p.Cluster, Obj: p.Obj, Answer: stillUnknown}
		t, err := stillTestOf(c, p)
		if err != nil {
			rows[i].Say = "Cannot tell: " + err.Error() + "."
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			in := &stillIn{a: t.a, then: stillGots{}, now: stillGots{}, thenAt: c.At, nowAt: at}
			for _, q := range t.asks {
				in.then[q.As], in.now[q.As] = stillCaptured(c, q), ask(i, q)
			}
			r, s := &rows[i], t.kind.judge(in)
			r.Test, r.Looks, r.Answer, r.Then, r.Now, r.Say = t.name, k8sUpper(t.what())+".", s.Answer, s.Then, s.Now, s.Say
		}()
	}
	wg.Wait()
	return rows
}

func stillCounts(rows []opsStillRow) map[string]int {
	out := map[string]int{stillTrue: 0, stillChanged: 0, stillFixed: 0, stillUnknown: 0}
	for _, r := range rows {
		out[r.Answer]++
	}
	return out
}

// ---------------------------------------------------------------- which running cluster is it

// opsStillCluster is a running cluster and what it is to the capture.
type opsStillCluster struct {
	Src   string `json:"src"`
	Label string `json:"label"`
	Same  string `json:"same"` // same | another | gone | unknown
	Say   string `json:"say"`

	uid, state string // what the custom resource there answers: found | absent | nokind | refused
	stack      int64
	frame      string
}

// stillMatch says what each running cluster is to the capture and puts the best first. uid is the custom
// resource's in the capture: a cluster that was built again has the same names and another uid.
func stillMatch(d *k8sDump, name, uid string, l []opsStillCluster) (out []opsStillCluster, best string) {
	rank := map[string]int{}
	for _, x := range l {
		here := d != nil && d.UploadedAt == "" && d.StackID != 0 && x.stack == d.StackID && x.frame == d.FrameID
		r := 9
		switch {
		case uid != "" && x.uid == uid:
			x.Same, x.Say, r = "same", "It is the capture's cluster: "+name+" has the same uid.", 0
		case uid != "" && x.uid != "" && here:
			x.Same, x.Say, r = "another", "The capture was taken here, and "+name+" was built again since: the same name, another cluster.", 2
		case uid != "" && x.uid != "":
			x.Same, x.Say, r = "another", "It has a "+name+" too, and it is another cluster: its uid is different.", 5
		case here && (x.state == stillAbsent || x.state == stillNoKind):
			x.Same, x.Say, r = "gone", "The capture was taken here, and "+name+" is not there any more.", 3
		case here && uid == "":
			x.Same, x.Say, r = "same", "The capture was taken here. It holds no custom resource to compare.", 1
		case here:
			x.Same, x.Say, r = "unknown", "The capture was taken here. The cluster did not say whether it is still the same.", 1
		case x.state == stillAbsent || x.state == stillNoKind:
			x.Same, x.Say, r = "gone", "It has no "+orDefault(name, "such cluster")+".", 8
		default:
			x.Same, x.Say, r = "unknown", "Not compared yet.", 7
		}
		rank[x.Src] = r
		out = append(out, x)
	}
	slices.SortStableFunc(out, func(a, b opsStillCluster) int { return rank[a.Src] - rank[b.Src] })
	if len(out) > 0 && rank[out[0].Src] <= 3 {
		best = out[0].Src
	}
	return opsSome(out), best
}

// stillRoot is the custom resource the capture is known by: the picked cluster's, or the first.
func stillRoot(c *opsCase, pick string) *opsObj {
	if cl := c.Cluster(pick); cl != nil {
		return c.ByRef(cl.Obj)
	}
	for _, cl := range c.Clusters() {
		if cl.Obj != nil {
			return c.ByRef(cl.Obj)
		}
	}
	return nil
}

// stillUID is the uid of the capture's custom resource. The newer collector leaves it out of the object, and
// what the operator made of it still names its owner.
func stillUID(c *opsCase, root *opsObj) string {
	if root == nil || root.Metadata.UID != "" {
		return root.uid()
	}
	for _, o := range c.Objs {
		for _, w := range o.Metadata.OwnerReferences {
			if o.Metadata.Namespace == root.Metadata.Namespace && w.Kind == root.Kind && w.Name == root.Metadata.Name && w.UID != "" {
				return w.UID
			}
		}
	}
	return ""
}

func (o *opsObj) uid() string {
	if o == nil {
		return ""
	}
	return o.Metadata.UID
}

func stillUIDAsk(o *opsObj) stillAsk {
	return stillAsk{As: "uid", Kind: o.Kind, Group: k8sGroupOf(o.k3dRawItem), NS: o.Metadata.Namespace, Name: o.Metadata.Name, Fields: []stillField{{"uid", "metadata.uid"}}}
}

// opsStillClusters compares the capture with every running cluster. One that somebody added by its
// kubeconfig is compared only while it is watched: it is not connected to for this.
func (a *App) opsStillClusters(ctx context.Context, c *opsCase, pick string) ([]opsStillCluster, string) {
	list := []opsStillCluster{}
	for _, t := range a.k8sTargets(ctx) {
		list = append(list, opsStillCluster{Src: t.Src, Label: t.StackName + " · " + t.Label, stack: t.StackID, frame: t.FrameID})
	}
	added, _ := a.k8sClusterList()
	for _, k := range added {
		list = append(list, opsStillCluster{Src: k.Src, Label: k.Name})
	}
	root, name, uid := stillRoot(c, pick), "", ""
	if root != nil {
		name, uid = root.Metadata.Namespace+"/"+root.Metadata.Name, stillUID(c, root)
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		var wg sync.WaitGroup
		slots := make(chan struct{}, 4)
		for i := range list {
			x := &list[i]
			if strings.HasPrefix(x.Src, "kc:") && k8sWatchRunning(x.Src) == nil {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				slots <- struct{}{}
				defer func() { <-slots }()
				l, _, err := a.stillLiveOf(ctx, x.Src)
				if err != nil {
					return
				}
				g := l.ask(ctx, stillUIDAsk(root))
				x.uid, x.state = g.row()["uid"], g.State
			}()
		}
		wg.Wait()
	}
	return stillMatch(c.Dump, name, uid, list)
}

// stillLiveOf opens a running cluster for asking: its watched moment where Kubernetes States has a fresh
// one, kubectl otherwise.
func (a *App) stillLiveOf(ctx context.Context, src string) (*stillLive, string, error) {
	kind, _, _ := strings.Cut(src, ":")
	if kind != "live" && kind != "kc" {
		return nil, "", errors.New("live is a running cluster: live:<stack>/<frame> or kc:<id>")
	}
	s, _, err := a.k8sSourceOf(ctx, src)
	if err != nil {
		return nil, "", err
	}
	l := &stillLive{kubectl: s.target.Kubectl, mayExec: s.target.StackID != 0}
	if l.kubectl != nil {
		l.get = func(ctx context.Context, path string) ([]byte, error) {
			out, err := s.target.Kubectl(ctx, "get", "--raw", path)
			return []byte(out), err
		}
	} else {
		l.get = func(ctx context.Context, path string) ([]byte, error) {
			api, err := s.API(ctx)
			if err != nil {
				return nil, err
			}
			return api.get(ctx, path)
		}
	}
	fresh := false
	if w := k8sWatchRunning(src); w != nil {
		w.mu.Lock()
		fresh = w.board != nil && w.state != "reconnecting" // else what it holds may be old
		w.mu.Unlock()
	}
	if fresh || l.kubectl == nil {
		if l.moment, err = s.Moment(ctx, 0); err != nil && l.kubectl == nil {
			return nil, s.Label, fmt.Errorf("the cluster cannot be read: %s", k8sPlainErr(err))
		}
	}
	return l, s.Label, nil
}

func (a *App) opsStillLive(ctx context.Context, c *opsCase, pick, src string) (*opsStillReport, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	l, label, err := a.stillLiveOf(ctx, src)
	if err != nil {
		return nil, err
	}
	if l.kubectl != nil && l.moment == nil { // one call first: a cluster that is down is one sentence, not one per problem
		if _, err := l.kubectl(ctx, "get", "--raw", "/version"); err != nil {
			return nil, fmt.Errorf("%s does not answer: %s", label, whyTail(k8sPlainErr(k8sKubectlErr(err))))
		}
	}
	r := &opsStillReport{Src: c.Src, Cluster: pick, How: "live", Live: src, Label: label, Notes: []string{}}
	l.fill(ctx, c, pick, r)
	r.Rows = stillAnswer(c, a.opsStillProblems(c, pick), time.Now(), func(_ int, q stillAsk) stillGot { return l.ask(ctx, q) })
	r.CheckedAt, r.Counts = time.Now().UnixMilli(), stillCounts(r.Rows)
	return r, nil
}

// fill says whether the cluster asked is the capture's.
func (l *stillLive) fill(ctx context.Context, c *opsCase, pick string, r *opsStillReport) {
	root := stillRoot(c, pick)
	if root == nil {
		r.Same = "unknown"
		return
	}
	r.Same, r.Note = stillSame(root, stillUID(c, root), l.ask(ctx, stillUIDAsk(root)))
}

func stillSame(root *opsObj, was string, g stillGot) (same, note string) {
	name := root.Metadata.Namespace + "/" + root.Metadata.Name
	switch uid := g.row()["uid"]; {
	case g.gone():
		return "gone", name + " is not in this cluster any more, so most of what the capture shows cannot be asked again."
	case uid == "" || was == "":
		return "unknown", "It is not known whether " + name + " is the same one as in the capture."
	case uid != was:
		return "another", name + " was built again after the capture: the same name, another cluster. The answers are about the new one."
	}
	return "same", ""
}

// ---------------------------------------------------------------- the last answers, kept with the capture

// opsStillFile is beside the capture's own file and goes with it.
func opsStillFile(d *k8sDump) string { return d.Path + ".still.json" }

var opsStillMu sync.Mutex

func opsStillKept(c *opsCase) map[string]*opsStillReport {
	out := map[string]*opsStillReport{}
	if c.Dump != nil && c.Dump.Path != "" {
		if b, err := os.ReadFile(opsStillFile(c.Dump)); err == nil {
			json.Unmarshal(b, &out)
		}
	}
	return out
}

func opsStillKeep(c *opsCase, r *opsStillReport) {
	if c.Dump == nil || c.Dump.Path == "" {
		return
	}
	opsStillMu.Lock()
	defer opsStillMu.Unlock()
	all := opsStillKept(c)
	all[r.Cluster] = r
	tmp := opsStillFile(c.Dump) + ".tmp"
	if os.WriteFile(tmp, mustJSON(all), 0o600) == nil {
		os.Rename(tmp, opsStillFile(c.Dump))
	}
}

// ---------------------------------------------------------------- endpoints

const stillPasteMax = 4 << 20

func init() {
	opsRoutes = append(opsRoutes,
		apiRoute{Method: "GET", Path: "/api/opsummary/still", Group: gOpSum, Handler: m((*App).handleOpsStillLast),
			Summary: "Is it still true: the running clusters a capture can be asked again on, which one is its own, and the last answers. ?src=, ?cluster=."},
		apiRoute{Method: "POST", Path: "/api/opsummary/still", Group: gOpSum, ReadOnly: true, Handler: m((*App).handleOpsStill),
			Summary: "Ask each problem of a capture again on a running cluster, by read-only looks: {\"src\", \"cluster\", \"live\"}. Without live, the capture's own cluster is found by its custom resource's uid."},
		apiRoute{Method: "GET", Path: "/api/opsummary/still/script", Group: gOpSum, Handler: m((*App).handleOpsStillScript),
			Summary: "The same questions as one read-only bash script for a cluster DBCanvas cannot reach: ?src=, ?cluster=, ?format=sh for the file itself."},
		apiRoute{Method: "POST", Path: "/api/opsummary/still/paste", Group: gOpSum, ReadOnly: true, Handler: m((*App).handleOpsStillPaste),
			Summary: "Read what the script printed: {\"src\", \"cluster\", \"text\"}, into the same answers."})
}

func (a *App) handleOpsStillLast(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	pick := c.opsPick(r)
	clusters, best := a.opsStillClusters(r.Context(), c, pick)
	writeJSON(w, http.StatusOK, map[string]any{"clusters": clusters, "best": best, "last": opsStillKept(c)[pick], "problems": len(a.opsStillProblems(c, pick))})
}

// opsStillBody reads a request's body and the capture it names. It writes the error itself.
func (a *App) opsStillBody(w http.ResponseWriter, r *http.Request) (c *opsCase, pick, live, text string, ok bool) {
	var b struct{ Src, Cluster, Live, Text string }
	r.Body = http.MaxBytesReader(w, r.Body, stillPasteMax)
	if data, err := io.ReadAll(r.Body); err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "that is more text than the script prints")
		return
	} else if json.Unmarshal(data, &b) != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	if c, ok = a.opsForSrc(w, r, b.Src); !ok {
		return
	}
	pick = "all"
	if c.Cluster(b.Cluster) != nil {
		pick = b.Cluster
	} else if b.Cluster == "" && len(c.clusters) == 1 {
		pick = c.clusters[0].ID
	}
	return c, pick, strings.TrimSpace(b.Live), b.Text, true
}

func (a *App) handleOpsStill(w http.ResponseWriter, r *http.Request) {
	c, pick, live, _, ok := a.opsStillBody(w, r)
	if !ok {
		return
	}
	if live == "" {
		if _, live = a.opsStillClusters(r.Context(), c, pick); live == "" {
			writeErr(w, http.StatusConflict, "none of the running clusters is the capture's. Pick one, or run the script on the cluster and paste what it prints.")
			return
		}
	}
	rep, err := a.opsStillLive(r.Context(), c, pick, live)
	if err != nil {
		writeErr(w, http.StatusBadGateway, k8sUpper(err.Error()))
		return
	}
	opsStillKeep(c, rep)
	writeJSON(w, http.StatusOK, rep)
}

func (a *App) handleOpsStillScript(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	probs := a.opsStillProblems(c, c.opsPick(r))
	text, left := opsStillScriptOf(c, probs)
	if r.URL.Query().Get("format") == "sh" {
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="still-true.sh"`)
		io.WriteString(w, text)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"script": text, "name": "still-true.sh", "problems": len(probs) - len(left), "left": opsSome(left), "asksDatabases": strings.Contains(text, "\ndb ")})
}

func (a *App) handleOpsStillPaste(w http.ResponseWriter, r *http.Request) {
	c, pick, _, text, ok := a.opsStillBody(w, r)
	if !ok {
		return
	}
	rep, err := opsStillRead(c, pick, a.opsStillProblems(c, pick), text)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	opsStillKeep(c, rep)
	writeJSON(w, http.StatusOK, rep)
}
