package main

import (
	_ "embed"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	yamlv3 "go.yaml.in/yaml/v3"
)

// opslintmatrix.go: what a release of an operator was tested with, and what its cr.yaml sets. Both files
// are data written by scripts/opsmatrix.py from the projects' own files; each entry names them. A release
// that is not there gives no judgement, and no default is claimed for it.

//go:embed opsmatrix.yaml
var opsMatrixYAML []byte

//go:embed opsdefaults.yaml
var opsDefaultsYAML []byte

// opsRelease is one release of one operator.
type opsRelease struct {
	Operator    string              `yaml:"operator" json:"operator"`
	Release     string              `yaml:"release" json:"release"`
	Date        string              `yaml:"date" json:"date,omitempty"`
	Kubernetes  []string            `yaml:"kubernetes" json:"kubernetes,omitempty"` // lowest, highest
	Platforms   map[string][]string `yaml:"platforms" json:"platforms,omitempty"`
	Database    []string            `yaml:"database" json:"database,omitempty"` // image tags
	Recommended []string            `yaml:"recommended" json:"recommended,omitempty"`
	Supported   []string            `yaml:"supported" json:"supported,omitempty"` // CloudNativePG
	AlsoTested  []string            `yaml:"alsoTested" json:"alsoTested,omitempty"`
	Postgres    []string            `yaml:"postgres" json:"postgres,omitempty"` // majors
	Ends        string              `yaml:"ends" json:"ends,omitempty"`
	Operators   map[string][]string `yaml:"operators" json:"operators,omitempty"` // OpenEverest
	Source      []string            `yaml:"source" json:"source"`
}

type opsMatrixFile struct {
	Read      string            `yaml:"read"`
	OpenShift map[string]string `yaml:"openshift"`
	Releases  []opsRelease      `yaml:"releases"`
}

var opsMatrix = sync.OnceValue(func() (m opsMatrixFile) {
	if err := yamlv3.Unmarshal(opsMatrixYAML, &m); err != nil {
		panic("opsmatrix.yaml: " + err.Error()) // embedded: a test reads it first
	}
	return m
})

var opsVersionIn = regexp.MustCompile(`(?:^|[^\d.])v?(\d+\.\d+\.\d+)(?:$|[^\d.])`)

// opsVersionOf is the release in an operator's image tag: "1.20.0", "v1.30.1", "ubi9-5.8.10-0". "" for a
// tag that names none, as "main".
func opsVersionOf(tag string) string {
	if m := opsVersionIn.FindStringSubmatch(tag); m != nil {
		return m[1]
	}
	return ""
}

// opsMinor is "1.33" of "v1.33.4+k3s1".
func opsMinor(v string) string {
	p := strings.SplitN(strings.TrimPrefix(v, "v"), ".", 3)
	if len(p) < 2 {
		return ""
	}
	digits := func(s string) string {
		i := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		return s[:i]
	}
	if a, b := digits(p[0]), digits(p[1]); a != "" && b != "" {
		return a + "." + b
	}
	return ""
}

// opsReleaseOf finds a release in the matrix; nil when it is not there.
func opsReleaseOf(engine, version string) *opsRelease {
	if version == "" {
		return nil
	}
	m := opsMatrix()
	for i := range m.Releases {
		if r := &m.Releases[i]; r.Operator == engine && (r.Release == version || engine == "cnpg" && r.Release == opsMinor(version)) {
			return r
		}
	}
	return nil
}

// ---------------------------------------------------------------- cr.yaml of a release

type opsDefaultSet struct {
	Release string
	Doc     string // the file it was read from
	Set     map[string]any
}

var opsDefaultFile = sync.OnceValue(func() map[string]map[string]*opsDefaultSet {
	var f map[string]struct {
		Repository string `yaml:"repository"`
		Releases   map[string]struct {
			From string         `yaml:"from"`
			Set  map[string]any `yaml:"set"`
		} `yaml:"releases"`
	}
	if err := yamlv3.Unmarshal(opsDefaultsYAML, &f); err != nil {
		panic("opsdefaults.yaml: " + err.Error())
	}
	out := map[string]map[string]*opsDefaultSet{}
	for op, x := range f {
		out[op] = map[string]*opsDefaultSet{}
		var build func(rel string) map[string]any
		build = func(rel string) map[string]any {
			if d := out[op][rel]; d != nil {
				return d.Set
			}
			r := x.Releases[rel]
			set := map[string]any{}
			if r.From != "" {
				for k, v := range build(r.From) {
					set[k] = v
				}
			}
			for k, v := range r.Set {
				if v == nil {
					delete(set, k)
				} else {
					set[k] = v
				}
			}
			out[op][rel] = &opsDefaultSet{Release: rel, Doc: fmt.Sprintf("https://github.com/%s/blob/v%s/deploy/cr.yaml", x.Repository, rel), Set: set}
			return set
		}
		for rel := range x.Releases {
			build(rel)
		}
	}
	return out
})

// opsDefaultsOf is what cr.yaml of the first of these releases that is known sets.
func opsDefaultsOf(engine string, versions ...string) *opsDefaultSet {
	for _, v := range versions {
		if d := opsDefaultFile()[engine][v]; d != nil {
			return d
		}
	}
	return nil
}

// ---------------------------------------------------------------- where Kubernetes runs

// opsKube is the Kubernetes of a capture, as its nodes say it.
type opsKube struct {
	Low, High string // minors
	Full      string // as the first node with the lowest writes it
	Platform  string // GKE | EKS | AKS | RKE2 | OpenShift | ""
	node      *opsObj
}

func opsKubeOf(c *opsCase) opsKube {
	return opsMemo(c, "lint.kube", func() (k opsKube) {
		for _, n := range c.Kind("Node") {
			v := n.Str("status.nodeInfo.kubeletVersion")
			minor := opsMinor(v)
			if minor == "" {
				continue
			}
			if k.Low == "" || compareVersions(minor, k.Low) < 0 {
				k.Low, k.Full, k.node = minor, v, n
			}
			if k.High == "" || compareVersions(minor, k.High) > 0 {
				k.High = minor
			}
			os := n.Str("status.nodeInfo.osImage")
			switch {
			case strings.Contains(v, "-gke."):
				k.Platform = "GKE"
			case strings.Contains(v, "-eks-"):
				k.Platform = "EKS"
			case n.Metadata.Labels["kubernetes.azure.com/cluster"] != "":
				k.Platform = "AKS"
			case strings.Contains(v, "+rke2"):
				k.Platform = "RKE2"
			case n.Metadata.Labels["node.openshift.io/os_id"] != "" || strings.Contains(os, "OpenShift") || strings.Contains(os, "Red Hat Enterprise Linux CoreOS"):
				k.Platform = "OpenShift"
			}
		}
		return k
	})
}

// kubeRange is the Kubernetes versions a release names for a platform: its own when the release has it, and
// otherwise all of them together. what names the range in words.
func (r *opsRelease) kubeRange(platform string) (low, high, what string) {
	m := opsMatrix()
	if platform == "OpenShift" {
		p := r.Platforms[platform]
		if len(p) != 2 || m.OpenShift[p[0]] == "" || m.OpenShift[p[1]] == "" {
			return "", "", ""
		}
		return m.OpenShift[p[0]], m.OpenShift[p[1]], fmt.Sprintf("OpenShift %s to %s, which is Kubernetes %s to %s", p[0], p[1], m.OpenShift[p[0]], m.OpenShift[p[1]])
	}
	if p := r.Platforms[platform]; len(p) == 2 {
		return p[0], p[1], opsSpread(platform+" ", p[0], p[1])
	}
	if len(r.Kubernetes) == 2 {
		return r.Kubernetes[0], r.Kubernetes[1], opsSpread("Kubernetes ", r.Kubernetes[0], r.Kubernetes[1])
	}
	return "", "", ""
}

func opsSpread(word, a, b string) string {
	if a == b {
		return word + a
	}
	return word + a + " to " + b
}

// ---------------------------------------------------------------- a database image

// opsLintImageTag is the tag of an image, also of one with a digest behind it. "" when only a digest names it.
func opsLintImageTag(image string) string {
	image, _, _ = strings.Cut(image, "@")
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		return image[i+1:]
	}
	return ""
}

var (
	opsTagPPG     = regexp.MustCompile(`ppg(\d[\d.]*)`)                                      // 2.7.0-ppg17.5.2-postgres
	opsTagCrunchy = regexp.MustCompile(`^ubi\d+-(\d[\d.]*)`)                                 // ubi9-17.12-2647
	opsLintTagVer = regexp.MustCompile(`^v?(\d+(?:\.\d+)*(?:-\d+(?:\.\d+)*)?)`)              // 8.4.8-8.1, 18
	opsTagDrop    = regexp.MustCompile(`-(?:multi|amd64|arm64|aarch64|ubi\d+|minimal|std)$`) // the same database in another package
)

// opsDBVersion is the database's version in an image tag: "17.5.2", "8.4.8-8.1". "" for "latest".
func opsDBVersion(tag string) string {
	tag = opsTagDrop.ReplaceAllString(tag, "")
	for _, re := range []*regexp.Regexp{opsTagPPG, opsTagCrunchy, opsLintTagVer} {
		if m := re.FindStringSubmatch(tag); m != nil {
			return m[1]
		}
	}
	return ""
}

// opsLintSeries is what a release supports as one line of the database: a major for PostgreSQL, "8.4" for the
// others.
func opsLintSeries(engine, version string) string {
	switch engine {
	case "pg", "pgo", "cnpg":
		major, _, _ := strings.Cut(version, ".")
		major, _, _ = strings.Cut(major, "-")
		return major
	}
	return opsMinor(version)
}

// opsSeriesList are the series of a list of versions, newest first, each once.
func opsSeriesList(engine string, versions []string) (out []string) {
	for _, v := range versions {
		if s := opsLintSeries(engine, v); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return compareVersions(b, a) })
	return out
}

func (r *opsRelease) versions() []string {
	if len(r.Postgres) > 0 {
		return r.Postgres
	}
	var out []string
	for _, t := range r.Database {
		out = append(out, opsDBVersion(t))
	}
	return out
}

// recommendedFor is the version the release recommends of a series.
func (r *opsRelease) recommendedFor(engine, series string) string {
	for _, t := range r.Recommended {
		if v := opsDBVersion(t); opsLintSeries(engine, v) == series {
			return v
		}
	}
	return ""
}

func opsAnd(l []string) string {
	switch len(l) {
	case 0:
		return ""
	case 1:
		return l[0]
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}

// opsMinorsBehind is how many minor releases a is behind b, -1 when they are not of one major.
func opsMinorsBehind(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	if len(pa) < 2 || len(pb) < 2 || pa[0] != pb[0] {
		return -1
	}
	x, e1 := strconv.Atoi(pa[1])
	y, e2 := strconv.Atoi(pb[1])
	if e1 != nil || e2 != nil {
		return -1
	}
	return y - x
}
