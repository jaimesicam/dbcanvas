package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// `aioctl connect` signs in to MongoDB with the password in the instance's env file, whatever
// characters it has, and opens a signed-out shell where an older version wrote none.
func TestAIOCtlConnectSignsInToMongoDB(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("aioctl runs in the node")
	}
	const pw = `made-up $HOME 'quoted' "pw"`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mongosh"), []byte("#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	i := strings.Index(aioCtlScript, "cmd_connect() {")
	j := strings.Index(aioCtlScript, "\ncmd_help() {")
	if i < 0 || j < i {
		t.Fatal("cmd_connect is not where it was")
	}
	fn := strings.ReplaceAll(aioCtlScript[i:j], "/etc/dbcanvas/aio/", dir+"/")
	run := func(env string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "m1.env"), []byte(env), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-c", "exists() { :; }\nfield() { [ $2 = 11 ] && echo mongosh || echo 17000; }\n"+fn+"\ncmd_connect m1 --quiet")
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	l := aioLayout("m1", "psmdb", aioPortsFor("psmdb", 0, 0))
	m := aioInstanceRuntime{Inst: "m1", Kind: "psmdb", Ports: l.Ports}
	got := run(aioMongoEnvFile(l, m, aioSecrets{MongoAdminUser: "admin", MongoAdminPassword: pw}))
	want := strings.Join([]string{"--host", "127.0.0.1", "--port", "17000", "-u", "admin", "-p", pw, "--authenticationDatabase", "admin", "--quiet"}, "\n")
	if got != want {
		t.Errorf("mongosh is started with\n%s\nwant\n%s", got, want)
	}
	if got := run("AIO_INST=m1\nAIO_PORT=17000\n"); got != "--host\n127.0.0.1\n--port\n17000\n--quiet" {
		t.Errorf("without a password mongosh is started with\n%s", got)
	}
}
