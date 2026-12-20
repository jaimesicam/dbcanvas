//go:build !windows

package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
)

// ctlsock_unix.go — the data folder, the engine lock and the control socket on Linux and macOS:
// file modes, flock and a umask around the socket. ctlsock_windows.go is the Windows half.

// ctlShortDir is the short folder for control sockets whose data folder's path is too long:
// /tmp/dbcanvas-<uid>, the user's alone.
var ctlShortDir = func() string { return fmt.Sprintf("/tmp/dbcanvas-%d", os.Getuid()) }

// makeDirPrivate closes dir to everybody but its owner (mode 0700).
func makeDirPrivate(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return os.Chmod(dir, 0o700)
	}
	return nil
}

// shortDirOwnerProblem says why the short socket folder d is not this user's alone, or "".
func shortDirOwnerProblem(d string, fi os.FileInfo) string {
	st, ok := fi.Sys().(*syscall.Stat_t)
	switch {
	case !ok || int(st.Uid) != os.Getuid():
		return fmt.Sprintf("%s belongs to another user: remove it, or set DBCANVAS_DATA to a shorter folder", d)
	case fi.Mode().Perm() != 0o700:
		return fmt.Sprintf("%s is open to other users (mode %o): make it 0700, or remove it", d, fi.Mode().Perm())
	}
	return ""
}

// lockFileNoWait takes an exclusive lock on f without waiting: errEngineRunning when another
// process holds it.
func lockFileNoWait(f *os.File) error {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return errEngineRunning
	}
	return err
}

func unlockFile(f *os.File) { syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }

// listenUnixPrivate listens on a Unix socket at path that only its owner can connect to.
func listenUnixPrivate(path string) (net.Listener, error) {
	old := syscall.Umask(0o077)
	l, err := net.Listen("unix", path)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	os.Chmod(path, 0o600)
	return l, nil
}
