package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
)

// selfupdate.go — `dbcanvas selfupdate`: replace this binary with the latest release's.
//
// Everything that can fail without touching anything comes first: finding the release, taking the
// update lock, downloading beside the binary, checking the SHA-256 (and the Sigstore signature
// when cosign is there) and running the new file once. Only then is the service stopped, its
// database copied, the binary swapped and the service started again; from the stop on, Ctrl-C is
// held back, and anything that fails puts the previous binary and database back.
//
// The swap keeps a working binary at the path at every moment on Linux and macOS: the previous one
// gets a second name (a hard link, or a copy), then the new one is renamed over the path. Windows
// cannot replace a file that runs, only rename it, so there the path is empty between two renames.

// selfUpdateIssuer and selfUpdateIdentity are who must have signed a release: GitHub's token
// issuer, and this repository's release workflow run from the tag of that very version.
const selfUpdateIssuer = "https://token.actions.githubusercontent.com"

func selfUpdateIdentity(version string) string {
	return "https://github.com/jaimesicam/dbcanvas/.github/workflows/release.yml@refs/tags/v" + version
}

const (
	selfUpdateChecksums = "dbcanvas-checksums.txt"
	selfUpdateBundle    = selfUpdateChecksums + ".sigstore.json"
	// selfUpdateMaxBinary stops a download that cannot be a dbcanvas, which is some 80 MiB.
	selfUpdateMaxBinary = 512 << 20
	// selfUpdateTimeout is for the whole download; selfUpdateStall for one that stops arriving.
	selfUpdateTimeout = 30 * time.Minute
	selfUpdateStall   = 60 * time.Second
	// selfUpdateBackup starts the name of the database's copy; the new version follows.
	selfUpdateBackup = "dbcanvas.db.before-"
)

// Vars for the tests: which file to replace, and a call before each step that changes something.
var (
	selfUpdateExe  = os.Executable
	selfUpdateStep = func(string) {}
)

// releaseVersionRe is a version as releases are numbered. The number becomes part of file names
// and of the signer's identity, so nothing else is taken from a release's tag.
var releaseVersionRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+){1,3}$`)

// errSelfUpdateInterrupted is Ctrl-C before anything was changed.
var errSelfUpdateInterrupted = errors.New("interrupted")

// selfUpdateNote is one release note, by its title.
type selfUpdateNote struct {
	Version string `json:"version"`
	Title   string `json:"title"`
}

// selfUpdateResult is what `selfupdate --json` prints.
type selfUpdateResult struct {
	Current    string           `json:"current"`
	Latest     string           `json:"latest,omitempty"`
	Available  bool             `json:"available"`
	Path       string           `json:"path"`
	LocalBuild string           `json:"localBuild,omitempty"` // why this binary is not one to replace
	ReleaseURL string           `json:"releaseUrl,omitempty"`
	Notes      []selfUpdateNote `json:"notes"`
	NotesError string           `json:"notesError,omitempty"`
	Updated    bool             `json:"updated"`
	RolledBack bool             `json:"rolledBack,omitempty"`
	Signature  string           `json:"signature,omitempty"` // verified, or not checked
	Previous   string           `json:"previousBinary,omitempty"`
	Backup     string           `json:"databaseBackup,omitempty"`
	Restarted  bool             `json:"serviceRestarted"`
	Others     []int            `json:"otherServices,omitempty"` // pids of other instances' services on this file
	Error      string           `json:"error,omitempty"`
}

// selfUpdater is one run of the command.
type selfUpdater struct {
	exe string // the file to replace, links resolved
	dir string // the data folder
	out io.Writer
	tty bool // out is a terminal: show progress
	res selfUpdateResult
}

func cliSelfUpdate(args []string) error {
	fs := cmdFlags("selfupdate")
	if err := fs.Parse(args); err != nil {
		return flagErr(err)
	}
	if fs.NArg() > 0 {
		return usageErr("selfupdate")
	}
	check, yes, asJSON := flagBool(fs, "check"), flagBool(fs, "yes"), flagBool(fs, "json")
	switch {
	case check && yes:
		return errUsage{"selfupdate takes --check or --yes, not both"}
	case asJSON && !check && !yes:
		return errUsage{"selfupdate --json does not ask: add --yes to update, or --check to only look"}
	}
	exe, err := selfUpdateExe()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return fmt.Errorf("where this dbcanvas is: %v", err)
	}
	dir, err := ensureDataDir()
	if err != nil {
		return err
	}
	u := &selfUpdater{exe: exe, dir: dir, out: os.Stdout, tty: isTerminal(os.Stdout) && !asJSON}
	u.res = selfUpdateResult{Current: appVersion, Path: exe, Notes: []selfUpdateNote{}}
	if asJSON {
		u.out = io.Discard
	}
	// Until the service is stopped these end the run cleanly; afterwards they are only noted. A
	// closed terminal or pipe must not kill it halfway either.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	pipe := make(chan os.Signal, 1)
	signal.Notify(pipe, syscall.SIGPIPE)
	defer signal.Stop(pipe)

	err = u.run(ctx, check, yes)
	if errors.Is(err, errSelfUpdateInterrupted) {
		fmt.Fprintln(os.Stderr, "\ndbcanvas: interrupted; nothing was changed")
		u.res.Error = err.Error()
		err = errExit{130}
	}
	if asJSON {
		var exit errExit
		if err != nil && !errors.As(err, &exit) {
			u.res.Error = err.Error()
		}
		printJSON(u.res)
	}
	return err
}

func (u *selfUpdater) say(format string, a ...any) { fmt.Fprintf(u.out, format+"\n", a...) }

func (u *selfUpdater) run(ctx context.Context, check, yes bool) error {
	u.res.LocalBuild = localBuild(u.exe, appVersion)
	if u.res.LocalBuild != "" && !check {
		return fmt.Errorf("%s is not replaced: %s. Update the checkout it was built from instead: git pull, then make dbcanvas", u.exe, u.res.LocalBuild)
	}
	if base, ok := previousOf(u.exe); ok && !check {
		return fmt.Errorf("this is the previous dbcanvas that an update kept. To go back to it, rename it to %s; to update, run that one", base)
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	upd, rel, err := checkLatestRelease(cctx, appVersion)
	if ctx.Err() != nil {
		return errSelfUpdateInterrupted
	}
	if err != nil {
		return fmt.Errorf("could not ask GitHub for the latest release: %v", err)
	}
	if !releaseVersionRe.MatchString(upd.Latest) {
		return fmt.Errorf("the latest release is tagged %q, which is not a version number", rel.Tag)
	}
	u.res.Latest, u.res.Available, u.res.ReleaseURL, u.res.NotesError = upd.Latest, upd.Available, upd.ReleaseURL, upd.NotesError
	for _, n := range upd.Notes {
		u.res.Notes = append(u.res.Notes, selfUpdateNote{n.Version, n.Title})
	}
	if !upd.Available {
		switch {
		case upd.Dev:
			u.say("This is a development build, with no version to compare; the latest release is %s.", upd.Latest)
		case compareVersions(appVersion, upd.Latest) > 0:
			u.say("dbcanvas %s is newer than the latest release, %s: nothing to update.", appVersion, upd.Latest)
		default:
			u.say("dbcanvas %s is the latest release.", appVersion)
		}
		return nil
	}
	u.say("dbcanvas %s → %s\n", appVersion, upd.Latest)
	u.sayNotes()
	if check {
		if u.res.LocalBuild != "" {
			u.say("%s is not replaced by selfupdate: %s. Update its checkout: git pull, then make dbcanvas.", u.exe, u.res.LocalBuild)
		} else {
			u.say("`dbcanvas selfupdate` installs it at %s.", u.exe)
		}
		return errExit{3}
	}
	if !yes && !(isTerminal(os.Stdin) && isTerminal(os.Stderr)) {
		return errUsage{"selfupdate asks before it changes anything, and there is no terminal to ask on: pass --yes to update without being asked"}
	}

	lock, err := u.lockBinary()
	if err != nil {
		return err
	}
	defer lock.release()
	u.sweep()
	// The file may have been replaced since this process started from it.
	if v, err := binaryVersion(ctx, u.exe); err == nil && v != appVersion {
		return fmt.Errorf("%s is %s now, and this command started as %s: run it again", u.exe, v, appVersion)
	}
	st, running, err := u.service()
	if err != nil {
		return err
	}
	if running && st.Keep.Deploying > 0 {
		return refuseDeploying(deployingNow(st.Keep))
	}
	u.res.Others = otherServices(u.exe, st.PID)
	if !yes {
		u.explain(st, running)
		ok, err := askYes(ctx, "Update now?")
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("nothing was changed")
		}
	}
	file, err := u.fetch(ctx, rel)
	if file != "" {
		defer os.Remove(file)
	}
	if ctx.Err() != nil {
		return errSelfUpdateInterrupted
	}
	if err != nil {
		return fmt.Errorf("%w. Nothing was changed", err)
	}
	return u.apply(ctx, file)
}

// sayNotes prints the titles of what is new.
func (u *selfUpdater) sayNotes() {
	const most = 20
	for i, n := range u.res.Notes {
		if i == most {
			u.say("  … and %d more", len(u.res.Notes)-most)
			break
		}
		u.say("  %-8s %s", n.Version, n.Title)
	}
	if u.res.NotesError != "" {
		u.say("  The release notes could not be read: %s", u.res.NotesError)
	}
	if u.res.ReleaseURL != "" {
		u.say("  %s", u.res.ReleaseURL)
	}
	u.say("")
}

// explain says what an update will do here, before the question.
func (u *selfUpdater) explain(st selfUpdateService, running bool) {
	u.say("It replaces %s, and keeps this one as %s.", u.exe, filepath.Base(previousPath(u.exe)))
	if running {
		u.say("The service is stopped, its database copied, and the service started again. Nodes keep running.")
		if st.Keep.VMs > 0 {
			u.say("The link of the %d VM node(s) to their stack network is down in between.", st.Keep.VMs)
		}
		if st.Keep.Connections > 0 {
			u.say("%d open connection(s) end: browser tabs, guests, waiting commands.", st.Keep.Connections)
		}
	}
	if len(u.res.Others) > 0 {
		u.say("%s", othersNote(u.res.Others))
	}
}

// othersNote says what becomes of the services other instances run from the same file.
func othersNote(pids []int) string {
	return fmt.Sprintf("%d other dbcanvas %s from the same file (pid %s), with a data folder of %s own: %s not stopped, and %s to the new version once no deploy runs and nothing is connected.",
		len(pids), plural(len(pids), "service runs", "services run"), strings.Trim(fmt.Sprint(pids), "[]"),
		plural(len(pids), "its", "their"), plural(len(pids), "it is", "they are"), plural(len(pids), "it switches", "they switch"))
}

func refuseDeploying(what string) error {
	return fmt.Errorf("%s: an update would interrupt it. Nothing was changed; try again when it has finished (dbcanvas ls)", what)
}

// localBuild says why exe is a build of somebody's own rather than a downloaded release, or "":
// it has no version number, or it lies in a DBCanvas source tree (dist/dbcanvas, also when a link
// on the PATH leads there), where the next build would overwrite an update anyway.
func localBuild(exe, version string) string {
	if version == devVersion {
		return "it is a development build, with no version number"
	}
	for d := filepath.Dir(exe); ; d = filepath.Dir(d) {
		if b, err := os.ReadFile(filepath.Join(d, "app", "go.mod")); err == nil && bytes.HasPrefix(bytes.TrimSpace(b), []byte("module dbcanvas")) {
			return "it was built in the source tree " + d
		}
		if d == filepath.Dir(d) {
			return ""
		}
	}
}

// splitExe is the folder, the name and, on Windows, the .exe of a binary's path.
func splitExe(exe string) (dir, name, ext string) {
	dir, name = filepath.Split(exe)
	if e := filepath.Ext(name); strings.EqualFold(e, ".exe") {
		name, ext = strings.TrimSuffix(name, e), e
	}
	return dir, name, ext
}

// previousPath is where the replaced binary is kept: dbcanvas.previous, dbcanvas.previous.exe.
func previousPath(exe string) string {
	dir, name, ext := splitExe(exe)
	return filepath.Join(dir, name+".previous"+ext)
}

// previousOf is the path exe was kept from, when it is such a kept binary.
func previousOf(exe string) (string, bool) {
	dir, name, ext := splitExe(exe)
	if base, ok := strings.CutSuffix(name, ".previous"); ok && base != "" {
		return filepath.Join(dir, base+ext), true
	}
	return "", false
}

// workPath is a hidden file beside the binary: the same folder, so that a rename is atomic.
func (u *selfUpdater) workPath(what string) string {
	dir, name, ext := splitExe(u.exe)
	return filepath.Join(dir, "."+name+".update-"+what+ext)
}

// sweep removes what an interrupted run left beside the binary, and on Windows a replaced binary
// that was still running then. The caller holds the lock.
func (u *selfUpdater) sweep() {
	dir, name, _ := splitExe(u.exe)
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "."+name+".update-") {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// updateLock is held while one run updates one binary. It lies beside the binary rather than in
// the data folder because instances with folders of their own can share the binary.
type updateLock struct{ f *os.File }

func (u *selfUpdater) lockBinary() (*updateLock, error) {
	dir, name, _ := splitExe(u.exe)
	path := filepath.Join(dir, "."+name+".update.lock")
	for {
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return nil, u.notWritable(err)
		}
		if err := lockFileNoWait(f); err != nil {
			f.Close()
			if errors.Is(err, errEngineRunning) {
				return nil, fmt.Errorf("another dbcanvas selfupdate is replacing %s", u.exe)
			}
			return nil, err
		}
		// The run before this one removes the file as it lets go of it: a lock on a file that is
		// no longer at the path keeps nobody out.
		if (&engineLock{f: f}).stillOurs() {
			return &updateLock{f}, nil
		}
		f.Close()
	}
}

func (l *updateLock) release() {
	// Removed while still locked, except on Windows, which does not remove an open file.
	if runtime.GOOS != "windows" {
		os.Remove(l.f.Name())
	}
	unlockFile(l.f)
	l.f.Close()
	if runtime.GOOS == "windows" {
		os.Remove(l.f.Name())
	}
}

// notWritable explains a folder this user cannot change. It never offers to become root: what
// runs as another user has another data folder, and leaves files this user cannot replace.
func (u *selfUpdater) notWritable(err error) error {
	if !errors.Is(err, fs.ErrPermission) && !errors.Is(err, syscall.EROFS) {
		return err
	}
	return fmt.Errorf("you cannot write to %s, where this dbcanvas is, so it cannot be replaced. Move the file to a folder of your own that is on your PATH (such as ~/.local/bin) and run selfupdate there, or have whoever looks after %s install %s",
		filepath.Dir(u.exe), filepath.Dir(u.exe), firstNonEmpty(u.res.ReleaseURL, "the new release"))
}

// binaryVersion runs a dbcanvas's `version`, which touches nothing.
func binaryVersion(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "version")
	cmd.SysProcAttr = detachedProcAttr() // Ctrl-C is this command's to handle
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	got := strings.TrimSpace(string(out))
	if err != nil {
		return "", fmt.Errorf("%v %s", err, dexCut(got, 300))
	}
	v, ok := strings.CutPrefix(got, "dbcanvas ")
	if !ok {
		return "", fmt.Errorf("it answered %q", dexCut(got, 300))
	}
	return v, nil
}

func requireVersion(ctx context.Context, path, want string) error {
	got, err := binaryVersion(ctx, path)
	if err != nil {
		return fmt.Errorf("the new dbcanvas does not run here: %v", err)
	}
	if got != want {
		return fmt.Errorf("the new dbcanvas says it is %s, not %s", got, want)
	}
	return nil
}

// ---- download and checks ----

// fetch downloads the release's binary for this computer beside the current one and checks it:
// its SHA-256, the signature of the list that names it, and that it runs as the version it should
// be. The path is returned with an error too, once there is a file to remove.
func (u *selfUpdater) fetch(ctx context.Context, rel latestRelease) (string, error) {
	asset := "dbcanvas-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		asset += ".exe"
	}
	urls := map[string]string{}
	for _, a := range rel.Assets {
		urls[a.Name] = a.URL
	}
	for _, need := range []string{asset, selfUpdateChecksums} {
		if urls[need] == "" {
			return "", fmt.Errorf("release %s has no %s (yet): see %s", u.res.Latest, need, rel.HTMLURL)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, selfUpdateTimeout)
	defer cancel()

	var sums bytes.Buffer
	if err := download(ctx, urls[selfUpdateChecksums], 1<<20, &sums, nil); err != nil {
		return "", fmt.Errorf("%s: %w", selfUpdateChecksums, err)
	}
	if err := u.checkSignature(ctx, sums.Bytes(), urls[selfUpdateBundle]); err != nil {
		return "", err
	}
	want, err := checksumOf(sums.Bytes(), asset)
	if err != nil {
		return "", err
	}

	path := u.workPath("new")
	os.Remove(path)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return "", u.notWritable(err)
	}
	defer f.Close()
	h := sha256.New()
	var progress func(done, total int64)
	if u.tty {
		progress = func(done, total int64) {
			fmt.Fprintf(u.out, "\rDownloading %s  %s", asset, fmtBytes(done))
			if total > 0 {
				fmt.Fprintf(u.out, " of %s (%d%%)", fmtBytes(total), done*100/total)
			}
			fmt.Fprint(u.out, "   ")
		}
	} else {
		u.say("Downloading %s", asset)
	}
	err = download(ctx, urls[asset], selfUpdateMaxBinary, io.MultiWriter(f, h), progress)
	if u.tty {
		u.say("")
	}
	if err != nil {
		return path, fmt.Errorf("%s: %w", asset, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return path, fmt.Errorf("%s does not match its checksum (SHA-256 %s, and %s says %s): it was damaged or changed on the way", asset, got, selfUpdateChecksums, want)
	}
	u.say("Its SHA-256 matches %s.", selfUpdateChecksums)
	// The mode of the one it replaces, and at least runnable by its owner.
	mode := os.FileMode(0o755)
	if fi, err := os.Stat(u.exe); err == nil {
		mode = fi.Mode().Perm() | 0o500
	}
	if err := errors.Join(f.Sync(), f.Close(), os.Chmod(path, mode)); err != nil {
		return path, err
	}
	return path, requireVersion(ctx, path, u.res.Latest)
}

// checksumOf is the SHA-256 a checksums file (sha256sum's format) gives for name.
func checksumOf(sums []byte, name string) (string, error) {
	found := ""
	for _, l := range strings.Split(string(sums), "\n") {
		f := strings.Fields(l)
		if len(f) != 2 || strings.TrimPrefix(f[1], "*") != name {
			continue
		}
		sum := strings.ToLower(f[0])
		if b, err := hex.DecodeString(sum); err != nil || len(b) != sha256.Size || (found != "" && found != sum) {
			return "", fmt.Errorf("%s has no usable checksum for %s", selfUpdateChecksums, name)
		}
		found = sum
	}
	if found == "" {
		return "", fmt.Errorf("%s does not list %s, so the download could not be checked", selfUpdateChecksums, name)
	}
	return found, nil
}

// checkSignature checks with cosign that the checksums were signed by the release workflow at
// this version's tag. Without cosign the checksums still catch a damaged download, but they come
// from the same place as the binary, so that is said.
func (u *selfUpdater) checkSignature(ctx context.Context, sums []byte, bundleURL string) error {
	cosign, err := exec.LookPath("cosign")
	if err != nil {
		u.res.Signature = "not checked"
		u.say("Its Sigstore signature is not checked, because cosign is not installed. Install cosign and it is checked from then on, or check by hand: docs/GETTING_STARTED.md, Verifying a download.")
		return nil
	}
	if bundleURL == "" {
		return fmt.Errorf("release %s has no %s, so its signature cannot be checked", u.res.Latest, selfUpdateBundle)
	}
	var bundle bytes.Buffer
	if err := download(ctx, bundleURL, 4<<20, &bundle, nil); err != nil {
		return fmt.Errorf("%s: %w", selfUpdateBundle, err)
	}
	tmp, err := os.MkdirTemp("", "dbcanvas-selfupdate-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	sumsFile, bundleFile := filepath.Join(tmp, selfUpdateChecksums), filepath.Join(tmp, selfUpdateBundle)
	if err := errors.Join(os.WriteFile(sumsFile, sums, 0o600), os.WriteFile(bundleFile, bundle.Bytes(), 0o600)); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, cosign, "verify-blob", sumsFile, "--bundle", bundleFile,
		"--certificate-identity", selfUpdateIdentity(u.res.Latest), "--certificate-oidc-issuer", selfUpdateIssuer)
	cmd.WaitDelay = 2 * time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("cosign does not accept the signature of %s, so the release is not used: %v: %s", selfUpdateChecksums, err, dexCut(strings.TrimSpace(string(out)), 600))
	}
	u.res.Signature = "verified"
	u.say("The Sigstore signature is the release workflow's, for v%s.", u.res.Latest)
	return nil
}

// download copies url to w: at most limit bytes, over https whenever the release was read over
// https (redirects too), and not waiting longer than selfUpdateStall for the next byte.
func download(ctx context.Context, url string, limit int64, w io.Writer, progress func(done, total int64)) error {
	secure := func(u string) bool {
		return !strings.HasPrefix(updateAPIBase, "https:") || strings.HasPrefix(u, "https:")
	}
	if !secure(url) {
		return fmt.Errorf("%s is not an https address", url)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stall := time.AfterFunc(selfUpdateStall, func() {
		cancel(fmt.Errorf("nothing arrived for %s", selfUpdateStall))
	})
	defer stall.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "dbcanvas/"+appVersion)
	client := &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 || !secure(r.URL.String()) {
			return fmt.Errorf("redirected to %s", r.URL)
		}
		return nil
	}}
	because := func(err error) error {
		if c := context.Cause(ctx); c != nil {
			return c
		}
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return because(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return fmt.Errorf("it is %s, more than the %s expected at most", fmtBytes(resp.ContentLength), fmtBytes(limit))
	}
	var done int64
	var shown time.Time
	buf := make([]byte, 128<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			stall.Reset(selfUpdateStall)
			if done += int64(n); done > limit {
				return fmt.Errorf("it is more than the %s expected at most", fmtBytes(limit))
			}
			if _, err := w.Write(buf[:n]); err != nil {
				return err
			}
		}
		if progress != nil && (time.Since(shown) > 200*time.Millisecond || err == io.EOF) {
			shown = time.Now()
			progress(done, resp.ContentLength)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return because(err)
		}
	}
}

// ---- the swap ----

// selfUpdateService is what the running service says of itself.
type selfUpdateService struct {
	PID      int           `json:"pid"`
	URL      string        `json:"url"`
	Version  string        `json:"version"`
	Instance string        `json:"instance"`
	Keep     soloKeepAlive `json:"keepAlive"`
}

// client is a control socket client that gives up on a service that does not answer.
func (u *selfUpdater) client() ctl {
	c := ctlClient(u.dir)
	c.Timeout = 15 * time.Second
	return ctl{c: c}
}

// service is the state of this data folder's service, and whether it runs.
func (u *selfUpdater) service() (st selfUpdateService, running bool, err error) {
	if !ctlReachable(u.dir) {
		return st, false, nil
	}
	if err := u.client().do("GET", "/api/solo/status", nil, &st); err != nil {
		return st, true, fmt.Errorf("the running dbcanvas service does not answer: %v", err)
	}
	return st, true, nil
}

// waitEngine takes the engine lock once the process that holds it has let go: the database is
// then closed, and no command can start a service.
func (u *selfUpdater) waitEngine(wait time.Duration) (*engineLock, error) {
	for deadline := time.Now().Add(wait); ; time.Sleep(100 * time.Millisecond) {
		lock, err := lockEngine(u.dir)
		if !errors.Is(err, errEngineRunning) || time.Now().After(deadline) {
			return lock, err
		}
	}
}

// apply puts file, the checked new binary, in place, with the service stopped around it. What
// fails before the service was started as the new version is undone here; after that, rollBack
// also puts the database back.
func (u *selfUpdater) apply(ctx context.Context, file string) error {
	st, running, err := u.service()
	if err != nil {
		return err
	}
	if running && st.Keep.Deploying > 0 {
		return refuseDeploying(deployingNow(st.Keep))
	}
	if ctx.Err() != nil {
		return errSelfUpdateInterrupted
	}
	defer context.AfterFunc(ctx, func() {
		fmt.Fprintln(os.Stderr, "\ndbcanvas: finishing the update first; stopping halfway would leave the service down")
	})()

	if running {
		// The service starts again as the instance it was, whatever this shell has set.
		if st.Instance != "" {
			instanceName = st.Instance
			os.Setenv("DBCANVAS_INSTANCE", st.Instance)
		}
		u.say("Stopping the service (nodes keep running)…")
		selfUpdateStep("stop")
		if err := u.client().do("POST", "/api/solo/stop?unlessDeploying=1", nil, nil); err != nil {
			var api *apiError
			if errors.As(err, &api) && api.Status == http.StatusConflict {
				return refuseDeploying(api.Msg)
			}
			return fmt.Errorf("the service could not be stopped: %v. Nothing was changed", err)
		}
	}
	lock, err := u.waitEngine(time.Minute)
	if err != nil {
		err = fmt.Errorf("the data folder %s is in use: %v. Nothing was changed", u.dir, err)
		if running {
			err = u.startAgain(err)
		}
		return err
	}
	// undo ends a failure from before the new version ever ran as the service.
	undo := func(err error, swapped bool) error {
		if swapped {
			if uerr := u.unswap(); uerr != nil {
				lock.release()
				return u.byHand(err, uerr)
			}
			u.res.Previous = ""
		}
		u.dropBackup()
		lock.release()
		u.res.RolledBack = swapped
		err = fmt.Errorf("%w. dbcanvas %s is still installed", err, appVersion)
		if running {
			return u.startAgain(err)
		}
		return err
	}

	selfUpdateStep("backup")
	if err := u.backupDatabase(); err != nil {
		return undo(fmt.Errorf("the database could not be copied: %v", err), false)
	}
	if err := swapBinary(file, u.exe, u.workPath("previous"), runtime.GOOS == "windows"); err != nil {
		err = fmt.Errorf("%s could not be replaced: %v", u.exe, err)
		if _, gone := os.Stat(u.exe); gone != nil { // Windows, with both renames refused
			lock.release()
			return u.byHand(err, gone)
		}
		return undo(err, false)
	}
	u.res.Previous = previousPath(u.exe)
	selfUpdateStep("swapped")
	if err := requireVersion(context.Background(), u.exe, u.res.Latest); err != nil {
		return undo(err, true)
	}
	lock.release()

	if running {
		u.say("Starting the service as %s…", u.res.Latest)
		proc, err := startService(u.exe, u.dir)
		if err == nil {
			err = u.answersAs(u.res.Latest)
		}
		if err != nil {
			return u.rollBack(err, proc)
		}
		u.res.Restarted = true
	}
	u.res.Updated = true
	u.dropOlderBackups()
	u.report(running)
	return nil
}

// report says what the update did.
func (u *selfUpdater) report(running bool) {
	u.say("Updated: %s is dbcanvas %s.", u.exe, u.res.Latest)
	u.say("The previous one is kept as %s.", u.res.Previous)
	if u.res.Backup != "" {
		u.say("The database as it was is kept as %s.", u.res.Backup)
	}
	if running {
		if st, _, err := u.service(); err == nil && st.URL != "" {
			u.say("The service runs again at %s/", st.URL)
		}
	} else {
		u.say("The service was not running, and was not started.")
	}
	if len(u.res.Others) > 0 {
		u.say("%s", othersNote(u.res.Others))
	}
}

// answersAs waits for the service to say it is version.
func (u *selfUpdater) answersAs(version string) error {
	var st selfUpdateService
	var err error
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		st = selfUpdateService{}
		if err = u.client().do("GET", "/api/solo/status", nil, &st); err == nil {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("the service does not answer: %v", err)
	}
	if st.Version != version {
		return fmt.Errorf("the service says it is %s, not %s", st.Version, version)
	}
	return nil
}

// startAgain starts the binary at the path after a failure, and returns the failure with how that
// went.
func (u *selfUpdater) startAgain(why error) error {
	_, err := startService(u.exe, u.dir)
	if err == nil {
		err = u.answersAs(appVersion)
	}
	if err != nil {
		return fmt.Errorf("%w; and the service did not come back: %v (dbcanvas doctor says more)", why, err)
	}
	u.res.Restarted = true
	return fmt.Errorf("%w, and its service runs again", why)
}

// rollBack returns to the previous binary and database after the new version did not come up as
// the service. proc is the process that was started, when there is one.
func (u *selfUpdater) rollBack(why error, proc *os.Process) error {
	why = fmt.Errorf("dbcanvas %s did not start: %w", u.res.Latest, why)
	u.say("dbcanvas %s did not start: putting %s and its database back…", u.res.Latest, appVersion)
	selfUpdateStep("rollback")
	if ctlReachable(u.dir) {
		u.client().do("POST", "/api/solo/stop", nil, nil)
	}
	lock, err := u.waitEngine(10 * time.Second)
	if err != nil && proc != nil {
		// It holds the database and does not stop when asked.
		proc.Kill()
		lock, err = u.waitEngine(10 * time.Second)
	}
	if err != nil {
		return u.byHand(why, fmt.Errorf("the new service cannot be stopped: %v", err))
	}
	// The database first: were this cut short, the new binary with the previous database is the
	// state the update had started from, and the previous binary with a newer database is not.
	if err := u.restoreDatabase(); err != nil {
		lock.release()
		return u.byHand(why, fmt.Errorf("the database could not be put back: %v", err))
	}
	if err := u.unswap(); err != nil {
		lock.release()
		return u.byHand(why, err)
	}
	u.dropBackup()
	u.res.Previous, u.res.RolledBack = "", true
	lock.release()
	return u.startAgain(fmt.Errorf("%w. dbcanvas %s and its database are back", why, appVersion))
}

// byHand is a failure that could not be undone: it says which files hold the previous state.
func (u *selfUpdater) byHand(why, err error) error {
	s := fmt.Sprintf("; undoing the update failed too: %v. The previous dbcanvas is %s", err, previousPath(u.exe))
	if u.res.Backup != "" {
		s += fmt.Sprintf(" and its database %s: with the service stopped, put them back as %s and %s", u.res.Backup, u.exe, filepath.Join(u.dir, "dbcanvas.db"))
	}
	return fmt.Errorf("%w%s", why, s)
}

// swapBinary puts file at exe and keeps what was there as previousPath(exe), replacing an earlier
// one. work is a name beside them to use on the way. With aside (Windows, where a running file can
// be renamed but not replaced) the old one is moved away first; otherwise exe is a working binary
// at every moment.
func swapBinary(file, exe, work string, aside bool) error {
	prev := previousPath(exe)
	if aside {
		if err := setAside(prev, exe); err != nil {
			return err
		}
		selfUpdateStep("swap: move the old one")
		if err := os.Rename(exe, prev); err != nil {
			return err
		}
		selfUpdateStep("swap: move the new one in")
		if err := os.Rename(file, exe); err != nil {
			return errors.Join(err, os.Rename(prev, exe))
		}
		return nil
	}
	os.Remove(work)
	if os.Link(exe, work) != nil { // not every filesystem has links, nor allows one to another's file
		if err := copyFileSync(exe, work, 0); err != nil {
			os.Remove(work)
			return err
		}
	}
	selfUpdateStep("swap: keep the old one")
	err := os.Rename(work, prev)
	os.Remove(work) // a rename between two links of one file leaves both
	if err != nil {
		return err
	}
	selfUpdateStep("swap: move the new one in")
	if err := os.Rename(file, exe); err != nil {
		return err
	}
	syncDir(filepath.Dir(exe))
	return nil
}

// setAside makes path free. A kept binary that still runs (another instance's service) cannot be
// removed on Windows, only renamed: sweep removes it another time.
func setAside(path, exe string) error {
	err := os.Remove(path)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	dir, name, ext := splitExe(exe)
	return os.Rename(path, filepath.Join(dir, fmt.Sprintf(".%s.update-old-%d%s", name, time.Now().UnixNano(), ext)))
}

// unswap puts the previous binary back at the path.
func (u *selfUpdater) unswap() error {
	prev := previousPath(u.exe)
	if _, err := os.Stat(prev); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		if err := setAside(u.exe, u.exe); err != nil {
			return err
		}
	}
	if err := os.Rename(prev, u.exe); err != nil {
		return err
	}
	syncDir(filepath.Dir(u.exe))
	return nil
}

// ---- the database ----

// dbParts are the files a SQLite database is made of. A service that stopped cleanly has folded
// the last two into the first; one that was killed has not, and they are then part of the data.
var dbParts = []string{"-wal", "-shm", ""}

// backupDatabase copies the database, which is closed, to dbcanvas.db.before-<version> in the
// data folder. The copy's files keep the names SQLite expects, so it opens as it is.
func (u *selfUpdater) backupDatabase() error {
	db := filepath.Join(u.dir, "dbcanvas.db")
	if _, err := os.Stat(db); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	backup := filepath.Join(u.dir, selfUpdateBackup+u.res.Latest)
	if err := copyDatabase(db, backup); err != nil {
		return err
	}
	u.res.Backup = backup
	return nil
}

// restoreDatabase puts the copy back over the database.
func (u *selfUpdater) restoreDatabase() error {
	if u.res.Backup == "" {
		return nil
	}
	return copyDatabase(u.res.Backup, filepath.Join(u.dir, "dbcanvas.db"))
}

// copyDatabase replaces the closed database at dst with a copy of the one at src. Everything is
// copied under other names first, so running out of space leaves dst as it was.
func copyDatabase(src, dst string) error {
	var made []string
	defer func() {
		for _, p := range made {
			os.Remove(p + ".part")
		}
	}()
	for _, part := range dbParts {
		if _, err := os.Stat(src + part); part != "" && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		made = append(made, dst+part)
		if err := copyFileSync(src+part, dst+part+".part", 0o600); err != nil {
			return err
		}
	}
	for _, part := range dbParts {
		if part != "" {
			if err := os.Remove(dst + part); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	for _, p := range made {
		if err := os.Rename(p+".part", p); err != nil {
			return err
		}
	}
	syncDir(filepath.Dir(dst))
	return nil
}

// dropBackup removes the copy this run made, once it is of no use.
func (u *selfUpdater) dropBackup() {
	if u.res.Backup != "" {
		for _, part := range dbParts {
			os.Remove(u.res.Backup + part)
		}
		u.res.Backup = ""
	}
}

// dropOlderBackups keeps only this update's copy of the database.
func (u *selfUpdater) dropOlderBackups() {
	ents, _ := os.ReadDir(u.dir)
	for _, e := range ents {
		path := filepath.Join(u.dir, e.Name())
		if strings.HasPrefix(e.Name(), selfUpdateBackup) && !slices.Contains([]string{u.res.Backup, u.res.Backup + "-wal", u.res.Backup + "-shm"}, path) {
			os.Remove(path)
		}
	}
}

// copyFileSync copies src to dst, replacing it, and waits for it to be on the disk. A perm of 0
// is src's own.
func copyFileSync(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if perm == 0 {
		fi, err := in.Stat()
		if err != nil {
			return err
		}
		perm = fi.Mode().Perm()
	}
	os.Remove(dst)
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Sync(), out.Close())
}

// syncDir makes a rename in dir last through a power cut, where the system lets a folder be
// synced.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}

// askYes asks on standard error; an end of the input is a no. Ctrl-C ends the wait.
func askYes(ctx context.Context, what string) (bool, error) {
	fmt.Fprint(os.Stderr, what+" [y/N] ")
	line := make(chan string, 1)
	go func() {
		l, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		line <- strings.ToLower(strings.TrimSpace(l))
	}()
	select {
	case <-ctx.Done():
		return false, errSelfUpdateInterrupted
	case l := <-line:
		return l == "y" || l == "yes", nil
	}
}
