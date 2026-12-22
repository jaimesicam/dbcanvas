package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// coreprep_watch.go — progress and stall detection for the install step's package downloads.
//
// One install Exec (the server and tools, or one debug package) can run for many minutes while
// dnf or apt downloads hundreds of MB, and the Exec says nothing until it ends: a slow or stalled
// repository looked exactly like a working one (VM re-test: 28 min at "Install the same build"
// with no sign of life). While each install script runs, the client's package caches are measured
// every coreInstallPoll; the bytes and the rate go to the step's detail, and when no byte has
// moved for CORE_INSTALL_STALL (default 10 min) the package manager is stopped and the step
// fails, naming the proxy the client downloads through.

const coreInstallStallEnv = "CORE_INSTALL_STALL"

const coreInstallStallDef = 10 * time.Minute

// coreInstallPoll is how often the caches are measured (a var for the tests).
var coreInstallPoll = 15 * time.Second

// coreInstallStall is how long the downloads may stand still (CORE_INSTALL_STALL: a Go duration
// such as 15m, or minutes; 0 never gives up).
func coreInstallStall() time.Duration {
	v := strings.TrimSpace(envOr(coreInstallStallEnv, ""))
	if v == "" {
		return coreInstallStallDef
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Minute
	}
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return d
	}
	return coreInstallStallDef
}

// coreInstallProbeScript prints the bytes under the package caches (dnf's and apt's, the cache
// directories the analysis client's setup moved them to, the debug tree the packages unpack into
// and /tmp, where the by-URL fallback downloads), the number of package files there, and the
// proxy the package manager is configured with.
const coreInstallProbeScript = `dirs="/var/cache/dnf /var/cache/yum /var/cache/apt/archives /usr/lib/debug /tmp"
c=$(sed -n 's/^cachedir=//p' /etc/dnf/dnf.conf /etc/yum.conf 2>/dev/null | head -1); [ -n "$c" ] && dirs="$dirs $c"
c=$(sed -n 's/^Dir::Cache::archives "\(.*\)";$/\1/p' /etc/apt/apt.conf.d/90dbcanvas-core-cache 2>/dev/null | head -1); [ -n "$c" ] && dirs="$dirs $c"
ex=""; for d in $dirs; do [ -d "$d" ] && ex="$ex $d"; done
b=0; n=0
if [ -n "$ex" ]; then
  b=$(du -scb $ex 2>/dev/null | awk 'END { print $1 + 0 }')
  n=$(find $ex \( -name '*.rpm' -o -name '*.deb' \) 2>/dev/null | wc -l)
fi
echo "bytes $b"
echo "files $n"
p=$(sed -n 's/^proxy=//p' /etc/dnf/dnf.conf /etc/yum.conf 2>/dev/null | head -1)
[ -n "$p" ] || p=$(sed -n 's/^Acquire::http::Proxy "\(.*\)";$/\1/p' /etc/apt/apt.conf.d/01dbcanvas-proxy 2>/dev/null | head -1)
echo "proxy $p"
exit 0`

// coreInstallKillScript stops the package managers and downloaders a stalled install left
// running (the Exec's own cancellation does not reach into the container).
const coreInstallKillScript = `for p in dnf yum apt-get apt curl; do pkill -TERM -x "$p" 2>/dev/null; done
pkill -TERM -f '/usr/bin/dnf|/usr/bin/yum|/usr/lib/apt/methods/' 2>/dev/null
exit 0`

// coreInstallProbe is one measurement of the caches.
type coreInstallProbe struct {
	Bytes int64
	Files int
	Proxy string
}

func parseCoreInstallProbe(out string) (coreInstallProbe, bool) {
	var p coreInstallProbe
	ok := false
	for _, ln := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(ln), " ")
		v = strings.TrimSpace(v)
		switch k {
		case "bytes":
			if b, err := strconv.ParseInt(v, 10, 64); err == nil {
				p.Bytes, ok = b, true
			}
		case "files":
			p.Files, _ = strconv.Atoi(v)
		case "proxy":
			p.Proxy = v
		}
	}
	return p, ok
}

// coreInstallProgress is what the watcher reports while an install script runs.
type coreInstallProgress struct {
	Downloaded int64         // bytes added to the caches since the script started
	Rate       float64       // bytes per second over the last poll
	Files      int           // package files in the caches
	Still      time.Duration // how long nothing has moved
}

func (p coreInstallProgress) String() string {
	// this package's own download (the caches' growth since its script started), not the caches'
	// total that diagnose's "downloads" shows
	s := coreHumanBytes(p.Downloaded) + " downloaded for this package"
	if p.Rate > 0 {
		s += ", " + coreHumanBytes(int64(p.Rate)) + "/s"
	} else if p.Still >= time.Minute {
		s += fmt.Sprintf(", nothing moved for %d min", int(p.Still/time.Minute))
	}
	if p.Files > 0 {
		s += fmt.Sprintf(", %d package file(s) in the cache", p.Files)
	}
	return s
}

func coreHumanBytes(b int64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(b)/(1<<10))
	}
	return fmt.Sprintf("%d B", b)
}

// errCoreInstallStalled marks an install stopped because nothing was downloaded for too long.
var errCoreInstallStalled = errors.New("the package downloads stalled")

// coreProxyText names how the client downloads, for messages.
func coreProxyText(proxy string) string {
	if proxy == "" {
		return "the client downloads straight from the repositories (no proxy)"
	}
	return "the client downloads through the proxy " + proxy
}

// coreInstallExec runs one install script on the client while watching the package caches.
// progress (may be nil) is told the bytes and the rate after each poll. When nothing moves for
// coreInstallStall the package manager is stopped and the error wraps errCoreInstallStalled.
func (a *App) coreInstallExec(ctx context.Context, cid string, cmd, env []string, progress func(coreInstallProgress)) (ExecResult, error) {
	eng := a.engCtx(ctx)
	stall := coreInstallStall()
	poll := coreInstallPoll
	probe := func() (coreInstallProbe, bool) {
		pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		res, err := eng.Exec(pctx, cid, []string{"sh", "-c", coreInstallProbeScript}, nil)
		if err != nil {
			return coreInstallProbe{}, false
		}
		return parseCoreInstallProbe(res.Stdout)
	}
	xctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type answer struct {
		res ExecResult
		err error
	}
	done := make(chan answer, 1)
	go func() {
		r, err := eng.Exec(xctx, cid, cmd, env)
		done <- answer{r, err}
	}()

	t := time.NewTicker(poll)
	defer t.Stop()
	var base, last coreInstallProbe
	haveBase := false
	start := time.Now()
	lastMove, lastAt := start, start
	for {
		select {
		case ans := <-done:
			return ans.res, ans.err
		case <-ctx.Done():
			ans := <-done
			return ans.res, ans.err
		case now := <-t.C:
			p, ok := probe()
			if ok {
				if !haveBase {
					// The first measurement is the baseline: what was in the caches before (or
					// just after) the script started.
					base, last, haveBase, lastAt = p, p, true, now
					lastMove = now
					continue
				}
				pr := coreInstallProgress{Downloaded: nonNeg(p.Bytes - base.Bytes), Files: p.Files}
				if p.Bytes != last.Bytes || p.Files != last.Files {
					if el := now.Sub(lastAt).Seconds(); el > 0 && p.Bytes > last.Bytes {
						pr.Rate = float64(p.Bytes-last.Bytes) / el
					}
					lastMove = now
				}
				pr.Still = now.Sub(lastMove)
				last, lastAt = p, now
				if progress != nil {
					progress(pr)
				}
			}
			if stall > 0 && haveBase && now.Sub(lastMove) >= stall {
				kctx, kcancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
				_, _ = eng.Exec(kctx, cid, []string{"sh", "-c", coreInstallKillScript}, nil)
				kcancel()
				cancel()
				select {
				case <-done:
				case <-time.After(30 * time.Second):
				}
				so := ""
				if haveBase {
					so = fmt.Sprintf(" (%s downloaded before it stopped)", coreHumanBytes(nonNeg(last.Bytes-base.Bytes)))
				}
				return ExecResult{}, fmt.Errorf("%w: no package data arrived for %s%s, so the install was stopped. "+
					"The package repository is slow or not answering; %s. Analyse tries again; %s sets how long to wait",
					errCoreInstallStalled, coreStallText(stall), so, coreProxyText(last.Proxy), coreInstallStallEnv)
			}
		}
	}
}

func coreStallText(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%d min", int(d/time.Minute))
	}
	return d.String()
}

// coreProxyEnv is the environment that sends curl (and anything else that reads it) through the
// proxy, as the Linux Client's tool installs do (lcFileToolEnv).
func coreProxyEnv(proxy string) []string {
	if proxy == "" {
		return nil
	}
	np := "localhost,127.0.0.1,." + envOr("DOMAIN", "example.net")
	return []string{"http_proxy=" + proxy, "https_proxy=" + proxy, "HTTP_PROXY=" + proxy, "HTTPS_PROXY=" + proxy,
		"no_proxy=" + np, "NO_PROXY=" + np}
}

func nonNeg(b int64) int64 {
	if b < 0 {
		return 0
	}
	return b
}
