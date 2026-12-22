package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// corecompare_members.go — cores of several members of one Galera cluster, taken close in time
// (spec section 10, "Cores of several members at one moment"): each member's grastate as it was
// in memory, its view, its last committed seqno, and its view of the others, side by side; and
// the answer to the question asked after a whole-cluster failure: which node to bootstrap from.
//
// GET /api/gdb/compare?cores=a,b,c. Read from galera.state (grastate in memory, the real
// position), galera.view (the view) and galera.gcomm (the peers), whichever have run.

type coreMemberPeer struct {
	Peer      string `json:"peer"`
	Self      bool   `json:"self,omitempty"`
	Link      string `json:"link,omitempty"`
	LastHeard string `json:"last_heard,omitempty"`
	Address   string `json:"address,omitempty"`
	Flags     string `json:"flags,omitempty"`
}

type coreMember struct {
	Core            coreCompareSide   `json:"core"`
	Name            string            `json:"name"` // the node's wsrep name, else where the core came from
	UUID            string            `json:"uuid,omitempty"`
	Seqno           *int64            `json:"seqno,omitempty"` // grastate seqno in memory (-1 on a running node)
	SafeToBootstrap *int              `json:"safe_to_bootstrap,omitempty"`
	FileSeqno       string            `json:"file_seqno,omitempty"` // grastate.dat beside the core, when collected
	LastCommitted   *int64            `json:"last_committed,omitempty"`
	LastApplied     *int64            `json:"last_applied,omitempty"`
	Position        *int64            `json:"position,omitempty"`      // what it would rejoin with: seqno, else last committed
	PositionFrom    string            `json:"position_from,omitempty"` // grastate | last committed
	ViewStatus      string            `json:"view_status,omitempty"`   // Primary | non-Primary | …
	ViewConfID      *int64            `json:"view_conf_id,omitempty"`
	ViewSize        *int64            `json:"view_size,omitempty"`
	ViewMembers     []string          `json:"view_members,omitempty"`
	Peers           []coreMemberPeer  `json:"peers"`
	Missing         []string          `json:"missing,omitempty"` // readers with no result on this core
	Evidence        map[string]string `json:"evidence,omitempty"`
}

type coreMembersAnswer struct {
	Text  string `json:"text"`
	Node  string `json:"node,omitempty"`
	Core  string `json:"core,omitempty"`
	Seqno *int64 `json:"seqno,omitempty"`
	Equal bool   `json:"equal,omitempty"`
}

type coreMembersCompare struct {
	Members  []coreMember      `json:"members"`
	Peers    []string          `json:"peers"` // the columns of the peer matrix: every peer named by any member
	Answer   coreMembersAnswer `json:"answer"`
	Warnings []string          `json:"warnings"`
	SpreadS  *float64          `json:"spread_s,omitempty"` // between the earliest and the latest core
}

// coreMembersMaxSpread: cores further apart than this are not "one moment".
const coreMembersMaxSpread = 120.0

var coreMemberReaders = []string{"galera.state", "galera.view", "galera.gcomm"}

func coreMemberOf(in coreCompareInput) coreMember {
	m := coreMember{Core: in.Side, Peers: []coreMemberPeer{}, Evidence: map[string]string{}}
	ct := combineCoreTime(in.Envs)
	m.Core.NowLower, m.Core.NowUpper = ct.NowLower, ct.NowUpper
	m.Core.At = coreOr(ct.NowUpper, ct.NowLower)
	if m.Core.Source == "" {
		m.Core.Source = coreSourceOfDir(m.Core.CoreDir)
	}
	m.Core.Readers = []string{}
	by := map[string]*coreEnvelope{}
	for _, e := range in.Envs {
		if e != nil {
			by[e.Reader] = e
			m.Core.Readers = append(m.Core.Readers, e.Reader)
		}
	}
	for _, rid := range coreMemberReaders {
		if by[rid] == nil {
			m.Missing = append(m.Missing, rid)
		}
	}
	if e := by["galera.state"]; e != nil {
		for _, raw := range e.Sections {
			var s struct {
				Title string           `json:"title"`
				Kind  string           `json:"kind"`
				Rows  []map[string]any `json:"rows"`
				Items []struct {
					Label string `json:"label"`
					Value any    `json:"value"`
					State string `json:"state"`
				} `json:"items"`
			}
			if json.Unmarshal(raw, &s) != nil {
				continue
			}
			switch {
			case s.Kind == "table" && strings.HasPrefix(s.Title, "grastate: memory"):
				for _, r := range s.Rows {
					f, _ := r["field"].(string)
					switch f {
					case "uuid":
						m.UUID = fmt.Sprint(r["memory"])
					case "seqno":
						if n, ok := coreInt(r["memory"]); ok {
							m.Seqno = &n
						}
						if v := fmt.Sprint(r["file"]); r["file"] != nil && v != "" {
							m.FileSeqno = v
						}
					case "safe_to_bootstrap":
						if n, ok := coreInt(r["memory"]); ok {
							i := int(n)
							m.SafeToBootstrap = &i
						}
					}
				}
				m.Evidence["grastate"] = "galera.state"
			case s.Kind == "kv":
				for _, it := range s.Items {
					if it.State == "absent" {
						continue
					}
					switch {
					case strings.HasPrefix(it.Label, "last committed"):
						if n, ok := coreInt(it.Value); ok {
							m.LastCommitted = &n
						}
					case strings.HasPrefix(it.Label, "last applied"):
						if n, ok := coreInt(it.Value); ok {
							m.LastApplied = &n
						}
					case it.Label == "node" && m.Name == "":
						if f := strings.Fields(fmt.Sprint(it.Value)); len(f) > 0 {
							m.Name = f[0]
						}
					}
				}
			}
		}
	}
	if e := by["galera.view"]; e != nil {
		var c struct {
			Status  string   `json:"status"`
			ConfID  *int64   `json:"conf_id"`
			Size    *int64   `json:"size"`
			Members []string `json:"members"`
		}
		if f, ok := e.Facts["cluster"]; ok && json.Unmarshal(f, &c) == nil {
			m.ViewStatus, m.ViewConfID, m.ViewSize, m.ViewMembers = c.Status, c.ConfID, c.Size, c.Members
			m.Evidence["view"] = "galera.view"
		}
	}
	if e := by["galera.gcomm"]; e != nil {
		var ps []coreMemberPeer
		if f, ok := e.Facts["peers"]; ok && json.Unmarshal(f, &ps) == nil {
			m.Peers = ps
			m.Evidence["peers"] = "galera.gcomm"
			for _, p := range ps {
				if p.Self && m.Name == "" {
					m.Name = p.Peer
				}
			}
		}
	}
	if m.Name == "" {
		m.Name = coreOr(m.Core.Source, m.Core.Name)
	}
	switch {
	case m.Seqno != nil && *m.Seqno >= 0:
		m.Position, m.PositionFrom = m.Seqno, "grastate"
	case m.LastCommitted != nil:
		m.Position, m.PositionFrom = m.LastCommitted, "last committed"
	}
	return m
}

func coreInt(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		return int64(x), true
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n, err == nil
	}
	return 0, false
}

// compareMembers is the pure part.
func compareMembers(ins []coreCompareInput) (*coreMembersCompare, error) {
	if len(ins) < 2 {
		return nil, fmt.Errorf("name at least two cores of the cluster's members")
	}
	out := &coreMembersCompare{Members: []coreMember{}, Peers: []string{}, Warnings: []string{}}
	seenPeer := map[string]bool{}
	var times []time.Time
	for _, in := range ins {
		if e := coreCompareEngine(in); e != "" && e != "mysql" && e != "any" {
			return nil, fmt.Errorf("%s is a %s core: members are compared for Galera (PXC, MariaDB Galera) only", in.Side.Name, e)
		}
		m := coreMemberOf(in)
		out.Members = append(out.Members, m)
		for _, p := range m.Peers {
			if !seenPeer[p.Peer] {
				seenPeer[p.Peer] = true
				out.Peers = append(out.Peers, p.Peer)
			}
		}
		if t, ok := coreParseTS(m.Core.At); ok {
			times = append(times, t)
		}
	}
	for _, m := range out.Members {
		if !seenPeer[m.Name] {
			seenPeer[m.Name] = true
			out.Peers = append(out.Peers, m.Name)
		}
	}
	sort.Strings(out.Peers)
	// One moment?
	if len(times) == len(out.Members) {
		sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
		d := times[len(times)-1].Sub(times[0]).Seconds()
		out.SpreadS = &d
		if d > coreMembersMaxSpread {
			out.Warnings = append(out.Warnings, fmt.Sprintf("The cores were taken %s apart: not one moment. A member's position may have moved since the earliest core.", coreSecs(d)))
		}
	} else {
		out.Warnings = append(out.Warnings, "When some of the cores were taken is not known (no time bound): they may not be of one moment.")
	}
	// One history?
	uuids := map[string][]string{}
	for _, m := range out.Members {
		if m.UUID != "" {
			uuids[m.UUID] = append(uuids[m.UUID], m.Name)
		}
	}
	main := ""
	if len(uuids) > 1 {
		var parts []string
		for u, names := range uuids {
			parts = append(parts, fmt.Sprintf("%s (%s)", u, strings.Join(names, ", ")))
			if main == "" || len(names) > len(uuids[main]) || (len(names) == len(uuids[main]) && u < main) {
				main = u
			}
		}
		sort.Strings(parts)
		out.Warnings = append(out.Warnings, "The cluster UUIDs differ: "+strings.Join(parts, "; ")+
			". Seqnos of different histories do not compare; the answer below weighs only the members of "+main+".")
	}
	for _, m := range out.Members {
		if len(m.Missing) > 0 {
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s: %s not read yet; run the readers on its core.", m.Name, strings.Join(m.Missing, ", ")))
		}
	}
	// Who to bootstrap from.
	var best *coreMember
	equal, n := true, 0
	for i := range out.Members {
		m := &out.Members[i]
		if m.Position == nil || (main != "" && m.UUID != main) {
			continue
		}
		n++
		if best != nil && *m.Position != *best.Position {
			equal = false
		}
		if best == nil || *m.Position > *best.Position ||
			(*m.Position == *best.Position && coreSafe(m) && !coreSafe(best)) {
			best = m
		}
	}
	switch {
	case best == nil:
		out.Answer.Text = "No member's position is known: run galera.state on each core."
	case n < len(out.Members):
		out.Answer = coreMembersAnswer{Node: best.Name, Core: best.Core.ID, Seqno: best.Position,
			Text: fmt.Sprintf("Bootstrap from %s: highest seqno %d among the %d members compared (from its %s); %d left out (position not known, or another history).", best.Name, *best.Position, n, best.PositionFrom, len(out.Members)-n)}
	case equal:
		out.Answer = coreMembersAnswer{Node: best.Name, Core: best.Core.ID, Seqno: best.Position, Equal: true,
			Text: fmt.Sprintf("All equal at seqno %d: any member can bootstrap", *best.Position)}
		if coreSafe(best) {
			out.Answer.Text += fmt.Sprintf("; %s has safe_to_bootstrap=1.", best.Name)
		} else {
			out.Answer.Text += "."
		}
	default:
		out.Answer = coreMembersAnswer{Node: best.Name, Core: best.Core.ID, Seqno: best.Position,
			Text: fmt.Sprintf("Bootstrap from %s: highest seqno %d (from its %s).", best.Name, *best.Position, best.PositionFrom)}
	}
	if best != nil && best.PositionFrom == "last committed" {
		out.Warnings = append(out.Warnings, "Positions read from memory's last committed seqno (grastate says -1 on a running node): on a restart each node's position comes from InnoDB recovery (--wsrep-recover), which should agree; check it before bootstrapping.")
	}
	if best != nil && !coreSafe(best) && !out.Answer.Equal {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%s has safe_to_bootstrap=0: set it to 1 in its grastate.dat before bootstrapping from it.", best.Name))
	}
	return out, nil
}

func coreSafe(m *coreMember) bool { return m.SafeToBootstrap != nil && *m.SafeToBootstrap == 1 }

// GET /api/gdb/compare?cores=a,b,c
func (a *App) handleCoreCompareMembers(w http.ResponseWriter, r *http.Request) {
	var ids []coreID
	seen := map[string]bool{}
	for _, s := range strings.Split(r.URL.Query().Get("cores"), ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		id, err := parseCoreID(s)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "cores: "+err.Error())
			return
		}
		if seen[id.String()] {
			writeErr(w, http.StatusBadRequest, "cores: "+id.String()+" is named twice")
			return
		}
		seen[id.String()] = true
		ids = append(ids, id)
	}
	if len(ids) < 2 || len(ids) > 9 {
		writeErr(w, http.StatusBadRequest, "cores= names 2 to 9 cores, one per member, separated by commas")
		return
	}
	var ins []coreCompareInput
	for _, id := range ids {
		r.SetPathValue("core", id.String())
		tgt, cs, ok := a.coreContext(w, r)
		if !ok {
			return
		}
		ins = append(ins, coreCompareInput{Envs: cs.envelopes(), Side: coreCompareSide{ID: cs.id.String(), Name: cs.id.Core, StackID: tgt.StackID,
			NodeID: tgt.NodeID, Node: tgt.Label, CoreDir: tgt.CoreDir, Source: coreSourceOfDir(tgt.CoreDir), Engine: coreEngineOf(tgt.Product),
			Product: tgt.Product, Version: tgt.Version, BuildID: tgt.BuildID}})
	}
	out, err := compareMembers(ins)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}
