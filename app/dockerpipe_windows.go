//go:build windows

package main

import (
	"context"
	"net"

	"github.com/Microsoft/go-winio"
)

// dialPipe connects to the named pipe at path (\\.\pipe\docker_engine), the way Docker Desktop
// and Rancher Desktop serve the Docker API on Windows. go-winio's connection is overlapped, so a
// hijacked exec stream can read and write at once.
func dialPipe(ctx context.Context, path string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, path)
}
