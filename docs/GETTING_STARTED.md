# Getting started

From an empty machine to a running cluster you can connect to. Already installed? Skip to
[Your first stack](#your-first-stack).

> [!IMPORTANT]
> **DBCanvas is for previewing features, testing and learning — not for production.** It
> deploys disposable lab infrastructure. Nothing is hardened. Do not deploy production infrastructure with it or keep data you care about on it.

- [Install](#install)
- [Open it](#open-it)
- [Where things are](#where-things-are)
- [Your first stack](#your-first-stack)
- [Building one by hand](#building-one-by-hand)
- [Operating a running node](#operating-a-running-node)
- [Connecting to your databases](#connecting-to-your-databases)
- [Putting load on it](#putting-load-on-it)
- [Watching it work](#watching-it-work)
- [Saving a topology for next time](#saving-a-topology-for-next-time)
- [Cleaning up](#cleaning-up)
- [When something goes wrong](#when-something-goes-wrong)

---

## Install

You need **Docker** (Docker Engine on Linux; Docker Desktop, Rancher Desktop or OrbStack on
macOS; Docker Desktop or Rancher Desktop with the WSL2 backend on Windows) and a user that can
use it. DBCanvas uses the Docker socket to create your stacks, which
is a privileged capability: run it on a machine you trust.

Download `dbcanvas` for your system from the
[releases page](https://github.com/jaimesicam/dbcanvas/releases) (`dbcanvas-linux-amd64`,
`dbcanvas-linux-arm64`, `dbcanvas-darwin-arm64`, `dbcanvas-darwin-amd64`,
`dbcanvas-windows-amd64.exe`, `dbcanvas-windows-arm64.exe`), put it on your `PATH` and make it
executable:

```sh
install -m 0755 dbcanvas-linux-amd64 ~/.local/bin/dbcanvas
dbcanvas doctor
```

On macOS, the binary is not notarized by Apple. One downloaded in a browser is quarantined, and
macOS refuses to open it ("cannot be opened because Apple cannot check it for malicious
software"). Clear the flag once after installing it, or download it with `curl`, which does not
set it:

```sh
xattr -d com.apple.quarantine ~/.local/bin/dbcanvas
# or
curl -fLo dbcanvas https://github.com/jaimesicam/dbcanvas/releases/latest/download/dbcanvas-darwin-arm64
```

### Windows

Windows 10 (version 1803 or later) and Windows 11 are supported, on x64 (`amd64`) and Arm
(`arm64`). DBCanvas talks to Docker Desktop or Rancher Desktop through their named pipe
(`//./pipe/docker_engine`); their WSL2 backend runs the nodes. In PowerShell:

```powershell
New-Item -ItemType Directory -Force "$env:LOCALAPPDATA\Programs\dbcanvas" | Out-Null
Move-Item dbcanvas-windows-amd64.exe "$env:LOCALAPPDATA\Programs\dbcanvas\dbcanvas.exe"
[Environment]::SetEnvironmentVariable("Path", "$([Environment]::GetEnvironmentVariable('Path','User'));$env:LOCALAPPDATA\Programs\dbcanvas", "User")
```

Open a new terminal, then run `dbcanvas doctor`. On Windows:

- The binary is signed with Sigstore but not with a Windows code-signing certificate, so
  SmartScreen asks before a downloaded copy first runs: choose **More info**, then **Run anyway**.
- Your account must be able to use Docker: with Docker Desktop, it must be in the
  `docker-users` group.
- The data folder is `%USERPROFILE%\.dbcanvas`. DBCanvas gives it an access list for your
  account and the system only.
- Nodes run in containers. [Nodes that run as virtual machines](VM_NODES.md) need Lima, which
  runs on Linux and macOS only.
- In `dbcanvas cp`, a drive letter is a local path, so `C:/Users/me/a.sql` and
  `C:\Users\me\a.sql` are files on this machine.

The Linux binary also runs inside a WSL2 distribution, with Docker Desktop's WSL integration or
Docker Engine installed in it.

Every file on the release is signed with Sigstore, and `dbcanvas-checksums.txt` lists their
SHA-256 sums: see [Verifying a download](#verifying-a-download).

To build it from a checkout instead (Go and Node.js needed): `make dbcanvas`, which writes
`dist/dbcanvas`. `make dbcanvas-windows`, on Linux or macOS, writes the Windows binaries
`dist/dbcanvas-windows-amd64.exe` and `dist/dbcanvas-windows-arm64.exe`.

`dbcanvas doctor` checks Docker, the architecture, the images, the version catalogues, the
data folder and Lima, and says how to fix anything that fails. Node images that are not on the
host yet are pulled from `ghcr.io/jaimesicam` when a stack first needs them, so the first deploy
of each node type takes longer.

Nodes can also run as virtual machines with their own kernel, when [Lima](https://lima-vm.io) is
installed; without it every node runs in a container. See
[Nodes that run as virtual machines](VM_NODES.md#install-lima).

### Updating

```sh
dbcanvas selfupdate
```

It shows what is new, asks, then downloads the latest release, checks it and puts it in place. The
service restarts if it was running, your nodes keep running, and the previous version is kept beside the
new one. If the new version does not start, the previous one is put back. **Check for updates**, in your
avatar's menu, shows the same news in the browser. See
[`dbcanvas selfupdate`](CLI.md#dbcanvas-selfupdate).

### Verifying a download

`dbcanvas selfupdate` checks what it downloads in this way itself, the signature when `cosign` is
installed. This is how to check a file by hand.

Each release lists the SHA-256 of every binary in `dbcanvas-checksums.txt`, and signs every file
with Sigstore: the signature says the file was built by this repository's release workflow from
the release's tag, and there is no key to trust or lose. Download the binary's `.sigstore.json`
beside it and check both:

```sh
grep ' dbcanvas-darwin-arm64$' dbcanvas-checksums.txt | shasum -a 256 -c -
cosign verify-blob dbcanvas-darwin-arm64 \
  --bundle dbcanvas-darwin-arm64.sigstore.json \
  --certificate-identity-regexp '^https://github.com/jaimesicam/dbcanvas/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

On Windows, compare the checksum in PowerShell; `cosign verify-blob` works the same way there:

```powershell
(Get-FileHash dbcanvas-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
Select-String ' dbcanvas-windows-amd64.exe$' dbcanvas-checksums.txt
```

## Open it

```sh
dbcanvas
```

This starts DBCanvas in the background (if it is not running), opens your browser on it signed
in, and returns the prompt. There is no account to create: whoever runs `dbcanvas` owns it. The
web app listens on `http://127.0.0.1:8080` (or a free port when 8080 is taken), and refuses any
request without a credential, so other users of the machine cannot use it.

- `dbcanvas open --print` prints the sign-in link instead, for another browser or a browser at
  the end of an SSH tunnel. It works once, for 3 minutes.
- On a server with no browser (no display, or over SSH), `dbcanvas` prints the
  `ssh -N -L PORT:127.0.0.1:PORT` tunnel to make from your computer and the link to open there.
  See [Signing in](CLI.md#signing-in-dbcanvas-and-dbcanvas-open).
- `dbcanvas status` shows whether it runs and on which port; `dbcanvas stop` stops it. Stacks
  keep running, and any command that needs it starts it again.
- It stops by itself when no stack is deployed and nothing has used it for 10 minutes.

Settings live in `~/.dbcanvas/config.yaml`; every one has a working default. See
[Configuration](CONFIGURATION.md) and [The `dbcanvas` command](CLI.md).

## Where things are

Every page opens from the **icon rail** on the left: Stacks, Database Explorer, Data tools,
Diagnose, Scratchboard and Kanban, with API and Settings at the bottom. Data tools opens a menu of
its pages; Diagnose opens one page with a tab per tool, on the tab you used last. ⌘K (Ctrl+K) finds any page, stack, node or template, and runs commands
such as **Deploy** or **Add a node** for the stack on screen.

| Section | Pages |
| --- | --- |
| **Workspace** | **Stacks** (design, deploy and operate stacks — where DBCanvas opens), **Scratchboard**, **Kanban** |
| **Data and queries** | **Data Generator**, **Database Explorer**, **Query Runner**, **Benchmark**, **Sample Client Code** |
| **Diagnose** | **Log Summary**, **Stalk Summary**, **FTDC** (MongoDB Diagnosis), **Packets**, **Core dump**, **Investigations**, and for Kubernetes **States**, **Operator Summary** and **Operator debugger** |
| **System** | **API**, **Settings**, and **Profile** in your avatar's menu |

- **Pages keep their state** (scroll position, filters, running work) while you look elsewhere.
- **Two pages side by side:** **Split** in the top bar opens a second pane, and Shift-clicking a
  rail icon or a Diagnose tab opens it there.
- **Hover a `?`** next to any field, panel value, toolbar button or library entry for what it is
  for and when to change it. Turn these off in **Settings → Preferences → Tooltips → Hidden**.
- **Settings has two tabs:** **Preferences** (theme, terminal, tooltips, times, adding nodes,
  Scratchboard) and **Administration** (shared sessions, token lifetime, uploads, writes to
  internal databases, stack history and alerts, the audit log). A link can open one:
  `#settings/administration`.

## Your first stack

The fastest route is a template.

1. Go to **Stacks** → **New stack**.
2. Enter a **Name** and pick a template under **Start from**.
3. Pick a **Lifetime** — the stack is torn down when it elapses. Choose the shortest that covers
   your work. The longest is **30 days**; every stack expires.
4. Press **Create**. The topology appears on the canvas, ready to edit.

![The New stack dialog, with the PXC + ProxySQL + PerfSim template selected](screenshots/getting-started-new-stack.png)

> *Picking a template shows what it builds and how many nodes it takes.*

5. Press **Validate** to check the design without building anything (missing links, impossible
   topologies, clashing host ports).
6. Press **Deploy**. Nodes come up in dependency order and the **Deployment** panel shows each
   step.
7. Wait for the node cards to show **running**.

![A deployed three-node stack: Intranet, Percona Server and VNC, all running](screenshots/getting-started-deployed.png)

> *`running` means the container is up and provisioning finished. A node that failed shows
> `error`, and the Deployment panel shows the failed step. **Console** is there before that: as
> soon as a node's container runs, on its row of the Deployment panel, its side panel and its menu.*

A first deploy downloads packages, so it takes minutes. Later deploys are faster, especially
with **Use Intranet proxy** left on, which caches packages.

## Building one by hand

**Add the Intranet node first.** Other node types stay greyed out until it is on the canvas,
because it provides DNS, the certificate authority, OpenLDAP, mail and a package proxy for the
whole stack.

1. **Add nodes:** pick one in the **Infrastructure Library** on the left, or right-click the canvas
   (or press **A**, or use **+** in the canvas toolbar). The menu suggests what this stack is missing, then lists the lanes; a database is picked as engine,
   topology and distribution, with defaults matching the stack. Type to search everything, templates
   too. (To hide the library column: **Settings → Adding nodes → Canvas menu**.)
2. **Connect them:** drag from one node's port to another — a database to a PMM server, a
   cluster to the ProxySQL in front of it, a backup tool to a SeaweedFS S3 node.
3. **Set options** in the side panel, on its **Settings** tab: OS and version, port export, TLS certificate,
   monitoring.
4. **Validate**, then **Deploy**.

Clusters live inside **frames** — a dashed box around the members. The frame's panel sets
cluster-wide options (name, version, replication mode); each member's panel sets that node's
options.

## Operating a running node

**Right-click a node** for its actions:

![The right-click menu on a running node](screenshots/getting-started-node-menu.png)

The menu is in groups, headed by the node's name. The same actions are at the top of the node's
side panel: **Console**, **Files** and **Restart** as buttons, the rest under **More**.

| Group | Actions |
| --- | --- |
| **Open** | **Console** (a root shell in the browser), **Files** (browse, upload, download, edit, permissions), **Upload files…** (into `/tmp` on the node, like dropping files on its card), each web page by name (**Open webmail**, **Open the stats page**, **Open PMM**) in a new tab or the VNC Browser; on a VNC node, **Open the desktop** in a window |
| **Work with it** | On a database node: **Query in Explorer**, **Generate data**, **Benchmark**, **Run concurrent sessions**, those its engine has, each opening on this node |
| **Investigate** | **Logs**, **Activity…**, **pt-stalk**, **Packets**, **FTDC**, those its engine has, with this node picked |
| **Copy** | **docker exec command** (a shell from your own terminal; **limactl shell command** on a [VM node](VM_NODES.md)), **Client command** (for example `mysql -h ps-01.example.net -u root -p`, to run from another node in the stack), **SSH tunnel command** when `SSH_FORWARDING_HOST` is set under `env:` in `config.yaml` — see [Connecting](#connecting-to-your-databases) |
| **Cluster** | On a cluster member: replication role, rebuild, rolling restart, failure drill, configuration compare, database users |
| **Live** | **Live details**, in the side panel |
| **Download** | On a Percona Server for MongoDB or MongoDB Community node: **diagnostic.data** with its log |
| **Lifecycle** | **Stop** / **Restart** / **Start**. Data survives a stop. |
| **Connect to** | What this node can be connected to (monitoring, keys, sign-in, backups); the same as drawing a line |
| **Delete…** | Asks first, naming the node; a deployed node's container and data go with it. |

The node's image, version, credentials, certificate and provisioning steps are in its side panel.

**Click a node** to open its side panel. A running node opens on **Live details**; choose **Manage**:

![A deployed Percona Server node's panel](screenshots/getting-started-node-panel.png)

> *Manage › **Overview**: what the node is, its network address, what monitors it, and the image
> and container it runs in.*

The tabs depend on the node type — for example **Overview**, **Credentials**, **Certificate**
and **Diagnostics** on a database node, LDAP users and mail on the Intranet, a bucket browser on
SeaweedFS. On database nodes, **Diagnostics** captures a `pg_gather` report or a `pt-stalk`
archive for [Stalk Summary](STALK_SUMMARY.md), and **Certificate** re-issues the server
certificate with a lifetime you choose (see [Stacks](STACKS.md#work-with-deployed-nodes)).

## Connecting to your databases

**1. Web terminal.** Right-click → **Console**. The database client is already
installed. The console opens in a [working window](STACKS.md#working-windows); a second console joins it as a tab.

**2. From another node.** Nodes resolve each other by name, so from any shell in the stack
`mysql -h ps-01.example.net -u root -p` works. The **VNC** node is a desktop with a
browser that resolves the stack's names and trusts its CA — use it for consoles not published
to the host, such as PMM or Keycloak.

**3. From your machine.** Tick **Export DB port to the host** before deploying. Leave **Host
port** at `0` to get a free port; the node's panel shows which. Connect to
`127.0.0.1:<port>`.

Credentials are on the node's **Credentials** tab, and **Passwords** in the stack's toolbar lists
those of every node:

![The Credentials tab, with passwords masked until revealed](screenshots/getting-started-credentials.png)

> *The eye beside a password reveals it. Passwords are generated on the first run and are the same on every node; `dbcanvas passwords` lists them.*

**4. Through an SSH tunnel, when DBCanvas runs on another machine.** Published ports bind to the
server's loopback by default (`CONTAINER_BIND_IP`), so your laptop cannot reach them directly.
Set `SSH_FORWARDING_HOST` under `env:` in `~/.dbcanvas/config.yaml` and right-click a running node → **SSH tunnel
command**. It forwards every port the node publishes to the same port locally, so every address
DBCanvas shows works through the tunnel. The SSH login is your login on that machine (`testuser01@10.0.0.7`)
unless the setting names a fixed `user@`.

## Putting load on it

| Tool | What it does |
| --- | --- |
| [**Data Generator**](DATA_GENERATOR.md) | Fills tables with realistic data at scale. Start here. |
| [**Database Explorer**](DATABASE_EXPLORER.md) | Browse and query any database in your stacks. |
| [**Query Runner**](QUERY_RUNNER.md) | Runs sessions against each other and shows, second by second, who waits for whom: locks, deadlocks, online DDL. |
| [**Benchmark**](BENCHMARK.md) | OLTP, OLAP, read-write and read-only workloads with throughput and latency. |
| **Demo applications** | Canvas nodes that drive continuous traffic — the Stock Market Sim — and Performance Sim, whose stressors make a database misbehave on purpose. Connect one to a database and it runs on its own. |

## Watching it work

| Tool | What it shows |
| --- | --- |
| **PMM** | Add a PMM node and set **Monitored by (PMM)** on your databases; they register at deploy. Open PMM from the VNC desktop, or from your browser if you exported its port. |
| **Stacks** | Each stack's state, last hour of load and lifetime, what needs attention, recent activity, and this machine's CPU, memory and disk. |
| [**Log Summary**](LOG_SUMMARY.md) | Several nodes' logs on one timeline, sorted by severity. |
| [**Packets**](PACKETS.md) | Captures traffic on a node, or along a path of several, and decodes MySQL, PostgreSQL, MongoDB or Valkey. |
| [**Stalk Summary**](STALK_SUMMARY.md) / [**MongoDB Diagnosis**](FTDC_SUMMARY.md) | Charts and findings from a pt-stalk archive or MongoDB diagnostic data. |
| [**Kubernetes States**](KUBERNETES_STATES.md) | A board of every object in a Kubernetes cluster: red when broken and why, every change recorded, and the board as it was at any moment. |

## Saving a topology for next time

- **Export → Save as template…** (designer toolbar) saves the canvas as a reusable template. Passwords,
  host paths and fixed host ports are not saved, so a template can be shared as a `.json` file.
- **Export → Stack file** downloads the whole stack as one file, to import elsewhere.
- **Insert template…** (designer toolbar) adds a saved topology to the current canvas. Nodes you can only have one
  of (Intranet, Keycloak, VNC desktop) are reused, clashing hostnames are renumbered, and the
  changes are reported.

Details: [Templates](STACKS.md#templates--save-a-topology-deploy-it-again).

## Cleaning up

![The stack list: each stack's state, engines, nodes, last hour of load and lifetime](screenshots/getting-started-stacks.png)

- **Destroy…** (designer toolbar) removes every container and volume but keeps the design, so you
  can deploy again. Data is lost. It asks first, naming the stack and how many nodes go.
- **Delete** (**⋯ → Delete…** on the Stacks page) removes the stack and its containers. Tick several
  rows to delete them together.
- **Lifetime** — a stack is torn down automatically when it expires.

If the Stacks page shows more running than you expect, look there first.

## When something goes wrong

| Problem | What to do |
| --- | --- |
| **"Docker is not running"** | Docker does not answer where DBCanvas reaches it. Start it (Docker Desktop, Rancher Desktop, OrbStack, Colima, or `sudo systemctl start docker`); the banner over every page goes away by itself within 15 seconds, or press **Check again**. Meanwhile stacks can be designed, but deploys, terminals and the file manager wait, and commands that act on containers (`up`, `down`, `rm`, `exec`, `cp`, `query`, `datagen run`, `packets run`, `queryrun run`, `perfsim run` and others) stop with the same message. Nothing about your stacks is lost: their containers start again with Docker, and the bell says when it stopped and when it was back. `dbcanvas doctor` shows the endpoint it tried. |
| **A deploy failed** | Open the Deployment panel and read the step that failed. The rest of the stack keeps running so you can investigate, and the failed node's **Console** still opens while its container runs. |
| **A node shows `error`** | Right-click → **Console** and check the service (`systemctl status`, then its log). The Deployment panel shows how far provisioning got. |
| **A deploy sits on one step** | Open **Console** on that node's row of the Deployment panel: the node need not be running, only its container. `ps -ef` shows what the set-up is running. |
| **"Add an Intranet node first"** | Add the Intranet node; the rest of the library becomes available. |
| **A port is already taken** | A fixed **Host port** clashes with something else. Set it back to `0`. |
| **A version is missing from a picker** | Run `dbcanvas versions update`. See [Troubleshooting](CONFIGURATION.md#troubleshooting). |
| **A published port is unreachable** | Check **Export … to the host** is ticked. If DBCanvas runs on another machine, use an [SSH tunnel](#connecting-to-your-databases). |

---

## Next

- [Stacks](STACKS.md) — every node and cluster type, and everything the canvas can do
- [Feature guides](README.md) — one page per tool
- [Configuration](CONFIGURATION.md) — `config.yaml`, node passwords, troubleshooting
- [The `dbcanvas` command](CLI.md) — stack files, tokens and every command
- [Architecture](ARCHITECTURE.md) — how it is built
