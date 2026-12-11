// Case Analysis: a Galera member that left and came back, and whether it caught up by IST
// or was given a full copy (SST), and why. Joined from the member's own captures before
// and after and the other members' captures of the moment it returned.
//
// Measured in the lab described in statusvars_transfer.go; rule N21.
package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

var caseGcacheSize = regexp.MustCompile(`gcache\.size\s*=\s*([0-9]+[KMGT]?)`)

// caseRejoinReading reads two captures of one node, a before and b after. It returns nil
// when the pair does not show a Galera member whose server was started again in between.
func caseRejoinReading(caps []caseCapture, a, b caseCapture, nameOf, frameOf map[string]string) *caseReading {
	if a.m == nil || b.m == nil || a.m.status.N() == 0 || b.m.status.N() == 0 {
		return nil
	}
	utc := func(cp caseCapture, t int64) int64 { return t + cp.it.Clock.Offset }
	if utc(a, a.m.status.T(0)) > utc(b, b.m.status.T(0)) {
		a, b = b, a
	}
	sa, sb := a.m.status, b.m.status
	if !vsGaleraLoaded(sa) || !vsGaleraLoaded(sb) {
		return nil
	}
	// Only the two captures next to each other in time: with another capture of this node
	// between them, the server's life from the first to the last is not theirs to tell.
	for _, o := range caps {
		if o.m == nil || o.it.NodeID != a.it.NodeID || o.it.ID == a.it.ID || o.it.ID == b.it.ID || o.m.status.N() == 0 {
			continue
		}
		if t := utc(o, o.m.status.T(0)); t > utc(a, sa.T(0)) && t < utc(b, sb.T(0)) {
			return nil
		}
	}
	dirA, dirB := a.it.Facts.DataDir, b.it.Facts.DataDir
	up, ok := sb.Num("Uptime", 0)
	if !ok || dirA == "" || dirB == "" {
		return nil
	}
	endA := utc(a, sa.T(sa.N()-1))
	startB := utc(b, sb.T(0)) - int64(up)
	if startB < endA {
		return nil // the server the second capture sampled was already running during the first
	}
	left, ok := vsSeqno(sa.Col("wsrep_last_committed"), sa.N()-1)
	if !ok {
		return nil
	}
	clockT := func(t int64) string { return time.Unix(t, 0).UTC().Format("15:04:05") }
	who := nameOf[a.it.NodeID]
	need := left + 1
	sst := dirA != dirB

	// What the member itself said.
	var text []string
	leftAt := endA
	clean := false
	if mb := a.m.Capture; mb != nil && mb.Membership != nil && mb.Membership.LeftAt > 0 {
		clean = true
		leftAt = utc(a, mb.Membership.LeftAt)
		text = append(text, fmt.Sprintf("%s left the cluster at %s UTC with seqno %.0f committed, and the server the next capture sampled was started at %s.", who, clockT(leftAt), left, clockT(startB)))
	} else {
		text = append(text, fmt.Sprintf("%s had seqno %.0f committed in the last sample of %s (%s UTC), and the server the next capture sampled was started at %s. It had committed at least that when it stopped.",
			who, left, a.it.Name, clockT(endA), clockT(startB)))
		if c := a.m.Capture; c != nil && c.StatusEnded > 0 {
			// Lab: kill -9 with a writer running. The last sample still read Synced, at 95;
			// grastate.dat held seqno -1; the start recovered 97 from InnoDB and an IST of
			// 98 to 107 followed.
			text = append(text, "Its status samples stop there with the member still in its cluster: it did not leave cleanly (a crash or a kill). "+
				"A member that dies has no saved position (seqno -1 in grastate.dat); the start recovers it from InnoDB, so a crash by itself does not force a full copy.")
		}
	}
	if clean {
		text = append(text, fmt.Sprintf("To catch up without a full copy it needed every write-set from %.0f on.", need))
	} else {
		text = append(text, fmt.Sprintf("To catch up without a full copy it needed the write-sets after its position: from %.0f at the earliest.", need))
	}
	cites := []caseCite{{Item: a.it.ID, File: "mysqladmin", T: leftAt, What: "wsrep_last_committed, wsrep_local_state_comment"},
		{Item: b.it.ID, File: "mysqladmin", T: utc(b, sb.T(0)), What: "Uptime, Innodb_redo_log_uuid"}}
	items, nodes := []string{a.it.ID, b.it.ID}, []string{a.it.NodeID}

	// What the other members held when it came back, who the donor was, and when a gcache
	// lost that history.
	type other struct {
		name           string
		downto, seq    float64
		haveDownto     bool
		donor          *vsDonorSpell
		donorAt        int64
		lostAt         int64
		lostWhat, size string
	}
	var others []other
	if b.it.Clock.Fixed {
		for _, o := range caps {
			if o.m == nil || o.it.NodeID == "" || o.it.NodeID == a.it.NodeID || !o.it.Clock.Fixed || o.m.status.N() == 0 ||
				frameOf[o.it.NodeID] == "" || frameOf[o.it.NodeID] != frameOf[a.it.NodeID] {
				continue
			}
			so := o.m.status
			if utc(o, so.T(0)) > startB || utc(o, so.T(so.N()-1)) < startB {
				continue
			}
			k := sort.Search(so.N(), func(k int) bool { return utc(o, so.T(k)) >= startB })
			if k >= so.N() {
				k = so.N() - 1
			}
			x := other{name: nameOf[o.it.NodeID]}
			x.downto, x.haveDownto = vsSeqno(so.Col("wsrep_local_cached_downto"), k)
			x.seq, _ = vsSeqno(so.Col("wsrep_last_committed"), k)
			if mb := o.m.Capture; mb != nil && mb.Membership != nil {
				for d := range mb.Membership.Donor {
					if sp := &mb.Membership.Donor[d]; utc(o, sp.From) >= startB-5 && utc(o, sp.From) <= startB+900 && x.donor == nil {
						x.donor, x.donorAt = sp, utc(o, sp.From)
					}
				}
			}
			// The view grows a second or two after the server starts: the cluster's position
			// is read there, where this member sees the joiner arrive.
			if size := so.Col("wsrep_cluster_size"); size != nil {
				for j := k; j < so.N() && j <= k+30; j++ {
					if j > 0 && size.val(j) > size.val(j-1) {
						if v, ok := vsSeqno(so.Col("wsrep_last_committed"), j); ok {
							x.seq = v
						}
						if v, ok := vsSeqno(so.Col("wsrep_local_cached_downto"), j); ok {
							x.downto, x.haveDownto = v, true
						}
						break
					}
				}
			}
			for _, e := range o.m.Events {
				if e.Var == "wsrep_local_cached_downto" && utc(o, e.T) >= leftAt-2 && utc(o, e.T) <= startB && x.lostAt == 0 {
					x.lostAt = utc(o, e.T)
					for _, w := range o.m.Events {
						if strings.HasPrefix(w.Title, "Large write-set") && absI64(w.T-e.T) <= 3 {
							x.lostWhat = strings.ToLower(w.Title[:1]) + w.Title[1:]
						}
					}
				}
			}
			if mm := caseGcacheSize.FindStringSubmatch(o.m.vars["wsrep_provider_options"]); mm != nil {
				x.size = mm[1]
			}
			if !x.haveDownto {
				continue
			}
			others = append(others, x)
			items = append(items, o.it.ID)
			nodes = append(nodes, o.it.NodeID)
			cites = append(cites, caseCite{Item: o.it.ID, File: "mysqladmin", T: startB, What: "wsrep_local_cached_downto, wsrep_last_committed"})
		}
	}
	sort.Slice(others, func(i, j int) bool { return others[i].name < others[j].name })
	var held, could []string
	var group float64
	var donor, lost []string
	for _, o := range others {
		held = append(held, fmt.Sprintf("%s's reached back to seqno %.0f", o.name, o.downto))
		if o.downto <= need {
			could = append(could, o.name)
		}
		if o.seq > group {
			group = o.seq
		}
		if o.donor != nil {
			how := ""
			if o.donor.Method == "clone" {
				how = ", by clone"
			}
			donor = append(donor, fmt.Sprintf("%s was the donor (Donor/Desynced for %d s from %s%s)", o.name, o.donor.Secs, clockT(o.donorAt), how))
		}
		if o.lostAt > 0 {
			s := fmt.Sprintf("%s's gcache dropped its older write-sets at %s", o.name, clockT(o.lostAt))
			if o.lostWhat != "" {
				s += ", in the seconds of a " + strings.TrimPrefix(strings.TrimPrefix(o.lostWhat, "large write-set originated here: "), "large write-set received: ") + " write-set"
			}
			if o.size != "" {
				s += " (gcache.size is " + o.size + ")"
			}
			lost = append(lost, s)
		}
	}
	if len(held) > 0 {
		text = append(text, "When it arrived, the gcache of the members that were captured held this much: "+vsJoinAnd(held)+".")
	}

	// No single Node: the reading belongs to every member it was read from (Nodes).
	r := &caseReading{ID: "rejoin:" + a.it.ID + "+" + b.it.ID, Kind: "joined", Relation: "explains", Topic: "membership",
		Media: []string{medPtStalk}, At: startB, Confidence: "measured"}
	switch {
	case sst:
		r.Level = vsWarn
		r.Title = who + " came back by SST, a full copy of the data"
		switch {
		case len(others) == 0:
			text = append(text, fmt.Sprintf("Its data directory was replaced (redo log UUID %s before, %s after), which is what an SST does. No capture of another member covers the moment it returned, so how far back their gcache reached is not known: a capture of the others through a member's return says why IST was not possible.", dirA, dirB))
			r.Confidence = "inferred"
		case len(could) == 0:
			r.Title = who + " came back by SST, not IST: no member's gcache still held what it had missed"
			text = append(text, fmt.Sprintf("No member could send it the write-sets from %.0f (an IST), so it was given a full copy of the data instead (an SST): its redo log UUID is %s before and %s after.", need, dirA, dirB))
		default:
			// Lab: grastate.dat removed from a cleanly stopped member. It started with
			// "Local state: 00000000-0000-0000-0000-000000000000:-1" and was given an SST
			// though both other members held everything since it left. (A member killed
			// with kill -9 kept its file and recovered its position: IST. A donor named by
			// wsrep_sst_donor that cannot serve the range does not cause this either:
			// Galera picked the member that could.)
			text = append(text, fmt.Sprintf("%s could still have sent the write-sets from %.0f, and it was given a full copy all the same: its redo log UUID is %s before and %s after. "+
				"That happens when the joiner does not know its own position when it starts: grastate.dat missing or damaged, or a state UUID that is not the cluster's (a data directory from somewhere else). "+
				"Its error log says so at \"State transfer required\", where \"Local state\" then reads all zeros and -1.", vsJoinAnd(could), need, dirA, dirB))
		}
		if len(lost) > 0 {
			text = append(text, vsJoinAnd(lost)+".")
		}
		switch {
		case len(others) > 0 && len(could) > 0:
			r.Advice = "The gcache was not the reason here: a member still held what this one had missed. Look at why it started without a position: " +
				"grastate.dat on that node (removed, emptied, or restored from elsewhere) and the first lines of its error log after the start."
		default:
			r.Advice = "A member that is down while more write-sets are written than gcache.size holds comes back by SST: slower, and a load on the donor. " +
				"Size gcache.size for the bytes the cluster writes during the longest outage a member should survive (wsrep_replicated_bytes and wsrep_received_bytes give the rate), " +
				"and keep single transactions small: one write-set larger than what is free pushes out everything older."
		}
	default:
		r.Level = vsInfo
		r.Title = who + " came back by IST: a member still held the write-sets it had missed"
		mb := b.m.Capture.Membership
		switch {
		case mb != nil && mb.ISTFrom > 0:
			text = append(text, fmt.Sprintf("It received write-sets %.0f to %.0f by IST: its own status said so while it was being sampled.", mb.ISTFrom, mb.ISTTo))
		case group > left:
			text = append(text, fmt.Sprintf("The cluster was at about seqno %.0f, so it had missed about %.0f write-sets, and a member could send them (an IST).", group, group-left))
		case len(others) > 0:
			r.Title = who + " came back with nothing to catch up"
			text = append(text, "The cluster had committed nothing since it left.")
		default:
			r.Title = who + " came back without a full copy of the data"
		}
		text = append(text, fmt.Sprintf("Its data directory is the one it had (redo log UUID %s in both captures): no SST.", dirA))
		if len(others) > 0 && len(could) == 0 {
			text = append(text, "The gcache figures above would not have allowed an IST; the captures are too far from the moment of the transfer to say more.")
			r.Confidence = "inferred"
		}
	}
	if len(donor) > 0 {
		text = append(text, vsJoinAnd(donor)+".")
	}
	// The donor it asked for, when another served it. Lab: pxc-3 had wsrep_sst_donor=pxc-2,
	// whose gcache began after pxc-3's position; Galera logged "requested state transfer
	// from 'pxc-2'. Selected pxc-1 as donor" and pxc-1 sent an IST.
	if asked := strings.TrimSpace(strings.Trim(b.m.vars["wsrep_sst_donor"], ",")); asked != "" {
		served := ""
		for _, o := range others {
			if o.donor != nil {
				served = o.name
			}
		}
		if served != "" && !strings.EqualFold(caseShort(asked), served) {
			s := fmt.Sprintf("It had asked for %s as its donor (wsrep_sst_donor); %s served it.", asked, served)
			for _, o := range others {
				if strings.EqualFold(caseShort(asked), o.name) && o.downto > need {
					s = fmt.Sprintf("It had asked for %s as its donor (wsrep_sst_donor), whose gcache did not reach back far enough for an IST; Galera chose %s, which could.", asked, served)
				}
			}
			text = append(text, s)
		}
	}
	r.Text = strings.Join(text, " ")
	r.Items, r.Nodes, r.Cites = items, nodes, cites
	return r
}

// vsJoinAnd joins a list as prose: "a", "a and b", "a, b and c".
func vsJoinAnd(xs []string) string {
	switch len(xs) {
	case 0:
		return ""
	case 1:
		return xs[0]
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}
