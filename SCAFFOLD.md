# DBCanvas — how it is built

This file lays down the foundation: what DBCanvas is, the stack, the repository, the build, the
runtime, the store, the core contracts every feature sits on and the web shell, with no features
yet. IMPLEMENTATION.md builds every feature on it, area by area.

## What DBCanvas is

DBCanvas is one Go program, `dbcanvas`, run by one person (the owner) on their own macOS, Linux
or Windows machine. The owner draws database stacks on a canvas, deploys them as containers or VMs,
and works on the running nodes from the browser or the command line.

**Build**
- It drives the Docker daemon already on the machine through the Docker Engine API over the unix
  socket, or the named pipe on Windows (no SDK). A node runs as a container, or optionally as a Lima
  VM (`limactl`).
- It serves the embedded React SPA and the JSON API on one port, keeps its metadata in SQLite in
  the data folder, and provisions stack containers by Docker API calls plus commands run inside
  them. There is no agent, no message bus, no scheduler and no container for DBCanvas itself.
- Limits:
  - one owner account: no sign-up, no roles, no password sign-in;
  - listens on `127.0.0.1` only;
  - release binaries for linux, darwin and windows on amd64 and arm64; no VM nodes on Windows;
  - nodes are `linux/amd64` or `linux/arm64` only;
  - a database with another schema version is refused, never migrated;
  - a Docker socket proxy is not supported: DBCanvas creates privileged containers and mounts the
    socket into helpers, so a proxy would not reduce what it can do.

**Contracts** — binary name `dbcanvas`; release assets `dbcanvas-<os>-<arch>`
(`.exe` on Windows).

## Tech stack and version policy

**Build**
- Go: `go 1.26.10` in `app/go.mod`, module `dbcanvas`, CGO off. HTTP is the standard library with
  Go 1.22+ mux patterns (method and `{wildcards}`). Direct dependencies:
  `github.com/Microsoft/go-winio` (the Windows named pipe), `github.com/coder/websocket`,
  `github.com/go-sql-driver/mysql`, `github.com/jackc/pgx/v5`, `github.com/klauspost/compress`,
  `go.mongodb.org/mongo-driver` (v1), `go.yaml.in/yaml/v3`, `golang.org/x/crypto`,
  `golang.org/x/sys`, `modernc.org/sqlite` (pure-Go SQLite, no ORM), `sigs.k8s.io/yaml`.
- Web (`app/web/package.json`, `"type": "module"`, licence `GPL-3.0-only`): React 19 and
  react-dom; Vite 8 with `@vitejs/plugin-react` 6 (build options under `rolldownOptions`);
  Tailwind CSS 4 through `@tailwindcss/vite`, CSS-first (`@import "tailwindcss"` and
  `@theme inline` in `src/index.css`, no `tailwind.config.js`); `@xterm/xterm` 6 and
  `@xterm/addon-fit`; `rrweb` (session recording); `yaml` pinned exactly to `2.9.1`; fonts
  `@fontsource-variable/geist` and `@fontsource-variable/geist-mono`. Icons are inline SVG.
- `vite.config.js`: plugins react and tailwindcss; `build.rolldownOptions.output.postBanner` adds
  a `/*! … */` legal comment to every JS file naming DBCanvas, `GPL-3.0-only`, the source
  repository, that the file bundles third-party code under its own licences, and `/licenses/`
  (`postBanner` because the minifier drops comments); dev server on
  port 5173, `host: true`, proxying `/api` and `/licenses` to `http://localhost:8080`.
- Version policy: dependencies stay on the newest stable releases (no pre-releases), at or above
  the majors above. Lockfiles `app/go.sum` and `app/web/package-lock.json` are committed; CI
  installs with `npm ci`, uses Node 24, and reads the Go version from `app/go.mod`
  (`go-version-file`).

**Decisions**
- Fonts are bundled, not loaded from a CDN — because labs often have no route out.
- The JS banner is a post-minify legal comment — because the bundle carries MIT/ISC/BSD code whose
  notice must travel with it, and the minifier drops a plain banner.

**Check** — `cd app/web && npm ci && npm run build`; `cd app && go vet ./ && go test ./`.

## Repository layout

| Path | Holds |
|---|---|
| `app/` | the Go program, `package main` |
| `app/web/` | the React SPA: `src/`, `smoke/`, `licenses/generate.mjs`, `scripts/` (screenshot helpers) |
| `app/cmd/dbcanvas-relay/` | static TCP/tun forwarder copied into containers that have no bash |
| `app/internal/seal/` | encryption at rest |
| `app/internal/pagerpanic/` | Pager Panic bank and monitor logic |
| `app/internal/clustercadet/` | Cluster Cadet packs, labs and progress |
| `app/core_readers/` | the readers gdb runs on a core, one folder per product, embedded |
| `app/dexchecks/`, `app/dexnotebooks/`, `app/pkt_recipes/`, `app/perfsim_scenarios/`, `app/queryrun_scenarios/` | built-in checks, notebooks, capture recipes and scenarios (YAML), embedded |
| `app/*_unix.go`, `app/*_windows.go` | what differs by system: private folder, engine lock, control socket, Docker pipe, detaching, disk space |
| `app/catalog/`, `app/bundle/`, `app/relaybin/` | build outputs embedded into the binary; only a `README.md` is in git |
| `app/scripts/go-third-party-licenses.sh` | Go licence collector |
| `app/testdata/` | test fixtures |
| `images/` | node image Dockerfiles (`debian`, `rhel`, `intranet`, `vnc`, `k8scollector`, `kubeadm`) and `build.sh`, `service.sh`, `apps.sh`, `versions.sh`, `platform.sh`, `adopt.sh` |
| `scripts/` | `verify.sh`, `release.sh`, `registry.sh`, `e2e.sh`, `e2e/<matrix>.sh`, `screenshots.mjs`, `opsmatrix.py` (writes `app/opsmatrix.yaml`) |
| `stocksim/`, `perfsim/`, `pagerpanic/`, `clustercadet/` | simulators, each its own Go module |
| root | `Makefile`, `VERSION`, `versions.yaml` and `versions-arm64.yaml` (committed catalogues), `images.yaml` (generated: what this host built or pulled), `CHANGELOG.md`, `README.md`, `docs/`, `LICENSE` (GPL-3.0), `THIRD_PARTY_NOTICES.md`, `dist/` (build output) |

**Pitfalls**
- `.gitignore` excludes `*.log` but re-includes `app/testdata/**/*.log` (log-summary fixtures).
  Upstream operator `cr*.yaml` and CRD fixtures are ignored by name and fetched by hand.

## Build

The `Makefile` builds one self-contained binary that embeds the SPA, the catalogues, the relay
forwarders and a bundle of files the features need at run time.

### VERSION and the binary
**Build**
- `VERSION` holds one line, the release (`<major>.<minor>.<patch>`). `make` reads it
  (`VERSION ?= $(shell cat VERSION)`) and stamps `main.appVersion`. An unstamped build reports
  `dev`.
- `make dbcanvas`: `relaybin` and `catalog`, then `npm ci && npm run build` in `app/web`, then
  `make bundle`, then
  `CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w -X main.appVersion=$(VERSION)" -o ../dist/dbcanvas .`
- `make dbcanvas-windows`: the same, cross-compiled into `dist/dbcanvas-windows-<arch>.exe` for both
  architectures.
- Embeds:

| Make target | Fills | Embedded by |
|---|---|---|
| (web build) | `app/web/dist` | `app/main.go` `//go:embed all:web/dist` |
| `relaybin` | `app/relaybin/dbcanvas-relay-linux-<arch>.gz`: `./cmd/dbcanvas-relay` for linux/amd64 and linux/arm64, `gzip -9` | `app/noderelay.go` `//go:embed relaybin` |
| `catalog` | `app/catalog/`: copies of `versions.yaml`, `versions-arm64.yaml` | `app/catalogembed.go` `//go:embed catalog` |
| `bundle` | `app/bundle/` (below) | `app/bundle.go` `//go:embed all:bundle` |

- `app/bundle/` holds `images/` (every `images/*.Dockerfile`), `pagerpanic/` (`pagerpanic/banks/*`),
  `clustercadet/packs/`,
  `licenses/` (`LICENSE`, `THIRD_PARTY_NOTICES.md`, `THIRD_PARTY_LICENSES-go.txt` from
  `app/scripts/go-third-party-licenses.sh` over `.` and `./cmd/dbcanvas-relay`,
  `THIRD_PARTY_LICENSES-web.txt` from `app/web/licenses/generate.mjs`, `k3d.LICENSE` fetched at the
  pinned `k3dVersion` from `app/k3dbin.go`, `big-hole.LICENSE`), and `bighole.tar.gz`: Big Hole
  (github.com/zelmario/Big-hole) built in `node:20-alpine` at `bigHoleRef` from `app/bighole.go`,
  rebuilt only when `app/bundle/.bighole-ref` differs. `make bundle` needs node_modules, Docker and
  the network.

**Decisions**
- The catalogue is embedded — because a downloaded binary must work without a checkout.
- The relay forwarder is embedded — because k3s nodes have no bash, nc or socat to relay through.

**Pitfalls**
- The Go package does not compile without `app/web/dist`; CI's container job creates an empty
  `web/dist/.keep`.
- A build without bundle, relaybin or catalog still compiles (each directory holds a README); the
  features then report what is missing (doctor "not in this build").
- `bigHoleRef` must be the same everywhere it is pinned.

### Images and their release tag
**Build**
- `make images`: `images/build.sh` (systemd bases; a failed base is skipped and reported, and the
  target continues), then `images/service.sh all` and `images/apps.sh`. Failures after the bases
  are reported and the rest still builds. It writes
  `images.yaml` only. Single images: `intranet-image`, `vnc-image`, `k8scollector-image`,
  `kubeadm-image`, `stocksim-image`, `perfsim-image`, `pagerpanic-image`, `clustercadet-image`.
- `make versions`: `images/versions.sh` probes the images in `images.yaml` into `versions.yaml`
  (amd64) or `versions-arm64.yaml` (`DOCKER_PLATFORM=linux/arm64`); `ONLY` (comma-separated
  `percona`, `upstream`, `haproxy`) re-probes those groups and keeps the others as recorded. It
  takes hours and no other target runs it.
- `make pull-images` (`scripts/registry.sh pull`), `make publish-images` (`registry.sh push`),
  `make adopt-images` (`images/adopt.sh`): see Testing and release.
- Image release tag: `imageRelease()` in `app/instance.go` is `"v" + appVersion`;
  `image_release` in `images/platform.sh` prints `v$(cat VERSION)` (or `vdev`). Every DBCanvas
  image carries it:

| Image | Tag |
|---|---|
| systemd bases | `dbcanvas-systemd:<os>-<ver>-<arch>-v<VERSION>` |
| Intranet | `dbcanvas-intranet:oraclelinux-9-<arch>-v<VERSION>` |
| VNC desktop | `dbcanvas-vnc:ubuntu-24.04-<arch>-v<VERSION>` |
| Kubernetes collector | `dbcanvas-k8scollector:debian-12-<arch>-v<VERSION>` |
| Kubeadm node | `dbcanvas-kubeadm:ubuntu-24.04-<k8s arch>-v<VERSION>` |
| demo apps | `dbcanvas-<app>:v<VERSION>` and `dbcanvas-<app>:v<VERSION>-<arch>` |

- `images/platform.sh` is the one platform resolver for the scripts and reads only the
  environment (no `.env`): `host_platform` (docker info Architecture, else `uname -m`, mapped to
  `linux/amd64` or `linux/arm64`, else an error), `check_platform` (exactly one of the two; a list
  is an error), `resolve_platform` (`DOCKER_PLATFORM` else host), `resolve_k8s_platform`
  (`K8S_PLATFORM` else host), `run_k8s_platform` (`DOCKER_PLATFORM` without `K8S_PLATFORM` selects
  the Kubeadm image's arch too), `home_platform`, `other_platform_entries` (keeps the other arch's
  `images.yaml` entries), `versions_file` (`versions-arm64.yaml` for arm64, else `versions.yaml`),
  `image_release`.

**Contracts** — Make targets above; `main.appVersion`; `dist/dbcanvas`; env `DOCKER_PLATFORM`,
`K8S_PLATFORM`, `IMAGE_REGISTRY`, `ONLY`, `MATRIX`, `E2E_KEEP`.

**Decisions**
- Images are tagged by release — because installations of different releases sharing one Docker
  daemon must not replace each other's images.
- `make images` tolerates failures after the bases — because those builds reach npm, GitHub,
  Percona and Maven Central.
- The Kubeadm node image follows `K8S_PLATFORM`, not `DOCKER_PLATFORM` — because a Kubernetes node
  under emulation cannot create pod sandboxes.

**Pitfalls**
- `versions_file` must match `versionsFilePathFor` in `app/versions.go`, and `image_release` must
  match `imageRelease`; tests guard both.
- `make images` must build every image the app names.

**Check** — `make dbcanvas && dist/dbcanvas version`; `app/instance_test.go`
`TestImageReleaseMatchesScripts`; `app/platform_test.go` `TestVersionsFileFollowsThePlatform`;
`app/bighole_ref_test.go` `TestBigHoleRefIsPinnedEverywhere`, `TestMakeImagesBuildsEveryImage`,
`TestExtraImageCatalogAgreesWithTheScripts`.

## Runtime

The `dbcanvas` command starts a background service on demand and talks to it over a unix socket in
the data folder; the browser signs in with a one-time link the command prints or opens.

### The `dbcanvas` command
**Build**
- `main` runs `os.Exit(runCLI(os.Args[1:]))`. `runCLI`, in order:
  1. unless the first argument is `help`, `--help`, `-h`, `version`, `--version` or `-v`: create
     the data folder and apply `config.yaml`;
  2. set `instanceName` from `DBCANVAS_INSTANCE`, else `soloInstance()`;
  3. record which of `DOCKER_PLATFORM` and `K8S_PLATFORM` were set (`platformsSet`);
  4. default `DOMAIN=example.net` in the environment; `DOCKER_PLATFORM` is left to the service
     (see Platforms) and only a stand-in for this process is used until then;
  5. dispatch.
- One table, `cliCommands` in `app/cmd_table.go`, drives the help text, `commands --json` and each
  command's flag set (`cmdFlags`). Flags may come before or after positional arguments
  (`parseInterspersed`).

| Command | Flags and notes |
|---|---|
| `open` (also no arguments) | `--print` |
| `ls` | `--json` |
| `export STACK` | `-o FILE` |
| `up [NAME]` | `-f FILE\|-`, `--node SPEC`…, `--ttl` (30m to 30d), `--label k=v`…, `--data NODE=SCENARIO`…, `--platform amd64\|arm64`, `--dry-run`, `--wait`, `--timeout 1h`, `--json` |
| `down STACK`, `rm STACK` | tear down; delete |
| `exec STACK NODE -- CMD…` | NODE may be an analysis client's `coreclient-…` id; `--user`, `--timeout` (≤1h), `-i` (stdin ≤16 MiB), `--json` |
| `cp STACK SRC DST` | one side is `NODE:/path` |
| `token create NAME`, `token ls`, `token rm ID` | `--scope`, `--days 30`, `--own-stacks`, `--label`, `--max-ttl`, `--deny` |
| `passwords [NAME \| STACK [NODE]]` | the password settings, or a stack's accounts (`--all`) |
| `datagen scenarios\|run\|fill\|jobs\|import\|forget\|drop` | Data Generator |
| `perfsim scenarios\|show\|run\|check\|status\|stop\|runs\|export\|report\|compare` | Performance Sim |
| `queryrun presets\|show\|run` | Query Runner |
| `query`, `check`, `members`, `notebook ls\|run` | Database Explorer |
| `packets recipes\|show\|run\|cleanup` | Packets |
| `k8s ls\|watch\|why`, `k8s record start\|stop\|status\|export` | Kubernetes States |
| `operator ls\|passes\|trace\|snapshot\|recipes\|run\|do\|make\|unmake\|report\|markers` | Operator Debugger |
| `opsummary list\|read\|capture\|compare\|ask\|copy\|still\|report\|file` | Operator Summary; a FILE needs no service |
| `coreclient ls\|rm\|rebuild` | the hidden clients that analyse cores |
| `cadet validate\|new-lab\|selftest` | Cluster Cadet packs |
| `kinds` | `--json`; needs no service |
| `commands` | `--json` → `{version, commands}` |
| `status` | `--json`; never starts the service |
| `stop`, `doctor`, `network check`, `rotate-key`, `version`, `help` | |
| `selfupdate` | `--check`, `--yes`, `--json`; restarts the service only if it runs |
| `versions [update\|reset]` | |

- Aliases: `list`, `password`, `tokens`, `token new|list|revoke|delete`. The hidden `_service`
  argument runs the service.
- A command that needs the service calls `withDBCanvas` → `ensureService`, then sends HTTP to
  `http://dbcanvas` dialled on the control socket (`ctl{}`). An error body
  `{"error":…, "issues":[…]}` becomes the message, with each error-level issue appended.
- `STACK` resolves by exact name, numeric id, then case-insensitive name (`ctl.findStack` over
  `GET /api/stacks`). `NODE` resolves by label, id, then label in any case (`findNode`).
- `up`: `-f` cannot be combined with NAME, `--node`, `--ttl` or `--label`. `NAME --node …` becomes
  a stack file `{apiVersion, kind: Stack, name, nodes, ttl?, labels?}` (`composeStackFile`). The
  file is parsed locally (`parseStackFile`) and `--platform` checked before the service starts;
  then `POST /api/stacks/apply` `{file, dryRun, platform}` returns a plan (`printPlan`: `+ - ~` and
  `=` resolved versions); unless dry, a valid plan is deployed with `POST /api/stacks/{id}/deploy`.
  `--wait` polls `GET /api/stacks/{id}` every 3 s until no node is pending, where a running node
  whose progress says configuring still counts as pending.
- `ls` state (`stackState`): expired; failed (a node in error); running (all running); deploying
  (deployed, not all running); not deployed.
- `GET /api/cli/help` serves `cliUsage` with the data folder, for the API page.

**Contracts** — exit status 0 ok, 1 error, 2 usage error (`errUsage`, flag errors), 3 deploy failed
(`errDeployFailed`); `exec` exits with the command's own status (124 on timeout); the tools' commands
give their outcome as the status, which their help states (3 for `--fail-on` and for a wait that ran
out); `-h` on a command exits 0 (`errExit`). API paths used: `/api/stacks`, `/api/stacks?detail=1`,
`/api/stacks/apply`, `/api/stacks/{id}/deploy`, `/api/stacks/{id}/destroy` (`down`),
`DELETE /api/stacks/{id}` (`rm`), `/api/stacks/{id}/stackfile`,
`/api/stacks/{id}/nodes/{nid}/exec`, `…/fs/download?path=`, `…/fs/upload`.

**Decisions**
- One table for help, `commands --json` and flag parsing — because they then cannot drift.
- Every command returns the prompt at once and long work continues in the service; `up` without
  `--wait` returns once the deploy has started.

**Pitfalls**
- `instanceName` is a package variable initialised at program load, before `config.yaml` is read;
  `runCLI` must set it again after applying the config.
- `exec` without `--` treats everything after `STACK NODE` as the command.

**Check** — `app/cmd_table_test.go` `TestCommandTableMatchesTheDispatcher`,
`TestUsageListsEveryCommandAndFormats`, `TestEveryFlagParsesAndReads`,
`TestComposeStackFileIsAStackFile`, `TestExecArguments`, `TestNodePath`,
`TestStackStateFromItsNodes`.

### The background service
**Build**
- There is no start command. `ensureService(dir)`: if the control socket answers, done. Otherwise
  rotate `dbcanvas.log` to `dbcanvas.log.1` above 10 MiB; start `os.Executable() _service` with
  stdin `/dev/null`, stdout and stderr appended to `<data>/dbcanvas.log`, detached
  (`detachedProcAttr`: `Setsid`; on Windows no console and a process group of its own), the environment
  inherited; poll the socket for up to 60 s. A child that exits cleanly (another
  service holds the lock) is not a failure; keep polling. On failure report the last 5 log lines
  written since the start.
- `runService`: take the engine lock (`errEngineRunning` → exit 0 quietly), install a
  SIGINT/SIGTERM context, start `watchDataDir`, `recordBinary`, then `runServer`.
- `runServer`, in order: export `DB_PATH=<data>/dbcanvas.db`; refuse an invalid instance name;
  `useDataTempDir` (`<data>/tmp`, emptied); `OpenStore`; Docker client on `dockerSocket()`; Lima
  (`NewLima(limaHomeFor(dir))`, optional, then `resumeVMs`); `applyBundle`; `detectPlatforms`;
  `applyNodePasswords`; `ensureOwner`; register routes; host-port guard and image pull hook;
  `reseedHostPorts`; `failInterruptedDeployments`; background loops (reaper, live watch, perf-sim
  conditions, Pager Panic sync, Cluster Cadet sync, deep-instrumentation reverter, token maintenance,
  share reaper, Docker check, Kubernetes States alarms and kept recordings, Operator Summary's trash,
  retention and series, analysis-client reaper, armed cores);
  extra handlers (browse proxy, `GET /licenses/`, the SPA at `/`, `GET /start/{token}`,
  `/api/solo/*`); wrap the handler as `browseFallback` → `noStoreAPI` → activity counter; start
  `watchIdle` and `watchBinary`; listen; serve the control socket with the same handler.
- Port: always `127.0.0.1`. `APP_PORT` when set (busy → retry every 0.5 s for 15 s, then fail);
  else 8080, and when that is busy any free port. `soloURL` is `http://127.0.0.1:<port>`.
- Idle stop: `soloKeepAlive` counts deployments with a container or in `pending`/`provisioning`,
  Lima VMs among them (`container_id LIKE 'dbc-%'`), deploys in flight, and requests in flight
  (browsers, websockets, guests, waiting commands; `GET /api/solo/status` excluded). When all are
  zero and the last request finished more than `DBCANVAS_IDLE_GRACE` ago (default `10m`, a Go
  duration), the service stops. It checks every min(30 s, grace/2), at least every 1 s.
- Binary watch: every 10 s compare the executable's size and mtime with those at start. When
  changed, no deploy runs and nothing is connected: set `restartRequested`, stop, release the lock
  and `syscall.Exec` the same path with `_service` (same pid, same log); on Windows start a new process
  and exit (`reexecService`).
- Data-folder watch: every 10 s, if `engine.lock` on disk is not the locked inode
  (`stillOurs`), stop. On exit the control socket is removed only if it is still this process's
  (`os.SameFile`).
- Servers get 5 s to shut down.
- `dbcanvas status` (`GET /api/solo/status`): pid, url, version, instance, startedAt, keepAlive,
  idleGraceSeconds, hostArch, defaultArch, kubernetesArch, binaryUpdated. `dbcanvas stop`
  (`POST /api/solo/stop`): answers `{stopping, keepAlive}`, stops after 100 ms; the command waits
  up to 10 s for the socket to go.

**Contracts** — hidden argument `_service`; `<data>/dbcanvas.log` and `.1`; env
`DBCANVAS_IDLE_GRACE`, `APP_PORT`, `DEPLOYMENT_TIMEOUT` (integer minutes or a Go duration, default
60m), `DOCKER_SOCK` / `DOCKER_HOST`.

**Decisions**
- The service lives as long as the longest-lived stack plus the grace — because expiry and VM links
  run in it; after a reboot it catches up on the next command.
- `Setsid` — so closing the terminal or Ctrl-C does not reach it.
- A busy default port moves to a free one, a busy configured port waits 15 s — because the start
  link carries the port, and the holder of a configured port may be an orphan service stopping.
- Restart on binary replacement waits for no deploys and no connections — so an open tab or a
  deploy is never cut.
- Status requests are not activity — so `dbcanvas status` cannot keep the service alive.

**Pitfalls**
- The child inherits the command's environment, so `config.yaml` and the defaults set in `runCLI`
  reach the service. A settings change takes effect only after `dbcanvas stop`.
- Deleting the data folder under a running service would leave an orphan holding the port;
  `watchDataDir` with `stillOurs` stops it.
- The Docker socket path used for bind mounts on macOS is `/var/run/docker.sock` (the daemon's, in
  its VM), not the client's path (`daemonSocket`).

**Check** — `app/ctlsock_test.go` `TestEngineLockIsExclusive`,
`TestEngineLockNoticesTheFolderReplaced`, `TestBinaryUpdated`; `app/daemonsocket_test.go`
`TestDaemonSocketIsTheDaemonsPath`; `app/soloconfig_test.go`
`TestDeploymentTimeoutTakesMinutesOrADuration`.

### Docker's endpoint, and Docker not running
**Build**
- Endpoint: `DOCKER_SOCK`, else `DOCKER_HOST`, else the Docker CLI's current context
  (`dockerContextSocket`), else `/var/run/docker.sock`, or on Windows the named pipe
  `npipe:////./pipe/docker_engine` (`dialPipe`).
- A connection that finds nothing listening is `errDockerDown`, whose text says Docker is not running and
  how to start it on this system, wherever it surfaces.
- `watchDocker` checks every 15 s. A change, down or back up, is one notification. While nothing answers
  and no endpoint was set, each check looks where the context points now.
- The service starts and the browser opens without Docker. A command that acts on containers asks for a
  check and stops with how to start Docker (`withDocker`). The page shows a banner over every page with
  Check again (`DockerNotice.jsx`).

**Contracts** — `GET /api/system/docker`, `POST /api/system/docker/check`.

**Decisions**
- Nothing in the database changes while Docker is down — because the stacks are still there, and their
  containers come back with it.

**Check** — `app/dockerstate_test.go` `TestDockerDownErr`, `TestCheckDockerTransitions`,
`TestDockerGate`, `TestDockerFoundWhereTheContextPointsNow`; `app/dockerpipe_test.go`
`TestDockerPipePath`; smoke 'docker down: the banner says where nothing answers and how to start it, and
goes when it is back'.

### Data folder, engine lock and control socket
**Build**
- Data folder: `DBCANVAS_DATA` (made absolute), else `~/.dbcanvas`. Created 0700; an existing
  folder with group or other bits is chmod 0700 or refused (`ensureDataDir`). On Windows an access list
  grants the owner and the system alone (`makeDirPrivate`).
- Engine lock: `flock(LOCK_EX|LOCK_NB)` (Windows: `LockFileEx`) on `engine.lock`, which holds the pid. One
  service per data folder.
- Control socket `<data>/dbcanvas.sock`: created under umask 077 and chmod 0600; any stale socket
  file is removed first (the lock holder owns the path). When that path is
  over 100 bytes the socket is `<16 hex of SHA-256(folder)>.sock` in a short folder of the user's own
  (`ctlShortDir`: `/tmp/dbcanvas-<uid>`; on Windows `dbcanvas` in the temporary folder), which must be a
  real folder, the user's and closed to everybody else.
- Every request on the socket acts as the owner: `ctlSocketHandler` sets
  `principal{User: owner, Socket: true}` and `requireScope` passes socket requests through.
  `/api/solo/start-link`, `/api/solo/status`, `/api/solo/stop` and `/api/solo/passwords` answer
  only on the socket.

| File in the data folder | Holds |
|---|---|
| `config.yaml` | settings |
| `dbcanvas.db` | the store (WAL) |
| `dbcanvas-encryption.key` | the encryption key |
| `dbcanvas.log`, `dbcanvas.sock`, `engine.lock` | service log, control socket, lock |
| `versions.yaml`, `versions-arm64.yaml` | downloaded catalogues |
| `assets/<version>/` | the unpacked bundle |
| `bin/k3d-<version>` | the pinned k3d |
| `lima/` | Lima home (`DBCANVAS_LIMA_HOME`) |
| `ptstalk/`, `k8sdumps/`, `recordings/`, `ftdc/`, `packets/`, `mongodiag/` | kept archives, captures and MongoDB Diagnosis workspaces |
| `k8sstates/` | Kubernetes States recordings |
| `cases/` | investigations |
| `core-uploads/`, `core-readers/` | cores being uploaded; kept results of the core readers |
| `opdebug/`, `opdebug-builds/` | kept passes, operator sources; debuggable builds |
| `perfsim/runs/`, `clustercadet/` | recorded Performance Sim runs; Cluster Cadet progress |
| `queryrun/scenarios/`, `scenarios/`, `checks/`, `notebooks/`, `datagen-files/` | the owner's Query Runner and Data Generator scenarios, checks, notebooks and imported files |
| `tmp/` | temporary files, emptied at start |

**Decisions**
- The socket's file permissions are its whole authentication — because the folder is the owner's
  alone.

**Pitfalls**
- Unix socket paths are limited (about 104 bytes on macOS, 108 on Linux and Windows): work the path out
  with `ctlSocketPath`, on both sides.
- `DB_PATH` must be set so recordings and archives land beside the database, not in the service's
  working directory.

**Check** — `app/ctlsock_test.go` `TestCtlSocketActsAsTheOwner`, `TestSoloInstanceIsValid`;
`app/ctlsock_path_test.go` `TestCtlSocketPathShortStaysLongMoves`; `app/platform_windows_test.go`
`TestPrivateDACL`.

### Browser sign-in
**Build**
- Start link: `POST /api/solo/start-link` (socket only) mints 32 random bytes as hex, kept in
  memory for 3 minutes, single use, and answers `{url, publicUrl?}`: `soloURL + "/start/<tok>"` and,
  with `PUBLIC_URL` set, `PUBLIC_URL + "/start/<tok>"` (one token, two addresses). 409 when the
  service is not serving a browser.
- `GET /start/{token}` consumes the token; on success `issueSession` and 303 to `/`; otherwise a 403
  page "This link has expired".
- Session: cookie `dbcanvas_session`, 32 random bytes hex, HttpOnly, SameSite=Lax, Secure only over
  TLS, 7 days; stored as SHA-256 in `sessions`.
- `dbcanvas` / `dbcanvas open` starts the service, gets a link and opens it (`open` on macOS,
  `rundll32` on Windows, `xdg-open` otherwise). In an SSH session (`SSH_CONNECTION` or `SSH_TTY`) or
  on Linux without `DISPLAY`/`WAYLAND_DISPLAY` it prints the `ssh -N -L PORT:127.0.0.1:PORT
  user@host` line and the link instead. `--print` prints the `127.0.0.1` link, then the `publicUrl`
  one.
- `soloGuard` on the browser port, in order:
  1. `Host` must be `127.0.0.1`, `localhost` or `[::1]` with the port, or `PUBLIC_URL`'s host;
     else 421.
  2. A request other than GET/HEAD/OPTIONS, or a websocket upgrade, whose `Origin` is outside those
     hosts → 403.
  3. A credential is required: a valid bearer token, a live session cookie, a live shared-session
     guest cookie, or a live join path (`/join/<tok>`, `/api/join/<tok>/…`, only when guest
     sessions are allowed).
  4. Without one, only `GET|HEAD /start/…`, `/licenses/…` and the SPA's static files answer (not
     `/`, `/index.html`, `/api/…` or the browse prefix); everything else is 401 (JSON for `/api`
     and upgrades, a short HTML "Open DBCanvas from the terminal" page otherwise).
- `noStoreAPI` sets `Cache-Control: no-store` on every `/api/` answer before the handler runs.
- An unmatched `/api/…` path is a JSON 404 naming `GET /api/meta/endpoints`; any other unknown path
  serves `index.html` (`spaHandler`).

**Decisions**
- No passwords: the start link from the owner-only socket is the sign-in — so a link found in
  history signs no one in (single use, 3 minutes).
- Host and Origin checks — because a `127.0.0.1` port is still reachable by DNS rebinding and by
  cross-site requests from any page the browser opens.
- Static files are public — because they are the same code as the binary and the join page needs
  them before a guest has a cookie.
- `/api/` is no-store — because stack ids restart at 1 when the data folder is replaced, and a
  cached answer would describe another stack.
- Unmatched `/api` paths are a JSON 404, not `index.html` with 200 — because scripts would read the
  page as success.

**Pitfalls**
- The page itself (`/`) must not be served without a credential.
- A guest cookie is valid only while the guest is waiting or admitted and the session is live
  (`liveGuest`).

**Check** — `app/soloweb_test.go` `TestSoloGuard`, `TestStartLinkWorksOnce`,
`TestSoloGuardLetsGuestsIn`, `TestNoBrowserOnAServer`, `TestStartLinkOnPublicURL`;
`app/nostore_test.go` `TestNoStoreAPI`, `TestDeletedStackGoneIsNotCached`.

### API tokens and the route table
**Build**
- Secret `dbc_` + base64url(32 random bytes), shown once in the create response. Stored as SHA-256
  hex (`token_hash`, unique) with a display prefix (`dbc_` + 8 characters). Name required, cut to 64
  characters.
- Every route in `app/api_routes.go` carries `Auth`, `ReadOnly`, `NoToken`, `GuestOK` and `Media`.
  Scopes rank `read` < `write` < `admin`: `read` allows GET and POSTs marked `ReadOnly`; `write`
  (the default) allows everything the browser can do; `admin` adds routes with `Auth: authAdmin`
  (system settings, images, doctor). A websocket route needs `write`, except the share group
  (`routeScope`, `scopeAllows`).
- `requireScope` wraps every route: socket requests pass; guest requests go to `serveGuest`; cookie
  sessions are resolved and pass; bearer tokens are resolved (revoked or expired → 401), refused on
  `NoToken` routes (403; `POST /api/tokens`, `POST /api/stacks/{id}/share`,
  `POST /api/share/sessions`, `POST /api/share/sessions/{sid}/link`), scope-checked (403 naming
  `dbcanvas token create NAME --scope <need>`), limit-checked, and their last use noted.
- Expiry: `days` (0 = never), clamped to the system setting `maxTokenDays` (default 90, range
  1–365); the command defaults to 30. Revoking keeps the row (`revoked_at`). Last-used stamps are
  buffered in memory and flushed every 60 s; tokens expired or revoked more than 30 days ago are
  purged hourly.
- Limit (`limit_json`): `ownStacks` (only stacks this token created, `stacks.created_by_token`),
  `labels` (the stack must carry all of them), `maxTtl` (a TTL, 30m to 30d: none above it on create, no
  extend), `deny` (node and frame types it may not deploy). A
  stack-limited token may call `/api/stacks/{id}/…` for stacks within its limit, plus only:
  `GET /api/stacks` (filtered), `GET /api/stacks/events`, `POST /api/stacks`,
  `POST /api/stacks/compose`, `POST /api/stacks/apply`, `GET /api/stacks/compose/kinds`,
  `GET /api/stacks/design/catalog`, `GET /api/me`, `GET /api/templates`,
  `GET /api/templates/{id}`, `GET /api/templates/{id}/export`, `GET /api/meta/endpoints`,
  `GET /api/cli/help`, `GET /api/meta/openapi.json`, `GET /api/setup/status`, and any
  `GET /api/catalog/…`. A label-limited token's labels are merged into every stack it creates; a
  conflicting label is an error.
- Creating a token posts a `token.created` notification.

| Method and path | Purpose |
|---|---|
| `GET /api/tokens` | `{tokens, maxDays}` |
| `POST /api/tokens` | `{name, scope, days, limit}` → 201 `{token, secret}` |
| `DELETE /api/tokens/{id}` | revoke |

Header `Authorization: Bearer dbc_…` (scheme case-insensitive).

**Decisions**
- A token can never create tokens — so a leaked token cannot mint a longer-lived one.
- SHA-256, not bcrypt — because the secret has 256 bits of entropy and is checked on every request.
- `dbc_` prefix — so secret scanners and greps find leaked tokens.
- Last-used is batched — because SQLite runs on one connection and a write per request would queue
  every API call behind it.
- A read token cannot open a terminal or debugger websocket even though it is a GET.

**Pitfalls**
- A label-limited token must not create a stack it then cannot see, or relabel one out of its
  reach (`labelsForNewStack`).
- A malformed or missing id under `/api/stacks/{id}` is left to the handler, not the limit check.

**Check** — `app/apitokens_test.go` (`TestTokenSecretShape`, `TestTokenAuthRefusals`,
`TestScopeAllows`, `TestRequireScopeEnforcement`, `TestTokenCannotMintTokens`, `TestTokenExpiry`,
`TestMaxTokenDaysFromSetting`, `TestTokenUsageIsBatched`, `TestPurgeKeepsRecentlyDeadTokens`,
`TestReadTokenKeptOutOfShells`); `app/tokenlimit_test.go` `TestTokenLimitRoutes`,
`TestTokenLimitByLabel`; `app/tokenlimit_extra_test.go` `TestTokenMaxTTL`,
`TestTokenDeniedNodeTypes`, `TestTokenApplyStaysInItsStacks`, `TestTokenLimitValidate`;
`app/api_routes_test.go` `TestRouteScopes`.

### config.yaml
**Build**
- `<data>/config.yaml` is written on first run (0600) from a template with every key commented out.
  It is decoded with yaml.v3 `KnownFields(true)`, so an unknown key is an error; an empty or
  all-comment file means no settings. A malformed file stops every command with the file name and
  error.
- Every setting is an environment variable; the file only sets them, below the environment (a
  variable already set wins). Every command except help and version applies it.

| Key | Variable |
|---|---|
| `instance` | `DBCANVAS_INSTANCE` |
| `port` | `APP_PORT` |
| `publicUrl` | `PUBLIC_URL` |
| `domain` | `DOMAIN` |
| `dockerSocket` | `DOCKER_SOCK` |
| `platform` | `DOCKER_PLATFORM` |
| `imageRegistry` | `IMAGE_REGISTRY` |
| `deploymentTimeout` | `DEPLOYMENT_TIMEOUT` |
| `networkRange` | `DBCANVAS_NETWORK_RANGE` |
| `env:` | any variable by name, matching `^[A-Z][A-Z0-9_]*$` (node passwords, `CONTAINER_BIND_IP`, `SSH_FORWARDING_HOST`, `K8S_PLATFORM`, `EXPERIMENTAL`, `EOL`, `DBCANVAS_IDLE_GRACE`, `DBCANVAS_CATALOG_URL`, `DBCANVAS_LIMA_HOME`, `K3D_BIN`, `DBCANVAS_NODE_DIAL`, `DBCANVAS_ENCRYPTION_KEY_PATH`, …) |

- Defaults: `DOCKER_PLATFORM` and `K8S_PLATFORM` the Docker host's architecture, `DOMAIN`
  `example.net`, instance
  `dbcanvas-<login>`, `IMAGE_REGISTRY` `ghcr.io/jaimesicam` (`off` or `none` disables pulls).

**Decisions**
- One mechanism (environment variables) serves scripts and the file; unknown keys are refused — so a
  typo is never silently ignored.

**Check** — `app/soloconfig_test.go` `TestSoloConfig`.

### Node passwords
**Build**
- The settings are the keys of `exampleSecrets` (`app/doctor.go`): `APP_PASSWORD`,
  `REPL_PASSWORD`, `MONITOR_PASSWORD`, `CLUSTER_PASSWORD`, `CLUSTERCHECK_PASSWORD`,
  `ORCHESTRATOR_PASSWORD`, `MYSQL_ROOT_PASSWORD`, `MYSQL_ADMIN_PASSWORD`, `POSTGRES_PASSWORD`,
  `VALKEY_PASSWORD`, `PROXYSQL_ADMIN_PASSWORD`, `MONGODB_ADMIN_PASSWORD`, `MCLUSTERADMIN_PASSWORD`,
  `MCLUSTERADMIN_RO_PASSWORD`, `PMM_ADMIN_PASSWORD`, `GRAFANA_PASSWORD`, `EVEREST_PASSWORD`,
  `KEYCLOAK_PASSWORD`, `KEYCLOAK_USER_PASSWORD`, `VNC_PASSWORD`, `PMM_PASSWORD`,
  `SAMBA_PASSWORD`.
- At service start `applyNodePasswords`: a setting present in the environment (including config
  `env:`) is used and marked in `passwordsSet`; otherwise the generated value from
  `node_passwords` (sealed, AAD `node_passwords.value:<name>`) is used, generated and stored the
  first time. The value is exported with `os.Setenv`, and provisioning reads it from the
  environment.
- Generated values: 20 characters (`VNC_PASSWORD` 8) from `abcdefghijkmnopqrstuvwxyz`,
  `ABCDEFGHJKLMNPQRSTUVWXYZ` and `23456789`, at least one of each, shuffled with crypto/rand.
  `PMM_ADMIN_PASSWORD` is kept in its `pmmPolicyPassword` form (12+ characters, upper, lower,
  digit, symbol).
- `dbcanvas passwords [NAME]` (`GET /api/solo/passwords`, socket only) lists name, value, source
  (`generated` | `config`), `replaced` (a config value differs from a generated one nodes may have)
  and `pmm3`. NAME is case-insensitive and may omit `_PASSWORD`.

**Decisions**
- Generated once, never regenerated — because running nodes use them; a setting with no stored
  value is generated at the next start.
- Letters and digits only — so values are safe inside the SQL, shell and config files provisioning
  writes; one of each kind for Samba's complexity policy.
- Doctor warns when a setting equals its published example value (`defaultSecrets`).

**Pitfalls**
- An override applies only to nodes built after it; `replaced` explains the difference.

**Check** — `app/nodepasswords_test.go` `TestNewNodePassword`, `TestNodePasswordsAreGeneratedOnce`,
`TestPMMAdminPasswordShownAsPMMUsesIt`; `app/doctor_test.go` `TestNodePasswordsAreDocumented`,
`TestDefaultSecrets`.

### Encryption key and sealed secrets
**Build**
- `app/internal/seal`: AES-256-GCM with a 32-byte raw key in a file: `dbcanvas-encryption.key`
  beside the database, or `DBCANVAS_ENCRYPTION_KEY_PATH`; written 0600 (directory 0700), generated
  on first open.
- Sealed value: `"v1:" + base64url(0x01 | keyID[4] | nonce[12] | ciphertext+tag)`; keyID is the
  first 4 bytes of SHA-256(key), shown as 8 hex characters. The AAD binds each value to
  `table.column:row`, so a ciphertext copied elsewhere does not open. The empty string seals and
  opens to empty. Errors: `ErrWrongKey`, `ErrBadSeal`.
- The store records the key id in `app_settings.encryption_key_id` and refuses to start with
  another key (the sealed columns are listed under Store).
- `dbcanvas rotate-key`: stop the service over the socket if it runs; take the engine lock (retry
  10 s); require the database; write the new key to `<key>.new`; re-seal every sealed column in one
  transaction and record the new key id; rename the key to `<key>.old` and `.new` to the key. The
  command tells the owner to back up the new key and delete `.old`.

**Decisions**
- The key lives outside the database — so a copy of the database alone is ciphertext.
- The keyID is in every value — so a wrong key is told apart from corruption.
- Rotation needs the database closed — hence the stop and the lock.

**Pitfalls**
- A new sealed column must be added to `sealedColumns` with its AAD expression, or rotation leaves
  it under the old key.

**Check** — `app/internal/seal/seal_test.go` (`TestSealOpenRoundTrip`, `TestOpenRefusesWrongPlace`,
`TestOpenRefusesWrongKey`, `TestOpenRefusesTamperAndPlaintext`, `TestLoadOrCreate`,
`TestKeyPath`); `app/encryption_test.go` `TestRotateKey`.

### Instance naming
**Build**
- `DBCANVAS_INSTANCE` (config `instance`), default `dbcanvas-<login>` (login lowercased, invalid
  characters and dots → `-`), or `dbcanvas-solo` when that is invalid (`soloInstance`).
- Valid: `^[a-z][a-z0-9]*(-[a-z0-9]+)*$`, at most 40 characters, not `dbcanvas-dbcanvas`, no
  dash-separated part all digits, no part `s<digits>`. The service refuses to start otherwise.
- Names: containers `<instance>-<stackID>-<sanitised node id>`, stack network
  `<instance>-stack-<stackID>`, helpers `<instance>-<kind>-<n>`. Teardown sweeps by
  `<instance>-<stackID>-`. Ownership is the instance prefix followed directly by a numeric stack id
  (`stackIDFromInstanceName`). K3D clusters carry `instanceTag()` (the instance without
  `dbcanvas-`); the plain instance `dbcanvas` keeps untagged K3D cluster names (`k3dLegacyNames`).

**Decisions**
- No all-digit or `s<digits>` parts — because those would read as a stack id or a K3D stack scope
  in another installation's names.
- At most 40 characters — because it prefixes container and K3D node host names (limit 63).
- Default per OS login — so several people can share one Docker host.

**Pitfalls**
- Ownership must not be claimed by prefix alone (`dbcanvas` vs `dbcanvas-jane-3-pg`).

**Check** — `app/instance_test.go` `TestValidInstance`, `TestLegacyInstanceNames`,
`TestInstancesDoNotClaimEachOther`, `TestK3DDeployedCluster`, `TestDeploymentContainerName`.

### Stack networks and the network range
**Build**
- `NetworkEnsure(name)` keeps an existing network as it is. Otherwise it picks a free /24 and
  creates a bridge with `Subnet` the /24, `IPRange` its lower half (Docker assigns containers
  there), `Gateway` the first host, `AuxiliaryAddresses` the VM addresses (`vmAuxAddresses`). The
  upper half is for K3D MetalLB blocks. On "overlaps" (another user took it) the subnet joins the
  avoid list and the pick retries, up to 10 times.
- Search space: `DBCANVAS_NETWORK_RANGE` (comma-separated IPv4 CIDRs, each /24 or larger), else
  `10.0.0.0/8`. The search starts at FNV-32a(instance) mod the number of /24s and wraps.
- Avoided: every Docker network's subnet; the daemon's default address pools (`/info`
  `DefaultAddressPools`, else `172.16.0.0/12` and `192.168.0.0/16`); this host's interfaces and, on
  Linux, routes; Kubernetes ranges `10.42.0.0/16`, `10.43.0.0/16` and the kubeadm pod and service
  CIDRs.
- `dbcanvas network check` (no service needed) prints every avoided range with its reason and the
  next /24 for this instance.

**Contracts** — `DBCANVAS_NETWORK_RANGE` / `networkRange`; `stackPrefix` 24; error `errNoSubnet`.

**Decisions**
- DBCanvas chooses subnets itself — because Docker's default pools give each network a /16 and run
  out at about 31 networks per host.
- Default pools are avoided entirely — because a network inside one makes Docker skip the whole
  pool.
- The start is seeded by instance — so users of one host spread out.

**Pitfalls**
- Networks reached only through the default gateway (corporate LAN, VPN) are invisible to the
  check; set `networkRange` for them.

**Check** — `app/subnets_test.go` `TestPickSubnet`, `TestSubnetSearchSpace`,
`TestLowerHalfAndGateway`, `TestMetalLBBlocksInASlash24`.

### Platforms
**Build**
- `pullPlatform()` is `DOCKER_PLATFORM` (fallback `linux/amd64`), `platformArch()` its arch;
  `k8sPlatform()` is `K8S_PLATFORM` (fallback `linux/amd64`), `k8sArch()` its arch.
  `normalizePlatform` accepts `amd64` or `arm64` with or without `linux/`.
- At service start `detectPlatforms` asks Docker for its architecture (5 s; `hostArchName` maps
  arm/aarch64 → arm64 and x86_64/amd64 → amd64), records `a.hostArch`, and sets each of
  `DOCKER_PLATFORM` and `K8S_PLATFORM` to `linux/<host arch>` unless `platformsSet` says the
  user set it (config.yaml or the environment). Both default to the Docker host's architecture.

**Contracts** — `DOCKER_PLATFORM`, `K8S_PLATFORM`; status fields `hostArch`, `defaultArch`,
`kubernetesArch`.

**Decisions**
- Kubernetes nodes default to the Docker host's native architecture — because under emulation
  containerd cannot create pod sandboxes.
- Node images default to the Docker host's architecture too, not the `dbcanvas` binary's — because
  the daemon runs the images, and an amd64 binary under emulation or a daemon elsewhere differs.

**Pitfalls**
- Whatever stand-in the command puts in its own environment must not reach the service as if the
  user had set it: `platformsSet` is recorded before any default is applied and passed on, so
  `detectPlatforms` can still replace an unset value.

**Check** — `app/platforms_test.go` `TestHostArchName`; `app/platform_test.go`
`TestArchOrFollowsTheInstallationPlatform`, `TestNodeImagesFollowThePlatform`.

### Doctor
**Build**
- `GET /api/system/doctor` (admin) → `{status, version, checks: [{name, status, detail, fix?}]}`;
  `status` is `ok`, `warn` or `fail`, and the top-level one is the worst.
- Checks: docker (ping; permission denied → `usermod` hint); architecture; base images (missing
  ones are pulled on demand: ok); intranet image; catalogue per arch (none, no date, or older than
  60 days → warn); data folder (open to others → fail); disk space (< 1 GB fail, < 5 GB warn);
  encryption key (database without key → fail); node passwords (example values → warn); stack
  networks (next /24, or fail); k3d (pinned path or a download note; missing → warn); bundled files
  (Big Hole, node Dockerfiles, Pager Panic banks, licences, through their variables; missing →
  warn); vm nodes, vm qemu `<arch>`, kvm (optional; never fail).
- `dbcanvas doctor` starts the service and prepends a `service` check (warn when the binary was
  updated). If the service cannot start, it adds a failing `service` check pointing at the log and
  runs the checks in-process (with `applyBundle`). Exit 1 when any check fails.

**Decisions**
- In-process fallback — so a service that will not start still gets a diagnosis.

**Check** — `app/doctor_test.go` `TestDoctorWithoutDocker`, `TestVersionsGeneratedAt`,
`TestSystemSettingsNameDefaultSecretsToTheOwnerOnly`.

### Version catalogue
**Build**
- Path per arch (`versionsFilePathFor`): amd64 reads `versions.yaml`, arm64 `versions-arm64.yaml`;
  arm64 never falls back to `versions.yaml`. `VERSIONS_FILE` names a file whose folder holds both
  and nothing else is looked at; otherwise the first existing of `<data>/<name>`, `./<name>`,
  `../<name>`, else the embedded copy `embedded:<name>` (all in `versionsFilePathFor`;
  `openCatalog` opens the path it returns, file or embedded).
- `dbcanvas versions` shows each arch's catalogue, and the built-in one when a file overrides it.
  `versions update` downloads both files from `DBCANVAS_CATALOG_URL` (default
  `https://raw.githubusercontent.com/jaimesicam/dbcanvas/main/`), 60 s timeout, at most 16 MiB;
  it requires `versions_generated_at` and at least one image, keeps a file only when it is newer
  than both the embedded copy and any download already in the data folder, and renames it
  atomically into the data folder. `versions reset` removes the downloads. A running service uses an update from its next
  deploy.

**Decisions**
- One catalogue per architecture — because repository contents differ by arch and a probe on one
  must not overwrite the other.
- Download only on request — because labs may be air-gapped.

**Check** — `app/soloversions_test.go` `TestVersionsUpdate`; `app/catalogembed_test.go`
`TestEmbeddedCatalogIsReadWithoutAFile`; `app/arch_catalog_test.go`
`TestCatalogHoldsBothArchitectures`.

### Update check
**Build**
- `GET /api/dashboard/updates`, called only when the owner presses "Check for updates" in the
  avatar menu, 15 s timeout. It reads
  `https://api.github.com/repos/jaimesicam/dbcanvas/releases/latest` (tag → latest, release page,
  asset `dbcanvas-<GOOS>-<GOARCH>` bare or archived, never `.sigstore.json`), compares with
  `compareVersions`, and reads `app/whatsnew.go` at that tag from raw.githubusercontent.com, parsed
  with `go/parser`, for the notes between current and latest.
- Response `{current, latest, available, dev?, releaseUrl, download, asset, notes, notesError?,
  checkedAt}`; 502 when GitHub is unreachable.
- `dbcanvas selfupdate` (`app/selfupdate.go`): refuse a build of one's own; the same check; ask, or
  `--yes`; lock `.<name>.update.lock` beside the binary; refuse while a deploy runs; download beside the
  binary; SHA-256 from `dbcanvas-checksums.txt`, its signature with `cosign` when installed (identity
  `release.yml@refs/tags/v<version>`); run `version`; `POST /api/solo/stop?unlessDeploying=1`; take the
  engine lock; copy the database to `dbcanvas.db.before-<version>`; swap, keeping `<name>.previous`; start
  and wait for the new version, or put binary and database back.
- `compareVersions`: integer segments, a missing one is 0, a non-numeric suffix is ignored; `dev`
  is newer than any release.

**Decisions**
- Nothing phones home on a timer — because hosts may be air-gapped or proxied.
- On Linux and macOS the swap links the old binary to its second name, then renames the new one over the
  path — so a kill at any moment leaves a working binary there.
- Notes are parsed from the Go source — so the check shows exactly what the new binary will show.

**Check** — `app/updatecheck_test.go` `TestParseReleaseNotesMatchesCompiledNotes`,
`TestCheckForUpdates`, `TestReleaseAssetIsTheBinaryNotItsSignature`; `app/version_test.go`
`TestCompareVersions`; `app/selfupdate_test.go`.

### Bundle unpacking and the relay forwarder
**Build**
- `applyBundle(dataDir)` (service start and in-process doctor) unpacks the embedded `bundle/` into
  `<data>/assets/<appVersion>/` (directories 0700, files 0600) unless `.complete` there holds this
  bundle's fingerprint; anything else is wiped and redone. It then sets, where unset and present,
  `DBCANVAS_IMAGES_DIR` → `images`, `PAGERPANIC_BANKS` → `pagerpanic`, `CLUSTERCADET_PACKS` →
  `clustercadet/packs`, `DBCANVAS_LICENSE_DIR` → `licenses`, `BIGHOLE_TARBALL` → `bighole.tar.gz`.
- Relay: `relayBin(arch)` gunzips the embedded forwarder; `installRelayBin` copies it to
  `/tmp/.dbcanvas-relay` (0755) through the archive API the first time a container needs it,
  remembered per container id (`forgetRelayBin` when `/tmp` was wiped). The forwarder answers the
  handshake `dbcanvas-relay-ok\n`, which must match `relayOK` in `app/nodedial.go`.

**Decisions**
- Unpacked once per version — so an upgrade gets its own copy and old ones do not interfere.

**Check** — `app/licenses_test.go` `TestLicenses`; doctor "bundled files".

## Store

All metadata lives in one SQLite file in the data folder.

### SQLite
**Build**
- `<data>/dbcanvas.db`, opened with `modernc.org/sqlite`; `db.SetMaxOpenConns(1)`; pragmas
  `journal_mode=WAL`, `foreign_keys=ON`, `busy_timeout=5000` (`OpenStore`).
- The whole schema is `CREATE TABLE IF NOT EXISTS` on open, then `PRAGMA user_version = 1`
  (`schemaVersion`). A database that has tables and another `user_version` is refused at open:
  "made by an earlier release of DBCanvas and cannot be opened by this one — move its data folder
  aside to start fresh". There are no migrations.
- Core tables:

| Table | Keeps |
|---|---|
| `users` | the owner: name, sealed profile fields, `settings_json` |
| `sessions` | SHA-256 of each browser session cookie, `expires_at` |
| `stacks` | `name` (unique, NOCASE), `ttl`, `status` (`draft`\|`deployed`\|`expired`), `created_at`, `expires_at`, `design_json` (sealed), `backend`, `labels_json`, `created_by_token` |
| `deployments` | one row per built node, PK `stack_id`+`node_id`, `ON DELETE CASCADE` from `stacks`: `container_id`, `state` (`pending`\|`provisioning`\|`running`\|`stopped`\|`error`), `config_json`, `secrets_json` (sealed), `progress_json` |
| `stack_tombstones` | ids of deleted stacks |
| `notifications` | the owner's notifications |
| `ptstalk_archives`, `k8s_dumps` | index rows for files on disk beside the database, not keyed to a deployment so they outlive the node |
| `stack_templates` | saved templates (designs sanitised of secrets) |
| `app_settings` | key/value system settings |
| `api_tokens` | token hashes, scope, limit, expiry, revocation |
| `node_passwords` | generated node passwords (sealed) |

- Feature tables are declared beside their code and created in the same pass: `shareSchema`,
  `hostPortsSchema`, `kanbanSchema`, `scratchboardSchema`, `watchSchema`, `toolRunsSchema`,
  `casesSchema`, `coreSecretsSchema` (with `audit_log`), `k8sAlarmsSchema`, `k8sClustersSchema`,
  `k8sRecordingsSchema`, `opsMarksSchema` and others. The Database Explorer's history, saved
  statements and parameters are created on first use (`dexReady`).
- Stack names are unique case-insensitively: `idx_stacks_name ON stacks(name COLLATE NOCASE)` plus
  `stackNameTaken` → `ErrStackNameTaken`; `FreeStackName` appends ` 2`, ` 3`, ….
- `Deployment.ContainerName` is derived on read, never stored (`deploymentContainerName`): the
  instance container name, or for a k3s node its config's `container` (`k3d-<cluster>-server-0`
  for a server). `Stack.Backend` is always `docker`.
- JSON: Stack `{id, name, ttl, status, createdAt, expiresAt, design, backend, labels,
  createdByToken}`; Deployment `{stackId, nodeId, containerId, state, config, secrets, progress,
  containerName}`.

**Decisions**
- No migrations: a database with another `user_version` is refused at open — because a
  half-opened database fails later on a missing column.
- One connection — because pure-Go SQLite under WAL with concurrent writers returns "database is
  locked".
- Archives and dumps on disk with an index table — because blobs would bloat every database backup.

**Check** — `app/scratchboard_test.go` `TestAnEarlierDatabaseIsRefused`; `app/stackname_test.go`
`TestStackNamesAreUnique`, `TestFreeStackName`.

### Encryption at rest
**Build**
- After the schema, `setupEncryption` loads or creates the key and records its id in
  `app_settings.encryption_key_id`. A key whose id differs is refused; a freshly generated key that
  does not match is deleted again.
- Sealed columns (`sealedColumns`, AAD `<table>.<column>:<row key>`): `users.first_name`,
  `last_name`, `email`; `stacks.design_json`; `deployments.secrets_json` (AAD
  `…:<stack_id>:<node_id>`); `share_guests.name`, `email`; `share_messages.author`, `body`;
  `kanban_boards.name`; `kanban_columns.name`; `kanban_cards.title`, `description`;
  `kanban_card_links.links`; `scratchboards.data`; `dex_state.data`; `node_passwords.value`;
  `k8s_clusters.config`; `core_secrets.value`.
- Not sealed: `stack_templates.design_json` (sanitised instead), `deployments.config_json`
  (non-secret by convention), sessions, tokens, share links and guest cookies (stored only as
  SHA-256 hashes).

**Check** — `app/encryption_test.go` `TestCredentialsAreSealedAtRest`, `TestOpenRefusesAnotherKey`,
`TestRotateKey`.

### The owner account
**Build**
- Exactly one account. `ensureOwner` runs in `runServer` before anything listens: it returns
  `Store.Owner()` (lowest id) or creates it named after the OS login (lowercased,
  `[^a-z0-9._-]+` → `-`, trimmed of `-` and `.`; fallback `owner`) and stamps this build's release
  notes as seen (`stampWhatsNewSeen`).
- No password: the browser signs in by start link, the socket acts as the owner, scripts use API
  tokens. `SessionUser` hashes the cookie, deletes an expired session and returns the owner.
- Profile: first name, last name, email (sealed), and an avatar id from a fixed set.
- `requireAdmin` (routes with `Auth: authAdmin`) admits the owner's browser, the socket or an
  admin-scope token, never a shared-session guest.
- There are no roles, per-stack owners or user filters; every stack belongs to the one account
  (`loadOwnedStack` checks authentication only).

| Method and path | Purpose |
|---|---|
| `GET /api/setup/status` | version and who the caller is: `{version, authenticated, user, guest?}` |
| `GET /api/me` | the account: `{id, username, createdAt, firstName, lastName, email, avatar, token?}`; `token` `{id, name, prefix, scope, createdAt, expiresAt?}` is the API token the request used |
| `PUT /api/me/profile` | save name, email, avatar |
| `GET /api/avatars` | the avatar set |
| `POST /api/auth/logout` | end the browser session |

**Decisions**
- The owner is named after the OS login — because the socket and SSH forwarding use that login.

**Check** — `app/profile_test.go` `TestNamesAreSealedAtRest`, `TestProfileValidation`,
`TestUpdateProfile`.

### Settings: preferences and system settings
**Build**
- Preferences are per account and follow the user across browsers: JSON in `users.settings_json`.

| Field | Values (default first) |
|---|---|
| `theme` | `system`, `light`, `dark` |
| `deploymentBackend` | `docker` |
| `nodeLibrary` | `docked`, `menu` |
| `tooltips` | `on`, `off` |
| `scratchboard` | `on`, `off` |
| `timeZone` | `local`, `utc` |
| `terminalTheme` | `follow`, `dark` |
| `whatsNewSeen` | free-form version string |
| `profileLater` | bool |

- `normalize()` replaces any unrecognised value with its default and never touches
  `whatsNewSeen`. Other theme ids map to a mode (`normalizeTheme`): `glass-light`, `solarized`
  → `light`; `glass-dark`, `midnight`, `synthwave`, `forest` → `dark`.
- The PUT is seeded from the stored settings before decoding, so a client that omits
  `whatsNewSeen` cannot blank it. Turning `scratchboard` from on to off deletes every kept board
  before saving.
- System settings are instance-wide `app_settings` rows:

| Key | Default and range |
|---|---|
| `maxUploadBytes` | 4 GiB, 1 MiB–1 TiB |
| `maxTokenDays` | 90, 1–365 |
| `internalWrites` | on only when `"1"` |
| `allowGuestSessions` | off |
| `maxGuestMinutes` | 120, 5–120 |
| `sessionRetentionDays` | 90, 0–3650 (0 keeps forever) |
| `recordingRetentionDays` | 30, 1–3650 |
| `liveWatchSeconds` | 30, 15–600, 0 off |

- Out-of-range values are clamped, not rejected. Retention and watch fields absent from a PUT body
  keep the stored value (0 is meaningful). Saving purges share sessions past retention at once;
  turning guest sessions off ends every live one (`endAllShares("revoked")`).
  `internalWritesAllowed()` reads the row on every request.
- Derived read-only fields ride on the system payload: `hostArch`, `defaultArch`,
  `kubernetesArch`, `vmArch`, `vmTypes`, `vmUnavailable`, `limaHome`, `defaultSecrets` (not shown
  to guests), `sshForwarding {enabled, user, host, port}` from `SSH_FORWARDING_HOST`,
  `experimental` (`EXPERIMENTAL`), `eol` (`EOL`), `publicUrl` (`PUBLIC_URL`). The PUT ignores them
  on input and derives them again on output.

| Method and path | Purpose |
|---|---|
| `GET`, `PUT /api/me/settings` | preferences |
| `GET /api/system/settings` | system settings and derived fields |
| `PUT /api/system/settings` | save (`authAdmin`) |

**Decisions**
- Settings as key/value rows — so a new knob needs no schema change.
- Preferences on the account, not in localStorage — so they follow the user and survive a browser
  reinstall.
- `tooltips` is a string where `""` means on — because a bool's zero value would silently turn
  explanations off for rows and clients that never set it.
- `internalWrites` is a system setting plus a per-tab arm (`dexQueryRequest.AllowWrites`) —
  because a stray write to PMM's own databases breaks PMM.

**Pitfalls**
- Normalising `whatsNewSeen` re-opens the release notes on every save.
- A client echoing the whole system object must not be able to set derived fields.

**Check** — `app/whatsnew_test.go` `TestNewAccountsAreStamped`,
`TestNormalizePreservesWhatsNewSeen`, `TestSettingsPutCannotBlankWhatsNewSeen`;
`app/settings_test.go` `TestUserSettingsNormalize`, `TestScratchboardDefaultOn`,
`TestTerminalThemeDefaultFollow`, `TestTooltipsDefaultOn`, `TestUserSettingsRoundTrip`,
`TestProfileLaterIsRemembered`, `TestOldThemesKeepTheirMode`, `TestTimeZoneDefaultLocal`.

## Core contracts

Four shapes that every feature plugs into: the design document a stack is drawn as, the design
catalogue that describes every type in it, validation as a list of issues, and the engine and
deploy state machine that turn a design into running nodes. The concrete types, rules, endpoints
and per-feature behaviour are in IMPLEMENTATION.md.

### The design document
**Build**
- A stack's design is one JSON document, sealed in `stacks.design_json`:
  `{nodes: [], frames: [], edges: [], view}`. The canvas saves exactly `{nodes, edges, frames,
  view}`.
- Go reads it as `designDoc{Nodes []designNode, Frames []designFrame, Edges []designEdge}`.
  `designNode` and `designFrame` are flat structs holding every option any type reads; a field is
  meaningful only to the types whose catalogue entry lists it.
- A node has `id`, `type`, `label`, `distribution` (fixed at creation), placement fields (`os`,
  `osVersion`, `arch`, `runtime`, `selinux`), sizing and network-condition fields, `frameId` (its
  frame when it is a member), `role`, `version`, and relation fields: ids of the service nodes it
  uses (for example `pmmNodeId`).
- A frame is a cluster drawn as a box: `id`, `type`, `label`, `distribution`, `x`, `y`, `w`, `h`,
  the same placement fields, then cluster-wide product fields. A member without its own
  `runtime`, `selinux` or OS follows its frame.
- Node positions `x`, `y` and `view` are not declared in Go; only the browser reads them.
- An edge is `designEdge{id, from{node, port}, to{node, port}, type}`, where `node` is a node or
  frame id. Types: `directional` (data flow), `async` (replication from source to replica),
  `bidir` (replication both ways). Edges are the graph provisioners walk; relationships to services
  are relation fields, not edges.
- Ids are `<prefix>-<base36 ms>-<n>`: the type for nodes, `frame` for frames, `e` for edges.
- Labels are host names: required, unique across nodes and frames (case-insensitive). The host
  name is `hostLabel(label)` (lowercase, `[a-z0-9-]`, runs collapsed to `-`, trimmed; empty →
  type → `node`); the Intranet is always `intranet`; every node sharing a host name gets
  `-<4 hex of FNV-32a(id)>`, and a name still taken then gets `-2`, `-3`, … (`stackHostnames`). The
  FQDN is `<hostname>.<DOMAIN>`. New labels are `<base>-01`, `-02`, …; members are labelled from
  their frame.

**Decisions**
- Flat structs, not per-type documents — because one document of type-discriminated fields is what
  the canvas edits and every provisioner reads.
- Positions stay out of the Go structs — because only the browser uses them.

**Pitfalls**
- Unmarshalling into `designDoc` and marshalling again drops `x`, `y` and `view` and opens the
  stack as a pile in the corner. Server code that rewrites a design edits raw JSON maps
  (`rawDesign`) so unknown keys survive.
- A relation is a field, not a line: drawing a line to a service node does not wire anything.

### The design catalogue
**Build**
- One `catalogEntry` per node or frame type: `{type, label, summary, placement, frameTypes,
  singleton, memberType, defaultMembers, minMembers, maxMembers, requires[], options[],
  relations[], edges[], actions[]}`. Entries are grouped in one table per family
  (`catalogFamilies`), built once (`designCatalog()`, `sync.Once`) with lookups `node(type)` and
  `frame(type)`.
- `placement`: `standalone`, `member` (lives in a frame of `frameTypes`), `standalone,member`, or
  `frame`.
- `catalogOption{field, type, values, default, description, when}`. `type` is not written in the
  table: it is filled from the Go struct by reflection (`jsonFieldTypes`), so the two cannot
  disagree. `placementOptions` adds the shared placement options (`arch`, `runtime`, `selinux`) to
  the types that take them.
- `catalogRelations`: named relations (monitor, repository, vault, backup, oidc, ldap, …), each a
  relation field on the node plus the target types it accepts and the enable flags it sets.
- `catalogEdge{to[], type, description, required}`; `catalogAction{method, path, description, body,
  when}` with paths exactly as in the route table; `catalogCommonActions` apply to every deployed
  node.

**Contracts** — `GET /api/stacks/design/catalog` → `{nodes, frames, relations, edgeTypes,
commonActions}`; `?type=` → `{node?, frame?, relations, commonActions}` or 404.

**Decisions**
- The catalogue is data that the API, compose and the editor all check against — because an API
  client has no properties panels, and a misspelt field must be an error rather than silently
  ignored.

**Pitfalls**
- A type on the canvas without an entry, an option that is not a struct field, a default outside
  its values, a relation listed as an option, or an action that is not a route all fail
  `TestDesignCatalog`, which reads `NODE_TYPES` and `FRAME_COLORS` from the canvas source.

**Check** — `designcatalog_test.go` `TestDesignCatalog`, `TestPlacementOptions`.

### Validation is a list of issues
**Build**
- `validateStack(ctx, st)` returns `[]issue`; `issue{level, message, image?, subject?, link?}` with
  `level` `info`, `warning` or `error`. `image` names an extra-image catalogue id so the UI offers a
  Build button. `hasError` is any `error` issue.
- `validateStackIssues` pings the engine first (unreachable → one error, nothing else), then runs
  stack-wide checks, then a per-type switch calling each feature's own `<feature>Issues` function,
  then the structural rules (singletons, one Intranet, labels present and unique), then frame
  checks. Each feature adds its rules as its own function.
- `issueSubjects` attaches results to items: `subject` is the id of the node or frame whose unique
  label appears in the message as a whole word (longest label wins; a label shared by two items
  attributes nothing); `link` is an edge whose two ends (or their clusters) are both named.
- Deploy refuses with 400 `{ok: false, issues}` when any issue is an error. Design edits return the
  issues without enforcing them.

**Decisions**
- The subject is found from the label in the message instead of threading ids through every check
  — because labels are unique in a valid design; the canvas then shows each issue on its item.
- Issues are returned, not enforced, on edit — because a design is often invalid half-way through.

**Pitfalls**
- An issue message must contain the item's exact label for the canvas to attach it.
- A switch that only changes what is offered (`EOL`, `EXPERIMENTAL`) must not invalidate an
  existing design.

**Check** — `issuesubject_test.go` `TestIssueSubjects`, `TestIssueLinks`.

### The Engine interface
**Build**
- `Engine` (`app/engine.go`) is the seam between provisioning and the runtime: exactly the calls
  the app makes on the Docker client. `*Docker` and `*Lima` implement it, and `*engineRouter`
  sends each call to one of them by id. Each has a compile-time assert
  (`var _ Engine = (*Docker)(nil)`).

| Group | Methods |
|---|---|
| host | `Ping`, `HostArch`, `HostResources` |
| images | `ImageExists`, `EnsureImage`, `ImageRemove` |
| networks and volumes | `NetworkEnsure`, `NetworkRemove`, `NetworkSubnet`, `VolumeCreate`, `VolumeRemove` |
| lifecycle | `ContainerCreate(spec)`, `ContainerStart`, `ContainerStop`, `ContainerRestart`, `ContainerRemove`, `ContainerUpdate`, `WaitSystemd` |
| lookup | `ContainerByName`, `ContainersByNamePrefix`, `ContainerIP`, `ContainerPort`, `ContainerPorts`, `ListPublishedPorts`, `ListManaged`, `ContainerStats` |
| exec | `Exec`, `ExecAs`, `ExecInput` → `ExecResult{Stdout, Stderr, Code}`; a non-zero exit is `Code`, not an error |
| files | `CopyFile`, `PutArchive`, `PutArchiveStream`, `GetArchiveStream` |
| terminals | `HijackExec` → `*ExecConn`, `ResizeExec` |

- Shared value types live in `docker.go`: `ContainerSpec`, `PortMap`, `ExecResult`,
  `ContainerInfo`, `ContainerStat`, `ExecConn`.
- Lima ids start `dbc-`, Docker ids are hex; `isLimaID` is the only discriminator.
- Selection: `a.eng(st)` is Docker when Lima is absent, a router knowing the stack's VM names when
  any node runs as a VM, else Docker; a stack with no design loaded gets `anyEngine()` (a router
  that tells ids apart). The deploy puts its engine in the context (`withEngine`, `engCtx`);
  `intranetEngine()` is always Docker; `asDocker(e, id)` returns the `*Docker` for container-only
  features, nil for a VM id.

**Decisions**
- The interface is the set of Docker calls the app makes — so Docker satisfies it unchanged and
  provisioning stays engine-agnostic.
- The engine rides in the context — because deep provisioning helpers need it.
- The Intranet always runs on Docker — because its DNS forwards to Docker's embedded resolver
  `127.0.0.11`, which exists only in a container.

**Check** — `engine_router_test.go` `TestEngineChoice`, `TestVMsOptional`.

### The deploy state machine
**Build**
- Stack status: `draft`, `deployed`, `expired`. Deployment state, one row per node: `pending`,
  `provisioning`, `running`, `stopped`, `error`. A row holds `ContainerID`, `Config` (non-secret),
  `Secrets` and `Progress`.
- A node is built when it has a container id and is `running` or `stopped`. Deploy leaves built
  nodes alone; it builds the rest (standalone nodes by type, frames whole or by joining new
  members), then runs reconcile phases. Every node or frame runs in its own goroutine, so one
  failure does not stop the others.
- One run per stack: `beginDeploy` registers a `deployRun` (context, cancel, WaitGroup) in
  `App.deploys`; a second deploy is 409. `deployScope` is called before each `go`: it adds to the
  WaitGroup and returns the run's context carrying the engine; with no run (management actions) it
  returns a background context; with a cancelled run it returns that context without adding.
  `cancelDeploy` cancels and waits up to 45 s. `finishDeploy` waits for the WaitGroup, releases the
  run and, unless cancelled, starts `reportDeployOutcome`.
- A provisioner upserts its row as `pending` synchronously, then in its goroutine sets
  `provisioning`, waits for its dependencies, creates and starts the container, waits for systemd,
  runs its steps and sets `running`. Secrets are reused from an existing row so credentials stay
  stable across redeploys.
- Progress (`provProgress`): `{percent, phase, log[], message, configuring, configPhase}`, the log
  capped at its last 200 lines. A failure sets phase `failed`, the message, state `error`, and
  notifies `node.error`. `configuring` marks a `running` node that later phases still work on.
- Outcome: polled every 5 s for up to 3 h; settled when no row is `pending` or `provisioning` and
  no `running` row is `configuring`. Any `error` → notification `stack.deployfailed`, else
  `stack.deployed`, plus a timeline event.
- At startup, before serving, `failInterruptedDeployments` turns every `pending` or
  `provisioning` row into `error` with "interrupted: the DBCanvas server restarted while this node
  was provisioning — deploy again to finish it", because nothing finishes those rows after a
  restart and they would otherwise stay `provisioning` forever.

**Contracts** — `DEPLOYMENT_TIMEOUT` bounds every dependency wait.

**Decisions**
- `deployScope` before `go` — because a WaitGroup Add after `finishDeploy`'s Wait would race.
- One run per stack — because two provisioner sets would race on the same containers.
- Failures in a cancelled run are not written — because they would land on the next deploy's rows.
- The outcome is reported on settle, not when goroutines return — because a node can keep
  configuring after its provisioner returns.

**Pitfalls**
- A provisioner that sleeps or ignores its context retries into a destroyed container; wait with
  `select` on `ctx.Done()`.
- The `configuring` marker must be cleared on every path, error paths included, or the card spins
  forever.

**Check** — `deploydone_test.go` `TestDeployOutcome`, `TestFinishDeployReportsTheEnd`;
`deploywait_test.go` `TestFailInterruptedDeployments`.

## The web shell

The SPA in `app/web/src` is one shell that signs in, keeps every opened page mounted, routes by
the URL hash and carries the theme and preferences. Pages are features and come in
IMPLEMENTATION.md.

### Boot, sign-in gate and providers
**Build**
- `main.jsx` imports the Geist Variable and Geist Mono Variable fonts (`wght.css`) and `index.css`,
  installs the no-cache API transport (`lib/freshApi.js`) before anything fetches, then on a
  `/join/<token>` path installs the guest transport (`lib/guest.js`) and renders `<GuestGate/>`;
  otherwise `<ThemeProvider><AuthProvider><Root/></AuthProvider></ThemeProvider>` under
  `React.StrictMode`.
- `AuthProvider` reads `GET /api/setup/status` once: `authenticated` → phase `authed` with `user`
  and optional `guest`; anything else → `anon`. `logout()` posts `/api/auth/logout` and reads the
  status again.
- `Root`: `loading` → Splash; not `authed` → `SoloSignInScreen`, which tells the owner to run the
  `dbcanvas` command (there is no password form); `authed` → `App`. A guest whose credential stops
  working is handed back to the closed screen through `onSessionEnded('ended')`.
- `App` mounts, outermost first: `SettingsProvider` > `SessionProvider` > `DockProvider` >
  `TerminalProvider` > `BrowserProvider` > `FilesProvider` > `UploadsProvider` > `Workspace`.

**Decisions**
- `SessionProvider` sits above the terminals — because in a shared session a terminal belongs to
  the session.

**Pitfalls**
- A component cannot use a context it renders itself, so `App` (providers) and `Workspace`
  (consumer) are two components.

### Routing and addresses
**Build**
- The address is the URL hash: `#<page>` or `#<page>/<section>`, with an optional
  `?target=<stackId>/<encoded nodeId>`. Routing reads only the page part; the section belongs to
  the page (`lib/route.js` `hashPage`, `hashSection`).
- The home page is Stacks (`HOME_PAGE = 'stack-designer'`), written `#stacks`; an empty hash opens
  it; `#stacks` and `#dashboard` both route to it (`ALIAS`). A stack is `#stacks/<id>`, a node on
  it `#stacks/<id>/<encodeURIComponent(nodeId)>`; a non-positive or non-integer id parses as none.
- Diagnose is one page at `#diagnose/<tab>`; a tool's bare page id (`#log-summary`) still routes
  and is rewritten in place to its canonical address with `history.replaceState`, keeping
  `?target=`.
- `?target=` is parsed by hand (`hashTarget`) so the node id is decoded exactly once. On load and
  on every hashchange the shell sets the shared target from it; when only ids are known it reads
  the stack for label and engine.
- `Workspace` keeps `active` and `opened`. A hashchange to another page calls `open(id)`; the effect
  on `active` writes `location.hash = pageAddress(active)` when the hash names another page; a
  hashchange naming the page already on screen is ignored (it is the shell's own write).
- An unknown page id gets its own not-found page (`NotFound.jsx`) that names the id and offers a
  page finder. A page hidden from this viewer (experimental off, hidden from guests) is therefore
  also not found.
- Handoffs between pages (`lib/handoff.js`): `sendHandoff` writes sessionStorage; `useHandoff`
  consumes the key on mount, on every transition to visible and on the `dbcanvas:handoff` event,
  and removes it when read. `lib/stackNav.js` builds on it (`openStackInDesigner`,
  `newStackFromTemplate`, `addNodeTo`).
- Window events across pages: `dbcanvas:invalidate` (re-run the visible page's Refresh, debounced
  400 ms), `dbcanvas:open-stack` (detail = stack id), `dbcanvas:handoff`, `dbcanvas:stacks-gone`.

**Decisions**
- Handoffs fire on becoming visible, not on mount — because pages stay mounted and a mount-only
  read leaves the handoff unread on a page already open.
- Tab clicks and selections use `replaceState` — because they are not steps for Back and must not
  fire hashchange; opening or closing a stack pushes a history entry so Back returns.

**Pitfalls**
- Falling back to the first page for an unknown id would open a second copy under a wrong title.
- `URLSearchParams` would decode the node id twice.

### Pages kept, icon rail and top bar
**Build**
- `NAV` in `App.jsx` is the page list `{id, label, icon, page, fill?, bare?, short?, hint?,
  experimental?}`. One filtered list (`visible(NAV, showExperimental(system))`, minus the pages
  hidden from guests) feeds the rail, the breadcrumb, the mounted pages and ⌘K.
- `openPage(opened, id)`: a page is opened once and kept. Every opened page stays mounted; inactive
  ones are `hidden` with `aria-hidden`. Each is wrapped in `PageVisibleProvider` (stops its
  polling), `RefreshProvider` and `CrumbProvider`, and renders through a memo'd `PageBody`.
- Page head: a page draws `PageHead(title=label, subtitle=short||hint)` unless it draws its own
  title; `fill` pages get it as sr-only and the wrapper `h-full`; `bare` drops the `p-5` padding.
- Icon rail (`components/Shell.jsx`): 60 px wide (`RAIL_W`, CSS `--rail-w`), brand tile on top,
  page buttons, and at the bottom API and Settings. A group button opens a flyout (portalled, fixed
  beside the rail, z 70; focuses its first item; ↑/↓ cycle; Esc closes and refocuses the button;
  closes on pick or outside press). The active button wears the accent gradient. A rail click sets
  the hash to the page's first screen. Rail buttons have tooltips placed `right` after 600 ms.
- Top bar (`TopBar`, 52 px, z 50, above the page and its windows, `data-app-header`): breadcrumb;
  Refresh (only when the page registered refreshers; spins while they run); the ⌘K button (centre,
  at most 380 px); session presence; Share; the open-windows menu; the notification bell; the
  account avatar menu. Its menus close on outside press, Escape and any hashchange
  (`useOutsideClose`).
- Breadcrumb (`crumbsFor`): the group label when the page is in a group, then the page label, then
  what the page set with `useCrumbs(items, onRoot, stack)`; `onRoot` makes the page name a link to
  its first screen.
- Account menu: avatar and name, theme segmented control (System/Light/Dark; applied at once and
  saved to the account), Profile, Sign out, What's new, Keyboard shortcuts `?`, Licences
  (`/licenses/`), Check for updates.
- `DefaultSecretsNotice`: a warning strip under the top bar when `system.defaultSecrets` lists node
  passwords still at a published example value; dismissed per browser session (sessionStorage
  `dbcanvas.defaultSecretsDismissed` = the joined names).

**Decisions**
- Every opened page stays mounted — because scroll, filters and work in flight must survive
  navigation.

**Pitfalls**
- A key handler in a page must check its own visibility, because a key pressed on one page reaches
  every mounted page.
- Without the memo on `PageBody`, every shell change re-renders the pages and re-runs effects keyed
  on fresh closures.

### Theme, tokens and type
**Build**
- One theme, Canvas, in two modes. `THEMES` = `system`, `light`, `dark`; `DEFAULT_THEME` =
  `system`, shown dark when the browser cannot tell. `data-theme` on `<html>` is always the resolved mode (`light` | `dark`); System follows
  `prefers-color-scheme` live. The choice is kept in localStorage `dbcanvas-theme` (paints the
  sign-in screen before the account loads) and in the account's `theme`, which wins once loaded.
  `themeId` maps other names as `normalizeTheme` does.
- `index.css` maps tokens to utilities with `@theme inline`: `bg`, `surface`, `surface2`,
  `border`, `fg`, `muted`, `primary`, `primary-fg`, `primary-soft`, `info`, `accent`, `success`,
  `warning`, `danger`, `grid`, `status-ok`/`-warn`/`-crit`, `node-1`..`node-5`; fonts `--ui-sans`
  and `--ui-mono`; `*-soft` tints for pills; gradient `--grad-from`, `--grad-to`, `--grad-fg`.

| Token | Dark | Light |
|---|---|---|
| `bg` | `#08080D` | `#F4F4F8` |
| `surface` | `#16151F` | `#FFF` |
| `primary` / `primary-fg` | `#8B7BFF` / `#0F0E14` | `#6246EA` / `#FFF` |
| `accent` | `#5EA8FF` | `#2F7BEA` |
| `success` | `#3DDC97` | `#13865A` |
| `warning` | `#F7B955` | `#A15F00` |
| `danger` | `#FF6B7A` | `#D33B4C` |

- The light gradient ends at `#2A6BD3` for 4.5:1 under white.
- Status palette: one triad (success, warning, danger); `--status-ok`, `--status-warn`,
  `--status-crit` alias it. Node identity colours `--node-1..5` come from the cool hue arc only
  (cyan → magenta), the same hue family per slot in both modes; a sixth source is neutral. Colour
  is never the only signal: an icon or a word goes beside it.
- Radii: controls 10, cards 12, clusters and menus 16, dialogs 20. Shadows `.shadow*` are redefined
  outside `@layer` with a 1px top highlight (`--glass-hi`). The body and `.stk-ambient` carry two
  radial washes (violet top-left, cyan bottom-right). `.ui-btn.bg-primary` wears the gradient.
  `[data-engine-tile]` paints a product gradient tile with a white code; `.desk-wallpaper` is the
  sign-in ground.
- Base layer: default border colour; a visible 2px primary focus outline on `button`, `a`,
  `summary`, `[tabindex]`; tabular figures in `code`, `kbd`, `td`; a row hover tint. Every
  animation (`stk-flow`, `stk-march`, `status-pulse`, `status-glow`, `stk-found`, `pcsm-flow`) is
  off under `prefers-reduced-motion`.
- `lib/engines.js`: engine colour (`engineOf`, mirroring `dbEngineOf` in `app/dashboard.go`) and
  two-letter node codes (`NODE_CODE`; PXC and PMM have three letters; a family shares one code; an
  unknown type takes its first two letters).

**Decisions**
- The default border colour lives in `@layer base` — because unlayered it beats every `.border-*`
  utility.
- Shadows are set outside the layer — because every card already carries a `shadow-*` class the
  theme must redefine.
- Light `primary-fg` is white, dark is near-black — because white on `#8B7BFF` is under 4.5:1.
- Node identity hues exclude red, amber and green — so a node colour is never read as status.

**Pitfalls**
- Tailwind generates only classes written whole, so status colours are spelled out in maps, never
  assembled from strings.

### Preferences provider
**Build**
- `SettingsProvider` fetches `GET /api/me/settings` and `GET /api/system/settings` once. Until the
  server answers it uses the account defaults (as in Store) and system defaults with every gate
  off: `maxUploadBytes` 4 GiB, `maxTokenDays` 90, `sshForwarding` off, `experimental` false, `eol`
  false, `internalWrites` false, `allowGuestSessions` false, `maxGuestMinutes` 120,
  `sessionRetentionDays` 90, `recordingRetentionDays` 30, `publicUrl` `''`.
- `save(patch)` is optimistic (rolls back and rethrows on failure) and PUTs the whole object;
  `saveSystem(patch)` is not optimistic. `loaded` is true after the first account read. The
  account `timeZone` drives `lib/time.js`. `useSettings()` outside the provider returns the
  defaults and no-op saves.

**Decisions**
- System defaults are mirrored with every gate off — so an experimental entry or a write path never
  flashes before the fetch lands.

### Tooltips, shortcut sheet and accessibility
**Build**
- `components/Tooltip.jsx` is the only bubble implementation: `Tooltip` (generic), `Help` (the "?"
  beside a label) and `Hint` (wraps content). The bubble is portalled to `<body>` and positioned
  from the trigger's rect at open (`place()`: prefers top or bottom with flip and horizontal
  clamp, `right` for rail buttons, avoids rects marked `data-tip-avoid`; `barRect` places against a
  whole toolbar). It opens after 140 ms, closes on scroll and on any pointerdown, and never opens
  inside an open menu or listbox (`MENU_SELECTOR`). Help text lives in `lib/help.js` (`HELP`).
- With `tooltips` off, `Help` renders nothing and `Hint` keeps its child without the explanation;
  the native `title` on icon-only buttons stays, because it is the control's name.
- Shortcut sheet (`components/Shortcuts.jsx`): `?` outside a field (input, textarea, select,
  contenteditable, `.xterm`) opens it; it lists `SHORTCUTS` by area, each page adding its own. `MOD`
  is ⌘ on Apple platforms, else Ctrl. Everywhere: ⌘/Ctrl K, `?`, Esc.
- Accessibility baseline: every icon-only control has `aria-label`; menus use `role=menu` /
  `menuitem` with arrow keys; tab lists use `role=tablist` with arrows, Home and End; a focus-visible
  outline everywhere; reduced motion respected.

**Decisions**
- The tooltips switch is read in `Tooltip.jsx` only — because every bubble is one of its three
  components.

**Pitfalls**
- A tooltip rendered in place is clipped by overflow-auto panels and the canvas; portal it.

### API clients in lib/
**Build**
- `lib/api.js` `request(method, path, body)`: same-origin JSON fetch with credentials; parses JSON
  when present; a non-2xx answer throws `Error(data.error || "Request failed (<status>)")` with
  `.status`. `api` covers setup status, profile, logout, me, user settings, system settings,
  what's new and the update check. Each feature client (`lib/*Api.js`) repeats the same wrapper.
- `lib/freshApi.js` `installFreshApiTransport()` wraps `window.fetch` once and adds
  `cache: 'no-store'` to same-origin `/api/` requests unless the caller set a cache mode.
- `lib/usePolling.jsx`: `PageVisibleProvider` (default true outside a provider), `usePageVisible()`,
  `usePolling(cb, ms, {onActive, enabled})`, which runs only while the browser tab is visible and
  the page is on screen, runs once at once when either gate reopens, and is off for `ms <= 0`.
- `lib/useRefresh.jsx`: `useRefresh(cb, enabled)` registers what "read it again" means for the
  page; the top bar's Refresh runs all of the visible page's and spins until every promise settles
  (failures included). Filters, selections and inputs stay. No-op outside a provider.

**Contracts** — error shape `{error: "..."}` from the server, read by every client.

**Decisions**
- `/api/` fetches are no-store in the browser as well as on the server — for the same reason as
  `noStoreAPI`.
- Polling is gated on page visibility from the shell — because every opened page stays mounted and
  would otherwise keep its timers.

**Check** — render checks in `smoke/render.jsx`: "URL hash: the page routes, the section is the
page…", "addresses: a stack and a node on it have links of their own", "?target=: an address names
the node a tool is on, and the page still routes", "unknown route: its own not-found page with the
finder…", "handoff: no page reads a handoff straight out of sessionStorage", "shell: a page opens
once and is kept; the rail reaches every page", "page titles: the Diagnose tools draw no h1,
PageHead draws exactly one", "account menu: the theme is one click from the avatar",
"experimental: tagged features are hidden until an installation asks for them", "theme: Canvas in
Light, Dark or System, and the old themes keep their mode", "shortcuts: \"?\" opens the sheet
outside a field, and the sheet lists what exists", "tooltip: placement flips and clamps to stay on
screen", "tooltip: right placement sits beside a rail button, clamped", "tooltips: switching them
off takes the \"?\" with them", "tooltip: no call site references help text that does not exist";
`npm run smoke:browser`.

## Testing and release

### Testing
**Build**
- `scripts/verify.sh` runs CI's checks locally: web build, `npm run smoke`,
  `npm run smoke:browser`, gofmt over `app`, `go vet ./`, `go test -count=1 -timeout 20m ./`
  (`GO_RUN` filters).
- Off-browser smoke (`npm run smoke`, the hard gate):
  `vite build -c smoke/vite.config.js --ssr smoke/render.jsx --outDir .smoke`, then
  `node .smoke/render.js`. The smoke config aliases `@xterm/xterm` and `@xterm/addon-fit` to
  `smoke/xterm-stub.js` and the xterm CSS to `smoke/empty.css`. `render.jsx` renders components
  with `renderToString` under `check(name, fn)` (fn returns a non-empty string) and asserts pure
  functions (routing, search, layout, palettes, the designer model against the link targets the
  backend accepts); fixtures `smoke/real-deps.json`, `stack-design.json`,
  `stack-pxc-proxysql-pmm.json`, `scratch-certs.js`. It exits 1 with the failure count.
- Browser smoke (`npm run smoke:browser` = `node smoke/browser.mjs`, not run in CI): starts Vite
  in-process on a random port with the app's `vite.config.js`, opens `smoke/browser.html` in
  headless Chrome (`--headless=new --virtual-time-budget=16000 --dump-dom`) and passes only if
  `<pre id="result">` starts with `ALL PAGES MOUNTED`. `smoke/browser.jsx` stubs `window.fetch`
  and `window.WebSocket`, imports `index.css`, mounts the heavy pages (`PAGES`) in StrictMode with
  error boundaries and drives interactions (`drive…` functions). Without Chrome it prints
  `SKIPPED` and exits 0; `CHROME=<path>` overrides the search. `make smoke` runs both.
- Shellcheck: `app/scriptlint_test.go` collects every string constant named `…Script` (evaluating
  concatenations of constants) and runs shellcheck at warning severity. Exceptions are marked on
  the line (`# shellcheck disable=SCxxxx # why`). It skips when shellcheck is missing; CI installs
  it.
- Container tests: build tag `containertest`, `-run InContainer` (`make test-container`:
  `go test -tags containertest -count=1 -timeout 15m -run 'InContainer' ./`).
- E2E (`make e2e MATRIX=<name>` → `scripts/e2e.sh`, bash ≥ 4, re-execs under a newer bash on
  macOS): needs `dist/dbcanvas` (`DBCANVAS` overrides); a throwaway HOME with `config.yaml`
  `instance: dbcanvas-e2e` and the shell's Docker socket; sources `scripts/e2e/$MATRIX.sh`, which
  uses `e2e_up`, `e2e_refused`, `e2e_sql`, `e2e_exec`, `e2e_api` (token from
  `dbcanvas token create e2e`, base URL from `dbcanvas status`), `e2e_expect`, `e2e_contains`,
  `e2e_stack_id`. At exit it removes its stacks, stops the service and deletes HOME unless
  `E2E_KEEP=1`. `E2E_TIMEOUT` per deploy (50m). Matrix in the tree: `keyring`.
- CI (`.github/workflows/ci.yml`; push to main, tags `v*`, pull requests):
  - `test`: Node 24 (`npm ci`, build, smoke); Go from `go.mod` (gofmt, vet, shellcheck,
    `go test -count=1 -timeout 20m ./`, `./internal/clustercadet/`); `bash -n` on `images/*.sh` and
    `scripts/*.sh`; the Windows binaries cross-compiled and vetted;
  - `windows` (on Windows): the binary builds and says its version; the tests of the Windows code;
  - `container`: empty `web/dist`, container tests;
  - `sims`: gofmt, vet and test for `stocksim`, `perfsim`, `pagerpanic`, `clustercadet`.

**Decisions**
- Two smoke layers — because `vite build` compiles `<Icon.DoesNotExist />` and only rendering
  catches it (SSR, no browser, no network), while effects do not run under SSR and a throwing
  effect blanks the page (real browser).
- E2E runs in its own instance and HOME — so the owner's DBCanvas is untouched.

**Pitfalls**
- xterm touches browser globals at import, so the SSR bundle needs the stub aliases, and the CSS
  alias must come before the package alias.

**Check** — `scripts/verify.sh`; `make smoke`; `make test-container`; `make e2e MATRIX=keyring`.

### Release and image publishing
**Build**
- Release steps:
  1. bump `VERSION`;
  2. add the release's entries to `whatsNewNotes` in `app/whatsnew.go` (newest first, each
     `{Version, Date YYYY-MM-DD, Title, Body ≥ 80 chars, Doc?}`) and a `## <version>` section to
     `CHANGELOG.md` containing every note title;
  3. publish images for both architectures (`DOCKER_PLATFORM=linux/amd64 make images
     publish-images`, then arm64; any order, one or two hosts);
  4. `make tag` (`scripts/release.sh tag`): refuses `VERSION` ≠ version, a dirty tree or an existing
     tag; creates the annotated tag `v<VERSION>` "DBCanvas <VERSION>";
  5. `make github-release` (`release.sh publish`) pushes the tag; it requires the CHANGELOG
     section. `make release-notes` (`release.sh notes`) prints the notes.
- `release.yml` (on tag `v*`; a manual dispatch builds and signs without publishing and uploads an
  artifact): check `v$(cat VERSION)` equals the tag; Node 24 and Go from `go.mod`; build the web
  app, `make relaybin catalog bundle`; `go build` with CGO off and
  `-trimpath -buildvcs=false -ldflags "-s -w -X main.appVersion=$VERSION"` for linux, darwin
  and windows on amd64 and arm64 into `dist/dbcanvas-<os>-<arch>` (`.exe` on Windows);
  `dbcanvas-checksums.txt` (sha256); run the linux/amd64 binary and check it prints
  `dbcanvas <VERSION>`; cosign keyless `sign-blob --bundle <f>.sigstore.json` for each file; verify
  the checksums signature; create or edit the GitHub release "DBCanvas <VERSION>" with notes from
  `release.sh notes`, uploading the six binaries first, then everything else.
- `scripts/registry.sh` (`IMAGE_REGISTRY`, default `ghcr.io/jaimesicam`; `ONLY` regex filter). The
  image list: 7 systemd bases (oraclelinux 8/9/10, ubuntu 22.04/24.04, debian 12/13), intranet,
  vnc, k8scollector (the run's platform), kubeadm (`run_k8s_platform`), and 4 apps (stocksim,
  perfsim, pagerpanic, clustercadet).
  - `push`: tag `<registry>/<local>` and `docker push --platform <plat>` where supported; apps are
    pushed as `:v<VER>-<arch>`, then joined with `docker buildx imagetools create` into a multi-arch
    `:v<VER>` from whatever arches the registry holds.
  - `pull`: apps by `-<arch>` tag first (fallback plain); every pull's architecture is verified and
    re-tagged to the local name; base entries are written to `images.yaml` (the other arch's
    entries kept; the file untouched when no base was pulled).
  - `list [push]` prints the tags.
- The binary pulls a missing `dbcanvas-*` image from `IMAGE_REGISTRY` when a deploy needs it, so
  `make pull-images` is optional.
- `images/adopt.sh` (`make adopt-images`) re-tags the newest local build of each DBCanvas image
  from another release with the current release tag, rebuilding and removing nothing, and rewrites
  the `images.yaml` base tags.

**Contracts** — tag `v<VERSION>`; assets `dbcanvas-<os>-<arch>[.exe]`, `<asset>.sigstore.json`,
`dbcanvas-checksums.txt`; cosign identity
`https://github.com/jaimesicam/dbcanvas/.github/workflows/release.yml@refs/tags/v…`, issuer
`https://token.actions.githubusercontent.com`; registry names `<IMAGE_REGISTRY>/<local tag>`.

**Decisions**
- Binaries are built by CI from the tag — so the Sigstore signature names the workflow, repository
  and tag; keyless means no key to keep.
- Node images are published before the tag — because a release binary pulls images tagged with its
  own version.
- `docker push --platform` — because without it Docker's containerd store pushes an OCI index with
  attestations that ghcr.io refuses.
- Apps are pulled by arch tag — because the app creates their containers without a platform and an
  index could resolve to layers that were never pulled.
- What's New lives as Go literals, not parsed from `CHANGELOG.md` — because the changelog prose is
  `<details>` blocks and relative links; a test keeps the titles in sync.

**Pitfalls**
- `registry.sh`'s image matrix and app list must equal `images/build.sh` and `images/apps.sh`.
- Every What's New title must appear in `CHANGELOG.md` (markup flattened).

**Check** — `app/doctor_test.go` `TestRegistryMatrixMatchesBuild`, `TestRegistryAppsMatchBuild`,
`TestRegistryKubeadmOneArchitecturePerRun`; `app/whatsnew_test.go`
`TestNotesAreOrderedNewestFirst`, `TestEveryNoteIsComplete`, `TestNoteDocsExist`,
`TestWhatsNewMatchesChangelog`; `make release-notes`; the release workflow's signature check.
