package main

import (
	"net/http"
)

// whatsnew.go — the release notes DBCanvas shows you once, the first time you open
// a build you have not seen.
//
// The notes are Go literals, the same way templates_builtin.go carries its
// content. The alternative — parsing CHANGELOG.md at run time — was tempting
// because that prose already exists, but it is <details> blocks, screenshots and
// relative links written for somebody reading GitHub. It is good prose and a bad data source. So these are written separately,
// and whatsnew_test.go asserts that every Title here appears in CHANGELOG.md, which
// catches the one thing that actually goes wrong: the two drifting apart.
//
// Read-state lives on the account (UserSettings.WhatsNewSeen), not in the browser.
// That follows settings.go's own rule — preferences follow the user across browsers
// and machines — and it is the right call here for a specific reason: a localStorage
// flag would re-open this dialog in every new browser and never again after a
// reinstall, which is exactly backwards.

// releaseNote is one entry. Body is plain prose, deliberately: this is read once, in
// a modal, by somebody who wants to know what changed and then get on with it.
type releaseNote struct {
	Version string `json:"version"`
	Date    string `json:"date"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	// Doc is a repo-relative path to the full guide, or "" when the note is the
	// whole story.
	Doc string `json:"doc,omitempty"`
}

// whatsNewNotes is newest first. Keep it that way: the dialog opens the top entry
// expanded, and the tests assume the ordering.
var whatsNewNotes = []releaseNote{
	{
		Version: "0.1.5",
		Date:    "2026-12-24",
		Title:   "Every password of a stack in one place",
		Body:    "Passwords in the stack's toolbar lists every account of the stack, by node or cluster, with its password, what it is for, and a command or link to sign in with. Passwords stay hidden until you show them, and can be copied without showing. The accounts of Kubernetes clusters are read from the operators' Secrets when you ask. dbcanvas passwords STACK prints the same list; dbcanvas passwords on its own still lists the settings.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.5",
		Date:    "2026-12-24",
		Title:   "dbcanvas selfupdate: update to the latest release with one command",
		Body:    "`dbcanvas selfupdate` shows what is new, asks, then downloads the latest release, checks it and puts it in place. The service restarts if it was running and your nodes keep running. The previous version and a copy of the database are kept, and both go back if the new version does not start.",
		Doc:     "docs/GETTING_STARTED.md",
	},
	{
		Version: "0.1.5",
		Date:    "2026-12-23",
		Title:   "Operator Summary: the cause, what followed, and what to ask for",
		Body:    "Operator Summary opens on one account of a cluster-dump and its problems: each a cause with everything that followed from it, the lines of the capture that say so, what to do with your names filled in, what else would look like it, and what would settle it. Tabs hold a timeline of everything in the archive that has a time, its objects and files, the database's own view beside Kubernetes', the operator's messages with the code behind them, backups with the newest point to restore to, certificates and risky settings. Compare two captures, ask whether each problem is still true, or deploy a copy. Capture any cluster by its kubeconfig, or when something happens. Report writes a case note, Markdown, PDF or evidence for an investigation, and dbcanvas opsummary does the same from a terminal, on a file without starting the service.",
		Doc:     "docs/OPERATOR_SUMMARY.md",
	},
	{
		Version: "0.1.5",
		Date:    "2026-12-23",
		Title:   "Operator Debugger: why the operator did that, without stopping it",
		Body:    "The Operator Debugger opens on passes: each run of a controller, for which object, why it ran and what it did. Watch reads them from outside and works on any operator. Trace reads one pass from the inside without stopping it: its steps, each write with what was there against what was sent, and the chain from cause to effect. Step is the debugger from before, with conditions, keys and values as YAML. Snapshot says what an operator that does nothing is waiting for. A running cluster can be made debuggable, and dbcanvas operator does the same from a terminal.",
		Doc:     "docs/OPERATOR_DEBUGGER.md",
	},
	{
		Version: "0.1.5",
		Date:    "2026-12-23",
		Title:   "Kubernetes States: why something is broken, and every change recorded",
		Body:    "Kubernetes States follows a cluster instead of sampling it, and records every change: drag back on the Recorder and the board is as it was at that moment. Why says in a sentence why an object is not healthy, what that rests on and what would change it. Owners shows each database cluster with its pods, claims and Services, Nodes shows what runs where and what fits, and Changes lists every value with what it was and who changed it. A drain, a rolling update, a backup or a failover is shown as one operation with what it waits for, and Tell me when notifies you. Logs, events and changes stand in one stream. Compare two moments, captures or clusters, keep and export recordings, and add any cluster by its kubeconfig. dbcanvas k8s ls, watch, why and record do the same from a terminal.",
		Doc:     "docs/KUBERNETES_STATES.md",
	},
	{
		Version: "0.1.5",
		Date:    "2026-12-23",
		Title:   "Database Explorer: a session you keep, and what it waits for",
		Body:    "A query tab keeps one server connection, so transactions, session settings and temporary tables last between runs, and two sessions can sit side by side. While a statement runs, the Explorer says which lock it waits for, who holds it and what that session ran last. Across members runs one statement on every member of a cluster and compares state, settings, accounts and rows. There is a code editor with completion and parameters, results as a grid or vertically as \\G prints them, staged edits in one transaction, cost, repeat, watch, measured plans and trying an index, a picture of the schema, over a hundred checks, notebooks, and a history that groups and compares runs. Loop it in Query Runner sends a statement, two sessions or a lock wait there. A statement can be captured in Packets along its path, and every statement in Log Summary, Stalk Summary, Core dump and Packets opens in the Explorer. A tab can run as any account DBCanvas made. Rows are compared at one replication position while writes go on. On MySQL a statement that failed is no longer run a second time.",
		Doc:     "docs/DATABASE_EXPLORER.md",
	},
	{
		Version: "0.1.5",
		Date:    "2026-12-21",
		Title:   "DBCanvas on Windows",
		Body:    "Each release has a Windows binary, for x64 and Arm. It works with Docker Desktop or Rancher Desktop and their WSL2 backend. Nodes run as containers; VM nodes need macOS or Linux. SmartScreen asks before the first run, because the files are signed with Sigstore and not with a Windows certificate.",
		Doc:     "docs/GETTING_STARTED.md",
	},
	{
		Version: "0.1.5",
		Date:    "2026-12-19",
		Title:   "Packets: follow a request across several nodes",
		Body:    "Packets still captures on one node as before, and now also along a path: up to eight nodes at once (a client, the server, the LDAP directory, the DNS, a proxy, cluster members), merged into one timeline where each frame shows where it was seen and how long it took between taps. Frames are read as requests and answers, and as chains across hosts: a login with the DNS lookups and LDAP binds it caused, where its time went and how many round trips it needed. Ladder, Waterfall and Map views, findings, a filter line, recipes with expectations, Try it with a delay on one node and Compare, a flight recorder that keeps the last seconds until an error or a slow answer, LDAP, Kerberos and TLS handshakes decoded with passwords masked, captures kept across restarts, one pcapng for a path, and dbcanvas packets run.",
		Doc:     "docs/PACKETS.md",
	},
	{
		Version: "0.1.5",
		Date:    "2026-12-18",
		Title:   "Query Runner: sessions in order on one timeline",
		Body:    "Each card is now a group of sessions that keep their own connections, with Setup, Body and Teardown scripts, -- @sleep pauses, DELIMITER and placeholders. Cards start after one another (\"after holder has run 500 ms\"), run while a condition holds and stop when another card finishes or on errors, with no comment markers in the SQL. A cut or stopped statement is ended on the server, or left running on purpose and named. Every card is a lane on one time axis, with what each session waited for on the server, errors by class each second, a drawer of statements, Expected vs seen, a Markdown report, presets, saved scenarios as YAML and dbcanvas queryrun run with an exit status. A run also reads the server's own evidence (processlist, locks, InnoDB status, the error and slow logs) and can take stacks, a live core, or freeze or slow the disk of a VM node.",
		Doc:     "docs/QUERY_RUNNER.md",
	},
	{
		Version: "0.1.5",
		Date:    "2026-12-25",
		Title:   "Core dump: who waited for whom, and a verdict with its evidence",
		Body:    "The Core dump page opens on a verdict whose sentences link to what they rest on. Waits joins threads, sessions and locks into one graph with the root of a hang; Sessions and Locks show what each one holds and wants. It reads MySQL, PXC, PostgreSQL, MongoDB and Valkey. Analyse builds a client with the same build by itself. Take a core from a running server, wait for the next crash, upload one from another server, or compare two. Secrets stay masked until an administrator reveals them, which the audit log records.",
		Doc:     "docs/CORE_DUMP.md",
	},
	{
		Version: "0.1.5",
		Date:    "2026-12-25",
		Title:   "Cluster Cadet: Cluster Guardian grows into a full Kubernetes security course",
		Body:    "Cluster Guardian goes from 8 skills to 33, from network isolation and admission policies to AppArmor, gVisor, image signing, Falco and investigating an attack. Every course has a lesson reader with the terminal beside it, exercises checked step by step, a page of drills and a search. Downloads are cached on the Docker host, and the deploy preview names the skills a design leaves locked.",
	},
	{
		Version: "0.1.5",
		Date:    "2026-12-25",
		Title:   "Core dump: choose how much memory an analysis gets",
		Body:    "Settings, Administration has a new row, Memory for core dump analysis: Automatic, or your own limit in GB for each analysis client. More memory reaches a client at once, also with a core open; less waits until nothing runs on it. Automatic now gives MySQL and PXC 12 GB instead of 8 when Docker has 24 GB or more. When a client runs out of memory, the message says how much it had and where to change it.",
		Doc:     "docs/CORE_DUMP.md",
	},
	{
		Version: "0.1.5",
		Date:    "2026-12-17",
		Title:   "Cluster Cadet templates on VM nodes and with Cilium",
		Body:    "Two new templates beside Kubernetes (kubeadm) + Cluster Cadet: one whose three kubeadm nodes are Lima virtual machines, for the labs that need a kernel of their own (Falco, AppArmor, gVisor), and one with Cilium as the pod network, for Cilium's NetworkPolicy and transparent encryption.",
	},
	{
		Version: "0.1.5",
		Date:    "2026-12-25",
		Title:   "When Docker is not running, DBCanvas says so",
		Body:    "With Docker stopped, dbcanvas still opens, and a banner on every page says so until Docker is back. Commands that act on nodes stop with how to start it, and the notification bell says when it stopped and came back. DBCanvas finds Docker again by itself.",
	},
	{
		Version: "0.1.5",
		Date:    "2026-12-17",
		Title:   "Kubeadm clusters with Cilium",
		Body:    "A ready Kubeadm cluster can now get Cilium as its pod network, beside Calico and Flannel: Cilium 1.19.4 installed with its CLI, VXLAN between nodes and kube-proxy kept, so NetworkPolicy and CiliumNetworkPolicy are enforced on container and VM members alike. Pick it under Pod network in the frame, kubeadmCni: cilium in a stack file.",
	},
	{
		Version: "0.1.4",
		Date:    "2026-12-14",
		Title:   "MongoDB Diagnosis: diagnostic data, logs and statements read together",
		Body:    "FTDC Summary is now MongoDB Diagnosis: diagnostic.data, the logs and the recorded statements read together, without findings on a healthy cluster. Findings name their statement and where its time went, the log says how a process ended, and new rules cover a host's cache overcommitted, one shard doing all the work, locks, pinned history and delayed members. Headroom, forecasts, a cluster map, marks and a Markdown report.",
		Doc:     "docs/FTDC_SUMMARY.md",
	},
	{
		Version: "0.1.4",
		Date:    "2026-12-14",
		Title:   "Stalk Summary: every status variable, what was done to the server, and the capture read first",
		Body:    "Stalk Summary reads the capture first (its load, gaps, restarts and role), keeps every status variable once a second in a new Status tab, and shows what was done to the server as events in the second they happened. InnoDB, Galera, semi-sync, Group Replication and the thread pool have rules of their own, and a warning that fails a gate is listed under Why not?",
		Doc:     "docs/STALK_SUMMARY.md",
	},
	{
		Version: "0.1.4",
		Date:    "2026-12-14",
		Title:   "Case Analysis: every piece of evidence about one incident on one board",
		Body:    "A new Diagnose tab: the evidence about one incident (captures, logs, dumps, FTDC, packet captures, cores, pastes) placed on its nodes and on one UTC clock, with the topology proposed from it and the readings joined across media. A case exports and imports as one archive.",
	},
	{
		Version: "0.1.4",
		Date:    "2026-12-14",
		Title:   "Log Summary: every line explained, incidents, and Generate",
		Body:    "What happened gives one line per incident, its steps in order, each a record you can open, with the records that are absent marked. Every finding says what kind of claim it is and what supports it, what else fits, how to settle it and which logs are missing. The Files card explains every line of a log. Paste the journal or dmesg output a finding asks for and it settles what killed the server. Generate reads what was done and gives a lab, a Performance Sim scenario, a runbook and a Scratchboard checklist; Run in DBCanvas builds the lab, carries the steps out and compares the lab's records with the original's, keeping a run that reproduces it as a lab case. Compare pairs incidents across bundles; notes, a Markdown report, keys and links make a reading shareable; collected bundles show what DBCanvas itself did.",
		Doc:     "docs/LOG_SUMMARY.md",
	},
	{
		Version: "0.1.4",
		Date:    "2026-12-14",
		Title:   "Performance Sim: a load test you can trust, and scenarios that run unattended",
		Body:    "The workload can run as an open model, with operations arriving at a set rate and timed from when they were due, so a stall shows as what users saw. It has OLTP and YCSB mixes, skewed keys, timeouts, retries and a seed; p99.9, the slowest operation and errors by kind are on the charts, and objectives mark the seconds an application would miss. Impact and recovery are measured by the sim, new faults freeze a member or cap its CPU or memory, and scenarios run a test end to end and say passed, failed, aborted or invalid — twelve ship built in, and dbcanvas perfsim run runs one from a script.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.4",
		Date:    "2026-12-14",
		Title:   "Data Generator: fourteen scenarios, run modes, proxies and Valkey",
		Body:    "Fourteen scenarios create and fill a schema under their own rules, with checks and sample queries. New generators, several tables at once, run modes (rate limit, trickle, churn, bulk loads, write to a file), proxies, K3D operator clusters and Valkey keys; dbcanvas datagen and dbcanvas up --data from the command line.",
		Doc:     "docs/DATA_GENERATOR.md",
	},
	{
		Version: "0.1.4",
		Date:    "2026-12-14",
		Title:   "Vectors on Percona Server 9.7, and the DuckDB engine for MariaDB",
		Body:    "Benchmark has a Vector workload for Percona Server for MySQL 9.7.4-4 and later: k-nearest-neighbour searches on an HNSW index, with whether the index was used and recall@k against exact search. The Data Generator fills VECTOR(N) columns and the Database Explorer shows and edits vectors as [0.1,0.2,0.3]. MariaDB nodes and clusters can install the DuckDB storage engine (11.4.13, 11.8.9, 12.3.3, 13.0.2, 13.1.1 and later).",
		Doc:     "docs/BENCHMARK.md",
	},
	{
		Version: "0.1.4",
		Date:    "2026-12-14",
		Title:   "Two DBCanvas panes side by side, and a page comes back as it was left",
		Body:    "Split, ⌘K, or Shift/Alt-click on a page opens a second DBCanvas beside the first with its own pages and history, and a reload keeps it. A page you leave and come back to opens where it was.",
	},
	{
		Version: "0.1.4",
		Date:    "2026-12-14",
		Title:   "A node leads to its tools, and a crash to its core",
		Body:    "A running database node's menu opens Explorer, Data Generator, Benchmark or Query Runner on it. A database that restarts on its own is notified, and a core it wrote can be brought to an analysis client in a few clicks; MySQL-family nodes have Keep core dumps.",
		Doc:     "docs/CORE_DUMP_ANALYZER.md",
	},
	{
		Version: "0.1.4",
		Date:    "2026-12-14",
		Title:   "Smaller changes",
		Body:    "Percona Server, PXC and MySQL Community start on 8.4. Explorer draws EXPLAIN as a tree and reads MongoDB filters typed in the editor again. Canvas connections avoid other cards, clickable things show the hand cursor, terminals have a text size, Cluster Cadet's skill map says each module's state and opens its levels on right-click, and the version catalog adds Percona Server 9.7.4-4.",
	},
	{
		Version: "0.1.3",
		Date:    "2026-12-03",
		Title:   "Cluster Cadet: learn Kubernetes on a real cluster",
		Body:    "Cluster Cadet is a new application node that teaches Kubernetes skill by skill on a Kubeadm Cluster, in three tracks (Cluster Operator, App Builder, Cluster Guardian) at Basic, Intermediate and Advanced level: concept cards, commands to type, guided labs on the real cluster, and gates before what depends on them. Progress survives redeploying the stack. Start from the Kubernetes (kubeadm) + Cluster Cadet template.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.3",
		Date:    "2026-12-03",
		Title:   "Cluster Cadet: Friday rush and Story mode",
		Body:    "A Friday rush is a timed run of tickets from a whole track, checked when each is submitted. Story mode adds Dead Reckoning, a story in three books played on the cluster, with questions, mail, storms, an evidence board and a finale. Terminals stretch or undock into a window. dbcanvas cadet validate, new-lab and selftest help content authors.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.3",
		Date:    "2026-12-03",
		Title:   "Connect a service by drawing a line",
		Body:    "Draw a line between a service (PMM, Orchestrator, Keycloak, Samba AD, the Intranet as an LDAP directory, OpenBao, a Repository, SeaweedFS or Ceph) and a cluster or node, from either end. What can take it is outlined while you drag, and a box explains what DBCanvas will set up before Apply fills in the setting and opens the settings panel on it. Connect to, in the right-click menu, does the same without dragging.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.3",
		Date:    "2026-12-03",
		Title:   "The stack canvas: clusters side by side, and a side panel with named actions",
		Body:    "Clusters in one lane stand side by side, so a stack with several opens at full size. The side panel names its actions (Console, Files, Restart, and the rest under More), opens on settings or live figures, and has Manage and Connections as tabs; the canvas fades unrelated nodes only on Connections. Settings that cannot change while deployed are drawn as fixed.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.3",
		Date:    "2026-12-03",
		Title:   "⌘K runs commands, and Destroy, Share and notifications say more",
		Body:    "⌘K runs Deploy, Validate, Add a node, Destroy and more for the stack on screen, with results in groups. Destroy asks in a dialog that names the stack and its nodes. Share offers to turn shared sessions on when they are off. The bell keeps one entry per deploy.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.3",
		Date:    "2026-12-03",
		Title:   "A console on a node while it is still being set up",
		Body:    "Console is offered as soon as a node's container is running: while packages are being installed and the server configured, and after a set-up that failed. It is in the side panel, the right-click menu, the Table view, a terminal's New console list and on each row of the Deployment panel. Nodes whose image has no shell (the simulators, Pager Panic, Cluster Cadet and MClusterAdmin) never offer one.",
	},
	{
		Version: "0.1.3",
		Date:    "2026-12-03",
		Title:   "Clearer states on every page",
		Body:    "Buttons that cannot be used say why. Empty pages name the next step and link to it. Diagnose, Settings and API share one tab style, every Administration setting has Save, and fields keep the width they are given. Delete for a node or cluster is in the side panel's header and the right-click menu, no longer inside the settings form.",
	},
	{
		Version: "0.1.3",
		Date:    "2026-12-03",
		Title:   "MariaDB 13, and new nodes start on the newest series",
		Body:    "MariaDB 13.0, 13.1 and 13.2 join the version picker, and a new node or cluster starts on the newest series it can install: MySQL-family 9.7, MariaDB 13.2, PSMDB 8.3, PostgreSQL 19 and ProxySQL 3. The version catalogue is refreshed for both architectures.",
	},
	{
		Version: "0.1.3",
		Date:    "2026-12-03",
		Title:   "reval-summary on Valkey servers and the Linux Client",
		Body:    "A Valkey node, a Valkey Cluster or Sentinel, and the Linux Client can install reval-summary, a summary and health check for Valkey and Redis OSS with an HTML report. Install reval-summary is under Valkey tools in the settings; a cluster installs it on every member once each server is running. It is the script at the project's latest GitHub release tag, in /usr/local/bin. The Linux Client has no valkey-cli of its own, so there it builds the reports from a collected directory.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.3",
		Date:    "2026-12-03",
		Title:   "PSMDB Replica Set and Sharded: LDAP, Kerberos, Keycloak and OpenBao",
		Body:    "A PSMDB Replica Set and a PSMDB Sharded cluster take LDAP (the Intranet's OpenLDAP or Samba AD) and Kerberos (Samba AD) sign-in, in the cluster's Security section. Every member, and the mongos router, is configured before it first starts; with Kerberos each gets its own keytab. Keycloak OIDC (MONGODB-OIDC) is there too, with the realm, client, groups and sample users created at deploy. Encrypt with OpenBao keys every mongod member at rest, each with its own mount. A line drawn to the Intranet, Samba AD, Keycloak or OpenBao sets the same thing, and each member's Directory Login, Keycloak SSO or Encryption tab shows the result.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.3",
		Date:    "2026-12-03",
		Title:   "dbcanvas kinds lists every kind's opt. fields",
		Body:    "dbcanvas kinds now lists, under each kind, the fields opt.FIELD=VALUE sets on it and, for a cluster, the fields member.FIELD=VALUE sets on every member. dbcanvas kinds KIND prints one kind with what each field does, its type, values and default, so an entry such as 'ps,version=9.7,opt.installInnodump=true' can be written from the terminal.",
		Doc:     "docs/CLI.md",
	},
	{
		Version: "0.1.3",
		Date:    "2026-12-03",
		Title:   "Removed: Support Sim, pgvector Support Sim and Ledger Sim, and their templates",
		Body:    "The Support Sim, pgvector Support Sim and Ledger Sim node types are removed; so are the PostgreSQL + pgvector and PSMDB Vector Search templates, replaced by Percona Operator for PostgreSQL and for MongoDB templates on k3s. Stock Market Sim, Performance Sim, Pager Panic and Cluster Cadet nodes have no Console, Files or Upload files: their menu opens their pages and starts or stops them.",
	},
	{
		Version: "0.1.3",
		Date:    "2026-12-03",
		Title:   "Smaller changes",
		Body:    "Performance Sim's lag stressors work on MariaDB, and MariaDB replicas' read_only option file is no longer ignored. DBCanvas unpacks its bundled files again whenever they change, not only on a new version. A copy onto a node shows as a small card in the corner, with the file's name, its progress and Show in Files. While a stack deploys, its canvas no longer lets nodes be added or removed. dbcanvas rm and down take --id to name a stack by its ID alone. A stack's lifetime can be any duration from 30 minutes to 30 days (Custom… in the new-stack dialog), and DBCANVAS_DATA can be a folder at any depth. Disk limits and Performance Sim's disk and IOPS caps work when Docker runs in a virtual machine, as on macOS.",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "A new look: one theme in Dark and Light",
		Body:    "DBCanvas has one theme, Canvas, in Dark (the default) and Light, or System to follow your computer. Status colours mean the same on every page, and the Geist typefaces ship with DBCanvas. Change it in Settings › Preferences or from your avatar's menu.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "One workspace: the icon rail, and Stacks as the home page",
		Body:    "Every page opens from the icon rail on the left. DBCanvas opens on Stacks: each stack's state, load and time left, what needs attention and recent activity, with the one action that fits on each row. ⌘K finds any page, stack, node or template, and ? lists the keyboard shortcuts.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "The stack canvas arranges itself in role lanes",
		Body:    "The canvas lays a stack out by role, in lanes, with each cluster one block, and nothing overlaps. Only real relationships are lines, showing each one's deploy state; implied ones are badges. Drag a line from a cluster onto a service to set the relationship. The add menu suggests what the stack is missing.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "Windows and tabs for consoles, files and web pages",
		Body:    "Terminals, file managers, web pages and VNC desktops open in windows inside the page: drag, resize, snap or minimise them. Consoles share a window as tabs you can reorder, split or drag out. A stack's windows come back as you left them, and Open windows in the top bar lists every one.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "Diagnose is one page, with a tab per tool",
		Body:    "Logs, pt-stalk, FTDC, Packets, Core dump and the Kubernetes tools are tabs of one Diagnose page, each at its own address and keeping its work while another is shown. A tab that cannot read the node you are working on says why.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "One node picker, Investigate, and links that open a tool on a node",
		Body:    "Every tool uses the same picker, and the node you pick last is where the others start. Investigate on a node opens its logs, activity, pt-stalk, packets or FTDC with the node already picked, and ?target=<stack>/<node> in any tool's address does the same from a link.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "Benchmark and Query Runner keep their runs, and run through proxies",
		Body:    "Finished runs are kept across restarts; tick two to compare them figure by figure. Benchmark charts throughput second by second. Both can target an HAProxy, ProxySQL, PgBouncer or MySQL Router in front of a cluster, so the load goes through the proxy.",
		Doc:     "docs/BENCHMARK.md",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "Kanban cards link what they are about, and New repro board",
		Body:    "A card can link stacks, nodes, packet captures and Scratchboard boards, each a chip that opens it. New repro board, in a stack's ⋯ menu, makes a board named after the stack with a first card linking it.",
		Doc:     "docs/KANBAN.md",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "Scratchboard: paste opens the card that reads it",
		Body:    "Paste or drop text on a board and it opens in the card that reads it, such as a certificate in the TLS Inspector or an EXPLAIN in the EXPLAIN reader. ⌘K finds every card, and the Database Explorer's Explain tab has Read it in Scratchboard.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "The terminal follows the theme",
		Body:    "Terminals are light in Light and dark in Dark, with colours tuned so yellow and white stay readable on a light background. Settings › Preferences › Terminal keeps them always dark.",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "Settings: Preferences and Administration",
		Body:    "Settings has two tabs: Preferences, your own (theme, terminal, tooltips, times, adding nodes), which follow you to another browser; and Administration, what the installation allows (shared sessions, API tokens, uploads, history and alerts).",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "PMM serves an Intranet-CA certificate by default, in compose too",
		Body:    "A new PMM 3 node's HTTPS is signed by the Intranet CA, so the stack's desktop browser opens it without a warning, on the canvas and in compose alike. \"options\": {\"generateCert\": false} keeps PMM's own certificate, and a deployed PMM keeps the one it was built with.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "Pager Panic: 52 new tickets, add-ons and VM clusters",
		Body:    "Pager Panic's Kubernetes bank has 84 tickets in 11 categories: application releases, Helm, autoscaling, Ingress, configuration and security, observability, hardening and supply chain join the cluster repairs. The systems check installs metrics-server, ingress-nginx and, on VM clusters, Falco, and a ticket the cluster cannot run says why. The AppArmor, Falco and kube-bench tickets need the Kubeadm nodes to run as VMs.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "Removed: the Desktop and Classic layouts, the Dashboard, Look and the page limit",
		Body:    "The icon rail replaces the Desktop and Classic layouts, and the Stacks page replaces the Dashboard. The Look setting is gone with the one theme, and so is the limit on open pages, since a page you leave keeps its state.",
	},
	{
		Version: "0.1.2",
		Date:    "2026-11-28",
		Title:   "Smaller changes",
		Body:    "Every built-in template but the Kubeadm one now includes PMM, and PXC + ProxySQL + PMM is now PXC + ProxySQL + PerfSim. The bell says when a deploy completes or fails, and the Health Timeline shows each deploy. The Data Generator offers a sample schema on an empty node, and its emails and URLs use example.* domains. dbcanvas passwords shows the PMM 3 admin password. The version catalogue has PMM 3.11.0, and PG operator 3.1.1, which cannot be installed, is gone. All in One MongoDB now uses MONGODB_ADMIN_PASSWORD: redeploy one deployed before 0.1.2.",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-27",
		Title:   "Nodes as virtual machines, with Lima",
		Body:    "A node can now run as a virtual machine instead of a container: Runs on in the editor, runtime: vm in a stack file, runtime=vm with dbcanvas up --node, or \"runtime\":\"vm\" through the API. A VM has its own kernel, systemd and SELinux or AppArmor, and joins the stack network through the Intranet like any container. Percona XtraDB Cluster, Percona Server, MySQL Community, InnoDB Cluster, MariaDB, PostgreSQL, Patroni, repmgr, Spock, pgstream, PSMDB, ProxySQL, HAProxy, PgBouncer, Orchestrator, Valkey, OpenBao, Samba AD, All in One, the Linux Client and Kubeadm clusters can run this way. The machine's own architecture runs natively; the other runs under QEMU emulation, slowly. Lima (limactl) must be installed.",
		Doc:     "docs/VM_NODES.md",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-27",
		Title:   "VM nodes: SELinux, network conditions, sizes and restarts",
		Body:    "Each VM node picks its SELinux mode. CPUs and memory size the VM when it is created, and network conditions (latency, jitter, loss, a bandwidth cap) apply on its link to the stack network, Oracle Linux included. Validation reports a missing QEMU for an emulated architecture, and warns when the VMs would need more memory than the machine has. VMs of a running stack start again after the machine or DBCanvas restarts, and their services keep their own stop timeouts. The node menu copies a limactl shell command for a VM.",
		Doc:     "docs/VM_NODES.md",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-27",
		Title:   "Performance Sim: idle connections",
		Body:    "Performance Sim has an Idle connections stressor for MySQL, PostgreSQL, MongoDB and Valkey: it opens a number of connections (20 by default) that sit there doing nothing, the way an application's idle pool does.",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-27",
		Title:   "Operator Summary reads the current collector's logs",
		Body:    "pt-k8s-debug-collector now keeps one log per container instead of one per pod. Operator Summary reads both layouts: each pod row shows the tail of its failing container, or of the one the pod is named after, and says which; the operator panel reads the operator's own container rather than its sidecars; and Log Summary gets one source per container.",
		Doc:     "docs/OPERATOR_SUMMARY.md",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-27",
		Title:   "Database containers get 120 seconds to stop",
		Body:    "A stop, restart or redeploy gives a database container 120 seconds to shut down instead of Docker's 10, so a PXC member or a busy server finishes its own shutdown instead of being killed and recovering at the next start.",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-27",
		Title:   "PMM: password policy and ProxySQL",
		Body:    "PMM 3 refuses an admin password without upper and lower case, a digit and a symbol, which made PMM fail to install; DBCanvas now generates one that meets the policy. PMM also registers the ProxySQL nodes it monitors when PMM comes up after them.",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-27",
		Title:   "Core Dump Analyzer and the Linux Client",
		Body:    "Core Dump Analyzer resolves a crash against a flat directory of libraries copied from the server, not only a tree laid out like the root filesystem, so a VM node's core no longer shows ??. The Linux Client used for core-dump analysis runs in a container: a VM cannot share the dump folder.",
		Doc:     "docs/CORE_DUMP_ANALYZER.md",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-27",
		Title:   "Read-only tokens no longer open terminals",
		Body:    "A node's terminal, the Operator Debugger and gdb are interactive sockets that open with a GET but hand over a shell, so they now need a token with write scope, as they already did for shared-session guests.",
		Doc:     "docs/API.md",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-27",
		Title:   "Smaller fixes",
		Body:    "Start links from dbcanvas open last 3 minutes. Database Explorer reaches a cluster through ProxySQL as the application user. Packet Inspector captures on a VM node's stack link. OpenBao unseals at every start, MariaDB starts at boot on Oracle Linux, pbm-agent stays off until backups are configured, and InnoDB Cluster defaults to the newest LTS repository. Kubernetes States samples CloudNativePG, Crunchy and OpenEverest resources. The version catalogue is refreshed, and PGDG on Oracle Linux 9 offers every release again.",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-24",
		Title:   "XtraBackup backups of encrypted MySQL servers",
		Body:    "Percona Server, PXC and MySQL servers encrypted with a keyring file or OpenBao can now be backed up with XtraBackup. A backup carries its tablespace keys under a transition key DBCanvas keeps, sealed with the stack's other secrets, never in the bucket; an incremental uses its base's. A restore writes a new master key into each restored member's own keyring, so a replica restored from the primary's backup, or a PXC member from another's, needs nobody else's keyring.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-24",
		Title:   "Encrypt binary logs, redo and undo logs, and temporary tablespaces",
		Body:    "With a keyring file or OpenBao, a Percona Server, PXC or MySQL server can also encrypt its binary and relay logs (binlog_encryption, 8.0.14 and later), its InnoDB redo and undo logs, and, on Percona Server and PXC, its temporary tablespaces. The options are set before the server first starts and checked at deploy. Binary log encryption is not offered together with XtraBackup point-in-time restore, whose replay cannot read an encrypted binary log.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-24",
		Title:   "The Encryption tab rotates the master key and downloads the keyring file",
		Body:    "A running encrypted MySQL-family server's Encryption tab shows its keyring as it is now: the keyring file's size, owner and last write, the keys it holds, the encrypted tablespaces, the encryption variables and the last master-key rotation. Rotate master key rotates the InnoDB master key (and the binary log one with binary log encryption on) on that server; Download keyring file saves a copy of a keyring file. PXC members get the Encryption tab too.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-24",
		Title:   "Keyring file encryption for Percona Server, PXC and MySQL",
		Body:    "Data-at-rest encryption with a keyring file on the server itself, as an alternative to OpenBao: on standalone Percona Server and MySQL nodes, and on the Percona Server replication, PXC and MySQL replication clusters. 8.4 and 9.7 use component_keyring_file, 5.7 and 8.0 the keyring_file plugin. The keyring is in place before the server first starts, and every cluster member has one of its own. default_table_encryption is now set only where the server has it (8.0.16 and later), for OpenBao too.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-24",
		Title:   "The designer shows each node's problems as you edit",
		Body:    "The designer asks the server to validate the stack after every change and shows each node's or cluster's errors and warnings at the top of its form, with a red dot on the canvas for anything that has an error. The rules are the server's, so the form and a deploy say the same thing. Which release has which MySQL option comes from one table, also at GET /api/catalog/mysql-features.",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-24",
		Title:   "PostgreSQL 19, from Percona and PGDG",
		Body:    "The version catalogue lists PostgreSQL 19 for Percona (ppg-19) and PGDG (no EL8 build), with pg_tde, pg_oidc_validator, the psql client and HAProxy for it. PGDG publishes repmgr up to PostgreSQL 18, so repmgr stays at 18; Spock stays at 15 to 18.",
	},
	{
		Version: "0.1.1",
		Date:    "2026-11-24",
		Title:   "Installing on macOS, and checking a download",
		Body:    "The install steps say how to clear the quarantine flag macOS puts on a binary downloaded in a browser, or how to download it with curl instead. Getting started shows how to check a download against dbcanvas-checksums.txt and its Sigstore signature.",
		Doc:     "docs/GETTING_STARTED.md",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-17",
		Title:   "One dbcanvas binary, nothing else to install",
		Body:    "DBCanvas is now a single dbcanvas program for macOS and Linux that drives the Docker you already have; there is no container, compose file or checkout to install. A command that needs it starts it in the background when it is not running, and returns the prompt at once. It listens on 127.0.0.1 only, stops by itself once it has been idle for ten minutes with nothing deployed, and switches to a replaced binary once no deploy is running and no tab is open. dbcanvas stop stops it; nothing is installed as a system service.",
		Doc:     "docs/GETTING_STARTED.md",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-17",
		Title:   "Signing in with a one-time start link",
		Body:    "There are no accounts any more: whoever runs dbcanvas owns it. dbcanvas open opens the browser through a one-time start link, which sets a session cookie; the port refuses everything without a credential, so another user on the same host cannot use it. On a server with no browser (no display, or an SSH session) it prints the SSH tunnel to make from your own computer and the link to open there, and on publicUrl too when one is set. API tokens stay, created with dbcanvas token create or on the API page, and shared sessions still let guests join a stack.",
		Doc:     "docs/SECURITY.md",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-17",
		Title:   "Everything in ~/.dbcanvas",
		Body:    "The database, the encryption key, settings, downloaded tools and the files the binary unpacks live in ~/.dbcanvas (DBCANVAS_DATA moves it). config.yaml there takes the settings that used to be in .env: port, publicUrl, dockerSocket, platform, imageRegistry, networkRange, and anything else under env:. The version catalogue is built into the binary; dbcanvas versions update downloads a newer one, only when asked, and dbcanvas versions reset goes back.",
		Doc:     "docs/CONFIGURATION.md",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-17",
		Title:   "Stacks from the command line: stack files, up, down, rm",
		Body:    "dbcanvas ls lists stacks, dbcanvas export writes one as a YAML stack file, and dbcanvas up -f applies a stack file and deploys it, as the canvas would. dbcanvas down and dbcanvas rm take a stack down or remove it. A stack file names its nodes or a design, its TTL and labels, and optionally the platform its database nodes run as.",
		Doc:     "docs/CLI.md",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-17",
		Title:   "Choose each node's architecture",
		Body:    "The default architecture is the Docker host's own, detected at start. Each database node can be set to amd64 or arm64 on the canvas or in a stack file (dbcanvas up --platform), with a note when it runs under emulation; each architecture reads its own version catalogue. K3D and Kubeadm clusters always run natively, and PMM 3 runs arm64 from 3.10.0.",
		Doc:     "docs/CONFIGURATION.md",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-17",
		Title:   "Node passwords are generated and sealed",
		Body:    "The passwords the nodes' accounts use (APP_PASSWORD, PMM_ADMIN_PASSWORD, VNC_PASSWORD and the rest) are generated on first run and kept encrypted in the database instead of an example file. dbcanvas passwords shows them, and a value set under env: in config.yaml takes precedence. dbcanvas rotate-key re-encrypts the database under a new key.",
		Doc:     "docs/CONFIGURATION.md",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-17",
		Title:   "Each stack network is a free /24",
		Body:    "A stack's network is now a /24 DBCanvas finds free when it creates it, instead of a range Docker hands out from its few default pools, which run out on a host many people share. It avoids every Docker network, Docker's own pools, the host's interfaces and routes, and the Kubernetes ranges; networkRange in config.yaml limits where it looks. dbcanvas network check shows where the next one would go without creating anything.",
		Doc:     "docs/CONFIGURATION.md",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-18",
		Title:   "Scripts: compose on the command line, exec, cp and JSON",
		Body:    "dbcanvas up NAME --node SPEC... --ttl 8h creates and deploys a stack from compose entries without a file. dbcanvas exec STACK NODE -- CMD runs a command in a node with the command's own output and exit status, and dbcanvas cp copies a file to or from a node. dbcanvas ls shows each stack's state from its nodes (running, deploying, failed, not deployed or expired) and how many are running. ls, status, up and exec take --json; dbcanvas kinds lists the compose kinds, and dbcanvas commands --json every command and flag this build accepts. Exit status 2 is a usage error and 3 a failed deploy.",
		Doc:     "docs/CLI.md",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-18",
		Title:   "Compose builds Kubernetes clusters with an operator",
		Body:    "dbcanvas up NAME --node 'k3d:2,opt.k3dOperator=pxc' composes a K3D cluster of 1 to 3 k3s nodes running an operator, from the same defaults as the canvas. In any compose entry, opt.FIELD=VALUE sets a catalogued field on the node or on a cluster's frame, and member.FIELD=VALUE sets one on every member. A dry run lists the exact build each entry resolved to, with its OS and architecture.",
		Doc:     "docs/CLI.md",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-18",
		Title:   "Keycloak's admin console opens in the VNC Browser",
		Body:    "Keycloak publishes no host port, so Open in VNC Browser now opens its admin console in Firefox on the stack's desktop, at the address its issuer is pinned to. The canvas menu, the stack folder window and the Keycloak panel offer it.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-18",
		Title:   "DBCanvas opens on Database Stacks",
		Body:    "The start link, an address with no page named, and the classic shell with every tab closed open the Database Stacks page instead of the Dashboard. A link that names a page still opens that page.",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-18",
		Title:   "Every stack expires: 30 days at most",
		Body:    "A stack's lifetime is 2 hours, 4 hours, 8 hours, 24 hours, 2 weeks or 30 days; none is kept forever. Extending a stack never takes its end further than 30 days from now.",
		Doc:     "docs/CLI.md",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-17",
		Title:   "dbcanvas doctor",
		Body:    "dbcanvas doctor checks everything in one place: Docker and access to its socket, the architecture, the base images, both version catalogues, the data folder's permissions and free space, the encryption key, stack networks, k3d and the bundled files, with how to fix each problem it finds.",
		Doc:     "docs/CLI.md",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-17",
		Title:   "Nodes are reached through Docker on macOS too",
		Body:    "Database connections, node web pages, VNC, the simulators and the K3D debugger reach stack nodes through the Docker API, so they work where the host cannot route to container addresses, as with Docker Desktop and Rancher Desktop on macOS.",
	},
	{
		Version: "0.1.0",
		Date:    "2026-11-17",
		Title:   "Removed: the container install, accounts, dbcanvas-cli and Vagrant",
		Body:    "0.1.0 starts with a new database in ~/.dbcanvas; nothing in a 0.0.x installation is read or changed. It drops the docker-compose installation, user accounts with their roles, approval and owners, sharing between accounts (published templates, shared Kanban boards and assignees), the separate dbcanvas-cli (its commands are in dbcanvas), and the Vagrant VM backend. Stacks can be carried over as stack files: export them from the 0.0.x installation and apply them with dbcanvas up -f.",
	},
	{
		Version: "0.0.30",
		Date:    "2026-11-17",
		Title:   "Missing images are pulled at deploy",
		Body:    "A deploy that needs one of DBCanvas's own images this host does not have pulls it from IMAGE_REGISTRY (ghcr.io/jaimesicam by default, the registry make pull-images uses) instead of failing with a make target to run. Validate says which images the deploy will pull, and one the registry cannot provide is an error with the registry's reason; a pull that fails during the deploy is the node's error, naming what was tried. Nodes that need one image share one pull, and a pulled image must be of the architecture asked for. IMAGE_REGISTRY=off turns the pulls off.",
		Doc:     "docs/CONFIGURATION.md",
	},
	{
		Version: "0.0.30",
		Date:    "2026-11-17",
		Title:   "arm64 installations, published for both architectures",
		Body:    "Each platform has its own version catalog (versions.yaml for amd64, versions-arm64.yaml for arm64), images.yaml keeps both architectures' base images, and the OS pickers offer only this installation's. Every release image is now published for amd64 and arm64, the demo applications under one multi-architecture tag, and make pull-images checks each pulled image's architecture. The K3D diagnostics collector is built from percona-toolkit's source for both, so a capture runs natively on Apple Silicon instead of emulated. CentOS 7 stays amd64 only.",
		Doc:     "docs/CONFIGURATION.md",
	},
	{
		Version: "0.0.30",
		Date:    "2026-11-17",
		Title:   "Pager Panic: pick a mode, then start",
		Body:    "Choosing Arcade, Marathon or Practice shows that mode's rules; Practice adds the ticket list with category and difficulty filters, and nothing starts until START (arrow keys and Enter work too). The systems check runs in the background from the title screen, so START usually begins the shift at once; otherwise the check screen shows a progress bar with each step's time, and the shift starts by itself when the check passes. A failed check stays on screen with the failed step, to be checked again.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.30",
		Date:    "2026-11-17",
		Title:   "Pager Panic in a shared session",
		Body:    "In a shared session the game's terminals open inside the game on every screen instead of as DBCanvas terminals. Whoever has control types; everyone else watches a tab marked WATCHING. Anyone with control can open and close terminals for everyone, a player without control is told to ask for it, and a game page that reloads gets its open terminals back.",
		Doc:     "docs/SHARED_SESSIONS.md",
	},
	{
		Version: "0.0.30",
		Date:    "2026-11-17",
		Title:   "Settings: preferences save again, and say whom they affect",
		Body:    "The Appearance and Workspace options (theme, look, tooltips, terminal, terminal stacking, deployment, adding nodes, Scratchboard) save again. Every setting is marked Only you, saved to your account, or Everyone, instance-wide and changed only by an administrator. Every account, guests included, now has its own Appearance and Workspace tabs; the security groups' Settings feature, renamed Installation settings, decides only whether the Access & security and System tabs show.",
	},
	{
		Version: "0.0.30",
		Date:    "2026-11-17",
		Title:   "Log Summary: MongoDB slow queries and the PRIMARY on the timeline",
		Body:    "A slow query digest for MongoDB groups slow-query lines by query shape and ranks them by total time, CPU, count, slowest run, documents examined per document returned or bytes read, with p95, a severity and its reasons, the plans and a link to when the shape ran. On the cluster timeline every stripe names its state, the PRIMARY is outlined, and each stretch a member was PRIMARY is shaded across its lane, so a failover shows as the shading moving.",
		Doc:     "docs/LOG_SUMMARY.md",
	},
	{
		Version: "0.0.30",
		Date:    "2026-11-17",
		Title:   "Performance Sim: many tables at once",
		Body:    "A Many tables section creates a set of small tables (1,000 tables of 10 rows by default) in a database of its own and drops them, as one statement or one table at a time. Both run as jobs with progress and Cancel, shaded on the timeline and written to the event log, so their effect on latency shows on the charts.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.30",
		Date:    "2026-11-17",
		Title:   "Smaller changes",
		Body:    "The Oracle Linux, Debian and Ubuntu base images and the Kubeadm node install sudo. The version catalog adds Percona Server 8.4.11 and 9.7.2, PSMDB 8.0.38, PostgreSQL 18.7 and the Percona Server operator 1.3.0. A refused Docker call reports Docker's message, not only its status. make adopt-images covers every demo application and the Kubeadm node. Pager Panic's sound is on unless the player turned it off.",
	},
	{
		Version: "0.0.29",
		Date:    "2026-11-12",
		Title:   "Pager Panic — an on-call game on a Kubeadm Cluster",
		Body:    "A Pager Panic node is a game played against a Kubeadm Cluster on the canvas. After a systems check, tickets arrive over a 60-minute shift, each with a timer: incidents such as a stopped kubelet or a Service with no endpoints, and requests such as an etcd snapshot or a NetworkPolicy. The player fixes them on the real nodes from terminals inside the game, watches the ticket's app come back in its browser, and DBCanvas checks the cluster to clear the ticket. Arcade, Marathon and Practice modes, a debrief with every solution, a progress display while the next ticket is prepared, and sounds for hovering, choosing and a failed check. The new Kubernetes (kubeadm) + Pager Panic template starts one ready to play, and a Kubeadm Cluster now starts with three nodes.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.29",
		Date:    "2026-11-12",
		Title:   "APP_HOST_OVERRIDE: exposing DBCanvas is asked for twice",
		Body:    "DBCanvas no longer starts while APP_HOST is anything but a loopback address unless APP_HOST_OVERRIDE=on is set in .env as well: whoever can reach the sign-in page and has an account can deploy privileged containers on the Docker host. make compose and make up stop with the reason before starting anything, and the app refuses at startup too. An installation already published on 0.0.0.0 or a LAN address needs APP_HOST_OVERRIDE=on added to its .env before upgrading.",
		Doc:     "docs/SECURITY.md",
	},
	{
		Version: "0.0.29",
		Date:    "2026-11-12",
		Title:   "Deleted and expired stacks",
		Body:    "A stack stops being openable the moment its delete is sent: its row in Database Stacks is dimmed while it is torn down, an open canvas of it returns to the list, and its desktop icon and folder window go. A stack deleted elsewhere is noticed the same way. Deploying an expired stack starts its lifetime over, within the security group's longest, instead of being torn down again by the expiry reaper.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.29",
		Date:    "2026-11-12",
		Title:   "make images builds every image",
		Body:    "make images, and so make install, now builds every image a node can need: the operating-system bases, the Intranet, VNC desktop, K3D collector and Kubeadm node, and the demo applications. A failed image is reported and the rest still build. make extra-images is gone, and make install-pull pulls the demo applications too. The Kubeadm node has the full vim, and Keycloak counts as running once it accepts a login.",
		Doc:     "docs/CONFIGURATION.md",
	},
	{
		Version: "0.0.28",
		Date:    "2026-11-09",
		Title:   "Standby clusters for Patroni and the PostgreSQL operator",
		Body:    "A link between two Patroni clusters makes one a standby cluster of the other: read-only, streaming from every source member, with promote and compose's standbyOf=. Two K3D frames running the Percona Operator for PostgreSQL take the same link, streaming from the source's primary and reading its repository when both back up to the same bucket. From operator 3.1.0 the certificates come from the Intranet CA or OpenBao through cert-manager, with the cluster's host names in the server, replication and pgBouncer certificates.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.28",
		Date:    "2026-11-09",
		Title:   "HAProxy from Percona or PGDG, and upstream ProxySQL",
		Body:    "An HAProxy node chooses where haproxy comes from: the OS, Percona's repositories or PGDG's (Oracle Linux), with a version. A ProxySQL node or cluster can run upstream ProxySQL from repo.proxysql.com, configured by proxysql-admin or natively with mysql_galera_hostgroups. Upstream ProxySQL 3 on a standalone node also fronts PostgreSQL: a node or a Patroni, repmgr, streaming replication or Spock cluster, with rwsplit or primary routing. The Watchtower node type is gone.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.28",
		Date:    "2026-11-09",
		Title:   "Labels, scoped tokens and stack events for programs",
		Body:    "Stack names are unique per owner. Stacks carry labels, set on create and compose, edited in the stack list or with dbcanvas-cli stack label, and used to filter list, destroy and delete. An API token can be limited to the stacks it creates or to labels. A deleted stack answers 410 Gone saying when, why and by whom, and GET /api/stacks/events streams stack lifecycle changes (dbcanvas-cli stack events). dbcanvas-cli commands --json describes every command for a program to read.",
		Doc:     "docs/API.md",
	},
	{
		Version: "0.0.28",
		Date:    "2026-11-09",
		Title:   "Security group limits, guest accounts and doctor",
		Body:    "Administrators can limit each security group's longest stack lifetime, stacks and deployed nodes per account, and node types it may not deploy. Each guest gets an account of its own, removed with its stacks after a week unused, and guest sign-in on an installation reachable beyond the machine needs an administrator's confirmation. dbcanvas-cli doctor and make doctor check an installation; a new .env gets random passwords, and administrators see a notice while any are still the example ones. Settings is split into tabs. docs/SECURITY.md describes the security model.",
		Doc:     "docs/SECURITY.md",
	},
	{
		Version: "0.0.28",
		Date:    "2026-11-09",
		Title:   "Big Hole as an install option",
		Body:    "Big Hole is no longer a node of its own. It is an option on a MongoDB replica set, sharded cluster or standalone node and on the Linux Client, installed on each data member from files built into the app image and opened from the node's links.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.28",
		Date:    "2026-11-09",
		Title:   "Signed CLI releases and prebuilt node images",
		Body:    "A version tag builds dbcanvas-cli for every platform on GitHub and signs it with Sigstore (keyless); the release carries the binaries, a checksum list and a signature for each. The builds are reproducible, so a server offers exactly the release's binaries, and dbcanvas-cli version --verify checks one against the server or, with --release, against GitHub. The node images can be published to and pulled from a container registry (make pull-images, make install-pull). Oracle Linux nodes have hostname installed.",
		Doc:     "docs/SECURITY.md",
	},
	{
		Version: "0.0.27",
		Date:    "2026-11-05",
		Title:   "ProxySQL, HAProxy and XtraBackup for MySQL Community",
		Body:    "A MySQL Community replication cluster can be fronted by a ProxySQL node or cluster (rwsplit or primary) or an HAProxy node, and a MySQL Community node or replication cluster can be backed up with Percona XtraBackup to SeaweedFS, with incrementals and point-in-time restore. XtraBackup of the server's series is installed at deploy when backups are on, or by the first backup when they are turned on later.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.27",
		Date:    "2026-11-05",
		Title:   "LDAP and Kerberos on PGDG PostgreSQL",
		Body:    "Directory login (LDAP and Kerberos) on a standalone PostgreSQL node now works for PGDG builds and on Ubuntu, for PGDG and Percona alike. In compose, the Samba AD DC runs on Ubuntu 24.04 and a kerberos link keeps the directory an ldap link chose.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.27",
		Date:    "2026-11-05",
		Title:   "The CLI is dbcanvas-cli, with node exec and help on every command",
		Body:    "The CLI download and command are now dbcanvas-cli; an existing install keeps its profiles after renaming the binary, and make cli installs this machine's build into ~/.local/bin. dbcanvas-cli node exec runs one command on a node without the console, returning its output and exit code (--stdin, --timeout, --user). -h/--help works on every command and subcommand, api accepts -d for --data, and whoami shows the token's scope and expiry from the server. An /api path no route matches answers with a JSON 404.",
		Doc:     "docs/CLI.md",
	},
	{
		Version: "0.0.27",
		Date:    "2026-11-05",
		Title:   "README stack matrix and fixes",
		Body:    "The README opens with tables of each engine's topologies, versions and compose kinds, what a deploy configures per engine, the post-deployment operations per cluster type, and the dbcanvas-cli commands by task. Compose's backup link no longer touches the members of a cluster, the design add and update endpoints refuse keys they do not know instead of ignoring them, and Oracle Linux nodes have which installed.",
	},
	{
		Version: "0.0.26",
		Date:    "2026-11-05",
		Title:   "MongoDB Community (MDB) and PGDG PostgreSQL",
		Body:    "The Library has MongoDB Community Server beside Percona Server for MongoDB — MDB, MDB Replica Set and MDB Sharded, from repo.mongodb.org (6.0 to 8.2) — and PostgreSQL from the PostgreSQL Global Development Group: PostgreSQL (PGDG), Patroni Cluster (PGDG) and PostgreSQL Replication (PGDG). All in One can run them too. They are the same nodes as Percona's with a different build, so PMM, backups, Log Summary, FTDC, switchover and joining a running cluster all work. Options only Percona's builds have (Keycloak OIDC, LDAP and Kerberos sign-in, encryption at rest, vector search, pg_tde, pg_stat_monitor, pgAudit, set_user) are not offered, and the form says why. Compose kinds mdb, mdb-rs, mdb-sharded, pg-pgdg, patroni-pgdg and pg-stream-pgdg.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.26",
		Date:    "2026-11-05",
		Title:   "Kubeadm Cluster: Kubernetes built with kubeadm",
		Body:    "A new Kubernetes frame beside K3D: Ubuntu 24.04 nodes with containerd and kubeadm, kubelet and kubectl at the release you pick, the first member as control plane and console. Stop it ready (Calico or Flannel installed, every node Ready), initialized (no pod network) or merely prepared, to run kubeadm init yourself from /root/kubeadm-config.yaml. Kubernetes States and a Linux Client's kubeconfig work with it, and members added later join as workers.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.26",
		Date:    "2026-11-05",
		Title:   "Guest sign-in and security groups",
		Body:    "An administrator can turn on Continue as guest: one shared guest account, with no password or profile changes, which works from the API and dbcanvas login --guest too, and is signed out everywhere when the setting goes off. Settings also has security groups — Administrators, Regular Users and Guests — choosing which pages each may use, enforced by the server for the UI, the API and tokens (dbcanvas group list / set).",
		Doc:     "docs/API.md",
	},
	{
		Version: "0.0.26",
		Date:    "2026-11-05",
		Title:   "Sturdier Repository downloads and host ports",
		Body:    "A Repository mirror no longer hangs on a connection that goes silent mid-file: a stalled download is dropped after 30 seconds and resumed, from HTTPS or HTTP (a new Protocol setting: Auto, HTTPS or HTTP). Host ports for PMM, Orchestrator, the simulators and the other published nodes are now chosen on the Docker host itself, kept across restarts and recorded, so a port something else on the host holds is no longer picked, and Docker's own error is shown when a start fails.",
	},
	{
		Version: "0.0.25",
		Date:    "2026-11-02",
		Title:   "PostgreSQL Replication: streaming replication with no failover manager",
		Body:    "A new PostgreSQL cluster in the Library: Percona PostgreSQL with PostgreSQL's own streaming replication and nothing on top. Member 1 is the primary; the others are hot standbys made with pg_basebackup, each with its own replication slot (optional). Commits can wait for N standbys (ANY N, at on, remote_write or remote_apply), and pgBackRest backs it up to SeaweedFS. Nothing promotes a standby by itself: a switchover from the right-click menu stops the primary cleanly, waits until the candidate has replayed past its shutdown checkpoint, promotes it and re-points the others (rewinding the old primary with pg_rewind if it cannot follow). Members join a running cluster and rebuild from the primary; HAProxy, PgBouncer and every PostgreSQL tool and simulator work with it. Compose kind pg-stream, with syncStandbys=N.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.25",
		Date:    "2026-11-02",
		Title:   "mydumper among the MySQL tools",
		Body:    "The Linux Client and every Percona Server, PXC, MySQL and MariaDB server or cluster member can install mydumper and myloader, for parallel logical backup and restore, beside innodump, binlogsum and gcache-inspector. It comes from the project's latest release, as the package built for the node's OS release and architecture, checked against the SHA-256 digest GitHub publishes for it.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.25",
		Date:    "2026-11-02",
		Title:   "InnoDB and binary log settings at deploy",
		Body:    "Every Percona Server, PXC, MySQL and MariaDB server or cluster can set innodb_buffer_pool_size, the redo log size, sync_binlog and innodb_flush_log_at_trx_commit, written into its my.cnf at deploy (on a cluster, every member's). The redo log size goes in under the name the server knows: innodb_redo_log_capacity from MySQL 8.0.30, innodb_log_file_size before that and on MariaDB. A value the server would not start with is refused, and a buffer pool as large as the node's memory limit is warned about.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.25",
		Date:    "2026-11-02",
		Title:   "The Library says what each entry is for",
		Body:    "Every entry in the Infrastructure Library and the canvas add menu carries a short line under its name — SeaweedFS is an S3 store for backups, Ceph is block volumes for Kubernetes, Patroni is automatic failover with etcd — and the Library's search matches it. Database entries are named product first, then topology: PostgreSQL Replication, Percona Server Replication, Percona Server InnoDB / GR, PXC and PMM 3; the desktop node is now VNC. Saved designs, templates and scripts are unaffected.",
	},
	{
		Version: "0.0.24",
		Date:    "2026-10-31",
		Title:   "A new look: Glass, now the default",
		Body:    "DBCanvas has a new appearance, Glass, and it is now the default in Glass Light (Glass Dark is one click away; every older theme and look still works). Panels are frosted sheets over soft ambient light, set in Geist, with pill controls. In the stack editor the canvas runs edge to edge under a floating toolbar, Infrastructure Library and Properties panel; the Library pops out where it was docked and can no longer be dragged under the toolbar. Every look now ships its own typefaces, so they render the same in a lab with no internet access. Avatars are frosted discs, with 20 more to choose from, and the desktop's icons sit on a grid.",
	},
	{
		Version: "0.0.24",
		Date:    "2026-10-31",
		Title:   "Database Stacks as tables",
		Body:    "The Database Stacks list is a table: owner, status, running and failed nodes, engines, CPU and memory, created and expiry, sortable, with several stacks selectable for deletion at once. A stack itself has a Canvas / Table switch: Table shows one row per node, grouped by cluster with the primary first, with its role, status, address, what it connects to and its live figures, and a Columns menu to choose what is shown.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.24",
		Date:    "2026-10-31",
		Title:   "Live view shows every address",
		Body:    "With Live on, each Docker node shows the IP address Docker gave its container on the stack network — what the other nodes and a packet capture see it as — on its card and in the table. A K3D cluster lists the LoadBalancer addresses its Services took from the cluster's pool, with their ports, under its frame.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.24",
		Date:    "2026-10-31",
		Title:   "Node tiles name the product",
		Body:    "A node's tile shows a short code for the product — PXC, Ps, My, Ma, Pg, Pa, Mo, Vk, PMM and so on — instead of a drawn icon that could not tell PXC, Percona Server, MySQL, MariaDB and PostgreSQL apart. The tile's colour still says the engine family, and the engine colours were checked to stay distinct for colour-blind readers.",
	},
	{
		Version: "0.0.24",
		Date:    "2026-10-31",
		Title:   "The Dashboard names every container and its owner",
		Body:    "The Dashboard's top lists name a K3D cluster's containers by stack and node (and its load balancer) instead of bare container names, and the system-wide dashboard shows whose stack each container belongs to. Profile has an icon of its own.",
	},
	{
		Version: "0.0.24",
		Date:    "2026-10-31",
		Title:   "Pages say what they do before you use them",
		Body:    "Data Generator, Log Summary, Query Runner and Benchmark open with three steps saying what they do until there is something to show, and empty lists say what will appear in them and how. Settings is laid out in sections, with appearance first.",
	},
	{
		Version: "0.0.24",
		Date:    "2026-10-31",
		Title:   "Licences and source, from the app",
		Body:    "A running installation publishes the licence of DBCanvas and of everything it bundles at /licenses/, linked from the sign-in screen and the Dashboard, with where to get the source. The CLI downloads link their licence, dbcanvas version prints it, and Big Hole's image carries its own.",
		Doc:     "README.md",
	},
	{
		Version: "0.0.23",
		Date:    "2026-10-30",
		Title:   "Performance Sim: make a database misbehave and watch the impact",
		Body:    "A new simulator whose stressors make a MySQL-family, PostgreSQL, MongoDB or Valkey server or cluster misbehave on purpose, with a live timeline of the effect on every member and on a steady application workload. Replication lag from large transactions, a no-op ALTER, VACUUM FULL or an index build, a read lock, a stopped, paused or delayed applier, and a Sentinel failover (coordinated or forced, counting the writes a forced one loses); a connection storm, hot rows and deadlocks, a long transaction, a commit storm, CPU-heavy queries, many tables, temporary tables, full scans, redo or WAL pressure and a working set larger than memory; and network latency, loss and bandwidth, and disk caps, applied by DBCanvas to chosen members. It links to servers, clusters (sharded MongoDB and Spock included), proxies and Kubernetes frames, or connects to an All in One instance or a server by address. Compose builds one with --node perfsim. Build it with make perfsim-image.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.23",
		Date:    "2026-10-30",
		Title:   "Valkey: replicas per shard, and Valkey with Sentinel",
		Body:    "A Valkey Cluster can give each shard one or two replicas (replicas=N in compose). A new Valkey Sentinel cluster runs a primary and its replicas with Sentinel on every member, promoting a replica if the primary fails; every member announces its host name, so repeated failovers keep one primary. Valkey also starts on an arm64 host running amd64 images.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.23",
		Date:    "2026-10-30",
		Title:   "Re-issue a database certificate with the lifetime you choose",
		Body:    "Every MySQL-family node now has a Certificate tab, as PostgreSQL and MongoDB nodes do: it shows the server certificate and re-issues it from the Intranet CA, valid for the minutes, hours or days entered, over the installed files and without restarting the server. MySQL serves it after ALTER INSTANCE RELOAD TLS (FLUSH SSL on MariaDB), PostgreSQL after a reload. A short lifetime is how to test expiry.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.23",
		Date:    "2026-10-30",
		Title:   "Settings fixed at deploy are locked once deployed",
		Body:    "A deployed node's or cluster's form no longer lets you change what only a deploy applies — its name, GTID, the package proxy, the certificate and its lifetime, the replication mode, a member's port export — and no longer offers the MySQL file tools, which are chosen in the design. Settings the panel applies to running servers, such as PMM on a PXC cluster or the Orchestrator link, stay editable.",
	},
	{
		Version: "0.0.23",
		Date:    "2026-10-30",
		Title:   "MySQL file tools on database servers and the Linux Client",
		Body:    "Percona Server, PXC, MySQL, MariaDB and the InnoDB/Group Replication clusters can install innodump and binlogsum, and PXC and MariaDB Galera also gcache-inspector, from each project's latest GitHub release with its checksum verified. The Linux Client offers all three.",
		Doc:     "docs/STACKS.md",
	},
	{
		Version: "0.0.23",
		Date:    "2026-10-30",
		Title:   "Terminal tabs move between windows",
		Body:    "Drag a terminal window or a tab onto another window to join it as tabs, onto the dock to dock it, or onto empty space to open it as a window of its own; drag tabs along a strip to reorder them. Sessions keep running through every move.",
	},
	{
		Version: "0.0.23",
		Date:    "2026-10-30",
		Title:   "Labs and five simulators removed",
		Body:    "Labs, Traffic Sim, Hotel Sim, Airline Sim, Car Rental Sim and the Unoptimized MySQL Challenge are gone. Stock Market Sim and the new Performance Sim remain.",
	},
	{
		Version: "0.0.23",
		Date:    "2026-10-30",
		Title:   "Fixes",
		Body:    "A redeploy brings back a node whose container was removed outside DBCanvas, and no longer rebuilds a running Kubernetes cluster. Simulators reach Group Replication clusters that run without MySQL Router. VNC desktops and node web pages open on installations with their own DBCANVAS_INSTANCE. systemd-journald keeps running in amd64 containers on arm64 hosts. A disk-limit helper container is always removed. The CLI's log and compose commands send what the server expects, and the guides were rewritten to be shorter and checked against the app.",
		Doc:     "docs/GETTING_STARTED.md",
	},
	{
		Version: "0.0.23",
		Date:    "2026-10-30",
		Title:   "Upgrading: build the Performance Sim image",
		Body:    "After git pull, run make adopt-images, then make perfsim-image to add Performance Sim, then make compose. No other image definition changed. The images of the removed simulators can be deleted with docker image rm.",
	},
	{
		Version: "0.0.22",
		Date:    "2026-10-28",
		Title:   "The desktop's Menu, and K3D clusters named for every installation",
		Body: "The desktop taskbar's Start button is now Menu. Every installation's K3D clusters now carry its " +
			"DBCANVAS_INSTANCE, the one called dbcanvas included, as <frame>-s<stack>-<tag>; a cluster it created " +
			"before keeps working and is recreated under the tagged name on its next redeploy. The MariaDB and " +
			"MySQL Community forms use the same delete buttons, checkboxes and colours as the other designer " +
			"forms, and every screenshot in the guides is new, in the Light theme, the Desktop shell and the Soft " +
			"look.",
		Doc: "docs/CONFIGURATION.md",
	},
	{
		Version: "0.0.22",
		Date:    "2026-10-28",
		Title:   "Version catalog refresh",
		Body: "New in the catalog: PS MongoDB 7.0.45, 8.0.34 and 8.3.13, MySQL Community 8.4.13 and 9.7.4, PMM " +
			"3.10.0, kube-prometheus-stack 92.14.1 and cert-manager v1.21.3. The Percona Operator for MySQL (PS) " +
			"stays on 1.2.0 until 1.3.0 has a release on GitHub, where its installer is downloaded from.",
	},
	{
		Version: "0.0.22",
		Date:    "2026-10-28",
		Title:   "Design catalogue and design-edit API",
		Body: "GET /api/stacks/design/catalog lists every node and cluster type with its options, relations, lines " +
			"and post-deployment actions, and the design endpoints add, change and remove one node, cluster or " +
			"line at a time, checked against it. Compose takes the same options by name. Administrators get " +
			"endpoints for one account, its stacks and tokens, and handing stacks to another account, and an Open " +
			"registration setting, off by default, approves new sign-ups as they arrive.",
		Doc: "docs/API_REFERENCE.md",
	},
	{
		Version: "0.0.22",
		Date:    "2026-10-28",
		Title:   "Scratchboard boards, kept boards and seven new cards",
		Body: "The Scratchboard holds several boards as tabs, with card colours, collapsing, arrows between cards, " +
			"undo, search across boards, and export to JSON or Markdown. An account setting, off by default, " +
			"keeps boards on the server, sealed. New cards: a pt-query-digest port, an EXPLAIN reader, an InnoDB " +
			"status reader, replication status, config compare, a redactor and a JWT / OIDC decoder.",
	},
	{
		Version: "0.0.22",
		Date:    "2026-10-28",
		Title:   "K3D certificates from the Intranet CA or OpenBao",
		Body: "With cert-manager on, a PXC, Percona Server or MongoDB K3D frame names the CA its certificates come " +
			"from: the Intranet CA or OpenBao PKI. A frame option puts the cluster's host names in its " +
			"certificates and publishes its LoadBalancer Services in the Intranet DNS. The k3s server panel gets " +
			"a Certificates tab that reads every TLS Secret live and checks dates, the chain and the key.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.22",
		Date:    "2026-10-28",
		Title:   "PXC operator replication over SSL",
		Body: "A replica K3D frame running the PXC operator can replicate from its source over SSL, verified " +
			"against the stack's CA or with sslSkipVerify. Both clusters take their certificates from the " +
			"Intranet CA, the source's naming every address the replica may dial, and the Replication tab shows " +
			"the channel's SSL mode and where its certificates came from.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.22",
		Date:    "2026-10-28",
		Title:   "Custom DNS records on the Intranet",
		Body: "The Intranet panel's DNS tab adds, edits and deletes A, CNAME and PTR records beside the ones " +
			"published for every node. A custom record replaces the automatic one of the same name, and a PTR " +
			"outside the stack network gets a reverse zone of its own.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.22",
		Date:    "2026-10-28",
		Title:   "cfssl on the Linux Client",
		Body: "One Linux Client option installs cfssl and cfssljson from their latest release, checked against the " +
			"release's checksums, and the deployed node shows their version.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.21",
		Date:    "2026-10-21",
		Title:   "Percona ClusterSync for MongoDB on the Linux Client",
		Body: "A Linux Client with ClusterSync installed gets a panel that syncs one of the stack's MongoDB replica" +
			" sets or sharded clusters into another. Pairs PCSM does not support are shown with the reason. " +
			"DBCanvas creates pcsm-source and pcsm-target accounts with the documented roles and shows live " +
			"progress: the clone with its rate and time left, lag with a history, events read and applied, and " +
			"the PCSM log, with Pause, Resume, Finalize, Verify counts and Stop. Do it by hand gives the same " +
			"steps as commands. Tested on Oracle Linux 8, 9 and 10, Debian 12 and 13, and Ubuntu 22.04 and 24.04.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.21",
		Date:    "2026-10-21",
		Title:   "ClusterSync through the Percona Operator for MongoDB",
		Body: "A K3D cluster on operator 1.23.0 or newer can sync from a PS MongoDB cluster on the canvas through a" +
			" PerconaServerMongoDBClusterSync, at deploy or from the node's ClusterSync tab, with the same live " +
			"view, pause, resume and finalize, and Stop and remove, which also clears PCSM's state so the next " +
			"sync starts clean. K3D PSMDB clusters now size each mongod's WiredTiger cache from the frame's " +
			"memory instead of the whole Docker host, which starved small clusters under heavy writes.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.21",
		Date:    "2026-10-21",
		Title:   "LDAP and Keycloak on PS Replication and PXC",
		Body: "PS Replication and PXC clusters take the same LDAP and Keycloak options as a standalone Percona " +
			"Server. Every member loads the plugins before the accounts that use them replicate, so no replica or" +
			" Galera member ever receives an account it cannot apply. Keycloak needs 8.4.11-11 or 9.7.2-2, and " +
			"LDAP is refused on 5.7. Members get Directory Login and Keycloak SSO tabs.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.21",
		Date:    "2026-10-21",
		Title:   "XtraBackup backups and point-in-time restore",
		Body: "Standalone Percona Server, PS Replication and PXC can back up with Percona XtraBackup to a SeaweedFS" +
			" bucket, full or incremental, from a new Backup tab. With binary-log shipping on, a restore can go " +
			"to the latest point or any moment since the first backup, as well as to one backup as taken.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.21",
		Date:    "2026-10-21",
		Title:   "MongoDB TLS at deploy",
		Body: "A MongoDB node or cluster with a certificate now turns TLS on at deploy in preferTLS mode, so " +
			"members talk TLS to each other and plaintext tools keep working. Sample code for these nodes " +
			"verifies TLS against the stack's CA, and a PBM backup started from the panel waits until it " +
			"finishes.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.21",
		Date:    "2026-10-21",
		Title:   "ProxySQL across 5.7 to 9.7, and deploys that fail fast",
		Body: "ProxySQL installs on Oracle Linux 8, uses mysql_native_password for backends where releases before " +
			"2.6 need it, and validation refuses ProxySQL and server pairs that cannot work together. A node " +
			"waiting on a failed dependency now fails at once instead of holding the stack for an hour, a server " +
			"restart no longer leaves a stack stuck deploying, and the detached Deployment and Properties panels " +
			"can no longer be dragged out of reach.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.20",
		Date:    "2026-10-15",
		Title:   "PostgreSQL on Oracle Linux 8",
		Body: "PostgreSQL 13–18 now deploys on Oracle Linux 8 — standalone, Patroni, repmgr, Spock and All-in-One " +
			"instances. EL8's AppStream postgresql module is disabled before installing, Patroni gets the EPEL " +
			"packages it needs there, and Spock on PostgreSQL 18.6 names its output plugin in the new " +
			"output_plugin_libraries setting, without which every subscription stayed down. Validation also " +
			"refuses a deploy onto a version the catalogue has no build for.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.20",
		Date:    "2026-10-15",
		Title:   "Restore and point-in-time recovery for PostgreSQL and Patroni",
		Body: "The Backup tab of a standalone PostgreSQL node and of a Patroni cluster restores from pgBackRest: " +
			"the latest backup, a point in time, or one backup set. A Patroni restore recovers the leader, starts" +
			" Patroni there, takes a fresh backup on the new timeline and rebuilds every replica. A target past " +
			"the end of the archive restores to the end of it and says so.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.20",
		Date:    "2026-10-15",
		Title:   "pg_tde on Patroni, WAL encryption and key rotation",
		Body: "Patroni clusters can encrypt with pg_tde, keyed to OpenBao with one key for the whole cluster, and " +
			"fail over with pg_tde_rewind and pg_tde_basebackup. Encrypt WAL too extends encryption to the WAL " +
			"and the pgBackRest archive on standalone and Patroni, and the Encryption tab rotates the principal " +
			"key. The form only offers pg_tde, OIDC and other components where a build exists for that major, " +
			"minor and OS.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.20",
		Date:    "2026-10-15",
		Title:   "pgAudit, set_user and pgbench on PostgreSQL",
		Body: "Standalone PostgreSQL and Patroni can preload pgAudit and set_user with the audit classes you " +
			"choose, load pgbench sample data at deploy, and run pgbench from a new Workload tab showing TPS, " +
			"latency and failures. Compose takes pgaudit, pgauditLog, setUser and pgbench=N.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.20",
		Date:    "2026-10-15",
		Title:   "Patroni, repmgr and Keycloak OIDC on Ubuntu",
		Body: "Patroni on Ubuntu writes etcd's config where the packaged unit reads it and drops the package's " +
			"default cluster first. repmgr standbys get the primary's configuration, repmgrd actually starts, and" +
			" a switchover takes about 14 seconds instead of four and a half minutes. PostgreSQL OIDC sign-in " +
			"through Keycloak now installs on Ubuntu.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.20",
		Date:    "2026-10-15",
		Title:   "Database Stacks fixes",
		Body: "Deploy stays locked while a deployment is still provisioning, including one started from dbcanvas-" +
			"cli. The detached Deployment console and Properties panel open in front of their window, Copy docker" +
			" exec command works on a k3s node, and the dashboard scales CPU, memory and rates against something " +
			"meaningful.",
	},
	{
		Version: "0.0.19",
		Date:    "2026-10-13",
		Title:   "Server state from a core dump",
		Body: "The Core Dump Analyzer's new Server state tab reads what the server was doing out of the core, " +
			"not just where it faulted: the processlist with each session's query, the InnoDB transactions and " +
			"the lock-wait graph of who was blocked by whom, the binlog position, the error-log ring, and — on " +
			"Percona XtraDB Cluster — the node's own view of cluster membership. One gdb pass, cached after the " +
			"first read.",
		Doc: "docs/CORE_DUMP_ANALYZER.md",
	},
	{
		Version: "0.0.19",
		Date:    "2026-10-13",
		Title:   "The gdb behind every Server-state section",
		Body: "Each Server-state section carries a collapsed, copyable gdb block — the exact commands it was read " +
			"with — so you can reproduce any of it by hand against the same core.",
		Doc: "docs/CORE_DUMP_ANALYZER.md",
	},
	{
		Version: "0.0.19",
		Date:    "2026-10-13",
		Title:   "A verdict band, de-noised stacks, and who was waiting on whom",
		Body: "The stack view names the crash class in a verdict band, folds repeating recursion and runs of " +
			"library frames with jump to culprit / next own frame, reads a stack-exhaustion crash for what it is " +
			"rather than a null pointer, and — once the Server state is read — tells a blocked thread which thread " +
			"held the lock it was waiting on.",
		Doc: "docs/CORE_DUMP_ANALYZER.md",
	},
	{
		Version: "0.0.18",
		Date:    "2026-10-11",
		Title:   "Terminals and file managers stay on top",
		Body: "Terminal windows, the terminal dock and both file managers now stay in front of every other window, " +
			"even while you work in another one, until you minimize them. Clicking Database Stacks or a browser " +
			"window still selects it; it just no longer covers the terminal you were reading. Settings → Terminal " +
			"stacking → Stack normally brings back click-to-front for everything.",
		Doc: "docs/API_REFERENCE.md",
	},
	{
		Version: "0.0.18",
		Date:    "2026-10-11",
		Title:   "OIDC sign-in on Percona Server 9.7.2",
		Body: "A Percona Server node can use OpenID Connect sign-in through Keycloak on 9.7.2 and later 9.7 " +
			"releases, as well as 8.4.11 and later. The designer keeps a 9.7 node on 9.7 when you switch OIDC on, " +
			"and compose names the version to use if the one you asked for is too old.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.18",
		Date:    "2026-10-11",
		Title:   "Percona XtraDB Cluster 9.7",
		Body: "PXC 9.7 deploys like 8.4: a Galera cluster with XtraBackup 9.7 for state transfer, on every " +
			"supported operating system. Percona Server, XtraBackup and PXC 9.7 are installed from Percona's " +
			"ps-97-lts, pxb-97-lts and pxc-97-lts repositories through percona-release.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.18",
		Date:    "2026-10-11",
		Title:   "Create accounts from dbcanvas-cli",
		Body: "dbcanvas user list shows the accounts, and dbcanvas user create adds one with a temporary password " +
			"or an invitation link, after asking for your administrator password. The new user's first dbcanvas " +
			"login asks them to replace the temporary password, then creates their token. Passwords can be piped " +
			"in when there is no terminal, so a script or an agent can set an account up and work as it.",
		Doc: "docs/CLI.md",
	},
	{
		Version: "0.0.18",
		Date:    "2026-10-11",
		Title:   "cmctl on a Linux Client",
		Body: "A Linux Client with Kubernetes tools can install cmctl, the cert-manager command line, beside " +
			"kubectl and Helm. It is downloaded from cert-manager's latest release and checked against the " +
			"published checksums.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.18",
		Date:    "2026-10-11",
		Title:   "Upgrading: nothing to rebuild, restart after make versions",
		Body: "No image definition changed in this release: after git pull, make adopt-images and make compose are " +
			"all it takes (images/versions.sh changed, but it is the version probe, not an image). The catalog in " +
			"the repo already lists PXC 9.7. If you run make versions yourself, restart DBCanvas afterwards with " +
			"make restart — until then the running app cannot read the new catalog and every version picker is " +
			"empty.",
		Doc: "docs/CONFIGURATION.md",
	},
	{
		Version: "0.0.17",
		Date:    "2026-10-09",
		Title:   "Activity: what is running inside a database or proxy node",
		Body: "Right-click a running database or proxy node → Activity… shows who blocks whom as a tree under each " +
			"root blocker (row locks, the queue behind an ALTER waiting for a metadata lock, exhausted pools), " +
			"open transactions with what an idle one last ran, DDL with its progress and the sessions queued " +
			"behind it, a deadlock history with when each happened and who was rolled back, statement digests and " +
			"pools. Kill a statement or a connection, or EXPLAIN a running one. Per-session CPU, I/O, memory and " +
			"network are there on request, and Deep mode switches on extra performance_schema instrumentation for " +
			"up to an hour, then back off by itself. MySQL, MariaDB, PostgreSQL, MongoDB, ProxySQL and PgBouncer.",
		Doc: "docs/API_REFERENCE.md",
	},
	{
		Version: "0.0.17",
		Date:    "2026-10-09",
		Title:   "Stack health: history, alerts and failover detection",
		Body: "The server samples every deployed stack every 30 seconds and keeps a day of CPU, memory, lag, QPS, " +
			"connections, IOPS and disk per node, a timeline of role changes, unplanned failovers, switchovers, " +
			"rebuilds and restarts, and alerts — a database down, replication broken, a replica behind, a " +
			"filesystem filling, connections running out, a transaction open too long, a lock wait too long, a " +
			"deadlock — each with what usually fixes it. Open it from the canvas's Health button.",
		Doc: "docs/API_REFERENCE.md",
	},
	{
		Version: "0.0.17",
		Date:    "2026-10-09",
		Title:   "Promote and demote from the canvas",
		Body: "Right-click a cluster member → Replication role to promote a replica or hand the primary to one you " +
			"pick: Patroni, repmgr, MongoDB, Group Replication / InnoDB Cluster, and MySQL and MariaDB " +
			"replication with or without GTID, waiting until every replica has applied exactly what the old " +
			"primary wrote. The Live view now shows each node's role, problems and load on its card, one line per " +
			"replication link coloured by its real state, and arrows only where replication is not as designed.",
		Doc: "docs/API_REFERENCE.md",
	},
	{
		Version: "0.0.17",
		Date:    "2026-10-09",
		Title:   "Add a member to a running cluster without rebuilding the others",
		Body: "Deploy now decides per member: a new node joins the running cluster the way that cluster takes a " +
			"member — CLONE or a consistent dump for MySQL and MariaDB replication, state transfer for Galera, " +
			"addInstance for InnoDB Cluster, a base backup for Patroni and repmgr, initial sync for MongoDB — and " +
			"the members already there keep running untouched. A node stopped from the canvas is no longer " +
			"rebuilt by the next deploy, and Deploy on a deployed stack shows what it will do first.",
		Doc: "docs/API_REFERENCE.md",
	},
	{
		Version: "0.0.17",
		Date:    "2026-10-09",
		Title:   "Rebuild a replica, rolling restarts, configuration drift",
		Body: "Rebuild a replica from its primary (CLONE, a consistent dump, Group Replication clone, patronictl " +
			"reinit, repmgr standby clone, MongoDB initial sync, Galera SST); restart a cluster replicas first, " +
			"then a switchover and the old primary; and compare configuration across a cluster's members, with " +
			"identity settings set apart.",
		Doc: "docs/API_REFERENCE.md",
	},
	{
		Version: "0.0.17",
		Date:    "2026-10-09",
		Title:   "Database users, failure drills, backup age, undo",
		Body: "Database users… lists a cluster's accounts with the members that have each and whether the passwords " +
			"match, and creates, rotates and drops them on the primary. Failure drill… kills the primary or stops " +
			"replication for real and ticks off a checklist from what the watcher saw. A cluster's header shows " +
			"the age of its newest backup. Design changes undo and redo with Ctrl/⌘+Z, and Shift-click selects " +
			"several cards to start, stop or restart.",
		Doc: "docs/API_REFERENCE.md",
	},
	{
		Version: "0.0.16",
		Date:    "2026-10-08",
		Title:   "Manage Users: create accounts, change roles, reset passwords",
		Body: "An administrator can create an account, approved straight away, and either send its owner a " +
			"7-day link to choose a password or give them a temporary one they must change at first sign-in. " +
			"Any other account can be made an administrator or a regular user again, have its username and " +
			"profile edited, or have its password reset: set outright (temporary by default) or through a " +
			"one-time link valid for 24 hours. A reset signs the account out everywhere.",
		Doc: "docs/API_REFERENCE.md",
	},
	{
		Version: "0.0.16",
		Date:    "2026-10-08",
		Title:   "Sessions and sign-in history in Manage Users",
		Body: "Every account shows when it was last active and how many sessions it has. Its Sessions dialog " +
			"lists each browser, address and time, and signs out one session or all of them without changing " +
			"the password; on your own account, the one you are using is kept. Sign out everyone, and Clear " +
			"sign-in history for one account or all, are at the top of the page. The list can be searched, " +
			"filtered by status and role, and sorted.",
		Doc: "docs/API_REFERENCE.md",
	},
	{
		Version: "0.0.15",
		Date:    "2026-10-07",
		Title:   "Several installations on one Docker host",
		Body: "Each installation now has a name, DBCANVAS_INSTANCE, which `make env` sets to dbcanvas-<your " +
			"login>. It names the app image, the volumes and every container, network and K3D cluster the " +
			"installation deploys, so two people on one host no longer overwrite each other's image or collide " +
			"on stack 1. An existing installation keeps the name dbcanvas and everything it already runs. Node " +
			"images are tagged by release; after upgrading, `make adopt-images` tags the ones you already built " +
			"instead of rebuilding them.",
		Doc: "docs/CONFIGURATION.md",
	},
	{
		Version: "0.0.15",
		Date:    "2026-10-07",
		Title:   "Live view on the canvas",
		Body: "Live, in the Database Stacks toolbar, opens a panel beside every running node: CPU, memory, disk, " +
			"swap, IOPS, network and disk throughput, and the replication role the database reports right now " +
			"(primary or replica, read-write or read-only) for MySQL, PostgreSQL, MongoDB and Valkey, flagged " +
			"when it contradicts the design. It refreshes every 2, 5 or 10 seconds, and panels can be dragged " +
			"or closed.",
	},
	{
		Version: "0.0.15",
		Date:    "2026-10-07",
		Title:   "Ceph block storage for K3D clusters: volumes that grow",
		Body: "A Ceph node (monitor, manager and one OSD in a container) can hold a K3D cluster's volumes. The " +
			"cluster gets Ceph CSI with ceph-rbd as its storage class, so the operator's database volumes are " +
			"RBD images that can grow, from the cluster's Storage panel. The Ceph node's panel shows health, " +
			"capacity and every image with the PVC it backs.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.15",
		Date:    "2026-10-07",
		Title:   "Shared sessions: drawing on the screen, and recordings",
		Body: "Anyone in a shared session can draw lines or put down text on what everyone is looking at, and " +
			"erase their own; the host can erase anything and turn drawing off for a guest or for everyone. The " +
			"host can also record the session, screen, drawings and chat, and the recordings are listed in the " +
			"Share dialog with the chat transcript until they are purged (30 days by default).",
		Doc: "docs/SHARED_SESSIONS.md",
	},
	{
		Version: "0.0.15",
		Date:    "2026-10-07",
		Title:   "Vector search at design time: MongoDB and pgvector",
		Body: "PS MongoDB replica sets and sharded clusters can be deployed with vector search (Percona Search " +
			"for MongoDB, mongot, on PSMDB 8.3), as can the PSMDB operator from 1.23.0. PostgreSQL standalone " +
			"nodes, Patroni, repmgr and Spock get a pgvector option, and the Percona, CloudNativePG and Crunchy " +
			"operators create the extension at bootstrap.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.15",
		Date:    "2026-10-07",
		Title:   "Also: Relationships, a toolbar that fits, and desktop polish",
		Body: "The Database Stacks toolbar's Relationships button draws the settings made in node properties " +
			"(PMM, Orchestrator, Repository, OpenBao, SeaweedFS, Keycloak, LDAP, Watchtower) as labelled lines, " +
			"and PgBouncer lines are captioned. Zoomed in or in a small window, the toolbar's secondary buttons " +
			"drop their labels so Deploy stays in view. Dragging a window shows a grabbing cursor.",
	},
	{
		Version: "0.0.14",
		Date:    "2026-10-05",
		Title:   "PostgreSQL Query Analytics for PMM: pg_stat_statements or pg_stat_monitor",
		Body: "PMM's Query Analytics needs a statement-statistics extension, and PostgreSQL turns neither on. A " +
			"standalone PostgreSQL node or a Patroni cluster monitored by PMM now picks pg_stat_statements or " +
			"Percona's pg_stat_monitor, and repmgr and Spock clusters can enable pg_stat_statements. The " +
			"extension is preloaded, configured as the PMM documentation sets it up, created in the postgres " +
			"database and passed to pmm-admin as --query-source.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.14",
		Date:    "2026-10-05",
		Title:   "Linux Client: Percona database clients at design time",
		Body: "A Linux Client can be deployed with the Percona Server MySQL client, MySQL Shell, mongosh, " +
			"Percona psql and Percona ClusterSync for MongoDB already installed. The pickers offer only what " +
			"Percona publishes for the node's OS release, and the versions shown are read back off the binaries.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.14",
		Date:    "2026-10-05",
		Title:   "Linux Client: every Kubernetes cluster in one kubeconfig",
		Body: "A running Linux Client copies the admin kubeconfig of every Kubernetes cluster in the stack into " +
			"/root/.kube/config, one context per cluster named after its frame, and switches the current context " +
			"from its panel. Contexts you added yourself are kept when you copy again.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.14",
		Date:    "2026-10-05",
		Title:   "Also: desktop fixes",
		Body: "A terminal opened from a node no longer lands behind the Database Stacks window. The docked " +
			"terminal comes in front when it opens, and the taskbar's Terminals button raises it when a window " +
			"covers it. The minimized Deployment button sits in its window's corner instead of under the taskbar.",
	},
	{
		Version: "0.0.13",
		Date:    "2026-10-01",
		Title:   "DBCanvas is a web desktop",
		Body: "Every page now opens in a window on a desktop: move it, resize it from any edge, snap it to half " +
			"or a quarter of the screen, minimize it to the taskbar, or tile and cascade the lot. The sidebar " +
			"became a Start menu, grouped and searchable, and the desktop has an icon for every page and every " +
			"stack — double-click a stack for a folder of its nodes, with a right-click for a node's console " +
			"and web UIs. Terminals, node web UIs and the file managers are windows too. Appearance → Layout → " +
			"Classic brings back the sidebar and tabs.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.13",
		Date:    "2026-10-01",
		Title:   "Shared sessions: the whole app, and Mirror everything",
		Body: "A session covers the whole workspace and starts from Share on any page. With Mirror everything " +
			"on, everyone sees exactly the driver's screen — menus, dragged windows, dialogs, a VNC desktop " +
			"moving live — and everyone who is not driving always follows. A colleague with an account can " +
			"join as themselves, signed in; anyone else joins as a guest.",
		Doc: "docs/SHARED_SESSIONS.md",
	},
	{
		Version: "0.0.13",
		Date:    "2026-10-01",
		Title:   "Kanban boards",
		Body: "Boards of columns and cards, private or shared. Drag a card to exactly where it belongs with the " +
			"mouse, a touch screen or the keyboard, and drag columns to reorder them. Cards carry a description, " +
			"labels, an assignee, a due date and a colour; columns a colour and a work-in-progress limit.",
		Doc: "docs/KANBAN.md",
	},
	{
		Version: "0.0.13",
		Date:    "2026-10-01",
		Title:   "Profiles: a name, an email and an avatar, and a Profile page",
		Body: "Accounts have a first and last name, an email address (one per account) and an avatar, asked for " +
			"at setup and registration and shown across the app. Name, email, avatar, password and API tokens " +
			"are all on the new Profile page.",
	},
	{
		Version: "0.0.13",
		Date:    "2026-10-01",
		Title:   "Credentials encrypted at rest",
		Body: "Passwords, node and stack secrets, names, emails, chat and Kanban text are encrypted in the " +
			"database, with the key on a volume of its own (app-keys); login sessions are stored hashed. " +
			"Existing data is encrypted on first start. Back up the key with the database, and rotate it with " +
			"make rotate-key.",
		Doc: "docs/CONFIGURATION.md",
	},
	{
		Version: "0.0.13",
		Date:    "2026-10-01",
		Title:   "Also: MariaDB 12.3, node web UIs from the canvas, and fixes",
		Body: "MariaDB 12.3 joins the version picker. Right-click a node with a web UI on the canvas for Open in " +
			"new tab and Open in VNC Browser. Fixed: a watching guest's Leave did nothing while the mirror was " +
			"showing, and dialogs no longer open behind windows.",
	},
	{
		Version: "0.0.12",
		Date:    "2026-09-30",
		Title:   "Shared sessions — work on a stack together, live",
		Body: "Click Share on a stack and send the link. Whoever opens it gives a name and an email and " +
			"waits in a lobby until you admit them; then they follow you across every tab — the page, the " +
			"stack, the canvas, your pointer — and chat with you in the session panel. Give a guest control " +
			"and they can do anything you can in your workspace while everyone else watches; take it back " +
			"with one click. Terminals opened in a session are shared, with only the driver typing. Watching " +
			"is enforced on the server, and a guest never reaches your account, your API tokens or " +
			"administration. A link lasts at most two hours; the transcript is kept for 90 days. Off until " +
			"an administrator turns it on in Settings; set PUBLIC_URL so links carry an address colleagues " +
			"can reach.",
		Doc: "docs/SHARED_SESSIONS.md",
	},
	{
		Version: "0.0.12",
		Date:    "2026-09-30",
		Title:   "Node web UIs in a browser window, through DBCanvas's own port",
		Body: "Right-click any link to a node's web UI — a VNC desktop, PMM, webmail, a simulator dashboard — " +
			"and choose Open in browser window. The page opens inside DBCanvas, served through its own port, " +
			"so a guest or anyone on a single SSH tunnel needs no port forward per UI. In a shared session " +
			"the window opens on everyone's screen and follows the driver; a watcher sees a VNC desktop live " +
			"but cannot type or click in it.",
		Doc: "docs/SHARED_SESSIONS.md",
	},
	{
		Version: "0.0.12",
		Date:    "2026-09-30",
		Title:   "A Refresh button on every tab",
		Body: "Every page that reads from the server has Refresh beside its title. Tabs stay open, so a page " +
			"used to load its lists once — a stack deployed from another tab or a capture finished on the " +
			"server did not show until you reloaded. Refresh re-reads only what came from the server; " +
			"filters, selections and an unsaved canvas stay as they are.",
	},
	{
		Version: "0.0.12",
		Date:    "2026-09-30",
		Title:   "Fixes: dropped terminals, repmgr on Oracle Linux 9 and 10, and dbcanvas-cli jobs",
		Body: "The first benchmark, Query Runner run or Database Explorer connection against a stack no longer " +
			"cuts every open terminal, and neither does tearing the stack down. repmgr installs again on " +
			"Oracle Linux 9 and 10 after a change in PGDG's repository package. dbcanvas benchmark run and " +
			"dbcanvas query run work again.",
	},
	{
		Version: "0.0.11",
		Date:    "2026-09-29",
		Title:   "OpenEverest on Kubernetes",
		Body: "Pick OpenEverest as a K3D frame's operator and DBCanvas installs the database platform " +
			"from its Helm chart, then waits for the Percona operators you tick — MySQL (PXC), " +
			"MongoDB and PostgreSQL — to be installed into Everest's database namespace by OLM. Their " +
			"versions come with the chart release, and the node's panel shows what landed. The frame " +
			"creates no database: that is what Everest's UI is for, and the panel opens it on a " +
			"localhost port, the way a PMM node's is; sign in as admin with EVEREST_PASSWORD. " +
			"Backups and PMM are configured inside Everest. Chart 1.15.0 is left out: its server " +
			"serves a blank page instead of the UI. Renaming a K3D frame no longer leaves its old " +
			"cluster running, holding host ports, after the stack is gone.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.11",
		Date:    "2026-09-29",
		Title:   "Repository node — a local mirror of the Percona repositories and the operator images",
		Body: "A Repository node mirrors only the slice of repo.percona.com a design needs — the OS " +
			"releases, architectures, repositories, versions and packages you list, with the packages " +
			"they depend on — plus Percona operator releases, Helm charts and container images in a " +
			"registry of its own. Point a node or a K3D frame at it and it installs from there " +
			"instead of the internet: RPMs keep Percona's signatures, apt repositories are signed " +
			"with the node's own key, and a k3s cluster pulls its images through it, falling back " +
			"upstream for anything it does not hold. Add packages to a running Repository without " +
			"redeploying it.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.11",
		Date:    "2026-09-24",
		Title:   "EOL releases: CentOS 7 for the Linux Client, and a PMM2 node",
		Body: "A new EOL switch in .env, off by default, offers releases past their end of life the way " +
			"EXPERIMENTAL offers unfinished ones. It only decides what the pickers show, and never " +
			"breaks a stack already built with it on. With it on, the Linux Client runs CentOS 7 — " +
			"repositories pointed at vault.centos.org, percona-release installed — and Sample Client " +
			"Code runs there in Python, Node.js, Go and Java with the mysql, psql and mongosh " +
			"clients; C# and the Valkey client cannot run on CentOS 7 and are greyed out with the " +
			"reason. PMM2 gets a node of its own under Monitoring, releases 2.25.0 to 2.44.1.",
		Doc: "docs/CONFIGURATION.md",
	},
	{
		Version: "0.0.10",
		Date:    "2026-09-23",
		Title:   "PgBouncer — connection pooling for the PostgreSQL family",
		Body: "A PgBouncer node pools for one backend drawn on the canvas: a standalone PostgreSQL " +
			"node, or a Patroni, repmgr or Spock cluster. It sits beside HAProxy rather than " +
			"replacing it — HAProxy balances TCP and leaves a hundred clients as a hundred backend " +
			"processes; PgBouncer terminates the protocol so they share a few dozen server " +
			"connections. A pooler has no health checks, so the node follows the primary itself: a " +
			"timer asks the cluster who takes writes and reloads the pool, and a failover never " +
			"drops a client. Pick the pool mode, the read/write routing and, once the node has a " +
			"certificate, certificate authentication — at the pool and, with a new ordered pg_hba " +
			"method list, at the PostgreSQL servers behind it. The Car Rental Sim and the Stock " +
			"Market Sim can both drive a database through it, and each is warned about " +
			"the one thing transaction pooling breaks: prepared statements cached per connection. " +
			"`dbcanvas stack compose` builds it as `pgbouncer`.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.10",
		Date:    "2026-09-22",
		Title:   "Data-at-rest encryption for PXC clusters and Percona Server replication",
		Body: "The standalone Percona Server node could keep its keyring in OpenBao and a cluster " +
			"could not, which is backwards — a three-node cluster is where a real keyring deployment " +
			"is interesting. Tick Encrypt with OpenBao on a PXC or Percona Server replication frame " +
			"and every member is wired to it: component_keyring_vault on 8.4, the keyring_vault " +
			"plugin on 8.0, and a KV mount of its own for each server, because Percona is explicit " +
			"that a secret_mount_point must serve exactly one instance. A PXC cluster encrypts its " +
			"cluster traffic too — with a keyring configured, PXC's SST script refuses an unencrypted " +
			"channel, so a keyed cluster without it bootstraps one member and never adds a second — " +
			"using one certificate from the Intranet CA, identical on every member as PXC requires. " +
			"The keyring is staged before " +
			"each member's first start rather than added afterwards — the difference between " +
			"configuring a cluster and restarting members out of it one at a time — and the deploy " +
			"proves it: every member is checked for a loaded keyring, and the writable one creates " +
			"and drops a real encrypted table, which is what stores a master key in OpenBao. Two " +
			"bugs fell out of doing it that way: the old path appended early-plugin-load to " +
			"/etc/my.cnf, a file nothing reads on Ubuntu, and OpenBao published its own DNS record " +
			"only at the end of its provisioning, so a database waiting for it deadlocked against it.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.10",
		Date:    "2026-09-23",
		Title:   "Sample Client Code in C#",
		Body: "C# joins Python, Node.js, Go, Java and the shell: MySqlConnector for the MySQL family, " +
			"Npgsql for PostgreSQL, the MongoDB C# Driver and StackExchange.Redis for Valkey, with " +
			"every scenario and every TLS posture the other languages have, mutual TLS included. " +
			"The .NET SDK comes from each Linux release's own archive where it has one — .NET 10 " +
			"on Oracle Linux 8, 9 and 10 and Ubuntu 24.04, .NET 8 on Ubuntu 22.04 — and on Debian, " +
			"which packages none, from Microsoft's SDK archive with its checksum pinned and no " +
			"repository added. The generated project targets .NET 8 and rolls forward, so the same " +
			"project runs on either. Run on all seven releases before it shipped: every client, " +
			"every scenario.",
		Doc: "docs/SAMPLE_CODE.md",
	},
	{
		Version: "0.0.10",
		Date:    "2026-09-23",
		Title:   "The Core Dump Analyzer shows every thread, opens values, and names the line that faulted",
		Body: "All threads is `thread apply all bt` with the two things that command cannot do: " +
			"identical stacks fold together — twenty idle workers in the same wait become one row " +
			"saying 20× — and each carries its real depth. `full` lists every frame's arguments " +
			"and locals under it. Values open now: a struct into its fields, a pointer into what " +
			"it points at, each with the expression to paste into the console. The source pane " +
			"works on real builds, whose recorded paths run through directories that only existed " +
			"on the build machine. And the verdict reads the address the process touched from the " +
			"core itself — null, a null plus a field offset, or never a pointer — matches it to the " +
			"faulting frame's variables and shows that line of source with their values.",
		Doc: "docs/CORE_DUMP_ANALYZER.md",
	},
	{
		Version: "0.0.10",
		Date:    "2026-09-23",
		Title:   "Check for updates, when you ask and not otherwise",
		Body: "The dashboard has a Check for updates button, and it is the only thing in DBCanvas " +
			"that contacts GitHub — nothing checks at startup or on a timer, so an installation " +
			"nobody clicks it on never makes a request off the machine. When there is a newer " +
			"version it opens the release notes for every version between this one and the " +
			"latest, so skipping a release does not hide what was in it. `dbcanvas updates` is the " +
			"same check from the command line.",
		Doc: "docs/API_REFERENCE.md",
	},
	{
		Version: "0.0.10",
		Date:    "2026-09-23",
		Title:   "Exported templates no longer carry the MongoDB Cluster Admin passwords",
		Body: "Exporting a template scrubs every secret from the design, and two were missing from " +
			"the list: the admin and read-only passwords of an MClusterAdmin node, so a template " +
			"exported from a stack with one carried a live MongoDB password with it. Both are " +
			"scrubbed now. A template exported before this release may still hold them — if you " +
			"shared one, change those passwords on the stack it came from.",
	},
	{
		Version: "0.0.9",
		Date:    "2026-09-21",
		Title:   "Upgrading to 0.0.9 — rebuild the Stock Market Sim and the Oracle Linux 10 image",
		Body: "Two of this release's fixes live inside images rather than in DBCanvas itself, so " +
			"`git pull` alone does not deliver them. Run `make stocksim-image` for the Stock Market " +
			"Sim: following a cluster's primary and the new App health panel are compiled into that " +
			"app, and a node deployed from the old image keeps the old behaviour. Run `make images` " +
			"— or rebuild the Oracle Linux 10 base alone — for the EL10 fix: the distro's " +
			"perl-DBD-MySQL was dragging the distro's MySQL libraries into the image, which is what " +
			"stopped Percona Server and PXC installing there, and the repair is a line in the " +
			"Dockerfile. Everything else takes effect on restart. Nodes already deployed are not " +
			"changed by any of this: redeploy the ones you want the new behaviour on.",
		Doc: "docs/GETTING_STARTED.md",
	},
	{
		Version: "0.0.9",
		Date:    "2026-09-21",
		Title:   "Data-at-rest encryption for the PXC and MongoDB operators",
		Body: "The PostgreSQL operator could encrypt at rest and the other two could not, which was " +
			"an odd place for the line to fall. Both now offer it from the same OpenBao node on the " +
			"canvas, with their own KV v2 mount and a token scoped to it — never OpenBao's root " +
			"token, which is what both operators' own examples use. PXC gets a Secret holding " +
			"keyring_vault.conf; MongoDB gets the two halves the operator keys off separately, and " +
			"a sharded cluster's replica set and config servers get separate keys, because they are " +
			"separate WiredTiger deployments and one shared key path has whichever starts second " +
			"overwrite the first's. The keyring file's format follows the SERVER version, not the " +
			"operator: PXC 8.4 reads it as the component's JSON and 8.0 as the plugin's key=value, " +
			"and the wrong one crash-loops every pod before the cluster forms.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.9",
		Date:    "2026-09-21",
		Title:   "A repmgr cluster you can actually switch over, and a tab that tells you how",
		Body: "`repmgr standby switchover` is the one repmgr operation that is not a database " +
			"operation — it stops PostgreSQL on the other machine — so it shells out to SSH, and a " +
			"cluster without it stopped at \"unable to connect via SSH to host …, user\". Every " +
			"repmgr cluster now gets its own keypair at deploy, with the public half in every " +
			"member's authorized_keys including its own, so switchover works in whichever direction " +
			"you choose; repmgr.conf gets the matching ssh_options and the service commands that " +
			"make it stop PostgreSQL with systemctl rather than the pg_ctl systemd would undo. " +
			"Underneath was a second fault: the base images trim the systemd unit whose only job is " +
			"removing /run/nologin, so PAM refused every non-root login for the life of the " +
			"container. Each member also gets a repmgr tab — cluster show, node check, the " +
			"switchover dry run before the real one, promote/follow/rejoin and repmgrd control — " +
			"with the config path, the binary and the peer list already filled in.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.9",
		Date:    "2026-09-21",
		Title:   "A repmgr cluster picks its backup engine",
		Body: "repmgr could only back up with barman-cloud, which was an odd place for the choice to " +
			"be made: every other PostgreSQL kind here uses pgBackRest, so the one cluster type " +
			"whose subject is controlled failover was also the one whose backup tool differed from " +
			"everything you would compare it against. The frame now offers either, and the trade is " +
			"one line — pgBackRest is what the standalone and Patroni clusters use, but its S3 " +
			"client only speaks HTTPS, so the SeaweedFS node needs S3 TLS on; barman-cloud works " +
			"against a plain-HTTP store. Both engines at once is refused, because PostgreSQL has a " +
			"single archive_command and one would silently win. Either survives a switchover: the " +
			"standbys inherit the archive command when they clone, so an incremental taken from the " +
			"new primary references the full backup the old one took.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.9",
		Date:    "2026-09-21",
		Title:   "Percona Server installs on Oracle Linux 10",
		Body: "It did not, and for two unrelated reasons with one symptom. The base image was " +
			"carrying the distro's MySQL: percona-toolkit needs perl(DBD::mysql), the EL10 Percona " +
			"Toolkit repo does not build it, so dnf took the distro's build — which links " +
			"libmysqlclient and drags mysql8.4-libs in behind it, deadlocking every Percona Server " +
			"and PXC 8.4 or 9.7 install. Separately, Percona's own 8.0 el10 build still carries " +
			"unversioned Obsoletes on mariadb-server and friends, which on EL10 resolve to the " +
			"renamed mariadb11.8 packages and collide over /var/lib/mysql. The first is fixed in " +
			"the image and needs `make images`; the second at install time, for EL10 only. PXC does " +
			"not need the second — there is no PXC 8.0 el10 build to hit it.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.9",
		Date:    "2026-09-21",
		Title:   "The Stock Market Sim follows a cluster's primary, and says when it is stuck",
		Body: "Pointed straight at a repmgr or Patroni cluster, the sim was given the member that " +
			"happened to be primary at deploy. After a switchover it reconnected to that same host " +
			"— now a read-only standby — and every write failed while every read kept working, so " +
			"the dashboard drew a live-looking market that had not written a row in an hour. Its " +
			"DSN now names every member and asks for the one accepting writes, and the store drops " +
			"its pooled connections if it ever finds itself on a standby. The dashboard gained an " +
			"App health panel for the same reason the failure went unnoticed: writes/s and reads/s, " +
			"an error count with when it last happened and a button to clear it, and a stalled " +
			"flag that turns red within ten seconds whatever the cause. The simulation's writes are " +
			"counted apart from backfill's bulk history, which otherwise buries them.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.8",
		Date:    "2026-09-17",
		Title:   "Every member of an operator's replica set, not just the one in front",
		Body: "A MongoDB cluster an operator deployed without a router was invisible to all four " +
			"database tools, however it was exposed. Its members are published one Service per pod " +
			"— k3d-03-rs0-0, -1, -2 — and the name-matching that recognises an operator's Services " +
			"had no pattern for that, so a replica set with three LoadBalancer addresses on the " +
			"stack's own subnet contributed nothing, while a sharded cluster beside it was visible " +
			"through its mongos. A Service is now recognised by the pod it selects rather than by " +
			"the shape of its name, which holds for any operator and any replica set name. Every " +
			"member is offered, not only the one that can take writes: a secondary answers reads on " +
			"its own address exactly as the primary does, and a write sent to the wrong one is " +
			"refused by the server in as many words. Which member is primary is not recorded, " +
			"because it changes on failover and a cached answer would be a confident wrong one.",
		Doc: "docs/DATABASE_EXPLORER.md",
	},
	{
		Version: "0.0.8",
		Date:    "2026-09-17",
		Title:   "The Data Generator and the Benchmark reach operator MongoDB",
		Body: "Both tools could see an operator's MongoDB and neither could use it. The Data " +
			"Generator required the exec route and so offered PostgreSQL only — a limit that came " +
			"from how its SQL engines run a client inside the pod, and never applied to its MongoDB " +
			"backend, which dials with the driver over the stack network like every other load tool " +
			"here. The Benchmark built its MongoDB connection from a container id, which a Service " +
			"does not have, so every run died in preparation with \"could not resolve node address\". " +
			"Both now take the address off the endpoint. The Query Runner, which is SQL-only and " +
			"says so, no longer lists MongoDB endpoints it would refuse at Run.",
		Doc: "docs/DATA_GENERATOR.md",
	},
	{
		Version: "0.0.8",
		Date:    "2026-09-17",
		Title:   "Sample Client Code runs on every supported Linux release",
		Body: "Twenty-three samples across seven base images is a hundred and sixty-one programs, " +
			"and a third of them did not compile or connect. Almost all of it came from one thing: " +
			"the environment plan knew the distribution but not the release, so Oracle Linux 8 and " +
			"10 were handed the same package list, and every check asked whether a binary existed " +
			"rather than whether it was new enough. EL8's module streams hid Percona's own clients " +
			"behind modular filtering and pinned Python at 3.6 and Node at 10; Ubuntu 22.04's " +
			"default JDK is 11 while the generated pom compiles at 17; the drivers' own go.mod files " +
			"require Go 1.24, which is newer than Debian 12 or Ubuntu 22.04 ship. The plan now reads " +
			"the release, and every check asks the question the build will ask — whether javac can " +
			"target 17, whether node can parse the syntax the drivers use. Where a distribution " +
			"cannot answer at all, the runtime comes from the project that publishes it, pinned to a " +
			"version and a SHA-256 per architecture, with no third-party repository added to the node.",
		Doc: "docs/SAMPLE_CODE.md",
	},
	{
		Version: "0.0.7",
		Date:    "2026-09-15",
		Title:   "Database Explorer — a database client for the stack you already deployed",
		Body: "A browser-based client for the databases on your canvas, and the point of it is that " +
			"you never tell it anything: DBCanvas provisioned them, so it already holds the address, " +
			"the port, the account and the password, and it reaches them over the stack's own network " +
			"with no port published to your host. MySQL, PostgreSQL, MongoDB, Valkey and ClickHouse, " +
			"with an adapter each rather than one shape forced on all five — MongoDB has a find and an " +
			"aggregation editor and keeps its documents nested, Valkey has a key browser that pages " +
			"with SCAN and a viewer per data type, and the SQL engines get an editor, an Explain and a " +
			"result grid that shows NULL as something other than an empty string, keeps a wide integer's " +
			"digits, and does not fall over on fifty thousand rows. Any result with a number in it can " +
			"become a chart, and the chart says so when the numbers on it are the browser's rather than " +
			"the query's.",
		Doc: "docs/DATABASE_EXPLORER.md",
	},
	{
		Version: "0.0.7",
		Date:    "2026-09-15",
		Title:   "PMM Server's own PostgreSQL and Query Analytics, read-only",
		Body: "A PMM Server carries two databases that are worth reading and normally invisible: " +
			"pmm-managed's inventory, and the ClickHouse behind Query Analytics. Both listen on " +
			"127.0.0.1 inside the container, so DBCanvas reaches them by running their own clients in " +
			"there and asking for machine-readable output rather than the tables they print by default. " +
			"They are read-only, and read-only at the database rather than by a keyword filter: " +
			"PostgreSQL runs inside a READ ONLY transaction and refuses a write with SQLSTATE 25006, " +
			"ClickHouse runs with readonly=2 and refuses one with error 164 — and refuses to lift that " +
			"setting on itself. An administrator can unlock writes for the installation when a scenario " +
			"needs them, and even then a query tab has to be armed for it, so a tab left open from " +
			"before cannot write into PMM by pressing Run.",
		Doc: "docs/DATABASE_EXPLORER.md",
	},
	{
		Version: "0.0.7",
		Date:    "2026-09-15",
		Title:   "The four database tools can target Kubernetes operator clusters",
		Body: "The databases a Percona, CloudNativePG or Crunchy operator deployed inside a K3D frame " +
			"are now targets for the Database Explorer, the Data Generator, the Query Runner and the " +
			"Benchmark. Nothing is read off the canvas: the Services, the pods and the credentials come " +
			"from the cluster and the operator's own Secrets. A LoadBalancer Service is dialled directly " +
			"— MetalLB's address is on the stack's own subnet — and a ClusterIP one, which is the " +
			"operator default and has no address outside the cluster at all, is read by running the " +
			"database's client inside its pod. The two load tools need a real socket, so for them there " +
			"is Expose for tools: a Service added beside the operator's own, never over it, and removed " +
			"again as easily. This is new and wants more use before it is trusted — see the guide.",
		Doc: "docs/DATABASE_EXPLORER.md",
	},
	{
		Version: "0.0.5",
		Date:    "2026-09-13",
		Title:   "Kubernetes States — a cluster as a board that keeps what died",
		Body: "A new page beside Operator Summary, and the opposite tense: that one reads a capture " +
			"after the fact, this one watches a cluster now. One column per kind, one card per object, " +
			"and three things a table cannot do. A card is red because the object says it is broken, " +
			"with the row that caused the colour red inside it. A value that changed since the last " +
			"sample is lit and says what it changed from — \"Ready 2/3 (was 3/3)\" is a failover, " +
			"visible without reading anything. And an object that disappears is not removed: it stays " +
			"where it was, greyed and dashed, until you dismiss it, because the pod that vanished while " +
			"you were looking at another card is the one you needed to see. Beside the board is a rail " +
			"of panes — an object's State, a container's Logs, its YAML — and any of them can be pinned, " +
			"so the custom resource's state and the crashing container's log stay on screen while you " +
			"click through everything else.",
		Doc: "docs/KUBERNETES_STATES.md",
	},
	{
		Version: "0.0.5",
		Date:    "2026-09-13",
		Title:   "The same board reads a pt-k8s-debug-collector cluster-dump",
		Body: "Point it at a capture kept by Diagnostics, or upload a cluster-dump from your machine — " +
			"a customer's cluster this installation has never seen reads exactly the same, because the " +
			"collector's YAML and kubectl's JSON are the same objects in two encodings. Every object in " +
			"the archive becomes a card, including the kinds a live sample leaves alone, so a capture of " +
			"an operator DBCanvas has never heard of still comes out complete. A pod offers what the " +
			"collector kept for it, which is more than kubectl logs would ever have given you: the logs, " +
			"pt-mysql-summary's output, and PXC's innobackup backup logs or pgBackRest's own. Capture " +
			"files lists every file in the archive so nothing is hidden, the board says plainly that a " +
			"capture is one instant and reports what the collector itself failed to collect, and ticking " +
			"compare before loading a second capture turns the whole thing into a diff of the first. " +
			"Uploads are held in memory for an hour, for the account that uploaded them, and never " +
			"written to disk.",
		Doc: "docs/KUBERNETES_STATES.md",
	},
	{
		Version: "0.0.5",
		Date:    "2026-09-13",
		Title:   "make install no longer re-probes every repository it just deleted",
		Body: "A first run took people upwards of three hours, and most of it was spent rebuilding a " +
			"catalog it had thrown away seconds earlier: `make images` wrote versions.yaml, so every " +
			"image rebuild discarded everything `make versions` had probed, and `make install` had to " +
			"run the probe again to get it back. The two files are now separate — images.yaml is what " +
			"was built, versions.yaml is what is installable on it — and neither overwrites the other. " +
			"`make install` no longer runs the probe at all: the catalog committed to the repo survives, " +
			"so the version pickers are populated the moment DBCanvas comes up. Run `make versions` " +
			"deliberately, when you want minors released since the last probe or have built an OS image " +
			"that was not there before. An installation that predates the split keeps working: its image " +
			"entries are still read out of versions.yaml until the next `make images`.",
		Doc: "docs/GETTING_STARTED.md",
	},
	{
		Version: "0.0.4",
		Date:    "2026-09-11",
		Title:   "The Stock Market Sim can split its reads to HAProxy's read port",
		Body: "Every simulator resolved an HAProxy target to one endpoint — the write port — so a " +
			"Patroni or repmgr cluster behind HAProxy took its whole query load on the primary while the " +
			"replicas sat idle. Tick \"Send reads to HAProxy's read port\" on a Stock Market Sim linked to " +
			"an HAProxy node and the queries that only display — the dashboard, the lists, the report — go " +
			"to :5001, which round-robins the replicas, while writes keep :5000. A read whose answer " +
			"decides a write stays on the primary whatever the setting, so replication lag cannot turn " +
			"into a write that fails for a reason nothing on screen explains. For every HAProxy-fronted " +
			"cluster, PostgreSQL and MySQL alike.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.4",
		Date:    "2026-09-11",
		Title:   "A file manager for SeaweedFS buckets",
		Body: "The SeaweedFS node's Buckets tab could show you that a backup landed, and nothing else. " +
			"\"Files…\" on that tab — or \"Bucket file manager\" on the node's right-click menu — now opens a " +
			"two-pane file manager over the buckets themselves: download an object to your machine, upload " +
			"files into a folder by drag-and-drop (under the same size ceiling as a node file drop), delete " +
			"what you no longer want (it asks first, and takes a folder's contents with it only when you say " +
			"so — a folder here is a whole backup), and with the second pane open, copy objects from one " +
			"bucket into another, on this node or another SeaweedFS node in the stack. A copy is streamed container to container, so nothing lands on the " +
			"DBCanvas host on the way, and what you write is an ordinary S3 object — a database node's " +
			"`aws s3 ls` sees it with the key, size and ETag you would expect.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.3",
		Date:    "2026-09-10",
		Title:   "Edit cr.yaml as a form, generated from the operator's own CRD",
		Body: "A Kubernetes server node's panel has a new cr.yaml tab: the live custom resource as a " +
			"form built from the CustomResourceDefinition that cluster is running — so it offers what " +
			"this operator version accepts rather than a fixed list that goes stale a release later. " +
			"Search every section at once (pitr, size, resources), edit with real controls, and send " +
			"nothing until you say so: the footer counts the pending changes, Review shows the exact " +
			"patch, Check validates it against the API server without applying anything. Fields no " +
			"form can usefully draw — affinity, tolerations, sidecars — are still there as JSON, so " +
			"the whole resource is reachable. For the four Percona operators.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.3",
		Date:    "2026-09-10",
		Title:   "Point-in-time recovery, two object stores, and kubectl on a Linux Client",
		Body: "A PXC-operator cluster can now run the operator's binlog collector, with a bucket of " +
			"its own for the binary logs — two clusters sharing one produce a stream neither can " +
			"replay. On the replica end of a replication link it starts switched off and DBCanvas " +
			"turns it on once replication is actually running, because the seed restore replaces the " +
			"GTID history the collector would be uploading. A replication pair may also use one " +
			"SeaweedFS node each now, which is the shape two sites really have. And a Linux Client " +
			"can be deployed with kubectl and Helm already on it — kubectl matched to the k3s release " +
			"of a Kubernetes cluster on the same canvas, because it is only supported one minor " +
			"version either side of the API server.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.3",
		Date:    "2026-09-09",
		Title:   "Replicate one Kubernetes cluster into another",
		Body: "Draw a link between two Kubernetes frames that both run the PXC operator, pick a " +
			"direction, and Deploy: the second cluster becomes a replica of the first. DBCanvas runs " +
			"Percona's own two procedures in the order they have to happen in — the source declares " +
			"the channel and exposes its database pods so a replica can reach them, both clusters " +
			"build at the same time, a backup of the source is taken and restored onto the replica, " +
			"and only then is the replica's channel attached. Attaching it any earlier points the " +
			"replica at binary logs the source has already purged. The server node's new Replication " +
			"tab says which end a cluster is and whether the channel is running; Deploy reconciles the " +
			"channel and never re-seeds, because a seed replaces the replica's data — that is its own " +
			"button. Start from the new two-cluster template.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.3",
		Date:    "2026-09-08",
		Title:   "MClusterAdmin — a MongoDB administration panel",
		Body: "A node that runs MClusterAdmin, a third-party web panel for MongoDB: topology and " +
			"replica-set status, sharding and the balancer, current operations, slow queries with " +
			"explain, indexes and profiling, users and roles, and oplog stats. Its UI is published to " +
			"a host port like PMM's, so it opens straight from your browser. Every MongoDB node and " +
			"cluster now has an Add MClusterAdmin credentials tick, which creates the two accounts the " +
			"panel expects — one for everything it does, one read-only for the dashboards — with " +
			"upstream's own least-privilege roles, neither of which can drop a database.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.3",
		Date:    "2026-09-08",
		Title:   "Big Hole — MongoDB FTDC in the browser",
		Body: "A node that runs Big Hole, a third-party viewer for MongoDB's diagnostic.data: drag a " +
			"folder — or a whole support tarball, however it is nested — onto the page and it decodes " +
			"and charts it, every metric it can find, with the replica set laid out so an election is " +
			"somewhere to land rather than something to hunt for. There is no backend at all: nothing " +
			"you open in it leaves your browser, and it talks to no database, no API, not even to " +
			"DBCanvas. Open it on localhost — browsers only grant a page the on-disk storage it needs " +
			"there, and the node's panel hands you the ssh -L line when you are browsing from elsewhere.",
		Doc: "docs/STACKS.md",
	},
	{
		Version: "0.0.3",
		Date:    "2026-09-08",
		Title:   "Fixes across the app",
		Body: "A MongoDB node's log and its diagnostic.data are now one download, arriving together " +
			"under a directory named after the node instead of as two files that collide. The Core " +
			"Dump Analyzer shows the whole source file rather than a window around the crashing line, " +
			"and hands back the gdb command line that reproduces the session in your own terminal. A " +
			"long menu item wraps instead of being cut off mid-word. Three sidebar icons that were " +
			"drawing the wrong thing were redrawn. The Intranet image is built by make images, where " +
			"it belongs. And the API page now teaches the CLI — download it, put it on your PATH, sign " +
			"in, and read every command — rather than sending you elsewhere to find out how.",
	},
}

// notesNewerThan returns the notes a reader has not seen. seen == "" means they have
// seen nothing, which is every note.
func notesNewerThan(seen string) []releaseNote { return notesNewerThanIn(whatsNewNotes, seen) }

func notesNewerThanIn(notes []releaseNote, seen string) []releaseNote {
	out := []releaseNote{}
	for _, n := range notes {
		if seen == "" || compareVersions(n.Version, seen) > 0 {
			out = append(out, n)
		}
	}
	return out
}

// hasUnseenNotes decides whether the dialog opens by itself.
//
// The decision is made here rather than in the browser on purpose: it needs version
// comparison, the client would have to reimplement compareVersions to do it, and a
// client that gets that subtly wrong shows a dialog nobody asked for on every page
// load.
//
// Both conditions are required, and the second is the one that is easy to forget:
// the build has to have moved on from what this account acknowledged, AND there has
// to be a note it has not read. Shipping a release with no note written for it shows
// nobody anything, which is the right outcome — an empty dialog is worse than none.
func hasUnseenNotes(seen, current string) bool {
	return hasUnseenIn(whatsNewNotes, seen, current)
}

func hasUnseenIn(notes []releaseNote, seen, current string) bool {
	// Nothing to show once the account has acknowledged this build. A `seen` ahead
	// of `current` means the instance was rolled back, which is also nothing to show.
	if seen != "" && compareVersions(seen, current) >= 0 {
		return false
	}
	return len(notesNewerThanIn(notes, seen)) > 0
}

func (a *App) handleWhatsNew(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	seen := a.userSettingsFor(u.ID).WhatsNewSeen
	writeJSON(w, http.StatusOK, map[string]any{
		"version":   appVersion,
		"seen":      seen,
		"hasUnseen": hasUnseenNotes(seen, appVersion),
		"notes":     whatsNewNotes,
		// What the dialog opens with when it opens by itself. The link in the
		// dashboard header shows everything instead.
		"unseen": notesNewerThan(seen),
	})
}

// handleWhatsNewSeen records that the account has read the notes for this build.
//
// It exists as its own endpoint rather than leaving the client to PUT
// /api/me/settings because the dialog would otherwise have to hold, and echo back,
// the whole settings object to change one field — and a stale copy of that object
// would quietly revert somebody's theme.
func (a *App) handleWhatsNewSeen(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	s := a.userSettingsFor(u.ID)
	s.WhatsNewSeen = appVersion
	if err := a.saveUserSettings(u.ID, s); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to save settings")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"seen": s.WhatsNewSeen})
}

// stampWhatsNewSeen marks a brand-new account as having already seen this build's
// notes. A first-time user has no "new" to be told about — everything is new — and
// opening a changelog over somebody's first look at the app is the wrong welcome.
// Best-effort: failing to stamp only means they see the dialog once.
func (a *App) stampWhatsNewSeen(userID int64) {
	s := a.userSettingsFor(userID)
	s.WhatsNewSeen = appVersion
	a.saveUserSettings(userID, s)
}
