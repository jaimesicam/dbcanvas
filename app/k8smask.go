package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"path"
	"regexp"
	"strings"

	"sigs.k8s.io/yaml"
	"unicode"
	"unicode/utf8"
)

// k8smask.go: what an object loses before DBCanvas keeps it. A Secret's values never pass this
// point; a configuration's passwords neither. Nothing after it can show or record them.
//
// Names stay readable: which Secret a pod reads (secretKeyRef.name, passwordSecret,
// usersSecretName) is what somebody looks for when it does not start. So does every setting that is
// only about passwords (password_encryption, validate_password.length).

const k8sMasked = "***"

// ---------------------------------------------------------------- which names hold a secret

// k8sKeyWords splits a name into lower-case words: MYSQL_ROOT_PASSWORD, validate_password.length,
// rootPassword and access-key-1 all come apart the same way. Digits at a word's end are dropped.
func k8sKeyWords(key string) []string {
	var out []string
	start := -1
	flush := func(end int) {
		if start >= 0 {
			if w := strings.TrimRight(strings.ToLower(key[start:end]), "0123456789"); w != "" {
				out = append(out, w)
			}
		}
		start = -1
	}
	up := func(c byte) bool { return c >= 'A' && c <= 'Z' }
	low := func(c byte) bool { return c >= 'a' && c <= 'z' }
	for i := 0; i < len(key); i++ {
		c := key[i]
		if !up(c) && !low(c) && !(c >= '0' && c <= '9') {
			flush(i)
			continue
		}
		if start >= 0 && up(c) && (low(key[i-1]) || (i+1 < len(key) && low(key[i+1]) && up(key[i-1]))) {
			flush(i)
		}
		if start < 0 {
			start = i
		}
	}
	flush(len(key))
	return out
}

func k8sWordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

var (
	// After the word for a secret, these make the name one about it: a policy, a place, a size.
	k8sAboutSecret = k8sWordSet(`name names file files path paths dir directory ref refs policy encryption lifetime history
		length len count type types enabled disabled enable disable size sizes ttl expiry expiration expire expires expired seconds
		required require current field rotation rotate manager store provider validation validator min max change changed reuse interval
		algorithm check checks mount selector version url uri endpoint issuer audience audiences namespace plugin prompt
		timeout rounds method methods mode format generator command hash method char case`)
	// Before it, these make it a fingerprint.
	k8sPrintOf = k8sWordSet("checksum applied")
	// What a "…Key" must follow to be the key itself. ssl_key and tls_key are files.
	k8sKeyOf = k8sWordSet("secret private access api encryption master signing account shared auth encrypt")
	// A camelCase "…Secret" names a Kubernetes Secret, except where the word is another service's.
	k8sSecretOf = k8sWordSet("client shared app api consumer oauth webhook")
	k8sNotPass  = k8sWordSet("compass bypass encompass surpass trespass")
)

// k8sHoldsSecret says whether a value under this name is a password, a token or a key.
func k8sHoldsSecret(key string) bool {
	if len(key) < 3 || len(key) > 200 {
		return false
	}
	lk := strings.ToLower(key)
	hit := false
	for _, s := range []string{"pass", "pwd", "secret", "token", "key", "cred", "auth"} {
		if strings.Contains(lk, s) {
			hit = true
			break
		}
	}
	if !hit {
		return false
	}
	words := k8sKeyWords(key)
	if n := len(words); n > 1 && words[n-1] == "secret" && !k8sSecretOf[words[n-2]] {
		if i := strings.LastIndex(key, "Secret"); i > 0 && !strings.ContainsRune("_-./", rune(key[i-1])) {
			return false // passwordSecret, credentialsSecret, serverTLSSecret
		}
	}
	for i, w := range words {
		before := ""
		if i > 0 {
			before = words[i-1]
		}
		term := w == "secret" || w == "pwd" || w == "credential" || w == "credentials" || w == "masterauth" ||
			(w == "key" && k8sKeyOf[before]) || (w == "auth" && before == "sst") ||
			(strings.HasSuffix(w, "pass") && !k8sNotPass[w])
		for _, s := range []string{"password", "passwords", "passwd", "passphrase", "token", "secretkey", "accesskey", "privatekey", "apikey", "mysqlpwd"} {
			term = term || strings.HasSuffix(w, s)
		}
		if !term || k8sPrintOf[before] {
			continue
		}
		about := false
		for _, x := range words[i+1:] {
			about = about || k8sAboutSecret[x]
		}
		// passwordKey says which key of a Secret holds it; a word for a file ends the name.
		if n := len(words); n > i+1 && words[n-1] == "key" && !k8sKeyOf[words[n-2]] {
			about = true
		}
		if !about {
			return true
		}
	}
	return false
}

var k8sAReference = regexp.MustCompile(`^(\$\([\w.]+\)|\$\{[^}]*\}|\$\w+|\{\{.*\}\}|<[\w -]+>)$`)

// k8sNoSecret is true for a value that gives nothing away: a switch, a reference, nothing at all.
func k8sNoSecret(key, v string) bool {
	switch strings.ToLower(strings.TrimRight(v, ").,;")) {
	case "", "true", "false", "yes", "no", "on", "off", "null", "none", "nil", "~", "[]", "{}", k8sMasked:
		return true
	}
	if strings.HasPrefix(v, "/") {
		// A place rather than a key: PWD, tls key files given as private_key=/etc/…
		if lk := strings.ToLower(key); strings.HasSuffix(lk, "key") || lk == "pwd" || lk == "oldpwd" {
			return true
		}
	}
	// A field that says which Secret, as pmm.secret does, names it by the custom of its operator.
	if lk := strings.ToLower(key); (lk == "secret" || strings.HasSuffix(lk, ".secret")) && k8sNamedSecret.MatchString(v) {
		return true
	}
	if strings.EqualFold(key, "encryptionKey") && strings.HasSuffix(v, "-mongodb-encryption-key") {
		return true // the name the MongoDB operator gives that Secret
	}
	return k8sAReference.MatchString(v)
}

var k8sNamedSecret = regexp.MustCompile(`^[a-z][a-z0-9.\-]*-secrets?$`)

// ---------------------------------------------------------------- text

var (
	k8sPEMKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY( BLOCK)?-----.*?(-----END [A-Z0-9 ]*PRIVATE KEY( BLOCK)?-----|\z)`)
	// The user may be empty; the password runs to the last @ before the path.
	k8sURLCred = regexp.MustCompile(`([A-Za-z][\w+.\-]*://[^\s:/@"']*:)([^\s"'/]+)@`)
	k8sGoDSN   = regexp.MustCompile(`(^|[\s"'=])([\w.\-]+:)[^\s"']+@((?:tcp|unix)\()`)
	// user:password@host, as an operator's own code puts it together. The host is an image's digest
	// in name:tag@sha256:…, and a password is told from a word by its letters and digits.
	k8sUserAt = regexp.MustCompile(`(^|[\s"'=(])([A-Za-z_][\w.\-]*:)([^\s"']{8,})@([A-Za-z0-9\[][\w.\-]*)`)
	// A name with a word for a secret in it, and what separates it from its value.
	k8sPair = regexp.MustCompile(`(?i)([\w.\-/]*(?:pass|pwd|secret|token|key|cred|auth)[\w.\-]*)(?:\[\w*\])?(\\*["'])?[ \t]*(?:=>|:=|[:=])[ \t]*`)
	k8sFlag = regexp.MustCompile(`(?i)(?:^|[\s"'])(--?[\w\-]*(?:pass|pwd|secret|token|key)[\w\-]*)[ \t]+`)
	k8sSQL  = regexp.MustCompile(`(?i)(\bidentified\s+(?:with\s+\S+\s+)?(?:by|as)\s+(?:password\s+)?|\bpassword(?:[ \t]+|\s*\(\s*)|\bset\s+password\b[^;\n]*?=\s*)(\\*'(?:[^'\\]|\\[^'])*\\*'|"[^"\n]*")`)
	// Settings that take their value after a space.
	k8sSpaced = regexp.MustCompile(`(?im)^(\s*(?:requirepass|masterauth|stats\s+auth|user\s+\S+\s+(?:insecure-)?password)[ \t]+)\S+`)
	k8sACL    = regexp.MustCompile(`(?im)^([ \t]*user[ \t][^\n]*?[ \t])[>#]\S+`)
	k8sBearer = regexp.MustCompile(`(?i)(\bbearer\s+)[\w.\-+/=~]{16,}`)
	k8sAuthHd = regexp.MustCompile(`(?i)(\bauthorization\\*["']?\s*[:=]\s*\\*["']?(?:basic|bearer|token|digest)\s+)[^\s"'\\]+`)
	// An environment variable written out inside a text: YAML, then JSON.
	k8sEnvYAML = regexp.MustCompile(`(?m)^([ \t]*(?:-[ \t]*)?(?:name|key):[ \t]*["']?([\w.\-]+)["']?[ \t]*\r?\n[ \t]*value:[ \t]*)(\S[^\n]*)`)
	k8sEnvJSON = regexp.MustCompile(`(\\*"(?:name|key)\\*"\s*:\s*\\*"([\w.\-]+)\\*"\s*,\s*\\*"value\\*"\s*:\s*)(\\*"(?:[^"\\]|\\[^"])*\\*")`)
	// A client program, and the words after it up to the end of that command.
	k8sClient  = regexp.MustCompile(`(?i)(?:^|[\s/"'(=])(mysql\w*|mariadb[\w\-]*|mariabackup|xtrabackup|innobackupex|mongo\w*|sshpass|curl|pt-[\w\-]+|(?:redis|valkey)-\w+)(?:["']?[ \t])((?:\\\r?\n|[^|;&\n])*)`)
	k8sShortP  = regexp.MustCompile(`((?:^|[\s"'])-p)([^\s"']+|"[^"]*"|'[^']*')`)
	k8sSpacedP = regexp.MustCompile(`((?:^|[\s"'])-p[ \t]+)([^\s\-][^\s]*)`)
	k8sSpacedA = regexp.MustCompile(`((?:^|[\s"'])-a[ \t]+)([^\s\-][^\s]*)`)
	k8sCurlU   = regexp.MustCompile(`((?:^|\s)(?:-u|--user)[ \t=]*["']?[^\s:"']+:)([^\s"']+)`)
	k8sToolDSN = regexp.MustCompile(`((?:^|[\s,"'])p=)([^,\s"']+)`)
)

func k8sMaskUserAt(u string) string {
	p := k8sUserAt.FindStringSubmatch(u)
	if strings.HasPrefix(p[4], "sha256") || strings.HasPrefix(p[4], "sha512") || strings.HasPrefix(p[3], "//") ||
		!strings.ContainsAny(p[3], "0123456789") || strings.IndexFunc(p[3], unicode.IsLetter) < 0 {
		return u
	}
	return p[1] + p[2] + k8sMasked + "@" + p[4]
}

// k8sTextHints are what a text must hold one of before any rule can match it.
var k8sTextHints = []string{"pass", "pwd", "secret", "token", "key", "cred", "auth", "identified", "://", "@", "-p", "-a ", "-u", "p=", "bearer", "user "}

func k8sMaskText(s string) string {
	if len(s) < 4 {
		return s
	}
	lower := k8sLower(s)
	hit := false
	for _, h := range k8sTextHints {
		if strings.Contains(lower, h) {
			hit = true
			break
		}
	}
	if !hit {
		return s
	}
	has := func(sub ...string) bool {
		for _, x := range sub {
			if strings.Contains(lower, x) {
				return true
			}
		}
		return false
	}
	if has("private key") {
		s = k8sPEMKey.ReplaceAllString(s, k8sMasked)
	}
	if has("://") && has("@") {
		s = k8sURLCred.ReplaceAllStringFunc(s, func(u string) string {
			p := k8sURLCred.FindStringSubmatch(u)
			if k8sAReference.MatchString(p[2]) {
				return u
			}
			return p[1] + k8sMasked + "@"
		})
	}
	if has("@tcp(", "@unix(") {
		s = k8sGoDSN.ReplaceAllString(s, "${1}${2}"+k8sMasked+"@${3}")
	}
	if has("@") {
		s = k8sUserAt.ReplaceAllStringFunc(s, k8sMaskUserAt)
	}
	if has("identified", "password") {
		s = k8sSQL.ReplaceAllString(s, "${1}'"+k8sMasked+"'")
	}
	if has("requirepass", "masterauth", "stats", "password") {
		s = k8sSpaced.ReplaceAllString(s, "${1}"+k8sMasked)
	}
	if has("user ") {
		s = k8sACL.ReplaceAllStringFunc(s, func(l string) string {
			m := k8sACL.FindStringSubmatch(l)
			if !strings.Contains(m[1], " on") && !strings.Contains(m[1], " off") {
				return l
			}
			return m[1] + k8sMasked
		})
	}
	if has("bearer") {
		s = k8sBearer.ReplaceAllString(s, "${1}"+k8sMasked)
	}
	if has("authorization") {
		s = k8sAuthHd.ReplaceAllString(s, "${1}"+k8sMasked)
	}
	if has("value") {
		s = k8sMaskNamed(k8sEnvYAML, s)
		s = k8sMaskNamed(k8sEnvJSON, s)
	}
	if has("-p", "-a ", "-u", "p=", "--user") {
		s = k8sMaskCommands(s)
	}
	if has("pass", "pwd", "secret", "token", "key", "cred", "auth") {
		s = k8sMaskPairs(s, k8sPair, true)
		if k8sMayFlag(s) {
			s = k8sMaskPairs(s, k8sFlag, false)
		}
	}
	return s
}

// k8sMaskNamed masks the third part of a match when the second is a secret's name.
func k8sMaskNamed(re *regexp.Regexp, s string) string {
	return re.ReplaceAllStringFunc(s, func(m string) string {
		p := re.FindStringSubmatch(m)
		if !k8sHoldsSecret(p[2]) || k8sNoSecret(p[2], strings.Trim(p[3], `\"' `)) {
			return m
		}
		if i := strings.IndexByte(p[3], '"'); i >= 0 && i < 8 {
			return p[1] + p[3][:i+1] + k8sMasked + p[3][:i+1]
		}
		return p[1] + k8sMasked
	})
}

// k8sMaskCommands masks what client programs are given on their command line: mysql -pXXX,
// mongosh -p XXX, valkey-cli -a XXX, curl -u user:XXX, pt-… p=XXX.
func k8sMaskCommands(s string) string {
	if !k8sHasAny(k8sLower(s), k8sClients) {
		return s
	}
	at := k8sClient.FindAllStringSubmatchIndex(s, -1)
	if at == nil {
		return s
	}
	mask := func(re *regexp.Regexp, t string) string {
		return re.ReplaceAllStringFunc(t, func(m string) string {
			p := re.FindStringSubmatch(m)
			if k8sNoSecret("", strings.Trim(p[2], `"'`)) {
				return m
			}
			return p[1] + k8sMasked
		})
	}
	for i := len(at) - 1; i >= 0; i-- {
		m := at[i]
		prog, rest := strings.ToLower(s[m[2]:m[3]]), s[m[4]:m[5]]
		switch {
		case prog == "curl":
			rest = mask(k8sCurlU, rest)
		case strings.HasPrefix(prog, "redis"), strings.HasPrefix(prog, "valkey"):
			rest = mask(k8sSpacedA, rest)
		default:
			rest = mask(k8sShortP, rest)
			if strings.HasPrefix(prog, "mongo") || prog == "sshpass" {
				rest = mask(k8sSpacedP, rest)
			}
			if strings.HasPrefix(prog, "pt-") {
				rest = mask(k8sToolDSN, rest)
			}
		}
		s = s[:m[4]] + rest + s[m[5]:]
	}
	return s
}

// ---------------------------------------------------------------- the same rules, sooner
//
// Most of a log's lines have a word like "key" somewhere, and an expression that begins with a run of
// letters tries every letter of the line. A match has to hold one of a few words, so the search goes
// from word to word instead, and tries the expression there only. TestK8sMaskSameAsSlow holds it to the
// plain way.

var (
	k8sClients    = []string{"mysql", "mariadb", "mariabackup", "xtrabackup", "innobackupex", "mongo", "sshpass", "curl", "pt-", "redis-", "valkey-"}
	k8sPairHints  = []string{"pass", "pwd", "secret", "token", "key", "cred", "auth"}
	k8sGoneWords  = regexp.MustCompile(`^(?:secrets?|configmaps?) \\*"[\w.\-/]+\\*" (?:not found|is forbidden)`)
	k8sPairHere   = regexp.MustCompile("^" + strings.Replace(k8sPair.String(), "(?i)", "(?i:", 1) + ")")
	k8sPairName   = k8sCharSet(true, "./-")
	k8sPairTail   = k8sCharSet(true, "./-[]\\\"' \t:=>")
	k8sFoldedSign = []string{"\u212a", "\u017f"} // to a regular expression without case these are a k and an s
)

func k8sCharSet(word bool, more string) (t [256]bool) {
	for c := range 256 {
		b := byte(c)
		t[c] = word && (b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z') || strings.IndexByte(more, b) >= 0
	}
	return t
}

func k8sHasAny(s string, l []string) bool {
	for _, x := range l {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

// k8sLower is a text in small letters with every byte in its place, but for the two signs above.
func k8sLower(s string) string {
	up := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 && k8sHasAny(s, k8sFoldedSign) {
			return strings.ReplaceAll(strings.ToLower(s), "\u017f", "s")
		}
		up = up || s[i] >= 'A' && s[i] <= 'Z'
		if s[i] >= 0x80 {
			break
		}
	}
	if !up && !strings.ContainsAny(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return s
	}
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// k8sMayFlag: k8sFlag needs a dash that begins a word.
func k8sMayFlag(s string) bool {
	for i := 0; ; i++ {
		j := strings.IndexByte(s[i:], '-')
		if j < 0 {
			return false
		}
		if i += j; i == 0 || strings.IndexByte(" \t\n\r\f\v\"'", s[i-1]) >= 0 {
			return true
		}
	}
}

// k8sJump goes through a text from one of the words to the next.
type k8sJump struct {
	s, low string
	hints  []string
	next   []int // where each word stands next; -1 where it does not any more
}

// k8sJumpIn is nil for a text with one of the two signs: there the plain way is taken.
func k8sJumpIn(s string, hints []string) *k8sJump {
	low := k8sLower(s)
	if len(low) != len(s) || k8sHasAny(s, k8sFoldedSign) {
		return nil
	}
	j := &k8sJump{s: s, low: low, hints: hints, next: make([]int, len(hints))}
	for i, h := range hints {
		j.next[i] = strings.Index(low, h)
	}
	return j
}

// find is what re.FindStringSubmatchIndex(s[pos:]) gives, for an expression that is a run of the
// characters in name with one of the words in it, and then something. here is that expression, held
// to the start of the text; it reads no further than the characters in tail, where that is given.
func (j *k8sJump) find(here *regexp.Regexp, name, tail *[256]bool, pos int) []int {
	for at := pos; ; {
		h := -1
		for i, n := range j.next {
			if n >= 0 && n < at {
				if n = strings.Index(j.low[at:], j.hints[i]); n >= 0 {
					n += at
				}
				j.next[i] = n
			}
			if n >= 0 && (h < 0 || n < h) {
				h = n
			}
		}
		if h < 0 {
			return nil
		}
		from, to := h, h
		for from > at && name[j.s[from-1]] {
			from--
		}
		for to < len(j.s) && name[j.s[to]] {
			to++
		}
		end := len(j.s)
		if tail != nil {
			for end = to; end < len(j.s) && tail[j.s[end]]; {
				end++
			}
		}
		if m := here.FindStringSubmatchIndex(j.s[from:end]); m != nil {
			for i := range m {
				if m[i] >= 0 {
					m[i] += from - pos
				}
			}
			return m
		}
		at = to
	}
}

// k8sSaysGone: the words behind the colon are the kubelet's, not a value. A YAML file may break its line
// after the first of them.
func k8sSaysGone(s string, ks, vs int) bool {
	if k8sGoneWords.MatchString(s[vs:min(len(s), vs+400)]) {
		return true
	}
	line, _, _ := strings.Cut(s[vs:min(len(s), vs+20)], "\n")
	word := strings.TrimSpace(line)
	return (word == "secret" || word == "configmap") && strings.Contains(s[max(0, ks-12):ks], `volume "`)
}

// k8sMaskPairs masks the value after each name re finds, when the name holds a secret.
func k8sMaskPairs(s string, re *regexp.Regexp, pair bool) string {
	var out strings.Builder
	done := 0
	var jump *k8sJump
	if pair {
		jump = k8sJumpIn(s, k8sPairHints)
	}
	for pos := 0; pos < len(s); {
		var m []int
		if jump != nil {
			m = jump.find(k8sPairHere, &k8sPairName, &k8sPairTail, pos)
		} else {
			m = re.FindStringSubmatchIndex(s[pos:])
		}
		if m == nil {
			break
		}
		key, vs := s[pos+m[2]:pos+m[3]], pos+m[1]
		ks := pos + m[2]
		if !k8sHoldsSecret(strings.TrimLeft(key, "-/.")) {
			pos = vs
			continue
		}
		// The kubelet's own words behind a volume that is named after its Secret:
		// failed for volume "encryption-key" : secret "encryption-key" not found
		if pair && k8sSaysGone(s, ks, vs) {
			pos = vs
			continue
		}
		from, to := k8sValueAt(s, ks, vs, pair)
		if to <= from || k8sNoSecret(strings.TrimLeft(key, "-"), strings.TrimSpace(s[from:to])) || (!pair && s[from] == '-') {
			pos = max(vs, pos+m[1])
			continue
		}
		out.WriteString(s[done:from])
		out.WriteString(k8sMasked)
		done, pos = to, to
	}
	if done == 0 {
		return s
	}
	out.WriteString(s[done:])
	return out.String()
}

// k8sValueAt finds the value that starts at vs, for a name that starts at ks. from == to when
// there is none to mask: nothing there, or an object whose own names are looked at next.
func k8sValueAt(s string, ks, vs int, pair bool) (from, to int) {
	if vs >= len(s) {
		return vs, vs
	}
	rest := s[vs:]
	// Quoted, with as many backslashes as the text is nested deep.
	n := 0
	for n < len(rest) && rest[n] == '\\' {
		n++
	}
	if n < len(rest) && (rest[n] == '"' || rest[n] == '\'') {
		quote := rest[:n+1]
		for i := n + 1; i < len(rest); {
			j := strings.Index(rest[i:], quote)
			if j < 0 {
				break
			}
			end := i + j
			b := 0
			for end-1-b > n && rest[end-1-b] == '\\' {
				b++
			}
			// A quote with more backslashes in front than the opening one is part of the value.
			if (n == 0 && b%2 == 0) || (n > 0 && b == 0) {
				return vs + n + 1, vs + end
			}
			i = end + len(quote)
		}
		return vs + n + 1, len(s) // cut short
	}
	lineStart := strings.LastIndexByte(s[:ks], '\n') + 1
	lead := s[lineStart:ks]
	eol := strings.IndexByte(rest, '\n')
	if eol < 0 {
		eol = len(rest)
	}
	line := strings.TrimRight(rest[:eol], " \t\r")
	if line == "" || line[0] == '\r' {
		return vs, vs
	}
	if line[0] == '{' && !strings.HasPrefix(line, "{{") {
		return vs, vs
	}
	if line[0] == '[' {
		if i := strings.IndexByte(rest, ']'); i > 0 && !strings.Contains(rest[:i], "{") {
			return vs + 1, vs + i
		}
		return vs, vs
	}
	// A YAML block: the lines indented deeper than the name.
	if (line[0] == '|' || line[0] == '>') && len(line) <= 3 {
		indent := len(lead) - len(strings.TrimLeft(lead, " \t-"))
		from = vs + eol + 1
		to = from
		for to < len(s) {
			e := strings.IndexByte(s[to:], '\n')
			if e < 0 {
				e = len(s) - to
			}
			l := s[to : to+e]
			if t := strings.TrimLeft(l, " \t"); t != "" && len(l)-len(t) <= indent {
				break
			}
			to = min(to+e+1, len(s))
		}
		if to > from {
			if first := strings.TrimLeft(s[from:to], " \t"); first != "" {
				from = to - len(first)
			}
			if s[to-1] == '\n' {
				to--
			}
		}
		return from, max(from, to)
	}
	lead = strings.ToLower(strings.TrimLeft(lead, " \t-"))
	if pair && (strings.Trim(lead, `\"'`) == "" || lead == "export " || lead == "set " || lead == "env ") {
		return vs, vs + len(line)
	}
	// In the middle of a line: up to a space, or to what ends a value where it stands.
	stop := " \t\"'`"
	before := byte(0)
	if ks > 0 {
		before = s[ks-1]
	}
	switch {
	case before == '&' || before == '?':
		stop += "&#"
	case before == ';':
		stop += ";"
	}
	if strings.Contains(lead, "{") {
		stop += ",}"
	}
	if i := strings.IndexAny(line, stop); i >= 0 {
		return vs, vs + i
	}
	return vs, vs + len(line)
}

// ---------------------------------------------------------------- objects

// k8sKeep turns an object as the API server sent it into the form that is kept: values masked,
// the last-applied copy dropped, managed fields reduced to who wrote and when.
func k8sKeep(doc map[string]any) {
	meta, _ := doc["metadata"].(map[string]any)
	if meta != nil {
		if ann, ok := meta["annotations"].(map[string]any); ok {
			// Whole copies of the object as it was applied, a Secret's values among it. K3s keeps
			// its copy packed (gzip, base64), so no rule below would see into it.
			delete(ann, "kubectl.kubernetes.io/last-applied-configuration")
			delete(ann, "objectset.rio.cattle.io/applied")
			for k, v := range ann {
				if s, ok := v.(string); ok {
					if strings.HasPrefix(s, "H4sI") && len(s) > 40 { // gzip: nobody can say what is in it
						ann[k] = k8sMasked
					} else if k8sHoldsSecret(k[strings.LastIndexByte(k, '/')+1:]) && !k8sNoSecret(k, s) {
						ann[k] = k8sMasked
					} else {
						ann[k] = k8sMaskPacked(s)
					}
				}
			}
			if len(ann) == 0 {
				delete(meta, "annotations")
			}
		}
		if mf, ok := meta["managedFields"].([]any); ok {
			for _, m := range mf {
				if f, ok := m.(map[string]any); ok {
					delete(f, "fieldsV1")
					delete(f, "fieldsType")
				}
			}
		}
	}
	switch doc["kind"] {
	case "Secret":
		for _, f := range []string{"data", "stringData"} {
			if d, ok := doc[f].(map[string]any); ok {
				for k := range d {
					d[k] = k8sMasked
				}
			}
		}
		return
	case "ConfigMap":
		if d, ok := doc["data"].(map[string]any); ok {
			for k, v := range d {
				s, _ := v.(string)
				d[k] = k8sMaskFile(k, s)
			}
		}
		if d, ok := doc["binaryData"].(map[string]any); ok {
			for k := range d {
				d[k] = "(binary)"
			}
		}
		return
	case "Node":
		// Every image a node holds: megabytes over a recording, and nobody asks a board for it.
		if st, ok := doc["status"].(map[string]any); ok {
			delete(st, "images")
		}
	}
	for k, v := range doc {
		if k != "metadata" && k != "kind" && k != "apiVersion" {
			doc[k] = k8sMaskValue(k, v)
		}
	}
}

var (
	k8sConfigFile = regexp.MustCompile(`(?i)\.(conf|cnf|cfg|config|ya?ml|json|properties|ini|toml|sh|sql|xml|py|lua|te?mpl|tpl|env|crt|cert|js)$`)
	k8sKeyFile    = regexp.MustCompile(`(?i)(^\.?pgpass|^userlist\.txt$|htpasswd|^id_(rsa|ecdsa|ed25519)$|\.key$|key-?file$|\.jks$|\.keytab$)`)
)

// k8sMaskFile masks one entry of a ConfigMap: a file, or a single value under a name.
func k8sMaskFile(name, s string) string {
	switch {
	case s == "":
		return s
	case k8sKeyFile.MatchString(name):
		return k8sMasked
	case !k8sConfigFile.MatchString(name) && k8sHoldsSecret(name) && !k8sNoSecret(name, s):
		return k8sMasked
	}
	return k8sMaskText(s)
}

// k8sMaskPacked masks a text that may be an object packed as base64: the Percona operators keep
// the last configuration they applied that way, passwords and all.
func k8sMaskPacked(s string) string {
	if len(s) >= 40 && !strings.ContainsAny(s, " :{") {
		b, err := base64.StdEncoding.DecodeString(s)
		if err == nil && utf8.Valid(b) && len(b) > 0 && (b[0] == '{' || b[0] == '[') {
			if t := string(b); k8sMaskText(t) != t {
				return k8sMasked
			}
		}
	}
	return k8sMaskText(s)
}

// k8sMaskValue masks strings under names that say they hold a secret, and an environment
// variable's value when its own name does. A field that only names a Secret stays readable.
func k8sMaskValue(key string, v any) any { return k8sMaskUnder("", key, v, false) }

func k8sMaskUnder(parent, key string, v any, client bool) any {
	switch t := v.(type) {
	case map[string]any:
		for _, id := range []string{"name", "key"} {
			n, _ := t[id].(string)
			if val, ok := t["value"].(string); ok && n != "" && k8sHoldsSecret(n) && !k8sNoSecret(n, val) {
				t["value"] = k8sMasked
			}
		}
		// A container's args belong to its command.
		cmd, _ := t["command"].([]any)
		cl := k8sIsClient(cmd)
		for k, x := range t {
			if k == "value" && key != "" && k8sHoldsSecret(key) {
				if s, ok := x.(string); ok && !k8sNoSecret(key, s) {
					t[k] = k8sMasked
					continue
				}
			}
			t[k] = k8sMaskUnder(key, k, x, cl && k == "args")
		}
	case []any:
		if len(t) > 0 {
			if _, ok := t[0].(string); ok {
				k8sMaskArgs(key, t, client || k8sIsClient(t))
				return v
			}
		}
		for i, x := range t {
			t[i] = k8sMaskUnder(parent, key, x, false)
		}
	case string:
		// Under "secrets" (a MongoDB cluster's) every value is the name of one.
		if parent != "secrets" && k8sHoldsSecret(key) && !k8sNoSecret(key, t) {
			return k8sMasked
		}
		return k8sMaskText(t)
	}
	return v
}

var k8sClientWord = regexp.MustCompile(`(?i)^(\S*/)?(mysql\w*|mariadb[\w\-]*|mariabackup|xtrabackup|mongo\w*|sshpass|(redis|valkey)-\w+)$`)

// k8sIsClient says whether a command line, word by word, is a database client's.
func k8sIsClient(words []any) bool {
	for _, w := range words {
		s, _ := w.(string)
		if k8sClientWord.MatchString(s) || strings.HasPrefix(s, "-uroot") {
			return true
		}
	}
	return false
}

// k8sMaskArgs masks a command given word by word, where a password can be a word of its own.
func k8sMaskArgs(key string, words []any, client bool) {
	named := k8sHoldsSecret(key)
	flag := ""
	for i, x := range words {
		s, ok := x.(string)
		if !ok {
			continue
		}
		was := flag
		flag = ""
		switch {
		case named && !k8sNoSecret(key, s):
			words[i] = k8sMasked
		case was != "" && !strings.HasPrefix(s, "-") && !k8sNoSecret(was, s):
			words[i] = k8sMasked
		case client && len(s) > 2 && strings.HasPrefix(s, "-p") && !k8sNoSecret("", s[2:]):
			words[i] = "-p" + k8sMasked
		default:
			words[i] = k8sMaskText(s)
			if strings.HasPrefix(s, "-") && !strings.ContainsAny(s, "= ") {
				if k8sHoldsSecret(strings.TrimLeft(s, "-")) || (client && (s == "-a" || s == "-p")) {
					flag = strings.TrimLeft(s, "-") + "_password"
				}
			}
		}
	}
}

// k8sKeepItem decodes one object and masks it. apiVersion and kind fill what a list's items omit.
func k8sKeepItem(raw []byte, apiVersion, kind string) (k3dRawItem, error) {
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // a WAL position or a generation keeps every digit
	if err := dec.Decode(&doc); err != nil {
		return k3dRawItem{}, err
	}
	if s, _ := doc["kind"].(string); s == "" {
		doc["kind"] = kind
	}
	if s, _ := doc["apiVersion"].(string); s == "" {
		doc["apiVersion"] = apiVersion
	}
	sum := k8sSecretSum(doc)
	k8sKeep(doc)
	b, err := json.Marshal(doc)
	if err != nil {
		return k3dRawItem{}, err
	}
	var it k3dRawItem
	if err = json.Unmarshal(b, &it); err == nil && sum != "" {
		k8sRemember(&it, "secretsum", func() string { return sum })
	}
	return it, err
}

// k8sMaskLog masks a text line by line, as the stream does.
func k8sMaskLog(s string) string {
	lines := strings.Split(k8sPEMKey.ReplaceAllString(s, k8sMasked), "\n")
	for i, l := range lines {
		lines[i] = k8sMaskLine(l)
	}
	return strings.Join(lines, "\n")
}

// k8sMaskYAML masks objects printed as YAML or JSON: one, a list, or several documents. kind is
// what they are when they do not say. What cannot be read as an object is masked as text, and
// not shown at all when it should have been a Secret.
func k8sMaskYAML(s, kind string) string {
	for _, k := range []string{"Secret", "ConfigMap"} {
		if strings.EqualFold(kind, k) {
			kind = k
		}
	}
	docs := strings.Split(s, "\n---")
	for i, text := range docs {
		var doc map[string]any
		if err := yaml.Unmarshal([]byte(text), &doc); err != nil || doc == nil {
			if docs[i] = k8sMaskLog(text); err != nil && kind == "Secret" {
				docs[i] = "# Not shown: this should be a Secret, and it cannot be read as one."
			}
			continue
		}
		items, list := doc["items"].([]any)
		if !list {
			items = []any{doc}
		}
		for _, it := range items {
			if o, ok := it.(map[string]any); ok {
				had, _ := o["kind"].(string)
				if had == "" {
					o["kind"] = kind
				}
				k8sKeep(o)
				if had == "" {
					delete(o, "kind")
				}
			}
		}
		b, err := yaml.Marshal(doc)
		if err != nil {
			return ""
		}
		docs[i] = strings.TrimSuffix(string(b), "\n")
		if i > 0 {
			docs[i] = "\n" + docs[i]
		}
	}
	return strings.Join(docs, "\n---")
}

// k8sMaskArchiveFile masks one file of a capture: its objects as objects, the rest as a log.
func k8sMaskArchiveFile(name, s string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".yaml", ".yml", ".json":
		return k8sMaskYAML(s, k3dResourceKind(name))
	}
	return k8sMaskLog(s)
}

// k8sSumKey is made anew by every process: a sum says that a Secret's values changed (a renewed
// certificate), never what they are, and is not written anywhere.
var k8sSumKey = func() []byte { b := make([]byte, 32); rand.Read(b); return b }()

func k8sSecretSum(doc map[string]any) string {
	if doc["kind"] != "Secret" {
		return ""
	}
	h := hmac.New(sha256.New, k8sSumKey)
	b, _ := json.Marshal([]any{doc["data"], doc["stringData"]})
	h.Write(b)
	return string(h.Sum(nil))
}

// k8sSecretRenewed says whether a Secret holds other values than it did, when both were read by
// this process.
func k8sSecretRenewed(was, now *k3dRawItem) bool {
	if now.Kind != "Secret" {
		return false
	}
	none := func() string { return "" }
	a, b := k8sRemember(was, "secretsum", none), k8sRemember(now, "secretsum", none)
	return a != "" && b != "" && a != b
}

// k8sSecretKey answers like a regular expression would, for callers with only a name.
var k8sSecretKey k8sSecretNames

type k8sSecretNames struct{}

func (k8sSecretNames) MatchString(key string) bool { return k8sHoldsSecret(key) }
