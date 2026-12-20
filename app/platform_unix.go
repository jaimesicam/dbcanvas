//go:build !windows

package main

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

// platform_unix.go — the few calls that differ between Linux/macOS and Windows: disk space,
// device numbers, starting the detached service and restarting it in place.
// platform_windows.go is the Windows half.

// diskSpace is the size of the filesystem holding path and the bytes free on it for this user.
func diskSpace(path string) (total, free int64, ok bool) {
	var fs syscall.Statfs_t
	if syscall.Statfs(path, &fs) != nil {
		return 0, 0, false
	}
	return int64(fs.Blocks) * int64(fs.Bsize), int64(fs.Bavail) * int64(fs.Bsize), true
}

// fileDevice is the device number of the filesystem holding path.
func fileDevice(path string) (uint64, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Dev), nil
}

// blockDeviceNumber is the device number of the device node at path, and whether it is a block
// device. For a device node, Rdev (not Dev) carries its own major:minor.
func blockDeviceNumber(path string) (rdev uint64, isBlock bool, err error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return 0, false, err
	}
	return uint64(st.Rdev), st.Mode&syscall.S_IFMT == syscall.S_IFBLK, nil
}

// detachedProcAttr runs a child in its own session: no terminal to lose, and Ctrl-C in the
// starting one does not reach it.
func detachedProcAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

// reexecService replaces this process with the service from path, keeping its pid and log.
func reexecService(path string) error {
	return syscall.Exec(path, []string{path, serviceArg}, os.Environ())
}

// browserCommand opens url in the default browser.
func browserCommand(url string) *exec.Cmd {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", url)
	}
	return exec.Command("xdg-open", url)
}
