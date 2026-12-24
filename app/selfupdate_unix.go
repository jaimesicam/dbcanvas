//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// selfupdate_unix.go — the two questions `dbcanvas selfupdate` asks the system on Linux and macOS:
// whether a file is a terminal, and which services run from a binary. selfupdate_windows.go is the
// Windows half.

// isTerminal reports whether f is a terminal. A character device is not enough: /dev/null is one.
func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
	return err == nil
}

// otherServices are the pids of the dbcanvas services running from exe, except pid skip. The
// system may hide other users' processes; what it hides is not listed.
func otherServices(exe string, skip int) []int {
	out, err := exec.Command("ps", "-axww", "-o", "pid=,args=").Output()
	if err != nil {
		return nil
	}
	var pids []int
	for _, l := range strings.Split(string(out), "\n") {
		id, args, _ := strings.Cut(strings.TrimSpace(l), " ")
		path, ok := strings.CutSuffix(strings.TrimSpace(args), " "+serviceArg)
		pid, err := strconv.Atoi(id)
		if !ok || err != nil || pid == skip {
			continue
		}
		if real, err := filepath.EvalSymlinks(path); err == nil && real == exe {
			pids = append(pids, pid)
		}
	}
	return pids
}
