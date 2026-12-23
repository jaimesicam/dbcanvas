package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"dbcanvas/internal/clustercadet"
)

// k8slabs.go: what a Cluster Cadet lab or a Pager Panic ticket expects to happen on its cluster
// ("drain node-2"), and whether the board saw it. The labs' own checks decide a pass; this only
// says what was seen.

type k8sExpected struct {
	App    string `json:"app"` // Cluster Cadet | Pager Panic
	Lab    string `json:"lab"` // its title
	Expect string `json:"expect"`
	Text   string `json:"text"` // in words
	Seen   bool   `json:"seen"`
	Since  int64  `json:"since,omitempty"` // when it was seen to start (ms)
}

var k8sExpectWords = map[string]string{
	k8sOpDrain: "%s is drained", k8sOpUpdate: "%s is updated pod by pod", k8sOpScale: "%s gets more or fewer pods",
	k8sOpBackup: "the backup %s runs", k8sOpRestore: "the restore %s runs", k8sOpFailover: "the writer of %s moves",
	k8sOpLoop: "%s keeps restarting", k8sOpResize: "the volumes of %s grow", k8sOpCert: "the certificate %s is renewed",
}

// k8sExpectSeen looks for what a lab expects, not counting what happened before it was set up.
func k8sExpectSeen(m *k8sMoment, expect string, from int64) (bool, int64) {
	kind, name, _ := strings.Cut(expect, " ")
	seen, since := k8sOperationSeen(m, kind, name)
	if !seen || since < from {
		return false, 0
	}
	return true, since
}

// k8sLabSeen answers a lab's step for each operation it expects. nil when nobody has the cluster
// open in Kubernetes States: what is not watched cannot be called unseen.
func k8sLabSeen(src string, expects []string, from int64) map[string]bool {
	w := k8sWatchRunning(src)
	if w == nil || len(expects) == 0 {
		return nil
	}
	w.mu.Lock()
	m := w.moment
	w.mu.Unlock()
	if m == nil {
		return nil
	}
	out := map[string]bool{}
	for _, x := range expects {
		out[x], _ = k8sExpectSeen(m, x, from)
	}
	return out
}

func (a *App) k8sExpectedOn(stackID int64, frameID string, m *k8sMoment) []k8sExpected {
	out := []k8sExpected{}
	st, err := a.store.GetStack(stackID)
	if err != nil {
		return out
	}
	add := func(app, lab, expect string, from int64) {
		kind, name, _ := strings.Cut(expect, " ")
		words := k8sExpectWords[kind]
		if words == "" {
			return
		}
		x := k8sExpected{App: app, Lab: lab, Expect: expect, Text: k8sUpper(strings.Join(strings.Fields(fmt.Sprintf(words, name)), " "))}
		x.Seen, x.Since = k8sExpectSeen(m, expect, from)
		out = append(out, x)
	}
	for _, n := range buildDoc(st).Nodes {
		if n.Type != "clustercadet" && n.Type != "pagerpanic" {
			continue
		}
		dep, err := a.store.GetDeployment(stackID, n.ID)
		if err != nil {
			continue
		}
		if n.Type == "clustercadet" {
			var cfg clusterCadetConfig
			set, _ := clusterCadetPacks()
			if json.Unmarshal(dep.Config, &cfg) != nil || cfg.Frame != frameID || set == nil {
				continue
			}
			for _, inst := range cfg.Active {
				if l, ok := set.Lab(inst.Lab); ok {
					title, _ := inst.Render(l.Title)
					for _, x := range clustercadet.Expected(l, inst) {
						add("Cluster Cadet", title, x, inst.At)
					}
				}
			}
			continue
		}
		var cfg pagerPanicConfig
		banks, _ := pagerPanicBanks()
		if json.Unmarshal(dep.Config, &cfg) != nil || cfg.Frame != frameID {
			continue
		}
		for _, act := range cfg.Active {
			b := banks[act.Bank]
			if b == nil {
				continue
			}
			for _, t := range b.Tasks {
				if t.ID == act.Instance.TaskID && t.Expect != "" {
					if x, err := act.Instance.Render(t.Expect); err == nil {
						title, _ := act.Instance.Render(t.Title)
						add("Pager Panic", title, x, act.Instance.At)
					}
				}
			}
		}
	}
	return out
}

func (a *App) handleK8sExpected(w http.ResponseWriter, r *http.Request) {
	src, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	out := []k8sExpected{}
	if src.StackID != 0 {
		m, err := src.Moment(r.Context(), 0)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		out = a.k8sExpectedOn(src.StackID, src.FrameID, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"expected": out})
}
