package main

import (
	"net/http"
	"sync"
)

// api_routes.go — every HTTP endpoint DBCanvas serves, declared once.
//
// Why a table instead of 206 `mux.HandleFunc` calls. The route list is the app's
// public surface, and it is the one part of the app a person outside this repo has
// to be told about: it drives the API page, the OpenAPI document, the `dbcanvas`
// command over its socket, and the scope a token needs to reach an endpoint. Written as loose registrations
// it could only be *described* — in prose, somewhere else, going stale a route at a
// time. Declared here it is published instead, from the same lines that install the
// handlers, so the description cannot disagree with what is actually served.
//
// Adding a route means adding a row. `TestEveryRouteIsDocumented` fails the build if
// that row has no Group or Summary, which is the whole point: the catalogue cannot
// fall behind the code, because the code does not compile without it.
//
// What this file deliberately does NOT do: enforce per-endpoint authentication.
// Every handler already resolves the caller itself (currentUser / loadOwnedStack /
// loadRunningNode), and moving that into a wrapper here would be a behavioural
// change wearing a refactor's clothes. `Auth` records what a handler enforces so the
// catalogue can say so and a token can be scoped against it; the single exception is
// authAdmin, which really is a wrapper today (requireAdmin) and stays one.

// authKind is who a route admits. authUser is the zero value because it describes
// all but a handful of routes — anything else is spelled out at the call site.
type authKind int

const (
	// authUser — the signed-in browser, the control socket, a token, or a guest.
	authUser authKind = iota
	// authPublic — reachable without a session. Only the five endpoints an
	// account needs before it has one.
	authPublic
	// authAdmin — wrapped in requireAdmin at registration.
	authAdmin
)

func (k authKind) String() string {
	switch k {
	case authPublic:
		return "public"
	case authAdmin:
		return "admin"
	}
	return "user"
}

// mediaKind is what a route speaks, where that is not plain JSON. It exists so the
// API page can show a `curl` line that actually works: an SSE stream, a WebSocket
// upgrade and a file download each need a different one, and offering the JSON
// example for all three would be worse than offering none.
type mediaKind string

const (
	mediaJSON      mediaKind = ""          // request and response are JSON
	mediaMultipart mediaKind = "multipart" // multipart/form-data upload
	mediaDownload  mediaKind = "download"  // streams a file back as an attachment
	mediaBinary    mediaKind = "binary"    // the request body is raw bytes
	mediaSSE       mediaKind = "sse"       // text/event-stream
	mediaWebSocket mediaKind = "websocket" // upgrades the connection
)

// Groups. These are the headings the API page renders under and the OpenAPI tags,
// so they read as feature names rather than file names.
const (
	gAuth      = "Who you are"
	gPrefs     = "Preferences"
	gUsers     = "Users"
	gCatalog   = "Version catalogues"
	gStacks    = "Stacks"
	gTemplates = "Templates"
	gNodes     = "Nodes"
	gFS        = "Node file manager"
	gCaptures  = "Diagnostic captures"
	gStalk     = "Stalk Summary"
	gOpSum     = "Operator Summary"
	gSamba     = "Samba AD DC"
	gDataGen   = "Data Generator"
	gQueryRun  = "Query Runner"
	gExplorer  = "Database Explorer"
	gPkt       = "Packet Inspector"
	gLog       = "Log Summary"
	gFTDC      = "FTDC Summary"
	gBench     = "Benchmark"
	gDash      = "Dashboard"
	gNotif     = "Notifications"
	gMail      = "Intranet mail"
	gLDAP      = "Intranet LDAP"
	gDNS       = "Intranet DNS"
	gCerts     = "Certificates"
	gSeaweed   = "SeaweedFS"
	gOpenBao   = "OpenBao"
	gRepo      = "Repository"
	gClusters  = "Clusters"
	gK3D       = "Kubernetes frames"
	gDebug     = "Operator Debugger"
	gGDB       = "Core Dump Analyzer"
	gAIO       = "All in One"
	gSample    = "Sample Client Code"
	gStockSim  = "Stock Market Sim"
	gPerfSim   = "Performance Sim"
	gPager     = "Pager Panic"
	gCadet     = "Cluster Cadet"
	gImages    = "Node images"
	gTokens    = "API tokens"
	gShare     = "Shared sessions"
	gKanban    = "Kanban"
	gMeta      = "API metadata"
	gCases     = "Investigations"
)

// apiGroupOrder is the order groups are presented in, which is roughly the order a
// person meets them: sign in, build a stack, run something against it, find out what
// happened, then the per-node management that hangs off a deployed node. A group
// missing from this list still renders, after the ones that are in it.
var apiGroupOrder = []string{
	gAuth, gPrefs, gUsers, gTokens, gMeta,
	gStacks, gTemplates, gCatalog, gImages, gNodes, gClusters,
	gDataGen, gQueryRun, gExplorer, gBench, gSample, gStockSim, gPerfSim, gPager, gCadet,
	gCases, gPkt, gLog, gFTDC, gStalk, gOpSum, gCaptures, gDebug, gGDB,
	gDash, gNotif, gShare, gKanban,
	gFS, gCerts, gMail, gLDAP, gDNS, gSamba, gK3D, gAIO, gSeaweed, gOpenBao, gRepo,
}

// apiRoute is one endpoint: how it is addressed, who may call it, what it is for,
// and which handler serves it.
type apiRoute struct {
	Method   string // GET | POST | PUT | DELETE
	Path     string // "/api/stacks/{id}/deploy", with Go 1.22 mux wildcards
	Group    string // one of the g* constants above
	Summary  string // one sentence, and the only prose a caller gets
	Auth     authKind
	ReadOnly bool // a POST/PUT that changes nothing, so a read-scoped caller may use it
	// NoToken bars bearer-token auth outright, whatever the token's scope. Only
	// token creation sets it: a token that could mint tokens would be a password
	// with none of a password's protections (see apitokens.go).
	NoToken bool
	// GuestOK lets a shared-session guest reach a route in the Shared sessions group,
	// every other one of which only the host may call (see guestForbidden in share.go).
	GuestOK bool
	// Follows marks a WebSocket that only shows what a GET would, as it changes. A read-scoped
	// caller may open it; what a socket takes besides, its handler checks itself (k8sfollow.go).
	Follows bool
	Media   mediaKind
	Handler func(*App) http.HandlerFunc
}

// Pattern is the mux registration string ("GET /api/stacks").
func (rt apiRoute) Pattern() string { return rt.Method + " " + rt.Path }

// Mutates reports whether a caller needs write access. GET is always a read; so is
// a POST explicitly marked ReadOnly (validate, compare, preview — endpoints that are
// POSTs only because they take a body too large for a query string).
func (rt apiRoute) Mutates() bool { return rt.Method != http.MethodGet && !rt.ReadOnly }

// m adapts an *App method expression to the Handler shape, which keeps the common
// row down to one line: m((*App).handleListStacks). Routes whose handler is built by
// a factory (handleNodeAction("start") and friends) pass a closure instead.
func m(f func(*App, http.ResponseWriter, *http.Request)) func(*App) http.HandlerFunc {
	return func(a *App) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { f(a, w, r) }
	}
}

// apiRoutes returns the whole surface, built once on first use.
//
// It is a function rather than a package-level slice for one specific reason: the
// table names handleAPIEndpoints, and handleAPIEndpoints reads the table back. Between
// two variables that is an initialization cycle, which Go rejects even though it is
// perfectly well-defined at run time — and it rejects `var x = sync.OnceValue(build)`
// for the same reason, because the cycle still runs through a variable. Between two
// functions there is no cycle to reject, so the memoisation is spelled out by hand.
var (
	apiRoutesOnce  sync.Once
	apiRoutesCache []apiRoute
)

func apiRoutes() []apiRoute {
	apiRoutesOnce.Do(func() { apiRoutesCache = buildAPIRoutes() })
	return apiRoutesCache
}

// buildAPIRoutes is the table itself. Order follows the feature it belongs to, not
// the URL, so a related pair (GET/POST on the same path) stays adjacent.
func buildAPIRoutes() []apiRoute {
	return append([]apiRoute{
		// --- setup & sign-in ----------------------------------------------------
		{Method: "GET", Path: "/api/setup/status", Group: gAuth, Auth: authPublic, Handler: m((*App).handleStatus),
			Summary: "Report the version, and who the caller is: the owner, a token or a guest."},
		{Method: "POST", Path: "/api/auth/logout", Group: gAuth, Auth: authPublic, Handler: m((*App).handleLogout),
			Summary: "Destroy the caller's session and clear the cookie."},
		{Method: "GET", Path: "/api/me", Group: gAuth, Handler: m((*App).handleMe),
			Summary: "The owner, as the caller is signed in or holds a token for: id, username, profile (first and last name, email, avatar), and the token when called with one."},

		// --- preferences --------------------------------------------------------
		{Method: "GET", Path: "/api/me/settings", Group: gPrefs, Handler: m((*App).handleGetSettings),
			Summary: "The caller's own UI preferences — theme, terminal colours (terminalTheme), time zone, tooltips, how nodes are added, Scratchboard keeping."},
		{Method: "PUT", Path: "/api/me/settings", Group: gPrefs, Handler: m((*App).handleUpdateSettings),
			Summary: "Replace the caller's UI preferences. Unrecognised values fall back to the defaults. Switching scratchboard from on to off deletes every kept Scratchboard board."},
		{Method: "GET", Path: "/api/me/scratchboards", Group: gPrefs, Handler: m((*App).handleScratchboards),
			Summary: "The Scratchboard boards you kept: {enabled, boards: [{id, data, rev, updatedAt}]}. Empty while the scratchboard preference is off."},
		{Method: "PUT", Path: "/api/me/scratchboards/{bid}", Group: gPrefs, Handler: m((*App).handleSaveScratchboard),
			Summary: "Keep one Scratchboard board: the body is the page's board document (a JSON object, up to 8 MiB), stored encrypted. ?rev=N saves only if the stored board is still at rev N (0: not stored yet) and otherwise answers 409 with the stored board; without it the save is unconditional. Refused while the scratchboard preference is off."},
		{Method: "DELETE", Path: "/api/me/scratchboards/{bid}", Group: gPrefs, Handler: m((*App).handleDeleteScratchboard),
			Summary: "Stop keeping one Scratchboard board: it is deleted from the server."},
		{Method: "PUT", Path: "/api/me/profile", Group: gPrefs, Handler: m((*App).handleUpdateProfile),
			Summary: "Change your first name, last name, email and avatar: {\"firstName\", \"lastName\", \"email\", \"avatar\"} (an id from GET /api/avatars)."},
		{Method: "GET", Path: "/api/avatars", Group: gPrefs, Handler: m((*App).handleAvatars),
			Summary: "The avatar ids the owner or a guest may choose."},
		// System settings (the designer reads the upload ceiling to refuse an
		// over-size drop client-side).
		{Method: "GET", Path: "/api/system/settings", Group: gPrefs, Handler: m((*App).handleGetSystemSettings),
			Summary: "System settings: the file-upload ceiling, whether SSH tunnelling is configured, whether experimental features are shown, and which node types may run as VMs (vmTypes, vmUnavailable, limaHome)."},
		{Method: "PUT", Path: "/api/system/settings", Group: gPrefs, Auth: authAdmin, Handler: m((*App).handleUpdateSystemSettings),
			Summary: "Change the system settings. Out-of-range values are clamped rather than rejected."},

		// --- node images --------------------------------------------------------
		{Method: "GET", Path: "/api/images", Group: gImages, Handler: m((*App).handleListExtraImages),
			Summary: "The images a node needs beyond the operating-system bases, each with whether it is present and any build in flight."},
		{Method: "POST", Path: "/api/images/{id}/build", Group: gImages, Auth: authAdmin, Handler: m((*App).handleBuildExtraImage),
			Summary: "Build one of those images on the Docker daemon DBCanvas already uses. Returns at once; poll GET /api/images for progress."},

		// --- users --------------------------------------------------------------
		{Method: "GET", Path: "/api/system/docker", Group: gMeta, Handler: m((*App).handleDockerState),
			Summary: "Whether Docker answers: up, the endpoint, and when down why and how to start it, as last checked (every 15 seconds)."},
		{Method: "POST", Path: "/api/system/docker/check", Group: gMeta, ReadOnly: true, Handler: m((*App).handleDockerCheck),
			Summary: "Checks now whether Docker answers, and returns the answer as GET /api/system/docker does."},
		{Method: "GET", Path: "/api/system/audit", Group: gMeta, Auth: authAdmin, Handler: m((*App).handleAuditList),
			Summary: "The audit log, newest first (?limit=, at most 1000, default 200; ?before= an entry id for the page after: next in the answer, 0 when none): who did what that must be answerable for later — today every Reveal of a core's masked value (who, when, core, reader, field; never the value)."},
		{Method: "GET", Path: "/api/system/doctor", Group: gMeta, Auth: authAdmin, Handler: m((*App).handleDoctor),
			Summary: "Checks on this installation: Docker, the architecture, node images, the version catalogues, the data folder, disk space, the encryption key, node passwords, stack networks, k3d and the bundled files. Each ok, warn or fail with what to do (dbcanvas doctor)."},

		// --- version catalogues -------------------------------------------------
		{Method: "GET", Path: "/api/catalog/pmm", Group: gCatalog, Handler: m((*App).handlePMMCatalog),
			Summary: "PMM server versions this installation can deploy."},
		{Method: "GET", Path: "/api/catalog/pxc", Group: gCatalog, Handler: m((*App).handlePXCCatalog),
			Summary: "Percona XtraDB Cluster versions installable per OS and architecture (?arch=), from the version catalogue."},
		{Method: "GET", Path: "/api/catalog/proxysql", Group: gCatalog, Handler: m((*App).handleProxySQLCatalog),
			Summary: "ProxySQL versions installable per OS: Percona's, or with ?source=upstream-admin|upstream-native, repo.proxysql.com's."},
		{Method: "GET", Path: "/api/catalog/haproxy", Group: gCatalog, Handler: m((*App).handleHAProxyCatalog),
			Summary: "HAProxy versions a package source offers per OS: ?source=percona (percona-haproxy, ppg-NN) or ?source=pgdg (PGDG extras, EL only)."},
		{Method: "GET", Path: "/api/catalog/valkey", Group: gCatalog, Handler: m((*App).handleValkeyCatalog),
			Summary: "Valkey versions installable per OS."},
		{Method: "GET", Path: "/api/catalog/ps", Group: gCatalog, Handler: m((*App).handlePSCatalog),
			Summary: "Percona Server for MySQL versions installable per OS."},
		{Method: "GET", Path: "/api/catalog/orchestrator", Group: gCatalog, Handler: m((*App).handleOrchestratorCatalog),
			Summary: "Orchestrator versions installable per OS."},
		{Method: "GET", Path: "/api/catalog/mariadb", Group: gCatalog, Handler: m((*App).handleMariaDBCatalog),
			Summary: "MariaDB versions installable per OS."},
		{Method: "GET", Path: "/api/catalog/mysqlce", Group: gCatalog, Handler: m((*App).handleMySQLCECatalog),
			Summary: "MySQL Community Edition versions installable per OS."},
		{Method: "GET", Path: "/api/catalog/psmdb", Group: gCatalog, Handler: m((*App).handlePSMDBCatalog),
			Summary: "Percona Server for MongoDB versions installable per OS."},
		{Method: "GET", Path: "/api/catalog/ppg", Group: gCatalog, Handler: m((*App).handlePPGCatalog),
			Summary: "Percona Distribution for PostgreSQL versions installable per OS."},
		{Method: "GET", Path: "/api/catalog/spock", Group: gCatalog, Handler: m((*App).handleSpockCatalog),
			Summary: "Spock (pgEdge multi-master) versions installable per OS."},
		{Method: "GET", Path: "/api/catalog/pmm2", Group: gCatalog, Handler: m((*App).handlePMM2Catalog),
			Summary: "The PMM 2 server releases a PMM2 node can deploy (a fixed list — PMM 2 is end of life)."},
		{Method: "GET", Path: "/api/catalog/repository", Group: gCatalog, Handler: m((*App).handleRepositoryCatalog),
			Summary: "What a Repository node can carry: OS releases, architectures, suggested Percona repositories with their versions, and operator releases."},
		{Method: "GET", Path: "/api/catalog/images", Group: gCatalog, Handler: m((*App).handleImagesCatalog),
			Summary: "The systemd base images built on this host, by OS family and platform."},
		{Method: "GET", Path: "/api/catalog/mysql-features", Group: gCatalog, Handler: m((*App).handleMySQLFeatures),
			Summary: "MySQL-family server features that depend on the release (encryption options, CLONE, keyring plugins or components), each with the version it arrived in or the series it left."},
		{Method: "GET", Path: "/api/catalog/pdps", Group: gCatalog, Handler: m((*App).handlePDPSCatalog),
			Summary: "Percona Distribution for MySQL versions installable per OS."},
		{Method: "GET", Path: "/api/catalog/operators", Group: gCatalog, Handler: m((*App).handleOperatorsCatalog),
			Summary: "The six Kubernetes database operators a K3D frame can run, and their versions."},
		{Method: "GET", Path: "/api/catalog/k3s", Group: gCatalog, Handler: m((*App).handleK3SCatalog),
			Summary: "k3s versions a K3D cluster frame can be built on."},
		{Method: "GET", Path: "/api/catalog/kubernetes", Group: gCatalog, Handler: m((*App).handleKubernetesCatalog),
			Summary: "Kubernetes releases a Kubeadm cluster frame can install, newest first."},

		// --- stacks -------------------------------------------------------------
		{Method: "GET", Path: "/api/stacks", Group: gStacks, Handler: m((*App).handleListStacks),
			Summary: "Your stacks. ?detail=1 adds each stack's node counts and node types."},
		{Method: "POST", Path: "/api/stacks", Group: gStacks, Handler: m((*App).handleCreateStack),
			Summary: "Create a stack — a name, a TTL, and an initial canvas design."},
		{Method: "GET", Path: "/api/stacks/{id}", Group: gStacks, Handler: m((*App).handleGetStack),
			Summary: "One stack: its design, its TTL and the deployment record of every node in it."},
		{Method: "GET", Path: "/api/stacks/{id}/live", Group: gStacks, Handler: m((*App).handleStackLive),
			Summary: "What each running node is doing now: CPU, memory, network and disk I/O, data size, and the replication role and read/write state its engine reports."},
		{Method: "GET", Path: "/api/stacks/{id}/history", Group: gStacks, Handler: m((*App).handleStackHistory),
			Summary: "What the watcher recorded: each node's samples for the last ?minutes= (60 by default, a day at most), the stack's timeline — role changes, unplanned failovers, alerts opening and closing, switchovers and rebuilds — and its open alerts."},
		{Method: "GET", Path: "/api/stacks/{id}/alerts", Group: gStacks, Handler: m((*App).handleStackAlerts),
			Summary: "The stack's open alerts (database down, replication broken, a replica behind, a filesystem filling, connections running out) and its alert rules."},
		{Method: "PUT", Path: "/api/stacks/{id}/alert-rules", Group: gStacks, Handler: m((*App).handlePutAlertRules),
			Summary: "Set the stack's alert thresholds (lagSec, diskPct, connPct; 0 switches one off), which alerts are on (down, replication, failover) and whether they reach the notification bell."},
		{Method: "GET", Path: "/api/stacks/{id}/passwords", Group: gStacks, Handler: m((*App).handleStackPasswords),
			Summary: "Every account of the stack's nodes with its password, what it is for and how to sign in, grouped by node or cluster, as recorded when each was deployed. A Kubernetes cluster is listed with state \"cluster\": ask for it below."},
		{Method: "GET", Path: "/api/stacks/{id}/passwords/clusters/{fid}", Group: gStacks, Handler: m((*App).handleStackClusterPasswords),
			Summary: "The database accounts of one of the stack's Kubernetes clusters, read from its Secrets now; one group per database. A cluster that cannot be read answers a group with state \"error\" and why."},
		{Method: "GET", Path: "/api/alerts/summary", Group: gStacks, Handler: m((*App).handleAlertSummary),
			Summary: "Open alerts by severity for every stack you can see."},
		{Method: "GET", Path: "/api/stacks/overview", Group: gStacks, Handler: m((*App).handleStacksOverview),
			Summary: "For the Stacks home page: each stack's load over the last hour (summed CPU %, 30 points, from the watcher's samples) and open alerts, and this machine's CPU, memory and disk use."},
		{Method: "GET", Path: "/api/stacks/{id}/deploy/preview", Group: gStacks, Handler: m((*App).handleDeployPreview),
			Summary: "What Deploy would do to this stack now: nodes removed (deleted from the canvas), created, provisioned again from scratch (deployed but not running), running members recreated because their cluster is provisioned as a whole, and how many are left alone."},
		{Method: "POST", Path: "/api/stacks/{id}/extend", Group: gStacks, Handler: m((*App).handleExtendStack),
			Summary: "Push the stack's expiry out: {\"by\": \"2h\"|\"4h\"|\"8h\"|\"24h\"|\"2w\"|\"30d\"} from the later of now and its current expiry, never more than 30 days from now."},
		{Method: "GET", Path: "/api/stacks/events", Group: gStacks, Media: mediaSSE, Handler: m((*App).handleStackEvents),
			Summary: "Server-sent events for your stacks' lifecycle: created, deploying, destroyed, deleted, expired, extended, labels. ?label=k=v narrows them. A deleted stack's id answers 410 Gone with when it went."},
		{Method: "PUT", Path: "/api/stacks/{id}/labels", Group: gStacks, Handler: m((*App).handleSetStackLabels),
			Summary: "Replace a stack's labels: {\"labels\": {\"tool\": \"ci\", \"run\": \"12\"}}. GET /api/stacks?label=k=v (repeatable; k alone matches any value) selects by them."},
		{Method: "PUT", Path: "/api/stacks/{id}", Group: gStacks, Handler: m((*App).handleUpdateStack),
			Summary: "Replace a stack's name, TTL or canvas design."},
		{Method: "DELETE", Path: "/api/stacks/{id}", Group: gStacks, Handler: m((*App).handleDeleteStack),
			Summary: "Delete a stack and everything it deployed."},
		{Method: "POST", Path: "/api/stacks/{id}/validate", Group: gStacks, ReadOnly: true, Handler: m((*App).handleValidateStack),
			Summary: "Check a design for problems without building anything, and report them per node."},
		{Method: "GET", Path: "/api/stacks/{id}/stackfile", Group: gStacks, Media: mediaDownload, Handler: m((*App).handleExportStackFile),
			Summary: "The stack as a stack file (YAML): apiVersion, kind, name, ttl, labels and the full canvas design. POST /api/stacks/apply takes it back."},
		{Method: "POST", Path: "/api/stacks/apply", Group: gStacks, Handler: m((*App).handleApplyStackFile),
			Summary: "Apply a stack file: {\"file\": \"<YAML or JSON>\", \"dryRun\": false}. Creates the stack, or saves the file's design over the one of that name (nodes no longer in it lose their containers); answers with what was added, removed and changed. Deploy is the next request."},
		{Method: "POST", Path: "/api/stacks/compose", Group: gStacks, Handler: m((*App).handleComposeStack),
			Summary: "Build a stack from a short spec — kinds, counts, versions and OS — instead of a canvas design."},
		{Method: "GET", Path: "/api/stacks/compose/kinds", Group: gStacks, Handler: m((*App).handleComposeKinds),
			Summary: "The compose spec language: every kind, its options, the OS aliases, and what compose will not build."},
		{Method: "GET", Path: "/api/stacks/design/catalog", Group: gStacks, Handler: m((*App).handleDesignCatalog),
			Summary: "Everything a design can hold: every node and cluster type with its options (field, JSON type, accepted values, default, when it applies), the relations it can hold, the lines it draws, and the post-deployment actions for a deployed node or cluster. ?type= narrows it to one type."},
		{Method: "GET", Path: "/api/stacks/{id}/design", Group: gStacks, Handler: m((*App).handleGetStackDesign),
			Summary: "The stack's design on its own: nodes, cluster frames and lines."},
		{Method: "POST", Path: "/api/stacks/{id}/design/nodes", Group: gStacks, Handler: m((*App).handleDesignAddNode),
			Summary: "Add a node: {type, label, x, y, options, relations}, or a member of an existing cluster with frameId. Options and relations are checked against the catalogue; the node starts with the designer's defaults."},
		{Method: "PUT", Path: "/api/stacks/{id}/design/nodes/{nid}", Group: gStacks, Handler: m((*App).handleDesignUpdateNode),
			Summary: "Change a node's label, position, options or relations; fields left out are kept. An option set to null is removed; a relation set to null or \"\" is cleared."},
		{Method: "DELETE", Path: "/api/stacks/{id}/design/nodes/{nid}", Group: gStacks, Handler: m((*App).handleDesignDeleteNode),
			Summary: "Remove a node, its lines and every relation pointing at it. A deployed node's container is removed too."},
		{Method: "POST", Path: "/api/stacks/{id}/design/frames", Group: gStacks, Handler: m((*App).handleDesignAddFrame),
			Summary: "Add a cluster: {type, label, members, options, memberOptions, relations}. The members get the designer's defaults and roles; a psmdb cluster's shape follows options.psmdbSetup."},
		{Method: "PUT", Path: "/api/stacks/{id}/design/frames/{fid}", Group: gStacks, Handler: m((*App).handleDesignUpdateFrame),
			Summary: "Change a cluster's label, position, options or relations; memberOptions applies to every member."},
		{Method: "DELETE", Path: "/api/stacks/{id}/design/frames/{fid}", Group: gStacks, Handler: m((*App).handleDesignDeleteFrame),
			Summary: "Remove a cluster with its members, their lines and every relation pointing at them."},
		{Method: "POST", Path: "/api/stacks/{id}/design/edges", Group: gStacks, Handler: m((*App).handleDesignAddEdge),
			Summary: "Draw a line {from, to, type} between two node or frame ids: \"directional\" (a proxy's backend, a simulator's target) or \"async\"/\"bidir\" (replication between clusters)."},
		{Method: "DELETE", Path: "/api/stacks/{id}/design/edges/{eid}", Group: gStacks, Handler: m((*App).handleDesignDeleteEdge),
			Summary: "Remove a line from the design; what the provisioners resolved through it changes on the next deploy."},
		{Method: "POST", Path: "/api/stacks/{id}/deploy", Group: gStacks, Handler: m((*App).handleDeployStack),
			Summary: "Provision every node in the design. Returns at once; watch the deployments for progress. On an expired stack, its lifetime starts over first."},
		{Method: "POST", Path: "/api/stacks/{id}/destroy", Group: gStacks, Handler: m((*App).handleDestroyStack),
			Summary: "Cancel any deploy in flight and remove every container or VM the stack created."},

		// --- templates ----------------------------------------------------------
		// "import" is declared before "{id}" so the literal reads as the more specific
		// route it is. Go's mux prefers it regardless of order; the ordering is for
		// whoever adds the next route here.
		{Method: "GET", Path: "/api/templates", Group: gTemplates, Handler: m((*App).handleListTemplates),
			Summary: "Deployment templates: the built-ins and your own."},
		{Method: "POST", Path: "/api/templates", Group: gTemplates, Handler: m((*App).handleCreateTemplate),
			Summary: "Save a canvas as a reusable template, stripped of secrets, host paths and pinned ports."},
		{Method: "POST", Path: "/api/templates/import", Group: gTemplates, Handler: m((*App).handleImportTemplate),
			Summary: "Import a template from an exported `.json` document."},
		{Method: "GET", Path: "/api/templates/{id}", Group: gTemplates, Handler: m((*App).handleGetTemplate),
			Summary: "One template, including the design it will put on the canvas."},
		{Method: "PUT", Path: "/api/templates/{id}", Group: gTemplates, Handler: m((*App).handleUpdateTemplate),
			Summary: "Rename a template, re-describe it, or replace its design."},
		{Method: "DELETE", Path: "/api/templates/{id}", Group: gTemplates, Handler: m((*App).handleDeleteTemplate),
			Summary: "Delete one of your own templates."},
		{Method: "GET", Path: "/api/templates/{id}/export", Group: gTemplates, Media: mediaDownload, Handler: m((*App).handleExportTemplate),
			Summary: "Download a template as a `.json` document you can hand over or commit."},

		// --- nodes --------------------------------------------------------------
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}", Group: gNodes, Handler: m((*App).handleGetNode),
			Summary: "A deployed node's panel: what it is, where it is on the network, its credentials and its state."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/start", Group: gNodes,
			Summary: "Start a stopped node.",
			Handler: func(a *App) http.HandlerFunc { return a.handleNodeAction("start") }},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/stop", Group: gNodes,
			Summary: "Stop a running node, leaving its data in place.",
			Handler: func(a *App) http.HandlerFunc { return a.handleNodeAction("stop") }},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/restart", Group: gNodes,
			Summary: "Restart a node. Published ports may move, so re-read the node afterwards.",
			Handler: func(a *App) http.HandlerFunc { return a.handleNodeAction("restart") }},
		// Switching the primary of a replicated cluster (switchover.go).
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/switchover", Group: gNodes, Handler: m((*App).handleSwitchoverInfo),
			Summary: "Whether this member's cluster can switch its primary, who the primary is, and which members could take over — as the servers report it now."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/config-drift", Group: gNodes, Handler: m((*App).handleConfigDrift),
			Summary: "Every member of this node's cluster asked for its running settings (MySQL/MariaDB global variables, pg_settings, MongoDB getParameter, Valkey CONFIG GET), and the ones that differ side by side — identity settings left out, role settings marked expected."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/rolling-restart", Group: gNodes, Handler: m((*App).handleRollingInfo),
			Summary: "Whether this node's cluster can be restarted one member at a time, and the running or last rolling restart with its steps."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/rolling-restart", Group: gNodes, Handler: m((*App).handleRollingRestart),
			Summary: "Restart this node's cluster one member at a time in the background: replicas first, each back and caught up before the next; then, with {\"switchover\": true}, the primary handed to a restarted replica and the old primary restarted last. Galera members one by one until Synced."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/errorlog", Group: gNodes, Handler: m((*App).handleNodeErrorLog),
			Summary: "The last ?lines= (200 by default, 1000 at most) of the database's own error log — the file the server names, or its systemd journal when it is down or logs to stderr — and where they came from."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/db-users", Group: gNodes, Handler: m((*App).handleDBUsers),
			Summary: "The database accounts of this node's cluster, with the members that have each one and those whose credential differs from the primary's."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/db-users", Group: gNodes, Handler: m((*App).handleDBUsersChange),
			Summary: "Create (with readonly, readwrite or admin privileges, on one database or all), rotate the password of, or drop an account — on the primary — and confirm it reached every member. Body: {action, name, host, password, privilege, database}."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/drill", Group: gNodes, Handler: m((*App).handleDrillInfo),
			Summary: "The failure drills this node's cluster offers, and the stack's running drill with its checklist ticked off from what the watcher saw."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/drill", Group: gNodes, Handler: m((*App).handleDrillStart),
			Summary: "Start a failure drill — {\"kind\": \"kill-primary\"} (Patroni, MongoDB, Group Replication; any member of Galera) or \"stop-replication\" (a MySQL/MariaDB replica). The fault is real."},
		{Method: "DELETE", Path: "/api/stacks/{id}/drill", Group: gStacks, Handler: m((*App).handleDrillEnd),
			Summary: "Finish the stack's drill, recording how many of its steps were done."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/activity", Group: gNodes, Handler: m((*App).handleActivity),
			Summary: "What is running in a database or proxy node now: sessions, who blocks whom (row and metadata locks), open transactions with what they hold and what an idle one last ran, DDL in flight with its progress and the queue behind it. ?with=digests,resources,deadlock adds statement digests, per-session CPU/IO/memory/network and the latest deadlock."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/activity/kill", Group: gNodes, Handler: m((*App).handleActivityKill),
			Summary: "Kill a session's statement, or its connection: {\"session\": id, \"mode\": \"query\"|\"connection\"} (MySQL KILL [QUERY], PostgreSQL pg_cancel/terminate_backend, MongoDB killOp, ProxySQL KILL CONNECTION)."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/activity/explain", Group: gNodes, Handler: m((*App).handleActivityExplain),
			Summary: "The plan of a running session's statement: EXPLAIN FOR CONNECTION / SHOW EXPLAIN, or a plain EXPLAIN (nothing executed) of a PostgreSQL statement's text."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/activity/deep", Group: gNodes, Handler: m((*App).handleActivityDeep),
			Summary: "Deep instrumentation on a MySQL-family node for {\"minutes\": 1–60} (0 turns it off): the performance_schema stage, wait and transaction events that were off, switched back by themselves when the time is up."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/deadlocks", Group: gNodes, Handler: m((*App).handleNodeDeadlocks),
			Summary: "The node's deadlock history as the watcher recorded it, newest first, each with its transactions, what they held and waited for, and the victim — InnoDB's from SHOW ENGINE INNODB STATUS, PostgreSQL's from the server log."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/rebuild", Group: gNodes, Handler: m((*App).handleRebuildInfo),
			Summary: "How this replica would be rebuilt from its primary (CLONE, a logical copy, Group Replication clone, patronictl reinit, repmgr standby clone, MongoDB initial sync or Galera SST) and from which member — or why it cannot be — plus the running or last rebuild with its steps. ?job=1 skips the plan."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/rebuild", Group: gNodes, Handler: m((*App).handleRebuild),
			Summary: "Rebuild this replica from its primary, in the background: its data is thrown away and copied afresh, and it replicates again. Follow it with GET; the timeline and the notification bell say how it ended."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/promote", Group: gNodes, Handler: m((*App).handlePromote),
			Summary: "Make this member the primary of its cluster, demoting the current one: Patroni, repmgr, MongoDB replica sets, Group Replication / InnoDB Cluster, and MySQL or MariaDB async replication (GTID or not — writes are frozen and every replica caught up before anything moves). Returns the steps taken."},
		// The `ssh -L` line that tunnels a node's published ports to the operator's
		// own machine; off unless SSH_FORWARDING_HOST is set (see sshforward.go).
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/sshforward", Group: gNodes, Handler: m((*App).handleNodeSSHForward),
			Summary: "The exact `ssh -L` line forwarding every port this node publishes to the caller's machine."},
		// A Linux Client's kubeconfig: every K3D and Kubeadm cluster in the stack, merged (linuxclient_kubeconfig.go).
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/kubeconfig", Group: gNodes, Handler: m((*App).handleLinuxClientKubeconfig),
			Summary: "A Linux Client's ~/.kube/config: its contexts and current one, and the stack's Kubernetes clusters."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/kubeconfig", Group: gNodes, Handler: m((*App).handleLinuxClientKubeconfigCopy),
			Summary: "Merge every running K3D and Kubeadm cluster's admin kubeconfig into a Linux Client's ~/.kube/config, one context per cluster."},
		// Percona ClusterSync for MongoDB, driven from a Linux Client (lcclustersync.go).
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/pcsm", Group: gNodes, Handler: m((*App).handlePCSMState),
			Summary: "A Linux Client's ClusterSync: the stack's MongoDB clusters it can sync, which pairs PCSM supports, and the running sync's status and log."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/pcsm/start", Group: gNodes, Handler: m((*App).handlePCSMStart),
			Summary: "Start a ClusterSync from one MongoDB cluster to another: {source, target, include[], exclude[], fresh}."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/pcsm/stop", Group: gNodes, Handler: m((*App).handlePCSMStop),
			Summary: "Stop the Linux Client's ClusterSync service and forget the sync; what was copied stays on the target."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/pcsm/compare", Group: gNodes, Handler: m((*App).handlePCSMCompare),
			Summary: "Document counts per collection on the sync's source and target."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/pcsm/{action}", Group: gNodes, Handler: m((*App).handlePCSMAction),
			Summary: "Pause, resume, resume-failed or finalize the Linux Client's running ClusterSync."},
		{Method: "PUT", Path: "/api/stacks/{id}/nodes/{nid}/kubeconfig/context", Group: gNodes, Handler: m((*App).handleLinuxClientKubeContext),
			Summary: "Set the current context of a Linux Client's ~/.kube/config."},
		// Drag files from the host onto a node's card in the designer (see nodeupload.go).
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/upload", Group: gNodes, Media: mediaMultipart, Handler: m((*App).handleNodeUpload),
			Summary: "Copy files or a whole directory into a node, streamed rather than buffered."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/exec", Group: gNodes, Handler: m((*App).handleNodeExec),
			Summary: "Run one command in a node and return its stdout, stderr and exit code, with no console in between. Body: argv (the command and its arguments, not split by a shell), stdin, timeout (seconds, default 600, at most 3600), user. Output that is not UTF-8 comes back base64 in stdoutBase64/stderrBase64; each stream is cut at 16 MiB (truncated)."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/diagnose", Group: gNodes, Handler: m((*App).handleCoreHelperDiagnose),
			Summary: "A read-only look into a hidden analysis client (nid is its coreclient-… id, as in /api/gdb/targets): its state and build step, the install step of a preparation in progress, the proxy its packages download through, and from the container its processes, the bytes downloaded, its resolver and the package logs' last lines. Exec also takes the coreclient id."},
		{Method: "DELETE", Path: "/api/stacks/{id}/nodes/{nid}/coreclient", Group: gNodes, Handler: m((*App).handleCoreHelperDelete),
			Summary: "Remove a hidden analysis client (nid is its coreclient-… id, as in GET /api/gdb/clients): its gdb session ends and its container goes; its readers' results stay, and its cores show Analyse again, which builds it again. 409 while a reader is queued or running on one of its cores, or while it is being built. ?dropCache=1 also deletes the packages downloaded for its build from the cache volume, so the next build downloads them again."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/coreclient/rebuild", Group: gNodes, Handler: m((*App).handleCoreHelperRebuild),
			Summary: "Discard a hidden analysis client and build a new one for the same build at once (through the stack's Intranet proxy when it has one). Refused as removing it is; ?dropCache=1 as for DELETE. 202; diagnose and GET /api/gdb/clients show the build."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/term", Group: gNodes, Media: mediaWebSocket, Handler: m((*App).handleNodeTerminal),
			Summary: "Open a root console on a node whose container is running — the node running, or still being set up (`containerUp` on its deployment): binary frames are keystrokes, text frames are resize messages. A node whose image has no shell answers 409. On a Kubernetes server node, `pod` (with `namespace`, `container` and `shell`) opens the console inside that pod's container instead — `shell` being a shell, or `mysql`, `psql` or `mongosh` for that database's own client, logged in with the credential the operator mounted in the container."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/k8s/pods", Group: gNodes, Handler: m((*App).handleK3DPods),
			Summary: "Every pod in the cluster a Kubernetes server node runs, with each pod's containers, their state and which database clients a console in each can start — what the pod console menu is built from."},

		// --- node file manager --------------------------------------------------
		// Arbitrary read/write inside a node's filesystem, scoped — like the web
		// terminal — to a stack the caller owns.
		{Method: "GET", Path: "/api/stacks/{id}/fs/nodes", Group: gFS, Handler: m((*App).handleFSNodes),
			Summary: "Which of a stack's nodes are running and can therefore be browsed."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/fs/list", Group: gFS, Handler: m((*App).handleFSList),
			Summary: "List a directory inside a node, with mode, owner, size and modification time."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/fs/identities", Group: gFS, Handler: m((*App).handleFSIdentities),
			Summary: "The users and groups that exist inside the node, for the chown picker."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/fs/download", Group: gFS, Media: mediaDownload, Handler: m((*App).handleFSDownload),
			Summary: "Download a file from a node, or a directory as a `.tar.gz`."},

		// --- MongoDB node downloads ---------------------------------------------
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/mongo/diagnostic", Group: gNodes, Media: mediaDownload, Handler: m((*App).handleMongoDiagDownload),
			Summary: "Download a MongoDB node's diagnostic.data (FTDC) with its mongod.log (mongos.log on a router), as a `.tar.gz` holding one `<hostname>_log_diagnostic_data` directory."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/fs/read", Group: gFS, Handler: m((*App).handleFSRead),
			Summary: "Read a text file from a node for editing in place."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/fs/write", Group: gFS, Handler: m((*App).handleFSWrite),
			Summary: "Write a text file back into a node, preserving its mode and ownership."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/fs/upload", Group: gFS, Media: mediaMultipart, Handler: m((*App).handleFSUpload),
			Summary: "Upload files into a directory inside a node."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/fs/mkdir", Group: gFS, Handler: m((*App).handleFSMkdir),
			Summary: "Create a directory inside a node."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/fs/delete", Group: gFS, Handler: m((*App).handleFSDelete),
			Summary: "Delete a file or directory inside a node."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/fs/rename", Group: gFS, Handler: m((*App).handleFSRename),
			Summary: "Rename or move a path inside a node."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/fs/chmod", Group: gFS, Handler: m((*App).handleFSChmod),
			Summary: "Change a path's permission bits inside a node."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/fs/chown", Group: gFS, Handler: m((*App).handleFSChown),
			Summary: "Change a path's owner or group inside a node."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/fs/transfer", Group: gFS, Handler: m((*App).handleFSTransfer),
			Summary: "Copy a path from one node straight to another — the fast way to seed every cluster member."},

		// --- diagnostic captures ------------------------------------------------
		// pg_gather (PostgreSQL) + pt-stalk (MySQL family), run on the node itself.
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/pggather", Group: gCaptures, Handler: m((*App).handlePGGatherStatus),
			Summary: "Whether a pg_gather capture is running on this node, and how far it has got."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/pggather", Group: gCaptures, Handler: m((*App).handlePGGatherStart),
			Summary: "Start a pg_gather capture on a PostgreSQL node."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/pggather/download", Group: gCaptures, Media: mediaDownload, Handler: m((*App).handlePGGatherDownload),
			Summary: "Download the finished pg_gather report."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/ptstalk", Group: gCaptures, Handler: m((*App).handlePTStalkStatus),
			Summary: "Whether pt-stalk is running on this node, and what it has collected so far."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/ptstalk", Group: gCaptures, Handler: m((*App).handlePTStalkStart),
			Summary: "Start a pt-stalk capture on a MySQL-family node."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/ptstalk/download", Group: gCaptures, Media: mediaDownload, Handler: m((*App).handlePTStalkDownload),
			Summary: "Download the current pt-stalk capture as a gzipped archive."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/ptstalk/archives", Group: gCaptures, Handler: m((*App).handlePTStalkArchives),
			Summary: "The kept pt-stalk archives captured from this node."},
		// Kept captures, addressed by their own id rather than by node: an archive
		// outlives the node it came from, which is the point of keeping it.
		{Method: "GET", Path: "/api/ptstalk/archives", Group: gCaptures, Handler: m((*App).handleStalkArchives),
			Summary: "Every pt-stalk archive you have kept, newest first — they outlive the nodes they came from."},
		{Method: "GET", Path: "/api/ptstalk/archives/{aid}/download", Group: gCaptures, Media: mediaDownload, Handler: m((*App).handleArchiveDownload),
			Summary: "Download a kept pt-stalk archive."},
		{Method: "POST", Path: "/api/ptstalk/archives/{aid}/note", Group: gCaptures, Handler: m((*App).handleArchiveNote),
			Summary: "Annotate a kept archive with what was happening when it was captured."},
		{Method: "DELETE", Path: "/api/ptstalk/archives/{aid}", Group: gCaptures, Handler: m((*App).handleArchiveDelete),
			Summary: "Delete a kept pt-stalk archive and its tarball on disk."},

		// --- Stalk Summary ------------------------------------------------------
		// pt-k8s-debug-collector on a K3D cluster. Keyed to the frame, not a node:
		// the capture is of the whole cluster, and the k3s node it is taken
		// through is an implementation detail.
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/collect", Group: gCaptures, Handler: m((*App).handleK8sCollectStatus),
			Summary: "Whether a pt-k8s-debug-collector capture is running on this Kubernetes cluster."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/collect", Group: gCaptures, Handler: m((*App).handleK8sCollectStart),
			Summary: "Start a pt-k8s-debug-collector capture of this Kubernetes cluster."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/collect/dumps", Group: gCaptures, Handler: m((*App).handleK8sDumps),
			Summary: "The kept cluster-dump captures for this Kubernetes cluster."},
		{Method: "GET", Path: "/api/k8sdumps/{did}/download", Group: gCaptures, Media: mediaDownload, Handler: m((*App).handleK8sDumpDownload),
			Summary: "Download a kept cluster-dump archive."},
		{Method: "POST", Path: "/api/k8sdumps/{did}/note", Group: gCaptures, Handler: m((*App).handleK8sDumpNote),
			Summary: "Name or annotate a kept or uploaded cluster-dump: {\"note\"}, up to 300 characters; empty removes it."},
		{Method: "DELETE", Path: "/api/k8sdumps/{did}", Group: gCaptures, Handler: m((*App).handleK8sDumpDelete),
			Summary: "Delete a kept cluster-dump archive and its file on disk."},

		// ---- Operator Summary ----
		{Method: "GET", Path: "/api/opsummary/dumps", Group: gOpSum, Handler: m((*App).handleOpSummaryDumps),
			Summary: "Every cluster-dump you have kept, newest first — they outlive the clusters they came from."},
		{Method: "GET", Path: "/api/opsummary/clusters", Group: gOpSum, Handler: m((*App).handleOpSummaryClusters),
			Summary: "The running Kubernetes clusters a cluster-dump can be captured from, and whether a capture is running on each."},
		{Method: "POST", Path: "/api/opsummary/upload", Group: gOpSum, Media: mediaMultipart, Handler: m((*App).handleOpSummaryUpload),
			Summary: "Upload a pt-k8s-debug-collector cluster-dump and distil it into workload health, custom-resource status and operator errors."},
		{Method: "POST", Path: "/api/opsummary/dumps/{did}", Group: gOpSum, ReadOnly: true, Handler: m((*App).handleOpSummaryFromDump),
			Summary: "Analyse a cluster-dump already kept on this installation."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/opsummary", Group: gOpSum, ReadOnly: true, Handler: m((*App).handleOpSummaryNode),
			Summary: "Capture and analyse a Kubernetes cluster's cluster-dump in one request."},

		// --- Case Analysis: every piece of evidence about one incident, on one board ---
		{Method: "GET", Path: "/api/cases", Group: gCases, Handler: m((*App).handleCaseList),
			Summary: "Your investigations, newest change first, and what each kind of evidence can and cannot see."},
		{Method: "POST", Path: "/api/cases", Group: gCases, Handler: m((*App).handleCaseCreate),
			Summary: "Start an investigation: a title, and notes if you like. Evidence is added next."},
		{Method: "GET", Path: "/api/cases/{cid}", Group: gCases, Handler: m((*App).handleCaseGet),
			Summary: "One investigation: its frames and nodes, every item with the node it is on, its window and its clock, and the anchors that fixed the clocks."},
		{Method: "POST", Path: "/api/cases/{cid}", Group: gCases, Handler: m((*App).handleCaseUpdate),
			Summary: "Change an investigation's title or notes."},
		{Method: "DELETE", Path: "/api/cases/{cid}", Group: gCases, Handler: m((*App).handleCaseDelete),
			Summary: "Delete an investigation and every file in it."},
		{Method: "POST", Path: "/api/cases/{cid}/items", Group: gCases, Media: mediaMultipart, Handler: m((*App).handleCaseItems),
			Summary: "Add evidence — files, archives of files or a paste. Each is recognised, read for the node it is about and the time it covers, and placed on the board."},
		{Method: "POST", Path: "/api/cases/{cid}/items/{iid}/tag", Group: gCases, Handler: m((*App).handleCaseTag),
			Summary: "Retag an item: to a node, back to the tray, or back to the proposal; free tags; excluded from the reading; a clock offset by hand."},
		{Method: "DELETE", Path: "/api/cases/{cid}/items/{iid}", Group: gCases, Handler: m((*App).handleCaseItemDelete),
			Summary: "Remove an item and its file from an investigation."},
		{Method: "GET", Path: "/api/cases/{cid}/items/{iid}/raw", Group: gCases, Media: mediaDownload, Handler: m((*App).handleCaseItemRaw),
			Summary: "Download an item's file as it was added."},
		{Method: "POST", Path: "/api/cases/{cid}/items/{iid}/stalksummary", Group: gCases, ReadOnly: true, Handler: m((*App).handleCaseItemStalk),
			Summary: "Read a pt-stalk item in Stalk Summary's reader."},
		{Method: "POST", Path: "/api/cases/{cid}/logsummary", Group: gCases, ReadOnly: true, Handler: m((*App).handleCaseLogs),
			Summary: "Open the investigation's logs in Log Summary as one bundle, each under its node's name."},
		{Method: "GET", Path: "/api/cases/{cid}/reading", Group: gCases, Handler: m((*App).handleCaseReading),
			Summary: "Read an investigation: every reader's findings on its clock and nodes, joined across media into incidents, the questions they answer, and what is missing."},
		{Method: "GET", Path: "/api/cases/{cid}/report", Group: gCases, Media: mediaDownload, Handler: m((*App).handleCaseReport),
			Summary: "The investigation as a report: Markdown (format=md) or a self-contained page (format=html); redacted unless redact=0."},
		{Method: "GET", Path: "/api/cases/{cid}/export", Group: gCases, Media: mediaDownload, Handler: m((*App).handleCaseExport),
			Summary: "The whole investigation as one archive — its record and every item's file — to move it to another installation."},
		{Method: "POST", Path: "/api/cases/import", Group: gCases, Media: mediaMultipart, Handler: m((*App).handleCaseImport),
			Summary: "Make a new investigation from an exported archive; items whose file is missing or altered are left out and listed."},
		{Method: "POST", Path: "/api/cases/{cid}/topology", Group: gCases, Handler: m((*App).handleCaseTopology),
			Summary: "Add, rename, move, merge or remove nodes and frames by hand."},

		{Method: "POST", Path: "/api/stalksummary/upload", Group: gStalk, Media: mediaMultipart, Handler: m((*App).handleStalkUpload),
			Summary: "Upload a pt-stalk archive and turn it into timeline charts, verdicts and configuration advice."},
		{Method: "POST", Path: "/api/stalksummary/archive/{aid}", Group: gStalk, ReadOnly: true, Handler: m((*App).handleStalkFromArchive),
			Summary: "Analyse a pt-stalk archive already kept on this installation."},
		{Method: "GET", Path: "/api/stalksummary/catalogue", Group: gStalk, Handler: m((*App).handleStalkCatalogue),
			Summary: "The catalogue of MySQL status variables: each one's class (how it may be read) and what it is for."},
		{Method: "POST", Path: "/api/stalksummary/compare", Group: gStalk, ReadOnly: true, Handler: m((*App).handleStalkCompare),
			Summary: "Put two pt-stalk captures head to head and report what changed between them."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/stalksummary", Group: gStalk, ReadOnly: true, Handler: m((*App).handleStalkNode),
			Summary: "Capture and analyse a node's pt-stalk output in one request."},

		// --- Stock Market Sim ---------------------------------------------------
		// Node-scoped by URL for consistency, though the check itself only needs the
		// stack's network — see handleStockSimTest.
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/stocksim/test", Group: gStockSim, ReadOnly: true, Handler: m((*App).handleStockSimTest),
			Summary: "Test a hand-entered database connection from inside the stack network before deploying with it."},

		// --- Pager Panic --------------------------------------------------------
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/pagerpanic/selftest", Group: gPager, Handler: m((*App).handlePagerPanicSelfTest),
			Summary: "Play every task of the node's bank on its cluster, or the ones in {\"tasks\": [...]}: setup, checks, the task's solve script, checks again, cleanup."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/pagerpanic/selftest", Group: gPager, Handler: m((*App).handlePagerPanicSelfTestGet),
			Summary: "The latest self-test's progress and results, per task."},

		// --- Cluster Cadet ------------------------------------------------------
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/clustercadet/selftest", Group: gCadet, Handler: m((*App).handleClusterCadetSelfTest),
			Summary: "Play every lab of the content packs on the node's cluster, or the ones in {\"labs\": [...]}: preflight, setup, checks (not all passing yet), the lab's solve script, checks again (all passing), reset, preflight."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/clustercadet/selftest", Group: gCadet, Handler: m((*App).handleClusterCadetSelfTestGet),
			Summary: "The latest self-test's progress and results, per lab."},

		// --- Performance Sim ----------------------------------------------------
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/test", Group: gPerfSim, ReadOnly: true, Handler: m((*App).handlePerfSimTest),
			Summary: "Test a Performance Sim's manual connection from inside the stack network before deploying with it."},
		{Method: "GET", Path: "/api/perfsim/scenarios", Group: gPerfSim, Handler: m((*App).handlePerfSimScenarios),
			Summary: "The built-in performance scenarios: name, title, what each tests, and the engines and topologies it is for."},
		{Method: "GET", Path: "/api/perfsim/scenarios/{name}", Group: gPerfSim, Handler: m((*App).handlePerfSimScenario),
			Summary: "One built-in scenario as YAML, to read or to copy and change."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/state", Group: gPerfSim, Handler: perfSimProxy("GET", "/api/state"),
			Summary: "The sim's dashboard state: target, members, the timeline after ?since=, stressors and their impact, workload, objectives, baseline and the running scenario."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/workload", Group: gPerfSim, Handler: perfSimProxy("POST", "/api/workload"),
			Summary: "Replace the steady workload: {model: closed|open, threads, rate, pool, queue, timeoutMs, retry: {policy, max}, profile, keys: {dist, theta}, shape, seed}."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/objectives", Group: gPerfSim, Handler: perfSimProxy("POST", "/api/objectives"),
			Summary: "Set what the application needs, {p99Ms, errPct, lagS}: seconds that miss it are marked and counted per stressor."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/baseline", Group: gPerfSim, Handler: perfSimProxy("POST", "/api/baseline"),
			Summary: "Measure the last 20 seconds as the baseline every impact is compared with, and say whether it was stable."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/stop-all", Group: gPerfSim, Handler: perfSimProxy("POST", "/api/stop-all"),
			Summary: "Turn every stressor off and release every lock, pause, setting and condition they hold."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/dials/{dial}/start", Group: gPerfSim, Handler: perfSimProxy("POST", "/api/dials/{dial}/start"),
			Summary: "Turn a stressor on: {params, targets}. Settings outside what the stressor offers are brought inside it."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/dials/{dial}/stop", Group: gPerfSim, Handler: perfSimProxy("POST", "/api/dials/{dial}/stop"),
			Summary: "Turn a stressor off and release what it holds."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/scenarios/run", Group: gPerfSim, Handler: m((*App).handlePerfSimScenarioRun),
			Summary: "Run a scenario: YAML or JSON in the body, or ?library=NAME; ?set=key=value fills ${key} in it. One runs at a time; it ends passed, failed, aborted, invalid or stopped."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/scenarios/check", Group: gPerfSim, ReadOnly: true, Handler: m((*App).handlePerfSimScenarioCheck),
			Summary: "Check a scenario against this sim's stressors and members without running it."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/scenarios/current", Group: gPerfSim, Handler: perfSimProxy("GET", "/api/scenarios/current"),
			Summary: "The running or last scenario: its steps, expectations checked so far, and its outcome."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/scenarios/stop", Group: gPerfSim, Handler: perfSimProxy("POST", "/api/scenarios/stop"),
			Summary: "Stop the running scenario and release everything it started."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/runs", Group: gPerfSim, Handler: m((*App).handlePerfSimRuns),
			Summary: "The sim's recorded runs and scenario results, newest first: those kept in the data folder and any the sim has not handed over yet."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/runs/{rid}", Group: gPerfSim, Handler: m((*App).handlePerfSimRun),
			Summary: "One run in full: timeline, latency histograms, stressor bands and impacts, events, workload, objectives and scenario result (?download=1 as a file)."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/runs/{rid}/report", Group: gPerfSim, Handler: m((*App).handlePerfSimReport),
			Summary: "One run as a self-contained HTML page — summary, charts with the stressors shaded, impacts, expectations and events — or with ?vs=RUN the two compared, vs as the reference (?download=1 as a file). Drawn by a running sim of the stack."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/compare", Group: gPerfSim, Handler: m((*App).handlePerfSimCompare),
			Summary: "Run ?b= measured against run ?a=: throughput, latency percentiles, errors by kind, lag, the same stressors side by side, and what makes the two hard to compare."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/perfsim/heatmap", Group: gPerfSim, Handler: perfSimProxy("GET", "/api/heatmap"),
			Summary: "The workload's latency distribution per second over the sim's timeline, as counts in latency cells."},

		// --- Samba AD DC --------------------------------------------------------
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/samba/users", Group: gSamba, Handler: m((*App).handleSambaUsers),
			Summary: "Directory users on a Samba AD DC node."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/samba/users", Group: gSamba, Handler: m((*App).handleSambaUserCreate),
			Summary: "Create a directory user on a Samba AD DC node."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/samba/users/update", Group: gSamba, Handler: m((*App).handleSambaUserUpdate),
			Summary: "Change a Samba directory user's attributes."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/samba/users/password", Group: gSamba, Handler: m((*App).handleSambaUserPassword),
			Summary: "Set a Samba directory user's password."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/samba/users/delete", Group: gSamba, Handler: m((*App).handleSambaUserDelete),
			Summary: "Delete a Samba directory user."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/samba/groups", Group: gSamba, Handler: m((*App).handleSambaGroups),
			Summary: "Directory groups on a Samba AD DC node, with their members."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/samba/groups", Group: gSamba, Handler: m((*App).handleSambaGroupCreate),
			Summary: "Create a directory group on a Samba AD DC node."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/samba/groups/members", Group: gSamba, Handler: m((*App).handleSambaGroupMembers),
			Summary: "Replace a Samba directory group's membership."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/samba/groups/delete", Group: gSamba, Handler: m((*App).handleSambaGroupDelete),
			Summary: "Delete a Samba directory group."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/samba/krb5", Group: gSamba, Handler: m((*App).handleSambaKrb5),
			Summary: "The `krb5.conf` a client needs to authenticate against this domain."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/samba/targets", Group: gSamba, Handler: m((*App).handleSambaTargets),
			Summary: "The database nodes in this stack a Kerberos service principal can be minted for."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/samba/principals", Group: gSamba, Handler: m((*App).handleSambaPrincipals),
			Summary: "Kerberos service principals registered in the domain."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/samba/principals", Group: gSamba, Handler: m((*App).handleSambaPrincipalCreate),
			Summary: "Register a Kerberos service principal for a database node."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/samba/keytab", Group: gSamba, Handler: m((*App).handleSambaKeytab),
			Summary: "Export a principal's keytab so the database node can accept GSSAPI logins."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/samba/cert", Group: gSamba, Handler: m((*App).handleSambaCert),
			Summary: "Issue or reissue the Samba node's LDAPS certificate from the Intranet CA."},

		// --- Data Generator -----------------------------------------------------
		{Method: "GET", Path: "/api/datagen/connections", Group: gDataGen, Handler: m((*App).handleDataGenConnections),
			Summary: "The deployed database nodes the Data Generator can write to."},
		{Method: "GET", Path: "/api/datagen/stacks/{id}/nodes/{nid}/databases", Group: gDataGen, Handler: m((*App).handleDataGenDatabases),
			Summary: "The databases on a node, as the generator sees them."},
		{Method: "GET", Path: "/api/datagen/stacks/{id}/nodes/{nid}/tables", Group: gDataGen, Handler: m((*App).handleDataGenTables),
			Summary: "The tables or collections in a database, with their current row counts."},
		{Method: "POST", Path: "/api/datagen/stacks/{id}/nodes/{nid}/sample-schema", Group: gDataGen, Handler: m((*App).handleDataGenSampleSchema),
			Summary: "Create and fill the dbcanvas_sample database (the starter scenario: customers and orders), for a node with nothing to fill yet. When it already exists, nothing changes."},
		{Method: "GET", Path: "/api/datagen/stacks/{id}/nodes/{nid}/columns", Group: gDataGen, Handler: m((*App).handleDataGenColumns),
			Summary: "A table's columns and inferred generators, which is what the form is built from."},
		{Method: "POST", Path: "/api/datagen/stacks/{id}/nodes/{nid}/preview", Group: gDataGen, ReadOnly: true, Handler: m((*App).handleDataGenPreview),
			Summary: "Generate a handful of sample rows without writing them, to check the shape before committing."},
		{Method: "POST", Path: "/api/datagen/stacks/{id}/nodes/{nid}/generate", Group: gDataGen, Handler: m((*App).handleDataGenGenerate),
			Summary: "Start a generation job and return its id. Progress is polled from the job endpoint."},
		{Method: "POST", Path: "/api/datagen/stacks/{id}/nodes/{nid}/generate-set/plan", Group: gDataGen, Handler: m((*App).handleDataGenSetPlan), ReadOnly: true,
			Summary: "Plan a fill of several existing tables: their order from the foreign keys, a row count for each and any cycle that has to be broken. Writes nothing."},
		{Method: "POST", Path: "/api/datagen/stacks/{id}/nodes/{nid}/generate-set", Group: gDataGen, Handler: m((*App).handleDataGenSet),
			Summary: "Fill several existing tables in one job, parents first, and return the job id."},
		{Method: "GET", Path: "/api/datagen/templates", Group: gDataGen, Handler: m((*App).handleDataGenTemplates),
			Summary: "Saved column templates, newest first; ?engine= and ?signature= (from the columns endpoint) narrow it to the ones that fit a table."},
		{Method: "POST", Path: "/api/datagen/templates", Group: gDataGen, Handler: m((*App).handleSaveDataGenTemplate),
			Summary: "Save a column template, or import one sent as YAML. The same name for the same table shape replaces the earlier one."},
		{Method: "GET", Path: "/api/datagen/templates/{tid}", Group: gDataGen, Handler: m((*App).handleDataGenTemplate),
			Summary: "One saved template; ?format=yaml downloads it as a YAML file to import elsewhere."},
		{Method: "DELETE", Path: "/api/datagen/templates/{tid}", Group: gDataGen, Handler: m((*App).handleDeleteDataGenTemplate),
			Summary: "Delete a saved template."},
		{Method: "GET", Path: "/api/datagen/jobs/{job}", Group: gDataGen, Handler: m((*App).handleDataGenJob),
			Summary: "A generation job's progress, throughput and any error that stopped it."},
		{Method: "POST", Path: "/api/datagen/jobs/{job}/cancel", Group: gDataGen, Handler: m((*App).handleDataGenCancel),
			Summary: "Cancel a running generation job. Rows already written stay written."},
		{Method: "GET", Path: "/api/datagen/jobs/{job}/file", Group: gDataGen, Handler: m((*App).handleDataGenJobFile),
			Summary: "Download the SQL, CSV or NDJSON file a job with output set wrote (kept in ~/.dbcanvas/datagen-files)."},
		{Method: "GET", Path: "/api/datagen/jobs", Group: gDataGen, Handler: m((*App).handleDataGenJobs),
			Summary: "Running and recent generation jobs, newest first, from memory and the kept history (?stackId= narrows it to one stack)."},
		{Method: "POST", Path: "/api/datagen/stacks/{id}/nodes/{nid}/test-insert", Group: gDataGen, Handler: m((*App).handleDataGenTestInsert),
			Summary: "Insert a few generated rows inside a transaction that is rolled back, and say which column the table refuses, if any."},
		{Method: "POST", Path: "/api/datagen/stacks/{id}/nodes/{nid}/valkey/preview", Group: gDataGen, ReadOnly: true, Handler: m((*App).handleValkeyPreview),
			Summary: "The commands the first Valkey keys would be written with, and how many keys the database holds now. Writes nothing."},
		{Method: "POST", Path: "/api/datagen/stacks/{id}/nodes/{nid}/valkey", Group: gDataGen, Handler: m((*App).handleValkeyGenerate),
			Summary: "Write keys to a standalone Valkey node: a key pattern, a count, a type (string, hash, list, set, zset), values and an optional TTL. Returns the job id."},
		{Method: "GET", Path: "/api/datagen/scenarios", Group: gDataGen, Handler: m((*App).handleScenarios),
			Summary: "The scenarios (related schemas the generator creates and fills in one job), with their tables and row counts at scale 1."},
		{Method: "POST", Path: "/api/datagen/scenarios", Group: gDataGen, Handler: m((*App).handleImportScenario),
			Summary: "Import a scenario defined in YAML alone (the body); it is checked, test-generated and kept in ~/.dbcanvas/scenarios. ?replace=1 replaces one of the same name."},
		{Method: "DELETE", Path: "/api/datagen/scenarios/{name}", Group: gDataGen, Handler: m((*App).handleDeleteScenario),
			Summary: "Remove an imported scenario. Built-in scenarios cannot be removed; data sets made from it stay."},
		{Method: "GET", Path: "/api/datagen/scenarios/{name}", Group: gDataGen, Handler: m((*App).handleScenario),
			Summary: "One scenario's definition, with its DDL for an engine (?engine=mysql, postgres or mongodb)."},
		{Method: "POST", Path: "/api/datagen/stacks/{id}/nodes/{nid}/scenario/preview", Group: gDataGen, ReadOnly: true, Handler: m((*App).handleScenarioPreview),
			Summary: "What a scenario run would create on the node: its DDL, row counts, sample rows, size, and what is at the target database now. Writes nothing."},
		{Method: "POST", Path: "/api/datagen/stacks/{id}/nodes/{nid}/scenario", Group: gDataGen, Handler: m((*App).handleScenarioRun),
			Summary: "Create a scenario's database and tables on the node and fill them, as one job. Returns the job id."},
		{Method: "GET", Path: "/api/datagen/stacks/{id}/nodes/{nid}/datasets", Group: gDataGen, Handler: m((*App).handleDataSets),
			Summary: "The databases on the node that a scenario created, with the scenario, scale, seed and date each was made with."},
		{Method: "DELETE", Path: "/api/datagen/stacks/{id}/nodes/{nid}/datasets/{db}", Group: gDataGen, Handler: m((*App).handleDataSetDrop),
			Summary: "Drop a database a scenario created (confirm with ?confirm= and its name). A database without the scenario marker is refused."},

		// --- Query Runner -------------------------------------------------------
		{Method: "GET", Path: "/api/queryrun/targets", Group: gQueryRun, Handler: m((*App).handleQueryRunTargets),
			Summary: "The nodes a query can be run against, grouped by stack."},
		{Method: "POST", Path: "/api/queryrun/runs", Group: gQueryRun, Handler: m((*App).handleQueryRunStart),
			Summary: "Start a run: {v: 2, scenario, cards, cleanupSQL, expect}. Each card is a group of sessions running Setup, Body and Teardown on its own connections, with start, run-condition and stop rules. A body without v reads the first version's queries. A 400 lists problems with their card and field."},
		{Method: "GET", Path: "/api/queryrun/runs", Group: gQueryRun, Handler: m((*App).handleQueryRunList),
			Summary: "Runs in memory, newest first; ?state=running gives the running ones, for a page that reloads to reattach."},
		{Method: "GET", Path: "/api/queryrun/runs/{id}", Group: gQueryRun, Handler: m((*App).handleQueryRunStatus),
			Summary: "A run's snapshot: phase, outcome, each card's status, totals, error classes, and its per-second series and session segments from ?since=<second> on."},
		{Method: "POST", Path: "/api/queryrun/runs/{id}/stop", Group: gQueryRun, Handler: m((*App).handleQueryRunStop),
			Summary: "Stop a run. Statements in flight are ended on the server (KILL QUERY, pg_cancel_backend), except on a card that leaves them running."},
		{Method: "POST", Path: "/api/queryrun/runs/{id}/kill", Group: gQueryRun, Handler: m((*App).handleQueryRunKillLeft),
			Summary: "End a statement a card left running: {card, session}."},
		{Method: "GET", Path: "/api/queryrun/runs/{id}/statements", Group: gQueryRun, Handler: m((*App).handleQueryRunStatements),
			Summary: "A card's statement log: ?card=&from=&to= (ms from the run's start)&class=."},
		{Method: "POST", Path: "/api/queryrun/gate-test", Group: gQueryRun, Handler: m((*App).handleQueryRunGateTest),
			Summary: "Test a run condition against a server now: {stackId, nodeId, gate}; answers the matching sessions, or the metric's value, and whether it is open."},
		{Method: "GET", Path: "/api/queryrun/history", Group: gQueryRun, Handler: m((*App).handleQueryRunHistory),
			Summary: "Your previous query runs, with their figures."},
		{Method: "GET", Path: "/api/queryrun/runs/{id}/evidence", Group: gQueryRun, Handler: m((*App).handleQueryRunEvidence),
			Summary: "A run's evidence from each server it touched: per-second lanes (status deltas, session states, locks), log lines (error log, slow log, server log), snapshot marks, settings read and changed, readings. ?server=&source=lane|logs|snapshots|settings&from=&to= (ms); ?snapshot=<id> for one whole snapshot."},
		{Method: "POST", Path: "/api/queryrun/runs/{id}/evidence/snapshot", Group: gQueryRun, Handler: m((*App).handleQueryRunEvidenceSnapshot),
			Summary: "Take an evidence snapshot now on a running run: {server?, take?: [stacks|gcore]}."},
		{Method: "POST", Path: "/api/queryrun/runs/{id}/evidence/case", Group: gQueryRun, Handler: m((*App).handleQueryRunEvidenceCase),
			Summary: "Hand a run's evidence to Investigations as one new investigation: {title?}. Answers its id (caseId)."},
		{Method: "GET", Path: "/api/queryrun/runs/{id}/report.md", Group: gQueryRun, Handler: m((*App).handleQueryRunReport),
			Summary: "A run as a Markdown report: cards, timeline lanes, per-second figures, error classes, Expected vs seen, statements left running; ?from=&to= (ms from the run's start) for a range."},
		{Method: "GET", Path: "/api/queryrun/scenarios", Group: gQueryRun, Handler: m((*App).handleQRScenarios),
			Summary: "Saved scenarios and presets, each with its title, engines, cards, longest duration and preset true/false."},
		{Method: "POST", Path: "/api/queryrun/scenarios", Group: gQueryRun, Handler: m((*App).handleQRScenarioSave),
			Summary: "Save a scenario (JSON or YAML), named from its title; a preset's name gets -mine."},
		{Method: "GET", Path: "/api/queryrun/scenarios/{name}", Group: gQueryRun, Handler: m((*App).handleQRScenario),
			Summary: "One scenario with its problems; ?format=yaml downloads its file."},
		{Method: "POST", Path: "/api/queryrun/scenarios/{name}", Group: gQueryRun, Handler: m((*App).handleQRScenarioSave),
			Summary: "Save or replace a scenario under this name. A preset is refused: Duplicate it."},
		{Method: "DELETE", Path: "/api/queryrun/scenarios/{name}", Group: gQueryRun, Handler: m((*App).handleQRScenarioDelete),
			Summary: "Delete one of your scenarios. A preset is refused."},
		{Method: "POST", Path: "/api/queryrun/scenarios/{name}/duplicate", Group: gQueryRun, Handler: m((*App).handleQRScenarioDuplicate),
			Summary: "An editable copy of a preset or a scenario, among your scenarios."},
		{Method: "POST", Path: "/api/queryrun/runs/{id}/take", Group: gQueryRun, Handler: m((*App).handleQueryRunTake),
			Summary: "Take from inside a server of the run: {server, kind: stacks | gcore | abort, samples, intervalMs, install, confirm}. Stacks samples every thread with gdb (it pauses the server briefly); gcore writes a live core and collects it for the Core Dump Analyzer; abort sends mysqld SIGABRT and needs confirm set to the server's name."},
		{Method: "GET", Path: "/api/queryrun/runs/{id}/takes", Group: gQueryRun, Handler: m((*App).handleQueryRunTakes),
			Summary: "A run's takes (stacks, cores) and faults, with their state."},
		{Method: "POST", Path: "/api/queryrun/nodes/needs", Group: gQueryRun, Handler: m((*App).handleQueryRunNodeNeeds),
			Summary: "What a node offers for stacks, cores and faults: {stackId, nodeId}. Answers VM or container, gdb, ptrace, core_file, core_pattern, the data directory's mount and a prepared slow disk, and what is missing."},
		{Method: "POST", Path: "/api/queryrun/nodes/prepare-slow-disk", Group: gQueryRun, Handler: m((*App).handleQueryRunPrepareSlowDisk),
			Summary: "Put a VM node's data directory on a disk the delay, fsfreeze and dmsuspend faults can act on: {stackId, nodeId, sizeGB, confirm: the server's name}. A loop-mounted image behind dm-delay (0 ms to start); restarts the server. Not kept across a reboot of the node."},
		{Method: "POST", Path: "/api/queryrun/nodes/undo-slow-disk", Group: gQueryRun, Handler: m((*App).handleQueryRunUndoSlowDisk),
			Summary: "Put the data directory back on the node's own disk, with its current data: {stackId, nodeId, confirm}. Restarts the server."},

		// --- Database Explorer --------------------------------------------------
		// A connection is named by an opaque id and nothing else: there is no
		// endpoint here that takes a host, a user or a password, and every one of
		// them re-resolves the id against the caller's own stacks before it acts.
		// See app/dbexplorer_discover.go.
		{Method: "GET", Path: "/api/dbexplorer/connections", Group: gExplorer, Handler: m((*App).handleDexConnections),
			Summary: "Every database DBCanvas has deployed that you may reach, grouped by stack and engine, with no credentials in the answer."},
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}", Group: gExplorer, Handler: m((*App).handleDexConnectionInfo),
			Summary: "One connection, with the server version read from the database itself."},
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}/databases", Group: gExplorer, Handler: m((*App).handleDexDatabases),
			Summary: "The databases (or Valkey keyspaces) on a connection."},
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}/schemas", Group: gExplorer, Handler: m((*App).handleDexSchemas),
			Summary: "The schemas in a database, for the engines that have a schema level."},
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}/objects", Group: gExplorer, Handler: m((*App).handleDexObjects),
			Summary: "One level of the object tree: tables, views, collections or keys, paged and filtered."},
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}/object", Group: gExplorer, Handler: m((*App).handleDexObjectDetail),
			Summary: "One object described: columns, indexes, constraints, foreign keys, size and DDL."},
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}/viewdata", Group: gExplorer, Handler: m((*App).handleDexViewData),
			Summary: "The first page of an object's rows, documents or values, bounded by the result limit."},
		{Method: "POST", Path: "/api/dbexplorer/query", Group: gExplorer, Handler: m((*App).handleDexQuery),
			Summary: "Run SQL, a MongoDB find or aggregation, or a Valkey command, and return one engine-neutral result."},
		{Method: "POST", Path: "/api/dbexplorer/cancel", Group: gExplorer, ReadOnly: true, Handler: m((*App).handleDexCancel),
			Summary: "Cancel one of your in-flight Database Explorer queries."},
		{Method: "POST", Path: "/api/dbexplorer/mutate", Group: gExplorer, Handler: m((*App).handleDexMutate),
			Summary: "Insert, update or delete one row, document or key — or preview the statement without running it."},
		{Method: "POST", Path: "/api/dbexplorer/expose", Group: gExplorer, Handler: m((*App).handleDexExpose),
			Summary: "Give a Kubernetes database an address the Query Runner and Benchmark can dial, by adding a Service beside the operator's own."},
		{Method: "POST", Path: "/api/dbexplorer/unexpose", Group: gExplorer, Handler: m((*App).handleDexUnexpose),
			Summary: "Remove the Service DBCanvas added for the tools, leaving the cluster as it was."},
		{Method: "GET", Path: "/api/dbexplorer/history", Group: gExplorer, Handler: m((*App).handleDexHistory),
			Summary: "Your Database Explorer query history: what ran, where, how long it took and whether it worked."},
		{Method: "DELETE", Path: "/api/dbexplorer/history", Group: gExplorer, Handler: m((*App).handleDexClearHistory),
			Summary: "Clear your whole Database Explorer query history."},
		{Method: "DELETE", Path: "/api/dbexplorer/history/{hid}", Group: gExplorer, Handler: m((*App).handleDexDeleteHistory),
			Summary: "Delete one entry from your Database Explorer query history."},
		{Method: "GET", Path: "/api/dbexplorer/saved", Group: gExplorer, Handler: m((*App).handleDexSavedList),
			Summary: "Your saved Database Explorer queries and snippets."},
		{Method: "POST", Path: "/api/dbexplorer/saved", Group: gExplorer, Handler: m((*App).handleDexSaveQuery),
			Summary: "Save a query or snippet under a name, with its engine, folder, description and the values of its parameters. With an id, change the one that is there."},
		{Method: "DELETE", Path: "/api/dbexplorer/saved/{sid}", Group: gExplorer, Handler: m((*App).handleDexDeleteSaved),
			Summary: "Delete one of your saved Database Explorer queries."},

		// --- Packet Inspector ---------------------------------------------------
		// Ranges are query parameters on the list/timeline endpoints, so the timeline
		// can be zoomed and paged without re-capturing (see pktinspect.go).
		{Method: "GET", Path: "/api/pktinspect/targets", Group: gPkt, Handler: m((*App).handlePktTargets),
			Summary: "The database nodes a packet capture can run on, and which port each speaks."},
		{Method: "GET", Path: "/api/pktinspect/taps", Group: gPkt, Handler: m((*App).handlePktTaps),
			Summary: "Every running node a tap can be put on, database or not: a client, the Intranet, a directory, a proxy."},
		{Method: "GET", Path: "/api/pktinspect/captures", Group: gPkt, Handler: m((*App).handlePktList),
			Summary: "Your packet captures, running and finished."},
		{Method: "POST", Path: "/api/pktinspect/captures", Group: gPkt, Handler: m((*App).handlePktStart),
			Summary: "Start a tcpdump capture on a node, bounded by duration, size or packet count; with taps, on several nodes at once, read as one capture."},
		{Method: "POST", Path: "/api/pktinspect/upload", Group: gPkt, Media: mediaMultipart, Handler: m((*App).handlePktUpload),
			Summary: "Upload a `.pcap` captured elsewhere and decode it here, optionally with the server log beside it; several files are read as one capture, a tap each."},
		{Method: "DELETE", Path: "/api/pktinspect/captures/{id}", Group: gPkt, Handler: m((*App).handlePktDelete),
			Summary: "Delete a capture, from memory and from the data folder."},
		{Method: "GET", Path: "/api/pktinspect/captures/{id}", Group: gPkt, Handler: m((*App).handlePktGet),
			Summary: "A capture's state, its summary counters and what protocol was decoded."},
		{Method: "POST", Path: "/api/pktinspect/captures/{id}/stop", Group: gPkt, Handler: m((*App).handlePktStop),
			Summary: "Stop a running capture and decode what it collected."},
		{Method: "GET", Path: "/api/pktinspect/captures/{id}/packets", Group: gPkt, Handler: m((*App).handlePktPackets),
			Summary: "A page of decoded packets, filtered and ranged by query parameters."},
		{Method: "GET", Path: "/api/pktinspect/captures/{id}/packets/{no}", Group: gPkt, Handler: m((*App).handlePktPacket),
			Summary: "One packet in full: its fields, its bytes, and the exchange it belongs to."},
		{Method: "GET", Path: "/api/pktinspect/captures/{id}/timeline", Group: gPkt, Handler: m((*App).handlePktTimeline),
			Summary: "The capture bucketed over time, for the zoomable timeline."},
		{Method: "GET", Path: "/api/pktinspect/captures/{id}/download", Group: gPkt, Media: mediaDownload, Handler: m((*App).handlePktDownload),
			Summary: "Download the raw `.pcap`, to open in Wireshark."},
		// The error-log side: the MY-xxxxxx records a capture is blind to by
		// construction (aborted connections, DNS, TLS, listener).
		{Method: "GET", Path: "/api/pktinspect/captures/{id}/serverlog", Group: gPkt, Handler: m((*App).handlePktServerLog),
			Summary: "The server-log records from the capture's window that no capture could see — aborts, TLS, DNS, listener."},
		// Paths, actions, recipes, expectations and Try it (pktpath.go, pktaction.go,
		// pktrecipe.go, pktexpect.go, pkttryit.go).
		{Method: "GET", Path: "/api/pktinspect/paths", Group: gPkt, Handler: m((*App).handlePktPaths),
			Summary: "Proposed taps for a path from one node to another, from the stack's design: the two ends, the server's directory, KDC, DNS, vault and proxy, cluster members on request, and the narrowest filter for each tap."},
		{Method: "GET", Path: "/api/pktinspect/recipes", Group: gPkt, Handler: m((*App).handlePktRecipes),
			Summary: "The capture recipes: a path, an action, expectations and what you will see, for a directory login, a proxy, a failover and more."},
		{Method: "GET", Path: "/api/pktinspect/recipes/{name}", Group: gPkt, Handler: m((*App).handlePktRecipe),
			Summary: "One capture recipe in full; `?format=yaml` gives its file."},
		{Method: "POST", Path: "/api/pktinspect/prepare", Group: gPkt, Handler: m((*App).handlePktPrepare),
			Summary: "What a directory or Kerberos recipe's login needs on its path (the directory user, the database account mapped to it, the server's LDAP or Kerberos settings, keytab and client tools); with `create` the missing user and account are made, labelled as Packets', and the user's generated password is in this answer only."},
		{Method: "POST", Path: "/api/pktinspect/prepare/cleanup", Group: gPkt, Handler: m((*App).handlePktPrepareCleanup),
			Summary: "Remove the directory user and database account Packets made for a recipe's login: only what carries the Packets label."},
		{Method: "GET", Path: "/api/pktinspect/captures/{id}/expect", Group: gPkt, Handler: m((*App).handlePktExpect),
			Summary: "The capture's recipe expectations, expected against seen."},
		{Method: "POST", Path: "/api/pktinspect/captures/{id}/expect", Group: gPkt, Handler: m((*App).handlePktExpect),
			Summary: "Check the given expectations against a finished capture."},
		{Method: "POST", Path: "/api/pktinspect/captures/{id}/tryit", Group: gPkt, Handler: m((*App).handlePktTryIt),
			Summary: "Add a delay to one node for one run, confirmed with its name, repeat the capture with the same taps and action, remove the delay, and link the two captures."},
		// Reading a capture as messages, exchanges and chains (pktexchange.go, pktchain.go,
		// pktview.go): built on first use and kept with the decode.
		{Method: "GET", Path: "/api/pktinspect/captures/{id}/exchanges", Group: gPkt, Handler: m((*App).handlePktExchanges),
			Summary: "A page of exchanges (a request and what answered it, with duration and outcome), ranged and filtered with the filter language."},
		{Method: "GET", Path: "/api/pktinspect/captures/{id}/chains", Group: gPkt, Handler: m((*App).handlePktChains),
			Summary: "The capture's chains (an operation and the exchanges it caused across hosts), with a summary each."},
		{Method: "GET", Path: "/api/pktinspect/captures/{id}/chains/{cid}", Group: gPkt, Handler: m((*App).handlePktChain),
			Summary: "One chain: its tree with link rules, where its time went, its round trips per host pair and its findings."},
		{Method: "GET", Path: "/api/pktinspect/captures/{id}/findings", Group: gPkt, Handler: m((*App).handlePktFindings),
			Summary: "Findings read from the chains (reason on another hop, time in a dependency, secrets in the clear…) and per-frame issues by message."},
		{Method: "GET", Path: "/api/pktinspect/captures/{id}/overview", Group: gPkt, Handler: m((*App).handlePktOverview),
			Summary: "One lane per pair of hosts that talked: exchanges and errors bucketed over the window."},
		{Method: "GET", Path: "/api/pktinspect/captures/{id}/ladder", Group: gPkt, Handler: m((*App).handlePktLadder),
			Summary: "The Ladder's rows for a window at one level (chains, exchanges, messages or frames), with lifelines in path order."},

		// --- Log Summary --------------------------------------------------------
		{Method: "GET", Path: "/api/logsummary/targets", Group: gLog, Handler: m((*App).handleLogTargets),
			Summary: "The nodes, clusters and Kubernetes frames whose logs can be collected."},
		{Method: "GET", Path: "/api/logsummary/bundles", Group: gLog, Handler: m((*App).handleLogList),
			Summary: "Your log bundles, collected and uploaded."},
		{Method: "POST", Path: "/api/logsummary/collect", Group: gLog, Handler: m((*App).handleLogCollect),
			Summary: "Collect several nodes' logs in one request and read them as a single timeline."},
		{Method: "POST", Path: "/api/logsummary/upload", Group: gLog, Media: mediaMultipart, Handler: m((*App).handleLogUpload),
			Summary: "Upload log files from elsewhere and classify them the same way."},
		{Method: "GET", Path: "/api/logsummary/bundles/{id}", Group: gLog, Handler: m((*App).handleLogGet),
			Summary: "A bundle's sources, its verdict, and the counts behind it."},
		{Method: "DELETE", Path: "/api/logsummary/bundles/{id}", Group: gLog, Handler: m((*App).handleLogDelete),
			Summary: "Delete a log bundle."},
		{Method: "GET", Path: "/api/logsummary/bundles/{id}/events", Group: gLog, Handler: m((*App).handleLogEvents),
			Summary: "A page of classified events, filtered by severity, class, node or time."},
		{Method: "GET", Path: "/api/logsummary/bundles/{id}/timeline", Group: gLog, Handler: m((*App).handleLogTimeline),
			Summary: "The bundle bucketed over time, per source, for the swimlane."},
		{Method: "GET", Path: "/api/logsummary/bundles/{id}/at", Group: gLog, Handler: m((*App).handleLogAt),
			Summary: "What every node was doing at one instant — the cross-member snapshot."},
		{Method: "GET", Path: "/api/logsummary/bundles/{id}/sources/{src}/raw", Group: gLog, Media: mediaDownload, Handler: m((*App).handleLogRaw),
			Summary: "Download one source's log exactly as it was read."},
		{Method: "POST", Path: "/api/logsummary/bundles/{id}/evidence", Group: gLog, Handler: m((*App).handleLogEvidence),
			Summary: "Add pasted host output (journal, kernel log) to a bundle as a source about one node, and read the bundle again: a silent end it covers is settled by it."},
		{Method: "GET", Path: "/api/logsummary/bundles/{id}/reproduce", Group: gLog, Handler: m((*App).handleLogReproduce),
			Summary: "Generate for one incident (?incident=inc-N): what was done, read from the logs, and the steps, lab, Performance Sim scenario and runbook that would make the same lines appear."},
		{Method: "POST", Path: "/api/logsummary/bundles/{id}/reproduce/run", Group: gLog, Handler: m((*App).handleLogRunStart),
			Summary: "Run in DBCanvas: build Generate's lab for one incident ({\"incident\":\"inc-N\"}), carry out its actions on the lab, collect the lab's logs and compare them with the original record for record. Needs the scope that deploys stacks."},
		{Method: "POST", Path: "/api/logsummary/bundles/{id}/annotations", Group: gLog, Handler: m((*App).handleLogAnnotate),
			Summary: "Pin a note to an incident ({\"incident\":\"inc-N\",\"text\":…}) or a line ({\"src\":0,\"line\":12,\"text\":…}); \"truth\": true marks it as what was actually done. {\"delete\":\"note-…\"} removes one."},
		{Method: "POST", Path: "/api/logsummary/bundles/{id}/promote", Group: gLog, Handler: m((*App).handleLogPromote),
			Summary: "Add a bundle to the lab as a case: {\"name\", \"title\", \"files\":[{\"src\",\"name\",\"data\"}] (every source, already redacted), \"actions\":[{\"note\",\"do\",\"node\",\"by\"}]} where each action is a note marked as what was done. What the case must find is the findings of the incidents those notes are pinned to."},
		{Method: "GET", Path: "/api/logsummary/bundles/{id}/report", Group: gLog, Media: mediaDownload, Handler: m((*App).handleLogReport),
			Summary: "The page as Markdown: what happened with each incident's steps and the lines they cite, what else fits and how to settle it, similar lab cases, notes, and the verdict."},
		{Method: "GET", Path: "/api/logsummary/bundles/{id}/dbcanvas", Group: gLog, Handler: m((*App).handleLogLayer),
			Summary: "The DBCanvas layer of a collected bundle: what DBCanvas did and saw on the stack during the window (starts, stops, switchovers, Performance Sim faults, runs, role changes, alerts), and which incidents it confirms."},
		{Method: "GET", Path: "/api/logsummary/lab", Group: gLog, Handler: m((*App).handleLogLab),
			Summary: "The lab cases the readings are checked against (shipped and saved from runs), the coverage matrix of topology against what was done, and for each record kind and finding the cases that exercise it."},
		{Method: "GET", Path: "/api/logsummary/compare", Group: gLog, Handler: m((*App).handleLogCompare),
			Summary: "Compare two bundles (?a=&b=), or a bundle with itself (?a= alone): each incident paired with the most similar one, record by record, with how long each lasted."},
		{Method: "GET", Path: "/api/logsummary/runs", Group: gLog, Handler: m((*App).handleLogRuns),
			Summary: "The Run in DBCanvas runs, newest first (?bundle= for one bundle's)."},
		{Method: "GET", Path: "/api/logsummary/runs/{run}", Group: gLog, Handler: m((*App).handleLogRun),
			Summary: "One run as far as it has got: its phase, log, the actions carried out, the reproduction's bundle and the match report."},
		{Method: "GET", Path: "/api/logsummary/bundles/{id}/sources/{src}/lines", Group: gLog, Handler: m((*App).handleLogLines),
			Summary: "A range of one source's lines, with every record explained: what it is, what it means here, what else writes it, and the findings that rest on it."},
		{Method: "POST", Path: "/api/logsummary/bundles/{id}/offset", Group: gLog, Handler: m((*App).handleLogOffset),
			Summary: "Correct a source's clock offset so its events line up with the rest of the timeline."},

		// --- FTDC Summary -------------------------------------------------------
		{Method: "GET", Path: "/api/ftdc/targets", Group: gFTDC, Handler: m((*App).handleFTDCTargets),
			Summary: "The MongoDB nodes whose `diagnostic.data` can be read."},
		{Method: "POST", Path: "/api/ftdc/upload", Group: gFTDC, Media: mediaMultipart, Handler: m((*App).handleFTDCUpload),
			Summary: "Upload `diagnostic.data` files and turn them into charts and verdicts."},
		{Method: "POST", Path: "/api/ftdc/compare", Group: gFTDC, ReadOnly: true, Handler: m((*App).handleFTDCCompare),
			Summary: "Compare two FTDC windows and report what moved between them."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/ftdc", Group: gFTDC, ReadOnly: true, Handler: m((*App).handleFTDCNode),
			Summary: "Read a running mongod's own `diagnostic.data` straight off the node."},

		// MongoDB diagnosis: several processes' diagnostic data and logs read together.
		{Method: "GET", Path: "/api/mongodiag", Group: gFTDC, Handler: m((*App).handleMDList),
			Summary: "The MongoDB diagnosis workspaces kept for this account."},
		{Method: "POST", Path: "/api/mongodiag/open", Group: gFTDC, ReadOnly: true, Handler: m((*App).handleMDOpen),
			Summary: "Read MongoDB nodes of a stack into a workspace: {stackId, nodeIds (all when empty), logs}. Each node's `diagnostic.data` and its log are read, stored and indexed."},
		{Method: "POST", Path: "/api/mongodiag/upload", Group: gFTDC, Media: mediaMultipart, Handler: m((*App).handleMDUpload),
			Summary: "Upload any mix of `diagnostic.data` files, mongod/mongos logs and archives of them (`files`, with their relative `paths` as a JSON array) into a workspace. Files are grouped into processes by directory."},
		{Method: "GET", Path: "/api/mongodiag/{id}", Group: gFTDC, Handler: m((*App).handleMDGet),
			Summary: "A workspace: its processes, what each is, what was read for it, and the span covered."},
		{Method: "DELETE", Path: "/api/mongodiag/{id}", Group: gFTDC, Handler: m((*App).handleMDDelete),
			Summary: "Forget a workspace. The stored captures stay until the store needs the room."},
		{Method: "GET", Path: "/api/mongodiag/{id}/reading", Group: gFTDC, Handler: m((*App).handleMDReading),
			Summary: "The findings, events and account for a window (`from`, `to`, epoch seconds; the whole span when absent), merged across processes: a host judged once, a set's events stated once."},
		{Method: "POST", Path: "/api/mongodiag/{id}/series", Group: gFTDC, ReadOnly: true, Handler: m((*App).handleMDSeries),
			Summary: "Evaluate expressions over a window on one or more processes: {nodes, from, to, n, exprs: [{label, expr}]}. A metric is a quoted name; rate(), peak(), min(), max(), sum(), lag() and arithmetic are understood. Empty buckets are null."},
		{Method: "GET", Path: "/api/mongodiag/{id}/catalogue", Group: gFTDC, Handler: m((*App).handleMDCatalogue),
			Summary: "Search one process's metrics: `node`, `q` (every word must appear), `prefix`, `moving=1`, `limit`."},
		{Method: "POST", Path: "/api/mongodiag/{id}/explain", Group: gFTDC, ReadOnly: true, Handler: m((*App).handleMDExplain),
			Summary: "Rank every metric of a process by how unusually it behaved in a window against a baseline: {node, from, to, baseFrom, baseTo}."},
		{Method: "GET", Path: "/api/mongodiag/{id}/charts", Group: gFTDC, Handler: m((*App).handleMDCharts),
			Summary: "The chosen charts of one process (`node`) over a window (`from`, `to`)."},
		{Method: "GET", Path: "/api/mongodiag/{id}/params", Group: gFTDC, Handler: m((*App).handleMDParams),
			Summary: "The server parameters and header facts one process (`node`) recorded, with what changed while the capture ran."},
		{Method: "POST", Path: "/api/mongodiag/{id}/marks", Group: gFTDC, Handler: m((*App).handleMDMarkPut),
			Summary: "Add a mark to a workspace, or change one (`id`): a stretch (`from`, `to`), a `text`, and the view it was made in (`tab`, `focus` process labels, `finding`). Returns every mark. A stack read again carries the marks of its last reading forward."},
		{Method: "DELETE", Path: "/api/mongodiag/{id}/marks/{mid}", Group: gFTDC, Handler: m((*App).handleMDMarkDelete),
			Summary: "Remove a mark from a workspace. Returns the marks left."},
		{Method: "GET", Path: "/api/mongodiag/{id}/links", Group: gFTDC, Handler: m((*App).handleMDLinks),
			Summary: "How each member of each replica set saw each other one over a window (`from`, `to`): the median and highest heartbeat round trip, the seconds it was unreachable, and the states it was seen in. Only members whose own capture is in the workspace have a row."},
		{Method: "GET", Path: "/api/mongodiag/{id}/statements", Group: gFTDC, Handler: m((*App).handleMDStatements),
			Summary: "The statements of a window (`from`, `to`) by shape, per process: from its log's slow-operation lines or its profiler documents, whichever recorded more, with how much of the metrics' totals they cover."},
		{Method: "GET", Path: "/api/mongodiag/{id}/profiling", Group: gFTDC, Handler: m((*App).handleMDProfiling),
			Summary: "Each running node's profiling settings per database (level, slowms, sample rate) and what its `system.profile` holds."},
		{Method: "POST", Path: "/api/mongodiag/{id}/profile/read", Group: gFTDC, ReadOnly: true, Handler: m((*App).handleMDProfileRead),
			Summary: "Copy `system.profile` of the given nodes' databases into the workspace: {nodes}. Nothing is changed on the nodes."},
		{Method: "POST", Path: "/api/mongodiag/{id}/capture", Group: gFTDC, Handler: m((*App).handleMDCapture),
			Summary: "Record statements for a while and put every setting back: {nodes, mode: log|collection, slowms, sampleRate, seconds (10 to 900)}. `log` lowers the slow-operation threshold; `collection` switches the profiler on at level 1."},
		{Method: "POST", Path: "/api/mongodiag/{id}/capture/stop", Group: gFTDC, Handler: m((*App).handleMDCaptureStop),
			Summary: "End a running statement capture now and restore the settings it changed."},

		// --- Benchmark ----------------------------------------------------------
		{Method: "GET", Path: "/api/benchmark/targets", Group: gBench, Handler: m((*App).handleBenchTargets),
			Summary: "The nodes a benchmark can be run against, and which workloads each supports."},
		{Method: "POST", Path: "/api/benchmark/runs", Group: gBench, Handler: m((*App).handleBenchStart),
			Summary: "Start an OLTP, OLAP, read-write or read-only workload and measure it."},
		{Method: "GET", Path: "/api/benchmark/runs/{id}", Group: gBench, Handler: m((*App).handleBenchStatus),
			Summary: "A benchmark's live throughput and latency, and its final numbers once done."},
		{Method: "POST", Path: "/api/benchmark/runs/{id}/stop", Group: gBench, Handler: m((*App).handleBenchStop),
			Summary: "Stop a benchmark and keep the results measured so far."},
		{Method: "GET", Path: "/api/benchmark/history", Group: gBench, Handler: m((*App).handleBenchHistory),
			Summary: "Your previous benchmark runs, for comparison."},

		// --- dashboard ----------------------------------------------------------
		{Method: "GET", Path: "/api/dashboard/summary", Group: gDash, Handler: m((*App).handleDashboardSummary),
			Summary: "Cheap counters from the store: stacks, nodes, engines, jobs and recent activity."},
		{Method: "GET", Path: "/api/dashboard/stats", Group: gDash, Handler: m((*App).handleDashboardStats),
			Summary: "A live CPU, memory, network and disk sample of every running node. Cached for two seconds."},
		{Method: "GET", Path: "/api/dashboard/updates", Group: gDash, Handler: m((*App).handleUpdateCheck),
			Summary: "Check GitHub for a newer DBCanvas, with the release notes between this build and it. Only runs when called."},

		// --- notifications ------------------------------------------------------
		{Method: "GET", Path: "/api/notifications", Group: gNotif, Handler: m((*App).handleListNotifications),
			Summary: "Your notifications, newest first, with the unread count."},
		{Method: "GET", Path: "/api/notifications/stream", Group: gNotif, Media: mediaSSE, Handler: m((*App).handleNotifStream),
			Summary: "Server-sent events pushing each new notification as it happens."},
		{Method: "POST", Path: "/api/notifications/read-all", Group: gNotif, Handler: m((*App).handleMarkAllRead),
			Summary: "Mark every notification read."},
		{Method: "POST", Path: "/api/notifications/{id}/read", Group: gNotif, Handler: m((*App).handleMarkNotificationRead),
			Summary: "Mark one notification read."},

		// --- Intranet mail ------------------------------------------------------
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/email/users", Group: gMail, Handler: m((*App).handleEmailList),
			Summary: "Mailboxes on the Intranet node."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/email/users", Group: gMail,
			Summary: "Create a mailbox on the Intranet node.",
			Handler: func(a *App) http.HandlerFunc { return a.emailMutate(emailAddScript, true) }},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/email/users/password", Group: gMail,
			Summary: "Set a mailbox's password.",
			Handler: func(a *App) http.HandlerFunc { return a.emailMutate(emailPasswordScript, true) }},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/email/users/delete", Group: gMail,
			Summary: "Delete a mailbox from the Intranet node.",
			Handler: func(a *App) http.HandlerFunc { return a.emailMutate(emailDeleteScript, false) }},

		// --- Intranet LDAP ------------------------------------------------------
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/ldap/users", Group: gLDAP, Handler: m((*App).handleLdapUsers),
			Summary: "OpenLDAP users on the Intranet node — the accounts database LDAP auth binds against."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/ldap/users", Group: gLDAP,
			Summary: "Create an OpenLDAP user.",
			Handler: func(a *App) http.HandlerFunc { return a.ldapUserMutate(ldapUserCreateScript, false) }},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/ldap/users/update", Group: gLDAP,
			Summary: "Change an OpenLDAP user's attributes.",
			Handler: func(a *App) http.HandlerFunc { return a.ldapUserMutate(ldapUserUpdateScript, false) }},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/ldap/users/password", Group: gLDAP,
			Summary: "Set an OpenLDAP user's password.",
			Handler: func(a *App) http.HandlerFunc { return a.ldapUserMutate(ldapUserPasswordScript, true) }},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/ldap/users/delete", Group: gLDAP,
			Summary: "Delete an OpenLDAP user.",
			Handler: func(a *App) http.HandlerFunc { return a.ldapUserMutate(ldapUserDeleteScript, false) }},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/ldap/groups", Group: gLDAP, Handler: m((*App).handleLdapGroups),
			Summary: "OpenLDAP groups on the Intranet node, with their members."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/ldap/groups", Group: gLDAP,
			Summary: "Create an OpenLDAP group.",
			Handler: func(a *App) http.HandlerFunc { return a.ldapGroupMutate(ldapGroupCreateScript, false) }},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/ldap/groups/members", Group: gLDAP,
			Summary: "Replace an OpenLDAP group's membership.",
			Handler: func(a *App) http.HandlerFunc { return a.ldapGroupMutate(ldapGroupMembersScript, true) }},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/ldap/groups/delete", Group: gLDAP,
			Summary: "Delete an OpenLDAP group.",
			Handler: func(a *App) http.HandlerFunc { return a.ldapGroupMutate(ldapGroupDeleteScript, false) }},

		// --- Intranet DNS -------------------------------------------------------
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/dns", Group: gDNS, Handler: m((*App).handleDNSList),
			Summary: "The Intranet's DNS: the records published for every node, the custom ones added by hand, and the reverse zones served."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/dns/records", Group: gDNS,
			Summary: "Add a custom A, CNAME or PTR record; it replaces any automatic record of the same name or address.",
			Handler: func(a *App) http.HandlerFunc { return a.dnsMutate("add") }},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/dns/records/update", Group: gDNS,
			Summary: "Change a custom DNS record, by its id.",
			Handler: func(a *App) http.HandlerFunc { return a.dnsMutate("update") }},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/dns/records/delete", Group: gDNS,
			Summary: "Delete a custom DNS record, by its id; an automatic record it replaced comes back.",
			Handler: func(a *App) http.HandlerFunc { return a.dnsMutate("delete") }},

		// --- certificates -------------------------------------------------------
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/cert", Group: gCerts, Handler: m((*App).handleCertInfo),
			Summary: "The Intranet CA's own certificate: subject, validity and fingerprint."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/cert", Group: gCerts, Handler: m((*App).handleCertGenerate),
			Summary: "Reissue the Intranet node's certificate from its CA."},
		// Intranet CA — issue X.509 client certificates for MySQL/PostgreSQL/MongoDB users.
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/dbcerts", Group: gCerts, Handler: m((*App).handleDBCertList),
			Summary: "The client certificates the Intranet CA has issued for database users."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/dbcerts", Group: gCerts, Handler: m((*App).handleDBCertGenerate),
			Summary: "Issue an X.509 client certificate for a database user."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/dbcerts/{user}", Group: gCerts, Handler: m((*App).handleDBCertGet),
			Summary: "One issued client certificate, with the key and the CA chain to install with it."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/dbcerts/delete", Group: gCerts, Handler: m((*App).handleDBCertDelete),
			Summary: "Delete an issued client certificate."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/repository/add", Group: gRepo, Handler: m((*App).handleRepositoryAdd),
			Summary: "Add packages, images or operator releases to a running Repository node and start mirroring them (202; progress is in the node's config.sync)."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/repository/sync", Group: gRepo, Handler: m((*App).handleRepositorySync),
			Summary: "Re-run a Repository node's sync: fetch anything new upstream for what it already carries (202)."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/pmm/cert", Group: gCerts, Handler: m((*App).handlePMMCertInfo),
			Summary: "The PMM server's TLS certificate."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/pmm/cert", Group: gCerts, Handler: m((*App).handlePMMCertGenerate),
			Summary: "Reissue the PMM server's TLS certificate from the Intranet CA."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/pxc/cert", Group: gCerts, Handler: m((*App).handlePXCCertInfo),
			Summary: "A PXC node's server and cluster-internal certificates."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/pxc/cert", Group: gCerts, Handler: m((*App).handlePXCCertGenerate),
			Summary: "Reissue a PXC node's certificates from the Intranet CA."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/mysql/cert", Group: gCerts, Handler: m((*App).handlePXCCertInfo),
			Summary: "A MySQL-family node's server certificate (Percona Server, MySQL, MariaDB, PXC, InnoDB Cluster)."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/mysql/cert", Group: gCerts, Handler: m((*App).handlePXCCertGenerate),
			Summary: "Reissue a MySQL-family node's server certificate from the Intranet CA with the lifetime given ({value, unit}), over the installed files; mysqld keeps running and serves it after ALTER INSTANCE RELOAD TLS (FLUSH SSL on MariaDB) or a restart."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/pg/cert", Group: gCerts, Handler: m((*App).handlePGCertInfo),
			Summary: "A PostgreSQL node's server certificate."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/pg/cert", Group: gCerts, Handler: m((*App).handlePGCertGenerate),
			Summary: "Reissue a PostgreSQL node's server certificate from the Intranet CA."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/mongo/cert", Group: gCerts, Handler: m((*App).handleMongoCertInfo),
			Summary: "A MongoDB node's server and cluster certificates."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/mongo/cert", Group: gCerts, Handler: m((*App).handleMongoCertGenerate),
			Summary: "Reissue a MongoDB node's certificates from the Intranet CA."},

		// --- SeaweedFS ----------------------------------------------------------
		{Method: "GET", Path: "/api/stacks/{id}/seaweed/nodes", Group: gSeaweed, Handler: m((*App).handleSeaweedFSNodes),
			Summary: "Which of a stack's SeaweedFS nodes are running, and which buckets each one holds."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/ceph", Group: gK3D, Handler: m((*App).handleCephStatus),
			Summary: "A Ceph node's state: health, capacity, and each RBD image with its size, what it holds and the PVC it backs."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/seaweed/objects", Group: gSeaweed, Handler: m((*App).handleSeaweedObjects),
			Summary: "Browse the objects in a SeaweedFS S3 bucket — usually to confirm a backup landed."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/seaweed/download", Group: gSeaweed, Media: mediaDownload, Handler: m((*App).handleSeaweedDownload),
			Summary: "Download one object out of a SeaweedFS bucket."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/seaweed/upload", Group: gSeaweed, Media: mediaMultipart, Handler: m((*App).handleSeaweedUpload),
			Summary: "Upload files into a folder of a SeaweedFS bucket."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/seaweed/transfer", Group: gSeaweed, Handler: m((*App).handleSeaweedTransfer),
			Summary: "Copy objects from one SeaweedFS bucket into another, on this node or another SeaweedFS node."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/seaweed/delete", Group: gSeaweed, Handler: m((*App).handleSeaweedDelete),
			Summary: "Delete objects from a SeaweedFS bucket — a folder only when the call says recursive."},

		// --- OpenBao ------------------------------------------------------------
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/openbao/status", Group: gOpenBao, Handler: m((*App).handleOpenBaoStatus),
			Summary: "Whether the OpenBao node is initialised and sealed, and its key thresholds."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/openbao/unseal", Group: gOpenBao, Handler: m((*App).handleOpenBaoUnseal),
			Summary: "Unseal the OpenBao node with its stored unseal keys."},

		// --- clusters (frames) --------------------------------------------------
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/pmm", Group: gClusters, Handler: m((*App).handlePXCFrameMonitor),
			Summary: "Add or remove PMM monitoring on every member of a cluster, after it was deployed."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/orchestrator", Group: gClusters, Handler: m((*App).handleFrameOrchestrator),
			Summary: "Add or remove Orchestrator monitoring on a MySQL replication cluster, after it was deployed."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/backup-status", Group: gClusters, Handler: m((*App).handleBackupStatus),
			Summary: "When the cluster was last backed up, as its backup tool reports it (pgBackRest info, PBM list): how many backups, the newest one's time, type and size, and whether one is running."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/patroni/backup", Group: gClusters, Handler: m((*App).handlePatroniBackup),
			Summary: "Run an on-demand pgBackRest backup on a Patroni cluster."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/patroni/standby", Group: gClusters, Handler: m((*App).handlePatroniStandby),
			Summary: "A Patroni cluster's standby links: the cluster it follows, the clusters that follow it, whether it runs as a standby now (standby_cluster.host) and each member's role and lag."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/patroni/promote", Group: gClusters, Handler: m((*App).handlePatroniPromote),
			Summary: "Promote a Patroni standby cluster to a primary cluster (removes standby_cluster) and delete its standby link from the design."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/pg/promote", Group: gClusters, Handler: m((*App).handleK3DPGPromote),
			Summary: "Promote a Percona PostgreSQL operator standby cluster on a K3D frame (spec.standby.enabled = false) and delete its standby link from the design."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/pg/pgbench", Group: gClusters, Handler: m((*App).handlePGBenchRun),
			Summary: "Run pgbench on a standalone PostgreSQL node against its pgbench data (clients, seconds, read-only) and return TPS and latency."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/patroni/pgbench", Group: gClusters, Handler: m((*App).handlePatroniPGBenchRun),
			Summary: "Run pgbench on a Patroni cluster's leader against its pgbench data and return TPS and latency."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/mysql/keyring", Group: gClusters, Handler: m((*App).handleMySQLKeyring),
			Summary: "A keyring-encrypted MySQL-family server's keyring: provider and method, the keyring file (size, modified, owner), the keys and encrypted tablespaces, the encryption variables, and the last master-key rotation."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/mysql/keyring/rotate", Group: gClusters, Handler: m((*App).handleMySQLKeyringRotate),
			Summary: "Rotate this server's InnoDB master key (and its binary log master key when binary log encryption is on). Every member of a cluster has its own keyring, so this rotates one server."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/mysql/keyring/file", Group: gClusters, Handler: m((*App).handleMySQLKeyringDownload),
			Summary: "Download the server's keyring file (keyring-file servers only), to keep it apart from the data it protects."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/pg/tde/rotate", Group: gClusters, Handler: m((*App).handlePGTDERotate),
			Summary: "Rotate a standalone PostgreSQL node's pg_tde principal key (tables and WAL) to a new key in OpenBao."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/patroni/tde/rotate", Group: gClusters, Handler: m((*App).handlePatroniTDERotate),
			Summary: "Rotate a Patroni cluster's pg_tde principal key, on the leader; the replicas follow by replication."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/patroni/backups", Group: gClusters, Handler: m((*App).handlePatroniBackups),
			Summary: "List a Patroni cluster's pgBackRest backup sets and the earliest point a restore can reach."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/patroni/restore", Group: gClusters, Handler: m((*App).handlePatroniRestore),
			Summary: "Restore a Patroni cluster from pgBackRest — latest, a time (PITR) or one backup set — and rebuild its replicas on the new timeline."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/pg/backup", Group: gClusters, Handler: m((*App).handlePGBackup),
			Summary: "Run an on-demand pgBackRest backup on a standalone PostgreSQL node."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/pg/backups", Group: gClusters, Handler: m((*App).handlePGBackups),
			Summary: "List a standalone PostgreSQL node's pgBackRest backup sets and the earliest point a restore can reach."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/pg/restore", Group: gClusters, Handler: m((*App).handlePGRestore),
			Summary: "Restore a standalone PostgreSQL node from pgBackRest: to the latest point, to a time (PITR), or to one backup set."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/xb/backup", Group: gClusters, Handler: m((*App).handleXBBackup),
			Summary: "Take a Percona XtraBackup backup of a standalone Percona Server node to SeaweedFS: {type: full|incremental}."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/xb/backups", Group: gClusters, Handler: m((*App).handleXBBackups),
			Summary: "List the XtraBackup backups of a standalone Percona Server node and the window a point-in-time restore can reach."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/xb/restore", Group: gClusters, Handler: m((*App).handleXBRestore),
			Summary: "Restore a standalone Percona Server node from XtraBackup: one backup {mode: backup, name}, the latest point {mode: latest} or a time {mode: time, time}."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/xb/delete", Group: gClusters, Handler: m((*App).handleXBDelete),
			Summary: "Delete an XtraBackup backup of a standalone Percona Server node, and every incremental built on it: {name}."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/xb/backup", Group: gClusters, Handler: m((*App).handleXBBackup),
			Summary: "Take a Percona XtraBackup backup of a Percona Server replication or PXC cluster to SeaweedFS: {type: full|incremental}."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/xb/backups", Group: gClusters, Handler: m((*App).handleXBBackups),
			Summary: "List the XtraBackup backups of a Percona Server replication or PXC cluster and the window a point-in-time restore can reach."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/xb/restore", Group: gClusters, Handler: m((*App).handleXBRestore),
			Summary: "Restore a Percona Server replication or PXC cluster from XtraBackup: one backup {mode: backup, name}, the latest point {mode: latest} or a time {mode: time, time}."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/xb/delete", Group: gClusters, Handler: m((*App).handleXBDelete),
			Summary: "Delete an XtraBackup backup of a Percona Server replication or PXC cluster, and every incremental built on it: {name}."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/pbm/backup", Group: gClusters, Handler: m((*App).handleMongoPBMBackup),
			Summary: "Run an on-demand PBM backup on a MongoDB replica set or sharded cluster."},
		// The path says barman because that was the only engine a repmgr cluster had when it was
		// added; it now runs whichever the frame was designed with. Kept as it is rather than
		// renamed — it is a published endpoint, and the CLI and any script using it would break.
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/barman/backup", Group: gClusters, Handler: m((*App).handleRepmgrBackup),
			Summary: "Run an on-demand backup on a repmgr cluster's primary, with whichever engine it was deployed with (pgBackRest or Barman cloud)."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/pgstream/backup", Group: gClusters, Handler: m((*App).handleRepmgrBackup),
			Summary: "Run an on-demand pgBackRest full backup on a streaming replication cluster's current primary."},

		// --- Kubernetes frames --------------------------------------------------
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/clustersync", Group: gK3D, Handler: m((*App).handleK3DClusterSync),
			Summary: "A PSMDB-operator K3D cluster's ClusterSync: the PerconaServerMongoDBClusterSync's spec and status, PCSM's own status from its pod, and the pod's log."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/clustersync/start", Group: gK3D, Handler: m((*App).handleK3DClusterSyncStart),
			Summary: "Start a ClusterSync into a PSMDB-operator K3D cluster from a MongoDB cluster on the canvas: {source: <frame id>}."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/clustersync/stop", Group: gK3D, Handler: m((*App).handleK3DClusterSyncStop),
			Summary: "Stop and remove a K3D cluster's ClusterSync: delete the custom resource and its Secret, and clear PCSM's state on the target so a later sync starts fresh."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/clustersync/{action}", Group: gK3D, Handler: m((*App).handleK3DClusterSyncMode),
			Summary: "Pause, resume or finalize a K3D cluster's ClusterSync (sets the custom resource's spec.mode)."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/kubeconfig", Group: gK3D, Handler: m((*App).handleK3DKubeconfig),
			Summary: "An admin kubeconfig for a K3D cluster frame, ready to paste into `kubectl`."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/users", Group: gK3D, Handler: m((*App).handleK3DUsers),
			Summary: "The Kubernetes RBAC users created on this frame for testing."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/users", Group: gK3D, Handler: m((*App).handleK3DUserCreate),
			Summary: "Create a Kubernetes RBAC user on the frame with a chosen role."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/users/delete", Group: gK3D, Handler: m((*App).handleK3DUserDelete),
			Summary: "Delete a Kubernetes RBAC user and its bindings."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/users/{username}/kubeconfig", Group: gK3D, Handler: m((*App).handleK3DUserKubeconfig),
			Summary: "A kubeconfig scoped to one RBAC user, for testing what that role can actually do."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/storage", Group: gK3D, Handler: m((*App).handleK3DStorage),
			Summary: "A K3D cluster's volumes: where they live (local-path or Ceph), each PVC's size, capacity and use, and whether the operator can grow them."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/storage", Group: gK3D, Handler: m((*App).handleK3DStorageGrow),
			Summary: "Grow a K3D cluster's database volumes: {\"sizeGiB\": 10}, larger than they are. Written into the custom resource for the operator to resize; Ceph volumes and an operator release with volume scaling only."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/certs", Group: gK3D, Handler: m((*App).handleK3DCerts),
			Summary: "The cluster's TLS Secrets read live — ca.crt and tls.crt details, the cert-manager Certificate behind each, and whether the chain, the key and the dates are valid."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/replication", Group: gK3D, Handler: m((*App).handleK3DReplication),
			Summary: "Where a PXC-operator cluster sits in a cross-cluster replication link, and whether the channel is running."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/replication/reseed", Group: gK3D, Handler: m((*App).handleK3DReplicationReseed),
			Summary: "Restore a replica cluster again from a fresh backup of its source, replacing its data."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/logicalreplicas", Group: gK3D, Handler: m((*App).handleK3DLogicalReplicas),
			Summary: "The cluster's logical replicas: spec, status, Service address, and the documented preflight for adding one. Percona Operator for PostgreSQL 3.1.0+."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/logicalreplicas", Group: gK3D, Handler: m((*App).handleK3DLogicalReplicaAdd),
			Summary: "Add a logical replica to a running cluster (spec.logicalReplicas)."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/logicalreplicas/remove", Group: gK3D, Handler: m((*App).handleK3DLogicalReplicaRemove),
			Summary: "Remove a logical replica. The operator always deletes its volume with it."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/logicalreplicas/reseed", Group: gK3D, Handler: m((*App).handleK3DLogicalReplicaReseed),
			Summary: "Reseed a logical replica: remove it, wait for the operator to drop it from status, add it back. The operator does not rebuild one in place."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/logicalreplicas/bootstraplog", Group: gK3D, Handler: m((*App).handleK3DLogicalReplicaBootstrapLog),
			Summary: "The bootstrap Job's log for one logical replica — where a replica stuck in `bootstrapping` explains itself."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/cr", Group: gK3D, Handler: m((*App).handleK3DCRForm),
			Summary: "The operator's own CRD as a form model, plus the live custom resource — what the cr.yaml editor is built from."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/cr", Group: gK3D, Handler: m((*App).handleK3DCRPatch),
			Summary: "Apply a merge patch to the cluster's custom resource, server-side dry-run first. `dryRun` validates without changing anything."},
		// Kubernetes States: one sample of everything the cluster is doing, for the canvas
		// that watches it change (k3dstates.go). Polled, so it is a plain GET rather than a
		// stream — see the file header for why three kubectl calls beat a watch here.
		{Method: "GET", Path: "/api/k3d/states/targets", Group: gK3D, Handler: m((*App).handleK3DStateTargets),
			Summary: "Every running Kubernetes cluster the caller can watch on the Kubernetes States canvas."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/states", Group: gK3D, Handler: m((*App).handleK3DStates),
			Summary: "One sample of every object in a Kubernetes cluster — its state, its properties and the warnings against it."},
		// Kubernetes States: the board of any source (?src=live:<stack>/<frame>, dump:<id>,
		// rec:<id>, kc:<id>) at any moment (?at=ms) (k8ssource.go).
		{Method: "GET", Path: "/api/k8sstates/board", Group: gK3D, Handler: m((*App).handleK8sBoard),
			Summary: "The board of a cluster, a capture or a recording (`?src=`), now or at a moment (`?at=` milliseconds): objects, relations, notes, usage, nodes and operations."},
		{Method: "GET", Path: "/api/k8sstates/ws", Group: gK3D, Media: mediaWebSocket, Follows: true, Handler: m((*App).handleK8sStatesWS),
			Summary: "Follow a running cluster (`?src=`): its board, then every change as it happens."},
		{Method: "GET", Path: "/api/k8sstates/sources", Group: gK3D, Handler: m((*App).handleK8sSources),
			Summary: "What the board can be drawn from: running clusters, clusters added by their kubeconfig, captures taken here and uploaded ones, each with its `src`, time and size, and how much of the upload allowance is used."},
		// Clusters by kubeconfig (k8skubeconfig.go). Changing them is the owner's: a kubeconfig is a credential.
		{Method: "GET", Path: "/api/k8sstates/clusters", Group: gK3D, Handler: m((*App).handleK8sClusters),
			Summary: "The clusters added by their kubeconfig: name, address, version and the kinds their access may not list. Never the kubeconfig."},
		{Method: "POST", Path: "/api/k8sstates/clusters/contexts", Group: gK3D, Auth: authAdmin, ReadOnly: true, Handler: m((*App).handleK8sClusterContexts),
			Summary: "The contexts in a kubeconfig ({\"kubeconfig\"}), each with its address and why it cannot be used if it cannot. Nothing is stored."},
		{Method: "POST", Path: "/api/k8sstates/clusters", Group: gK3D, Auth: authAdmin, Handler: m((*App).handleK8sClusterAdd),
			Summary: "Add a cluster by its kubeconfig: {\"name\", \"kubeconfig\", \"context\"}. It is connected to first and refused with the reason when that fails; one context of it is stored, encrypted. DBCanvas only reads from it."},
		{Method: "PUT", Path: "/api/k8sstates/clusters/{kid}", Group: gK3D, Auth: authAdmin, Handler: m((*App).handleK8sClusterUpdate),
			Summary: "Rename a cluster added by its kubeconfig ({\"name\"}), or give it a new kubeconfig ({\"kubeconfig\", \"context\"})."},
		{Method: "POST", Path: "/api/k8sstates/clusters/{kid}/check", Group: gK3D, Auth: authAdmin, Handler: m((*App).handleK8sClusterCheck),
			Summary: "Connect to a cluster added by its kubeconfig again, and read its version and what its access may list."},
		{Method: "DELETE", Path: "/api/k8sstates/clusters/{kid}", Group: gK3D, Auth: authAdmin, Handler: m((*App).handleK8sClusterDelete),
			Summary: "Forget a cluster added by its kubeconfig, with its running recording. Kept recordings stay."},
		{Method: "GET", Path: "/api/k8sstates/object", Group: gK3D, Handler: m((*App).handleK8sObject),
			Summary: "One object as YAML (`?src=&uid=`), now or at a moment (`?at=`), with secret values masked."},
		{Method: "GET", Path: "/api/k8sstates/why", Group: gK3D, Handler: m((*App).handleK8sWhy),
			Summary: "Why one object is not healthy (`?src=&uid=`), now or at a moment (`?at=`): the sentence, the facts it rests on with where each was read, what would help, and the log to read."},
		{Method: "GET", Path: "/api/k8sstates/entries", Group: gK3D, Handler: m((*App).handleK8sEntries),
			Summary: "The change journal of a recorded cluster (`?src=&from=&to=&uid=&kind=&quiet=1`)."},
		// Kubernetes States, time: a line of the journal, one object's history, the strip, kept
		// recordings, comparing and evidence (k8sdiff.go, k8stimeline.go, k8skept.go, k8scompare.go,
		// k8sevidence.go).
		{Method: "GET", Path: "/api/k8sstates/entry", Group: gK3D, Handler: m((*App).handleK8sEntry),
			Summary: "One line of the journal (`?src=&seq=`): the object before and after as YAML and as a diff, who changed it, and what followed on related objects within a minute."},
		{Method: "DELETE", Path: "/api/k8sstates/entry", Group: gK3D, Handler: m((*App).handleK8sEntryDelete),
			Summary: "Delete a bookmark or a note (`?src=&seq=`). Changes cannot be deleted."},
		{Method: "GET", Path: "/api/k8sstates/history", Group: gK3D, Handler: m((*App).handleK8sHistory),
			Summary: "One object over a recording (`?src=&uid=`): its changes, restarts, generations, and the other objects that had its name."},
		{Method: "GET", Path: "/api/k8sstates/summary", Group: gK3D, Handler: m((*App).handleK8sSummary),
			Summary: "The recorder strip of a window (`?src=&from=&to=&n=`): counts per bucket, what happened in words, bookmarks, and the times that were not watched."},
		{Method: "GET", Path: "/api/k8sstates/away", Group: gK3D, Handler: m((*App).handleK8sAway),
			Summary: "What changed since a moment (`?src=&since=`), in one line, with the first change."},
		{Method: "POST", Path: "/api/k8sstates/bookmark", Group: gK3D, Handler: m((*App).handleK8sBookmark),
			Summary: "Bookmark a moment of a recording (`?src=`, body `{at, text}`)."},
		{Method: "POST", Path: "/api/k8sstates/note", Group: gK3D, Handler: m((*App).handleK8sNote),
			Summary: "Pin a note to a moment or an object of a recording (`?src=`, body `{uid, at, text}`)."},
		{Method: "GET", Path: "/api/k8sstates/entries.csv", Group: gK3D, Media: mediaDownload, Handler: m((*App).handleK8sEntriesCSV),
			Summary: "The change journal as CSV (`?src=&from=&to=&uid=&kind=&quiet=1`)."},
		{Method: "GET", Path: "/api/k8sstates/compare", Group: gK3D, Handler: m((*App).handleK8sCompare),
			Summary: "Two boards laid over each other (`?a=&aAt=&b=&bAt=`): two moments, captures or clusters, each object same, changed, added or gone."},
		{Method: "GET", Path: "/api/k8sstates/recordings", Group: gK3D, Handler: m((*App).handleK8sRecordings),
			Summary: "The recordings of Kubernetes clusters that were kept, newest first."},
		{Method: "POST", Path: "/api/k8sstates/recordings", Group: gK3D, Handler: m((*App).handleK8sRecordingKeep),
			Summary: "Keep a window of a cluster's recording under a name (`{src, from, to, name}`)."},
		{Method: "PATCH", Path: "/api/k8sstates/recordings/{rid}", Group: gK3D, Handler: m((*App).handleK8sRecordingRename),
			Summary: "Rename a kept recording."},
		{Method: "DELETE", Path: "/api/k8sstates/recordings/{rid}", Group: gK3D, Handler: m((*App).handleK8sRecordingDelete),
			Summary: "Delete a kept recording and its files."},
		{Method: "GET", Path: "/api/k8sstates/recordings/{rid}/export", Group: gK3D, Media: mediaDownload, Handler: m((*App).handleK8sRecordingExport),
			Summary: "A kept recording as one file, to open on another installation."},
		{Method: "POST", Path: "/api/k8sstates/recordings/import", Group: gK3D, Media: mediaMultipart, Handler: m((*App).handleK8sRecordingImport),
			Summary: "Bring in an exported recording (multipart `file`). Its objects are checked and masked again."},
		{Method: "POST", Path: "/api/k8sstates/evidence", Group: gK3D, Handler: m((*App).handleK8sEvidence),
			Summary: "Send a window, a moment or an object to an investigation (`?src=`). A running cluster's window is kept as a recording first."},
		// Logs and events of a source (k8slogs.go, k8slogsources.go, k8slogfollow.go, k8sevents.go).
		{Method: "GET", Path: "/api/k8sstates/logsources", Group: gK3D, Handler: m((*App).handleK8sLogSources),
			Summary: "The logs that can be read for an object of a Kubernetes cluster, grouped by workload, with the ones worth opening chosen (?uid=, ?at=)."},
		{Method: "GET", Path: "/api/k8sstates/stream", Group: gK3D, Handler: m((*App).handleK8sStream),
			Summary: "Container logs, Kubernetes events and the board's changes as one list in time order (?sources=, ?from=&to=, ?around=, ?before=, ?after=, ?q=, ?level=)."},
		{Method: "GET", Path: "/api/k8sstates/stream/ws", Group: gK3D, Media: mediaWebSocket, Follows: true, Handler: m((*App).handleK8sStreamWS),
			Summary: "Follow the same list live over a WebSocket, through container restarts."},
		{Method: "GET", Path: "/api/k8sstates/stream/download", Group: gK3D, Handler: m((*App).handleK8sStreamDownload),
			Summary: "The same list as a text file."},
		{Method: "POST", Path: "/api/k8sstates/stream/logsummary", Group: gK3D, ReadOnly: true, Handler: m((*App).handleK8sToLogSummary),
			Summary: "Read the chosen container logs and events into a Log Summary bundle and return its id."},
		{Method: "GET", Path: "/api/k8sstates/logcode", Group: gK3D, Handler: m((*App).handleK8sLogCode),
			Summary: "Where in the operator's source a line of its log is written (?text=)."},
		{Method: "GET", Path: "/api/k8sstates/events", Group: gK3D, Handler: m((*App).handleK8sEvents),
			Summary: "A cluster's events grouped by reason and object, probe failures of a new cluster's start kept apart (?ns=, ?uid=, ?at=)."},
		// Tell me when (k8salarms.go).
		{Method: "GET", Path: "/api/k8sstates/alarms", Group: gK3D, Handler: m((*App).handleK8sAlarms),
			Summary: "The conditions you wait for on one live Kubernetes cluster (?src=), and the last ones that came true."},
		{Method: "POST", Path: "/api/k8sstates/alarms", Group: gK3D, Handler: m((*App).handleK8sAlarmAdd),
			Summary: "Wait for something on a live cluster (?src=): a property that reaches or leaves a value, an object that turns healthy or broken, an operation that ends, a pod that restarts, an object that appears or goes. `then` starts a capture or stops keeping the recording."},
		{Method: "DELETE", Path: "/api/k8sstates/alarms", Group: gK3D, Handler: m((*App).handleK8sAlarmDelete),
			Summary: "Stop waiting for a condition (?id=)."},
		{Method: "GET", Path: "/api/k8sstates/expected", Group: gK3D, Handler: m((*App).handleK8sExpected),
			Summary: "What the labs open on a cluster (?src=) expect to happen there, like \"drain node-2\", and whether it was seen."},
		{Method: "GET", Path: "/api/k8sstates/fit", Group: gK3D, Handler: m((*App).handleK8sFit),
			Summary: "Whether a pod could run on each node (`?src=&uid=&at=`): the scheduler's tests with their figures, what would let it start, and what the scheduler said."},
		{Method: "GET", Path: "/api/k8sstates/usage", Group: gK3D, Handler: m((*App).handleK8sUsageHistory),
			Summary: "CPU, memory and volume use of a pod, a node or a claim over the recording (`?src=&uid=&from=&to=`)."},
		{Method: "GET", Path: "/api/k8sstates/keep", Group: gK3D, Handler: m((*App).handleK8sKeepStatus),
			Summary: "Whether a running cluster (`?src=`) is being recorded, until when, and what the recording holds. Starts nothing."},
		{Method: "POST", Path: "/api/k8sstates/keep", Group: gK3D, Handler: m((*App).handleK8sKeep),
			Summary: "Keep recording a running cluster with nobody watching for `minutes` (`{src, on, minutes}`, at most 48 hours), or stop."},
		{Method: "GET", Path: "/api/k8sstates/handoff", Group: gK3D, Handler: m((*App).handleK8sHandoff),
			Summary: "What the other pages can do with a cluster (`?src=`): its nodes as nodes of the stack, whether its operator runs under the debugger, what can be edited, and its capture job."},
		// The same board, built from a pt-k8s-debug-collector cluster-dump instead of a live
		// cluster (k3dstatesdump.go) — a capture kept by Diagnostics, or an archive uploaded
		// from a host. The archive-backed panes take ?dump=<id>.
		{Method: "POST", Path: "/api/k8sstates/dumps/{did}", Group: gK3D, ReadOnly: true, Handler: m((*App).handleK3DStatesFromDump),
			Summary: "Build the Kubernetes States board from a kept pt-k8s-debug-collector capture."},
		{Method: "POST", Path: "/api/k8sstates/upload", Group: gK3D, Media: mediaMultipart, Handler: m((*App).handleK3DStatesUpload),
			Summary: "Upload a cluster-dump archive (up to 512 MB). It is kept like a capture taken here (`src` in the answer names it) and its board is returned. The same file again is the same capture."},
		{Method: "GET", Path: "/api/k8sstates/archive/manifest", Group: gK3D, Handler: m((*App).handleK3DStateArchiveManifest),
			Summary: "One object's YAML, read out of a kept capture or an uploaded cluster-dump."},
		{Method: "GET", Path: "/api/k8sstates/archive/logs", Group: gK3D, Handler: m((*App).handleK3DStateArchiveLogs),
			Summary: "A pod's log and the other files a cluster-dump kept for it."},
		{Method: "GET", Path: "/api/k8sstates/archive/files", Group: gK3D, Handler: m((*App).handleK3DStateArchiveFiles),
			Summary: "Every file in a cluster-dump — what it is, what it belongs to, and its contents."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/states/logs", Group: gK3D, Handler: m((*App).handleK3DStateLogs),
			Summary: "Tail one container's log, or the log of the run that died before this one."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/states/manifest", Group: gK3D, Handler: m((*App).handleK3DStateManifest),
			Summary: "One Kubernetes object as YAML, exactly as `kubectl get -o yaml` prints it."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/objects", Group: gK3D, Handler: m((*App).handleK3DObjects),
			Summary: "The Secrets or ConfigMaps of one namespace — names, types and key names, never values."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/object", Group: gK3D, Handler: m((*App).handleK3DObject),
			Summary: "One Secret or ConfigMap with its values, decoded — binary keys report their size and nothing else."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/object", Group: gK3D, Handler: m((*App).handleK3DObjectPatch),
			Summary: "Write keys into a Secret or ConfigMap, or remove them, server-side dry-run first. `dryRun` validates without changing anything."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/backups", Group: gK3D, Handler: m((*App).handleK3DBackups),
			Summary: "The cluster's backup and restore custom resources, with the object store they go to."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/backups", Group: gK3D, Handler: m((*App).handleK3DBackupCreate),
			Summary: "Take a backup: apply a Backup custom resource and archive its manifest in the operator's deploy/backup. `dryRun` returns the manifest without applying it."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/backups/delete", Group: gK3D, Handler: m((*App).handleK3DBackupDelete),
			Summary: "Delete a backup object. `data` also clears what it wrote, by setting the percona.com/delete-backup finalizer first."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/restores", Group: gK3D, Handler: m((*App).handleK3DRestore),
			Summary: "Restore a backup onto the cluster: apply a Restore custom resource and archive its manifest. The cluster stops serving while it runs."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/restores/delete", Group: gK3D, Handler: m((*App).handleK3DRestoreDelete),
			Summary: "Delete a restore object. The record only — the data it restored is not affected."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/backups/manifests", Group: gK3D, Handler: m((*App).handleK3DBackupManifests),
			Summary: "The manifests this panel has applied, archived in the operator's deploy/backup. `name` returns one file's contents."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/bucket", Group: gK3D, Handler: m((*App).handleK3DBucket),
			Summary: "One prefix of the cluster's backup bucket, listed by `aws s3api` in a toolbox pod on the cluster."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/bucket/delete", Group: gK3D, Handler: m((*App).handleK3DBucketDelete),
			Summary: "Delete an object or a whole prefix from the backup bucket. `dryRun` reports what would go without deleting it."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/bucket/download", Group: gK3D, Media: mediaDownload, Handler: m((*App).handleK3DBucketDownload),
			Summary: "Stream one object out of the backup bucket, up to 64 MiB."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/bucket/toolbox", Group: gK3D, Handler: m((*App).handleK3DBucketToolbox),
			Summary: "Whether the bucket toolbox pod is running, and what image it runs."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/bucket/toolbox", Group: gK3D, Handler: m((*App).handleK3DBucketToolbox),
			Summary: "Start or stop the bucket toolbox pod (`action`: start | stop)."},

		// --- Operator Debugger --------------------------------------------------
		{Method: "GET", Path: "/api/k3d/debug/targets", Group: gDebug, Handler: m((*App).handleK3DDebugTargets),
			Summary: "The K3D frames whose operator is running under Delve, and which operator each runs."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/debug/sources", Group: gDebug, Handler: m((*App).handleK3DDebugSources),
			Summary: "The operator's own source tree, as the debugger sees it."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/debug/source", Group: gDebug, Handler: m((*App).handleK3DDebugSource),
			Summary: "One source file from the operator, for setting a breakpoint in it."},
		{Method: "GET", Path: "/api/stacks/{id}/frames/{fid}/k3d/debug/ws", Group: gDebug, Media: mediaWebSocket, Handler: m((*App).handleK3DDebugWS),
			Summary: "The live debug session: breakpoints, stepping, the call stack, locals and expression evaluation."},
		{Method: "POST", Path: "/api/stacks/{id}/frames/{fid}/k3d/debug/reconcile", Group: gDebug, Handler: m((*App).handleK3DDebugReconcile),
			Summary: "Annotate the custom resource to force a reconcile, so a breakpoint in `Reconcile` is actually reached."},

		{Method: "GET", Path: "/api/opdebug/passes", Group: gDebug, Handler: m((*App).handleOpdPasses),
			Summary: "The passes of an operator's controllers, newest first, with its tiles, error groups and loops. Query: src, class, controller, object, all=1, n, before."},
		{Method: "GET", Path: "/api/opdebug/pass", Group: gDebug, Handler: m((*App).handleOpdPass),
			Summary: "One pass in full: steps, calls with their differences, log lines and what it returned. Query: src, id."},
		{Method: "GET", Path: "/api/opdebug/pass/compare", Group: gDebug, Handler: m((*App).handleOpdPassCompare),
			Summary: "What two passes of the same controller did differently. Query: src, a, b."},
		{Method: "GET", Path: "/api/opdebug/pass/report", Group: gDebug, Handler: m((*App).handleOpdPassReport),
			Summary: "One pass as a Markdown report. Query: src, id."},
		{Method: "POST", Path: "/api/opdebug/pass/keep", Group: gDebug, Handler: m((*App).handleOpdPassKeep),
			Summary: "Keep a pass, a stop or a snapshot for good, or let it go (`on`: false)."},
		{Method: "POST", Path: "/api/opdebug/pass/case", Group: gDebug, Handler: m((*App).handleOpdPassCase),
			Summary: "Put passes, a stop or a snapshot into an investigation."},
		{Method: "GET", Path: "/api/opdebug/stop/report", Group: gDebug, Handler: m((*App).handleOpdStopReport),
			Summary: "One stop as a Markdown report. Query: src, n."},
		{Method: "GET", Path: "/api/opdebug/session/report", Group: gDebug, Handler: m((*App).handleOpdSessionReport),
			Summary: "The debug session so far as a Markdown report. Query: src."},
		{Method: "GET", Path: "/api/opdebug/kept", Group: gDebug, Handler: m((*App).handleOpdKept),
			Summary: "The kept passes, stops and snapshots of an operator. Query: src."},
		{Method: "DELETE", Path: "/api/opdebug/kept", Group: gDebug, Handler: m((*App).handleOpdKept),
			Summary: "Delete one kept thing. Query: src, id."},
		{Method: "GET", Path: "/api/opdebug/source/files", Group: gDebug, Handler: m((*App).handleOpdSourceFiles),
			Summary: "The operator's source files, and its dependencies' with where=deps. Query: src."},
		{Method: "GET", Path: "/api/opdebug/source/file", Group: gDebug, Handler: m((*App).handleOpdSourceFile),
			Summary: "One source file; mod: and std: paths read a dependency or the Go library. Query: src, path."},
		{Method: "GET", Path: "/api/opdebug/source/search", Group: gDebug, Handler: m((*App).handleOpdSourceSearch),
			Summary: "Search the source, grouped by file. Query: src, q, re=1, where=own|deps."},
		{Method: "GET", Path: "/api/opdebug/source/outline", Group: gDebug, Handler: m((*App).handleOpdSourceOutline),
			Summary: "The functions and types of a file. Query: src, path."},
		{Method: "GET", Path: "/api/opdebug/source/funcs", Group: gDebug, Handler: m((*App).handleOpdSourceFuncs),
			Summary: "Find a function by name. Query: src, q."},
		{Method: "GET", Path: "/api/opdebug/source/def", Group: gDebug, Handler: m((*App).handleOpdSourceDef),
			Summary: "Where the identifier at a position is defined, by parsing alone. Query: src, path, line, col."},
		{Method: "GET", Path: "/api/opdebug/source/callers", Group: gDebug, Handler: m((*App).handleOpdSourceCallers),
			Summary: "Who calls a function and what it calls, one level. Query: src, func."},
		{Method: "GET", Path: "/api/opdebug/source/map", Group: gDebug, Handler: m((*App).handleOpdSourceMap),
			Summary: "The reconcile map: each controller's steps in order, curated and derived. Query: src."},
		{Method: "GET", Path: "/api/opdebug/source/skip", Group: gDebug, Handler: m((*App).handleOpdSourceSkip),
			Summary: "What Step into skips on this operator by default, as patterns. Query: src."},
		{Method: "POST", Path: "/api/opdebug/source/fromlog", Group: gDebug, ReadOnly: true, Handler: m((*App).handleOpdSourceFromLog),
			Summary: "The code that wrote a line of an operator log."},
		{Method: "GET", Path: "/api/opdebug/source/versions", Group: gDebug, Handler: m((*App).handleOpdSourceVersions),
			Summary: "The releases of the operator whose source can be compared. Query: src."},
		{Method: "GET", Path: "/api/opdebug/source/other", Group: gDebug, Handler: m((*App).handleOpdSourceOther),
			Summary: "One function in another release. Query: src, version, func."},
		{Method: "GET", Path: "/api/opdebug/do", Group: gDebug, Handler: m((*App).handleOpdDo),
			Summary: "The ways to make the operator reconcile, with what each changes. Query: src."},
		{Method: "POST", Path: "/api/opdebug/do/preview", Group: gDebug, ReadOnly: true, Handler: m((*App).handleOpdDoPreview),
			Summary: "The kubectl lines an action would run, without running them."},
		{Method: "POST", Path: "/api/opdebug/do/run", Group: gDebug, Handler: m((*App).handleOpdDoRun),
			Summary: "Run an action on the cluster."},
		{Method: "GET", Path: "/api/opdebug/recipes", Group: gDebug, Handler: m((*App).handleOpdRecipes),
			Summary: "Questions with their markers, trigger and what to expect. Query: src."},
		{Method: "POST", Path: "/api/opdebug/recipes/run", Group: gDebug, Handler: m((*App).handleOpdRecipeRun),
			Summary: "Set a recipe's markers and run its trigger."},
		{Method: "GET", Path: "/api/opdebug/markers/export", Group: gDebug, Handler: m((*App).handleOpdMarkersExport),
			Summary: "The session's markers as YAML. Query: src."},
		{Method: "POST", Path: "/api/opdebug/markers/import", Group: gDebug, Handler: m((*App).handleOpdMarkersImport),
			Summary: "Add markers from YAML."},
		{Method: "GET", Path: "/api/opdebug/make", Group: gDebug, Handler: m((*App).handleOpdMake),
			Summary: "How far making an operator debuggable is. Query: src."},
		{Method: "POST", Path: "/api/opdebug/make", Group: gDebug, Handler: m((*App).handleOpdMake),
			Summary: "Build the operator with debug information and restart it under Delve on a running cluster."},
		{Method: "POST", Path: "/api/opdebug/unmake", Group: gDebug, Handler: m((*App).handleOpdUnmake),
			Summary: "Put the operator back to its release build."},
		{Method: "GET", Path: "/api/opdebug/targets", Group: gDebug, Handler: m((*App).handleOpdTargets),
			Summary: "The operators that can be watched, and which can also be traced and stepped."},
		{Method: "GET", Path: "/api/opdebug/snapshots", Group: gDebug, Handler: m((*App).handleOpdSnapshots),
			Summary: "The snapshots taken of an operator. Query: src."},
		{Method: "GET", Path: "/api/opdebug/snapshot", Group: gDebug, Handler: m((*App).handleOpdSnapshot),
			Summary: "One snapshot: every goroutine by purpose, what it waits for, and the verdict. Query: src, id."},
		{Method: "POST", Path: "/api/opdebug/snapshot", Group: gDebug, Handler: m((*App).handleOpdSnapshot),
			Summary: "Pause the operator for a moment, read every goroutine, and let it run."},
		{Method: "GET", Path: "/api/opdebug/touched", Group: gDebug, Handler: m((*App).handleOpdTouched),
			Summary: "The objects an attached operator has just read or written; Kubernetes States lights them. Query: src."},
		{Method: "GET", Path: "/api/opdebug/ws", Group: gDebug, Media: mediaWebSocket, Handler: m((*App).handleOpdWS),
			Summary: "The live session: passes, markers, stops, values and stepping (WebSocket). Query: src."},

		// --- Core Dump Analyzer -------------------------------------------------
		// --- sample code ---------------------------------------------------------
		{Method: "GET", Path: "/api/samplecode/catalog", Group: gSample, Handler: m((*App).handleSampleCodeCatalog),
			Summary: "Every sample DBCanvas can generate — database, language, client library and scenario — with the dependencies and licences each one implies."},
		{Method: "GET", Path: "/api/samplecode/nodes", Group: gSample, Handler: m((*App).handleSampleCodeNodes),
			Summary: "Every running Linux Client a sample can be generated onto, across the caller's stacks."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/samplecode/targets", Group: gSample, Handler: m((*App).handleSampleCodeTargets),
			Summary: "The database endpoints in this Linux Client's stack — nodes, cluster endpoints, routers and proxies — with the TLS posture DBCanvas derived for each."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/samplecode/generate", Group: gSample, ReadOnly: true, Handler: m((*App).handleSampleCodeGenerate),
			Summary: "Render one sample against one endpoint: the project files, the command that runs it, and the packages it will need. Changes nothing on the node."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/samplecode/runs", Group: gSample, Handler: m((*App).handleSampleCodeRun),
			Summary: "Save the project onto the Linux Client, prepare its environment, run it, or reset its directory. Returns at once; poll the job for progress."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/samplecode/runs/{jid}", Group: gSample, Handler: m((*App).handleSampleCodeJob),
			Summary: "A live snapshot of one Sample Client Code job: every command it ran, what each said, and how it ended."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/samplecode/runs/{jid}/stop", Group: gSample, Handler: m((*App).handleSampleCodeStop),
			Summary: "Stop a running Sample Client Code job. The step already in flight finishes; nothing after it starts."},

		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/cores", Group: gGDB, Handler: m((*App).handleNodeCores),
			Summary: "The core files on a database node (MySQL, PXC, PostgreSQL, MongoDB, Valkey), and the state of the job collecting one for the analyzer."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/cores/collect", Group: gGDB, Handler: m((*App).handleNodeCoreCollect),
			Summary: "Copy a core file from a node, with the server binary (mysqld, postgres, mongod, valkey-server), its libraries and its .beside directory, to the analyzer's directory on the Docker host. The job's result names the product, exact version, OS and architecture the analysis client must have."},
		{Method: "POST", Path: "/api/gdb/cores/take", Group: gGDB, Handler: m((*App).handleCoreTake),
			Summary: "Take a core of a node's server: live with DBCanvas's core writer (never left stopped), or a fatal core where it lands on the node; dryRun gives the size, pause and warnings first. Body: {stackId, nodeId, kind: live|abort, confirm, pid, dryRun}."},
		{Method: "POST", Path: "/api/gdb/cores/arm", Group: gGDB, Handler: m((*App).handleCoreArm),
			Summary: "Wait for the next crash on a node: raise the running server's core size limit, LimitCORE=infinity in its systemd unit (from its next start), systemd-coredump's size limits or a core_pattern that keeps cores (VM nodes), core-file for mysqld (from its next start); a watcher looks every 30 s and collects a new core with its beside files (how: crash, and a notification). A container is armed only where its core would land inside it. Body: {stackId, nodeId}; the state is nodes[].armed of GET /api/gdb/cores."},
		{Method: "DELETE", Path: "/api/gdb/cores/arm", Group: gGDB, Handler: m((*App).handleCoreDisarm),
			Summary: "Stop waiting for a crash on a node and put back what arming changed (core limit, unit and systemd-coredump drop-ins, core_pattern, the core-file option file). Body or query: {stackId, nodeId}."},
		{Method: "POST", Path: "/api/gdb/cores/upload", Group: gGDB, Handler: m((*App).handleCoreUpload),
			Summary: "Upload a core from elsewhere: the collector's bundle (.tar.zst, .tar.gz, .tar), or a core and its binary (libs, beside, options, errorlog optional), multipart in one request or raw in resumable pieces (?part=&name=&offset=&upload=&done=1&finish=1). Streamed to disk, CORE_UPLOAD_MAX_BYTES (32 GiB) at most; 202 with the upload."},
		{Method: "GET", Path: "/api/gdb/uploads", Group: gGDB, Handler: m((*App).handleCoreUploads),
			Summary: "Every core upload with its state (receiving, queued, unpacking, checking, placing, done, failed), the bytes received per file, and the size limits."},
		{Method: "GET", Path: "/api/gdb/uploads/{id}", Group: gGDB, Handler: m((*App).handleCoreUploadStatus),
			Summary: "One core upload: its state and progress, and when checked, the core's check (build ids, missing libraries, truncation) and the build its analysis client needs."},
		{Method: "PATCH", Path: "/api/gdb/uploads/{id}", Group: gGDB, Handler: m((*App).handleCoreUploadBuild),
			Summary: "Correct the build of an uploaded core. Body: {product, version, major, os, osVersion}, all optional; what is left out is as detected. The core can then be analysed again: results read with the other build are dropped. 409 while it is being prepared or read. The answer's `fit` says whether an analysis client can be built for it."},
		{Method: "DELETE", Path: "/api/gdb/uploads/{id}", Group: gGDB, Handler: m((*App).handleCoreUploadDelete),
			Summary: "Cancel an unfinished core upload, or remove an uploaded core from the Docker host with its readers' results. Refused while an analysis client mounts it."},
		{Method: "GET", Path: "/api/gdb/collected", Group: gGDB, Handler: m((*App).handleCollectedCores),
			Summary: "The cores collected from nodes onto the Docker host, with their size and the analysis client that mounts each."},
		{Method: "DELETE", Path: "/api/gdb/collected/{name}", Group: gGDB, Handler: m((*App).handleCollectedCoreDelete),
			Summary: "Remove a collected core, with its binary and libraries, from the Docker host. Refused while an analysis client mounts it."},
		{Method: "GET", Path: "/api/gdb/clients", Group: gGDB, Handler: m((*App).handleCoreHelperList),
			Summary: "The hidden analysis clients Analyse built, of every stack: build (product, version, OS, arch), state (building, ready, failed, removed), the build step, why it failed or was removed, memory, proxy, the cores linked in, and whether readers run on them (they cannot be removed then)."},
		{Method: "GET", Path: "/api/gdb/memory", Group: gGDB, Handler: m((*App).handleCoreClientMemory),
			Summary: "The memory of analysis clients, in GB: the setting (`coreClientMemoryGB` of the system settings, 0 = automatic), CORE_CLIENT_MEMORY_GB when it is used instead, the Docker host's memory, the most a client gets there, what automatic gives per product, and how many clients wait to be lowered until nothing runs on them."},
		{Method: "GET", Path: "/api/gdb/targets", Group: gGDB, Handler: m((*App).handleGDBTargets),
			Summary: "The Linux Client nodes deployed as core-dump analysis hosts, and the analysis clients Analyse built (hidden: true)."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/gdb/cores", Group: gGDB, Handler: m((*App).handleGDBCores),
			Summary: "What is in the mounted core directory, and whether the symbols and libraries match it."},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/gdb/ws", Group: gGDB, Media: mediaWebSocket, Handler: m((*App).handleGDBWS),
			Summary: "The live gdb session: the diagnosis, threads, backtrace, frame arguments and expressions."},
		{Method: "DELETE", Path: "/api/stacks/{id}/nodes/{nid}/gdb/session", Group: gGDB, Handler: m((*App).handleGDBSessionClose),
			Summary: "Close the interactive gdb session on this analysis client (the Stack tab's); readers never use it."},
		// Core readers (corereaders*.go). {core} is <stackId>~<nodeId>~<core file name> (or with ':').
		{Method: "GET", Path: "/api/gdb/cores", Group: gGDB, Handler: m((*App).handleCoreList),
			Summary: "Every core on the caller's analysis clients (id, engine, build, size, signal, node, state new|preparing|ready|limited|failed with the preparation's steps and progress, the readers' verdict so far), the cores collected or uploaded that no client reads yet (client: hidden), and the nodes a core can be taken of."},
		{Method: "POST", Path: "/api/gdb/cores/{core}/analyse", Group: gGDB, Handler: m((*App).handleCoreAnalyse),
			Summary: "Prepare the analysis client for this core (the same build's debug packages, verified; the types; the core check), then read it with the cheap readers. A core no client reads yet is read on the stack's hidden analysis client for its build, built or reused first. 202; the cores list shows the steps."},
		{Method: "GET", Path: "/api/gdb/readers", Group: gGDB, Handler: m((*App).handleCoreReaderList),
			Summary: "The core readers: id, title, engine, cost, needs, view, versions; ?core= or ?product= marks which apply."},
		{Method: "GET", Path: "/api/gdb/readers/{rid}/script", Group: gGDB, Media: mediaDownload, Handler: m((*App).handleCoreReaderScript),
			Summary: "One reader's stand-alone gdb Python script, with the shared helpers inlined; ?download=1 as an attachment."},
		{Method: "GET", Path: "/api/gdb/kit", Group: gGDB, Media: mediaDownload, Handler: m((*App).handleCoreKit),
			Summary: "The by-hand kit for an engine (?engine=mysql|galera|postgres|mongodb|valkey|any) as a tar.gz: every reader's script and the kit's tools."},
		{Method: "GET", Path: "/api/gdb/cores/{core}/readers", Group: gGDB, Handler: m((*App).handleCoreReaderStates),
			Summary: "Each reader that applies to this core, with its state (idle, queued, running, done, failed), cost, needs, time taken and when."},
		{Method: "POST", Path: "/api/gdb/cores/{core}/readers", Group: gGDB, Handler: m((*App).handleCoreReaderRunSet),
			Summary: "Queue a set of readers on this core: ?set=cheap (the seconds-cost readers) or ?set=all; &rerun=1 runs those already read again. 202."},
		{Method: "POST", Path: "/api/gdb/cores/{core}/readers/{rid}", Group: gGDB, Handler: m((*App).handleCoreReaderRun),
			Summary: "Run or re-run one reader in the core's gdb session; body {vars: {DBC_…: value}} optional. 202."},
		{Method: "DELETE", Path: "/api/gdb/cores/{core}/readers/{rid}", Group: gGDB, Handler: m((*App).handleCoreReaderCancel),
			Summary: "Cancel a queued or running reader; a running one is interrupted in gdb."},
		{Method: "GET", Path: "/api/gdb/cores/{core}/readers/{rid}", Group: gGDB, Handler: m((*App).handleCoreReaderResult),
			Summary: "One reader's stored result: its envelope (sections, fields, graph, time, facts, notes, errors) with state and when."},
		{Method: "POST", Path: "/api/gdb/cores/{core}/readers/{rid}/reveal", Group: gGDB, Auth: authAdmin, Handler: m((*App).handleCoreReveal),
			Summary: "Reveal one masked value of a reader's result: {field} is the ref the masked text names (\"******** (set, 8 bytes, ref s3)\" → s3). Admin only (the owner's browser, an admin token; never a guest); written to the audit log (who, when, core, reader, field; never the value). Answers {field, label, value, showS} once; the page hides it again after showS seconds. 404 when this DBCanvas did not run the reader (results read elsewhere keep only the mask)."},
		{Method: "POST", Path: "/api/gdb/cores/{core}/investigation", Group: gGDB, Handler: m((*App).handleCoreToCase),
			Summary: "Send to an investigation: {caseId (0 or absent: a new one), title?, verdict: bool, sections: [{reader, section? (index; absent: all)}], roots: [node id]} adds the verdict, those sections and those wait-graph roots' chains as evidence items (masked; refs stripped), each linking back to this core's view. Answers {caseId, added, skipped}."},
		{Method: "GET", Path: "/api/gdb/cores/{core}/waits", Group: gGDB, Handler: m((*App).handleCoreWaits),
			Summary: "The wait-for graph joined from every reader's result: nodes, edges, roots with how many wait behind each, deadlocks, filters."},
		{Method: "GET", Path: "/api/gdb/cores/{core}/verdict", Group: gGDB, Handler: m((*App).handleCoreVerdict),
			Summary: "The verdict from the readers' results: class, a paragraph whose clauses name their evidence, the time the core was taken, and tiles."},
		{Method: "GET", Path: "/api/gdb/compare", Group: gGDB, Handler: m((*App).handleCoreCompareMembers),
			Summary: "Cores of several Galera members at one moment (?cores=a,b,c): each member's grastate in memory, view, last committed and view of the others, and which node to bootstrap from."},
		{Method: "GET", Path: "/api/gdb/cores/{core}/compare", Group: gGDB, Handler: m((*App).handleCoreCompare),
			Summary: "Two cores of one engine compared (?with=<other core>): sessions that appeared, went or still wait, wait-graph roots persisting/new/resolved, positions advanced or stuck, counters that moved, the time between them."},

		// --- All in One ---------------------------------------------------------
		// Every action execs the container's own `aioctl`, so the UI and the CLI
		// cannot diverge.
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/aio/instances", Group: gAIO, Handler: m((*App).handleAIOInstances),
			Summary: "Every database instance inside an All-in-One node, with its engine, version, port and state."},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/aio/instances/{inst}/start", Group: gAIO,
			Summary: "Start one instance inside an All-in-One node.",
			Handler: func(a *App) http.HandlerFunc { return a.handleAIOInstanceAction("start") }},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/aio/instances/{inst}/stop", Group: gAIO,
			Summary: "Stop one instance inside an All-in-One node.",
			Handler: func(a *App) http.HandlerFunc { return a.handleAIOInstanceAction("stop") }},
		{Method: "POST", Path: "/api/stacks/{id}/nodes/{nid}/aio/instances/{inst}/restart", Group: gAIO,
			Summary: "Restart one instance inside an All-in-One node.",
			Handler: func(a *App) http.HandlerFunc { return a.handleAIOInstanceAction("restart") }},
		{Method: "GET", Path: "/api/stacks/{id}/nodes/{nid}/aio/instances/{inst}/logs", Group: gAIO, Handler: m((*App).handleAIOInstanceLogs),
			Summary: "The tail of one All-in-One instance's log."},

		// --- API tokens ---------------------------------------------------------
		{Method: "GET", Path: "/api/tokens", Group: gTokens, Handler: m((*App).handleListTokens),
			Summary: "Your API tokens, with what each may do and when it expires. Never the secret."},
		{Method: "POST", Path: "/api/tokens", Group: gTokens, NoToken: true, Handler: m((*App).handleCreateToken),
			Summary: "Create an API token and return its secret, once. Requires the owner's browser session, not a token."},
		{Method: "DELETE", Path: "/api/tokens/{id}", Group: gTokens, Handler: m((*App).handleRevokeToken),
			Summary: "Revoke one of your own tokens. It stops working immediately and stays listed as revoked."},

		// --- Browser window ----------------------------------------------------
		{Method: "POST", Path: "/api/browse/desktop", Group: gNodes, Handler: m((*App).handleBrowseDesktop),
			Summary: "Open a node's web UI in Firefox on the stack's VNC desktop, and return the desktop's link — the way to share a page in a session so everyone sees one copy of it. The page is a node link (url), or, for a node that publishes no port (Keycloak's admin console), stackId and nodeId."},
		{Method: "POST", Path: "/api/browse", Group: gNodes, ReadOnly: true, Handler: m((*App).handleBrowse),
			Summary: "Turn a link to a node's web UI (http://host:<published port>/…) into an address served through DBCanvas's own port, for the browser window."},

		// --- Kanban --------------------------------------------------------------
		// Boards of columns of cards (kanban.go).
		{Method: "GET", Path: "/api/kanban/boards", Group: gKanban, Handler: m((*App).handleKanbanBoards),
			Summary: "Your Kanban boards, most recently changed first, with each one's card count."},
		{Method: "POST", Path: "/api/kanban/boards", Group: gKanban, Handler: m((*App).handleKanbanCreateBoard),
			Summary: "Create a board: {name, columns} (columns default to To do, In progress, Done)."},
		{Method: "GET", Path: "/api/kanban/boards/{id}", Group: gKanban, Handler: m((*App).handleKanbanGetBoard),
			Summary: "A board with its columns and cards in order; ?since=<rev> answers {unchanged: true} when nothing moved."},
		{Method: "PUT", Path: "/api/kanban/boards/{id}", Group: gKanban, Handler: m((*App).handleKanbanUpdateBoard),
			Summary: "Rename a board: {name}."},
		{Method: "DELETE", Path: "/api/kanban/boards/{id}", Group: gKanban, Handler: m((*App).handleKanbanDeleteBoard),
			Summary: "Delete a board with every column and card on it."},
		{Method: "POST", Path: "/api/kanban/boards/{id}/columns", Group: gKanban, Handler: m((*App).handleKanbanAddColumn),
			Summary: "Add a column: {name, index} (index omitted: at the right end)."},
		{Method: "PUT", Path: "/api/kanban/columns/{cid}", Group: gKanban, Handler: m((*App).handleKanbanUpdateColumn),
			Summary: "Rename a column, set its work-in-progress limit or colour: {name, wipLimit, color} — {color} alone only recolours it."},
		{Method: "DELETE", Path: "/api/kanban/columns/{cid}", Group: gKanban, Handler: m((*App).handleKanbanDeleteColumn),
			Summary: "Delete a column and the cards in it."},
		{Method: "POST", Path: "/api/kanban/columns/{cid}/move", Group: gKanban, Handler: m((*App).handleKanbanMoveColumn),
			Summary: "Move a column to a place among the board's columns: {index} (0 is the leftmost)."},
		{Method: "POST", Path: "/api/kanban/columns/{cid}/cards", Group: gKanban, Handler: m((*App).handleKanbanAddCard),
			Summary: "Add a card to a column: {title, description, labels, due, color, index} (index omitted: at the bottom)."},
		{Method: "PUT", Path: "/api/kanban/cards/{kid}", Group: gKanban, Handler: m((*App).handleKanbanUpdateCard),
			Summary: "Change a card: {title, description, labels: [{color, text}], due: YYYY-MM-DD, color}."},
		{Method: "DELETE", Path: "/api/kanban/cards/{kid}", Group: gKanban, Handler: m((*App).handleKanbanDeleteCard),
			Summary: "Delete a card from its column, for good."},
		{Method: "POST", Path: "/api/kanban/cards/{kid}/move", Group: gKanban, Handler: m((*App).handleKanbanMoveCard),
			Summary: "Move a card to a column of its board, at a place in it: {columnId, index} (0 is the top)."},

		// --- Shared sessions ---------------------------------------------------
		// A host shares a live session through a link; guests act as the host with a
		// read or write scope (share.go). Only the routes marked GuestOK are reachable
		// by a guest; the rest manage the session and are the host's alone.
		{Method: "POST", Path: "/api/stacks/{id}/share", Group: gShare, NoToken: true, Handler: m((*App).handleCreateShare),
			Summary: "Start a shared session from a stack and return its link, once; it covers the whole application. Requires the owner's browser session, not a token."},
		{Method: "POST", Path: "/api/share/sessions", Group: gShare, NoToken: true, Handler: m((*App).handleCreateAppShare),
			Summary: "Start a shared session from anywhere — it covers the whole application — and return its link, once. Requires the owner's browser session, not a token. Body: {minutes, hideSecrets, mirror}."},
		{Method: "POST", Path: "/api/share/sessions/{sid}/mirror", Group: gShare, Handler: m((*App).handleShareMirror),
			Summary: "Turn Mirror everything on or off: {\"mirror\": true} shows everyone exactly the driver's screen."},
		{Method: "POST", Path: "/api/share/sessions/{sid}/extend", Group: gShare, Handler: m((*App).handleShareExtend),
			Summary: "Add time to a live shared session: {\"minutes\": 30}. The time left is never more than the longest link Settings allow; more is cut to that. Returns the new expiresAt and the minutes added."},
		{Method: "GET", Path: "/api/stacks/{id}/share/transcripts", Group: gShare, Handler: m((*App).handleStackTranscripts),
			Summary: "The shared sessions filed on a stack, with how long each transcript is."},
		{Method: "GET", Path: "/api/share/sessions", Group: gShare, Handler: m((*App).handleListShares),
			Summary: "Your shared sessions, newest first; ?live=1 for the ones still running."},
		{Method: "GET", Path: "/api/share/sessions/{sid}", Group: gShare, Handler: m((*App).handleGetShare),
			Summary: "One of your shared sessions: its guests, their states, and who has control."},
		{Method: "POST", Path: "/api/share/sessions/{sid}/guests/{gid}/admit", Group: gShare,
			Summary: "Let a guest in from the lobby.", Handler: func(a *App) http.HandlerFunc { return a.handleShareGuestAction("admit")(a) }},
		{Method: "POST", Path: "/api/share/sessions/{sid}/guests/{gid}/deny", Group: gShare,
			Summary: "Turn away a guest waiting in the lobby.", Handler: func(a *App) http.HandlerFunc { return a.handleShareGuestAction("deny")(a) }},
		{Method: "POST", Path: "/api/share/sessions/{sid}/guests/{gid}/remove", Group: gShare,
			Summary: "Remove a guest from the session; they lose access at once.", Handler: func(a *App) http.HandlerFunc { return a.handleShareGuestAction("remove")(a) }},
		{Method: "POST", Path: "/api/share/sessions/{sid}/guests/{gid}/mute", Group: gShare,
			Summary: "Mute or unmute a guest in chat: {\"muted\": true}.", Handler: func(a *App) http.HandlerFunc { return a.handleShareGuestAction("mute")(a) }},
		{Method: "POST", Path: "/api/share/sessions/{sid}/guests/{gid}/draw", Group: gShare,
			Summary: "Let a guest draw on the shared screen, or stop them: {\"draw\": false}.", Handler: func(a *App) http.HandlerFunc { return a.handleShareGuestAction("draw")(a) }},
		{Method: "POST", Path: "/api/share/sessions/{sid}/draw", Group: gShare, Handler: m((*App).handleShareDraw),
			Summary: "Let every guest draw on the shared screen, or none of them: {\"draw\": false}. The host always may."},
		{Method: "POST", Path: "/api/share/sessions/{sid}/control", Group: gShare, Handler: m((*App).handleShareControl),
			Summary: "Give control to a guest, {\"to\": <guest id>}, or take it back, {\"to\": \"host\"}."},
		{Method: "POST", Path: "/api/share/sessions/{sid}/link", Group: gShare, NoToken: true, Handler: m((*App).handleShareNewLink),
			Summary: "Issue a new invitation link for a live session and return it, once; the previous link stops working for anyone not already in."},
		{Method: "POST", Path: "/api/share/sessions/{sid}/end", Group: gShare, Handler: m((*App).handleEndShare),
			Summary: "End a shared session now; every guest is disconnected."},
		{Method: "GET", Path: "/api/share/sessions/{sid}/transcript", Group: gShare, Media: mediaDownload, Handler: m((*App).handleShareTranscript),
			Summary: "Download a session's transcript, chat, events and guest actions, as text or ?format=json."},
		{Method: "POST", Path: "/api/share/sessions/{sid}/recordings", Group: gShare, Handler: m((*App).handleShareRecordStart),
			Summary: "Start recording a live session — the host's own screen, captured in their browser — and tell everyone: {mime}. Returns the recording, to upload chunks to."},
		{Method: "GET", Path: "/api/share/recordings", Group: gShare, Handler: m((*App).handleListShareRecordings),
			Summary: "Your session recordings, newest first, with their state, size, length and purge date."},
		{Method: "POST", Path: "/api/share/recordings/{rid}/chunks", Group: gShare, Media: mediaBinary, Handler: m((*App).handleShareRecordChunk),
			Summary: "Append one chunk of video to a recording in progress: ?seq=N (from 0), the bytes as the body. A chunk already taken is acknowledged and dropped."},
		{Method: "POST", Path: "/api/share/recordings/{rid}/finish", Group: gShare, Handler: m((*App).handleShareRecordFinish),
			Summary: "Stop a recording and finish its file: {durationMs}."},
		{Method: "GET", Path: "/api/share/recordings/{rid}/file", Group: gShare, Media: mediaDownload, Handler: m((*App).handleShareRecordFile),
			Summary: "Download a finished recording; ?inline=1 to play it in the browser."},
		{Method: "GET", Path: "/api/share/recordings/{rid}/transcript", Group: gShare, Media: mediaDownload, Handler: m((*App).handleShareRecordTranscript),
			Summary: "Download the chat transcript that goes with a recording, as text or ?format=json — kept with the recording after the session's own records are purged."},
		{Method: "PUT", Path: "/api/share/recordings/{rid}", Group: gShare, Handler: m((*App).handleShareRecordUpdate),
			Summary: "Rename a recording or move the date it is purged on: {title, purgeAt} (a date, 2006-01-02, in the future)."},
		{Method: "DELETE", Path: "/api/share/recordings/{rid}", Group: gShare, Handler: m((*App).handleShareRecordDelete),
			Summary: "Purge a recording now: its file and its record."},
		{Method: "GET", Path: "/api/share/sessions/{sid}/ws", Group: gShare, GuestOK: true, Media: mediaWebSocket, Handler: m((*App).handleShareWS),
			Summary: "The session's live channel: presence, follow, cursor, chat, control and events."},
		{Method: "POST", Path: "/api/share/sessions/{sid}/terms", Group: gShare, GuestOK: true, Handler: m((*App).handleShareTermOpen),
			Summary: "Open a terminal on a node that everyone in the session sees. Whoever has control only."},
		{Method: "DELETE", Path: "/api/share/sessions/{sid}/terms/{tid}", Group: gShare, GuestOK: true, Handler: m((*App).handleShareTermClose),
			Summary: "Close a shared terminal for everyone. Whoever has control, or the host."},
		{Method: "GET", Path: "/api/share/sessions/{sid}/terms/{tid}/ws", Group: gShare, GuestOK: true, Media: mediaWebSocket, Handler: m((*App).handleShareTermWS),
			Summary: "Watch a shared terminal; keystrokes are taken only from whoever has control."},
		{Method: "GET", Path: "/api/join/{token}", Group: gShare, Auth: authPublic, GuestOK: true, Handler: m((*App).handleJoinInfo),
			Summary: "What a share link opens: the host, the stack and when it expires. 404 once it has."},
		{Method: "POST", Path: "/api/join/{token}", Group: gShare, Auth: authPublic, GuestOK: true, Handler: m((*App).handleJoin),
			Summary: "Join a shared session's lobby with a name and email; sets the guest cookie."},
		{Method: "GET", Path: "/api/join/{token}/status", Group: gShare, Auth: authPublic, GuestOK: true, Handler: m((*App).handleJoinStatus),
			Summary: "A guest's place in a session: waiting, admitted, denied, removed or ended."},
		{Method: "POST", Path: "/api/join/{token}/leave", Group: gShare, Auth: authPublic, GuestOK: true, Handler: m((*App).handleJoinLeave),
			Summary: "Leave a shared session. The same link does not let this guest back in; the host issues a new one."},

		// --- What's new ---------------------------------------------------------
		{Method: "GET", Path: "/api/whatsnew", Group: gPrefs, Handler: m((*App).handleWhatsNew),
			Summary: "This build's release notes, and whether the caller has read the ones for it yet."},
		{Method: "POST", Path: "/api/whatsnew/seen", Group: gPrefs, Handler: m((*App).handleWhatsNewSeen),
			Summary: "Record that the caller has read this build's release notes, so the dialog stops opening."},

		// --- API metadata -------------------------------------------------------
		{Method: "GET", Path: "/api/cli/help", Group: gMeta, Handler: m((*App).handleCLIHelp),
			Summary: "The dbcanvas command's usage: every command and what it does, as `dbcanvas help` prints it."},
		{Method: "GET", Path: "/api/meta/endpoints", Group: gMeta, Handler: m((*App).handleAPIEndpoints),
			Summary: "This catalogue: every endpoint, its group, what it does, and the access it needs."},
		{Method: "GET", Path: "/api/meta/openapi.json", Group: gMeta, Handler: m((*App).handleAPIOpenAPI),
			Summary: "The same surface as an OpenAPI 3.1 document, for generated clients and API tools."},
	}, append(dexRoutes(), opsRoutes...)...)
}

// registerRoutes installs every route on the mux, wrapping each in the two things
// that are decided here rather than in the handler: requireAdmin, which is the one
// pre-existing wrapper, and requireScope, which is a no-op for a cookie session and
// enforces a bearer token's scope against this particular route. Everything else —
// who the caller is, and whether the stack is theirs — stays inside the handlers,
// where it already was.
func (a *App) registerRoutes(mux *http.ServeMux) {
	for _, rt := range apiRoutes() {
		h := rt.Handler(a)
		if rt.Auth == authAdmin {
			h = a.requireAdmin(h)
		}
		mux.HandleFunc(rt.Pattern(), a.requireScope(rt, h))
	}
}
