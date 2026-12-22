package main

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// corehelper_exec.go — the hidden analysis client's place on the stack's network (the Intranet's
// DNS and Squid proxy, as a Linux Client with useProxy), and support access to it: node exec by
// its coreclient id, and a read-only diagnose.

// coreHelperNetInfo is how a hidden client reaches the package repositories.
type coreHelperNetInfo struct {
	intranetIP, domain, proxy string
}

// coreHelperNet is the stack's Intranet as the hidden client uses it: its address on the stack
// network and its Squid proxy, when the stack has an Intranet that is running; otherwise nothing
// (the client downloads straight), with a warning when there is an Intranet that cannot be used.
// The Intranet is always on Docker (intranetEngine), as the hidden client is.
func (a *App) coreHelperNet(ctx context.Context, eng Engine, st Stack) (coreHelperNetInfo, string) {
	dep, has := a.stackIntranetDep(st)
	if !has {
		return coreHelperNetInfo{}, ""
	}
	if dep.ContainerID == "" || dep.State != DeployRunning {
		return coreHelperNetInfo{}, "the stack's Intranet is not running: the analysis client downloads its packages straight from the repositories, not through the Intranet proxy"
	}
	ip, err := eng.ContainerIP(ctx, dep.ContainerID, networkName(st.ID))
	if err != nil || ip == "" {
		return coreHelperNetInfo{}, "the stack's Intranet has no address on the stack network: the analysis client downloads its packages straight from the repositories"
	}
	return coreHelperNetInfo{intranetIP: ip, domain: envOr("DOMAIN", "example.net"), proxy: lcProxyURL(true)}, ""
}

// stackIntranetDep is the deployment of the stack's Intranet node; has is false when the design
// has none (the deployment may still be empty or stopped).
func (a *App) stackIntranetDep(st Stack) (dep Deployment, has bool) {
	var in designNode
	for _, n := range buildDoc(st).Nodes {
		if n.Type == "intranet" {
			in = n
			break
		}
	}
	if in.ID == "" || a.store == nil {
		return Deployment{}, false
	}
	dep, _ = a.store.GetDeployment(st.ID, in.ID)
	return dep, true
}

// coreHelperExecTarget is loadRunningNode for a hidden client (nid is its coreclient id): the
// caller owns the stack and the client has a container, built or still being set up.
func (a *App) coreHelperExecTarget(w http.ResponseWriter, r *http.Request) (Deployment, coreHelper, bool) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return Deployment{}, coreHelper{}, false
	}
	nid := r.PathValue("nid")
	h, ok := coreHelpers.get(st.ID, nid)
	if !ok {
		writeErr(w, http.StatusNotFound, "no analysis client "+nid+" in this stack")
		return Deployment{}, coreHelper{}, false
	}
	if h.ContainerID == "" {
		msg := "the analysis client " + nid + " has no container"
		switch {
		case h.State == "failed":
			msg += ": its build failed (" + h.Why + ")"
		case h.Removed != "":
			msg += ": it was removed (" + h.Removed + "); Analyse builds it again"
		case h.State == "building":
			msg += " yet: " + h.Step.Detail
		}
		writeErr(w, http.StatusConflict, msg)
		return Deployment{}, coreHelper{}, false
	}
	*r = *r.WithContext(withEngine(r.Context(), coreHelperEng(a)))
	return Deployment{StackID: st.ID, NodeID: nid, ContainerID: h.ContainerID, State: DeployRunning}, h, true
}

// coreHelperDiagScript is what diagnose reads on the client: its processes, the downloads
// (coreInstallProbeScript, in a subshell: it ends with exit 0, which would end diagnose's script
// there), the package manager's configured proxy and its logs' last lines.
const coreHelperDiagScript = `echo "@@SECTION processes"
ps -eo pid,etimes,pcpu,rss,args --sort=-pcpu 2>/dev/null | head -40 || for p in /proc/[0-9]*; do echo "${p#/proc/}"; done | head -40
echo "@@SECTION downloads"
echo "# bytes: all that lies in the package caches, the debug tree and /tmp now (every step so far, and what the image had); files: package files in the caches. The install step's \"MB downloaded\" counts only what its current package added."
(
` + coreInstallProbeScript + `
)
echo "@@SECTION resolver"
p=$(sed -n 's/^proxy=//p' /etc/dnf/dnf.conf /etc/yum.conf 2>/dev/null | head -1)
[ -n "$p" ] || p=$(sed -n 's/^Acquire::http::Proxy "\(.*\)";$/\1/p' /etc/apt/apt.conf.d/01dbcanvas-proxy 2>/dev/null | head -1)
if [ -n "$p" ]; then
  echo "# the package manager downloads through the proxy $p: the proxy resolves the repositories' names, not this client (see \"resolver (proxy)\")"
  echo "# this client's own resolver, which dnf/apt do not use for the repositories:"
else
  echo "# no proxy: the package manager resolves the repositories' names with this client's resolver:"
fi
cat /etc/resolv.conf 2>/dev/null; getent hosts repo.percona.com 2>/dev/null
echo "@@SECTION install log"
[ -n "${SINCE:-}" ] && echo "# only the lines since $SINCE UTC, when this client was built (the image's own lines are left out)"
for f in /var/log/dnf.log /var/log/dnf.librepo.log /var/log/apt/term.log /var/log/apt/history.log; do
  [ -f "$f" ] || continue
  echo "== $f"
  awk -v since="${SINCE:-}" '` + coreLogSinceAwk + `' "$f" | tail -n 40
done
exit 0`

// coreLogSinceAwk keeps a package log's lines from SINCE on (dnf's ISO stamps, apt's "Log
// started:" and "Start-Date:"); a line without a stamp goes with the one before it.
const coreLogSinceAwk = `BEGIN { keep = (since == "") }
{ t = "" }
/^[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:/ { t = substr($1, 1, 19) }
/^(Log started|Start-Date): / { t = $3 "T" $4 }
t != "" && since != "" { keep = (t >= since) }
keep`

// coreHelperProxyResolverScript is diagnose's look at name resolution where it happens when the
// client downloads through the Intranet proxy: on the Intranet node, Squid resolves
// repo.percona.com (its hosts file first, then its DNS), and its access log shows the address
// each fetch went to (HIER_DIRECT/ADDRESS). Read only.
const coreHelperProxyResolverScript = `echo "# the Intranet proxy ($PROXY, Squid on this node) resolves the repositories' names for the analysis client: /etc/hosts first, then its DNS"
h=$(grep -E '(^|[[:space:]])repo[.]percona[.]com([[:space:]]|$)' /etc/hosts 2>/dev/null)
if [ -n "$h" ]; then echo "hosts file: $h"; else echo "hosts file: no line for repo.percona.com (Squid asks DNS)"; fi
echo "DNS on the Intranet (IPv4): $(getent ahostsv4 repo.percona.com 2>/dev/null | awk '{print $1}' | sort -u | tr '\n' ' ')"
echo "DNS on the Intranet (all): $(getent ahosts repo.percona.com 2>/dev/null | awk '{print $1}' | sort -u | tr '\n' ' ')"
echo "# Squid's last fetches of repo.percona.com (time, result, URL, where it connected):"
grep -F 'repo.percona.com' /var/log/squid/access.log 2>/dev/null | tail -n 5 | awk '{print $1, $4, $7, $9}'
exit 0`

// coreHelperDiag is diagnose's answer.
type coreHelperDiag struct {
	NodeID    string            `json:"nodeId"`
	Container string            `json:"container,omitempty"`
	State     string            `json:"state"`
	Step      corePrepStep      `json:"step"`
	Proxy     string            `json:"proxy"` // "" = straight from the repositories
	Why       string            `json:"why,omitempty"`
	Warnings  []string          `json:"warnings,omitempty"`
	Install   *corePrepStep     `json:"install,omitempty"` // the running preparation's install step
	Sections  map[string]string `json:"sections,omitempty"`
	Error     string            `json:"error,omitempty"`
}

// handleCoreHelperDiagnose (GET …/nodes/{nid}/diagnose) is a read-only look into a hidden
// analysis client: what DBCanvas knows of it, the install step of each preparation in progress,
// and from the container its processes, the downloads, the resolver and the package logs' tails.
func (a *App) handleCoreHelperDiagnose(w http.ResponseWriter, r *http.Request) {
	nid := r.PathValue("nid")
	if !coreIsHelperNode(nid) {
		writeErr(w, http.StatusBadRequest, "diagnose is for a hidden analysis client (a "+coreHelperPrefix+"… node); other nodes have exec and the terminal")
		return
	}
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return
	}
	h, ok := coreHelpers.get(st.ID, nid)
	if !ok {
		writeErr(w, http.StatusNotFound, "no analysis client "+nid+" in this stack")
		return
	}
	out := coreHelperDiag{NodeID: nid, Container: h.Container, State: h.State, Step: h.Step, Proxy: h.Proxy,
		Why: h.Why, Warnings: h.Warnings}
	if h.ContainerID != "" {
		for name := range h.Cores {
			if s := corePrepSnapshot(h.ContainerID, coreClientPath(name)); s != nil {
				if x := s.step(corePrepInstall); x != nil && (out.Install == nil || x.State == "running") {
					c := *x
					out.Install = &c
				}
			}
		}
		eng := coreHelperEng(a)
		ctx, cancel := context.WithTimeout(withEngine(r.Context(), eng), 30*time.Second)
		defer cancel()
		var env []string
		if !h.Created.IsZero() {
			// the install log from this client's build on: the image's own dnf.log is older
			env = []string{"SINCE=" + h.Created.UTC().Add(-time.Minute).Format("2006-01-02T15:04:05")}
		}
		res, err := eng.Exec(ctx, h.ContainerID, []string{"sh", "-c", coreHelperDiagScript}, env)
		if err != nil {
			out.Error = "the client did not answer: " + err.Error()
		} else {
			out.Sections = splitDiagSections(res.Stdout)
		}
		if h.Proxy != "" {
			if out.Sections == nil {
				out.Sections = map[string]string{}
			}
			out.Sections["resolver (proxy)"] = a.coreHelperProxyResolver(ctx, eng, st, h.Proxy)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// coreHelperProxyResolver asks the Intranet node how it resolves the repository's name (the
// Intranet runs on Docker, as the hidden client does).
func (a *App) coreHelperProxyResolver(ctx context.Context, eng Engine, st Stack, proxy string) string {
	dep, has := a.stackIntranetDep(st)
	if !has || dep.ContainerID == "" || dep.State != DeployRunning {
		return "# the client downloads through the proxy " + proxy + ", which resolves the repositories' names; the stack's Intranet is not running, so it cannot be asked"
	}
	res, err := eng.Exec(ctx, dep.ContainerID, []string{"sh", "-c", coreHelperProxyResolverScript}, []string{"PROXY=" + proxy})
	if err != nil {
		return "# the client downloads through the proxy " + proxy + ", which resolves the repositories' names; the Intranet did not answer: " + err.Error()
	}
	return strings.TrimRight(res.Stdout, "\n")
}

// splitDiagSections splits "@@SECTION name" blocks.
func splitDiagSections(s string) map[string]string {
	m := map[string]string{}
	cur := ""
	var b strings.Builder
	flush := func() {
		if cur != "" {
			m[cur] = strings.TrimRight(b.String(), "\n")
		}
		b.Reset()
	}
	for _, ln := range strings.Split(s, "\n") {
		if name, ok := strings.CutPrefix(ln, "@@SECTION "); ok {
			flush()
			cur = strings.TrimSpace(name)
			continue
		}
		b.WriteString(ln + "\n")
	}
	flush()
	return m
}
