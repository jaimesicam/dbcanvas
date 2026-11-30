package engine

import (
	"sort"
	"strings"
)

// gradeCard says whether a typed answer matches a card. Answers are compared after
// normalizing whitespace and quotes; a flag card ignores the order of its flags; a path or
// field card is exact apart from surrounding space and a trailing slash.
func gradeCard(c *Card, typed string) bool {
	for _, want := range append([]string{c.Answer}, c.Accept...) {
		if matchAnswer(c.Kind, want, typed) {
			return true
		}
	}
	return false
}

func matchAnswer(kind, want, typed string) bool {
	w, t := normalize(want), normalize(typed)
	switch kind {
	case "path", "field":
		return strings.TrimSuffix(w, "/") == strings.TrimSuffix(t, "/")
	default:
		return w == t || sameTokens(w, t)
	}
}

// normalize collapses whitespace, unifies quotes, and treats "--flag value" and
// "--flag=value" alike.
func normalize(s string) string {
	r := strings.NewReplacer("‘", "'", "’", "'", "“", "\"", "”", "\"", "–", "--", "—", "--")
	s = r.Replace(strings.TrimSpace(s))
	s = strings.TrimSuffix(s, ";")
	f := strings.Fields(s)
	return strings.Join(f, " ")
}

// tokens splits on spaces and joins "--flag value" into "--flag=value" when the next token
// is not a flag, so the two spellings sort the same.
func tokens(s string) []string {
	f := strings.Fields(s)
	var out []string
	for i := 0; i < len(f); i++ {
		t := strings.Trim(f[i], "'\"")
		if strings.HasPrefix(t, "--") && !strings.Contains(t, "=") && i+1 < len(f) && !strings.HasPrefix(f[i+1], "-") && looksLikeValueFlag(t) {
			t += "=" + strings.Trim(f[i+1], "'\"")
			i++
		} else if strings.Contains(t, "=") {
			k, v, _ := strings.Cut(t, "=")
			t = k + "=" + strings.Trim(v, "'\"")
		}
		out = append(out, t)
	}
	return out
}

// looksLikeValueFlag: boolean flags kubectl users type bare; the rest take a value.
func looksLikeValueFlag(flag string) bool {
	switch flag {
	case "--ignore-daemonsets", "--delete-emptydir-data", "--force", "--all", "--all-namespaces", "--rm", "--recursive", "--wait", "--overwrite", "--record", "--show-labels", "--watch":
		return false
	}
	return true
}

// sameTokens: the same words in the same order, with the flags in any order.
func sameTokens(a, b string) bool {
	split := func(s string) (pos, flags []string) {
		for _, t := range tokens(s) {
			if strings.HasPrefix(t, "-") {
				flags = append(flags, t)
			} else {
				pos = append(pos, t)
			}
		}
		sort.Strings(flags)
		return
	}
	p1, f1 := split(a)
	p2, f2 := split(b)
	return strings.Join(p1, "\x00") == strings.Join(p2, "\x00") && strings.Join(f1, "\x00") == strings.Join(f2, "\x00")
}
