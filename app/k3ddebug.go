package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// k3ddebug.go — run a K3D cluster's operator under Delve, with the debugger's port published to
// the host so an IDE can attach to it.
//
// This turns the operator from a black box into something you can step through: put a breakpoint
// in Reconcile, annotate the custom resource, and watch the reconcile loop run against a real
// cluster. Three things have to happen for that,
// of which only the last needs the cluster to be created with it: opdmake.go does the first two on
// a cluster that is running already.
//
//  1. A debug build. The release image's binary is compiled with the optimiser on and its symbol
//     table stripped (-w -s); Delve can attach to it but not usefully step through it — inlined
//     frames vanish and locals read "optimized out". So the tag's source — the very tarball the
//     frame already downloads for bundle.yaml and cr.yaml — is compiled again with
//     `-gcflags=all=-N -l`, next to a dlv built by the same toolchain.
//
//  2. Getting the two binaries into the pod. Deliberately NOT by building an image: DBCanvas has
//     no image build (docker.go pulls, it does not build), and a locally built image then has to
//     be imported into every k3s node and kept in step with the cluster's platform. Instead the two
//     binaries are dropped into /opt/dbcanvas-debug on each k3s node *container* and
//     mounted into the operator pod as a hostPath — kubelet runs inside that container, so its
//     idea of "the host" is the node container's own filesystem.
//
//     Keeping the **stock image** on the pod is not just tidiness. The operator resolves the image
//     for the init containers it injects into every database pod from its own pod's image
//     (k8s.GetInitImage, which falls back to the operator container's image). Run it from a
//     locally built image and every database pod tries to pull that name and fails — which is why
//     the hand-rolled recipe for this needs `spec.initContainer.image` pinned in cr.yaml. Leaving
//     the image alone means the CR needs no change at all, and the *only* difference between a
//     debug deploy and a normal one is the container's command.
//
//  3. Reaching Delve from the IDE. `kubectl port-forward` is the usual answer, but it is a
//     foreground command the user has to keep alive. DBCanvas is already the thing that creates
//     the cluster, so the port is published properly instead: a NodePort Service in front of the
//     operator pod, and `--port <bind>:<host>:30400@server:0` on `k3d cluster create` — which k3d
//     accepts only at create time (a running cluster's published ports cannot be changed except by
//     `k3d cluster edit --port-add`, which only targets the load balancer). The IDE then attaches
//     to 127.0.0.1:40000 on the host with nothing left running in a terminal. From inside the
//     stack the same listener is <server FQDN>:30400.
//
// Delve is left with `--continue`, so the operator runs normally until a breakpoint is set — a
// deploy with the debugger on still produces a working cluster if nobody ever attaches.

const (
	// Where the debug binaries live on each k3s node container, and where the operator pod sees
	// them. The node path's basename is the tar entry GetArchiveStream produces, so the two
	// constants below are not independent — see opdBuildRun.
	k3dDebugNodeDir  = "/opt/dbcanvas-debug"
	k3dDebugPodMount = "/dbcanvas-debug"
	// Delve's listener inside the pod, the NodePort that fronts it, and the host port published
	// to the machine running the IDE. The NodePort must sit in Kubernetes' service-node-port
	// range (30000–32767), which is why it is not simply 40000 as well.
	k3dDebugPort     = 40000
	k3dDebugNodePort = 30400
	k3dDebugHostDflt = 40000
	// Resource limits for the debug container. bundle.yaml ships 200m CPU / 500Mi, which is
	// generous for the operator and much too tight for Delve on top of it: it reads the whole
	// (unstripped, un-inlined) binary's DWARF into memory, and a 200m ceiling makes every step
	// crawl. Requests are left alone, so scheduling is unchanged.
	k3dDebugCPULimit = "2"
	k3dDebugMemLimit = "2Gi"
	// The watchdog sidecar that heals the debugger's state when a session ends — see
	// k3dDebugWatchdogScript. Its poll interval is the worst case the operator can stay frozen
	// after an IDE disconnects.
	k3dDebugWatchdog     = "dbcanvas-debug-watchdog"
	k3dDebugWatchdogTick = 10
	// The Go module and build caches, kept in named volumes so the second debug deploy does not
	// download the operator's (very large) dependency tree again.
	k3dDebugModCache   = "dbcanvas-go-mod"
	k3dDebugBuildCache = "dbcanvas-go-build"
)

// k3dDebugProfile is everything about putting one operator under Delve that is *not* the same for
// all of them. Everything else here — the build, the drop, the watchdog, the NodePort, the whole
// session layer — is operator-agnostic, so a fifth operator is a profile and a preset list.
//
// The fields are the ways the four Percona operators differ. Every one of them fails *silently* if
// guessed, which is why each was checked against a live cluster of that operator:
//
//   - **Container.** The strategic-merge patch keys containers by name, so a wrong name silently
//     *adds* a container instead of patching the operator's. Three of the four name it after the
//     Deployment; percona-server-mysql-operator calls it `manager` and percona-postgresql-operator
//     calls it `operator`.
//   - **Pkg.** The main package. Three build from ./cmd/manager; the PostgreSQL operator is a fork
//     of Crunchy's and keeps its ./cmd/postgres-operator.
//   - **CGO.** Only the PostgreSQL operator needs it, and it needs it absolutely — see its entry.
//   - **Env.** Leader election has to be off: the manager renews a lease every few seconds and
//     *exits* when it cannot, which a process sitting at a breakpoint cannot do. Each operator
//     names its own variable. The *other* way it is turned off — a `--leader-elect` flag — is not
//     a field here at all, because whether that flag exists is a property of the release rather
//     than of the operator: see k3dDebugLeaderElectFlag.
type k3dDebugProfile struct {
	Container string      // the container in the operator Deployment — bundle.yaml's own name for it
	Pkg       string      // the main package to build, relative to the module root
	CGO       bool        // the operator does not compile with CGO_ENABLED=0
	Env       [][2]string // environment the debug container needs
}

// k3dDebugProfiles is the registry: an operator with a profile here is one the debugger is wired
// up for. Each was tried on a live cluster before it was added — the failure modes (a container
// patched into existence beside the real one, a Service selecting nothing, a manager that exits
// mid-session) all look like a broken debugger rather than a missing one.
var k3dDebugProfiles = map[string]k3dDebugProfile{
	// PXC reads this variable from 1.20.0 onwards; 1.19.0 and earlier take the flag instead and
	// ignore it, which is why the flag is detected rather than assumed.
	"pxc": {
		Container: "percona-xtradb-cluster-operator",
		Pkg:       "./cmd/manager",
		Env:       [][2]string{{"PXCO_LEADER_ELECTION_ENABLED", "false"}},
	},
	// PS takes the flag, and from 1.3.0 also a variable that wins over it, which its bundle sets to
	// true. PSMDB takes only the flag, which defaults to true in code with nothing in bundle.yaml
	// to say so.
	"ps": {
		Container: "manager",
		Pkg:       "./cmd/manager",
		Env:       [][2]string{{"PSO_LEADER_ELECTION_ENABLED", "false"}},
	},
	"psmdb": {
		Container: "percona-server-mongodb-operator",
		Pkg:       "./cmd/manager",
	},
	// The PostgreSQL operator is the only one that will not compile with cgo off: it parses SQL
	// with pg_query_go, which wraps PostgreSQL's own C parser, and a CGO_ENABLED=0 build fails on
	// `undefined: pg_query.Parse`. Its own Dockerfile builds it with CGO_ENABLED=1 for the same
	// reason. The binary is then dynamically linked against glibc, which its ubi-minimal image
	// has — verified by running the built binary inside the released image.
	"pg": {
		Container: "operator",
		Pkg:       "./cmd/postgres-operator",
		CGO:       true,
		Env:       [][2]string{{"PGO_CONTROLLER_LEADER_ELECTION_ENABLED", "false"}},
	},
}

// k3dDebuggableOperator reports whether this operator's debug build is wired up, i.e. whether it
// has a profile. The two community PostgreSQL operators never will from here: they are installed
// from a Helm chart rather than unpacked from a release tarball, so there is no source tree to
// compile or to read line numbers out of.
func k3dDebuggableOperator(op string) bool {
	_, ok := k3dDebugProfiles[strings.TrimSpace(op)]
	return ok
}

// k3dDebugOn reports whether this frame asked for its operator to run under Delve. A frame that
// asks for it against an operator it is not wired up for is ignored here and flagged by
// k3dFrameIssues, rather than failing the deploy over a debugger.
func k3dDebugOn(f designFrame) bool {
	return f.K3DDebug && k3dDebuggableOperator(f.K3DOperator)
}

// k3dDebugHostPort is the host port Delve is published on. Fixed rather than auto-assigned on
// purpose: it goes into the IDE's launch.json, where a port that changes on every redeploy is
// worse than one that occasionally collides (and a collision is caught before the cluster is
// created — see provisionK3DFrame).
func k3dDebugHostPort(f designFrame) int {
	if p := f.K3DDebugPort; p > 0 && p < 65536 {
		return p
	}
	return k3dDebugHostDflt
}

// k3dDebugPublishes reports whether this frame wants Delve's port on the host. That is only for
// an external IDE: DBCanvas's own Operator Debugger dials the NodePort over the stack network, so
// a frame debugged from the app alone need not claim a host port at all — which matters because
// the port is fixed, and two debug frames would otherwise collide.
func k3dDebugPublishes(f designFrame) bool { return !f.K3DDebugNoPublish }

// k3dDebugCreateArgs are the `k3d cluster create` flags that publish the NodePort to the host,
// or nothing at all when the frame asked not to publish it.
//
// Bound to CONTAINER_BIND_IP like every other port DBCanvas publishes (default 127.0.0.1, i.e.
// loopback only — a debugger port is a remote-code-execution endpoint by design, and has no
// business on the LAN).
func k3dDebugCreateArgs(f designFrame) []string {
	if !k3dDebugPublishes(f) {
		return nil
	}
	return []string{"--port", fmt.Sprintf("%s:%d:%d/tcp@server:0",
		envOr("CONTAINER_BIND_IP", "127.0.0.1"), k3dDebugHostPort(f), k3dDebugNodePort)}
}

// k3dDebugBuildDir is where the operator source is compiled inside the builder container. It
// matches the path the operator's own build/Dockerfile uses, so the paths recorded in the binary's
// DWARF are the ones upstream's builds produce — and the launch.json this generates maps them back
// to a local clone with one substitutePath entry.
func k3dDebugBuildDir(op string) string {
	repo, ok := k3dOperatorRepos[op]
	if !ok {
		return ""
	}
	return "/go/src/github.com/percona/" + repo
}

// ---------------------------------------------------------------- install

// k3dInstallDebugger builds the debug binaries, drops them on every node, and patches the operator
// Deployment to run under Delve.
//
// Called after bundle.yaml (the Deployment has to exist to be patched) and before cr.yaml, so a
// breakpoint set while the deploy is still running catches the cluster's very first reconcile.
//
// It never fails the deploy. An operator that could not be put under a debugger is still a working
// operator, and a failed rollout is undone rather than left half-applied; what went wrong is
// written to the node's log and recorded in the config the panel renders.
func (a *App) k3dInstallDebugger(ctx context.Context, st Stack, frame designFrame, deployment string,
	tarball []byte, serverID string, cfg *k3dConfig, pr *pxcProg) {
	// DebugPort is what the panel offers an IDE; zero says "not published to the host", which
	// is a different thing from "not debuggable" — the in-app debugger works either way.
	if k3dDebugPublishes(frame) {
		cfg.DebugPort = k3dDebugHostPort(frame)
	}
	cfg.DebugNodePort = k3dDebugNodePort
	cfg.DebugBuildDir = k3dDebugBuildDir(cfg.Operator)
	cfg.DebugGOARCH = k3dDebugGOARCH()
	if err := a.k3dDebugInstall(ctx, st, deployment, tarball, serverID, cfg, pr); err != nil {
		cfg.DebugStatus = "not attached: " + err.Error()
		pr.logln("the operator is NOT running under Delve: " + err.Error())
		return
	}
	cfg.DebugStatus = "listening"
}

func (a *App) k3dDebugInstall(ctx context.Context, st Stack, deployment string, tarball []byte,
	serverID string, cfg *k3dConfig, pr opdProg) error {
	pr.phase("Building the debug operator", 77)
	b, release, err := a.opdBuildFor(ctx, st, tarball, cfg, pr)
	if err != nil {
		return err
	}
	defer release()

	pr.phase("Installing the debugger on the nodes", 79)
	nodes, err := a.opdK3DNodes(ctx, cfg)
	if err != nil {
		return err
	}
	if err := a.opdDropBinaries(ctx, b, nodes, pr); err != nil {
		return err
	}
	a.opdDropSources(ctx, b, serverID, pr)

	pr.phase("Restarting the operator under Delve", 80)
	op, err := a.opdReadDeployment(ctx, serverID, cfg.Namespace, deployment)
	if err != nil {
		return err
	}
	if err := a.k3dDebugPatch(ctx, serverID, op, k3dDebugOpArgs(tarball, cfg, pr), pr); err != nil {
		return err
	}
	where := "the Operator Debugger page, or any node's FQDN on :" + strconv.Itoa(k3dDebugNodePort) + " from inside the stack"
	if cfg.DebugPort > 0 {
		where = "an IDE on " + envOr("CONTAINER_BIND_IP", "127.0.0.1") + ":" + strconv.Itoa(cfg.DebugPort) + ", " + where
	}
	pr.logln("the operator runs under Delve — debug it from " + where)
	return nil
}

// k3dDebugOpArgs are the arguments the debugged operator needs beyond its own.
//
// Whether this release takes `--leader-elect` is read out of its own source, not assumed: see
// k3dDebugLeaderElectFlag for what setting only the environment variable costs.
func k3dDebugOpArgs(tarball []byte, cfg *k3dConfig, pr opdProg) []string {
	prof, ok := k3dDebugProfiles[cfg.Operator]
	if ok && k3dDebugLeaderElectFlag(tarball, fmt.Sprintf("%s-%s", k3dOperatorRepos[cfg.Operator], cfg.OperatorVer), prof.Pkg) {
		pr.logln("this release takes --leader-elect, so it is passed to the operator explicitly")
		return []string{"--leader-elect=false"}
	}
	return nil
}

// ---------------------------------------------------------------- the build

// k3dDebugGoVersion is the golang image tag to build with: the major.minor of the module's own go
// directive, so the operator is compiled by the toolchain it was written for.
//
// The go.mod has to be addressed by its full path in the tarball. Matching on the suffix alone
// (what tarFile does) finds .github/linters/go.mod first — it sorts ahead of the root one, and it
// is a linter stub whose go directive means nothing.
func k3dDebugGoVersion(tarball []byte, srcDir string) (string, error) {
	mod, err := tarFile(tarball, srcDir+"/go.mod")
	if err != nil {
		return "", fmt.Errorf("read go.mod from the operator source: %w", err)
	}
	for _, ln := range strings.Split(string(mod), "\n") {
		ln = strings.TrimSpace(ln)
		if !strings.HasPrefix(ln, "go ") {
			continue
		}
		v := strings.TrimSpace(strings.TrimPrefix(ln, "go "))
		parts := strings.Split(v, ".")
		if len(parts) < 2 {
			continue
		}
		return parts[0] + "." + parts[1], nil
	}
	return "", fmt.Errorf("no go directive in %s/go.mod", srcDir)
}

// k3dDebugLeaderElectFlag reports whether this release's manager registers a `leader-elect`
// command-line flag, by reading its main package out of the source tarball.
//
// Asked rather than tabulated because the answer is per *release*, not per operator, and getting
// it wrong is silent. PXC 1.19.0 takes `--leader-elect` (default true) and knows nothing about
// PXCO_LEADER_ELECTION_ENABLED; 1.20.0 dropped the flag and reads that variable instead. Set only
// the variable on 1.19.0 and the operator still elects — and then *exits* the first time a
// breakpoint keeps it from renewing its lease, with the pod still Running because the container's
// process is dlv, not the operator. Nothing fails, the cluster simply stops being reconciled.
//
// The env var is set either way: a release that does not read it ignores it. The flag is the part
// that must not be passed to a binary that does not define one, since Go's flag package treats an
// unknown flag as fatal.
func k3dDebugLeaderElectFlag(tarball []byte, srcDir, pkg string) bool {
	dir := srcDir + "/" + strings.TrimPrefix(strings.TrimSuffix(pkg, "/"), "./") + "/"
	tr := tar.NewReader(bytes.NewReader(tarball))
	for {
		h, err := tr.Next()
		if err != nil {
			return false
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		name := strings.TrimPrefix(h.Name, "./")
		if !strings.HasPrefix(name, dir) || !strings.HasSuffix(name, ".go") ||
			strings.HasSuffix(name, "_test.go") {
			continue
		}
		body, err := io.ReadAll(io.LimitReader(tr, 4<<20))
		if err == nil && bytes.Contains(body, []byte(`"leader-elect"`)) {
			return true
		}
	}
}

// k3dDebugGOARCH is the cluster's architecture, as Go spells it. k8sPlatform is "linux/amd64" or
// "linux/arm64" — the k3s nodes' platform, which is not necessarily the daemon's.
func k3dDebugGOARCH() string {
	p := k8sPlatform()
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// k3dDebugTail keeps the last few lines of a failed build's output — a Go build error's useful
// part is at the end, and the whole log does not belong in a progress line.
func k3dDebugTail(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > 8 {
		lines = lines[len(lines)-8:]
	}
	return strings.Join(lines, "; ")
}

// ---------------------------------------------------------------- the patch

// k3dDebugPatch swaps the operator's command for Delve and publishes its port.
//
// The patch is strategic-merge, so every list it touches merges by the key Kubernetes defines for
// it (containers by name, env by name, ports by containerPort, volumes by name, volumeMounts by
// mountPath) — nothing the bundle set is replaced wholesale.
//
// What each piece is for:
//
//   - livenessProbe: null. The probe hits the operator's own /metrics. Halt at a breakpoint and
//     it stops answering, and kubelet kills the pod out from under the debugger within 30s.
//   - PXCO_LEADER_ELECTION_ENABLED=false. The manager renews its lease every 10s and *exits* when
//     it cannot; a paused process cannot, so the second breakpoint you sit on would end the
//     session. There is exactly one operator here, so the lease buys nothing.
//   - SYS_PTRACE. Delve ptraces the process it exec'd. That is a child of the same uid, which
//     Yama normally permits, but the capability costs nothing and removes the question.
//   - --only-same-user=false. Delve otherwise refuses any connection it cannot prove came from the
//     user that started it, which it can only do for loopback peers. That is why the usual recipe
//     works through `kubectl port-forward` (the connection arrives from inside the pod's own
//     netns) and would silently refuse the NodePort, where kube-proxy hands it the node's address.
//   - --continue. The operator runs immediately instead of waiting for a client, so the deploy
//     finishes and the cluster comes up whether or not anyone ever attaches.
//
// The pod's settings before the patch are kept in an annotation of the Deployment (opdDebugPatch),
// which is what Back to the release build restores. The Service comes first: a NodePort that is
// taken then costs nothing, where after the restart it would have to be undone.
func (a *App) k3dDebugPatch(ctx context.Context, serverID string, op opdOperatorDeploy, opArgs []string, pr opdProg) error {
	patch, err := opdDebugPatch(op, opArgs)
	if err != nil {
		return err
	}
	if err := a.kubectlApply(ctx, serverID, op.Namespace, k3dDebugServiceFor(op.Name, op.Selector)); err != nil {
		return fmt.Errorf("publish the Delve port: %w", err)
	}
	undo := func() {
		a.kubectl(ctx, serverID, "-n", op.Namespace, "delete", "service", op.Name+"-delve", "--ignore-not-found")
	}
	if _, err := a.kubectl(ctx, serverID, "-n", op.Namespace, "patch", "deployment/"+op.Name,
		"--type=strategic", "-p", patch); err != nil {
		undo()
		return fmt.Errorf("patch the operator deployment: %w", err)
	}
	if _, err := a.kubectl(ctx, serverID, "-n", op.Namespace, "rollout", "status",
		"deployment/"+op.Name, "--timeout=300s"); err != nil {
		// A half-applied debugger leaves no operator at all, which is worse than no debugger.
		// The shipped pod spec goes back, and is waited for, so the cluster still gets built.
		pr.logln("the debug rollout did not come up: putting the operator back to its release build")
		undo()
		if uerr := a.opdRestoreRelease(ctx, serverID, op.Namespace, op.Name, pr); uerr != nil {
			pr.logln(uerr.Error())
		}
		return fmt.Errorf("the operator did not restart under Delve: %w", err)
	}

	// Delve prints its listener as its very first line. Reading it back is the one cheap proof
	// that the debugger is actually up rather than merely rolled out.
	//
	// Two details, both found the hard way. `logs deployment/...` picks an arbitrary pod out of
	// the label selector, and the one being replaced is still Running (Terminating is not a
	// phase) for seconds after the rollout completes, so the newest pod is named explicitly.
	// And the line is at the *head* of the log, under everything the operator has said since,
	// which is why this reads the first few KiB rather than a --tail.
	if pod, err := a.kubectl(ctx, serverID, "-n", op.Namespace, "get", "pods", "-l", opdSelector(op.Selector),
		"--sort-by=.metadata.creationTimestamp",
		"-o", "jsonpath={.items[-1:].metadata.name}"); err == nil && strings.TrimSpace(pod) != "" {
		out, _ := a.kubectl(ctx, serverID, "-n", op.Namespace, "logs", strings.TrimSpace(pod), "-c", op.Container, "--limit-bytes=4096")
		for _, ln := range strings.Split(out, "\n") {
			if strings.Contains(ln, "API server listening at") {
				pr.logln("delve: " + strings.TrimSpace(ln))
				break
			}
		}
	}
	return nil
}

// k3dDebugWatchdogScript is the sidecar that makes the debugger safe to walk away from.
//
// The problem it solves is not hypothetical — it is what makes a hand-rolled Delve setup so
// unpleasant, and Delve documents it as a known gap (service/dap/server.go, onDisconnectRequest:
// "The target is left in whatever state it is already in ... TODO(polina): should we always issue
// a continue here"). Two things survive an IDE disconnecting:
//
//  1. **The breakpoints.** They stay armed on the server. The next reconcile hits one with nobody
//     attached, and the operator freezes — no probe fires, nothing is logged, the cluster simply
//     stops being reconciled. Reproduced live: a normal VS Code session, ended normally, and the
//     operator was halted 6 seconds later.
//  2. **A halted process.** Disconnect while paused at a breakpoint and it never resumes.
//
// And on the *next* attach the stale breakpoint makes Delve answer setBreakpoints with
// "Breakpoint exists at ...", which the IDE renders as an unverified (hollow) breakpoint — the
// debugger looks broken when it is the leftovers that are in the way.
//
// The fix needs two facts Delve does not report, and the kernel reports both:
//
//   - **Is anyone attached?** The sidecar shares the pod's network namespace, so an ESTABLISHED
//     (state 01) socket on Delve's port in /proc/net/tcp6 is an attached client. A client that has
//     gone leaves the socket in CLOSE_WAIT (08), which correctly does not count.
//   - **Is the operator actually halted?** Delve stops its debuggee with ptrace, so the process
//     sits in state `t` (tracing stop) in /proc/<pid>/stat — verified live on a frozen operator,
//     where dlv itself was `S` and the operator it had exec'd was `t`. Seeing it needs
//     shareProcessNamespace on the pod, which is why the patch sets it.
//
// Acting on the *condition* rather than on session bookkeeping is what makes this reliable: an
// earlier version watched for a client appearing and then leaving, and missed short sessions
// entirely (it polls every 10s; a session can start and end between two ticks, and the operator
// then stays frozen forever — reproduced). Halted-and-unattached is the thing that is actually
// wrong, and it is true whether or not the watchdog saw the session that caused it. In the
// ordinary case — a cluster nobody is debugging — both checks are a few /proc reads and no
// connection at all.
//
// Clearing rather than keeping the breakpoints is deliberate: an IDE re-sends its breakpoints on
// every attach, so nothing is lost, and the next session starts against a clean server — which is
// also what stops the second attach from showing an unverified breakpoint.
//
// It also looks after an operator that ended by itself (a panic, a lost lease). Delve stays behind
// without a process, so the container looks healthy and nothing restarts it: the watchdog ends
// Delve, and the kubelet starts both again. The same goes for a Delve that hangs: it cannot be asked to
// let the operator go, and the operator cannot run without it. Every thread is looked at: Delve that hung
// before it saw a breakpoint leaves only the one that hit it standing, and its pass with it.
const k3dDebugWatchdogScript = `BIN=%s
DLV=%s/dlv
attached() {
  awk -v p=":%s$" '$2 ~ p && $4 == "01" { f=1 } END { exit(f?0:1) }' /proc/net/tcp6 /proc/net/tcp 2>/dev/null
}
halted() {
  for d in /proc/[0-9]*; do
    [ -r "$d/cmdline" ] || continue
    case "$(tr '\0' ' ' < "$d/cmdline")" in
      "$BIN "*) ;;
      *) continue ;;
    esac
    awk '{ s = $0; sub(/^.*\) /, "", s); if (substr(s, 1, 1) == "t") f = 1 } END { exit(f?0:1) }' "$d"/task/*/stat 2>/dev/null && return 0
  done
  return 1
}
pids() {
  for d in /proc/[0-9]*; do
    [ -r "$d/cmdline" ] || continue
    case "$(tr '\0' ' ' < "$d/cmdline")" in "$1 "*) echo "${d#/proc/}" ;; esac
  done
}
gone=0
echo "dbcanvas debug watchdog: nothing to do unless the operator is halted with no debugger on :%d"
while :; do
  sleep %d
  if [ -n "$(pids "$BIN")" ]; then gone=0; else gone=$((gone+1)); fi
  attached && continue
  if [ $gone -ge 3 ]; then
    gone=0
    echo "the operator has ended and only its debugger is left: ending that too, so that the pod starts both again"
    for p in $(pids "$DLV exec"); do kill "$p" 2>/dev/null; done
    continue
  fi
  halted || continue
  printf 'clearall\nexit -c\nn\n' | timeout -k 5 45 $DLV connect 127.0.0.1:%d >/dev/null 2>&1
  if [ $? -ge 124 ]; then
    echo "the operator was halted and its debugger does not answer: ending the debugger, so that the pod starts both again"
    for p in $(pids "$DLV exec"); do kill -9 "$p" 2>/dev/null; done
    continue
  fi
  echo "the operator was halted at a breakpoint with no debugger attached: cleared the leftover breakpoints and resumed it"
done
`

// k3dDebugWatchdogSh renders the watchdog for this operator. /proc/net/tcp holds ports in
// upper-case hex, which is what the socket scan matches on.
func k3dDebugWatchdogSh(deployment string) string {
	return fmt.Sprintf(k3dDebugWatchdogScript,
		k3dDebugPodMount+"/"+deployment, k3dDebugPodMount, fmt.Sprintf("%04X", k3dDebugPort),
		k3dDebugPort, k3dDebugWatchdogTick, k3dDebugPort)
}

// k3dDebugPatchJSON is the strategic-merge patch itself, kept separate from the kubectl call so
// its shape can be asserted without a cluster.
//
// deployment names the *binary* on the hostPath (the build writes it under the repo's name, which
// is also the Deployment's); prof.Container names the container the patch merges into, which is
// not always the same string. opArgs are handed to the operator rather than to dlv, behind the
// `--` separator. Both probes are nulled: liveness because kubelet kills a pod whose
// probe stops answering at a breakpoint, readiness because an unready pod is dropped from the
// Delve Service's endpoints — which takes the debugger down at exactly the moment it is being
// used. PXC ships no readiness probe and never noticed; PS and PSMDB both do.
//
// readOnlyRootFilesystem is turned off for the same class of reason: the PostgreSQL operator ships
// it on, and Delve is not a program that was written to run without a writable /tmp.
func k3dDebugPatchJSON(deployment, image string, prof k3dDebugProfile, opArgs []string) string {
	args := []string{"exec", k3dDebugPodMount + "/" + deployment, "--headless",
		fmt.Sprintf("--listen=:%d", k3dDebugPort), "--api-version=2", "--accept-multiclient",
		"--only-same-user=false", "--check-go-version=false", "--continue"}
	// dlv's own flags stop at `--`; everything after it is the debuggee's own argv.
	if len(opArgs) > 0 {
		args = append(append(args, "--"), opArgs...)
	}
	argsJSON, _ := json.Marshal(args)
	env := []map[string]string{}
	for _, kv := range prof.Env {
		env = append(env, map[string]string{"name": kv[0], "value": kv[1]})
	}
	envJSON, _ := json.Marshal(env)
	return fmt.Sprintf(`{"spec":{"template":{"spec":{
"shareProcessNamespace":true,
"volumes":[{"name":"dbcanvas-debug","hostPath":{"path":%q,"type":"Directory"}}],
"containers":[{"name":%q,
"command":["%s/dlv"],
"args":%s,
"volumeMounts":[{"name":"dbcanvas-debug","mountPath":%q,"readOnly":true}],
"ports":[{"name":"delve","containerPort":%d,"protocol":"TCP"}],
"env":%s,
"livenessProbe":null,
"readinessProbe":null,
"resources":{"limits":{"cpu":%q,"memory":%q}},
"securityContext":{"readOnlyRootFilesystem":false,"capabilities":{"add":["SYS_PTRACE"]}}},
{"name":%q,
"image":%q,
"command":["sh","-c",%s],
"volumeMounts":[{"name":"dbcanvas-debug","mountPath":%q,"readOnly":true}],
"resources":{"requests":{"cpu":"10m","memory":"16Mi"},"limits":{"cpu":"100m","memory":"64Mi"}}}]}}}}`,
		k3dDebugNodeDir, prof.Container,
		k3dDebugPodMount, argsJSON,
		k3dDebugPodMount, k3dDebugPort, envJSON, k3dDebugCPULimit, k3dDebugMemLimit,
		k3dDebugWatchdog, image, strconv.Quote(k3dDebugWatchdogSh(deployment)), k3dDebugPodMount)
}

// k3dDebugService fronts Delve with a NodePort, which is the half of the published port that lives
// inside Kubernetes: k3d maps the host port onto the server node's :30400, and this is what
// answers there.
//
// The selector is the *one* label all four operators put on their pod:
// `app.kubernetes.io/name: <deployment>`. PXC, PSMDB and PG also carry component/instance/part-of
// and the original version selected on three of them — but percona-server-mysql-operator labels
// its pod with that one alone, and a selector it does not match produces a Service with no
// endpoints and a debugger that simply never answers. The label is still specific: the databases
// these operators create label their own pods by role (`mysql`, `haproxy`, `mongod`), never with
// the operator's name.
//
// publishNotReadyAddresses keeps the endpoint even if the pod goes NotReady. The patch removes the
// operator's readiness probe for exactly that reason, so this is belt and braces — but the failure
// it guards against (a debugger that disappears the moment the operator is halted) is one nobody
// would think to look for.
func k3dDebugService(deployment string) []byte {
	return k3dDebugServiceFor(deployment, map[string]string{"app.kubernetes.io/name": deployment})
}

// k3dDebugServiceFor is the same in front of a Deployment that may be named and labelled by somebody
// else (a Helm release): its own selector says which pods are its.
func k3dDebugServiceFor(deployment string, selector map[string]string) []byte {
	sel, _ := json.Marshal(selector) // JSON is YAML, and keeps a value like "true" a string
	return []byte(fmt.Sprintf(`apiVersion: v1
kind: Service
metadata:
  name: %s-delve
  labels:
    app.kubernetes.io/name: %s
    dbcanvas.io/purpose: debugger
spec:
  type: NodePort
  publishNotReadyAddresses: true
  selector: %s
  ports:
    - name: delve
      protocol: TCP
      port: %d
      targetPort: %d
      nodePort: %d
`, deployment, deployment, sel, k3dDebugPort, k3dDebugPort, k3dDebugNodePort))
}
