//go:build !windows

package main

import "syscall"

// coreFreeBytes is the space free for an unprivileged writer on the file system of dir.
func coreFreeBytes(dir string) (int64, bool) {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}
