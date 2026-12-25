//go:build windows

package main

import (
	"bufio"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// The data folder gets a protected access list for the owner and the system only, inherited by
// what is made in it.
func TestDataDirIsPrivate(t *testing.T) {
	t.Setenv("DBCANVAS_DATA", filepath.Join(t.TempDir(), "data"))
	dir, err := ensureDataDir()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	me, err := currentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	// SDDL writes a well-known account by its two letters, the built-in administrator as LA.
	owner, err := windows.SecurityDescriptorFromString("O:" + me.String())
	if err != nil {
		t.Fatal(err)
	}
	mine := strings.TrimPrefix(owner.String(), "O:")
	sddl := sd.String()
	if !strings.Contains(sddl, "D:P") {
		t.Errorf("the list inherits from the parent: %s", sddl)
	}
	if n := strings.Count(sddl, "(A;"); n != 2 || !strings.Contains(sddl, ";;;"+mine+")") || !strings.Contains(sddl, ";;;SY)") {
		t.Errorf("want the owner and the system only, got %s", sddl)
	}
	// ensureDataDir again keeps it as it is.
	if _, err := ensureDataDir(); err != nil {
		t.Fatal(err)
	}
}

// Free space is read for the volume the data folder is on.
func TestDiskSpace(t *testing.T) {
	total, free, ok := diskSpace(t.TempDir())
	if !ok || total <= 0 || free <= 0 || free > total {
		t.Errorf("diskSpace: %d %d %v", total, free, ok)
	}
}

// A drive letter is a local path in dbcanvas cp, written either way.
func TestNodePathDriveLetter(t *testing.T) {
	for _, s := range []string{`C:/Users/x/a.txt`, `C:\Users\x\a.txt`, `d:/tmp`} {
		if n, p, ok := nodePath(s); ok {
			t.Errorf("%s taken for node %q path %q", s, n, p)
		}
	}
	if n, p, ok := nodePath("db-01:/tmp/a.txt"); !ok || n != "db-01" || p != "/tmp/a.txt" {
		t.Errorf("a node path: %q %q %v", n, p, ok)
	}
}

// The Docker API dial reaches a named pipe, and its connection reads and writes at once, as a
// hijacked exec stream does.
func TestDialDockerPipe(t *testing.T) {
	name := `\\.\pipe\dbcanvas-test-` + filepath.Base(t.TempDir())
	l, err := winio.ListenPipe(name, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		io.Copy(c, c)
	}()
	c, err := dialDocker(context.Background(), "npipe://"+strings.ReplaceAll(name, `\`, "/"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r := bufio.NewReader(c)
	done := make(chan string)
	go func() {
		line, _ := r.ReadString('\n')
		done <- line
	}()
	if _, err := c.Write([]byte("ping\n")); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got != "ping\n" {
		t.Errorf("echo: %q", got)
	}
}

// On Windows there are no VM nodes, and doctor says so without asking for Lima.
func TestNoLimaOnWindows(t *testing.T) {
	if l, why := NewLima(t.TempDir()); l != nil || why != limaWindowsWhy {
		t.Errorf("NewLima: %v %q", l, why)
	}
}

// A list already private is recognised, in the forms Windows writes it; anything wider is not.
func TestPrivateDACL(t *testing.T) {
	const me = "S-1-5-21-1-2-3-1001"
	for sddl, want := range map[string]bool{
		"D:P(A;OICI;FA;;;S-1-5-21-1-2-3-1001)(A;OICI;FA;;;SY)":                 true,
		"D:PAI(A;CIOI;FA;;;SY)(A;CIOI;FA;;;S-1-5-21-1-2-3-1001)":               true,
		"D:AI(A;OICI;FA;;;S-1-5-21-1-2-3-1001)(A;OICI;FA;;;SY)":                false, // not protected
		"D:P(A;OICI;FA;;;S-1-5-21-1-2-3-1001)(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)": false, // administrators too
		"D:P(A;OICI;FA;;;S-1-5-21-1-2-3-1001)(A;OICI;FA;;;BU)":                 false, // users, not the system
		"D:P(A;OICIIO;FA;;;S-1-5-21-1-2-3-1001)(A;OICI;FA;;;SY)":               false, // not on the folder itself
	} {
		if got := privateDACL(sddl, me); got != want {
			t.Errorf("%s: %v, want %v", sddl, got, want)
		}
	}
}
