//go:build !windows

package main

import (
	"os"
	"syscall"
)

// openUmask lets files keep the mode they are created with, so that a test sees the one the code
// asked for. It returns the way back.
func openUmask() func() {
	old := syscall.Umask(0)
	return func() { syscall.Umask(old) }
}

// pauseProcess and resumeProcess make a process hang and carry on.
func pauseProcess(p *os.Process)  { p.Signal(syscall.SIGSTOP) }
func resumeProcess(p *os.Process) { p.Signal(syscall.SIGCONT) }
