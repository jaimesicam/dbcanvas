package main

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"dbcanvas/internal/pagerpanic"
)

// The images of the systems check are pulled by a script on each node that watches the
// download itself: it goes on for as long as data arrives, however slow the connection, and
// stops once nothing has arrived for ppPullQuiet.
const (
	// ppPullQuiet is below the 5 minutes after which containerd cancels a pull without
	// progress and only says "context canceled".
	ppPullQuiet = 4 * time.Minute
	// ppPullLimit only ends a script nobody waits for any more.
	ppPullLimit = 12 * time.Hour
	ppPullEvery = 3 * time.Second
	// ppPullState is where a node's script writes how far it is.
	ppPullState = "/run/dbcanvas-pull"
	// ppPullStalled is the script's exit code when no data arrived for QUIET seconds.
	ppPullStalled = 75
)

// ppPullScript pulls IMAGES one after the other, each up to three times. While a pull runs,
// STATE holds "<number of the image>\t<image>\t<KB downloaded since the script began>".
// Progress is what containerd has in its content store (the download; the files' sizes, since
// the blocks du counts can be set aside in advance) or 512 KB written by it in one round (the
// unpacking).
const ppPullScript = `state() { printf '%s\t%s\t%s\n' "$n" "$ref" "$(( $(content) - first ))" > "$STATE.new" && mv "$STATE.new" "$STATE"; }
content() { ls -lR "$ROOT/io.containerd.content.v1.content" 2>/dev/null | awk '{ kb += $5 / 1024 } END { printf "%d", kb }'; }
written() { if [ -r "/proc/$daemon/io" ]; then awk '/^write_bytes/ {v = int($2 / 1024)} END {print v + 0}' "/proc/$daemon/io"; else echo 0; fi; }
errs=$(mktemp); trap 'rm -f "$errs" "$STATE"' EXIT
daemon=$(systemctl show -p MainPID --value containerd 2>/dev/null)
first=$(content); n=0
for ref in $IMAGES; do
  n=$((n + 1)); state
  crictl inspecti "$ref" >/dev/null 2>&1 && continue
  try=1
  while :; do
    crictl pull "$ref" >/dev/null 2>"$errs" &
    pull=$!; quiet=0; kb=$(content); wr=$(written)
    while kill -0 $pull 2>/dev/null; do
      s=0; while [ $s -lt $TICK ] && kill -0 $pull 2>/dev/null; do sleep 1; s=$((s + 1)); done
      kb2=$(content); wr2=$(written); state
      if [ "$kb2" != "$kb" ] || [ $((wr2 - wr)) -ge 512 ]; then quiet=0; else quiet=$((quiet + s)); fi
      kb=$kb2; wr=$wr2
      if [ $quiet -ge $QUIET ]; then
        kill $pull 2>/dev/null; wait $pull 2>/dev/null
        cat "$STATE"; exit 75
      fi
    done
    wait $pull && break
    if [ $try -ge 3 ]; then cat "$STATE"; cat "$errs" >&2; exit 1; fi
    try=$((try + 1)); sleep $TICK
  done
done
exit 0
`

// ppImageRef is an image's full name, which crictl needs.
func ppImageRef(img string) string {
	if strings.Contains(strings.SplitN(img, "/", 2)[0], ".") {
		return img
	}
	if strings.Contains(img, "/") {
		return "docker.io/" + img
	}
	return "docker.io/library/" + img
}

func ppPullEnv(images []string) []string {
	refs := make([]string, len(images))
	for i, img := range images {
		refs[i] = ppImageRef(img)
	}
	return []string{"IMAGES=" + strings.Join(refs, " "), "STATE=" + ppPullState, "ROOT=/var/lib/containerd",
		"TICK=5", "QUIET=" + strconv.Itoa(int(ppPullQuiet.Seconds()))}
}

// ppPullAt reads a line of STATE: which image it is at, and how much has been downloaded.
func ppPullAt(line string, total int) (at, downloaded string, ok bool) {
	f := strings.Split(strings.TrimSpace(line), "\t")
	if len(f) != 3 {
		return "", "", false
	}
	kb, err := strconv.ParseInt(f[2], 10, 64)
	if err != nil {
		return "", "", false
	}
	img := strings.TrimPrefix(strings.TrimPrefix(f[1], "docker.io/library/"), "docker.io/")
	return fmt.Sprintf("image %s of %d, %s", f[0], total, img), fmt.Sprintf("%d MB downloaded", max(kb, 0)/1024), true
}

// ppPullFailure says why a node's pull ended and what to do about it.
func ppPullFailure(host, out, errOut string, code int, err error, total int) string {
	at, _, ok := ppPullAt(kubeadmTail(out, 1), total)
	if !ok {
		return host + ": pulling the images: " + pagerpanic.Summarize(firstNonEmpty(strings.TrimSpace(errOut), errText(err), out))
	}
	img := at[strings.LastIndex(at, ", ")+2:]
	what := "stopped at " + at + ": "
	if code == ppPullStalled {
		what += fmt.Sprintf("no data arrived for %d minutes", int(ppPullQuiet.Minutes()))
	} else {
		why := kubeadmTail(errOut, 1)
		if len(why) > 300 {
			why = "…" + why[len(why)-300:]
		}
		what += firstNonEmpty(why, "crictl pull failed")
	}
	return fmt.Sprintf("%s %s. What was downloaded is kept: check the connection, or try crictl pull %s in %s's console, then check again", host, what, ppImageRef(img), host)
}

// ppPullImages pulls the images onto every node at once, reports how far each is, and returns
// what went wrong, per node.
func (a *App) ppPullImages(ctx context.Context, nodes []pagerPanicNode, images []string, progress func(string)) []string {
	type end struct{ host, err string }
	ends := make(chan end, len(nodes))
	for _, n := range nodes {
		go func(n pagerPanicNode) {
			out, errOut, code, err := a.ppExec(ctx, n, ppPullScript, ppPullEnv(images), ppPullLimit)
			if err == nil && code == 0 {
				ends <- end{host: n.Host}
				return
			}
			ends <- end{n.Host, ppPullFailure(n.Host, out, errOut, code, err, len(images))}
		}(n)
	}
	var errs []string
	done := map[string]bool{}
	tick := time.NewTicker(ppPullEvery)
	defer tick.Stop()
	for len(done) < len(nodes) {
		select {
		case e := <-ends:
			done[e.host] = true
			if e.err != "" {
				errs = append(errs, e.err)
			}
		case <-tick.C:
			var parts []string
			for _, n := range nodes {
				if done[n.Host] {
					continue
				}
				out, _, _, err := a.ppExec(ctx, n, "cat "+ppPullState+" 2>/dev/null", nil, 10*time.Second)
				if at, mb, ok := ppPullAt(out, len(images)); err == nil && ok {
					parts = append(parts, n.Host+": "+at+", "+mb)
				}
			}
			if len(parts) > 0 {
				progress(strings.Join(parts, "; "))
			}
		}
	}
	sort.Strings(errs)
	return errs
}
