// Families of status variables that only some setups have: semi-synchronous replication,
// Group Replication, the connection_control plugin. Each was measured in a lab of its own
// (MySQL 8.0.46 replication, Percona Server 8.4.13 Group Replication) before a rule read it.
package main

import (
	"fmt"
	"math"
	"strings"
)

// deriveFamilyMeasures builds the series and events of the families a capture has.
func deriveFamilyMeasures(m *vsModel, st *vsStatus) {
	n := st.N()
	if n < 2 {
		return
	}
	col := st.Col
	delta := func(c *vsStatCol, i int) (float64, float64, bool) {
		raw, _, dt, ok := st.Delta(c, i)
		return raw, dt, ok
	}
	ev := func(i int, kind, v, title, detail, level string, count float64) {
		m.Events = append(m.Events, vsEvent{T: st.T(i), Sample: i + 1, Kind: kind, Var: v, Title: title, Detail: detail, Level: level, N: count})
	}
	textChange := func(name string, f func(i int, from, to string)) {
		c := col(name)
		if c == nil || len(c.text) < 2 {
			return
		}
		for i := 1; i < n; i++ {
			a, okA := c.textAt(i - 1)
			b, okB := c.textAt(i)
			if okA && okB && a != b {
				f(i, a, b)
			}
		}
	}

	// Semi-synchronous replication, the source's side. The names are the 8.0.26+ plugin's;
	// the older plugin's Rpl_semi_sync_master_* are found through their alias.
	if yes := col("Rpl_semi_sync_source_yes_tx"); yes != nil {
		s := &vsSeries{Metrics: []string{"acked", "notAcked", "avgWaitMs", "clients"}, Unit: "/s",
			src: map[string]string{"acked": "Rpl_semi_sync_source_yes_tx", "notAcked": "Rpl_semi_sync_source_no_tx"}}
		no, waits, waitT, clients := col("Rpl_semi_sync_source_no_tx"), col("Rpl_semi_sync_source_tx_waits"), col("Rpl_semi_sync_source_tx_wait_time"), col("Rpl_semi_sync_source_clients")
		for i := 1; i < n; i++ {
			y, dt, ok := delta(yes, i)
			if !ok {
				continue
			}
			v := map[string]float64{"acked": y / dt, "clients": clients.val(i)}
			if x, _, ok := delta(no, i); ok {
				v["notAcked"] = x / dt
			}
			w, _, okW := delta(waits, i)
			wt, _, okT := delta(waitT, i)
			if okW && okT && w > 0 {
				v["avgWaitMs"] = math.Round(wt/w/10) / 100
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		if len(s.Points) > 1 {
			m.Series["semiSync"] = s
			m.Available["semiSync"] = true
		}
		times := col("Rpl_semi_sync_source_no_times")
		for i := 1; i < n; i++ {
			if d, _, ok := delta(times, i); ok && d > 0 {
				ev(i, "replication", "Rpl_semi_sync_source_no_times", "Semi-synchronous replication switched off: no replica acknowledged in time",
					"The source waited rpl_semi_sync_source_timeout for an acknowledgement, got none, and went on committing asynchronously. Commits from here until it switches back are on this server only when they return to the client.", vsCrit, d)
			}
		}
		textChange("Rpl_semi_sync_source_status", func(i int, from, to string) {
			lvl := vsCrit
			if to == "ON" {
				lvl = ""
			}
			ev(i, "replication", "Rpl_semi_sync_source_status", "Semi-sync on the source: "+from+" → "+to, "", lvl, 0)
		})
	}
	textChange("Rpl_semi_sync_replica_status", func(i int, from, to string) {
		lvl := vsWarn
		if to == "ON" {
			lvl = ""
		}
		ev(i, "replication", "Rpl_semi_sync_replica_status", "Semi-sync on this replica: "+from+" → "+to,
			"OFF: this replica's receiver is not connected as a semi-synchronous replica, so it acknowledges nothing. With every replica OFF the source falls back to asynchronous commits after its timeout.", lvl, 0)
	})

	// connection_control: logins being delayed after failed attempts.
	if c := col("Connection_control_delay_generated"); c != nil {
		for i := 1; i < n; i++ {
			if d, _, ok := delta(c, i); ok && d > 0 {
				ev(i, "connections", "Connection_control_delay_generated", fmt.Sprintf("%.0f login(s) delayed after failed attempts", d),
					"The connection_control plugin is throttling a client that keeps failing to log in: a wrong password in an application's configuration, or somebody guessing. The error log (log_error_verbosity=3) has the account and host.", vsWarn, d)
			}
		}
	}

	// Group Replication: how long consensus and a transaction's delivery took, per second.
	if props := col("Gr_all_consensus_proposals_count"); props != nil {
		s := &vsSeries{Metrics: []string{"consensusMs", "deliveryMs", "dataBytes", "transactions"}, Unit: "ms"}
		ptime, dcount, dtime, dbytes := col("Gr_all_consensus_time_sum"), col("Gr_data_messages_sent_count"), col("Gr_data_messages_sent_roundtrip_time_sum"), col("Gr_data_messages_sent_bytes_sum")
		for i := 1; i < n; i++ {
			p, dt, ok := delta(props, i)
			if !ok {
				continue
			}
			v := map[string]float64{}
			if t, _, ok := delta(ptime, i); ok && p > 0 {
				v["consensusMs"] = math.Round(t/p/10) / 100
			}
			if c, _, ok := delta(dcount, i); ok {
				v["transactions"] = c / dt
				if t, _, ok := delta(dtime, i); ok && c > 0 {
					v["deliveryMs"] = math.Round(t/c/10) / 100
				}
			}
			if b, _, ok := delta(dbytes, i); ok {
				v["dataBytes"] = b / dt
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		if len(s.Points) > 1 {
			m.Series["groupRepl"] = s
			m.Available["groupRepl"] = true
		}
		ext := col("Gr_extended_consensus_count")
		for i := 1; i < n; i++ {
			if d, _, ok := delta(ext, i); ok && d > 0 {
				ev(i, "replication", "Gr_extended_consensus_count", fmt.Sprintf("Group consensus needed all three phases ×%.0f", d),
					"A member was slow to answer a proposal, or the network was. Sustained, it is a member or a link holding the group back.", "", d)
			}
		}
	}
}

// adviseSemiSync judges semi-synchronous replication on a source.
func adviseSemiSync(m *vsModel) *vsVerdict {
	s := m.Series["semiSync"]
	st := m.status
	if s == nil || st.N() < 2 {
		return nil
	}
	enabled := m.vars["rpl_semi_sync_source_enabled"]
	if enabled == "" {
		enabled = m.vars["rpl_semi_sync_master_enabled"]
	}
	var notAcked, offTimes float64
	offSecs := 0
	status, times := st.Col("Rpl_semi_sync_source_status"), st.Col("Rpl_semi_sync_source_no_times")
	for i := 0; i < st.N(); i++ {
		if txt, ok := status.textAt(i); ok && txt != "ON" {
			offSecs++
		}
		if raw, _, _, ok := st.Delta(times, i); ok {
			offTimes += raw
		}
	}
	for i := 1; i < len(s.Points); i++ {
		notAcked += s.Points[i].V["notAcked"] * math.Max(float64(s.Points[i].T-s.Points[i-1].T), 1)
	}
	if len(s.Points) > 0 {
		notAcked += s.Points[0].V["notAcked"]
	}
	acked, wait := seriesMedian(s, "acked"), seriesMean(s, "avgWaitMs")
	means := "Semi-synchronous replication: a commit returns to the client only after a replica has " +
		"acknowledged receiving it, so that a second copy exists. When no replica answers within the " +
		"timeout the source switches it off and commits asynchronously until one comes back."
	found := fmt.Sprintf("%s commits/s acknowledged; a commit waited %.2f ms for its acknowledgement", compactNum(acked), wait)
	switch {
	case offTimes > 0 || notAcked > 0:
		found = fmt.Sprintf("switched off %.0f time(s) during the capture; %.0f commits were not acknowledged by any replica", offTimes, notAcked)
		if offSecs > 0 {
			found += fmt.Sprintf(" · status read OFF in %d sample(s)", offSecs)
		}
		return advice(vsCrit, means, found,
			"For that stretch, committed transactions existed on this server only: had it failed then, they were lost. Every writer also waited the full timeout once before the switch. "+
				"Find why no replica acknowledged (their receivers stopped, a network cut, replicas too slow to write the relay log) and consider rpl_semi_sync_source_wait_for_replica_count and the timeout.")
	case strings.EqualFold(enabled, "ON") && offSecs == st.N():
		return advice(vsCrit, means, "enabled, and OFF in every sample: no commit is waiting for a replica",
			"Semi-synchronous replication is configured and not in effect. No replica is connected as a semi-synchronous one (the plugin enabled on the replicas, and their receivers restarted since?).")
	case offSecs == st.N():
		return nil // installed and not enabled: nothing to judge
	}
	return advice(vsOK, means, found, "Every commit in the capture was acknowledged by a replica.")
}

// adviseGroupReplication reads Group Replication's own timings.
func adviseGroupReplication(m *vsModel) *vsVerdict {
	s := m.Series["groupRepl"]
	st := m.status
	if s == nil || st.N() < 2 {
		return nil
	}
	throttled := 0
	last := ""
	if c := st.Col("group_replication_flow_control_active"); c != nil {
		for i := 0; i < st.N(); i++ {
			if txt, ok := c.textAt(i); ok && txt != "" {
				last = txt
				if !strings.EqualFold(txt, "DISABLED") && !strings.EqualFold(txt, "OFF") && !strings.EqualFold(txt, "NO") {
					throttled++
				}
			}
		}
	}
	extended := 0.0
	if c := st.Col("Gr_extended_consensus_count"); c != nil {
		for i := 1; i < st.N(); i++ {
			if raw, _, _, ok := st.Delta(c, i); ok {
				extended += raw
			}
		}
	}
	means := "Group Replication's own timings: how long a round of consensus took, and how long a " +
		"transaction sent by this member took to reach a majority, which is what the group adds to a commit."
	found := fmt.Sprintf("a consensus round took %.2f ms (median), %.2f ms at worst", seriesMedian(s, "consensusMs"), seriesMax(s, "consensusMs"))
	if tx := seriesMean(s, "transactions"); tx > 0 {
		found += fmt.Sprintf(" · %s transactions/s sent from here, delivered to a majority in %.2f ms on average", compactNum(tx), seriesMean(s, "deliveryMs"))
	} else {
		found += " · no transaction originated here (a secondary, or an idle primary)"
	}
	if last != "" {
		found += " · flow control " + last
	}
	switch {
	case throttled > 0:
		return advice(vsWarn, means, found+fmt.Sprintf(" (throttling in %d sample(s))", throttled),
			"Flow control was holding writers back for a member that cannot keep up with certification or applying. The member with the largest queues in performance_schema.replication_group_member_stats is the slow one.")
	case extended >= 3:
		return advice(vsWarn, means, found+fmt.Sprintf(" · %.0f rounds needed all three phases", extended),
			"Members were slow to answer proposals several times in the capture: a slow member or an unreliable link. performance_schema.replication_group_communication_information has the suspicions per member.")
	}
	return advice(vsOK, means, found, "The group is agreeing quickly and nothing is being throttled.")
}
