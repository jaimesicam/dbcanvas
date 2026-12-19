package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------- BER builders

// berTLV encodes one TLV with a definite length.
func berTLV(tag byte, parts ...[]byte) []byte {
	var v []byte
	for _, p := range parts {
		v = append(v, p...)
	}
	out := []byte{tag}
	switch n := len(v); {
	case n < 0x80:
		out = append(out, byte(n))
	case n < 0x100:
		out = append(out, 0x81, byte(n))
	default:
		out = append(out, 0x82, byte(n>>8), byte(n))
	}
	return append(out, v...)
}

func berIntV(tag byte, v int64) []byte {
	var b []byte
	for {
		b = append([]byte{byte(v)}, b...)
		v >>= 8
		if (v == 0 && b[0]&0x80 == 0) || (v == -1 && b[0]&0x80 != 0) {
			break
		}
	}
	return berTLV(tag, b)
}

func berStr(tag byte, s string) []byte { return berTLV(tag, []byte(s)) }

func ldapMsg(id int64, op []byte) []byte { return berTLV(0x30, berIntV(0x02, id), op) }

func ldapBindSimple(id int64, dn, pw string) []byte {
	return ldapMsg(id, berTLV(ldapBindReq, berIntV(0x02, 3), berStr(0x04, dn), berStr(0x80, pw)))
}

func ldapResult(id int64, op byte, code int64, diag string) []byte {
	return ldapMsg(id, berTLV(op, berIntV(0x0a, code), berStr(0x04, ""), berStr(0x04, diag)))
}

func ldapEq(attr, val string) []byte {
	return berTLV(0xa3, berStr(0x04, attr), berStr(0x04, val))
}

func ldapSearchMsg(id int64, base string, scope int64, filter []byte, attrs ...string) []byte {
	var al []byte
	for _, a := range attrs {
		al = append(al, berStr(0x04, a)...)
	}
	return ldapMsg(id, berTLV(ldapSearchReq,
		berStr(0x04, base), berIntV(0x0a, scope), berIntV(0x0a, 0),
		berIntV(0x02, 0), berIntV(0x02, 0), berTLV(0x01, []byte{0}),
		filter, berTLV(0x30, al)))
}

const ldapCli, ldapSrv = "10.0.0.20", "10.0.0.2"

func ldapC2S(seq, ack uint32, flags uint8, payload []byte) []byte {
	return ethIPv4TCP(ldapCli, ldapSrv, 51000, 389, seq, ack, flags, 64240, payload)
}
func ldapS2C(seq, ack uint32, flags uint8, payload []byte) []byte {
	return ethIPv4TCP(ldapSrv, ldapCli, 389, 51000, seq, ack, flags, 64240, payload)
}

// ldapSession is a connection whose SYN is in the capture.
type ldapSession struct {
	b          *pcapBuilder
	cseq, sseq uint32
	at         time.Duration
}

func newLDAPSession(b *pcapBuilder, withSyn bool) *ldapSession {
	s := &ldapSession{b: b, cseq: 1000, sseq: 9000}
	if withSyn {
		b.frame(0, ldapC2S(s.cseq, 0, tcpSYN, nil))
		s.cseq++
		b.frame(time.Millisecond, ldapS2C(s.sseq, s.cseq, tcpSYN|tcpACK, nil))
		s.sseq++
		s.at = time.Millisecond
	}
	return s
}

func (s *ldapSession) send(after time.Duration, payload []byte) {
	s.at += after
	s.b.frame(s.at, ldapC2S(s.cseq, s.sseq, tcpACK|tcpPSH, payload))
	s.cseq += uint32(len(payload))
}

func (s *ldapSession) recv(after time.Duration, payload []byte) {
	s.at += after
	s.b.frame(s.at, ldapS2C(s.sseq, s.cseq, tcpACK|tcpPSH, payload))
	s.sseq += uint32(len(payload))
}

func decodeAny(t *testing.T, buf []byte) *pktDecoded {
	t.Helper()
	d, err := pktDecode(buf, pktDecodeOpts{ServerPort: 3306})
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return d
}

// pktFrameOf returns the raw frame bytes of a decoded packet.
func pktFrameOf(buf []byte, p *pktPacket) []byte { return buf[p.off : p.off+p.cap] }

// pktSecretBytes returns the unmasked bytes of each marked secret range.
func pktSecretBytes(buf []byte, p *pktPacket) [][]byte {
	frame := pktFrameOf(buf, p)
	var out [][]byte
	for _, r := range p.secretRanges {
		out = append(out, append([]byte(nil), frame[r.off:r.off+r.n]...))
	}
	return out
}

func pktTextFields(p *pktPacket) string {
	return strings.Join(append([]string{p.Info, p.Query, p.Status, p.Command}, p.Issues...), "\n")
}

// ---------------------------------------------------------------- synthetic

func TestLDAPBindSearchAndSecrets(t *testing.T) {
	b := newPcap(pktLinkEther)
	s := newLDAPSession(b, true)
	const pw = "S3cret-pass!x"
	s.send(time.Millisecond, ldapBindSimple(1, "uid=alice,ou=People,dc=example,dc=net", pw))
	s.recv(150*time.Millisecond, ldapResult(1, ldapBindResp, 0, ""))
	filter := berTLV(0xa0,
		ldapEq("objectClass", "posixGroup"),
		ldapEq("memberUid", "alice"),
		berTLV(0xa2, berStr(0x87, "nsAccountLock")),
		berTLV(0xa4, berStr(0x04, "cn"), berTLV(0x30, berStr(0x80, "adm"), berStr(0x81, "in"), berStr(0x82, "s"))),
		berTLV(0xa5, berStr(0x04, "uidNumber"), berStr(0x04, "1000")),
		ldapEq("description", "a*b(c)"),
		berTLV(0xa9, berStr(0x81, "1.2.840.113556.1.4.1941"), berStr(0x82, "memberOf"), berStr(0x83, "cn=x"), berTLV(0x84, []byte{0xff})))
	s.send(time.Millisecond, ldapSearchMsg(2, "dc=example,dc=net", 2, filter, "cn", "gidNumber"))
	s.recv(time.Millisecond, ldapMsg(2, berTLV(ldapSearchEntry, berStr(0x04, "cn=admins,ou=Groups,dc=example,dc=net"), berTLV(0x30))))
	s.recv(0, ldapResult(2, ldapSearchDone, 0, ""))
	s.send(time.Millisecond, ldapMsg(3, berTLV(ldapUnbindReq)))
	d := decodeAny(t, b.buf)

	bind := packetNo(d, 3)
	if bind.Proto != "LDAP" || !strings.Contains(bind.Info, `bindRequest(1) "uid=alice,ou=People,dc=example,dc=net" simple`) {
		t.Fatalf("bind: %s %q", bind.Proto, bind.Info)
	}
	if strings.Contains(pktTextFields(bind), pw) {
		t.Errorf("password leaked into text: %q", pktTextFields(bind))
	}
	if len(bind.Secrets) != 1 || bind.Secrets[0] != (pktSecret{Kind: "password", Proto: "LDAP", Bytes: len(pw), Who: "uid=alice,ou=People,dc=example,dc=net"}) {
		t.Errorf("secrets = %+v", bind.Secrets)
	}
	if got := pktSecretBytes(b.buf, bind); len(got) != 1 || string(got[0]) != pw {
		t.Errorf("secret range = %q, want the password", got)
	}
	masked := pktMaskFrame(pktFrameOf(b.buf, bind), bind)
	if bytes.Contains(masked, []byte(pw)) || !bytes.Contains(masked, bytes.Repeat([]byte{'*'}, len(pw))) {
		t.Errorf("mask did not hide the password")
	}
	if bytes.Contains(pktFrameOf(b.buf, bind), bytes.Repeat([]byte{'*'}, len(pw))) {
		t.Errorf("pktMaskFrame wrote into the capture buffer")
	}
	if !bind.hasIssue("LDAP simple bind without TLS") {
		t.Errorf("no cleartext-bind issue: %v", bind.Issues)
	}

	resp := packetNo(d, 4)
	if resp.LagMS < 149 || resp.LagMS > 151 || !strings.Contains(resp.Info, "bindResponse(1) success") {
		t.Errorf("bind response lag %.1f info %q", resp.LagMS, resp.Info)
	}
	if !resp.hasIssue("LDAP slow response") {
		t.Errorf("150 ms bind not flagged slow: %v", resp.Issues)
	}

	want := `(&(objectClass=posixGroup)(memberUid=alice)(!(nsAccountLock=*))(cn=adm*in*s)(uidNumber>=1000)(description=a\2ab\28c\29)(memberOf:dn:1.2.840.113556.1.4.1941:=cn=x))`
	search := packetNo(d, 5)
	if search.Query != want {
		t.Errorf("filter\n got %s\nwant %s", search.Query, want)
	}
	if !strings.Contains(search.Info, `"dc=example,dc=net" sub`) || !strings.Contains(search.Info, "attrs cn,gidNumber") {
		t.Errorf("search info %q", search.Info)
	}
	if e := packetNo(d, 6); !strings.Contains(e.Info, `searchResEntry(2) "cn=admins,ou=Groups,dc=example,dc=net"`) {
		t.Errorf("entry %q", e.Info)
	}
	if done := packetNo(d, 7); !strings.Contains(done.Info, "searchResDone(2) success, 1 entry") || done.Query != want {
		t.Errorf("done %q / %q", done.Info, done.Query)
	}
	if u := packetNo(d, 8); !strings.Contains(u.Info, "unbindRequest(3)") {
		t.Errorf("unbind %q", u.Info)
	}
	if st := d.Streams[0]; st.RoleLabel != "LDAP" || st.User != "uid=alice,ou=People,dc=example,dc=net" {
		t.Errorf("stream %+v", st)
	}
}

func TestLDAPResultCodesAndADSubcodes(t *testing.T) {
	b := newPcap(pktLinkEther)
	s := newLDAPSession(b, true)
	s.send(time.Millisecond, ldapBindSimple(1, "CN=svc,DC=corp,DC=local", "wrong"))
	s.recv(time.Millisecond, ldapResult(1, ldapBindResp, 49,
		"80090308: LdapErr: DSID-0C09042A, comment: AcceptSecurityContext error, data 52e, v4563"))
	s.send(time.Millisecond, ldapMsg(2, berTLV(ldapDelReq, []byte("cn=x,dc=corp,dc=local"))))
	s.recv(time.Millisecond, ldapResult(2, ldapDelResp, 50, ""))
	s.send(time.Millisecond, ldapBindSimple(3, "", ""))
	s.recv(time.Millisecond, ldapResult(3, ldapBindResp, 0, ""))
	s.send(time.Millisecond, ldapSearchMsg(4, "ou=nope,dc=corp,dc=local", 1, berStr(0x87, "objectClass")))
	s.recv(time.Millisecond, ldapResult(4, ldapSearchDone, 32, ""))
	d := decodeAny(t, b.buf)

	r49 := packetNo(d, 4)
	if r49.ErrCode != 49 || !strings.Contains(r49.Info, "invalidCredentials (49)") ||
		!strings.Contains(r49.Info, "AD data 52e = invalid credentials") {
		t.Errorf("49: %d %q", r49.ErrCode, r49.Info)
	}
	if !r49.hasIssue("LDAP invalidCredentials (49)") || pktIssueKind(r49.Issues[0]) != "LDAP invalidCredentials (49)" {
		t.Errorf("49 issue %v", r49.Issues)
	}
	if r := packetNo(d, 6); r.ErrCode != 50 || !r.hasIssue("LDAP insufficientAccessRights (50)") {
		t.Errorf("50: %q %v", r.Info, r.Issues)
	}
	if r := packetNo(d, 7); !r.hasIssue("LDAP anonymous bind") || r.hasIssue("LDAP simple bind without TLS") {
		t.Errorf("anonymous: %v", r.Issues)
	}
	if r := packetNo(d, 10); r.ErrCode != 32 || !strings.Contains(r.Info, "noSuchObject (32)") || r.Query != "(objectClass=*)" {
		t.Errorf("32: %q %q", r.Info, r.Query)
	}
	if d.Streams[0].Errors != 3 {
		t.Errorf("stream errors = %d, want 3", d.Streams[0].Errors)
	}
}

// A pooled connection predates the capture: the first frame starts inside a message
// (the tail of a search entry), then whole messages follow.
func TestLDAPJoinsMidStream(t *testing.T) {
	b := newPcap(pktLinkEther)
	s := newLDAPSession(b, false)
	entry := ldapMsg(7, berTLV(ldapSearchEntry, berStr(0x04, "uid=bob,ou=People,dc=example,dc=net"),
		berTLV(0x30, berTLV(0x30, berStr(0x04, "cn"), berTLV(0x31, berStr(0x04, "Bob"))))))
	done := ldapResult(7, ldapSearchDone, 0, "")
	tail := entry[9:]
	s.recv(0, append(append([]byte{}, tail...), done...))
	s.send(time.Millisecond, ldapMsg(8, berTLV(ldapUnbindReq)))
	// and a frame that is all garbage: no boundary inside it
	s.recv(time.Millisecond, []byte{0x04, 0x03, 'a', 'b', 'c'})
	d := decodeAny(t, b.buf)

	first := packetNo(d, 1)
	if !strings.Contains(first.Info, "searchResDone(7) success") || !strings.Contains(first.Info, "joined mid-connection") {
		t.Errorf("resync: %q", first.Info)
	}
	if u := packetNo(d, 2); !strings.Contains(u.Info, "unbindRequest(8)") {
		t.Errorf("unbind: %q", u.Info)
	}
	if g := packetNo(d, 3); g.Status != "Unsynchronised" {
		t.Errorf("garbage: %q %q", g.Status, g.Info)
	}
}

// A message split across segments is buffered per direction, and a password in the
// second segment is placed and masked there.
func TestLDAPMessageSpanningFrames(t *testing.T) {
	b := newPcap(pktLinkEther)
	s := newLDAPSession(b, true)
	const pw = "split-across-frames"
	msg := ldapBindSimple(1, "cn=admin,dc=example,dc=net", pw)
	s.send(time.Millisecond, msg[:12])
	s.send(time.Millisecond, msg[12:])
	s.recv(time.Millisecond, ldapResult(1, ldapBindResp, 0, ""))
	d := decodeAny(t, b.buf)
	if p := packetNo(d, 3); !strings.Contains(p.Info, "[continuation]") {
		t.Errorf("first half: %q", p.Info)
	}
	p := packetNo(d, 4)
	if !strings.Contains(p.Info, `bindRequest(1) "cn=admin,dc=example,dc=net"`) {
		t.Fatalf("second half: %q", p.Info)
	}
	if got := pktSecretBytes(b.buf, p); len(got) != 1 || string(got[0]) != pw {
		t.Errorf("secret placed at %q", got)
	}
	if bytes.Contains(pktMaskFrame(pktFrameOf(b.buf, p), p), []byte(pw)) {
		t.Errorf("password visible in masked frame")
	}
}

func TestLDAPStartTLSAndExtended(t *testing.T) {
	b := newPcap(pktLinkEther)
	s := newLDAPSession(b, true)
	s.send(time.Millisecond, ldapMsg(1, berTLV(ldapExtendedReq, berStr(0x80, "1.3.6.1.4.1.4203.1.11.3"))))
	s.recv(time.Millisecond, ldapMsg(1, berTLV(ldapExtendedResp, berIntV(0x0a, 0), berStr(0x04, ""), berStr(0x04, ""),
		berStr(0x8b, "dn:cn=admin,dc=example,dc=net"))))
	s.send(time.Millisecond, ldapMsg(2, berTLV(ldapExtendedReq, berStr(0x80, "1.3.6.1.4.1.1466.20037"))))
	s.recv(time.Millisecond, ldapMsg(2, berTLV(ldapExtendedResp, berIntV(0x0a, 0), berStr(0x04, ""), berStr(0x04, ""))))
	s.send(time.Millisecond, tlsRecord(22, tlsHandshakeMsg(1, tlsClientHelloBody("ldap.example.net", nil, 0x0304, 0x0303))))
	d := decodeAny(t, b.buf)
	if p := packetNo(d, 3); !strings.Contains(p.Info, "extendedRequest(1) whoami") {
		t.Errorf("whoami: %q", p.Info)
	}
	if p := packetNo(d, 4); !strings.Contains(p.Info, `→ "dn:cn=admin,dc=example,dc=net"`) {
		t.Errorf("whoami resp: %q", p.Info)
	}
	if p := packetNo(d, 6); !strings.Contains(p.Info, "TLS starts") {
		t.Errorf("starttls resp: %q", p.Info)
	}
	p := packetNo(d, 7)
	if p.Proto != "TLS" || !strings.Contains(p.Info, "SNI ldap.example.net") {
		t.Errorf("after StartTLS: %s %q", p.Proto, p.Info)
	}
	if !d.Streams[0].TLS {
		t.Errorf("stream not marked TLS")
	}
}

func TestLDAPRolesAndLabels(t *testing.T) {
	in := map[int]string{3306: pktRoleMySQL, 389: pktRoleMySQL}
	out := pktWithDirectoryRoles(in)
	if out[389] != pktRoleMySQL {
		t.Errorf("a declared role was overridden")
	}
	if out[636] != pktRoleLDAPS || out[3268] != pktRoleLDAP || out[3269] != pktRoleLDAPS || out[88] != pktRoleKerberos || out[464] != pktRoleKpasswd {
		t.Errorf("roles %v", out)
	}
	if len(in) != 2 {
		t.Errorf("input map modified")
	}
	for role, want := range map[string]string{pktRoleLDAP: "LDAP", pktRoleLDAPS: "LDAPS", pktRoleKerberos: "Kerberos"} {
		if got := pktRoleAnyLabel(role); got != want {
			t.Errorf("label(%s) = %q, want %q", role, got, want)
		}
		if pktDirectoryRoleDescription(role) == "" {
			t.Errorf("no description for %s", role)
		}
	}
	// Every engine's defaults decode LDAP on 389 for an upload.
	for _, engine := range []string{pktEngineMySQL, pktEnginePostgres, pktEngineMongoDB, pktEngineValkey} {
		b := newPcap(pktLinkEther)
		s := newLDAPSession(b, true)
		s.send(time.Millisecond, ldapBindSimple(1, "cn=a", "b"))
		d, err := pktDecode(b.buf, pktDecodeOpts{Engine: engine})
		if err != nil {
			t.Fatal(err)
		}
		if p := packetNo(d, 3); p.Proto != "LDAP" {
			t.Errorf("%s: %s %q", engine, p.Proto, p.Info)
		}
	}
}

// LDAPS is TLS from the first byte; an alert is described.
func TestLDAPSHandshake(t *testing.T) {
	b := newPcap(pktLinkEther)
	mk := func(src, dst string, sp, dp int, seq uint32, payload []byte) []byte {
		return ethIPv4TCP(src, dst, sp, dp, seq, 1, tcpACK|tcpPSH, 64240, payload)
	}
	b.frame(0, mk(ldapCli, ldapSrv, 51001, 636, 1, tlsRecord(22, tlsHandshakeMsg(1, tlsClientHelloBody("dir.example.net", []string{"ldap"}, 0x0303)))))
	b.frame(time.Millisecond, mk(ldapSrv, ldapCli, 636, 51001, 1, tlsRecord(21, []byte{2, 48})))
	d := decodeAny(t, b.buf)
	if p := packetNo(d, 1); p.Proto != "TLS" || !strings.Contains(p.Info, "SNI dir.example.net") || d.Streams[0].RoleLabel != "LDAPS" {
		t.Errorf("ldaps hello: %s %q %s", p.Proto, p.Info, d.Streams[0].RoleLabel)
	}
	p := packetNo(d, 2)
	if !strings.Contains(p.Info, "Alert: fatal unknown_ca") || !p.hasIssue("TLS alert") || pktIssueKind(p.Issues[0]) != "TLS alert" {
		t.Errorf("alert: %q %v", p.Info, p.Issues)
	}
}

// ---------------------------------------------------------------- lab captures

const ldapLabDir = "testdata/packets-lab/mysql-ldap/"

func readLab(t *testing.T, name string) []byte {
	t.Helper()
	buf, err := os.ReadFile(ldapLabDir + name)
	if err != nil {
		t.Skipf("lab capture missing: %v", err)
	}
	return buf
}

const (
	labAdminDN = "cn=admin,dc=example,dc=net"
	labUserDN  = "uid=testuser01,ou=People,dc=example,dc=net"
	labGroups  = "(|(&(objectClass=posixGroup)(memberUid=testuser01))(&(objectClass=group)(member=uid=testuser01,ou=People,dc=example,dc=net)))"
)

// labCheckSecrets asserts that every marked secret is absent from every text field of
// the capture and from the masked hex dumps, and returns the secrets by size.
func labCheckSecrets(t *testing.T, name string, buf []byte, d *pktDecoded) map[int]int {
	t.Helper()
	var secrets [][]byte
	sizes := map[int]int{}
	for i := range d.Packets {
		p := &d.Packets[i]
		for _, s := range p.Secrets {
			if s.Kind == "password" {
				sizes[s.Bytes]++
			}
		}
		for j, sb := range pktSecretBytes(buf, p) {
			// The lab fixtures have their passwords overwritten with '*' already; a masked
			// one cannot leak, and its stars would match the masked dump itself.
			if p.Secrets[j].Kind == "password" && bytes.Count(sb, []byte{'*'}) != len(sb) {
				secrets = append(secrets, sb)
			}
			if len(sb) != p.Secrets[j].Bytes {
				t.Errorf("%s #%d: secret range %d bytes, declared %d", name, p.No, len(sb), p.Secrets[j].Bytes)
			}
		}
	}
	for _, sec := range secrets {
		for i := range d.Packets {
			p := &d.Packets[i]
			if strings.Contains(pktTextFields(p), string(sec)) {
				t.Errorf("%s #%d: password in text fields", name, p.No)
			}
			masked := pktMaskFrame(pktFrameOf(buf, p), p)
			if bytes.Contains(masked, sec) {
				t.Errorf("%s #%d: password in masked frame", name, p.No)
			}
			if strings.Contains(pktHexDump(masked), string(sec)) {
				t.Errorf("%s #%d: password in the masked hex dump", name, p.No)
			}
		}
	}
	return sizes
}

func labFind(d *pktDecoded, pred func(p *pktPacket) bool) []*pktPacket {
	var out []*pktPacket
	for i := range d.Packets {
		if pred(&d.Packets[i]) {
			out = append(out, &d.Packets[i])
		}
	}
	return out
}

func TestLDAPLabLoginCaptures(t *testing.T) {
	for _, name := range []string{"login-server-ps-01.cap", "login-directory-intranet-01.cap", "slow-server-ps-01.cap", "slow-directory-intranet-01.cap"} {
		t.Run(name, func(t *testing.T) {
			buf := readLab(t, name)
			d := decodeAny(t, buf)
			binds := labFind(d, func(p *pktPacket) bool { return p.Command == "bindRequest" })
			var adminBind, userBind bool
			for _, p := range binds {
				adminBind = adminBind || strings.Contains(p.Info, `"`+labAdminDN+`" simple`)
				userBind = userBind || strings.Contains(p.Info, `"`+labUserDN+`" simple`)
				if !p.hasIssue("LDAP simple bind without TLS") {
					t.Errorf("#%d bind without the cleartext issue: %v", p.No, p.Issues)
				}
			}
			if !adminBind || !userBind {
				t.Errorf("bind DNs not found (admin %v user %v)", adminBind, userBind)
			}
			if len(labFind(d, func(p *pktPacket) bool { return p.Command == "searchRequest" && p.Query == "(uid=testuser01)" })) == 0 {
				t.Errorf("no search with filter (uid=testuser01)")
			}
			if len(labFind(d, func(p *pktPacket) bool { return p.Command == "searchRequest" && p.Query == labGroups })) == 0 {
				t.Errorf("no group search with filter %s", labGroups)
			}
			if len(labFind(d, func(p *pktPacket) bool { return strings.Contains(p.Info, "unbindRequest") })) == 0 {
				t.Errorf("the pooled connection's unbind was not decoded")
			}
			sizes := labCheckSecrets(t, name, buf, d)
			if sizes[13] == 0 || sizes[17] == 0 {
				t.Errorf("password sizes %v: want testuser01's 13 and cn=admin's 17", sizes)
			}
			// The admin bind's password is 17 bytes, the user's 13.
			for _, p := range binds {
				if len(p.Secrets) != 1 {
					t.Errorf("#%d bind secrets %+v", p.No, p.Secrets)
					continue
				}
				if strings.Contains(p.Info, labAdminDN) && p.Secrets[0].Bytes != 17 {
					t.Errorf("#%d admin password %d bytes", p.No, p.Secrets[0].Bytes)
				}
			}

			t0 := d.Packets[0].TSUnix
			bindResps := labFind(d, func(p *pktPacket) bool { return p.Command == "bindResponse" })
			if len(bindResps) == 0 {
				t.Fatal("no bind responses")
			}
			slow := strings.HasPrefix(name, "slow-")
			for _, p := range bindResps {
				switch {
				case slow && (p.LagMS < 195 || p.LagMS > 210):
					t.Errorf("#%d slow bind lag %.1f ms, want ~200", p.No, p.LagMS)
				case !slow && p.LagMS > 5:
					t.Errorf("#%d bind lag %.1f ms", p.No, p.LagMS)
				}
				if slow && !p.hasIssue("LDAP slow response") {
					t.Errorf("#%d slow bind not flagged", p.No)
				}
			}
			if !slow {
				fails := labFind(d, func(p *pktPacket) bool { return p.ErrCode == 49 })
				if len(fails) != 1 {
					t.Fatalf("want one 49, got %d", len(fails))
				}
				f := fails[0]
				at := f.TSUnix - t0
				if at < 1.9 || at > 2.2 || !strings.Contains(f.Info, "bindResponse(1) invalidCredentials (49)") ||
					!f.hasIssue("LDAP invalidCredentials (49)") {
					t.Errorf("49 at %.3f s: %q %v", at, f.Info, f.Issues)
				}
			}
		})
	}
}

func TestLDAPLabMySQLClearPassword(t *testing.T) {
	for _, name := range []string{"login-server-ps-01.cap", "login-client-ps-02.cap", "slow-server-ps-01.cap", "slow-client-ps-02.cap"} {
		t.Run(name, func(t *testing.T) {
			buf := readLab(t, name)
			d := decodeAny(t, buf)
			clear := labFind(d, func(p *pktPacket) bool { return strings.Contains(p.Info, "Auth response (mysql_clear_password)") })
			if len(clear) == 0 {
				t.Fatal("no mysql_clear_password packet")
			}
			for _, p := range clear {
				if len(p.Secrets) != 1 || p.Secrets[0] != (pktSecret{Kind: "password", Proto: "MySQL", Bytes: 13, Who: "testuser01"}) {
					t.Errorf("#%d secrets %+v", p.No, p.Secrets)
				}
			}
			labCheckSecrets(t, name, buf, d)
			// The TLS logins: the ClientHello and ServerHello are described.
			if !strings.HasPrefix(name, "slow-client") {
				if len(labFind(d, func(p *pktPacket) bool { return strings.Contains(p.Info, "ClientHello: offers TLS 1.3, TLS 1.2") })) == 0 {
					t.Errorf("ClientHello not described")
				}
				if len(labFind(d, func(p *pktPacket) bool {
					return strings.Contains(p.Info, "ServerHello: TLS 1.3, TLS_") && strings.Contains(p.Info, "certificate and the rest of the handshake are encrypted")
				})) == 0 {
					t.Errorf("ServerHello not described")
				}
			}
		})
	}
}
