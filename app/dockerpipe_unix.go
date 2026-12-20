//go:build !windows

package main

import (
	"context"
	"fmt"
	"net"
)

// dialPipe: named pipes are a Windows endpoint; elsewhere Docker is a Unix socket.
func dialPipe(_ context.Context, path string) (net.Conn, error) {
	return nil, fmt.Errorf("%s is a Windows named pipe: on this system Docker is reached through a Unix socket", path)
}
