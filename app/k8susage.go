package main

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// k8susage.go: quantities. What objects ask for, what they may use, and what they use, read from
// the metrics API and the kubelets' own summaries.

// k8sMetrics is one reading. The figures are averages over some fifteen seconds and arrive about
// as late, so they never prove or rule out a spike.
type k8sMetrics struct {
	At         time.Time                      `json:"at"`
	Pods       map[string]k8sUsage            `json:"pods,omitempty"`       // pod UID → CPU, Mem (summed over its containers)
	Containers map[string]map[string]k8sUsage `json:"containers,omitempty"` // pod UID → container → CPU, Mem
	Nodes      map[string]k8sUsage            `json:"nodes,omitempty"`      // node name → CPU, Mem, and its disk in VolUsed, VolCap
	Volumes    map[string]k8sUsage            `json:"volumes,omitempty"`    // claim "ns/name" → VolUsed, VolCap
}

// k8sNumber reads a Kubernetes quantity: "100m", "1.5", "2Gi", "6G", "1e3", "989886n".
func k8sNumber(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "i") && len(s) > 2:
		i := strings.IndexByte("KMGTPE", s[len(s)-2])
		if i < 0 {
			return 0, false
		}
		mult, s = math.Pow(1024, float64(i+1)), s[:len(s)-2]
	default:
		unit := map[byte]float64{'n': 1e-9, 'u': 1e-6, 'm': 1e-3, 'k': 1e3, 'M': 1e6, 'G': 1e9, 'T': 1e12, 'P': 1e15, 'E': 1e18}
		if u, ok := unit[s[len(s)-1]]; ok {
			mult, s = u, s[:len(s)-1]
		}
	}
	// ParseFloat takes words and hexadecimals a quantity may not hold.
	if strings.Trim(s, "0123456789.eE+-") != "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(v, 0) {
		return 0, false
	}
	return v * mult, true
}

// k8sRoundUp rounds up as Kubernetes does, past the noise of a binary fraction.
func k8sRoundUp(v float64) int64 {
	if r := math.Round(v); math.Abs(v-r) < 1e-6*math.Max(1, math.Abs(v)) && math.Abs(v) < 1<<40 {
		return int64(r)
	}
	if v >= math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(math.Ceil(v))
}

// k8sBytes is a quantity in whole units, 0 when it cannot be read.
func k8sBytes(s string) int64 { v, _ := k8sNumber(s); return k8sRoundUp(v) }

// k8sMilli is a quantity in thousandths, 0 when it cannot be read.
func k8sMilli(s string) int64 { v, _ := k8sNumber(s); return k8sRoundUp(v * 1000) }

// k8sMemText prints bytes the way a manifest would: "1.7 Gi".
func k8sMemText(n int64) string {
	v, unit := float64(n), "B"
	for _, u := range []string{"Ki", "Mi", "Gi", "Ti", "Pi"} {
		if math.Abs(v) < 1024 {
			break
		}
		v, unit = v/1024, u
	}
	if v >= 100 || unit == "B" {
		return strconv.FormatFloat(v, 'f', 0, 64) + " " + unit
	}
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0") + " " + unit
}

// k8sCPUText prints millicores as cores: "0.05 CPU".
func k8sCPUText(milli int64) string {
	d := 1
	if milli < 100 {
		d = 2
	}
	if milli > 0 && milli < 10 {
		d = 3
	}
	s := strconv.FormatFloat(float64(milli)/1000, 'f', d, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s + " CPU"
}

// ---------------------------------------------------------------- what a pod asks for

// k8sAmount is a share of a node: millicores, bytes, bytes of storage, pods.
type k8sAmount struct {
	CPU  int64 `json:"cpu,omitempty"`
	Mem  int64 `json:"mem,omitempty"`
	Vol  int64 `json:"vol,omitempty"`
	Pods int64 `json:"pods,omitempty"`
}

type k8sSchedRes struct {
	Requests map[string]string `json:"requests"`
	Limits   map[string]string `json:"limits"`
}

type k8sSchedCont struct {
	Name          string      `json:"name"`
	RestartPolicy string      `json:"restartPolicy"` // Always on an init container: a sidecar
	Resources     k8sSchedRes `json:"resources"`
	Ports         []struct {
		HostPort int    `json:"hostPort"`
		HostIP   string `json:"hostIP"`
		Protocol string `json:"protocol"`
	} `json:"ports"`
}

// k8sPodRequests adds up a pod as the scheduler does: the containers and sidecars together, or the
// hungriest moment of the start if that is more, plus the runtime's overhead.
func k8sPodRequests(s *k8sPodSched) map[string]float64 {
	return k8sPodTotal(s, func(r k8sSchedRes) map[string]string { return r.Requests })
}

func k8sPodTotal(s *k8sPodSched, of func(k8sSchedRes) map[string]string) map[string]float64 {
	sum, side, start := map[string]float64{}, map[string]float64{}, map[string]float64{}
	add := func(to map[string]float64, r map[string]string) {
		for k, v := range r {
			n, _ := k8sNumber(v)
			to[k] += n
		}
	}
	for _, c := range s.Containers {
		add(sum, of(c.Resources))
	}
	for _, c := range s.InitContainers {
		if c.RestartPolicy == "Always" {
			add(side, of(c.Resources))
			for k, v := range side {
				start[k] = math.Max(start[k], v)
			}
			continue
		}
		now := map[string]float64{}
		add(now, of(c.Resources))
		for k, v := range now {
			start[k] = math.Max(start[k], v+side[k])
		}
	}
	for k, v := range side {
		sum[k] += v
	}
	for k, v := range start {
		sum[k] = math.Max(sum[k], v)
	}
	// Resources set on the pod itself stand for all its containers.
	for k, v := range of(s.Resources) {
		if n, ok := k8sNumber(v); ok {
			sum[k] = n
		}
	}
	add(sum, s.Overhead)
	return sum
}

// k8sPodLimits is what a pod may use, and only for a resource every running container is limited in.
func k8sPodLimits(s *k8sPodSched) (cpu, mem int64) {
	total := k8sPodTotal(s, func(r k8sSchedRes) map[string]string { return r.Limits })
	all := func(res string) bool {
		if s.Resources.Limits[res] != "" {
			return true
		}
		for _, c := range s.Containers {
			if c.Resources.Limits[res] == "" {
				return false
			}
		}
		for _, c := range s.InitContainers {
			if c.RestartPolicy == "Always" && c.Resources.Limits[res] == "" {
				return false
			}
		}
		return len(s.Containers) > 0
	}
	if all("cpu") {
		cpu = k8sRoundUp(total["cpu"] * 1000)
	}
	if all("memory") {
		mem = k8sRoundUp(total["memory"])
	}
	return cpu, mem
}

// ---------------------------------------------------------------- reading

// k8sReadMetrics reads the metrics API and the kubelets' summaries. A cluster without
// metrics-server returns what the kubelets gave and a note saying so.
func k8sReadMetrics(ctx context.Context, api *k8sAPI, m *k8sMoment) (*k8sMetrics, string) {
	if api == nil || m == nil {
		return nil, ""
	}
	return k8sReadMetricsWith(ctx, api.get, m)
}

// k8sSummaryNodes is the most kubelets asked per reading: each answer is some hundred kilobytes.
const k8sSummaryNodes = 30

func k8sReadMetricsWith(ctx context.Context, get func(context.Context, string) ([]byte, error), m *k8sMoment) (*k8sMetrics, string) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var nodes []string
	for _, n := range m.placement().nodes {
		if n.ready && len(nodes) < k8sSummaryNodes {
			nodes = append(nodes, n.name)
		}
	}
	paths := []string{"/apis/metrics.k8s.io/v1beta1/pods", "/apis/metrics.k8s.io/v1beta1/nodes"}
	for _, n := range nodes {
		paths = append(paths, "/api/v1/nodes/"+url.PathEscape(n)+"/proxy/stats/summary")
	}
	docs := make([][]byte, len(paths))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 6)
	for i, p := range paths {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			if b, err := get(ctx, p); err == nil {
				docs[i] = b
			}
		}()
	}
	wg.Wait()
	met := k8sParseMetrics(m, docs[0], docs[1], docs[2:]...)
	silent := []string{}
	for i, n := range nodes {
		if docs[i+2] == nil {
			silent = append(silent, n)
		}
	}
	return met, k8sMetricsNote(met, docs[0] != nil, nodes, silent)
}

// k8sMetricsNote says in one sentence what is missing from a reading, "" when nothing is.
func k8sMetricsNote(met *k8sMetrics, server bool, asked, silent []string) string {
	none := len(silent) == len(asked)
	switch {
	case met == nil && none:
		return "No use is shown: the metrics server is missing or not answering, and neither do the nodes' kubelets."
	case met == nil:
		return "No use is shown: there are no measurements yet."
	case !server && len(silent) > 0:
		return "The metrics server is missing or not answering, so use is read from each node's kubelet, and " + k8sNames(silent, 3) + " did not answer."
	case !server:
		return "The metrics server is missing or not answering, so use is read from each node's kubelet."
	case none:
		return "How full the volumes are is not shown: the nodes' kubelets did not answer."
	case len(silent) > 0:
		return "How full the volumes on " + k8sNames(silent, 3) + " are is not shown: the kubelet there did not answer."
	}
	return ""
}

// k8sNames lists names, the first max of them and how many more.
func k8sNames(names []string, max int) string {
	if len(names) > max {
		return strings.Join(names[:max], ", ") + " and " + strconv.Itoa(len(names)-max) + " more"
	}
	return joinAnd(names)
}

// k8sParseMetrics reads the two lists of the metrics API and any number of kubelet summaries (or
// one array of them). The metrics API wins where both know a pod. nil when nothing was read.
func k8sParseMetrics(m *k8sMoment, mpods, mnodes []byte, summaries ...[]byte) *k8sMetrics {
	out := &k8sMetrics{Pods: map[string]k8sUsage{}, Containers: map[string]map[string]k8sUsage{},
		Nodes: map[string]k8sUsage{}, Volumes: map[string]k8sUsage{}}
	seen := func(at string) {
		if t, err := time.Parse(time.RFC3339, at); err == nil && t.After(out.At) {
			out.At = t
		}
	}
	type use struct{ CPU, Memory string }
	var pods struct {
		Items []struct {
			Metadata   struct{ Name, Namespace string }
			Timestamp  string
			Containers []struct {
				Name  string
				Usage use
			}
		}
	}
	json.Unmarshal(mpods, &pods)
	for _, p := range pods.Items {
		it := m.find("Pod", p.Metadata.Namespace, p.Metadata.Name)
		if it == nil {
			continue
		}
		// A StatefulSet's pod comes back under the same name; the figures may still be its predecessor's.
		at, err1 := time.Parse(time.RFC3339, p.Timestamp)
		born, err2 := time.Parse(time.RFC3339, it.Metadata.CreationTimestamp)
		if err1 == nil && err2 == nil && at.Before(born) {
			continue
		}
		seen(p.Timestamp)
		uid, sum, byName := k8sUID(it), k8sUsage{}, map[string]k8sUsage{}
		for _, c := range p.Containers {
			u := k8sUsage{CPU: k8sMilli(c.Usage.CPU), Mem: k8sBytes(c.Usage.Memory)}
			byName[c.Name] = u
			sum.CPU, sum.Mem = sum.CPU+u.CPU, sum.Mem+u.Mem
		}
		if len(byName) > 0 {
			out.Pods[uid], out.Containers[uid] = sum, byName
		}
	}
	var nodes struct {
		Items []struct {
			Metadata  struct{ Name string }
			Timestamp string
			Usage     use
		}
	}
	json.Unmarshal(mnodes, &nodes)
	for _, n := range nodes.Items {
		seen(n.Timestamp)
		out.Nodes[n.Metadata.Name] = k8sUsage{CPU: k8sMilli(n.Usage.CPU), Mem: k8sBytes(n.Usage.Memory)}
	}
	for _, doc := range summaries {
		var list []json.RawMessage
		if json.Unmarshal(doc, &list) != nil {
			list = []json.RawMessage{doc}
		}
		for _, d := range list {
			k8sParseSummary(m, d, out)
		}
	}
	if len(out.Pods)+len(out.Nodes)+len(out.Volumes) == 0 {
		return nil
	}
	if out.At.IsZero() {
		out.At = m.At
	}
	return out
}

func k8sParseSummary(m *k8sMoment, doc []byte, out *k8sMetrics) {
	type stat struct {
		CPU *struct {
			UsageNanoCores float64 `json:"usageNanoCores"`
		} `json:"cpu"`
		Memory *struct {
			Time            string `json:"time"`
			WorkingSetBytes int64  `json:"workingSetBytes"`
		} `json:"memory"`
	}
	usage := func(s stat) (u k8sUsage, ok bool) {
		if s.CPU != nil {
			u.CPU = k8sRoundUp(s.CPU.UsageNanoCores / 1e6)
		}
		if s.Memory != nil {
			u.Mem = s.Memory.WorkingSetBytes
		}
		return u, u.CPU > 0 || u.Mem > 0
	}
	type disk struct {
		UsedBytes     int64 `json:"usedBytes"`
		CapacityBytes int64 `json:"capacityBytes"`
	}
	var s struct {
		Node struct {
			stat
			NodeName string `json:"nodeName"`
			FS       disk   `json:"fs"`
		} `json:"node"`
		Pods []struct {
			stat
			PodRef     struct{ Name, Namespace, UID string } `json:"podRef"`
			Containers []struct {
				stat
				Name string `json:"name"`
			} `json:"containers"`
			Volume []struct {
				disk
				PVCRef *struct{ Name, Namespace string } `json:"pvcRef"`
			} `json:"volume"`
		} `json:"pods"`
	}
	if json.Unmarshal(doc, &s) != nil || s.Node.NodeName == "" {
		return
	}
	at := func(x stat) {
		if x.Memory == nil {
			return
		}
		// The metrics API's own times are kept when it answered.
		if t, err := time.Parse(time.RFC3339, x.Memory.Time); err == nil && t.After(out.At) {
			out.At = t
		}
	}
	n, had := out.Nodes[s.Node.NodeName]
	if u, ok := usage(s.Node.stat); ok && !had {
		n = u
		at(s.Node.stat)
	}
	n.VolUsed, n.VolCap = s.Node.FS.UsedBytes, s.Node.FS.CapacityBytes
	out.Nodes[s.Node.NodeName] = n
	for _, p := range s.Pods {
		it := m.find("Pod", p.PodRef.Namespace, p.PodRef.Name)
		// The kubelet still reports a pod just replaced. A static pod's uid there is its file's.
		if it != nil && (it.Metadata.UID == p.PodRef.UID || it.Metadata.Annotations["kubernetes.io/config.mirror"] != "") {
			uid := k8sUID(it)
			if _, ok := out.Pods[uid]; !ok {
				if u, ok := usage(p.stat); ok {
					out.Pods[uid] = u
					byName := map[string]k8sUsage{}
					for _, c := range p.Containers {
						if u, ok := usage(c.stat); ok {
							byName[c.Name] = u
						}
					}
					out.Containers[uid] = byName
					at(p.stat)
				}
			}
		}
		for _, v := range p.Volume {
			if v.PVCRef != nil && v.CapacityBytes > 0 {
				out.Volumes[v.PVCRef.Namespace+"/"+v.PVCRef.Name] = k8sUsage{VolUsed: v.UsedBytes, VolCap: v.CapacityBytes}
			}
		}
	}
}

// ---------------------------------------------------------------- by object

// k8sUsageOf is what each pod, node and claim uses against what it asked for and may use. A
// node's limits are what it can give to pods.
func k8sUsageOf(m *k8sMoment) map[string]k8sUsage {
	out, pl := map[string]k8sUsage{}, m.placement()
	for _, p := range pl.pods {
		if u := pl.podUsage(m, p); u != (k8sUsage{}) {
			out[p.uid] = u
		}
	}
	for _, n := range pl.nodes {
		u := k8sUsage{CPUReq: n.req.CPU, CPULimit: n.alloc.CPU, MemReq: n.req.Mem, MemLimit: n.alloc.Mem}
		if m.Metrics != nil {
			x := m.Metrics.Nodes[n.name]
			u.CPU, u.Mem, u.VolUsed, u.VolCap = x.CPU, x.Mem, x.VolUsed, x.VolCap
		}
		out[n.uid] = u
	}
	for _, c := range pl.claims {
		if u := c.use(m); u.VolCap > 0 {
			out[c.uid] = u
		}
	}
	return out
}

func (pl *k8sPlacement) podUsage(m *k8sMoment, p *k8sPodLoad) k8sUsage {
	u := k8sUsage{CPUReq: p.req.CPU, MemReq: p.req.Mem, CPULimit: p.lim.CPU, MemLimit: p.lim.Mem}
	if p.done || m.Metrics == nil {
		return u
	}
	x := m.Metrics.Pods[p.uid]
	u.CPU, u.Mem = x.CPU, x.Mem
	worst := 0.0
	for _, c := range append(append([]k8sSchedCont{}, p.spec.InitContainers...), p.spec.Containers...) {
		lim, used := k8sBytes(c.Resources.Limits["memory"]), m.Metrics.Containers[p.uid][c.Name].Mem
		if lim > 0 && used > 0 && float64(used)/float64(lim) > worst {
			worst = float64(used) / float64(lim)
			u.Cont, u.ContMem, u.ContMemLimit = c.Name, used, lim
		}
	}
	// Of several volumes, the fullest: one full volume is enough to stop a database.
	for _, name := range p.claims {
		if c := pl.claimAt[p.it.Metadata.Namespace+"/"+name]; c != nil {
			if v := c.use(m); k8sFuller(v, u) {
				u.VolUsed, u.VolCap, u.VolShared = v.VolUsed, v.VolCap, v.VolShared
			}
		}
	}
	return u
}

// k8sFuller says whether volume a is fuller than b, by share.
func k8sFuller(a, b k8sUsage) bool {
	return a.VolCap > 0 && (b.VolCap == 0 || float64(a.VolUsed)/float64(a.VolCap) > float64(b.VolUsed)/float64(b.VolCap))
}

// ---------------------------------------------------------------- over time

// k8sUsagePoint is one sample of a sparkline.
type k8sUsagePoint struct {
	T int64 `json:"t"` // ms
	k8sUsage
}

// k8sUsageSeries is one object's use over the recording, and the limits it has now.
type k8sUsageSeries struct {
	UID    string          `json:"uid"`
	Points []k8sUsagePoint `json:"points"`
	Now    k8sUsage        `json:"now"`
	Note   string          `json:"note,omitempty"`
}

const k8sUsageMaxPoints = 240

// k8sUsagePoints reads one pod's, node's or claim's samples between two moments (0: no bound),
// thinned to what a sparkline can show. Each kept sample is the highest of those it stands for.
func k8sUsagePoints(m *k8sMoment, uid string, from, to int64) []k8sUsagePoint {
	it := m.item(uid)
	out := []k8sUsagePoint{}
	if it == nil {
		return out
	}
	hist := m.MetricHistory
	if len(hist) == 0 && m.Metrics != nil {
		hist = []k8sMetrics{*m.Metrics}
	}
	for i := range hist {
		h := &hist[i]
		t := h.At.UnixMilli()
		if (from > 0 && t < from) || (to > 0 && t > to) || (len(out) > 0 && out[len(out)-1].T == t) {
			continue
		}
		var u k8sUsage
		var ok bool
		switch strings.ToLower(it.Kind) {
		case "pod":
			u, ok = h.Pods[uid]
			if ok {
				p := m.placement().podAt[uid]
				for _, name := range p.claims {
					if v := h.Volumes[it.Metadata.Namespace+"/"+name]; k8sFuller(v, u) {
						u.VolUsed, u.VolCap = v.VolUsed, v.VolCap
					}
				}
			}
		case "node":
			u, ok = h.Nodes[it.Metadata.Name]
		case "persistentvolumeclaim":
			u, ok = h.Volumes[it.Metadata.Namespace+"/"+it.Metadata.Name]
		}
		if ok {
			out = append(out, k8sUsagePoint{T: t, k8sUsage: u})
		}
	}
	if len(out) <= k8sUsageMaxPoints {
		return out
	}
	step := (len(out) + k8sUsageMaxPoints - 1) / k8sUsageMaxPoints
	thin := out[:0:0]
	for i := 0; i < len(out); i += step {
		p := out[i]
		for _, q := range out[i:min(i+step, len(out))] {
			p.T = q.T
			p.CPU, p.Mem, p.VolUsed = max64(p.CPU, q.CPU), max64(p.Mem, q.Mem), max64(p.VolUsed, q.VolUsed)
		}
		thin = append(thin, p)
	}
	return thin
}

// k8sMemTrend is how a container's memory moved over the recent samples.
type k8sMemTrend struct {
	From  int64         // bytes when the rise began
	Since time.Duration // how long ago that was
	Left  time.Duration // until the limit at this rate; 0 when it does not rise or is over a day away
}

// k8sMemTrendOf fits a line through a container's last hour, starting again after a fall: a
// restart or a freed cache is a new beginning. It wants five minutes of samples before it speaks.
func k8sMemTrendOf(m *k8sMoment, uid, cont string, limit int64) (k8sMemTrend, bool) {
	type pt struct{ t, v float64 }
	var pts []pt
	var last time.Time
	for i := range m.MetricHistory {
		h := &m.MetricHistory[i]
		v := h.Containers[uid][cont].Mem
		if v == 0 || m.At.Sub(h.At) > time.Hour+5*time.Minute || !h.At.After(last) {
			continue
		}
		if n := len(pts); n > 0 && float64(v) < 0.8*pts[n-1].v {
			pts = pts[:0]
		}
		last = h.At
		pts = append(pts, pt{float64(h.At.UnixMilli()) / 1000, float64(v)})
	}
	n := len(pts)
	if n < 4 || pts[n-1].t-pts[0].t < 300 {
		return k8sMemTrend{}, false
	}
	var mt, mv, num, den float64
	for _, p := range pts {
		mt, mv = mt+p.t/float64(n), mv+p.v/float64(n)
	}
	for _, p := range pts {
		num, den = num+(p.t-mt)*(p.v-mv), den+(p.t-mt)*(p.t-mt)
	}
	out := k8sMemTrend{From: int64(pts[0].v), Since: time.Duration(pts[n-1].t-pts[0].t) * time.Second}
	slope := num / den
	// Less than two percent of the limit in the whole window is noise.
	if slope*(pts[n-1].t-pts[0].t) > 0.02*float64(limit) {
		if left := (float64(limit) - pts[n-1].v) / slope; left > 0 && left < 86400 {
			out.Left = time.Duration(left) * time.Second
		}
	}
	return out, true
}

// ---------------------------------------------------------------- HTTP

// handleK8sFit answers "could it run here?" for one pod: GET ?src=&uid=&at=.
func (a *App) handleK8sFit(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	m, err := s.Moment(r.Context(), k8sAt(r, "at"))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	fit := k8sFitOf(m, r.URL.Query().Get("uid"))
	if fit == nil {
		writeErr(w, http.StatusNotFound, "that pod is not in the cluster at this moment")
		return
	}
	writeJSON(w, http.StatusOK, fit)
}

// handleK8sUsageHistory is a sparkline's points for a pod, a node or a claim: GET ?src=&uid=&from=&to=.
func (a *App) handleK8sUsageHistory(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	from, to, uid := k8sAt(r, "from"), k8sAt(r, "to"), r.URL.Query().Get("uid")
	m, err := s.Moment(r.Context(), to)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if m.item(uid) == nil {
		writeErr(w, http.StatusNotFound, "that object is not in the cluster at this moment")
		return
	}
	writeJSON(w, http.StatusOK, k8sUsageSeries{UID: uid, Points: k8sUsagePoints(m, uid, from, to), Now: k8sUsageOf(m)[uid], Note: m.MetricsNote})
}
