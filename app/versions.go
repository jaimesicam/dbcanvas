package main

import (
	"bufio"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Two generated files are mounted into the container read-only, and this file reads
// both:
//
//   images.yaml   (`make images`, images/build.sh)   — the base images that exist here
//   versions.yaml (`make versions`, images/versions.sh) — what is installable on them,
//                                                        plus the PMM/operator/chart/k3s catalogs
//
// They are separate because they are regenerated on wildly different schedules:
// rebuilding an image is routine, re-probing every repository takes hours. When both
// lived in versions.yaml, `make images` overwrote the catalog every time.
//
// We need only a few fixed blocks out of either, so rather than pull in a YAML
// dependency we parse them by hand — the format is fixed and emitted by those two
// scripts.

// PMMCatalog is the set of PMM3 server image versions selectable for a PMM node.
type PMMCatalog struct {
	Repository string   `json:"repository"`
	DefaultTag string   `json:"defaultTag"`
	Latest     string   `json:"latest"`
	Versions   []string `json:"versions"`
}

// pmmCatalogFallback is used when versions.yaml is missing or has no pmm section
// (e.g. `make versions` was never run). It still lets a PMM node deploy on the
// rolling latest tag.
var pmmCatalogFallback = PMMCatalog{
	Repository: "percona/pmm-server",
	DefaultTag: "3",
}

// k3sCatalogFallback is used when versions.yaml has no k3s section (`make versions` was never run).
// The pinned tag is one every Percona operator installs on: k3d's own default (v1.31.x) is too old
// for the ps-operator's CRDs, whose CEL rules need the API server's `format` library.
var k3sCatalogFallback = PMMCatalog{
	Repository: "rancher/k3s",
	Latest:     "v1.33.13-k3s1",
}

// kubernetesCatalogFallback is used when versions.yaml has no kubernetes section (`make versions`
// was never run, or the file predates the Kubeadm frame). The release is the stable one when the
// frame was written; pkgs.k8s.io keeps every patch release of a minor, so it stays installable.
var kubernetesCatalogFallback = PMMCatalog{
	Repository: "pkgs.k8s.io/core:/stable",
	Latest:     "v1.37.2",
	Versions:   []string{"v1.37.2"},
}

// versionsFilePath is the version catalogue of the default platform (DOCKER_PLATFORM); see
// versionsFilePathFor.
func versionsFilePath() string { return versionsFilePathFor(platformArch()) }

// catalogArches are the architectures a node can run on, each with its own catalogue.
var catalogArches = []string{"amd64", "arm64"}

// versionsFilePathFor returns the first existing candidate path for one architecture's version
// catalog: versions.yaml for amd64, versions-arm64.yaml for arm64 (each written by
// `make versions` for its own platform; images/platform.sh versions_file is the same rule).
// VERSIONS_FILE overrides: it names a folder's versions.yaml, and arm64 reads the
// versions-arm64.yaml beside it. Otherwise the dbcanvas command's data folder (~/.dbcanvas,
// where an updated catalogue goes) is tried first, then repo-relative locations for local
// `go run` development, and last the copy built into the binary (catalogembed.go).
//
// An arm64 installation never falls back to versions.yaml: it was probed on amd64 images,
// and offering it would offer versions with no arm64 packages behind them. No catalog is the
// honest answer until `make versions` has run on arm64.
func versionsFilePathFor(arch string) string {
	name := versionsFileNameFor(arch)
	// VERSIONS_FILE names where the catalogues are: both architectures' files are in its
	// folder, and nowhere else is looked at.
	if env := os.Getenv("VERSIONS_FILE"); env != "" {
		if name != "versions.yaml" {
			env = filepath.Join(filepath.Dir(env), name)
		}
		return firstExisting(env)
	}
	if p := firstExisting(dataDirFile(name), name, "../"+name); p != "" {
		return p
	}
	return embeddedCatalog(name)
}

// dataDirFile is name in the dbcanvas command's data folder (~/.dbcanvas), where an
// updated catalogue goes; "" when there is no home folder.
func dataDirFile(name string) string {
	dir, err := dataDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, name)
}

// versionsFileName is the catalog's file name for DOCKER_PLATFORM.
func versionsFileName() string { return versionsFileNameFor(platformArch()) }

// versionsFileNameFor is one architecture's catalog file name.
func versionsFileNameFor(arch string) string {
	if arch == "arm64" {
		return "versions-arm64.yaml"
	}
	return "versions.yaml"
}

// imagesFilePath returns the first existing candidate path for images.yaml, resolved
// the same way, with IMAGES_FILE as the override.
//
// It falls back to versions.yaml when there is no images.yaml: an installation that
// predates the split has its image entries in the catalog file, and those entries are
// shaped identically, so the OS pickers keep working until the next `make images`.
func imagesFilePath() string {
	if p := imagesYAMLPath(); p != "" {
		return p
	}
	return versionsFilePath()
}

// imagesYAMLPath is images.yaml itself, or "" when there is none.
func imagesYAMLPath() string {
	return firstExisting(os.Getenv("IMAGES_FILE"),
		dataDirFile("images.yaml"), "images.yaml", "../images.yaml")
}

func firstExisting(candidates ...string) string {
	for _, p := range candidates {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// loadPMMCatalog reads and parses the `pmm:` section of versions.yaml. It never
// errors: on any problem it returns the fallback so a PMM node can still deploy.
func loadPMMCatalog() PMMCatalog { return loadTagCatalog("pmm:", pmmCatalogFallback) }

// loadK3SCatalog reads the `k3s:` section — the Kubernetes versions a K3D cluster frame can run.
// k3d creates its nodes from rancher/k3s:<tag>, so the tag *is* the Kubernetes version.
func loadK3SCatalog() PMMCatalog { return loadTagCatalog("k3s:", k3sCatalogFallback) }

// loadKubernetesCatalog reads the `kubernetes:` section — the Kubernetes releases a Kubeadm frame
// can install, as vX.Y.Z, newest first. They come from pkgs.k8s.io, one apt repository per minor,
// so the minor picks the repository and the patch the package (see kubeadm.go).
func loadKubernetesCatalog() PMMCatalog {
	cat := loadTagCatalog("kubernetes:", kubernetesCatalogFallback)
	if len(cat.Versions) == 0 {
		cat.Versions = kubernetesCatalogFallback.Versions
	}
	return cat
}

// loadTagCatalog parses one of versions.yaml's two-level tag sections (`pmm:`, `k3s:`): a
// repository, a latest, and a list of versions. It never fails — a missing or unreadable file
// yields the fallback, so a node can still deploy on a sane default.
func loadTagCatalog(section string, fallback PMMCatalog) PMMCatalog {
	path := versionsFilePath()
	if path == "" {
		return fallback
	}
	f, err := openCatalog(path)
	if err != nil {
		return fallback
	}
	defer f.Close()

	cat := PMMCatalog{}
	inPMM := false
	inVersions := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		// A top-level key (no indentation) ends the section.
		if !strings.HasPrefix(line, " ") {
			inPMM = trimmed == section
			inVersions = false
			continue
		}
		if !inPMM {
			continue
		}
		// Two-space indented keys within the pmm mapping.
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "    ") {
			inVersions = false
			key, val := splitYAMLKV(trimmed)
			switch key {
			case "repository":
				cat.Repository = val
			case "default_tag":
				cat.DefaultTag = val
			case "latest":
				cat.Latest = val
			case "versions":
				inVersions = true
			}
			continue
		}
		// Four-space indented list items under `versions:`.
		if inVersions && strings.HasPrefix(strings.TrimSpace(line), "- ") {
			v := unquoteYAML(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "-")))
			if v != "" {
				cat.Versions = append(cat.Versions, v)
			}
		}
	}
	if cat.Repository == "" {
		cat.Repository = fallback.Repository
	}
	if cat.DefaultTag == "" {
		cat.DefaultTag = fallback.DefaultTag
	}
	if cat.Latest == "" {
		cat.Latest = fallback.Latest
	}
	return cat
}

// resolveK3SVersion returns the k3s image tag a K3D frame should run: the requested one when the
// catalog knows it, or the catalog's latest when the frame asked for "latest" (the default).
// ok=false means an unknown tag, which would otherwise reach an image pull that cannot succeed.
func (c PMMCatalog) resolveK3SVersion(want string) (string, bool) {
	want = strings.TrimSpace(want)
	if want == "" || want == "latest" {
		return c.Latest, c.Latest != ""
	}
	if want == "previous" {
		// The newest release of the minor before the newest: a cluster with an upgrade to do.
		latest, ok := releaseMinor(c.Latest)
		if !ok {
			return "", false
		}
		for _, v := range c.Versions {
			if m, ok := releaseMinor(v); ok && m == latest-1 {
				return v, true
			}
		}
		return "", false
	}
	for _, v := range c.Versions {
		if v == want {
			return v, true
		}
	}
	return "", false
}

// releaseMinor is the minor of a release tag: 37 for v1.37.3 or v1.37.3-k3s1.
var releaseMinorRe = regexp.MustCompile(`^v\d+\.(\d+)\.`)

func releaseMinor(v string) (int, bool) {
	m := releaseMinorRe.FindStringSubmatch(v)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// k3sImageRef is the image k3d creates a cluster's nodes from.
func (c PMMCatalog) k3sImageRef(tag string) string {
	repo := c.Repository
	if repo == "" {
		repo = k3sCatalogFallback.Repository
	}
	return repo + ":" + tag
}

// splitYAMLKV splits "key: value" and unquotes the value.
func splitYAMLKV(s string) (string, string) {
	i := strings.Index(s, ":")
	if i < 0 {
		return s, ""
	}
	return strings.TrimSpace(s[:i]), unquoteYAML(strings.TrimSpace(s[i+1:]))
}

func unquoteYAML(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

// validPMMTag reports whether tag is one this catalog allows: the rolling
// default tag, "latest", or one of the discovered minor versions. Guards against
// arbitrary user-supplied image tags reaching the Docker pull.
func (c PMMCatalog) validPMMTag(tag string) bool {
	if tag == "" || tag == c.DefaultTag || tag == "latest" {
		return true
	}
	for _, v := range c.Versions {
		if v == tag {
			return true
		}
	}
	return false
}

func (a *App) handlePMMCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, loadPMMCatalog())
}

// OperatorVersions is one Percona Kubernetes operator's available releases. A K3D node
// installs an operator from its matching git tag (deploy/bundle.yaml + deploy/cr.yaml), so a
// version here is both an image tag and a source tag.
type OperatorVersions struct {
	Repository string   `json:"repository"`
	Latest     string   `json:"latest"`
	Versions   []string `json:"versions"`
}

// OperatorCatalog maps a product ("pxc" | "psmdb" | "pg") to its releases.
type OperatorCatalog map[string]OperatorVersions

// loadOperatorCatalog reads the `operators:` section of versions.yaml — the Percona operators,
// whose versions are image tags that double as git tags.
func loadOperatorCatalog() OperatorCatalog { return loadVersionSection("operators") }

// loadChartCatalog reads the `charts:` section: the Helm charts a K3D cluster installs through
// k3s' helm-controller (CloudNativePG, kube-prometheus-stack, cert-manager). A chart version is
// not an operator version — the CloudNativePG chart's 0.29.0 ships operator 1.30.x — which is
// why these live in their own section rather than alongside the Percona operators.
func loadChartCatalog() OperatorCatalog { return loadVersionSection("charts") }

// loadChartImageCatalog reads the `chart_images:` section: container images a chart-installed
// operator is pointed at, rather than the chart itself. Today that is the PostgreSQL series
// CloudNativePG publishes, which a CNPG Cluster selects with spec.imageName.
func loadChartImageCatalog() OperatorCatalog { return loadVersionSection("chart_images") }

// loadVersionSection reads any top-level versions.yaml section whose entries carry
// repository/latest/versions. Like the pmm parser it never errors — an empty catalog just means
// the picker offers nothing (run `make versions`), which validation reports rather than failing
// at deploy.
func loadVersionSection(section string) OperatorCatalog {
	cat := OperatorCatalog{}
	path := versionsFilePath()
	if path == "" {
		return cat
	}
	f, err := openCatalog(path)
	if err != nil {
		return cat
	}
	defer f.Close()

	inSection := false  // inside the requested top-level block
	product := ""       // the 2-space key currently being filled (e.g. pxc, cloudnative-pg)
	inVersions := false // inside that entry's `versions:` list
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		// A top-level key ends the section.
		if !strings.HasPrefix(line, " ") {
			inSection = trimmed == section+":"
			product, inVersions = "", false
			continue
		}
		if !inSection {
			continue
		}
		// Two-space key: an entry ("pxc:", "cloudnative-pg:").
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "    ") {
			product = strings.TrimSuffix(trimmed, ":")
			inVersions = false
			if product != "" {
				cat[product] = OperatorVersions{}
			}
			continue
		}
		if product == "" {
			continue
		}
		// Four-space keys: the entry's fields.
		if strings.HasPrefix(line, "    ") && !strings.HasPrefix(line, "      ") {
			inVersions = false
			key, val := splitYAMLKV(trimmed)
			ov := cat[product]
			switch key {
			case "repository":
				ov.Repository = val
			case "latest":
				ov.Latest = val
			case "versions":
				inVersions = true
			}
			cat[product] = ov
			continue
		}
		// Six-space list items under `versions:`.
		if inVersions && strings.HasPrefix(trimmed, "- ") {
			if v := unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))); v != "" {
				ov := cat[product]
				ov.Versions = append(ov.Versions, v)
				cat[product] = ov
			}
		}
	}
	return cat
}

// resolveOperatorVersion returns the version to install for a product: the requested one when the
// catalog knows it, or the catalog's latest when none was requested. ok=false means the request
// cannot be honoured — an unknown tag (which would otherwise reach a git/image fetch), or an empty
// catalog with no latest to fall back on.
func (c OperatorCatalog) resolveOperatorVersion(product, want string) (string, bool) {
	ov, known := c[product]
	if !known {
		return "", false
	}
	if want == "" {
		return ov.Latest, ov.Latest != ""
	}
	for _, v := range ov.Versions {
		if v == want {
			return v, true
		}
	}
	return "", false
}

// resolveChartVersion resolves a Helm chart version the way resolveOperatorVersion resolves an
// operator's, with one deliberate difference: when the catalog does not know the chart at all —
// `make versions` was never run, or ran offline — the request is accepted rather than refused.
// helm resolves an empty version to the repo's latest, and a pinned one fails loudly if it does
// not exist, so an absent catalog should not be the thing that stops a cluster deploying. That
// matches the pmm/k3s fallbacks elsewhere in this file.
//
// ok=false therefore means "the catalog knows this chart and that is not one of its versions".
//
// want is trimmed first, so a blank field means "latest" here exactly as an empty one does —
// untrimmed, "  " matched no version and fell through to the caller's hardcoded fallback.
func (c OperatorCatalog) resolveChartVersion(chart, want string) (string, bool) {
	want = strings.TrimSpace(want)
	ov, known := c[chart]
	if !known || len(ov.Versions) == 0 {
		return want, true
	}
	return c.resolveOperatorVersion(chart, want)
}

func (a *App) handleOperatorsCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	// The Percona operators keyed by product, plus the Helm charts and the images a
	// chart-installed operator is pointed at, so one request fills every K3D version picker.
	// Charts are namespaced under "chart:"/"image:" prefixes rather than merged flat, because
	// a chart version and an operator version are different things that would otherwise
	// collide (both a "pg" and a "cloudnative-pg" key, meaning different kinds of version).
	cat := loadOperatorCatalog()
	for name, v := range loadChartCatalog() {
		cat["chart:"+name] = v
	}
	for name, v := range loadChartImageCatalog() {
		cat["image:"+name] = v
	}
	writeJSON(w, http.StatusOK, cat)
}

func (a *App) handleK3SCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, loadK3SCatalog())
}

func (a *App) handleKubernetesCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, loadKubernetesCatalog())
}

// PXCImage is one built image's installable Percona XtraDB Cluster versions,
// keyed by major series — drives the PXC frame's OS/version pickers.
type PXCImage struct {
	OS        string              `json:"os"`
	OSVersion string              `json:"osVersion"`
	Arch      string              `json:"arch"`
	Platform  string              `json:"platform"`
	Versions  map[string][]string `json:"versions"` // "8.0" → [...], "8.4" → [...]
}

// loadPXCCatalog / loadProxySQLCatalog / loadPSCatalog / loadPSMDBCatalog parse the
// per-image `percona_xtradb_cluster` / `proxysql` / `percona_server` /
// `percona_server_mongodb` sections of versions.yaml.
func loadPXCCatalog() []PXCImage      { return loadImageCatalog("percona_xtradb_cluster") }
func loadProxySQLCatalog() []PXCImage { return loadImageCatalog("proxysql") }
func loadPSCatalog() []PXCImage       { return loadImageCatalog("percona_server") }

// loadMariaDBCatalog parses the per-image `mariadb` section — the MariaDB Server
// versions installable from mariadb.org, keyed by major series (10.6/10.11/11.4/11.8/12.3/13.0/13.1/13.2).
// Availability is genuinely uneven across the image matrix and the catalog is what
// keeps the picker honest about it: there is no 10.6 build for EL10 or for Ubuntu
// noble, so those series come back empty on those images.
func loadMariaDBCatalog() []PXCImage { return loadImageCatalog("mariadb") }

// loadMySQLCECatalog parses the per-image `mysql_community` section — the Oracle
// MySQL Community Server versions from repo.mysql.com, keyed by major series
// (8.0/8.4). 5.7 is deliberately absent: Oracle publishes it only for el7, which is
// not in the image matrix. EL10 has an 8.4 repo but no 8.0 one.
func loadMySQLCECatalog() []PXCImage { return loadImageCatalog("mysql_community") }
func loadPSMDBCatalog() []PXCImage   { return loadImageCatalog("percona_server_mongodb") }
func loadPPGCatalog() []PXCImage     { return loadImageCatalog("percona_postgresql") }
func loadValkeyCatalog() []PXCImage  { return loadImageCatalog("percona_valkey") }

// loadOrchestratorCatalog parses the per-image `percona_orchestrator` section —
// the percona-orchestrator versions installable on each image, keyed under a
// single "3" series (Orchestrator has no per-MySQL-major split; see
// orchestratorRepo in app/orchestrator.go for why only PDPS repos are probed).
func loadOrchestratorCatalog() []PXCImage { return loadImageCatalog("percona_orchestrator") }

// loadSpockCatalog returns the Spock (source-built PostgreSQL) availability:
// which PG majors/minors and OS/platforms Spock can be deployed on. Unlike the
// PPG catalog (Percona packages), this comes from the `spock:` section that
// `make versions` derives from the Spock patch set + postgresql.org release tags,
// and is populated only for Oracle Linux images (Spock compiles on RHEL only).
func loadSpockCatalog() []PXCImage { return loadImageCatalog("spock") }

// loadImagesCatalog returns every built image with its os/version/arch/platform
// but without any version map — used by nodes that only need the OS matrix
// (e.g. HAProxy), where the per-product catalogs would drop images that have an
// empty version map for that product.
//
// This is the one catalog that comes from images.yaml rather than versions.yaml: it
// asks what exists, not what installs on it. An image built after the last
// `make versions` therefore shows up in the OS pickers immediately, and only its
// per-product version lists wait for the next probe.
func loadImagesCatalog() []PXCImage { return loadImageCatalog("") }

// productOSFamily reports whether DBCanvas installs database products on an OS
// family. `make images` also builds Debian bases (see images/build.sh), but those
// exist for the Linux Client — a jump box that installs nothing — so no product's
// install path is exercised on Debian and none of the per-product catalogs offer
// it. The generic catalog (wantSection "") keeps every image, which is what the
// Linux Client picker reads; PRODUCT_OS_FAMILIES in web/src/lib/stackApi.js is the
// same rule for the two forms that read that generic catalog, and validateStack
// rejects the combination for every node type but the Linux Client.
func productOSFamily(os string) bool { return os != "debian" }

// loadImageCatalog parses the per-image `<wantSection>` major-series map of the version
// catalogues (each image's installable versions keyed by series), for every architecture: a
// node picks the entries of its own (forArch, archOr). It mirrors the YAML the generator emits.
// Never errors — returns nil on any problem.
//
// The empty section is the image list itself, which is images.yaml's job; every
// named section is a version map, which is versions.yaml's. Both files carry an
// `images:` block of the same shape, so one parser reads either.
func loadImageCatalog(wantSection string) []PXCImage {
	if wantSection == "" {
		return loadImageList()
	}
	return catalogEntries(wantSection)
}

// catalogEntries reads one section from each architecture's catalogue. Each file was probed on
// its own platform, so its entries are that architecture's: an entry that does not say is
// marked with it, and one that names another is left out.
func catalogEntries(wantSection string) []PXCImage {
	var out []PXCImage
	for _, arch := range catalogArches {
		path := versionsFilePathFor(arch)
		if path == "" {
			continue
		}
		for _, im := range parseImageCatalog(path, wantSection) {
			if im.Arch == "" {
				im.Arch = arch
			}
			if im.Arch == arch {
				out = append(out, im)
			}
		}
	}
	return out
}

// catalogArch is the architecture a catalogue request asks for (?arch=amd64|arm64), else
// the default platform's: a node form asks for its node's.
func catalogArch(r *http.Request) string {
	return archOr(strings.TrimSpace(r.URL.Query().Get("arch")))
}

// forArch keeps the images of one architecture ("" is the default platform's), and any
// entry that does not say (the loaders mark every entry they read, so only a hand-written
// list has one).
func forArch(imgs []PXCImage, arch string) []PXCImage {
	arch = archOr(arch)
	out := imgs[:0:0]
	for _, im := range imgs {
		if im.Arch == arch || im.Arch == "" {
			out = append(out, im)
		}
	}
	return out
}

// onPlatform keeps the images of the default platform.
func onPlatform(imgs []PXCImage) []PXCImage { return forArch(imgs, "") }

// loadImageList is the image list itself, for every architecture: images.yaml, which lists what
// `make images` built on this machine, and for an architecture it does not cover, the catalogue's
// image entries — the images a node of that architecture is pulled from.
func loadImageList() []PXCImage {
	var out []PXCImage
	covered := map[string]bool{}
	if p := imagesYAMLPath(); p != "" {
		for _, im := range parseImageCatalog(p, "") {
			if im.Arch == "" {
				im.Arch = platformArch() // an entry from before images.yaml said
			}
			covered[im.Arch] = true
			out = append(out, im)
		}
	}
	for _, im := range catalogEntries("") {
		if !covered[im.Arch] {
			out = append(out, im)
		}
	}
	return out
}

func parseImageCatalog(path, wantSection string) []PXCImage {
	if path == "" {
		return nil
	}
	f, err := openCatalog(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var out []PXCImage
	var cur *PXCImage
	inImages := false
	inWanted := false // inside the requested per-image section
	series := ""      // current major series key while reading its list

	flush := func() {
		if cur != nil {
			if wantSection == "" || productOSFamily(cur.OS) {
				out = append(out, *cur)
			}
			cur = nil
		}
	}

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		// Top-level key (no indent) — ends any image and the images block.
		if !strings.HasPrefix(line, " ") {
			flush()
			inImages = strings.HasPrefix(line, "images:")
			inWanted, series = false, ""
			continue
		}
		if !inImages {
			continue
		}
		// New image entry.
		if strings.HasPrefix(line, "  - os:") {
			flush()
			cur = &PXCImage{Versions: map[string][]string{}}
			cur.OS = unquoteYAML(strings.TrimSpace(strings.TrimPrefix(line, "  - os:")))
			inWanted, series = false, ""
			continue
		}
		if cur == nil {
			continue
		}
		// 4-space entry key / section header.
		if strings.HasPrefix(line, "    ") && !strings.HasPrefix(line, "      ") {
			inWanted, series = false, ""
			key, val := splitYAMLKV(trimmed)
			switch key {
			case "version":
				cur.OSVersion = val
			case "arch":
				cur.Arch = val
			case "platform":
				cur.Platform = val
			case wantSection:
				inWanted = true
			}
			continue
		}
		// 6-space major-series key under a section.
		if strings.HasPrefix(line, "      ") && !strings.HasPrefix(line, "        ") {
			if !inWanted {
				series = ""
				continue
			}
			key, val := splitYAMLKV(trimmed)
			series = unquoteYAML(key) // keys like "8.0" / "2" are quoted in the YAML
			if val == "[]" {
				cur.Versions[series] = []string{}
				series = ""
			} else if _, ok := cur.Versions[series]; !ok {
				cur.Versions[series] = []string{}
			}
			continue
		}
		// 8-space list item under the current series.
		if strings.HasPrefix(line, "        - ") {
			if inWanted && series != "" {
				v := unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "-")))
				if v != "" {
					cur.Versions[series] = append(cur.Versions[series], v)
				}
			}
		}
	}
	flush()
	return out
}

func (a *App) handlePXCCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": forArch(loadPXCCatalog(), catalogArch(r)), "arch": catalogArch(r)})
}

func (a *App) handleProxySQLCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	// ?source=upstream-admin or upstream-native serves repo.proxysql.com's builds
	// (proxysqlsource.go); anything else, Percona's.
	src := strings.TrimSpace(r.URL.Query().Get("source"))
	writeJSON(w, http.StatusOK, map[string]any{"source": src, "images": forArch(proxysqlCatalogFor(src), catalogArch(r)), "arch": catalogArch(r)})
}

// handleHAProxyCatalog serves the HAProxy builds a package source offers per image
// (?source=percona or pgdg; haproxysource.go). The OS package has no catalogue: it is
// whatever the OS release ships.
func (a *App) handleHAProxyCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	src := strings.TrimSpace(r.URL.Query().Get("source"))
	if haproxyCatalogSection(src) == "" {
		writeErr(w, http.StatusBadRequest, "source must be percona or pgdg — the OS package has no version to choose")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": src, "images": forArch(loadHAProxyCatalog(src), catalogArch(r)), "arch": catalogArch(r)})
}

func (a *App) handleValkeyCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": forArch(loadValkeyCatalog(), catalogArch(r)), "arch": catalogArch(r)})
}

func (a *App) handlePSCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": forArch(loadPSCatalog(), catalogArch(r)), "arch": catalogArch(r)})
}

// upstreamVersionIssues checks a MariaDB or MySQL-Community selection against the
// catalog for the node's own image.
//
// Worth validating rather than leaving to the deploy because availability is
// genuinely uneven across the image matrix, in ways nothing about the form hints
// at: mariadb.org publishes no 10.6 for EL10 or for Ubuntu noble, and Oracle
// publishes no MySQL 8.0 repository for EL10 at all. Without this, picking one of
// those combinations fails minutes later inside a dnf transaction, with a mirror
// error rather than "that series does not exist for this OS".
//
// Only one of the two version pairs is consulted, chosen by node/frame type; the
// other is ignored, so callers can pass both without branching.
func upstreamVersionIssues(typ, label, os, osVersion, arch, mdMajor, mdVersion, ceMajor, ceVersion string) []issue {
	var (
		images  []PXCImage
		major   string
		version string
		product string
	)
	switch typ {
	case "mariadb", "mariadbrepl", "mariadbgalera":
		images, major, version, product = loadMariaDBCatalog(), mariadbMajorOf(mdMajor), mdVersion, "MariaDB"
	case "mysqlce", "mysqlcerepl", "mysqlceinnodb":
		images, major, version, product = loadMySQLCECatalog(), mysqlceMajorOf(ceMajor), ceVersion, "MySQL Community"
	default:
		return nil
	}
	// No catalog at all means versions.yaml predates these sections; `make versions`
	// is the fix, and saying so beats silently accepting anything.
	if len(images) == 0 {
		return []issue{{Level: "warning", Message: label + ": no " + product + " version catalogue — run `dbcanvas versions update`"}}
	}
	arch = archOr(arch)
	for _, im := range images {
		if im.OS != os || im.OSVersion != osVersion || im.Arch != arch {
			continue
		}
		avail := im.Versions[major]
		where := product + " " + major + " on " + os + " " + osVersion
		if len(avail) == 0 {
			return []issue{{Level: "error", Message: label + ": " + where + " has no packages — choose another series"}}
		}
		if version == "" {
			return nil // "" means newest available, which by definition exists
		}
		for _, v := range avail {
			if v == version {
				return nil
			}
		}
		return []issue{{Level: "error", Message: label + ": " + product + " " + version + " is not available for " + os + " " + osVersion + " — newest is " + avail[0]}}
	}
	return nil // unknown image; the missing-image check already reports it
}

// aioSpockMajors lists the PostgreSQL majors Spock can be built on for one image,
// newest first. Empty when the image is unknown or the catalog has not been
// generated, so callers treat "no catalog" as "cannot judge" rather than "nothing
// is allowed".
func aioSpockMajors(os, osVersion, arch string) []string {
	arch = archOr(arch)
	for _, im := range loadSpockCatalog() {
		if im.OS != os || im.OSVersion != osVersion || im.Arch != arch {
			continue
		}
		var out []string
		for m, vs := range im.Versions {
			if len(vs) > 0 {
				out = append(out, m)
			}
		}
		sort.Slice(out, func(i, j int) bool { return pgMajorNum(out[i]) > pgMajorNum(out[j]) })
		return out
	}
	return nil
}

// pgMajorNum parses a PostgreSQL major for ordering ("16" → 16); 0 when unparseable,
// which sorts such entries last rather than panicking on odd catalog data.
func pgMajorNum(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return n
}

func (a *App) handleMariaDBCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": forArch(loadMariaDBCatalog(), catalogArch(r)), "arch": catalogArch(r)})
}

func (a *App) handleMySQLCECatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": forArch(loadMySQLCECatalog(), catalogArch(r)), "arch": catalogArch(r)})
}

func (a *App) handleOrchestratorCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": forArch(loadOrchestratorCatalog(), catalogArch(r)), "arch": catalogArch(r)})
}

func (a *App) handlePSMDBCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	// ?distribution=community serves MongoDB's Community Server catalogue instead (MDB nodes).
	if isMongoCommunity(r.URL.Query().Get("distribution")) {
		writeJSON(w, http.StatusOK, map[string]any{"images": forArch(loadMDBCatalog(), catalogArch(r)), "arch": catalogArch(r), "majors": mdbMajors})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": forArch(loadPSMDBCatalog(), catalogArch(r)), "arch": catalogArch(r)})
}

func (a *App) handlePPGCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	// components is ppgcomponents.go's table, so the form greys out exactly what
	// validation would reject rather than keeping its own copy of the rules.
	// ?distribution=pgdg serves PGDG's catalogue instead. No components: the Percona
	// components are not offered on a PGDG node (distributionIssues).
	if isPGDG(r.URL.Query().Get("distribution")) {
		writeJSON(w, http.StatusOK, map[string]any{"images": forArch(loadPGDGCatalog(), catalogArch(r)), "arch": catalogArch(r), "components": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": forArch(loadPPGCatalog(), catalogArch(r)), "arch": catalogArch(r), "components": ppgComponents})
}

func (a *App) handleSpockCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": forArch(loadSpockCatalog(), catalogArch(r)), "arch": catalogArch(r)})
}

func (a *App) handleImagesCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	// platform is the architecture this installation targets (DOCKER_PLATFORM). The
	// catalogue only ever holds that one — `make images` builds the selected platform —
	// so the designer uses it to label nodes rather than storing an arch per node.
	//
	// eol is the end-of-life releases a Linux Client may also run, and only when EOL is on (see
	// eol.go). A list of its own rather than more entries in images: this catalogue is also what
	// the HAProxy and All in One forms pick an OS from, and neither installs anything on them.
	eol := []PXCImage{}
	if eolEnabled() && el7Available() {
		eol = append(eol, el7EOLImage())
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": forArch(loadImagesCatalog(), catalogArch(r)), "arch": catalogArch(r), "platform": platformArch(), "eol": eol})
}

// loadPDPSCatalog reads the top-level `pdps:` list of percona-release repositories
// from versions.yaml. Never errors — returns nil on any problem.
func loadPDPSCatalog() []string {
	path := versionsFilePath()
	if path == "" {
		return nil
	}
	f, err := openCatalog(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var out []string
	inPDPS := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			inPDPS = trimmed == "pdps:" || trimmed == "pdps: []"
			if trimmed == "pdps: []" {
				inPDPS = false
			}
			continue
		}
		if inPDPS && strings.HasPrefix(trimmed, "- ") {
			v := unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "-")))
			if v != "" {
				out = append(out, v)
			}
		}
	}
	return out
}

func (a *App) handlePDPSCatalog(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"repos": loadPDPSCatalog()})
}
