package main

// pkttls.go — what the cleartext part of a TLS handshake says, for every decoder that
// meets TLS (MySQL after SSLRequest, PostgreSQL after 'S', MongoDB and Valkey from the
// first byte, LDAPS, LDAP after StartTLS).
//
// Packets does not decrypt. But until the keys are agreed the handshake is plain:
// the ClientHello names the server (SNI), the protocols (ALPN), the versions and
// cipher suites the client will accept; the ServerHello names what was chosen; and
// in TLS 1.2 and earlier the server's certificate crosses in the clear, with its
// subject, issuer, names and validity. A failed handshake ends in an Alert whose
// description (unknown_ca, certificate_expired, handshake_failure…) is the reason the
// client printed a one-line SSL error. Under TLS 1.3 everything after the ServerHello,
// the certificate included, is encrypted, and that is said rather than guessed.
//
// Records and handshake messages span segments, so each direction keeps a small
// buffer until it goes encrypted (its ChangeCipherSpec, or its first application
// data record), and then stops looking.

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"fmt"
	"strings"
	"time"
)

// pktConnExt holds the per-connection state of the decoders added for the Packets
// overhaul: LDAP, Kerberos, the TLS handshake reader, and MySQL's auth plugin.
type pktConnExt struct {
	tlsDir     [2]*pktTLSDir // 0 client→server, 1 server→client
	tlsVersion uint16        // chosen in the ServerHello
	sni        string
	ldap       *pktLDAPConn
	krb        *pktKrbConn
	// mysqlPlugin is the auth plugin the server last asked for (greeting or
	// AuthSwitchRequest): mysql_clear_password makes the client's next auth packet a
	// password, anything else a scramble.
	mysqlPlugin string
}

func (c *pktConn) extState() *pktConnExt {
	if c.ext == nil {
		c.ext = &pktConnExt{}
	}
	return c.ext
}

// pktTLSDir is one direction's handshake reader.
type pktTLSDir struct {
	rec  []byte // record bytes not yet complete
	hs   []byte // handshake message bytes not yet complete
	done bool   // this direction is encrypted (or unreadable): stop
}

const pktTLSBufMax = 1 << 17

// pktTLSDetail reads the handshake messages a frame completes and appends what they
// say to p.Info, with issues for weak versions, bad certificates and alerts. It is
// called after the caller has set p.Info from pktTLSInfo.
func pktTLSDetail(p *pktPacket, c *pktConn, fromClient bool, payload []byte) {
	x := c.extState()
	di := 1
	if fromClient {
		di = 0
	}
	d := x.tlsDir[di]
	if d == nil {
		d = &pktTLSDir{}
		x.tlsDir[di] = d
	}
	if d.done || len(payload) == 0 {
		return
	}
	d.rec = append(d.rec, payload...)
	if len(d.rec) > pktTLSBufMax {
		d.done, d.rec, d.hs = true, nil, nil
		return
	}
	var details []string
	sawHS := false
	for !d.done && len(d.rec) >= 5 {
		typ, ver, n := d.rec[0], binary.BigEndian.Uint16(d.rec[1:]), int(binary.BigEndian.Uint16(d.rec[3:]))
		if typ < 20 || typ > 23 || ver>>8 != 3 || n > 18432 {
			d.done = true // not (or no longer) a readable record stream
			break
		}
		if 5+n > len(d.rec) {
			break
		}
		body := d.rec[5 : 5+n]
		d.rec = d.rec[5+n:]
		switch typ {
		case 20, 23: // ChangeCipherSpec, application data: encrypted from here
			d.done = true
		case 21:
			if n == 2 {
				details = append(details, pktTLSAlert(p, body[0], body[1]))
			}
		case 22:
			d.hs = append(d.hs, body...)
			for len(d.hs) >= 4 {
				ht := d.hs[0]
				hl := int(d.hs[1])<<16 | int(d.hs[2])<<8 | int(d.hs[3])
				if 4+hl > len(d.hs) {
					break
				}
				msg := d.hs[4 : 4+hl]
				d.hs = d.hs[4+hl:]
				sawHS = true
				if s := pktTLSHandshake(p, c, x, di, ht, msg); s != "" {
					details = append(details, s)
				}
				if d.done {
					break
				}
			}
		}
	}
	if d.done {
		d.rec, d.hs = nil, nil
	} else if len(d.rec) == 0 {
		d.rec = nil
	}
	if len(details) == 0 {
		return
	}
	if sawHS {
		// The caller's record names are conservative about TLS 1.3; a message that
		// really was readable is named here, so "encrypted" would contradict it.
		p.Info = strings.Replace(p.Info, "Handshake (encrypted)", "Handshake", 1)
	}
	p.Info += " — " + strings.Join(details, "; ")
}

// pktTLSHandshake describes one cleartext handshake message.
func pktTLSHandshake(p *pktPacket, c *pktConn, x *pktConnExt, di int, typ byte, m []byte) string {
	switch typ {
	case 1:
		return pktTLSClientHello(p, x, m)
	case 2:
		return pktTLSServerHello(p, x, di, m)
	case 11:
		if x.tlsVersion == 0x0304 {
			return "Certificate (encrypted in TLS 1.3)"
		}
		return pktTLSCertificate(p, x, m)
	case 12:
		return "ServerKeyExchange"
	case 13:
		return "CertificateRequest — the server asks for a client certificate"
	case 14:
		return "ServerHelloDone"
	case 16:
		return "ClientKeyExchange"
	case 4:
		return "NewSessionTicket"
	}
	return ""
}

// pktTLSGrease reports RFC 8701's reserved values, which clients send to keep
// servers tolerant and which mean nothing.
func pktTLSGrease(v uint16) bool { return v&0x0f0f == 0x0a0a && v>>8 == v&0xff }

func pktTLSClientHello(p *pktPacket, x *pktConnExt, m []byte) string {
	if len(m) < 38 {
		return "ClientHello (truncated)"
	}
	legacy := binary.BigEndian.Uint16(m)
	r := m[34:]
	sid := int(r[0])
	if len(r) < 1+sid+2 {
		return "ClientHello (truncated)"
	}
	r = r[1+sid:]
	nc := int(binary.BigEndian.Uint16(r))
	if len(r) < 2+nc+1 {
		return "ClientHello (truncated)"
	}
	suites := 0
	for i := 0; i+1 < nc; i += 2 {
		if s := binary.BigEndian.Uint16(r[2+i:]); !pktTLSGrease(s) && s != 0x00ff && s != 0x5600 {
			suites++
		}
	}
	r = r[2+nc:]
	ncomp := int(r[0])
	if len(r) < 1+ncomp {
		return "ClientHello (truncated)"
	}
	r = r[1+ncomp:]
	var versions []uint16
	var alpn []string
	sni := ""
	if len(r) >= 2 {
		el := int(binary.BigEndian.Uint16(r))
		ext := r[2:]
		if el < len(ext) {
			ext = ext[:el]
		}
		for len(ext) >= 4 {
			et, l := binary.BigEndian.Uint16(ext), int(binary.BigEndian.Uint16(ext[2:]))
			if 4+l > len(ext) {
				break
			}
			ev := ext[4 : 4+l]
			ext = ext[4+l:]
			switch et {
			case 0: // server_name
				if len(ev) >= 5 && ev[2] == 0 {
					nl := int(binary.BigEndian.Uint16(ev[3:]))
					if 5+nl <= len(ev) {
						sni = pktPrintable(string(ev[5 : 5+nl]))
					}
				}
			case 16: // ALPN
				if len(ev) >= 2 {
					for a := ev[2:]; len(a) > 0; {
						al := int(a[0])
						if 1+al > len(a) {
							break
						}
						alpn = append(alpn, pktPrintable(string(a[1:1+al])))
						a = a[1+al:]
					}
				}
			case 43: // supported_versions
				if len(ev) >= 1 {
					for i := 1; i+1 < len(ev) && i < 1+int(ev[0]); i += 2 {
						if v := binary.BigEndian.Uint16(ev[i:]); !pktTLSGrease(v) {
							versions = append(versions, v)
						}
					}
				}
			}
		}
	}
	x.sni = sni
	var parts []string
	if len(versions) > 0 {
		var names []string
		for _, v := range versions {
			names = append(names, pktTLSVersionName(v))
		}
		parts = append(parts, "offers "+strings.Join(names, ", "))
	} else {
		parts = append(parts, "offers up to "+pktTLSVersionName(legacy))
	}
	if sni != "" {
		parts = append(parts, "SNI "+sni)
	} else {
		parts = append(parts, "no SNI")
	}
	if len(alpn) > 0 {
		parts = append(parts, "ALPN "+strings.Join(alpn, ","))
	}
	parts = append(parts, fmt.Sprintf("%d cipher suites", suites))

	old := ""
	if len(versions) > 0 {
		for _, v := range versions {
			if v == 0x0301 || v == 0x0302 || v == 0x0300 {
				old = pktTLSVersionName(v)
			}
		}
	} else if legacy <= 0x0302 {
		old = pktTLSVersionName(legacy)
	}
	if old != "" {
		p.Issues = append(p.Issues, fmt.Sprintf(
			"TLS 1.0/1.1 offered — the client still accepts %s, deprecated by RFC 8996; a downgrade to it is possible if the server allows it", old))
	}
	return "ClientHello: " + strings.Join(parts, ", ")
}

// pktTLSHRR is the ServerHello random that marks a HelloRetryRequest (RFC 8446 4.1.3).
var pktTLSHRR = []byte{0xcf, 0x21, 0xad, 0x74, 0xe5, 0x9a, 0x61, 0x11, 0xbe, 0x1d, 0x8c, 0x02, 0x1e, 0x65, 0xb8, 0x91,
	0xc2, 0xa2, 0x11, 0x16, 0x7a, 0xbb, 0x8c, 0x5e, 0x07, 0x9e, 0x09, 0xe2, 0xc8, 0xa8, 0x33, 0x9c}

func pktTLSServerHello(p *pktPacket, x *pktConnExt, di int, m []byte) string {
	if len(m) < 38 {
		return "ServerHello (truncated)"
	}
	ver := binary.BigEndian.Uint16(m)
	hrr := bytes.Equal(m[2:34], pktTLSHRR)
	r := m[34:]
	sid := int(r[0])
	if len(r) < 1+sid+3 {
		return "ServerHello (truncated)"
	}
	r = r[1+sid:]
	suite := binary.BigEndian.Uint16(r)
	r = r[3:]
	if len(r) >= 2 {
		el := int(binary.BigEndian.Uint16(r))
		ext := r[2:]
		if el < len(ext) {
			ext = ext[:el]
		}
		for len(ext) >= 4 {
			et, l := binary.BigEndian.Uint16(ext), int(binary.BigEndian.Uint16(ext[2:]))
			if 4+l > len(ext) {
				break
			}
			if et == 43 && l == 2 {
				ver = binary.BigEndian.Uint16(ext[4:])
			}
			ext = ext[4+l:]
		}
	}
	if hrr {
		return "HelloRetryRequest: the server wants a different key share (one more round trip)"
	}
	x.tlsVersion = ver
	out := fmt.Sprintf("ServerHello: %s, %s", pktTLSVersionName(ver), tls.CipherSuiteName(suite))
	if ver == 0x0304 {
		out += " — the certificate and the rest of the handshake are encrypted (TLS 1.3)"
		// Everything this direction sends from here is encrypted.
		if d := x.tlsDir[di]; d != nil {
			d.done = true
		}
	}
	if ver <= 0x0302 {
		p.Issues = append(p.Issues, fmt.Sprintf(
			"TLS 1.0/1.1 negotiated — the connection uses %s, deprecated by RFC 8996; set the server's minimum protocol to TLS 1.2", pktTLSVersionName(ver)))
	}
	return out
}

func pktTLSCertificate(p *pktPacket, x *pktConnExt, m []byte) string {
	if len(m) < 3 {
		return "Certificate (truncated)"
	}
	total := int(m[0])<<16 | int(m[1])<<8 | int(m[2])
	list := m[3:]
	if total < len(list) {
		list = list[:total]
	}
	var certs []*x509.Certificate
	for len(list) >= 3 {
		l := int(list[0])<<16 | int(list[1])<<8 | int(list[2])
		if 3+l > len(list) {
			break
		}
		if cert, err := x509.ParseCertificate(list[3 : 3+l]); err == nil {
			certs = append(certs, cert)
		}
		list = list[3+l:]
	}
	if len(certs) == 0 {
		if total == 0 {
			return "Certificate: empty (no client certificate)"
		}
		return "Certificate (not parsable)"
	}
	leaf := certs[0]
	subj := leaf.Subject.CommonName
	if subj == "" {
		subj = leaf.Subject.String()
	}
	iss := leaf.Issuer.CommonName
	if iss == "" {
		iss = leaf.Issuer.String()
	}
	out := fmt.Sprintf("Certificate: CN=%s, issued by CN=%s", subj, iss)
	if leaf.Subject.String() == leaf.Issuer.String() {
		out += " (self-signed)"
	}
	if len(leaf.DNSNames) > 0 {
		out += ", DNS " + pktEllipsis(strings.Join(leaf.DNSNames, ","), 120)
	}
	out += fmt.Sprintf(", valid %s to %s", leaf.NotBefore.UTC().Format("2006-01-02"), leaf.NotAfter.UTC().Format("2006-01-02"))
	if len(certs) > 1 {
		out += fmt.Sprintf(", chain of %d", len(certs))
	}
	if p.TSUnix > 0 {
		at := time.Unix(0, int64(p.TSUnix*1e9)).UTC()
		switch {
		case at.After(leaf.NotAfter):
			p.Issues = append(p.Issues, fmt.Sprintf(
				"TLS certificate expired — CN=%s expired %s, %s before this capture; clients that verify it refuse the connection (certificate_expired)",
				subj, leaf.NotAfter.UTC().Format("2006-01-02 15:04 UTC"), pktTLSDays(at.Sub(leaf.NotAfter))))
		case at.Before(leaf.NotBefore):
			p.Issues = append(p.Issues, fmt.Sprintf(
				"TLS certificate not yet valid — CN=%s is valid from %s, %s after this capture; a clock is wrong on one of the hosts, or the certificate was issued in the future",
				subj, leaf.NotBefore.UTC().Format("2006-01-02 15:04 UTC"), pktTLSDays(leaf.NotBefore.Sub(at))))
		}
	}
	if x.sni != "" && leaf.VerifyHostname(x.sni) != nil {
		p.Issues = append(p.Issues, fmt.Sprintf(
			"TLS certificate name mismatch — the client asked for %s but the certificate names CN=%s%s; a client that verifies the host name refuses it",
			x.sni, subj, pktTLSNames(leaf.DNSNames)))
	}
	return out
}

func pktTLSNames(n []string) string {
	if len(n) == 0 {
		return ""
	}
	return " and DNS " + pktEllipsis(strings.Join(n, ","), 80)
}

func pktTLSDays(d time.Duration) string {
	if d < 48*time.Hour {
		return fmt.Sprintf("%.0f hours", d.Hours())
	}
	return fmt.Sprintf("%.0f days", d.Hours()/24)
}

// pktTLSAlertNames are RFC 8446's (and earlier) alert descriptions.
var pktTLSAlertNames = map[byte]string{
	0: "close_notify", 10: "unexpected_message", 20: "bad_record_mac", 21: "decryption_failed",
	22: "record_overflow", 30: "decompression_failure", 40: "handshake_failure", 41: "no_certificate",
	42: "bad_certificate", 43: "unsupported_certificate", 44: "certificate_revoked",
	45: "certificate_expired", 46: "certificate_unknown", 47: "illegal_parameter", 48: "unknown_ca",
	49: "access_denied", 50: "decode_error", 51: "decrypt_error", 60: "export_restriction",
	70: "protocol_version", 71: "insufficient_security", 80: "internal_error",
	86: "inappropriate_fallback", 90: "user_canceled", 100: "no_renegotiation",
	109: "missing_extension", 110: "unsupported_extension", 112: "unrecognized_name",
	113: "bad_certificate_status_response", 115: "unknown_psk_identity",
	116: "certificate_required", 120: "no_application_protocol",
}

// pktTLSAlertNote explains the alerts that end real logins.
func pktTLSAlertNote(d byte) string {
	switch d {
	case 40:
		return "no protocol version, cipher suite or key share both sides accept"
	case 42:
		return "the peer rejected the certificate it was sent"
	case 45:
		return "the peer's certificate has expired"
	case 46:
		return "the certificate could not be verified"
	case 48:
		return "the peer does not trust the certificate's issuer — the CA file is missing or different"
	case 70:
		return "the peer does not support the offered protocol version (TLS minimum/maximum settings disagree)"
	case 71:
		return "the offered cipher suites are too weak for the peer"
	case 112:
		return "the server does not recognise the SNI name"
	case 116:
		return "the server requires a client certificate and none was sent"
	case 120:
		return "no ALPN protocol in common"
	}
	return ""
}

// pktTLSAlert describes a plaintext alert and puts its description into the
// caller's "TLS alert" issue, keeping the issue's kind.
func pktTLSAlert(p *pktPacket, level, desc byte) string {
	lv := "warning"
	if level == 2 {
		lv = "fatal"
	}
	name, ok := pktTLSAlertNames[desc]
	if !ok {
		name = fmt.Sprintf("alert %d", desc)
	}
	what := lv + " " + name
	if note := pktTLSAlertNote(desc); note != "" {
		what += " (" + note + ")"
	}
	for i, is := range p.Issues {
		if strings.HasPrefix(is, "TLS alert — ") {
			p.Issues[i] = "TLS alert — " + what + "; " + strings.TrimPrefix(is, "TLS alert — ")
			return "Alert: " + what
		}
	}
	if desc != 0 {
		p.Issues = append(p.Issues, "TLS alert — "+what)
	}
	return "Alert: " + what
}
