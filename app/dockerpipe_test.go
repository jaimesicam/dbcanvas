package main

import "testing"

// A named pipe is recognised in each form Docker writes it, and a Unix socket's path is not one.
func TestDockerPipePath(t *testing.T) {
	for in, want := range map[string]string{
		"npipe:////./pipe/docker_engine":            `\\.\pipe\docker_engine`,
		"//./pipe/docker_engine":                    `\\.\pipe\docker_engine`,
		`\\.\pipe\docker_engine`:                    `\\.\pipe\docker_engine`,
		"npipe:////./pipe/dockerDesktopLinuxEngine": `\\.\pipe\dockerDesktopLinuxEngine`,
	} {
		if got, ok := dockerPipePath(in); !ok || got != want {
			t.Errorf("%s: %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"/var/run/docker.sock", "/Users/x/.rd/docker.sock", "npipe:////./pipe/", ""} {
		if got, ok := dockerPipePath(in); ok {
			t.Errorf("%s taken for a pipe: %q", in, got)
		}
	}
}

// k3d is handed the endpoint as DOCKER_HOST in the form the Docker client parses.
func TestDockerHostURL(t *testing.T) {
	if got := dockerHostURL("/var/run/docker.sock"); got != "unix:///var/run/docker.sock" {
		t.Errorf("socket: %s", got)
	}
	if got := dockerHostURL("npipe:////./pipe/docker_engine"); got != "npipe:////./pipe/docker_engine" {
		t.Errorf("pipe: %s", got)
	}
	if got := dockerHostURL(`\\.\pipe\docker_engine`); got != "npipe:////./pipe/docker_engine" {
		t.Errorf("pipe in Windows form: %s", got)
	}
}
