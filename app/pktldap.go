package main

// pktldap.go — LDAPv3 (RFC 4511) for the Packet Inspector.
//
// A database login that authenticates against a directory (MySQL's
// authentication_ldap_simple/_sasl, PostgreSQL's ldap method, MongoDB's LDAP proxy
// auth, PMM, OpenBao) turns into binds and searches on port 389: the directory's
// answer — 49 invalidCredentials, a search that found nobody, eight round trips at
// 200 ms each — is the reason the database login failed or was slow, and it is not
// in the database's own reply. Over TLS the database side is unreadable while the
// directory side often is not, so this is also what names the user.
//
// LDAP messages are BER: SEQUENCE { messageID INTEGER, protocolOp [APPLICATION n],
// controls [0] OPTIONAL }. They are self-delimiting, which is what lets a decoder
// join a connection mid-stream: database servers keep pooled LDAP connections open
// for hours, so the capture usually starts inside one, and the decoder finds the next
// message boundary by looking for a header that parses as one.
//
// Ports: 389 (LDAP, StartTLS upgrades in band), 636 (LDAPS, TLS from the first byte),
// 3268/3269 (Active Directory's global catalog, plain and TLS).
//
// The simple-bind password and the password-modify / userPassword values are secrets:
// never shown, marked for masking (pktsecret.go).

import (
	"fmt"
	"strings"
	"time"
)

// Roles and ports.
const (
	pktRoleLDAP  = "ldap"
	pktRoleLDAPS = "ldaps"

	ldapPort       = 389
	ldapsPort      = 636
	ldapGCPort     = 3268
	ldapGCTLSPort  = 3269
	ldapMaxMessage = 16 << 20
)

// pktWithDirectoryRoles adds LDAP, LDAPS and Kerberos on their well-known ports to a
// role map, without overriding a port the map already names. It returns a copy: the
// caller's map is not changed.
func pktWithDirectoryRoles(roles map[int]string) map[int]string {
	out := make(map[int]string, len(roles)+7)
	for k, v := range roles {
		out[k] = v
	}
	for port, role := range map[int]string{
		ldapPort: pktRoleLDAP, ldapGCPort: pktRoleLDAP,
		ldapsPort: pktRoleLDAPS, ldapGCTLSPort: pktRoleLDAPS,
		krbPort: pktRoleKerberos, kpasswdPort: pktRoleKpasswd,
	} {
		if _, taken := out[port]; !taken {
			out[port] = role
		}
	}
	return out
}

// pktDirectoryRoleLabel is how the directory roles appear in the protocol column.
func pktDirectoryRoleLabel(role string) string {
	switch role {
	case pktRoleLDAP:
		return "LDAP"
	case pktRoleLDAPS:
		return "LDAPS"
	case pktRoleKerberos:
		return "Kerberos"
	case pktRoleKpasswd:
		return "Kerberos/kpasswd"
	}
	return ""
}

// pktDirectoryRoleDescription explains a role once, for the UI and the docs.
func pktDirectoryRoleDescription(role string) string {
	switch role {
	case pktRoleLDAP:
		return "LDAP: binds and searches a database server makes to authenticate a user against a directory"
	case pktRoleLDAPS:
		return "LDAP over TLS from the first byte (636, or 3269 for an AD global catalog): only the handshake is readable"
	case pktRoleKerberos:
		return "Kerberos KDC: tickets for GSSAPI logins (AS and TGS exchanges)"
	case pktRoleKpasswd:
		return "Kerberos password change (kpasswd)"
	}
	return ""
}

// ---------------------------------------------------------------- BER

// berHeader reads a BER identifier and length. need is true when b is too short to
// tell; bad when it cannot be BER (indefinite or oversized length, multi-byte tag).
func berHeader(b []byte) (tag byte, hdr, n int, need, bad bool) {
	if len(b) < 2 {
		return 0, 0, 0, true, false
	}
	tag = b[0]
	if tag&0x1f == 0x1f {
		return 0, 0, 0, false, true // high tag numbers: not used by LDAP or Kerberos
	}
	l := b[1]
	if l < 0x80 {
		return tag, 2, int(l), false, false
	}
	k := int(l & 0x7f)
	if k == 0 || k > 4 {
		return 0, 0, 0, false, true
	}
	if len(b) < 2+k {
		return 0, 0, 0, true, false
	}
	for i := 0; i < k; i++ {
		n = n<<8 | int(b[2+i])
	}
	if n < 0 || n > ldapMaxMessage {
		return 0, 0, 0, false, true
	}
	return tag, 2 + k, n, false, false
}

// berNext splits one complete TLV off b.
func berNext(b []byte) (tag byte, val, rest []byte, ok bool) {
	tag, hdr, n, need, bad := berHeader(b)
	if need || bad || hdr+n > len(b) {
		return 0, nil, nil, false
	}
	return tag, b[hdr : hdr+n], b[hdr+n:], true
}

// berInt decodes a two's-complement INTEGER / ENUMERATED of up to 8 bytes.
func berInt(v []byte) int64 {
	if len(v) == 0 || len(v) > 8 {
		return 0
	}
	x := int64(int8(v[0]))
	for _, c := range v[1:] {
		x = x<<8 | int64(c)
	}
	return x
}

// berOffset is where sub (a sub-slice of whole) starts inside whole.
func berOffset(whole, sub []byte) int { return cap(whole) - cap(sub) }

// ---------------------------------------------------------------- state

// pktLDAPConn is one LDAP connection's state.
type pktLDAPConn struct {
	synced   [2]bool // per direction (0 client→server): framing anchored
	sawMsg   bool
	pending  map[int64]*ldapPending
	startTLS int64 // message id of an outstanding StartTLS request, or -1
	// lastClientOp is the client's last operation: an RST from the server right after
	// an unbind is a stale pooled connection being retired (pktExpectedReset).
	lastClientOp string
	// lastID is the last request's message id; refs counts searchResRefs seen. libldap
	// chasing a referral uses message ids it never sends, so ids skip (2 → 6 against
	// Samba AD) and that is not lost traffic.
	lastID int64
	refs   int
}

type ldapPending struct {
	op      string
	ts      time.Time
	query   string
	entries int
	refs    int
	lagged  bool
}

func (c *pktConn) ldapConn() *pktLDAPConn {
	x := c.extState()
	if x.ldap == nil {
		x.ldap = &pktLDAPConn{pending: map[int64]*ldapPending{}, startTLS: -1}
	}
	return x.ldap
}

// LDAP protocolOp tags ([APPLICATION n], constructed unless noted).
const (
	ldapBindReq      = 0x60
	ldapBindResp     = 0x61
	ldapUnbindReq    = 0x42 // primitive NULL
	ldapSearchReq    = 0x63
	ldapSearchEntry  = 0x64
	ldapSearchDone   = 0x65
	ldapModifyReq    = 0x66
	ldapModifyResp   = 0x67
	ldapAddReq       = 0x68
	ldapAddResp      = 0x69
	ldapDelReq       = 0x4a // primitive LDAPDN
	ldapDelResp      = 0x6b
	ldapModDNReq     = 0x6c
	ldapModDNResp    = 0x6d
	ldapCompareReq   = 0x6e
	ldapCompareResp  = 0x6f
	ldapAbandonReq   = 0x50 // primitive MessageID
	ldapSearchRef    = 0x73
	ldapExtendedReq  = 0x77
	ldapExtendedResp = 0x78
	ldapIntermediate = 0x79
)

func ldapOpName(tag byte) string {
	switch tag {
	case ldapBindReq:
		return "bindRequest"
	case ldapBindResp:
		return "bindResponse"
	case ldapUnbindReq:
		return "unbindRequest"
	case ldapSearchReq:
		return "searchRequest"
	case ldapSearchEntry:
		return "searchResEntry"
	case ldapSearchDone:
		return "searchResDone"
	case ldapModifyReq:
		return "modifyRequest"
	case ldapModifyResp:
		return "modifyResponse"
	case ldapAddReq:
		return "addRequest"
	case ldapAddResp:
		return "addResponse"
	case ldapDelReq:
		return "delRequest"
	case ldapDelResp:
		return "delResponse"
	case ldapModDNReq:
		return "modDNRequest"
	case ldapModDNResp:
		return "modDNResponse"
	case ldapCompareReq:
		return "compareRequest"
	case ldapCompareResp:
		return "compareResponse"
	case ldapAbandonReq:
		return "abandonRequest"
	case ldapSearchRef:
		return "searchResRef"
	case ldapExtendedReq:
		return "extendedRequest"
	case ldapExtendedResp:
		return "extendedResponse"
	case ldapIntermediate:
		return "intermediateResponse"
	}
	return ""
}

// ldapResultNames are RFC 4511's result codes (plus the cancel and assertion
// extensions'), by number.
var ldapResultNames = map[int]string{
	0: "success", 1: "operationsError", 2: "protocolError", 3: "timeLimitExceeded",
	4: "sizeLimitExceeded", 5: "compareFalse", 6: "compareTrue", 7: "authMethodNotSupported",
	8: "strongerAuthRequired", 10: "referral", 11: "adminLimitExceeded",
	12: "unavailableCriticalExtension", 13: "confidentialityRequired", 14: "saslBindInProgress",
	16: "noSuchAttribute", 17: "undefinedAttributeType", 18: "inappropriateMatching",
	19: "constraintViolation", 20: "attributeOrValueExists", 21: "invalidAttributeSyntax",
	32: "noSuchObject", 33: "aliasProblem", 34: "invalidDNSyntax", 36: "aliasDereferencingProblem",
	48: "inappropriateAuthentication", 49: "invalidCredentials", 50: "insufficientAccessRights",
	51: "busy", 52: "unavailable", 53: "unwillingToPerform", 54: "loopDetect",
	64: "namingViolation", 65: "objectClassViolation", 66: "notAllowedOnNonLeaf",
	67: "notAllowedOnRDN", 68: "entryAlreadyExists", 69: "objectClassModsProhibited",
	71: "affectsMultipleDSAs", 80: "other", 118: "canceled", 119: "noSuchOperation",
	120: "tooLate", 121: "cannotCancel", 122: "assertionFailed", 123: "authorizationDenied",
}

// ldapResultName is "invalidCredentials (49)".
func ldapResultName(code int) string {
	if n, ok := ldapResultNames[code]; ok {
		return fmt.Sprintf("%s (%d)", n, code)
	}
	return fmt.Sprintf("result %d", code)
}

// ldapResultNote says what a result code usually means for a login.
func ldapResultNote(code int) string {
	switch code {
	case 7:
		return "the server does not support this authentication method"
	case 8:
		return "the server requires a stronger method (or TLS) for this bind"
	case 13:
		return "the server requires TLS (StartTLS or LDAPS) for this operation"
	case 32:
		return "the base DN or entry does not exist — check the search base the database is configured with"
	case 34:
		return "a DN is malformed — usually a bind DN template filled with a user name that needs escaping"
	case 48:
		return "this kind of bind is not allowed (anonymous or unauthenticated binds disabled)"
	case 49:
		return "bind refused: wrong password, or the DN does not exist; the database reports a generic access-denied"
	case 50:
		return "the bound identity may not read or change this entry — an ACL on the directory"
	case 51:
		return "the directory is too busy to answer"
	case 52:
		return "the directory is shutting down or a replica cannot serve the request"
	case 53:
		return "the directory refuses to do this (for example an unauthenticated bind, or a write to a read-only replica)"
	case 4:
		return "the search returned more entries than the size limit allows"
	case 3:
		return "the search ran past its time limit"
	case 80:
		return "an unspecified server error"
	}
	return ""
}

// ldapADSubcode explains the "data 52e" part of an Active Directory diagnostic.
func ldapADSubcode(diag string) string {
	i := strings.Index(diag, "data ")
	if i < 0 {
		return ""
	}
	code := diag[i+5:]
	if j := strings.IndexAny(code, ", "); j >= 0 {
		code = code[:j]
	}
	names := map[string]string{
		"525": "user not found",
		"52e": "invalid credentials (wrong password)",
		"530": "logon not permitted at this time",
		"531": "logon not permitted at this workstation",
		"532": "password expired",
		"533": "account disabled",
		"568": "too many security IDs (token too large)",
		"701": "account expired",
		"773": "user must reset password",
		"775": "account locked out",
	}
	if n, ok := names[strings.ToLower(code)]; ok {
		return "AD data " + code + " = " + n
	}
	return ""
}

func ldapScopeName(v int64) string {
	switch v {
	case 0:
		return "base"
	case 1:
		return "one"
	case 2:
		return "sub"
	case 3:
		return "children"
	}
	return fmt.Sprintf("scope %d", v)
}

// ldapExtendedName names the extended operations seen in practice.
func ldapExtendedName(oid string) string {
	switch oid {
	case "1.3.6.1.4.1.1466.20037":
		return "StartTLS"
	case "1.3.6.1.4.1.4203.1.11.1":
		return "password modify"
	case "1.3.6.1.4.1.4203.1.11.3":
		return "whoami"
	case "1.3.6.1.1.8":
		return "cancel"
	case "1.3.6.1.4.1.1466.20036":
		return "notice of disconnection"
	case "1.3.6.1.4.1.4203.1.9.1.1":
		return "content sync"
	}
	return oid
}

// ldapSecretAttr reports whether an attribute's values are credentials.
func ldapSecretAttr(name string) bool {
	switch strings.ToLower(name) {
	case "userpassword", "unicodepwd", "sambantpassword", "sambalmpassword", "authpassword", "clearpassword":
		return true
	}
	return false
}

// ---------------------------------------------------------------- framing

// ldapFrame checks whether b starts with an LDAP message. need means "maybe, more
// bytes are needed"; bad means it cannot be one; otherwise n is its length.
func ldapFrame(b []byte) (n int, need, bad bool) {
	if len(b) == 0 {
		return 0, true, false
	}
	if b[0] != 0x30 {
		return 0, false, true
	}
	_, hdr, l, nd, bd := berHeader(b)
	if bd {
		return 0, false, true
	}
	if nd {
		return 0, true, false
	}
	if l < 5 {
		return 0, false, true // id (3+) and an op (2+) at least
	}
	body := b[hdr:]
	if len(body) > l {
		body = body[:l]
	}
	// messageID
	if len(body) >= 2 {
		if body[0] != 0x02 || body[1] < 1 || body[1] > 4 {
			return 0, false, true
		}
	}
	if len(body) >= 2+int(body[1])+1 {
		op := body[2+int(body[1])]
		if ldapOpName(op) == "" {
			return 0, false, true
		}
	}
	if len(b) < hdr+l {
		return 0, true, false
	}
	// Complete: the id and the op must parse and fit.
	tag, _, rest, ok := berNext(body)
	if !ok || tag != 0x02 {
		return 0, false, true
	}
	if _, _, _, ok := berNext(rest); !ok {
		return 0, false, true
	}
	return hdr + l, false, false
}

// ldapResync finds the next offset in b where an LDAP message plausibly starts.
func ldapResync(b []byte) int {
	for i := 1; i < len(b); i++ {
		if b[i] != 0x30 {
			continue
		}
		n, need, bad := ldapFrame(b[i:])
		if bad {
			continue
		}
		if need {
			// Only trust a partial candidate whose header is complete enough to name an op.
			if len(b)-i >= 8 {
				return i
			}
			continue
		}
		if n > 0 {
			return i
		}
	}
	return -1
}

// ---------------------------------------------------------------- decode

// pktLDAPDecode consumes one frame's payload on an LDAP connection.
func pktLDAPDecode(p *pktPacket, c *pktConn, dir *pktDirState, fromClient bool, payload []byte, ts time.Time) {
	lc := c.ldapConn()
	p.Proto = "LDAP"
	if c.role == pktRoleLDAPS && !lc.sawMsg {
		c.tls = true
	}
	// A plain LDAP port can still carry TLS from the first byte (a client pointed at
	// 389 with ldaps://, or a capture starting after StartTLS).
	if !c.tls && !lc.sawMsg && !c.synced && pktLooksTLS(payload) && !pktLDAPLooksLDAP(payload) {
		c.tls = true
	}
	if c.tls {
		p.Proto, p.Status = "TLS", "Encrypted"
		p.Info = pktTLSInfo(payload, c.tlsSealed)
		if strings.Contains(p.Info, "Alert") {
			p.Issues = append(p.Issues,
				"TLS alert — handshake or session rejected; the LDAP client reports \"Can't contact LDAP server\" and the database login fails")
		}
		pktTLSDetail(p, c, fromClient, payload)
		if !c.tlsSealed && pktTLSSeals(payload) {
			c.tlsSealed = true
		}
		return
	}

	di := 1
	if fromClient {
		di = 0
	}
	if c.synced {
		lc.synced[di] = true
	}
	dir.buf = append(dir.buf, payload...)
	var infos []string
	skipped, msgs := 0, 0
	for len(dir.buf) > 0 {
		n, need, bad := ldapFrame(dir.buf)
		if bad {
			// Joined mid-message, or the stream broke: find the next boundary.
			lc.synced[di] = false
			i := ldapResync(dir.buf)
			if i < 0 {
				skipped += len(dir.buf)
				dir.buf = nil
				break
			}
			skipped += i
			dir.buf = dir.buf[i:]
			continue
		}
		if need {
			break
		}
		msg := dir.buf[:n]
		dir.buf = dir.buf[n:]
		lc.synced[di], lc.sawMsg = true, true
		msgs++
		if info := ldapMessage(p, c, lc, msg, fromClient, ts); info != "" {
			infos = append(infos, info)
		}
		if c.tls {
			// StartTLS accepted: whatever follows is TLS.
			dir.buf = nil
			break
		}
	}
	if len(dir.buf) == 0 {
		dir.buf = nil
	}
	// Active Directory answers every search with searchResultReferences (three on Samba);
	// fold a run of them into one entry, and keep the last message (the searchResDone
	// that says how the search ended) whatever the length.
	infos = ldapFoldRefs(infos)
	switch {
	case len(infos) > 0:
		p.Info = strings.Join(infos, " | ")
		if len(infos) > 4 {
			p.Info = fmt.Sprintf("%s | +%d more | %s", strings.Join(infos[:3], " | "), len(infos)-4, infos[len(infos)-1])
		}
		if skipped > 0 {
			p.Info = fmt.Sprintf("[%d bytes before the first message boundary skipped — capture joined mid-connection] ", skipped) + p.Info
		}
	case skipped > 0:
		p.Status = "Unsynchronised"
		p.Info = fmt.Sprintf("LDAP data, %d bytes (capture joined mid-message; waiting for the next message boundary)", len(payload))
	case msgs == 0 && len(dir.buf) > 0:
		p.Info = fmt.Sprintf("[continuation] %d bytes, %d buffered", len(payload), len(dir.buf))
	}
}

// pktLDAPLooksLDAP reports whether a payload starts with a complete or plausible
// LDAP message; used to tell a TLS record from LDAP on a plain port.
func pktLDAPLooksLDAP(b []byte) bool {
	_, _, bad := ldapFrame(b)
	return !bad
}

// ldapMessage decodes one complete LDAP message and returns its Info part.
func ldapMessage(p *pktPacket, c *pktConn, lc *pktLDAPConn, msg []byte, fromClient bool, ts time.Time) string {
	_, body, _, ok := berNext(msg)
	if !ok {
		return ""
	}
	_, idv, rest, ok := berNext(body)
	if !ok {
		return ""
	}
	id := berInt(idv)
	op, val, _, ok := berNext(rest)
	if !ok {
		return ""
	}
	name := ldapOpName(op)
	p.Command = name
	if fromClient {
		lc.lastClientOp = name
	}
	head := fmt.Sprintf("%s(%d)", name, id)

	// Requests open a pending entry; responses close it.
	request := func(query string) {
		lc.pending[id] = &ldapPending{op: name, ts: ts, query: query}
		p.Query = query
		c.stream.Queries++
	}
	if fromClient && op != ldapSearchEntry {
		if lc.lastID > 0 && id > lc.lastID+1 && id-lc.lastID < 1000 {
			why := "never sent"
			if lc.refs > 0 {
				why = "used up by the client chasing the referrals it was given (libldap does, through DNS), not lost"
			}
			if id == lc.lastID+2 {
				head += fmt.Sprintf(" [message id %d %s]", lc.lastID+1, why)
			} else {
				head += fmt.Sprintf(" [message ids %d–%d %s]", lc.lastID+1, id-1, why)
			}
		}
		if id > lc.lastID {
			lc.lastID = id
		}
	}

	switch op {
	case ldapBindReq:
		return head + " " + ldapBind(p, c, msg, val, request)
	case ldapUnbindReq:
		lc.pending = map[int64]*ldapPending{}
		return head + " — the client ends the session"
	case ldapSearchReq:
		return head + " " + ldapSearch(p, val, request)
	case ldapModifyReq:
		return head + " " + ldapModify(p, msg, val, request)
	case ldapAddReq:
		return head + " " + ldapAdd(p, msg, val, request)
	case ldapDelReq:
		dn := pktPrintable(string(val))
		request("-- LDAP delete " + dn)
		return head + fmt.Sprintf(" %q", dn)
	case ldapModDNReq:
		return head + " " + ldapModDN(p, val, request)
	case ldapCompareReq:
		return head + " " + ldapCompare(p, msg, val, request)
	case ldapAbandonReq:
		target := berInt(val)
		delete(lc.pending, target)
		return head + fmt.Sprintf(" — abandon request %d", target)
	case ldapExtendedReq:
		return head + " " + ldapExtendedRequest(p, lc, id, msg, val, request)
	case ldapSearchEntry:
		pd := lc.pending[id]
		ldapLag(p, pd, ts)
		dn := ""
		var hidden []string
		if _, v, r, ok := berNext(val); ok {
			dn = pktPrintable(string(v))
			// The entry's attributes: a directory that lets the bound identity read
			// userPassword (OpenLDAP's default ACL for the rootdn, a too-wide ACL) sends it
			// back to whoever searched — mongod's LDAP lookup in the MongoDB lab got the
			// user's clear password this way. Credential values are marked secret.
			_, attrs, _, _ := berNext(r)
			for a := attrs; len(a) > 0; {
				_, av, na, ok2 := berNext(a)
				if !ok2 {
					break
				}
				before := len(p.Secrets)
				if name, _ := ldapAttrValues(p, msg, av); len(p.Secrets) > before {
					hidden = append(hidden, name)
				}
				a = na
			}
		}
		if pd != nil {
			pd.entries++
			p.Query = pd.query
		}
		out := head + fmt.Sprintf(" %q", dn)
		if len(hidden) > 0 {
			out += " — " + strings.Join(hidden, ", ") + " returned: " + pktSecretText("password", p.Secrets[len(p.Secrets)-1].Bytes)
			p.Issues = append(p.Issues, "The directory returned "+strings.Join(hidden, ", ")+" to the searching identity: anyone who can bind as it can read the stored credentials")
		}
		return out
	case ldapSearchRef:
		pd := lc.pending[id]
		ldapLag(p, pd, ts)
		lc.refs++
		if pd != nil {
			pd.refs++
		}
		var uris []string
		for r := val; len(r) > 0; {
			_, v, nr, ok := berNext(r)
			if !ok {
				break
			}
			uris = append(uris, pktPrintable(string(v)))
			r = nr
		}
		return head + " " + pktEllipsis(strings.Join(uris, " "), 160)
	case ldapIntermediate:
		return head
	case ldapBindResp, ldapSearchDone, ldapModifyResp, ldapAddResp, ldapDelResp,
		ldapModDNResp, ldapCompareResp, ldapExtendedResp:
		return head + " " + ldapResponse(p, c, lc, id, op, val, ts)
	}
	return head
}

// ldapLag gives a response frame its request's latency, once per request.
func ldapLag(p *pktPacket, pd *ldapPending, ts time.Time) {
	if pd == nil || pd.lagged {
		return
	}
	pd.lagged = true
	if p.LagMS == 0 {
		p.LagMS = float64(ts.Sub(pd.ts).Microseconds()) / 1000
	}
}

// ldapBind decodes a BindRequest: version, name, and simple or SASL authentication.
func ldapBind(p *pktPacket, c *pktConn, msg, val []byte, request func(string)) string {
	_, _, rest, ok := berNext(val) // version
	if !ok {
		return "(truncated)"
	}
	_, dnv, rest, ok := berNext(rest)
	if !ok {
		return "(truncated)"
	}
	dn := pktPrintable(string(dnv))
	tag, auth, _, ok := berNext(rest)
	if !ok {
		return fmt.Sprintf("%q (truncated)", dn)
	}
	out := fmt.Sprintf("%q", dn)
	if dn == "" {
		out = `""`
	}
	switch tag {
	case 0x80: // simple
		request("-- LDAP simple bind " + dn)
		if dn != "" {
			c.user = dn
		}
		switch {
		case len(auth) == 0 && dn == "":
			out += " simple, anonymous"
			p.Issues = append(p.Issues,
				"LDAP anonymous bind — no DN and no password; the directory answers as an anonymous user, which many directories allow to search")
		case len(auth) == 0:
			out += " simple, empty password (unauthenticated bind)"
			p.Issues = append(p.Issues,
				"LDAP unauthenticated bind — a DN with an empty password succeeds as anonymous on servers that allow it (RFC 4513 5.1.2); a login that passes here proves nothing")
		default:
			out += " simple — " + pktSecretText("password", len(auth))
			pktMarkSecret(p, msg, berOffset(msg, auth), len(auth), "password", "LDAP")
			pktSecretWho(p, dn)
			if !c.tls {
				p.Issues = append(p.Issues,
					"LDAP simple bind without TLS — the password crossed the wire in the clear and is in this capture (masked here); use LDAPS, StartTLS or a SASL mechanism")
			}
		}
	case 0xa3: // SASL
		_, mech, crest, _ := berNext(auth)
		m := pktPrintable(string(mech))
		request("-- LDAP SASL bind " + m)
		out += " SASL " + m
		if _, cred, _, ok := berNext(crest); ok && len(cred) > 0 {
			out += fmt.Sprintf(", %d bytes of credentials", len(cred))
			if strings.EqualFold(m, "PLAIN") {
				// authzid NUL authcid NUL password
				if i := strings.IndexByte(string(cred), 0); i >= 0 {
					if j := strings.IndexByte(string(cred[i+1:]), 0); j >= 0 {
						pw := cred[i+1+j+1:]
						pktMarkSecret(p, msg, berOffset(msg, pw), len(pw), "password", "LDAP")
						pktSecretWho(p, string(cred[i+1:i+1+j]))
						if !c.tls && len(pw) > 0 {
							p.Issues = append(p.Issues,
								"LDAP simple bind without TLS — SASL PLAIN carries the password in the clear; it is in this capture (masked here)")
						}
					}
				}
			}
		}
	default:
		request("-- LDAP bind " + dn)
		out += fmt.Sprintf(" authentication [%d]", tag&0x1f)
	}
	return out
}

// ldapSearch decodes a SearchRequest.
func ldapSearch(p *pktPacket, val []byte, request func(string)) string {
	_, base, r, ok := berNext(val)
	if !ok {
		return "(truncated)"
	}
	_, scope, r, ok := berNext(r)
	if !ok {
		return "(truncated)"
	}
	_, _, r, _ = berNext(r) // derefAliases
	_, sizeLimit, r, _ := berNext(r)
	_, timeLimit, r, _ := berNext(r)
	_, _, r, _ = berNext(r) // typesOnly
	filter := "(?)"
	ftag, fval, r2, ok := berNext(r)
	if ok {
		filter = ldapFilter(ftag, fval, 0)
		r = r2
	}
	var attrs []string
	if _, av, _, ok := berNext(r); ok {
		for a := av; len(a) > 0; {
			_, v, na, ok := berNext(a)
			if !ok {
				break
			}
			attrs = append(attrs, pktPrintable(string(v)))
			a = na
		}
	}
	b := pktPrintable(string(base))
	request(filter)
	out := fmt.Sprintf("%q %s %s", b, ldapScopeName(berInt(scope)), filter)
	if len(attrs) > 0 {
		out += " attrs " + pktEllipsis(strings.Join(attrs, ","), 100)
	}
	if n := berInt(sizeLimit); n > 0 {
		out += fmt.Sprintf(" sizelimit %d", n)
	}
	if n := berInt(timeLimit); n > 0 {
		out += fmt.Sprintf(" timelimit %ds", n)
	}
	return out
}

// ldapFilter renders a Filter in RFC 4515 string form.
func ldapFilter(tag byte, v []byte, depth int) string {
	if depth > 32 {
		return "(…)"
	}
	pair := func() (string, string) {
		_, a, r, ok := berNext(v)
		if !ok {
			return "?", ""
		}
		_, b, _, _ := berNext(r)
		return pktPrintable(string(a)), ldapEscape(b)
	}
	switch tag {
	case 0xa0, 0xa1: // and, or
		op := "&"
		if tag == 0xa1 {
			op = "|"
		}
		var sb strings.Builder
		sb.WriteString("(" + op)
		for r := v; len(r) > 0; {
			t, sv, nr, ok := berNext(r)
			if !ok {
				break
			}
			sb.WriteString(ldapFilter(t, sv, depth+1))
			r = nr
		}
		sb.WriteString(")")
		return sb.String()
	case 0xa2: // not
		t, sv, _, ok := berNext(v)
		if !ok {
			return "(!?)"
		}
		return "(!" + ldapFilter(t, sv, depth+1) + ")"
	case 0xa3:
		a, b := pair()
		return "(" + a + "=" + b + ")"
	case 0xa5:
		a, b := pair()
		return "(" + a + ">=" + b + ")"
	case 0xa6:
		a, b := pair()
		return "(" + a + "<=" + b + ")"
	case 0xa8:
		a, b := pair()
		return "(" + a + "~=" + b + ")"
	case 0x87: // present
		return "(" + pktPrintable(string(v)) + "=*)"
	case 0xa4: // substrings
		_, a, r, ok := berNext(v)
		if !ok {
			return "(?)"
		}
		_, subs, _, _ := berNext(r)
		initial, final := "", ""
		var any []string
		for s := subs; len(s) > 0; {
			t, sv, ns, ok := berNext(s)
			if !ok {
				break
			}
			switch t {
			case 0x80:
				initial = ldapEscape(sv)
			case 0x81:
				any = append(any, ldapEscape(sv))
			case 0x82:
				final = ldapEscape(sv)
			}
			s = ns
		}
		mid := "*"
		if len(any) > 0 {
			mid = "*" + strings.Join(any, "*") + "*"
		}
		return "(" + pktPrintable(string(a)) + "=" + initial + mid + final + ")"
	case 0xa9: // extensibleMatch
		rule, typ, val, dnAttrs := "", "", "", false
		for s := v; len(s) > 0; {
			t, sv, ns, ok := berNext(s)
			if !ok {
				break
			}
			switch t {
			case 0x81:
				rule = pktPrintable(string(sv))
			case 0x82:
				typ = pktPrintable(string(sv))
			case 0x83:
				val = ldapEscape(sv)
			case 0x84:
				dnAttrs = len(sv) > 0 && sv[0] != 0
			}
			s = ns
		}
		out := "(" + typ
		if dnAttrs {
			out += ":dn"
		}
		if rule != "" {
			out += ":" + rule
		}
		return out + ":=" + val + ")"
	}
	return fmt.Sprintf("(filter-0x%02x)", tag)
}

// ldapEscape escapes an assertion value the RFC 4515 way.
func ldapEscape(b []byte) string {
	var sb strings.Builder
	for _, c := range b {
		switch {
		case c == '*' || c == '(' || c == ')' || c == '\\' || c == 0 || c < 0x20 || c == 0x7f:
			fmt.Fprintf(&sb, "\\%02x", c)
		default:
			sb.WriteByte(c)
		}
	}
	return sb.String()
}

// ldapAttrValues walks a PartialAttribute { type, vals SET OF value }, marking secret
// values, and returns the attribute name and value count.
func ldapAttrValues(p *pktPacket, msg, attr []byte) (string, int) {
	_, t, r, ok := berNext(attr)
	if !ok {
		return "?", 0
	}
	name := pktPrintable(string(t))
	_, vals, _, ok := berNext(r)
	if !ok {
		return name, 0
	}
	n := 0
	for v := vals; len(v) > 0; {
		_, sv, nv, ok := berNext(v)
		if !ok {
			break
		}
		n++
		if ldapSecretAttr(name) && len(sv) > 0 {
			pktMarkSecret(p, msg, berOffset(msg, sv), len(sv), "password", "LDAP")
		}
		v = nv
	}
	return name, n
}

func ldapModify(p *pktPacket, msg, val []byte, request func(string)) string {
	_, dnv, r, ok := berNext(val)
	if !ok {
		return "(truncated)"
	}
	dn := pktPrintable(string(dnv))
	_, changes, _, _ := berNext(r)
	var parts []string
	for ch := changes; len(ch) > 0; {
		_, c1, nch, ok := berNext(ch)
		if !ok {
			break
		}
		_, opv, cr, ok := berNext(c1)
		if ok {
			_, attr, _, _ := berNext(cr)
			name, _ := ldapAttrValues(p, msg, attr)
			op := map[int64]string{0: "add", 1: "delete", 2: "replace", 3: "increment"}[berInt(opv)]
			parts = append(parts, op+" "+name)
		}
		ch = nch
	}
	request("-- LDAP modify " + dn)
	return fmt.Sprintf("%q %s", dn, pktEllipsis(strings.Join(parts, ", "), 120))
}

func ldapAdd(p *pktPacket, msg, val []byte, request func(string)) string {
	_, dnv, r, ok := berNext(val)
	if !ok {
		return "(truncated)"
	}
	dn := pktPrintable(string(dnv))
	_, attrs, _, _ := berNext(r)
	var names []string
	for a := attrs; len(a) > 0; {
		_, av, na, ok := berNext(a)
		if !ok {
			break
		}
		name, _ := ldapAttrValues(p, msg, av)
		names = append(names, name)
		a = na
	}
	request("-- LDAP add " + dn)
	return fmt.Sprintf("%q attrs %s", dn, pktEllipsis(strings.Join(names, ","), 120))
}

func ldapModDN(p *pktPacket, val []byte, request func(string)) string {
	_, dnv, r, ok := berNext(val)
	if !ok {
		return "(truncated)"
	}
	_, rdn, r, _ := berNext(r)
	_, del, r, _ := berNext(r)
	dn := pktPrintable(string(dnv))
	out := fmt.Sprintf("%q → %q", dn, pktPrintable(string(rdn)))
	if t, sup, _, ok := berNext(r); ok && t == 0x80 {
		out += fmt.Sprintf(" under %q", pktPrintable(string(sup)))
	}
	if len(del) > 0 && del[0] != 0 {
		out += ", old RDN deleted"
	}
	request("-- LDAP modDN " + dn)
	return out
}

func ldapCompare(p *pktPacket, msg, val []byte, request func(string)) string {
	_, dnv, r, ok := berNext(val)
	if !ok {
		return "(truncated)"
	}
	dn := pktPrintable(string(dnv))
	_, ava, _, _ := berNext(r)
	_, a, ar, _ := berNext(ava)
	_, v, _, _ := berNext(ar)
	attr := pktPrintable(string(a))
	shown := ldapEscape(v)
	if ldapSecretAttr(attr) {
		shown = pktSecretText("password", len(v))
		pktMarkSecret(p, msg, berOffset(msg, v), len(v), "password", "LDAP")
	}
	request("-- LDAP compare " + dn)
	return fmt.Sprintf("%q (%s=%s)", dn, attr, shown)
}

func ldapExtendedRequest(p *pktPacket, lc *pktLDAPConn, id int64, msg, val []byte, request func(string)) string {
	oid, reqVal := "", []byte(nil)
	for r := val; len(r) > 0; {
		t, v, nr, ok := berNext(r)
		if !ok {
			break
		}
		switch t {
		case 0x80:
			oid = pktPrintable(string(v))
		case 0x81:
			reqVal = v
		}
		r = nr
	}
	name := ldapExtendedName(oid)
	request("-- LDAP extended " + name)
	out := name
	if name != oid {
		out += " (" + oid + ")"
	}
	switch oid {
	case "1.3.6.1.4.1.1466.20037":
		lc.startTLS = id
	case "1.3.6.1.4.1.4203.1.11.1":
		// PasswdModifyRequestValue ::= SEQUENCE { userIdentity [0], oldPasswd [1], newPasswd [2] }
		if _, seq, _, ok := berNext(reqVal); ok {
			for r := seq; len(r) > 0; {
				t, v, nr, ok := berNext(r)
				if !ok {
					break
				}
				switch t {
				case 0x80:
					out += fmt.Sprintf(" for %q", pktPrintable(string(v)))
				case 0x81, 0x82:
					pktMarkSecret(p, msg, berOffset(msg, v), len(v), "password", "LDAP")
				}
				r = nr
			}
		}
	}
	return out
}

// ldapResponse decodes an LDAPResult-bearing response.
func ldapResponse(p *pktPacket, c *pktConn, lc *pktLDAPConn, id int64, op byte, val []byte, ts time.Time) string {
	_, codev, r, ok := berNext(val)
	if !ok {
		return "(truncated)"
	}
	code := int(berInt(codev))
	_, matched, r, _ := berNext(r)
	_, diagv, r, _ := berNext(r)
	diag := pktPrintable(string(diagv))
	var respName, respValue []byte
	for len(r) > 0 {
		t, v, nr, ok := berNext(r)
		if !ok {
			break
		}
		switch t {
		case 0x8a:
			respName = v
		case 0x8b:
			respValue = v
		}
		r = nr
	}

	pd := lc.pending[id]
	ldapLag(p, pd, ts)
	total := 0.0
	if pd != nil {
		total = float64(ts.Sub(pd.ts).Microseconds()) / 1000
		if p.Query == "" {
			p.Query = pd.query
		}
		delete(lc.pending, id)
	}

	out := ldapResultName(code)
	if n, ok := ldapResultNames[code]; ok && code == 0 {
		out = n
	}
	if op == ldapSearchDone && pd != nil {
		unit := "entries"
		if pd.entries == 1 {
			unit = "entry"
		}
		out += fmt.Sprintf(", %d %s", pd.entries, unit)
		if pd.refs > 0 {
			out += fmt.Sprintf(", %d referral(s)", pd.refs)
		}
		// A login's user lookup that finds nobody: no user bind can follow, and the
		// database answers with the same text as for a wrong password.
		if code == 0 && pd.entries == 0 && strings.Contains(pd.query, "=") && !strings.Contains(strings.ToLower(pd.query), "objectclass=*") {
			p.Issues = append(p.Issues, "LDAP search found no entry for "+pktEllipsis(ldapQueryFilter(pd.query), 80)+
				" — the user is not in the directory under this base DN (referrals do not count); no user bind follows, and the database reports the same \"LDAP authentication failed\" as for a wrong password")
		}
	}
	if op == ldapExtendedResp {
		if len(respName) > 0 {
			out += " " + ldapExtendedName(pktPrintable(string(respName)))
		}
		if len(respValue) > 0 && pd != nil && pd.query == "-- LDAP extended whoami" {
			out += fmt.Sprintf(" → %q", pktPrintable(string(respValue)))
		}
		if id == lc.startTLS {
			lc.startTLS = -1
			if code == 0 {
				out += " — TLS starts, the rest of this connection is encrypted"
				c.tls = true
			}
		}
	}
	if diag != "" {
		out += ": " + pktEllipsis(diag, 160)
		if ad := ldapADSubcode(diag); ad != "" {
			out += " [" + ad + "]"
		}
	}
	if len(matched) > 0 && code == 32 {
		out += fmt.Sprintf(" (matched %q)", pktPrintable(string(matched)))
	}
	if pd != nil {
		out += fmt.Sprintf(" (%.1f ms)", total)
	}

	switch code {
	case 0, 5, 6, 14, 10:
		// success, compareFalse/True, saslBindInProgress, referral: answers, not failures
		p.Status = "Success"
		if code != 0 {
			p.Status = ldapResultName(code)
		}
	default:
		p.ErrCode = code
		p.Status = "Error " + ldapResultName(code)
		if diag != "" {
			p.Status += ": " + diag
		}
		c.stream.Errors++
		issue := "LDAP " + ldapResultName(code)
		note := ldapResultNote(code)
		if ad := ldapADSubcode(diag); ad != "" {
			note = strings.TrimSpace(note + " (" + ad + ")")
		}
		if note == "" && diag != "" {
			note = pktEllipsis(diag, 120)
		}
		if note != "" {
			issue += " — " + note
		}
		p.Issues = append(p.Issues, issue)
	}
	if pd != nil && total >= pktSlowResponseMS {
		p.Issues = append(p.Issues, fmt.Sprintf(
			"LDAP slow response — %s took %.0f ms; every database login that needs it waits as long", pd.op, total))
	}
	return out
}

// ldapFoldRefs folds a run of searchResRef lines into one: Active Directory answers a
// subtree search at the domain root with three (ForestDnsZones, DomainDnsZones,
// Configuration), on every login.
func ldapFoldRefs(infos []string) []string {
	var out []string
	for i := 0; i < len(infos); {
		if !strings.HasPrefix(infos[i], "searchResRef(") {
			out = append(out, infos[i])
			i++
			continue
		}
		j := i
		var uris []string
		for j < len(infos) && strings.HasPrefix(infos[j], "searchResRef(") {
			if k := strings.Index(infos[j], ") "); k > 0 {
				u := infos[j][k+2:]
				if s := strings.LastIndex(u, "/"); s > 0 && strings.HasPrefix(u, "ldap") {
					u = u[s+1:]
				}
				uris = append(uris, u)
			}
			j++
		}
		if j-i == 1 {
			out = append(out, infos[i])
		} else {
			head := infos[i][:strings.Index(infos[i], ")")+1]
			out = append(out, fmt.Sprintf("%d × %s (referrals: %s)", j-i, head, pktEllipsis(strings.Join(uris, "; "), 140)))
		}
		i = j
	}
	return out
}

// ldapQueryFilter is the filter part of a search's Query line.
func ldapQueryFilter(q string) string {
	if i := strings.Index(q, "("); i >= 0 {
		q = q[i:]
		if j := strings.Index(q, " attrs"); j > 0 {
			q = q[:j]
		}
		return q
	}
	return q
}
