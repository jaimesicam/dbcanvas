package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fitImages() []PXCImage {
	var out []PXCImage
	for _, a := range []string{"amd64", "arm64"} {
		for _, v := range []string{"8", "9", "10"} {
			out = append(out, PXCImage{OS: "oraclelinux", OSVersion: v, Arch: a})
		}
		out = append(out, PXCImage{OS: "ubuntu", OSVersion: "22.04", Arch: a}, PXCImage{OS: "ubuntu", OSVersion: "24.04", Arch: a},
			PXCImage{OS: "debian", OSVersion: "12", Arch: a})
	}
	return out
}

// Every os-release a core can come with is analysed on a system there is an image of, or refused
// with a reason: never on an image that does not exist.
func TestCoreFit(t *testing.T) {
	no, yes := false, true
	for _, c := range []struct {
		os, arch, host string
		runs           *bool
		ok, standIn    bool
		client, says   string
	}{
		{"ol 9.6", "arm64", "aarch64", nil, true, false, "Oracle Linux 9", ""},
		{"rhel 9.9", "arm64", "aarch64", nil, true, true, "Oracle Linux 9", "Red Hat Enterprise Linux 9.9"},
		{"rocky 8.10", "amd64", "x86_64", nil, true, true, "Oracle Linux 8", "same el8 packages"},
		{"almalinux 10.0", "amd64", "x86_64", nil, true, true, "Oracle Linux 10", "AlmaLinux 10.0"},
		{"centos 9", "amd64", "x86_64", nil, true, true, "Oracle Linux 9", "CentOS 9"},
		{"centos 7", "amd64", "x86_64", nil, false, false, "", "images of Oracle Linux 8, 9 and 10 only"},
		{"ubuntu 24.04", "arm64", "aarch64", nil, true, false, "Ubuntu 24.04", ""},
		{"ubuntu 20.04", "arm64", "aarch64", nil, false, false, "", "images of Ubuntu 22.04 and 24.04 only"},
		{"debian 12", "arm64", "aarch64", nil, true, false, "Debian 12", ""},
		{"sles 15.6", "amd64", "x86_64", nil, false, false, "", "SUSE Linux Enterprise Server 15.6"},
		{"", "amd64", "x86_64", nil, false, false, "", "not known"},
		{"ol 9.6", "amd64", "aarch64", &yes, true, false, "Oracle Linux 9", "emulated"},
		{"ol 9.6", "amd64", "aarch64", &no, false, false, "Oracle Linux 9", "cannot run amd64 containers"},
	} {
		id, ver, _ := strings.Cut(c.os, " ")
		b := coreCollected{Product: "ps", Version: "8.4.13-13.1", Arch: c.arch, ServerOS: c.os}
		b.OS, b.OSVersion = coreOSOf(id, ver)
		f := coreFitOf(b, fitImages(), c.host, c.runs)
		if f.OK != c.ok || f.StandIn != c.standIn || f.Client != c.client || !strings.Contains(f.Text, c.says) || (!f.OK && f.Text == "") || (f.OK && !f.StandIn && c.says == "" && f.Text != "") {
			t.Errorf("%s on %s: %+v", c.os, c.host, f)
		}
	}
	if f := coreFitOf(coreCollected{OS: "oraclelinux", OSVersion: "9"}, fitImages(), "x86_64", nil); f.OK || !strings.Contains(f.Text, "Say the product") {
		t.Errorf("no product: %+v", f)
	}
	// The page offers only what fits.
	for _, s := range coreSystems(fitImages()) {
		if len(s.Versions) == 0 {
			t.Errorf("%s offers no release", s.ID)
		}
		for _, v := range s.Versions {
			b := coreCollected{Product: "ps"}
			coreTellBuild(&b, map[string]string{"os": s.ID, "osVersion": v})
			if f := coreFitOf(b, fitImages(), "x86_64", nil); !f.OK {
				t.Errorf("offered %s %s, and it does not fit: %s", s.ID, v, f.Text)
			}
			if !coreUploadFields["os"].MatchString(s.ID) {
				t.Errorf("%s is offered and refused", s.ID)
			}
		}
	}
	if r := parseCoreForeign("@@ARCH 3e\n@@ARCH 28\n"); !r["amd64"] || r["arm64"] {
		t.Errorf("translators: %v", r)
	}
}

func TestCoreTellBuild(t *testing.T) {
	det := coreCollected{Engine: "mysql", Product: "ps", Version: "8.4.13-13.1", Major: "8.4", OS: "oraclelinux", OSVersion: "9", ServerOS: "rhel 9.9"}
	for _, c := range []struct {
		told                      map[string]string
		os, ver, server, maj, pro string
	}{
		{map[string]string{}, "oraclelinux", "9", "rhel 9.9", "8.4", "ps"},
		{map[string]string{"osVersion": "8"}, "oraclelinux", "8", "rhel 8", "8.4", "ps"},
		{map[string]string{"os": "rocky"}, "oraclelinux", "9", "rocky 9.9", "8.4", "ps"},
		{map[string]string{"os": "ubuntu"}, "ubuntu", "", "ubuntu", "8.4", "ps"},
		{map[string]string{"os": "ubuntu", "osVersion": "24.04", "product": "pxc", "version": "8.0.43-34-1"}, "ubuntu", "24.04", "ubuntu 24.04", "8.0", "pxc"},
	} {
		b := det
		coreTellBuild(&b, c.told)
		if b.OS != c.os || b.OSVersion != c.ver || b.ServerOS != c.server || b.Major != c.maj || b.Product != c.pro {
			t.Errorf("%v: %+v", c.told, b)
		}
	}
}

// Two cores of one file name, from two servers of one build, are read on one client under two names.
func TestCoreHelperTwoCoresOfOneName(t *testing.T) {
	helperState(t)
	t.Setenv(gdbMountRootEnv, "/srv/coredumps")
	a, b := helperCore(7, "core.mysqld.7", "8.4.13-13.1", "amd64"), helperCore(7, "core.mysqld.7", "8.4.13-13.1", "amd64")
	b.CoreDir, b.SourceLabel = "/srv/coredumps/dbcanvas/upload-db-1/cores", "upload"
	coreRecordCollected(&a)
	coreRecordCollected(&b)
	if a.ID == b.ID || a.clientName() != "core.mysqld.7" || b.clientName() != "core.mysqld.7-2" || len(coreHelpers.collected()) != 2 {
		t.Fatalf("ids %q and %q, %+v", a.ID, b.ID, coreHelpers.collected())
	}
	again := b
	again.Name, again.ID = "", ""
	coreRecordCollected(&again)
	if again.ID != b.ID || len(coreHelpers.collected()) != 2 {
		t.Errorf("recorded again: %q, want %q", again.ID, b.ID)
	}
	nid := coreHelperNodeID(coreHelperKeyOf(a))
	tgt := gdbTarget{StackID: 7, NodeID: nid, Hidden: true}
	if dir, file := coreFileOf(tgt, "core.mysqld.7-2"); dir != b.CoreDir || file != "core.mysqld.7" {
		t.Errorf("the second core lies in %s/%s", dir, file)
	}
	if e := coreListEntryOf(nil, tgt, gdbCore{Name: "core.mysqld.7-2"}); e.File != "core.mysqld.7" {
		t.Errorf("entry %+v", e)
	}
	// Linked on the client by an earlier version that kept one record for both names.
	coreHelpers.reset()
	os.Remove(coreHelperStatePath())
	coreHelpers.update(7, nid, true, func(h *coreHelper) {
		h.Key, h.Cores = coreHelperKeyOf(a), map[string]string{"core.mysqld.7": a.CoreDir + "/core.mysqld.7"}
	})
	coreRecordCollected(&b)
	if b.clientName() != "core.mysqld.7-2" {
		t.Errorf("the name of a linked core was given to another: %q", b.clientName())
	}
	if dir, _ := coreFileOf(tgt, "core.mysqld.7"); dir != a.CoreDir {
		t.Errorf("the linked core is said to lie in %s", dir)
	}
}

// Cores saved with the server's system ("rocky") are read on its stand-in.
func TestCoreSavedWithTheServersSystem(t *testing.T) {
	helperState(t)
	old := helperCore(7, "core.1", "8.4.13-13.1", "arm64")
	old.OS = "rocky"
	b, _ := json.Marshal(coreHelperFile{Cores: []coreCollected{old}, Helpers: []*coreHelper{
		{StackID: 7, NodeID: "coreclient-old", State: "failed", Key: coreHelperKey{Product: "ps", OS: "rocky", OSVersion: "9"}}}})
	os.MkdirAll(filepath.Dir(coreHelperStatePath()), 0o755)
	if err := os.WriteFile(coreHelperStatePath(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	coreHelpers.reset()
	cs := coreHelpers.collected()
	want := helperCore(7, "core.1", "8.4.13-13.1", "arm64")
	if len(cs) != 1 || cs[0].OS != "oraclelinux" || cs[0].ServerOS != "rocky 9" || !strings.Contains(cs[0].ID, coreHelperNodeID(coreHelperKeyOf(want))) {
		t.Errorf("%+v", cs)
	}
	if len(coreHelpers.all()) != 0 {
		t.Error("the client of an image there is none of is still listed")
	}
}

func testUploadDone(t *testing.T, app *App, id, dir string, b coreCollected) *coreUpload {
	t.Helper()
	os.MkdirAll(coreUploadDir(id), 0o755)
	u := &coreUpload{ID: id, State: "done", Core: b.Core, CoreID: "upload~" + id + "~" + b.Core, Store: filepath.Base(filepath.Dir(dir)),
		Build: &b, Check: &coreUploadCheck{Core: b.Core}, Received: map[string]int64{}}
	coreUploadsMu.Lock()
	coreUploads[coreUploadKey(id)] = u
	coreUploadsMu.Unlock()
	u.save()
	return u
}

// A build an analysis client cannot be made for is refused before anything starts, is corrected
// without uploading again, and the core is new again then.
func TestCoreUploadCorrectBuild(t *testing.T) {
	app, user, mount := uploadTestEnv(t)
	coreHelpers.reset()
	t.Cleanup(coreHelpers.reset)
	st, err := app.store.CreateStack("lab", "2h", nil, []byte(`{"nodes":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(mount, coreCollectSub, "upload-db7-x", "cores")
	b := helperCore(0, "core.mysqld.7", "8.4.13-13.1", "")
	b.CoreDir, b.OS, b.OSVersion, b.ServerOS = dir, "ubuntu", "20.04", "ubuntu 20.04"
	u := testUploadDone(t, app, "up-20261224T000000-abcdef", dir, b)
	call := func(h func(http.ResponseWriter, *http.Request), method, body string) (int, string) {
		req := httptest.NewRequest(method, "/", strings.NewReader(body))
		req.SetPathValue("id", u.ID)
		req.SetPathValue("core", u.CoreID)
		w := httptest.NewRecorder()
		h(w, withPrincipal(req, principal{User: user}))
		return w.Code, w.Body.String()
	}
	if code, out := call(app.handleCoreAnalyse, "POST", ""); code != http.StatusConflict || !strings.Contains(out, "The server ran Ubuntu 20.04") {
		t.Errorf("analyse without a fitting client: %d %s", code, out)
	}
	if len(coreHelpers.collected()) != 0 {
		t.Error("a refused core was recorded for a client")
	}
	for _, bad := range []string{`{"os":"plan9"}`, `{"arch":"arm64"}`, `{"version":"x;y"}`, `[]`} {
		if code, _ := call(app.handleCoreUploadBuild, "PATCH", bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, code)
		}
	}
	code, out := call(app.handleCoreUploadBuild, "PATCH", `{"os":"rhel","osVersion":"9","version":""}`)
	var v coreUpload
	json.Unmarshal([]byte(out), &v)
	if code != 200 || v.Build == nil || v.Build.OS != "oraclelinux" || v.Build.ServerOS != "rhel 9" || v.Fit == nil || !v.Fit.OK || !v.Fit.StandIn {
		t.Fatalf("correct: %d %s", code, out)
	}
	// It failed on its client: corrected again, the failed client and its state are gone.
	w := *v.Build
	w.StackID, w.SourceLabel = st.ID, "upload"
	coreRecordCollected(&w)
	nid := coreHelperNodeID(coreHelperKeyOf(w))
	coreHelpers.update(st.ID, nid, true, func(h *coreHelper) { h.State, h.Key = "failed", coreHelperKeyOf(w) })
	ph := newCorePrepState(coreClientPath(w.Core))
	corePrepStates.Store(coreHelperPendingID(st.ID, nid)+"\x00"+coreClientPath(w.Core), ph)
	if code, _ := call(app.handleCoreUploadBuild, "PATCH", `{}`); code != http.StatusConflict {
		t.Errorf("corrected while it is being prepared: %d", code)
	}
	ph.Status = "failed"
	code, out = call(app.handleCoreUploadBuild, "PATCH", `{}`)
	json.Unmarshal([]byte(out), &v)
	if code != 200 || v.Build.ServerOS != "ubuntu 20.04" {
		t.Errorf("nothing told is what was detected: %d %s", code, out)
	}
	if len(coreHelpers.collected()) != 0 || len(coreHelpers.all()) != 0 || corePrepSnapshot(coreHelperPendingID(st.ID, nid), coreClientPath(w.Core)) != nil {
		t.Error("the failed client or its state was kept")
	}
	if l := coreUploadEntries(nil, nil, nil); len(l) != 1 || l[0].State != "new" {
		t.Errorf("the list: %+v", l)
	}
}

// The list calls the analysis client's program another build only when it knows both build ids.
func TestCoreListOtherBuild(t *testing.T) {
	for _, c := range []struct {
		name, core, client string
		match, other       bool
	}{
		{"client still being set up", "aa", "", false, false},
		{"core without a build id", "", "aa", false, false},
		{"same build", "aa", "aa", true, false},
		{"another build", "aa", "bb", false, true},
	} {
		e := coreListEntryOf(nil, gdbTarget{StackID: 1, NodeID: "n", Product: "ps", BuildID: c.client},
			gdbCore{Name: "core.mysqld.7", BuildID: c.core, BuildIDMatch: c.match})
		if e.OtherBuild != c.other {
			t.Errorf("%s: another build %v, want %v", c.name, e.OtherBuild, c.other)
		}
	}
}
