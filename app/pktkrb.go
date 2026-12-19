package main

// pktkrb.go — Kerberos v5 (RFC 4120) for the Packet Inspector.
//
// A GSSAPI login (PostgreSQL's gss method, MongoDB's GSSAPI mechanism, MySQL's
// authentication_kerberos, an LDAP SASL/GSSAPI bind) starts with the client asking a
// KDC for tickets: AS-REQ/AS-REP for the ticket-granting ticket, TGS-REQ/TGS-REP for
// the service ticket. The tickets and authenticators are encrypted, but the envelope
// is not: who is asking (cname, realm), for which service (sname), with which
// encryption types, and — when it fails — a KRB-ERROR with a code that explains the
// database's generic "authentication failed": an unknown principal, a clock skew, a
// wrong password, an encryption type the KDC no longer allows.
//
// Port 88 over TCP carries each message after a 4-byte length; over UDP, one message
// per datagram. Port 464 (kpasswd) is named, not decoded.

import (
	"encoding/binary"
	"fmt"
	"strings"
	"time"
)

const (
	pktRoleKerberos = "kerberos"
	pktRoleKpasswd  = "kpasswd"

	krbPort     = 88
	kpasswdPort = 464
)

func pktKrbPort(port int) bool { return port == krbPort || port == kpasswdPort }

// Message types: the [APPLICATION n] tag of each message.
const (
	krbASReq    = 10
	krbASRep    = 11
	krbTGSReq   = 12
	krbTGSRep   = 13
	krbAPReq    = 14
	krbAPRep    = 15
	krbKRBError = 30
)

func krbMsgName(t int) string {
	switch t {
	case krbASReq:
		return "AS-REQ"
	case krbASRep:
		return "AS-REP"
	case krbTGSReq:
		return "TGS-REQ"
	case krbTGSRep:
		return "TGS-REP"
	case krbAPReq:
		return "AP-REQ"
	case krbAPRep:
		return "AP-REP"
	case krbKRBError:
		return "KRB-ERROR"
	case 20:
		return "KRB-SAFE"
	case 21:
		return "KRB-PRIV"
	case 22:
		return "KRB-CRED"
	}
	return ""
}

// krbEtypeNames are the encryption types (RFC 3961, 3962, 4757, 8009).
var krbEtypeNames = map[int]string{
	1: "des-cbc-crc", 2: "des-cbc-md4", 3: "des-cbc-md5", 5: "des3-cbc-md5", 7: "des3-cbc-sha1",
	16: "des3-cbc-sha1-kd", 17: "aes128-cts-hmac-sha1-96", 18: "aes256-cts-hmac-sha1-96",
	19: "aes128-cts-hmac-sha256-128", 20: "aes256-cts-hmac-sha384-192", 23: "rc4-hmac",
	24: "rc4-hmac-exp", 25: "camellia128-cts-cmac", 26: "camellia256-cts-cmac",
}

// krbEtypeWeak reports the types RFC 6649 and RFC 8429 deprecate: single DES, RC4,
// and triple DES.
func krbEtypeWeak(e int) bool {
	switch e {
	case 1, 2, 3, 5, 7, 16, 23, 24:
		return true
	}
	return false
}

func krbEtypeName(e int) string {
	if n, ok := krbEtypeNames[e]; ok {
		return n
	}
	return fmt.Sprintf("etype %d", e)
}

// krbErrorNames are the KRB-ERROR codes seen in practice.
var krbErrorNames = map[int]string{
	0: "KDC_ERR_NONE", 1: "KDC_ERR_NAME_EXP", 2: "KDC_ERR_SERVICE_EXP", 3: "KDC_ERR_BAD_PVNO",
	4: "KDC_ERR_C_OLD_MAST_KVNO", 5: "KDC_ERR_S_OLD_MAST_KVNO",
	6: "KDC_ERR_C_PRINCIPAL_UNKNOWN", 7: "KDC_ERR_S_PRINCIPAL_UNKNOWN",
	8: "KDC_ERR_PRINCIPAL_NOT_UNIQUE", 9: "KDC_ERR_NULL_KEY", 10: "KDC_ERR_CANNOT_POSTDATE",
	11: "KDC_ERR_NEVER_VALID", 12: "KDC_ERR_POLICY", 13: "KDC_ERR_BADOPTION",
	14: "KDC_ERR_ETYPE_NOSUPP", 15: "KDC_ERR_SUMTYPE_NOSUPP", 16: "KDC_ERR_PADATA_TYPE_NOSUPP",
	17: "KDC_ERR_TRTYPE_NOSUPP", 18: "KDC_ERR_CLIENT_REVOKED", 19: "KDC_ERR_SERVICE_REVOKED",
	20: "KDC_ERR_TGT_REVOKED", 21: "KDC_ERR_CLIENT_NOTYET", 22: "KDC_ERR_SERVICE_NOTYET",
	23: "KDC_ERR_KEY_EXPIRED", 24: "KDC_ERR_PREAUTH_FAILED", 25: "KDC_ERR_PREAUTH_REQUIRED",
	26: "KDC_ERR_SERVER_NOMATCH", 27: "KDC_ERR_MUST_USE_USER2USER",
	31: "KRB_AP_ERR_BAD_INTEGRITY", 32: "KRB_AP_ERR_TKT_EXPIRED", 33: "KRB_AP_ERR_TKT_NYV",
	34: "KRB_AP_ERR_REPEAT", 35: "KRB_AP_ERR_NOT_US", 36: "KRB_AP_ERR_BADMATCH",
	37: "KRB_AP_ERR_SKEW", 38: "KRB_AP_ERR_BADADDR", 39: "KRB_AP_ERR_BADVERSION",
	40: "KRB_AP_ERR_MSG_TYPE", 41: "KRB_AP_ERR_MODIFIED", 42: "KRB_AP_ERR_BADORDER",
	44: "KRB_AP_ERR_BADKEYVER", 45: "KRB_AP_ERR_NOKEY", 46: "KRB_AP_ERR_MUT_FAIL",
	47: "KRB_AP_ERR_BADDIRECTION", 48: "KRB_AP_ERR_METHOD", 49: "KRB_AP_ERR_BADSEQ",
	50: "KRB_AP_ERR_INAPP_CKSUM", 52: "KRB_ERR_RESPONSE_TOO_BIG", 60: "KRB_ERR_GENERIC",
	61: "KRB_ERR_FIELD_TOOLONG", 68: "KDC_ERR_WRONG_REALM",
}

func krbErrorName(code int) string {
	if n, ok := krbErrorNames[code]; ok {
		return fmt.Sprintf("%s (%d)", n, code)
	}
	return fmt.Sprintf("error %d", code)
}

func krbErrorNote(code int) string {
	switch code {
	case 6:
		return "the client principal does not exist in this realm — a typo in the user name, or the wrong realm"
	case 7:
		return "no such service principal — the database's SPN (e.g. postgres/host@REALM) is not registered, or the client used another host name than the one in the keytab"
	case 12:
		return "the KDC's policy refused the request"
	case 14:
		return "no encryption type in common — the client offers only types the KDC (or the principal's keys) do not allow"
	case 18:
		return "the client's credentials are revoked (account disabled or locked)"
	case 23:
		return "the password has expired"
	case 24:
		return "pre-authentication failed — wrong password (or an old keytab)"
	case 31:
		return "integrity check failed — the keytab or password does not match the KDC's key"
	case 32:
		return "the ticket has expired"
	case 37:
		return "the clocks of client and server differ by more than the allowed skew (5 minutes by default) — fix NTP"
	case 41:
		return "the message was modified or decrypted with the wrong key — the service's keytab does not match the KDC (key version or password changed)"
	case 44:
		return "the service's key version is not in its keytab"
	case 52:
		return "the reply is too big for UDP; the client retries the same request over TCP (normal with Active Directory, whose tickets carry a PAC)"
	case 68:
		return "wrong realm — the client asked the wrong KDC"
	}
	return ""
}

// ---------------------------------------------------------------- state

type pktKrbConn struct {
	pending   string
	pendingTS time.Time
	nonce     int64
	open      bool
}

func (c *pktConn) krbConn() *pktKrbConn {
	x := c.extState()
	if x.krb == nil {
		x.krb = &pktKrbConn{}
	}
	return x.krb
}

// pktKrbUDPState pairs datagrams: a request and its reply share the address pair.
type pktKrbUDPState struct {
	pending map[string]*pktKrbConn
}

func newPktKrbUDPState() *pktKrbUDPState {
	return &pktKrbUDPState{pending: map[string]*pktKrbConn{}}
}

// ---------------------------------------------------------------- decode

// pktKrbDecode reads Kerberos over TCP: a 4-byte big-endian length, then the message.
func pktKrbDecode(p *pktPacket, c *pktConn, dir *pktDirState, fromClient bool, payload []byte, ts time.Time) {
	p.Proto = "Kerberos"
	if c.role == pktRoleKpasswd {
		p.Proto = "Kerberos/kpasswd"
		p.Info = fmt.Sprintf("kpasswd (password change) message, %d bytes", len(payload))
		return
	}
	kc := c.krbConn()
	dir.buf = append(dir.buf, payload...)
	var infos []string
	for len(dir.buf) >= 4 {
		n := int(binary.BigEndian.Uint32(dir.buf) & 0x7fffffff)
		if n == 0 || n > 1<<20 {
			// Not a length: this is not the start of a message (or not Kerberos).
			dir.buf = nil
			p.Status = "Unsynchronised"
			break
		}
		if len(dir.buf) < 4+n {
			break
		}
		msg := dir.buf[4 : 4+n]
		dir.buf = dir.buf[4+n:]
		if s := krbMessage(p, kc, msg, fromClient, ts); s != "" {
			infos = append(infos, s)
			if fromClient {
				c.stream.Queries++
			} else if p.ErrCode != 0 {
				c.stream.Errors++
			}
		}
	}
	if len(dir.buf) == 0 {
		dir.buf = nil
	}
	switch {
	case len(infos) > 0:
		p.Info = strings.Join(infos, " | ")
	case len(dir.buf) > 0:
		p.Info = fmt.Sprintf("[continuation] %d bytes, %d buffered", len(payload), len(dir.buf))
	default:
		p.Info = fmt.Sprintf("Kerberos data, %d bytes", len(payload))
	}
}

// pktKrbUDPDecode reads one Kerberos datagram.
func pktKrbUDPDecode(p *pktPacket, b []byte, sp, dp int, ts time.Time, st *pktKrbUDPState) {
	p.Proto = "Kerberos"
	if sp == kpasswdPort || dp == kpasswdPort {
		p.Proto = "Kerberos/kpasswd"
		p.Info = fmt.Sprintf("kpasswd (password change) datagram, %d bytes", len(b))
		return
	}
	fromClient := dp == krbPort
	// The pair key is the client end and the KDC end, the same both ways.
	cli, kdc := p.Src, p.Dst
	if !fromClient {
		cli, kdc = p.Dst, p.Src
	}
	key := cli + "|" + kdc
	kc := st.pending[key]
	if kc == nil {
		kc = &pktKrbConn{}
		st.pending[key] = kc
	}
	p.Dir = "s2c"
	if fromClient {
		p.Dir = "c2s"
	}
	if s := krbMessage(p, kc, b, fromClient, ts); s != "" {
		p.Info = s
		return
	}
	p.Info = fmt.Sprintf("Kerberos datagram, %d bytes (not parsable)", len(b))
}

// krbFields splits a SEQUENCE body into its context-tagged [n] fields.
func krbFields(seq []byte) map[int][]byte {
	out := map[int][]byte{}
	for r := seq; len(r) > 0; {
		t, v, nr, ok := berNext(r)
		if !ok {
			break
		}
		if t&0xe0 == 0xa0 {
			out[int(t&0x1f)] = v
		}
		r = nr
	}
	return out
}

// krbInner unwraps an explicit tag's single inner TLV.
func krbInner(v []byte) (byte, []byte) {
	t, iv, _, ok := berNext(v)
	if !ok {
		return 0, nil
	}
	return t, iv
}

func krbIntField(f map[int][]byte, n int) (int64, bool) {
	v, ok := f[n]
	if !ok {
		return 0, false
	}
	t, iv := krbInner(v)
	if t != 0x02 {
		return 0, false
	}
	return berInt(iv), true
}

func krbStrField(f map[int][]byte, n int) string {
	v, ok := f[n]
	if !ok {
		return ""
	}
	_, iv := krbInner(v)
	return pktPrintable(string(iv))
}

// krbPrincipal renders a PrincipalName field: name-string components joined by '/'.
func krbPrincipal(f map[int][]byte, n int) string {
	v, ok := f[n]
	if !ok {
		return ""
	}
	_, seq := krbInner(v)
	pf := krbFields(seq)
	_, names := krbInner(pf[1])
	var parts []string
	for r := names; len(r) > 0; {
		_, s, nr, ok := berNext(r)
		if !ok {
			break
		}
		parts = append(parts, pktPrintable(string(s)))
		r = nr
	}
	return strings.Join(parts, "/")
}

func krbTime(f map[int][]byte, n int) (time.Time, bool) {
	s := krbStrField(f, n)
	t, err := time.Parse("20060102150405Z", s)
	return t, err == nil
}

// krbMessage decodes one Kerberos message and returns its Info line.
func krbMessage(p *pktPacket, kc *pktKrbConn, msg []byte, fromClient bool, ts time.Time) string {
	tag, body, _, ok := berNext(msg)
	if !ok || tag&0xe0 != 0x60 {
		return ""
	}
	mt := int(tag & 0x1f)
	name := krbMsgName(mt)
	if name == "" {
		return ""
	}
	st, seq, _, ok := berNext(body)
	if !ok || st != 0x30 {
		return ""
	}
	f := krbFields(seq)
	p.Command = name

	// Responses get the request's latency.
	lag := func() {
		if kc.open {
			p.LagMS = float64(ts.Sub(kc.pendingTS).Microseconds()) / 1000
			kc.open = false
			if p.LagMS >= pktSlowResponseMS {
				p.Issues = append(p.Issues, fmt.Sprintf(
					"Kerberos slow response — the KDC took %.0f ms to answer %s; every GSSAPI login waits as long", p.LagMS, kc.pending))
			}
		}
	}

	switch mt {
	case krbASReq, krbTGSReq:
		// KDC-REQ: pvno [1], msg-type [2], padata [3], req-body [4]
		_, rb := krbInner(f[4])
		bf := krbFields(rb)
		cname := krbPrincipal(bf, 1)
		realm := krbStrField(bf, 2)
		sname := krbPrincipal(bf, 3)
		nonce, _ := krbIntField(bf, 7)
		var etypes []string
		var weak []string
		if v, ok := bf[8]; ok {
			_, list := krbInner(v)
			for r := list; len(r) > 0; {
				t, ev, nr, ok := berNext(r)
				if !ok {
					break
				}
				if t == 0x02 {
					e := int(berInt(ev))
					etypes = append(etypes, krbEtypeName(e))
					if krbEtypeWeak(e) {
						weak = append(weak, krbEtypeName(e))
					}
				}
				r = nr
			}
		}
		kc.pending, kc.pendingTS, kc.open, kc.nonce = name, ts, true, nonce
		out := name
		if cname != "" {
			out += " " + cname + "@" + realm
			p.Query = "-- Kerberos " + name + " " + cname + "@" + realm
		} else if realm != "" {
			out += " realm " + realm
		}
		if sname != "" {
			out += " for " + sname
			if p.Query == "" {
				p.Query = "-- Kerberos " + name + " for " + sname
			}
		}
		if pa, ok := f[3]; ok && len(pa) > 0 {
			out += ", with pre-authentication"
		}
		if len(etypes) > 0 {
			out += ", etypes " + strings.Join(etypes, ",")
		}
		out += fmt.Sprintf(", nonce %d", nonce)
		if len(weak) > 0 {
			p.Issues = append(p.Issues, fmt.Sprintf(
				"Kerberos weak encryption type offered — %s (RFC 6649 / RFC 8429 deprecate DES, 3DES and RC4); remove it from the client's permitted_enctypes", strings.Join(weak, ", ")))
		}
		return out
	case krbASRep, krbTGSRep:
		// KDC-REP: pvno [0], msg-type [1], padata [2], crealm [3], cname [4], ticket [5], enc-part [6]
		lag()
		crealm := krbStrField(f, 3)
		cname := krbPrincipal(f, 4)
		out := name
		if cname != "" {
			out += " " + cname + "@" + crealm
		}
		// The ticket's service name, and the enc-part's encryption type.
		if v, ok := f[5]; ok {
			_, tk := krbInner(v) // Ticket ::= [APPLICATION 1] SEQUENCE
			_, tseq, _, ok := berNext(tk)
			if ok {
				tf := krbFields(tseq)
				if sn := krbPrincipal(tf, 2); sn != "" {
					out += ", ticket for " + sn + "@" + krbStrField(tf, 1)
				}
				out += krbTicketTag(tf)
			}
		}
		if v, ok := f[6]; ok {
			_, ep := krbInner(v)
			ef := krbFields(ep)
			if e, ok := krbIntField(ef, 0); ok {
				out += ", enc-part " + krbEtypeName(int(e))
				if krbEtypeWeak(int(e)) {
					p.Issues = append(p.Issues, fmt.Sprintf(
						"Kerberos weak encryption type used — the KDC answered with %s; the principal still has a DES/3DES/RC4 key", krbEtypeName(int(e))))
				}
			}
		}
		p.Status = "Success"
		return out
	case krbAPReq:
		// AP-REQ: pvno [0], msg-type [1], ap-options [2], ticket [3], authenticator [4]
		kc.pending, kc.pendingTS, kc.open = name, ts, true
		out := name
		if v, ok := f[3]; ok {
			_, tk := krbInner(v)
			if _, tseq, _, ok := berNext(tk); ok {
				tf := krbFields(tseq)
				if sn := krbPrincipal(tf, 2); sn != "" {
					out += " for " + sn + "@" + krbStrField(tf, 1)
				}
				out += krbTicketTag(tf)
			}
		}
		return out
	case krbAPRep:
		lag()
		p.Status = "Success"
		return name + " — mutual authentication"
	case krbKRBError:
		lag()
		// KRB-ERROR: ctime [2], cusec [3], stime [4], susec [5], error-code [6],
		// crealm [7], cname [8], realm [9], sname [10], e-text [11], e-data [12]
		code64, _ := krbIntField(f, 6)
		code := int(code64)
		cname := krbPrincipal(f, 8)
		crealm := krbStrField(f, 7)
		realm := krbStrField(f, 9)
		sname := krbPrincipal(f, 10)
		etext := krbStrField(f, 11)
		out := name + " " + krbErrorName(code)
		if cname != "" {
			if crealm == "" {
				crealm = realm
			}
			out += " for " + cname + "@" + crealm
		}
		if sname != "" {
			out += ", service " + sname + "@" + realm
		}
		if etext != "" {
			out += ": " + pktEllipsis(etext, 120)
		}
		skew := ""
		if code == 37 {
			st, ok1 := krbTime(f, 4)
			ct, ok2 := krbTime(f, 2)
			if ok1 && ok2 {
				d := st.Sub(ct)
				if d < 0 {
					d = -d
				}
				skew = fmt.Sprintf("; the clocks differ by %s (client %s, KDC %s)", d.Round(time.Second),
					ct.Format("15:04:05"), st.Format("15:04:05"))
				out += fmt.Sprintf(" — clock difference %s", d.Round(time.Second))
			}
		}
		if code == 25 {
			// The normal first step of an AS exchange: the KDC asks for
			// pre-authentication, the client retries with it.
			p.Status = "Pre-authentication required (normal first step)"
			return out + " — the normal first step; the client retries with pre-authentication"
		}
		if code == 52 {
			// Not a failure either: the answer (an AD ticket with its PAC) does not fit
			// a datagram, and every client retries the same request over TCP at once.
			p.Status = "Retry over TCP (normal)"
			return out + " — normal: the reply does not fit UDP, the client retries the same request over TCP"
		}
		p.ErrCode = code
		p.Status = "Error " + krbErrorName(code)
		issue := "Kerberos " + krbErrorName(code)
		if note := krbErrorNote(code); note != "" {
			issue += " — " + note + skew
		} else if skew != "" {
			issue += " —" + skew[1:]
		}
		p.Issues = append(p.Issues, issue)
		return out
	}
	return name
}

// krbTicketTag is ", ticket <etype> #<fingerprint>" for a Ticket's fields: the
// encryption type of its enc-part and a short hash of the enc-part's cipher bytes.
//
// The cipher bytes are what makes a service ticket recognisable wherever it travels:
// the KDC returns them in the TGS-REP, and the client hands the very same bytes to the
// service in every AP-REQ that uses the ticket (a cached ticket included). So the
// fingerprint is an exact key between a TGS-REP, which names the user in clear, and a
// database login whose GSS token does not (pktchain_pg.go). The hash is of encrypted
// bytes, so it reveals nothing; the bytes themselves are never shown.
func krbTicketTag(tf map[int][]byte) string {
	v, ok := tf[3]
	if !ok {
		return ""
	}
	_, ep := krbInner(v)
	ef := krbFields(ep)
	out := ""
	if e, ok := krbIntField(ef, 0); ok {
		out = ", ticket " + krbEtypeName(int(e))
	}
	if cv, ok := ef[2]; ok {
		if _, cipher := krbInner(cv); len(cipher) > 0 {
			out += " #" + krbFingerprint(cipher)
		}
	}
	return out
}

// krbFingerprint is 8 hex digits of FNV-1a over b.
func krbFingerprint(b []byte) string {
	h := uint64(14695981039346656037)
	for _, c := range b {
		h ^= uint64(c)
		h *= 1099511628211
	}
	return fmt.Sprintf("%08x", uint32(h^(h>>32)))
}

// krbTicketKey pulls the "#<fingerprint>" out of a decoded Info line, "" when none.
func krbTicketKey(info string) string {
	i := strings.Index(info, " #")
	if i < 0 || !strings.Contains(info[:i], "ticket") {
		return ""
	}
	k := info[i+2:]
	if len(k) < 8 {
		return ""
	}
	k = k[:8]
	for _, c := range k {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return ""
		}
	}
	return k
}

// krbGSSOID is the DER of the Kerberos V5 GSS-API mechanism, 1.2.840.113554.1.2.2.
var krbGSSOID = []byte{0x06, 0x09, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x12, 0x01, 0x02, 0x02}

// krbGSSToken decodes a GSS-API context token as PostgreSQL carries it (GSSENC packets
// and the GSSResponse / AuthenticationGSSContinue messages): RFC 2743's
// InitialContextToken header ([APPLICATION 0] with the mechanism OID), then RFC 1964's
// two-byte token id (01 00 AP-REQ, 02 00 AP-REP, 03 00 KRB-ERROR), then the Kerberos
// message. It returns "" when the bytes are not such a token.
func krbGSSToken(p *pktPacket, kc *pktKrbConn, tok []byte, fromClient bool, ts time.Time) string {
	if len(tok) < 2 || tok[0] != 0x60 {
		return ""
	}
	_, hdr, n, need, bad := berHeader(tok)
	if bad || need || hdr+n > len(tok) {
		return ""
	}
	in := tok[hdr : hdr+n]
	if len(in) >= len(krbGSSOID) && string(in[:len(krbGSSOID)]) == string(krbGSSOID) {
		in = in[len(krbGSSOID):]
	} else if len(in) > 2 && in[0] == 0x06 {
		// Another mechanism (SPNEGO: 1.3.6.1.5.5.2) — named, not decoded.
		return fmt.Sprintf("GSS-API token, mechanism other than Kerberos (%d bytes)", len(tok))
	} else {
		return ""
	}
	if len(in) < 2 {
		return ""
	}
	cmd := p.Command
	out := krbMessage(p, kc, in[2:], fromClient, ts)
	if out == "" {
		p.Command = cmd
		return ""
	}
	return "GSS-API Kerberos " + out
}
