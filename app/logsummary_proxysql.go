package main

// logsummary_proxysql.go — ProxySQL's own log, read beside the servers behind it.
//
// Measured on ProxySQL 3 in front of Percona Server 9.7 async replication (lab-myx,
// 2026-12-11), 300 clients each holding SELECT SLEEP(20):
//   - with ProxySQL's default per-server limit (1000) above the servers' own max_connections
//     (151), ProxySQL sent the reads to the two replicas, 150 each; psr-3 refused five
//     ("1040: Too many connections") and ProxySQL shunned it for 10 s. No client saw an error
//     — ProxySQL retried them on the other — and the servers' logs show only the refusals.
//   - with mysql_servers.max_connections 100, ProxySQL held the rest in its own queue and
//     about 100 clients got "Max connect timeout reached while reaching hostgroup 20 after
//     10000ms". The servers refused nothing and logged nothing.
// What the clients met is in this file only.

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const (
	pktEngineProxySQL = "proxysql"

	lsLabelPXSClientTimeout = "Client gave up waiting for a backend connection"
	lsLabelPXSBackendFull   = "Backend refused a connection: Too many connections"
	lsLabelPXSShunned       = "Server shunned"
	lsLabelPXSNoServers     = "No server available in a hostgroup"
)

var lsPXSLine = regexp.MustCompile(`^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d) (\S+\.(?:cpp|h):\d+:[^:]+\(\)): \[(INFO|WARNING|ERROR)\] (.*)$`)
var lsPXSHost = regexp.MustCompile(`(?:server |on \d+:|address )([\w.-]+)[: ]`)

func lsSniffProxySQL(data string) bool {
	n, px := 0, 0
	for _, line := range strings.SplitN(data, "\n", 200) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		n++
		if lsPXSLine.MatchString(line) {
			px++
		}
	}
	return px >= 2 && px*4 > n
}

func lsFoldProxySQL(data []byte) []lsRecord {
	var out []lsRecord
	for i, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if m := lsPXSLine.FindStringSubmatch(line); m != nil {
			out = append(out, lsRecord{Line: i + 1, TS: lsPGTime(m[1], ""), Time: m[1], Level: m[3], Subsys: "proxysql", Thread: m[2], Text: m[4]})
			continue
		}
		if len(out) > 0 {
			out[len(out)-1].Body = append(out[len(out)-1].Body, line)
		}
	}
	return out
}

func lsClassifyProxySQL(r lsRecord) (lsEvent, bool) {
	e := lsEvent{TS: r.TS, Line: r.Line, Time: r.Time, Level: r.Level, Subsys: r.Subsys,
		Message: r.Text, Class: lsClassClient, Sev: lsSevInfo}
	t := r.Text
	host := func() string {
		if m := lsPXSHost.FindStringSubmatch(t); m != nil {
			return lsMongoShortHost(m[1])
		}
		return ""
	}
	switch {
	case strings.Contains(t, "Max connect timeout reached while reaching hostgroup"):
		e.Sev, e.Label = lsSevBad, lsLabelPXSClientTimeout
		if i := strings.Index(t, " . HG status"); i > 0 {
			e.Message = t[:i]
		}
		e.Meaning = "The client waited connect_timeout_server_max for a connection to a server in that hostgroup and got an error (9001). Every server was at its max_connections in ProxySQL, shunned, or offline; the servers themselves may have logged nothing."
	case strings.Contains(t, "Too many connections"):
		e.Class, e.Sev, e.Label, e.Peer = lsClassNetwork, lsSevWarn, lsLabelPXSBackendFull, host()
		e.Meaning = "ProxySQL tried to open a connection to the server and the server refused it at its own max_connections. ProxySQL's limit for that server is higher than the server's."
	case strings.HasPrefix(t, "Shunning server"):
		e.Class, e.Sev, e.Label, e.Peer = lsClassNetwork, lsSevBad, lsLabelPXSShunned, host()
		e.Meaning = "ProxySQL stopped sending traffic to this server after errors (shun_on_failures in a second) and retries it after shun_recovery_time_sec. The server may be perfectly healthy: a server merely full is shunned the same way."
	case strings.Contains(t, "has no servers available"):
		e.Sev, e.Label = lsSevBad, lsLabelPXSNoServers
		e.Meaning = "Every server in the hostgroup was shunned, offline or at ProxySQL's max_connections for it: new queries for that hostgroup wait, up to connect_timeout_server_max."
	case strings.Contains(t, "Access denied"):
		e.Class, e.Sev, e.Label = lsClassSecurity, lsSevWarn, "ProxySQL refused a login"
	case strings.Contains(t, "Removed server") || strings.Contains(t, "Setting status OFFLINE"):
		e.Class, e.Label, e.Peer = lsClassConfig, "Server configuration reloaded", host()
		e.Meaning = "LOAD MYSQL SERVERS TO RUNTIME (or a monitor) changed the server list: connections to the old entries are dropped."
	case r.Level == "ERROR":
		e.Sev, e.Label = lsSevWarn, "ProxySQL error"
	default:
		return lsEvent{}, false
	}
	return e, true
}

// lsFindingProxySQL — what the clients behind ProxySQL met.
func lsFindingProxySQL(b *lsBundle) []lsFinding {
	cnt := func(label string) ([]lsEvent, int) {
		ev := lsPick(b, func(e lsEvent) bool { return e.Label == label })
		n := 0
		for _, e := range ev {
			n += lsMax(e.Repeat, 1)
		}
		return ev, n
	}
	to, nTo := cnt(lsLabelPXSClientTimeout)
	full, nFull := cnt(lsLabelPXSBackendFull)
	sh, _ := cnt(lsLabelPXSShunned)
	if nTo == 0 && nFull == 0 && len(sh) == 0 {
		return nil
	}
	all := append(append(append([]lsEvent{}, to...), full...), sh...)
	first, last := all[0].TS, lsEndOf(all[0])
	for _, e := range all {
		if e.TS < first {
			first = e.TS
		}
		if lsEndOf(e) > last {
			last = lsEndOf(e)
		}
	}
	var parts []string
	if nFull > 0 {
		hosts := map[string]bool{}
		for _, e := range full {
			if e.Peer != "" {
				hosts[e.Peer] = true
			}
		}
		parts = append(parts, fmt.Sprintf("servers refused %d of ProxySQL's connections at their own max_connections (%s)", nFull, strings.Join(lsKeys(hosts), ", ")))
	}
	if len(sh) > 0 {
		var w []string
		for _, e := range sh {
			w = append(w, fmt.Sprintf("%s at %s", e.Peer, lsClock(e.TS)))
		}
		parts = append(parts, "ProxySQL shunned "+strings.Join(w, ", ")+" for it")
	}
	if nTo > 0 {
		parts = append(parts, fmt.Sprintf("%d client(s) got an error after waiting for a backend connection (Max connect timeout)", nTo))
	}
	sev := lsSevWarn
	if nTo > 0 {
		sev = lsSevBad
	}
	detail := fmt.Sprintf("Between %s and %s %s.", lsClock(first), lsClock(last), strings.Join(parts, "; "))
	if nTo == 0 {
		detail += " No client error is recorded here: ProxySQL retried on another server, and the clients only waited."
	}
	return []lsFinding{{
		ID: "proxysql-backends", Sev: sev, At: first, Until: last,
		Title:   "ProxySQL ran out of backend connections",
		Detail:  detail,
		Advice:  "Keep each mysql_servers.max_connections below the server's own max_connections (leaving room for replication and admin), or ProxySQL will open connections the server refuses and then shun a healthy server. With the limit set, the queue moves into ProxySQL and clients wait up to connect_timeout_server_max (10 s by default) before an error — measured in the lab: 300 clients holding 20 s each against two replicas capped at 100: about 100 errors, no refusal on any server. Long statements hold a backend connection each; multiplexing does not help them.",
		Sources: lsSrcSet(all), Events: lsEventNos(all, 6),
	}}
}

func lsKeys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
