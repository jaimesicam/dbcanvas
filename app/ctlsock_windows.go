//go:build windows

package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// ctlsock_windows.go — the data folder, the engine lock and the control socket on Windows.
//
// File modes mean nothing here, so a folder is made private with an access list instead: a
// protected one (nothing inherited from the parent) that grants full control to the owner and
// to the system, and to nobody else. The control socket is an AF_UNIX socket (Windows 10 1803
// and later); connecting to one needs write access to its file, which the folder's list gives
// to the owner alone. The engine lock is LockFileEx on one byte far past the end of the lock
// file, so the process id written in it stays readable.

// ctlShortDir is the short folder for control sockets whose data folder's path is too long:
// dbcanvas in the user's own temporary folder.
var ctlShortDir = func() string { return filepath.Join(os.TempDir(), "dbcanvas") }

// currentUserSID is the account this process runs as.
func currentUserSID() (*windows.SID, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return tu.User.Sid, nil
}

// makeDirPrivate gives dir a protected access list: full control for the owner and the system,
// inherited by everything in it, and nothing else. A folder that has that list already is left
// alone: setting it again would push it down to every file in the folder.
func makeDirPrivate(dir string) error {
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	want := fmt.Sprintf("D:P(A;OICI;FA;;;%s)(A;OICI;FA;;;SY)", sid)
	if cur, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION); err == nil && privateDACL(cur.String(), sid.String()) {
		return nil
	}
	sd, err := windows.SecurityDescriptorFromString(want)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// privateDACL reports whether sddl, a folder's access list, is protected and allows exactly the
// account sid and the system, with full control inherited below. Windows may write an ACE's
// flags in another order (OICI or CIOI), so they are read two letters at a time.
func privateDACL(sddl, sid string) bool {
	rest, ok := strings.CutPrefix(sddl, "D:P")
	if !ok {
		return false
	}
	// Flags such as AI (inheritance computed) may follow P before the first ACE.
	if i := strings.Index(rest, "("); i >= 0 {
		rest = rest[i:]
	}
	aces := strings.Split(strings.Trim(rest, "()"), ")(")
	if len(aces) != 2 {
		return false
	}
	seen := map[string]bool{}
	for _, ace := range aces {
		f := strings.Split(ace, ";")
		if len(f) != 6 || f[0] != "A" || f[2] != "FA" || len(f[1])%2 != 0 {
			return false
		}
		flags := map[string]bool{}
		for i := 0; i < len(f[1]); i += 2 {
			flags[f[1][i:i+2]] = true
		}
		// Object and container inherit, nothing else (IO would leave the folder itself out).
		if len(flags) != 2 || !flags["OI"] || !flags["CI"] {
			return false
		}
		seen[f[5]] = true
	}
	return seen[sid] && seen["SY"]
}

// shortDirOwnerProblem says why the short socket folder d is not this user's, or "".
func shortDirOwnerProblem(d string, _ os.FileInfo) string {
	me, err := currentUserSID()
	if err != nil {
		return fmt.Sprintf("%s: who am I: %v", d, err)
	}
	sd, err := windows.GetNamedSecurityInfo(d, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Sprintf("%s: %v", d, err)
	}
	if owner, _, err := sd.Owner(); err != nil || owner == nil || !owner.Equals(me) {
		return fmt.Sprintf("%s belongs to another user: remove it, or set DBCANVAS_DATA to a shorter folder", d)
	}
	return ""
}

// lockRange is the byte the engine lock covers: past any content, so readers are never blocked.
var lockRange = windows.Overlapped{OffsetHigh: 1}

// lockFileNoWait takes an exclusive lock on f without waiting: errEngineRunning when another
// handle holds it, in this process or another.
func lockFileNoWait(f *os.File) error {
	ol := lockRange
	err := windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return errEngineRunning
	}
	return err
}

func unlockFile(f *os.File) {
	ol := lockRange
	windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
}

// listenUnixPrivate listens on a Unix socket at path. Its folder's access list (makeDirPrivate)
// is what keeps others from connecting.
func listenUnixPrivate(path string) (net.Listener, error) {
	return net.Listen("unix", path)
}
