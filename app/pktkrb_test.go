package main

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------- Kerberos builders

func krbCtx(n int, inner []byte) []byte { return berTLV(0xa0|byte(n), inner) }

func krbPrincipalB(nameType int64, parts ...string) []byte {
	var names []byte
	for _, p := range parts {
		names = append(names, berStr(0x1b, p)...)
	}
	return berTLV(0x30, krbCtx(0, berIntV(0x02, nameType)), krbCtx(1, berTLV(0x30, names)))
}

func krbKDCReq(msgType int, cname []string, realm string, sname []string, nonce int64, etypes []int64, padata bool) []byte {
	var et []byte
	for _, e := range etypes {
		et = append(et, berIntV(0x02, e)...)
	}
	body := krbCtx(0, berTLV(0x03, []byte{0, 0x40, 0x81, 0, 0x10}))
	if len(cname) > 0 {
		body = append(body, krbCtx(1, krbPrincipalB(1, cname...))...)
	}
	body = append(body, krbCtx(2, berStr(0x1b, realm))...)
	body = append(body, krbCtx(3, krbPrincipalB(2, sname...))...)
	body = append(body, krbCtx(5, berStr(0x18, "20370913024805Z"))...)
	body = append(body, krbCtx(7, berIntV(0x02, nonce))...)
	body = append(body, krbCtx(8, berTLV(0x30, et))...)
	seq := append(krbCtx(1, berIntV(0x02, 5)), krbCtx(2, berIntV(0x02, int64(msgType)))...)
	if padata {
		seq = append(seq, krbCtx(3, berTLV(0x30, berTLV(0x30, krbCtx(1, berIntV(0x02, 2)), krbCtx(2, berTLV(0x04, []byte{1, 2, 3})))))...)
	}
	seq = append(seq, krbCtx(4, berTLV(0x30, body))...)
	return berTLV(0x60|byte(msgType), berTLV(0x30, seq))
}

func krbErrorB(code int64, ctime, stime string, cname []string, realm string, sname []string, etext string) []byte {
	seq := append(krbCtx(0, berIntV(0x02, 5)), krbCtx(1, berIntV(0x02, 30))...)
	if ctime != "" {
		seq = append(seq, krbCtx(2, berStr(0x18, ctime))...)
	}
	seq = append(seq, krbCtx(4, berStr(0x18, stime))...)
	seq = append(seq, krbCtx(5, berIntV(0x02, 1234))...)
	seq = append(seq, krbCtx(6, berIntV(0x02, code))...)
	if len(cname) > 0 {
		seq = append(seq, krbCtx(8, krbPrincipalB(1, cname...))...)
	}
	seq = append(seq, krbCtx(9, berStr(0x1b, realm))...)
	seq = append(seq, krbCtx(10, krbPrincipalB(2, sname...))...)
	if etext != "" {
		seq = append(seq, krbCtx(11, berStr(0x1b, etext))...)
	}
	return berTLV(0x7e, berTLV(0x30, seq))
}

func krbKDCRep(msgType int, cname []string, realm string, sname []string, etype int64) []byte {
	ticket := berTLV(0x61, berTLV(0x30, append(append(krbCtx(0, berIntV(0x02, 5)), krbCtx(1, berStr(0x1b, realm))...),
		append(krbCtx(2, krbPrincipalB(2, sname...)), krbCtx(3, berTLV(0x30, krbCtx(0, berIntV(0x02, etype)), krbCtx(2, berTLV(0x04, make([]byte, 16)))))...)...)))
	seq := append(krbCtx(0, berIntV(0x02, 5)), krbCtx(1, berIntV(0x02, int64(msgType)))...)
	seq = append(seq, krbCtx(3, berStr(0x1b, realm))...)
	seq = append(seq, krbCtx(4, krbPrincipalB(1, cname...))...)
	seq = append(seq, krbCtx(5, ticket)...)
	seq = append(seq, krbCtx(6, berTLV(0x30, krbCtx(0, berIntV(0x02, etype)), krbCtx(2, berTLV(0x04, make([]byte, 32)))))...)
	return berTLV(0x60|byte(msgType), berTLV(0x30, seq))
}

func krbTCP(msg []byte) []byte {
	out := make([]byte, 4)
	binary.BigEndian.PutUint32(out, uint32(len(msg)))
	return append(out, msg...)
}

func udpFrame(srcIP, dstIP string, sp, dp int, payload []byte) []byte {
	udp := make([]byte, 8)
	binary.BigEndian.PutUint16(udp, uint16(sp))
	binary.BigEndian.PutUint16(udp[2:], uint16(dp))
	binary.BigEndian.PutUint16(udp[4:], uint16(8+len(payload)))
	udp = append(udp, payload...)
	ip := make([]byte, 20)
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:], uint16(20+len(udp)))
	ip[8], ip[9] = 64, 17
	copy(ip[12:], parseIP4(srcIP))
	copy(ip[16:], parseIP4(dstIP))
	eth := make([]byte, 14)
	binary.BigEndian.PutUint16(eth[12:], 0x0800)
	return append(append(eth, ip...), udp...)
}

const krbCli, krbKDC = "10.0.0.30", "10.0.0.3"

// ---------------------------------------------------------------- tests

// The usual AS exchange over UDP: AS-REQ without pre-auth, KDC_ERR_PREAUTH_REQUIRED
// (normal), AS-REQ with pre-auth, AS-REP.
func TestKrbASExchangeOverUDP(t *testing.T) {
	b := newPcap(pktLinkEther)
	tgs := []string{"krbtgt", "EXAMPLE.NET"}
	b.frame(0, udpFrame(krbCli, krbKDC, 50000, 88, krbKDCReq(krbASReq, []string{"alice"}, "EXAMPLE.NET", tgs, 12345, []int64{18, 17, 23}, false)))
	b.frame(2*time.Millisecond, udpFrame(krbKDC, krbCli, 88, 50000, krbErrorB(25, "", "20261219040000Z", []string{"alice"}, "EXAMPLE.NET", tgs, "")))
	b.frame(3*time.Millisecond, udpFrame(krbCli, krbKDC, 50000, 88, krbKDCReq(krbASReq, []string{"alice"}, "EXAMPLE.NET", tgs, 12346, []int64{18, 17}, true)))
	b.frame(120*time.Millisecond, udpFrame(krbKDC, krbCli, 88, 50000, krbKDCRep(krbASRep, []string{"alice"}, "EXAMPLE.NET", tgs, 18)))
	d := decodeAny(t, b.buf)

	p1 := packetNo(d, 1)
	for _, want := range []string{"AS-REQ alice@EXAMPLE.NET", "for krbtgt/EXAMPLE.NET", "etypes aes256-cts-hmac-sha1-96,aes128-cts-hmac-sha1-96,rc4-hmac", "nonce 12345"} {
		if !strings.Contains(p1.Info, want) {
			t.Errorf("AS-REQ %q lacks %q", p1.Info, want)
		}
	}
	if p1.Proto != "Kerberos" || !p1.hasIssue("Kerberos weak encryption type offered") || !strings.Contains(p1.Issues[0], "rc4-hmac") {
		t.Errorf("AS-REQ %s issues %v", p1.Proto, p1.Issues)
	}
	p2 := packetNo(d, 2)
	if !strings.Contains(p2.Info, "KDC_ERR_PREAUTH_REQUIRED (25)") || len(p2.Issues) != 0 || p2.ErrCode != 0 {
		t.Errorf("preauth required is the normal first step: %q %v", p2.Info, p2.Issues)
	}
	if p2.LagMS < 1.9 || p2.LagMS > 2.1 {
		t.Errorf("error lag %.2f", p2.LagMS)
	}
	if p3 := packetNo(d, 3); !strings.Contains(p3.Info, "with pre-authentication") || len(p3.Issues) != 0 {
		t.Errorf("AS-REQ #2 %q %v", p3.Info, p3.Issues)
	}
	p4 := packetNo(d, 4)
	if !strings.Contains(p4.Info, "AS-REP alice@EXAMPLE.NET, ticket for krbtgt/EXAMPLE.NET@EXAMPLE.NET, ticket aes256-cts-hmac-sha1-96 #") ||
		!strings.Contains(p4.Info, "enc-part aes256-cts-hmac-sha1-96") {
		t.Errorf("AS-REP %q", p4.Info)
	}
	if p4.LagMS < 116 || p4.LagMS > 118 || !p4.hasIssue("Kerberos slow response") {
		t.Errorf("AS-REP lag %.1f %v", p4.LagMS, p4.Issues)
	}
}

// KDC errors over TCP (4-byte length prefix), one message split across segments.
func TestKrbErrorsOverTCP(t *testing.T) {
	b := newPcap(pktLinkEther)
	cs, ss := uint32(1000), uint32(5000)
	at := time.Duration(0)
	send := func(p []byte) {
		at += time.Millisecond
		b.frame(at, ethIPv4TCP(krbCli, krbKDC, 50100, 88, cs, ss, tcpACK|tcpPSH, 64240, p))
		cs += uint32(len(p))
	}
	recv := func(p []byte) {
		at += time.Millisecond
		b.frame(at, ethIPv4TCP(krbKDC, krbCli, 88, 50100, ss, cs, tcpACK|tcpPSH, 64240, p))
		ss += uint32(len(p))
	}
	req := krbTCP(krbKDCReq(krbTGSReq, nil, "EXAMPLE.NET", []string{"postgres", "pg1.example.net"}, 99, []int64{18}, true))
	send(req[:20])
	send(req[20:])
	recv(krbTCP(krbErrorB(7, "", "20261219040000Z", nil, "EXAMPLE.NET", []string{"postgres", "pg1.example.net"}, "Server not found in Kerberos database")))
	send(krbTCP(krbKDCReq(krbASReq, []string{"bob"}, "EXAMPLE.NET", []string{"krbtgt", "EXAMPLE.NET"}, 7, []int64{18}, true)))
	recv(krbTCP(krbErrorB(37, "20261219040000Z", "20261219041203Z", []string{"bob"}, "EXAMPLE.NET", []string{"krbtgt", "EXAMPLE.NET"}, "")))
	send(krbTCP(krbKDCReq(krbASReq, []string{"carol"}, "EXAMPLE.NET", []string{"krbtgt", "EXAMPLE.NET"}, 8, []int64{18}, true)))
	recv(krbTCP(krbErrorB(24, "", "20261219040000Z", []string{"carol"}, "EXAMPLE.NET", []string{"krbtgt", "EXAMPLE.NET"}, "")))
	send(krbTCP(krbKDCReq(krbASReq, []string{"dave"}, "EXAMPLE.NET", []string{"krbtgt", "EXAMPLE.NET"}, 9, []int64{3}, false)))
	recv(krbTCP(krbErrorB(14, "", "20261219040000Z", []string{"dave"}, "EXAMPLE.NET", []string{"krbtgt", "EXAMPLE.NET"}, "")))
	recv(krbTCP(krbErrorB(6, "", "20261219040000Z", []string{"eve"}, "EXAMPLE.NET", []string{"krbtgt", "EXAMPLE.NET"}, "")))
	recv(krbTCP(krbErrorB(41, "", "20261219040000Z", nil, "EXAMPLE.NET", []string{"postgres", "pg1.example.net"}, "")))
	d := decodeAny(t, b.buf)

	if p := packetNo(d, 1); !strings.Contains(p.Info, "[continuation]") {
		t.Errorf("first half %q", p.Info)
	}
	if p := packetNo(d, 2); !strings.Contains(p.Info, "TGS-REQ realm EXAMPLE.NET for postgres/pg1.example.net") {
		t.Errorf("TGS-REQ %q", p.Info)
	}
	checks := []struct {
		no    int
		code  int
		issue string
		extra string
	}{
		{3, 7, "Kerberos KDC_ERR_S_PRINCIPAL_UNKNOWN (7)", "service postgres/pg1.example.net@EXAMPLE.NET: Server not found"},
		{5, 37, "Kerberos KRB_AP_ERR_SKEW (37)", "clock difference 12m3s"},
		{7, 24, "Kerberos KDC_ERR_PREAUTH_FAILED (24)", "for carol@EXAMPLE.NET"},
		{9, 14, "Kerberos KDC_ERR_ETYPE_NOSUPP (14)", ""},
		{10, 6, "Kerberos KDC_ERR_C_PRINCIPAL_UNKNOWN (6)", "for eve@EXAMPLE.NET"},
		{11, 41, "Kerberos KRB_AP_ERR_MODIFIED (41)", ""},
	}
	for _, c := range checks {
		p := packetNo(d, c.no)
		if p.ErrCode != c.code || !p.hasIssue(c.issue) || pktIssueKind(p.Issues[len(p.Issues)-1]) != c.issue || !strings.Contains(p.Info, c.extra) {
			t.Errorf("#%d: code %d info %q issues %v", c.no, p.ErrCode, p.Info, p.Issues)
		}
	}
	if p := packetNo(d, 5); !strings.Contains(strings.Join(p.Issues, " "), "differ by 12m3s") {
		t.Errorf("skew issue %v", p.Issues)
	}
	if p := packetNo(d, 8); !p.hasIssue("Kerberos weak encryption type offered — des-cbc-md5") {
		t.Errorf("des offered %v", p.Issues)
	}
	if st := d.Streams[0]; st.RoleLabel != "Kerberos" || st.Errors != 6 {
		t.Errorf("stream %+v", st)
	}
}

func TestKrbKpasswdIsNamed(t *testing.T) {
	b := newPcap(pktLinkEther)
	b.frame(0, udpFrame(krbCli, krbKDC, 50200, 464, []byte{0, 20, 0, 1, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14}))
	b.frame(time.Millisecond, ethIPv4TCP(krbCli, krbKDC, 50201, 464, 1, 1, tcpACK|tcpPSH, 64240, []byte{0, 0, 0, 4, 1, 2, 3, 4}))
	d := decodeAny(t, b.buf)
	for _, no := range []int{1, 2} {
		if p := packetNo(d, no); p.Proto != "Kerberos/kpasswd" || !strings.Contains(p.Info, "kpasswd") {
			t.Errorf("#%d %s %q", no, p.Proto, p.Info)
		}
	}
}
