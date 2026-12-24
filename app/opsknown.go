package main

import (
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	yamlv3 "go.yaml.in/yaml/v3"
)

// opsknown.go: the catalogue of known issues (opsknown.yaml, which describes its format) held against a
// capture. A match is a match on a signature, and says so; it is never a diagnosis.

//go:embed opsknown.yaml
var opsKnownYAML []byte

type opsKnownEntry struct {
	Key      string   `yaml:"key" json:"key"`
	URL      string   `yaml:"url" json:"url"`
	Title    string   `yaml:"title" json:"title"`
	Operator string   `yaml:"operator" json:"operator"`
	Versions string   `yaml:"versions" json:"versions"`
	Log      string   `yaml:"log" json:"log,omitempty"`
	Rule     string   `yaml:"rule" json:"rule,omitempty"`
	Fixed    string   `yaml:"fixed" json:"fixed,omitempty"`
	Added    string   `yaml:"added" json:"added"`
	Checked  []string `yaml:"checked" json:"checked"`

	log    *regexp.Regexp
	ranges []opsKnownRange
}

type opsKnownRange struct{ op, version string }

// opsKnownMatch is an entry that a capture matches.
type opsKnownMatch struct {
	opsKnown
	Cluster  string   `json:"cluster,omitempty"`
	Problems []string `json:"problems"` // the ids of the problems it is on; none when only a log line matches
	Cite     *opsCite `json:"cite,omitempty"`
}

var (
	opsKnownVersion = regexp.MustCompile(`^\d+(\.\d+){1,3}$`)
	opsKnownCond    = regexp.MustCompile(`^(>=|<=|>|<|=)?\s*(\d+(?:\.\d+){1,3})$`)
)

// opsKnownRead reads a catalogue and refuses one with an entry that is not whole.
func opsKnownRead(data []byte) ([]*opsKnownEntry, error) {
	var doc struct {
		Known []*opsKnownEntry `yaml:"known"`
	}
	dec := yamlv3.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for i, e := range doc.Known {
		if e == nil {
			return nil, fmt.Errorf("entry %d is empty", i+1)
		}
		if err := e.read(); err != nil {
			return nil, fmt.Errorf("entry %d (%s): %w", i+1, orDefault(e.Key, "no key"), err)
		}
		id := e.Key + "\x00" + e.Operator + "\x00" + e.Versions + "\x00" + e.Rule + "\x00" + e.Log
		if seen[id] {
			return nil, fmt.Errorf("entry %d (%s) is there twice", i+1, e.Key)
		}
		seen[id] = true
	}
	return doc.Known, nil
}

func (e *opsKnownEntry) read() (err error) {
	if e.Key == "" || e.Title == "" {
		return errors.New("it needs a key and a title")
	}
	if u, err := url.Parse(e.URL); err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("url has to be an https address")
	}
	ok := false
	for _, eng := range opsEngines {
		ok = ok || eng == e.Operator
	}
	if !ok {
		return fmt.Errorf("operator %q is not one of pxc, ps, psmdb, pg, pgo, cnpg, everest", e.Operator)
	}
	if e.ranges, err = opsKnownRanges(e.Versions); err != nil {
		return err
	}
	if e.Log == "" && e.Rule == "" {
		return errors.New("it needs a log pattern or a rule")
	}
	if e.Log != "" {
		if e.log, err = regexp.Compile(e.Log); err != nil {
			return fmt.Errorf("log: %w", err)
		}
		if e.log.MatchString("") {
			return errors.New("log matches every line")
		}
	}
	if e.Fixed != "" && !opsKnownVersion.MatchString(e.Fixed) {
		return fmt.Errorf("fixed %q is not a release", e.Fixed)
	}
	if e.Fixed != "" && opsKnownIn1(e.ranges, e.Fixed) {
		return fmt.Errorf("versions holds %s, the release that has the fix", e.Fixed)
	}
	if _, err := time.Parse("2006-01-02", e.Added); err != nil {
		return errors.New("added has to be a day, 2026-12-23")
	}
	if len(e.Checked) == 0 {
		return errors.New("checked has to name the versions it was seen on")
	}
	for _, v := range e.Checked {
		if !opsKnownVersion.MatchString(v) {
			return fmt.Errorf("checked %q is not a release", v)
		}
	}
	return nil
}

func opsKnownRanges(s string) (out []opsKnownRange, err error) {
	// "> = 1.2" is not written by anybody; "and" and commas are.
	for _, w := range strings.Fields(strings.NewReplacer(",", " ", " and ", " ", ">= ", ">=", "<= ", "<=", "> ", ">", "< ", "<", "= ", "=").Replace(s)) {
		m := opsKnownCond.FindStringSubmatch(w)
		if m == nil {
			return nil, fmt.Errorf("versions: %q is not a condition like >=1.14.0", w)
		}
		out = append(out, opsKnownRange{orDefault(m[1], "="), m[2]})
	}
	if len(out) == 0 {
		return nil, errors.New("versions is missing")
	}
	return out, nil
}

func opsKnownIn1(l []opsKnownRange, v string) bool {
	v = strings.TrimPrefix(v, "v")
	if v == "" || v[0] < '0' || v[0] > '9' { // "main", a digest
		return false
	}
	for _, r := range l {
		c := compareVersions(v, r.version)
		ok := map[string]bool{">=": c >= 0, ">": c > 0, "<=": c <= 0, "<": c < 0, "=": c == 0}[r.op]
		if !ok {
			return false
		}
	}
	return true
}

// opsKnownList is the catalogue of this release. A test holds that it can be read.
var opsKnownList = func() []*opsKnownEntry {
	l, _ := opsKnownRead(opsKnownYAML)
	return l
}()

func (e *opsKnownEntry) said() opsKnown {
	how := "a line of the log"
	switch {
	case e.Log != "" && e.Rule != "":
		how = "the kind of problem and a line of the log"
	case e.Rule != "":
		how = "the kind of problem"
	}
	return opsKnown{Key: e.Key, URL: e.URL, Title: e.Title, Fixed: e.Fixed,
		Checked: e.Added + " on " + strings.Join(e.Checked, ", "),
		Match:   "A match on a signature, not a diagnosis: " + how + " and the operator's version (" + e.Versions + ")."}
}

// opsKnownMatches holds a catalogue against a capture. probs are its problems.
func opsKnownMatches(c *opsCase, list []*opsKnownEntry, probs []*opsProblem) []opsKnownMatch {
	out := []opsKnownMatch{}
	for _, e := range list {
		for i := range c.clusters {
			cl := &c.clusters[i]
			if cl.Engine != e.Operator || !opsKnownIn1(e.ranges, cl.Version) {
				continue
			}
			m := opsKnownMatch{opsKnown: e.said(), Cluster: cl.ID, Problems: []string{}}
			if e.log != nil {
				if m.Cite = opsKnownLine(c, cl, e.log); m.Cite == nil {
					continue
				}
			}
			for _, p := range probs {
				if p.Cluster != cl.ID && p.Cluster != "" {
					continue
				}
				if e.Rule != "" && p.Rule == e.Rule || e.Rule == "" && opsKnownCited(p, e.log) {
					m.Problems = append(m.Problems, p.ID)
				}
			}
			if e.Rule != "" && len(m.Problems) == 0 {
				continue
			}
			out = append(out, m)
		}
	}
	return out
}

// opsKnownCited says whether a problem rests on a line that matches: then the issue is about it.
func opsKnownCited(p *opsProblem, re *regexp.Regexp) bool {
	for _, s := range p.Steps {
		for _, e := range s.Evidence {
			if re.MatchString(e.Claim) || slices.ContainsFunc(e.Excerpt, func(l opsLine) bool { return re.MatchString(l.Text) }) {
				return true
			}
		}
	}
	return false
}

// opsKnownLine finds the first line of a log of the cluster, or of its operator, that matches.
func opsKnownLine(c *opsCase, cl *opsCluster, re *regexp.Regexp) *opsCite {
	claim := "The line that matches."
	for _, op := range c.OperatorView().Operators {
		if op.Kind != "" && op.Kind != cl.Engine {
			continue
		}
		for _, g := range op.Groups {
			if opsIn(g.Cluster, cl.ID) && re.MatchString(g.Message) {
				if g.Cite != nil {
					ct := *g.Cite
					ct.Claim = claim
					return &ct
				}
				return &opsCite{Claim: claim, Excerpt: []opsLine{{Text: k8sMaskLine(g.Message)}}, At: g.First}
			}
		}
	}
	b := c.Logs()
	mine := make([]bool, len(b.Sources))
	for i, s := range b.Sources {
		// "<pod>/<container>" or "<pod> (stdout)": whose pod it is.
		pod, _, _ := strings.Cut(strings.TrimSuffix(s.Name, " (stdout)"), "/")
		mine[i] = true
		for _, o := range c.Kind("Pod") {
			if o.Metadata.Name == pod {
				mine[i] = opsIn(c.ClusterOf(o.Ref()), cl.ID) && !isSystemNamespace(o.Metadata.Namespace)
				break
			}
		}
	}
	for i := range b.Events {
		e := &b.Events[i]
		if e.Src >= 0 && e.Src < len(mine) && mine[e.Src] && (re.MatchString(e.Message) || e.Detail != "" && re.MatchString(e.Detail)) {
			return opsCmpPtr(c.CiteLog(*e, claim))
		}
	}
	return nil
}

func (c *opsCase) knownIssues() []opsKnownMatch {
	return opsMemo(c, "known", func() []opsKnownMatch { return opsKnownMatches(c, opsKnownList, c.Problems()) })
}

// opsKnownIn fills Known.
func opsKnownIn(c *opsCase, probs []*opsProblem) { opsKnownFill(c.knownIssues(), probs) }

func opsKnownFill(l []opsKnownMatch, probs []*opsProblem) {
	for _, p := range probs {
		p.Known = nil
		for _, m := range l {
			if slices.Contains(m.Problems, p.ID) {
				p.Known = append(p.Known, m.opsKnown)
			}
		}
	}
}

func (a *App) handleOpsKnown(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	pick := c.opsPick(r)
	writeJSON(w, http.StatusOK, map[string]any{"entries": len(opsKnownList),
		"matches": opsPicked(c.knownIssues(), pick, func(m opsKnownMatch) string { return m.Cluster })})
}

func init() {
	opsRoutes = append(opsRoutes, apiRoute{Method: "GET", Path: "/api/opsummary/known", Group: gOpSum, Handler: m((*App).handleOpsKnown),
		Summary: "Known upstream issues whose signature a capture matches (a log pattern or a kind of problem, and the operator's version). A match is not a diagnosis. ?src=dump:<id>, ?cluster=."})
}
