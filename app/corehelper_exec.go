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
	var in designNode
	for _, n := range buildDoc(st).Nodes {
		if n.Type == "intranet" {
			in = n
			break
		}
	}
	if in.ID == "" || a.store == nil {
		return coreHelperNetInfo{}, ""
	}
	dep, err := a.store.GetDeployment(st.ID, in.ID)
	if err != nil || dep.ContainerID == "" || dep.State != DeployRunning {
		return coreHelperNetInfo{}, "the stack's Intranet is not running: the analysis client downloads its packages straight from the repositories, not through the Intranet proxy"
	}
	ip, err := eng.ContainerIP(ctx, dep.ContainerID, networkName(st.ID))
	if err != nil || ip == "" {
		return coreHelperNetInfo{}, "the stack's Intranet has no address on the stack network: the analysis client downloads its packages straight from the repositories"
	}
	return coreHelperNetInfo{intranetIP: ip, domain: envOr("DOMAIN", "example.net"), proxy: lcProxyURL(true)}, ""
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
(
` + coreInstallProbeScript + `
)
echo "@@SECTION resolver"
cat /etc/resolv.conf 2>/dev/null; getent hosts repo.percona.com 2>/dev/null
echo "@@SECTION install log"
for f in /var/log/dnf.log /var/log/dnf.librepo.log /var/log/apt/term.log /var/log/apt/history.log; do
  [ -f "$f" ] && { echo "== $f"; tail -n 40 "$f"; }
done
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
		res, err := eng.Exec(ctx, h.ContainerID, []string{"sh", "-c", coreHelperDiagScript}, nil)
		if err != nil {
			out.Error = "the client did not answer: " + err.Error()
		} else {
			out.Sections = splitDiagSections(res.Stdout)
		}
	}
	writeJSON(w, http.StatusOK, out)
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
