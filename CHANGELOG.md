# Changelog

What changed in each DBCanvas release, newest first. To upgrade, see
[Upgrade](README.md#upgrade).

## 0.1.5

<details open>
<summary><b>Every password of a stack in one place</b></summary>

**Passwords** in the stack's toolbar lists every account of the stack, by node or cluster, with its password, what it is for, and a command or link to sign in with. Passwords stay hidden until you show them, and can be copied without showing. The accounts of Kubernetes clusters are read from the operators' Secrets when you ask, OpenEverest's databases included. `dbcanvas passwords STACK [NODE]` prints the same list; `dbcanvas passwords` on its own still lists the settings. See [Every password of a stack](docs/STACKS.md#every-password-of-a-stack).

Every database is deployed with the generated passwords: the `rootPassword` field a stack file could set on Valkey and on an All-in-One instance is ignored. Fixed: the All-in-One node's page shows the right password for PostgreSQL, MongoDB and Valkey, the commands suggested for a PostgreSQL operator cluster reach its primary, and an error from reading a Kubernetes cluster no longer includes what was read. `aioctl connect` signs in to MongoDB on an All-in-One node. `--help` on any `dbcanvas` command only prints its help; `dbcanvas stop --help` stopped the service.
</details>

<details>
<summary><b>A stack's state says what its nodes are doing</b></summary>

The Stacks page, a stack's toolbar, the **Deployment** panel and `dbcanvas ls` now show **one state**, worked out from the nodes. Fixed: a stack was shown as a green "deployed" while some of its nodes had failed. It now says **failed** and how many, and **configuring** while a node is up but not finished, such as a Kubernetes cluster whose operator is still building the database. A node whose Keycloak or directory sign-in could not be set up is marked **⚠** instead of looking complete; its panel says what is missing and how to finish it, and **Deploy** again sets it up on a standalone Percona Server, PostgreSQL or PMM node, with the data kept. Two databases that set up their sign-in at the same moment no longer get in each other's way in Keycloak, and new MongoDB nodes use the same realm as the other engines, `dbcanvas`, so one Keycloak user signs in to all of them; existing designs keep theirs.

A node card shows what is not known as not known: a check that got no answer in time says so instead of **DB DOWN** with an internal address, and a member whose cluster is still being set up is not shown as a server on its own. A database that leaves several checks in a row unanswered opens an alert, and no longer keeps the figures of the other nodes from being shown. Fixed: **Performance Sim** behind ProxySQL got error 9006, "connection is locked to hostgroup", on reads, and its **Open (arrival rate)** button seemed to do nothing until the form lost the focus. The **Operator Debugger** counts an error that an operator logged as information and went on from. See [Sign-in](docs/STACKS.md#sign-in-with-a-directory-or-single-sign-on).
</details>

<details>
<summary><b>dbcanvas selfupdate: update to the latest release with one command</b></summary>

**`dbcanvas selfupdate`** shows what is new in the latest release, asks, then downloads it, checks it against the release's checksums (and its Sigstore signature when `cosign` is installed) and puts it in place. The service restarts if it was running and **your nodes keep running**. The previous version and a copy of the database are kept, and both go back if the new version does not start. `--check` only looks, `--yes` does not ask. The **Check for updates** dialog shows the command. A dbcanvas built from source is not replaced. See [Updating](docs/GETTING_STARTED.md#updating).
</details>

<details>
<summary><b>Operator Summary: the cause, what followed, and what to ask for</b></summary>

Operator Summary now opens on **one account** of a cluster-dump and its **problems**. A problem is a cause with everything that followed from it, so a member killed for memory is one thing and not five alerts. Each step says whether it is recorded, inferred or not in the capture, and shows the **lines it was read from**; each problem says what to do with your names filled in, what else would look like it, and what would settle it. Tabs hold a **Timeline** of everything in the archive that has a time, every **object** and **file**, the **database's own view** beside Kubernetes', the **operator's** messages with their rate and the code behind them, **backups** with the newest point to restore to, **certificates**, Secrets by name, and settings that are risky. A healthy capture is one sentence. **What this capture cannot tell you** becomes one request to send to whoever runs the cluster.

**Compare** says which problems are new, still there or gone and which change came first. **Is it still true** asks each problem again on a running cluster, or by a script for somebody else's. **Deploy a copy** writes a stack file of the captured cluster for K3D. Capture K3D and Kubeadm clusters, or any cluster by a kubeconfig that is used once and not stored; have a capture taken **when something happens** or every few minutes. Uploads are kept with a case reference, under a retention setting, and a deleted capture can be brought back for a day. **Report** gives a case note, a Markdown or PDF report, evidence for an investigation and a checklist per problem on the Scratchboard.

New commands: `dbcanvas opsummary read`, `list`, `capture`, `compare`, `ask`, `copy`, `still`, `report` and `file`. They read an archive on your computer without starting the service, and `--json` prints the problem model. See [Operator Summary](docs/OPERATOR_SUMMARY.md).
</details>

<details>
<summary><b>Operator Debugger: why the operator did that, without stopping it</b></summary>

The Operator Debugger now opens on **passes**: each run of a controller's `Reconcile`, for which object, why it ran, what it did and how long it took. **Watch** reads this from the operator's metrics, its log and the API server, so it works on any operator, with no debug build and without touching it; it groups errors and points out loops, with the two writers that fight over a field. **Trace** puts markers in the operator that pause it for a moment and let it run on: a pass then shows its steps on a time line, each write to Kubernetes with what was there against what was sent, each statement and command, and the chain from cause to effect. Two passes can be compared. Markers that cost too much take themselves out. **Step** is the debugger from before with conditions, hit counts, stops for one object, on an error, on a panic or when a value changes, a keyboard, values beside the code, and **Finish, then run**.

**Snapshot** pauses the operator once and says what every part of it waits for, and which wait is stuck. Values read as Kubernetes objects, as YAML, or against the object in the cluster; Secret values are dots until somebody reveals them. The source has search, go to definition, callers, the libraries' code, other releases, and the statement behind a line of an operator log. **Make it reconcile** lists ten changes with their `kubectl` lines, and **recipes** start from a question such as "Why did the operator restart my pods?". Passes, stops and snapshots can be kept, written as a report and sent to an investigation. **Make debuggable** works on a running K3D or Kubeadm cluster, and back again; a debug build is kept for the next time. New commands: `dbcanvas operator ls`, `passes`, `trace`, `snapshot`, `run`, `do` and `make`.

Fixed: a password an operator puts together as `user:password@host` is masked like the other forms. A breakpoint set by hand in a script goes on working through the addresses from before. A tick box on a new cluster no longer publishes the debugger to the host unless you ask. See [Operator Debugger](docs/OPERATOR_DEBUGGER.md).
</details>

<details>
<summary><b>Kubernetes States: why something is broken, and every change recorded</b></summary>

Kubernetes States now **follows** a cluster through its API server instead of sampling it, once for everybody who looks, and **records** every change. Drag back on the **Recorder** strip and the board is as it was at that moment, in any view; play it, bookmark a moment, keep a recording, export it and open it on another DBCanvas. **Changes** lists every value that changed with what it was, who changed it, the object before and after and what followed. **Why** says in a sentence why an object is not healthy, what that rests on and what would change it: which node refuses a pod and for what, how a container ended, what the registry answered, which probe fails. Cards name what they wait on (**because of**) and how many wait on them. **Owners** shows each database cluster with its workloads, its pods in restart order and their claims; **Nodes** shows what runs where, what is left, whether a pod could run elsewhere and what the layout risks; **Table** exports. A **query line** (`namespace:pxc tone:bad restarts>3`) says what is on the board.

A drain, a rolling update, a backup, a failover or a restart loop is shown as one **operation** with its steps and what it waits for, and **Tell me when** sends a notification when something you name happens. Database pods show their **role** and which one takes the writes. **Logs and events** puts the logs of any pods, all events and the changes in one stream, with search, levels, JSON as text and the operator's code behind a line. **Compare** takes two moments, captures or clusters. Any cluster can be added **by its kubeconfig**, Kubeadm clusters show their custom resources, and uploaded cluster-dumps are kept. New commands: `dbcanvas k8s ls`, `watch`, `why` and `record`.

Fixed: a cluster with the Percona Operator for MySQL based on Percona Server 1.3.0 deploys. That version refuses a cluster without a CPU and memory request, so DBCanvas now gives MySQL one that fits the frame. Operator Summary showed rates per day as a PXC member's cluster size and commit numbers; it now shows how many members the member itself last listed. A dialog of Kubernetes States or the Operator debugger no longer stays open over the page you go to next, and the name of a Secret is no longer masked in what Kubernetes says about it.

The colour of a card still comes from the object's own status only, the page still only reads, and Secret values are never recorded. See [Kubernetes States](docs/KUBERNETES_STATES.md).
</details>

<details>
<summary><b>Database Explorer: a session you keep, and what it waits for</b></summary>

A query tab now keeps **one server connection**, so transactions, `SET SESSION`, user variables and temporary tables last between runs. A bar shows its id, server and account, the open transaction with its age, isolation level, autocommit and what the session changed, with **Commit**, **Roll back** and **Reset**; an idle session warns before it closes and says why it ended. **Split** puts two sessions side by side with one list of what ran in which order. While a statement runs, the Explorer says **what it waits for**, who holds it, what that session ran last and which limit ends the wait, through HAProxy, ProxySQL and PgBouncer too; errors come with both sides of a deadlock, the holder of the lock, the duplicate row or the missing parent. **Activity** shows who blocks whom, open transactions and sessions. **Across members** runs one statement on every member of a cluster and compares state, settings, accounts, tables, row counts and the rows themselves. The editor is a **code editor** with completion, hover, find and replace, `:name` parameters and a formatter; MongoDB takes shell text with a stage by stage view, and Valkey several commands with help. Results read as a **grid, records or transposed**, with `\G`, `\gx` and copies exactly as `mysql` and `psql` print them, a next page, a full export, foreign-key links, and **staged edits** applied in one transaction. **Measure**, **Repeat** and **Watch** show what a statement costs, plans can be measured and compared, an index can be tried and is removed again, and a write can be tried in a transaction. **Schema** draws the tables, notes what is unusual, lists accounts and who can do what, and compares two databases; **Checks** has over a hundred read-only questions and takes your own; a **Notebook** keeps notes, statements and results, runs again on another stack and exports with passwords masked; **History** groups, compares and pins runs. **Loop it in Query Runner** sends a statement, a split or a lock wait there as cards, and cards open back in the Explorer. New commands: `dbcanvas query`, `check`, `members` and `notebook`.

A tab can **run as** any account DBCanvas made. The editor takes **several carets**, completes snippets, checks and saved queries, says whether a variable can change while the server runs, and reads `DELIMITER` scripts exactly as the Query Runner does. **Next rows** reads on from one run of the statement, a result opens in **its own tab**, and MongoDB documents, Valkey keys, binary, `BIT` and geometry values are staged like rows. An index you tried can be **kept** without building it again; plans compare with a **hint** or on another version, and show the rewritten statement, the trace and MongoDB's rejected plans. MongoDB tabs have **transactions**. Across members also covers Sentinel groups, config servers, operator pods and clusters joined by replication, one **activity** list, **checks** and **Watch** on every member, settings held against each **configuration file**, a proxy's users against the servers' accounts, and rows compared **at one replication position** while writes go on. On a Galera cluster a lost transaction names the member that won. **Capture in Packets** records a statement along its path; errors open the server's log at that time; statements open in **PMM Query Analytics**; tables in Data Generator and Benchmark; a stuck server's core is one click away. Access denied says what the account lacks on that object and who has it, a running MongoDB operation shows its **plan**, and every list says which **queries** are behind it. Filters and sorting act on the rows fetched or on the server, as you choose. In the other direction, **Open in Explorer** stands beside every statement in Log Summary, Stalk Summary, Core dump, Packets, MongoDB Diagnosis, Activity and Investigations. Notebooks **watch**, run **Query Runner scenarios**, take parameters, and come with **health checks** for each engine. Schemas are saved as **snapshots** and compared later. Query Runner cards choose their **account**.

Fixed: on MySQL, a statement that failed was run a second time, which after a deadlock could commit it outside its transaction. `UPDATE` and `DELETE` report how many rows they changed. The Explorer uses the server's own `sql_mode` in a session instead of an empty one. Deadlock reports show unsigned keys as they are. A PostgreSQL string ending in a backslash no longer hides the statements after it, from the read-only check too. A new sharded MongoDB cluster has its administrator on every shard. See [Database Explorer](docs/DATABASE_EXPLORER.md).
</details>

<details>
<summary><b>DBCanvas on Windows</b></summary>

Each release now has a **Windows** binary, for x64 and Arm, that works with Docker Desktop or Rancher Desktop and their WSL2 backend. Nodes run as containers; VM nodes need macOS or Linux. The files are signed with Sigstore and not with a Windows certificate, so SmartScreen asks before the first run. See [Windows](docs/GETTING_STARTED.md#windows).
</details>

<details>
<summary><b>Packets: follow a request across several nodes</b></summary>

Packets keeps **One node**, the capture you start without deciding anything first, and adds **A path**: up to eight nodes captured at once (a client, the server it logs in to, the LDAP directory and DNS it asks, a proxy, cluster members), on one timeline. tcpdump is installed everywhere first and every tap starts within milliseconds; a frame recorded at two taps is one row with both **sightings** and the transit between them, clocks of uploaded files are aligned from the frames they share, and a frame its receiver never saw is marked. **Propose path** reads the stack's design for the nodes to tap and the narrowest filter for each. Frames are read as **exchanges** (a request and what answered it) and **chains** across hosts, with **where the time went**, the **round trips** per pair and **findings** such as *the reason is on another hop* or *time is in a dependency*; the **Ladder**, **Waterfall** and **Map** views and a **filter line** (`proto:ldap host:intranet-01 result:!0 slower:100ms`) read them. Fourteen **recipes** (directory login, Kerberos, TLS, proxies, commits that wait for replicas, failovers…) run an action once all taps listen and check **expectations**; **Try it** repeats a capture with a delay on one node and **Compare** shows both runs. Elections, failovers, commits that wait for replicas, routing, redirects and replica syncs are read as chains of their own (MongoDB, Valkey cluster and Sentinel, Patroni, semi-sync, Galera, sync commit, `w:majority`, `WAIT`), with the client-visible outage of a failover. **Prepare** creates the directory user and database account a recipe's login needs, shows its password once and removes only what it made (`packets run --prepare`, `packets cleanup`). A **flight recorder** keeps the last N seconds in slices read off each node until an error code, a reset, a slow answer, a filter line, a server log line or a Query Runner run fires, and can re-arm for several hits. The Ladder measures between two rows and can draw time to scale, and the Map replays a capture. LDAP, Kerberos and TLS handshakes are decoded, passwords and scrambles are masked, packets show while a capture runs, captures are kept across restarts, a path downloads as one pcapng, and `dbcanvas packets run` exits 0 or 1 by the expectations. The Valkey cluster bus now reads light PUBLISH messages and tells replicas from primaries. See [Packets](docs/PACKETS.md), formerly Packet Inspector.
</details>

<details>
<summary><b>Query Runner: sessions in order on one timeline</b></summary>

The Query Runner is rebuilt for contention experiments. A **card** is a group of sessions that each keep their own connection, with **Setup**, **Body** and **Teardown** scripts; statements are split by DBCanvas (so `CREATE …; SELECT 1` works on MySQL too), with `-- @sleep 2s`, `DELIMITER` and the placeholders `{{thread}}`, `{{iteration}}` and `{{rand a b}}`. Cards **start** with the run, after a delay, after another card starts, has run N ms or finishes, or when their run condition opens; they **stop** when that condition closes, when another card finishes, or on errors. A statement cut by a stop is ended on the server (`KILL QUERY`, `pg_cancel_backend`), or left running on purpose and named until it ends. Every card is a **lane** on one time axis, showing when sessions waited to start, were gated, or waited on the server and for what (a metadata lock, a row lock); the charts show completions, p95 and errors by class per second, and the drawer lists the statements of any segment, second or range. Runs end *done*, *done with errors* or *failed*, input out of range is refused field by field, and a reload reattaches to a running run. Scenarios are YAML with **expectations**; ten presets ship (metadata-lock pile-up, deadlock pair, hot row, gap lock, lock wait timeout, online ALTER, long transaction, certification conflicts, redo log, frozen server), and `dbcanvas queryrun run` exits 0 or 1 by them. Runs also collect **evidence** from each server (status deltas, processlist, locks, InnoDB status, the error and slow logs, PostgreSQL's `pg_stat_activity` and `pg_locks`), hand it to an investigation, and can take thread stacks or a live core, or apply a fault (dm-delay, fsfreeze, SIGSTOP) to a VM node, each confirmed per run. See [Query Runner](docs/QUERY_RUNNER.md).
</details>

<details>
<summary><b>Core dump: who waited for whom, and a verdict with its evidence</b></summary>

The **Core dump** page is rebuilt. It opens on a **verdict**: a paragraph on what happened, each sentence linked to what it rests on. **Waits** joins every thread, session and lock into one graph with the root of the hang and how many wait behind it; **Sessions** and **Locks** show what each one holds and wants; **Engine**, **Cluster** and **Server** show the rest, and **Stack** is the live gdb session. This comes from **readers**, one gdb script per question, for MySQL, PXC, PostgreSQL, MongoDB and Valkey. Each value is marked as read, inferred or absent with the reason, and every reader can be downloaded and **run by hand** on another machine.

**Analyse** builds what a core needs by itself, a client with the same build and its debug packages, so no Linux Client has to be designed for it. **Take a core** copies a running server's memory in about a second per GB and leaves the server running, aborts the server where that is safe, or **waits for the next crash**. A core from another server can be **uploaded**, two cores of one server or the cores of a Galera cluster can be **compared**, and Packets can take one when its trigger fires. Passwords and secrets in statements are masked until an administrator reveals them, which the new **audit log** in Settings records. New command: `dbcanvas coreclient`. See [Core dump](docs/CORE_DUMP.md).
</details>

<details>
<summary><b>Cluster Cadet: Cluster Guardian grows into a full Kubernetes security course</b></summary>

**Cluster Guardian**, Cluster Cadet's security course, goes from 8 skills to **33**, with lessons, exercises and drills at up to three levels: network isolation, node endpoints, API access, ServiceAccounts and Secrets, admission policies, AppArmor and seccomp, sandboxes with gVisor, supply chain, image scanning and signing, runtime detection with Falco, encryption between Pods, and investigating an attack. Every course now has a lesson reader with the terminal beside it, exercises checked step by step, a page of drills and a search. The courses no longer depend on each other. A **Friday rush** can have tickets on the nodes and a kubeconfig context for each ticket.

Downloads the labs need are cached on the Docker host, so a new cluster does not fetch them again. Labs that need a virtual machine or a certain pod network say so, and the deploy preview names the skills a design leaves locked.
</details>

<details>
<summary><b>Case Analysis is now Investigations</b></summary>

The Diagnose tab that puts every piece of evidence about one incident on one board and one clock is now called **Investigations**, so it does not read as a support ticket. Nothing else changes: existing investigations, links and exported `.case.tar.gz` archives work as before. Opening a case made from Query Runner evidence no longer shows a blank page.
</details>

<details>
<summary><b>Cluster Cadet templates on VM nodes and with Cilium</b></summary>

Two new templates beside Kubernetes (kubeadm) + Cluster Cadet: one whose three kubeadm nodes are Lima virtual machines, for the labs that need a kernel of their own (Falco, AppArmor, gVisor), and one with Cilium as the pod network, for Cilium's NetworkPolicy and transparent encryption.
</details>

<details>
<summary><b>Kubeadm clusters with Cilium</b></summary>

A ready Kubeadm cluster can now get Cilium as its pod network, beside Calico and Flannel: Cilium 1.19.4 installed with its CLI, VXLAN between nodes and kube-proxy kept, so NetworkPolicy and CiliumNetworkPolicy are enforced on container and VM members alike. Pick it under Pod network in the frame, `kubeadmCni: cilium` in a stack file.
</details>

<details>
<summary><b>When Docker is not running, DBCanvas says so</b></summary>

With Docker stopped, `dbcanvas` still opens, and a banner on every page says that Docker does not answer until it is back. Commands that act on nodes stop with how to start Docker, and the notification bell says when it stopped and when it came back. The history is not filled with nodes shown as down in the meantime. DBCanvas finds Docker again by itself, also when Rancher Desktop was started after it.
</details>

<details>
<summary><b>Clearer waits, results and names across the app</b></summary>

**Compose** builds a Kubeadm cluster (`kubeadm`) and a Linux Client (`linuxclient`), their settings as options: `dbcanvas up lab --node 'kubeadm:3,opt.kubeadmCni=cilium' --node 'linuxclient,opt.lcKubectl=true'`. **Sample Client Code** hides the password in its files until you ask for it; Copy, Download and Run use the whole program. The **Data Generator** scrolls a preview, a test's result, a job or an error into view. Kubernetes States shows when a deletion was asked for and by when the object **has to stop**.

A download in Pager Panic's systems check goes on for as long as data arrives and shows how far each node is. A Kubeadm cluster that is not ready in time says what it waited for, what its nodes and pods showed, and what to try.

Fixed: Log Summary tells a server that InnoDB ended itself after a hang, and one that crashed, as that and no longer as killed or without power; long semaphore waits are a finding with who waited, for what and behind whom; and the times in its sentences are in the zone the page shows. On newly deployed Valkey nodes, a role changed by Sentinel is written to the configuration file, so it outlasts a restart. The members of Valkey with Sentinel are no longer called shards of a cluster. The Query Runner opens on the second of the first error, and reads a lock wait timeout against the limit the sessions had. The lifetime menu opens over the Infrastructure Library, a long path in Recent activity stays inside its card, and Cluster Cadet's terminal tabs keep the nodes' names beside a lesson. **Packets** says which interfaces it listens on, and no longer lists a cluster bus for Valkey with Sentinel.
</details>

<details>
<summary><b>Core dump: a core from RHEL, Rocky Linux or AlmaLinux, and a build you can correct</b></summary>

A core is best read on the operating system, release and CPU architecture of the server that wrote it, and the Core dump page now says so and why. For **RHEL, Rocky Linux, AlmaLinux and CentOS Stream** the analysis client is **Oracle Linux of the same major version**, which installs the same server packages; before, Analyse failed on such a core. For a system or release there is no image of, the page says so before Analyse, with what to do instead.

A failed analysis shows its reason in the list, with **Try again** and **Correct the build**: change the product, version or operating system of an uploaded core without uploading it again. Fixed: two uploaded cores with the same file name are listed and opened as two cores. On an **Ubuntu** analysis client, the Stack tab no longer calls the right server program a different build, and two cores prepared at once both get their debug packages. The Server tab gives the Overview's verdict on a hang instead of calling it a crash. **Waits** names the redo log's flusher, not its writer, as the thread that sessions waiting for a flush wait for.

Fixed: **Wait for the next crash** also catches a core whose crashed thread has a name of its own, such as InnoDB's abort after a long semaphore wait. **Keep core dumps** works on **Ubuntu VM nodes**: DBCanvas turns off apport on a VM with a database server, whose cores apport does not keep, and the cores are in `/var/lib/dbcanvas-crash`. A core opens in gdb as soon as its analysis client is ready, without reloading the page. A gdb session that stops on its own is shown as **ended**, with the reason when the client ran out of memory, and **Close core** or **Rescan** clears it. Listing the cores takes less of the client's memory. See [Core dump](docs/CORE_DUMP.md#the-same-system-as-the-server).
</details>

<details>
<summary><b>Core dump: choose how much memory an analysis gets</b></summary>

**Settings › Administration › Memory for core dump analysis** sets the memory limit of the analysis clients: **Automatic**, or your own number of GB. The row shows how much memory Docker has and the most a client can get. More memory reaches a client at once, also with a core open; less waits until nothing runs on it. Automatic now gives MySQL and PXC clients **12 GB** instead of 8 when Docker has 24 GB or more, because gdb with a large core open and a reader beside it can need more than 8 GB.

When a client runs out of memory, the message says how much it had and where to change it, for the Stack tab's session and for a reader. **Analysis clients** and `dbcanvas coreclient ls` show each client's memory. `CORE_CLIENT_MEMORY_GB` is still used instead when it is set. See [Core dump](docs/CORE_DUMP.md#memory).
</details>

<details>
<summary><b>Shared sessions: a terminal keeps its text when control moves</b></summary>

Fixed: in a shared session, typing in a terminal could erase or overwrite the lines above on other people's screens, most often after control was handed over, until the page was reloaded. A terminal now has **one size for everyone**, that of whoever has control: other screens show it with smaller text when their window is smaller. This applies to node terminals and to the ones inside Pager Panic and Cluster Cadet.

Fixed: with **Mirror everything**, each viewer who joined or reloaded made the driver's browser send every change in a window such as Pager Panic once more, until viewers fell behind. A Pager Panic or Cluster Cadet terminal is no longer closed when its browser tab was in the background for a few minutes, and a terminal that lost its connection during a session connects again by itself.

Fixed: **Pop out** in Cluster Cadet opens the terminal in its own window. It only said that the terminal was no longer open.
</details>

<details>
<summary><b>Failure drill: the primary is really killed, and Restart brings it back</b></summary>

**Kill the primary** (or a Galera member) now kills the node at once, container or VM, as a crash or a power cut does. Before, it was stopped in an orderly way, and a Patroni primary handed its role over before it was gone. Fixed: the drill's step **You bring it back** is ticked after **Restart**, which is what the node's menu offers, so the drill can be finished.

Fixed: a PostgreSQL replica that reconnects while nothing is written, as after the drill, is shown as caught up. Its lag grew on the canvas and in Kubernetes States until the next write.
</details>

<details>
<summary><b>VNC desktop: Keycloak sign-in to MongoDB and PostgreSQL</b></summary>

Fixed: the command **From the VNC desktop** on a MongoDB node's **Keycloak SSO** tab opens the sign-in page in the desktop's Firefox and completes. Before, it failed with `spawn xdg-open ENOENT`. The desktop's `psql` is version 19, which works with older servers and can sign in to PostgreSQL 18 and newer through Keycloak with the command on the node's page. A desktop that is already deployed keeps its programs until its node is deleted and deployed again.
</details>

<details>
<summary><b>VM nodes: the console's folder, and the Lima folder's length</b></summary>

Fixed: a data folder whose Lima folder is a little too long for Lima (61 to 70 characters on macOS) passed DBCanvas's check, and then no VM node could be created. DBCanvas now uses its short folder there, `~/.dbcanvas-lima`, or says that `DBCANVAS_LIMA_HOME` needs a shorter path.

Fixed: the console of a VM node opened in the home folder of the account Lima signs in with, named after you, and so did `dbcanvas exec`. The console now opens in root's home, as on a container, and commands run in `/`.
</details>

<details>
<summary><b>Smaller changes, and security updates</b></summary>

**Security updates**: all node images are built again on the newest base images, with every update their systems offer installed, and the programs with Go 1.26.12 and newer libraries. Nodes that are already deployed keep what they have until they are deployed again. The version lists are from 2026-12-24.

**New defaults**, for accounts that have not chosen: the theme follows the computer's setting, the Infrastructure Library is docked beside the canvas, and Scratchboard boards may be kept.

**Terminal windows** stay open on every page. The host of a shared session can **add time** while it runs. The **DuckDB engine** on MariaDB installs its stable plugin where there is one. The **PXC + ProxySQL + Performance Sim** template sends the load through ProxySQL.

Fixed: a Percona Server or MySQL instance on an **All-in-One** node starts again after a restart. The custom resource form of a Kubernetes cluster no longer empties the page when a list is opened. The Database Explorer offers the parameter values you used last in the right order.
</details>

## 0.1.4

<details open>
<summary><b>MongoDB Diagnosis: diagnostic data, logs and statements read together</b></summary>

FTDC Summary is now **MongoDB Diagnosis**: a capture's `diagnostic.data`, the logs beside it and the statements the log or the profiler recorded are read together, per process and across a replica set or sharded cluster. A healthy cluster no longer raises findings: a first election, an idle member or a set still forming read as what they are. Findings name the statement behind them and where its time went (queued for admission, locks, write concern, cache, disk, planning, CPU), with its plans and runs and an index checked against the collection's own indexes on a running stack. The log says how a process ended (shut down, an assertion, or killed from outside), and causes cross processes: a router's failures sit under the shard finding they match. New rules cover a host whose mongod are allowed more cache than it has memory (with the cacheSizeGB that would fit), one shard doing the work of all, locks by name, history pinned by an old reader, delayed members, write conflicts on 6.0 and 7.0, and index builds folded into one finding per set. **Headroom** shows how close each resource came to its limit, a forecast says when a trend reaches one, the **Cluster map** shows each member's states and how it reached the others, and marks, links to a view, keys and a Markdown report make a reading shareable. See [MongoDB Diagnosis](docs/FTDC_SUMMARY.md).
</details>

<details>
<summary><b>Stalk Summary: every status variable, what was done to the server, and the capture read first</b></summary>

Stalk Summary reads a pt-stalk capture before judging it: sampled or triggered, its iterations and gaps, restarts, the server's role, warm-up, the files it read and the capture's own load, shown as **This capture**. Every one of the several hundred status variables is kept, once a second, from a catalogue of the 644 variables of Percona Server and PXC 9.7, and the new **Status** tab lists them all with their change, rates, a sparkline and what each is for; drag across a chart to rank what changed in that stretch. What was done to the server (ALTER, CREATE INDEX, FLUSH, KILL, backup locks, replication control, account changes, Galera state changes and flow control) is an event in the second it happened and ruled on every chart. InnoDB is judged every second (redo against its own limit, waits for a free page), Galera from one member's counters (conflicts, large write-sets, gcache reach, a member back by IST or SST), and semi-synchronous replication, Group Replication and the thread pool have rules of their own. A warning that fails a gate (too few samples, too little activity, a role the server does not have, a condition that did not last) is held and listed under **Why not?**, and thresholds are relative to the host. See [Stalk Summary](docs/STALK_SUMMARY.md).
</details>

<details>
<summary><b>Case Analysis: every piece of evidence about one incident on one board</b></summary>

**Case Analysis** is a new Diagnose tab. A case holds the evidence about one incident (pt-stalk captures, error logs, cluster dumps, FTDC, packet captures, core dumps, pastes) placed on the nodes it is about and on one UTC clock. The topology is proposed from the evidence: host names, server UUIDs, Galera members and the members a capture lists. A capture fixes its own offset from UTC, and what was done to a server becomes a cause on the board. The readings of Stalk Summary and Log Summary are joined across media, with the questions and gaps left. A case is exported and imported as one archive, checked file by file.
</details>

<details>
<summary><b>Log Summary: every line explained, incidents, and Generate</b></summary>

Log Summary now shows where each reading comes from, for uploaded logs as much as collected ones. **What happened** gives one line per incident: findings about the same thing joined into steps in time order, each step a record you can open, with a dashed step for a record that is absent, such as the shutdown a killed server never wrote. Every finding says what kind of claim it is (recorded, inferred, absent, a log limit, or from DBCanvas), with **What supports this?**, **What else fits**, **Settle it** and **Missing here**. The new **Files** card shows the logs with every line explained, including the ones that were not made events. Pasting the output of a **Settle it** command (the journal, `dmesg`) settles what killed a server. **Generate** reads what was done from an incident and gives a lab, a Performance Sim scenario, a runbook and a Scratchboard checklist to make the same lines appear again. **Run in DBCanvas** builds that lab, carries the steps out on it and compares the lab's records with the original's, one by one; a run that reproduces the incident is kept as a lab case. Incidents show the lab cases they resemble, with what was done there, and **Lab cases and coverage** shows which topologies and actions the readings are checked on. **Compare** pairs each incident with the most similar one in another bundle or the same one, with both durations. Notes on incidents and lines, a Markdown report, keys (`j`/`k`, `g`, `/`, `[`/`]`) and links that keep the bundle, incident and window make a reading shareable. A bundle collected from a stack shows what DBCanvas itself did during it, and which incidents that confirms. Pasted `SHOW REPLICA STATUS` and `kubectl get events -o json` settle readings too. See [Log Summary](docs/LOG_SUMMARY.md#read-the-page).
</details>

<details>
<summary><b>Performance Sim: a load test you can trust, and scenarios that run unattended</b></summary>

The application workload can now run as an open model: operations arrive at a set rate whatever the server does and are timed from when they were due, so a stall shows as what users saw instead of as a quiet moment. It has mixes (OLTP, YCSB A, B, C and E, write-only), key distributions (zipfian, a hot set, latest), a client timeout, retries with backoff, rate shapes and a seed. Latency is kept as per-second histograms, so p99.9 and the slowest operation are on the chart and a run's p99 is exact; errors are counted by kind (timeout, deadlock, lock wait, too many connections…). Objectives mark the seconds an application would miss. Impact cards and recovery times are measured by the sim, with *not recovered* after five minutes, and a baseline says when it was too unsteady to compare. New process faults freeze a member's database process or cap its CPU or memory. Scenarios run a test end to end — workload, stressors with their holds, expectations, abort conditions — and end passed, failed, aborted or invalid; twelve ship with DBCanvas, and `dbcanvas perfsim run STACK --scenario NAME --wait` runs one from a script with an exit status to match. What the sim does shows on the stack's timeline, and DBCanvas keeps a copy of every finished run. See [Performance Sim](docs/STACKS.md#application-simulators) and [`dbcanvas perfsim`](docs/CLI.md#performance-tests-dbcanvas-perfsim).
</details>

<details>
<summary><b>Data Generator: fourteen scenarios, run modes, proxies and Valkey</b></summary>

Fourteen **scenarios** create a schema and fill it under their own rules, with checks and sample queries: starter, ecommerce, hr, library, blog, helpdesk, restaurant, bank, hotel, iot, airline, school, hospital and logistics, at a scale up to 1,000. More generators keep people and places consistent within a row and cover patterns, weighted lists, prices, time series, ranges, arrays and geometry, with computed columns, a foreign key's spread over its parents and self-references as trees. Several tables fill at once in foreign-key order, and templates export and import as YAML. Run modes add a rate limit, trickle, until a size, truncate first, churn, bulk loads with `COPY` and `LOAD DATA`, and writing rows to a SQL, CSV or NDJSON file. It writes through proxies (ProxySQL, HAProxy, PgBouncer, MySQL Router), to operator clusters in K3D and to Valkey keys, and refuses a job aimed at a replica. `dbcanvas datagen` and `dbcanvas up --data NODE=SCENARIO` do the same from the command line. See [Data Generator](docs/DATA_GENERATOR.md#scenarios).
</details>

<details>
<summary><b>Vectors on Percona Server 9.7, and the DuckDB engine for MariaDB</b></summary>

Percona Server for MySQL 9.7.4-4 has HNSW vector indexes (a tech preview), and the tools now work with its `VECTOR` columns. **Benchmark** has a **Vector** workload: it loads clustered embeddings, builds the index, drives k-nearest-neighbour searches with an optional share of inserts, says whether the searches used the index and measures recall@k against exact search, with the dimensions, metric, *k* and `innodb_hnsw_ef_search` to set. The **Data Generator** fills a MySQL `VECTOR(N)` column with `TO_VECTOR()` values of the column's own dimension. The **Database Explorer** shows a vector as `[0.1,0.2,0.3]` instead of raw bytes, and edits it as that text. MariaDB, MariaDB Replication and MariaDB Galera have a **DuckDB engine** option, which installs mariadb.org's DuckDB storage engine plugin at the server's exact version (MariaDB 11.4.13, 11.8.9, 12.3.3, 13.0.2, 13.1.1 and later in each series) and checks that it loaded; `duckdb=true` in a compose entry. See [Benchmark](docs/BENCHMARK.md#vector-search) and [MySQL (Community) and MariaDB](docs/STACKS.md#mysql-community-and-mariadb).
</details>

<details>
<summary><b>Two DBCanvas panes side by side, and a page comes back as it was left</b></summary>

The top bar's **Split** button, ⌘K, or a Shift- or Alt-click on a page in the rail or a Diagnose tab opens a second DBCanvas beside the first, with its own pages, address and history: the same stack or capture in both, or two different ones, and neither follows the other. The line between them drags and takes the arrow keys, and a reload keeps the split. Going to another page and back now returns to the address it was left at, the open stack included.
</details>

<details>
<summary><b>A node leads to its tools, and a crash to its core</b></summary>

A running database node has **Work with it** in its menu and panel: Query in Explorer, Generate data, Benchmark and Run queries in parallel, each opening the tool on that node; ⌘K offers the same. Pages whose lists follow what is running read them again when they come back on screen. A database that restarts on its own goes on the stack's timeline and is notified. **Analyse a core from one of your nodes** lists the cores a MySQL-family node has written and brings one, with mysqld and its libraries, to an analysis client, and MySQL-family nodes have a **Keep core dumps** setting. See [Core Dump Analyzer](docs/CORE_DUMP_ANALYZER.md).
</details>

<details>
<summary><b>Smaller changes</b></summary>

New Percona Server, PXC and MySQL Community nodes and clusters, All-in-One PXC instances and the Linux Client's MySQL client start on 8.4, the LTS series. The Explorer draws EXPLAIN as a tree in the Explain tab, one plan per statement, reads MySQL 9's wrapped FORMAT=JSON and MongoDB plans, keeps undo working after add and delete, and reads MongoDB filters typed in the editor again. Canvas connections go round the cards they do not join. Everything clickable shows the hand cursor. Terminals have a text size (the **T** in a terminal window's bar), shared by every terminal and Cluster Cadet. Cluster Cadet's skill map says each module's state in words, a module's levels and documentation are a right-click away, a new lab starts with clean terminals, and a failed gate always leads to something to do. In the stack header Destroy sits left of Validate, a lifetime can be shortened, and Stop asks first. Log Summary, Stalk Summary and FTDC readings of idle and new systems no longer raise faults that are not there. The version catalog is refreshed for both architectures, with Percona Server and PXC 9.7.4-4 and the latest Percona PostgreSQL releases.
</details>

## 0.1.3

<details open>
<summary><b>Cluster Cadet: learn Kubernetes on a real cluster</b></summary>

Cluster Cadet is a new application node that teaches Kubernetes skill by skill on a Kubeadm Cluster. A skill map covers three tracks, Cluster Operator, App Builder and Cluster Guardian, each skill at Basic, Intermediate and Advanced level: concept cards with step-by-step animations, commands memorized by typing them, a guided lab on the real cluster, and a gate (recall, scenario questions, a timed lab without hints) before what depends on it unlocks. Mastered skills come back as spaced reviews, and a lab can be reset to its base or the cluster repaired. Progress is kept in DBCanvas's data folder, so the stack can be destroyed and deployed again without losing it. Start from the Kubernetes (kubeadm) + Cluster Cadet template. See [Cluster Cadet](docs/STACKS.md#application-simulators).
</details>

<details>
<summary><b>Cluster Cadet: Friday rush and Story mode</b></summary>

A Friday rush is a timed run of tickets drawn from a whole track, one at a time with no hints or checks; each ticket is checked when it is submitted, and every result is in the debrief. Story mode sits beside the course: Dead Reckoning, a story in three books, sends you through 34 sites on the cluster with questions, mail, storms, an evidence board and a finale against the clock. The story can be started over without touching the course. Terminals in the page stretch, fill the page or undock into a window. dbcanvas cadet validate, new-lab and selftest help whoever writes content packs. See [Cluster Cadet content](docs/STACKS.md#cluster-cadet-content-dbcanvas-cadet).
</details>

<details>
<summary><b>Connect a service by drawing a line</b></summary>

A line drawn between a service (PMM, Orchestrator, Keycloak, Samba AD, the Intranet as an LDAP directory, OpenBao, a Repository, SeaweedFS or Ceph) and a cluster or node that can use it, from either end, connects them. While dragging, what can take the connection is outlined and a label at the pointer says what it would do, or why a card cannot take it. Dropping opens a box with what DBCanvas sets up for it at deploy, the choices that go with it (Kerberos with LDAP, WAL encryption with OpenBao) and what else it changes; Apply fills in the same setting as the settings panel and opens the panel on it. A line onto an existing connection offers Disconnect. **Connect to** in a node's or cluster's right-click menu lists the same services and opens the same box, without dragging. Every service that a cluster's or node's settings can name now takes a line, on every cluster and node type that has the setting. See [Connect by dragging](docs/STACKS.md#the-canvas).
</details>

<details>
<summary><b>The stack canvas: clusters side by side, and a side panel with named actions</b></summary>

A lane whose clusters would stand taller than a window now sets them side by side, so a stack with two or three clusters opens at full size instead of shrunk to fit their height, and the canvas fits again when the side panel opens or changes width. A member card names its role in full (**Galera node**, **RS member**). The side panel opens on a node's settings or, for a deployed one, its live figures. Its header carries the node's name and state, then the actions by name (**Console**, **Files**, **Restart**) with the rest under **More**, grouped, with Delete last. A deployed node's manager is the **Manage** tab; **Connections** is a tab of its own, and only there does the canvas fade what the selection does not touch. Architecture and Runs on are under **Platform**, after the node's own settings. A setting that cannot change while the node is deployed is drawn as fixed and says so. The panel keeps one width across its tabs; Activity opens wider, over the canvas. The pill under the canvas has a labelled **Add** and, in Table view, only what applies there. Canvas or Table is remembered per stack. See [The canvas](docs/STACKS.md#the-canvas).
</details>

<details>
<summary><b>⌘K runs commands, and Destroy, Share and notifications say more</b></summary>

⌘K now runs commands as well as opening things: **Deploy**, **Validate**, **Add a node**, **Health and history**, **Destroy…**, Table or Canvas and **Fit** for the stack on screen, and **New stack**, the theme, **Share a live session**, **Keyboard shortcuts** and **What's new** anywhere. Results are grouped (Commands, Go to, Stacks, Nodes, Templates), and while the lists load the palette says so instead of "No matches". **Destroy…** opens a dialog that names the stack and how many nodes it removes. **Share**, when shared sessions are off, offers to turn them on in place. The bell keeps one entry per deploy: the result takes the place of "Deployment started". Until a stack's state is known, the Stacks page and the Deploy button show that they are loading rather than a count of zero or an action.
</details>

<details>
<summary><b>A console on a node while it is still being set up</b></summary>

**Console** is offered as soon as a node's container is running, not only once the node is: while packages are being installed and the server configured, and after a set-up that failed, when a shell in the container is where the reason is. It is in the node's side panel, its right-click menu, the Table view, a terminal's **New console** list and on each row of the **Deployment** panel, with the **docker exec command** beside it. The set-up may restart or replace the container, which closes the console. Nodes whose image has no shell never offer one: Stock Sim, Performance Sim, Pager Panic, Cluster Cadet and MClusterAdmin, which no longer shows Console, Files, Upload files or the docker exec command.
</details>

<details>
<summary><b>Clearer states on every page</b></summary>

A button that cannot be used says why when pointed at ("Pick a connection first", "Nothing has changed"). Pages with nothing to show yet name the next step and link to it: Core dump, Operator debugger, Kubernetes states, Data Generator and Sample Client Code; controls with nothing to act on stay hidden until there is. Diagnose, Settings and API use one tab style; the Diagnose breadcrumb names the open tab, and the Kubernetes tools are a named group in its tab strip. Every setting under Administration has a Save button. The Database Explorer's tree draws engine names as headings, points its arrows one way per state and explains the star. A field given a width or a height now has it, which fixes clipped selects in the Files window and over-wide number fields; Query Runner's **Count (0=∞)** is **Runs**. Health & history opens under the top bar and names each chart's unit beside its title. Red **Delete node** and **Delete cluster** buttons inside the settings forms are gone: Delete is in the panel's header and the right-click menu.
</details>

<details>
<summary><b>MariaDB 13, and new nodes start on the newest series</b></summary>

MariaDB 13.0, 13.1 and 13.2 join the version picker. A new node or cluster now starts on the newest series it can install: Percona Server, PXC and MySQL Community 9.7, MariaDB 13.2, Percona Server for MongoDB 8.3 (MongoDB Community 8.2), PostgreSQL 19 (repmgr 18), ProxySQL 3 from Percona, and MySQL 9.7 and psql 19 on the Linux Client. When a chosen series is not on the image, the picker falls back to the newest one there instead of the oldest. The version catalogue is refreshed for both architectures.
</details>

<details>
<summary><b>reval-summary on Valkey servers and the Linux Client</b></summary>

A Valkey node, a Valkey Cluster or Valkey Sentinel, and the Linux Client can install [reval-summary](https://github.com/nam255199/reval-summary), a summary and health check for Valkey and Redis OSS that prints a text report and writes an HTML one with findings and recommendations. **Install reval-summary** is under **Valkey tools** in the node's or cluster's settings; on a cluster it installs on every member, once each server is running. It is the script as it is at the project's latest GitHub release tag, in `/usr/local/bin`. On a Valkey server it reads the running server; the Linux Client has no `valkey-cli` of its own, so there it builds the reports from a collected directory (`reval-summary --from-dir DIR`). From the command line: `dbcanvas up lab --node 'valkey-sentinel:3,opt.installRevalSummary=true'`. See [Valkey](docs/STACKS.md#valkey).
</details>

<details>
<summary><b>dbcanvas kinds lists every kind's opt. fields</b></summary>

`dbcanvas kinds` now lists, under each kind, the fields `opt.FIELD=VALUE` sets on it and, for a cluster, the fields `member.FIELD=VALUE` sets on every member. `dbcanvas kinds KIND` prints one kind with what each field does, its type, its accepted values and its default: `dbcanvas kinds ps` shows `opt.installInnodump` and `opt.installBinlogsum`, so `dbcanvas up lab --node 'ps,version=9.7,opt.installInnodump=true,opt.installBinlogsum=true'` can be written without opening the browser. `--json` and `GET /api/stacks/compose/kinds` carry the same lists as `opt` and `memberOpt`. See [Compose entries](docs/CLI.md#compose-entries).
</details>

<details>
<summary><b>Removed: Support Sim, pgvector Support Sim and Ledger Sim, and their templates</b></summary>

The Support Sim, pgvector Support Sim and Ledger Sim node types are removed. The PostgreSQL + pgvector and PSMDB Vector Search templates, built around them, are removed too, and two templates take their place: Kubernetes — Percona Operator for PostgreSQL and Kubernetes — Percona Operator for MongoDB, each a k3s cluster running the operator with a PMM server monitoring it. The pgvector and Vector search options on PostgreSQL and PSMDB nodes are unchanged. Stock Market Sim, Performance Sim, Pager Panic and Cluster Cadet nodes have no shell: their menu opens their pages and starts, stops and restarts them, without Console, Files or Upload files.
</details>

<details>
<summary><b>Smaller changes</b></summary>

Performance Sim's Delayed replica and Single-threaded applier stressors now work on MariaDB, which needs both replica threads stopped to change them, and a MariaDB applier waiting for a backup lock shows as waiting for the global read lock. The read_only option file on MariaDB replicas is no longer world-writable, which MariaDB ignored. DBCanvas unpacks its bundled files again whenever they change, not only on a new version. A copy onto a node (a drop on its card, or **Upload files…**) shows as a small card in the corner instead of a window: the file's name and where it goes, its progress with Cancel, then **Show in Files**; a finished copy's card goes by itself. While a stack deploys, nodes and clusters can no longer be added or removed from the canvas's right-click menus, a template or a cluster's +/−: the canvas says the change waits until the deploy finishes, where it used to make a change the stack could not save. `dbcanvas rm` and `dbcanvas down` take `--id ID` to name a stack by its ID alone, never by a name. A stack's lifetime can be any duration from 30 minutes to 30 days, such as `6h`, `90m` or `3d`: **Custom…** in the new-stack dialog and in the lifetime chip's menu, `--ttl`, a stack file's `ttl:` and a token's `--max-ttl` all take one. `DBCANVAS_DATA` can be a folder at any depth: when its path is too long for the control socket, the socket is in `/tmp/dbcanvas-<uid>/`, and when it is too long for Lima's sockets, VM nodes are kept in `~/.dbcanvas-lima/<hash>`. Disk rate limits, and Performance Sim's disk and IOPS caps, now work when Docker runs in a virtual machine, as on macOS: the disk behind Docker's data root is looked up on the Docker host. See [`dbcanvas down STACK` and `dbcanvas rm STACK`](docs/CLI.md#dbcanvas-down-stack-and-dbcanvas-rm-stack).
</details>

<details>
<summary><b>PSMDB Replica Set and Sharded: LDAP, Kerberos, Keycloak and OpenBao</b></summary>

A PSMDB Replica Set and a PSMDB Sharded cluster take the standalone PSMDB node's directory sign-in. **Integrate with LDAP** (the Intranet's OpenLDAP or a Samba AD DC) and **Kerberos (GSSAPI) single sign-on** (Samba AD DC) are in the cluster's **Security** section and apply to every member, and to the mongos router of a sharded cluster. The settings are written before the members first start, and with Kerberos each member gets its own `mongodb/<host>` keytab. A line drawn from the cluster to the Intranet or Samba AD sets the same thing, and `ldap` and `kerberos` work on the `psmrs` and `psmdb` compose kinds. Each member's **Directory Login** tab shows where to create the `$external` user and how to log in. **Keycloak OIDC authentication (MONGODB-OIDC)** is in the same section, with the standalone node's fields: every member and mongos trusts the Keycloak realm, the deploy creates the realm, client, groups and sample users, and each member's **Keycloak SSO** tab shows the login command. It takes a line drawn to Keycloak and is the `oidc` link of both compose kinds; as on the standalone node it is not combined with LDAP or Kerberos. With **Authorize by group claim** off, on a cluster or a standalone node, the sample `$external` users are now created with their roles and matched by the token's email; and `oidc` on the `psm` compose kind now authorizes by group claim, as a node added in the designer does (`opt.oidcUseAuthClaim=false` for user names). A `keycloak` compose entry now has **Use Intranet CA SSL** on, as a Keycloak node added in the designer does (`opt.generateCert=false` turns it off), and the **Replication** summary of a composed MongoDB, PostgreSQL or Valkey cluster no longer names GTID. **Encrypt with OpenBao** is in the same section as well: every mongod member (not mongos) gets `security.vault` with a KV mount and key of its own before it first starts, and its **Encryption** tab shows the details. It takes a line drawn to OpenBao and is the `vault` link of both compose kinds. See [Sign in with a directory or single sign-on](docs/STACKS.md#sign-in-with-a-directory-or-single-sign-on) and [Encrypt data at rest with OpenBao](docs/STACKS.md#encrypt-data-at-rest-with-openbao).
</details>

## 0.1.2

<details>
<summary><b>A new look: one theme in Dark and Light</b></summary>

DBCanvas has one theme, Canvas, in Dark (the default) and Light, or System to follow your computer's setting. Status colours mean the same thing on every page, node tiles carry their product's colours, and the type is Geist and Geist Mono, which ship with DBCanvas so a lab with no internet access looks the same. Change it in Settings › Preferences or from your avatar's menu. See [Settings](docs/STACKS.md#settings).
</details>

<details>
<summary><b>One workspace: the icon rail, and Stacks as the home page</b></summary>

Every page opens from an icon rail on the left: Stacks, Database Explorer, Data tools, Diagnose, Scratchboard and Kanban, with API and Settings at the bottom. DBCanvas opens on Stacks, which lists every stack with its state, last hour of load and time left, what needs attention, recent activity and this machine's CPU, memory and disk; each row's button is the one action that fits (Open, Investigate, Deploy, Extend). ⌘K finds any page, stack, node or template, and a stack or a selected node has its own address to share or bookmark. A page you leave keeps its state. Press ? for the keyboard shortcuts. See [The workspace](docs/STACKS.md#the-workspace).
</details>

<details>
<summary><b>The stack canvas arranges itself in role lanes</b></summary>

A stack's canvas lays itself out by role, in lanes from Access & Infra to Observability, with each cluster one block whose members are rows. Nothing overlaps, and Tidy layout puts everything back in order. Only real relationships are lines, and once the stack deploys each line shows waiting, configuring, ready or failed; implied ones, such as the Intranet's DNS and CA or PMM monitoring, are badges. Dragging a line from a cluster onto a service sets the matching setting. The add menu suggests what the stack is missing and picks a database as engine, topology and distribution. Everything about the selection is in one side panel, and Kubernetes frames list their database pods by health. See [The canvas](docs/STACKS.md#the-canvas).
</details>

<details>
<summary><b>Windows and tabs for consoles, files and web pages</b></summary>

Terminals, file managers, node web pages and VNC desktops open in windows inside the page. Drag, resize from any edge, snap to a half or fill the page, or minimise to a pill. Consoles share a window as tabs: drag to reorder, drag out for a window of its own, Split for two side by side, New console for another session. A window belongs to the stack it was opened on and comes back as you left it, and the top bar's Open windows list finds every one. Copying files onto a node shows its progress in a window, and Upload files… sits beside Files in the node menu. See [Working windows](docs/STACKS.md#working-windows).
</details>

<details>
<summary><b>Diagnose is one page, with a tab per tool</b></summary>

Logs, pt-stalk, FTDC, Packets, Core dump, Kubernetes, Cluster dump and Operator debugger are tabs of one Diagnose page, each at its own address (#diagnose/logs) and each keeping its work while another is shown. It opens on the tab you used last. A tab that cannot read the node you are working on is greyed with the reason, and still opens for an uploaded file. See [The workspace](docs/STACKS.md#the-workspace).
</details>

<details>
<summary><b>One node picker, Investigate, and links that open a tool on a node</b></summary>

Every tool picks its target with the same picker, and the node you pick last in any of them is where the others start. Investigate, in a node's menu and its Properties header, opens Logs, Activity, pt-stalk, Packets or FTDC with that node already picked, and each result offers the next step. Any tool's address takes ?target=<stack>/<node>, so a link opens it on that node. See [The node you are working on](docs/STACKS.md#the-node-you-are-working-on).
</details>

<details>
<summary><b>Benchmark and Query Runner keep their runs, and run through proxies</b></summary>

Finished runs are kept across reloads and restarts, the 200 newest, with the stack and server they ran on, and the list can be narrowed to one stack. Tick two runs to compare them figure by figure, with what got better or worse; Benchmark also draws each run's throughput second by second, and both runs on one chart. Both tools can now target an HAProxy, ProxySQL, PgBouncer or MySQL Router in front of a MySQL or PostgreSQL cluster, so the load goes through the proxy the way an application's would. See [Benchmark](docs/BENCHMARK.md) and [Query Runner](docs/QUERY_RUNNER.md).
</details>

<details>
<summary><b>Kanban cards link what they are about, and New repro board</b></summary>

A card can link up to eight stacks, nodes, packet captures or kept Scratchboard boards. Each shows as a chip that opens it, and keeps its name after what it named is gone. A stack's ⋯ menu on the Stacks page has New repro board: a board named after the stack with To do, Doing and Done, and a first card that links the stack. See [Kanban](docs/KANBAN.md).
</details>

<details>
<summary><b>Scratchboard: paste opens the card that reads it</b></summary>

Paste or drop text on a board and it opens in the card that reads it: a certificate in the TLS Inspector, an EXPLAIN in the EXPLAIN reader. When it could be several things the board asks which. ⌘K finds every card by name and opens a new one, and the Database Explorer's Explain tab has Read it in Scratchboard. See [Scratchboard](docs/STACKS.md#scratchboard).
</details>

<details>
<summary><b>The terminal follows the theme</b></summary>

Terminals are light in Light and dark in Dark, with colours tuned for each so yellow and white stay readable on a light background. Settings › Preferences › Terminal keeps them always dark instead. File managers and web pages follow the theme too. See [Working windows](docs/STACKS.md#working-windows).
</details>

<details>
<summary><b>Settings: Preferences and Administration</b></summary>

Settings has two tabs. Preferences are your own and follow you to another browser: theme, terminal colours, tooltips, times in local time or UTC, and how nodes are added. Administration is what the installation allows: shared sessions, API token lifetime, uploads, writes to internal databases, stack history and alerts. #settings/preferences and #settings/administration open each. See [Settings](docs/STACKS.md#settings).
</details>

<details>
<summary><b>PMM serves an Intranet-CA certificate by default, in compose too</b></summary>

A new PMM 3 node's HTTPS is signed by the Intranet CA, which every node and the stack's desktop browser trust, so Open in VNC Browser › PMM (HTTPS) opens without a certificate warning. This holds on the canvas, through the design API and in compose (dbcanvas up --node pmm, stack files, POST /api/stacks/compose). The cert option is still accepted. "options": {"generateCert": false}, or opt.generateCert=false on one line, keeps PMM's own self-signed certificate. A PMM that is already deployed keeps the certificate it was built with. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Pager Panic: 52 new tickets, add-ons and VM clusters</b></summary>

Pager Panic's Kubernetes bank grows from 32 to 84 tickets, in six new categories with their own medals: Releases, Config & Security, Observability, Hardening, Workload Security, and Supply Chain & Runtime. Application teams ask for CronJobs and parallel Jobs, init containers, autoscaling, canary and blue/green releases, paused rollouts, Kustomize overlays, Helm installs and rollbacks, Ingress routing and TLS, probes, the Downward API, security contexts and NetworkPolicies. Security reviews ask for API server audit logging, Secrets encrypted at rest, a locked-down kubelet, least-privilege RBAC, short-lived tokens, AppArmor and seccomp profiles, Pod Security, image scanning with Trivy, image digests, an approved-registry admission policy, and finding a shell in Falco's alerts. The systems check installs the add-ons the tickets need (metrics-server, ingress-nginx, and Falco on VM clusters) and checks which nodes have AppArmor and seccomp; a ticket the cluster cannot run is not offered and says why. Helm and Trivy are downloaded on the node by the ticket that uses them, pinned by checksum. Pager Panic also runs on Kubeadm clusters whose nodes are VMs; the AppArmor, Falco and kube-bench tickets need that. See [App Simulators](docs/STACKS.md).
</details>

<details>
<summary><b>Removed: the Desktop and Classic layouts, the Dashboard, Look and the page limit</b></summary>

The icon rail replaces both the Desktop layout (taskbar, Menu and desktop icons) and the Classic layout (sidebar and tab strip). The Dashboard page is gone; the Stacks page shows what it did. The Look setting (Glass, Modern, Industrial, Editorial, Soft) is gone with the one theme, and so is the limit on open pages and its notice, since a page you leave now keeps its state without staying open. See [The workspace](docs/STACKS.md#the-workspace).
</details>

<details>
<summary><b>Smaller changes</b></summary>

Every built-in template except Kubernetes (kubeadm) + Pager Panic now includes a PMM server monitoring its databases, and PXC + ProxySQL + PMM is now PXC + ProxySQL + PerfSim (id builtin:pxc-proxysql-perfsim), with the Performance Sim linked to the cluster. The bell says Deployment complete or Deployment failed when a deploy ends, and the Health Timeline shows each deploy among the failovers and alerts. The Data Generator offers a sample schema on an empty node, and its email addresses and URLs are on made-up hosts under example.com, .net, .org and .edu. An address that names no page opens a not-found page. dbcanvas passwords shows the PMM admin password PMM 3 servers get. The version catalogue has PMM 3.11.0 and refreshed Percona PostgreSQL, k3s and Kubernetes builds; PG operator 3.1.1, which cannot be installed, is no longer offered. A MongoDB instance in an All in One node now uses MONGODB_ADMIN_PASSWORD, as every other MongoDB node does, instead of the MySQL admin password: redeploy one deployed before 0.1.2 so the Database Explorer and the other tools can sign in to it.
</details>

## 0.1.1

<details open>
<summary><b>Nodes as virtual machines, with Lima</b></summary>

A node can now run as a virtual machine instead of a container: Runs on in the editor, runtime: vm in a stack file, runtime=vm with dbcanvas up --node, or "runtime":"vm" through the API. A VM has its own kernel, systemd and SELinux or AppArmor, and joins the stack network through the Intranet like any container. Percona XtraDB Cluster, Percona Server, MySQL Community, InnoDB Cluster, MariaDB, PostgreSQL, Patroni, repmgr, Spock, pgstream, PSMDB, ProxySQL, HAProxy, PgBouncer, Orchestrator, Valkey, OpenBao, Samba AD, All in One, the Linux Client and Kubeadm clusters can run this way. The machine's own architecture runs natively; the other runs under QEMU emulation, slowly. Lima (limactl) must be installed. See [Nodes as virtual machines](docs/VM_NODES.md).
</details>

<details>
<summary><b>VM nodes: SELinux, network conditions, sizes and restarts</b></summary>

Each VM node picks its SELinux mode. CPUs and memory size the VM when it is created, and network conditions (latency, jitter, loss, a bandwidth cap) apply on its link to the stack network, Oracle Linux included. Validation reports a missing QEMU for an emulated architecture, and warns when the VMs would need more memory than the machine has. VMs of a running stack start again after the machine or DBCanvas restarts, and their services keep their own stop timeouts. The node menu copies a limactl shell command for a VM. See [Nodes as virtual machines](docs/VM_NODES.md).
</details>

<details>
<summary><b>Performance Sim: idle connections</b></summary>

Performance Sim has an Idle connections stressor for MySQL, PostgreSQL, MongoDB and Valkey: it opens a number of connections (20 by default) that sit there doing nothing, the way an application's idle pool does.
</details>

<details>
<summary><b>Operator Summary reads the current collector's logs</b></summary>

pt-k8s-debug-collector now keeps one log per container instead of one per pod. Operator Summary reads both layouts: each pod row shows the tail of its failing container, or of the one the pod is named after, and says which; the operator panel reads the operator's own container rather than its sidecars; and Log Summary gets one source per container. See [Operator Summary](docs/OPERATOR_SUMMARY.md).
</details>

<details>
<summary><b>Database containers get 120 seconds to stop</b></summary>

A stop, restart or redeploy gives a database container 120 seconds to shut down instead of Docker's 10, so a PXC member or a busy server finishes its own shutdown instead of being killed and recovering at the next start.
</details>

<details>
<summary><b>PMM: password policy and ProxySQL</b></summary>

PMM 3 refuses an admin password without upper and lower case, a digit and a symbol, which made PMM fail to install; DBCanvas now generates one that meets the policy. PMM also registers the ProxySQL nodes it monitors when PMM comes up after them.
</details>

<details>
<summary><b>Core Dump Analyzer and the Linux Client</b></summary>

Core Dump Analyzer resolves a crash against a flat directory of libraries copied from the server, not only a tree laid out like the root filesystem, so a VM node's core no longer shows ??. The Linux Client used for core-dump analysis runs in a container: a VM cannot share the dump folder. See [Core Dump Analyzer](docs/CORE_DUMP_ANALYZER.md).
</details>

<details>
<summary><b>Read-only tokens no longer open terminals</b></summary>

A node's terminal, the Operator Debugger and gdb are interactive sockets that open with a GET but hand over a shell, so they now need a token with write scope, as they already did for shared-session guests. See [HTTP API](docs/API.md).
</details>

<details>
<summary><b>Smaller fixes</b></summary>

Start links from dbcanvas open last 3 minutes. Database Explorer reaches a cluster through ProxySQL as the application user. Packet Inspector captures on a VM node's stack link. OpenBao unseals at every start, MariaDB starts at boot on Oracle Linux, pbm-agent stays off until backups are configured, and InnoDB Cluster defaults to the newest LTS repository. Kubernetes States samples CloudNativePG, Crunchy and OpenEverest resources. The version catalogue is refreshed, and PGDG on Oracle Linux 9 offers every release again.
</details>

<details>
<summary><b>XtraBackup backups of encrypted MySQL servers</b></summary>

Percona Server, PXC and MySQL servers encrypted with a keyring file or OpenBao can now be backed up with XtraBackup. A backup carries its tablespace keys under a transition key DBCanvas keeps, sealed with the stack's other secrets, never in the bucket; an incremental uses its base's. A restore writes a new master key into each restored member's own keyring, so a replica restored from the primary's backup, or a PXC member from another's, needs nobody else's keyring. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Encrypt binary logs, redo and undo logs, and temporary tablespaces</b></summary>

With a keyring file or OpenBao, a Percona Server, PXC or MySQL server can also encrypt its binary and relay logs (binlog_encryption, 8.0.14 and later), its InnoDB redo and undo logs, and, on Percona Server and PXC, its temporary tablespaces. The options are set before the server first starts and checked at deploy. Binary log encryption is not offered together with XtraBackup point-in-time restore, whose replay cannot read an encrypted binary log. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>The Encryption tab rotates the master key and downloads the keyring file</b></summary>

A running encrypted MySQL-family server's Encryption tab shows its keyring as it is now: the keyring file's size, owner and last write, the keys it holds, the encrypted tablespaces, the encryption variables and the last master-key rotation. Rotate master key rotates the InnoDB master key (and the binary log one with binary log encryption on) on that server; Download keyring file saves a copy of a keyring file. PXC members get the Encryption tab too. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Keyring file encryption for Percona Server, PXC and MySQL</b></summary>

Data-at-rest encryption with a keyring file on the server itself, as an alternative to OpenBao: on standalone Percona Server and MySQL nodes, and on the Percona Server replication, PXC and MySQL replication clusters. 8.4 and 9.7 use component_keyring_file, 5.7 and 8.0 the keyring_file plugin. The keyring is in place before the server first starts, and every cluster member has one of its own. default_table_encryption is now set only where the server has it (8.0.16 and later), for OpenBao too. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>The designer shows each node's problems as you edit</b></summary>

The designer asks the server to validate the stack after every change and shows each node's or cluster's errors and warnings at the top of its form, with a red dot on the canvas for anything that has an error. The rules are the server's, so the form and a deploy say the same thing. Which release has which MySQL option comes from one table, also at GET /api/catalog/mysql-features.
</details>

<details>
<summary><b>PostgreSQL 19, from Percona and PGDG</b></summary>

The version catalogue lists PostgreSQL 19 for Percona (ppg-19) and PGDG (no EL8 build), with pg_tde, pg_oidc_validator, the psql client and HAProxy for it. PGDG publishes repmgr up to PostgreSQL 18, so repmgr stays at 18; Spock stays at 15 to 18.
</details>

<details>
<summary><b>Installing on macOS, and checking a download</b></summary>

The install steps say how to clear the quarantine flag macOS puts on a binary downloaded in a browser, or how to download it with curl instead. Getting started shows how to check a download against dbcanvas-checksums.txt and its Sigstore signature. See [Getting started](docs/GETTING_STARTED.md).
</details>

<details>
<summary><b>For contributors: shellcheck, container tests and make e2e</b></summary>

Every shell script embedded in the app goes through shellcheck in go test. make test-container runs the keyring scripts against real Percona Server binaries in throwaway containers, and CI runs them in a job of their own. make e2e MATRIX=keyring builds the binary, deploys the stacks a matrix in scripts/e2e describes, runs its checks and removes them, in an instance of its own that leaves your DBCanvas alone. See [Architecture](docs/ARCHITECTURE.md).
</details>

## 0.1.0

<details>
<summary><b>One dbcanvas binary, nothing else to install</b></summary>

DBCanvas is now a single dbcanvas program for macOS and Linux that drives the Docker you already have; there is no container, compose file or checkout to install. A command that needs it starts it in the background when it is not running, and returns the prompt at once. It listens on 127.0.0.1 only, stops by itself once it has been idle for ten minutes with nothing deployed, and switches to a replaced binary once no deploy is running and no tab is open. dbcanvas stop stops it; nothing is installed as a system service. See [Getting started](docs/GETTING_STARTED.md).
</details>

<details>
<summary><b>Signing in with a one-time start link</b></summary>

There are no accounts any more: whoever runs dbcanvas owns it. dbcanvas open opens the browser through a one-time start link, which sets a session cookie; the port refuses everything without a credential, so another user on the same host cannot use it. On a server with no browser (no display, or an SSH session) it prints the SSH tunnel to make from your own computer and the link to open there, and on publicUrl too when one is set. API tokens stay, created with dbcanvas token create or on the API page, and shared sessions still let guests join a stack. See [Security](docs/SECURITY.md).
</details>

<details>
<summary><b>Everything in ~/.dbcanvas</b></summary>

The database, the encryption key, settings, downloaded tools and the files the binary unpacks live in ~/.dbcanvas (DBCANVAS_DATA moves it). config.yaml there takes the settings that used to be in .env: port, publicUrl, dockerSocket, platform, imageRegistry, networkRange, and anything else under env:. The version catalogue is built into the binary; dbcanvas versions update downloads a newer one, only when asked, and dbcanvas versions reset goes back. See [Configuration](docs/CONFIGURATION.md).
</details>

<details>
<summary><b>Stacks from the command line: stack files, up, down, rm</b></summary>

dbcanvas ls lists stacks, dbcanvas export writes one as a YAML stack file, and dbcanvas up -f applies a stack file and deploys it, as the canvas would. dbcanvas down and dbcanvas rm take a stack down or remove it. A stack file names its nodes or a design, its TTL and labels, and optionally the platform its database nodes run as. See [The dbcanvas command](docs/CLI.md).
</details>

<details>
<summary><b>Choose each node's architecture</b></summary>

The default architecture is the Docker host's own, detected at start. Each database node can be set to amd64 or arm64 on the canvas or in a stack file (dbcanvas up --platform), with a note when it runs under emulation; each architecture reads its own version catalogue. K3D and Kubeadm clusters always run natively, and PMM 3 runs arm64 from 3.10.0. See [Configuration](docs/CONFIGURATION.md).
</details>

<details>
<summary><b>Node passwords are generated and sealed</b></summary>

The passwords the nodes' accounts use (APP_PASSWORD, PMM_ADMIN_PASSWORD, VNC_PASSWORD and the rest) are generated on first run and kept encrypted in the database instead of an example file. dbcanvas passwords shows them, and a value set under env: in config.yaml takes precedence. dbcanvas rotate-key re-encrypts the database under a new key. See [Configuration](docs/CONFIGURATION.md).
</details>

<details>
<summary><b>Each stack network is a free /24</b></summary>

A stack's network is now a /24 DBCanvas finds free when it creates it, instead of a range Docker hands out from its few default pools, which run out on a host many people share. It avoids every Docker network, Docker's own pools, the host's interfaces and routes, and the Kubernetes ranges; networkRange in config.yaml limits where it looks. dbcanvas network check shows where the next one would go without creating anything. See [Configuration](docs/CONFIGURATION.md).
</details>

<details>
<summary><b>Scripts: compose on the command line, exec, cp and JSON</b></summary>

dbcanvas up NAME --node SPEC... --ttl 8h creates and deploys a stack from compose entries without a file. dbcanvas exec STACK NODE -- CMD runs a command in a node with the command's own output and exit status, and dbcanvas cp copies a file to or from a node. dbcanvas ls shows each stack's state from its nodes (running, deploying, failed, not deployed or expired) and how many are running. ls, status, up and exec take --json; dbcanvas kinds lists the compose kinds, and dbcanvas commands --json every command and flag this build accepts. Exit status 2 is a usage error and 3 a failed deploy. See [The dbcanvas command](docs/CLI.md).
</details>

<details>
<summary><b>Compose builds Kubernetes clusters with an operator</b></summary>

dbcanvas up NAME --node 'k3d:2,opt.k3dOperator=pxc' composes a K3D cluster of 1 to 3 k3s nodes running an operator, from the same defaults as the canvas. In any compose entry, opt.FIELD=VALUE sets a catalogued field on the node or on a cluster's frame, and member.FIELD=VALUE sets one on every member. A dry run lists the exact build each entry resolved to, with its OS and architecture. See [The dbcanvas command](docs/CLI.md).
</details>

<details>
<summary><b>Keycloak's admin console opens in the VNC Browser</b></summary>

Keycloak publishes no host port, so Open in VNC Browser now opens its admin console in Firefox on the stack's desktop, at the address its issuer is pinned to. The canvas menu, the stack folder window and the Keycloak panel offer it. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>DBCanvas opens on Database Stacks</b></summary>

The start link, an address with no page named, and the classic shell with every tab closed open the Database Stacks page instead of the Dashboard. A link that names a page still opens that page.
</details>

<details>
<summary><b>Every stack expires: 30 days at most</b></summary>

A stack's lifetime is 2 hours, 4 hours, 8 hours, 24 hours, 2 weeks or 30 days; none is kept forever. Extending a stack never takes its end further than 30 days from now. See [The dbcanvas command](docs/CLI.md).
</details>

<details>
<summary><b>dbcanvas doctor</b></summary>

dbcanvas doctor checks everything in one place: Docker and access to its socket, the architecture, the base images, both version catalogues, the data folder's permissions and free space, the encryption key, stack networks, k3d and the bundled files, with how to fix each problem it finds. See [The dbcanvas command](docs/CLI.md).
</details>

<details>
<summary><b>Nodes are reached through Docker on macOS too</b></summary>

Database connections, node web pages, VNC, the simulators and the K3D debugger reach stack nodes through the Docker API, so they work where the host cannot route to container addresses, as with Docker Desktop and Rancher Desktop on macOS.
</details>

<details>
<summary><b>Removed: the container install, accounts, dbcanvas-cli and Vagrant</b></summary>

0.1.0 starts with a new database in ~/.dbcanvas; nothing in a 0.0.x installation is read or changed. It drops the docker-compose installation, user accounts with their roles, approval and owners, sharing between accounts (published templates, shared Kanban boards and assignees), the separate dbcanvas-cli (its commands are in dbcanvas), and the Vagrant VM backend. Stacks can be carried over as stack files: export them from the 0.0.x installation and apply them with dbcanvas up -f.
</details>

## 0.0.30

<details>
<summary><b>Missing images are pulled at deploy</b></summary>

A deploy that needs one of DBCanvas's own images this host does not have pulls it from IMAGE_REGISTRY
(ghcr.io/jaimesicam by default, the registry make pull-images uses) instead of failing with a make target to run.
Validate says which images the deploy will pull, and one the registry cannot provide is an error with the registry's
reason; a pull that fails during the deploy is the node's error, naming what was tried. Nodes that need one image share
one pull, and a pulled image must be of the architecture asked for. IMAGE_REGISTRY=off turns the pulls off. See
[Configuration](docs/CONFIGURATION.md).
</details>

<details>
<summary><b>arm64 installations, published for both architectures</b></summary>

Each platform has its own version catalog (versions.yaml for amd64, versions-arm64.yaml for arm64), images.yaml keeps
both architectures' base images, and the OS pickers offer only this installation's. Every release image is now published
for amd64 and arm64, the demo applications under one multi-architecture tag, and make pull-images checks each pulled
image's architecture. The K3D diagnostics collector is built from percona-toolkit's source for both, so a capture runs
natively on Apple Silicon instead of emulated. CentOS 7 stays amd64 only. See [Configuration](docs/CONFIGURATION.md).
</details>

<details>
<summary><b>Pager Panic: pick a mode, then start</b></summary>

Choosing Arcade, Marathon or Practice shows that mode's rules; Practice adds the ticket list with category and
difficulty filters, and nothing starts until START (arrow keys and Enter work too). The systems check runs in the
background from the title screen, so START usually begins the shift at once; otherwise the check screen shows a progress
bar with each step's time, and the shift starts by itself when the check passes. A failed check stays on screen with the
failed step, to be checked again. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Pager Panic in a shared session</b></summary>

In a shared session the game's terminals open inside the game on every screen instead of as DBCanvas terminals. Whoever
has control types; everyone else watches a tab marked WATCHING. Anyone with control can open and close terminals for
everyone, a player without control is told to ask for it, and a game page that reloads gets its open terminals back. See
[Shared sessions](docs/SHARED_SESSIONS.md).
</details>

<details>
<summary><b>Settings: preferences save again, and say whom they affect</b></summary>

The Appearance and Workspace options (theme, look, tooltips, terminal, terminal stacking, deployment, adding nodes,
Scratchboard) save again. Every setting is marked Only you, saved to your account, or Everyone, instance-wide and
changed only by an administrator. Every account, guests included, now has its own Appearance and Workspace tabs; the
security groups' Settings feature, renamed Installation settings, decides only whether the Access & security and System
tabs show.
</details>

<details>
<summary><b>Log Summary: MongoDB slow queries and the PRIMARY on the timeline</b></summary>

A slow query digest for MongoDB groups slow-query lines by query shape and ranks them by total time, CPU, count, slowest
run, documents examined per document returned or bytes read, with p95, a severity and its reasons, the plans and a link
to when the shape ran. On the cluster timeline every stripe names its state, the PRIMARY is outlined, and each stretch a
member was PRIMARY is shaded across its lane, so a failover shows as the shading moving. See [Log
Summary](docs/LOG_SUMMARY.md).
</details>

<details>
<summary><b>Performance Sim: many tables at once</b></summary>

A Many tables section creates a set of small tables (1,000 tables of 10 rows by default) in a database of its own and
drops them, as one statement or one table at a time. Both run as jobs with progress and Cancel, shaded on the timeline
and written to the event log, so their effect on latency shows on the charts. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Smaller changes</b></summary>

The Oracle Linux, Debian and Ubuntu base images and the Kubeadm node install sudo. The version catalog adds Percona
Server 8.4.11 and 9.7.2, PSMDB 8.0.38, PostgreSQL 18.7 and the Percona Server operator 1.3.0. A refused Docker call
reports Docker's message, not only its status. make adopt-images covers every demo application and the Kubeadm node.
Pager Panic's sound is on unless the player turned it off.
</details>

## 0.0.29

<details open>
<summary><b>Pager Panic — an on-call game on a Kubeadm Cluster</b></summary>

A Pager Panic node is a game played against a Kubeadm Cluster on the canvas. After a systems check, tickets arrive over a
60-minute shift, each with a timer: incidents such as a stopped kubelet or a Service with no endpoints, and requests such
as an etcd snapshot or a NetworkPolicy. The player fixes them on the real nodes from terminals inside the game, watches
the ticket's app come back in its browser, and DBCanvas checks the cluster to clear the ticket. Arcade, Marathon and
Practice modes, a debrief with every solution, a progress display while the next ticket is prepared, and sounds for
hovering, choosing and a failed check. The new **Kubernetes (kubeadm) + Pager Panic** template starts one ready to play,
and a Kubeadm Cluster now starts with three nodes. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b><code>APP_HOST_OVERRIDE</code>: exposing DBCanvas is asked for twice</b></summary>

DBCanvas no longer starts while `APP_HOST` is anything but a loopback address unless `APP_HOST_OVERRIDE=on` is set in
`.env` as well: whoever can reach the sign-in page and has an account can deploy privileged containers on the Docker
host. `make compose` and `make up` stop with the reason before starting anything, and the app refuses at startup too.
**An installation already published on `0.0.0.0` or a LAN address needs `APP_HOST_OVERRIDE=on` added to its `.env`
before upgrading.** See [Security](docs/SECURITY.md).
</details>

<details>
<summary><b>Deleted and expired stacks</b></summary>

A stack stops being openable the moment its delete is sent: its row in Database Stacks is dimmed while it is torn down,
an open canvas of it returns to the list, and its desktop icon and folder window go. A stack deleted elsewhere is noticed
the same way. Deploying an expired stack starts its lifetime over, within the security group's longest, instead of being
torn down again by the expiry reaper. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b><code>make images</code> builds every image</b></summary>

`make images`, and so `make install`, now builds every image a node can need: the operating-system bases, the Intranet,
VNC desktop, K3D collector and Kubeadm node, and the demo applications. A failed image is reported and the rest still
build. `make extra-images` is gone, and `make install-pull` pulls the demo applications too. The Kubeadm node has the
full vim, and Keycloak counts as running once it accepts a login. See [Configuration](docs/CONFIGURATION.md).
</details>

## 0.0.28

<details>
<summary><b>Standby clusters for Patroni and the PostgreSQL operator</b></summary>

A link between two Patroni clusters makes one a standby cluster of the other: read-only, streaming from every source
member, with promote and compose's `standbyOf=`. Two K3D frames running the Percona Operator for PostgreSQL take the
same link, streaming from the source's primary and reading its repository when both back up to the same bucket. From
operator 3.1.0 the certificates come from the Intranet CA or OpenBao through cert-manager, with the cluster's host
names in the server, replication and pgBouncer certificates. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>HAProxy from Percona or PGDG, and upstream ProxySQL</b></summary>

An HAProxy node chooses where haproxy comes from: the OS, Percona's repositories or PGDG's (Oracle Linux), with a
version. A ProxySQL node or cluster can run upstream ProxySQL from `repo.proxysql.com`, configured by `proxysql-admin`
or natively with `mysql_galera_hostgroups`. Upstream ProxySQL 3 on a standalone node also fronts PostgreSQL: a node or
a Patroni, repmgr, streaming replication or Spock cluster, with rwsplit or primary routing. The Watchtower node type
is gone. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Labels, scoped tokens and stack events for programs</b></summary>

Stack names are unique per owner. Stacks carry labels, set on create and compose, edited in the stack list or with
`dbcanvas-cli stack label`, and used to filter list, destroy and delete. An API token can be limited to the stacks it
creates or to labels. A deleted stack answers 410 Gone saying when, why and by whom, and `GET /api/stacks/events`
streams stack lifecycle changes (`dbcanvas-cli stack events`). `dbcanvas-cli commands --json` describes every command
for a program to read. See [API](docs/API.md).
</details>

<details>
<summary><b>Security group limits, guest accounts and doctor</b></summary>

Administrators can limit each security group's longest stack lifetime, stacks and deployed nodes per account, and node
types it may not deploy. Each guest gets an account of its own, removed with its stacks after a week unused, and guest
sign-in on an installation reachable beyond the machine needs an administrator's confirmation. `dbcanvas-cli doctor`
and `make doctor` check an installation; a new `.env` gets random passwords, and administrators see a notice while any
are still the example ones. Settings is split into tabs. [Security](docs/SECURITY.md) describes the security model.
</details>

<details>
<summary><b>Big Hole as an install option</b></summary>

Big Hole is no longer a node of its own. It is an option on a MongoDB replica set, sharded cluster or standalone node
and on the Linux Client, installed on each data member from files built into the app image and opened from the node's
links. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Signed CLI releases and prebuilt node images</b></summary>

A version tag builds `dbcanvas-cli` for every platform on GitHub and signs it with Sigstore (keyless); the release
carries the binaries, a checksum list and a signature for each. The builds are reproducible, so a server offers
exactly the release's binaries, and `dbcanvas-cli version --verify` checks one against the server or, with
`--release`, against GitHub. The node images can be published to and pulled from a container registry
(`make pull-images`, `make install-pull`). Oracle Linux nodes have `hostname` installed. See
[Security](docs/SECURITY.md).
</details>

## 0.0.27

<details open>
<summary><b>ProxySQL, HAProxy and XtraBackup for MySQL Community</b></summary>

A MySQL Community replication cluster can be fronted by a ProxySQL node or cluster (rwsplit or primary) or an HAProxy
node, and a MySQL Community node or replication cluster can be backed up with Percona XtraBackup to SeaweedFS, with
incrementals and point-in-time restore. XtraBackup of the server's series is installed at deploy when backups are on,
or by the first backup when they are turned on later. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>LDAP and Kerberos on PGDG PostgreSQL</b></summary>

Directory login (LDAP and Kerberos) on a standalone PostgreSQL node now works for PGDG builds and on Ubuntu, for PGDG
and Percona alike. In compose, the Samba AD DC runs on Ubuntu 24.04 and a `kerberos` link keeps the directory an
`ldap` link chose. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>The CLI is dbcanvas-cli, with node exec and help on every command</b></summary>

The CLI download and command are now `dbcanvas-cli`; an existing install keeps its profiles after renaming the binary,
and `make cli` installs this machine's build into `~/.local/bin`. `dbcanvas-cli node exec` runs one command on a node
without the console, returning its output and exit code (`--stdin`, `--timeout`, `--user`). `-h`/`--help` works on
every command and subcommand, `api` accepts `-d` for `--data`, and `whoami` shows the token's scope and expiry from the
server. An `/api` path no route matches answers with a JSON 404. See [CLI](docs/CLI.md).
</details>

<details>
<summary><b>README stack matrix and fixes</b></summary>

The README opens with tables of each engine's topologies, versions and compose kinds, what a deploy configures per
engine, the post-deployment operations per cluster type, and the `dbcanvas-cli` commands by task. Compose's backup link
no longer touches the members of a cluster, the design add and update endpoints refuse keys they do not know instead of
ignoring them, and Oracle Linux nodes have `which` installed.
</details>

## 0.0.26

<details>
<summary><b>MongoDB Community (MDB) and PGDG PostgreSQL</b></summary>

The Library has MongoDB Community Server beside Percona Server for MongoDB — **MDB**, **MDB Replica Set** and **MDB
Sharded**, from repo.mongodb.org (6.0 to 8.2) — and PostgreSQL from the PostgreSQL Global Development Group:
**PostgreSQL (PGDG)**, **Patroni Cluster (PGDG)** and **PostgreSQL Replication (PGDG)**. All in One can run them too.
They are the same nodes as Percona's with a different build, so PMM, backups, Log Summary, FTDC, switchover and
joining a running cluster all work. Options only Percona's builds have (Keycloak OIDC, LDAP and Kerberos sign-in,
encryption at rest, vector search, `pg_tde`, `pg_stat_monitor`, pgAudit, `set_user`) are not offered, and the form
says why. Compose kinds `mdb`, `mdb-rs`, `mdb-sharded`, `pg-pgdg`, `patroni-pgdg` and `pg-stream-pgdg`. See
[Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Kubeadm Cluster: Kubernetes built with kubeadm</b></summary>

A new Kubernetes frame beside K3D: Ubuntu 24.04 nodes with containerd and kubeadm, kubelet and kubectl at the
release you pick, the first member as control plane and console. Stop it ready (Calico or Flannel installed, every
node Ready), initialized (no pod network) or merely prepared, to run `kubeadm init` yourself from
`/root/kubeadm-config.yaml`. Kubernetes States and a Linux Client's kubeconfig work with it, and members added later
join as workers. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Guest sign-in and security groups</b></summary>

An administrator can turn on *Continue as guest*: one shared guest account, with no password or profile changes,
which works from the API and `dbcanvas login --guest` too, and is signed out everywhere when the setting goes off.
Settings also has security groups — Administrators, Regular Users and Guests — choosing which pages each may use,
enforced by the server for the UI, the API and tokens (`dbcanvas group list` / `set`). See [API](docs/API.md).
</details>

<details>
<summary><b>Sturdier Repository downloads and host ports</b></summary>

A Repository mirror no longer hangs on a connection that goes silent mid-file: a stalled download is dropped after
30 seconds and resumed, from HTTPS or HTTP (a new Protocol setting: Auto, HTTPS or HTTP). Host ports for PMM,
Orchestrator, the simulators and the other published nodes are now chosen on the Docker host itself, kept across
restarts and recorded, so a port something else on the host holds is no longer picked, and Docker's own error is
shown when a start fails.
</details>

## 0.0.25

<details>
<summary><b>PostgreSQL Replication: streaming replication with no failover manager</b></summary>

A new PostgreSQL cluster in the Library: Percona PostgreSQL with PostgreSQL's own streaming replication and nothing
on top. Member 1 is the primary; the others are hot standbys made with `pg_basebackup`, each with its own
replication slot (optional). Commits can wait for N standbys (ANY N, at on, `remote_write` or `remote_apply`), and
pgBackRest backs it up to SeaweedFS. Nothing promotes a standby by itself: a switchover from the right-click menu
stops the primary cleanly, waits until the candidate has replayed past its shutdown checkpoint, promotes it and
re-points the others (rewinding the old primary with `pg_rewind` if it cannot follow). Members join a running
cluster and rebuild from the primary; HAProxy, PgBouncer and every PostgreSQL tool and simulator work with it.
Compose kind `pg-stream`, with `syncStandbys=N`. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>mydumper among the MySQL tools</b></summary>

The Linux Client and every Percona Server, PXC, MySQL and MariaDB server or cluster member can install `mydumper`
and `myloader`, for parallel logical backup and restore, beside `innodump`, `binlogsum` and `gcache-inspector`. It
comes from the project's latest release, as the package built for the node's OS release and architecture, checked
against the SHA-256 digest GitHub publishes for it. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>InnoDB and binary log settings at deploy</b></summary>

Every Percona Server, PXC, MySQL and MariaDB server or cluster can set `innodb_buffer_pool_size`, the redo log
size, `sync_binlog` and `innodb_flush_log_at_trx_commit`, written into its `my.cnf` at deploy (on a cluster, every
member's). The redo log size goes in under the name the server knows: `innodb_redo_log_capacity` from MySQL 8.0.30,
`innodb_log_file_size` before that and on MariaDB. A value the server would not start with is refused, and a buffer
pool as large as the node's memory limit is warned about. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>The Library says what each entry is for</b></summary>

Every entry in the Infrastructure Library and the canvas add menu carries a short line under its name — SeaweedFS
is an S3 store for backups, Ceph is block volumes for Kubernetes, Patroni is automatic failover with etcd — and the
Library's search matches it. Database entries are named product first, then topology: PostgreSQL Replication,
Percona Server Replication, Percona Server InnoDB / GR, PXC and PMM 3; the desktop node is now VNC. Saved designs,
templates and scripts are unaffected.
</details>

## 0.0.24

<details>
<summary><b>A new look: Glass, now the default</b></summary>

DBCanvas has a new appearance, Glass, and it is now the default in Glass Light (Glass Dark is one click away; every
older theme and look still works). Panels are frosted sheets over soft ambient light, set in Geist, with pill
controls. In the stack editor the canvas runs edge to edge under a floating toolbar, Infrastructure Library and
Properties panel; the Library pops out where it was docked and can no longer be dragged under the toolbar. Every
look now ships its own typefaces, so they render the same in a lab with no internet access. Avatars are frosted
discs, with 20 more to choose from, and the desktop's icons sit on a grid.
</details>

<details>
<summary><b>Database Stacks as tables</b></summary>

The Database Stacks list is a table: owner, status, running and failed nodes, engines, CPU and memory, created and
expiry, sortable, with several stacks selectable for deletion at once. A stack itself has a Canvas / Table switch:
Table shows one row per node, grouped by cluster with the primary first, with its role, status, address, what it
connects to and its live figures, and a Columns menu to choose what is shown. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Live view shows every address</b></summary>

With Live on, each Docker node shows the IP address Docker gave its container on the stack network — what the other
nodes and a packet capture see it as — on its card and in the table. A K3D cluster lists the LoadBalancer addresses
its Services took from the cluster's pool, with their ports, under its frame. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Node tiles name the product</b></summary>

A node's tile shows a short code for the product — PXC, Ps, My, Ma, Pg, Pa, Mo, Vk, PMM and so on — instead of a
drawn icon that could not tell PXC, Percona Server, MySQL, MariaDB and PostgreSQL apart. The tile's colour still
says the engine family, and the engine colours were checked to stay distinct for colour-blind readers.
</details>

<details>
<summary><b>The Dashboard names every container and its owner</b></summary>

The Dashboard's top lists name a K3D cluster's containers by stack and node (and its load balancer) instead of bare
container names, and the system-wide dashboard shows whose stack each container belongs to. Profile has an icon of
its own.
</details>

<details>
<summary><b>Pages say what they do before you use them</b></summary>

Data Generator, Log Summary, Query Runner and Benchmark open with three steps saying what they do until there is
something to show, and empty lists say what will appear in them and how. Settings is laid out in sections, with
appearance first.
</details>

<details>
<summary><b>Licences and source, from the app</b></summary>

A running installation publishes the licence of DBCanvas and of everything it bundles at `/licenses/`, linked from
the sign-in screen and the Dashboard, with where to get the source. The CLI downloads link their licence, `dbcanvas
version` prints it, and the Big Hole files a node serves carry their own. See [License](README.md#license).
</details>

## 0.0.23

<details>
<summary><b>Performance Sim: make a database misbehave and watch the impact</b></summary>

A new simulator whose stressors make a MySQL-family, PostgreSQL, MongoDB or Valkey server or cluster misbehave on
purpose, with a live timeline of the effect on every member and on a steady application workload. Replication lag
from large transactions, a no-op ALTER, VACUUM FULL or an index build, a read lock, a stopped, paused or delayed
applier, and a Sentinel failover (coordinated or forced, counting the writes a forced one loses); a connection
storm, hot rows and deadlocks, a long transaction, a commit storm, CPU-heavy queries, many tables, temporary
tables, full scans, redo or WAL pressure and a working set larger than memory; and network latency, loss and
bandwidth, and disk caps, applied by DBCanvas to chosen members. It links to servers, clusters (sharded MongoDB and
Spock included), proxies and Kubernetes frames, or connects to an All in One instance or a server by address.
Compose builds one with `--node perfsim`. Build it with `make perfsim-image`. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Valkey: replicas per shard, and Valkey with Sentinel</b></summary>

A Valkey Cluster can give each shard one or two replicas (`replicas=N` in compose). A new Valkey Sentinel cluster
runs a primary and its replicas with Sentinel on every member, promoting a replica if the primary fails; every
member announces its host name, so repeated failovers keep one primary. Valkey also starts on an arm64 host running
amd64 images. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Re-issue a database certificate with the lifetime you choose</b></summary>

Every MySQL-family node now has a Certificate tab, as PostgreSQL and MongoDB nodes do: it shows the server
certificate and re-issues it from the Intranet CA, valid for the minutes, hours or days entered, over the installed
files and without restarting the server. MySQL serves it after `ALTER INSTANCE RELOAD TLS` (`FLUSH SSL` on
MariaDB), PostgreSQL after a reload. A short lifetime is how to test expiry. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Settings fixed at deploy are locked once deployed</b></summary>

A deployed node's or cluster's form no longer lets you change what only a deploy applies — its name, GTID, the
package proxy, the certificate and its lifetime, the replication mode, a member's port export — and no longer
offers the MySQL file tools, which are chosen in the design. Settings the panel applies to running servers, such as
PMM on a PXC cluster or the Orchestrator link, stay editable.
</details>

<details>
<summary><b>MySQL file tools on database servers and the Linux Client</b></summary>

Percona Server, PXC, MySQL, MariaDB and the InnoDB/Group Replication clusters can install `innodump` and
`binlogsum`, and PXC and MariaDB Galera also `gcache-inspector`, from each project's latest GitHub release with its
checksum verified. The Linux Client offers all three. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Terminal tabs move between windows</b></summary>

Drag a terminal window or a tab onto another window to join it as tabs, onto the dock to dock it, or onto empty
space to open it as a window of its own; drag tabs along a strip to reorder them. Sessions keep running through
every move.
</details>

<details>
<summary><b>Labs and five simulators removed</b></summary>

Labs, Traffic Sim, Hotel Sim, Airline Sim, Car Rental Sim and the Unoptimized MySQL Challenge are gone. Support
Sim, pgvector Support Sim, Stock Market Sim, Ledger Sim and the new Performance Sim remain.
</details>

<details>
<summary><b>Fixes</b></summary>

A redeploy brings back a node whose container was removed outside DBCanvas, and no longer rebuilds a running
Kubernetes cluster. Simulators reach Group Replication clusters that run without MySQL Router. VNC desktops and
node web pages open on installations with their own `DBCANVAS_INSTANCE`. `systemd-journald` keeps running in amd64
containers on arm64 hosts. A disk-limit helper container is always removed. The CLI's log and compose commands send
what the server expects, and the guides were rewritten to be shorter and checked against the app. See [Getting
started](docs/GETTING_STARTED.md).
</details>

<details>
<summary><b>Upgrading: build the Performance Sim image</b></summary>

After `git pull`, run `make adopt-images`, then `make perfsim-image` to add Performance Sim, then `make compose`.
No other image definition changed. The images of the removed simulators can be deleted with `docker image rm`.
</details>

## 0.0.22

<details>
<summary><b>The desktop's Menu, and K3D clusters named for every installation</b></summary>

The desktop taskbar's **Start** button is now **Menu**. Every installation's K3D clusters now carry its
`DBCANVAS_INSTANCE`, the one called `dbcanvas` included, as `<frame>-s<stack>-<tag>`; a cluster it created before
keeps working and is recreated under the tagged name on its next redeploy. The MariaDB and MySQL Community forms
use the same delete buttons, checkboxes and colours as the other designer forms, and every screenshot in the
guides is new, in the Light theme, the Desktop shell and the Soft look. See [Configuration](docs/CONFIGURATION.md).
</details>

<details>
<summary><b>Version catalog refresh</b></summary>

New in the catalog: PS MongoDB 7.0.45, 8.0.34 and 8.3.13, MySQL Community 8.4.13 and 9.7.4, PMM 3.10.0,
kube-prometheus-stack 92.14.1 and cert-manager v1.21.3. The Percona Operator for MySQL (PS) stays on 1.2.0 until
1.3.0 has a release on GitHub, where its installer is downloaded from.
</details>

<details>
<summary><b>Design catalogue and design-edit API</b></summary>

`GET /api/stacks/design/catalog` lists every node and cluster type with its options, relations, lines and
post-deployment actions, and the design endpoints add, change and remove one node, cluster or line at a time,
checked against it. Compose takes the same options by name. Administrators get endpoints for one account, its
stacks and tokens, and handing stacks to another account, and an **Open registration** setting, off by default,
approves new sign-ups as they arrive. See [API reference](docs/API_REFERENCE.md).
</details>

<details>
<summary><b>Scratchboard boards, kept boards and seven new cards</b></summary>

The **Scratchboard** holds several boards as tabs, with card colours, collapsing, arrows between cards, undo,
search across boards, and export to JSON or Markdown. An account setting, off by default, keeps boards on the
server, sealed. New cards: a pt-query-digest port, an EXPLAIN reader, an InnoDB status reader, replication status,
config compare, a redactor and a JWT / OIDC decoder.
</details>

<details>
<summary><b>K3D certificates from the Intranet CA or OpenBao</b></summary>

With cert-manager on, a PXC, Percona Server or MongoDB K3D frame names the CA its certificates come from: the
Intranet CA or OpenBao PKI. A frame option puts the cluster's host names in its certificates and publishes its
LoadBalancer Services in the Intranet DNS. The k3s server panel gets a **Certificates** tab that reads every TLS
Secret live and checks dates, the chain and the key. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>PXC operator replication over SSL</b></summary>

A replica K3D frame running the PXC operator can replicate from its source over SSL, verified against the stack's
CA or with `sslSkipVerify`. Both clusters take their certificates from the Intranet CA, the source's naming every
address the replica may dial, and the **Replication** tab shows the channel's SSL mode and where its certificates
came from. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Custom DNS records on the Intranet</b></summary>

The Intranet panel's **DNS** tab adds, edits and deletes A, CNAME and PTR records beside the ones published for
every node. A custom record replaces the automatic one of the same name, and a PTR outside the stack network gets
a reverse zone of its own. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>cfssl on the Linux Client</b></summary>

One Linux Client option installs `cfssl` and `cfssljson` from their latest release, checked against the release's
checksums, and the deployed node shows their version. See [Stacks](docs/STACKS.md).
</details>

## 0.0.21

<details>
<summary><b>Percona ClusterSync for MongoDB on the Linux Client</b></summary>

A **Linux Client** with ClusterSync installed gets a panel that syncs one of the stack's MongoDB replica sets or
sharded clusters into another. Pairs PCSM does not support are shown with the reason. DBCanvas creates
`pcsm-source` and `pcsm-target` accounts with the documented roles and shows live progress: the clone with its rate
and time left, lag with a history, events read and applied, and the PCSM log, with **Pause**, **Resume**,
**Finalize**, **Verify counts** and **Stop**. **Do it by hand** gives the same steps as commands. Tested on Oracle
Linux 8, 9 and 10, Debian 12 and 13, and Ubuntu 22.04 and 24.04. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>ClusterSync through the Percona Operator for MongoDB</b></summary>

A K3D cluster on operator 1.23.0 or newer can sync from a PS MongoDB cluster on the canvas through a
`PerconaServerMongoDBClusterSync`, at deploy or from the node's **ClusterSync** tab, with the same live view, pause,
resume and finalize, and **Stop and remove**, which also clears PCSM's state so the next sync starts clean. K3D
PSMDB clusters now size each mongod's WiredTiger cache from the frame's memory instead of the whole Docker host,
which starved small clusters under heavy writes. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>LDAP and Keycloak on PS Replication and PXC</b></summary>

**PS Replication** and **PXC** clusters take the same LDAP and Keycloak options as a standalone Percona Server.
Every member loads the plugins before the accounts that use them replicate, so no replica or Galera member ever
receives an account it cannot apply. Keycloak needs 8.4.11-11 or 9.7.2-2, and LDAP is refused on 5.7. Members get
**Directory Login** and **Keycloak SSO** tabs. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>XtraBackup backups and point-in-time restore</b></summary>

Standalone Percona Server, PS Replication and PXC can back up with **Percona XtraBackup** to a SeaweedFS bucket,
full or incremental, from a new **Backup** tab. With binary-log shipping on, a restore can go to the latest point or
any moment since the first backup, as well as to one backup as taken. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>MongoDB TLS at deploy</b></summary>

A MongoDB node or cluster with a certificate now turns TLS on at deploy in `preferTLS` mode, so members talk TLS to
each other and plaintext tools keep working. Sample code for these nodes verifies TLS against the stack's CA, and a
PBM backup started from the panel waits until it finishes. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>ProxySQL across 5.7 to 9.7, and deploys that fail fast</b></summary>

ProxySQL installs on Oracle Linux 8, uses `mysql_native_password` for backends where releases before 2.6 need it,
and validation refuses ProxySQL and server pairs that cannot work together. A node waiting on a failed dependency
now fails at once instead of holding the stack for an hour, a server restart no longer leaves a stack stuck
deploying, and the detached Deployment and Properties panels can no longer be dragged out of reach. See
[Stacks](docs/STACKS.md).
</details>

## 0.0.20

<details>
<summary><b>PostgreSQL on Oracle Linux 8</b></summary>

PostgreSQL 13–18 now deploys on **Oracle Linux 8** — standalone, Patroni, repmgr, Spock and All-in-One instances.
EL8's AppStream `postgresql` module is disabled before installing, Patroni gets the EPEL packages it needs there,
and Spock on PostgreSQL 18.6 names its output plugin in the new `output_plugin_libraries` setting, without which
every subscription stayed down. Validation also refuses a deploy onto a version the catalogue has no build for.
See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Restore and point-in-time recovery for PostgreSQL and Patroni</b></summary>

The **Backup** tab of a standalone PostgreSQL node and of a Patroni cluster restores from pgBackRest: the latest
backup, a point in time, or one backup set. A Patroni restore recovers the leader, starts Patroni there, takes a
fresh backup on the new timeline and rebuilds every replica. A target past the end of the archive restores to the
end of it and says so. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>pg_tde on Patroni, WAL encryption and key rotation</b></summary>

Patroni clusters can encrypt with **pg_tde**, keyed to OpenBao with one key for the whole cluster, and fail over
with `pg_tde_rewind` and `pg_tde_basebackup`. **Encrypt WAL too** extends encryption to the WAL and the pgBackRest
archive on standalone and Patroni, and the **Encryption** tab rotates the principal key. The form only offers
pg_tde, OIDC and other components where a build exists for that major, minor and OS. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>pgAudit, set_user and pgbench on PostgreSQL</b></summary>

Standalone PostgreSQL and Patroni can preload **pgAudit** and **set_user** with the audit classes you choose, load
**pgbench** sample data at deploy, and run pgbench from a new **Workload** tab showing TPS, latency and failures.
Compose takes `pgaudit`, `pgauditLog`, `setUser` and `pgbench=N`. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Patroni, repmgr and Keycloak OIDC on Ubuntu</b></summary>

Patroni on Ubuntu writes etcd's config where the packaged unit reads it and drops the package's default cluster
first. repmgr standbys get the primary's configuration, repmgrd actually starts, and a switchover takes about 14
seconds instead of four and a half minutes. PostgreSQL OIDC sign-in through Keycloak now installs on Ubuntu.
See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Database Stacks fixes</b></summary>

**Deploy** stays locked while a deployment is still provisioning, including one started from `dbcanvas-cli`. The
detached Deployment console and Properties panel open in front of their window, **Copy docker exec command** works
on a k3s node, and the dashboard scales CPU, memory and rates against something meaningful.
</details>

## 0.0.19

<details>
<summary><b>Server state from a core dump</b></summary>

The Core Dump Analyzer's new **Server state** tab reads what the server was *doing* out of the core, not just
where it faulted: the processlist with each session's query, the InnoDB transactions and the lock-wait graph of
who was blocked by whom, the binlog position, the error-log ring, and — on Percona XtraDB Cluster — the node's
own view of cluster membership. One gdb pass over the dump, cached after the first read.
[Core Dump Analyzer →](docs/CORE_DUMP_ANALYZER.md)
</details>

<details>
<summary><b>The gdb behind every Server-state section</b></summary>

Each Server-state section carries a collapsed, copyable **gdb** block — the exact commands it was read with — so
you can reproduce any of it by hand against the same core.
</details>

<details>
<summary><b>A verdict band, de-noised stacks, and who was waiting on whom</b></summary>

The stack view names the crash class in a verdict band, folds repeating recursion and runs of library frames
with **jump to culprit / next own frame**, reads a stack-exhaustion crash for what it is rather than a null
pointer, and — once the Server state is read — tells a blocked thread which thread held the lock it was waiting
on. See [Core Dump Analyzer](docs/CORE_DUMP_ANALYZER.md).
</details>

## 0.0.18

<details>
<summary><b>Terminals and file managers stay on top</b></summary>

Terminal windows, the terminal dock, the **File Manager** and the **Bucket File Manager** now stay in front of
every other window, even while you work in another one, until you minimize them. Clicking Database Stacks or a
browser window still selects it; it just no longer covers the terminal you were reading. **Settings → Terminal
stacking → Stack normally** brings back click-to-front for everything.
</details>

<details>
<summary><b>OIDC sign-in on Percona Server 9.7.2</b></summary>

A Percona Server node can use OpenID Connect sign-in through Keycloak on **9.7.2** and later 9.7 releases, as
well as 8.4.11 and later. The designer keeps a 9.7 node on 9.7 when you switch OIDC on, and compose names the
version to use if the one you asked for is too old. See [Stacks](docs/STACKS.md).
</details>

<details>
<summary><b>Percona XtraDB Cluster 9.7</b></summary>

**PXC 9.7** deploys like 8.4: a Galera cluster with XtraBackup 9.7 for state transfer, on every supported
operating system. Percona Server, XtraBackup and PXC 9.7 are installed from Percona's `ps-97-lts`, `pxb-97-lts`
and `pxc-97-lts` repositories through `percona-release`.
</details>

<details>
<summary><b>Create accounts from <code>dbcanvas-cli</code></b></summary>

`dbcanvas user list` shows the accounts, and `dbcanvas user create` adds one with a temporary password or an
invitation link, after asking for your administrator password. The new user's first `dbcanvas login` asks them
to replace the temporary password, then creates their token. Passwords can be piped in when there is no
terminal, so a script or an agent can set an account up and work as it. See [CLI](docs/CLI.md).
</details>

<details>
<summary><b>cmctl on a Linux Client</b></summary>

A Linux Client with Kubernetes tools can install **cmctl**, the cert-manager command line, beside kubectl and
Helm. It is downloaded from cert-manager's latest release and checked against the published checksums.
</details>

<details>
<summary><b>Upgrading: nothing to rebuild, restart after make versions</b></summary>

No image definition changed in this release: after `git pull`, `make adopt-images` and `make compose` are all
it takes (`images/versions.sh` shows up in the diff, but it is the version probe, not an image). The catalog in
the repo already lists PXC 9.7. If you run `make versions` yourself, restart DBCanvas afterwards with
`make restart` — until then the running app cannot read the new catalog and every version picker is empty.
</details>

## 0.0.17

<details>
<summary><b>Activity: what is running inside a database or proxy node</b></summary>

Right-click a running database or proxy node → **Activity…**. **Blocking** draws who blocks whom as a tree under
each root blocker — row locks, the metadata-lock queue behind an ALTER (and every SELECT stuck behind *that*), PostgreSQL's
lock chains, a pool with no free server connection — and says when the blocker is idle, its application holding the
transaction open. **Transactions** lists them by age with what an idle one last ran; **DDL** shows each one's phase,
progress and estimate and the queue behind it; **Deadlocks** keeps a history, with what each transaction held and waited
for (the locked key decoded) and the one rolled back. **Kill** ends a statement or a connection, **EXPLAIN** shows a
running statement's plan. CPU, I/O, memory and network per session are one tick away, and **Deep** switches on the
performance_schema instrumentation that was off for up to an hour — never by default, because it costs a busy server
throughput. MySQL, MariaDB, PostgreSQL, MongoDB, ProxySQL (each session linked to its backend connection) and PgBouncer.
See [API & CLI reference](docs/API_REFERENCE.md#activity).
</details>

<details>
<summary><b>Stack health: history, alerts and failover detection</b></summary>

A watcher samples every deployed stack every 30 seconds. The canvas's **Health** button opens a day of trends per
node, a timeline — role changes, *unplanned* failovers, switchovers, rebuilds, restarts, with who asked — and alerts with
hysteresis: a database down, replication broken, a replica behind, a filesystem filling, connections running out, a
transaction open too long, a lock wait too long, a deadlock. Each has the fix it usually needs, per-stack rules, and the
notification bell. A node stopped on purpose raises nothing.
See [API & CLI reference](docs/API_REFERENCE.md#health-history-and-alerts).
</details>

<details>
<summary><b>Promote and demote from the canvas</b></summary>

Right-click a cluster member → **Replication role**: promote a replica, or hand the primary to one you pick. Patroni,
repmgr, MongoDB, Group Replication / InnoDB Cluster, and MySQL and MariaDB replication with or without GTID — writes are
frozen, every replica applies exactly what the old primary wrote, then everyone is re-pointed; semi-sync moves with the
primary. The **Live view** puts each node's role, problems and load on its card, draws one line per replication link
coloured by its real state, and adds arrows only where replication is not as designed.
See [API & CLI reference](docs/API_REFERENCE.md#switching-the-primary).
</details>

<details>
<summary><b>Add a member to a running cluster without rebuilding the others</b></summary>

Deploy now decides per member. A new node joins the running cluster the way that cluster takes a member — CLONE or a
consistent dump for MySQL and MariaDB replication, a state transfer for PXC and Galera, `addInstance` for InnoDB Cluster,
a base backup for Patroni and repmgr, initial sync for MongoDB — and the members already there keep running, untouched.
A node stopped from the canvas is no longer rebuilt by the next deploy, and Deploy on a deployed stack first shows what it
will do. See [API & CLI reference](docs/API_REFERENCE.md#before-a-redeploy).
</details>

<details>
<summary><b>Rebuild a replica, rolling restarts, configuration drift</b></summary>

**Rebuild from primary** throws a replica's data away and copies it afresh (CLONE, a consistent dump, Group Replication
clone, `patronictl reinit`, `repmgr standby clone`, MongoDB initial sync, Galera SST). **Rolling restart** goes replicas
first, each back and caught up, then a switchover and the old primary. **Compare configuration** lines up a cluster's
members' settings with identity and role settings set apart.
See [API & CLI reference](docs/API_REFERENCE.md#rebuilding-a-replica-rolling-restarts-comparing-configuration).
</details>

<details>
<summary><b>Database users, failure drills, backup age, undo</b></summary>

**Database users…** lists a cluster's accounts with the members that have each one and whether its password matches,
and creates, rotates and drops them on the primary. **Failure drill…** kills the primary or stops replication for real and
ticks a checklist off from what the watcher saw. A cluster's header shows its newest backup's age, with **Back up now**.
Design changes undo and redo with Ctrl/⌘+Z, and Shift- or Ctrl/⌘-click selects several cards to start, stop or restart.
See [API & CLI reference](docs/API_REFERENCE.md#database-users-failure-drills-backups).
</details>

## 0.0.16

<details>
<summary><b>Manage Users: create accounts, change roles, reset passwords</b></summary>

**Add user** creates an account that is approved straight away, with the role you choose. Its
owner either gets a link, valid for 7 days, to choose their own password, or a temporary password
you type, which they must change when they first sign in — until they do, the server refuses
everything else they ask for. Any other account can be made an **administrator or a regular user**
again (nobody changes their own role, so an instance always keeps one), and its username, names,
email and avatar can be edited.

**Reset password** sets a new one outright — temporary by default, so only the owner ends up
knowing it — or creates a one-time link, valid for 24 hours, for them to choose it. Either signs
the account out everywhere, and can revoke its API tokens too. Neither works with an API token.
See [API & CLI reference](docs/API_REFERENCE.md).
</details>

<details>
<summary><b>Sessions and sign-in history in Manage Users</b></summary>

The list shows when each account was **last active** and how many sessions it has, and can be
searched by name, username or email, filtered by status and role, and sorted. An account's
**Sessions** dialog lists each browser, address, sign-in time and last activity, and signs out one
session or all of them without touching the password; on your own account the session you are
using is marked *This browser* and kept. **Sign out everyone** ends every session on the instance
but yours, and **Clear sign-in history** forgets the last sign-in and each session's address,
browser and times — for one account or for all — without signing anyone out.
</details>

## 0.0.15

<details>
<summary><b>Several installations on one Docker host</b></summary>

Each installation now has a name — **`DBCANVAS_INSTANCE`** in `.env`, which `make env` sets to
`dbcanvas-<your login>` — and it names the app image, the compose volumes, and every container,
network, volume and K3D cluster the installation deploys. Before, two people running DBCanvas on one
Docker host shared one `dbcanvas:latest` image (the second `make build` replaced the first), and
both installations' stack 1 used the same container names: a deploy removed the other's
containers and a destroy swept them. An existing `.env` is given `dbcanvas`, the name that
installation already had, so its data and running stacks carry on as they were.

Node images are now tagged with the release (`dbcanvas-systemd:oraclelinux-9-amd64-v0.0.15`), so
one checkout's `make images` cannot replace what another release deploys from. After upgrading,
**`make adopt-images`** tags the images you already built for the new release instead of
rebuilding them, and Validate points at it when an image is only there under its old tag.
Each installation on a host also needs its own `APP_PORT`.
</details>

<details>
<summary><b>Live view on the canvas</b></summary>

**Live**, in the Database Stacks toolbar, opens a panel beside every running node with what it is
doing now: CPU (with a trend line), memory, data-directory size and filesystem use, swap, IOPS,
network and disk throughput — and the **replication role its database reports**, not the one the
design says: `PRIMARY · RW`, `REPLICA · RO` with lag, `SECONDARY · RO`, PXC's `Synced`, for the
MySQL family, PostgreSQL, MongoDB and Valkey. A role that contradicts the design, after a failover
say, is flagged `≠ design`. It refreshes every 2, 5 or 10 seconds while it is on; the panels place
themselves clear of the cards, shrink to bars when you zoom out, and can be dragged or closed.
K3D clusters show container figures.
</details>

<details>
<summary><b>Ceph block storage for K3D clusters: volumes that grow</b></summary>

A **Ceph** node — a monitor, a manager and one OSD in a single container from Ceph's own image —
can hold a K3D cluster's volumes. A cluster that picks it gets **Ceph CSI** installed before its
operator, with `ceph-rbd` as its only storage class, so the database volumes are RBD images, and
unlike k3s's local-path they **grow**: set a larger size in the cluster's **Storage** panel and the
operator's custom resource is patched, the volumes expand and the filesystem follows online. The
Ceph node's panel shows health, raw capacity and every image with the PVC it backs.

[Kubernetes clusters →](docs/STACKS.md)
</details>

<details>
<summary><b>Shared sessions: drawing on the screen, and recordings</b></summary>

Anyone in a shared session can **draw** a line or put down text on what everyone is looking at,
and erase their own; the host erases anything, clears the screen, and turns drawing off for every
guest or for one. Marks land in the same place on every screen.

The host can **record** the session — their own tab, so the recording holds the screen, the
drawings and the chat — and everyone sees REC while it runs. Recordings are listed in the Share
dialog with the session's chat transcript and are purged on their date (30 days by default, an
admin setting) unless the host keeps them or purges them sooner.

[Shared sessions →](docs/SHARED_SESSIONS.md)
</details>

<details>
<summary><b>Vector search at design time: MongoDB and pgvector</b></summary>

**MongoDB:** PS MongoDB replica sets and sharded clusters have a **Vector search** option —
Percona Search for MongoDB (`mongot`) on PSMDB 8.3 — and so does the PSMDB operator from 1.23.0
(`spec.search`), with mongot's metrics turned on.

**PostgreSQL:** standalone nodes, Patroni, repmgr and Spock have a **pgvector** option (Percona or
PGDG packages, or a source build), and the Percona Operator, CloudNativePG and Crunchy PGO clusters
create the extension at bootstrap.

[Database stacks →](docs/STACKS.md)
</details>

<details>
<summary><b>Support Sim: a help desk on vector search, on MongoDB or pgvector</b></summary>

A new demo application: a help desk whose search runs on vector search, with a **Search
Showdown**, hybrid tuning, a seven-step **Vector Lab** and an **Index Workshop** (variant
benchmark, index lifecycle, explain, live metrics). It runs on MongoDB's mongot or on PostgreSQL +
pgvector — the **Support Sim** and **pgvector Support Sim** nodes, each with a template — and
every page speaks the engine in use.

[Database stacks →](docs/STACKS.md)
</details>

<details>
<summary><b>Also: Relationships, a toolbar that fits, and desktop polish</b></summary>

The Database Stacks toolbar's **Relationships** button draws the settings made in node
properties as labelled dotted lines — monitored by PMM, managed by Orchestrator, installs from a
Repository, keys from OpenBao, backs up to SeaweedFS, SSO via Keycloak, LDAP/Kerberos via a
directory, upgraded by Watchtower — and PgBouncer lines are captioned "SQL traffic" like
ProxySQL's and HAProxy's. Zoomed in or in a small window, the toolbar's secondary buttons drop
their labels, so Validate and Deploy are no longer wrapped out of sight. Dragging a window shows
a grabbing cursor until it is released.
</details>

## 0.0.14

<details>
<summary><b>PostgreSQL Query Analytics for PMM: pg_stat_statements or pg_stat_monitor</b></summary>

PMM's Query Analytics reads PostgreSQL's statement statistics from an extension, and PostgreSQL
turns neither on — without one, PMM shows the server's metrics and an empty QAN. A standalone
PostgreSQL node or a **Patroni** cluster monitored by PMM now picks **pg_stat_statements** or
Percona's **pg_stat_monitor**; **repmgr** and **Spock** clusters have a pg_stat_statements tick of
their own. The extension is preloaded, configured as the
[PMM documentation](https://docs.percona.com/percona-monitoring-and-management/3/install-pmm/install-pmm-client/connect-database/postgresql.html#configure-monitoring-extension)
sets it up, created in the `postgres` database and passed to `pmm-admin` as `--query-source`.

[PostgreSQL clusters →](docs/STACKS.md)
</details>

<details>
<summary><b>Linux Client: Percona database clients at design time</b></summary>

A **Linux Client** can be deployed with the Percona Server MySQL client, MySQL Shell (8.0 / 8.4 /
9.7), mongosh, Percona psql (13–18) and Percona ClusterSync for MongoDB already installed. The
pickers offer only what Percona publishes for the node's OS release, Validate refuses anything
else, and the versions in the panel are read back off the binaries.

[Linux Client →](docs/STACKS.md)
</details>

<details>
<summary><b>Linux Client: every Kubernetes cluster in one kubeconfig</b></summary>

A running Linux Client's panel copies the admin kubeconfig of every Kubernetes cluster in the
stack into `/root/.kube/config` — one context per cluster, named after its frame — and switches
the **current context**. Contexts you added yourself, such as a role-scoped one from a cluster's
**Users** tab, are kept when you copy again.

[Linux Client →](docs/STACKS.md)
</details>

<details>
<summary><b>Also: desktop fixes</b></summary>

A terminal opened from a node no longer lands behind the Database Stacks window. The docked
terminal comes in front when it opens, and the taskbar's **Terminals** button raises it when a
window covers it. The minimized **Deployment** button sits in its window's corner instead of
under the taskbar.
</details>

## 0.0.13

<details>
<summary><b>DBCanvas is a web desktop</b></summary>

Every page now opens in a **window** on a desktop: move it, resize it from any edge, snap it to
half or a quarter of the screen, minimize it to the **taskbar**, or tile and cascade the lot.
The sidebar became a **Start** menu — grouped and searchable — and the desktop has an icon for
every page and one for every **stack**: double-click a stack for a folder of its nodes, lit by
what each container is doing, with a right-click for a node's console and web UIs. Terminals,
node web UIs and the file managers are windows too, and the taskbar shows what is running,
who drives a shared session and the time. **Appearance → Layout → Classic** brings back the
sidebar and tabs.

![The DBCanvas desktop](docs/screenshots/desktop.png)

[The desktop →](docs/STACKS.md#the-desktop)
</details>

<details>
<summary><b>Shared sessions: the whole app, and Mirror everything</b></summary>

A session now covers the whole workspace and starts from **Share** on any page. With **Mirror
everything** on, everyone sees exactly the driver's screen — the menus they open, the windows
they drag, the dialogs, a VNC desktop moving live — instead of their own copy of the page, and
everyone who is not driving always follows. A colleague with a DBCanvas account can join as
**themselves**, signed in, with their own name and avatar; anyone else joins as a guest.

[Shared Sessions →](docs/SHARED_SESSIONS.md)
</details>

<details>
<summary><b>Kanban boards</b></summary>

Boards of columns and cards, private or shared with everyone. Drag a card to exactly where it
belongs — between two cards, into another column — with the mouse, a touch screen or the
keyboard, and drag columns to reorder them. Cards carry a description, labels, an assignee, a
due date and a colour; columns a colour and a work-in-progress limit.

[Kanban →](docs/KANBAN.md)
</details>

<details>
<summary><b>Profiles: a name, an email and an avatar, and a Profile page</b></summary>

Accounts have a first and last name, an email address (one per account) and an avatar from 28,
asked for at setup and registration. They show in the account menu, Manage Users, shared
sessions and on Kanban cards. Everything about your account — name, email, avatar, password
and API tokens — is on the new **Profile** page.
</details>

<details>
<summary><b>Credentials encrypted at rest</b></summary>

Passwords, node and stack secrets, names, emails, chat and Kanban text are encrypted in the
database (AES-256-GCM), with the key on a volume of its own (`app-keys`); login sessions are
stored hashed. Existing data is encrypted on the first start. **Back up the key with the
database** — one is useless without the other — and rotate it with `make rotate-key`.

[Configuration →](docs/CONFIGURATION.md)
</details>

<details>
<summary><b>Also: MariaDB 12.3, node web UIs from the canvas, and fixes</b></summary>

MariaDB **12.3** joins the version picker. Right-click a node with a web UI on the canvas for
**Open in new tab** and **Open in VNC Browser**. Fixed: a watching guest's **Leave** did
nothing while the mirror was showing, and dialogs no longer open behind windows.
</details>

## 0.0.12

<details>
<summary><b>Shared sessions — work on a stack together, live</b></summary>

Click **Share** on a stack and send the link. Whoever opens it gives a name and an email and
waits in a **lobby** until you admit them; from then on they **follow** you across every tab —
the page, the stack, the canvas, your pointer — and **chat** with you in the session panel.
Give a guest **control** and they can do anything you can in your workspace while everyone
else watches; take it back with one click. Terminals opened in a session are **shared**, with
only the driver typing.

Watching is enforced on the server: a watcher reads everything and changes nothing, and never
reaches your account, your API tokens or administration. A link lasts at most **two hours**;
the chat, the events and every change a guest made are kept as a **transcript** for 90 days
(configurable). Off until an administrator turns it on in **Settings → Shared sessions**; set
`PUBLIC_URL` so links carry an address colleagues can reach.

[Shared Sessions →](docs/SHARED_SESSIONS.md)
</details>

<details>
<summary><b>Node web UIs in a browser window, through DBCanvas's own port</b></summary>

**Right-click** any link to a node's web UI — PMM, webmail, a simulator dashboard — or the
node itself on the canvas, and choose **Open in new tab** or **Open in VNC Browser**. For a
shared-session guest a plain click opens the page in a window inside DBCanvas, served through
its own port, so they need no port forward per UI.
In a shared session the window opens on everyone's screen and follows the driver; a watcher
sees a VNC desktop live but cannot type or click in it, which the server enforces.

[Shared Sessions →](docs/SHARED_SESSIONS.md)
</details>

<details>
<summary><b>A Refresh button on every tab</b></summary>

Tabs stay open, so a page used to load its lists once: a stack deployed from another tab, a
capture finished on the server or a new core file did not show until you closed the tab or
reloaded the browser. Every page that reads from the server now has **Refresh** beside its
title. It re-reads only what came from the server — filters, selections and an unsaved canvas
stay as they are.
</details>

<details>
<summary><b>Fixes: dropped terminals, repmgr on Oracle Linux 9 and 10, and dbcanvas-cli jobs</b></summary>

The first benchmark, Query Runner run or Database Explorer connection against a stack used to
cut every open terminal — everyone's — and a stack teardown did it again; DBCanvas no longer
lets a stack network take over its own connections. **repmgr** installs again on Oracle Linux
9 and 10, after PGDG's repository package started building URLs that Oracle Linux cannot fill
in. `dbcanvas benchmark run` and `dbcanvas query run` work again: they had been sending shapes
the server does not accept.
</details>

## 0.0.11

<details>
<summary><b>OpenEverest on Kubernetes</b></summary>

Pick **OpenEverest** as a K3D frame's operator and DBCanvas installs the database platform from
its Helm chart, then waits for the Percona operators you tick — **MySQL (PXC)**, **MongoDB** and
**PostgreSQL**, all three by default — to be installed into Everest's database namespace by OLM.
Their versions come with the chart release (1.16.2 brings PXC 1.20.0 and PostgreSQL 3.0.0), and the
node's panel shows what actually landed.

The frame creates **no database** — that is what Everest's UI is for. Like a PMM node's, the UI is
published on a localhost port and the panel has an **Open OpenEverest** button; sign in as `admin`
with `EVEREST_PASSWORD`. Backups and PMM are configured inside Everest, as a backup storage and a
monitoring endpoint. Chart **1.15.0** is left out of the picker: its server serves a blank page
instead of the UI (1.15.1 and newer are fine).

Also fixed: renaming a K3D frame left its old cluster running — and holding host ports — even after
the stack was deleted. Both a redeploy and a stack teardown now remove it.

[Stacks →](docs/STACKS.md)
</details>

<details>
<summary><b>Repository node — a local mirror of the Percona repositories and the operator images</b></summary>

A **Repository** node (Storage & Clients) mirrors only the slice of repo.percona.com a design
needs: the OS releases, architectures, repositories, versions and packages you list, plus the
packages they depend on. It can also carry **Percona operator releases**, **Helm charts** and
**container images** in a registry of its own.

Point a node or a K3D frame at it and it installs from there instead of the internet. RPMs keep
Percona's own signatures, so `gpgcheck` is untouched; apt repositories are re-signed with the
node's own key. A k3s cluster pulls its images through the Repository and falls back upstream for
anything it does not hold. **Add packages** to a running Repository without redeploying it.

[Stacks →](docs/STACKS.md)
</details>

<details>
<summary><b>EOL releases: CentOS 7 for the Linux Client, and a PMM2 node</b></summary>

A new **`EOL`** switch in `.env`, off by default, offers releases past their end of life the way
`EXPERIMENTAL` offers unfinished ones. It only decides what the pickers show: a stack already built
with it on keeps deploying after it is turned off.

With it on, the **Linux Client** runs **CentOS 7** — its repositories pointed at vault.centos.org and
percona-release installed — and Sample Client Code runs there in Python, Node.js, Go and Java, with
the mysql 8.0, psql 13 and mongosh clients. C# and the Valkey shell client cannot run on CentOS 7, so
the picker greys them out with the reason rather than failing mid-install.

**PMM2** gets a node of its own under Monitoring, separate from PMM3: releases 2.25.0 to 2.44.1.

[Configuration →](docs/CONFIGURATION.md)
</details>

## 0.0.10

<details>
<summary><b>PgBouncer — connection pooling for the PostgreSQL family</b></summary>

A **PgBouncer** node pools for one backend drawn on the canvas: a standalone PostgreSQL node, or a
**Patroni**, **repmgr** or **Spock** cluster. It sits beside HAProxy rather than replacing it —
HAProxy balances TCP and leaves a hundred clients as a hundred backend processes; PgBouncer
terminates the protocol so they share a few dozen server connections.

A pooler has no health checks, so the node **follows the primary itself**: a timer asks the cluster
who takes writes — Patroni's REST API, `pg_is_in_recovery()` on repmgr — and reloads the pool, so a
failover never drops a client. Pick the **pool mode**, the **read/write routing** (a named `_ro`
pool on a standby, or one pool per Spock member) and, once the node has a certificate,
**certificate authentication**. PostgreSQL nodes and frames gained an ordered `pg_hba` method list
to match, so one server can take a certificate and a password at the same time.

The Car Rental Sim, the Stock Market Sim and the Ledger Sim can all drive a database through the
pool, and each is warned about the one thing transaction pooling breaks: prepared statements
cached per connection. `dbcanvas stack compose` builds it as `pgbouncer`.

[Stacks →](docs/STACKS.md)
</details>

<details>
<summary><b>Data-at-rest encryption for PXC clusters and Percona Server replication</b></summary>

The standalone Percona Server node could keep its keyring in **OpenBao**; a cluster could not,
which is backwards — a three-node cluster is where a real keyring deployment is interesting. Tick
**Encrypt with OpenBao** on a **PXC** frame or a **Percona Server replication** frame and every
member is wired to it: `component_keyring_vault` on 8.4, the `keyring_vault` plugin on 8.0, and a
KV mount of its own for each server, because Percona is explicit that a `secret_mount_point` must
serve exactly one instance. That works inside a cluster because keys are never what travels
between members — write-sets and binlog events carry rows, and a PXC joiner's SST re-encrypts the
donor's tablespace keys under a master key it generates for itself.

An encrypted PXC cluster **encrypts its cluster traffic** as well, because PXC does not leave that
optional: with a keyring configured its SST script refuses an unencrypted channel outright, so a
keyed cluster without it bootstraps one member and never adds a second. It gets one certificate
from the Intranet CA — identical on every member, which is what PXC requires — staged before the
first member starts.

The keyring is **staged before each member's first start** rather than added afterwards, which is
the difference between configuring a cluster and restarting members out of it one at a time. Two
bugs fell out of doing it that way: the old path appended `early-plugin-load` to `/etc/my.cnf`,
a file nothing reads on Ubuntu, and OpenBao only published its own DNS record at the *end* of its
provisioning — so a stack of nothing but an Intranet and an OpenBao node could never finish, and
a database waiting for OpenBao deadlocked against it. The deploy also proves the result rather
than asserting it: every member is checked for a loaded keyring, and the writable one creates and
drops a real encrypted table, which is the operation that stores a master key in OpenBao.

[Stacks →](docs/STACKS.md)
</details>

<details>
<summary><b>Sample Client Code in C#</b></summary>

C# joins Python, Node.js, Go, Java and the shell: **MySqlConnector** for the MySQL family,
**Npgsql** for PostgreSQL, the **MongoDB C# Driver** and **StackExchange.Redis** for Valkey — every
scenario and every TLS posture the other languages have, mutual TLS included.

The .NET SDK comes from each Linux release's own archive where it has one — .NET 10 on Oracle
Linux 8, 9 and 10 and Ubuntu 24.04, .NET 8 on Ubuntu 22.04 — and on Debian, which packages none,
from Microsoft's SDK archive with its checksum pinned and no repository added. The generated
project targets .NET 8 and rolls forward, so the same project runs on either. It was run on all
seven releases before it shipped: every client, every scenario.

[Sample Client Code →](docs/SAMPLE_CODE.md)
</details>

<details>
<summary><b>The Core Dump Analyzer shows every thread, opens values, and names the line that faulted</b></summary>

**All threads** is `thread apply all bt` with the two things that command cannot do: identical
stacks fold together — twenty idle workers in the same wait become one row saying `20×` — and each
carries its real depth. **full** lists every frame's arguments and locals under it.

**Values open**: a struct into its fields, a pointer into what it points at, each with the
expression to paste into the console. The **source pane** works on real builds, whose recorded
paths run through directories that only existed on the build machine. And the **verdict** reads
the address the process touched from the core itself — null, a null plus a field offset, or never a
pointer — matches it to the faulting frame's variables, and shows that line of source with their
values.

[Core Dump Analyzer →](docs/CORE_DUMP_ANALYZER.md)
</details>

<details>
<summary><b>Check for updates, when you ask and not otherwise</b></summary>

The dashboard has a **Check for updates** button, and it is the only thing in DBCanvas that
contacts GitHub — nothing checks at startup or on a timer, so an installation nobody clicks it on
never makes a request off the machine. When there is a newer version it opens the release notes for
every version between this one and the latest, so skipping a release does not hide what was in it.
`dbcanvas updates` is the same check from the command line.

[API reference →](docs/API_REFERENCE.md)
</details>

<details>
<summary><b>Exported templates no longer carry the MongoDB Cluster Admin passwords</b></summary>

Exporting a template scrubs every secret from the design, and two were missing from the list: the
admin and read-only passwords of an **MClusterAdmin** node, so a template exported from a stack with
one carried a live MongoDB password with it. Both are scrubbed now. **A template exported before
this release may still hold them** — if you shared one, change those passwords on the stack it came
from.
</details>

## 0.0.9

<details open>
<summary><b>Upgrading to 0.0.9 — rebuild the Stock Market Sim and the Oracle Linux 10 image</b></summary>

Two of this release's fixes live **inside images** rather than in DBCanvas itself, so `git pull`
alone does not deliver them:

```sh
make stocksim-image   # the Stock Market Sim: primary-following and the App health panel
make images           # the Oracle Linux 10 base: the EL10 MySQL install fix
```

The Stock Market Sim's new behaviour is compiled into that app, so a node deployed from the old
image keeps the old behaviour. The EL10 repair is a line in the Dockerfile — the distro's
`perl-DBD-MySQL` was dragging the distro's MySQL libraries into the image, which is what stopped
Percona Server and PXC installing there. Rebuilding only `oraclelinux-10` is enough if you would
rather not rebuild everything.

Everything else takes effect on restart. **Nodes already deployed are not changed by any of
this** — redeploy the ones you want the new behaviour on.
[Getting started →](docs/GETTING_STARTED.md)
</details>

<details>
<summary><b>Data-at-rest encryption for the PXC and MongoDB operators</b></summary>

The PostgreSQL operator could encrypt at rest and the other two could not, which was an odd place
for the line to fall. Both now offer it from the same **OpenBao** node on the canvas, with their
own KV v2 mount and a token scoped to it — never OpenBao's root token, which is what both
operators' own examples use.

PXC gets a Secret holding `keyring_vault.conf`; MongoDB gets the two halves the operator keys off
separately, and a sharded cluster's replica set and config servers get **separate keys**, because
they are separate WiredTiger deployments and one shared key path has whichever starts second
overwrite the first's.

The keyring file's format follows the **server** version, not the operator: PXC 8.4 reads it as
the component's JSON and 8.0 as the plugin's `key=value`, and the wrong one crash-loops every pod
before the cluster forms. [Stacks →](docs/STACKS.md)
</details>

<details>
<summary><b>A repmgr cluster you can actually switch over, and a tab that tells you how</b></summary>

`repmgr standby switchover` is the one repmgr operation that is not a database operation — it has
to stop PostgreSQL on the *other* machine — so it shells out to SSH, and a cluster without it
stopped at *"unable to connect via SSH to host …, user"*.

Every repmgr cluster now gets its own keypair at deploy, with the public half in every member's
`authorized_keys` **including its own**, so switchover works in whichever direction you choose.
`repmgr.conf` gets the matching `ssh_options` and the service commands that make it stop
PostgreSQL with `systemctl` rather than the `pg_ctl` systemd would undo.

Underneath was a second fault: the base images trim the systemd unit whose only job is removing
`/run/nologin`, so PAM refused every non-root login for the life of the container.

Each member also gets a **repmgr tab** — `cluster show`, `node check`, the switchover dry run
before the real one, promote/follow/rejoin, and repmgrd control — with the config path, the binary
and the peer list already filled in. [Stacks →](docs/STACKS.md)
</details>

<details>
<summary><b>A repmgr cluster picks its backup engine</b></summary>

repmgr could only back up with barman-cloud, which was an odd place for the choice to be made:
every other PostgreSQL kind here uses pgBackRest, so the one cluster type whose subject is
controlled failover was also the one whose backup tool differed from everything you would compare
it against.

The frame now offers either, and the trade is one line — **pgBackRest** is what the standalone and
Patroni clusters use, but its S3 client only speaks HTTPS, so the SeaweedFS node needs S3 TLS on;
**barman-cloud** works against a plain-HTTP store. Both at once is refused, because PostgreSQL has
a single `archive_command` and one would silently win.

Either survives a switchover: the standbys inherit the archive command when they clone, so an
incremental taken from the new primary references the full backup the old one took.
[Stacks →](docs/STACKS.md)
</details>

<details>
<summary><b>Percona Server installs on Oracle Linux 10</b></summary>

It did not, and for two unrelated reasons with one symptom.

The **base image was carrying the distro's MySQL**: `percona-toolkit` needs `perl(DBD::mysql)`, the
EL10 Percona Toolkit repo does not build it, so dnf took the distro's build — which links
`libmysqlclient` and drags `mysql8.4-libs` in behind it, deadlocking every Percona Server and PXC
8.4 or 9.7 install.

Separately, **Percona's own 8.0 el10 build** still carries unversioned `Obsoletes` on
`mariadb-server` and friends, which on EL10 resolve to the renamed `mariadb11.8` packages and
collide over `/var/lib/mysql`.

The first is fixed in the image and needs `make images`; the second at install time, for EL10
only. PXC does not need the second — there is no PXC 8.0 el10 build to hit it.
[Stacks →](docs/STACKS.md)
</details>

<details>
<summary><b>The Stock Market Sim follows a cluster's primary, and says when it is stuck</b></summary>

Pointed straight at a repmgr or Patroni cluster, the sim was given the member that happened to be
primary at deploy. After a switchover it reconnected to that same host — now a read-only standby —
and every write failed while every read kept working, so the dashboard drew a live-looking market
that had not written a row in an hour.

Its DSN now names **every member** and asks for the one accepting writes, and the store drops its
pooled connections if it ever finds itself on a standby.

The dashboard gained an **App health** panel for the same reason the failure went unnoticed:
writes/s and reads/s, an error count with **when it last happened** and a button to clear it, and
a `stalled` flag that turns red within ten seconds whatever the cause. The simulation's writes are
counted apart from backfill's bulk history, which otherwise buries them.
[Stacks →](docs/STACKS.md)
</details>

## 0.0.8

<details open>
<summary><b>Every member of an operator's replica set, not just the one in front</b></summary>

A MongoDB cluster an operator deployed **without a router** was invisible to all four database
tools, however it was exposed. Its members are published one Service per pod — `k3d-03-rs0-0`,
`-1`, `-2` — and the name-matching that recognises an operator's Services had no pattern for that,
so a replica set with three LoadBalancer addresses on the stack's own subnet contributed nothing,
while a sharded cluster beside it was visible through its `mongos`.

A Service is now recognised **by the pod it selects** rather than by the shape of its name, which
holds for any operator and any replica set name.

**Every member is offered, not only the one that can take writes.** A secondary answers reads on
its own address exactly as the primary does — every MongoDB path here dials with
`directConnection=true` — and a write sent to the wrong one is refused by the server in as many
words. Which member is primary is deliberately not recorded: it changes on failover, and a cached
answer would be a confident wrong one. [Database Explorer →](docs/DATABASE_EXPLORER.md)
</details>

<details>
<summary><b>The Data Generator and the Benchmark reach operator MongoDB</b></summary>

Both tools could see an operator's MongoDB and neither could use it.

The **Data Generator** required the exec route and so offered PostgreSQL only — a limit that came
from how its SQL engines run a client inside the pod, and which never applied to its MongoDB
backend, which dials with the driver over the stack network like every other load tool here.

The **Benchmark** built its MongoDB connection from a container id, which a Service does not have,
so every run died in preparation with *"could not resolve node address"*.

Both now take the address off the endpoint. The **Query Runner**, which is SQL-only and says so,
no longer lists MongoDB endpoints it would refuse at Run. [Data Generator →](docs/DATA_GENERATOR.md)
</details>

<details>
<summary><b>Sample Client Code runs on every supported Linux release</b></summary>

Twenty-three samples across seven base images is a hundred and sixty-one programs, and a third of
them did not compile or connect.

Almost all of it came from one thing: **the environment plan knew the distribution but not the
release**, so Oracle Linux 8 and 10 were handed the same package list, and every check asked
whether a binary existed rather than whether it was new enough. EL8's module streams hid Percona's
own clients behind modular filtering and pinned Python at 3.6 and Node at 10. Ubuntu 22.04's
default JDK is 11 while the generated pom compiles at 17. The drivers' own `go.mod` files require
Go 1.24, which is newer than Debian 12 or Ubuntu 22.04 ship.

The plan now reads the release, and **every check asks the question the build will ask** — whether
`javac` can target 17, whether `node` can parse the syntax the drivers use. Where a distribution
cannot answer at all, the runtime comes from the project that publishes it, pinned to a version and
a SHA-256 per architecture, **with no third-party repository added to the node**.
[Sample Client Code →](docs/SAMPLE_CODE.md)
</details>

## 0.0.7

<details open>
<summary><b>Database Explorer — a database client for the stack you already deployed</b></summary>

A browser-based client for the databases on your canvas, and the point of it is that you never tell
it anything. DBCanvas provisioned them, so it already holds the address, the port, the account and
the password, and it reaches them over the stack's own Docker network — **no port has to be
published to your host, and there is no connection dialog**.

**Five engines, five adapters.** MySQL (Percona Server, PXC, MySQL Community, MariaDB, and the
HAProxy / ProxySQL / MySQL Router endpoints in front of them), PostgreSQL (Patroni, repmgr, Spock),
MongoDB, Valkey and ClickHouse. The tree offers the endpoint a client should actually use —
HAProxy's write port rather than one PXC member, `mongos` rather than a shard, the replica set
rather than a member — with the members listed underneath, because connecting to one on purpose is
most of what a lab is for.

**MongoDB is not dressed up as SQL.** A find has a filter, a projection and a sort; an aggregation
is a pipeline; inputs are Extended JSON so `{"_id": {"$oid": …}}` means what it says. Results travel
twice — as documents with their nesting intact, and as a flattened table so the grid, the chart and
the exports work — and the flattening never replaces the documents.

**Valkey browses with `SCAN`, never `KEYS`,** with a viewer per data type (hash, list, set, sorted
set, stream) and a console that renders a reply structurally instead of dumping protocol. Typing
`KEYS` gets a refusal that explains itself.

**A result grid built for looking at data.** `NULL` is visibly not the empty string — a distinction
that survives sorting, filtering and both exports. Binary is a length and a hex head, not mojibake.
A `BIGINT UNSIGNED` past 2⁵³ keeps every digit. Fifty thousand rows scroll like fifty. Every result
is capped, every query has a timeout, and Cancel stops the work at the database.

**And a chart from any result with a number in it** — bar, line, area, pie, scatter, histogram —
which says so in its header when the numbers on it are the browser's grouping rather than the
query's. [Database Explorer →](docs/DATABASE_EXPLORER.md)
</details>

<details>
<summary><b>PMM Server's own PostgreSQL and Query Analytics, read-only</b></summary>

A PMM Server carries two databases that are extremely useful and normally invisible: `pmm-managed`'s
inventory — every node, service and agent PMM believes exists — and the ClickHouse behind Query
Analytics. Both listen on `127.0.0.1` inside the container, so DBCanvas reaches them by running
their own clients in there and asking for machine-readable output rather than the decorated tables
they print by default.

**Read-only at the database, not by a keyword filter.** PostgreSQL runs every statement inside
`BEGIN READ ONLY` and refuses a write with SQLSTATE `25006`; ClickHouse runs with `readonly=2`,
refuses one with error `164`, and refuses to modify that setting on itself. DBCanvas also declines
the statement before sending it, which gives a better message and is defence in depth — it is
deliberately not the control.

**Writable when a scenario needs it.** An administrator can allow writes to the internal databases
for the installation, and even then a query tab must be armed for it, with a red banner while it is.
A tab left open from before the setting changed cannot write into PMM by pressing Run.
[PMM Server →](docs/DATABASE_EXPLORER.md#pmm-server)
</details>

<details>
<summary><b>The four database tools can target Kubernetes operator clusters</b></summary>

The databases a Percona, CloudNativePG or Crunchy operator deployed inside a K3D frame are now
targets for the **Database Explorer**, the **Data Generator**, the **Query Runner** and the
**Benchmark**. Nothing is read off the canvas: the Services, the pods and the credentials come from
the cluster itself and the operator's own Secrets.

A **LoadBalancer** Service is dialled directly — MetalLB's address comes out of the stack's own
Docker subnet — and a **ClusterIP** one, which is the operator default and has no address outside
the cluster at all, is read by running the database's client inside its pod. The Query Runner and
the Benchmark open many connections and time them, so for them there is **Expose for tools**: a
Service added *beside* the operator's own, never over it, and removed again as easily.

> [!NOTE]
> This one is new and wants more use before it is trusted. It has been exercised against Percona
> PostgreSQL Operator clusters; the PXC, PS, PSMDB, CloudNativePG and Crunchy paths are written from
> each operator's own conventions but have not been run against a live cluster of each.
> [Kubernetes clusters →](docs/DATABASE_EXPLORER.md#kubernetes-clusters)
</details>

## 0.0.5

<details open>
<summary><b>Kubernetes States — a cluster as a board that keeps what died</b></summary>

A new page beside **Operator Summary**, and the opposite tense: that one reads a capture after the
fact, this one watches a cluster now. One column per kind, one card per object, and three things a
table cannot do.

**It colours what is wrong.** A card is red because the object says it is broken — a `Failed` pod, a
container in `CrashLoopBackOff`, a `NotReady` node, a workload with zero ready replicas — and the
property row that caused the colour is red inside it. A completed backup pod is *finished*, not
failed, because a board full of red is a board nobody looks at.

**It lights what moved.** A value that changed since the last sample stays lit for a few seconds and
says what it changed from: `Ready 2/3 (was 3/3)` is a failover, visible without reading anything.

**It keeps what died.** An object missing from a sample is not removed — it stays where it was,
greyed and dashed, until you dismiss it, because the pod that vanished while you were looking at
another card is the one you needed to see.

Beside the board is a rail of panes: an object's **State**, a container's **Logs** (opening on
whichever container is unhealthy, and able to read `--previous` — the only log a `CrashLoopBackOff`
has anything in), and its **YAML**. Any of them can be **pinned**, so the custom resource's state
and the crashing container's log stay on screen while you click through everything else. Reach it
from the menu, or from **Watch Kubernetes states** on a Kubernetes server node.
[Kubernetes States →](docs/KUBERNETES_STATES.md)
</details>

<details>
<summary><b>The same board reads a pt-k8s-debug-collector cluster-dump</b></summary>

Point it at a capture kept by **Diagnostics**, or **upload a cluster-dump** from your machine — a
customer's cluster this installation has never seen reads exactly the same, because the collector's
YAML and `kubectl`'s JSON are the same objects in two encodings. Every rule above applies unchanged:
the same pods come out red for the same reasons, with the same warning events hanging off them.

Every object in the archive becomes a card, including the kinds a live sample leaves alone, so a
capture of an operator DBCanvas has never heard of still comes out complete — the noisy ones start
folded with their count on a chip rather than dropped. A pod offers **what the collector kept for
it**, which is a great deal more than `kubectl logs` would have given you: the logs,
`pt-mysql-summary`'s output, and on a PXC pod the **`innobackup.*.log` backup logs** or on a PG pod
**pgBackRest's own**. **Capture files** lists every file in the archive — certificates and all — so
the answer to *"is there anything in here the board is not showing me"* is no.

And it says what a capture cannot be. A cluster-dump is **one instant**: nothing is changing and
nothing has disappeared, and the board says so rather than implying otherwise. It reports what the
collector itself failed to collect, from the archive's own `errors.txt`. Tick **compare** before
loading a second capture and the whole thing becomes a diff of the first — what changed is lit, what
is gone is a tombstone. Uploads are held **in memory, for an hour, for the account that uploaded
them**, and never written to disk.
[Kubernetes States →](docs/KUBERNETES_STATES.md)
</details>

<details>
<summary><b><code>make install</code> no longer re-probes every repository it just deleted</b></summary>

A first run took people upwards of three hours, and most of it was spent rebuilding a catalog it had
thrown away seconds earlier. `make images` wrote `versions.yaml`, so every image rebuild discarded
everything `make versions` had probed — and `make install` had to run the probe again to get back
what it had just deleted.

The two files are now separate: **`images.yaml` is what was built**, **`versions.yaml` is what is
installable on it**, and neither overwrites the other. `make install` no longer runs the probe at
all, so the catalog committed to this repo survives and the version pickers are populated the moment
DBCanvas comes up. Run `make versions` deliberately — when you want minors released since the last
probe, or have built an OS image that was not there before. An installation that predates the split
keeps working: its image entries are still read out of `versions.yaml` until the next `make images`.
[Getting started →](docs/GETTING_STARTED.md)
</details>

## 0.0.4

<details>
<summary><b>The Stock Market Sim can split its reads to HAProxy's read port</b></summary>

Every simulator resolved an **HAProxy** target to one endpoint — the write port — so a Patroni or
repmgr cluster behind HAProxy took the whole query load on its primary and the replicas sat idle.
HAProxy's read port was configured, published and documented, and nothing ever connected to it.

Tick **Send reads to HAProxy's read port** on a Stock Market Sim linked to an HAProxy node and the
queries that only display — the dashboard, the lists, the report — go to `:5001`, which round-robins
the replicas, while writes keep `:5000`. A read whose answer decides a write stays on the primary
whatever the setting: the row a PUT is about to change, the portfolio an order is placed against.
Otherwise replication lag turns into a write that fails for a reason nothing on screen explains.
For every HAProxy-fronted cluster, PostgreSQL and MySQL alike.
[Simulators →](docs/STACKS.md)
</details>

<details>
<summary><b>A file manager for SeaweedFS buckets</b></summary>

The SeaweedFS node's **Buckets** tab could show you that a backup landed, and nothing else. Now
**Files…** on that tab — or **Bucket file manager** on the node's right-click menu — opens a
two-pane file manager over the buckets themselves.

**Download** an object to your machine. **Upload** files into a folder, by drag-and-drop or from
the button, under the same size ceiling as a node file drop. **Delete** what you no longer want —
it asks first, and takes a folder's contents with it only when the confirmation says so, because a
folder here is a whole backup. Open the second pane and **copy objects from one bucket into
another**, on the same node or on another SeaweedFS node in the stack — streamed container to
container, so nothing lands on the DBCanvas host on the way. What you write is an ordinary S3
object: a database node's `aws s3 ls` sees it with the key, size and ETag you would expect.
[SeaweedFS →](docs/STACKS.md)
</details>

## 0.0.3

<details>
<summary><b>Edit cr.yaml as a form, generated from the operator's own CRD</b></summary>

A Kubernetes server node's panel has a **cr.yaml** tab: the live custom resource as a form built
from the CustomResourceDefinition *that cluster is running*. Nothing is hand-written, so it offers
what this operator version accepts rather than a fixed list that goes stale a release later — and
the whole resource is reachable, with the parts no form can usefully draw (affinity, tolerations,
sidecars) kept as JSON boxes rather than dropped.

Search across every section at once — nobody browses to `backup.pitr.timeBetweenUploads` — and edit
with controls the schema chooses: switches, pickers, bounded numbers, repeatable entries for backup
schedules and storages. **Nothing is sent until you say so.** The footer counts the pending changes,
**Review patch** shows the exact merge patch, **Check** validates it against the API server without
changing anything, and only **Apply** writes. For the four Percona operators.
[Kubernetes frames →](docs/STACKS.md)
</details>

<details>
<summary><b>Point-in-time recovery</b>, two object stores, and kubectl on a Linux Client</summary>

A PXC-operator cluster can run the operator's **binlog collector**, with a **bucket of its own** for
the binary logs — two clusters uploading into one bucket interleave two streams that neither can
replay afterwards. On the **replica end of a replication link it starts switched off**, whatever the
frame says: the seed restore replaces the replica's data and its whole GTID history, so DBCanvas
turns the collector on only once replication is actually *running*, and switches it off again before
any re-seed.

A replication pair may now use **one SeaweedFS node each** — the shape two sites really have. The
restore is handed the source's endpoint by the backup itself, and the source store's credentials are
copied into the replica's cluster under a name of their own.

And a **Linux Client** can be deployed with **kubectl and Helm** already on it, on PATH with
completion and the `k` alias. kubectl is matched to the k3s release of a Kubernetes frame on the
same canvas, because it is only supported one minor version either side of the API server — the one
thing "install the latest" gets wrong, and gets more wrong the longer a stack lives.
[Kubernetes frames →](docs/STACKS.md)
</details>

<details>
<summary><b>Replicate one Kubernetes cluster into another</b></summary>

Draw a link between two **Kubernetes frames that both run the PXC operator**, pick a direction,
and press **Deploy**: the second cluster becomes a replica of the first. It is the one link on the
canvas that joins two *frames* rather than two nodes, because a Kubernetes cluster's identity here
is its frame.

What runs is Percona's own
[*Restore to a new cluster*](https://docs.percona.com/percona-operator-for-xtradb-cluster/latest/backups-restore-to-new-cluster.html)
and [*cross-site replication*](https://docs.percona.com/percona-operator-for-xtradb-cluster/latest/replication.html),
in the order they have to happen in. The source's `cr.yaml` declares the channel and its database
pods each take a LoadBalancer address — a replica in another cluster cannot reach a ClusterIP.
Both clusters build **at the same time**; the replica waits for nothing. Once both are ready a
backup of the source is taken, restored onto the replica, and **only then** is the replica's own
channel attached: attach it any earlier and it asks the source for binary logs it has already
purged, and replication stops with error 1236 instead of starting.

The server node's **Replication** tab shows which end a cluster is, what it reads from, the backup
it was seeded from, and whether the channel is actually running. Pressing Deploy again reconciles
the channel and never re-seeds — a seed replaces the replica's data, so that is a button of its
own. [Kubernetes frames →](docs/STACKS.md)
</details>

<details>
<summary><b>MClusterAdmin</b> — a MongoDB administration panel</summary>

A node that runs [MClusterAdmin](https://github.com/PrzemekMalkowski/mclusteradmin), a
third-party web panel for MongoDB: topology and replica-set status, sharding and the balancer,
current operations, slow queries with `explain`, indexes and profiling, users and roles, and
oplog stats. Its UI is published to a host port like PMM's, so it opens straight from your
browser — no VNC desktop needed. It runs upstream's own published image, pulled at deploy the way
PMM's is (amd64 only, which is what upstream builds).

Every MongoDB node and cluster has an **Add MClusterAdmin credentials** tick, which creates the
two accounts the panel expects when the database deploys: `madmin` for everything it does, and
`madmin-ro` for the monitoring dashboards. Both carry upstream's own least-privilege role sets,
and both deliberately exclude `root` and `clusterAdmin` — the panel cannot drop a database.
[MongoDB nodes →](docs/STACKS.md)
</details>

<details>
<summary><b>Big Hole</b> — MongoDB FTDC in the browser</summary>

[Big Hole](https://github.com/zelmario/Big-hole), a third-party viewer for MongoDB's
`diagnostic.data`, served from a MongoDB node or cluster or a Linux Client that has **Install Big
Hole** on: drag a folder — or a whole support tarball, however it is nested —
onto the page and it decodes and charts it, every metric it can find, with the replica set laid
out so an election is somewhere to land rather than something to hunt for.

It is an install option like the other tools rather than a node of its own: the static app is built
into the DBCanvas image and nginx serves it from the node, with no configuration, because the app
talks to nothing at all — no database, no API, not even DBCanvas.
There is no backend, and nothing you open in it leaves your browser. Open it on **localhost**:
browsers grant a page the on-disk storage this needs only over HTTPS or localhost, and the
node's panel hands you the `ssh -L` line when you are browsing DBCanvas from somewhere else.
[MongoDB nodes →](docs/STACKS.md)
</details>

<details>
<summary><b>Fixes across the app</b></summary>

- A MongoDB node's log and its `diagnostic.data` are **one download**, arriving together under a
  directory named after the node instead of as two files that collide in a downloads folder.
- The **Core Dump Analyzer** shows the whole source file rather than a 29-line window around the
  crashing line, and hands back the `gdb` command line that reproduces the session in your own
  terminal — with this node's paths and library search path already in it.
- A long right-click menu item **wraps** instead of being cut off mid-word.
- Three sidebar icons that were drawing the wrong thing were redrawn: Database Stacks no longer
  looks like the Dashboard, Operator Summary is no longer a beetle, and the Core Dump Analyzer is
  no longer a gem.
- The **Intranet image** is built by `make images`, where it belongs — it is the DNS and CA every
  other node is built against, not an optional extra.
- The **API** page teaches the CLI: download it, put it on your PATH, sign in, and read every
  command it has, without leaving the page to find out how.
</details>
