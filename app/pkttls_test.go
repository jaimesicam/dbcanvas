package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"math/big"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------- TLS builders

func tlsRecord(typ byte, body []byte) []byte {
	return append([]byte{typ, 0x03, 0x03, byte(len(body) >> 8), byte(len(body))}, body...)
}

func tlsHandshakeMsg(typ byte, body []byte) []byte {
	return append([]byte{typ, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}, body...)
}

func u16(v int) []byte { return []byte{byte(v >> 8), byte(v)} }

func tlsExt(typ int, body []byte) []byte {
	return append(append(u16(typ), u16(len(body))...), body...)
}

// tlsClientHelloBody builds a ClientHello. With more than one version (or a version
// above 1.2) the versions go into supported_versions; otherwise the legacy field.
func tlsClientHelloBody(sni string, alpn []string, versions ...uint16) []byte {
	legacy := uint16(0x0303)
	if len(versions) == 1 && versions[0] <= 0x0303 {
		legacy = versions[0]
	}
	b := u16(int(legacy))
	b = append(b, make([]byte, 32)...) // random
	b = append(b, 0)                   // session id
	suites := []int{0x1301, 0x1302, 0xc02f, 0xc030, 0x00ff}
	b = append(b, u16(len(suites)*2)...)
	for _, s := range suites {
		b = append(b, u16(s)...)
	}
	b = append(b, 1, 0) // compression: null
	var ext []byte
	if sni != "" {
		name := append([]byte{0}, append(u16(len(sni)), sni...)...)
		ext = append(ext, tlsExt(0, append(u16(len(name)), name...))...)
	}
	if len(alpn) > 0 {
		var l []byte
		for _, a := range alpn {
			l = append(l, byte(len(a)))
			l = append(l, a...)
		}
		ext = append(ext, tlsExt(16, append(u16(len(l)), l...))...)
	}
	if len(versions) > 1 || (len(versions) == 1 && versions[0] > 0x0303) {
		v := []byte{byte(2*len(versions) + 2), 0x7a, 0x7a} // a GREASE value first
		for _, x := range versions {
			v = append(v, u16(int(x))...)
		}
		ext = append(ext, tlsExt(43, v)...)
	}
	b = append(b, u16(len(ext))...)
	return append(b, ext...)
}

func tlsServerHelloBody(version uint16, suite int) []byte {
	b := u16(0x0303)
	b = append(b, make([]byte, 32)...)
	b = append(b, 0)
	b = append(b, u16(suite)...)
	b = append(b, 0)
	var ext []byte
	if version > 0x0303 {
		ext = tlsExt(43, u16(int(version)))
	} else {
		b[0], b[1] = byte(version>>8), byte(version)
	}
	b = append(b, u16(len(ext))...)
	return append(b, ext...)
}

func tlsCertificateBody(ders ...[]byte) []byte {
	var list []byte
	for _, d := range ders {
		list = append(list, byte(len(d)>>16), byte(len(d)>>8), byte(len(d)))
		list = append(list, d...)
	}
	return append([]byte{byte(len(list) >> 16), byte(len(list) >> 8), byte(len(list))}, list...)
}

func testCert(t *testing.T, cn string, dns []string, notBefore, notAfter time.Time) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(42),
		Subject:      pkix.Name{CommonName: cn},
		Issuer:       pkix.Name{CommonName: "Lab CA"},
		DNSNames:     dns,
		NotBefore:    notBefore,
		NotAfter:     notAfter,
	}
	parent := &x509.Certificate{Subject: pkix.Name{CommonName: "Lab CA"}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, parent, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

// mysqlTLSStart opens a MySQL connection and switches it to TLS with an SSLRequest,
// returning the next client and server sequence numbers.
func mysqlTLSStart(b *pcapBuilder) (cseq, sseq uint32) {
	b.frame(0, c2s(1, 0, tcpSYN, nil))
	b.frame(time.Millisecond, s2c(1, 2, tcpSYN|tcpACK, nil))
	g := greeting("8.0.46")
	b.frame(2*time.Millisecond, s2c(2, 2, tcpACK|tcpPSH, g))
	ssl := make([]byte, 32)
	binary.LittleEndian.PutUint32(ssl, 0x000a8285|capSSL)
	req := mysqlPkt(1, ssl)
	b.frame(3*time.Millisecond, c2s(2, 2+uint32(len(g)), tcpACK|tcpPSH, req))
	return 2 + uint32(len(req)), 2 + uint32(len(g))
}

// ---------------------------------------------------------------- tests

// A TLS 1.2 handshake on a MySQL connection: the ClientHello's offer, the server's
// choice, and the certificate — split across segments — are read; an expired
// certificate whose names do not match the SNI is flagged.
func TestTLSHandshakeTLS12OnMySQL(t *testing.T) {
	b := newPcap(pktLinkEther)
	cseq, sseq := mysqlTLSStart(b)
	hello := tlsRecord(22, tlsHandshakeMsg(1, tlsClientHelloBody("db.example.net", []string{"mysql"}, 0x0303, 0x0302)))
	b.frame(4*time.Millisecond, c2s(cseq, sseq, tcpACK|tcpPSH, hello))
	cseq += uint32(len(hello))

	capTime := b.t0
	der := testCert(t, "other.example.net", []string{"other.example.net", "www.other.example.net"},
		capTime.Add(-400*24*time.Hour), capTime.Add(-30*24*time.Hour))
	flight := tlsRecord(22, tlsHandshakeMsg(2, tlsServerHelloBody(0x0303, 0xc02f)))
	cut := len(flight) + 100 // the certificate record straddles two segments
	flight = append(flight, tlsRecord(22, tlsHandshakeMsg(11, tlsCertificateBody(der)))...)
	flight = append(flight, tlsRecord(22, tlsHandshakeMsg(14, nil))...)
	b.frame(5*time.Millisecond, s2c(sseq, cseq, tcpACK|tcpPSH, flight[:cut]))
	b.frame(6*time.Millisecond, s2c(sseq+uint32(cut), cseq, tcpACK|tcpPSH, flight[cut:]))
	b.frame(7*time.Millisecond, c2s(cseq, sseq+uint32(len(flight)), tcpACK|tcpPSH, tlsRecord(21, []byte{2, 42})))
	d := decodeCap(t, b)

	ch := packetNo(d, 5)
	for _, want := range []string{"offers TLS 1.2, TLS 1.1", "SNI db.example.net", "ALPN mysql", "4 cipher suites"} {
		if !strings.Contains(ch.Info, want) {
			t.Errorf("ClientHello %q lacks %q", ch.Info, want)
		}
	}
	if !ch.hasIssue("TLS 1.0/1.1 offered") {
		t.Errorf("TLS 1.1 offer not flagged: %v", ch.Issues)
	}
	if p := packetNo(d, 6); !strings.Contains(p.Info, "ServerHello: TLS 1.2, TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256") {
		t.Errorf("ServerHello: %q", p.Info)
	}
	cert := packetNo(d, 7)
	for _, want := range []string{"Certificate: CN=other.example.net, issued by CN=Lab CA", "DNS other.example.net,www.other.example.net", "ServerHelloDone"} {
		if !strings.Contains(cert.Info, want) {
			t.Errorf("certificate frame %q lacks %q", cert.Info, want)
		}
	}
	if strings.Contains(cert.Info, "Handshake (encrypted)") {
		t.Errorf("a readable TLS 1.2 certificate was called encrypted: %q", cert.Info)
	}
	if !cert.hasIssue("TLS certificate expired") || !cert.hasIssue("TLS certificate name mismatch") {
		t.Errorf("certificate issues %v", cert.Issues)
	}
	al := packetNo(d, 8)
	if !strings.Contains(al.Info, "Alert: fatal bad_certificate") {
		t.Errorf("alert info %q", al.Info)
	}
	if len(al.Issues) == 0 || pktIssueKind(al.Issues[0]) != "TLS alert" ||
		!strings.Contains(al.Issues[0], "bad_certificate") || !strings.Contains(al.Issues[0], "2026 CR_SSL_CONNECTION_ERROR") {
		t.Errorf("alert issue %v", al.Issues)
	}
}

// TLS 1.3: the ServerHello is the last readable message, and a certificate that is
// not yet valid is flagged in 1.2.
func TestTLSHandshakeTLS13AndNotYetValid(t *testing.T) {
	b := newPcap(pktLinkEther)
	cseq, sseq := mysqlTLSStart(b)
	hello := tlsRecord(22, tlsHandshakeMsg(1, tlsClientHelloBody("", nil, 0x0304, 0x0303)))
	b.frame(4*time.Millisecond, c2s(cseq, sseq, tcpACK|tcpPSH, hello))
	cseq += uint32(len(hello))
	sh := tlsRecord(22, tlsHandshakeMsg(2, tlsServerHelloBody(0x0304, 0x1302)))
	sh = append(sh, tlsRecord(20, []byte{1})...)
	sh = append(sh, tlsRecord(23, make([]byte, 40))...)
	b.frame(5*time.Millisecond, s2c(sseq, cseq, tcpACK|tcpPSH, sh))
	d := decodeCap(t, b)
	if p := packetNo(d, 5); !strings.Contains(p.Info, "offers TLS 1.3, TLS 1.2") || !strings.Contains(p.Info, "no SNI") || p.hasIssue("TLS 1.0/1.1") {
		t.Errorf("1.3 hello %q %v", p.Info, p.Issues)
	}
	if p := packetNo(d, 6); !strings.Contains(p.Info, "ServerHello: TLS 1.3, TLS_AES_256_GCM_SHA384 — the certificate and the rest of the handshake are encrypted") {
		t.Errorf("1.3 server hello %q", p.Info)
	}

	// Not yet valid, read straight off a LDAPS server's flight.
	b2 := newPcap(pktLinkEther)
	der := testCert(t, "dir.example.net", []string{"dir.example.net"}, b2.t0.Add(48*time.Hour), b2.t0.Add(400*24*time.Hour))
	flight := tlsRecord(22, append(tlsHandshakeMsg(2, tlsServerHelloBody(0x0303, 0xc030)), tlsHandshakeMsg(11, tlsCertificateBody(der))...))
	b2.frame(0, ethIPv4TCP("10.0.0.2", "10.0.0.20", 636, 51002, 1, 1, tcpACK|tcpPSH, 64240, flight))
	d2 := decodeAny(t, b2.buf)
	p := packetNo(d2, 1)
	if !p.hasIssue("TLS certificate not yet valid") || p.hasIssue("TLS certificate expired") {
		t.Errorf("not-yet-valid: %q %v", p.Info, p.Issues)
	}
}

func TestTLSNegotiatedOldVersion(t *testing.T) {
	b := newPcap(pktLinkEther)
	cseq, sseq := mysqlTLSStart(b)
	hello := tlsRecord(22, tlsHandshakeMsg(1, tlsClientHelloBody("", nil, 0x0301)))
	b.frame(4*time.Millisecond, c2s(cseq, sseq, tcpACK|tcpPSH, hello))
	cseq += uint32(len(hello))
	sh := tlsRecord(22, tlsHandshakeMsg(2, tlsServerHelloBody(0x0301, 0x002f)))
	b.frame(5*time.Millisecond, s2c(sseq, cseq, tcpACK|tcpPSH, sh))
	d := decodeCap(t, b)
	if p := packetNo(d, 5); !strings.Contains(p.Info, "offers up to TLS 1.0") || !p.hasIssue("TLS 1.0/1.1 offered") {
		t.Errorf("hello %q %v", p.Info, p.Issues)
	}
	if p := packetNo(d, 6); !strings.Contains(p.Info, "ServerHello: TLS 1.0, TLS_RSA_WITH_AES_128_CBC_SHA") || !p.hasIssue("TLS 1.0/1.1 negotiated") {
		t.Errorf("server hello %q %v", p.Info, p.Issues)
	}
}

// The same helper serves PostgreSQL, MongoDB and Valkey.
func TestTLSDetailOnOtherEngines(t *testing.T) {
	hello := tlsRecord(22, tlsHandshakeMsg(1, tlsClientHelloBody("node.example.net", nil, 0x0304, 0x0303)))
	for _, tc := range []struct {
		engine string
		port   int
		pre    [][]byte // client frames before the hello
		resp   [][]byte // server frames before the hello
	}{
		{pktEngineMongoDB, 27017, nil, nil},
		{pktEngineValkey, 6379, nil, nil},
		{pktEnginePostgres, 5432, [][]byte{{0, 0, 0, 8, 0x04, 0xd2, 0x16, 0x2f}}, [][]byte{{'S'}}},
	} {
		b := newPcap(pktLinkEther)
		b.frame(0, ethIPv4TCP("10.0.0.9", "10.0.0.5", 40000, tc.port, 0, 0, tcpSYN, 64240, nil))
		b.frame(0, ethIPv4TCP("10.0.0.5", "10.0.0.9", tc.port, 40000, 0, 1, tcpSYN|tcpACK, 64240, nil))
		cs, ss := uint32(1), uint32(1)
		at := time.Millisecond
		for i := range tc.pre {
			b.frame(at, ethIPv4TCP("10.0.0.9", "10.0.0.5", 40000, tc.port, cs, ss, tcpACK|tcpPSH, 64240, tc.pre[i]))
			cs += uint32(len(tc.pre[i]))
			at += time.Millisecond
			b.frame(at, ethIPv4TCP("10.0.0.5", "10.0.0.9", tc.port, 40000, ss, cs, tcpACK|tcpPSH, 64240, tc.resp[i]))
			ss += uint32(len(tc.resp[i]))
			at += time.Millisecond
		}
		b.frame(at, ethIPv4TCP("10.0.0.9", "10.0.0.5", 40000, tc.port, cs, ss, tcpACK|tcpPSH, 64240, hello))
		d, err := pktDecode(b.buf, pktDecodeOpts{ServerPort: tc.port, Engine: tc.engine})
		if err != nil {
			t.Fatal(err)
		}
		last := d.Packets[len(d.Packets)-1]
		if last.Proto != "TLS" || !strings.Contains(last.Info, "SNI node.example.net") {
			t.Errorf("%s: %s %q", tc.engine, last.Proto, last.Info)
		}
	}
}

func TestTLSAlertNames(t *testing.T) {
	for d, want := range map[byte]string{40: "handshake_failure", 42: "bad_certificate", 45: "certificate_expired", 48: "unknown_ca", 70: "protocol_version"} {
		p := &pktPacket{Issues: []string{"TLS alert — handshake or session rejected"}}
		info := pktTLSAlert(p, 2, d)
		if !strings.Contains(info, "fatal "+want) || !strings.HasPrefix(p.Issues[0], "TLS alert — fatal "+want) {
			t.Errorf("alert %d: %q %v", d, info, p.Issues)
		}
	}
}
