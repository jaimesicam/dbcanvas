package main

// pktmysqlldapreason.go — the reason of a refused MySQL login, from the directory.
//
// A MySQL server that authenticates against LDAP (authentication_ldap_simple / _sasl)
// answers every refusal with the same ERR 1045 "Access denied": a wrong password, a user
// the directory does not know, an expired or locked account all read alike on the MySQL
// side. The directory says which, and Active Directory says it precisely: its 49
// invalidCredentials carries a diagnostic such as
//
//	80090308: LdapErr: DSID-0C0903A9, comment: AcceptSecurityContext error, data 52e, v1db1
//
// whose "data 52e" is the sub-code (52e wrong password, 525 no such user, 530/531 logon
// time or workstation, 532/773 password expired or must reset, 533 disabled, 701 account
// expired, 775 locked; ldapADSubcode). The lab (mysql/FINDINGS.md section 5) saw it only
// in the LDAP reply, never in the 1045. So when a login fails and its chain holds the
// directory's refusal, the login exchange carries the directory's reason in its Note,
// and the "reason is on another hop" finding names it.

import (
	"fmt"
	"strings"
)

func init() {
	pktChainBuilders = append(pktChainBuilders, pktAnnotateDirectoryReasons)
}

// directoryDiag is the diagnostic message an LDAP exchange's answer carried, or "".
func (m *pktModel) directoryDiag(x *pktExchange) string {
	if x.Proto != "LDAP" {
		return ""
	}
	for _, id := range x.Messages {
		msg := &m.Messages[id]
		if msg.fromClient {
			continue
		}
		for _, no := range msg.Frames {
			p := m.packet(no)
			if p == nil || p.ErrCode == 0 {
				continue
			}
			if _, diag, ok := strings.Cut(p.Status, ": "); ok {
				return diag
			}
		}
	}
	return ""
}

// directoryReason is what an LDAP refusal means, from its result and, on Active
// Directory, its diagnostic's sub-code: "invalidCredentials (49), AD data 52e = invalid
// credentials (wrong password)". "" when x is not an LDAP refusal.
func (m *pktModel) directoryReason(x *pktExchange) string {
	if x == nil || x.Proto != "LDAP" || x.Outcome != "error" || x.ErrCode == "" {
		return ""
	}
	r := x.Result
	if ad := ldapADSubcode(m.directoryDiag(x)); ad != "" {
		r += ", " + ad
	}
	return r
}

// directoryRefusal is the LDAP bind that refused the user under a failed login: the last
// one to fail before the login did. nil when the directory said nothing against it.
func (m *pktModel) directoryRefusal(a *pktExchange) *pktExchange {
	var best *pktExchange
	for _, sid := range m.subtree(a.ID)[1:] {
		d := m.Exchanges[sid]
		if d.Proto != "LDAP" || d.Command != "bindRequest" || d.Outcome != "error" || d.ErrCode == "" {
			continue
		}
		if d.End <= a.End+1e-6 && (best == nil || d.End > best.End) {
			best = d
		}
	}
	return best
}

// pktAnnotateDirectoryReasons puts the directory's reason on each refused MySQL login
// whose chain holds the refusing bind.
func pktAnnotateDirectoryReasons(m *pktModel) {
	for _, a := range m.Exchanges {
		if a.Proto != "MySQL" || a.Kind != "auth" || a.Outcome != "error" || strings.HasSuffix(a.ErrClass, "by client") {
			continue
		}
		b := m.directoryRefusal(a)
		if b == nil {
			continue
		}
		as := ""
		if b.DN != "" {
			as = " as " + b.DN
		}
		said := "MySQL's answer does not say why"
		if a.ErrCode != "" {
			said = "MySQL's " + a.ErrCode + " does not say why"
		}
		// The result by number only: the bind's own line names it, and a text search for
		// the name should find the directory's answer, not every login above it.
		why := "LDAP " + b.ErrCode
		if ad := ldapADSubcode(m.directoryDiag(b)); ad != "" {
			why += ", " + ad
		}
		a.Note = strings.TrimSpace(a.Note + fmt.Sprintf(" The directory (%s) refused the bind%s: %s; %s.",
			m.name(b.Server), as, why, said))
	}
}
