package main

import (
	"bytes"
	"encoding/binary"
	"strconv"
	"strings"
	"testing"
	"time"
)

// secretCap builds a captured connection (SYN included) on port, alternating client
// and server payloads, and decodes it as engine.
func secretCap(t *testing.T, port int, engine string, roles map[int]string, exchanges ...[]byte) ([]byte, *pktDecoded) {
	t.Helper()
	b := newPcap(pktLinkEther)
	cseq, sseq := uint32(1000), uint32(5000)
	b.frame(0, ethIPv4TCP(cliIP, srvIP, cliPort, port, cseq, 0, tcpSYN, 64240, nil))
	cseq++
	b.frame(time.Millisecond, ethIPv4TCP(srvIP, cliIP, port, cliPort, sseq, cseq, tcpSYN|tcpACK, 64240, nil))
	sseq++
	for i, payload := range exchanges {
		at := time.Duration(i+2) * time.Millisecond
		if i%2 == 0 {
			b.frame(at, ethIPv4TCP(cliIP, srvIP, cliPort, port, cseq, sseq, tcpACK|tcpPSH, 64240, payload))
			cseq += uint32(len(payload))
		} else {
			b.frame(at, ethIPv4TCP(srvIP, cliIP, port, cliPort, sseq, cseq, tcpACK|tcpPSH, 64240, payload))
			sseq += uint32(len(payload))
		}
	}
	d, err := pktDecode(b.buf, pktDecodeOpts{ServerPort: port, Engine: engine, PortRoles: roles})
	if err != nil {
		t.Fatal(err)
	}
	return b.buf, d
}

// assertSecret checks that the packet with number no marks exactly secret, as kind and
// proto, hides it from every text field, and masks it in the frame.
func assertSecret(t *testing.T, buf []byte, d *pktDecoded, no int, secret, kind, proto string) {
	t.Helper()
	p := packetNo(d, no)
	if p == nil {
		t.Fatalf("no packet %d", no)
	}
	want := pktSecret{Kind: kind, Proto: proto, Bytes: len(secret)}
	var got pktSecret
	if len(p.Secrets) == 1 {
		got = p.Secrets[0]
		got.Who = "" // whose it is is checked by the tests that know
	}
	if len(p.Secrets) != 1 || got != want {
		t.Errorf("#%d secrets %+v, want %+v (info %q)", no, p.Secrets, want, p.Info)
	}
	if got := pktSecretBytes(buf, p); len(got) != 1 || string(got[0]) != secret {
		t.Errorf("#%d secret range covers %q", no, got)
	}
	if strings.Contains(pktTextFields(p), secret) {
		t.Errorf("#%d secret in text: %q", no, pktTextFields(p))
	}
	frame := pktFrameOf(buf, p)
	masked := pktMaskFrame(frame, p)
	if bytes.Contains(masked, []byte(secret)) || len(masked) != len(frame) {
		t.Errorf("#%d secret visible in the masked frame", no)
	}
	if !bytes.Contains(frame, []byte(secret)) {
		t.Errorf("#%d the original frame should still hold the bytes", no)
	}
}

func TestPktSecretPostgresPasswordMessage(t *testing.T) {
	for _, tc := range []struct {
		code       byte
		pw, kind   string
		infoNeedle string
	}{
		{3, "pg-cleartext-pw", "password", "PasswordMessage (cleartext): password, 15 bytes, hidden"},
		{5, "md5a3556571e93b0d20722ba62be61e8c2d", "password hash", "PasswordMessage (md5 hash): password hash, 35 bytes, hidden"},
	} {
		auth := []byte{0, 0, 0, tc.code}
		if tc.code == 5 {
			auth = append(auth, 1, 2, 3, 4) // salt
		}
		buf, d := secretCap(t, pgClientPort, pktEnginePostgres, nil,
			pgStartup("user", "app", "database", "app"),
			pgMsg('R', auth),
			pgMsg('p', append([]byte(tc.pw), 0)),
			pgAuthOK())
		if !strings.Contains(infoOf(d, 5), tc.infoNeedle) {
			t.Errorf("info %q", infoOf(d, 5))
		}
		assertSecret(t, buf, d, 5, tc.pw, tc.kind, "PostgreSQL")
	}
}

func TestPktSecretValkeyAuth(t *testing.T) {
	resp := func(args ...string) []byte {
		s := "*" + strconv.Itoa(len(args)) + "\r\n"
		for _, a := range args {
			s += "$" + strconv.Itoa(len(a)) + "\r\n" + a + "\r\n"
		}
		return []byte(s)
	}
	buf, d := secretCap(t, 6379, pktEngineValkey, nil,
		resp("AUTH", "app", "valkey-pw-123"), []byte("+OK\r\n"),
		resp("HELLO", "3", "AUTH", "default", "other-pw-456"), []byte("%1\r\n+server\r\n+valkey\r\n"),
		resp("AUTH", "app"), []byte("+OK\r\n")) // a password equal to the user name
	assertSecret(t, buf, d, 3, "valkey-pw-123", "password", "Valkey")
	assertSecret(t, buf, d, 5, "other-pw-456", "password", "Valkey")
	p := packetNo(d, 7)
	if len(p.Secrets) != 1 || p.Secrets[0].Bytes != 3 {
		t.Errorf("short password: %+v", p.Secrets)
	}
	// The bulk string's own bytes, not the first "app" in the frame.
	frame := pktFrameOf(buf, p)
	r := p.secretRanges[0]
	if string(frame[r.off-2:r.off]) != "\r\n" || string(frame[r.off+r.n:r.off+r.n+2]) != "\r\n" {
		t.Errorf("short password placed at %d: %q", r.off, frame[r.off-4:r.off+5])
	}
}

func TestPktSecretHTTPAuthorization(t *testing.T) {
	buf, d := secretCap(t, patroniRESTPort, pktEnginePostgres, pktPGPortRoles(pgClientPort),
		[]byte("POST /switchover HTTP/1.1\r\nHost: p1:8008\r\nAuthorization: Basic YWRtaW46czNjcmV0\r\nContent-Length: 2\r\n\r\n{}"),
		[]byte("HTTP/1.1 200 OK\r\n\r\n"))
	assertSecret(t, buf, d, 3, "Basic YWRtaW46czNjcmV0", "authorization", "HTTP")
}

func TestPktSecretMongoSASLPlain(t *testing.T) {
	data := []byte("\x00ldapuser\x00mongo-ldap-pw")
	bin := bkey(bsonBinary, "payload")
	l := make([]byte, 4)
	binary.LittleEndian.PutUint32(l, uint32(len(data)))
	bin = append(append(append(bin, l...), 0), data...)
	cmd := bdoc(bInt32("saslStart", 1), bStr("mechanism", "PLAIN"), bin, bStr("$db", "$external"))
	buf, d := secretCap(t, mongoTestPort, pktEngineMongoDB, nil,
		mongoMsg(1, 0, cmd, ""), okReply(1))
	assertSecret(t, buf, d, 3, "mongo-ldap-pw", "password", "MongoDB")

	// SCRAM's first message holds no secret.
	scram := bdoc(bInt32("saslStart", 1), bStr("mechanism", "SCRAM-SHA-256"), bin, bStr("$db", "admin"))
	_, d = secretCap(t, mongoTestPort, pktEngineMongoDB, nil, mongoMsg(1, 0, scram, ""))
	if p := packetNo(d, 3); len(p.Secrets) != 0 {
		t.Errorf("SCRAM marked: %+v", p.Secrets)
	}
}

func TestPktSecretMySQLHandshake(t *testing.T) {
	// HandshakeResponse41 with CLIENT_PLUGIN_AUTH | SECURE_CONNECTION | PROTOCOL_41,
	// a 20-byte scramble, and mysql_native_password.
	scramble := []byte("0123456789abcdefghij")
	hr := make([]byte, 32)
	binary.LittleEndian.PutUint32(hr, 0x000a8205|mysqlCapPluginAuth|mysqlCapSecureConnection)
	hr = append(hr, "appuser\x00"...)
	hr = append(hr, byte(len(scramble)))
	hr = append(hr, scramble...)
	hr = append(hr, "mysql_native_password\x00"...)
	buf, d := secretCap(t, 3306, pktEngineMySQL, nil,
		nil, greeting("8.0.46"),
		mysqlPkt(1, hr), okPacket(2, 0, 0))
	// secretCap alternates: the first (empty) client payload is skipped by the decoder.
	var p *pktPacket
	for i := range d.Packets {
		if strings.Contains(d.Packets[i].Info, "Login request: user appuser") {
			p = &d.Packets[i]
		}
	}
	if p == nil {
		t.Fatalf("no login request")
	}
	assertSecret(t, buf, d, p.No, string(scramble), "scramble", "MySQL")
}
