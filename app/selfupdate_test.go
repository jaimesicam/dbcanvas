package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// These tests run `dbcanvas selfupdate` as a process of its own (this test program, started again
// with DBCANVAS_TEST_ROLE=run) against a stand-in for GitHub. The binaries it replaces are small
// scripts that start this test program as a stand-in dbcanvas (role fake), which answers
// `version` and serves the control socket like the real service.

func selfUpdateTestRole(role string) int {
	if role == "fake" {
		return fakeDBCanvas()
	}
	appVersion = os.Getenv("TEST_VERSION")
	updateAPIBase, updateRawBase = os.Getenv("TEST_API")+"/api", os.Getenv("TEST_API")+"/raw"
	selfUpdateExe = func() (string, error) { return os.Getenv("TEST_EXE"), nil }
	serviceStartWait = 5 * time.Second
	selfUpdateStep = func(step string) {
		if step == os.Getenv("TEST_KILL_AT") {
			os.Exit(99) // as a kill: nothing deferred runs
		}
		if step == "stop" && os.Getenv("TEST_DEPLOY_AT_STOP") != "" {
			os.WriteFile(filepath.Join(os.Getenv("DBCANVAS_DATA"), "deploying"), nil, 0o600)
		}
	}
	return runCLI(os.Args[1:])
}

// fakeDBCanvas is a dbcanvas of version FAKE_VERSION. As a service it writes its version in the
// database, as a release that changes the schema would. FAKE_MODE: nostart ends with an error
// after that, hang never answers, liar reports another version once it serves.
func fakeDBCanvas() int {
	version, mode := os.Getenv("FAKE_VERSION"), os.Getenv("FAKE_MODE")
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println("dbcanvas", version)
		return 0
	}
	dir := os.Getenv("DBCANVAS_DATA")
	lock, err := lockEngine(dir)
	if errors.Is(err, errEngineRunning) {
		return 0
	}
	db, _ := os.OpenFile(filepath.Join(dir, "dbcanvas.db"), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	fmt.Fprintln(db, "opened by", version)
	db.Close()
	switch mode {
	case "nostart":
		os.WriteFile(filepath.Join(dir, "dbcanvas.db-wal"), []byte("half written by "+version), 0o600)
		fmt.Fprintln(os.Stderr, "cannot start on this machine")
		return 1
	case "hang":
		time.Sleep(time.Minute)
		return 1
	case "liar":
		version = "0.0.1"
	}
	l, err := listenCtlSocket(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	done := make(chan bool, 1)
	deploying := func() (k soloKeepAlive) {
		if _, err := os.Stat(filepath.Join(dir, "deploying")); err == nil {
			k.Deploying, k.DeployingStacks = 1, []string{"lab-one"}
		}
		return k
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/solo/status", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"pid": os.Getpid(), "version": version, "instance": os.Getenv("DBCANVAS_INSTANCE"),
			"url": "http://127.0.0.1:1", "keepAlive": deploying()})
	})
	mux.HandleFunc("POST /api/solo/stop", func(w http.ResponseWriter, r *http.Request) {
		if k := deploying(); k.Deploying > 0 && r.URL.Query().Get("unlessDeploying") != "" {
			writeErr(w, http.StatusConflict, deployingNow(k))
			return
		}
		writeJSON(w, 200, map[string]any{"stopping": true})
		done <- true
	})
	go http.Serve(l, mux)
	select {
	case <-done:
	case <-time.After(time.Minute): // a test that went wrong leaves nothing behind
	}
	time.Sleep(50 * time.Millisecond)
	l.Close()
	os.Remove(ctlSocketPath(dir))
	lock.release()
	return 0
}

// updateLab is a data folder, an installed 0.1.4 and a published 0.1.5.
type updateLab struct {
	t        *testing.T
	bin, dir string // the binary's folder, and the data folder
	exe      string
	srv      *httptest.Server
	files    map[string][]byte // the release's files
	requests []string
	env      []string
}

func fakeBinary(version, mode string) []byte {
	self, _ := os.Executable()
	return []byte(fmt.Sprintf("#!/bin/sh\nDBCANVAS_TEST_ROLE=fake FAKE_VERSION=%s FAKE_MODE=%s exec '%s' \"$@\"\n", version, mode, self))
}

func newUpdateLab(t *testing.T, newVersion, mode string) *updateLab {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in binaries are shell scripts")
	}
	base, err := os.MkdirTemp(shortTempBase(), "dbcu") // short enough for the control socket
	if err != nil {
		t.Fatal(err)
	}
	base, _ = filepath.EvalSymlinks(base)
	l := &updateLab{t: t, bin: filepath.Join(base, "bin"), dir: filepath.Join(base, "data")}
	l.exe = filepath.Join(l.bin, "dbcanvas")
	os.Mkdir(l.bin, 0o755)
	os.Mkdir(l.dir, 0o700)
	l.write(l.exe, string(fakeBinary("0.1.4", "")), 0o755)
	l.write(filepath.Join(l.dir, "dbcanvas.db"), "the data\n", 0o600)
	asset := "dbcanvas-" + runtime.GOOS + "-" + runtime.GOARCH
	bin := fakeBinary(newVersion, mode)
	l.files = map[string][]byte{asset: bin, selfUpdateChecksums: checksumLine(bin, asset), selfUpdateBundle: []byte("{}")}
	l.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.requests = append(l.requests, r.URL.Path)
		switch {
		case r.URL.Path == "/api/releases/latest":
			rel := map[string]any{"tag_name": "v0.1.5", "html_url": "https://example.com/r"}
			var assets []map[string]string
			for n := range l.files {
				assets = append(assets, map[string]string{"name": n, "browser_download_url": l.srv.URL + "/dl/" + n})
			}
			rel["assets"] = assets
			writeJSON(w, 200, rel)
		case r.URL.Path == "/raw/v0.1.5/app/whatsnew.go":
			w.Write([]byte(`package main
var whatsNewNotes = []releaseNote{{Version: "0.1.5", Title: "A short title", Body: "b"}}`))
		case strings.HasPrefix(r.URL.Path, "/dl/"):
			w.Write(l.files[strings.TrimPrefix(r.URL.Path, "/dl/")])
		default:
			http.NotFound(w, r)
		}
	}))
	l.env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + base, "DBCANVAS_DATA=" + l.dir, "DBCANVAS_INSTANCE=updatelab",
		"TEST_EXE=" + l.exe, "TEST_API=" + l.srv.URL, "TEST_VERSION=0.1.4"}
	t.Cleanup(func() {
		if ctlReachable(l.dir) {
			ctl{c: ctlClient(l.dir)}.do("POST", "/api/solo/stop", nil, nil)
			l.settled()
		}
		l.srv.Close()
		os.Chmod(l.bin, 0o755)
		os.RemoveAll(base)
	})
	return l
}

func checksumLine(b []byte, name string) []byte {
	sum := sha256.Sum256(b)
	return []byte(hex.EncodeToString(sum[:]) + "  " + name + "\n")
}

func (l *updateLab) write(path, s string, mode os.FileMode) {
	l.t.Helper()
	if err := os.WriteFile(path, []byte(s), mode); err != nil {
		l.t.Fatal(err)
	}
}

func (l *updateLab) read(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

// start runs the installed binary as the service.
func (l *updateLab) start() {
	l.t.Helper()
	l.t.Setenv("DBCANVAS_DATA", l.dir)
	l.t.Setenv("DBCANVAS_INSTANCE", "the-service")
	if _, err := startService(l.exe, l.dir); err != nil {
		l.t.Fatal(err)
	}
}

// settled waits for a stopping service to let go of the data folder.
func (l *updateLab) settled() {
	for i := 0; i < 50; i++ {
		if lock, err := lockEngine(l.dir); err == nil {
			lock.release()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (l *updateLab) run(args ...string) (code int, out string) {
	l.t.Helper()
	self, _ := os.Executable()
	cmd := exec.Command(self, append([]string{"selfupdate"}, args...)...)
	cmd.Env = append(l.env, "DBCANVAS_TEST_ROLE=run")
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		l.t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), b.String()
}

func (l *updateLab) wantVersion(path, want string) {
	l.t.Helper()
	if got, err := binaryVersion(context.Background(), path); got != want {
		l.t.Errorf("%s is %q (%v), want %s", path, got, err, want)
	}
}

// wantUntouched checks that a refused update left the binary, the database and no other file.
func (l *updateLab) wantUntouched() {
	l.t.Helper()
	l.wantVersion(l.exe, "0.1.4")
	if ents, _ := os.ReadDir(l.bin); len(ents) != 1 {
		l.t.Errorf("left beside the binary: %v", ents)
	}
	if m, _ := filepath.Glob(filepath.Join(l.dir, selfUpdateBackup+"*")); len(m) != 0 {
		l.t.Errorf("a database backup was left: %v", m)
	}
}

func (l *updateLab) status() (st selfUpdateService, running bool) {
	u := &selfUpdater{dir: l.dir}
	st, running, _ = u.service()
	return st, running
}

func wantRun(t *testing.T, code int, out string, wantCode int, has ...string) {
	t.Helper()
	if code != wantCode {
		t.Errorf("exit status %d, want %d", code, wantCode)
	}
	for _, h := range has {
		if !strings.Contains(out, h) {
			t.Errorf("the output does not say %q", h)
		}
	}
	if t.Failed() {
		t.Log(out)
	}
}

func TestSelfUpdateWithTheServiceRunning(t *testing.T) {
	l := newUpdateLab(t, "0.1.5", "")
	l.start()
	before := l.read(filepath.Join(l.dir, "dbcanvas.db"))
	l.write(filepath.Join(l.dir, selfUpdateBackup+"0.1.4"), "an older backup", 0o600)
	l.write(previousPath(l.exe), "an older binary", 0o755)
	code, out := l.run("--yes")
	wantRun(t, code, out, 0, "0.1.4 → 0.1.5", "A short title", "signature is not checked", "The service runs again")
	l.wantVersion(l.exe, "0.1.5")
	l.wantVersion(previousPath(l.exe), "0.1.4")
	st, running := l.status()
	if !running || st.Version != "0.1.5" || st.Instance != "the-service" {
		t.Errorf("service: running %v %+v", running, st)
	}
	backup := filepath.Join(l.dir, selfUpdateBackup+"0.1.5")
	if got := l.read(backup); got != before {
		t.Errorf("the backup holds %q, want %q", got, before)
	}
	if fi, err := os.Stat(backup); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("backup: %v %v", fi, err)
	}
	if m, _ := filepath.Glob(filepath.Join(l.dir, selfUpdateBackup+"*")); len(m) != 1 {
		t.Errorf("backups kept: %v", m)
	}
	if ents, _ := os.ReadDir(l.bin); len(ents) != 2 {
		t.Errorf("beside the binary: %v", ents)
	}
}

func TestSelfUpdateWithTheServiceStopped(t *testing.T) {
	l := newUpdateLab(t, "0.1.5", "")
	code, out := l.run("--yes", "--json")
	var res selfUpdateResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	wantRun(t, code, out, 0)
	if !res.Updated || res.Restarted || res.RolledBack || res.Latest != "0.1.5" || res.Previous != previousPath(l.exe) || len(res.Notes) != 1 {
		t.Errorf("%+v", res)
	}
	l.wantVersion(l.exe, "0.1.5")
	if _, running := l.status(); running {
		t.Error("the service was started")
	}
}

func TestSelfUpdateRefusals(t *testing.T) {
	asset := "dbcanvas-" + runtime.GOOS + "-" + runtime.GOARCH
	for _, c := range []struct {
		name  string
		setup func(l *updateLab)
		args  []string
		code  int
		says  string
	}{
		{"bad checksum", func(l *updateLab) { l.files[selfUpdateChecksums] = checksumLine([]byte("other"), asset) }, []string{"--yes"}, 1, "does not match its checksum"},
		{"missing checksum", func(l *updateLab) {
			l.files[selfUpdateChecksums] = checksumLine([]byte("x"), asset+".sigstore.json")
		}, []string{"--yes"}, 1, "does not list " + asset},
		{"no checksums file", func(l *updateLab) { delete(l.files, selfUpdateChecksums) }, []string{"--yes"}, 1, "has no " + selfUpdateChecksums},
		{"no file for this computer", func(l *updateLab) { delete(l.files, asset) }, []string{"--yes"}, 1, "has no " + asset},
		{"no terminal", func(l *updateLab) {}, nil, 2, "pass --yes"},
		{"json asks nothing", func(l *updateLab) {}, []string{"--json"}, 2, "--check"},
		{"development build", func(l *updateLab) { l.env = append(l.env, "TEST_VERSION=dev") }, []string{"--yes"}, 1, "make dbcanvas"},
		{"source tree", func(l *updateLab) {
			os.Mkdir(filepath.Join(filepath.Dir(l.bin), "app"), 0o755)
			l.write(filepath.Join(filepath.Dir(l.bin), "app", "go.mod"), "module dbcanvas\n", 0o644)
		}, []string{"--yes"}, 1, "git pull"},
		{"only looking", func(l *updateLab) {}, []string{"--check"}, 3, "A short title"},
		{"already the newest", func(l *updateLab) { l.env = append(l.env, "TEST_VERSION=0.1.5") }, nil, 0, "is the latest release"},
		{"never back", func(l *updateLab) { l.env = append(l.env, "TEST_VERSION=0.2.0") }, []string{"--yes"}, 0, "newer than the latest"},
		{"already updated by another run", func(l *updateLab) { l.write(l.exe, string(fakeBinary("0.1.5", "")), 0o755) }, []string{"--yes"}, 1, "run it again"},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newUpdateLab(t, "0.1.5", "")
			c.setup(l)
			was := l.read(l.exe)
			code, out := l.run(c.args...)
			wantRun(t, code, out, c.code, c.says)
			if l.read(l.exe) != was {
				t.Error("the binary changed")
			}
			if ents, _ := os.ReadDir(l.bin); len(ents) != 1 {
				t.Errorf("left beside the binary: %v", ents)
			}
		})
	}
	t.Run("wrong version", func(t *testing.T) {
		l := newUpdateLab(t, "0.1.3", "")
		code, out := l.run("--yes")
		wantRun(t, code, out, 1, "says it is 0.1.3, not 0.1.5")
		l.wantUntouched()
	})
	t.Run("folder not writable", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root writes everywhere")
		}
		l := newUpdateLab(t, "0.1.5", "")
		os.Chmod(l.bin, 0o555)
		code, out := l.run("--yes")
		wantRun(t, code, out, 1, "you cannot write to "+l.bin)
		l.wantUntouched()
	})
	t.Run("another run", func(t *testing.T) {
		l := newUpdateLab(t, "0.1.5", "")
		lock, err := (&selfUpdater{exe: l.exe}).lockBinary()
		if err != nil {
			t.Fatal(err)
		}
		code, out := l.run("--yes")
		wantRun(t, code, out, 1, "another dbcanvas selfupdate")
		lock.release()
		l.wantUntouched()
	})
}

func TestSelfUpdateWaitsForDeploys(t *testing.T) {
	l := newUpdateLab(t, "0.1.5", "")
	l.start()
	l.write(filepath.Join(l.dir, "deploying"), "", 0o600)
	code, out := l.run("--yes")
	wantRun(t, code, out, 1, "lab-one is being deployed")
	for _, r := range l.requests {
		if strings.HasPrefix(r, "/dl/") {
			t.Errorf("downloaded %s for an update it refused", r)
		}
	}
	// One that starts after the first look is found when the service is asked to stop.
	os.Remove(filepath.Join(l.dir, "deploying"))
	l.env = append(l.env, "TEST_DEPLOY_AT_STOP=1")
	code, out = l.run("--yes")
	wantRun(t, code, out, 1, "Stopping the service", "lab-one is being deployed")
	l.wantUntouched()
	if st, running := l.status(); !running || st.Version != "0.1.4" {
		t.Errorf("service: %v %+v", running, st)
	}
}

func TestSelfUpdateRollsBack(t *testing.T) {
	for mode, says := range map[string]string{"nostart": "cannot start on this machine", "hang": "did not answer", "liar": "says it is 0.0.1"} {
		t.Run(mode, func(t *testing.T) {
			l := newUpdateLab(t, "0.1.5", mode)
			l.start()
			before := l.read(filepath.Join(l.dir, "dbcanvas.db"))
			code, out := l.run("--yes")
			wantRun(t, code, out, 1, says, "dbcanvas 0.1.4 and its database are back, and its service runs again")
			l.wantUntouched()
			if st, running := l.status(); !running || st.Version != "0.1.4" || st.Instance != "the-service" {
				t.Errorf("service: %v %+v", running, st)
			}
			// What the old one adds as it starts again, and nothing of the new one.
			if got := l.read(filepath.Join(l.dir, "dbcanvas.db")); got != before+"opened by 0.1.4\n" {
				t.Errorf("the database holds %q", got)
			}
			if _, err := os.Stat(filepath.Join(l.dir, "dbcanvas.db-wal")); err == nil {
				t.Error("the new version's write-ahead log is still beside the old database")
			}
		})
	}
}

// Killed at any step, there is a working binary at the path, and the next run finishes the work.
func TestSelfUpdateKilledHalfway(t *testing.T) {
	for step, version := range map[string]string{"stop": "0.1.4", "backup": "0.1.4", "swap: keep the old one": "0.1.4",
		"swap: move the new one in": "0.1.4", "swapped": "0.1.5"} {
		t.Run(step, func(t *testing.T) {
			l := newUpdateLab(t, "0.1.5", "")
			l.start()
			env := l.env
			l.env = append(l.env, "TEST_KILL_AT="+step)
			code, out := l.run("--yes")
			wantRun(t, code, out, 99)
			l.wantVersion(l.exe, version)
			l.env = append(env, "TEST_VERSION="+version)
			code, out = l.run("--yes")
			wantRun(t, code, out, 0)
			l.wantVersion(l.exe, "0.1.5")
			if version == "0.1.4" {
				l.wantVersion(previousPath(l.exe), "0.1.4")
				if ents, _ := os.ReadDir(l.bin); len(ents) != 2 {
					t.Errorf("beside the binary: %v", ents)
				}
			}
		})
	}
}

// Ctrl-C while it downloads changes nothing and leaves nothing.
func TestSelfUpdateInterrupted(t *testing.T) {
	l := newUpdateLab(t, "0.1.5", "")
	asked := make(chan bool, 1)
	inner := l.srv.Config.Handler
	l.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/dl/dbcanvas-"+runtime.GOOS+"-"+runtime.GOARCH {
			w.Write([]byte("#!/bin/sh\n"))
			w.(http.Flusher).Flush()
			asked <- true
			<-r.Context().Done()
			return
		}
		inner.ServeHTTP(w, r)
	})
	self, _ := os.Executable()
	cmd := exec.Command(self, "selfupdate", "--yes")
	cmd.Env = append(l.env, "DBCANVAS_TEST_ROLE=run")
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-asked:
	case <-time.After(20 * time.Second):
		cmd.Process.Kill()
	}
	cmd.Process.Signal(os.Interrupt)
	cmd.Wait()
	wantRun(t, cmd.ProcessState.ExitCode(), b.String(), 130, "nothing was changed")
	l.wantUntouched()
}

// With cosign installed, the release workflow's identity at this version's tag is asked for, and
// a no is final.
func TestSelfUpdateAsksCosign(t *testing.T) {
	for _, ok := range []bool{true, false} {
		l := newUpdateLab(t, "0.1.5", "")
		tools := filepath.Join(l.dir, "tools")
		os.Mkdir(tools, 0o755)
		end := "exit 0"
		if !ok {
			end = "echo no matching signatures >&2; exit 1"
		}
		l.write(filepath.Join(tools, "cosign"), "#!/bin/sh\necho \"$@\" > '"+l.dir+"/asked'\n"+end+"\n", 0o755)
		l.env = append(l.env, "PATH="+tools+":/usr/bin:/bin")
		code, out := l.run("--yes")
		if ok {
			wantRun(t, code, out, 0, "signature is the release workflow's, for v0.1.5")
			l.wantVersion(l.exe, "0.1.5")
		} else {
			wantRun(t, code, out, 1, "no matching signatures", "Nothing was changed")
			l.wantUntouched()
		}
		asked := l.read(filepath.Join(l.dir, "asked"))
		for _, want := range []string{"verify-blob ", "--certificate-identity https://github.com/jaimesicam/dbcanvas/.github/workflows/release.yml@refs/tags/v0.1.5 ",
			"--certificate-oidc-issuer https://token.actions.githubusercontent.com"} {
			if !strings.Contains(asked, want) {
				t.Errorf("cosign was not asked for %q: %s", want, asked)
			}
		}
	}
	l := newUpdateLab(t, "0.1.5", "")
	l.write(filepath.Join(l.dir, "cosign"), "#!/bin/sh\nexit 0\n", 0o755)
	l.env = append(l.env, "PATH="+l.dir+":/usr/bin:/bin")
	delete(l.files, selfUpdateBundle)
	code, out := l.run("--yes")
	wantRun(t, code, out, 1, "cannot be checked")
}

// Windows moves the running binary away first; a failure of the second rename brings it back.
func TestSwapBinaryAside(t *testing.T) {
	dir := t.TempDir()
	exe, file := filepath.Join(dir, "dbcanvas.exe"), filepath.Join(dir, "new")
	os.WriteFile(exe, []byte("old"), 0o755)
	if err := swapBinary(file, exe, "", true); err == nil {
		t.Fatal("a missing new file was moved in")
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatalf("the binary is %q", b)
	}
	os.WriteFile(file, []byte("new"), 0o755)
	os.WriteFile(filepath.Join(dir, "dbcanvas.previous.exe"), []byte("older"), 0o755)
	if err := swapBinary(file, exe, "", true); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(exe)
	b, _ := os.ReadFile(filepath.Join(dir, "dbcanvas.previous.exe"))
	if string(a) != "new" || string(b) != "old" {
		t.Errorf("binary %q, previous %q", a, b)
	}
}

func TestPreviousPaths(t *testing.T) {
	exe := filepath.Join("x", "dbcanvas")
	if p := previousPath(exe); p != exe+".previous" {
		t.Error(p)
	}
	if p := previousPath(exe + ".exe"); p != exe+".previous.exe" {
		t.Error(p)
	}
	if of, ok := previousOf(exe + ".previous.exe"); !ok || of != exe+".exe" {
		t.Error(of, ok)
	}
	if _, ok := previousOf(exe); ok {
		t.Error("dbcanvas is not a kept binary")
	}
}

// The service refuses to stop for an update while a deploy runs, and takes no deploy once it has
// agreed to.
func TestStopUnlessDeploying(t *testing.T) {
	a := newTestApp(t)
	stopped := make(chan bool, 1)
	a.soloStop = func() { stopped <- true }
	ask := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/api/solo/stop?unlessDeploying=1", nil)
		a.handleSoloStop(w, withPrincipal(r, principal{Socket: true}))
		return w
	}
	run, ok := a.beginDeploy(7)
	if !ok {
		t.Fatal("no deploy")
	}
	if w := ask(); w.Code != http.StatusConflict {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	a.abortDeploy(7, run)
	if run, ok = a.beginDeploy(7); !ok {
		t.Fatal("a refused stop left deploys closed")
	}
	a.abortDeploy(7, run)
	if w := ask(); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if _, ok := a.beginDeploy(7); ok {
		t.Error("a deploy started in a service that is stopping")
	}
	<-stopped
}

// --help prints and does nothing else, for every command and every group of commands; what a
// command does not take is a usage error.
func TestHelpNeverActs(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range cliCommands {
		words := strings.Fields(c.Name)
		for n := 1; n <= len(words); n++ {
			name := strings.Join(words[:n], " ")
			if seen[name] || name == "help" {
				continue
			}
			seen[name] = true
			for _, h := range []string{"-h", "--help"} {
				if !cliHelpAsked(append(append([]string{}, words[:n]...), h)) {
					t.Errorf("dbcanvas %s %s is not help", name, h)
				}
			}
		}
	}
	for _, args := range [][]string{{"stop"}, {"exec", "lab", "ps-01", "mysql", "-h", "db"}, {"exec", "lab", "ps-01", "--", "ls", "--help"}, {"nosuch", "--help"}, {}} {
		if cliHelpAsked(args) {
			t.Errorf("%v was taken for help", args)
		}
	}
	if !cliHelpAsked([]string{"token", "rm", "3", "--help"}) || !cliHelpAsked([]string{"versions", "update", "-h"}) {
		t.Error("help after an argument was missed")
	}
	t.Setenv("DBCANVAS_DATA", filepath.Join(t.TempDir(), "never-made"))
	for _, args := range [][]string{{"now"}, {"--force"}} {
		for name, f := range map[string]func([]string) error{"stop": cliStop, "doctor": cliDoctor, "rotate-key": cliRotateKey} {
			err := f(args)
			var usage errUsage
			var exit errExit
			if !errors.As(err, &usage) && !(errors.As(err, &exit) && exit.code == 2) {
				t.Errorf("%s %v: %v", name, args, err)
			}
		}
	}
	if _, err := os.Stat(os.Getenv("DBCANVAS_DATA")); err == nil {
		t.Error("a refused command made the data folder")
	}
}
