package main

import (
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The mask as it was before it was made faster: plain regular expressions over the whole text. The
// fast one must give the same text for every line.

func k8sMaskLineSlow(s string) string {
	if !strings.ContainsAny(s, "=:'") && !strings.Contains(s, "earer") {
		return s
	}
	s = k8sLogSecret.ReplaceAllStringFunc(s, func(m string) string {
		p := k8sLogSecret.FindStringSubmatch(m)
		switch strings.ToLower(strings.Trim(p[2], "*.")) {
		case "", "yes", "no", "true", "false", "null", "nil", "none":
			return m
		}
		return p[1] + k8sMasked
	})
	s = k8sLogIdent.ReplaceAllString(s, "${1}'"+k8sMasked+"'")
	s = k8sLogBearer.ReplaceAllString(s, "${1}"+k8sMasked)
	return k8sMaskTextSlow(s)
}

func k8sMaskTextSlow(s string) string {
	if len(s) < 4 {
		return s
	}
	lower := strings.ToLower(s)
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
	if has("://") {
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
		s = k8sMaskCommandsSlow(s)
	}
	if has("pass", "pwd", "secret", "token", "key", "cred", "auth") {
		s = k8sMaskPairsSlow(s, k8sPair, true)
		if has("-") {
			s = k8sMaskPairsSlow(s, k8sFlag, false)
		}
	}
	return s
}

// k8sMaskCommandsSlow masks what client programs are given on their command line: mysql -pXXX,
// mongosh -p XXX, valkey-cli -a XXX, curl -u user:XXX, pt-… p=XXX.
func k8sMaskCommandsSlow(s string) string {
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

// k8sMaskPairsSlow masks the value after each name re finds, when the name holds a secret.
func k8sMaskPairsSlow(s string, re *regexp.Regexp, pair bool) string {
	var out strings.Builder
	done := 0
	for pos := 0; pos < len(s); {
		m := re.FindStringSubmatchIndex(s[pos:])
		if m == nil {
			break
		}
		key, vs := s[pos+m[2]:pos+m[3]], pos+m[1]
		ks := pos + m[2]
		if !k8sHoldsSecret(strings.TrimLeft(key, "-/.")) {
			pos = vs
			continue
		}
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

func TestK8sMaskSameAsSlow(t *testing.T) {
	seen, n, bad := map[string]bool{}, 0, 0
	check := func(l string) {
		if seen[l] {
			return
		}
		seen[l] = true
		n++
		if a, b := k8sMaskLine(l), k8sMaskLineSlow(l); a != b && bad < 10 {
			bad++
			t.Errorf("not the same mask\n in   %.600q\n fast %.600q\n slow %.600q", l, a, b)
		}
		if a, b := k8sMaskText(l), k8sMaskTextSlow(l); a != b && bad < 10 {
			bad++
			t.Errorf("not the same mask of a text\n in   %.600q\n fast %.600q\n slow %.600q", l, a, b)
		}
	}
	// Pieces the rules look for, put together in every order.
	parts := []string{"password", "PASSWORD", "passwd", "token", "secret_key", "secretKey", "api-key", "access_key_id", "MYSQL_ROOT_PASSWORD", "auth", "monkey", "key/", "tls.key", "compass", "cred",
		"=", ":", ": ", " = ", "=>", ":=", "\"", "\\\"", "'", " ", "  ", "\t", "\n", "[0]", "[", "]", "{", "}", ",", ";", "&", "?", "/", ".", "-", "--", "_",
		"--password", "--token ", " -p", "-pabc", " -a ", " -u root:abc", "mysql", "mysqldump ", "mongosh ", "curl ", "pt-query-digest ", "valkey-cli", "redis-cli -a ", "sshpass -p ", "xtrabackup", "p=abc", ",p=x",
		"https://", "user:", "abc123", "hunter2", "@", "@tcp(", "@unix(", "host", "identified by ", "IDENTIFIED WITH x AS ", "'pw'", "Bearer ", "Authorization: Basic ", "abcdefghijklmnop1234", "set password = ",
		"requirepass ", "masterauth ", "stats auth ", "user bob on >", "name: ", "value: ", "\"name\":\"PASSWORD\",\"value\":\"x\"", "true", "null", "$(X)", "${Y}", "\u212a", "\u017f", "\u00e9", "\u2026", "to\u212aen", "pa\u017fsword", "|", "\r"}
	r := rand.New(rand.NewSource(7))
	for range 150000 {
		var b strings.Builder
		for range 1 + r.Intn(9) {
			b.WriteString(parts[r.Intn(len(parts))])
		}
		check(b.String())
	}
	files, _ := filepath.Glob("testdata/cluster-dump*.tar.gz")
	if dir := os.Getenv("OPS_MASK_CAPTURES"); dir != "" {
		l, _ := filepath.Glob(dir + "/*.tar.gz")
		files = append(files, l...)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		got, err := readOpArchive(data)
		if err != nil {
			t.Fatal(err)
		}
		for name, d := range got {
			step := 1
			if strings.Contains(name, "customresourcedefinitions") {
				step = 20
			}
			l := strings.Split(string(d), "\n")
			for i := 0; i < len(l); i += step {
				check(l[i])
			}
			if len(d) < 200000 {
				check(string(d))
			}
		}
	}
	t.Logf("%d texts", n)
}
