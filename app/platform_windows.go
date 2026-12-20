//go:build windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// platform_windows.go — the Windows half of platform_unix.go: disk space, device numbers,
// starting the detached service and restarting it.

// diskSpace is the size of the volume holding path and the bytes free on it for this user.
func diskSpace(path string) (total, free int64, ok bool) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, false
	}
	var avail, tot, totFree uint64
	if windows.GetDiskFreeSpaceEx(p, &avail, &tot, &totFree) != nil {
		return 0, 0, false
	}
	return int64(tot), int64(avail), true
}

// errNoLocalDevices: Docker's disks are in its Linux VM, never on this machine, so a device is
// always looked up on the Docker host instead.
var errNoLocalDevices = errors.New("Docker's disks are in its VM, not on this machine")

func fileDevice(string) (uint64, error) { return 0, errNoLocalDevices }

func blockDeviceNumber(string) (uint64, bool, error) { return 0, false, errNoLocalDevices }

// detachedProcAttr runs a child without a console and in its own process group, so closing the
// starting window or Ctrl-C in it does not reach it.
func detachedProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
		HideWindow:    true,
	}
}

// reexecService starts the service from path in a new process, writing to the same log, for
// this one to exit: Windows has no exec that keeps the process.
func reexecService(path string) error {
	cmd := exec.Command(path, serviceArg)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.SysProcAttr = detachedProcAttr()
	return cmd.Start()
}

// browserCommand opens url in the default browser.
func browserCommand(url string) *exec.Cmd {
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
}
