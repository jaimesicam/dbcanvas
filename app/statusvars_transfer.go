// A Galera member leaving its cluster and coming back, read from the status file.
//
// Everything here was measured in a lab of its own (PXC 9.7.2, three members,
// gcache.size=128M, 2026-12-12): a member stopped and started three times, with captures
// on all three members throughout and on the joiner before and after.
//
//	run 1  left at seqno 142, the others' gcache reached back to 2:     IST of 94 write-sets
//	run 2  left at 474, two 25 MiB write-sets meanwhile, gcache to 2:   IST of 70 write-sets
//	run 3  left at 1529, three 65 MiB write-sets, gcache to 1564:       SST, a full copy
//
// What the captures state, and the rules below read:
//
//   - The leaver's last sample reads Initialized, a cluster of 0, wsrep_ready OFF, and its
//     wsrep_last_committed is the position it saved (grastate.dat said 142, 474, 1529).
//   - wsrep_local_cached_downto on every other member, every second, is the oldest
//     write-set its gcache can still send. A joiner that left at S needs S+1.
//   - A donor reads Donor/Desynced in the second the cluster's view grows: for one sample
//     and with no backup lock for an IST; for 15 s with LOCK TABLES FOR BACKUP inside for
//     an SST by xtrabackup; for 6 s with INSTALL PLUGIN at its start and UNINSTALL PLUGIN
//     at its end, and no lock at all, for an SST by clone (a fourth run, wsrep_sst_method
//     = clone, the joiner's grastate.dat removed).
//   - A joiner sampled while it receives an IST states the range itself
//     (wsrep_ist_receive_seqno_start and _end).
//   - After an IST the joiner's Innodb_redo_log_uuid is the one it had and its own gcache
//     still reaches back to where it did; after an SST the UUID is another and its gcache
//     starts near the position it was given (1573, where it had been 2).
package main

import (
	"fmt"
	"math"
)

// vsMembership is what one capture says about its member leaving or joining.
type vsMembership struct {
	// LeftAt: the second this member left its cluster, and the last write-set it had
	// committed. A member that comes back needs everything after LeftSeq.
	LeftAt  int64   `json:"leftAt,omitempty"`
	LeftSeq float64 `json:"leftSeq,omitempty"`
	// Donor: the times this member was the donor of a state transfer.
	Donor []vsDonorSpell `json:"donor,omitempty"`
	// ISTFrom, ISTTo: the write-sets this member was receiving by IST when sampled.
	ISTAt   int64   `json:"istAt,omitempty"`
	ISTFrom float64 `json:"istFrom,omitempty"`
	ISTTo   float64 `json:"istTo,omitempty"`
}

// vsDonorSpell is one stretch of Donor/Desynced that began as the cluster's view grew.
type vsDonorSpell struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
	Secs int   `json:"secs"`
	// Kind: "SST" when a backup lock was taken inside the spell (xtrabackup) or the clone
	// plugin was installed inside it (clone), "IST" otherwise. Method says which.
	Kind   string `json:"kind"`
	Method string `json:"method,omitempty"`
	// Downto: how far back this member's gcache reached when the spell began.
	Downto float64 `json:"downto,omitempty"`
}

// vsSeqno reads a Galera sequence number; an unset one is listed as 2^64-1.
func vsSeqno(c *vsStatCol, i int) (float64, bool) {
	v, ok := c.at(i)
	if !ok || v < 0 || v > 1e18 {
		return 0, false
	}
	return v, true
}

// deriveMembership reads the member's leaving, its donor spells and an IST in progress, and
// adds one event for each. It runs with the other status events.
func deriveMembership(m *vsModel, st *vsStatus) *vsMembership {
	n := st.N()
	state := st.cols["wsrep_local_state_comment"]
	if n < 2 || state == nil || !vsGaleraLoaded(st) {
		return nil
	}
	out := &vsMembership{}
	ev := func(i int, v, title, detail, level string, count float64) {
		m.Events = append(m.Events, vsEvent{T: st.T(i), Sample: i + 1, Kind: "galera", Var: v, Title: title, Detail: detail, Level: level, N: count})
	}
	last, down, size := st.cols["wsrep_last_committed"], st.cols["wsrep_local_cached_downto"], st.cols["wsrep_cluster_size"]
	text := func(c *vsStatCol, i int) string {
		s, _ := c.textAt(i)
		return s
	}

	// Left: a member in its cluster in one sample and Initialized, with nobody, in the next.
	for i := 1; i < n; i++ {
		if st.Restart(i) || text(state, i) != "Initialized" || text(state, i-1) == "Initialized" || text(state, i-1) == "" {
			continue
		}
		if size.val(i) != 0 || size.val(i-1) == 0 {
			continue
		}
		seq, ok := vsSeqno(last, i)
		if !ok {
			continue
		}
		out.LeftAt, out.LeftSeq = st.T(i), seq
		ev(i, "wsrep_last_committed", fmt.Sprintf("This member left the cluster with seqno %.0f committed", seq),
			fmt.Sprintf("Its state went from %s to Initialized and it sees no members: mysqld was shutting down, or wsrep was stopped. When it comes back it needs every write-set from %.0f on. "+
				"It gets them by IST if a member's gcache still reaches back that far (wsrep_local_cached_downto at most %.0f on a donor) and a full copy of the data (SST) if none does.",
				text(state, i-1), seq+1, seq+1), vsWarn, 0)
	}

	// Donor: Donor/Desynced beginning within three samples of the view growing.
	grew := func(i int) bool {
		for k := maxInt(1, i-3); k <= i+3 && k < n; k++ {
			if a, b := size.val(k-1), size.val(k); b > a && a > 0 {
				return true
			}
		}
		return false
	}
	lock := st.cols["Com_lock_tables_for_backup"]
	inst := st.cols["Com_lock_instance"]
	for i := 1; i < n; i++ {
		if text(state, i) != "Donor/Desynced" || text(state, i-1) == "Donor/Desynced" || !grew(i) {
			continue
		}
		j := i
		for j+1 < n && text(state, j+1) == "Donor/Desynced" && !st.Restart(j+1) {
			j++
		}
		sp := vsDonorSpell{From: st.T(i), To: st.T(j), Secs: j - i + 1, Kind: "IST"}
		lockAt := 0
		for k := i; k <= j+1 && k < n; k++ {
			for _, c := range []*vsStatCol{lock, inst} {
				if c == nil {
					continue
				}
				if a, okA := c.at(k - 1); okA {
					if b, okB := c.at(k); okB && b > a && lockAt == 0 {
						lockAt = k
					}
				}
			}
		}
		// Clone: the SST script installs the clone plugin on the donor for the transfer
		// and removes it after. No lock is taken.
		cloneAt := 0
		if c := st.cols["Com_install_plugin"]; c != nil && lockAt == 0 {
			for k := i; k <= j+1 && k < n; k++ {
				if a, okA := c.at(k - 1); okA {
					if b, okB := c.at(k); okB && b > a && cloneAt == 0 {
						cloneAt = k
					}
				}
			}
		}
		switch {
		case lockAt > 0:
			sp.Kind, sp.Method = "SST", "xtrabackup"
		case cloneAt > 0:
			sp.Kind, sp.Method = "SST", "clone"
		}
		reach := ""
		if d, ok := vsSeqno(down, i); ok {
			sp.Downto = d
			reach = fmt.Sprintf(" Its gcache reached back to seqno %.0f at that moment.", d)
		}
		out.Donor = append(out.Donor, sp)
		if sp.Method == "clone" {
			ev(i, "wsrep_local_state_comment", fmt.Sprintf("Donor of an SST by clone: a full copy of the data sent to a joining member, %d s", sp.Secs),
				fmt.Sprintf("This member was Donor/Desynced for %d s from the second the cluster's view grew, and the clone plugin was installed in that time (at %s) and removed after: it sent its whole data directory to the member that joined, by clone. "+
					"A joiner gets a full copy when no member's gcache still holds the write-sets it missed, or when it does not know its own position.%s Clone takes no backup lock; while it is a donor the member takes no part in flow control.",
					sp.Secs, vsClockT(st.T(cloneAt)), reach), vsWarn, float64(sp.Secs))
		} else if sp.Kind == "SST" {
			ev(i, "wsrep_local_state_comment", fmt.Sprintf("Donor of an SST: a full copy of the data sent to a joining member, %d s", sp.Secs),
				fmt.Sprintf("This member was Donor/Desynced for %d s from the second the cluster's view grew, and took a backup lock in that time (at %s): it streamed its whole data directory to the member that joined. "+
					"A joiner gets a full copy when no member's gcache still holds the write-sets it missed.%s While it is a donor it takes no part in flow control, and the backup reads every page.",
					sp.Secs, vsClockT(st.T(lockAt)), reach), vsWarn, float64(sp.Secs))
		} else {
			ev(i, "wsrep_local_state_comment", fmt.Sprintf("Donor of an IST: missed write-sets sent to a joining member, %d s", sp.Secs),
				fmt.Sprintf("This member was Donor/Desynced for %d s from the second the cluster's view grew, with no backup lock: it sent the joining member the write-sets it had missed, from its gcache.%s", sp.Secs, reach),
				"", float64(sp.Secs))
		}
	}

	// Receiving an IST when sampled.
	if from, to := st.cols["wsrep_ist_receive_seqno_start"], st.cols["wsrep_ist_receive_seqno_end"]; from != nil && to != nil {
		for i := 0; i < n; i++ {
			a, okA := vsSeqno(from, i)
			b, okB := vsSeqno(to, i)
			if !okA || !okB || a <= 0 || b < a {
				continue
			}
			out.ISTAt, out.ISTFrom, out.ISTTo = st.T(i), a, b
			progress := ""
			if txt := text(st.cols["wsrep_ist_receive_status"], i); txt != "" {
				progress = " (" + vsClip(txt, 60) + ")"
			}
			ev(i, "wsrep_ist_receive_seqno_start", fmt.Sprintf("Receiving an IST: write-sets %.0f to %.0f", a, b),
				fmt.Sprintf("This member came back at seqno %.0f and a donor is sending it the %.0f write-sets it missed%s. No full copy (SST) was needed: a member's gcache still held them.",
					a-1, math.Max(b-a+1, 0), progress), "", b-a+1)
			break
		}
	}
	if out.LeftAt == 0 && len(out.Donor) == 0 && out.ISTAt == 0 {
		return nil
	}
	return out
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
