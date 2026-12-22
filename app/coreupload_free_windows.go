//go:build windows

package main

// coreFreeBytes is not asked on Windows: a full disk is reported when the write fails.
func coreFreeBytes(dir string) (int64, bool) { return 0, false }
