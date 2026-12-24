package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

// A real core for the upload tests: a small program called mysqld, compiled with a build id,
// running, and its core written by gdb's gcore. Two builds, so a wrong binary can be uploaded.
type testCore struct {
	dir, core, bin, otherBin string
}

var (
	testCoreOnce sync.Once
	testCoreVal  *testCore
	testCoreErr  string
)

func makeTestCore(t *testing.T) *testCore {
	t.Helper()
	testCoreOnce.Do(func() {
		for _, tool := range []string{"gcc", "gcore"} {
			if _, err := exec.LookPath(tool); err != nil {
				testCoreErr = tool + " is not installed"
				return
			}
		}
		dir, err := os.MkdirTemp("", "coreupload-")
		if err != nil {
			testCoreErr = err.Error()
			return
		}
		src := filepath.Join(dir, "srv.c")
		os.WriteFile(src, []byte("#include <unistd.h>\n#include <stdio.h>\nint main(){printf(\"ready\\n\");fflush(stdout);for(;;)pause();}\n"), 0o644)
		other := filepath.Join(dir, "other.c")
		os.WriteFile(other, []byte("#include <unistd.h>\nint main(){for(;;)sleep(1);}\n"), 0o644)
		bin := filepath.Join(dir, "mysqld")
		obin := filepath.Join(dir, "other", "mysqld")
		os.MkdirAll(filepath.Dir(obin), 0o755)
		for _, c := range [][]string{{"-o", bin, src}, {"-o", obin, other}} {
			if out, err := exec.Command("gcc", append([]string{"-O0", "-Wl,--build-id"}, c...)...).CombinedOutput(); err != nil {
				testCoreErr = "gcc: " + string(out)
				return
			}
		}
		cmd := exec.Command(bin)
		stdout, _ := cmd.StdoutPipe()
		if err := cmd.Start(); err != nil {
			testCoreErr = err.Error()
			return
		}
		defer func() { cmd.Process.Kill(); cmd.Wait() }()
		buf := make([]byte, 6)
		io.ReadFull(stdout, buf)
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		prefix := filepath.Join(dir, "core.mysqld")
		if out, err := exec.CommandContext(ctx, "gcore", "-o", prefix, fmt.Sprint(cmd.Process.Pid)).CombinedOutput(); err != nil {
			testCoreErr = "gcore: " + lastLines(string(out), 300)
			return
		}
		core := fmt.Sprintf("%s.%d", prefix, cmd.Process.Pid)
		if !coreIsELFCore(core) {
			testCoreErr = "gcore wrote no core"
			return
		}
		testCoreVal = &testCore{dir: dir, core: core, bin: bin, otherBin: obin}
	})
	if testCoreVal == nil {
		t.Skip("no test core: " + testCoreErr)
	}
	return testCoreVal
}

// uploadTestEnv points the staging directory and GDB_MOUNT_ROOT at temp directories and places
// into the mount root directly. It returns the app, a signed-in user and the mount root.
func uploadTestEnv(t *testing.T) (*App, User, string) {
	t.Helper()
	app := newTestApp(t)
	u, err := app.store.CreateUser("owner")
	if err != nil {
		t.Fatal(err)
	}
	stage, mount := t.TempDir(), t.TempDir()
	oldRoot, oldPlace, oldRemove, oldCache := coreUploadRoot, coreUploadPlace, coreUploadRemoveStore, coreReaderCacheDir
	cache := t.TempDir()
	coreUploadRoot = func() string { return stage }
	coreReaderCacheDir = func() string { return cache }
	coreUploadPlace = func(ctx context.Context, a *App, src, name string, moved func(int64)) error {
		dst := filepath.Join(mount, coreCollectSub, name)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		moved(1)
		return os.Rename(src, dst)
	}
	coreUploadRemoveStore = func(ctx context.Context, a *App, name string) error {
		return os.RemoveAll(filepath.Join(mount, coreCollectSub, name))
	}
	t.Setenv("GDB_MOUNT_ROOT", mount)
	t.Cleanup(func() {
		coreUploadRoot, coreUploadPlace, coreUploadRemoveStore, coreReaderCacheDir = oldRoot, oldPlace, oldRemove, oldCache
	})
	return app, u, mount
}

type uploadFile struct {
	part, name string
	data       []byte
}

func multipartBody(t *testing.T, files []uploadFile, fields map[string]string) (*bytes.Buffer, string) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	for _, f := range files {
		w, _ := mw.CreateFormFile(f.part, f.name)
		w.Write(f.data)
	}
	mw.Close()
	return &b, mw.FormDataContentType()
}

func postUpload(t *testing.T, app *App, user User, files []uploadFile, fields map[string]string) (*httptest.ResponseRecorder, coreUpload) {
	t.Helper()
	body, ct := multipartBody(t, files, fields)
	req := httptest.NewRequest("POST", "/api/gdb/cores/upload", body)
	req.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()
	app.handleCoreUpload(w, withPrincipal(req, principal{User: user}))
	var u coreUpload
	json.Unmarshal(w.Body.Bytes(), &u)
	return w, u
}

func waitUpload(t *testing.T, id string) coreUpload {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		u := coreUploadGet(id)
		if u == nil {
			t.Fatalf("upload %s is gone", id)
		}
		v := u.view()
		if v.State == "done" || v.State == "failed" {
			return v
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("upload %s did not finish", id)
	return coreUpload{}
}

// tarOf builds a tar of name → content ("dir/" names a directory; a "->target" content a symlink).
func coreTarOf(t *testing.T, entries [][2]string) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, e := range entries {
		name, data := e[0], e[1]
		h := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}
		switch {
		case strings.HasSuffix(name, "/"):
			h.Typeflag, h.Size, h.Mode = tar.TypeDir, 0, 0o755
			data = ""
		case strings.HasPrefix(data, "->"):
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, data[2:], 0
			data = ""
		case strings.HasPrefix(data, "=>"):
			h.Typeflag, h.Linkname, h.Size = tar.TypeLink, data[2:], 0
			data = ""
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(data))
	}
	tw.Close()
	return b.Bytes()
}

func zstdOf(t *testing.T, b []byte) []byte {
	var out bytes.Buffer
	enc, _ := zstd.NewWriter(&out)
	enc.Write(b)
	enc.Close()
	return out.Bytes()
}

func gzipOf(b []byte) []byte {
	var out bytes.Buffer
	g := gzip.NewWriter(&out)
	g.Write(b)
	g.Close()
	return out.Bytes()
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The bundle made by the kit's own collector, gzip and recompressed as zstd: unpacked into the
// collected layout, the core checked against its binary (same build id), nothing missing, the
// build read from host.txt, listed as an uploaded core in state new.
func TestCoreUploadCollectorBundle(t *testing.T) {
	tc := makeTestCore(t)
	if os.Geteuid() != 0 {
		t.Skip("the collector runs as root")
	}
	out := t.TempDir()
	script, _ := filepath.Abs("core_readers/_kit/dbcanvas-core-collect.sh")
	cmd := exec.Command("bash", script, "--core", tc.core, "--binary", tc.bin, "--out", out, "--engine", "mysql")
	cmd.Env = append(os.Environ(), "PATH=/usr/bin:/bin:/usr/sbin:/sbin") // no zstd: a .tar.gz
	res, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("collector: %v\n%s", err, res)
	}
	t.Cleanup(func() { os.RemoveAll(tc.core + ".beside") })
	bundles, _ := filepath.Glob(filepath.Join(out, "core-bundle-*.tar*"))
	if len(bundles) != 1 {
		t.Fatalf("collector made %v\n%s", bundles, res)
	}
	gz, _ := os.ReadFile(bundles[0])
	gr, _ := gzip.NewReader(bytes.NewReader(gz))
	plain, _ := io.ReadAll(gr)

	for _, c := range []struct {
		name string
		data []byte
	}{
		{"core-bundle-h-1.tar.gz", gz}, {"core-bundle-h-1.tar.zst", zstdOf(t, plain)}, {"core-bundle-h-1.tar", plain},
	} {
		t.Run(c.name, func(t *testing.T) {
			app, user, mount := uploadTestEnv(t)
			w, u := postUpload(t, app, user, []uploadFile{{"bundle", c.name, c.data}}, nil)
			if w.Code != http.StatusAccepted {
				t.Fatalf("upload: %d %s", w.Code, w.Body)
			}
			v := waitUpload(t, u.ID)
			if v.State != "done" {
				t.Fatalf("state %s: %s", v.State, v.Error)
			}
			chk := v.Check
			if chk.BuildIDMatch == nil || !*chk.BuildIDMatch {
				t.Errorf("build ids: core %q binary %q match %v", chk.CoreBuild, chk.BinaryBuild, chk.BuildIDMatch)
			}
			if len(chk.Missing) != 0 {
				t.Errorf("missing %v", chk.Missing)
			}
			if chk.Arch != "amd64" && chk.Arch != "arm64" || chk.Exe != tc.bin || chk.Libraries < 2 {
				t.Errorf("check %+v", chk)
			}
			b := v.Build
			if b.Engine != "mysql" || b.Product != "ps" || b.OS == "" || b.Arch != chk.Arch {
				t.Errorf("build %+v", b)
			}
			base := filepath.Join(mount, coreCollectSub, v.Store)
			core := filepath.Base(tc.core)
			for _, p := range []string{"cores/" + core, "cores/" + core + ".beside/host.txt", "cores/" + core + ".beside/bundle-manifest.txt", "libs" + tc.bin} {
				if _, err := os.Stat(filepath.Join(base, p)); err != nil {
					t.Errorf("%s not placed: %v", p, err)
				}
			}
			if b.CoreDir != filepath.Join(mount, coreCollectSub, v.Store, "cores") || !coreDirName.MatchString(v.Store) {
				t.Errorf("coreDir %s store %s", b.CoreDir, v.Store)
			}
			if _, err := os.Stat(filepath.Join(coreUploadDir(v.ID), "in")); !os.IsNotExist(err) {
				t.Errorf("the received pieces were kept: %v", err)
			}
			list := coreUploadEntries(nil, nil, nil)
			if len(list) != 1 || list[0].How != "uploaded" || list[0].State != "new" || list[0].ID != "upload~"+v.ID+"~"+core || list[0].Upload == nil {
				t.Fatalf("list %+v", list)
			}
			// Mounted by a client: the client's entry is marked, no second entry.
			tgt := gdbTarget{StackID: 3, NodeID: "c1", CoreDir: b.CoreDir}
			list = coreUploadEntries([]coreListEntry{{ID: "3~c1~" + core, Name: core, StackID: 3, NodeID: "c1", How: "crash"}}, []gdbTarget{tgt}, nil)
			if len(list) != 1 || list[0].How != "uploaded" || list[0].Upload == nil {
				t.Errorf("mounted list %+v", list)
			}
		})
	}
}

// A core and its binary (the core zstd-compressed): the binary lands where the core says the
// executable was, the libraries it maps are named as missing. The wrong binary is told apart.
func TestCoreUploadCoreAndBinary(t *testing.T) {
	tc := makeTestCore(t)
	core, _ := os.ReadFile(tc.core)
	bin, _ := os.ReadFile(tc.bin)
	other, _ := os.ReadFile(tc.otherBin)

	t.Run("right binary", func(t *testing.T) {
		app, user, mount := uploadTestEnv(t)
		w, u := postUpload(t, app, user, []uploadFile{{"core", "core.mysqld.77.zst", zstdOf(t, core)}, {"binary", "mysqld", bin},
			{"options", "my.cnf", []byte("[mysqld]\nlog_error=/var/log/mysqld.log\npassword = hunter2\n")}},
			map[string]string{"version": "8.0.43-34.1", "os": "oraclelinux", "osVersion": "9"})
		if w.Code != http.StatusAccepted {
			t.Fatalf("upload: %d %s", w.Code, w.Body)
		}
		v := waitUpload(t, u.ID)
		if v.State != "done" {
			t.Fatalf("state %s: %s", v.State, v.Error)
		}
		if v.Core != "core.mysqld.77" {
			t.Errorf("core named %q", v.Core)
		}
		if v.Check.BuildIDMatch == nil || !*v.Check.BuildIDMatch {
			t.Errorf("build id: %+v", v.Check)
		}
		hasLibc := false
		for _, m := range v.Check.Missing {
			hasLibc = hasLibc || strings.Contains(m, "libc.so")
		}
		if !hasLibc {
			t.Errorf("libc not named missing: %v", v.Check.Missing)
		}
		b := v.Build
		if b.Product != "ps" || b.Version != "8.0.43-34.1" || b.Major != "8.0" || b.OS != "oraclelinux" || b.OSVersion != "9" {
			t.Errorf("build %+v", b)
		}
		base := filepath.Join(mount, coreCollectSub, v.Store)
		if _, err := os.Stat(filepath.Join(base, "libs", tc.bin)); err != nil {
			t.Errorf("binary not at the executable's path: %v", err)
		}
		cnf := mustRead(t, filepath.Join(base, "cores", v.Core+".beside", "options", "my.cnf"))
		if strings.Contains(cnf, "hunter2") || !strings.Contains(cnf, "password = ****(masked, 7 chars)") || v.Masked != 1 {
			t.Errorf("option file not masked (%d): %q", v.Masked, cnf)
		}
	})
	t.Run("wrong binary", func(t *testing.T) {
		app, user, _ := uploadTestEnv(t)
		_, u := postUpload(t, app, user, []uploadFile{{"core", "core.1", core}, {"binary", "mysqld", other}}, nil)
		v := waitUpload(t, u.ID)
		if v.State != "done" || v.Check.BuildIDMatch == nil || *v.Check.BuildIDMatch {
			t.Fatalf("a binary of another build was not told apart: %s %+v", v.State, v.Check)
		}
		if !strings.Contains(strings.Join(v.Check.Warnings, "\n"), "build ids differ") || len(v.Check.Mismatched) == 0 {
			t.Errorf("warnings %v mismatched %v", v.Check.Warnings, v.Check.Mismatched)
		}
	})
	t.Run("not a core", func(t *testing.T) {
		app, user, _ := uploadTestEnv(t)
		_, u := postUpload(t, app, user, []uploadFile{{"core", "core.1", bin}, {"binary", "mysqld", bin}}, nil)
		v := waitUpload(t, u.ID)
		if v.State != "failed" || !strings.Contains(v.Error, "not an ELF core") {
			t.Errorf("%s: %s", v.State, v.Error)
		}
	})
}

// A bundle with option files and a command line holding passwords, made without masking
// (--raw): the upload masks them, and the password appears nowhere, neither on disk nor in the
// upload's record.
func TestCoreUploadMasksBesideFiles(t *testing.T) {
	tc := makeTestCore(t)
	core, _ := os.ReadFile(tc.core)
	bin, _ := os.ReadFile(tc.bin)
	app, user, mount := uploadTestEnv(t)
	bundle := coreTarOf(t, [][2]string{
		{"./", ""}, {"./MANIFEST", "DBCanvas core bundle"}, {"./" + filepath.Base(tc.core), string(core)},
		{"./beside/", ""}, {"./beside/host.txt", "host=db7\ncollected=20261220T101112Z\nengine=galera\nos=ol 9.4\narch=x86_64\npkg=percona-xtradb-cluster-server\npkgver=8.0.41-32.1.el9\nmasked=no\n"},
		{"./beside/options/etc_my.cnf", "[mysqld]\nwsrep_sst_auth = sst:S3cretSST\n# password=OldS3cret\nrequirepass foo-S3cret\nport=3306\n"},
		{"./beside/proc/cmdline.txt", "/usr/sbin/mysqld --user=mysql --keyring-vault-token=S3cretTok --port=3306"},
		{"./sysroot" + tc.bin, string(bin)},
	})
	_, u := postUpload(t, app, user, []uploadFile{{"bundle", "b.tar.zst", zstdOf(t, bundle)}}, nil)
	v := waitUpload(t, u.ID)
	if v.State != "done" {
		t.Fatalf("%s: %s", v.State, v.Error)
	}
	if v.Masked != 4 {
		t.Errorf("masked %d values, want 4", v.Masked)
	}
	b := v.Build
	if b.Product != "pxc" || b.Version != "8.0.41-32.1" || b.OS != "oraclelinux" || b.OSVersion != "9" || v.Host != "db7" || v.At != "2026-12-20T10:11:12Z" {
		t.Errorf("build %+v host %s at %s", b, v.Host, v.At)
	}
	beside := filepath.Join(mount, coreCollectSub, v.Store, "cores", v.Core+".beside")
	filepath.Walk(filepath.Join(mount, coreCollectSub, v.Store, "cores"), func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() && fi.Size() < 1<<20 && strings.Contains(mustRead(t, p), "S3cret") {
			t.Errorf("%s still holds a secret: %q", p, mustRead(t, p))
		}
		return nil
	})
	if s := mustRead(t, filepath.Join(beside, "options", "etc_my.cnf")); !strings.Contains(s, "wsrep_sst_auth = ****(masked, 13 chars)") || !strings.Contains(s, "port=3306") {
		t.Errorf("my.cnf %q", s)
	}
	if s := mustRead(t, filepath.Join(beside, "proc", "cmdline.txt")); !strings.Contains(s, "--keyring-vault-token=****(masked, 9 chars)") || !strings.Contains(s, "--port=3306") {
		t.Errorf("cmdline %q", s)
	}
	rec := mustRead(t, filepath.Join(coreUploadDir(v.ID), "upload.json"))
	if strings.Contains(rec, "S3cret") {
		t.Error("the upload's record holds a secret")
	}
	// masking twice changes nothing
	again, n := coreMaskLines([]byte("password = ****(masked, 7 chars)\n"))
	if n != 0 || string(again) != "password = ****(masked, 7 chars)\n" {
		t.Errorf("re-masked: %q", again)
	}
}

// Every way an archive can name a path outside itself is refused, and nothing is written
// outside the destination.
func TestCoreUploadArchiveTraversal(t *testing.T) {
	cases := map[string][][2]string{
		"dot-dot":          {{"./ok", "x"}, {"../evil", "x"}},
		"inner dot-dot":    {{"sysroot/../../evil", "x"}},
		"absolute":         {{"/etc/evil", "x"}},
		"symlink out":      {{"sysroot/lib", "->../../.."}, {"x", "y"}},
		"hard link out":    {{"evil", "=>../../etc/passwd"}},
		"backslash dotdot": {{"..\\evil", "x"}},
	}
	for name, ents := range cases {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			dst := filepath.Join(parent, "dst")
			os.MkdirAll(dst, 0o755)
			_, err := coreUnpackTar(bytes.NewReader(coreTarOf(t, ents)), dst, &coreUnpackBudget{Bytes: 1 << 20, Entries: 100})
			if err == nil || !strings.Contains(err.Error(), "refused") {
				t.Errorf("not refused: %v", err)
			}
			ents, _ := os.ReadDir(parent)
			if len(ents) != 1 {
				t.Errorf("something was written beside the destination: %v", ents)
			}
		})
	}
	// A link inside the archive is kept, relative; a file is never written through a link.
	dst := t.TempDir()
	_, err := coreUnpackTar(bytes.NewReader(coreTarOf(t, [][2]string{{"usr/lib64/libc.so.6", "elf"}, {"lib64", "->usr/lib64"}, {"abs", "->/usr/lib64/libc.so.6"}})), dst, &coreUnpackBudget{Bytes: 1 << 20, Entries: 100})
	if err != nil {
		t.Fatal(err)
	}
	if l, _ := os.Readlink(filepath.Join(dst, "abs")); l != "usr/lib64/libc.so.6" {
		t.Errorf("absolute link made %q", l)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "lib64", "libc.so.6")); err != nil || string(b) != "elf" {
		t.Errorf("link not followed inside: %v", err)
	}
	// A file after a link of the same directory name: the link is made last and skipped, the
	// file is written in a real directory.
	dst2 := t.TempDir()
	coreUnpackTar(bytes.NewReader(coreTarOf(t, [][2]string{{"d", "->/"}, {"d/x", "y"}})), dst2, &coreUnpackBudget{Bytes: 1 << 20, Entries: 100})
	if fi, err := os.Lstat(filepath.Join(dst2, "d")); err != nil || !fi.IsDir() {
		t.Errorf("d is not a real directory: %v", err)
	}
}

// The size limits: a declared length over the limit is refused before a byte is stored, a body
// that runs past it is cut off and the upload removed, and an unpacked size over its limit fails
// the job with which limit it was.
func TestCoreUploadSizeLimits(t *testing.T) {
	app, user, _ := uploadTestEnv(t)
	t.Setenv("CORE_UPLOAD_MAX_BYTES", "1K")
	if coreUploadMaxBytes() != 1024 || coreUploadMaxUnpacked() != 4096 {
		t.Fatalf("limits %d %d", coreUploadMaxBytes(), coreUploadMaxUnpacked())
	}
	req := httptest.NewRequest("POST", "/api/gdb/cores/upload?part=core&name=c", bytes.NewReader(make([]byte, 2048)))
	w := httptest.NewRecorder()
	app.handleCoreUpload(w, withPrincipal(req, principal{User: user}))
	if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), "CORE_UPLOAD_MAX_BYTES") {
		t.Errorf("declared length: %d %s", w.Code, w.Body)
	}
	// no length declared (chunked): cut off while streaming
	body, ct := multipartBody(t, []uploadFile{{"core", "c", make([]byte, 4096)}}, nil)
	req = httptest.NewRequest("POST", "/api/gdb/cores/upload", io.MultiReader(body))
	req.ContentLength = -1
	req.Header.Set("Content-Type", ct)
	w = httptest.NewRecorder()
	app.handleCoreUpload(w, withPrincipal(req, principal{User: user}))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("streamed past the limit: %d %s", w.Code, w.Body)
	}
	if left := coreUploadAll(); len(left) != 0 {
		t.Errorf("a refused upload was kept: %v", left[0].ID)
	}
	// unpacked past its limit: a small zstd of a large tar
	t.Setenv("CORE_UPLOAD_MAX_UNPACKED", "64K")
	big := coreTarOf(t, [][2]string{{"core.1", string(make([]byte, 200<<10))}})
	_, u := postUpload(t, app, user, []uploadFile{{"bundle", "b.tar.zst", zstdOf(t, big)}}, nil)
	if u.ID == "" {
		t.Fatal("no upload")
	}
	v := waitUpload(t, u.ID)
	if v.State != "failed" || !strings.Contains(v.Error, "CORE_UPLOAD_MAX_UNPACKED") {
		t.Errorf("%s: %s", v.State, v.Error)
	}
}

// Raw pieces: a broken upload resumes from what arrived; a piece past it is refused with the
// offset to resume from.
func TestCoreUploadResume(t *testing.T) {
	tc := makeTestCore(t)
	app, user, _ := uploadTestEnv(t)
	core, _ := os.ReadFile(tc.core)
	bin, _ := os.ReadFile(tc.bin)
	send := func(q string, body []byte) (int, coreUpload, string) {
		req := httptest.NewRequest("POST", "/api/gdb/cores/upload?"+q, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/octet-stream")
		w := httptest.NewRecorder()
		app.handleCoreUpload(w, withPrincipal(req, principal{User: user}))
		var out struct {
			coreUpload
			Upload *coreUpload `json:"upload"`
		}
		json.Unmarshal(w.Body.Bytes(), &out)
		if out.Upload != nil {
			return w.Code, *out.Upload, w.Body.String()
		}
		return w.Code, out.coreUpload, w.Body.String()
	}
	half := len(core) / 2
	code, u, body := send("part=core&name=core.mysqld.9&offset=0", core[:half])
	if code != 200 || u.ID == "" || u.Received["core"] != int64(half) {
		t.Fatalf("first piece: %d %s", code, body)
	}
	code, _, body = send(fmt.Sprintf("upload=%s&part=core&offset=%d", u.ID, half+10), core[half+10:])
	if code != http.StatusConflict || !strings.Contains(body, fmt.Sprintf("resume from %d", half)) {
		t.Errorf("a gap was taken: %d %s", code, body)
	}
	// a broken piece: the bytes that came are kept
	req := httptest.NewRequest("POST", fmt.Sprintf("/api/gdb/cores/upload?upload=%s&part=core&offset=%d", u.ID, half), io.MultiReader(bytes.NewReader(core[half:half+100]), errReader{}))
	w := httptest.NewRecorder()
	app.handleCoreUpload(w, withPrincipal(req, principal{User: user}))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), fmt.Sprintf("offset=%d", half+100)) {
		t.Errorf("broken piece: %d %s", w.Code, w.Body)
	}
	code, _, body = send(fmt.Sprintf("upload=%s&part=core&offset=%d&done=1", u.ID, half+100), core[half+100:])
	if code != 200 {
		t.Fatalf("rest: %d %s", code, body)
	}
	code, _, body = send(fmt.Sprintf("upload=%s&part=binary&name=mysqld&offset=0&done=1&finish=1&product=ps&version=8.4.13-13.1", u.ID), bin)
	if code != http.StatusAccepted {
		t.Fatalf("finish: %d %s", code, body)
	}
	v := waitUpload(t, u.ID)
	if v.State != "done" || v.Check.Bytes != int64(len(core)) || v.Check.BuildIDMatch == nil || !*v.Check.BuildIDMatch || v.Build.Major != "8.4" {
		t.Errorf("%s %s %+v", v.State, v.Error, v.Check)
	}
	code, _, _ = send(fmt.Sprintf("upload=%s&part=core&offset=0", u.ID), core)
	if code != http.StatusConflict {
		t.Errorf("a finished upload took a piece: %d", code)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// Delete: an uploaded core goes from the mount root with its readers' results; Analyse on it
// says which analysis client it needs while none mounts it.
func TestCoreUploadDeleteAndAnalyse(t *testing.T) {
	tc := makeTestCore(t)
	app, user, mount := uploadTestEnv(t)
	core, _ := os.ReadFile(tc.core)
	bin, _ := os.ReadFile(tc.bin)
	_, u := postUpload(t, app, user, []uploadFile{{"core", "core.5", core}, {"binary", "mysqld", bin}}, map[string]string{"version": "8.0.43-34.1", "os": "rocky", "osVersion": "8"})
	v := waitUpload(t, u.ID)
	if v.State != "done" {
		t.Fatalf("%s: %s", v.State, v.Error)
	}
	// Analyse
	req := httptest.NewRequest("POST", "/api/gdb/cores/x/analyse", nil)
	req.SetPathValue("core", v.CoreID)
	w := httptest.NewRecorder()
	app.handleCoreAnalyse(w, withPrincipal(req, principal{User: user}))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"needsClient":true`) || !strings.Contains(w.Body.String(), "Oracle Linux 8") {
		t.Errorf("analyse: %d %s", w.Code, w.Body)
	}
	// some results of the readers
	cache := filepath.Join(coreReaderCacheDir(), coreUnsafePath.ReplaceAllString(v.CoreID, "_")+"@abc")
	os.MkdirAll(cache, 0o755)
	keep := filepath.Join(coreReaderCacheDir(), "1_n_core.5@abc")
	os.MkdirAll(keep, 0o755)
	req = httptest.NewRequest("DELETE", "/api/gdb/uploads/"+v.ID, nil)
	req.SetPathValue("id", v.ID)
	w = httptest.NewRecorder()
	app.handleCoreUploadDelete(w, withPrincipal(req, principal{User: user}))
	if w.Code != 200 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(mount, coreCollectSub, v.Store)); !os.IsNotExist(err) {
		t.Error("the core is still under the mount root")
	}
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Error("the readers' results were kept")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Error("another core's results were removed")
	}
	if coreUploadGet(v.ID) != nil || len(coreUploadEntries(nil, nil, nil)) != 0 {
		t.Error("the upload is still listed")
	}
}

// Every upload endpoint needs a signed-in caller.
func TestCoreUploadNeedsAuth(t *testing.T) {
	app, _, _ := uploadTestEnv(t)
	for _, c := range []struct {
		method, path string
		h            func(http.ResponseWriter, *http.Request)
	}{
		{"POST", "/api/gdb/cores/upload?part=core", app.handleCoreUpload},
		{"GET", "/api/gdb/uploads", app.handleCoreUploads},
		{"GET", "/api/gdb/uploads/up-20261222T000000-abcdef", app.handleCoreUploadStatus},
		{"DELETE", "/api/gdb/uploads/up-20261222T000000-abcdef", app.handleCoreUploadDelete},
		{"POST", "/api/gdb/cores/upload~up-20261222T000000-abcdef~core.1/analyse", app.handleCoreAnalyse},
	} {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader("x"))
		req.SetPathValue("id", "up-20261222T000000-abcdef")
		req.SetPathValue("core", "upload~up-20261222T000000-abcdef~core.1")
		w := httptest.NewRecorder()
		c.h(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a session: %d", c.method, c.path, w.Code)
		}
	}
	if len(coreUploadAll()) != 0 {
		t.Error("an unauthenticated request left an upload")
	}
}

func TestCoreMaskLinesLikeTheCollector(t *testing.T) {
	in := "[mysqld]\npassword=abc\n  ;master_password : x y\nPASSWORD\nuser=root\nprimary_conninfo = 'host=a password=b'\nskip-grant-tables\nauthorization: enabled\n"
	out, n := coreMaskLines([]byte(in))
	want := "[mysqld]\npassword=****(masked, 3 chars)\n  ;master_password : ****(masked, 3 chars)\nPASSWORD\nuser=root\nprimary_conninfo = ****(masked, 19 chars)\nskip-grant-tables\nauthorization: ****(masked, 7 chars)\n"
	if string(out) != want || n != 4 {
		t.Errorf("got (%d)\n%s\nwant\n%s", n, out, want)
	}
	// the collector's awk gives the same (when bash and awk are here)
	if _, err := exec.LookPath("awk"); err == nil {
		script := mustRead(t, "core_readers/_kit/dbcanvas-core-collect.sh")
		i := strings.Index(script, "awk '{")
		j := strings.Index(script[i:], "}'\n")
		cmd := exec.Command("awk", script[i+5:i+j+1])
		cmd.Stdin = strings.NewReader(in)
		if got, err := cmd.Output(); err == nil && string(got) != want {
			t.Errorf("the collector masks differently:\n%s", got)
		}
	}
}

// MySQL re-test 4 (U-1): a library the server loads at run time (dlopen: MySQL's components) is
// mapped but not in ldd's list; the kit's collector packs it too, from the core's NT_FILE note.
func TestCoreCollectorPacksDlopenedLibraries(t *testing.T) {
	for _, tool := range []string{"gcc", "gcore", "readelf"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	if os.Geteuid() != 0 {
		t.Skip("the collector runs as root")
	}
	dir := t.TempDir()
	lib := filepath.Join(dir, "plugin", "component_test_dl.so")
	os.MkdirAll(filepath.Dir(lib), 0o755)
	os.WriteFile(filepath.Join(dir, "c.c"), []byte("int component_x(void){return 7;}\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "srv.c"), []byte("#include <dlfcn.h>\n#include <stdio.h>\n#include <unistd.h>\nint main(int c,char**v){if(!dlopen(v[1],RTLD_NOW))return 1;printf(\"ready\\n\");fflush(stdout);for(;;)pause();}\n"), 0o644)
	bin := filepath.Join(dir, "mysqld")
	for _, args := range [][]string{{"-shared", "-fPIC", "-o", lib, filepath.Join(dir, "c.c")}, {"-o", bin, filepath.Join(dir, "srv.c"), "-ldl"}} {
		if out, err := exec.Command("gcc", args...).CombinedOutput(); err != nil {
			t.Skipf("gcc: %s", out)
		}
	}
	cmd := exec.Command(bin, lib)
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	buf := make([]byte, 6)
	io.ReadFull(stdout, buf)
	prefix := filepath.Join(dir, "core.mysqld")
	if out, err := exec.Command("gcore", "-o", prefix, fmt.Sprint(cmd.Process.Pid)).CombinedOutput(); err != nil {
		t.Skipf("gcore: %s", lastLines(string(out), 200))
	}
	core := fmt.Sprintf("%s.%d", prefix, cmd.Process.Pid)
	cmd.Process.Kill()
	out := t.TempDir()
	script, _ := filepath.Abs("core_readers/_kit/dbcanvas-core-collect.sh")
	c := exec.Command("bash", script, "--core", core, "--binary", bin, "--out", out, "--engine", "mysql")
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	c.Env = append(os.Environ(), "PATH="+filepath.Dir(py)+":/usr/bin:/bin:/usr/sbin:/sbin")
	res, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("collector: %v\n%s", err, res)
	}
	bundles, _ := filepath.Glob(filepath.Join(out, "core-bundle-*.tar*"))
	if len(bundles) != 1 {
		t.Fatalf("bundles %v\n%s", bundles, res)
	}
	list, err := exec.Command("tar", "-tf", bundles[0]).CombinedOutput()
	if err != nil {
		t.Fatalf("tar: %v %s", err, list)
	}
	if !strings.Contains(string(list), "sysroot"+lib) {
		t.Errorf("the dlopen'ed library is not in the bundle's sysroot:\n%s\n%s", list, res)
	}
}

// MySQL re-test 4 (U-2): "Waiting for another upload to be unpacked" only while another upload
// holds the one unpacking slot.
func TestCoreUploadWaitsOnlyForAnother(t *testing.T) {
	app, _, _ := uploadTestEnv(t)
	coreUploadRun <- struct{}{} // another upload is being unpacked
	u := &coreUpload{ID: "up-wait-test", State: "queued", Step: "Starting to unpack"}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { app.coreUploadProcess(ctx, u); close(done) }()
	deadline := time.Now().Add(3 * time.Second)
	for u.view().Step != "Waiting for another upload to be unpacked" {
		if time.Now().After(deadline) {
			t.Fatalf("step %q while another upload unpacks", u.view().Step)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	<-coreUploadRun
	// The slot free: never "waiting".
	u2 := &coreUpload{ID: "up-wait-test-2", State: "queued", Step: "Starting to unpack"}
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	app.coreUploadProcess(ctx2, u2)
	if strings.Contains(u2.view().Step, "another upload") {
		t.Errorf("the only upload waited for another: %q", u2.view().Step)
	}
}
