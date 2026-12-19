package main

// pktmysqlproxy.go — statements a MySQL proxy answered itself.
//
// ProxySQL answers some statements without asking a backend (mysql/FINDINGS.md section
// 1): `select @@version_comment limit 1` (0.1 ms) and the 8.4 client's `select $$` probe,
// which it answers ERR 1054 where a server would say 1064; its admin port and its
// connection-level commands (COM_PING, COM_INIT_DB on a pooled session) too. On the
// waterfall such a statement is a front exchange with nothing under it, which reads like
// a missing tap. When the host is known to be a proxy (some front statement of it was
// linked to its backend statement by text, or a greeting it relayed) and the proxy sent
// nothing to any backend while the statement was open, the statement's note says so.

import (
	"strings"
)

func init() {
	pktChainBuilders = append(pktChainBuilders, pktNoteProxyLocal)
}

// pktProxyLocalNote is the note on a statement a proxy answered itself.
const pktProxyLocalNote = "answered by the proxy itself — no backend exchange"

func pktNoteProxyLocal(m *pktModel) {
	proxies := map[string]bool{}
	for _, x := range m.Exchanges {
		if x.Link != nil && (x.Link.Rule == "named: statement text" || x.Link.Rule == "named: relayed greeting") {
			proxies[m.host(x.Client)] = true
		}
	}
	if len(proxies) == 0 {
		return
	}
	// The proxy's backend exchanges, by proxy host.
	backs := map[string][]*pktExchange{}
	for _, x := range m.Exchanges {
		h := m.host(x.Client)
		if !proxies[h] || m.host(x.Server) == h || x.Proto != "MySQL" && x.Proto != "TCP" {
			continue
		}
		if x.Kind == "connection" || x.Kind == "close" {
			continue
		}
		backs[h] = append(backs[h], x)
	}
	for _, x := range m.Exchanges {
		h := m.host(x.Server)
		if !proxies[h] || x.Kind != "command" || x.Proto != "MySQL" || len(x.Children) > 0 || x.Result == "" {
			continue
		}
		if len(backs[h]) == 0 || strings.Contains(x.Note, pktProxyLocalNote) {
			continue
		}
		busy := false
		for _, b := range backs[h] {
			if b.Start <= x.End && b.End >= x.Start {
				busy = true
				break
			}
		}
		if !busy {
			x.Note = strings.TrimSpace(x.Note + " " + pktProxyLocalNote + ".")
		}
	}
}
