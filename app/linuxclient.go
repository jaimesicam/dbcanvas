package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"time"
)

// Linux Client — a bare systemd host running one of dbcanvas's supported base OS
// images (the same dbcanvas-systemd:* images every other systemd node type uses),
// with nothing installed on top and no PMM monitoring wired up. It exists purely as
// a jump box / test client: join the stack's Intranet DNS and CA trust, then use the
// node's terminal to install and exercise whatever client tools are needed against
// the stack's other nodes.

// linuxClientConfig is the non-secret profile shown for a deployed Linux Client node. A client set
// up for core-dump analysis carries gdbNodeConfig too, embedded so the two halves land in one flat
// JSON object — the node panel and the analyzer read the same record.
type linuxClientConfig struct {
	Image    string `json:"image"`
	OS       string `json:"os"`
	Hostname string `json:"hostname"`
	FQDN     string `json:"fqdn"`
	UseProxy bool   `json:"useProxy"`
	// The Kubernetes client tools, as they are ON THE NODE — read back from the binaries after
	// the install rather than copied from what was requested, because the panel showing a
	// version is a claim that the tool runs. "" means it is not there. See linuxclient_k8s.go.
	KubectlVersion string `json:"kubectlVersion,omitempty"`
	HelmVersion    string `json:"helmVersion,omitempty"`
	CmctlVersion   string `json:"cmctlVersion,omitempty"`
	CfsslVersion   string `json:"cfsslVersion,omitempty"` // cfssl and cfssljson, one release
	// The Percona database clients, read back the same way. See linuxclient_db.go.
	DBClients []lcDBClient `json:"dbClients,omitempty"`
	// innodump and gcache-inspector, read back the same way. See linuxclient_files.go.
	FileTools []lcDBClient `json:"fileTools,omitempty"`
	// BigHolePort is the host port the Big Hole FTDC viewer is published on (bighole.go).
	BigHolePort int `json:"bigHolePort,omitempty"`
	gdbNodeConfig
}

// provisionLinuxClient records the deployment then boots a single bare OS host —
// no product installed, no PMM.
func (a *App) provisionLinuxClient(st Stack, n designNode, doc designDoc) {
	domain := envOr("DOMAIN", "example.net")
	host := stackHostnames(doc)[n.ID]
	if host == "" {
		host = sanitizeName(n.Label)
	}
	fqdn := fqdnOf(host, domain)
	image := pxcImage(n.OS, n.OSVersion, n.Arch)
	// CentOS 7 is pulled rather than built, and has no systemd — see linuxclient_el7.go.
	el7 := isEL7OS(n.OS)
	if el7 {
		image = el7Image()
	}

	cfg := linuxClientConfig{Image: image, OS: n.OS, Hostname: host, FQDN: fqdn, UseProxy: n.UseProxy}
	if n.GDBEnabled {
		cfg.gdbNodeConfig = gdbNodeConfig{
			Enabled: true, CoreDir: path.Clean(n.GDBCoreDir), LibDir: path.Clean(n.GDBLibDir),
			Product: gdbProductOf(n), Major: n.GDBMajor, Version: n.GDBVersion,
			Status: "pending",
		}
	}
	cfgJSON, _ := json.Marshal(cfg)
	a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, State: DeployPending, Config: cfgJSON})

	ctx, endScope := a.deployScope(st.ID, a.nodeEngine(st, n.Type))
	go func() {
		defer endScope()
		pr := a.pxcNewProg(st.ID, n.ID)
		a.store.SetDeploymentState(st.ID, n.ID, DeployProvisioning)

		pr.phase("Waiting for Intranet to be ready", 10)
		_, intranetIP, werr := a.waitIntranet(ctx, st.ID, doc, deployTimeout())
		if werr != nil {
			pr.fail("%v", werr)
			return
		}

		if el7 {
			pr.phase("Pulling "+image, 20)
			if err := a.engCtx(ctx).EnsureImage(ctx, el7ImageRepo, el7ImageTag, nodePlatform(n)); err != nil {
				pr.fail("pull %s: %v", image, err)
				return
			}
		}

		pr.phase("Creating container", 30)
		name := containerName(st.ID, n.ID)
		if cid, ok, _ := a.engCtx(ctx).ContainerByName(ctx, name); ok {
			a.engCtx(ctx).ContainerRemove(ctx, cid)
		}
		spec := ContainerSpec{
			Name: name, Image: image, Hostname: host, Privileged: true,
			Network: networkName(st.ID), Aliases: []string{host},
			DNS: []string{intranetIP}, DNSSearch: []string{domain},
		}
		if el7 {
			spec.Cmd, spec.Platform = el7Cmd, nodePlatform(n)
		}
		if cfg.gdbNodeConfig.Enabled {
			// Probe the two host directories *before* creating the node. Docker resolves a bind
			// source on the daemon's side and creates a missing one as an empty directory rather
			// than failing, so a typo here otherwise produces a node that comes up perfectly and
			// an analyzer that says the core directory is empty — with nothing in any log to say
			// the path was wrong. See gdbProbeMounts.
			pr.phase("Checking the mounted paths", 35)
			binName := gdbBinaryNameOf(cfg.gdbNodeConfig.Product)
			cores, libs, binaries, err := a.gdbProbeMounts(ctx, image, cfg.CoreDir, cfg.LibDir, binName)
			if err != nil {
				pr.fail("check the mounted paths: %v", err)
				return
			}
			if cores == 0 {
				pr.fail("%s holds no files on the Docker host — check that the core dumps are there and readable", cfg.CoreDir)
				return
			}
			if libs == 0 {
				pr.logln("warning: " + cfg.LibDir + " holds no shared libraries — gdb will fall back to this node's own, which are not the ones the crashed process had")
			}
			// The recipe copies the server binary (mysqld, postgres, mongod, valkey-server) into
			// that directory alongside everything `ldd` named for it. When it is there, it is the
			// binary that crashed and gdb reads it in preference to the installed package's — no
			// version guess can be wrong about the actual bytes.
			if binaries == 0 {
				pr.logln("note: no " + binName + " in " + cfg.LibDir + " — the installed package's binary will be used instead, so the version picked here has to be exactly the one that crashed")
			}
			pr.logln(fmt.Sprintf("mounting %s (%d file(s)) and %s (%d library file(s), %d %s), both read-only",
				cfg.CoreDir, cores, cfg.LibDir, libs, binaries, binName))
			spec.Binds = append(spec.Binds, gdbBinds(cfg.CoreDir, cfg.LibDir)...)
		}
		applyVMSize(&spec, n.limits())
		bigHole := n.BigHole && !el7 // nginx runs as a service; CentOS 7 has no systemd (validation says so)
		if bigHole {
			spec.PublishMap = append(spec.PublishMap, bigHolePortMap(a.bigHolePrevPort(st.ID, n.ID)))
		}
		id, err := a.engCtx(ctx).ContainerCreate(ctx, spec)
		if err != nil {
			pr.fail("create container: %v", err)
			return
		}
		if err := a.engCtx(ctx).ContainerStart(ctx, id); err != nil {
			pr.fail("start container: %v", err)
			return
		}
		a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, ContainerID: id, State: DeployProvisioning, Config: cfgJSON})

		if el7 {
			// No systemd to wait for. The CA goes in first because the bootstrap's first yum is
			// already HTTPS to the vault — through the Intranet proxy when one is used.
			a.trustIntranetCA(ctx, st, id, n.OS, pr.logln)
			pr.phase("Pointing yum at vault.centos.org", 60)
			proxy := ""
			if n.UseProxy {
				proxy = "http://intranet." + domain + ":3128"
			}
			if err := a.runStep(ctx, id, el7BootstrapScript, el7BootstrapEnv(proxy), pr.logln); err != nil {
				pr.fail("prepare CentOS 7: %v", err)
				return
			}
			pr.logln("CentOS 7 is end of life: no systemd on this node, and no updates beyond the vault's frozen 7.9.2009")
			if n.UseProxy {
				pr.logln("package egress via Intranet proxy")
			}
		} else {
			pr.phase("Waiting for systemd", 55)
			if err := a.engCtx(ctx).WaitSystemd(ctx, id, 90*time.Second); err != nil {
				pr.fail("systemd did not start: %v", err)
				return
			}
			a.trustIntranetCA(ctx, st, id, n.OS, pr.logln)
			a.ensureDNFIPv4(ctx, id, n.OS, pr.logln)
			if err := a.useRepository(ctx, st, id, n.RepositoryNodeID, pr.logln); err != nil {
				pr.fail("%v", err)
				return
			}
		}

		if n.UseProxy && !el7 {
			pr.phase("Configuring package proxy", 75)
			proxyScript := pkgProxyRHEL
			if isDebianOS(n.OS) {
				proxyScript = pkgProxyDebian
			}
			if err := a.runStep(ctx, id, proxyScript, []string{"PROXY=http://intranet." + domain + ":3128"}, pr.logln); err != nil {
				pr.fail("configure package proxy: %v", err)
				return
			}
			pr.logln("package egress via Intranet proxy")
		}

		// kubectl / Helm / cmctl / cfssl before gdb: they are a short download, and a node whose debug
		// symbols take four minutes should not hold up the tools somebody is waiting to type with.
		if n.LCKubectl || n.LCHelm || n.LCCmctl || n.LCCfssl {
			a.linuxClientInstallK8sTools(ctx, id, n, doc, &cfg, pr)
			cfgJSON, _ = json.Marshal(cfg)
		}

		if lcWantsDBClients(n) {
			a.linuxClientInstallDBClients(ctx, id, n, &cfg, pr)
			cfgJSON, _ = json.Marshal(cfg)
		}

		if len(lcFileTools(n)) > 0 {
			a.linuxClientInstallFileTools(ctx, id, n, &cfg, pr)
			cfgJSON, _ = json.Marshal(cfg)
		}

		if bigHole {
			pr.phase("Installing Big Hole", 85)
			cfg.BigHolePort = a.installBigHole(ctx, id, n.OS, pr.logln)
			cfgJSON, _ = json.Marshal(cfg)
		}

		if cfg.gdbNodeConfig.Enabled {
			a.linuxClientInstallGDB(ctx, id, n, &cfg, pr)
			cfgJSON, _ = json.Marshal(cfg)
		}

		a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, ContainerID: id, State: DeployRunning, Config: cfgJSON})
		a.reconcileStackDNS(ctx, st.ID)
		pr.phase("Running", 100)
		pr.p.Message = "provisioned"
		pr.save()
	}()
}

// gdbProductOf is the product a Linux Client's debug symbols come from, defaulting to Percona
// Server — the overwhelmingly common case, and the one the field's absence used to mean.
func gdbProductOf(n designNode) string {
	if p := strings.TrimSpace(n.GDBProduct); p != "" {
		return p
	}
	return "ps"
}

// linuxClientInstallGDB installs gdb and the debug symbols for the release the core came from, and
// records what it found.
//
// It never fails the deploy. A node whose symbols did not install is still a usable Linux Client,
// and it is still a node with the core file mounted — you can read the stack there with whatever
// gdb makes of it. What matters is that the *reason* survives into the node's config, because the
// analyzer's first job is telling you whether the backtrace it is about to show means anything.
func (a *App) linuxClientInstallGDB(ctx context.Context, id string, n designNode, cfg *linuxClientConfig, pr *pxcProg) {
	product, major, version := cfg.Product, cfg.Major, cfg.Version
	symbolsOnly := false
	pr.phase("Installing gdb and debug symbols", 80)
	if gdbMySQLFamily(product) {
		pkgs := gdbPackages(product, n.OS, major)
		pr.logln(fmt.Sprintf("%s %s%s: %s", gdbProductLabel(product), major,
			map[bool]string{true: " " + version, false: " (latest)"}[version != ""],
			strings.Join(pkgs, ", ")))
		script := gdbInstallRHEL
		if isDebianOS(n.OS) {
			script = gdbInstallDebian
		}
		if err := a.runStep(ctx, id, script, gdbInstallEnv(product, n.OS, major, version), pr.logln); err != nil {
			cfg.Status = "the debug symbols did not install: " + lastLines(err.Error(), 160)
			pr.logln("core-dump analysis will be limited: " + cfg.Status)
			return
		}
	} else {
		// PostgreSQL, MongoDB and Valkey: the same install the analysis-client preparation runs
		// (coreDebugPlanFor, coreInstallServer, coreInstallDebugPkg), so the two cannot drift.
		var ok bool
		if symbolsOnly, ok = a.linuxClientInstallPlan(ctx, id, n.OS, product, major, version, cfg, pr.logln); !ok {
			return
		}
	}

	// What actually landed, asked of the node rather than assumed. "The package installed" and
	// "gdb has symbols for this binary" are different statements, and only the second one is
	// worth anything — see gdbPackages on why they come apart.
	benv := gdbBinaryEnv(product, n.OS, major)
	binName := gdbBinaryNameOf(product)
	info := a.gdbResolveBinary(ctx, id, benv)
	// The package put its debug file where gdb would look for the installed binary. When the
	// binary being read is the copy in the mount, that is the wrong place — see gdbLinkDebugScript.
	if info.Path != "" && info.From == "mounted" {
		if err := a.runStep(ctx, id, gdbLinkDebugScript, append([]string{"BIN=" + info.Path}, benv...), pr.logln); err != nil {
			pr.logln("could not link the debug files next to the mounted binary: " + err.Error())
		} else {
			info = a.gdbResolveBinary(ctx, id, benv) // ask again, now that they are reachable
		}
	}
	cfg.Binary, cfg.BinaryFrom = info.Path, info.From
	cfg.BuildID, cfg.HasSyms = info.BuildID, info.HasSyms
	switch {
	case info.Path == "":
		cfg.Status = "no " + binName + " to debug against — neither in the mounted library directory nor from the package"
	case !info.HasSyms && symbolsOnly:
		// MongoDB by design (its debug package is never handed to gdb whole), or an OS with no
		// debug package: the binary's own symbol table names the functions.
		cfg.Status = "ready"
		pr.logln("symbols only: " + info.Path + "'s own symbol table names the functions; Analyse adds the types where this build has them")
	case !info.HasSyms:
		cfg.Status = "no separate debug symbols for " + info.Path +
			" — backtraces will name functions without arguments or line numbers"
	default:
		cfg.Status = "ready"
	}
	// Percona's mysqld carries no build-id, so "are these the right symbols?" cannot be answered
	// by comparing ids — it is answered by comparing the binaries. A copy that differs from the
	// package installed here is the one failure that yields a *wrong* stack rather than a poor
	// one: the symbols will happily decorate a different build with the wrong names.
	if info.SameAsInstalled == "no" {
		cfg.Status = "the copied " + binName + " is not the same build as the " + gdbProductLabel(product) +
			" " + version + " packages installed here — pick the version and OS the crashed server ran"
		pr.logln("warning: " + cfg.Status)
	}
	if cores, err := a.gdbListCores(ctx, id, info.BuildID); err == nil {
		cfg.CoreCount = len(cores)
	}
	pr.logln(fmt.Sprintf("gdb ready: %s (%s), symbols %v%s, %d core file(s) mounted",
		info.Path, map[string]string{"mounted": "the copy from the crashed host", "installed": "from the package"}[info.From],
		info.HasSyms,
		map[string]string{"yes": " (identical to the installed build)", "no": " (DIFFERENT build from the installed one)"}[info.SameAsInstalled],
		cfg.CoreCount))
}

// linuxClientInstallPlan installs a non-MySQL product's server package, pinned to the version the
// core came from, and its required debug packages, from the product's coreDebugPlan. It reports
// whether the client reads cores of this build with symbols only by design (the plan's default,
// or no debug package for this OS), and false in ok when nothing could be installed — cfg.Status then
// says why, and the deploy goes on as a plain Linux Client with the core mounted.
func (a *App) linuxClientInstallPlan(ctx context.Context, id, osName, product, major, version string, cfg *linuxClientConfig, logln func(string)) (symbolsOnly, ok bool) {
	plan, err := coreDebugPlanFor(product, osName, major)
	if err != nil {
		cfg.Status = err.Error()
		logln("core-dump analysis will be limited: " + cfg.Status)
		return false, false
	}
	debian := isDebianOS(osName)
	debs := plan.Debug
	if plan.Extract {
		debs = nil // MongoDB: unpacked for the thin file at Analyse, never installed
	}
	logln(fmt.Sprintf("%s %s%s from %s: %s", plan.Label, plan.Major,
		map[bool]string{true: " " + version, false: " (latest)"}[version != ""], plan.Repo,
		strings.Join(append(append([]string{}, plan.Server...), debs...), ", ")))
	cl, err := a.coreClientProbe(ctx, id)
	if err != nil {
		cfg.Status = err.Error()
		logln("core-dump analysis will be limited: " + cfg.Status)
		return false, false
	}
	pkg, vr, warns, err := a.coreInstallServer(ctx, id, plan, debian, version, corePkgRun{Proxy: lcProxyURL(cfg.UseProxy)})
	for _, w := range warns {
		logln("warning: " + w)
	}
	if err != nil || vr == "" {
		cfg.Status = plan.Server[0] + " did not install"
		if err != nil {
			cfg.Status += ": " + lastLines(err.Error(), 160)
		}
		logln("core-dump analysis will be limited: " + cfg.Status)
		return false, false
	}
	logln(fmt.Sprintf("%s %s installed (never started)", pkg, vr))
	var failed []string
	for _, d := range debs {
		ps := a.coreInstallDebugPkg(ctx, id, plan, debian, cl, vr, d, true, corePkgRun{Proxy: lcProxyURL(cfg.UseProxy)})
		if ps.State != "ok" {
			failed = append(failed, d)
			logln(fmt.Sprintf("%s: %s %s", d, ps.State, ps.Error))
			continue
		}
		logln(fmt.Sprintf("%s: %s (%s)", d, ps.Installed, ps.From))
	}
	for _, d := range plan.DebugOpt {
		if plan.Extract {
			break
		}
		if ps := a.coreInstallDebugPkg(ctx, id, plan, debian, cl, vr, d, false, corePkgRun{Proxy: lcProxyURL(cfg.UseProxy)}); ps.State == "ok" {
			logln(fmt.Sprintf("%s: %s (%s)", d, ps.Installed, ps.From))
		}
	}
	if len(failed) > 0 {
		logln("not installed: " + strings.Join(failed, ", ") + " — readers that need types will not run; the symbols-only ones will")
	}
	// A failed debug package is not symbols-only by design: the deploy's status says so.
	return plan.Mode == "symbols" || len(debs) == 0, true
}

// shortBuildID trims a 40-character hex build-id to something a log line can carry.
func shortBuildID(id string) string {
	if len(id) > 12 {
		return id[:12] + "…"
	}
	if id == "" {
		return "unknown"
	}
	return id
}
