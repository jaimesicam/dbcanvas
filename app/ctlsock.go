package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ctlsock.go — where dbcanvas keeps its data, the lock that lets one engine run at a time,
// and the control socket the command line uses to talk to a running dbcanvas.
//
// The data folder holds the database, its encryption key and the socket (or, when the folder's
// path is too long for one, the socket is in /tmp/dbcanvas-<uid>, see ctlSocketPath). Both are
// the owner's alone (0700), and so is the socket, which is the whole of its
// authentication: a request that arrives on it acts as the owner, the account every
// stack belongs to. Nothing else listens beyond 127.0.0.1.

// dataDir is dbcanvas's data folder: DBCANVAS_DATA, else ~/.dbcanvas. It holds the
// configuration (config.yaml), the database and its key, the engine lock, the control
// socket, and an updated version catalogue when there is one.
func dataDir() (string, error) {
	if d := strings.TrimSpace(os.Getenv("DBCANVAS_DATA")); d != "" {
		return filepath.Abs(d)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no home folder to keep data in (set DBCANVAS_DATA): %v", err)
	}
	return filepath.Join(home, ".dbcanvas"), nil
}

// ensureDataDir creates the data folder, owner-only, and refuses one others can enter.
func ensureDataDir() (string, error) {
	dir, err := dataDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", fmt.Errorf("%s is open to other users and could not be made private: %v", dir, err)
		}
	}
	return dir, nil
}

// ctlSocketMax is the longest control socket path used: a Unix socket's path is limited to 104
// bytes on macOS and 108 on Linux.
const ctlSocketMax = 100

// ctlSocketPath is the control socket of the data folder dir: dbcanvas.sock in it, or, when that
// path would be too long for a Unix socket, a socket named after the folder in a short folder of
// this user's own (ctlShortDir). The service and the command line work it out the same way, so
// nothing has to say where it went, and two data folders never share a socket.
func ctlSocketPath(dir string) string {
	if p := filepath.Join(dir, "dbcanvas.sock"); len(p) <= ctlSocketMax {
		return p
	}
	sum := sha256.Sum256([]byte(dir))
	return filepath.Join(ctlShortDir(), hex.EncodeToString(sum[:8])+".sock")
}

// ctlShortDir is the short folder for control sockets whose data folder's path is too long:
// /tmp/dbcanvas-<uid>, the user's alone.
var ctlShortDir = func() string { return fmt.Sprintf("/tmp/dbcanvas-%d", os.Getuid()) }

// ctlSocketDirProblem says why the folder holding the socket at path cannot be trusted, or "".
// The data folder is checked by ensureDataDir; the short folder is shared ground (/tmp), so it
// must be a real folder, this user's, and closed to everybody else. Otherwise somebody else
// could have made it first and put a socket there that the command line would talk to.
func ctlSocketDirProblem(path string) string {
	d := filepath.Dir(path)
	if d != ctlShortDir() {
		return ""
	}
	fi, err := os.Lstat(d)
	if err != nil {
		return fmt.Sprintf("%s: %v", d, err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	switch {
	case !fi.IsDir():
		return fmt.Sprintf("%s is not a folder (a link or a file is refused): remove it", d)
	case !ok || int(st.Uid) != os.Getuid():
		return fmt.Sprintf("%s belongs to another user: remove it, or set DBCANVAS_DATA to a shorter folder", d)
	case fi.Mode().Perm() != 0o700:
		return fmt.Sprintf("%s is open to other users (mode %o): make it 0700, or remove it", d, fi.Mode().Perm())
	}
	return ""
}

// ensureCtlSocketDir makes the short folder when the socket goes there, and checks it.
func ensureCtlSocketDir(path string) error {
	if d := filepath.Dir(path); d == ctlShortDir() {
		if err := os.Mkdir(d, 0o700); err != nil && !os.IsExist(err) {
			return err
		}
	}
	if why := ctlSocketDirProblem(path); why != "" {
		return errors.New(why)
	}
	return nil
}

// keepCtlSocketFresh touches a control socket kept in the short folder, and the folder, every
// hour, so a cleaner of /tmp (systemd-tmpfiles, macOS's periodic clean-up) never takes them from
// a running service. It ends with ctx.
func keepCtlSocketFresh(ctx context.Context, path string) {
	if filepath.Dir(path) != ctlShortDir() {
		return
	}
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			now := time.Now()
			os.Chtimes(filepath.Dir(path), now, now)
			os.Chtimes(path, now, now)
		}
	}
}

// engineLock is held by the one process running the engine: `dbcanvas serve`, or a
// command that found none running.
type engineLock struct{ f *os.File }

// errEngineRunning is another process holding the engine lock.
var errEngineRunning = errors.New("another dbcanvas is running")

// lockEngine takes the engine lock without waiting.
func lockEngine(dir string) (*engineLock, error) {
	f, err := os.OpenFile(filepath.Join(dir, "engine.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errEngineRunning
		}
		return nil, err
	}
	f.Truncate(0)
	f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	return &engineLock{f: f}, nil
}

// stillOurs reports whether the lock file in the data folder is still the one this process
// locked. It is not when the folder was deleted, or deleted and made again, under a running
// service: that service is then an orphan holding a database nobody can reach.
func (l *engineLock) stillOurs() bool {
	if l == nil || l.f == nil {
		return false
	}
	onDisk, err := os.Stat(l.f.Name())
	if err != nil {
		return false
	}
	held, err := l.f.Stat()
	return err == nil && os.SameFile(onDisk, held)
}

func (l *engineLock) release() {
	if l != nil && l.f != nil {
		syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
		l.f.Close()
	}
}

// listenCtlSocket listens on the control socket, owner-only. The caller holds the
// engine lock, so a socket file already there is a previous run's.
func listenCtlSocket(dir string) (net.Listener, error) {
	path := ctlSocketPath(dir)
	if err := ensureCtlSocketDir(path); err != nil {
		return nil, err
	}
	os.Remove(path)
	old := syscall.Umask(0o077)
	l, err := net.Listen("unix", path)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	os.Chmod(path, 0o600)
	return l, nil
}

// ctlConnKey marks a request that arrived on the control socket.
type ctlConnKey struct{}

// ctlSocketHandler serves the control socket: every request acts as the owner.
func (a *App) ctlSocketHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		owner, err := a.ensureOwner()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "no owner account: "+err.Error())
			return
		}
		r = withPrincipal(r, principal{User: owner, Socket: true})
		next.ServeHTTP(w, r)
	})
}

var ownerNameRe = regexp.MustCompile(`[^a-z0-9._-]+`)

// ensureOwner returns the account, created on first use and named after the OS login.
func (a *App) ensureOwner() (User, error) {
	if u, err := a.store.Owner(); err == nil || !errors.Is(err, sql.ErrNoRows) {
		return u, err
	}
	name := "owner"
	if cu, err := user.Current(); err == nil {
		if n := strings.Trim(ownerNameRe.ReplaceAllString(strings.ToLower(cu.Username), "-"), "-."); n != "" {
			name = n
		}
	}
	u, err := a.store.CreateUser(name)
	if err != nil {
		return u, err
	}
	// A new owner has nothing to catch up on: the release notes start from this version.
	a.stampWhatsNewSeen(u.ID)
	return u, nil
}

// ctlClient is an HTTP client that reaches dbcanvas over the control socket.
func ctlClient(dir string) *http.Client {
	path := ctlSocketPath(dir)
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if why := ctlSocketDirProblem(path); why != "" {
				return nil, errors.New("control socket: " + why)
			}
			return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", path)
		},
	}}
}

// ctlReachable reports whether a dbcanvas answers on the control socket.
func ctlReachable(dir string) bool {
	path := ctlSocketPath(dir)
	if ctlSocketDirProblem(path) != "" {
		return false
	}
	c, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}
