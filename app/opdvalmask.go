package main

import (
	"regexp"
	"strings"
	"sync"
	"unicode"
)

// opdvalmask.go: what of an operator's memory is hidden until somebody reveals it. The rules for
// names and texts are the ones of Kubernetes States (k8smask.go). A Go value says more than a YAML
// line, so there are more: a map[string][]byte is a Secret's data whatever its keys are called
// ("root", "monitor"), a private key is one by its type, and a value once seen in a Secret stays
// hidden under any other name.

type opdHide int

const (
	opdShow     opdHide = iota
	opdHideAll          // the value itself
	opdHideKids         // everything under it; what there is stays visible
)

// opdSpot is where a value stands: a Go value does not know its own name.
type opdSpot struct {
	name   string
	key    string // for an element: the name of the list it is in
	hidden bool   // under something hidden
	plain  bool   // the name sounds like a secret and is the name of one
	file   bool   // an entry of a ConfigMap
	as     string // the text to show, when only a part of it is hidden
}

// nameOf is the name a secret would be known by.
func (s opdSpot) nameOf() string {
	if s.plain {
		return ""
	}
	return orDefault(s.key, s.name)
}

type opdMasker struct {
	off    bool
	book   *opdSecretBook
	masked int // how often something was hidden in a text
}

// Names k8sHoldsSecret leaves alone because a YAML never has them, or has them for something else.
var opdSecretNames = regexp.MustCompile(`(?i)^(pw|pswd|creds?|authorization|proxy-authorization|cookie|set-cookie|x-vault-token|verifier|keydata|keypem|private_?key_?(data|pem|bytes)?|.*(pass|password|pwd)_?(hash|bytes|value|str|string)s?|(old|new|curr|current|prev)_?(pass|pw)|(tokens|secretkeys|apikeys))$`)

var opdPrivateKeys = map[string]bool{
	"crypto/rsa.PrivateKey": true, "crypto/ecdsa.PrivateKey": true, "crypto/ed25519.PrivateKey": true, "crypto/ecdh.PrivateKey": true,
	"crypto/dsa.PrivateKey": true, "github.com/percona/percona-postgresql-operator/v2/internal/pki.PrivateKey": true,
	"github.com/percona/percona-postgresql-operator/internal/pki.PrivateKey": true,
}

func opdHoldsSecret(name string) bool {
	return k8sHoldsSecret(name) || len(name) > 1 && len(name) < 100 && opdSecretNames.MatchString(name)
}

func opdSecretMap(x *dlvVariable) bool {
	if x.Kind != dkMap {
		return false
	}
	return strings.HasSuffix(x.Type, "map[string][]uint8") || strings.HasSuffix(x.RealType, "map[string][]uint8") ||
		len(x.Children) > 1 && x.Children[0].Kind == dkString && opdIsBytes(&x.Children[1]) && x.Children[1].Kind == dkSlice
}

// hides decides over a value, after reading through pointers.
func (m *opdMasker) hides(x *dlvVariable, at opdSpot) opdHide {
	if m.off {
		return opdShow
	}
	if opdPrivateKeys[opdTypeOf(x)] || at.as != "" {
		return opdHideAll
	}
	bytes := opdIsBytes(x)
	scalar := x.Kind == dkString || bytes
	if scalar && x.Len == 0 {
		return opdShow
	}
	if at.hidden {
		// Numbers too: a byte that was not recognised as one would give the value away.
		if scalar || x.Kind >= dkInt && x.Kind <= dkFloat64 || opdTypeOf(x) == "math/big.Int" {
			return opdHideAll
		}
		return opdHideKids
	}
	if opdSecretMap(x) && !at.plain {
		return opdHideKids
	}
	if at.plain || !opdHoldsSecret(at.nameOf()) {
		return opdShow
	}
	switch {
	case x.Kind == dkString:
		if k8sNoSecret(at.nameOf(), x.Value) {
			return opdShow
		}
		return opdHideAll
	case bytes:
		return opdHideAll
	case x.Kind == dkSlice || x.Kind == dkArray || x.Kind == dkMap:
		// Several of them, when they are plain: a list of Secret objects is not hidden for its name.
		if n := len(x.Children); n > 0 {
			if e := opdFollow(&x.Children[n-1]).v; e.Kind == dkString || opdIsBytes(e) {
				return opdHideKids
			}
		} else if strings.HasSuffix(x.Type, "string") || strings.HasSuffix(x.Type, "[]uint8") {
			return opdHideKids
		}
	}
	return opdShow
}

// fields gives each field of a struct its place.
func (m *opdMasker) fields(x *dlvVariable, at opdSpot) []opdSpot {
	out := make([]opdSpot, len(x.Children))
	imp, typ := opdSplitType(x.Type)
	named, value := "", -1
	for i := range x.Children {
		c := &x.Children[i]
		out[i] = opdSpot{name: c.Name, hidden: at.hidden}
		switch c.Name {
		case "Name", "Key", "name", "key":
			if c.Kind == dkString && named == "" {
				named = c.Value
			}
		case "Value", "value":
			value = i
		}
	}
	if m.off {
		return out
	}
	set := func(field string, f func(s *opdSpot)) {
		for i := range out {
			if out[i].name == field {
				f(&out[i])
			}
		}
	}
	switch {
	case imp == "k8s.io/api/core/v1" && typ == "Secret":
		set("Data", func(s *opdSpot) { s.hidden = true })
		set("StringData", func(s *opdSpot) { s.hidden = true })
	case imp == "k8s.io/api/core/v1" && typ == "ConfigMap":
		set("Data", func(s *opdSpot) { s.file = true })
		set("BinaryData", func(s *opdSpot) { s.plain = true })
	case strings.HasSuffix(typ, "SecretsSpec"): // every value there is the name of a Secret
		for i := range out {
			out[i].plain = true
		}
	}
	// An environment variable, a header, a setting: named by its neighbour.
	if value >= 0 && named != "" && opdHoldsSecret(named) {
		if v := opdFollow(&x.Children[value]).v; !k8sNoSecret(named, v.Value) || v.Kind != dkString {
			out[value].key = named
		}
	}
	return out
}

// elements gives each element of a list its place. A command given word by word is masked as one:
// the password can be a word of its own.
func (m *opdMasker) elements(x *dlvVariable, at opdSpot) []opdSpot {
	out := make([]opdSpot, len(x.Children))
	for i := range out {
		out[i] = opdSpot{key: at.nameOf(), hidden: at.hidden, plain: at.plain}
	}
	if m.off || at.hidden || len(x.Children) < 2 || x.Children[0].Kind != dkString {
		return out
	}
	words := make([]any, len(x.Children))
	for i := range x.Children {
		words[i] = x.Children[i].Value
	}
	k8sMaskArgs("", words, k8sIsClient(words))
	for i, w := range words {
		if s, _ := w.(string); s != x.Children[i].Value {
			out[i].as = s
		}
	}
	return out
}

// entry is the place of one value of a map.
func (m *opdMasker) entry(x *dlvVariable, at opdSpot, key string) opdSpot {
	s := opdSpot{name: key, hidden: at.hidden, plain: at.plain}
	if !m.off && at.file && k8sKeyFile.MatchString(key) {
		s.hidden = true
	}
	if at.file && k8sConfigFile.MatchString(key) {
		s.plain = true // a file is masked by what is in it, not by its name
	}
	return s
}

var (
	opdSecretDoc = regexp.MustCompile(`kind\\*"?\s*:\s*\\*"?Secret(List)?\b`)
	opdShortDSN  = regexp.MustCompile(`(^|[\s"'=])([\w.\-]+:)[^\s:/@"']+@/`)
	opdCutURL    = regexp.MustCompile(`([A-Za-z][\w+.\-]*://[^\s:/@"']*:)[^\s"'/@]+$`)
)

// str masks a text. key is the name it stands under, "" when there is none; cut says its end is missing.
func (m *opdMasker) str(key, s string, cut bool) string {
	if m.off || s == "" {
		return s
	}
	t := opdMaskString(key, s, cut)
	if m.book != nil {
		t = m.book.hide(t)
	}
	if t != s {
		m.masked++
	}
	return t
}

// err masks an error's message, where "get secret: secrets x not found" is a phrase, not a password.
func (m *opdMasker) err(s string) string {
	if m.off || s == "" {
		return s
	}
	t := opdMaskErr(s)
	if m.book != nil {
		t = m.book.hide(t)
	}
	return t
}

var opdErrPhrase = regexp.MustCompile(`(?i)\b(\w*(?:secret|password|token|credential|key)s?)(: [a-z]+ [a-z"'])`)

func opdMaskErr(s string) string {
	const mark = "\x00"
	t := opdErrPhrase.ReplaceAllString(s, "${1}"+mark+"${2}")
	return strings.ReplaceAll(opdMaskString("", t, false), mark, "")
}

func opdMaskString(key, s string, cut bool) string {
	if key != "" && opdHoldsSecret(key) && !k8sNoSecret(key, s) && !k8sConfigFile.MatchString(key) {
		return k8sMasked
	}
	if len(s) > 20 && strings.Contains(s, "Secret") && strings.Contains(strings.ToLower(s), "data") && opdSecretDoc.MatchString(s) {
		return "(a Secret, not shown)"
	}
	if cut {
		s = opdCutURL.ReplaceAllString(s, "${1}"+k8sMasked)
		if lk := strings.ToLower(key); strings.HasSuffix(lk, "dsn") {
			return k8sMasked
		}
	}
	if strings.Contains(s, "@/") {
		s = opdShortDSN.ReplaceAllString(s, "${1}${2}"+k8sMasked+"@/")
	}
	return k8sMaskPacked(s)
}

// ---------------------------------------------------------------- secrets seen

// opdSecretBook holds secret values in memory, only to recognise them where their name is gone.
type opdSecretBook struct {
	mu   sync.Mutex
	seen map[string]bool
}

const opdBookMax = 400

// add takes a value that is certainly a secret. A word anybody may use ("monitor") is left alone.
func (b *opdSecretBook) add(s string) {
	s = strings.TrimSpace(s)
	if len(s) < 8 || len(s) > 4096 {
		return
	}
	letter, other := false, false
	for _, c := range s {
		if unicode.IsLetter(c) {
			letter = true
		} else {
			other = true
		}
	}
	if !letter || !other {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.seen == nil {
		b.seen = map[string]bool{}
	}
	if len(b.seen) < opdBookMax {
		b.seen[s] = true
	}
}

func (b *opdSecretBook) hide(s string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	for x := range b.seen {
		if len(s) >= len(x) && strings.Contains(s, x) {
			s = strings.ReplaceAll(s, x, k8sMasked)
		}
	}
	return s
}

// learn walks a value and notes the secrets in it.
func (m *opdMasker) learn(v *dlvVariable) {
	if m.off {
		return
	}
	left := 200_000
	r := &opdReader{mask: opdMasker{book: m.book}}
	var walk func(v *dlvVariable, at opdSpot)
	walk = func(v *dlvVariable, at opdSpot) {
		if left--; left < 0 {
			return
		}
		b := opdFollow(v)
		if b.null || b.absent || b.v.Unreadable != "" || opdUnset(b.v) {
			return
		}
		x := b.v
		if !(x.Kind == dkString || x.Kind == dkStruct || x.Kind == dkMap || x.Kind == dkSlice || x.Kind == dkArray) {
			return
		}
		hide := r.mask.hides(x, at)
		if hide == opdHideAll && at.as == "" {
			// A user's name is in a Secret too, and hiding it everywhere would hide too much.
			lk := strings.ToLower(at.name)
			if strings.Contains(lk, "user") && !strings.Contains(lk, "pass") || strings.HasSuffix(lk, "name") {
				return
			}
			if x.Kind == dkString {
				m.book.add(x.Value)
			} else if opdIsBytes(x) && len(x.Children) < 4096 {
				if b := opdBytesOf(x); opdIsText(b, false) {
					m.book.add(string(b))
				}
			}
			return
		}
		if len(x.Children) == 0 || opdIsBytes(x) {
			return
		}
		if hide == opdHideKids {
			at.hidden = true
		}
		for _, k := range r.kidsOf(x, at, "", 0) {
			walk(k.v, k.at)
		}
	}
	walk(v, opdSpot{name: v.Name})
}
