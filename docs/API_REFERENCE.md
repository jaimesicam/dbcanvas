# API reference

Every feature of DBCanvas with its HTTP endpoints. For authentication, tokens, scopes
and status codes, read [HTTP API](API.md); for the command line, read
[The `dbcanvas` command](CLI.md).

The always-current list is the **API** page in the app, or the catalogue it is drawn
from:

```sh
curl -s -H "Authorization: Bearer $DBCANVAS_TOKEN" http://127.0.0.1:8080/api/meta/endpoints
```

**Conventions on this page**

- `…/nodes/{nid}` is short for `/api/stacks/{id}/nodes/{nid}`, and `…/frames/{fid}`
  for `/api/stacks/{id}/frames/{fid}`. A *frame* is a cluster on the canvas.
- Where a `dbcanvas` command does the same thing, it is named in brackets after the
  description.
- The `curl` examples assume:

  ```sh
  API=http://127.0.0.1:8080/api
  AUTH="Authorization: Bearer $DBCANVAS_TOKEN"
  ```

  A request with a JSON body also sends `-H 'Content-Type: application/json'`.

## Contents

**Getting in** · [Signing in](#signing-in) · [Your preferences](#your-preferences) · [API tokens](#api-tokens) · [Instance settings](#instance-settings)

**Building** · [Stacks](#stacks) · [Templates](#templates) · [Nodes](#nodes) · [Clusters & backups](#clusters--backups) · [Version catalogues](#version-catalogues) · [Kubernetes frames](#kubernetes-frames) · [All in One](#all-in-one) · [Repository, Ceph and Linux Client nodes](#repository-ceph-and-linux-client-nodes)

**Running load** · [Data Generator](#data-generator) · [Query Runner](#query-runner) · [Database Explorer](#database-explorer) · [Benchmark](#benchmark) · [Stock Market Sim](#stock-market-sim) · [Sample Client Code](#sample-client-code) · [Performance Sim](#performance-sim) · [Pager Panic](#pager-panic) · [Cluster Cadet](#cluster-cadet)

**Finding out what happened** · [Activity](#activity) · [Packets](#packets) · [Log Summary](#log-summary) · [FTDC Summary](#ftdc-summary) · [Stalk Summary](#stalk-summary) · [Operator Summary](#operator-summary) · [Diagnostic captures](#diagnostic-captures) · [Operator Debugger](#operator-debugger) · [Core Dump Analyzer](#core-dump-analyzer) · [Investigations](#investigations)

**Managing a node** · [Node file manager](#node-file-manager) · [Certificates](#certificates) · [Intranet mail](#intranet-mail) · [Intranet LDAP](#intranet-ldap) · [Intranet DNS](#intranet-dns) · [Samba AD DC](#samba-ad-dc) · [SeaweedFS](#seaweedfs) · [OpenBao](#openbao)

**Watching** · [Dashboard](#dashboard) · [Notifications](#notifications) · [Kanban](#kanban) · [Shared sessions](#shared-sessions) · [API metadata](#api-metadata)

---

# Getting in

## Signing in

The browser signs in through a one-time start link: `dbcanvas` or `dbcanvas open`
opens one, and `dbcanvas open --print` prints it. A script sends an API token
instead (see [HTTP API](API.md#authenticate)).

| To do this | API |
| --- | --- |
| Open the app signed in, from a start link that works once, for 3 minutes (a used or expired one answers `403` with an HTML page) | `GET /start/{token}` |
| Who the caller is signed in as | `GET /api/setup/status` |
| The signed-in account: `id`, `username`, `createdAt`, `firstName`, `lastName`, `email`, `avatar`, and `token` (its `id`, `name`, `prefix`, `scope`, `createdAt`, `expiresAt`) when called with an API token | `GET /api/me` |
| Sign the browser out | `POST /api/auth/logout` |

These answer on the control socket only, which the `dbcanvas` command uses; the
browser port refuses them with `403`. Like `GET /start/{token}`, they are not in the
API page or `GET /api/meta/endpoints`:

| To do this | API |
| --- | --- |
| Issue a start link (`dbcanvas open`) | `POST /api/solo/start-link` |
| Whether the service runs, its address, version and architecture (`dbcanvas status`) | `GET /api/solo/status` |
| Stop the service (`dbcanvas stop`); `?unlessDeploying=1` answers `409` instead while a deploy runs | `POST /api/solo/stop` |
| The node account passwords (`dbcanvas passwords`) | `GET /api/solo/passwords` |

## Your preferences

**UI:** **Profile** (name, avatar, tokens) and **Settings** (preferences).

| To do this | API |
| --- | --- |
| Change your name, email and avatar | `PUT /api/me/profile` `{"firstName", "lastName", "email", "avatar"}` |
| The avatars to choose from | `GET /api/avatars` |
| Read your preferences | `GET /api/me/settings` |
| Change them | `PUT /api/me/settings` |
| Your kept Scratchboard boards | `GET /api/me/scratchboards` · `PUT`/`DELETE /api/me/scratchboards/{bid}` |
| Release notes, and whether you have read them | `GET /api/whatsnew` · `POST /api/whatsnew/seen` |
| Node images beyond the OS bases, and which are present | `GET /api/images` |
| Build one of them (admin scope) | `POST /api/images/{id}/build` |

```sh
curl -s -X PUT -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"theme":"light","tooltips":"off"}' $API/me/settings
```

Preference fields (`PUT` changes only the fields you send; an unknown value falls back
to the default):

| Field | Values |
| --- | --- |
| `theme` | `system` (default: follows the operating system), `light`, `dark`. An older theme name (`glass-light`, `midnight`, …) is read as its nearest mode. |
| `timeZone` | `local` (default) or `utc`: the zone times are shown in |
| `terminalTheme` | `follow` (default: the terminal follows `theme`) or `dark` (always dark) |
| `profileLater` | `true` once **Later** was chosen on the first-run profile dialog; it is not shown again |
| `tooltips` | `on` unless exactly `off` |
| `deploymentBackend` | `docker` |
| `nodeLibrary` | `docked` (default: the Infrastructure Library column) or `menu` (the canvas menu only) |
| `scratchboard` | `on` (default: pinned boards are kept on the server) or `off` |

## API tokens

**UI:** **API → Tokens**. See [HTTP API](API.md#create-a-token) for scopes, expiry and
limits.

![API → Tokens: the create form and the token table](screenshots/api-tokens.png)

| To do this | API |
| --- | --- |
| List your tokens: active, expired and revoked, with `maxDays`, the lifetime cap (`dbcanvas token ls`) | `GET /api/tokens` |
| Create one; refuses a token (`dbcanvas token create NAME`) | `POST /api/tokens` `{"name", "scope", "days", "limit"}` |
| Revoke one (`dbcanvas token rm ID`) | `DELETE /api/tokens/{id}` |

The secret is returned once, by the create call, which answers `201`
`{"token", "secret"}`. `days` left out or `0` means never expires (`dbcanvas token
create` sends 30 unless `--days` says otherwise). `limit` takes `ownStacks`, `labels`,
`maxTtl` and `deny`.

## Instance settings

**UI:** **Settings**.

![Settings › Administration](screenshots/settings.png)

| To do this | API |
| --- | --- |
| Read the instance settings | `GET /api/system/settings` |
| Change them (admin scope) | `PUT /api/system/settings` |
| Whether Docker answers: `up`, the `endpoint`, and when down the `message` and a `hint` on how to start it, as checked every 15 seconds | `GET /api/system/docker` |
| Check Docker now, with the same answer | `POST /api/system/docker/check` |
| Check Docker, images, catalogues, the data folder, disk space, the encryption key, passwords, stack networks, k3d, the bundled files and VM nodes (admin scope; `dbcanvas doctor` adds the service; see [HTTP API](API.md#doctor)) | `GET /api/system/doctor` |
| The audit log, newest first: who revealed a masked value of a core dump, when, and which field, never the value (admin scope; `?limit=` up to 1000, default 200; `?before=` the answer's `next` for the page after) | `GET /api/system/audit` |

```sh
curl -s -H "$AUTH" $API/system/settings | jq '.maxTokenDays = 30' |
  curl -s -X PUT -H "$AUTH" -H 'Content-Type: application/json' -d @- $API/system/settings
```

Send the whole object back, as above. A `PUT` that leaves out `sessionRetentionDays`,
`recordingRetentionDays`, `liveWatchSeconds` or `coreClientMemoryGB` keeps them; any other field left out returns
to its default, and leaving out `allowGuestSessions` turns shared sessions off and ends the
live ones. Out-of-range values are clamped, not refused.

| Field | Settings row | Default |
| --- | --- | --- |
| `maxUploadBytes` | Node file uploads | 4 GiB (1 MiB–1 TiB) |
| `maxTokenDays` | API token lifetime | 90 (1–365) |
| `internalWrites` | Writes to internal databases (PMM's own databases in the Database Explorer) | off |
| `allowGuestSessions`, `maxGuestMinutes`, `sessionRetentionDays`, `recordingRetentionDays` | Shared sessions | off, 120 (5–120), 90 (`0` keeps them while the stack exists), 30 (1–3650) |
| `liveWatchSeconds` | Stack history and alerts: sampling interval | 30 (15–600; `0` off) |
| `coreClientMemoryGB` | Memory for core dump analysis, in GB for each analysis client | 0 = automatic (2–1024, and never more than the Docker host's memory minus 2 GB) |

Read-only fields come from `~/.dbcanvas/config.yaml`: `publicUrl` (its `publicUrl:`
key), and `sshForwarding`, `experimental` and `eol` (`SSH_FORWARDING_HOST`,
`EXPERIMENTAL` and `EOL` under `env:`). `hostArch`, `defaultArch` and
`kubernetesArch` are the Docker host's architecture, what a node on Automatic runs as,
and what K3D and Kubeadm nodes run as; `vmArch` is what a VM node on Automatic runs as,
this machine's own architecture. `vmTypes` lists the node and cluster types that
may run as a VM; `vmUnavailable` says why none can when Lima is not installed;
`limaHome` is the folder Lima keeps this installation's VMs in (empty without Lima).
`defaultSecrets` names the node passwords still set to a published example value; it
is not sent to a shared session's guests.

---

# Building

## Stacks

A stack is a design on the canvas plus the containers it deployed.

![The Database Stacks canvas with a deployed stack](screenshots/stacks-canvas.png)

| To do this | API |
| --- | --- |
| List your stacks (`dbcanvas ls`) | `GET /api/stacks[?detail=1][&label=k=v]` |
| **Build one from a short description** | `POST /api/stacks/compose` |
| What compose can build | `GET /api/stacks/compose/kinds` |
| Create one from a template or a design | `POST /api/stacks` `{"name", "ttl", "templateId" or "design"}` |
| Export it as a stack file, YAML (`dbcanvas export STACK`) | `GET /api/stacks/{id}/stackfile` |
| Apply a stack file: create the stack or update its design (`dbcanvas up -f FILE`, which then deploys) | `POST /api/stacks/apply` `{"file", "dryRun", "platform"}` (`platform`, `linux/amd64` or `linux/arm64`, overrides the file's) |
| Read one, with every node's state | `GET /api/stacks/{id}` |
| Replace its name, TTL or design | `PUT /api/stacks/{id}` |
| Replace its labels | `PUT /api/stacks/{id}/labels` `{"labels": {"tool": "ci"}}` |
| Read the design alone | `GET /api/stacks/{id}/design` |
| **What a design can hold** | `GET /api/stacks/design/catalog[?type=pxc]` |
| Add · change · remove a node | `POST /api/stacks/{id}/design/nodes` · `PUT`/`DELETE …/design/nodes/{nid}` |
| Add · change · remove a cluster | `POST /api/stacks/{id}/design/frames` · `PUT`/`DELETE …/design/frames/{fid}` |
| Draw · remove a line | `POST /api/stacks/{id}/design/edges` · `DELETE …/design/edges/{eid}` |
| Check the design without building | `POST /api/stacks/{id}/validate` |
| What a deploy would do now | `GET /api/stacks/{id}/deploy/preview` |
| Deploy | `POST /api/stacks/{id}/deploy` |
| Live CPU, memory, I/O and replication role per node | `GET /api/stacks/{id}/live` |
| Extend its lifetime by any TTL, never more than 30 days from now | `POST /api/stacks/{id}/extend` `{"by": "4h"}` |
| Remove the containers, keep the design (`dbcanvas down STACK`) | `POST /api/stacks/{id}/destroy` |
| Delete both (`dbcanvas rm STACK`) | `DELETE /api/stacks/{id}` |
| Follow your stacks' lifecycle | `GET /api/stacks/events` *(SSE)* |

`validate` answers `{ "ok": bool, "issues": [{ "level", "message", "subject", "link", "image" }] }`.
`level` is `error`, `warning` or `info`; `ok` is false while any issue is an error. `subject` is
the id of the node or cluster an issue names, and `link` the id of the line between two things it
names, when the message makes either clear; `image` is a node image Validate can build.

![The New stack dialog with a template selected](screenshots/getting-started-new-stack.png)

**Deploy returns at once.** Progress is each node's `state` in `GET /api/stacks/{id}`:
`pending` → `provisioning` → `running`, or `error` (`stopped` when stopped on
purpose). `dbcanvas up --wait` polls for you.

A node that runs while its last set-up goes on (a cluster forming, an operator building its
database) has `progress.configuring` and `progress.configPhase`. A part of the set-up that was
skipped is in `progress.warnings`, a list of `{ "kind", "text", "fix" }`: the node runs without it.

The same answer, and `GET /api/stacks`, has the stack's `state`, worked out from its nodes: `not
deployed`, `deploying`, `configuring`, `running`, `failed`, `partial` (some nodes stopped),
`stopped` or `expired`, with the counts in `nodes`. The stored `status` only says whether the
design was deployed: `draft`, `deployed` or `expired`.

![A deployed stack — Intranet, Percona Server and VNC](screenshots/getting-started-deployed.png)

```sh
curl -s -H "$AUTH" $API/stacks/12/stackfile > pxc-lab.yaml
curl -s -H "$AUTH" -H 'Content-Type: application/json' \
  -d "$(jq -n --rawfile f pxc-lab.yaml '{file: $f, dryRun: true}')" $API/stacks/apply
```

**Give every scripted stack a TTL**: any whole number of minutes from `30m` to `30d`,
written `90m`, `6h`, `1h30m`, `3d` or `2w`. DBCanvas stores it in one spelling (`360m` is
`6h`). `infinity` is refused: every stack expires. When the TTL runs out, the stack's
containers are removed and the stack is marked `expired`.

### The design catalogue, and editing a design one piece at a time

`GET /api/stacks/design/catalog` describes everything the designer's panels offer:

| Key | Contents |
| --- | --- |
| `nodes`, `frames` | one entry per node type and cluster type: its `placement` (`standalone`, `member` of listed `frameTypes`, or `frame`), whether it is a `singleton`, what it `requires`, and its `options` (field, JSON `type`, accepted `values`, `default`, `description`, and `when` it applies). Clusters add `memberType`, `defaultMembers`, `minMembers`, `maxMembers`. |
| `relations` | references a node holds to another node — `monitor` (PMM), `backup` (SeaweedFS), `vault` (OpenBao), `oidc` (Keycloak), `ldap`, `kerberos`, `orchestrator`, `repository`, `storage` (Ceph), `app` (All in One) — with the field each is stored in |
| `edges` (per entry) | the lines a type draws and what may be at the other end: a proxy's backend, a simulator's database, replication between clusters (`async` or `bidir`) |
| `actions` (per entry) | endpoints that apply once deployed, with request body and when each applies; `commonActions` apply to every node |

`?type=pxc` narrows it to the `pxc` entries.

The design endpoints change one thing at a time and check it against the catalogue.
An unknown field, a wrong type or value, a relation to the wrong node type, a label
already in use, or a cluster outside its member range is refused with a message
naming what is accepted. Each call returns what it changed plus the validator's
`issues` for the whole design (`"ok": false` on an error); issues do not block the
edit.

```json
POST /api/stacks/12/design/frames
{
  "type": "pxc", "label": "pxc-a", "members": 3,
  "options": {"pxcMajor": "8.4", "generateCert": true},
  "relations": {"monitor": "pmm-mvqf0a1b-1"}
}

POST /api/stacks/12/design/nodes
{"type": "proxysql", "options": {"mode": "singlewrite"}}

POST /api/stacks/12/design/edges
{"from": "frame-mvqf0c2d-1", "to": "proxysql-mvqf0e3f-1", "type": "directional"}

PUT /api/stacks/12/design/nodes/proxysql-mvqf0e3f-1
{"label": "proxy-1", "options": {"cpus": 2}, "relations": {"monitor": null}}
```

- A new node or cluster gets the designer's defaults and is placed to the right of
  the canvas unless `x`/`y` are given. A sharded `psmdb` cluster takes its shape from
  `options.psmdbSetup` (`standard` or `minimum`), not `members`.
- Add a member to a cluster with `POST …/design/nodes` and `frameId`; remove one with
  `DELETE …/design/nodes/{nid}`, down to the cluster's minimum.
- `PUT` changes only what the body names. An option set to `null` is removed; a
  relation set to `null` or `""` is cleared. On a cluster, `memberOptions` applies to
  every member.
- The body takes `type`, `label`, `x`, `y`, `frameId`, `members`, `memberOptions`,
  `options` and `relations`, and nothing else. A setting written at the top level
  (`{"cpus": 2}` instead of `{"options": {"cpus": 2}}`) is refused by name, with a 400.
- Removing a node or cluster also removes its lines and every relation pointing at it,
  and a deployed node's container.
- Nodes cannot be added or removed while a deploy is running; options can change.
- Where a node runs is set under `options` like any other setting: `arch` on standalone
  nodes and clusters (a member runs on its cluster's), and `runtime` and `selinux` on the
  types that may run as a VM, e.g. `{"type":"ps","options":{"runtime":"vm"}}`. See
  [Running a node as a VM](#running-a-node-as-a-vm).

### Composing a stack

`POST /api/stacks/compose` builds a whole stack from a short description: kinds,
counts, versions, OS and relationships. It fills in package builds, cluster ids and
node references for you.

```json
POST /api/stacks/compose
{
  "name": "lab-1", "ttl": "8h",
  "nodes": [
    {"kind": "pxc", "count": 3, "version": "8.4.5", "os": "el8", "monitor": true},
    {"kind": "ps",  "version": "8.0.45", "os": "el9", "ldap": true, "monitor": true},
    {"kind": "pmm", "version": "3"}
  ]
}
```

| You write | It becomes |
| --- | --- |
| `"os": "el8"` | Oracle Linux 8 |
| `"version": "8.4.5"` | series `8.4`, the matching package build for that OS |
| `"version": "8.4"` | the latest build in that series |
| `"version": ""` | the newest series, latest build |
| `"kind": "pxc", "count": 3` | a cluster with 3 members |
| `"monitor": true` | monitoring by the PMM node in the spec |
| *(no Intranet node)* | an Intranet node is added (every stack needs one); reported in `added` |

**Relationships.** Each is a boolean that points the node at another node in the
spec. When the spec has more than one candidate, name it with the matching `…With`
option (`monitorWith`, `ldapWith`, …).

| Option | Wires | Provided by | Available on |
| --- | --- | --- | --- |
| `monitor` | PMM monitoring | `pmm` | every engine, cluster and ProxySQL |
| `ldap` | directory authentication | `intranet`, `sambaad` | `ps`, `pg`, `pg-pgdg`, `psm`, `psmrs`, `psmdb`, `valkey`, `pxc`, `ps-repl`, `valkey-cluster`, `valkey-sentinel` |
| `oidc` | Keycloak single sign-on | `keycloak` | `ps`, `pg`, `psm`, `psmrs`, `psmdb`, `pmm`, `pxc`, `ps-repl` |
| `kerberos` | GSSAPI single sign-on | `sambaad` | `pg`, `pg-pgdg`, `psm`, `psmrs`, `psmdb` |
| `vault` | data-at-rest keys in OpenBao | `openbao` | `ps`, `pg` (pg_tde: PostgreSQL 17–19), `psm`, `psmrs`, `psmdb`, `pxc`, `ps-repl`, `patroni` |
| `backup` | backups to S3 | `seaweedfs` | `ps`, `mysql`, `pg`, `pg-pgdg`, `pxc`, `ps-repl`, `mysql-repl`, `patroni`, `patroni-pgdg`, `repmgr`, `pg-stream`, `pg-stream-pgdg`, `psmrs`, `mdb-rs`, `psmdb`, `mdb-sharded` |
| `orchestrator` | topology discovery and failover | `orchestrator` | `ps-repl`, `mariadb-repl`, `mysql-repl` |

```json
{
  "name": "sso-lab",
  "nodes": [
    {"kind": "keycloak"},
    {"kind": "ps", "version": "8.4.11", "os": "el9", "oidc": true, "monitor": true},
    {"kind": "pmm", "oidc": true},
    {"kind": "openbao"},
    {"kind": "psm", "os": "el9", "vault": true, "ldap": true}
  ]
}
```

**Lines (`to`).** Proxies and simulators find their database through a line on the
canvas. `"to"` names the target; omit it and compose uses the only valid one, or
refuses and lists the candidates.

| Kind | Connects to |
| --- | --- |
| `proxysql`, `proxysql-cluster` | `pxc`, `ps-repl`, `mysql-repl` |
| `proxysql` alone (upstream ProxySQL 3) | also `pg`, `pg-pgdg`, `patroni`, `patroni-pgdg`, `repmgr`, `pg-stream`, `pg-stream-pgdg`, `spock` |
| `haproxy` | one of `patroni`, `patroni-pgdg`, `repmgr`, `pg-stream`, `pg-stream-pgdg`, `spock`, `pxc`, `ps-repl`, `mysql-repl` |
| `pgbouncer` | one of `pg`, `pg-pgdg`, `patroni`, `patroni-pgdg`, `repmgr`, `pg-stream`, `pg-stream-pgdg`, `spock` |
| `perfsim` | `ps`, `mariadb`, `mysql`, `pxc`, `ps-repl`, `innodb`, `mariadb-repl`, `mariadb-galera`, `mysql-repl`, `mysql-innodb`, `pg`, `patroni`, `repmgr`, `pg-stream`, `spock`, `psm`, `psmrs`, `psmdb`, `valkey`, `valkey-cluster`, `valkey-sentinel`, `haproxy`, `proxysql`, `pgbouncer` |

`mclusteradmin` takes no line. MClusterAdmin gets a ready-made
connection string when the spec has exactly one MongoDB.

```json
{"kind": "haproxy", "os": "el9"}
{"kind": "perfsim", "to": "haproxy-01"}
```

**Shaping the machine.** Per-node options; a kind that would ignore one refuses it.

| Field | Effect |
| --- | --- |
| `netLatencyMs`, `netJitterMs`, `netLossPct`, `netRateMbit` | delay, jitter, loss and a rate cap on the node's database and cluster ports |
| `netAllTraffic` | apply those to all of the node's traffic |
| `deviceReadMbps`, `deviceWriteMbps` | disk throughput limits |
| `cpus`, `memoryGb` | container limits (a VM's size, on a VM node) |
| `arch` | `amd64` or `arm64`; left out, the node follows the host it is deployed on |
| `runtime` | `docker` (default) or `vm`; see [Running a node as a VM](#running-a-node-as-a-vm) |
| `selinux` | a VM node's SELinux mode: `enforcing` or `permissive`; left out, the kind's default |

**Per-engine choices**: `replMode` (`async`, `semisync`, `innodbcluster`,
`groupreplication`), `mode` (ProxySQL `singlewrite`/`loadbal`, or `rwsplit`/`primary` in
front of PostgreSQL; PgBouncer pool mode `transaction` by default, `session` or
`statement`), `mysqlRouter`, `setup` (sharded PSMDB or MongoDB: `standard` or `minimum`;
`count` is refused),
`buckets` and `tls` (SeaweedFS), `alertEmail` (Orchestrator), `certTtl` (`365d`,
`2h`, `30m`). `GET /api/stacks/compose/kinds` lists exactly which options each kind
takes.

```json
{
  "name": "pool-lab", "ttl": "4h",
  "nodes": [
    {"kind": "patroni", "count": 3, "os": "el9"},
    {"kind": "pgbouncer", "os": "el9", "mode": "transaction", "cert": true},
    {"kind": "perfsim", "to": "pgbouncer-01"}
  ]
}
```

**What compose adds or refuses for you**

- `oidc` turns on the Keycloak node's certificate, and a Keycloak node brings the
  Ubuntu desktop it needs (its admin console is reachable only from inside the stack).
- A `pmm` node serves HTTPS with a certificate from the Intranet CA, as one added on the
  canvas does; `"cert": true` is accepted and is the default.
  `"options": {"generateCert": false}` keeps PMM's own self-signed certificate. Applying a
  stack file again leaves a deployed PMM's certificate as it was built.
- `oidc` on Percona Server is refused below 8.4.11-11 (9.7.2-2 on the 9.7 series).
- OpenBao runs only on Oracle Linux 9 and the VNC desktop only on Ubuntu 24.04.
- Only one each of `intranet`, `keycloak`, `openbao` and `vnc` per stack.
- Patroni and repmgr clusters need at least 3 members.
- Not composable: All in One, Stock Market Sim, Pager Panic, Cluster Cadet, Repository and
  Ceph nodes. Add them with the design endpoints, or start from a template. A K3D cluster is
  the kind `k3d`, a Kubeadm cluster `kubeadm` and a Linux Client `linuxclient`.

**Any other option** by its design-catalogue name: `"options"` sets fields on the node
(or a cluster's frame) and `"memberOptions"` on every member. They are checked like
the design endpoints and override the shorthand.

```json
{"kind": "patroni", "count": 3,
 "options": {"usePgBackRest": true, "pgAudit": true},
 "memberOptions": {"cpus": 2}}
```

**`"dryRun": true`** reports the resolved plan — `design`, `resolved` (versions, OS
and architecture per entry), `added` and the validator's `issues`, with `ok` false on
an error — without creating anything. Errors name what is available: the builds in a
series, the OS aliases, the member range, or the node to add. For VM nodes the issues
also include an error when the QEMU an architecture's VMs need is missing, and a
warning when the stack's VMs, with the VMs already running, would not fit in the
machine's memory.

### Running a node as a VM

A node can run as a virtual machine under [Lima](https://lima-vm.io) instead of in a
container. `GET /api/system/settings` lists the types that can in `vmTypes`, and says
in `vmUnavailable` why none can when Lima is not installed. See [VM nodes](VM_NODES.md).

| Field | On | Values |
| --- | --- | --- |
| `runtime` | a node or cluster (members follow their cluster) | `docker` (or left out) or `vm` |
| `arch` | a node or cluster | `amd64` or `arm64`; the other architecture from the host runs under emulation |
| `selinux` | a VM node or cluster on an OS with SELinux | `enforcing` or `permissive`; left out, the type's default |

Validation refuses:

- a VM node of a type not in `vmTypes`, or when Lima is not installed;
- VM nodes in a stack without an Intranet node, through which they reach the stack
  network;
- a VM node on an OS with no Lima template (VMs run Oracle Linux 8, 9 or 10, Ubuntu
  22.04 or 24.04, or Debian 12 or 13);
- a VM node whose architecture needs a QEMU that is not installed;
- a Linux Client for core-dump analysis as a VM.

Disk read/write limits apply to containers only, and validation warns when a VM node
has them.

Compose does not deploy; call `POST /api/stacks/{id}/deploy` afterwards.

## Templates

**UI:** **New stack → Start from**, and **Export → Save as template…** on the canvas.

| To do this | API |
| --- | --- |
| List templates (built-in and yours) | `GET /api/templates` |
| Save a canvas as one | `POST /api/templates` |
| Read one, with its design | `GET /api/templates/{id}` |
| Rename or re-describe it | `PUT /api/templates/{id}` |
| Delete one of yours | `DELETE /api/templates/{id}` |
| Download as `.json` | `GET /api/templates/{id}/export` |
| Import one | `POST /api/templates/import` |

Built-in templates have ids like `builtin:pxc-proxysql-perfsim`; saved ones are numbers.
Saved templates are stripped of secrets, host paths and pinned host ports.

## Nodes

**UI:** click a node for its panel; right-click for its menu.

![The right-click menu on a running node](screenshots/getting-started-node-menu.png)

| To do this | API |
| --- | --- |
| A node's panel: type, address, published ports, credentials, certificate | `GET …/nodes/{nid}` |
| List a stack's nodes | `GET /api/stacks/{id}` |
| Start · stop · restart | `POST …/nodes/{nid}/start` · `/stop` · `/restart` |
| Open a root console (a token needs `write` scope) | `GET …/nodes/{nid}/term` *(WebSocket)* |
| Run one command: stdout, stderr and its exit code | `POST …/nodes/{nid}/exec` `{"argv": [...], "stdin", "timeout", "user"}` |
| List the pods on a Kubernetes server node | `GET …/nodes/{nid}/k8s/pods` |
| Console inside a pod's container | `GET …/nodes/{nid}/term?namespace=&pod=&container=&shell=` *(WebSocket)* |
| The `ssh -L` tunnel line | `GET …/nodes/{nid}/sshforward` |
| Copy files onto a node (drag and drop) | `POST …/nodes/{nid}/upload` *(multipart)* |
| Download a MongoDB node's `diagnostic.data` and log | `GET …/nodes/{nid}/mongo/diagnostic` |
| Who is primary, and who could take over | `GET …/nodes/{nid}/switchover` |
| Make this member the primary | `POST …/nodes/{nid}/promote` |
| Open a node's web UI through the DBCanvas port | `POST /api/browse` `{"url"}` |
| Open a link in the stack's VNC desktop | `POST /api/browse/desktop` `{"url"}` |

![A deployed node's panel](screenshots/getting-started-node-panel.png)
![Credentials on a node's panel](screenshots/getting-started-credentials.png)

Passwords are generated per deployment and returned by `GET …/nodes/{nid}`, so a
script can connect without anyone pasting one.

```sh
curl -s -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"argv": ["mysql", "-e", "SHOW STATUS"]}' $API/stacks/12/nodes/$NODE_ID/exec
```

![A root console in the browser](screenshots/terminal.png)

On the console WebSocket, binary frames are keystrokes and text frames are
`{"type":"resize"}` messages. It opens on a node whose container is running: a `running` node, or
one still `pending`, `provisioning` or in `error` whose deployment in `GET /api/stacks/{id}` has
`"containerUp": true`. A node whose image has no shell answers `409`.

**Opening a node's web UI in a window.** `POST /api/browse {"url":
"http://localhost:32790/vnc.html"}` finds the node publishing that host port, checks
it is on one of your stacks, and returns a `/_p/<key>/…` address that DBCanvas proxies
to the node — so only DBCanvas's own port needs to be reachable. In a shared session,
a window the host or driver opens opens for everyone. A watching guest can view
proxied pages but not submit to them; a VNC desktop is shown to them view-only.

**Opening a link in the VNC desktop.** `POST /api/browse/desktop {"url": "…"}` opens
the link as a Firefox tab on the stack's running VNC desktop, using the node's
name on the stack network, and returns `{"desktopLink", "desktop", "opened"}`. `409`
when the stack has no running VNC desktop; a watching guest gets `403`.

> [!NOTE]
> A node gets a new host port each time it starts. Re-read the node after a restart.

### Switching the primary

**UI:** right-click a member of a replicated cluster → **Replication role**. A replica
offers **Promote to primary**; the primary offers **Demote — hand primary to** with each
replica's lag. Members that cannot take over are greyed, with the reason.

| Cluster | How the switch is made |
| --- | --- |
| Patroni | `patronictl switchover --candidate` |
| repmgr | `repmgr standby switchover --siblings-follow` |
| Streaming replication | `CHECKPOINT` and a clean shutdown of the primary, the candidate replays past the primary's shutdown checkpoint, `pg_promote()`; the old primary becomes a standby (`pg_rewind` if it cannot follow) and the others re-point `primary_conninfo` |
| MongoDB replica set (and each shard or config set) | other secondaries frozen, primary steps down, candidate elected |
| Group Replication / InnoDB Cluster | `group_replication_set_as_primary()` |
| MySQL and MariaDB replication (GTID or not) | writes frozen on the primary, every replica caught up, then the candidate made writable and the others re-pointed |

For MySQL and MariaDB, if a replica does not catch up within a minute, writes are
restored and nothing changes. A switch is refused while any replica is not
replicating. Semi-sync moves with the primary.

HAProxy, ProxySQL, PgBouncer and MySQL Router follow the new primary. The design is
updated, so a redeploy keeps the new roles. The response lists every step, and which
step failed if one did. PXC, Galera and Spock have no primary to move.

### Rebuilding a replica, rolling restarts, comparing configuration

**UI:** right-click a cluster member.

- **Rebuild from primary…** (**Rebuild (full state transfer)…** on PXC and Galera)
  discards the member's data, copies it afresh and puts it back into replication:

  | Cluster | How |
  | --- | --- |
  | MySQL / Percona Server 8.0.17+ replication | CLONE plugin |
  | MariaDB, older MySQL | a consistent `mariadb-dump` / `mysqldump` of the primary |
  | Group Replication / InnoDB Cluster | rejoin with clone recovery |
  | Patroni | `patronictl reinit` |
  | repmgr | `repmgr standby clone`, then `standby register` |
  | Streaming replication | `pg_basebackup` through the member's replication slot |
  | MongoDB replica set | full initial sync |
  | PXC, MariaDB Galera | full SST |

  `GET …/nodes/{nid}/rebuild` shows the plan (or why not) and the running or last
  rebuild; `POST` starts it.
- **Rolling restart of the cluster…** restarts members one at a time, replicas first,
  each caught up before the next, optionally handing over the primary first.
  `GET`/`POST …/nodes/{nid}/rolling-restart` `{"switchover": true}`.
- **Compare configuration…** shows the settings that differ across members:
  `GET …/nodes/{nid}/config-drift`.

The **Live details** tab of a database node shows its error log
(`GET …/nodes/{nid}/errorlog?lines=200`, up to 1000) and links to its PMM dashboards
when monitored.

### Database users, failure drills, backups

**UI:** right-click a cluster member.

- **Database users…** lists the cluster's accounts, which members have each, and
  whether passwords match. Create (read, read and write, or admin; one database or
  all), rotate or drop an account on the primary. `GET`/`POST …/nodes/{nid}/db-users`
  `{action, name, host, password, privilege, database}`.
- **Failure drill…** tests a real failure and checks off what happened: *kill
  the primary* (Patroni, MongoDB, Group Replication, any Galera member) kills its
  container or VM at once, as a crash does, and you bring it back with **Restart**; or
  *stop replication* on a MySQL/MariaDB replica. `GET`/`POST …/nodes/{nid}/drill`,
  `DELETE /api/stacks/{id}/drill`.

A cluster deployed with backups shows the age of its newest backup on its header (red
for none, amber past a day) and **Back up now**: `GET …/frames/{fid}/backup-status`.

### Before a redeploy

Deploy works per member:

- a cluster with no built members is built whole;
- a cluster whose members are all built (running, or stopped on purpose) is left alone;
- a cluster with built and new members builds **only the new members**, which join the
  running cluster.

| Cluster | How a new member joins |
| --- | --- |
| Percona Server / MySQL replication | CLONE from the primary (a consistent dump where CLONE is unavailable), then replicates read-only |
| MariaDB replication | a consistent `mariadb-dump` of the primary |
| PXC, MariaDB Galera | full state transfer |
| InnoDB Cluster / Group Replication | `addInstance` with clone recovery |
| Patroni | joins etcd; Patroni takes a base backup from the leader |
| repmgr | `repmgr standby clone` and `register` |
| Streaming replication | `pg_basebackup` from the primary; added to `synchronous_standby_names` when the cluster is synchronous |
| MongoDB replica set | added with `replSetReconfig`, initial sync |

Sharded MongoDB, Spock, Valkey cluster and Kubernetes frames cannot take a new member
yet; validation and deploy refuse it.

`GET /api/stacks/{id}/deploy/preview` lists what a deploy would do: nodes deleted
from the canvas (removed with their volumes), nodes to build, members to join, and
refused clusters with the reason, and in `finish` running nodes whose sign-in through Keycloak or
the directory was skipped earlier and is set up now. Settings changed on running nodes are not applied
by a deploy.

### Health, history and alerts

DBCanvas samples every deployed stack every 30 seconds by default (**Settings → Stack
history and alerts**). The canvas's **Health** button shows:

- **Alerts** open now: a database down, replication broken, a replica behind, a
  filesystem filling, connections running out, a transaction open too long, a long
  lock wait, a deadlock. Each opens after two bad samples (database down: one),
  closes after two good ones, and reaches the notification bell. A node stopped or
  restarted by DBCanvas raises nothing.
- **Timeline**: role changes, unplanned failovers, switchovers, rebuilds, restarts,
  lifetime changes, and each deploy's start and outcome (kind `deploy`).
- **Trends**: a day of CPU, memory, lag, QPS, TPS, connections, IOPS and filesystem
  use per node.
- **Rules**: the stack's thresholds.

| To do this | API |
| --- | --- |
| Every account of the stack's nodes and its password | `GET /api/stacks/{id}/passwords` |
| The accounts of one Kubernetes cluster, read from its Secrets now | `GET /api/stacks/{id}/passwords/clusters/{fid}` |
| Samples, timeline and open alerts | `GET /api/stacks/{id}/history?minutes=60` (up to a day) |
| Open alerts and rules | `GET /api/stacks/{id}/alerts` |
| Change the rules | `PUT /api/stacks/{id}/alert-rules` |
| Open alerts across all your stacks | `GET /api/alerts/summary` |

Default rules: replica lag 30 s, filesystem 85 %, connections 90 %, transaction open
10 minutes (`trxSec`), lock wait 30 s (`lockWaitSec`); `0` switches a threshold off.

### A console inside a pod

On a **k3s server node**, the `…/term` WebSocket also takes `namespace`, `pod`,
`container` and `shell` (`auto`, `bash`, `sh`, `mysql`, `psql` or `mongosh`) and opens
the console inside that container. Nothing is configured on your machine and no port
is published. Invalid names get an HTTP error before the socket opens.

`GET …/nodes/{nid}/k8s/pods` lists every pod with its containers, their state
(`running`, `waiting`, `terminated`), which are init containers, and which database
clients each can start (`clients`). Read it fresh each time: the operator recreates
pods with new names.

```sh
curl -s -H "$AUTH" $API/stacks/12/nodes/$NODE_ID/k8s/pods | jq .
```

With `shell=mysql`, `psql` or `mongosh` the console opens that client already logged
in as an administrator. The password is read inside the container from what the
operator mounted, and never passes through DBCanvas:

| Client | Credential used | Offered on containers |
| --- | --- | --- |
| `mysql` | `/etc/mysql/mysql-users-secret/root`, else `$MYSQL_ROOT_PASSWORD` | `pxc`, `mysql`, `haproxy`, `pxc-monit`, `proxysql` |
| `psql` | peer authentication as `postgres` | `database`, `postgres` |
| `mongosh` | `/etc/users-secret/MONGODB_DATABASE_ADMIN_{USER,PASSWORD}` | `mongod`, `mongos` |

If the client, credential or server is missing, the console says what was missing and
opens a shell instead.

## Clusters & backups

These act on a cluster (frame) or on one database node.

| To do this | API |
| --- | --- |
| Add or remove PMM monitoring on every member | `POST …/frames/{fid}/pmm` |
| Add or remove Orchestrator on a MySQL replication cluster | `POST …/frames/{fid}/orchestrator` |
| When the cluster was last backed up | `GET …/frames/{fid}/backup-status` |
| **Patroni (pgBackRest)**: back up · list backups · restore (latest, a time, or a set) | `POST …/frames/{fid}/patroni/backup` · `GET …/patroni/backups` · `POST …/patroni/restore` |
| **Standalone PostgreSQL (pgBackRest)**: back up · list · restore | `POST …/nodes/{nid}/pg/backup` · `GET …/pg/backups` · `POST …/pg/restore` |
| **MongoDB (PBM)**: back up a replica set or sharded cluster | `POST …/frames/{fid}/pbm/backup` |
| **repmgr**: back up from the primary (pgBackRest or Barman) | `POST …/frames/{fid}/barman/backup` |
| **Streaming replication**: a pgBackRest full backup on the current primary | `POST …/frames/{fid}/pgstream/backup` |
| **XtraBackup, PS or MySQL replication, or PXC cluster**: back up · list · restore · delete | `POST …/frames/{fid}/xb/backup` · `GET …/xb/backups` · `POST …/xb/restore` · `POST …/xb/delete` |
| **XtraBackup, standalone Percona Server or MySQL**: the same four | `…/nodes/{nid}/xb/backup` · `/backups` · `/restore` · `/delete` |
| **Patroni standby cluster**: links and live state · promote (and delete the link) | `GET …/frames/{fid}/patroni/standby` · `POST …/patroni/promote` |
| Run pgbench on a PostgreSQL node · a Patroni leader | `POST …/nodes/{nid}/pg/pgbench` · `POST …/frames/{fid}/patroni/pgbench` |
| Rotate the pg_tde principal key | `POST …/nodes/{nid}/pg/tde/rotate` · `POST …/frames/{fid}/patroni/tde/rotate` |
| **MySQL-family keyring** (keyring file or OpenBao): status · rotate the master key · download the keyring file | `GET …/nodes/{nid}/mysql/keyring` · `POST …/mysql/keyring/rotate` · `GET …/mysql/keyring/file` |

XtraBackup backups go to SeaweedFS. `xb/backup` takes `{"type": "full"}` or
`{"type": "incremental"}`. `xb/restore` takes `{"mode": "backup", "name"}`,
`{"mode": "latest"}` or `{"mode": "time", "time"}`; `xb/delete` `{"name"}` also deletes
the incrementals built on it. A keyring-encrypted server's backup has `"keyring": "file"` or
`"vault"`: it was taken with a transition key DBCanvas keeps, and a restore writes a new master
key into each member's own keyring.

```sh
curl -s -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"type":"full"}' $API/stacks/12/frames/$FRAME_ID/xb/backup
```

![A PMM node's panel](screenshots/pmm-node.png)
![PMM's own web UI, reached from the panel](screenshots/pmm-web.png)

Ticking **Monitored by** on a deployed cluster calls `…/frames/{fid}/pmm`: it creates
the monitoring user on every member and registers each one.

## Version catalogues

What this installation can install. The designer's version pickers use these; a
script that builds a design should read them rather than guess a version.
`dbcanvas versions` shows the catalogue in use; `dbcanvas versions update` downloads
the newest, and `dbcanvas versions reset` goes back to the built-in one.

| Catalogue | API |
| --- | --- |
| Percona XtraDB Cluster | `GET /api/catalog/pxc` |
| Percona Server for MySQL | `GET /api/catalog/ps` |
| Percona Distribution for MySQL | `GET /api/catalog/pdps` |
| MySQL Community | `GET /api/catalog/mysqlce` |
| MySQL-family features by release | `GET /api/catalog/mysql-features` |
| MariaDB | `GET /api/catalog/mariadb` |
| Percona Server for MongoDB | `GET /api/catalog/psmdb` |
| Percona Distribution for PostgreSQL | `GET /api/catalog/ppg` |
| Spock (pgEdge) | `GET /api/catalog/spock` |
| Valkey | `GET /api/catalog/valkey` |
| ProxySQL · Orchestrator | `GET /api/catalog/proxysql` · `/api/catalog/orchestrator` |
| HAProxy | `GET /api/catalog/haproxy` |
| PMM 3 · PMM 2 | `GET /api/catalog/pmm` · `/api/catalog/pmm2` |
| k3s · Kubernetes operators | `GET /api/catalog/k3s` · `/api/catalog/operators` |
| Kubernetes releases (Kubeadm frame) | `GET /api/catalog/kubernetes` |
| What a Repository node can mirror | `GET /api/catalog/repository` |
| The OS base images built on this host | `GET /api/catalog/images` |

Engine catalogues list versions per OS.

```sh
curl -s -H "$AUTH" $API/catalog/ps | jq .
```

## Kubernetes frames

**UI:** the k3s node's panel on a K3D frame. These endpoints are addressed by frame;
the pod list and pod console are under [Nodes](#nodes).

![A K3D cluster frame on the canvas](screenshots/k3d-cluster.png)

| To do this | API |
| --- | --- |
| An admin kubeconfig | `GET …/frames/{fid}/k3d/kubeconfig` |
| Clusters you can watch live | `GET /api/k3d/states/targets` |
| Every object's state at once | `GET …/frames/{fid}/k3d/states` |
| One container's log (or the previous run's) | `GET …/k3d/states/logs?namespace=&name=&container=&previous=1` |
| One object as YAML | `GET …/k3d/states/manifest?kind=&namespace=&name=` |
| The board of [Kubernetes States](#kubernetes-states): reasons, changes, recordings, logs | `/api/k8sstates/…` |
| RBAC users: list · create · delete | `GET`/`POST …/frames/{fid}/k3d/users` · `POST …/k3d/users/delete` |
| A kubeconfig for one user | `GET …/k3d/users/{username}/kubeconfig` |
| TLS Secrets, parsed and checked | `GET …/frames/{fid}/k3d/certs` |
| Cross-cluster replication: read · re-seed the replica | `GET …/frames/{fid}/k3d/replication` · `POST …/k3d/replication/reseed` |
| The custom resource: read as a form model · patch | `GET`/`POST …/frames/{fid}/k3d/cr` |
| Secrets and ConfigMaps: list · read one · write keys | `GET …/k3d/objects?kind=secret` · `GET …/k3d/object?kind=&namespace=&name=` · `POST …/k3d/object` |
| Volumes: read · grow | `GET`/`POST …/frames/{fid}/k3d/storage` `{"sizeGiB"}` |
| PostgreSQL standby cluster: promote (and delete the link) | `POST …/frames/{fid}/k3d/pg/promote` |
| PostgreSQL logical replicas: list · add · remove · reseed · bootstrap log | `GET`/`POST …/k3d/logicalreplicas` · `POST …/logicalreplicas/remove` · `/reseed` · `GET …/logicalreplicas/bootstraplog` |
| PSMDB ClusterSync: status · start · stop · pause/resume/finalize | `GET …/k3d/clustersync` · `POST …/clustersync/start` `{"source": "<frame id>"}` · `/stop` · `/{action}` |
| Backups and restores: list · take · delete · restore · delete a restore | `GET`/`POST …/k3d/backups` · `POST …/k3d/backups/delete` · `POST …/k3d/restores` · `POST …/k3d/restores/delete` |
| Manifests the Backups tab applied | `GET …/k3d/backups/manifests[?name=]` |
| Backup bucket: list · delete · download (≤ 64 MiB) | `GET …/k3d/bucket?prefix=` · `POST …/k3d/bucket/delete` · `GET …/k3d/bucket/download?key=` |
| The bucket toolbox pod: status · start/stop | `GET`/`POST …/k3d/bucket/toolbox` `{"action"}` |

```sh
curl -s -H "$AUTH" $API/stacks/1/frames/k3d-01/k3d/kubeconfig | jq -r .kubeconfig > kube.yaml
KUBECONFIG=kube.yaml kubectl get pods -A
```

**Replication** between two PXC-operator frames is set up by drawing a line and
deploying ([Stacks](STACKS.md)). **Re-seed replaces the replica's data** with a fresh
backup of the source.

**Custom resource editor (`k3d/cr`).** `GET` returns the operator's CRD as a form model
(fields, types, enums, bounds) with the live `spec`. `POST` takes a JSON merge patch of
`spec` (`null` deletes a key), always dry-runs it on the API server first, and applies
nothing if it is rejected. Add `"dryRun": true` to validate only.

```sh
curl -s -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"patch":{"pxc":{"size":4}},"dryRun":true}' $API/stacks/1/frames/k3d-00/k3d/cr
```

**Secrets and ConfigMaps editor (`k3d/object`).** A write is a merge patch of `data`
(`set` and `remove`), dry-run first, `dryRun` to stop there. Secret values are plain
text in this API; DBCanvas handles the base64. The list returns key names and sizes
only. A non-text value is returned as `"binary": true` without its value. Errors
return the API server's message, never the value being written.

```json
POST …/frames/{fid}/k3d/object
{"kind": "secret", "name": "cluster1-secrets", "set": {"root": "new"}}
```

**Backups tab** — see [Operator Backups](OPERATOR_BACKUPS.md). The same calls work for
every Percona operator: the API finds the cluster and its storage from the frame.
On a cluster deployed without SeaweedFS, the storage is read from the cluster's own
`spec.backup.storages`.
Every write returns the manifest it applied and keeps a copy on the node; `"dryRun":
true` returns the manifest without applying it.

> [!WARNING]
> `restores` stops the cluster and replaces its data; there is no undo.
> `backups/delete` with `"data": true` also deletes the backup files from storage
> (refused for the PostgreSQL operator, which does not support it); without it only
> the record is deleted.

```sh
curl -s -H "$AUTH" -H 'Content-Type: application/json' -d '{}' \
  $API/stacks/1/frames/k3d-01/k3d/backups
curl -s -H "$AUTH" $API/stacks/1/frames/k3d-01/k3d/backups |
  jq '.backups[] | {name, state, destination}'
```

**Bucket** calls run `aws` in a toolbox pod on the cluster (`<cluster>-dbcanvas-s3`,
started on demand) with the cluster's own backup credentials, and each answer includes
the command it ran. Listing stops at the next `/` and pages with `after`. A larger
download is refused with the command to copy it inside the cluster instead.

### Kubernetes States

The board, its recording and everything read from them. See [Kubernetes States](KUBERNETES_STATES.md).

`src` names what is read: `live:<stack id>/<frame id>` for a running cluster of a stack, `kc:<id>` for a
cluster added by its kubeconfig, `dump:<id>` for a capture, uploaded ones included, and `rec:<id>` for a
kept recording. Times are milliseconds since 1970 unless said; 0 or absent is now, or an open end. The
first request for a running cluster starts its recorder, except `GET …/keep`, which starts nothing. A
capture has no recording: what needs one answers `409` or an empty list.

| Board | API |
| --- | --- |
| Everything there is to look at, each with its `src` | `GET /api/k8sstates/sources` |
| The board, now or at a moment (`dbcanvas k8s ls`) | `GET /api/k8sstates/board?src=[&at=]` |
| Follow a running cluster (`dbcanvas k8s watch`) | `GET /api/k8sstates/ws?src=` *(WebSocket)* |
| One object as YAML, secret values masked | `GET /api/k8sstates/object?src=&uid=[&at=]` |
| Why an object is not healthy (`dbcanvas k8s why`) | `GET /api/k8sstates/why?src=&uid=[&at=]` |
| Could a pod run on each node | `GET /api/k8sstates/fit?src=&uid=[&at=]` |
| CPU, memory and volume use over the recording: pod, node or claim | `GET /api/k8sstates/usage?src=&uid=[&from=&to=]` |
| What the other pages can do with the source | `GET /api/k8sstates/handoff?src=` |
| What open labs expect to happen on the cluster, and whether it was seen | `GET /api/k8sstates/expected?src=` |

| Changes and time | API |
| --- | --- |
| What changed (`dbcanvas k8s watch --no-follow`) · as CSV | `GET /api/k8sstates/entries?src=[&from=&to=&uid=&kind=&quiet=1]` · `GET /api/k8sstates/entries.csv?…` |
| One change: before, after, difference, who, what followed | `GET /api/k8sstates/entry?src=&seq=` |
| One object over the recording | `GET /api/k8sstates/history?src=&uid=` |
| The strip: counts, named bursts, gaps, bookmarks | `GET /api/k8sstates/summary?src=[&from=&to=&n=240]` |
| What changed since a moment, in one line | `GET /api/k8sstates/away?src=&since=` |
| Two sources or moments, one over the other | `GET /api/k8sstates/compare?a=[&aAt=]&b=[&bAt=]` |
| Bookmark a moment · write a note · delete either | `POST /api/k8sstates/bookmark?src=` `{"at", "text"}` · `POST /api/k8sstates/note?src=` `{"uid", "at", "text"}` · `DELETE /api/k8sstates/entry?src=&seq=` |
| Send a window, a moment or an object to an investigation | `POST /api/k8sstates/evidence?src=` `{"investigation", "from", "to", "at", "uid", "name", "note"}` |

| Recording | API |
| --- | --- |
| Whether a cluster is recorded, and what the recording holds (`dbcanvas k8s record status`) | `GET /api/k8sstates/keep?src=` |
| Keep recording it with nobody watching, or stop (`dbcanvas k8s record start`, `stop`) | `POST /api/k8sstates/keep` `{"src", "on", "minutes"}` |
| Kept recordings: list · keep one · rename · delete | `GET`/`POST /api/k8sstates/recordings` `{"src", "from", "to", "name"}` · `PATCH`/`DELETE /api/k8sstates/recordings/{rid}` |
| Export one · import one | `GET /api/k8sstates/recordings/{rid}/export` · `POST /api/k8sstates/recordings/import` *(multipart `file`)* |
| Tell me when: list · add · delete | `GET`/`POST /api/k8sstates/alarms?src=` · `DELETE /api/k8sstates/alarms?id=` |

| Logs and events | API |
| --- | --- |
| Which logs there are, and which to open for an object | `GET /api/k8sstates/logsources?src=[&uid=&at=&seq=]` |
| Logs, events and changes in time order | `GET /api/k8sstates/stream?src=&sources=[&from=&to=&around=&before=&after=&limit=&q=&level=&events=1&changes=1&quiet=1&scope=&uids=]` |
| The same, followed | `GET /api/k8sstates/stream/ws?src=&sources=…` *(WebSocket)* |
| The same, as a text file | `GET /api/k8sstates/stream/download?src=&sources=…` |
| Read them in Log Summary | `POST /api/k8sstates/stream/logsummary?src=` `{"sources", "from", "to", "events"}` |
| The operator's code that writes a line | `GET /api/k8sstates/logcode?src=&source=&text=` |
| Events, grouped by reason and object | `GET /api/k8sstates/events?src=[&ns=&uid=&at=&from=&to=&type=&q=&buckets=40]` |

| Clusters by kubeconfig, and captures | API |
| --- | --- |
| The clusters that were added | `GET /api/k8sstates/clusters` |
| What contexts a kubeconfig has · add one of them | `POST /api/k8sstates/clusters/contexts` `{"kubeconfig"}` · `POST /api/k8sstates/clusters` `{"name", "kubeconfig", "context"}` |
| Rename, or a new kubeconfig · test · forget | `PUT /api/k8sstates/clusters/{kid}` · `POST /api/k8sstates/clusters/{kid}/check` · `DELETE /api/k8sstates/clusters/{kid}` |
| Upload a cluster-dump and keep it | `POST /api/k8sstates/upload` *(multipart `file`)* |
| Board objects of a kept cluster-dump | `POST /api/k8sstates/dumps/{did}` |
| From an archive: an object's YAML · a pod's files · any file | `GET /api/k8sstates/archive/manifest?dump=&kind=&namespace=&name=` · `GET /api/k8sstates/archive/logs?dump=&namespace=&name=&file=` · `GET /api/k8sstates/archive/files?dump=&path=` |

```sh
SRC=live:1/k3d-01
curl -s -H "$AUTH" "$API/k8sstates/board?src=$SRC" | jq -r '.objects[] | select(.tone=="bad") | "\(.kind) \(.name): \(.summary)"'
curl -s -H "$AUTH" "$API/k8sstates/entries?src=$SRC&from=$(( ($(date +%s) - 600) * 1000 ))" | jq '.entries'
curl -s -H "$AUTH" -H 'Content-Type: application/json' \
  -d "{\"src\":\"$SRC\",\"on\":true,\"minutes\":480}" $API/k8sstates/keep
```

Adding, changing, testing and forgetting a cluster by kubeconfig, and reading its contexts, need the
owner or a token with the `admin` scope. A kubeconfig is never in an answer.

**A board** is `{at, source, operator, operators[], clusterNamespace, objects[], namespaces[], kinds[],
edges[], notes{}, roles{}, usage{}, metricsAt, metricsNote, nodes[], risks[], volumes[], operations[],
warnings[]}`. `notes`, `roles` and `usage` go by `uid`.

| Part | |
| --- | --- |
| object | `{uid, kind, namespace, name, tone, summary, owner, ownerUid, createdAt, labels, node, restarts, revision, props[], events[], eventsN, startupN, containers[]}`. `tone` is `ok`, `warn`, `bad`, `done` or empty and comes from the object's own status only. A property is `{key, value, tone}`. `events` are its newest warnings, `eventsN` how many there are, and `startupN` the probe failures of its start, which are in neither. `revision` is a pod's, or the newest of a StatefulSet. |
| edge | `{from, to, type}`, read "from *type* to": `owns`, `runs on`, `mounts`, `uses`, `selects`, `serves`, `manages`, `made by`, `acts on` |
| note | `{kind, text, detail, to, n}`: `because`, `affects`, `reason` or `stuck` |
| role | `{role, writer, text, source, at}`: a database pod's role, whether it takes the writes, and where that was read |
| usage | CPU in thousandths, memory and volumes in bytes: `cpu`, `cpuReq`, `cpuLimit`, `mem`, `memReq`, `memLimit`, `volUsed`, `volCap`, and the container nearest its limit as `cont`, `contMem`, `contMemLimit` |
| operation | `{id, kind, title, since, ended, seen, wait, step, steps[], progress, stuck, failed, from, to, past, gapMs, uid, uids[], name, namespace}`. `kind` is `drain`, `update`, `version`, `scale`, `backup`, `restore`, `failover`, `restarts`, `resize` or `certificate`. `seen` false reads "looks like". |

**An entry** of the changes is `{seq, t, op, uid, kind, ns, name, changes[], tone, wasTone, spec, by, byText,
quiet, text, until, event, ref}`.

- `op` is `add`, `mod` or `del`; `event` for a Kubernetes event; `gap` for a stretch from `t` to `until`
  that nobody watched; `bookmark`, `note` or `mark` (what DBCanvas wrote: a condition that came true, a
  capture taken, `Recording stopped`); `base` for what was there when the recording starts. A `gap` with a
  `kind` is of that kind only.
- A change is `{key, from, to, tone}`. `spec` says the settings changed. `by` is the program that wrote it
  and `byText` the same in words. `quiet` is a retry or a counter.
- A bookmark on an earlier moment has when it was written in `t` and the moment in `until`.
- `entries` answers `{entries, from, to, bytes, cut, limits}`: `from` and `to` are the ends of the recording,
  `cut` is true when only the newest 20,000 are in it, and `limits` is `{bytes, ms, entries}`.
- `entry` answers `{entry, before, after, diff[], diffCut, by, byText, wrote[], changesBefore, followed[],
  followedCut}`. A line of `diff` is `{op, text, n}` with `op` a space, `-`, `+` or `fold`.

**The WebSocket** sends `hello` (state, recording, viewers, and the kinds that can be watched besides), then
`board`, then a `delta` for each update: `objects`, `gone`, `entries`, `dropped`, and each other part of the
board only when it changed, whole. `status`, `recording`, `viewers`, `kinds` and `dbreads` come when those
change. A `read` token can follow, here and on `stream/ws`. The commands below other than `look` need the
`write` scope, or control in a shared session; without it the answer is `{type: "refused", cmd, text}`. It
takes:

| Send | |
| --- | --- |
| `{"cmd": "look", "uid", "view"}` | what you have open, for the other viewers |
| `{"cmd": "keep", "on", "minutes"}` | as `POST …/keep` |
| `{"cmd": "kind", "kind": "<plural>.<group>", "on"}` | watch another custom resource, for everybody |
| `{"cmd": "dbreads", "on"}` | ask the databases for their roles, on a cluster of a stack |

**`keep`** answers `{src, label, running, state, text, viewers, recording}`. `running` is whether something
records now, `state` is `watching`, `sampling` or `reconnecting` with the reason in `text`, and `recording`
is `{from, to, entries, bytes, keep, keepUntil, limitBytes, limitMs, failed}`. `minutes` is at most 2880,
and 120 when absent. The `POST` answers once the cluster has been read, or after 40 seconds when it does not
answer; it is kept recording either way.

**`why`** answers `{uid, lead, body, facts[], fixLead, fixes[], raw[], log, healthy}`. A fact is `{text, tone,
detail, source, to}`. Each of `fixes` finishes the sentence `fixLead` begins, `raw` holds the messages it was
read from, and `log` names a log to read next.

**`compare`** answers `{a, b, sameSource, counts, objects[], entries[], leftOut[]}`. Each object also has `state`
(`same`, `changed`, `added` or `gone`), `wasTone`, `changes[]` and `recreated`. `leftOut` names the kinds that
only a capture, or only a watched cluster, can hold; they are in neither list.

**`recordings`**: kept recordings take up to 2 GB together. Keeping or importing one that does not fit answers
`409`.

**`alarms`** takes one condition:

| `kind` | With |
| --- | --- |
| `property` | `objKind`, `namespace`, `name`, `key`, `when` (`is`, `not` or `changes`), `value`. `Summary`, `Role` and `Writer` are keys too. |
| `tone` | `objKind`, `namespace`, `name`, `when` (`ok` or `bad`) |
| `operation` | `operation`, its id, and `title` |
| `restart` | `namespace` and `name`, both optional; the name may hold `*` |
| `object` | `objKind`, `when` (`appears` or `disappears`), `namespace` and `name` optional |

`then` is `capture` or `stop` (end keep recording), and `repeat` keeps it after it came true. The answer says
`already` when it is true now: then it waits for the next time.

**`stream`** reads the newest lines, or those `around` a moment, `from`…`to`, or a page `before` or `after` a
cursor.

- `sources` is a comma-separated list of `<namespace>/<pod>/<container>`, with `:previous` for the run before
  the last restart. On a capture the third part is a file of the pod. At most 40.
- `limit` is 500, at most 5,000. `level` is `warn` or `error`, and worse. `q` is plain text, or `/…/` for a
  regular expression. `scope` says whose events and changes: `related`, `ns` (default) or `all`.
- It answers `{rows[], older, newer, from, to, sources[], notes[], clocks, untimed[], operator, levels}`. A row
  is `{id, t, src, kind, level, text, json, read, uid, …}`, `t` in milliseconds with decimals. `older` and
  `newer` are the cursors.
- A container that cannot be read is a note in the answer, not an error.
- The socket sends `hello`, `rows`, `source` and `note`, and takes nothing.

## All in One

Many database instances inside one node.

| To do this | API |
| --- | --- |
| List instances, with engine, version, port and state | `GET …/nodes/{nid}/aio/instances` |
| Start · stop · restart one | `POST …/aio/instances/{inst}/start` · `/stop` · `/restart` |
| Tail one instance's log | `GET …/aio/instances/{inst}/logs` |

## Repository, Ceph and Linux Client nodes

| To do this | API |
| --- | --- |
| Add packages, images or operator releases to a Repository node | `POST …/nodes/{nid}/repository/add` |
| Re-sync a Repository node | `POST …/nodes/{nid}/repository/sync` |
| A Ceph node's health, capacity and RBD images | `GET …/nodes/{nid}/ceph` |
| A Linux Client's kubeconfig · replace it | `GET`/`POST …/nodes/{nid}/kubeconfig` |
| Set a Linux Client's current kubeconfig context | `PUT …/nodes/{nid}/kubeconfig/context` |
| Linux Client ClusterSync (MongoDB to MongoDB): status · start · stop · document counts | `GET …/nodes/{nid}/pcsm` · `POST …/pcsm/start` `{source, target, include, exclude, fresh}` · `POST …/pcsm/stop` · `GET …/pcsm/compare` |
| Pause, resume, resume-failed or finalize it | `POST …/nodes/{nid}/pcsm/{action}` |

Repository `add` and `sync` return `202`; progress shows on the node.

# Running load

## Data Generator

Fill tables with realistic data — one table, or several in foreign-key order — or create a whole
related schema (a scenario: an online store, an HR application, a library, a blog, a helpdesk) and
fill it in one job. See [Data Generator](DATA_GENERATOR.md); `dbcanvas datagen` does the same from
the command line.

![The Data Generator](screenshots/data-generator.png)

| To do this | API |
| --- | --- |
| Nodes it can write to | `GET /api/datagen/connections` |
| Databases on a node | `GET /api/datagen/stacks/{id}/nodes/{nid}/databases` |
| Tables, with row counts (partitions are left out) | `…/tables?db=` |
| A table's columns, keys, checks and suggested generators | `…/columns?db=&schema=&table=` |
| Preview rows without writing (`?rows=` up to 100) | `POST …/preview` |
| Insert 20 rows and roll them back, naming the column the table refuses | `POST …/test-insert` |
| Start a job (a row count; or `mode` `size` with `targetBytes`, or `trickle` with `rateLimit`; `truncate` with `truncateConfirm`) | `POST …/generate` |
| Plan a fill of several existing tables: order, counts, cycles | `POST …/generate-set/plan` |
| Fill several existing tables in one job | `POST …/generate-set` |
| Poll · cancel a job | `GET /api/datagen/jobs/{job}` · `POST …/cancel` |
| Running and recent jobs (`?stackId=` for one stack) | `GET /api/datagen/jobs` |
| Download the SQL, CSV or NDJSON file of a job started with `output` | `GET /api/datagen/jobs/{job}/file` |
| Write keys to a standalone Valkey node: `keyPattern`, `count`, `type` (`string`, `hash`, `list`, `set`, `zset`), values and an optional TTL | `POST …/valkey` |
| Preview its first commands, and how many keys the database holds | `POST …/valkey/preview` |
| Create and fill dbcanvas_sample (the starter scenario) | `POST …/sample-schema` |
| The scenarios, with row counts at scale 1 | `GET /api/datagen/scenarios` |
| One scenario, with its DDL for an engine | `GET /api/datagen/scenarios/{name}?engine=` |
| Import a scenario defined in YAML alone (the body; `?replace=1` replaces yours) · remove one you imported | `POST /api/datagen/scenarios` · `DELETE /api/datagen/scenarios/{name}` |
| What a scenario run would create, without creating it | `POST …/scenario/preview` |
| Create a scenario's database and fill it, or add rows to its data set (`"mode": "append"`) | `POST …/scenario` |
| Data sets a scenario made on a node | `GET …/datasets` |
| Drop one (`?confirm=` its name; others are refused) | `DELETE …/datasets/{db}` |
| Saved column templates (`?engine=&signature=` for a table's shape) | `GET /api/datagen/templates` |
| Save one, or import one sent as YAML | `POST /api/datagen/templates` |
| One template (`?format=yaml` to download) · delete it | `GET /api/datagen/templates/{tid}` · `DELETE …` |

A setting outside its range, or a generator option that cannot work, is answered with `400`
naming the column; nothing is replaced with a default. A job ends `done` only when every row
went in, `partial` when some failed, `error` when none did. Rows already written stay
written when a job is cancelled.

## Query Runner

Contention experiments on MySQL and PostgreSQL servers: cards of sessions run against each
other, with what each one did and waited for, second by second. See
[Query Runner](QUERY_RUNNER.md).

![The Query Runner during a run: one lane a card, hatched while it waits, and the server's own evidence below](screenshots/query-runner.png)

| To do this | API |
| --- | --- |
| Nodes it can run against | `GET /api/queryrun/targets` |
| Start a run: `{v: 2, scenario, cards, cleanupSQL, expect, evidence, faults}`; a `400` lists the problems with their `card` and `field` (`dbcanvas queryrun run`) | `POST /api/queryrun/runs` |
| Runs in memory, then the kept ones (`?state=running`: only the running ones) | `GET /api/queryrun/runs` |
| Poll a run (`?since=` second, for the series from there) | `GET /api/queryrun/runs/{id}` |
| Stop it, killing the statements | `POST /api/queryrun/runs/{id}/stop` |
| End a statement a card left running: `{card, session}` | `POST /api/queryrun/runs/{id}/kill` |
| A card's statements (times in ms from the start) | `GET /api/queryrun/runs/{id}/statements?card=&from=&to=&class=` |
| The report, in Markdown | `GET /api/queryrun/runs/{id}/report.md?from=&to=` |
| Test a run condition now: `{stackId, nodeId, gate}` | `POST /api/queryrun/gate-test` |
| Your previous runs | `GET /api/queryrun/history` |
| Presets and your scenarios · save one named from its title | `GET /api/queryrun/scenarios` · `POST /api/queryrun/scenarios` |
| One scenario (`?format=yaml` for the file) · save it · delete it (presets are refused) | `GET /api/queryrun/scenarios/{name}` · `POST /api/queryrun/scenarios/{name}` · `DELETE /api/queryrun/scenarios/{name}` |
| An editable copy of one | `POST /api/queryrun/scenarios/{name}/duplicate` |
| The evidence of a run's servers: lanes, logs, snapshots, settings | `GET /api/queryrun/runs/{id}/evidence?server=&source=&from=&to=` |
| Take a snapshot now | `POST /api/queryrun/runs/{id}/evidence/snapshot` |
| Hand the evidence to an [investigation](#investigations) | `POST /api/queryrun/runs/{id}/evidence/case` |
| Stacks, a live core or a fatal core from a server of the run: `{server, kind: stacks\|gcore\|abort, samples, intervalMs, install, confirm}` | `POST /api/queryrun/runs/{id}/take` |
| The run's takes and faults | `GET /api/queryrun/runs/{id}/takes` |
| What a node offers for stacks, cores and faults: `{stackId, nodeId}` | `POST /api/queryrun/nodes/needs` |
| Put a VM node's data directory on the slow disk · and back; both restart the server and need `confirm` | `POST /api/queryrun/nodes/prepare-slow-disk` · `POST /api/queryrun/nodes/undo-slow-disk` |

A body without `v` is read as the first version's `queries`.

A target is a node (`"nodeId"`), or a proxy in front of a MySQL or PostgreSQL cluster: such
a target's `nodeId` is `proxy:` followed by its [Database Explorer](#database-explorer)
connection id, and `/targets` lists it with `via` (what it fronts, "HAProxy → PXC") and
`readOnly` for a read port.

`/history` is this session's runs and every finished one kept in the database, newest
first, the 200 newest. Each query in a run carries `stackId`, `stackName`, `nodeId`,
`database` and `sql`; a run read back from the database has `"saved": true`.

## Database Explorer

Browse and query the databases in your stacks — MySQL, PostgreSQL, MongoDB, Valkey and
ClickHouse, including PMM Server's own PostgreSQL and Query Analytics store. See
[Database Explorer](DATABASE_EXPLORER.md).

A connection is an opaque id from the first call. No endpoint takes or returns a host,
user or password.

| To do this | API |
| --- | --- |
| Every database you can reach, by stack and engine | `GET /api/dbexplorer/connections` |
| One connection, with its server version | `GET /api/dbexplorer/connections/{cid}` |
| Its databases (or Valkey keyspaces) | `GET …/connections/{cid}/databases` |
| Its schemas | `GET …/connections/{cid}/schemas?database=` |
| One level of the object tree | `GET …/connections/{cid}/objects?database=&schema=&folder=&cursor=&filter=` |
| Describe one object: columns, indexes, keys, size, DDL | `GET …/connections/{cid}/object?database=&schema=&name=&kind=` |
| Its first page of rows, documents or values | `GET …/connections/{cid}/viewdata?database=&name=&kind=&limit=` |
| Run SQL, a MongoDB query or a Valkey command | `POST /api/dbexplorer/query` |
| Cancel your running query | `POST /api/dbexplorer/cancel` |
| Hold one server connection: list · open · read · keep open · start over · close | `GET`/`POST /api/dbexplorer/sessions` · `GET …/sessions/{ses}` · `POST …/sessions/{ses}/keep` · `POST …/sessions/{ses}/reset` · `DELETE …/sessions/{ses}` |
| A MongoDB session's transaction: begin, commit, roll back | `POST …/sessions/{ses}/tx` |
| Record a session's traffic: where · start · end and find its statement | `POST …/sessions/{ses}/capture/plan` · `POST …/sessions/{ses}/capture` · `POST …/sessions/{ses}/capture/end` |
| The stack node behind a connection · a statement in PMM Query Analytics | `GET …/connections/{cid}/node` · `POST /api/dbexplorer/pmm` |
| What a session's running statement waits for · what its open transaction holds | `GET …/sessions/{ses}/wait` · `GET …/sessions/{ses}/holding` |
| What the server knows about an error · end a statement or a session | `POST /api/dbexplorer/errorhelp` · `POST /api/dbexplorer/kill` |
| What the server is doing now · the plan of a running statement (`server` as the activity answer named it, needed behind a proxy) | `GET …/connections/{cid}/activity` · `POST …/connections/{cid}/activity/explain` `{"session", "statement", "database", "server"}` |
| The next rows of a result · how many there are · a full export: prepare, read, download, drop | `POST /api/dbexplorer/more` · `POST /api/dbexplorer/count` · `POST /api/dbexplorer/exports` · `GET …/exports/{xid}` · `GET …/exports/{xid}/file` · `DELETE …/exports/{xid}` |
| Several edits to rows, documents or keys together, or their statements (`left` numbers the changes that were not written, where some were) · one document whole (`sessionId` to read it in that session's open transaction) · rows that reference a row | `POST /api/dbexplorer/stage` · `POST /api/dbexplorer/document` · `POST /api/dbexplorer/references` |
| Repeat a statement and time it · run a read once for a watch | `POST /api/dbexplorer/repeat` · `POST /api/dbexplorer/sample` |
| Rows a write would touch · run it and see its rows before and after | `POST /api/dbexplorer/touch` · `POST /api/dbexplorer/try` |
| Measure a plan · what the optimizer knew · the rewritten statement, trace or plan cache · with and without a hint | `POST /api/dbexplorer/plan/measure` · `POST …/plan/knew` · `POST …/plan/behind` · `POST …/plan/hint` |
| Suggest an index · try one · keep it · drop it | `POST /api/dbexplorer/index/suggest` · `POST …/index/try` · `POST …/index/keep` · `POST …/index/drop` |
| Names to complete · values parameters had before · a MongoDB aggregation stage by stage | `GET …/connections/{cid}/suggest` · `GET /api/dbexplorer/params` · `POST …/connections/{cid}/pipeline` |
| A cluster's members and state · activity · settings · accounts · a proxy's users · tables · row counts · rows · keys · one key | `GET …/connections/{cid}/members` · `…/members/activity` · `…/settings` · `…/users` · `…/proxyusers` · `…/schema` · `…/counts` · `…/data` · `…/keys` · `…/key` |
| One statement, or one check, on every member | `POST /api/dbexplorer/members/run` · `POST /api/dbexplorer/members/check` |
| Tables and references · find a name · schema notes · compare two schemas · saved schemas | `GET …/connections/{cid}/catalog` · `GET …/find` · `GET …/schemanotes` · `POST /api/dbexplorer/compare` · `GET`/`POST /api/dbexplorer/snapshots` · `POST`/`DELETE …/snapshots/{snap}` |
| Accounts a tab can run as · all accounts · one account's grants · who can do what on an object | `GET …/connections/{cid}/accounts` · `GET …/access` · `…/access/grants` · `…/access/object` |
| Checks · run one · save or delete your own | `GET`/`POST /api/dbexplorer/checks` · `POST …/checks/run` · `DELETE …/checks/{check}` |
| Notebooks · one · add cells · run elsewhere · export | `GET`/`POST /api/dbexplorer/notebooks` · `GET`/`PUT`/`DELETE …/notebooks/{nb}` · `POST …/notebooks/{nb}/cells` · `POST …/notebooks/targets` · `POST …/notebooks/export` |
| The health-check notebooks · copy one · start a notebook's Query Runner cell · read it | `GET`/`POST /api/dbexplorer/notebooks/builtin` · `POST …/notebooks/runs` · `GET …/notebooks/runs/{run}` |
| Accounts a Query Runner card can use on a server | `GET /api/queryrun/accounts` |
| The query tabs kept for you | `GET`/`PUT /api/dbexplorer/tabs` |
| Insert, edit or delete one row, or preview the statement | `POST /api/dbexplorer/mutate` |
| Query history, filtered · grouped by statement · pin · delete one · clear | `GET /api/dbexplorer/history` · `GET …/history/groups` · `POST …/history/{hid}/pin` · `DELETE …/history/{hid}` · `DELETE …/history` |
| Saved queries | `GET`/`POST /api/dbexplorer/saved` · `DELETE …/saved/{sid}` |
| Give a Kubernetes database an address the load tools can reach · remove it | `POST /api/dbexplorer/expose` · `POST /api/dbexplorer/unexpose` |

`…/members/schema` takes `database`, and `name` (with `schema` on PostgreSQL) for one table. A row's `name`
is a table or a view, or a kind and a name such as `function public.f(integer)`, and `sub` is the part of it.
Rows that are the same everywhere are left out and counted in `same`. `note` names what is not compared,
and what a member could not read reads `could not be read`, which is not a difference. In `…/users` such a
cell reads `not read`.

```sh
CID=$(curl -s -H "$AUTH" $API/dbexplorer/connections |
      jq -r '.stacks[0].groups[0].connections[0].id')
curl -s -H "$AUTH" -H 'Content-Type: application/json' \
  -d "$(jq -n --arg c "$CID" \
  '{connectionId:$c, database:"shop", sql:"SELECT country, count(*) FROM orders GROUP BY 1", limit:500}')" \
  $API/dbexplorer/query
```

- Results are capped at 500 rows by default, 50,000 at most; queries time out after
  30 s by default, 300 s at most.
- `sessionId` in a query runs it on that session's connection, so transactions, settings and
  temporary tables hold. `measure: true` adds what the run cost, in `extra.cost`.
- MongoDB takes shell text in `command` (`db.orders.find({…})`), or the `mongo` object. Valkey takes
  one command per line in `command`.
- Valkey's `cursor` is a `SCAN` cursor you pass back to continue.
- Databases inside a K3D frame are included. `expose` adds a Service beside the
  operator's own and never changes what the operator owns.
- PMM's databases are read-only unless **Writes to internal databases** is on in
  **Settings**; the database itself also refuses writes.

### Session, wait and cost readings

What a held session is, what its statement waits for and what a run cost are plain JSON, for
scripts as much as for the page. A field without a value is left out unless it is marked with *.
Times that end in `Ms` are milliseconds and those that end in `S` are seconds.

**A session**: `session` in the answer of `POST /api/dbexplorer/sessions`, of `GET …/sessions/{ses}`
and of a query run on it.

```json
{"id": "3bd6a72908d0b774", "connectionId": "7~n~ps-1", "engine": "mysql",
 "serverId": "4575", "server": "ps-1:3306", "user": "root",
 "tx": {"state": "open", "since": "2026-12-23T03:58:13Z", "statements": 1, "ageMs": 2100},
 "isolation": "REPEATABLE READ", "autocommit": "on",
 "changes": [{"kind": "set", "name": "sort_buffer_size", "setup": "SET SESSION sort_buffer_size = 524288"}],
 "runs": 3, "running": false, "created": "2026-12-23T03:58:11Z", "idleMs": 2100, "closesInMs": 117900}
```

| Field | What it is |
| --- | --- |
| `id`* · `connectionId`* · `engine`* · `database` | The session, its connection, and on PostgreSQL the database it is in |
| `serverId` · `server` | Its id on the server (`CONNECTION_ID()`, `pg_backend_pid()`, `CLIENT ID`) and which server that is |
| `user` · `runAs` · `unlocked` | The account, the one that was asked for instead of the usual, and whether writes were armed |
| `standing` · `standingNote` | `replica`, `secondary` or `read only`, with what that means; left out on a server that takes writes |
| `tx`* | `state` is `none`, `open`, `failed` or `multi` (Valkey); with `since`, `ageMs`, `statements`, and `limitS`, after which MongoDB ends it |
| `txEnd` | How the last transaction ended: `commit` or `rollback` |
| `isolation` · `autocommit` | As the server has them; `autocommit` is `on` or `off` |
| `changes`* | What the session was left with. `kind` is `set`, `temp`, `use`, `prepare`, `var`, `listen`, `cursor`, `lock` or `doc`; `name` says which; `setup` is the statement that makes it again, empty when there is none; `count` is for locks and documents |
| `runs`* · `running`* · `runningMs` · `statement` | How often it ran something, and what it runs now |
| `created`* · `idleMs`* · `closesInMs`* · `warn` | When it was opened, how long it has been idle, when it is closed for that, and whether that is soon |
| `pooled` · `note` | It goes through a pooler, so it is not one session of the server; anything else to know |
| `closed` | Why it has ended |

**A wait**: `GET …/sessions/{ses}/wait` while the statement runs. The server is looked at once a
second, so `view` is missing in the first moments.

```json
{"running": true, "elapsedMs": 3501, "server": "ps-1:3306", "serverId": "4576",
 "view": {"kind": "row", "sentence": "Waiting for a row another session has locked.",
  "state": "updating", "serverId": "4576", "elapsedMs": 2706, "waitMs": 2706, "lockMs": 2706,
  "thing": {"text": "a row in shop.orders", "index": "PRIMARY", "data": "1", "mode": "X,REC_NOT_GAP", "held": "X,REC_NOT_GAP"},
  "holder": {"id": "4575", "user": "app", "host": "10.0.0.7:42496", "idle": true, "idleS": 2, "trxAgeS": 2, "rowsModified": 1,
   "statement": "UPDATE shop.orders SET status = 'paid' WHERE id = 1", "owner": {"tool": "explorer", "session": "3bd6a72908d0b774"}, "killable": true},
  "timeout": {"name": "innodb_lock_wait_timeout", "seconds": 50, "leftMs": 47294},
  "queries": ["SELECT * FROM sys.innodb_lock_waits"]}}
```

| Field of `view` | What it is |
| --- | --- |
| `kind`* | `run` (it waits for nobody), `row`, `table`, `metadata`, `lock`, `cluster` (Galera or replicas), `key` (a blocking Valkey command), `busy` (the server answers nobody) or `unknown` |
| `sentence`* | The same in words |
| `state` · `serverId` | The server's own word for what the session does, and its id there |
| `elapsedMs`* · `waitMs` · `lockMs` | Since the statement began; this wait; all of its lock waits so far |
| `thing` | What it waits for: `text`*, and for a lock its `index`, `data` (the row's key), `mode` asked for and `held` |
| `holder` · `others` | The session that has it, and how many more do. A holder has `id`*, `idle`*, `killable`*, `user`, `host`, `db`, `state`, `idleS`, `trxAgeS`, `rowsModified`, `statement` (its last one when it is idle), `history`, `waitsFor` (it waits itself) and `owner` (`tool` is `explorer` or `queryrun`) |
| `maybe` | Sessions that could have it, where the server does not say which |
| `rowsExamined` · `phase` · `done` · `total` | How far the statement is, where the server counts it |
| `timeout` | The limit that ends the wait: `name`*, `seconds`*, `leftMs`*, and `explorer` when it is the Explorer's own |
| `behind` | On a cluster, the member that is behind: `label`*, `queue`*, `paused` |
| `facts` · `notes` · `queries` | More figures as `label` and `value`, what is not known and why, and the statements to ask the same by hand |

`error` beside `view` says why the server could not be looked at. Once the statement has ended, its result has
`extra.wait` when it waited: `totalMs`*, `lockMs`*, `sentence`*, `last`* (the last such `view`) and `server`.

**A cost**: `extra.cost` in the result of a query sent with `"measure": true`, and of a measured plan.

```json
{"headline": "Read 2 rows to return 2.",
 "groups": [{"title": "Statement", "items": [{"label": "rows examined", "value": 2, "name": "ROWS_EXAMINED"},
   {"label": "waiting for table locks", "value": 2, "unit": "us", "name": "LOCK_TIME"}]},
  {"title": "Rows read", "items": [{"label": "by scanning", "value": 3, "name": "Handler_read_rnd_next"}]}],
 "notes": ["The server recorded that no index was used for at least one table."]}
```

| Field | What it is |
| --- | --- |
| `headline`* | What was read against what was returned, in one line |
| `groups`* | Each has a `title`* and `items`*. An item has `label`*, `value`*, `unit` (`pages`, `bytes`, `us`, or none for a count), `name` (the server's own counter) and `hot` when it is worth a look |
| `notes` · `queries` | What limits the figures, such as counters of the whole server, and what was asked for them |

## Benchmark

OLTP, OLAP, read-write and read-only workloads. See [Benchmark](BENCHMARK.md).

![Benchmark results](screenshots/benchmark.png)

| To do this | API |
| --- | --- |
| Nodes, and the workloads each supports | `GET /api/benchmark/targets` |
| Start a run | `POST /api/benchmark/runs` |
| Live throughput and latency | `GET /api/benchmark/runs/{id}` |
| Stop early, keeping the results | `POST /api/benchmark/runs/{id}/stop` |
| Previous runs | `GET /api/benchmark/history` |

A run takes a workload (`oltp`, `olap`, `rw`, `ro`), a duration and warm-up in
seconds, threads, a database (default `dbcanvas_bench`, created unless told not to)
and a scale.

A target can be a proxy, as for the [Query Runner](#query-runner) (`proxy:<connection id>`),
except a read-only port or a `crud` run, which are refused with `400`.

A run's `series` is its throughput, one point per second of the measured window
(`{"t", "tps", "qps"}`, averaged down to 300 points for a long run). `/history` is this
session's runs and every finished one kept in the database, newest first, the 200 newest,
each with `stackId`, `stackName` and `nodeId`; a run read back from the database has
`"saved": true`. A run stopped before its measured window began is not kept.

## Stock Market Sim

![The Stock Market Sim dashboard, driving a PSMDB replica set](screenshots/stocksim-operators.png)

The sim is configured by deploying it and linking it on the canvas. One endpoint
tests a hand-entered connection:

| To do this | API |
| --- | --- |
| Test a database connection from inside the stack network | `POST …/nodes/{nid}/stocksim/test` |

## Sample Client Code

Generate a client program for a deployment, install what it needs on a Linux Client,
and run it. See [Sample Client Code](SAMPLE_CODE.md).

| To do this | API |
| --- | --- |
| Every sample, with dependencies and licences | `GET /api/samplecode/catalog` |
| Linux Clients that can run one | `GET /api/samplecode/nodes` |
| The endpoints in that node's stack | `GET …/nodes/{nid}/samplecode/targets` |
| Render a sample (changes nothing) | `POST …/nodes/{nid}/samplecode/generate` |
| Save · prepare · run · reset | `POST …/nodes/{nid}/samplecode/runs` |
| Follow · stop the job | `GET …/samplecode/runs/{jid}` · `POST …/runs/{jid}/stop` |

```json
{ "sample": "mysql/java/hikari/crud", "target": "ps1", "tls": "verify", "action": "run" }
```

`sample` is database/language/client/scenario. `target` is an id from
`…/samplecode/targets`. `tls` is `off`, `require` or `verify` (omit it to use the
deployment's setting). `action` (`save`, `prepare`, `run`, `reset`) is for `runs`
only. The job log shows every command and its output; a non-zero exit from the
program is reported as `ran: true` with the exit code.

## Performance Sim

Deployed and linked like the other simulators; these drive a running one, the same as its dashboard.

| To do this | API |
| --- | --- |
| Test a manual connection from inside the stack network, before deploying with it | `POST …/nodes/{nid}/perfsim/test` |
| The sim's state: members, the last points, stressors, workload, objectives, impacts, scenario | `GET …/nodes/{nid}/perfsim/state` |
| Set the workload: `{"model":"open","rate":500,"pool":16,"timeoutMs":5000,"profile":"oltp","keys":{"dist":"zipfian"},"retry":{"policy":"backoff","max":3},"shape":{"kind":"ramp","to":2000,"secs":300},"seed":42}` (closed: `threads`) | `POST …/nodes/{nid}/perfsim/workload` |
| Set the objectives: `{"p99Ms":50,"errPct":0.1,"lagS":5}` | `POST …/nodes/{nid}/perfsim/objectives` |
| Set the baseline from the last 20 seconds; says whether it was steady | `POST …/nodes/{nid}/perfsim/baseline` |
| Start a stressor: `{"params":{...},"members":[...]}` | `POST …/nodes/{nid}/perfsim/dials/{dial}/start` |
| Stop one stressor, or all of them | `POST …/nodes/{nid}/perfsim/dials/{dial}/stop`, `POST …/nodes/{nid}/perfsim/stop-all` |
| The scenario library, and one scenario's YAML | `GET /api/perfsim/scenarios`, `GET /api/perfsim/scenarios/{name}` |
| Run a scenario: a JSON or YAML body, or `?library=NAME`; `?set=member=pg-01` (repeatable) fills its variables | `POST …/nodes/{nid}/perfsim/scenarios/run` |
| Check a scenario without running it | `POST …/nodes/{nid}/perfsim/scenarios/check` |
| The running or last scenario, with its steps and expectations; stop it | `GET …/nodes/{nid}/perfsim/scenarios/current`, `POST …/nodes/{nid}/perfsim/scenarios/stop` |
| Recorded runs (the sim's and the ones DBCanvas kept), one run in full | `GET …/nodes/{nid}/perfsim/runs`, `GET …/nodes/{nid}/perfsim/runs/{rid}` |
| One run as a self-contained HTML report; `?vs=RUN` compares it with another (the reference); `?download=1` as a file | `GET …/nodes/{nid}/perfsim/runs/{rid}/report` |
| Run `b` measured against run `a`, as JSON | `GET …/nodes/{nid}/perfsim/compare?a=RUN&b=RUN` |
| Latency heatmap: per-second histograms over the timeline | `GET …/nodes/{nid}/perfsim/heatmap` |

## Pager Panic

| To do this | API |
| --- | --- |
| Play every task of the node's bank on its cluster, or the ones in `{"tasks": [...]}`: setup, checks, the task's solve script, checks again, cleanup | `POST …/nodes/{nid}/pagerpanic/selftest` |
| The latest self-test's progress and results, per task | `GET …/nodes/{nid}/pagerpanic/selftest` |

## Cluster Cadet

| To do this | API |
| --- | --- |
| Play every lab of the content packs on the node's cluster, or the ones in `{"labs": [...]}`: preflight, setup, checks (not all passing yet), the lab's solve script, checks again (all passing), reset, preflight | `POST …/nodes/{nid}/clustercadet/selftest` |
| The latest self-test's progress and results, per lab | `GET …/nodes/{nid}/clustercadet/selftest` |

---

# Finding out what happened

## Activity

**UI:** the **Activity** tab of a running database or proxy node's side panel
(right-click the node → **Activity…**, or *see Activity* on a transaction or
lock-wait alert). It refreshes every 2 seconds by default while the tab is open.

| Tab | Shows |
| --- | --- |
| Overview | what to look at first: the oldest blocker, the longest transaction, DDL stuck in a queue |
| Blocking | who blocks whom: row locks, metadata locks, PostgreSQL blockers, a pool with no free connection |
| Transactions | open transactions by age, rows locked and modified; what an idle one last ran |
| Sessions | every session; optionally CPU, I/O and memory per session |
| DDL | DDL in flight with phase, progress and estimate, and what is queued behind it |
| Deadlocks | each recorded deadlock: the transactions, what each held and waited for, the one rolled back |
| Statements | normalised statements by time per second |
| Pools | ProxySQL's per-backend pool; PgBouncer's per database and user |

Supported: MySQL, MariaDB, PostgreSQL, MongoDB, ProxySQL and PgBouncer (tabs vary by
engine). **Kill** ends a statement or connection; **EXPLAIN** shows a running
statement's plan without re-running it. **Deep** (MySQL family) turns on extra
performance_schema instrumentation for 1–60 minutes and turns back off only what it
turned on.

| To do this | API |
| --- | --- |
| Read the activity | `GET …/nodes/{nid}/activity[?with=digests,resources,deadlock]` |
| Kill a statement or connection | `POST …/nodes/{nid}/activity/kill` `{"session", "mode"}` |
| EXPLAIN a running statement | `POST …/nodes/{nid}/activity/explain` `{"session"}` |
| Deep instrumentation | `POST …/nodes/{nid}/activity/deep` `{"minutes"}` |
| Recorded deadlocks | `GET …/nodes/{nid}/deadlocks` |

```sh
N=$API/stacks/12/nodes/$NODE_ID      # a node id: see GET /api/stacks/12
curl -s -H "$AUTH" "$N/activity?with=digests,resources,deadlock"
curl -s -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"session": "4711", "mode": "connection"}' "$N/activity/kill"
```

## Packets

`tcpdump` on one node or on up to eight nodes of a path at once, decoded packet by packet
(MySQL, PostgreSQL, MongoDB, Valkey, LDAP, Kerberos, DNS, TLS handshakes) and read as
exchanges and chains. See [Packets](PACKETS.md).

![Packets](screenshots/packet-inspector.png)

| To do this | API |
| --- | --- |
| Nodes that can be captured, and on which port | `GET /api/pktinspect/targets` |
| Every running node that can be a tap | `GET /api/pktinspect/taps` |
| Proposed taps from one node to another | `GET /api/pktinspect/paths?stackId=&from=&to=[&include=]` |
| Start a capture (one node, or `taps`, an `action`, a `recipe`, a flight recorder's `ring` and `triggers`) | `POST /api/pktinspect/captures` |
| List your captures | `GET /api/pktinspect/captures` |
| A capture's state and counters | `GET /api/pktinspect/captures/{id}` |
| Stop and decode | `POST …/captures/{id}/stop` |
| A page of decoded packets | `GET …/captures/{id}/packets` |
| One packet in full | `GET …/captures/{id}/packets/{no}` |
| The timeline | `GET …/captures/{id}/timeline` |
| Download the `.pcap` (a path capture: one `.pcapng`, or `?tap=t2`) | `GET …/captures/{id}/download` |
| Exchanges, filtered with the filter language | `GET …/captures/{id}/exchanges?filter=` |
| Chains; one chain with where its time went (`?delay=node:ms`) | `GET …/captures/{id}/chains`, `GET …/chains/{cid}` |
| Findings | `GET …/captures/{id}/findings` |
| Host pairs over time; the Ladder's rows | `GET …/captures/{id}/overview`, `GET …/captures/{id}/ladder` |
| Expectations, expected against seen | `GET …/captures/{id}/expect`, `POST …/captures/{id}/expect` |
| Repeat with a delay on one node | `POST …/captures/{id}/tryit` `{node, delayMs, confirm}` |
| Delete a capture | `DELETE /api/pktinspect/captures/{id}` |
| Recipes; one recipe (`?format=yaml`) | `GET /api/pktinspect/recipes`, `GET /api/pktinspect/recipes/{name}` |
| Check, or create (`create: true`), the user and account a recipe's login needs | `POST /api/pktinspect/prepare` `{recipe, stackId, from, to, user}` |
| Remove what Packets created for a recipe | `POST /api/pktinspect/prepare/cleanup` |
| Server-log records from the same window | `GET …/captures/{id}/serverlog` |
| Upload a `.pcap` (several: one `file` part each, with `host_<n>` their addresses) | `POST /api/pktinspect/upload` *(multipart, field `file`)* |

![One chain of a capture in detail](screenshots/packet-inspector-detail.png)

```sh
curl -s -H "$AUTH" -F file=@capture.pcap $API/pktinspect/upload
curl -s -H "$AUTH" -OJ $API/pktinspect/captures/$CAPTURE_ID/download
```

## Log Summary

Several nodes' logs on one timeline, classified by severity. See
[Log Summary](LOG_SUMMARY.md).

![The Log Summary](screenshots/log-summary.png)

| To do this | API |
| --- | --- |
| What can be collected | `GET /api/logsummary/targets` |
| Collect several nodes' logs as one bundle | `POST /api/logsummary/collect` |
| List your bundles | `GET /api/logsummary/bundles` |
| A bundle's sources, verdict and counts | `GET /api/logsummary/bundles/{id}` |
| A page of events | `GET …/bundles/{id}/events` |
| The per-source timeline | `GET …/bundles/{id}/timeline` |
| What every node was doing at one instant | `GET …/bundles/{id}/at?t=` |
| Download one source's raw log | `GET …/bundles/{id}/sources/{src}/raw` |
| A range of one source's lines, each record explained | `GET …/bundles/{id}/sources/{src}/lines` |
| The page as Markdown | `GET …/bundles/{id}/report` |
| What DBCanvas did and saw on the stack in the bundle's window | `GET …/bundles/{id}/dbcanvas` |
| Correct a source's clock offset | `POST …/bundles/{id}/offset` |
| Add pasted host output (journal, kernel log) about one node | `POST …/bundles/{id}/evidence` |
| Pin a note to an incident or a line, or remove one | `POST …/bundles/{id}/annotations` |
| The steps, lab, Performance Sim scenario and runbook that would make an incident's lines appear again | `GET …/bundles/{id}/reproduce?incident=` |
| Build that lab, carry the steps out and compare its logs with the original: `{"incident"}` | `POST …/bundles/{id}/reproduce/run` |
| Those runs · one, as far as it has got | `GET /api/logsummary/runs?bundle=` · `GET /api/logsummary/runs/{run}` |
| Compare two bundles, incident by incident (`a` alone: with itself) | `GET /api/logsummary/compare?a=&b=` |
| The lab cases the readings are checked against · add a bundle as one | `GET /api/logsummary/lab` · `POST …/bundles/{id}/promote` |
| Delete a bundle | `DELETE /api/logsummary/bundles/{id}` |
| Upload logs | `POST /api/logsummary/upload` *(multipart, field `files`)* |

## FTDC Summary

MongoDB Diagnosis: `diagnostic.data`, logs and statements of one process or a whole
cluster, read together. See [MongoDB Diagnosis](FTDC_SUMMARY.md). The section keeps its
name because the page lives at `#diagnose/ftdc`.

| To do this | API |
| --- | --- |
| MongoDB nodes that can be read | `GET /api/ftdc/targets` |
| Read nodes of a stack into a workspace (data and logs) | `POST /api/mongodiag/open` `{stackId, nodeIds, logs}` |
| Upload diagnostic data, logs, profiler exports or archives | `POST /api/mongodiag/upload` *(multipart: `files`, and their relative `paths` as a JSON array)* |
| Kept workspaces; one workspace; forget one | `GET /api/mongodiag`, `GET /api/mongodiag/{id}`, `DELETE /api/mongodiag/{id}` |
| The account, findings and events of a window | `GET /api/mongodiag/{id}/reading?from=&to=` |
| Evaluate expressions on processes over a window | `POST /api/mongodiag/{id}/series` `{nodes, from, to, n, exprs: [{label, expr}]}` |
| The chosen charts of one process over a window | `GET /api/mongodiag/{id}/charts?node=&from=&to=` |
| Search a process's metrics | `GET /api/mongodiag/{id}/catalogue?node=&q=&prefix=&moving=1` |
| Rank what moved in a window | `POST /api/mongodiag/{id}/explain` `{node, from, to}` |
| Parameters and header facts a process recorded | `GET /api/mongodiag/{id}/params?node=` |
| Statements of a window by shape, with coverage | `GET /api/mongodiag/{id}/statements?from=&to=` |
| How each member of each set saw the others (round trips, unreachable time) | `GET /api/mongodiag/{id}/links?from=&to=` |
| Add or change a mark (a stretch, a text, the view it was made in); remove one | `POST /api/mongodiag/{id}/marks` `{id?, from, to, text, tab, focus, finding}`, `DELETE /api/mongodiag/{id}/marks/{mid}` |
| Profiling settings of the running nodes | `GET /api/mongodiag/{id}/profiling` |
| Copy `system.profile` into the workspace | `POST /api/mongodiag/{id}/profile/read` `{nodes}` |
| Record statements for a while, then restore | `POST /api/mongodiag/{id}/capture` `{nodes, mode, slowms, sampleRate, seconds}`, `POST …/capture/stop` |
| One capture as the older chart model | `POST …/nodes/{nid}/ftdc`, `POST /api/ftdc/upload` *(multipart, field `files`)*, `POST /api/ftdc/compare` |

Times inside `title`, `detail` and `account` are written as `{{t:<epoch seconds>}}` (a time
of day) and `{{d:<epoch seconds>}}` (a date and time), for the reader to put in a zone.

## Stalk Summary

Charts, verdicts and configuration advice from a `pt-stalk` capture. See
[Stalk Summary](STALK_SUMMARY.md).

![The Stalk Summary](screenshots/stalk-summary.png)

| To do this | API |
| --- | --- |
| Capture and analyse in one request | `POST …/nodes/{nid}/stalksummary` |
| Analyse a kept archive | `POST /api/stalksummary/archive/{aid}` |
| Compare two captures | `POST /api/stalksummary/compare` |
| The status-variable catalogue (class and note per variable) | `GET /api/stalksummary/catalogue` |
| Upload an archive | `POST /api/stalksummary/upload` *(multipart, field `file`)* |

## Operator Summary

What a `pt-k8s-debug-collector` cluster-dump says of the cluster it was taken of: its problems with their
evidence, and everything the page's tabs show. See [Operator Summary](OPERATOR_SUMMARY.md); the shape of the
answers is described under [The JSON](OPERATOR_SUMMARY.md#the-json).

`src` is a kept capture, `dump:<id>`. `cluster` is the `id` of one of its database clusters, as `read` lists them, or
`all`; without it, the only one, or all. Times are milliseconds since 1970, UTC. Secrets appear by name only.

**The reading**

| To do this | API |
| --- | --- |
| The account, the checks, the problems, what is missing (`dbcanvas opsummary read --json`) | `GET /api/opsummary/read?src=[&cluster=]` |
| One problem | `GET /api/opsummary/problem?src=&id=` |
| The logs as a bundle of Log Summary: its `id` there | `GET /api/opsummary/logs?src=` |
| How far the reading of a large capture is, while another request waits for it: `reading`, `percent` | `GET /api/opsummary/opening?src=` |
| Mark a problem as expected, or take that back | `POST /api/opsummary/mark` `{"src", "sig", "on", "reason"}` |
| What to ask whoever runs the cluster for: `asks` and one message as `text` (`dbcanvas opsummary ask`) | `GET /api/opsummary/ask?src=[&cluster=\|&problem=]` |
| Known upstream issues it matches | `GET /api/opsummary/known?src=[&cluster=]` |

**The tabs**

| To do this | API |
| --- | --- |
| The timeline: lanes, moments, what the order shows. `at` adds the records within 30 s of it, `only=around` gives those alone | `GET /api/opsummary/timeline?src=[&cluster=&window=1h\|24h\|7d\|all\|&from=&to=][&at=&only=around]` |
| Every object · one, with its events, owners and logs | `GET /api/opsummary/objects?src=[&cluster=]` · `GET /api/opsummary/object?src=&kind=&ns=&name=` |
| The files · lines of one, masked, or those that hold a text | `GET /api/opsummary/files?src=` · `GET /api/opsummary/file?src=&path=[&from=&n=\|&q=][&whole=1]` |
| Search names, YAML, events and logs | `GET /api/opsummary/search?src=&q=[&cluster=&group=]` |
| The databases' own view | `GET /api/opsummary/database?src=[&cluster=]` |
| Backups, schedules, the newest point to restore to | `GET /api/opsummary/backups?src=[&cluster=]` |
| Settings that were judged · the settings themselves against the release's defaults | `GET /api/opsummary/lint?src=[&cluster=]` · `GET /api/opsummary/config?src=[&cluster=]` |
| Certificates, Secrets by name, RBAC · where everything runs | `GET /api/opsummary/security?src=[&cluster=]` · `GET /api/opsummary/nodes?src=[&cluster=]` |
| The operators and their messages · the code that writes one | `GET /api/opsummary/operator?src=[&cluster=]` · `GET /api/opsummary/operator/code?src=&group=` |

**Comparing, asking again, copying**

| To do this | API |
| --- | --- |
| Compare two captures. The earlier one is "before"; `asked=1` keeps the order given (`dbcanvas opsummary compare`) | `GET /api/opsummary/compare?a=&b=[&cluster=&asked=1]` |
| The captures of the same cluster, with the problems found in each | `GET /api/opsummary/series?src=[&cluster=]` |
| Where a capture can be asked again, and the last answers | `GET /api/opsummary/still?src=[&cluster=]` |
| Ask whether each problem is still true on a running cluster (`dbcanvas opsummary still`) | `POST /api/opsummary/still` `{"src", "cluster", "live"}` |
| The same as a script · read what it printed | `GET /api/opsummary/still/script?src=[&cluster=&format=sh]` · `POST /api/opsummary/still/paste` `{"src", "cluster", "text"}` |
| A stack file that builds a copy, with every change (`dbcanvas opsummary copy`). With `options=1`: `name`, `nodes`, `cpus`, `memoryGb`, `storageGb`, `backup`, `monitor`, `perfsim`, `delve`, `vault` | `GET /api/opsummary/copy?src=[&cluster=&problem=&options=1&…]` |
| Make the stack of a copy, and deploy it | `POST /api/opsummary/copy` `{"file", "deploy"}` |
| What can be made to happen on a copy · do or undo it | `GET /api/opsummary/make?src=&problem=` or `?stack=&frame=` · `POST /api/opsummary/make` `{"stack", "frame", "id", "action": "do" \| "undo", "confirm"}` |

**Taking it away**

| To do this | API |
| --- | --- |
| The case note, Markdown, as `text` | `GET /api/opsummary/note?src=[&cluster=\|&problem=]` |
| The report as a file (`dbcanvas opsummary report`); with `with`, the comparison of the two; `inline=1` shows it instead of saving it | `GET /api/opsummary/report?src=[&cluster=&format=md\|pdf\|json&with=dump:<id>&inline=1]` |
| Send the capture, a problem or a moment of the timeline to an investigation, a new one without `caseId`. Answers `caseId`, `title`, `added`, `skipped`, `links` | `POST /api/opsummary/case` `{"src", "cluster", "problem" \| "at", "caseId" \| "title", "note"}` |

**Capturing**

| To do this | API |
| --- | --- |
| The clusters, the options, and the command they make | `GET /api/opsummary/capture/options[?src=&ns=&resource=&nosummaries=1&lines=&noextra=1&namespaces=1]` |
| Take a capture (`dbcanvas opsummary capture`). `src` is `live:<stack>/<frame>`, `kc:<id>` or `kubeconfig`; answers `job` | `POST /api/opsummary/capture` `{"src", "options": {"namespaces", "resource", "noSummaries", "logLines", "noExtra"}}`, and `"kubeconfig"`, `"context"`, `"name"` |
| How it goes: `status`, `message`, `dump` when it is kept, `warnings` | `GET /api/opsummary/capture?job=` |
| What a kubeconfig holds, before it is used (`admin` scope). Nothing of it is stored | `POST /api/opsummary/capture/kubeconfig` `{"kubeconfig", "context", "try"}` |
| The conditions that take a capture · add one (`kind`: `unready`, `restarts`, `backup`) · remove it | `GET /api/opsummary/when` · `POST /api/opsummary/when` `{"src", "kind", "ns", "name", "more", "cool"}` · `DELETE /api/opsummary/when/{wid}` |
| The series · start one, a capture every so many minutes · stop it | `GET /api/opsummary/runs` · `POST /api/opsummary/runs` `{"src", "every", "hours"}` · `POST /api/opsummary/runs/{rid}/stop` |

**The captures that are kept**

| To do this | API |
| --- | --- |
| Every one (`dbcanvas opsummary list`) | `GET /api/opsummary/dumps` |
| Upload one and keep it | `POST /api/opsummary/dumps` *(multipart `file`, optionally `name`, `caseRef`, `remark`)* |
| Name it, say what case it is of, keep it for good | `PUT /api/opsummary/dumps/{did}` `{"name", "caseRef", "remark", "keep"}` |
| Put it in the trash | `DELETE /api/opsummary/dumps/{did}` |
| The trash · bring one back · delete it now | `GET /api/opsummary/trash` · `POST /api/opsummary/trash/{did}/restore` · `DELETE /api/opsummary/trash/{did}` |
| How long captures are kept · set it; `?try=1` only says what would go | `GET /api/opsummary/retention` · `PUT /api/opsummary/retention` `{"mode": "all"}`, `{"mode": "days", "days"}` or `{"mode": "size", "bytes"}` |

**The first page's summary**, for scripts that read it: a flat list of findings and one section per kind.

| To do this | API |
| --- | --- |
| The running clusters of your stacks | `GET /api/opsummary/clusters` |
| Capture and analyse in one request | `POST …/frames/{fid}/k3d/opsummary` |
| Analyse a kept cluster-dump | `POST /api/opsummary/dumps/{did}` |
| Upload a cluster-dump, analyse it and keep it | `POST /api/opsummary/upload` *(multipart)* |

## Diagnostic captures

`pt-stalk` (MySQL family) and `pg_gather` (PostgreSQL) run on the node;
`pt-k8s-debug-collector` collects a Kubernetes cluster.

| To do this | API |
| --- | --- |
| Start pt-stalk | `POST …/nodes/{nid}/ptstalk` |
| Its status and what it has collected | `GET …/nodes/{nid}/ptstalk` |
| Download the current capture | `GET …/nodes/{nid}/ptstalk/download` |
| Kept archives from this node · from everywhere | `GET …/nodes/{nid}/ptstalk/archives` · `GET /api/ptstalk/archives` |
| Download · annotate · delete a kept archive | `GET /api/ptstalk/archives/{aid}/download` · `POST …/{aid}/note` · `DELETE /api/ptstalk/archives/{aid}` |
| Start pg_gather · status · report | `POST …/nodes/{nid}/pggather` · `GET …/pggather` · `GET …/pggather/download` |
| Start a Kubernetes cluster-dump · status | `POST`/`GET …/frames/{fid}/k3d/collect` |
| Kept cluster-dumps for this cluster | `GET …/frames/{fid}/k3d/collect/dumps` |
| Download · name · delete a kept or uploaded cluster-dump | `GET /api/k8sdumps/{did}/download` · `POST /api/k8sdumps/{did}/note` `{"note"}` · `DELETE /api/k8sdumps/{did}` |

Kept archives outlive the node they came from, so you can compare before and after a
node is recreated.

## Operator Debugger

Watch, trace and step through a Kubernetes operator. See [Operator Debugger](OPERATOR_DEBUGGER.md).

`src` names the operator: `live:<stack id>/<frame id>`, or `kc:<id>` for a cluster added by its kubeconfig,
which can only be watched. A `POST` takes it in its body. Times are milliseconds since 1970, and names ending
in `Us` are microseconds. A `read` token can call every `GET` but the WebSocket, `source/fromlog` and
`do/preview`; the rest needs `write`. While somebody holds the operator stopped, `snapshot` and `recipes/run`
of another user answer `409`. A session nobody watches or asks about lets go of the debugger after two minutes.

| Watch | API |
| --- | --- |
| The operators, and what each allows (`dbcanvas operator ls`) | `GET /api/opdebug/targets` |
| The last passes, with tiles, error groups and loops (`dbcanvas operator passes`) | `GET /api/opdebug/passes?src=[&n=&class=changes\|errors\|quiet&controller=&object=&all=1&before=]` |
| The objects the operator has just read or written, while the debugger is attached | `GET /api/opdebug/touched?src=` |
| One pass in full · two passes compared | `GET /api/opdebug/pass?src=&id=` · `GET /api/opdebug/pass/compare?src=&a=&b=` |

| Source | API |
| --- | --- |
| Files · one file. `mod:` and `std:` paths are the libraries' and Go's own | `GET /api/opdebug/source/files?src=[&where=deps]` · `GET /api/opdebug/source/file?src=&path=` |
| Search · functions by name · what a file holds | `GET /api/opdebug/source/search?src=&q=[&re=1&where=own\|deps]` · `GET …/source/funcs?src=&q=` · `GET …/source/outline?src=&path=` |
| Where a name is defined · who calls a function, and what it calls | `GET /api/opdebug/source/def?src=&path=&line=&col=` · `GET …/source/callers?src=&func=` |
| The reconcile map · what Step into skips by default | `GET /api/opdebug/source/map?src=` · `GET …/source/skip?src=` |
| The code that wrote a log line | `POST /api/opdebug/source/fromlog` `{"src", "line"}` |
| Other releases · a function in one of them | `GET /api/opdebug/source/versions?src=` · `GET …/source/other?src=&version=&func=` |

| Act | API |
| --- | --- |
| What makes it reconcile · what one would run · run it (`dbcanvas operator do`) | `GET /api/opdebug/do?src=` · `POST …/do/preview` · `POST …/do/run`, both `{"src", "action", "args"}` |
| Recipes · run one (`dbcanvas operator run`) · what came of a run | `GET /api/opdebug/recipes?src=` · `POST …/recipes/run` `{"src", "id", "args"}` · `GET …/recipes?src=&id=&since=` |
| Markers as YAML · add some | `GET /api/opdebug/markers/export?src=` · `POST …/markers/import` `{"src", "yaml"}` |
| Snapshots · one · take one (`dbcanvas operator snapshot`) | `GET /api/opdebug/snapshots?src=` · `GET …/snapshot?src=&id=` · `POST …/snapshot` `{"src"}` |
| Make it debuggable · how far that is · undo it | `POST /api/opdebug/make` `{"src", "deployment"}`, the second only where several operators run · `GET …/make?src=` · `POST …/unmake` `{"src"}` |

| Keep and share | API |
| --- | --- |
| Keep a pass, stop or snapshot, or let it go | `POST /api/opdebug/pass/keep` `{"src", "id", "on"}` |
| What is kept · delete one | `GET`/`DELETE /api/opdebug/kept?src=[&id=]` |
| Reports, `text/markdown` (`dbcanvas operator report`) | `GET /api/opdebug/pass/report?src=&id=` · `GET …/stop/report?src=&n=` · `GET …/session/report?src=` |
| Send to an investigation | `POST /api/opdebug/pass/case` `{"src", "ids" \| "stop" \| "snapshot", "caseId" \| "title", "note"}` |

```sh
SRC=live:1/k3d-01
curl -s -H "$AUTH" "$API/opdebug/passes?src=$SRC&class=errors" | jq -r '.passes[] | "\(.object): \(.err)"'
curl -s -H "$AUTH" -H 'Content-Type: application/json' -d "{\"src\":\"$SRC\"}" $API/opdebug/snapshot | jq -r .verdict
curl -s -H "$AUTH" "$API/opdebug/session/report?src=$SRC" > session.md
```

**A pass** is `{id, how, controller, object, kind, start, durMs, why, did, class, tone, err, requeue, writes,
fold, reconcileID, pausedUs, stopped, kept}`, and in full also `steps[]`, `calls[]`, `log[]`, `story`, `chain[]`,
`returned` and `byHand[]`.

- `how` is `traced`, `log` or `metrics`: what it is known from. `durMs` is -1 while it runs or when it is not known.
- `why` is `{text, how, kind, candidates[]}`, with `how` one of `traced`, `read` and `inferred`.
- `fold` is how many quiet passes a row stands for; `all=1` gives each its own.
- A call is `{id, group, verb, kind, ns, name, host, text, step, startUs, durUs, err, noop, diff[], file, line}`.
  `group` is `api`, `db` or `exec`. A line of `diff` is `{op, text}` with `op` a space, `-`, `+` or `@`.
- `stopped` says that the operator was stopped during the pass, so its times mean nothing.

**`pass/keep`** and the reports take a pass's id, `stop:<n>` or `snapshot:<id>` as `id`. `on` is true when absent. A
report comes as an attachment with `download=1`.

**`kept`** answers `{src, label, kept[], bytes, recent, limits}`. An item is `{type, id, at, keptAt, by, title,
sizeBytes}` and the thing itself without its large parts. `recent` counts the traced passes on disk that nobody
kept, and `limits` says when those go. It answers for a cluster that is gone too, as long as something of it is kept.

**`pass/case`** takes up to 50 passes. It answers `{caseId, title, added[], skipped[], links[]}` and makes a new
investigation when there is no `caseId`.

**The WebSocket** is `GET /api/opdebug/ws?src=[&name=]`. Everybody who opens it shares one session; a script can say
what it is with `name`. A command is
`{"id", "cmd", …}`, and its answer `{"type": "reply", "id", "ok", "data" | "error"}`. The server also sends:

| `type` | |
| --- | --- |
| `state` | the whole state, on every change |
| `pass`, `passes` | a pass that began or ended, without its large parts; the tiles, error groups and loops when they change |
| `stop`, `snapshot` | the operator stopped; a snapshot was taken |
| `log`, `oplog` | a line of the session's log; lines of the operator's log |
| `notice` | `{tone, text}`, something to tell the user |

`state` has `status` (`watching`, `detached`, `attaching`, `running` or `stopped`), `level`, `stop`, `stops[]`,
`markers[]`, `groups`, `trace` (`on`, `pausedUs`, `hits`, `sharePct`, `budgetPct`, `tripped`), `idleSeconds`,
`resumeAt`, `stoppedMs`, `queues[]`, `halted[]`, `viewers[]`, `driver` and `canStep`.

Commands that act on the operator are taken from the viewer who drives. Others are told so, until they send `take`.

| `cmd` | With | |
| --- | --- | --- |
| `level` | `level` | `watch`, `trace` or `step`. The last two attach the debugger; `watch` leaves it. |
| `attach` · `detach` · `take` | | attach at Step · leave · take over driving |
| `continue` · `pause` · `next` · `stepIn` · `stepOut` | | move |
| `toCursor` | `file`, `line` | run to a line |
| `toNextCall` | `group` | run to the next `api` write or `db` statement |
| `finishPass` | `stay` | run to the end of the pass, and stay there or run on |
| `more` · `idle` | `seconds` | put off the end of this stop · how long any stop may stand idle, 0 for ever |
| `markers` | `set` | add or change markers |
| `unmark` · `clearMarkers` | `ids` | remove some, or all |
| `groups` | `groups` | `{"step", "api", "reads", "db", "exec"}`, true or false |
| `budget` | `pct` | the share of the time markers may take, 0.1 to 50 |
| `skip` | `patterns` | what `stepIn` runs through |
| `allowCalls` · `stopOnPanic` · `stopOnError` | `on` | switches |
| `autoSnapshot` | `seconds` | take one when a pass runs longer than this; 0 is off |
| `values` | `frame` | arguments and variables of a frame |
| `children` | `ref`, `from` | the fields of a value |
| `yaml` · `copy` | `ref` or `expr`, `frame`, `as` | an object as YAML · a value as `go`, `json` or `yaml` |
| `cluster` | `ref` or `expr`, `frame` | the operator's copy of an object against the API server's |
| `find` | `q`, `frame` | search the values of a frame |
| `eval` | `expr`, `frame` | an expression |
| `set` · `undo` | `ref`, `name`, `value` | write a value · put the last one back |
| `reveal` | `ref` or `expr`, `frame` | a masked value in clear; the session's log says who asked |
| `inline` · `hits` | `frame` | values beside the lines · how often each line ran |
| `stop` · `stopKeep` | `n`, `on` | one stop in full · keep it |
| `snapshot` · `reconcile` | | take a snapshot · force a pass |

A marker is `{kind, func | file, line | watch, return, cond, hit, object, exprs[], label, off}`. `kind` is `trace`,
`stop` or `once`, `func` a name as Delve takes it, such as `pxc.(*ReconcilePerconaXtraDBCluster).deploy`, and `hit` a
count such as `== 3`. What comes back also has `id`, `verified`, `message` when it could not be placed, and `hits`.

The addresses from before go on working for scripts:

| Older | API |
| --- | --- |
| Frames running their operator under Delve | `GET /api/k3d/debug/targets` |
| The operator's source tree · one file | `GET …/frames/{fid}/k3d/debug/sources` · `GET …/k3d/debug/source?path=` |
| The same session, attached at Step when it opens | `GET …/frames/{fid}/k3d/debug/ws` *(WebSocket)* |
| Force a reconcile | `POST …/frames/{fid}/k3d/debug/reconcile` |

## Core Dump Analyzer

The **Core dump** page: take, collect or upload a core of a MySQL-family server, PostgreSQL,
MongoDB or Valkey, and read what happened from it. See [Core dump](CORE_DUMP.md);
[its endpoints](CORE_DUMP.md#endpoints) are described there with their answers. `{core}` is
a core's `id` in `GET /api/gdb/cores`.

![The Core dump page, Overview: the verdict, when the core was taken, who waits on whom, and the readers](screenshots/core-dump-analyzer.png)

| To do this | API |
| --- | --- |
| Every core, and the nodes one can be taken of | `GET /api/gdb/cores` |
| Take a core: `{stackId, nodeId, kind: live\|abort, confirm, pid, dryRun}` | `POST /api/gdb/cores/take` |
| Wait for a node's next crash: `{stackId, nodeId}` · stop waiting | `POST /api/gdb/cores/arm` · `DELETE /api/gdb/cores/arm?stackId=&nodeId=` |
| The cores on a node · collect them | `GET …/nodes/{nid}/cores` · `POST …/nodes/{nid}/cores/collect` |
| Upload a core *(multipart, or raw pieces)* | `POST /api/gdb/cores/upload` |
| The uploads · one · correct its build `{product, version, os, osVersion}` · cancel or remove it | `GET /api/gdb/uploads` · `GET /api/gdb/uploads/{id}` · `PATCH /api/gdb/uploads/{id}` · `DELETE /api/gdb/uploads/{id}` |
| The collected cores · delete one | `GET /api/gdb/collected` · `DELETE /api/gdb/collected/{name}` |
| Prepare a core's analysis client and run the quick readers | `POST /api/gdb/cores/{core}/analyse` |
| What happened | `GET /api/gdb/cores/{core}/verdict` |
| Who waits for whom | `GET /api/gdb/cores/{core}/waits` |
| Compare two cores of one engine · cores of several Galera members | `GET /api/gdb/cores/{core}/compare?with=` · `GET /api/gdb/compare?cores=a,b,c` |
| Send a core's findings to an [investigation](#investigations) | `POST /api/gdb/cores/{core}/investigation` |
| The readers · one's script · all of an engine's as a `.tar.gz` | `GET /api/gdb/readers` · `GET /api/gdb/readers/{rid}/script` · `GET /api/gdb/kit?engine=` |
| Each reader's state for a core · run the quick ones or all (`?set=cheap\|all`, `&rerun=1`) | `GET /api/gdb/cores/{core}/readers` · `POST /api/gdb/cores/{core}/readers` |
| One reader's result · run it · cancel it | `GET /api/gdb/cores/{core}/readers/{rid}` · `POST /api/gdb/cores/{core}/readers/{rid}` · `DELETE /api/gdb/cores/{core}/readers/{rid}` |
| One masked value: `{"field"}` (admin scope; written to the audit log) | `POST /api/gdb/cores/{core}/readers/{rid}/reveal` |
| Linux Clients set up as core-dump hosts, and the running built clients | `GET /api/gdb/targets` |
| The built analysis clients (`dbcanvas coreclient ls`) | `GET /api/gdb/clients` |
| Their memory: the setting, what automatic gives here, and the most a client gets | `GET /api/gdb/memory` |
| Look into one · remove it (`?dropCache=1` with its cache) · build it again | `GET …/nodes/{nid}/diagnose` · `DELETE …/nodes/{nid}/coreclient` · `POST …/nodes/{nid}/coreclient/rebuild` |
| The cores on a client, and whether symbols and libraries match | `GET …/nodes/{nid}/gdb/cores` |
| The live gdb session (a token needs `write` scope) · close it | `GET …/nodes/{nid}/gdb/ws` *(WebSocket)* · `DELETE …/nodes/{nid}/gdb/session` |

The WebSocket takes one JSON command per message, `{"cmd": …}`: `open`, `backtrace`,
`variables`, `evaluate`, `disassemble`, `source`, `console`, and:

| `cmd` | Returns |
| --- | --- |
| `threads` | every thread's stack at once, identical stacks folded |
| `framevars` | arguments and locals for the frames in `levels` of `thread` |
| `children` | the members of `expr` in `frame` of `thread`, one level at a time |

`source` returns `file` (as requested) and `path` (where it was found).

> [!NOTE]
> The Core Dump Analyzer's session is an interactive WebSocket built for the UI.

## Investigations

All the evidence about one incident (logs, captures, dumps, statements) placed by the node
it is about and the time it covers, and read together.

**UI:** **Diagnose › Investigations** (`#diagnose/analysis`).

| To do this | API |
| --- | --- |
| Your investigations · start one: a title, and notes | `GET /api/cases` · `POST /api/cases` |
| One, with its nodes, items and clocks · change its title or notes · delete it with its files | `GET /api/cases/{cid}` · `POST /api/cases/{cid}` · `DELETE /api/cases/{cid}` |
| Add evidence: files, archives or a paste | `POST /api/cases/{cid}/items` *(multipart)* |
| Move an item to a node, tag it, exclude it, or set its clock offset · remove it · download it | `POST /api/cases/{cid}/items/{iid}/tag` · `DELETE /api/cases/{cid}/items/{iid}` · `GET /api/cases/{cid}/items/{iid}/raw` |
| Read a pt-stalk item with Stalk Summary's reader | `POST /api/cases/{cid}/items/{iid}/stalksummary` |
| Open its logs in Log Summary as one bundle | `POST /api/cases/{cid}/logsummary` |
| Add, rename, move, merge or remove nodes and frames | `POST /api/cases/{cid}/topology` |
| The reading: findings joined into incidents, the questions they answer, what is missing | `GET /api/cases/{cid}/reading` |
| The report (`?format=md` or `html`; redacted unless `redact=0`) | `GET /api/cases/{cid}/report` |
| Export it with every file · make a new one from an export | `GET /api/cases/{cid}/export` · `POST /api/cases/import` *(multipart)* |

---

# Managing a node

## Node file manager

Read and write files inside a node.

![Dragging a file onto a node](screenshots/file-drop.png)
![The File Manager browsing a node's filesystem](screenshots/file-manager.png)

| To do this | API |
| --- | --- |
| Nodes that can be browsed | `GET /api/stacks/{id}/fs/nodes` |
| List a directory | `GET …/nodes/{nid}/fs/list?path=` |
| Read a text file · write one | `GET …/fs/read?path=` · `POST …/fs/write` |
| Download a file, or a directory as `.tar.gz` | `GET …/nodes/{nid}/fs/download?path=` |
| Upload into a directory | `POST …/nodes/{nid}/fs/upload` *(multipart)* |
| mkdir · delete · rename | `POST …/fs/mkdir` · `/fs/delete` · `/fs/rename` |
| chmod · chown | `POST …/fs/chmod` · `/fs/chown` |
| Users and groups inside the node | `GET …/nodes/{nid}/fs/identities` |
| **Copy node to node directly** | `POST …/nodes/{nid}/fs/transfer` |

```sh
curl -s -H "$AUTH" -o my.cnf "$API/stacks/12/nodes/$NODE_ID/fs/download?path=/etc/my.cnf"
curl -s -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"path":"/opt/x"}' $API/stacks/12/nodes/$NODE_ID/fs/mkdir
```

Uploads are streamed and limited by **Settings → Node file uploads**. `fs/transfer`
copies between nodes on the host without passing through your machine.

## Certificates

The Intranet node is the stack's certificate authority; every node trusts it.

| To do this | API |
| --- | --- |
| The CA certificate | `GET …/nodes/{nid}/cert` (Intranet node) |
| Reissue the Intranet node's certificate | `POST …/nodes/{nid}/cert` |
| Client certificates: list · issue · fetch (with key and chain) · delete | `GET`/`POST …/nodes/{nid}/dbcerts` `{"user"}` · `GET …/dbcerts/{user}` · `POST …/dbcerts/delete` |
| A database node's server certificate: read · reissue with a lifetime (`{"value": 10, "unit": "minutes"}`; `minutes`, `hours` or `days`) over the installed files, without a restart | `GET`/`POST …/nodes/{nid}/mysql/cert` (every MySQL-family node; `/pxc/cert` also works), `/pg/cert`, `/mongo/cert`, `/pmm/cert` |

## Intranet mail

| To do this | API |
| --- | --- |
| List · create mailboxes | `GET`/`POST …/nodes/{nid}/email/users` |
| Set a password · delete | `POST …/email/users/password` · `/email/users/delete` |

## Intranet LDAP

The directory LDAP authentication uses.

| To do this | API |
| --- | --- |
| Users: list · create | `GET`/`POST …/nodes/{nid}/ldap/users` |
| Users: update · set password · delete | `POST …/ldap/users/update` · `/password` · `/delete` |
| Groups (with members): list · create | `GET`/`POST …/nodes/{nid}/ldap/groups` |
| Groups: set members · delete | `POST …/ldap/groups/members` · `/delete` |

## Intranet DNS

Records added by hand beside the automatic ones. A custom record replaces an automatic
one with the same name or address. Every write returns the updated view.

| To do this | API |
| --- | --- |
| Automatic and custom records, and the reverse zones | `GET …/nodes/{nid}/dns` |
| Add an A, CNAME or PTR record | `POST …/nodes/{nid}/dns/records` `{"type":"A","name":"db","value":"10.1.2.3","ptr":true}` |
| Change · delete one, by id | `POST …/dns/records/update` · `/delete` `{"id"}` |

## Samba AD DC

| To do this | API |
| --- | --- |
| Users: list · create | `GET`/`POST …/nodes/{nid}/samba/users` |
| Users: update · set password · delete | `POST …/samba/users/update` · `/password` · `/delete` |
| Groups: list · create | `GET`/`POST …/nodes/{nid}/samba/groups` |
| Groups: set members · delete | `POST …/samba/groups/members` · `/delete` |
| The `krb5.conf` a client needs | `GET …/samba/krb5` |
| Nodes a service principal can be created for | `GET …/samba/targets` |
| Kerberos principals: list · register | `GET`/`POST …/samba/principals` |
| Export a keytab | `GET …/samba/keytab` |
| Issue the LDAPS certificate | `POST …/samba/cert` |

## SeaweedFS

![Browsing a SeaweedFS bucket](screenshots/seaweedfs-buckets.png)

| To do this | API |
| --- | --- |
| Running SeaweedFS nodes and their buckets | `GET /api/stacks/{id}/seaweed/nodes` |
| Browse a bucket | `GET …/nodes/{nid}/seaweed/objects` |
| Download one object | `GET …/nodes/{nid}/seaweed/download?bucket=&path=` |
| Upload files into a folder | `POST …/nodes/{nid}/seaweed/upload` *(multipart)* |
| Copy objects to another bucket | `POST …/nodes/{nid}/seaweed/transfer` |
| Delete objects (a folder needs `recursive`) | `POST …/nodes/{nid}/seaweed/delete` |

**UI:** **Files…** on the node's Buckets tab, or **Bucket file manager** on its
right-click menu: two panes, with download, drag-and-drop upload, delete and copy
between buckets. Uploads follow **Settings → Node file uploads**. Objects are ordinary
S3 objects.

## OpenBao

| To do this | API |
| --- | --- |
| Initialised, sealed, key thresholds | `GET …/nodes/{nid}/openbao/status` |
| Unseal with the stored keys | `POST …/nodes/{nid}/openbao/unseal` |

---

# Watching

## Dashboard

| To do this | API |
| --- | --- |
| The Stacks page's figures: each stack's last hour of load and open alerts, this machine's CPU, memory and disk | `GET /api/stacks/overview` |
| Counters: stacks, nodes, engines, jobs, recent activity | `GET /api/dashboard/summary` |
| Live CPU, memory, network and disk per node | `GET /api/dashboard/stats` |
| Is a newer DBCanvas available, and what changed | `GET /api/dashboard/updates` |

`stats` is sampled on request and cached for two seconds.

`updates` is the **Check for updates** button; DBCanvas never checks on its own. It
asks the DBCanvas GitHub repository for the latest released version and its release
notes, and returns `current`, `latest`, `available` and `notes` (each release after
yours, newest first, in the same shape as `GET /api/whatsnew`). A development build
returns `"dev": true` and never `available`. If the notes cannot be read, `notesError`
says why and the check still succeeds. If GitHub cannot be reached, the answer is
`502`.

## Notifications

| To do this | API |
| --- | --- |
| List, with the unread count | `GET /api/notifications` |
| **Live stream** | `GET /api/notifications/stream` *(SSE)* |
| Mark all read | `POST /api/notifications/read-all` |
| Mark one read | `POST /api/notifications/{id}/read` |

![The notification bell, open](screenshots/notifications.png)

The stream stays open and sends each notification as one JSON event — a deploy
finishing, a token created, a stack expiring — so a script can wait without polling.

```sh
curl -s -N -H "$AUTH" $API/notifications/stream
```

## Kanban

Boards of columns of cards ([Kanban](KANBAN.md)). Positions are indexes: `0` is the
top of a column (or leftmost on the board); an index past the end means the end.

| To do this | API |
| --- | --- |
| Your boards | `GET /api/kanban/boards` |
| Create a board | `POST /api/kanban/boards` `{"name", "columns": ["To do", …]}` |
| A board with its columns and cards (`?since=<rev>` for a cheap poll) | `GET /api/kanban/boards/{id}` |
| Rename it · delete it | `PUT /api/kanban/boards/{id}` `{"name"}` · `DELETE …` |
| Add · change · delete a column | `POST /api/kanban/boards/{id}/columns` `{"name", "index"}` · `PUT /api/kanban/columns/{cid}` `{"name", "wipLimit"}` or `{"color"}` · `DELETE …` |
| Move a column | `POST /api/kanban/columns/{cid}/move` `{"index"}` |
| Add a card | `POST /api/kanban/columns/{cid}/cards` `{"title", "description", "labels", "due", "color", "links", "index"}` |
| Change · delete a card | `PUT` · `DELETE /api/kanban/cards/{kid}` |
| Move a card | `POST /api/kanban/cards/{kid}/move` `{"columnId", "index"}` |

A card's `links` are what it is about, up to eight, each `{"kind", "ref", "label"}`:

| `kind` | `ref` |
| --- | --- |
| `stack` | the stack's id, `"6"` |
| `node` | `"<stack id>/<node id>"` |
| `capture` | a packet capture's id |
| `board` | a kept Scratchboard board's id |

`label` is what the card shows (left out, it is the kind and the reference). A `PUT`
without `links` keeps the card's links; `"links": []` removes them. An unknown kind, or a
reference that is not one, is refused with `400`.

## Shared sessions

The owner shares a live session through a link that lasts up to two hours (the
**Shared sessions** setting may set less); the owner can add time while it runs, never
past that much left. Guests give a name and email, wait in a
lobby until admitted, then follow the host and chat; a guest given control can do
anything the host can in the workspace. It is off until `allowGuestSessions` is
turned on in **Settings**. Guests reach the port through the `publicUrl` in
`config.yaml`. See [Shared sessions](SHARED_SESSIONS.md).

Ended sessions' records (guests' names, emails and addresses, the transcript, guest
actions) are deleted after `sessionRetentionDays` (default 90). Recordings are kept
`recordingRetentionDays` (default 30) unless the host changes the date.

| To do this | API |
| --- | --- |
| Start a session and get its link *(refuses a token)* | `POST /api/share/sessions` `{"minutes": 5–120, "hideSecrets": false, "mirror": true}`, or `POST /api/stacks/{id}/share` to file it on a stack |
| Mirror everything on or off | `POST /api/share/sessions/{sid}/mirror` `{"mirror"}` |
| Add time (the time left is capped at the longest link) | `POST /api/share/sessions/{sid}/extend` `{"minutes": 30}` → `{"expiresAt", "addedMinutes"}` |
| Your sessions (`?live=1` for running ones) | `GET /api/share/sessions` |
| One session: guests and who has control | `GET /api/share/sessions/{sid}` |
| Admit · deny · remove a guest | `POST …/sessions/{sid}/guests/{gid}/admit` · `/deny` · `/remove` |
| Mute or unmute a guest | `POST …/guests/{gid}/mute` `{"muted"}` |
| Give or take back control | `POST /api/share/sessions/{sid}/control` `{"to": 5}` or `{"to": "host"}` |
| Let every guest draw, or none · one guest | `POST …/sessions/{sid}/draw` `{"draw"}` · `POST …/guests/{gid}/draw` |
| Start recording (video from the host's browser) | `POST /api/share/sessions/{sid}/recordings` `{"mime"}` |
| Append a chunk, in order | `POST /api/share/recordings/{rid}/chunks?seq=N` *(raw bytes)* |
| Stop a recording | `POST /api/share/recordings/{rid}/finish` `{"durationMs"}` |
| Your recordings | `GET /api/share/recordings` |
| Download one (`?inline=1` to play) | `GET /api/share/recordings/{rid}/file` |
| Its chat transcript (text; `?format=json`) | `GET /api/share/recordings/{rid}/transcript` |
| Rename it or move its purge date | `PUT /api/share/recordings/{rid}` `{"title", "purgeAt": "2026-12-31"}` |
| Purge it now | `DELETE /api/share/recordings/{rid}` |
| New invitation link (retires the old one) *(refuses a token)* | `POST /api/share/sessions/{sid}/link` |
| End it now | `POST /api/share/sessions/{sid}/end` |
| Transcripts filed on a stack | `GET /api/stacks/{id}/share/transcripts` |
| Download a session transcript (text; `?format=json`) | `GET /api/share/sessions/{sid}/transcript` |
| **Live channel**: presence, follow, cursor, chat, control, drawings | `GET /api/share/sessions/{sid}/ws` *(WebSocket)* |
| Shared terminal: open · close · watch | `POST …/sessions/{sid}/terms` · `DELETE …/terms/{tid}` · `GET …/terms/{tid}/ws` |
| Guest side *(the join link is the credential)*: the join page · join · status · leave | `GET /api/join/{token}` · `POST /api/join/{token}` `{"name", "email", "avatar"}` · `GET …/status` · `POST …/leave` |

```sh
curl -s -H "$AUTH" -OJ $API/share/recordings/4/file
```

**Guests are not accounts.** A guest's requests carry `X-DBCanvas-Guest` (or
`?guest=1` on sockets and downloads) and act as the host with `read` scope while
watching and `write` while in control. A guest never reaches the host's tokens,
notifications or settings. Every guest write is recorded, with the guest's name, in
the transcript.

## API metadata

![API → Endpoints: the generated catalogue with a row expanded](screenshots/api-endpoints.png)
![API → Getting started](screenshots/api-getting-started.png)

| To do this | API |
| --- | --- |
| The endpoint catalogue | `GET /api/meta/endpoints` |
| OpenAPI 3.1 document | `GET /api/meta/openapi.json` |
| The `dbcanvas` command's usage, as `dbcanvas help` prints it | `GET /api/cli/help` |

```sh
curl -s -H "$AUTH" $API/meta/endpoints | jq '.groups[] | {name, count: (.endpoints | length)}'
```

---

See also: [HTTP API](API.md) · [The `dbcanvas` command](CLI.md) · [Feature guides](README.md)
