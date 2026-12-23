package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func opdTestTar(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for n, c := range files {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(c)), Typeflag: tar.TypeReg})
		tw.Write([]byte(c))
	}
	tw.Close()
	return b.Bytes()
}

type opdTestProg struct{ lines []string }

func (p *opdTestProg) phase(string, int)   {}
func (p *opdTestProg) logln(s string)      { p.lines = append(p.lines, s) }
func (p *opdTestProg) has(sub string) bool { return strings.Contains(strings.Join(p.lines, "\n"), sub) }

// The hash decides whether a build is reused: the same source from GitHub and from the node, where
// DBCanvas has rewritten deploy/, must agree, and a changed Go file must not.
func TestOpdDepSourceHash(t *testing.T) {
	base := map[string]string{"op-1.0.0/go.mod": "module x\ngo 1.26\n", "op-1.0.0/cmd/manager/main.go": "package main", "op-1.0.0/deploy/cr.yaml": "a"}
	h1, err := opdSourceHash(opdTestTar(t, base), "op-1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	base["op-1.0.0/deploy/cr.yaml"] = "rewritten on the node"
	if h2, _ := opdSourceHash(opdTestTar(t, base), "op-1.0.0"); h2 != h1 {
		t.Error("deploy/ must not count")
	}
	base["op-1.0.0/cmd/manager/main.go"] = "package main // edited"
	if h3, _ := opdSourceHash(opdTestTar(t, base), "op-1.0.0"); h3 == h1 {
		t.Error("an edited Go file must build again")
	}
	if _, err := opdSourceHash(opdTestTar(t, base), "op-2.0.0"); err == nil {
		t.Error("a tar of another release has no source to hash")
	}
}

func TestOpdDepBuildKey(t *testing.T) {
	m := opdBuildMeta{Operator: "pxc", Version: "1.20.0", Arch: "arm64", Go: "1.26", Delve: "latest", Source: "abc"}
	seen := map[string]bool{m.key(): true}
	if !strings.HasPrefix(m.key(), "pxc-1.20.0-arm64-") {
		t.Errorf("key %q does not say what it holds", m.key())
	}
	for _, f := range []func(*opdBuildMeta){
		func(m *opdBuildMeta) { m.Version = "1.21.0" }, func(m *opdBuildMeta) { m.Arch = "amd64" }, func(m *opdBuildMeta) { m.Go = "1.27" },
		func(m *opdBuildMeta) { m.Delve = "v1.28.0" }, func(m *opdBuildMeta) { m.Source = "abd" },
	} {
		c := m
		f(&c)
		if seen[c.key()] {
			t.Errorf("%+v shares a key", c)
		}
		seen[c.key()] = true
	}
	m.Built, m.Says = 5, "x" // what came out does not change what it is a build of
	if !seen[m.key()] {
		t.Error("the key depends on the result")
	}
	m.Version = "../../etc"
	if strings.ContainsAny(m.key(), "/") {
		t.Errorf("key %q leaves the directory", m.key())
	}
}

func TestOpdDepBuildsToDrop(t *testing.T) {
	now := time.Now()
	e := func(k string, mb int64, age int) opdBuildEntry {
		return opdBuildEntry{Key: k, Size: mb << 20, Used: now.Add(-time.Duration(age) * time.Hour)}
	}
	all := []opdBuildEntry{e("old", 80, 9), e("new", 80, 1), e("mid", 80, 5)}
	if got := opdBuildsToDrop(all, nil, 2, 1<<40); len(got) != 1 || got[0] != "old" {
		t.Errorf("by number: %v", got)
	}
	if got := opdBuildsToDrop(all, nil, 9, 170<<20); len(got) != 1 || got[0] != "old" {
		t.Errorf("by size: %v", got)
	}
	if got := opdBuildsToDrop(all, map[string]int{"old": 1}, 2, 1<<40); len(got) != 0 {
		t.Errorf("one being copied to a node must stay: %v", got)
	}
	if got := opdBuildsToDrop(all[:1], nil, 9, 1); len(got) != 0 {
		t.Errorf("the only build is kept however large: %v", got)
	}
}

// A second deploy takes the build from disk, with no container; a half-written one is not a build.
func TestOpdDepCacheReuse(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DB_PATH", filepath.Join(dir, "dbcanvas.db"))
	t.Setenv("DLV_VERSION", "")
	src := opdTestTar(t, map[string]string{"percona-xtradb-cluster-operator-1.20.0/go.mod": "module x\n\ngo 1.26.1\n"})
	cfg := &k3dConfig{Operator: "pxc", OperatorVer: "1.20.0"}
	h, _ := opdSourceHash(src, "percona-xtradb-cluster-operator-1.20.0")
	m := opdBuildMeta{Operator: "pxc", Version: "1.20.0", Arch: k3dDebugGOARCH(), Go: "1.26", Delve: "latest", Source: h, Deps: 2, Built: 1}
	kept := filepath.Join(opdBuildsDir(), m.key())
	os.MkdirAll(kept, 0o755)
	write := func(name, content string) {
		var b bytes.Buffer
		zw := gzip.NewWriter(&b)
		zw.Write([]byte(content))
		zw.Close()
		os.WriteFile(filepath.Join(kept, name), b.Bytes(), 0o644)
	}
	write("bin.tar.gz", "binaries")
	write("src.tar.gz", "sources")
	if opdBuildCached(opdBuildsDir(), m.key()) != nil {
		t.Fatal("a build without its meta.json was cut short and must not be used")
	}
	raw, _ := json.Marshal(m)
	os.WriteFile(filepath.Join(kept, "meta.json"), raw, 0o644)
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(filepath.Join(kept, "meta.json"), old, old)

	pr := &opdTestProg{}
	b, release, err := (&App{}).opdBuildFor(context.Background(), Stack{ID: 1}, src, cfg, pr)
	if err != nil {
		t.Fatal(err)
	}
	if !b.Cached || !pr.has("taken from the cache") {
		t.Errorf("not reused: %+v %v", b, pr.lines)
	}
	rc, err := b.Bin()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(rc); string(got) != "binaries" {
		t.Errorf("bin = %q", got)
	}
	rc.Close()
	if fi, _ := os.Stat(filepath.Join(kept, "meta.json")); time.Since(fi.ModTime()) > time.Hour {
		t.Error("using a build must make it the newest")
	}
	if opdBuilding.held[m.key()] != 1 {
		t.Error("a build in use is not held")
	}
	release()
	if len(opdBuilding.held) != 0 {
		t.Error("the build is still held")
	}

	// What a killed DBCanvas left goes after a day.
	junk := filepath.Join(opdBuildsDir(), ".pxc-junk")
	os.MkdirAll(junk, 0o755)
	os.Chtimes(junk, old, old)
	opdBuildsPrune(opdBuildsDir())
	if _, err := os.Stat(junk); err == nil {
		t.Error("an abandoned build was not removed")
	}
	if _, err := os.Stat(kept); err != nil {
		t.Error("the finished build was removed")
	}
}

// Paths as Delve gives them, from the build of the MongoDB operator 1.23.1 in the lab.
func TestOpdDepRel(t *testing.T) {
	for in, want := range map[string]string{
		"/go/pkg/mod/sigs.k8s.io/controller-runtime@v0.23.1/pkg/internal/controller/controller.go":            "mod:sigs.k8s.io/controller-runtime@v0.23.1/pkg/internal/controller/controller.go",
		"/go/pkg/mod/github.com/!azure/azure-sdk-for-go/sdk/azcore@v1.20.0/core.go":                           "mod:github.com/!azure/azure-sdk-for-go/sdk/azcore@v1.20.0/core.go",
		"/usr/local/go/src/runtime/asm_arm64.s":                                                               "std:runtime/asm_arm64.s",
		"/go/pkg/mod/golang.org/toolchain@v0.0.1-go1.26.3.linux-arm64/src/net/http/server.go":                 "std:net/http/server.go",
		"/go/src/github.com/percona/percona-server-mongodb-operator/pkg/controller/perconaservermongodb/x.go": "",
		"_cgo_gotypes.go":                "",
		"<autogenerated>":                "",
		"/usr/local/go/src/../../x":      "",
		"/go/pkg/mod/a@v1/../../../x.go": "",
		"":                               "",
	} {
		got, ok := opdDepRel(in)
		if got != want || ok != (want != "") {
			t.Errorf("%s: %q %v, want %q", in, got, ok, want)
		}
	}
	if p, err := opdDepNodePath("std:runtime/proc.go"); err != nil || p != "/opt/dbcanvas-debug/src/std/runtime/proc.go" {
		t.Errorf("%q %v", p, err)
	}
	for _, bad := range []string{"runtime/proc.go", "std:/etc/passwd", "mod:../bin/dlv", "etc:passwd", "std:"} {
		if p, err := opdDepNodePath(bad); err == nil {
			t.Errorf("%q gave %q", bad, p)
		}
	}
}

// The gathering script against a small module, with the toolchain of this machine.
func TestOpdDepScript(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go")
	}
	dir := t.TempDir()
	mc := filepath.Join(dir, "mc")
	dep := filepath.Join(mc, "example.net/dep@v1.0.0")
	for f, c := range map[string]string{
		filepath.Join(dir, "op/go.mod"):                                       "module example.net/op\n\ngo 1.21\n\nrequire example.net/dep v1.0.0\n",
		filepath.Join(dir, "op/main.go"):                                      "package main\n\nimport \"example.net/dep\"\n\nfunc main() { dep.F() }\n",
		filepath.Join(dep, "go.mod"):                                          "module example.net/dep\n",
		filepath.Join(dep, "dep.go"):                                          "package dep\n\nfunc F() {}\n",
		filepath.Join(dep, "dep_test.go"):                                     "package dep\n",
		filepath.Join(dep, "dep_windows.go"):                                  "package dep\n",
		filepath.Join(dep, "other/o.go"):                                      "package other\n",
		filepath.Join(mc, "cache/download/example.net/dep/@v/v1.0.0.mod"):     "module example.net/dep\n",
		filepath.Join(mc, "cache/download/example.net/dep/@v/v1.0.0.ziphash"): "h1:" + base64.StdEncoding.EncodeToString(make([]byte, 32)),
	} {
		os.MkdirAll(filepath.Dir(f), 0o755)
		os.WriteFile(f, []byte(c), 0o644)
	}
	cmd := exec.Command("sh", "-ec", opdDepScript)
	cmd.Dir = filepath.Join(dir, "op")
	out := filepath.Join(dir, "out/src")
	cmd.Env = append(os.Environ(), "DEPS="+out, "PKG=.", "CGO=0", "GOOS=linux", "GOARCH=arm64", "GOMODCACHE="+mc, "GOFLAGS=-mod=mod", "GOPROXY=off", "GOSUMDB=off")
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	if _, n := opdBuildSays(string(b)); n < 50 {
		t.Fatalf("gathered %d files: %s", n, b)
	}
	for f, want := range map[string]bool{
		"mod/example.net/dep@v1.0.0/dep.go": true, "mod/example.net/dep@v1.0.0/dep_test.go": false,
		"mod/example.net/dep@v1.0.0/dep_windows.go": false, "mod/example.net/dep@v1.0.0/other/o.go": false,
		"std/runtime/proc.go": true, "std/runtime/asm_arm64.s": true, "std/runtime/asm_amd64.s": false, "std/runtime/proc_test.go": false,
	} {
		if _, err := os.Stat(filepath.Join(out, f)); (err == nil) != want {
			t.Errorf("%s there: %v, want %v", f, err == nil, want)
		}
	}
	if says, n := opdBuildSays("deps 9067\ndlv v1.28.0\n"); says != "dlv v1.28.0" || n != 9067 {
		t.Errorf("says %q, %d", says, n)
	}
}
