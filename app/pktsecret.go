package main

// pktsecret.go — secrets in a capture: where they are, and how they are kept out of
// every view.
//
// A capture taken on a lab node holds real credentials: a MySQL login with
// mysql_clear_password sends the password in a 14-byte packet, an LDAP simple bind
// carries it as an OCTET STRING, a PostgreSQL PasswordMessage, a Valkey AUTH, an HTTP
// Authorization header. The decoders never put those values in Info or Query; on top
// of that they mark the byte ranges here, so the hex dump can be masked as well and
// the packet can say "password, 13 bytes, hidden" without ever holding the value.
//
// A range is kept relative to the frame (the bytes the hex dump shows). Decoders see
// reassembled messages, not frames, so a secret is placed by finding the message that
// holds it in the frame's payload. A message that spans frames is placed by its tail;
// the part of a secret that crossed in an earlier frame is not masked there (in
// practice a password and the message around it fit one segment).

import (
	"bytes"
	"strconv"
	"strings"
)

// pktSecret is what the browser is told about one secret: its kind and size, never
// its value.
type pktSecret struct {
	Kind  string `json:"kind"`  // password | scramble | password hash | authorization
	Proto string `json:"proto"` // LDAP | MySQL | PostgreSQL | Valkey | HTTP | MongoDB
	Bytes int    `json:"bytes"`
	// Who is the account the secret belongs to, when the message names it: an LDAP
	// bind's DN, a MySQL or MongoDB login's user. A finding names it.
	Who string `json:"who,omitempty"`
}

// pktRange is a run of secret bytes inside a frame.
type pktRange struct{ off, n int }

// pktSecretMask is the byte a masked secret is shown as: '*'.
const pktSecretMask = 0x2a

// pktSecretText is how a hidden secret reads in Info: "password, 13 bytes, hidden".
func pktSecretText(kind string, n int) string {
	unit := "bytes"
	if n == 1 {
		unit = "byte"
	}
	return kind + ", " + strconv.Itoa(n) + " " + unit + ", hidden"
}

// pktMarkSecret records that ctx[off:off+n] is a secret. ctx is the message that holds
// it (as the decoder reassembled it); it is looked for in the frame's payload to find
// where the secret sits in the frame. The Secrets entry is added even when the bytes
// cannot be placed, so the packet still says it carries a secret.
func pktMarkSecret(p *pktPacket, ctx []byte, off, n int, kind, proto string) {
	if n <= 0 || off < 0 || off+n > len(ctx) {
		return
	}
	p.Secrets = append(p.Secrets, pktSecret{Kind: kind, Proto: proto, Bytes: n})
	pl := p.payload
	if len(pl) == 0 {
		return
	}
	start, found := 0, false
	if i := bytes.Index(pl, ctx); i >= 0 {
		start, found = i+off, true
	} else if secret := ctx[off : off+n]; n >= 4 && bytes.Contains(pl, secret) {
		start, found = bytes.Index(pl, secret), true
	} else {
		// The message began in an earlier frame and ends in this one: this frame
		// starts with a tail of ctx. Take the longest tail that matches.
		maxK := len(ctx) - 1
		if maxK > len(pl) {
			maxK = len(pl)
		}
		if maxK > 1<<16 {
			maxK = 1 << 16
		}
		for k := maxK; k >= 1; k-- {
			if bytes.Equal(pl[:k], ctx[len(ctx)-k:]) {
				start, found = k-len(ctx)+off, true
				break
			}
		}
	}
	if !found {
		return
	}
	end := start + n
	if start < 0 {
		start = 0
	}
	if end > len(pl) {
		end = len(pl)
	}
	if end <= start {
		return
	}
	p.secretRanges = append(p.secretRanges, pktRange{off: p.payOff + start, n: end - start})
}

// pktMaskFrame returns a copy of frame with every secret byte of p replaced by '*'.
// The frame itself (the capture buffer) is never written.
func pktMaskFrame(frame []byte, p *pktPacket) []byte {
	out := append([]byte(nil), frame...)
	if p == nil {
		return out
	}
	for _, r := range p.secretRanges {
		for i := r.off; i < r.off+r.n && i < len(out); i++ {
			if i >= 0 {
				out[i] = pktSecretMask
			}
		}
	}
	return out
}

// pktSecretWho names the account of the secret marked last, when it has none yet.
func pktSecretWho(p *pktPacket, who string) {
	if who = strings.TrimSpace(who); who == "" || len(p.Secrets) == 0 {
		return
	}
	if s := &p.Secrets[len(p.Secrets)-1]; s.Who == "" {
		s.Who = pktPrintable(who)
	}
}

// pktHasSecrets reports whether a packet carries a marked secret.
func (p *pktPacket) hasSecrets() bool { return len(p.Secrets) > 0 }

// ---------------------------------------------------------------- MySQL

// MySQL capability bits the auth data's framing depends on.
const (
	mysqlCapConnectWithDB    = 1 << 3
	mysqlCapSecureConnection = 1 << 15
	mysqlCapPluginAuth       = 1 << 19
	mysqlCapAuthLenEnc       = 1 << 21
)

// pktMySQLGreetingPlugin reads the auth plugin a greeting names. b starts after the
// version string's NUL.
func pktMySQLGreetingPlugin(b []byte) string {
	// conn id 4, auth data 1 (8), filler 1, caps low 2, charset 1, status 2, caps high 2,
	// auth data length 1, reserved 10, auth data 2 (max(13, len-8)), plugin name NUL.
	if len(b) < 4+8+1+2+1+2+2+1+10 {
		return ""
	}
	caps := uint32(b[13]) | uint32(b[14])<<8 | uint32(b[18])<<16 | uint32(b[19])<<24
	if caps&mysqlCapPluginAuth == 0 {
		return ""
	}
	alen := int(b[20])
	n2 := alen - 8
	if n2 < 13 {
		n2 = 13
	}
	off := 31 + n2
	if off >= len(b) {
		return ""
	}
	name := b[off:]
	if i := bytesIndexZero(name); i >= 0 {
		name = name[:i]
	}
	return pktPrintable(string(name))
}

// pktMySQLHandshakeSecret marks the auth response inside a HandshakeResponse41: the
// password itself when the plugin is mysql_clear_password, a scramble otherwise.
// It returns the secret's description for Info, or "".
func pktMySQLHandshakeSecret(p *pktPacket, c *pktConn, msg []byte) string {
	if len(msg) < 33 {
		return ""
	}
	caps := uint32(msg[0]) | uint32(msg[1])<<8 | uint32(msg[2])<<16 | uint32(msg[3])<<24
	rest := msg[32:]
	i := bytesIndexZero(rest)
	if i < 0 {
		return ""
	}
	off := 32 + i + 1
	if off >= len(msg) {
		return ""
	}
	var n, start int
	switch {
	case caps&mysqlCapAuthLenEnc != 0:
		v, w, ok := pktLenEncInt(msg[off:])
		if !ok {
			return ""
		}
		n, start = int(v), off+w
	case caps&mysqlCapSecureConnection != 0:
		n, start = int(msg[off]), off+1
	default:
		j := bytesIndexZero(msg[off:])
		if j < 0 {
			return ""
		}
		n, start = j, off
	}
	if n <= 0 || start+n > len(msg) {
		return ""
	}
	end := start + n
	if caps&(mysqlCapAuthLenEnc|mysqlCapSecureConnection) == 0 {
		end++ // the NUL
	}
	plugin := ""
	r := msg[min(end, len(msg)):]
	if caps&mysqlCapConnectWithDB != 0 {
		if j := bytesIndexZero(r); j >= 0 {
			r = r[j+1:]
		}
	}
	if caps&mysqlCapPluginAuth != 0 {
		if j := bytesIndexZero(r); j >= 0 {
			plugin = pktPrintable(string(r[:j]))
		}
	}
	if plugin != "" {
		c.extState().mysqlPlugin = plugin
	}
	kind := "scramble"
	if c.extState().mysqlPlugin == "mysql_clear_password" {
		kind = "password"
		if n > 0 && msg[start+n-1] == 0 {
			n-- // the clear-text plugin sends the password NUL-terminated
		}
	}
	pktMarkSecret(p, msg, start, n, kind, "MySQL")
	pktSecretWho(p, string(rest[:i]))
	return pktSecretText(kind, n)
}

// pktMySQLAuthData describes (and marks) a client packet sent during the auth phase
// after the handshake response: the answer to an AuthSwitchRequest or an
// AuthMoreData.
func pktMySQLAuthData(p *pktPacket, c *pktConn, msg []byte) string {
	plugin := c.extState().mysqlPlugin
	switch {
	case plugin == "mysql_clear_password":
		n := len(msg)
		if n > 0 && msg[n-1] == 0 {
			n--
		}
		pktMarkSecret(p, msg, 0, n, "password", "MySQL")
		pktSecretWho(p, c.user)
		if !c.tls {
			p.Issues = append(p.Issues,
				"MySQL clear-text password on an unencrypted connection — mysql_clear_password sends the password as-is, and it is in this capture (masked here); use TLS")
		}
		p.Query = "-- auth: mysql_clear_password"
		return "Auth response (mysql_clear_password): " + pktSecretText("password", n)
	case len(msg) == 1 && msg[0] == 0x02:
		return "Auth response: request the server's RSA public key"
	case len(msg) == 1 && msg[0] == 0x01:
		return "Auth response: request the server's public key"
	}
	kind := "scramble"
	if plugin == "caching_sha2_password" || plugin == "sha256_password" {
		if len(msg) >= 128 {
			kind = "encrypted password"
		}
	}
	pktMarkSecret(p, msg, 0, len(msg), kind, "MySQL")
	what := plugin
	if what == "" {
		what = "plugin data"
	}
	return "Auth response (" + what + "): " + pktSecretText(kind, len(msg))
}

// ---------------------------------------------------------------- PostgreSQL, Valkey, MongoDB, HTTP

// pgMarkPassword marks a PasswordMessage body (the password or "md5…" hash, NUL
// terminated) and returns how it reads in Info.
func pgMarkPassword(p *pktPacket, body []byte, kind string) string {
	n := len(body)
	if n > 0 && body[n-1] == 0 {
		n--
	}
	pktMarkSecret(p, body, 0, n, kind, "PostgreSQL")
	return pktSecretText(kind, n)
}

// pktValkeyMarkPassword marks an AUTH (or HELLO … AUTH) password, sent as a RESP bulk
// string, or inline as plain text.
func pktValkeyMarkPassword(p *pktPacket, pw string) {
	if pw == "" {
		return
	}
	bulk := []byte("$" + strconv.Itoa(len(pw)) + "\r\n" + pw + "\r\n")
	if bytes.Contains(p.payload, bulk) {
		pktMarkSecret(p, bulk, len(bulk)-len(pw)-2, len(pw), "password", "Valkey")
		return
	}
	pktMarkSecret(p, []byte(pw), 0, len(pw), "password", "Valkey")
}

// pktMongoMarkSASL marks the password inside a saslStart PLAIN payload (BinData:
// authzid NUL authcid NUL password). SCRAM's first message holds no secret.
func pktMongoMarkSASL(p *pktPacket, doc []bsonElem) {
	if !strings.EqualFold(bsonStr(mustGet(doc, "mechanism")), "PLAIN") {
		return
	}
	e, ok := bsonGet(doc, "payload")
	if !ok || e.Type != bsonBinary || len(e.Raw) < 5 {
		return
	}
	data := e.Raw[5:]
	i := bytes.IndexByte(data, 0)
	if i < 0 {
		return
	}
	j := bytes.IndexByte(data[i+1:], 0)
	if j < 0 {
		return
	}
	start := 5 + i + 1 + j + 1
	pktMarkSecret(p, e.Raw, start, len(e.Raw)-start, "password", "MongoDB")
	pktSecretWho(p, string(data[i+1:i+1+j]))
}

// pktHTTPMarkAuthorization marks the value of an HTTP Authorization (or
// Proxy-Authorization) header in a request head.
func pktHTTPMarkAuthorization(p *pktPacket, payload []byte) {
	head := payload
	if i := bytes.Index(head, []byte("\r\n\r\n")); i >= 0 {
		head = head[:i+2]
	}
	lower := bytes.ToLower(head)
	for _, h := range []string{"\nauthorization:", "\nproxy-authorization:"} {
		i := bytes.Index(lower, []byte(h))
		if i < 0 {
			continue
		}
		v := i + len(h)
		for v < len(head) && head[v] == ' ' {
			v++
		}
		end := bytes.IndexByte(head[v:], '\r')
		if end < 0 {
			end = len(head) - v
		}
		pktMarkSecret(p, payload, v, end, "authorization", "HTTP")
	}
}
