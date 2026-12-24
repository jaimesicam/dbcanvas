package main

// cases_read.go — reading a case: the readers' readings on one clock, the questions they
// answer, the gaps, readings joined across media, and the report (case-analysis phases 4–7).
//
// C1 holds: nothing here parses a medium. Stalk Summary reads each capture, Log Summary reads
// the case's logs together (as one bundle, each log under its node's name); this file takes
// their findings with their citations, puts them on the case's UTC clock and its nodes, and
// joins them. Predictions (phase 8) are not made here.

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type caseCite struct {
	Item    string `json:"item"`
	File    string `json:"file,omitempty"` // archive member, or the log's name
	T       int64  `json:"t,omitempty"`    // UTC
	Line    int    `json:"line,omitempty"`
	Sample  int    `json:"sample,omitempty"`
	What    string `json:"what,omitempty"`
	Excerpt string `json:"excerpt,omitempty"`
}

type caseReading struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"` // finding | joined
	Level      string     `json:"level"`
	Topic      string     `json:"topic,omitempty"`
	Node       string     `json:"node,omitempty"`
	Nodes      []string   `json:"nodes,omitempty"`
	Media      []string   `json:"media"`
	Items      []string   `json:"items"`
	Title      string     `json:"title"`
	Text       string     `json:"text"`
	Advice     string     `json:"advice,omitempty"`
	At         int64      `json:"at,omitempty"`
	Until      int64      `json:"until,omitempty"`
	Confidence string     `json:"confidence,omitempty"`
	Cites      []caseCite `json:"cites,omitempty"`
	// Joined: the readings this one was made from, and how they relate.
	Joined   []string `json:"joined,omitempty"`
	Relation string   `json:"relation,omitempty"` // corroborates | explains | contradicts
	// ExplainedBy: a reading in another medium that gives this one's cause.
	ExplainedBy string `json:"explainedBy,omitempty"`
	Incident    int    `json:"incident,omitempty"`
}

type caseQuestion struct {
	ID     string   `json:"id"`
	Text   string   `json:"text"`
	Media  string   `json:"media"`  // what can answer it
	Status string   `json:"status"` // answered | partly | blind
	Answer string   `json:"answer"` // yes | no | ""
	Why    string   `json:"why"`
	By     []string `json:"by,omitempty"` // reading ids
}

type caseGap struct {
	Node    string `json:"node,omitempty"`
	Kind    string `json:"kind"` // node | medium | window | clock
	Text    string `json:"text"`
	Collect string `json:"collect,omitempty"`
	Weight  int    `json:"weight"`
}

type caseIncident struct {
	N        int      `json:"n"`
	From     int64    `json:"from"`
	To       int64    `json:"to"`
	Level    string   `json:"level"`
	Title    string   `json:"title"`
	Nodes    []string `json:"nodes"`
	Readings []string `json:"readings"`
	Media    []string `json:"media"`
}

type caseReadingOut struct {
	Readings  []caseReading  `json:"readings"`
	Incidents []caseIncident `json:"incidents"`
	Questions []caseQuestion `json:"questions"`
	Gaps      []caseGap      `json:"gaps"`
	NotRead   []string       `json:"notRead,omitempty"` // items with no reader yet, or unread
	caps      []caseCapture  // the captures as read, for what compares two of them
	Rules     string         `json:"rules"`
	ReadAt    string         `json:"readAt"`
}

var (
	caseReadCache   sync.Map // "cid@updatedAt" → *caseReadingOut
	caseReadCacheMu sync.Mutex
)

// caseTopicOf files a reader's finding under a question.
func caseTopicOf(id string) string {
	id = strings.ToLower(id)
	for _, t := range []struct{ topic, keys string }{
		{"meta", "coverage healthy quiet single-source disjoint observed"},
		{"space", "disk-full diskfull wal-full diskspace"},
		{"restart", "crash unclean-restart clean-stop bootstrap killed startup restart"},
		{"refused", "too-many-connections conn-limit connlimit proxysql pgbouncer refused aborted"},
		{"throughput", "purgelag iopending bufferpoolpressure flushing"},
		{"unreachable", "serverstate"},
		{"replica", "replication repl lag source- silent-reconnect too-stale replicalag replica applyscan semisync"},
		{"unreachable", "partition quorum unavailab disagreement member-down dcs-lost split no-primary noprimary election failover vote cluster-down"},
		{"membership", "sst ist desync transfer clone initial-sync rejoin"},
		{"stall", "flow-control flowcontrol toi big-writeset bigwriteset rsu chained-stall conflicts galera writestall"},
		{"backup", "backup pgbackrest snapshot"},
		{"waiting", "lock-queue lockqueue waiting metadatalocks rowlockwaits innodbtrx"},
		{"throughput", "redo checkpoint cache disk-reads collscan bufferpool saturation cpu disk throughput scans threads tmpdisk tablecache"},
	} {
		for _, k := range strings.Fields(t.keys) {
			if strings.Contains(id, k) {
				return t.topic
			}
		}
	}
	return "other"
}

func caseLevel(sev string) string {
	switch sev {
	case "bad", vsCrit:
		return vsCrit
	case vsWarn:
		return vsWarn
	case vsInfo:
		return vsInfo
	}
	return vsOK
}

// caseRead reads a case: each item through its reader, the results on the case's clock.
func caseRead(c *caseRecord) *caseReadingOut {
	key := fmt.Sprintf("%d@%s", c.ID, c.UpdatedAt)
	if c.ID == 0 {
		key = ""
	}
	if v, ok := caseReadCache.Load(key); ok && key != "" {
		return v.(*caseReadingOut)
	}
	caseReadCacheMu.Lock()
	defer caseReadCacheMu.Unlock()
	out := &caseReadingOut{Rules: caseRulesVersion, ReadAt: time.Now().UTC().Format(time.RFC3339)}
	nodeName := map[string]string{}
	for _, n := range c.Nodes {
		nodeName[n.ID] = n.Name
	}
	var logItems []caseItem
	for _, it := range c.Items {
		if it.Excluded {
			continue
		}
		switch {
		case it.Medium == medPtStalk:
			rs, m := caseReadCapture(c, it)
			out.Readings = append(out.Readings, rs...)
			if m != nil {
				cp := caseCapture{it: it, m: m}
				out.caps = append(out.caps, cp)
				out.Readings = append(out.Readings, caseEventReadings(cp)...)
			}
		case it.Medium == medK8sStates:
			out.Readings = append(out.Readings, caseReadK8sStates(c, it)...)
		case it.Medium == medOperator:
			out.Readings = append(out.Readings, caseReadOperator(c, it)...)
		case it.Medium == medOpSummary:
			out.Readings = append(out.Readings, caseReadOpSummary(c, it)...)
		case caseMediumInfo[it.Medium].Reader == "log-summary":
			logItems = append(logItems, it)
		default:
			out.NotRead = append(out.NotRead, fmt.Sprintf("%s (%s): stored and on the coverage map; nothing in an investigation reads it yet", it.Name, caseMediumInfo[it.Medium].Label))
		}
	}
	if len(logItems) > 0 {
		out.Readings = append(out.Readings, caseReadLogs(c, logItems)...)
	}
	// What two captures say about each other in the same second.
	out.Readings = append(out.Readings, caseCompareCaptures(c, out.caps)...)
	for i := range out.Readings {
		r := &out.Readings[i]
		if r.Node != "" {
			r.Nodes = []string{r.Node}
		}
	}
	caseJoin(c, out)
	caseIncidents(c, out)
	out.Questions = caseQuestions(c, out)
	out.Gaps = caseGaps(c, out)
	out.caps = nil // the models are large; nothing after this needs them
	sort.SliceStable(out.Readings, func(i, j int) bool { return out.Readings[i].At < out.Readings[j].At })
	// Lists are never null: a case with nothing read yet (e.g. only Query Runner snapshots)
	// answered null and the page's .map crashed.
	if out.Readings == nil {
		out.Readings = []caseReading{}
	}
	if out.Incidents == nil {
		out.Incidents = []caseIncident{}
	}
	if out.Questions == nil {
		out.Questions = []caseQuestion{}
	}
	if out.Gaps == nil {
		out.Gaps = []caseGap{}
	}
	if key != "" {
		caseReadCache.Store(key, out)
	}
	return out
}

func caseItemBytes(cid int64, it caseItem) []byte {
	data, err := os.ReadFile(caseItemPath(cid, it.ID))
	if err != nil {
		return nil
	}
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b && it.Medium != medPtStalk {
		if gz, err := gzip.NewReader(bytes.NewReader(data)); err == nil {
			data, _ = io.ReadAll(io.LimitReader(gz, caseMaxItemBytes))
		}
	}
	return data
}

// caseReadCapture takes Stalk Summary's findings (after its gates) with their citations.
func caseReadCapture(c *caseRecord, it caseItem) ([]caseReading, *vsModel) {
	data := caseItemBytes(c.ID, it)
	if data == nil {
		return nil, nil
	}
	m, err := parsePtStalk(data)
	if err != nil {
		return nil, nil
	}
	off := it.Clock.Offset
	var out []caseReading
	add := func(id string, v vsVerdict) {
		if v.Level != vsWarn && v.Level != vsCrit {
			return
		}
		r := caseReading{ID: it.ID + ":" + id, Kind: "finding", Level: v.Level, Topic: caseTopicOf(id), Node: it.NodeID,
			Media: []string{it.Medium}, Items: []string{it.ID}, Title: caseTitleFor(id, v), Text: v.Headline, Advice: v.Action,
			Confidence: v.Confidence}
		if r.Confidence == "" {
			r.Confidence = "likely"
		}
		for _, ct := range v.Cites {
			cc := caseCite{Item: it.ID, File: ct.File, Sample: ct.Sample, What: ct.What, Excerpt: ct.Excerpt}
			if ct.T > 0 {
				cc.T = ct.T + off
				if r.At == 0 || cc.T < r.At {
					r.At = cc.T
				}
			}
			r.Cites = append(r.Cites, cc)
		}
		if r.At == 0 && m.Capture != nil {
			r.At = m.Capture.From + off
		}
		if m.Capture != nil {
			r.Until = m.Capture.To + off
		}
		if !it.Clock.Fixed {
			r.Confidence += ", clock not fixed"
		}
		out = append(out, r)
	}
	for k, v := range m.Advisors {
		add(k, v)
	}
	for _, v := range m.Verdicts {
		add("verdict-"+v.ID, v)
	}
	// What the capture itself shows about the server's life: a restart inside it, samples
	// that stop (the server went away).
	if m.Capture != nil {
		for _, rs := range m.Capture.Restarts {
			out = append(out, caseReading{ID: it.ID + ":restart", Kind: "finding", Level: vsCrit, Topic: "restart", Node: it.NodeID,
				Media: []string{it.Medium}, Items: []string{it.ID}, Title: "Server restarted inside the capture", Text: rs.Note,
				At: rs.To + off, Confidence: "measured", Cites: []caseCite{{Item: it.ID, File: "mysqladmin", T: rs.To + off, What: "Uptime fell"}}})
		}
		if m.Capture.StatusEnded > 0 {
			out = append(out, caseReading{ID: it.ID + ":status-ended", Kind: "finding", Level: vsCrit, Topic: "restart", Node: it.NodeID,
				Media: []string{it.Medium}, Items: []string{it.ID}, Title: "The server stopped answering during the capture",
				Text: "status samples stop before the capture was due to end", At: m.Capture.StatusEnded + off, Confidence: "measured",
				Cites: []caseCite{{Item: it.ID, File: "mysqladmin", T: m.Capture.StatusEnded + off, What: "the last status sample"}}})
		}
	}
	return out, m
}

var caseAdvisorTitles = map[string]string{
	"replicationLag": "Replication", "threads": "Connections and running threads", "metadataLocks": "Metadata-lock queue",
	"errorLog": "Error log during the capture", "diskSpace": "Disk space", "bufferPoolReads": "Buffer pool misses",
	"checkpointAge": "Redo headroom", "cpu": "CPU", "disk": "Disk latency", "rowLockWaits": "Row-lock waits",
	"historyList": "Purge (history list)", "galera": "Galera flow control", "innodbTrx": "Long transactions",
	"tmpDiskTables": "Temporary tables on disk", "slowQueries": "Slow queries", "abortedConns": "Aborted connections",
	"tableCache": "Table cache", "handlerReadRndNext": "Table scans", "swap": "Swap", "memory": "Memory",
	"bufferPoolPressure": "Buffer pool pressure", "purgeLag": "Purge lag", "applyScan": "Replica applying by scan",
	"flushing": "InnoDB flushing", "semiSync": "Semi-synchronous replication", "threadPool": "Thread pool", "queryCache": "Query cache", "myRocks": "MyRocks", "groupReplication": "Group Replication",
	"galeraConflicts": "Galera conflicts", "writeStall": "Writes stopped", "ioPending": "InnoDB I/O in flight",
}

func caseTitleFor(id string, v vsVerdict) string {
	if v.Title != "" {
		return v.Title
	}
	if t := caseAdvisorTitles[id]; t != "" {
		return t
	}
	return id
}

// caseReadLogs reads every log in the case together, the way Log Summary reads a bundle, and
// takes its findings with the records they rest on.
func caseReadLogs(c *caseRecord, items []caseItem) []caseReading {
	nodeName := map[string]string{}
	for _, n := range c.Nodes {
		nodeName[n.ID] = n.Name
	}
	var inputs []lsInput
	var srcItem []caseItem
	for _, it := range items {
		data := caseItemBytes(c.ID, it)
		if data == nil {
			continue
		}
		in := lsInput{Name: it.Name, Origin: "case", Data: data, Node: nodeName[it.NodeID]}
		if it.Clock.Manual {
			in.Offset = float64(it.Clock.Offset)
		}
		inputs = append(inputs, in)
		srcItem = append(srcItem, it)
		if len(inputs) >= lsMaxUploadFiles {
			break
		}
	}
	if len(inputs) == 0 {
		return nil
	}
	b := lsBuild(inputs)
	evByNo := map[int]lsEvent{}
	for _, e := range b.Events {
		evByNo[e.No] = e
	}
	var out []caseReading
	for _, f := range b.Finding {
		lvl := caseLevel(f.Sev)
		topic := caseTopicOf(f.ID)
		if topic == "meta" || (lvl != vsWarn && lvl != vsCrit) {
			continue
		}
		r := caseReading{ID: "log:" + f.ID + fmt.Sprintf(":%d", int64(f.At)), Kind: "finding", Level: lvl, Topic: topic,
			Title: f.Title, Text: f.Detail, Advice: f.Advice, At: int64(f.At), Until: int64(f.Until), Confidence: f.Confidence}
		seenItem := map[string]bool{}
		for _, si := range f.Sources {
			if si < 0 || si >= len(srcItem) {
				continue
			}
			it := srcItem[si]
			if !seenItem[it.ID] {
				seenItem[it.ID] = true
				r.Items = append(r.Items, it.ID)
				r.Media = caseAddKey(r.Media, it.Medium)
				if it.NodeID != "" {
					r.Nodes = caseAddKey(r.Nodes, it.NodeID)
				}
			}
		}
		for i, no := range f.Events {
			if i >= 6 {
				break
			}
			e, ok := evByNo[no]
			if !ok || e.Src < 0 || e.Src >= len(srcItem) {
				continue
			}
			it := srcItem[e.Src]
			if !seenItem[it.ID] {
				seenItem[it.ID] = true
				r.Items = append(r.Items, it.ID)
				r.Media = caseAddKey(r.Media, it.Medium)
				if it.NodeID != "" {
					r.Nodes = caseAddKey(r.Nodes, it.NodeID)
				}
			}
			r.Cites = append(r.Cites, caseCite{Item: it.ID, File: it.Name, T: int64(e.TS), Line: e.Line, What: e.Label, Excerpt: dexInCite(e)})
		}
		if len(r.Nodes) == 1 {
			r.Node = r.Nodes[0]
		}
		out = append(out, r)
	}
	return out
}

// ---- joining across media ----

const (
	caseJoinSameSecs    = 30  // corroboration: the same topic on the same node, this close
	caseJoinExplainSecs = 120 // a cause in one medium up to this long before its effect
)

var caseCauseTopics = map[string]bool{"unreachable": true, "restart": true, "membership": true, "space": true, "action": true}
var caseEffectTopics = map[string]bool{"stall": true, "throughput": true, "waiting": true, "replica": true, "refused": true}

// caseJoin corroborates, explains and contradicts across media. A joined reading replaces
// nothing: the readers' own readings stay, and the joined one points at them.
func caseJoin(c *caseRecord, out *caseReadingOut) {
	frameOf := map[string]string{}
	for _, n := range c.Nodes {
		frameOf[n.ID] = n.FrameID
	}
	rs := out.Readings
	var joined []caseReading
	used := map[string]bool{}
	for i := range rs {
		for j := i + 1; j < len(rs); j++ {
			a, b := &rs[i], &rs[j]
			// An event read from one capture's counters (an ALTER, a large write-set, a
			// member leaving Synced) is a cause for a finding in another capture of the same
			// frame: "writes stopped on spx-2; ALTER TABLE ran on spx-1 in the same second".
			if ev, fd := a, b; (a.Kind == "event") != (b.Kind == "event") && a.At != 0 && b.At != 0 {
				if b.Kind == "event" {
					ev, fd = b, a
				}
				d := fd.At - ev.At
				if fd.Kind == "finding" && caseEffectTopics[fd.Topic] && fd.ExplainedBy == "" && caseShares(ev.Items, fd.Items) == "" &&
					ev.Node != "" && fd.Node != "" && frameOf[ev.Node] != "" && frameOf[ev.Node] == frameOf[fd.Node] && d >= -3 && d <= 15 {
					fd.ExplainedBy = ev.ID
				}
			}
			if caseShares(a.Media, b.Media) != "" || a.At == 0 || b.At == 0 {
				continue
			}
			// Corroborates: one thing, two media.
			if a.Topic == b.Topic && caseShares(a.Nodes, b.Nodes) != "" && absI64(a.At-b.At) <= caseJoinSameSecs && !used[a.ID+b.ID] {
				used[a.ID+b.ID] = true
				lvl := a.Level
				if b.Level == vsCrit {
					lvl = vsCrit
				}
				at := a.At
				if b.At < at {
					at = b.At
				}
				joined = append(joined, caseReading{ID: "join:" + a.ID + "+" + b.ID, Kind: "joined", Relation: "corroborates", Level: lvl,
					Topic: a.Topic, Node: a.Node, Nodes: caseUnion(a.Nodes, b.Nodes), Media: caseUnion(a.Media, b.Media),
					Items: caseUnion(a.Items, b.Items), Title: a.Title, Text: a.Text + " — and " + b.Text,
					At: at, Confidence: "strong (two media agree)", Cites: append(append([]caseCite{}, a.Cites...), b.Cites...),
					Joined: []string{a.ID, b.ID}})
			}
			// Explains: a cause in one medium shortly before an effect in another, on the same
			// node or in the same frame.
			cause, effect := a, b
			if caseEffectTopics[a.Topic] && caseCauseTopics[b.Topic] {
				cause, effect = b, a
			}
			if caseCauseTopics[cause.Topic] && caseEffectTopics[effect.Topic] && effect.ExplainedBy == "" {
				d := effect.At - cause.At
				sameFrame := false
				for _, x := range cause.Nodes {
					for _, y := range effect.Nodes {
						if x == y || (frameOf[x] != "" && frameOf[x] == frameOf[y]) {
							sameFrame = true
						}
					}
				}
				if sameFrame && d >= -caseJoinSameSecs && d <= caseJoinExplainSecs {
					effect.ExplainedBy = cause.ID
				}
			}
			// Contradicts: a capture that sampled continuously while the same node's log says
			// the server restarted inside it.
		}
	}
	// Contradictions: restart in a log inside a capture window whose Uptime never fell.
	for _, r := range rs {
		if r.Topic != "restart" || r.Media[0] == medPtStalk || r.At == 0 {
			continue
		}
		for _, it := range c.Items {
			if it.Medium != medPtStalk || it.Excluded || caseShares([]string{it.NodeID}, r.Nodes) == "" || !it.Clock.Fixed {
				continue
			}
			if r.At > it.Window.From+2 && r.At < it.Window.To-2 {
				restarted := false
				for _, x := range rs {
					if caseShares(x.Items, []string{it.ID}) != "" && x.Topic == "restart" {
						restarted = true
					}
				}
				if !restarted {
					joined = append(joined, caseReading{ID: "conflict:" + r.ID + "+" + it.ID, Kind: "joined", Relation: "contradicts", Level: vsWarn,
						Topic: "restart", Nodes: r.Nodes, Media: caseUnion(r.Media, []string{it.Medium}), Items: caseUnion(r.Items, []string{it.ID}),
						Title: "The log and the capture disagree about a restart",
						Text: fmt.Sprintf("the log records a start at %s, inside %s, whose Uptime never fell. The clocks are the first suspect: check the capture's offset (%s).",
							time.Unix(r.At, 0).UTC().Format("15:04:05"), it.Name, it.Clock.How),
						At: r.At, Cites: r.Cites, Joined: []string{r.ID}})
				}
			}
		}
	}
	out.Readings = append(out.Readings, joined...)
}

func caseUnion(a, b []string) []string {
	out := append([]string{}, a...)
	for _, x := range b {
		out = caseAddKey(out, x)
	}
	return out
}

// caseIncidents groups readings that are close in time on nodes of one frame (or the same
// node) into incidents, worst first within each.
func caseIncidents(c *caseRecord, out *caseReadingOut) {
	frameOf := map[string]string{}
	for _, n := range c.Nodes {
		frameOf[n.ID] = n.FrameID
	}
	idx := make([]int, 0, len(out.Readings))
	for i, r := range out.Readings {
		if r.At > 0 && r.Kind == "finding" {
			idx = append(idx, i)
		}
	}
	sort.Slice(idx, func(a, b int) bool { return out.Readings[idx[a]].At < out.Readings[idx[b]].At })
	var incs []caseIncident
	for _, i := range idx {
		r := &out.Readings[i]
		var frames []string
		for _, n := range r.Nodes {
			frames = caseAddKey(frames, frameOf[n])
		}
		placed := false
		for k := range incs {
			in := &incs[k]
			if r.At-in.To > caseJoinExplainSecs {
				continue
			}
			share := false
			for _, n := range in.Nodes {
				if caseShares([]string{frameOf[n]}, frames) != "" || caseShares([]string{n}, r.Nodes) != "" {
					share = true
				}
			}
			if share || (len(r.Nodes) == 0 && len(in.Nodes) == 0) {
				in.Readings = append(in.Readings, r.ID)
				in.Nodes = caseUnion(in.Nodes, r.Nodes)
				in.Media = caseUnion(in.Media, r.Media)
				end := r.At
				if r.Until > end {
					end = r.Until
				}
				if end > in.To {
					in.To = end
				}
				if r.Level == vsCrit && in.Level != vsCrit {
					in.Level, in.Title = vsCrit, r.Title
				}
				r.Incident = in.N
				placed = true
				break
			}
		}
		if !placed {
			end := r.At
			if r.Until > end {
				end = r.Until
			}
			incs = append(incs, caseIncident{N: len(incs) + 1, From: r.At, To: end, Level: r.Level, Title: r.Title,
				Nodes: append([]string{}, r.Nodes...), Readings: []string{r.ID}, Media: append([]string{}, r.Media...)})
			r.Incident = len(incs)
		}
	}
	// An event belongs to the incident of the finding it explains; a reading made from two
	// captures to the incident it falls in.
	for i := range out.Readings {
		r := &out.Readings[i]
		if r.Incident != 0 {
			continue
		}
		switch {
		case r.Kind == "event":
			for _, x := range out.Readings {
				if x.ExplainedBy == r.ID && x.Incident > 0 && r.Incident == 0 {
					r.Incident = x.Incident
					incs[x.Incident-1].Readings = append(incs[x.Incident-1].Readings, r.ID)
				}
			}
		case r.Kind == "joined" && len(r.Joined) == 0 && r.At > 0:
			for _, in := range incs {
				if r.At >= in.From-caseJoinSameSecs && r.At <= in.To+caseJoinSameSecs && caseShares(in.Nodes, r.Nodes) != "" {
					r.Incident = in.N
					break
				}
			}
		}
	}
	for i := range out.Readings {
		r := &out.Readings[i]
		if r.Kind == "joined" && r.Incident == 0 {
			for _, j := range r.Joined {
				for _, x := range out.Readings {
					if x.ID == j && x.Incident > 0 {
						r.Incident = x.Incident
					}
				}
			}
		}
	}
	out.Incidents = incs
}

// ---- questions and gaps ----

var caseQuestionCatalogue = []struct {
	id, text, media string
	answeredBy      func(c *caseRecord, nodesWith map[string]map[string]bool) (status, why string)
}{
	{"restart", "Did a server stop or restart, and how?", "error logs; journal; Uptime in a capture",
		func(c *caseRecord, w map[string]map[string]bool) (string, string) {
			return caseCoverQ(c, w, "log", "a log")
		}},
	{"unreachable", "Was a member unreachable, and from whose side?", "logs of at least two members",
		func(c *caseRecord, w map[string]map[string]bool) (string, string) {
			return caseClusterQ(c, w, "log", "members' logs")
		}},
	{"stall", "Was the cluster stalled as a whole?", "captures of two or more members in the same seconds",
		func(c *caseRecord, w map[string]map[string]bool) (string, string) {
			if caseOverlappingCaptures(c) >= 2 {
				return "answered", "captures of two or more members overlap in time"
			}
			if caseCount(w, "capture") > 0 {
				return "partly", "captures exist, but not of two members in the same seconds"
			}
			return "blind", "no capture"
		}},
	{"waiting", "What were threads waiting for?", "a capture; a pasted processlist; a core dump",
		func(c *caseRecord, w map[string]map[string]bool) (string, string) {
			return caseAnyQ(w, "capture", "a capture")
		}},
	{"throughput", "What limited throughput?", "a capture; FTDC",
		func(c *caseRecord, w map[string]map[string]bool) (string, string) {
			return caseAnyQ(w, "capture", "a capture")
		}},
	{"refused", "Were clients refused or dropped?", "pooler logs; server logs; capture counters",
		func(c *caseRecord, w map[string]map[string]bool) (string, string) {
			if caseCount(w, "pooler") > 0 {
				return "answered", "a pooler's log is here"
			}
			if caseCount(w, "capture")+caseCount(w, "log") > 0 {
				return "partly", "the servers' side only; clients refused at a pooler never reach a server's log"
			}
			return "blind", "nothing that counts connections"
		}},
	{"replica", "Was a replica behind or stopped, and why?", "a capture on the replica; its log",
		func(c *caseRecord, w map[string]map[string]bool) (string, string) {
			for _, f := range c.Frames {
				if f.Kind == "replication" {
					return caseCoverQ(c, w, "any", "a capture or a log")
				}
			}
			return "answered", "no replication in this investigation"
		}},
	{"space", "Did a disk fill?", "a capture (df); error logs",
		func(c *caseRecord, w map[string]map[string]bool) (string, string) {
			return caseCoverQ(c, w, "any", "a capture or a log")
		}},
	{"backup", "Was a backup running, and did it work?", "the backup tool's log",
		func(c *caseRecord, w map[string]map[string]bool) (string, string) {
			if caseCount(w, "tool") > 0 {
				return "answered", "a backup tool's log is here"
			}
			return "blind", "no backup tool log; a server log shows only what the server saw"
		}},
}

// caseMediaByNode: node id → media families ("capture", "log", "pooler", "tool").
func caseMediaByNode(c *caseRecord) map[string]map[string]bool {
	w := map[string]map[string]bool{}
	for _, it := range c.Items {
		if it.Excluded {
			continue
		}
		fam := ""
		switch it.Medium {
		case medPtStalk, medFTDC:
			fam = "capture"
		case medMySQLLog, medPGLog, medMongoLog, medValkeyLog:
			fam = "log"
		case medPoolerLog:
			fam = "pooler"
		case medToolLog:
			fam = "tool"
		default:
			continue
		}
		if w[it.NodeID] == nil {
			w[it.NodeID] = map[string]bool{}
		}
		w[it.NodeID][fam] = true
	}
	return w
}

func caseCount(w map[string]map[string]bool, fam string) int {
	n := 0
	for _, m := range w {
		if m[fam] {
			n++
		}
	}
	return n
}

func caseAnyQ(w map[string]map[string]bool, fam, what string) (string, string) {
	if caseCount(w, fam) > 0 {
		return "answered", fmt.Sprintf("%s from %d node(s)", what, caseCount(w, fam))
	}
	return "blind", "no " + what
}

func caseCoverQ(c *caseRecord, w map[string]map[string]bool, fam, what string) (string, string) {
	has, all := 0, 0
	var missing []string
	for _, n := range c.Nodes {
		all++
		m := w[n.ID]
		if m != nil && (m[fam] || (fam == "any" && (m["log"] || m["capture"]))) {
			has++
		} else {
			missing = append(missing, n.Name)
		}
	}
	switch {
	case all > 0 && has == all:
		return "answered", fmt.Sprintf("%s from every node", what)
	case has > 0:
		return "partly", fmt.Sprintf("%s from %d of %d nodes; none from %s", what, has, all, strings.Join(missing, ", "))
	}
	return "blind", "no " + what
}

func caseClusterQ(c *caseRecord, w map[string]map[string]bool, fam, what string) (string, string) {
	best, bestAll := 0, 0
	for _, f := range c.Frames {
		if f.Kind == "standalone" {
			continue
		}
		has, all := 0, 0
		for _, n := range c.Nodes {
			if n.FrameID != f.ID {
				continue
			}
			all++
			if w[n.ID][fam] {
				has++
			}
		}
		if has > best {
			best, bestAll = has, all
		}
	}
	switch {
	case bestAll == 0:
		return "answered", "no cluster in this investigation"
	case best >= 2 && best == bestAll:
		return "answered", fmt.Sprintf("%s from all %d members", what, best)
	case best >= 2:
		return "partly", fmt.Sprintf("%s from %d of %d members", what, best, bestAll)
	case best == 1:
		return "partly", "one member's log: it says what that member saw, not who lost whom"
	}
	return "blind", "no " + what
}

func caseOverlappingCaptures(c *caseRecord) int {
	best := 0
	for _, a := range c.Items {
		if a.Medium != medPtStalk || a.Excluded || !a.Clock.Fixed {
			continue
		}
		nodes := map[string]bool{a.NodeID: true}
		for _, b := range c.Items {
			if b.Medium == medPtStalk && !b.Excluded && b.Clock.Fixed && b.NodeID != a.NodeID &&
				b.Window.From <= a.Window.To && b.Window.To >= a.Window.From {
				nodes[b.NodeID] = true
			}
		}
		if len(nodes) > best {
			best = len(nodes)
		}
	}
	return best
}

func caseQuestions(c *caseRecord, out *caseReadingOut) []caseQuestion {
	w := caseMediaByNode(c)
	var qs []caseQuestion
	for _, q := range caseQuestionCatalogue {
		st, why := q.answeredBy(c, w)
		cq := caseQuestion{ID: q.id, Text: q.text, Media: q.media, Status: st, Why: why}
		for _, r := range out.Readings {
			if r.Topic == q.id && r.Kind == "finding" {
				cq.By = append(cq.By, r.ID)
			}
		}
		switch {
		case len(cq.By) > 0:
			cq.Answer = "yes"
			if cq.Status == "blind" {
				cq.Status = "partly"
			}
		case cq.Status == "answered":
			cq.Answer = "no"
		}
		qs = append(qs, cq)
	}
	return qs
}

// caseGaps: what is missing, ranked by how much it would settle, with how to collect it.
func caseGaps(c *caseRecord, out *caseReadingOut) []caseGap {
	w := caseMediaByNode(c)
	var gaps []caseGap
	// Nodes in an incident's frame.
	inIncident := map[string]bool{}
	frameOf := map[string]string{}
	for _, n := range c.Nodes {
		frameOf[n.ID] = n.FrameID
	}
	for _, in := range out.Incidents {
		for _, n := range in.Nodes {
			inIncident[frameOf[n]] = true
		}
	}
	for _, n := range c.Nodes {
		m := w[n.ID]
		weight := 1
		if inIncident[n.FrameID] {
			weight = 3
		}
		switch {
		case m == nil:
			gaps = append(gaps, caseGap{Node: n.ID, Kind: "node", Weight: weight + 2,
				Text:    fmt.Sprintf("Nothing from %s. %s", n.Name, n.Why),
				Collect: "its error log (SELECT @@log_error), and a pt-stalk capture covering the incident: pt-stalk --no-stalk --run-time=60 --iterations=1"})
		case !m["log"]:
			gaps = append(gaps, caseGap{Node: n.ID, Kind: "medium", Weight: weight + 1,
				Text:    fmt.Sprintf("No error log from %s: starts, stops, membership and replication errors are only there.", n.Name),
				Collect: "the error log, from before the first capture to after the last: SELECT @@log_error"})
		case !m["capture"] && inIncident[n.FrameID]:
			gaps = append(gaps, caseGap{Node: n.ID, Kind: "medium", Weight: weight,
				Text:    fmt.Sprintf("No capture from %s: what its threads waited on and its counters are not here.", n.Name),
				Collect: "pt-stalk --no-stalk --run-time=60 --iterations=1 during the next occurrence, or armed: --function=status --variable=Threads_running --threshold=N"})
		}
	}
	// Incidents not covered by any capture.
	for _, in := range out.Incidents {
		covered := false
		for _, it := range c.Items {
			if it.Medium == medPtStalk && !it.Excluded && it.Window.From <= in.To && it.Window.To >= in.From {
				covered = true
			}
		}
		if !covered {
			gaps = append(gaps, caseGap{Kind: "window", Weight: 3,
				Text:    fmt.Sprintf("Incident %d (%s, %s) has no capture in its seconds: what the servers were doing then is not measured.", in.N, in.Title, time.Unix(in.From, 0).UTC().Format("2006-01-02 15:04:05")),
				Collect: "a pt-stalk armed on the symptom, so the next occurrence is captured as it happens"})
		}
	}
	for _, it := range c.Items {
		if it.Facts.OwnFrom > 0 && !it.Clock.Fixed && !it.Excluded {
			gaps = append(gaps, caseGap{Node: it.NodeID, Kind: "clock", Weight: 2,
				Text:    fmt.Sprintf("%s's clock is not fixed, so it joins nothing.", it.Name),
				Collect: "the same node's error log (a server start anchors them), its system_time_zone, or an offset set by hand"})
		}
	}
	gaps = append(gaps, caseStatusGaps(c, out.caps)...)
	sort.SliceStable(gaps, func(i, j int) bool { return gaps[i].Weight > gaps[j].Weight })
	return gaps
}

// ---- HTTP: the reading and the report (phase 7) ----

func (a *App) handleCaseReading(w http.ResponseWriter, r *http.Request) {
	_, c, ok := a.caseLoad(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, caseRead(&c))
}

// handleCaseReport writes the case as Markdown (format=md, the default) or self-contained
// HTML (format=html), redacted unless redact=0.
func (a *App) handleCaseReport(w http.ResponseWriter, r *http.Request) {
	_, c, ok := a.caseLoad(w, r)
	if !ok {
		return
	}
	out := caseRead(&c)
	md := caseReportMarkdown(&c, out)
	if r.URL.Query().Get("redact") != "0" {
		md = caseRedact(&c, md)
	}
	name := caseSlug(c.Title)
	if name == "" {
		name = "case"
	}
	if r.URL.Query().Get("format") == "html" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name+".html"))
		_, _ = io.WriteString(w, caseMarkdownHTML(c.Title, md))
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name+".md"))
	_, _ = io.WriteString(w, md)
}

func caseReportMarkdown(c *caseRecord, out *caseReadingOut) string {
	var b strings.Builder
	nodeName := map[string]string{}
	for _, n := range c.Nodes {
		nodeName[n.ID] = n.Name
	}
	itemName := map[string]string{}
	for _, it := range c.Items {
		itemName[it.ID] = it.Name
	}
	names := func(ids []string) string {
		var xs []string
		for _, id := range ids {
			if n := nodeName[id]; n != "" {
				xs = append(xs, n)
			}
		}
		return strings.Join(xs, ", ")
	}
	ts := func(t int64) string {
		if t == 0 {
			return "—"
		}
		return time.Unix(t, 0).UTC().Format("2006-01-02 15:04:05")
	}
	fmt.Fprintf(&b, "# %s\n\n", c.Title)
	fmt.Fprintf(&b, "Investigation report · read %s UTC · rules %s · %d items, %d nodes\n\n", out.ReadAt[:19], out.Rules, len(c.Items), len(c.Nodes))

	b.WriteString("## 1. Summary\n\n")
	crit, warn := 0, 0
	for _, in := range out.Incidents {
		if in.Level == vsCrit {
			crit++
		} else {
			warn++
		}
	}
	if len(out.Incidents) == 0 {
		b.WriteString("Nothing in the evidence rises to a warning.\n\n")
	} else {
		fmt.Fprintf(&b, "%d incident(s) in the evidence, %d critical.", len(out.Incidents), crit)
		for i, in := range out.Incidents {
			if i >= 4 {
				break
			}
			where := ""
			if n := names(in.Nodes); n != "" {
				where = " on " + n
			}
			fmt.Fprintf(&b, " %s%s from %s.", in.Title, where, ts(in.From))
		}
		b.WriteString("\n\n")
	}
	blind := 0
	for _, q := range out.Questions {
		if q.Status == "blind" {
			blind++
		}
	}
	if blind > 0 {
		fmt.Fprintf(&b, "%d of %d questions cannot be answered from this evidence (section 5).\n\n", blind, len(out.Questions))
	}

	b.WriteString("## 2. What the evidence covers\n\n| Item | Medium | Node | Covers (UTC) | Clock |\n|---|---|---|---|---|\n")
	for _, it := range c.Items {
		if it.Excluded {
			continue
		}
		clock := "not fixed"
		if it.Clock.Fixed {
			clock = fmt.Sprintf("%+d s, %s", it.Clock.Offset, it.Clock.How)
		}
		node := nodeName[it.NodeID]
		if node == "" {
			node = "(not placed)"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s – %s | %s |\n", it.Name, caseMediumInfo[it.Medium].Label, node, ts(it.Window.From), ts(it.Window.To), clock)
	}
	b.WriteString("\n")

	b.WriteString("## 3. What happened\n\n")
	if len(out.Incidents) == 0 {
		b.WriteString("No incidents.\n\n")
	}
	byID := map[string]caseReading{}
	for _, rd := range out.Readings {
		byID[rd.ID] = rd
	}
	for _, in := range out.Incidents {
		fmt.Fprintf(&b, "### Incident %d — %s (%s)\n\n%s to %s UTC · %s · from %s\n\n", in.N, in.Title, in.Level, ts(in.From), ts(in.To), names(in.Nodes), strings.Join(in.Media, ", "))
		for _, id := range in.Readings {
			rd := byID[id]
			fmt.Fprintf(&b, "- **%s** (%s, %s) %s — %s.", ts(rd.At), names(rd.Nodes), strings.Join(rd.Media, " + "), rd.Title, rd.Text)
			if rd.ExplainedBy != "" {
				if x, ok := byID[rd.ExplainedBy]; ok {
					fmt.Fprintf(&b, " Explained by: %s at %s (%s).", x.Title, ts(x.At), strings.Join(x.Media, ", "))
				}
			}
			b.WriteString("\n")
			for k, ct := range rd.Cites {
				if k >= 2 {
					break
				}
				where := itemName[ct.Item]
				if ct.File != "" && ct.File != where {
					where += " › " + ct.File
				}
				if ct.Line > 0 {
					where += fmt.Sprintf(" line %d", ct.Line)
				}
				if ct.Sample > 0 {
					where += fmt.Sprintf(" sample %d", ct.Sample)
				}
				fmt.Fprintf(&b, "  - Source: %s", where)
				if ct.Excerpt != "" {
					fmt.Fprintf(&b, "\n\n    ```\n    %s\n    ```", strings.ReplaceAll(truncate(ct.Excerpt, 600), "\n", "\n    "))
				}
				b.WriteString("\n")
			}
		}
		b.WriteString("\n")
	}
	var joins []caseReading
	for _, rd := range out.Readings {
		if rd.Kind == "joined" {
			joins = append(joins, rd)
		}
	}
	if len(joins) > 0 {
		b.WriteString("### Across media\n\n")
		for _, j := range joins {
			fmt.Fprintf(&b, "- %s (%s): %s — %s\n", j.Relation, strings.Join(j.Media, " + "), j.Title, j.Text)
		}
		b.WriteString("\n")
	}

	b.WriteString("## 4. What was not wrong\n\n")
	n := 0
	for _, q := range out.Questions {
		if q.Answer == "no" {
			fmt.Fprintf(&b, "- %s No — %s.\n", q.Text, q.Why)
			n++
		}
	}
	if n == 0 {
		b.WriteString("Nothing could be ruled out with the evidence at hand.\n")
	}
	b.WriteString("\n## 5. What is not covered\n\n")
	for _, q := range out.Questions {
		if q.Status != "answered" {
			fmt.Fprintf(&b, "- %s **%s** — %s. Answered by: %s.\n", q.Text, q.Status, q.Why, q.Media)
		}
	}
	for _, s := range out.NotRead {
		fmt.Fprintf(&b, "- %s\n", s)
	}
	b.WriteString("\n## 6. What the uncovered part most likely shows\n\nPredictions are not made yet: each needs a rule proven on lab cases with evidence held back (case-analysis spec, section 9).\n\n")
	b.WriteString("## 7. What to collect next\n\n")
	for i, g := range out.Gaps {
		if i >= 10 {
			break
		}
		fmt.Fprintf(&b, "%d. %s", i+1, g.Text)
		if g.Collect != "" {
			fmt.Fprintf(&b, " Collect: %s.", g.Collect)
		}
		b.WriteString("\n")
	}
	if len(out.Gaps) == 0 {
		b.WriteString("Nothing obvious is missing.\n")
	}
	b.WriteString("\n## 8. What to do\n\n")
	seen := map[string]bool{}
	for _, rd := range out.Readings {
		if rd.Advice == "" || rd.Kind != "finding" || (rd.Level != vsCrit && rd.Level != vsWarn) {
			continue
		}
		k := rd.Topic + "|" + rd.Advice
		if seen[k] {
			continue
		}
		seen[k] = true
		fmt.Fprintf(&b, "- %s (%s): %s\n", rd.Title, names(rd.Nodes), rd.Advice)
	}
	b.WriteString("\n## 9. Appendix: items\n\n| Item | SHA-256 | Clock | Tags | Added |\n|---|---|---|---|---|\n")
	for _, it := range c.Items {
		sum := it.SHA256
		if len(sum) > 16 {
			sum = sum[:16]
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s by %s |\n", it.Name, sum, it.Clock.How, strings.Join(it.Tags, ", "), it.AddedAt, it.AddedBy)
	}
	return b.String()
}

var (
	caseIPv4Re   = regexp.MustCompile(`\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b`)
	caseUUIDRe   = regexp.MustCompile(`\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	caseQuotedRe = regexp.MustCompile(`'[^'\n]{1,200}'`)
	caseUserAtRe = regexp.MustCompile(`\b([A-Za-z0-9_.-]+)@([A-Za-z0-9_.-]+)`)
)

// caseRedact replaces host and node names, addresses, UUIDs and quoted literals with tokens,
// one mapping for the whole report so a host is the same token everywhere.
func caseRedact(c *caseRecord, s string) string {
	// File names first: they carry host names in every spelling ("pxc01.err").
	files := map[string]bool{}
	var fnames []string
	for _, it := range c.Items {
		for _, n := range []string{it.Name, it.From} {
			if n != "" && !files[n] {
				files[n] = true
				fnames = append(fnames, n)
			}
		}
	}
	sort.SliceStable(fnames, func(i, j int) bool { return len(fnames[i]) > len(fnames[j]) })
	for i, n := range fnames {
		s = strings.ReplaceAll(s, n, fmt.Sprintf("file-%d", i+1))
	}
	var names []string
	for _, n := range c.Nodes {
		names = append(names, n.Name)
		names = append(names, n.Aliases...)
		for _, k := range n.Keys {
			if strings.HasPrefix(k, "host:") {
				names = append(names, strings.TrimPrefix(k, "host:"))
			}
		}
	}
	sort.SliceStable(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	tok := map[string]string{}
	next := 0
	for _, n := range names {
		if len(n) < 3 {
			continue
		}
		key := caseNorm(n)
		t, ok := tok[key]
		if !ok {
			t = fmt.Sprintf("node-%c", 'A'+rune(next%26))
			next++
			tok[key] = t
		}
		s = regexp.MustCompile(`(?i)\b`+regexp.QuoteMeta(n)+`(\.[a-z0-9.-]+)?\b`).ReplaceAllString(s, t)
	}
	ipTok, uTok := map[string]string{}, map[string]string{}
	s = caseIPv4Re.ReplaceAllStringFunc(s, func(x string) string {
		if t, ok := ipTok[x]; ok {
			return t
		}
		t := fmt.Sprintf("ip-%d", len(ipTok)+1)
		ipTok[x] = t
		return t
	})
	s = caseUUIDRe.ReplaceAllStringFunc(s, func(x string) string {
		if t, ok := uTok[x]; ok {
			return t
		}
		t := fmt.Sprintf("uuid-%d", len(uTok)+1)
		uTok[x] = t
		return t
	})
	s = caseUserAtRe.ReplaceAllString(s, "user@$2")
	s = caseQuotedRe.ReplaceAllString(s, "'?'")
	return s
}

// caseMarkdownHTML wraps the Markdown in a self-contained page: headings, lists, tables and
// code blocks converted, everything else escaped.
func caseMarkdownHTML(title, md string) string {
	var b strings.Builder
	b.WriteString("<!DOCTYPE html><html><head><meta charset=\"utf-8\"><title>" + html.EscapeString(title) + "</title><style>" +
		"body{font:14px/1.5 system-ui,sans-serif;max-width:960px;margin:2rem auto;padding:0 1rem;color:#222}" +
		"table{border-collapse:collapse;font-size:12px}td,th{border:1px solid #ccc;padding:3px 6px;text-align:left}" +
		"pre{background:#f5f5f5;padding:8px;overflow:auto;font-size:11px}h1,h2,h3{line-height:1.2}" +
		"</style></head><body>\n")
	lines := strings.Split(md, "\n")
	inCode, inTable, inList := false, false, false
	closeBlocks := func() {
		if inTable {
			b.WriteString("</table>\n")
			inTable = false
		}
		if inList {
			b.WriteString("</ul>\n")
			inList = false
		}
	}
	inline := func(s string) string {
		s = html.EscapeString(s)
		s = regexp.MustCompile(`\*\*([^*]+)\*\*`).ReplaceAllString(s, "<b>$1</b>")
		s = regexp.MustCompile("`([^`]+)`").ReplaceAllString(s, "<code>$1</code>")
		return s
	}
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") {
			if inCode {
				b.WriteString("</pre>\n")
			} else {
				b.WriteString("<pre>")
			}
			inCode = !inCode
			continue
		}
		if inCode {
			b.WriteString(html.EscapeString(t) + "\n")
			continue
		}
		switch {
		case strings.HasPrefix(t, "|"):
			if strings.HasPrefix(t, "|---") {
				continue
			}
			if !inTable {
				closeBlocks()
				b.WriteString("<table>\n")
				inTable = true
			}
			cells := strings.Split(strings.Trim(t, "|"), "|")
			b.WriteString("<tr>")
			for _, cl := range cells {
				b.WriteString("<td>" + inline(strings.TrimSpace(cl)) + "</td>")
			}
			b.WriteString("</tr>\n")
		case strings.HasPrefix(t, "- "):
			if !inList {
				closeBlocks()
				b.WriteString("<ul>\n")
				inList = true
			}
			b.WriteString("<li>" + inline(t[2:]) + "</li>\n")
		case strings.HasPrefix(t, "### "):
			closeBlocks()
			b.WriteString("<h3>" + inline(t[4:]) + "</h3>\n")
		case strings.HasPrefix(t, "## "):
			closeBlocks()
			b.WriteString("<h2>" + inline(t[3:]) + "</h2>\n")
		case strings.HasPrefix(t, "# "):
			closeBlocks()
			b.WriteString("<h1>" + inline(t[2:]) + "</h1>\n")
		case t == "":
			closeBlocks()
		default:
			if !inList {
				closeBlocks()
			}
			b.WriteString("<p>" + inline(t) + "</p>\n")
		}
	}
	closeBlocks()
	b.WriteString("</body></html>\n")
	return b.String()
}
