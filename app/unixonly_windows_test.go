package main

import "os"

// openUmask does nothing here: Windows has no umask.
func openUmask() func() { return func() {} }

// Windows has no signal that pauses a process, so a test that needs one fails there; the only such
// test needs Delve and is skipped without it.
func pauseProcess(*os.Process)  {}
func resumeProcess(*os.Process) {}
