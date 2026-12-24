package main

import (
	"testing"
	"time"
)

// Two cores prepared at once on one client install one after the other; another client's do not wait.
func TestCoreInstallTurn(t *testing.T) {
	end := coreInstallTurn("client-a", func() { t.Error("the first waits") })
	coreInstallTurn("client-b", func() { t.Error("another client waits") })()
	waited, second := make(chan bool, 1), make(chan bool, 1)
	go func() {
		defer coreInstallTurn("client-a", func() { waited <- true })()
		second <- true
	}()
	<-waited
	select {
	case <-second:
		t.Fatal("two installs at once on one client")
	case <-time.After(20 * time.Millisecond):
	}
	end()
	<-second
}
