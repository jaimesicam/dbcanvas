# DBCanvas — the build order

This file builds every feature of DBCanvas on the foundation SCAFFOLD.md lays down: the runtime,
the store, the design document and catalogue, the Engine interface, the deploy state machine and
the web shell. Each area below is built in order and relies only on the foundation and the areas
before it. Within an area, **Build** is the behaviour, **Contracts** what other parts rely on,
**Decisions** the non-obvious choices and their reasons, **Pitfalls** what goes wrong when built the
obvious way, and **Check** the tests or commands that prove it.

## Contents

1. [Notifications, stack events, kept tool runs and What's new](#notifications-stack-events-kept-tool-runs-and-whats-new)
2. [Design editing: catalogue, edit API and validation](#design-editing-catalogue-edit-api-and-validation)
3. [Stacks, compose, stack files and templates](#stacks-compose-stack-files-and-templates)
4. [Engines, node images and version catalogues](#engines-node-images-and-version-catalogues)
5. [Deploying](#deploying)
6. [The Intranet](#the-intranet)
7. [Desktop and identity services](#desktop-and-identity-services)
8. [PMM](#pmm)
9. [Object and block storage](#object-and-block-storage)
10. [Repository node](#repository-node)
11. [The MySQL family](#the-mysql-family)
12. [The PostgreSQL family](#the-postgresql-family)
13. [MongoDB](#mongodb)
14. [Valkey](#valkey)
15. [Reaching nodes, node operations and cluster operations](#reaching-nodes-node-operations-and-cluster-operations)
16. [Live state, health, alerts and activity](#live-state-health-alerts-and-activity)
17. [Shared sessions](#shared-sessions)
18. [Linux Client and All in One](#linux-client-and-all-in-one)
19. [Kubernetes](#kubernetes)
20. [Data tools](#data-tools)
21. [Diagnose](#diagnose)
22. [The Stacks page and the stack canvas](#the-stacks-page-and-the-stack-canvas)
23. [Working windows, ⌘K, Investigate, Settings and What's new](#working-windows-k-investigate-settings-and-whats-new)
24. [Scratchboard and Kanban](#scratchboard-and-kanban)
25. [Application simulators](#application-simulators)

## Notifications, stack events, kept tool runs and What's new

The records the server keeps and pushes to the browser: notifications for things that finished or
failed, a stream of stack lifecycle changes, the kept Benchmark and Query Runner runs, and the
release notes shown once per release. Every later area sends notifications through this one.

### Notifications

**Build**
- Table `notifications` (type, severity `info|success|warning|error`, title, body, stack_id,
  node_id, job_id, read_at, created_at).
- `a.notify(n)` defaults severity to `info`, stamps created_at, inserts, then publishes to an
  in-process hub. `notifyStack(stackID, type, severity, title, body, nodeID)` is the stack-scoped
  shorthand every feature uses.
- Hub: each SSE subscriber has a 32-slot channel; a full channel drops the event. The client
  re-fetches the list when its stream opens.
- The SSE stream writes `: connected`, then `: ping` every 25 s and `data: <json>` per notification.
- The list returns the newest 50 plus the unread count. A row is deleted only when another takes
  its place: a notification with `Replaces` set (`replaces` in the JSON) removes that stack's rows
  of the named type before it is inserted. A deploy's result and a destroy replace
  `stack.deploying`, so one deploy is one entry; the bell does the same to its list when the event
  arrives (`withNotification`, `lib/notifApi.js`).
- Types are dotted names chosen by each feature, for example `stack.deploying`, `stack.deployed`,
  `stack.deployfailed`, `stack.destroyed`, `stack.expiring`, `node.error`, `node.removed`,
  `backup.done`, `restore.done`, `restore.failed`, `datagen.done`, `switchover.done`, `live.alert`,
  `live.resolved`, `tde.rotated`, `keyring.rotated`, `repository.sync`, `stack.netem`.

**Contracts**

| Method | Path | Purpose |
|---|---|---|
| GET | `/api/notifications` | `{items, unread}` |
| GET | `/api/notifications/stream` | SSE of new notifications |
| POST | `/api/notifications/read-all` | mark all read |
| POST | `/api/notifications/{id}/read` | mark one read |

**Decisions**
- Drop on a slow subscriber — because a stuck browser must not block the publisher.

### Stack events and tombstones

**Build**
- `GET /api/stacks/events` is an SSE stream: `event: <type>` and
  `data: StackEvent{type, stackId, name, labels, at}`. Types: `created`, `updated`, `deploying`,
  `destroyed`, `deleted`, `expired`, `extended`, `labels`.
- `?label=k=v` (repeatable) filters like the stack list. A limited API token sees only stacks within
  its limit (`limit.allowsStack`). Channels hold 64 events and drop when full; ping every 25 s.
- Deleting a stack (`deleteStackRecord`): delete the row, add a tombstone
  `{id, name, labels, deleted_at}` to `stack_tombstones`, delete the stack's Intranet DNS custom
  records setting (`dnsCustomKey`), publish `deleted`. The caller tears the containers down first.
- A request for a deleted stack's id answers `410 Gone` `{error, deleted: tombstone}` instead of
  404 (`writeStackGone`, used by `loadOwnedStack`).
- Tombstones are kept 30 days; the reaper purges them hourly (`PurgeStackTombstones`).
- An expired stack is torn down but not deleted, so it has no tombstone.

**Decisions**
- 410 with a record — because "deleted" must not be confused with "wrong id".

**Pitfalls**
- The 410 response must carry no-store, or a browser caches "gone" for an id.

**Check** `stackevents_test.go` `TestDeletedStackAnswersGone`,
`TestStackEventBusDropsForSlowReaders`; `nostore_test.go` `TestDeletedStackGoneIsNotCached`.

### Kept tool runs

**Build**
- Finished Benchmark and Query Runner runs are stored in `tool_runs` (id, kind `bench|queryrun`,
  stack_id, finished_at, data JSON). `SaveToolRun` upserts by id and keeps the newest 200 per kind
  (`toolRunsKept = 200`).
- There is no general audit log. What is kept: notifications, stack tombstones, the live
  watcher's timeline, API token rows (expired or revoked kept 30 days) and tool runs.

**Check** `toolruns_test.go` `TestToolRunsKeptAcrossReopen`, `TestToolRunsTrimmed`.

### What's new

**Build**
- Release notes are Go literals `whatsNewNotes` (version, date, title, body, doc), newest first.
- Read state is the per-user preference `whatsNewSeen`. `hasUnseen` is true only when seen is lower
  than `appVersion` and some note is newer than seen; a seen value ahead of the build shows
  nothing. `unseen` is the notes newer than seen, all of them when seen is empty.
- `POST /api/whatsnew/seen` sets `whatsNewSeen = appVersion` and nothing else.
- A new owner is stamped with the current version at creation, so the first start shows nothing.

**Contracts**
- `GET /api/whatsnew` → `{version, seen, hasUnseen, notes, unseen}`.
- `POST /api/whatsnew/seen` → `{seen}`.
- `GET /api/setup/status` carries `version`.

**Decisions**
- Literals rather than parsing `CHANGELOG.md` — because the changelog is GitHub prose; a test keeps
  every title present in `CHANGELOG.md`.
- A dedicated seen endpoint — because echoing the whole settings object from the dialog could
  revert another preference.

**Pitfalls**
- Notes stay newest first and each `doc` path must exist in the docs.

**Check** `whatsnew_test.go` `TestNotesAreOrderedNewestFirst`, `TestEveryNoteIsComplete`,
`TestNoteDocsExist`, `TestWhatsNewMatchesChangelog`, `TestHasUnseenNotes`, `TestNotesNewerThan`,
`TestWhatsNewHandler`, `TestWhatsNewNeedsAuth`.

## Design editing: catalogue, edit API and validation

The concrete content of the design catalogue, the API that edits a design one item at a time, and
the validator that turns a design into a list of issues. The design document, the catalogue's entry
structure and the issue shape are already built; this area fills them in.

### Catalogue entries and options

**Build**
- One table per family: `catalogInfra`, `catalogMySQLFamily`, `catalogPostgresFamily`,
  `catalogMongoFamily`, `catalogK3D`, `catalogKubeadm`, `catalogApps` (`catalogFamilies`). Built
  once by `designCatalog()` (`sync.Once`) with lookups `node(type)` and `frame(type)`.
- Entries:
  - Infra: `intranet`, `sambaad`, `pmm`, `pmm2`, `repository`, `orchestrator`, `seaweedfs`, `ceph`,
    `keycloak`, `openbao`, `vnc`, `linuxclient`.
  - MySQL: standalones `ps`, `mariadb`, `mysqlce`; members and frames `pxc`, `mysql`, `innodb`,
    `mariadbrepl`, `mariadbgalera`, `mysqlcerepl`, `mysqlceinnodb`; `proxysql` (standalone, member
    and frame); `haproxy`.
  - PostgreSQL: `pg`, `pgbouncer`; frames `patroni`, `repmgr`, `pgstream`, `spock`.
  - `valkey`, `valkeycluster`; MongoDB `psm`, frames `psmrs`, `psmdb`; `mclusteradmin`.
  - `k3d` and `kubeadm` frames with their members.
  - Apps: `aio`, `stocksim`, `perfsim`, `pagerpanic`, `clustercadet`.
- Placement values: `standalone`, `member` (lives in a frame of `frameTypes`),
  `standalone,member`, `frame`.
- An option's `type` is not written in the table; it is filled from the Go struct by reflection
  (`jsonFieldTypes`), so the table and the struct cannot disagree.
- `placementOptions` adds `arch` (`""`, `amd64`, `arm64`) to every non-member type except Kubernetes
  frames and amd64-only types, and adds `runtime` (`""`, `docker`, `vm`) and `selinux` (`""`,
  `enforcing`, `permissive`; when runtime is vm) to VM-capable types (`vmCapableType`).
- Relations (`catalogRelations`), each a field on the node or frame, never an edge:

| Relation | Field | Target type | Also turns on |
|---|---|---|---|
| `monitor` | `pmmNodeId` | `pmm` | |
| `orchestrator` | `orchestratorNodeId` | `orchestrator` | |
| `repository` | `repositoryNodeId` | `repository` | |
| `vault` | `openbaoNodeId` | `openbao` | `enableVault` |
| `backup` | `seaweedfsNodeId` | `seaweedfs` | |
| `storage` | `cephNodeId` | `ceph` | |
| `oidc` | `keycloakNodeId` | `keycloak` | `enableOIDC` |
| `ldap` | `ldapDirNodeId` | `intranet`, `sambaad` | `ldapAuth` |
| `kerberos` | `ldapDirNodeId` | `sambaad` | `ldapAuth`, `kerberosAuth` |
| `app` | `ssAIONode` | `aio` | |

- `catalogEdge{to[], type, description, required}` lists the lines a type may draw.
  `catalogAction{method, path, description, body, when}` lists the type's endpoints with paths
  exactly as in the route table. `catalogCommonActions` apply to every deployed node: get, start,
  stop, restart, rebuild (GET and POST), errorlog, sshforward, exec, term, upload, fs/list.

**Contracts**
- `GET /api/stacks/design/catalog` → `{nodes, frames, relations, edgeTypes, commonActions}`.
- `GET /api/stacks/design/catalog?type=T` → `{node?, frame?, relations, commonActions}` or 404.

**Decisions**
- The catalogue is data that the API, compose and the editor all check against — because an API
  client has no properties panel and a misspelt field must be an error, not silently ignored.
- Relations are fields, not lines — because a line to PMM would otherwise be read as monitoring;
  edges carry only data flow and replication.

**Pitfalls**
- `TestDesignCatalog` reads `NODE_TYPES` and `FRAME_COLORS` from `StackDesigner.jsx` and fails on a
  canvas type without an entry, an option that is not a struct field, a default outside its
  values, a relation listed as an option, or an action that is not a route. Every new type or
  option goes through it.

**Check** `designcatalog_test.go` `TestDesignCatalog`, `TestPlacementOptions`;
`designedit_test.go` `TestComposeOptionsAreCatalogued`.

### Design edit API

**Build**
- Each endpoint changes one thing. The design is parsed into raw JSON maps
  (`rawDesign{top, Nodes, Frames, Edges}`) so keys Go does not declare (positions, `view`) survive.
- Bodies are decoded strictly (`DisallowUnknownFields`). An unknown top-level key is a 400 that
  explains options go under `options` and links under `relations` (`decodeItemBody`). Body fields:
  `type, label, x, y, options, relations, frameId, members, memberOptions`.
- Options are checked against the type's entry: unknown field, wrong JSON type, value outside a
  fixed set; all errors are returned together. JSON `null` removes a field (`applyCatalogOptions`,
  `checkOptionValue`). New items get the catalogue defaults (`applyCatalogDefaults`).
- Relations are `{name: nodeId}`. The target must exist and be of an allowed type; setting one turns
  its enable flags on; `null` or `""` clears it. Clearing the narrower of two relations that share
  a field (`kerberos` vs `ldap`) turns off only its own extra flags (`applyRelations`,
  `clearRelation`).
- Ids are `<prefix>-<base36 ms>-<n>`: the type for nodes, `frame` for frames, `e` for edges
  (`rawDesign.newID`). New labels are `<base>-01`, `-02`…; labels are unique across nodes and
  frames, case-insensitively (`rawDesign.labelTaken`); members are labelled from the frame label.
- Add node: the type must be catalogued with a placement that includes standalone; a singleton
  that already exists answers 409. With `frameId` it adds a member (type defaults to the frame's
  `memberType`, `maxMembers` enforced, frame widened).
- Add frame: member count defaults to `defaultMembers`, bounded by min and max. A `psmdb` frame's
  shape comes from `options.psmdbSetup` (`standard`/`minimum`, `psmdbTopology`) and refuses
  `members`. Each member gets the role compose gives member i (`memberRole` from
  `composeKinds[].Roles`), label `<frame label>-NN`, `exportEnabled=false`, positions from the
  compose layout constants; `memberOptions` apply to every member.
- Update node or frame: fields left out are kept; a frame's `memberOptions` apply to all members.
  Delete removes the item, its members, its lines and every relation pointing at them
  (`dropReferencesTo`).
- Add edge: type `directional` (default), `async` or `bidir`; two different existing ids; an
  existing line between the pair answers 409; a pair the catalogue does not list is saved with a
  note. Ports are `right` → `left`.
- Every edit takes the per-stack mutex (`lockStackEdits`), re-reads the stack under it, and saves
  through `saveStackDesign`, the same path as `PUT /api/stacks/{id}`:
  - a changed node set while any deployment is `pending` or `provisioning` (`deployInProgress`)
    answers 409 "cannot add or remove nodes while a deployment is in progress"; option and
    position edits are allowed;
  - a name clash answers 409;
  - deployed nodes that left the design are torn down in the background
    (`cleanupRemovedNodes`: remove the node's resources, rebuild the stack's DNS, notify
    `node.removed`).
- The answer is `{node|frame|members|edge, removed, notes, issues, ok}` with the validator's
  findings; findings never block the edit.
- With no engine (unit tests) `editDesign` skips validation, because validation pings the engine.

**Contracts**

| Method | Path |
|---|---|
| GET | `/api/stacks/{id}/design` → `{nodes, frames, edges}` |
| POST | `/api/stacks/{id}/design/nodes` |
| PUT, DELETE | `/api/stacks/{id}/design/nodes/{nid}` |
| POST | `/api/stacks/{id}/design/frames` |
| PUT, DELETE | `/api/stacks/{id}/design/frames/{fid}` |
| POST | `/api/stacks/{id}/design/edges` |
| DELETE | `/api/stacks/{id}/design/edges/{eid}` |

**Decisions**
- Strict body decoding — because a misplaced option at the top level would otherwise answer 200
  and change nothing.
- Validation returned but not enforced on edit — because a design is often invalid half-way.
- Per-stack lock and re-read — because two quick edits would otherwise each save over the other.

**Pitfalls**
- Unmarshalling into the typed design and re-marshalling drops `x`, `y` and `view` and opens the
  stack as a pile in the corner; every server-side writer edits raw maps.
- Removing a node removes its container at once (`cleanupRemovedNodes`), not on the next deploy.

**Check** `designedit_test.go` `TestDesignEditNodesAndRelations`, `TestDesignEditClusters`,
`TestComposeOptionsAreCatalogued`.

### Validation rules

**Build**
- `validateStack(ctx, st)` runs `validateStackIssues`, then `pullableImageIssues` (a missing own
  image that the registry has becomes a warning), then `adoptableImageHints`, then
  `issueSubjects(doc, …)`.
- An issue carries `image` (an extra-image catalogue id) when a Build button can fix it
  (`missingImageIssue`). `hasError` is any `error`.
- `validateStackIssues` order:
  1. Engine `Ping`; failure is the error "Docker is not reachable" and ends validation.
  2. Warning when `DOMAIN` is unset (the default `example.net` is used); invalid JSON is an error.
  3. Stack-wide: `archIssues`, `packageArchIssues`, `pmmArchIssues`, `runtimeIssues`,
     `vmMemoryIssues`, `joinRefused` per frame (a fresh member on a running cluster that cannot
     take one), "Stack has no nodes" warning, `catalogVersionIssues`, `distributionStackIssues`,
     `repmgrMajorIssues`, `mysqlTuningIssues`.
  4. Per node: `netemIssues`; Debian only for `linuxclient`; CentOS 7 only for `linuxclient`,
     only `osVersion` 7, not with gdb, refused when `el7Available()` is false; `bigHoleIssues`;
     then a switch on the type calling that feature's `<feature>Issues` function.
  5. Singletons (one Intranet, Keycloak, OpenBao, VNC, Samba AD DC); Keycloak requires a VNC node;
     every other node requires an Intranet; every node needs a label; duplicate node labels are
     errors.
  6. Frame checks.
- Each feature adds its rules as a function of the design that returns issues; the server is the
  only place rules live.
- `issueSubjects`: `subject` is the id of the node or frame whose label appears in the message as a
  whole word (longest label wins; a label shared by two items attributes nothing). `link` is the id
  of an edge whose two ends, or their clusters, are both named.
- Deploy refuses with 400 `{ok:false, issues}` when any error exists. `POST
  /api/stacks/{id}/validate` returns `{ok, issues}` without building; it is a read-only route.

**Decisions**
- Find the subject from the label in the message instead of threading ids through every check —
  because labels are unique in a valid design; the designer then shows each issue on its item.
- One Intranet before any other node — because it provides DNS, mail, LDAP, the CA and the package
  proxy to every node.

**Pitfalls**
- An issue message must contain the item's exact label, or the designer cannot attach it.
- The EOL and EXPERIMENTAL switches change only what is offered; turning them off must not
  invalidate an existing design.

**Check** `issuesubject_test.go` `TestIssueSubjects`, `TestIssueLinks`; each feature's
`*_test.go` exercises its `Issues` function.

## Stacks, compose, stack files and templates

The stack lifecycle around the design (create, list, rename, label, extend, delete), and the three
ways to get a design without drawing it: a compose spec, a YAML stack file, and a template.

### Stacks

**Build**
- A stack is `{id, name, ttl, status, createdAt, expiresAt?, design?, backend?, labels?,
  createdByToken?}` with status `draft|deployed|expired`.
- Names are unique case-insensitively at both lookup and insert (`StackIDByName` `COLLATE NOCASE`,
  `stackNameTaken`); a clash answers 409 naming the existing id (`writeStackNameTaken`).
- TTL values: any duration from 30m to 30d in whole minutes, such as `2h`, `6h`, `3d`, `2w`
  (`parseTTL`, which also gives the canonical spelling: `48h` is stored as `2d`; `validTTL`). Every stack
  expires; `infinity` gets its own refusal (`ttlRefusal`). `expiresAt` = now + TTL, RFC 3339 UTC
  (`expiryFor`).
- Create (`handleCreateStack`) body `{name, ttl, design, templateId, defaultName, labels}`:
  - an empty name takes the first free of `defaultName` or "Untitled stack", numbered "base 2",
    "base 3"… (`FreeStackName`);
  - labels validated (400) and merged with a label-limited token's labels (403 on conflict,
    `labelsForNewStack`);
  - `ttl` must be valid (400; no default here); above the token's maximum → 403;
  - design = body `design`, else the template's design (read on the server), else
    `{"nodes":[],"edges":[],"view":{"x":0,"y":0,"z":1}}`; denied node types for the token → 403;
  - status `draft`; labels set; the creating API token recorded (`recordStackCreator`); event
    `created`; 201 with the stack.
- List `GET /api/stacks`: `?label=k=v` repeatable or comma-separated, `k` alone means "has the key";
  filtered by the token's reach. `?detail=1` adds `nodes {total, running, error}` and
  `types {type: count}` (`stackSummaries`).
- Get `GET /api/stacks/{id}`: the stack plus `deployments`; starts background resolution of each
  node's deployed version (`ensureNodeVersions`).
- Update `PUT /api/stacks/{id}` `{name, design}`: a blank name keeps the name, a missing design
  keeps the design; saved through `saveStackDesign` (see Design edit API).
- Extend `POST /api/stacks/{id}/extend` `{by}` (a TTL value): new end = max(now, current expiry) +
  by, capped at now + 30 days (`maxStackLife`); 409 on an expired stack; a token may be refused
  (`tokenExtendRefusal`); the stored TTL is kept and replaced by `by` only when invalid; clears
  the expiry warning so it fires again; event `extended`; a timeline event; answers
  `{ttl, expiresAt}`.
- Labels: at most 32; key `^[a-z0-9]([a-z0-9._/-]{0,61}[a-z0-9])?$`; value ≤ 128 characters with no
  control characters (`validateLabels`). `PUT /api/stacks/{id}/labels` `{labels}` replaces them; a
  label-limited token cannot drop its own labels (403); event `labels`.
- Ownership: one owner; any authenticated principal opens any stack (`loadOwnedStack` checks
  authentication and existence). API tokens can be narrowed to stacks they created
  (`createdByToken`) or to labels.
- A shared session row carries `stack_id` (nullable, `ON DELETE SET NULL`);
  `GET /api/stacks/{id}/share/transcripts` lists that stack's sessions with message counts and
  whether each is live.
- Delete `DELETE /api/stacks/{id}` tears the stack's containers down (`teardownStack`), then
  `deleteStackRecord` leaves the tombstone and emits `deleted`; answers `{status:"deleted"}`.

**Contracts**

| Method | Path | Purpose |
|---|---|---|
| GET, POST | `/api/stacks` | list, create |
| GET, PUT, DELETE | `/api/stacks/{id}` | read, update, delete |
| POST | `/api/stacks/{id}/extend` | extend the lifetime |
| PUT | `/api/stacks/{id}/labels` | replace labels |
| GET | `/api/stacks/{id}/share/transcripts` | sessions started from the stack |

CLI: `dbcanvas ls`, `dbcanvas down STACK` (destroy, keeps the design), `dbcanvas rm STACK`
(delete).

**Decisions**
- Every stack expires, at most 30 days ahead — because labs are disposable and must not pile up.
- A default name is numbered to the first free one — because a name the user did not type must not
  fail on a clash.

**Pitfalls**
- Extend counts from the later of now and the current expiry and still caps at 30 days from now.

**Check** `stacks_test.go` `TestExpiryForTTL`, `TestStackSummaries`,
`TestExtendIsCappedAtThirtyDays`; `stacklabels_test.go` `TestValidateLabels`, `TestLabelSelector`,
`TestStackLabelsRoundTrip`.

### Compose

**Build**
- A compose spec is a short list of entries (`kind`, `count`, `version`, `os`, options, links) that
  `buildCompose` turns into one design document plus a report of what it resolved and added.
- `buildCompose` order:
  1. Refuse an empty spec, an entry with no `kind`, a kind in `unsupportedKinds` (with its reason
     and "start from a template"), and all unknown kinds at once (listing the known ones).
  2. With no `intranet` entry, prepend one and report it in `added`.
  3. `add` per entry: nodes and frames, ids, labels, positions, versions.
  4. `wire`: links (`composeLinks`), association edges (`associate`), standby edges (`standbyOf`).
  5. `fixPrerequisites`.
  6. `applyOptions`: `options` and `memberOptions` last, so they override the shorthand.
- `add`, per entry:
  - OS: `resolveOS` maps aliases (`el8`/`ol8`/`rhel8`/`oraclelinux:8` → oraclelinux 8; same for 9
    and 10; `ubuntu22`/`jammy` → ubuntu 22.04; `ubuntu24`/`noble` → 24.04; `debian12`/`bookworm`;
    `debian13`/`trixie`) or a `family/release` or `family release` pair; `""` → oraclelinux 9.
  - `PinOS` kinds (`openbao` → oraclelinux 9; `sambaad`, `vnc` → ubuntu 24.04) take the pinned OS
    and refuse a different explicit one.
  - Every option the kind does not support is refused by name: export, cert, gtid, os and arch on
    `ImageOnly` kinds, runtime and selinux unless `vmTypeEnabled(type)`, sizing and device limits
    on `NoSizing` kinds, network shaping unless `CanShape`, `certTtl` unless `CanCert`, each
    per-kind scalar unless listed in `Scalars`, each link unless listed in `Links`.
  - Shape before version: `count` 0 → kind default (`Members`, else 1). A `Topology` kind
    (`psmdb`, `mdb-sharded`) refuses any `count` and any `setup` other than `standard`/`minimum`.
    A frame kind enforces `MinMembers`–`MaxMembers`. A standalone `proxysql` with count > 1 is
    refused (use `proxysql-cluster`). Singletons and `pmm` refuse count > 1; a singleton already in
    the document is refused.
  - Version: `PDPSRepo` (innodb) → `resolvePDPSRepo`; `pmm` → `resolvePMMVersion`; `SourceCatalog`
    (haproxy) → `resolveHAProxyVersion(source, …)`; `proxysql` →
    `resolveCatalogVersion(proxysqlCatalogFor(composeProxySQLSource(source)))`; any other
    `Catalog` → `resolveCatalogVersion(loadImageCatalog(section))`; a `version` on a kind with no
    catalogue is refused.
  - `resolveCatalogVersion`: finds the entry for (os, osVersion, arch) or errors naming
    `GET /api/catalog/images?arch=`; `""` → newest series, minor `""` (latest at deploy); a series
    key → that series, minor `""`; else an exact build, then a release prefix whose next character
    is `-` or `.`; several hits → the first (the catalogue is newest first). Not found → an error
    listing up to 6 builds of the intended series, or the series available.
  - `resolvePMMVersion`: `""` → `""` (catalogue default tag); exact; `3` or the default tag as
    written; else the newest `want.` prefix; else an error listing 8.
  - `resolvePDPSRepo`: `""` → `defaultPDPSRepo` (highest `pdps-NN-lts`, else last listed); exact;
    `84-lts` ↔ `pdps-84-lts`; a series `8.4` → `pdps-84-lts`.
  - `oidc` on `ps`, `ps-repl` or `pxc` is refused below the plugin's minimum (8.4.11-11, 9.7.2-2)
    by `mysqlOIDCSupported`; for pxc with minor `""` the newest catalogue build is checked
    (`catalogNewest`).
  - Frame kinds: one frame, id `c-<label>`, members `n-<label>-<i>` with `frameId`. Frame defaults
    `gtid:true`, `certTtlValue:365`, `certTtlUnit:"days"`, `useProxy` from `proxy`. The frame
    carries `replMode`, `mode`, `psmdbSetup`, `valkeyReplicas`, `mcaCredentials`, `pgvector`,
    `pgAudit` (on with `pgaudit` or `pgauditLog`), `pgAuditLog`, `pgSetUser`, `pgBenchScale`,
    `pgTdeWal`, `pgSyncStandbys`, `mysqlRouter`. `SetVersion` writes the version fields;
    `CatalogDefaults` (k3d) applies catalogue defaults to frame and members; `NodeCount` (k3d →
    `k3dNodes`). Members get role from `Roles` (pxc → `regular`; ps-repl, mariadb-repl,
    mysql-repl → `primary` then `secondary`), sizing, shaping, and `exportEnabled` on member 0.
  - `psmdb`/`mdb-sharded` members come from `psmdbTopology`: `mongos`, `cfg1..N`, `s<shard>r<n>`
    for 3 shards; standard = 3 config + 3 per shard (13), minimum = 1 + 1 (5); each with `role`
    (`mongos|config|shard`) and `shard`.
  - Standalone kinds: `count` copies, id `n-<label>`; `certTtl` default 365 days; `gtid:true` where
    `CanGTID`; `pmm` gets `generateCert:true` unless that id is already deployed, which keeps its
    value (`composeSpec.deployed`); `cert` sets `generateCert`; `seaweedfs` with no buckets gets
    `["backups"]`; `pgbouncer` maps `mode` → `pgbPoolMode` and sets `pgbFollowPrimary`,
    `pgbAuthQuery`; `haproxy` sets `haproxySource`/`haproxyVersion`; `proxysql` sets
    `proxysqlSource`; `ImageOnly` kinds have os, osVersion and arch cleared.
  - `arch` is written into the design only when given; versions are resolved for `archOr(arch)`, so
    an unpinned node follows the host it deploys on.
- Labels and ids: a given `name`, then `name-2`, `name-3`…; else `<kind>-NN`
  (`<kind>-cluster-NN` for frames unless the kind ends in `-cluster`). Members are `<short>-<i>`
  where short is the frame label without `-cluster…` (`pxc-1..3`), falling back to the full frame
  label when any short name is taken (`memberPrefix`, `trimClusterSuffix`).
- Layout (`placeNode`): standalone nodes in 2 columns from x=40 step 260, rows step 180; the
  Intranet at (40,40); frames at x=560, y=20 + n·(138+40), width max(400, 28+128·members), height
  138; members inset 14/46, step 128.
- Links (`composeLinks`): seven boolean options, each with `<option>With` naming the provider by
  label. Provider = the single node of the providing type; none → error with the `Missing` hint;
  several → error asking for `<option>With`. `applyLink` runs on the frame and every member, or on
  each standalone node. Fields written:
  - `monitor` (pmm): `pmmNodeId` on frame or node.
  - `ldap` (intranet | sambaad): MySQL-auth and MongoDB-auth frames → frame `ldapAuth` +
    `ldapDirNodeId`; other frames → `useLdap`; standalone nodes → `ldapAuth` + `ldapDirNodeId`.
  - `oidc` (keycloak): `enableOIDC` + `keycloakNodeId` on MySQL-auth frames, MongoDB-auth frames
    or standalone nodes; a MongoDB frame and a standalone `psm` node also get `oidcUseAuthClaim`
    true, the designer's default (`opt.oidcUseAuthClaim=false` turns it off).
  - `kerberos` (sambaad): node `kerberosAuth`; `ldapDirNodeId` set to the DC only when empty.
    A `psmrs` or `psmdb` frame gets `kerberosAuth` on the frame.
  - `vault` (openbao): `enableVault` + `openbaoNodeId` on the frame or a standalone node, never on
    members.
  - `backup` (seaweedfs): frame `seaweedfsNodeId` plus patroni/pgstream → `usePgBackRest`, repmgr
    → `useBarman`, psmrs/psmdb → `enablePBM`, pxc/mysql/mysqlcerepl → `useXtraBackup` + `xbPitr`;
    standalone ps/mysqlce → XtraBackup + PITR, pg → pgBackRest; members untouched.
  - `orchestrator` (orchestrator): frame `orchestratorNodeId`.
  - Each link is reported in `resolved[].links` as `option→label`.
- Association edges (`associate`): a kind with `EdgeTo` needs exactly one target entry among those
  kinds, or `to=<name>`; none or several is an error naming the candidates; `to` on a kind without
  `EdgeTo` is refused. Edge `{id:"e-<target>-<self>", from:{node:<target>, port:"right"},
  to:{node:<self>, port:"left"}, type:"directional"}`; a standalone entry with count > 1 gets one
  edge per copy (`-1`, `-2`…). Reported as `to→<name>`.
- `standbyOf=<name>` on patroni kinds draws `{id:"e-<src>-<self>-standby", from: src frame
  "right", to: self frame "left", type:"async"}`; an unknown name lists the Patroni clusters.
- `fixPrerequisites`: adds a VNC node when a Keycloak exists without one; turns on `tls` +
  `generateCert` (365 days) on any SeaweedFS a pgBackRest frame or node uses; turns on
  `generateCert` on Keycloak when anything has `enableOIDC`. Each addition is reported.
- `applyOptions`: `options` go to the standalone node(s) or the frame; `memberOptions` go to every
  member and are refused on a standalone entry. Both are checked against the catalogue entry
  (`applyCatalogOptions`) through the struct's JSON form (`withOptions`).
- `designJSON` writes nodes and frames lean (`leanJSONMap`: zero values dropped; `id`, `type`,
  `label` kept; a pointer set to false kept), injects node `x`/`y`, writes `edges` as a list, never
  `null`, and `view:{x:0,y:0,z:1}`.
- `POST /api/stacks/compose` (`handleComposeStack`): signed-in principal; `name` required unless
  `dryRun`; `ttl` `""` → `8h`, must be valid; token TTL limit → 403; build errors → 400 with the
  message verbatim; token node-type limit → 403; labels validated (400) and merged with a
  label-limited token's labels (403 on conflict); an existing name → 409, also on a dry run. A dry
  run validates an unsaved stack (`validateStack` with id 0) and returns the design, `resolved`,
  `added`, `issues`, `ok`. Otherwise it creates the stack, sets labels, records the token, emits
  `created`, validates and returns the same body plus `stack`; 200 in both cases.
- `GET /api/stacks/compose/kinds` (`composeKindsDoc`) is generated from the kind table: per kind
  `kind`, `nodeType`, `cluster`, `members` ("lo–hi (default n)" or "fixed: 13 (standard) or 5
  (minimum)"), `catalog`, sorted `options` (only those the kind accepts), `needs`
  (`link → provider kinds`, `to → EdgeTo kinds`), `about`; plus `unsupported [{kind, why}]`,
  `osAliases`, `defaultOS`, `notes`.
- Short form (`parseComposeNode`): `kind[:count][,key=value|,flag]…`. A bare word is boolean true;
  keys are case-insensitive and mapped to JSON field names; `buckets=a+b`; `netLossPct` is a float;
  count, cpus, memoryGb, exportPort, pgbench, replicas, syncStandbys, net* and device* are ints.
  `opt.FIELD=VALUE` → `options[FIELD]`, `member.FIELD=VALUE` → `memberOptions[FIELD]`, typed by
  the catalogue option type (`composeOptionValue`). An unknown key is an error that prints the
  whole vocabulary.
- CLI: `dbcanvas up NAME --node SPEC… [--ttl] [--label k=v]…` builds a stack file
  `{apiVersion, kind:Stack, name, nodes, ttl?, labels?}` (`composeStackFile`) and applies it (see
  Stack files). `dbcanvas kinds [KIND] [--json]` prints `composeKindsDoc()` from the binary with no
  service: each kind's options, needs, and `opt` / `memberOpt`, the design catalogue's options
  for its node or frame and for a frame's member type (`composeKindOpts`); with KIND, one kind
  and each field's type, values, default and description.

**Contracts**
- `POST /api/stacks/compose` `{name, ttl, dryRun, labels, nodes:[composeNodeSpec]}` →
  `{stack?, design, resolved:[{kind, name, nodeIds, frameId?, os, osVersion, arch, major?,
  version?, links?}], added?, issues, ok}`.
- `composeNodeSpec` fields: `kind, name, count, version, os, arch, runtime, selinux`;
  `monitor/monitorWith, ldap/ldapWith, oidc/oidcWith, kerberos/kerberosWith, vault/vaultWith,
  backup/backupWith, orchestrator/orchestratorWith`; `to`; `netLatencyMs, netJitterMs, netLossPct,
  netRateMbit, netAllTraffic, deviceReadMbps, deviceWriteMbps`; `replMode, mode, setup,
  mysqlRouter, buckets, tls, alertEmail, mca, viewOnly, certTtl` (`<n>d|h|m`, `parseCertTTL`),
  `pgvector, pgaudit, pgauditLog, setUser, pgbench, replicas, tdeWal, syncStandbys, standbyOf,
  source`; `export, exportPort, cert, proxy, gtid` (pointer: unset ≠ false), `cpus, memoryGb`;
  `options, memberOptions`.
- Kinds (44, `composeKinds`; kind → type, [frame min–max, default], scalars, EdgeTo):
  - `k3d` → k3d [1–3, 1], ImageOnly, NoSizing, CatalogDefaults, `opt.k3dOperator=pxc|ps|psmdb|
    pg|cnpg|pgo|everest`.
  - Infra: `intranet` (singleton), `pmm` (link oidc), `keycloak` (singleton), `openbao`
    (singleton, el9), `sambaad` (ubuntu 24.04), `vnc` (singleton, ubuntu 24.04), `seaweedfs`
    (buckets, tls).
  - Standalone engines: `ps`, `pg` (pgvector, pgaudit, pgauditLog, setUser, pgbench, tdeWal),
    `psm` (mca), `mariadb`, `mysql` → mysqlce, `valkey`, `mdb` → psm (MongoDB Community, mca),
    `pg-pgdg` → pg (PGDG; pgvector, pgbench).
  - Proxies and tools: `proxysql` (mode, source; EdgeTo pxc, ps-repl, mysql-repl, pg, pg-pgdg,
    patroni, patroni-pgdg, repmgr, pg-stream, pg-stream-pgdg, spock), `haproxy` (source; EdgeTo
    patroni, patroni-pgdg, repmgr, pg-stream, pg-stream-pgdg, spock, pxc, ps-repl, mysql-repl),
    `pgbouncer` (mode; EdgeTo the pg family), `orchestrator` (alertEmail).
  - Frames: `pxc` [1–9, 3], `ps-repl` → mysql [2–9, 3] (replMode), `patroni` [3–7, 3] (pgvector,
    pgaudit, pgauditLog, setUser, pgbench, tdeWal, standbyOf), `repmgr` [3–7, 3] (pgvector),
    `pg-stream` → pgstream [2–9, 3] (pgvector, pgbench, syncStandbys), `psmrs` [1–9, 3] (mca),
    `valkey-cluster` → valkeycluster [3–9, 3] (replicas), `valkey-sentinel` → valkeycluster with
    `valkeyMode:"sentinel"` [3–9, 3], `mariadb-galera` [3–9, 3], `mariadb-repl` [2–9, 3]
    (replMode), `mysql-repl` → mysqlcerepl [2–9, 3] (replMode), `innodb` [1–9, 3] (replMode,
    mysqlRouter; version = PDPS repo → frame `pdpsRepo`), `mysql-innodb` → mysqlceinnodb [3–9, 3]
    (replMode, mysqlRouter), `spock` [2–7, 3] (pgvector), `proxysql-cluster` → proxysql [1–9, 3]
    (mode; EdgeTo pxc, ps-repl, mysql-repl), `psmdb` and `mdb-sharded` → psmdb (fixed topology;
    setup, mca), `mdb-rs` → psmrs [1–9, 3] (mca), `patroni-pgdg` [3–7, 3] (pgvector, pgbench,
    standbyOf), `pg-stream-pgdg` [2–9, 3] (pgvector, pgbench, syncStandbys).
  - Simulators and panels (ImageOnly, NoSizing): `perfsim` (EdgeTo every MySQL, PostgreSQL, MongoDB and Valkey kind plus haproxy, proxysql,
    pgbouncer), `mclusteradmin` (viewOnly; no edge).
  - Links per kind are the row's `Links` list (for example ps: monitor, ldap, oidc, backup,
    vault; pg adds kerberos; ps-repl adds orchestrator).
- Unsupported kinds with reasons: `kubeadm`, `aio`, `stocksim`, `linuxclient`; anything else not
  in the table is "unknown kind".

**Decisions**
- Compose covers only kinds whose wiring is uniform and refuses the rest by name — because a terse
  spec would silently get sharded roles or per-instance lists wrong.
- The Intranet is added automatically, PMM never is — because every stack needs the Intranet while
  monitoring is optional.
- VNC is added for Keycloak — because Keycloak publishes no host port and its console is reached
  only from the stack's desktop.
- Unsupported options are refused, not ignored — because a silently ignored flag changes nothing
  without saying so.
- Shape is checked before the catalogue — because a member-count error is more useful than
  "nothing installable".
- `repmgr,backup` uses Barman, not pgBackRest — because pgBackRest's S3 client needs HTTPS and the
  shortest spec must validate.
- Ambiguous providers and targets are refused — because a silent choice between two PMMs is
  arbitrary.
- The kinds document is generated from the table that implements compose — because a hand-written
  list drifts.
- Designs are written lean — because full structs make exported stack files mostly empty values.

**Pitfalls**
- Proxies and simulators find their backends by walking edges, so compose must emit `directional`
  edges, and `edges` must never be `null`.
- Member labels are host names: two clusters must not both get `pxc-1`; sharded members include
  the frame prefix so two clusters' `mongos` do not collide.
- `backup` must not touch cluster members as if they were standalone, or MySQL and MongoDB members
  get `usePgBackRest` and SeaweedFS gets TLS forced.
- `kerberos` must not overwrite a directory chosen by `ldap`.
- PXC "latest" can predate the OIDC plugin; resolve the newest build before allowing `oidc`.
- Prefix version matching needs a separator boundary, or `8.0.4` matches `8.0.45`.
- The PMM certificate default must not flip a deployed PMM on re-apply.
- A dry run must validate, or it approves plans the real create refuses.

**Check** `compose_test.go`: `TestComposeTheAskedForStack`, `TestResolveOS`,
`TestResolveCatalogVersion`, `TestResolveVersionPrefixBoundary`, `TestResolveVersionErrorsAreUseful`,
`TestResolvePMMVersion`, `TestComposeRefusals`, `TestComposeAmbiguousMonitoring`,
`TestComposeLabelsAndIDsAreUnique`, `TestComposeReplicationRoles`,
`TestComposeFrameGeometryHoldsItsMembers`, `TestComposeKindTableIsConsistent`,
`TestComposeEveryKindBuilds`, `TestComposeLinkTableIsConsistent`, `TestComposePinnedOS`,
`TestComposeSingletons`, `TestComposeDrawsAssociations`, `TestComposeShardedMongoTopology`,
`TestComposeKeycloakAddsDesktop`, `TestComposeRefusesSilentOIDC`,
`TestComposeCatalogueMatchesTheBuilder`, `TestComposePgBackRestTurnsOnSeaweedTLS`,
`TestComposeBackupLeavesClusterMembersAlone`, `TestComposeSambaAndKerberosWithIntranetLDAP`,
`TestComposePMMCertificateKeepsDeployed`, `TestComposeWiresEveryCopy`, `TestComposeK3D`,
`TestDefaultPDPSRepo`; `dbcanvas kinds`; `dbcanvas up NAME --node … --dry-run`.

### Stack files

**Build**
- A stack file is YAML (JSON accepted) with keys `apiVersion` (`dbcanvas/v1`), `kind` (`Stack`),
  `name` (required), `ttl`, `labels`, `platform`, and exactly one of `design` (a full design
  document) or `nodes` (compose entries).
- `parseStackFile` walks the YAML mapping. Errors, with line numbers: a duplicated key, an unknown
  key, a non-mapping root, a wrong `apiVersion` or `kind` (both may be absent), no name, both or
  neither of `design`/`nodes`. `labels: null` or `{}` counts as set (clears). `platform` is
  normalized (`linux/amd64`, `amd64`, `arm64`… → `amd64|arm64`). Each `nodes` entry is a short-form
  string or a map decoded into `composeNodeSpec` with unknown fields disallowed (`composeEntry`).
  A `design` is decoded into the typed document to catch type errors; a number where text is
  expected gets "quote it (\"8.0\", not 8.0)".
- Export (`encodeStackFile`): apiVersion, kind, name, ttl, labels (sorted, only if any), and
  `design` = the stored design JSON parsed as YAML and re-emitted in block style, indent 2.
- Resolving the design (`stackFileDesignResolved`): a `design` is used as given; with a platform it
  is stamped (`stampPlatform`: every node and frame of a platform-following type with no `arch`
  and not deployed gets `arch`; members follow their frame). `nodes` go through `buildCompose`
  with the platform set as `arch` on following kinds before version resolution, and with the
  deployed nodes passed so a deployed PMM keeps its certificate.
- Plan (`planStackFile`): TTL valid; labels valid; the stack found by name (case-insensitive);
  action `create` or `update`; diff old vs new by id for nodes, frames and edges (`diffDesigns`)
  ignoring `x`, `y`, `w`, `h`; a frame counts as running if any member is built; added items are
  never running; `annotateArch` gives each added or changed item its effective `arch` (PMM by
  `pmmArch`) and `emulated` when it differs from the host; a note per changed running item ("new
  settings are saved, not applied to what is running"); TTL `8h` on create, else the file's when
  different; labels change when the file sets them and they differ; an update with no differences
  is `unchanged`; the new design is validated into `issues` and `ok`.
- Apply (`applyStackFile`): create → `CreateStack`, labels, event `created`. Update → under the
  stack edit lock, refuse a changed node set during a deploy (`errStackBusy` → 409), save,
  `cleanupRemovedNodes`, restart the TTL from now if it changed (`SetStackExpiry`), replace labels
  if changed, event `updated`. Answers the plan plus `stack`. Deploying is a separate request.
- `POST /api/stacks/apply` `{file, dryRun, platform}`: `platform` overrides the file's; parse
  errors 400; token limits (`tokenMayApply`: a stack outside reach 403, TTL above `maxTtl` 403,
  denied node types 403, token labels merged); a dry run answers the plan; a name clash 409;
  records the creating token; 200 with the plan.
- `GET /api/stacks/{id}/stackfile`: `Content-Type: application/yaml; charset=utf-8`, attachment
  `<name>.yaml` with characters outside `[A-Za-z0-9._-]` replaced by `-` (`stack` if empty).
- CLI `dbcanvas up -f FILE|- [--platform amd64|arm64] [--dry-run] [--wait] [--timeout 1h]
  [--json]`, or `up NAME --node SPEC…`; `-f` with NAME, `--node`, `--ttl` or `--label` is a usage
  error. `up` parses the file locally first, posts it to `/api/stacks/apply`, prints the plan
  (`+`/`-`/`~` items with arch, emulated and deployed tags, `=` resolved versions, ttl, labels,
  notes, non-info issues), stops on a dry run (non-zero exit when not ok) or on a not-ok plan
  ("saved, but … not deployed"), else posts the deploy; `--wait` polls until every node runs or
  one fails (exit 3 on failure). `dbcanvas export STACK [-o FILE]` writes the YAML.
- Web: `stackApi.applyFile(file, dryRun)`; Export stack file opens the stackfile URL.

**Contracts**
- `stackPlan {action: create|update|unchanged, stackId?, name, added[], removed[], changed[],
  ttl?, labels?, labelsChange?, notes[], issues[], ok, stack?, resolved?}`; item
  `{what: node|frame|edge, id, label?, type?, running?, arch?, emulated?}`.

**Decisions**
- Apply is declarative and does not deploy — because deploy is its own request and running nodes
  are not rebuilt by a settings change; the plan says so.
- Export re-parses the stored JSON as YAML — because re-marshalling through Go maps reorders keys
  and loses the canvas round trip.
- Platform applies only to following, undeployed nodes — because support and image nodes stay on
  the host arch and a built node keeps the arch it was built with.
- In compose entries the platform is applied before version resolution — so versions come from
  that arch's catalogue.

**Pitfalls**
- YAML turns `8.0` into a number; the design decode catches it and says to quote it.
- Map-form entries disallow unknown fields, or a typo is silently ignored.
- TTL and labels absent mean "keep" on update (pointer TTL, `LabelsSet`).
- Geometry-only edits must not show as changes (`withoutGeometry`).

**Check** `stackfile_test.go` `TestStackFileRoundTripsEveryTemplate`,
`TestStackFileKeepsTypesAndOrder`, `TestStackFileReadsTheOldJSONExport`, `TestStackFileRefusals`,
`TestStackFileNodesEntries`, `TestApplyStackFileCreatesThenUpdates`,
`TestApplyStackFileKeepsDeployedPMMCertificate`; `stackfile_platform_test.go`
`TestStackFilePlatformParses`, `TestStackFilePlatformInComposeEntries`, `TestStampPlatform`,
`TestPlanSaysTheArchitecture`; `dbcanvas export STACK | dbcanvas up -f - --dry-run`.

### Templates

**Build**
- A template is `{id, name, description, category, builtin, createdAt?, updatedAt?, design?, nodes,
  frames, types}`; `nodes`, `frames` and `types` are computed from the design (`templateSummary`).
- Built-ins are Go literals with ids `builtin:<slug>`, rebuilt per call (`builtinTemplateDefs`).
  Saved templates are rows in `stack_templates (id, name, description, category, design_json,
  created_at, updated_at)`; the wire id is the decimal row id.
- Built-ins in picker order (slug — name — category):

| Slug | Name | Category |
|---|---|---|
| `starter-percona-server` | Starter — Percona Server | Getting started |
| `pxc-proxysql-perfsim` | PXC + ProxySQL + PerfSim | MySQL |
| `ps-replication-orchestrator` | Percona Server replication + Orchestrator | MySQL |
| `innodb-cluster` | InnoDB Cluster | MySQL |
| `patroni-haproxy` | Patroni + HAProxy | PostgreSQL |
| `pg-pgbackrest` | PostgreSQL + pgBackRest | PostgreSQL |
| `psmdb-replica-set-pbm` | PSMDB replica set + PBM | MongoDB |
| `psmdb-sharded` | PSMDB sharded cluster | MongoDB |
| `valkey-cluster` | Valkey Cluster | Valkey |
| `k3d-pxc-operator` | Kubernetes — Percona Operator for MySQL (PXC) | Kubernetes |
| `k3d-pxc-operator-debug` | Kubernetes — PXC operator, debuggable | Kubernetes |
| `k3d-pxc-replication` | Kubernetes — PXC operator, two clusters replicating | Kubernetes |
| `k3d-pg-operator` | Kubernetes — Percona Operator for PostgreSQL | Kubernetes |
| `k3d-psmdb-operator` | Kubernetes — Percona Operator for MongoDB | Kubernetes |
| `kubeadm-pager-panic` | Kubernetes (kubeadm) + Pager Panic | Kubernetes |
| `kubeadm-cluster-cadet` | Kubernetes (kubeadm) + Cluster Cadet | Kubernetes |
| `kubeadm-cluster-cadet-vm` | Kubernetes (kubeadm, VM nodes) + Cluster Cadet | Kubernetes |
| `kubeadm-cluster-cadet-cilium` | Kubernetes (kubeadm, Cilium) + Cluster Cadet | Kubernetes |
| `aio-playground` | All-in-One playground | All in One |

- Built-in rules: each has an Intranet node; node ids start `tpl-`; no `arch`; no pinned minor
  version (majors only); every one except those with a kubeadm cluster has a PMM monitoring its
  databases.
- Sanitizing (`sanitizeTemplateDesign`, `scrubTemplateTree`) walks the raw JSON tree at every depth
  (it reaches nested `aioInstances[]`): blanks secret keys `rootPassword`, `adminPassword`,
  `vncPassword`, `secretKey`, `ssPassword`, `psPassword`, `ssDSN`,
  `mcaAdminPassword`, `mcaReadonlyPassword`; blanks host keys `gdbCoreDir`, `gdbLibDir`,
  `devicePath`, `k3dDevicePath`; sets `exportHostPort` to 0. Invalid JSON passes through
  unchanged. Applied on create, on update with a design, and on import.
- `validTemplateDesign`: must parse and hold at least one node or frame; deploy validation is not
  run.
- `POST /api/stacks` with `templateId` and no `design` copies the template's design into the new
  stack. Inserting a template into an open canvas (new ids, singletons not duplicated, clashing
  labels suffixed, placed clear of existing items) runs in the browser (`insertTemplateDesign`,
  `remapIds`).
- Export file: `{"dbcanvasTemplate": 1, name, description, category, design}`, pretty-printed,
  named `<slug>.dbcanvas-template.json` (lowercase letters and digits; space, `-`, `_` → `-`;
  `template` if empty). Built-ins export too.
- Import requires `dbcanvasTemplate` = 1 (newer → "exported by a newer DBCanvas") and a valid
  design; name defaults to "Imported template"; sanitized; saved as a row.

**Contracts**

| Method | Path | Notes |
|---|---|---|
| GET | `/api/templates` | built-ins first, then saved newest first; no `design` |
| POST | `/api/templates` | `{name, description, category, design}` → 201; name default "Untitled template" |
| POST | `/api/templates/import` | → 201 |
| GET | `/api/templates/{id}` | with `design` |
| PUT | `/api/templates/{id}` | blank name keeps it; description and category replaced; design kept if omitted |
| DELETE | `/api/templates/{id}` | |
| GET | `/api/templates/{id}/export` | download |

A write to a `builtin:` id answers 400 "built-in templates cannot be modified — save a copy
instead"; an unknown id answers 404.

**Decisions**
- Built-ins are Go literals, not seeded rows — because rows would need migrating, could be edited
  into something that does not deploy, and go stale.
- No arch and no minor version in built-ins — because an install only has images for its platform
  and only the versions it probed.
- The sanitizer matches key names over the raw tree — because the typed structs grow with every
  node type and a typed sanitizer would go stale silently.
- Fixed host ports are zeroed — because the same template deployed twice on one host would
  collide.
- Templates are not deploy-validated on save — because a template may be a partial building block.
- The server reads the template's design for a new stack — so what is created is what the template
  says, not a client copy.

**Pitfalls**
- A new secret field on any node type is added to `templateSecretKeys`.
- Import re-sanitizes; the file is untrusted.

**Check** `templates_test.go` `TestBuiltinTemplatesAreDeployableDesigns`,
`TestSanitizeTemplateDesignClearsSecretsAtEveryDepth`,
`TestSanitizeTemplateDesignPassesInvalidJSONThrough`,
`TestTemplateSanitizerCoversEverySecretField`, `TestTemplateFilenameIsSafe`,
`TestValidTemplateDesignRejectsEmptyAndBroken`, `TestTemplateIsBuiltin`,
`TestKubeadmPagerPanicTemplateIsPlayable`; `stackfile_test.go`
`TestStackFileRoundTripsEveryTemplate`.

## Engines, node images and version catalogues

The two implementations of the Engine interface (Docker over its socket, Lima VMs over ssh) and the
router that sends each node to one of them; the images nodes run and how they are pulled or
built; and the per-architecture version catalogues every installable node resolves against.

### Docker engine

**Build**
- Client: standard-library HTTP over the Unix socket, no SDK and no docker CLI, unversioned API
  paths, host header `docker` (`NewDocker`, `do`). Errors carry Docker's JSON `message` and
  status as `docker <action>: <message> (<code>)`; the body is read before draining (`errBody`,
  `simple`).
- Socket: `DOCKER_SOCK`, else a `unix://` `DOCKER_HOST`, else the Docker CLI's current context
  (`DOCKER_CONTEXT` or `currentContext` in `~/.docker/config.json`; meta at
  `$DOCKER_CONFIG|~/.docker/contexts/meta/<sha256(name)>/meta.json`, `Endpoints.docker.Host`),
  else `/var/run/docker.sock` (`dockerSocket`, `dockerContextSocket`). `daemonSocket()` is the
  path as the daemon sees it (`dockerSocket()` on Linux, `/var/run/docker.sock` elsewhere), used
  for bind mounts into helper containers.
- Wiring at start: `docker.portGuard = app.guardPublish`, `lima.portGuard = app.guardPublish`,
  `docker.pullMissing = app.pullMissing`, then `reseedHostPorts`.
- `ContainerCreate`:
  - runs `portGuard` first, which rewrites every publish into a pinned `PublishMap`;
  - restart policy `unless-stopped`, or `no` with `NoRestart`;
  - privileged specs get `CgroupnsMode=host` plus bind `/sys/fs/cgroup:/sys/fs/cgroup:rw`, or
    `CgroupnsMode=private` with `CgroupnsPrivate`, and tmpfs `/run`, `/run/lock`; unprivileged
    specs get none of these;
  - `StopTimeout`: the spec's, else 120 s (`systemdStopTimeout`) for any `dbcanvas-systemd` or
    `dbcanvas-kubeadm` image (`systemdImageParts`), else Docker's default;
  - network: `NetworkMode`, endpoint `Aliases`, optional static `IPAMConfig.IPv4Address`; `Dns`,
    `DnsSearch`, `ExtraHosts`, extra `Binds`;
  - sizing: `NanoCpus = CPUs·1e9`; `Memory = MemorySwap = MemoryMB` MiB (no swap headroom);
  - disk: `BlkioDeviceReadBps/WriteBps` on the device from `throttleDeviceFor`; failing to resolve
    it fails the create;
  - ports: every publish bound to `CONTAINER_BIND_IP` (default `127.0.0.1`), TCP only;
  - `?platform=` when `Platform` is set;
  - a 404 "no such image" on an own image (`ownImage`) calls `pullMissing(ref)` and retries once;
  - a privileged amd64 image on an arm64 host (`emulatesAmd64`: Platform `linux/amd64` or the
    image name contains `-amd64-`) gets
    `/etc/systemd/system/systemd-journald.service.d/10-dbcanvas-emulation.conf`
    (`MemoryDenyWriteExecute=no`, empty `SystemCallFilter=` and `SystemCallArchitectures=`) before
    first boot; a failure is only logged.
- Start and Stop accept 204 and 304; Restart 204. Remove is `DELETE ?force=true&v=true` (named
  volumes survive).
- `EnsureImage` always pulls; on a pull failure it succeeds when any local copy exists.
  `ImageRemove` force-untags before a platform-pinned pull.
- `ListManaged`: every container whose name parses as `<instance>-<stackID>-…`
  (`stackIDFromInstanceName`) or as a K3D container of this instance (`k3dStackIDFromContainer`).
- `ContainerStats`: `stats?stream=false`; CPU% = Δcontainer/Δsystem × online CPUs × 100; memory
  used = usage − `inactive_file` (cgroup v2) or `cache` (v1); network summed over interfaces;
  block I/O from `io_service_bytes_recursive`.
- Exec: create (`AttachStdout/Stderr`, no TTY, optional `User`, `Env`) → `exec/<id>/start` → demux
  8-byte frame headers (type 2 = stderr) → `exec/<id>/json` `ExitCode`. A non-zero exit is
  `Code`, not an error. `ExecInput` and `HijackExec` open a raw Unix connection, send
  `POST /exec/<id>/start` with `Connection: Upgrade`, `Upgrade: tcp`, accept 101 or 200, skip the
  headers; `ExecInput` writes stdin then half-closes (`CloseWrite`) so the process sees EOF.
  `HijackExec` with a TTY carries raw pty bytes, not multiplexed.
- `CopyFile`: a one-entry tar with `ModTime: now`, PUT `/containers/<id>/archive?path=<dir>`.
- `NetworkEnsure`: an existing network is done. Otherwise pick a free /24 (`pickSubnet` within the
  configured range), create a bridge with `IPRange` = the lower half, `Gateway` = the first host
  and `AuxiliaryAddresses` = `vmAuxAddresses(subnet)` (the top 16 addresses of the lower half,
  keys `dbcanvas-vm-<i>`); on an "overlaps" error avoid that subnet and retry up to 10 times; the
  final failure wraps `errNoSubnet` and names `networkRange` in `~/.dbcanvas/config.yaml`.
- Docker-only methods: `CgroupVersion`, `ImagePull` (reads the stream to EOF; an `error` or
  `errorDetail` inside a 200 stream is an error), `ImageArch`, `ImageTag`, `RemoteImageExists`
  (GET `/distribution/<ref>/json`, checks `Platforms`), `ContainerState`, `ContainerByHostPort`,
  `pinnedHostPorts(prefix)`, `networkIPs`, `StreamExec`. `asDocker(e, id)` returns the Docker
  engine for container-only features, nil for a VM id.
- Platforms: `pullPlatform()` = `DOCKER_PLATFORM` else `linux/amd64`; `k8sPlatform()` =
  `K8S_PLATFORM` else `linux/amd64`; `k8sArch()` is its arch. `platformAMD64` pins amd64-only
  images.

**Decisions**
- No Docker SDK or CLI — because the binary stays one static standard-library build.
- `EnsureImage` always pulls — because `ImageExists` is platform-blind and a cached copy for the
  other platform makes `create?platform=` fail; the local fallback keeps air-gapped hosts working.
- `ImageRemove` before a platform-pinned pull — because with the containerd image store one tag can
  hold several platforms and a create without `platform` picks the host's.
- Ports bound to 127.0.0.1 by default — because exported database and admin ports must not reach
  the LAN unless asked.
- Systemd nodes stop with a 120 s timeout — because PXC waits 10 s before even starting shutdown
  and Docker's default 10 s kills members mid-shutdown.
- Kubernetes nodes use a private cgroup namespace — because under the host namespace
  `kubepods.slice` lands at the Docker host's root, escaping limits and outliving the container.
- Own /24 per stack outside Docker's default pools — because those pools hold about 31 networks
  per host and one /24 inside a pool makes Docker skip the whole /16.

**Pitfalls**
- Only privileged (systemd) specs get the cgroup bind and the `/run` tmpfs: an unprivileged image
  such as PMM (UID 1000) cannot create `/run/postgresql` under a root-owned `/run`.
- Read the error body before draining, or the cause is lost as "(500)".
- An image pull answers 200 even when it fails later; read the stream for `error`.
- `ImageExists` must not escape the `:` in the reference.
- `CopyFile` sets the current mtime, or bind's `rndc reload` skips the copied zone files.

**Check** `docker_netconnect_test.go` `TestNetworkCreateErrorCarriesDockersMessage`;
`subnets_test.go`; `imagepull_test.go` `TestSystemdNodesStopSlowly`; live:
`DOCKER_IT=1 go test ./app -run 'TestEnsureImageCrossPlatform|TestK3DPlatformAmbiguity|TestContainerCreateSizing|TestContainerCreateDiskLimits'`.

### Host ports

**Build**
- `guardPublish` turns `PublishPort`, `PublishPorts` and `PublishMap` into `PortMap`s and calls
  `pickHostPorts(owner = spec.Name)`.
- `pickHostPorts` runs under the global mutex `hostPortBook`:
  - the owner's own reservations are dropped from the held set and re-tested;
  - a fixed (non-`Auto`) port held by another owner → `errPortTaken` ("host port N is already in
    use by node X of stack Y — choose another export port");
  - a held `Auto` or 0 port → choose another;
  - candidates are bind-tested with `probePorts` at `bindIP()`, which holds every listener until
    done and picks random ports in `/proc/sys/net/ipv4/ip_local_port_range` (fallback
    32768–60999), up to 2000 tries, excluding reserved ports; an `Auto` port found taken is
    replaced and logged;
  - the result is saved with `SetHostPorts(owner, ports)`, which replaces the owner's rows.
- Owner is the container name, or `<container>#<what>` for side reservations (for example a K3D
  load balancer). `releaseNodePorts(stack, node)` deletes the owner and `owner#…`;
  `releaseStackPorts` deletes by stack prefix.
- `reseedHostPorts` at start rebuilds the book from `pinnedHostPorts(instancePrefix())` and
  `lima.pinnedPorts()`, keeping `#` reservations whose owner has no container.

**Contracts** table `host_ports(port INTEGER PRIMARY KEY, owner TEXT, created_at TEXT)` with an
index on owner.

**Decisions**
- DBCanvas picks and pins every host port — because Docker re-picks an empty `HostPort` on every
  start (the URL changes) and can hand a stopped node's port to another container.

**Pitfalls**
- A port reserved by the same owner is still bind-tested: a container of that name cannot exist at
  create time, so if the port is held, something else holds it.

**Check** `hostports_test.go` `TestProbePorts`, `TestPickHostPorts`, `TestHostPortsReleased`,
`TestDescribeOwner`, `TestDockerStartErrorKeepsMessage`.

### Node sizing and disk limits

**Build**
- Sizing from the design (`applyVMSize`): `cpus` clamped 1..64; `memoryGb` 1..256 → MiB;
  `deviceReadMbps`/`deviceWriteMbps` 1..16384 → ×2^20 B/s.
- The throttled device is the block device behind the daemon's `DockerRootDir` (`/info`). When that
  directory and `/sys/dev/block` are on this machine: stat it, map `st_dev` to its parent disk
  through `/sys/dev/block/<maj>:<min>/partition` and `../dev`, name from `uevent` `DEVNAME`.
  Otherwise (the daemon runs in a VM, as on macOS, or only its socket is reachable) the same lookup
  runs on the daemon's machine: `probeThrottleDevice` starts a privileged helper
  `<instance>-blkdev-<n>` from an image already local, with the root bound read-only at
  `/dockerroot`, and execs `throttleProbeScript`, which prints `<path> <major> <minor>`. A found
  device is cached per daemon (`throttleCache`); a failed lookup is not. Major 0 (overlay, tmpfs,
  btrfs) is an error; a failed lookup on the daemon's machine names the root directory.
- A user `devicePath` must be under `/dev/` and a block device (`S_IFBLK`, uses `Rdev`), checked
  here when the daemon's root is on this machine and by the same helper (`DEV=<path>`) when not;
  a path checked by the helper is cached.
- Containers DBCanvas did not create (K3D nodes) and runtime changes (Performance Sim conditions)
  use `ApplyDiskLimits[IOPS](image, ids, devPath, r, w[, wiops])`: a privileged helper
  `<instance>-iomax-<n>` from an image already local runs `sleep 300`; `cgroupIOMaxScript` is
  exec-ed with `IDS` and `LIMIT` (`<maj>:<min> rbps=… wbps=… riops=max wiops=…`, `max` clears),
  requires cgroup v2, finds `system.slice/docker-<id>.scope`, `docker/<id>` or searches, then
  writes and echoes `io.max`; the helper is removed on a detached 30 s context.

**Decisions**
- Disk limits only at create, on the Docker root device — because the update API silently drops
  blkio, a missing path fails the create and a non-block path silently throttles nothing.
- `io.max` written by a host-cgroupns helper — because a container cannot limit its own cgroupns
  root (EPERM) and k3d passes no blkio flags.

**Pitfalls**
- Disk rates have a floor of 1 MB/s: blk-throttle honours a few bytes per second literally and
  wedges the node.
- Helpers that run one-off commands idle on `sleep` and are driven by exec, because the default
  `unless-stopped` restart would relaunch an exiting command.
- The lookup script keeps to `sh` and `stat -c` formats that coreutils and busybox share: the
  helper image is whichever the caller has local (a node image, the Intranet image, k3s).

**Check** `blkio_test.go` `TestThrottleDeviceIsTheDaemonRootsOnly`, `TestParseProbedDevice`.

### Network conditions

**Build**
- Design node fields `netLatencyMs`, `netJitterMs`, `netLossPct`, `netRateMbit`, `netAllTraffic`.
- `clampNetem`: latency 0..1000 ms; jitter 0..500 and ≤ latency; loss 0..100; rate 0 or 1..10000
  Mbit. Ports from `netemPortsFor(type)` unless all traffic.
- Ports per type (shaping is offered only for these, `netemSupported`):

| Types | Ports |
|---|---|
| `pxc`, `mariadbgalera` | 3306, 4444, 4567, 4568 |
| `ps`, `mysql`, `innodb`, `mysqlce`, `mysqlcerepl`, `mysqlceinnodb`, `mariadb`, `mariadbrepl` | 3306 |
| `patroni` | 5432, 8008 |
| `pg`, `repmgr`, `pgstream`, `spock` | 5432 |
| `psm`, `psmdb`, `psmrs` | 27017 |
| `valkey`, `valkeycluster` | 6379, 16379, 26379 |
| `proxysql` | 3306, 5432, 6032, 6033, 6133 |
| `haproxy` | 3306, 5000, 5432 |
| `pgbouncer` | 5432, 6432 |

- `netemScript`, one `sh -c` exec with env `DEV, SPEC, RATE, NETEM, PORTS`: `modprobe sch_netem`
  best-effort; resolve `DEV` with `ip route get 1.1.1.1` when unset; `tc qdisc del root` first;
  an empty `SPEC` stops there (clears). Else htb root `1:` default 10, class `1:10` 10gbit, class
  `1:20` at `RATE` (10gbit without a cap), both `quantum 200000`; netem under `1:20`
  (`delay Xms [Yms distribution normal] [loss Z%]`); u32 filters on dport and sport for each port,
  or match-all prio 2 when `PORTS` is empty; prints `tc -s qdisc show`.
- `applyNetem` uses `eth0` for containers and `dbc0` for VMs.
- `reconcileNetem` runs as the deploy's last phase on every supported node, an empty spec included
  (it clears), and notifies `stack.netem`.
- `netemIssues`: negative → error; latency > 1000 → warning; jitter > latency → warning; jitter
  without latency → warning; loss ≥ 100 → info; all traffic → warning; unsupported type →
  warning; otherwise an info line from `describeNetem`.

**Decisions**
- tc scoped to the node's database and cluster ports — because shaping all traffic impairs DNS,
  LDAP and mirrors and can fail provisioning.
- Jitter capped at latency — because netem otherwise reorders packets, which TCP reads as loss.

**Pitfalls**
- The script tears down first, so applying twice does not stack two netem qdiscs.
- htb `quantum 200000` is set explicitly, or every deploy log carries a "quantum … is big"
  warning.

**Check** `netem_test.go` `TestClampNetem*`, `TestNetemArgsShape`,
`TestNetemPortsIncludeClusterTraffic`, `TestNetemEnvClearsWhenEmpty`, `TestNetemScriptIsIdempotent`,
`TestNetemIssues`.

### Lima engine and the engine router

**Build**
- Availability (`NewLima`): `limactl` and `ssh` on PATH, `limactl --version` ≥ 2.0.0
  (`limaMinVersion`), and a Lima home short enough that
  `len(home)+1+len("dbc-"+12 hex)+len("/serialv.sock") ≤ 100` (`limaHomeProblem`). Otherwise the
  engine is nil with a reason (`a.limaWhy`) that doctor and validation show. Home =
  `DBCANVAS_LIMA_HOME`, else `<data folder>/lima`; every limactl call sets `LIMA_HOME`.
- Instance id: `dbc-` + the first 12 hex of sha256(container name) (`limaInstanceName`).
  Metadata `<home>/<id>/dbcanvas.json` = `limaMeta{name, hostname, os, version, arch, network, ip,
  selinux, ports{guest:host}, bindIp}` (0600); lookups by name read it.
- Which nodes are VMs:
  - `nodeRuntime`: the node's `runtime`, else its frame's, else `docker`.
  - `vmCapableType`: `kubeadm` yes; other Kubernetes frames and `vnc` no; a type with a compose
    kind is capable unless the kind is `ImageOnly`; of the rest only `aio` and `linuxclient`
    (`vmPackageTypes`).
  - Enabled = capable and in `vmNodeTypes` or the `DBCANVAS_VM_PREVIEW` list. `vmNodeTypes`: pxc,
    ps, mysql, pg, patroni, psm, psmrs, psmdb, proxysql, orchestrator, haproxy, pgbouncer, repmgr,
    valkey, valkeycluster, mariadb, mariadbgalera, mariadbrepl, mysqlce, mysqlcerepl,
    mysqlceinnodb, innodb, spock, pgstream, openbao, sambaad, kubeadm, aio, linuxclient.
  - SELinux: the node's `selinux`, else the frame's, else `permissive` for aio, valkey,
    valkeycluster and `enforcing` for the rest (`vmSELinuxDefault`).
- `runtimeIssues` errors: runtime not `docker|vm`; selinux not `enforcing|permissive`; type not
  capable or not enabled; Lima unavailable (with the reason); OS/version without a Lima template;
  a GDB-enabled linuxclient as a VM; any VM without an Intranet in the design; QEMU missing for an
  arch (once per arch). Warning: disk limits on a VM node. `vmMemoryIssues` warns when this
  stack's not-running VMs (memoryGb or 2 GiB) plus other running DBCanvas VMs plus, on macOS,
  Docker's `MemTotal` exceed host memory.
- Templates (`limaTemplates`): oraclelinux 8/9/10, ubuntu 22.04/24.04, debian 12/13 →
  `template:<os>-<ver>`; override `DBCANVAS_LIMA_TEMPLATE_<OS>_<VER>` (dots and dashes → `_`,
  upper case).
- Create:
  - the image must be `[registry/]dbcanvas-systemd:<os>-<ver>-<arch>-…` or `dbcanvas-kubeadm:…`;
    `Platform` overrides the arch;
  - refuses when metadata exists; runs `portGuard`; forwards = `PublishMap`;
  - `limactl create --tty=false --name=<id> --arch=<x86_64|aarch64> --cpus=<n|2>
    --memory=<GiB|2> --set '.ssh.loadDotSSHPubKeys = false'`, plus `--plain` when there are no
    ports, else `--set '.mounts = [] | .containerd.system = false | .containerd.user = false |
    .portForwards = [{guestPort, hostPort, hostIP: bindIP}…, {guestPortRange:[1,65535],
    ignore:true}]'`; `--vm-type=qemu` when the arch differs from the host; template last
    (`limaCreateArgs`). Creates are serialized (`createMu`);
  - save metadata, `limactl start --tty=false --timeout=<10m native | 30m emulated> <id>`, then
    the preparation script (3 attempts, 3 s apart, 12 min each: `limaBaselineAttempt`). Any failure
    deletes the instance.
- Preparation (`limaPrepareScript`), in order: `hostnamectl set-hostname`; the OS baseline matching
  the container images (RHEL: `ip_resolve=4`, net-tools, openldap-clients, sysstat, git,
  iproute-tc, which, hostname, sudo, percona-release, `setup pt`, `enable tools release`,
  percona-toolkit; Debian: `/usr/sbin/policy-rc.d` exiting 101, the same tools, percona-release
  for `lsb_release -sc`); SELinux mode in `/etc/selinux/config` plus `setenforce`;
  `/etc/modules-load.d/dbcanvas-netem.conf` (`sch_netem`); the Kubeadm baseline when the image is
  `dbcanvas-kubeadm`, whose Ubuntu baseline leaves the database tooling out (containerd with
  `SystemdCgroup = true`, `/etc/crictl.yaml`, kubelet after containerd, overlay and br_netfilter,
  sysctls, swapoff); last, `limaBootOrder`.
- `limaBootOrder`: records `/etc/dbcanvas/base-units`; adds `dbcanvas-stack-link.service`
  (oneshot, waits up to 1800 s for an IPv4 on `dbc0`); a generator
  `/etc/systemd/system-generators/dbcanvas-stack-link` adds `Wants=`/`After=` that unit to every
  enabled service not in base-units and not a core unit (systemd-*, sshd*, ssh, dbus*, getty,
  cloud-*, NetworkManager*, lima-*, firewalld*, auditd*, chrony*, rsyslog*, cron*, dbcanvas-*), and
  `TimeoutStopSec=300` only where the unit's stop timeout is 0 or infinity.
- Lifecycle: Start is a no-op when running; Stop runs `limactl stop`; Restart = stop + start;
  Remove (only `dbc-` ids) runs `limactl delete --force` on a detached 5-minute context and removes
  the folder; `ContainerUpdate` is a no-op. State Running → `running`, Stopped → `exited`;
  `ListManaged` reports `missing` for metadata without an instance. Images, networks and volumes
  are no-ops (`ImageExists` true); `NetworkSubnet` errors; `HostArch` is this machine's arch;
  `HostResources` is zero.
- Commands: `ssh -F <home>/<id>/ssh.config -o BatchMode=yes -o ConnectTimeout=15
  -o ControlMaster=no -o ControlPath=none -o ServerAliveInterval=15 -o ServerAliveCountMax=4 lima-<id>
  '<remote>'`, remote = `sudo [-u <user>] env 'PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:
  /usr/bin:/sbin:/bin' <env…> <cmd…>`, each argument shell-quoted; user `""`, `0`, `root` = root.
  Exit 255 is an ssh failure (drops the cached config); other exits are `Code`. `CopyFile` =
  `mkdir -p && cat > && chmod` with stdin; `PutArchiveStream` = `tar -x -C`;
  `GetArchiveStream` = `tar -c -C <dir> -- <name>`. The parsed ssh config is cached and dropped on
  start, stop and remove.
- Terminal: an `x/crypto/ssh` client with Lima's identity; host key checked against
  `<home>/<id>/ssh.known_hosts` with `HostKeyAlgorithms` restricted to the pinned key types (RSA →
  rsa-sha2-512/256, ssh-rsa); PTY `xterm-256color` 24×80; exec id `lima-term-<id>-<base36 ns>`;
  resize via `WindowChange(h, w)`.
- Stats: one exec reading `/proc/stat`, `meminfo`, `net/dev`, `diskstats`; CPU% from the previous
  sample per id × CPU count; memory used = MemTotal − MemAvailable; network excludes `lo`; disk =
  whole disks (`sd*|vd*|xvd*|nvme*n*`) sectors × 512.
- VM networking:
  - Address: from the top 16 addresses of the lower half of the stack /24 (reserved as Docker
    auxiliary addresses), highest unused first, skipping Docker-assigned IPs, the gateway and
    other VMs; kept across redeploys while still in the subnet; stored in the metadata.
  - Link (`runVMLink`) needs the stack's running Intranet: install the embedded relay
    (`relayBin`, per arch) in the VM at `/usr/local/libexec/dbcanvas-relay`, start
    `dbcanvas-relay tun dbc0 vm <ip> <cidr>` over ssh and wait for `dbcanvas-relay-ok\n` on stderr
    (10 s); install the relay in the Intranet at `/tmp/.dbcanvas-relay` and run
    `tun dbcvm<last octet> router <ip>` through `StreamExec`; copy bytes both ways. When up: an
    `/etc/hosts` entry for the hostname, cloud-init `manage_etc_hosts: false` in
    `/etc/cloud/cloud.cfg.d/99-dbcanvas-hosts.cfg`, and the node's netem re-applied on `dbc0`. The relay
    runs the executables in `/etc/dbcanvas/tun-up.d` with `IFACE` and `IP` each time the interface comes
    up; a Kubeadm VM's `50-kubernetes-services` routes the Service range over `dbc0`.
  - Supervision: one link per VM (`a.vmLinks`); backoff 1 s doubling to 30 s, reset after a link
    lasting over a minute; the cached ssh config dropped on each retry.
  - Join on create (`joinVM`): address, link up within 2 min, then resolver: `systemd-resolved`
    disabled, NetworkManager `dns=none` in `/etc/NetworkManager/conf.d/90-dbcanvas-dns.conf`, a
    dhclient hook `make_resolv_conf() { :; }`, a plain `/etc/resolv.conf` with `search`,
    `nameserver` and `options ndots:1`; then the stack DNS is rebuilt.
- Engine selection: `a.eng(st)` is Docker without Lima; `anyEngine()` when the stack has no
  design loaded; an `engineRouter{vm: stackVMNames(st), selinux: stackVMSELinux(st)}` when any
  node is a VM; else Docker. `anyEngine()` is the router with no VM names (it only tells ids
  apart), or Docker without Lima. `intranetEngine()` is always Docker. The deploy injects its
  engine into the context (`withEngine`/`engCtx`). `isLimaID` (`dbc-` prefix) is the only
  discriminator; Lima terminal exec ids start `lima-term-`.
- Router: creating a VM name goes to Lima with the node's SELinux mode, then `joinVM`; a failure
  stops the link and removes the VM. Start starts the link first, then `limactl start`, then
  waits up to 2 min for the link. Stop and Remove stop the link first. `ContainerByName` tries the
  expected engine, then the other. Prefix lookups, published ports and `ListManaged` merge both.
- Resume at start (`resumeVMs`): running VMs with an IP get their link; stopped VMs with an IP whose
  deployment is running are started, two at a time, 20 min each (`vmsToResume`).

**Contracts**
- Env: `DBCANVAS_LIMA_HOME`, `DBCANVAS_LIMA_TEMPLATE_<OS>_<VER>`, `DBCANVAS_VM_PREVIEW`.
- Design fields `runtime` (`""|docker|vm`) and `selinux` (`""|enforcing|permissive`) on nodes and
  frames; a member without its own follows its frame.
- Files: `<home>/dbc-<12hex>/dbcanvas.json`, `ssh.config`, `ssh.known_hosts`; in the VM
  `/etc/dbcanvas/base-units`, `/etc/systemd/system/dbcanvas-stack-link.service`,
  `/etc/systemd/system-generators/dbcanvas-stack-link`, `/etc/modules-load.d/dbcanvas-netem.conf`,
  `/usr/local/libexec/dbcanvas-relay`. Interfaces `dbc0` (VM) and `dbcvm<octet>` (Intranet).
- `qemu-system-<x86_64|aarch64>` is required on Linux always and on macOS for the non-native arch.
- Make target `relaybin` builds `app/relaybin/dbcanvas-relay-linux-{amd64,arm64}.gz`, embedded
  with `//go:embed relaybin`.

**Decisions**
- Short hashed instance names — because Lima keeps Unix sockets in the instance folder and socket
  paths are limited to about 104 bytes.
- A Lima home separate from `~/.lima`, and Remove refuses non-`dbc-` ids — so the user's own
  instances are never touched.
- Plain mode, or explicit `--set` with every other port ignored — because a node publishes only
  what it asks for, as a container does.
- The user's `~/.ssh` keys are not loaded — because DBCanvas reaches VMs with Lima's key.
- VMs join the Docker stack network through a tun relay in the Intranet — because a VM cannot join
  a Docker bridge and nothing on the host (routes, firewall) may change.
- Node services wait for `dbc0` at boot — because the link comes up only after boot via ssh, and a
  database starting before the link finds no peers and no DNS.
- Only units installed after preparation are held back — because an OS unit held back
  (systemd-user-sessions) would block ssh logins and so the link itself.
- Stop timeouts bounded only when infinite — because the link dies early in shutdown and a service
  reaching for peers would hold the VM's shutdown forever.
- `sch_netem` loaded at boot — because Oracle Linux UEK refuses on-demand loading by tc.
- Each command makes its own ssh connection — because an ssh that became a ControlMaster would keep the
  command's pipes open, and the exec would never end.
- PATH passed explicitly — because sudo's `secure_path` omits `/usr/local/bin`, where provisioning
  links tools.
- Host key pinned and key types restricted — because the VM's ssh port is on 127.0.0.1, where
  another local user could listen while the VM is down.
- Only `dbcanvas-systemd`/`dbcanvas-kubeadm` images can become VMs — because the VM is rebuilt to
  that image's baseline from its OS, version and arch tag.
- Valkey and All in One default to SELinux permissive — because Valkey ships no policy and All in
  One uses ports and folders no policy knows.
- The Intranet always runs on Docker — because its bind forwards to Docker's embedded resolver
  127.0.0.11, which exists only in a container.

**Pitfalls**
- A stack loaded by id only (no design) must not be routed as all-Docker; it gets the
  id-discriminating router.
- The router starts the link before `limactl start` returns, because Lima reports started only
  after cloud-init, which waits for services, which wait for the link.
- Debian and Ubuntu VMs need `policy-rc.d` exiting 101 so packages do not start services at install.
- Baseline package lists match `images/rhel.Dockerfile` and `images/debian.Dockerfile`.
- Boot order is the last part of preparation, so containerd and other units installed by
  preparation are not held back.
- `/etc/hosts` maps the hostname to the stack IP, else it resolves to link-local addresses;
  cloud-init must not rewrite it.
- Netem on a VM targets `dbc0` and is re-applied every time the link is recreated.
- A GDB-enabled Linux Client cannot be a VM: it bind-mounts the core from the Docker host.
- CentOS 7 has no template; validation refuses it rather than failing at `limactl create`.
- Teardown finds a node's VM after its runtime changed, because `ContainerByName` checks both
  engines.
- Read the Intranet's files through Docker even when the calling node is a VM (`readIntranetFile`).

**Check** `engine_router_test.go` `TestEngineChoice`, `TestVMsOptional`, `TestVMNodeIDs`,
`TestRuntimeIssues`, `TestComposeRuntime`, `TestVMSELinuxModes`, `TestKubeadmHasVM`,
`TestVMDiskLimitsWarned`, `TestVMNeedsQEMU`, `TestGDBClientNotAVM`, `TestVMNeedsALimaTemplate`;
`lima_test.go` `TestSystemdImageParts`, `TestLimaInstanceName`, `TestLimaHomeProblem`,
`TestParseLimaVersion`, `TestLimaCreateArgs`, `TestLimaForwards`, `TestLimaTemplateOverride`,
`TestParseLimaList`, `TestParseLimaSSHConfig`, `TestLimaRemoteCommand`,
`TestLimaBaselineMatchesImages`, `TestLimaPrepareOrder`, `TestLimaPublishedPorts`;
`lima_ssh_test.go` `TestLimaSSHChecksHostKey`; `lima_stats_test.go` `TestParseLimaStats`;
`vmnet_test.go` `TestVMAddresses`, `TestVMsToResume`; `vmbudget_test.go` `TestVMBudgetIssue`;
live `lima_it_test.go` `TestLimaEngineLive` (`LIMA_IT=1 go test ./app -run TestLimaEngineLive`).

### Node images and pulling

**Build**
- Every image DBCanvas builds carries the release tag `v<VERSION>` (`imageRelease()`). Names, which
  the code and the scripts must spell alike:
  - OS bases `dbcanvas-systemd:<os>-<ver>-<arch>-v<VER>` for oraclelinux 8/9/10, ubuntu
    22.04/24.04, debian 12/13 (`pxcImage`).
  - `dbcanvas-intranet:oraclelinux-9-<arch>-v<VER>` (`intranetImage`) and
    `dbcanvas-vnc:ubuntu-24.04-<arch>-v<VER>` (`vncImage`), baked FROM the matching base
    (`images/service.sh build_service`).
  - `dbcanvas-k8scollector:debian-12-<arch>-v<VER>`, multi-stage from
    `golang:1.27-bookworm` (`--platform=$BUILDPLATFORM`) to `debian:12-slim`.
  - `dbcanvas-kubeadm:ubuntu-24.04-<k8sArch>-v<VER>`, FROM `ubuntu:24.04`, built for
    `K8S_PLATFORM`.
  - Demo apps `dbcanvas-{stocksim,perfsim,pagerpanic,clustercadet}:v<VER>` (what the app
    deploys) plus `:v<VER>-<arch>` (`images/apps.sh build_app`).
- Base Dockerfiles (`images/rhel.Dockerfile`, `images/debian.Dockerfile`): `ARG BASE_IMAGE`;
  `ENV container=docker`; systemd, net-tools, LDAP client, sysstat, git, iproute(-tc), sudo,
  percona-release, `percona-release setup pt`, percona-toolkit; RHEL adds `ip_resolve=4` in
  `dnf.conf`; sysinit and multi-user wants trimmed (systemd-tmpfiles-setup kept);
  `STOPSIGNAL SIGRTMIN+3`; `VOLUME ["/sys/fs/cgroup"]`; `CMD /usr/sbin/init` (RHEL) or
  `/sbin/init` (Debian).
- Kubeadm image: no `/sys/fs/cgroup` volume, `VOLUME /var/lib/containerd`,
  `ENTRYPOINT /usr/local/sbin/dbcanvas-node-init`, `STOPSIGNAL SIGRTMIN+3`.
- `make images`: `images/build.sh` (bases for one platform; failures tolerated, successes
  recorded), then `images/service.sh all`, then `images/apps.sh`; later failures reported, not
  fatal. `build.sh` writes `images.yaml` keeping the other platform's entries.
- `images/apps.sh` builds `--platform $PLATFORM -t <plain>-<arch>`, stages `LICENSE` and the
  third-party licence script into `<app>/.dbcanvas-build` for the build, and moves the plain tag
  only when `PLATFORM` is the Docker host's.
- `make adopt-images` (`images/adopt.sh`) tags the newest build of an older release of each image with the
  current release and rewrites `images.yaml`; `adoptableImageHints` adds that advice to a
  missing-image error when such a build exists.
- `scripts/registry.sh` pull: demo apps by `-<arch>` tag first, then plain; arch verified with
  `docker image inspect`; tagged with the local name; `images.yaml` rewritten only if a base was
  pulled; `ONLY=<regex>` filters; `list` prints the names.
- In-app pull (`imagepull.go`):
  - only own images (`dbcanvas-…:…`, no `/`) are pulled, from `IMAGE_REGISTRY` (`off` or `none`
    disables);
  - sources (`pullSources`): a tag naming an arch → `<reg>/<repo>:<tag>` for `linux/<arch>`; else
    `<tag>-<hostarch>`, then `<tag>`;
  - after the pull `ImageArch` must equal the asked arch, then `ImageTag` to the local name (plus
    `-<arch>` for apps);
  - one shared pull per reference (`imagePulls`) on its own 30-minute context;
  - triggered by the `ContainerCreate` 404 hook (`pullMissing`) and by `ensureImage` in
    provisioners that check first (Docker only);
  - validation (`pullableImageIssues`): a missing own image is a warning "the deploy pulls it from
    <src>" when `RemoteImageExists` finds it (cached 10 min, failures 1 min), else the error plus
    the registry's reason.
- In-app build (`extraimages.go`): `extraImageCatalog()` = intranet, vnc, k8scollector (platform
  `linux/<platformArch>`), kubeadm (`k8sPlatform()`) buildable; stocksim listed,
  not buildable. A build reads the Dockerfile from `DBCANVAS_IMAGES_DIR` (the bundle), else
  `images/` or `../images`; requires the base image locally for baked images (`BASE_IMAGE`);
  pulls `docker:cli`; creates helper `<instance>-imagebuild-<id>-<n>` with
  `daemonSocket():/var/run/docker.sock`, `NoRestart`, `sleep` timeout+60; writes the Dockerfile
  into `/ctx` by a base64 exec; runs `docker build --progress plain --platform <p> -t <tag>
  [--build-arg …] .`; keeps the last 200 log lines; verifies the tag; 30-minute timeout; state in
  memory per id.

**Contracts**
- `GET /api/images` (list with `present`, `build`); `POST /api/images/{id}/build` (admin; 202
  started, 200 `{present:true}` if present, 409 already building, 400 not buildable, 404 unknown).
- Env `IMAGE_REGISTRY` (config `imageRegistry`, default `ghcr.io/jaimesicam`), `DOCKER_PLATFORM`,
  `K8S_PLATFORM`, `DBCANVAS_IMAGES_DIR`.
- Make: `images`, `intranet-image`, `vnc-image`, `k8scollector-image`, `kubeadm-image`,
  `stocksim-image`, `perfsim-image`, `pagerpanic-image`, `clustercadet-image`,
  `pull-images`, `adopt-images`, `relaybin`. A missing-image message names `make <name>-image`, or
  `make images` for a systemd base (`imageMakeTarget`).

**Decisions**
- Intranet and VNC prebaked — because installing their packages at deploy costs one to two minutes
  per node.
- In-app builds run `docker build` in a `docker:cli` container, not the API `/build` — because the
  classic builder lacks `$BUILDPLATFORM`/`$TARGETARCH` and fails BuildKit Dockerfiles.
- The Dockerfile reaches the helper by exec, not a bind mount — because the app cannot know its
  files' path on the Docker host.
- Demo apps pulled by their arch tag — because with the containerd store a multi-arch index lets a
  platform-less create pick a host-arch variant whose layers were never pulled.
- The Kubeadm image has no `/sys/fs/cgroup` volume — because it hides the private-cgroupns mount
  and kubeadm preflight then sees cgroup v1.

**Pitfalls**
- A pulled image's architecture is checked; a mis-pushed tag would otherwise run emulated or, for
  Kubeadm, not at all.
- Building the other architecture must not move the plain demo-app tags the local installation
  runs.
- Writers of `images.yaml` keep the other platform's entries.

**Check** `bighole_ref_test.go` `TestExtraImageCatalogAgreesWithTheScripts`,
`TestMakeImagesBuildsEveryImage`; `doctor_test.go` `TestRegistryAppsMatchBuild`,
`TestRegistryMatrixMatchesBuild`, `TestRegistryKubeadmOneArchitecturePerRun`; `imagepull_test.go`
`TestPullSourcesFollowTheRegistryNames`, `TestCreatePullsAMissingImage`, `TestAFailedPullSaysWhy`,
`TestAPullOfTheWrongArchitectureIsRefused`, `TestConcurrentNeedsShareOnePull`,
`TestValidateSaysWhatTheDeployWillPull`, `TestPullingCanBeTurnedOff`; `platform_test.go`
`TestNodeImagesFollowThePlatform`, `TestPrebakedImagesFollowThePlatform`;
`bash scripts/registry.sh list`.

### Version catalogues and platforms

**Build**
- Two generated files: `images.yaml` (what was built or pulled; not tracked in git) and the
  per-platform catalogues `versions.yaml` (amd64) and `versions-arm64.yaml` (arm64), committed,
  which list what installs on each image plus top-level catalogues.
- Catalogue lookup (`versionsFilePathFor`): `VERSIONS_FILE` (its folder holds both files; nothing
  else is read), else `<data>/<name>` (`dataDirFile`, honouring `DBCANVAS_DATA`), `./<name>`,
  `../<name>`, else the embedded copy (`embedded:<name>`, `//go:embed catalog`; `make catalog`
  copies both files into `app/catalog`). arm64 never falls back to `versions.yaml`. `images.yaml`
  lookup: `IMAGES_FILE`, `~/.dbcanvas/images.yaml`, `./images.yaml`, `../images.yaml`, then the
  catalogue.
- Parsing is hand-written line and indent based, no YAML dependency:
  - `loadTagCatalog(section)` for `pmm:`, `k3s:`, `kubernetes:` (repository, default_tag, latest,
    versions) with fallbacks: pmm `percona/pmm-server` tag `3`; k3s `rancher/k3s` latest
    `v1.33.13-k3s1`; kubernetes `pkgs.k8s.io/core:/stable` `v1.37.2`.
  - `loadVersionSection` for `operators:`, `charts:`, `chart_images:`.
  - `parseImageCatalog(path, section)`: `images:` entries with os, version, arch, platform and
    per-product maps `<section>: "<major>": [versions]`. Per-product sections drop Debian images
    (`productOSFamily`); the generic list keeps them.
  - `loadPDPSCatalog`: top-level `pdps:`.
- Product sections: percona_server, percona_xtradb_cluster, proxysql, upstream_proxysql,
  percona_server_mongodb, mongodb_community, percona_postgresql, pgdg_postgresql, percona_valkey,
  percona_orchestrator, percona_haproxy, pgdg_haproxy, mariadb, mysql_community, spock. Top level:
  images_generated_at, versions_generated_at, images, pmm, pdps, operators, charts, chart_images,
  k3s, kubernetes.
- Arch of entries: `catalogEntries` reads both files; an entry without arch takes the file's; one
  naming the other arch is dropped. `loadImageList` = `images.yaml` entries plus catalogue entries
  for archs `images.yaml` does not cover. `forArch(imgs, arch)` filters by `archOr(arch)`; requests
  pass `?arch=amd64|arm64`.
- Resolution: `resolveK3SVersion` (`""`/latest → latest; unknown refused);
  `resolveOperatorVersion` (unknown product or tag refused; `""` → latest); `resolveChartVersion`
  accepts anything when the chart is absent or has no versions; `validPMMTag` allows `""`, the
  default tag, `latest` or a listed version. `upstreamVersionIssues` checks MariaDB and MySQL CE
  series and versions per image, with a warning to run `dbcanvas versions update` when there is no
  catalogue.
- `make versions` (`images/versions.sh`) probes each `images.yaml` entry of `DOCKER_PLATFORM` in a
  throwaway container (dnf/apt queries per product), plus Docker Hub tags (pmm `^3.x.y$`, k3s
  stable), operator registries, Helm chart indexes, CNPG and Crunchy images and pkgs.k8s.io;
  `ONLY=percona|upstream|haproxy` re-probes groups and carries the rest; the first arm64 run seeds
  arch-independent sections from `versions.yaml`. It runs for hours and no other target runs it.
- Platforms:
  - `archOr(a)` = `a` when amd64 or arm64, else `platformArch()` (the arch of `DOCKER_PLATFORM`,
    default the Docker host's arch, set by `detectPlatforms` at service start). `nodePlatform(n)` =
    `linux/` + `archOr(n.Arch)`.
  - `effectiveArch(type, arch, frameArch)`: Kubernetes frames → `k8sArch()`; amd64-only types
    (`pmm2`, `mclusteradmin`) → amd64; members → frame arch; else `archOr(arch)`.
  - `archIssues`: arch not amd64/arm64 → error; Kubernetes frame arch ≠ `k8sArch` → error; member
    arch differing from its frame → warning (ignored); amd64-only type as arm64 → error; arch other
    than the host's → info (emulated, waits ×3). PMM's arch is checked separately.
  - `packageArchIssues`: orchestrator on Debian/Ubuntu arm64 → error.
  - `platformFollower`/`stampPlatform`: a stack-wide platform sets `arch` only on nodes and frames
    without one that install from the catalogue (not amd64-only, Kubernetes, `vnc` or `ImageOnly`
    kinds); members are skipped.
  - `waitScale` = 3 for amd64 on an arm64 host (`emulationWaitScale`), applied to fixed waits.

**Contracts**
- GET endpoints (authenticated): `/api/catalog/pmm`, `pxc`, `proxysql`
  (`?source=upstream-admin|upstream-native`), `haproxy` (`?source=percona|pgdg`, else 400),
  `valkey`, `ps`, `orchestrator`, `mariadb`, `mysqlce`, `psmdb` (`?distribution=community`),
  `ppg` (`?distribution=pgdg`; `components`), `spock`, `pmm2`, `repository`, `images` (`images`,
  `arch`, `platform`, `eol`), `mysql-features`, `pdps` (`repos`), `operators` (products,
  `chart:<name>`, `image:<name>`), `k3s`, `kubernetes`. Image-list responses
  `{images:[{os, osVersion, arch, platform, versions}], arch}`.
- `images.yaml` entry: `os, version, platform, arch, tag, base, built_at`; header `generated_at`,
  `image_prefix: dbcanvas-systemd`.
- Env `VERSIONS_FILE`, `IMAGES_FILE`, `DOCKER_PLATFORM`, `K8S_PLATFORM`; Make `versions`, `catalog`.

**Decisions**
- `images.yaml` and the catalogues are separate files — because rebuilding images is routine while
  re-probing takes hours.
- One catalogue per architecture — because repositories differ by arch; an arm64 install never
  offers versions without arm64 packages.
- The catalogue is embedded and downloads are opt-in — because the single binary has no repository
  files and must not fetch on its own.
- Chart versions accepted without a catalogue — because helm resolves empty or latest itself and
  fails loudly on a bad pin.
- Kubernetes nodes always native — because under emulation containerd cannot create a pod sandbox
  ("seccomp is not supported").
- Support nodes stay on the host arch under a stack-wide platform — because they are fast there and
  install nothing from the catalogue.
- Debian images exist only for the Linux Client — so per-product catalogues omit them.

**Pitfalls**
- amd64-only images are pulled with `platform=linux/amd64`, or the daemon on Apple Silicon looks
  for arm64 and mis-resolves the BuildKit `unknown/unknown` attestation manifest.
- `K8S_PLATFORM` matches `resolve_k8s_platform` in `images/platform.sh`, and `versions_file`
  matches `versionsFilePathFor`.
- A blank chart version is trimmed, or it matches nothing and falls through to a hard-coded
  fallback.

**Check** `platform_test.go` `TestArchOrFollowsTheInstallationPlatform`,
`TestVersionsFileFollowsThePlatform`, `TestImageListIsThisPlatformsOnly`; `platforms_test.go`
`TestHostArchName`, `TestArchIssues`, `TestComposeLeavesArchOnAutomatic`,
`TestPackageArchIssues`, `TestMemberArchIgnoredSaid`; `catalogembed_test.go`
`TestEmbeddedCatalogIsReadWithoutAFile`; `doctor_test.go` `TestVersionsGeneratedAt`.

## Deploying

Turning a saved design into running nodes, and back: the deploy request and the order it builds
in, the contract every provisioner follows, the preview of what a deploy will do, cluster joins,
the repair of containers that vanished, configuration drift, teardown, expiry and redeploy. The
deployment states, the run scope and the progress record are already built; this area gives them
their rules.

### Deploy request

**Build**
- "Built" = the deployment row has a container id and is `running` or `stopped` (`deployBuilt`). A
  deploy leaves built nodes alone; stopped nodes are not rebuilt because their container holds the
  data.
- `POST /api/stacks/{id}/deploy` (`handleDeployStack`), in order:
  1. Owner check; denied node types for the token → 403 (`tokenDesignRefusal`).
  2. `validateStack`; any `error` → 400 `{ok:false, issues}`.
  3. An expired stack is renewed (`renewExpiredStack`): its lifetime restarts from now with its own
     TTL (unknown TTL → 30d), status `draft`, the expiry warning cleared, a timeline event.
  4. Stack event `deploying`.
  5. The first deploy stamps `backend = docker`, kept for the stack's life.
  6. `beginDeploy`: one run per stack (`App.deploys`); a second → 409 "a deployment is already in
     progress for this stack".
  7. `NetworkEnsure(networkName(id))` on each stack engine; failure → `abortDeploy` and 500.
  8. List deployments, then `reconcileVanished`.
  9. Remove the resources of deployments whose node left the design (`removeNodeResources`), then
     rebuild DNS if anything was removed.
  10. Standalone nodes (`FrameID == ""`): skip built ones; otherwise dispatch on `n.Type` to its
      provisioner. Exception: a running `aio` node re-enters when `aioNeedsRedeploy` finds a
      planned instance not yet ready (additions only).
  11. Seed the replication barrier with the fresh members of frames in `barrierFrames` (`pxc`,
      `mysql`, `mariadbrepl`, `mysqlcerepl`) only when the frame has no built member
      (`setDeployBarrier`).
  12. Frames of kinds pxc, proxysql, mysql, innodb, mariadbrepl, mariadbgalera, mysqlcerepl,
      mysqlceinnodb, psmdb, psmrs, patroni, repmgr, pgstream, spock, valkeycluster, k3d, kubeadm.
      Members = nodes with that `frameId` and the frame's type. `frameSplit` → built and fresh. No
      fresh → skip. Built > 0 and the kind is not in `rebuildOnJoin` (`proxysql`) →
      `joinFrame(fresh)`; otherwise the frame provisioner builds the whole cluster.
  13. Post-phases, each a goroutine on the run context: cross-cluster replication, K3D
      replication, Patroni standbys, K3D PostgreSQL standbys, `reconcileNetem` (after replication),
      `reconcileDBFileTools`.
  14. Status `deployed`; notify `stack.deploying` "Deployment started"; timeline event `deploy`.
  15. `finishDeploy`; answer 202 `{deployments, ttl, expiresAt}`.
- Outcome: when every row settles (none `pending`/`provisioning`, no `running` row still
  `configuring`; polled every 5 s up to 3 h) the server notifies `stack.deployfailed` "Deployment
  failed" ("<name>: k of n nodes failed: <labels>.") or `stack.deployed` "Deployment complete"
  ("<name>: n nodes running[, m stopped]."), plus a timeline event. It stops silently when a new
  run starts, the stack is gone, or there are no rows.
- Restart recovery: `failInterruptedDeployments` runs at startup before serving and turns every
  `pending`/`provisioning` row into `error`, phase `failed`, message "interrupted: the DBCanvas
  server restarted while this node was provisioning — deploy again to finish it".
- `deployTimeout()`: `DEPLOYMENT_TIMEOUT` as integer minutes or a Go duration, default 60m
  (setting `deploymentTimeout`). It bounds dependency and barrier waits.
- Web: Deploy saves and validates, and on a stack with deployments shows the preview before
  posting; it polls `GET /api/stacks/{id}` every 3 s; a running node with `progress.configuring`
  shows "Still configuring — <phase>"; the pending-changes count comes from the preview.
- CLI `dbcanvas up --wait` polls every 3 s until no node is outside running/error (running and
  configuring counts as not done); `stackState` shows `deploying` for a deployed stack whose nodes
  are not all running.

**Contracts**
- `POST /api/stacks/{id}/deploy` → 202 `{deployments, ttl, expiresAt}`; 400 `{ok:false, issues}`;
  403; 409; 500.
- `GET /api/stacks/{id}` → the stack with `deployments[]`, each with its `progress`.
- Notifications `stack.deploying`, `stack.deployed`, `stack.deployfailed`, `node.error`.

**Decisions**
- One run per stack — because two provisioner sets would race on the same containers.
- Outcome reported on settle, not when goroutines return — because a node can keep configuring
  after its provisioner returns.
- Netem applied last — because a lossy link during Galera SST fails the cluster.
- Barrier only for clusters built from scratch — because built members would never arrive and
  every MySQL-family cluster would wait the whole timeout.
- Backend recorded at first deploy — so redeploy and teardown never switch engines.
- An expired stack is renewed before building — because the reaper would tear the new build
  straight down.

**Pitfalls**
- A server restart leaves rows `provisioning` forever unless `failInterruptedDeployments` runs at
  startup.

**Check** `deploydone_test.go` `TestDeployOutcome`, `TestFinishDeployReportsTheEnd`,
`TestDeployOutcomeOnTimeline`; `deploywait_test.go` `TestFailInterruptedDeployments`;
`stackexpired_test.go` `TestDeployingAnExpiredStackStartsItsLifetimeOver`; `aio_test.go`
`TestAIONeedsRedeployOnlyWhenInstancesAdded`.

### Provisioner contract

**Build**
- A provisioner synchronously upserts its row as `pending` with Config and Secrets, calls
  `deployScope`, then starts a goroutine that: sets `provisioning`, waits for its dependencies,
  removes any existing container of the same name, creates and starts the container, waits for
  systemd, runs its steps, and sets `running`. Secrets are taken from an existing row so
  credentials stay stable across redeploys.
- `runStep`: `bash -c script` through the engine's Exec, up to 10 attempts 2 s apart, checking the
  context before each and selecting on `ctx.Done`; logs "attempt n/10 failed: <last 160 chars>".
- `pxcProg` wraps progress: `phase(name, pct)`, `logln`, `fail`. `fail` sets phase `failed`, the
  message and state `error`, and notifies `node.error` "Node deployment failed". With `relay` set
  (a running member acting for a joiner) lines go to the joiner's log and nothing is written on the
  member. The log keeps the last 200 lines.
- Configuring marker: after a node is `running`, work that continues on it (operator building
  pods, replica seeding) sets `configuring`/`configPhase` (`setConfiguring`), cleared on every
  path (`clearConfiguring`; `clearConfiguringIf` clears only its own phase). `editProgress` is a
  read-modify-write.
- Dependencies: the Intranet builds first. Every other node waits in `waitIntranet`: poll every
  3 s until the Intranet row is `running` with a container IP on the stack network; fail at once
  if the Intranet is `error`; bounded by `deployTimeout()`. A node waiting on a failed dependency
  fails with that dependency's reason.
- Barrier: participants arrive once their server is up, credentials set and binlog/GTID reset;
  each frame provisioner defers `arrive` for all its members, so a failure never holds others; a
  wait returns at the timeout.
- Partial failure: every node and frame runs in its own goroutine; one failing does not stop the
  others.
- Cancellation: `deployScope` adds to the run's WaitGroup and returns a context carrying the
  engine; with no run registered it returns Background (management actions); with a cancelled run
  it returns the cancelled context without adding. `fail` only logs when the run is cancelled.
  `cancelDeploy` cancels and waits up to 45 s. `finishDeploy` waits for the WaitGroup, releases
  the run and, when not cancelled, starts the outcome report.

**Decisions**
- `deployScope` is called before `go` — because a WaitGroup `Add` after `finishDeploy`'s `Wait`
  would race.
- Failures of a cancelled run are not written — because they would land on the next deploy's rows
  and wedge nodes in error.

**Pitfalls**
- A provisioner that sleeps with `time.Sleep` or ignores the context retries into a destroyed
  container; use `runStep` and select on `ctx.Done`.
- Not removing a same-named container first makes `ContainerCreate` collide on redeploy.
- A frame provisioner that does not defer `arrive` for every member stalls replication for the
  whole deploy timeout.
- The configuring marker is cleared on error paths too, or the card spins forever.

**Check** `deploywait_test.go` `TestWaitProxySQLRunningFailsWhenEveryMemberFailed`,
`TestWaitProxySQLRunningWaitsWhileAMemberMayStillComeUp`,
`TestWaitMySQLFamilyFrameFailsWhenPrimaryFailed`.

### Preview and joins

**Build**
- `GET /api/stacks/{id}/deploy/preview` (`previewDeploy`) runs `reconcileVanished` first and
  answers lists, each sorted by cluster and label: `remove` (rows not in the design), `create`
  (never deployed), `recreate` (row not built: error or pending), `rebuild` (built members of a
  cluster rebuilt whole: `rebuildOnJoin` kinds with fresh members), `join` (fresh members of a
  running join-capable cluster), `refused` (the `joinRefused` text) and `unchanged` (a count).
  `previewFrameTypes` must equal the deploy's frame switch.
- Join-capable kinds (`joinKinds`): mysql, pxc, psmrs, patroni, repmgr, pgstream, innodb,
  mysqlcerepl, mysqlceinnodb, mariadbrepl, mariadbgalera, kubeadm. A new member copies data from
  the running primary (`joinPrimary`); built members are not restarted. Other kinds (psmdb
  sharded, spock, valkeycluster, k3d) refuse: validation reports `joinRefused` and `joinFrame`
  marks each fresh member `error` with that message.

**Contracts** preview → `{remove, create, recreate, rebuild, join, refused[], unchanged}`; item
`{nodeId, label, type, state?, cluster?, why}`.

**Decisions**
- Clusters join new members instead of rebuilding — because a rebuild recreates running members
  and loses their data; ProxySQL still rebuilds because it holds only configuration DBCanvas wrote.

**Check** `deploypreview_test.go` `TestPreviewDeploy`, `TestStoppedIsNotRebuilt`; `join_test.go`
`TestFrameSplitAndRefusal`.

### Vanished containers and configuration drift

**Build**
- `reconcileVanished`, called by deploy and preview: for each built row whose node is in the design
  and runs on Docker, look the container up by its DBCanvas name. Not found but the recorded id
  still exists (K3D's own names) → keep. Definitively gone → container id `""` and state `error`,
  so the deploy rebuilds it. Found with a different id → record the new id. Daemon errors change
  nothing; VM nodes are skipped.
- `GET /api/stacks/{id}/nodes/{nid}/config-drift` (`handleConfigDrift`): members = nodes of the
  same frame and type, excluding role `mongos`; 409 when the node is not in a cluster or has fewer
  than 2 members. All members are asked in parallel with a 30 s timeout (`memberSettings`):
  - MySQL/MariaDB: `performance_schema.global_variables` as `JSON_OBJECTAGG`, falling back to
    `information_schema.GLOBAL_VARIABLES` (lowercased);
  - PostgreSQL: `pg_settings` as `json_object_agg`;
  - MongoDB: `getParameter: "*"` (drops `ok`, `$`-keys, `operationTime`);
  - Valkey: `CONFIG GET *` with `REDISCLI_AUTH`.
  A member's own short host name and FQDN inside values are replaced by `<host>`.
- `compareSettings`: skips `driftIgnore` names (identity and transient settings); a missing key
  reads "(not set)"; a row is reported only when at least 2 members answered and values differ.
  Names in `driftByRole` (read_only, super_read_only, rpl_semi_sync_*_enabled, offline_mode,
  event_scheduler, default_transaction_read_only, group_replication_single_primary_mode,
  replica-read-only, slave-read-only, hot_standby) are marked `expected`. Unexpected rows first,
  then by name.
- `collapsePlugins`: 3 or more rows sharing a name prefix before `_` and the same set of
  "(not set)" members fold into one row "<prefix>_* (n settings — a plugin or component loaded on
  some members only)" with values set / (not set).

**Contracts** drift → `{members:[{nodeId, label, error?, count}], diffs:[{name,
values:{nodeId: value}, expected?}]}`.

**Decisions**
- Vanished containers become `error`, not removed — because a redeploy then rebuilds them and the
  preview shows it.
- Only a definite "not found" counts — because an unreachable daemon would otherwise mark every
  node failed.
- Drift ignores identity settings and replaces own host names — because those always differ per
  member.

**Pitfalls**
- K3D node containers do not carry the DBCanvas name; checking only by name marks them vanished.

**Check** `drift_test.go` `TestCompareSettings`, `TestCollapsePlugins`.

### Teardown, expiry and redeploy

**Build**
- `removeNodeResources`: undo Performance Sim conditions and its Kubernetes Services, restore
  Pager Panic faults; on each stack engine remove the container (Docker `force=true&v=true`) and
  the named volumes `<instance>pmm-<id>-<node>`, `<instance>pmm2-<id>-<node>`,
  `<instance>repo-<id>-<node>`; delete the deployment row.
- `cleanupRemovedNodes` (used when a saved design drops nodes) runs `removeNodeResources` in the
  background for each row not in the new design, rebuilds DNS and notifies `node.removed`. Deploy
  repeats this for anything left over.
- `teardownStack`: no-op without Docker; `cancelDeploy` (waits ≤ 45 s); forget gdb sessions;
  notify `stack.destroyed` "Stack destroyed"; remove K3D clusters first; `removeNodeResources` for
  every row; sweep containers by prefix `<instance>-<id>-` and remove the network on each engine.
- `POST /api/stacks/{id}/destroy`: `teardownStack`, status `draft`, event `destroyed`, answers
  `{status:"draft", deployments:[]}`. The design is kept; credentials, certificates and directory
  users go with the rows.
- Reaper (`startReaper`, started after `failInterruptedDeployments`): runs at startup and every
  60 s. Stacks past `expiresAt` and not `expired` (`ListExpiredStacks`) are torn down, set
  `expired`, event `expired`. Stacks expiring within 15 minutes are notified once
  (`stack.expiring`, `expiryWarned`). Hourly `PurgeStackTombstones`.
- Redeploying a deployed stack removes deleted nodes, builds never-built and failed nodes, joins new
  cluster members, rebuilds ProxySQL frames with new members, leaves built nodes as they are
  (option changes on running nodes are not applied), re-enters All in One nodes with new
  instances, and re-runs the post-phases (cross-cluster channels created and pruned, standbys,
  netem, file tools). Deploying an expired stack renews it; extending one is refused.

**Contracts** `POST /api/stacks/{id}/destroy`; notifications `node.removed`, `stack.destroyed`,
`stack.expiring`; CLI `dbcanvas down`, `dbcanvas rm`.

**Decisions**
- Teardown cancels and waits before removing — because late provisioner writes would recreate rows
  on the next deploy.
- Teardown sweeps by name prefix — because a provisioner cancelled between create and recording
  the id leaves an untracked container whose name collides later.
- K3D clusters are removed first — because their containers are named `k3d-<cluster>-*`, outside
  the prefix sweep.
- Removed canvas nodes are torn down on save — so the canvas and the containers match at once.

**Pitfalls**
- Deleting a row without removing the PMM, PMM 2 and Repository named volumes leaks data volumes.
- Performance Sim and Pager Panic leave faults on other nodes unless cleared before removal.
- Expiry goes through `teardownStack`, so it also sends "Stack destroyed".

**Check** `stacks_test.go` `TestReaperExpiresPastStacks`, `TestExpiryForTTL`;
`tokenlimit_extra_test.go` `TestTokenMaxTTL`.

## The Intranet

The one node every stack needs: its DNS authority, certificate authority, OpenLDAP directory, mail
server with webmail, and Squid package proxy. Every other node waits for it before creating its
own container.

### Intranet node

**Build**
- Design type `intranet`, one per stack, no options. Validation: a second Intranet is an error; any
  other node without one is an error ("An Intranet node is required"). Compose adds one at the
  front when the spec has none. The designer greys out every other type until an Intranet is on
  the canvas ("Add an Intranet node first") and refuses a second.
- Image `dbcanvas-intranet:oraclelinux-9-<arch>-v<version>` (`intranetImage`), always Oracle Linux
  9 whatever the design says; arch from the node, else `archOr`. The image is the OL9 systemd base
  plus EPEL and CodeReady Builder with rsyslog, squid, bind, bind-utils, postfix, dovecot,
  openldap-servers (openldap and openldap-clients pinned to the version openldap-servers
  requires), httpd, php, php-fpm, roundcubemail, mod_ssl, openssl, net-tools; dnf `ip_resolve=4`
  baked in. Missing → pulled at deploy when the registry has it.
- Always on Docker, also in stacks with VM nodes; every read of its IP, CA or files goes through
  that engine (`readIntranetFile`).
- Container: hostname `intranet`, aliases `intranet` and `intranet.<domain>`, privileged, port 8080
  (webmail) published to an automatic host port. Its IP is whatever Docker assigns. After start
  and restart the recorded `webmailPort` is re-read (`refreshPublishedPorts`).
- Secrets generated once and reused: LDAP admin password `genSecret("LdapAdm!")`, mail admin
  password `genSecret("MailAdm!")`. `genSecret` = the prefix with `!` replaced by `^(`, plus 8
  uppercase hex.
- Provisioning: ensure image → create and start → wait for systemd (90 s) → dnf IPv4 → detect
  amd64 emulation on an arm64 host (`emulatedAmd64`) → run `intranetSteps()` with env `DOMAIN,
  BASE_DN, LDAP_ADMIN_DN, LDAP_ADMIN_PW, MAIL_ADMIN=admin, MAIL_ADMIN_PW, EMULATED`, each through
  `runStep` → rebuild DNS → `running`.
- Steps (configuration only; every package is in the image):
  1. Under emulation only: drop-in `10-dbcanvas-emulation.conf` for dovecot, postfix, named,
     slapd, squid, rsyslog with `MemoryDenyWriteExecute=no`, empty `SystemCallFilter=`,
     `Restart=always`, `RestartSec=2`.
  2. Create the CA (see Certificate authority).
  3. OpenLDAP: enable slapd; set `olcSuffix`, `olcRootDN`, `olcRootPW` (slappasswd hash) on
     `olcDatabase={2}mdb,cn=config` over ldapi EXTERNAL; load cosine, inetorgperson, nis.
  4. Seed LDAP: base entry (dcObject + organization), `ou=People`, `ou=Groups`.
  5. Mail; 6. webmail; 7. Squid (sections below).
  8. named: prepend the `filter-aaaa.so` plugin (`filter-aaaa-on-v4 yes`).
  9. Simulated outside services (`dbcanvas-outside.service`): a metadata service on
     169.254.169.254:80 and two partner gateways on 198.51.100.10 and 198.51.100.20, port 9000, on `lo`
     with host scope. They are outside every cluster, for egress policies; a cluster routes them to the
     Intranet when a Cluster Cadet lab needs them.
  10. Enable and restart rsyslog, slapd, squid, named, postfix, dovecot, dbcanvas-roundcube,
     dbcanvas-outside.
- Deployment config: `domain, baseDN, os ("oel9"), arch, alias ("intranet"), hostname, fqdn,
  ldapAdminDN, services[], webmailPort`. Secrets: `domain, baseDN, ldapAdminDN, ldapAdminPassword,
  mailAdminUser (admin@<domain>), mailAdminPassword`.
- Management actions run as scripts by exec in the container. User input reaches scripts only
  through the exec environment, after validation: `validName` `^[a-zA-Z0-9._-]+$` ≤ 64;
  `validPassword` 1–128 characters with no `:` or newline.
- Panel tabs: Overview, Email, LDAP, DNS, Certificate, DB Certs, DB Auth (per-engine LDAP setup
  against host `intranet.<domain>`, base `ou=People,<baseDN>`), Credentials. Node link "Open
  webmail" → `http://<host>:<webmailPort>/`.
- Helpers other areas call: `waitIntranet`, `waitIntranetCAReady`, `intranetContainerID`,
  `intranetEndpoint`, `readIntranetFile`, `trustIntranetCA`, `pointResolverAtIntranet`,
  `reconcileStackDNS`, `ensureDNFIPv4`, `ensureRsyslog`.

**Contracts**
- Setting `DOMAIN` (config `domain`, default `example.net`), one domain for every stack of the
  installation. Base DN `domainToDN(domain)` (`dc=example,dc=net`); admin DN `cn=admin,<baseDN>`.
- Names other nodes use: `intranet.<domain>` for DNS (53), LDAP (`ldap://intranet.<domain>:389`),
  SMTP (`intranet.<domain>:25`), Squid (`http://intranet.<domain>:3128`).
- Compose kind `intranet` (Singleton, ImageOnly, NoSizing). Make target `intranet-image`.

**Decisions**
- Packages baked into the image, steps only configure — because what is installed never varies
  and installing at deploy would be most of the node's time.
- The Intranet takes the address Docker assigns — because Docker refuses a requested IP on a
  network whose subnet it chose, and everything reads the real IP from the running container.
- `genSecret` uses `^(` instead of `!` — because shells expand `!` and `$` when the password is
  pasted.
- `Restart=always` drop-ins only under emulation — because the translator's start failure is
  transient and a restart succeeds.

**Pitfalls**
- The CA, directory, mailboxes and issued certificates live in the container filesystem with no
  volume; recreating the Intranet container makes a new CA. It is rebuilt only when its row is not
  built.
- openldap-servers from EPEL pins an openldap version that may trail Oracle Linux's; install
  openldap and openldap-clients at that version.

**Check** `compose_test.go` `TestComposeTheAskedForStack`, `TestComposeRefusals` ("two intranets").

### DNS

**Build**
- bind on the Intranet is authoritative for `<DOMAIN>` and the stack network's reverse zone.
  `reconcileStackDNS` (→ `applyStackDNS`) rebuilds the zones whole after the Intranet provisions,
  after each node provisions, after node start and restart, after nodes are removed, and on every
  custom-record change. It is a no-op until the Intranet has a container IP.
- Host names (`stackHostnames`): the Intranet is always `intranet`; others use `hostLabel(label)`
  (lowercase, `[a-z0-9-]`, runs of other characters → one `-`, trimmed), falling back to
  `hostLabel(type)`, then `node`. Duplicates get `-<4 hex of FNV-32a of the node id>`, then `-2`,
  `-3`… FQDN = `<host>.<DOMAIN>`.
- Automatic records (`stackDNSPlan`): one A per deployment with a container IP, each IP read on
  that node's own engine; an All in One node adds one A per instance name at the same IP; K3D
  replication-source load-balancer names. Sorted by host, one PTR per A.
- Zone text (`buildDNSZones`): `$TTL 60`; SOA `intranet.<domain>. admin.<domain>. (serial 3600 600
  86400 60)`; NS `intranet.<domain>.`. The reverse zone is the stack subnet rounded down to /24,
  /16 or /8 (`reverseZoneFor`) and always served; a PTR outside it gets its own /24 zone in
  `dbcanvas.rev.<zone>`.
- Serial `dnsSerial()` = Unix time, bumped to last+1 when not greater.
- `named.conf` (`namedConf`): filter-aaaa plugin; listen on 127.0.0.1 and the Intranet's IP only;
  no IPv6; allow-query any; recursion yes; `forwarders { 127.0.0.11; }; forward first;`;
  `dnssec-validation no`; one `type master` zone per file.
- Apply: copy zones to `/var/named` and `named.conf` to `/etc`, delete stale `dbcanvas.rev.*`,
  fix ownership (root:named) and modes, `rndc reconfig`, then `rndc reload <zone>` per zone
  (fallback `systemctl reload|restart named`).
- Resolvers: other containers are created with `DNS: [intranetIP]`, `DNSSearch: [domain]`, and
  `/etc/resolv.conf` is then rewritten as root to `search <domain>`, `nameserver <intranetIP>`,
  `options ndots:1` (`pointResolverAtIntranet`). After a node start or restart
  `restoreNodeResolver` rewrites it again.
- Custom records (`dnscustom.go`): A (name relative to the domain, may be dotted, may start `*.`;
  IPv4 value; optional `ptr`), CNAME (target fully qualified; a bare host is taken as in-domain),
  PTR (name = IPv4, value = host). Stored per stack in app setting `dns:<stackID>` as JSON, not in
  the design, and deleted with the stack. A custom A or CNAME replaces automatic records of the
  same name; a custom PTR (or an A with `ptr`) replaces automatic PTRs of the same address.
- Record validation (`normalizeDNSRecord`, `dnsLabels`, `dnsConflict`): labels
  `^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`, ≤ 253 characters; the domain itself and `intranet`
  cannot be defined; a wildcard A cannot have `ptr`; a CNAME cannot point at itself or share its
  name with another record; exact duplicates are refused. Changes hold `dnsCustomMu`; ids are
  `randHex(6)`. A record saved while the Intranet is down applies on its next deploy
  (`applied:false`).
- DNS tab: automatic A/PTR with an `overridden` flag, custom records, the reverse zones served,
  and a copyable `dig` command for each.

**Contracts**
- `GET /api/stacks/{id}/nodes/{nid}/dns` → `{domain, applied, reverseZones[],
  automatic[{type, name, value, overridden}], custom[{id, type, name, value, ptr}]}`; 404 when the
  node is not the Intranet.
- `POST …/dns/records` (add), `POST …/dns/records/update` (by `id`), `POST …/dns/records/delete`
  (by `id`); the answer is the new view; 500 "saved, but the zones were not reloaded" when the
  reload fails.
- Zone files `dbcanvas.forward`, `dbcanvas.reverse`, `dbcanvas.rev.<zone>`.

**Decisions**
- The Intranet is the sole nameserver in resolv.conf — because Docker's embedded resolver answers
  PTR for in-network IPs itself and never forwards them.
- Zones rebuilt from scratch every time — because container IPs change on restart and removed
  nodes must drop out.
- Custom records kept outside the design — because the designer saves the whole design from the
  browser and would overwrite a record added since it loaded.
- Custom records win over automatic ones — so a later node cannot take a name back and a record can
  repoint a node's name.
- filter-aaaa and dnf `ip_resolve=4` — because hosts without working IPv6 stall on AAAA lookups.
- Monotonic serial — because two reconciles in the same second would leave named on the old zone.
- `rndc reload <zone>` per zone — because a bare `rndc reload` does not reliably re-read a changed
  master file.

**Pitfalls**
- named must never listen on 127.0.0.11, the Docker resolver it forwards to.
- Read each node's IP on its own engine; a VM's stack address is known to Lima, not Docker.
- Docker regenerates resolv.conf on every container start; re-apply it after start and restart.

**Check** `dnscustom_test.go` `TestBuildDNSZonesAutomaticOnly`,
`TestBuildDNSZonesCustomOverrides`, `TestBuildDNSZonesAutoOutsideStackNetwork`,
`TestNormalizeDNSRecord`, `TestDNSConflict`.

### Certificate authority and certificates

**Build**
- One CA per stack, created by an Intranet step: `/etc/pki/dbcanvas/ca.{crt,key}`, RSA 2048, 3650
  days, subject `/O=DBCanvas/CN=DBCanvas CA`, only when absent, key 0600. Every Intranet-CA
  certificate in the product is signed with it.
- Signing in the node (systemd images): wait for the CA (`waitIntranetCAReady`, both files, up to
  120 s), read `ca.crt` and `ca.key` from the Intranet, stage them into the node's `/tmp` as
  `dbca-ca.crt`/`dbca-ca.key` (`PutArchive`), sign `CN=<FQDN>` with extensions from
  `serverCertExtScript` (`basicConstraints=CA:FALSE`, `keyUsage=digitalSignature,
  keyEncipherment`, `extendedKeyUsage=serverAuth,clientAuth`, `subjectAltName=DNS:$FQDN,
  DNS:<short host>`), RSA 2048, `-not_after` from VALUE/UNIT, then remove the staged CA, CSR, ext
  and `.srl`. Every database and service provisioner uses this pattern.
- Signing in Go (`issueTLSCert`/`signTLSCert`) for images without openssl: RSA 2048, random 128-bit
  serial, `O=DBCanvas`, NotBefore now − 5 min, NotAfter now + ttl (default 365 days), caller-chosen
  EKUs, DNS and IP SANs; self-signed when no CA is given. `parseCA` accepts PKCS#8 or PKCS#1 keys.
- Lifetimes: design fields `certTtlValue` + `certTtlUnit` (`minutes|hours|days`); 0 or unset = 365
  days (`certTTL`). Compose writes them from `certTtl` strings such as `365d`, `2h`, `30m`.
- Reissue: each certificate-bearing node has a Certificate tab; GET shows the current certificate,
  POST `{value, unit}` signs a new one in place; the server picks it up on its own reload command
  or a restart.
- Intranet service certificate: `POST …/cert` archives an existing `intranet.crt`/`.key` to
  `archive/intranet-<ts>.*`, then signs `CN=intranet.<domain>`, SAN `DNS:intranet,
  DNS:intranet.<domain>`, serverAuth + clientAuth. `GET …/cert` prints `exists`, subject, dates and
  EKU. It is not created at provisioning and no Intranet service uses it.
- Database client certificates (DB Certs tab, `dbcerts.go`): one per username, `CN=<username>`,
  SAN `DNS:<username>`, clientAuth + serverAuth, signed on the Intranet, stored in
  `/etc/pki/dbcanvas/dbcerts/<user>.{crt,key}`; reissuing overwrites. Usernames: `validName`, not
  `.` or `..`, at least one alphanumeric (`validCertUser`). The tab shows per-engine install
  instructions.
- CA trust (`trustIntranetCA`): every node provisioner calls it after systemd is up. It waits for
  the CA and copies `ca.crt` as `dbcanvas-ca.crt` into `/etc/pki/ca-trust/source/anchors` +
  `update-ca-trust` (RHEL family) or `/usr/local/share/ca-certificates` +
  `update-ca-certificates` (Debian/Ubuntu), refreshing as root. Best-effort: no Intranet → no-op;
  failures are logged.

**Contracts**
- `GET|POST /api/stacks/{id}/nodes/{nid}/cert` (Intranet service certificate; `{value, unit}`; an
  unknown unit → days; value ≤ 0 → 365 days) → `{info}` / `{status, result}`.
- `GET …/dbcerts` → `{certs:[{username, notAfter, subject}]}`; `POST …/dbcerts {username, value,
  unit}`; `GET …/dbcerts/{user}` → `{username, notAfter, subject, cert, key, caCert}`;
  `POST …/dbcerts/delete {username}`.
- Design fields `generateCert`, `certTtlValue`, `certTtlUnit` (catalogue `infraCertTTL`).

**Decisions**
- Every server certificate carries SANs (FQDN and short host) — because Go and RFC 6125 clients
  refuse CN-only certificates.
- serverAuth and clientAuth together — because peers such as Galera SST present the same
  certificate as a client and OpenSSL refuses one without clientAuth.
- IP SANs where a certificate is dialled by address — because a TLS client matching an IP never
  looks at DNS names.
- NotBefore 5 minutes back — to tolerate clock skew between containers.
- Lifetimes accept minutes — because a short certificate is how expiry and renewal are tested.
- The trust file is written by the engine and refreshed as root — because some images run as an
  unprivileged user (PMM, Keycloak).

**Pitfalls**
- Read the CA through the Intranet's engine and install it through the node's; in a stack with VMs
  they differ.
- A node may start before the CA exists; wait for both files.
- Staged CA files are owned by the user that runs openssl in the node (PMM: uid 1000) so it can
  read and delete them in sticky `/tmp`.
- Always delete the staged CA key after signing.

**Check** `certs_test.go` `TestSignTLSCert_CASigned`, `TestSignTLSCert_SelfSigned`,
`TestServerCertScriptsCarrySANs`.

### OpenLDAP

**Build**
- slapd, suffix `domainToDN(DOMAIN)`, root DN `cn=admin,<baseDN>`, `ou=People` (users,
  `inetOrgPerson`) and `ou=Groups` (`posixGroup`). Plain LDAP on 389; no LDAPS.
- Users: create (`uid`; `cn` and `sn` default to uid; `givenName`, `mail`; optional password via
  `ldappasswd`), update (replace only the attributes given), set password, delete.
- Groups: create with `gidNumber` = highest existing + 1 (first 10000); replace the `memberUid`
  list (comma-separated uids, each validated); delete.
- Changes run the ldap* tools by exec with env `ADMIN_DN`, `ADMIN_PW`, `BASE` (`ldapEnv`) plus
  `U, P, GN, SN, CN, MAIL` or `CN, UIDS`.

**Contracts**
- `GET /api/stacks/{id}/nodes/{nid}/ldap/users` → `{users:[{uid, givenName, sn, cn, mail}]}`;
  `POST …/ldap/users`, `…/ldap/users/update`, `…/ldap/users/password` (password required),
  `…/ldap/users/delete`; body `{uid, password, givenName, sn, cn, mail}`.
- `GET …/ldap/groups` → `{groups:[{cn, gidNumber, members[]}]}`; `POST …/ldap/groups {cn}`,
  `…/ldap/groups/members {cn, uids}`, `…/ldap/groups/delete {cn}`.
- Consumers point `ldapDirNodeId` at an `intranet` (or `sambaad`) node.

**Decisions**
- Directory changes by exec of ldap* tools, not an LDAP library — so there is no extra dependency
  and the same path works on every engine.

**Pitfalls**
- `parseLDIF` reads `-LLL` output line by line: folded continuation lines are skipped and `::`
  (base64) values are not decoded, so long or non-ASCII values display truncated or encoded.

### Mail and webmail

**Build**
- postfix: `myhostname=intranet.<domain>`, `mydomain`, `inet_interfaces=all`, IPv4 only, virtual
  mailbox domain `<domain>`, maildirs under `/var/mail/vhosts/<domain>/<user>/` owned by `vmail`
  (uid/gid 5000), map `/etc/postfix/vmailbox`. Nodes deliver to `intranet.<domain>:25` without
  authentication (PMM Grafana, Orchestrator alerts, alert mails).
- dovecot: IMAP only, plaintext auth, no SSL, `passwd-file` `/etc/dovecot/users`
  (`user@domain:{PLAIN}pw::::::`), static userdb vmail, `default_vsz_limit=1G`,
  `mmap_disable=yes` (`/etc/dovecot/conf.d/99-dbcanvas.conf`).
- Mailbox `admin@<domain>` with the generated mail admin password.
- RoundCube: `/etc/roundcubemail/config.inc.php` (SQLite in `/var/lib/roundcubemail`, IMAP
  localhost:143, SMTP localhost:25 without auth, installer off, product name "DBCanvas Webmail";
  both `smtp_server`/`smtp_port` and `smtp_host` set), served by `dbcanvas-roundcube.service`
  (`php -d opcache.enable=0 -d opcache.enable_cli=0 -S 0.0.0.0:8080 -t /usr/share/roundcubemail`
  as apache, `Restart=always`). httpd and php-fpm are installed but never started.
- Mailboxes: add (both files, maildir, postmap, reload), change password, delete; usernames accept
  `user` or `user@domain` (domain stripped).

**Contracts**
- `GET /api/stacks/{id}/nodes/{nid}/email/users` → `{users:[address]}`; `POST …/email/users
  {username, password}`, `…/email/users/password {username, password}`, `…/email/users/delete
  {username}`.

**Decisions**
- RoundCube on `php -S` as apache with opcache off, not httpd + php-fpm — because opcache's
  executable mmap and the php-fpm model crash under Rosetta/QEMU emulation; port 8080 because the
  unprivileged user cannot bind 80.
- The RoundCube database is not pre-created — because a one-shot `php -r` crashes under Rosetta;
  RoundCube creates it on the first request.
- dovecot `default_vsz_limit = 1G` and `mmap_disable = yes` — because the 256M default and index
  mmaps crash dovecot under Rosetta.

**Pitfalls**
- A password with `:` or a newline would corrupt the passwd-file; `validPassword` refuses it.

### Squid package proxy

**Build**
- Squid on port 3128 with `maximum_object_size 150 MB`, `cache_dir ufs /var/spool/squid 4000 16
  256`, `collapsed_forwarding on`, and refresh patterns inserted before the stock ones: `.rpm` and
  `.deb|.udeb|.ddeb` 10080 90% 43200; `/repodata/` 0 20% 1440; `/dists/` 0 20% 60; `.` 0 20% 4320.
  Each edit is grep-guarded.
- A node or frame with `useProxy: true` points its package manager at
  `http://intranet.<domain>:3128` before installing: RHEL family appends `proxy=$PROXY` to
  `/etc/dnf/dnf.conf` (`pkgProxyRHEL`); Debian/Ubuntu writes `Acquire::http::Proxy` to
  `/etc/apt/apt.conf.d/01dbcanvas-proxy` (`pkgProxyDebian`). Frames carry the flag for their
  members; nodes that download outside the package manager pass `PROXY` to those steps too.

**Contracts** design field `useProxy` (node or frame); compose `proxy`; catalogue text "Download
packages through the Intranet's Squid proxy."

**Decisions**
- Package-aware refresh rules and collapsed forwarding — so many nodes installing the same package
  at once fetch it upstream once while metadata stays fresh.

**Pitfalls**
- Never run `squid -z` in the step: it leaves a detached instance and `/run/squid.pid`, and
  `systemctl start squid` then fails; `squid.service`'s own `ExecStartPre` initialises the cache.

## Desktop and identity services

The stack's desktop (a VNC node with Firefox) and the way DBCanvas shows node web pages through its
own port; then the identity and key services databases sign in or encrypt against: Keycloak for
OIDC, OpenBao for keys and certificates, Samba AD for LDAP and Kerberos.

### VNC desktop node

**Build**
- Type `vnc`, one per stack. Image `dbcanvas-vnc:ubuntu-24.04-<arch>-<release>` (`vncImage`), on
  the Ubuntu 24.04 systemd base: XFCE, TigerVNC, noVNC + websockify, Firefox from
  packages.mozilla.org (pinned priority 1000), OpenSSH client, percona-release with the mysql
  client (ps-84-lts), mongosh, psql 17, valkey tools, percona-toolkit, ldap-utils, krb5-user.
  `percona-server-server` is installed with `mysql.service` masked, only for its
  `authentication_openid_connect_client.so`.
- The OS is pinned; the node ignores the design's os/osVersion and validation checks that
  `vncImage(n.Arch)` exists.
- Deploy (`provisionVNC`): ensure image → wait for the Intranet → privileged container, hostname and
  alias = node host, DNS = Intranet, search = domain, port 6080 to an automatic host port → point
  the resolver at the Intranet → record `webPort` at once (the link works even if a later step
  fails) → wait for systemd → optional apt proxy → `trustIntranetCA` (with `vncOS`) → Firefox CA
  policy → Firefox desktop policy → create the user → start services → `running` → rebuild DNS.
- Desktop user `vncUser` (default `dbadmin`) with passwordless sudo
  (`/etc/sudoers.d/90-dbcanvas-vnc`) and the VNC password as login password. `~/.vnc/config`:
  `session=xfce`, `geometry=1440x900`, `localhost=no`, `securitytypes=VncAuth`;
  `/etc/tigervnc/vncserver.users` maps `:1=<user>`.
- Services: packaged `tigervncserver@:1` (rfb 5901) and `dbcanvas-novnc.service`
  (`websockify --web=/usr/share/novnc 6080 localhost:5901`); the script waits for both ports.
- Password: the stored secret, else the node's `vncPassword`, else the node password
  `VNC_PASSWORD`; truncated to 8 bytes and stored truncated (`vncAuthPassword`).
- Firefox trusts the Intranet CA through `/etc/firefox/policies/policies.json`
  `Certificates.Install` pointing at `/usr/local/share/ca-certificates/dbcanvas-ca.crt`. The
  desktop policy (`deskFirefoxPolicyScript`) is merged into the same file with python3: external
  links open as tabs (`browser.link.open_newwindow.override.external` = 3), no terms, first-run,
  onboarding or default-browser prompts, telemetry off, password manager off and no offer to save
  logins.
- On restart the published 6080 is re-read into `webPort`.
- Node link "Web desktop" `http://<host>:<webPort>/vnc.html`. A browser window on a `vnc` target
  passes noVNC `autoconnect=1&shared=1&resize=remote&password=<pw>` (plus `view_only=1` for a
  watcher), hides noVNC's control bar and shows **Copy VNC password** in its header.

**Contracts**
- Design fields `vncUser`, `vncPassword`, `useProxy`, `arch`. Config `{image, os, osVersion, arch,
  hostname, fqdn, webPort, vncUser, useProxy}`; secrets `{vncPassword}`. Env `VNC_PASSWORD`.
- Compose kind `vnc` (NoSizing, Singleton, PinOS ubuntu 24.04). Make target `vnc-image`.

**Decisions**
- One pinned Ubuntu 24.04 desktop image — because a second prebaked desktop costs about 2.4 GB of
  images.
- The password is capped to 8 bytes and stored capped — because `vncpasswd -f` truncates silently;
  what the panel shows must be what authenticates.
- Firefox's CA through the `Certificates.Install` policy — because Firefox ignores the OS store,
  `ImportEnterpriseRoots` is a no-op on Linux, and Firefox ships no libnssckbi.so to swap.
- Password manager off — because the desktop is handed to whoever drives next, guests included.

**Pitfalls**
- The Firefox CA policy runs after `trustIntranetCA` has placed the CA file.
- `trustIntranetCA` gets `vncOS` (Debian trust path), not the design's OS.
- The desktop policy is merged, not overwritten, or the CA entry is lost.
- `certutil -L` shows the policy-installed CA with empty trust flags; it is still trusted.

**Check** `vnc_test.go` `TestVNCAuthPassword`.

### Browser window

**Build**
- `POST /api/browse {url}` (`handleBrowse`): parse the node link (http or https, host:port; default
  80/443) → find the container publishing that host port (`ContainerByHostPort`) → derive the
  stack id from the container name (`stackOfContainer`: `<instance>-<stackID>-<node>`, or K3D
  `k3d-<name>-s<id>-<instance tag>-(serverlb|server-N|agent-N)`) → the stack must exist. Answers
  `{url: /_p/<key>/<path>?<q>#<frag>, title, stackId, stackName, port, kind, vncPassword?}`.
- Key: 12 random bytes, base64url; one key per (container, container port, scheme) so reopening
  reuses cookies; idle keys expire after 12 h (`browseIdle`), swept on lookup; in process memory.
- `kind` is `vnc` (adds the stored VNC password unless the caller is a guest of a session that
  hides secrets) or `pagerpanic`; the title is the design node's label.
- `/_p/<key>/…` (`handleBrowseProxy`, `serveBrowse`): allowed for a signed-in session cookie or an
  admitted guest of a live shared session; a guest who is not the controller is read-only: GET and
  HEAD only and no websocket, except a `vnc` target's websocket, which goes through the view-only
  filter. An unknown key shows "This window has expired".
- Reverse proxy to `<scheme>://node:<containerPort>`: the dialer resolves the container's IP on the
  stack network per connection (`stackNodeDial`, cleared on failure); TLS verification off; 60 s
  response-header timeout. Request: strip `Accept-Encoding`, the guest header and DBCanvas's own
  cookies; rewrite `Origin` to the upstream; rewrite `Referer` into the upstream path or drop it.
- Response (`rewriteResponse`): drop `X-Frame-Options`, CSP, CSP-Report-Only and HSTS; map
  `Location` into the prefix (absolute URLs only when their port is the node's container or host
  port); rewrite `Set-Cookie` path into the prefix, clear `Domain`, and on plain-http DBCanvas clear
  `Secure` and turn `SameSite=None` into `Lax`; for uncompressed `text/html` and `text/css`
  (≤ 32 MiB) rewrite absolute `src|href|action|poster|data="/…"` and `url(/…)` into the prefix,
  and inject a shim right after `<head>` that wraps fetch, `XHR.open`, WebSocket, EventSource,
  `history.pushState/replaceState` and `window.open` to keep URLs in the prefix.
- `browseFallback` wraps the whole mux: a request outside `/_p/` whose same-host `Referer` is under
  `/_p/<key>` is 307-redirected to the same path under that key; websocket upgrades are served
  directly.
- Web: `nodeLink(href)` treats any same-host or loopback link on a port other than DBCanvas's own
  as a node link. A guest's plain click opens a browser window; right-click offers **Open in VNC
  Browser** and, for non-guests, **Open in new tab**. In a shared session a window opened by the
  driver or host opens for everyone and follows the driver, except vnc windows.

**Contracts**
- `POST /api/browse` (read-only route: watchers may call it); 501 without the Docker engine.
- Proxy prefix `/_p/<key>/<path>` (`browsePrefix`). `kind`: `vnc`, `pagerpanic`, `""`.

**Decisions**
- Node pages go through DBCanvas's own port — because per-UI host ports are unreachable for shared
  session guests and through a single SSH tunnel.
- DBCanvas cookies are never forwarded — because pages are same-origin with DBCanvas and a node
  must not read the user's session.
- A runtime shim plus the Referer fallback — because single-page apps build URLs at run time that
  escape any markup rewrite.

**Pitfalls**
- Without stripping `Accept-Encoding` compressed HTML cannot be rewritten; a node that compresses
  anyway is passed through untouched.
- Secure cookies from an https node are dropped by a plain-http origin and logins never stick;
  clear `Secure`.
- The read-only check special-cases vnc websockets before the generic upgrade refusal.
- A restarted container changes IP; the dialer re-resolves.

**Check** `browse_test.go` `TestBrowseRewritesAPageIntoItsPrefix`,
`TestBrowseMovesRedirectsAndCookiesIntoThePrefix`, `TestBrowseCatchesAbsolutePathsByReferer`,
`TestBrowseCarriesWebsockets`, `TestBrowseIsTheSignedInBrowsersAndGuests`, `TestStackOfContainer`.

### VNC view-only filter

**Build**
- A read-only guest's noVNC websocket is relayed by `serveVNCViewOnly`: dial the node's websocket
  through the target's transport with the client's subprotocols, accept the guest with the chosen
  subprotocol, copy server → guest untouched, and pass guest → server bytes through
  `rfbViewFilter`.
- The filter follows the client side of RFB: ProtocolVersion (must be `RFB 003.x`, not 3.3),
  security type (1 None, or 2 VNC auth then the 16-byte response), ClientInit (shared flag forced
  to 1), then messages. Forwarded: SetPixelFormat (0), SetEncodings (2), FramebufferUpdateRequest
  (3), EnableContinuousUpdates (150), ClientFence (248). Dropped: KeyEvent (4), PointerEvent (5),
  ClientCutText (6; over 16 MiB rejected), SetDesktopSize (251), QEMU key (255). Anything else
  closes with a policy violation.

**Decisions**
- Enforced on the server, not by noVNC's `view_only` — because a watcher can edit page settings.
- Shared flag forced — so a joining watcher never disconnects the driver.
- RFB 3.3 refused — because there the server picks security and the filter cannot follow it.

**Pitfalls**
- Messages arrive split across frames; the filter buffers until a message is whole (`feed`).

**Check** `browsevnc_test.go` `TestVNCViewOnlyFilter`.

### Open in VNC Browser

**Build**
- `POST /api/browse/desktop {url}` or `{stackId, nodeId}` (`handleBrowseDesktop`) finds the stack's
  running desktop (`desktopOf`: the first `vnc` node running with a container and `webPort`).
  - For a url: resolve it as a node link (`resolveNodeLink`); if it is the desktop itself return
    its link without opening anything; otherwise compute the in-stack address (`insideAddress`:
    the design node's host name + container port + the link's path and query, credentials
    stripped; a non-design container such as a K3D load balancer by its stack IP).
  - For `{stackId, nodeId}`: `insidePage`; only `keycloak` has one, `keycloakIssuer(fqdn, ssl) +
    "/admin/"`.
- Runs `deskFirefoxPolicyScript` as root (best effort), then `deskFirefoxScript` as the desktop
  user with `URL`: reads `DISPLAY`, `DBUS`, `HOME`, `XAUTHORITY` from the user's `xfce4-session`
  environment; a running Firefox gets `firefox --new-tab`, else Firefox starts detached in a
  1440x860 window; 30 s timeout.
- Answers `{desktopLink: http://<host the caller used>:<webPort>/vnc.html, desktop, opened}`; the
  client opens or reuses a browser window on that desktop. No desktop → 409 "this stack has no
  running VNC desktop — add one to the canvas…".
- The menu item appears on node links and nodes; `nodeDesktopPages` lists Keycloak's "Admin
  console".

**Contracts** `POST /api/browse/desktop` (not read-only: a watcher gets 403).

**Decisions**
- Sharing a page means opening it in the desktop's one Firefox — because a browser window shares
  only an address: every viewer would load their own copy with their own logins, watchers cannot
  post to log in, and handing out host cookies would let guests act as the host.
- Firefox reaches nodes by stack-network name — so no path-prefix rewriting is needed.

**Pitfalls**
- The address must resolve to a node of a stack the caller may use, so the desktop is never
  pointed elsewhere.

**Check** `browse_test.go` `TestInsidePageIsKeycloaksPinnedAddress`; `share_test.go`
`TestOnlyTheDriverOpensPagesOnTheDesktop`.

### Keycloak node

**Build**
- Type `keycloak`, one per stack. Image `quay.io/keycloak/keycloak:26.5.5` (platform per node),
  `start-dev`. Admin `admin`, password = the stored secret, else the node password
  `KEYCLOAK_PASSWORD`, through `KC_BOOTSTRAP_ADMIN_USERNAME/PASSWORD`.
- No host ports. Hostname = node host; aliases = host and `keycloak`; DNS = Intranet.
- `generateCert` (default true; compose forces it on when anything uses OIDC): sign a server
  certificate with the Intranet CA for SANs {fqdn, host, keycloak}, TTL from
  `certTtlValue/Unit`; copy `tls.crt`/`tls.key` into `/opt/keycloak/conf` of the created, not yet
  started container; the command adds `--http-enabled=true --http-port=8080 --https-port=8443
  --https-certificate-file… --https-certificate-key-file… --hostname=https://<fqdn>:8443`.
- `running` is set only after a kcadm admin login succeeds (`waitKeycloakLogin`, 5 min, every 3 s);
  then DNS and `trustIntranetCA`.
- Issuer base `https://<fqdn>:8443` with SSL, else `http://<fqdn>:8080` (`keycloakIssuer`); callers
  append the realm. `waitKeycloak` returns the FQDN, ssl, container id and admin password and fails
  on a deploy error. Every kcadm script starts with `keycloakLogin` (40 × 3 s retries).
- The admin console is reached only through **Open in VNC Browser**.

**Contracts**
- Fields on the keycloak node: `generateCert`, `certTtlValue`, `certTtlUnit`. Consumer fields:
  `enableOIDC`, `keycloakNodeId`, `oidcRealm` (default `dbcanvas`; `mongodb` for psm),
  psm-only `oidcClientId` (default `mongodb-client`), `oidcAuthClaim` (default `MyClaim`),
  `oidcUseAuthClaim`.
- Config `{image, hostname, fqdn, alias, adminUser, ssl}`; secrets `{adminPassword}`. Env
  `KEYCLOAK_PASSWORD`, `KEYCLOAK_USER_PASSWORD` (sample users), both node passwords.
- Compose kind `keycloak` (Singleton, ImageOnly). Validation: at most one; requires a VNC node.

**Decisions**
- No published port — because the issuer is the in-network FQDN, so a forwarded port cannot give a
  working console; hence the VNC requirement.
- `running` only after an admin login — because every OIDC integration logs straight in with kcadm
  and Keycloak listens well after the container starts.
- The FQDN, not the alias, is the issuer host — because `--hostname` pins it and token issuers must
  match exactly.

**Pitfalls**
- TLS files are copied before the container starts.
- A script that signs in once and gives up becomes a silently skipped integration; always use
  `keycloakLogin`.

**Check** `keycloak_login_test.go` `TestWaitKeycloakLoginWaitsForTheLogin`,
`TestKeycloakScriptsRetryTheLogin`.

### OIDC wiring

**Build**
- `ensureKeycloakClientUsers` runs kcadm in the Keycloak container and ensures: the realm
  (`sslRequired=external`); the client from JSON (public or confidential, standard flow, direct
  grant, device grant attribute, redirect URIs); an `aud-mapper` audience mapper; optionally a
  `groups-mapper` (claim `groups`, `full.path=false`, in access, id and userinfo tokens); groups;
  sample users (email `<user>@<DOMAIN>`, verified) with the password retried 5 times with
  re-login; group membership. It prints `USERID=name:id` and `SECRET=`; any `PWFAIL` fails the
  call.
- Every consumer requires an SSL Keycloak and runs after its database is up; a failure is logged
  "… skipped" and the node still comes up.
- Percona Server `ps` (`applyMySQLOIDC`): public client `mysql` with direct grant; group
  `accounting`; users jane and john. Writes `/etc/mysql-oidc-idp.json` (idp `keycloak`:
  issuer-name, jwks-url `<issuer>/protocol/openid-connect/certs`, audiences `[mysql]`,
  group-claim `groups`, group-role `[{accounting: accounting}]`); appends a
  `# dbcanvas-oidc-begin/end` block to `/etc/my.cnf` with
  `plugin-load-add=auth_openid_connect.so` and
  `auth_openid_connect_configuration=FILE://…`; restarts and checks `PLUGIN_STATUS` ACTIVE,
  reverting my.cnf on failure; creates `oidc_demo.invoices`, role `accounting` with SELECT, and
  per user `CREATE USER '<u>'@'%' IDENTIFIED WITH 'auth_openid_connect' AS
  '{"identity_provider":"keycloak","user":"<sub>"}'`; installs `/usr/local/bin/oidc-login <user>
  [mysql args]` (password grant → id_token file → `mysql
  --authentication-openid-connect-client-id-token-file`). Persists `oidc` and secret
  `oidcSamplePassword`. Runs before the vault verify step.
- Version gate `mysqlOIDCSupported`: 8.4 ≥ 8.4.11-11, 9.7 ≥ 9.7.2-2, newer series yes, 8.0 and 5.7
  no; an empty minor (latest) yes.
- PostgreSQL `pg` (`applyPGOIDC`): public client `postgres` with device flow, users jane and john;
  stage and trust the Intranet CA; install `percona-pg_oidc_validator<MAJ>` (pinned) and
  `percona-postgresql<MAJ>-libs-oauth` with `rpm --nodeps` (RHEL) or
  `percona-pg-oidc-validator<MAJ>` + `libpq-oauth` (Ubuntu); `postgresql.conf`
  `oauth_validator_libraries='pg_oidc_validator'`,
  `pg_oidc_validator.authn_field='preferred_username'`; pg_hba lines
  `host all postgres 0.0.0.0/0 scram-sha-256` and `host all all 0.0.0.0/0 oauth
  scope="openid",issuer=<issuer>` inserted before the first `host all all 0.0.0.0/0
  scram-sha-256` (or at the top), tagged `# dbcanvas-oidc`; restart; create LOGIN roles per user
  idempotently. Needs PostgreSQL 18 or later.
- PSMDB `psm` (`keycloakSetupScript`): public client (default `mongodb-client`, realm default
  `mongodb`) with standard and device flow, redirect `http://localhost:27097/redirect`, audience
  mapper; with `oidcUseAuthClaim` a group-membership mapper on `oidcAuthClaim`, groups dbadmins and
  developers and `keycloak/<group>` roles, otherwise `$external` users per sample user; users
  alice and bob; mongod `setParameter` MONGODB-OIDC with `authNamePrefix: keycloak`.
- The Keycloak SSO tab on each node renders from the persisted `oidc` config.

**Contracts**
- Config key `oidc` = `{enabled, realm, issuer, clientId, nodeFqdn, loginUrl, consoleUrl, users,
  group, role, database, scope, primaryFQDN}`; secret `oidcSamplePassword` (ps, pg).
- Files `/etc/mysql-oidc-idp.json`, `/usr/local/bin/oidc-login`.
- Validation (`oidcIssues`, `mongoOIDCIssues`): linked Keycloak with SSL; PostgreSQL version; pg not
  together with `ldapAuth`; ps series and minor; psm not with LDAP or Kerberos.

**Decisions**
- The plugin is loaded with `plugin-load-add` in `/etc/my.cnf` — because its configuration
  variable is accepted in an option file only when the plugin loads at option parsing.
- The trust document is a `FILE://` reference — to avoid quoting JSON inside my.cnf.
- group-role key `accounting`, not `/accounting` — because the groups mapper uses
  `full.path=false`.
- Roles are not activated automatically; the guide says `SET ROLE` — to avoid changing role
  behaviour for every account.
- MySQL accounts bind to the Keycloak user id (`sub`) — so they are created after Keycloak mints
  the users; PostgreSQL maps on `preferred_username`, so role names suffice.
- PostgreSQL cannot combine LDAP and OIDC — because both claim the same `host all all` catch-all
  and pg_hba is first-match; Kerberos is fine (separate `hostgssenc`).
- An HTTPS issuer everywhere — because MongoDB OIDC requires it and the MySQL plugin fetches JWKS
  over HTTPS with the system store.

**Pitfalls**
- The first user of a fresh realm can end up without a password and the master-realm token lives
  60 s; retry set-password with re-login.
- A TCP login with `--ssl-mode=DISABLED` is refused with a bare "Access denied".
- From 9.7.2 the plugin ships in percona-server-client-plugins; search the plugin directories.
- `percona-postgresql<NN>-libs-oauth` has a broken dependency; install with `rpm --nodeps`.
- Installing the validator unpinned can upgrade the server minor; use `pin_install`.
- Ubuntu images lack python3; the Debian pg_hba edit uses awk.
- `oauth_validator_libraries` needs a restart, not a reload.

**Check** `mysqloidc_test.go` `TestOIDCIssuesPerconaServer`, `TestMySQLOIDCSupported`,
`TestPSVersionAtLeast`, `TestMySQLOIDCIDPJSON`; `compose_test.go` `TestComposeRefusesSilentOIDC`.

### OpenBao node

**Build**
- Type `openbao`, one per stack, Oracle Linux 9 only (validated), on the OL9 systemd image. Install
  from EPEL (`oracle-epel-release-el9`, fallback `epel-release`), `dnf install openbao` → `bao` and
  `openbao.service`.
- Deploy (`provisionOpenBao`): wait for the Intranet → with `generateCert` (default true) sign a
  server certificate (SANs fqdn, host) → privileged container, DNS = Intranet → rebuild DNS right
  after start → wait for systemd → `trustIntranetCA` → `ensureDNFIPv4` → optional dnf proxy (its
  failure is fatal) → install → openbao user and `/opt/openbao/data`, `/etc/openbao.d/tls` → copy
  `server.crt`, `server.key` (0640), `ca.crt` into `/etc/openbao.d/tls`, `openbao.hcl`,
  `/etc/profile.d/openbao.sh` (`VAULT_ADDR`/`BAO_ADDR`, `VAULT_CACERT`/`BAO_CACERT`), one policy
  file per KV mount → start the service (a written fallback unit when the package lacks one;
  listening but uninitialized or sealed counts as up) → `bao operator init -key-shares=5
  -key-threshold=3`, or reuse stored keys when already initialized (fail when none are stored) →
  unseal with 3 keys → install auto-unseal → create KV mounts and policies with the root token (a
  failed mount is logged) → optional PKI → `running` → DNS.
- `openbao.hcl`: `ui = true`, file storage at `/opt/openbao/data`, tcp listener `0.0.0.0:8200` (TLS
  cert, key and client CA, TLS 1.2 minimum; or `tls_disable = 1`), `api_addr` =
  `http(s)://<fqdn>:8200`, `cluster_addr` = `https://<fqdn>:8201`, `disable_mlock = true`.
- KV mounts at deploy (`openbaoMounts`): `mysql-v1` (kv), `mysql-v2`, `mongodb-v2`,
  `postgresql-v2` (kv-v2), each with a same-named policy `/etc/openbao.d/policy-<mount>.hcl`: KV v1
  full CRUD and list on `<mount>/*`; MySQL and PostgreSQL full on `data/*` and `metadata/*` plus
  read on `config`; PostgreSQL also reads `sys/mounts/<mount>`; MongoDB create, read, update,
  delete on `data/*`, read `metadata/*`, read `config`.
- Auto-unseal: `/etc/openbao/dbcanvas-unseal.env` (0400: address, CA, KEY1..3),
  `/usr/local/libexec/dbcanvas-openbao-unseal`, oneshot `dbcanvas-openbao-unseal.service` after
  `openbao.service`, enabled.
- Status and unseal run `bao status -format=json` or the unseal script on the node with
  `baoClientEnv` (`VAULT_*`/`BAO_*` passed explicitly). Unseal never returns a key.
- Panel: seal state, keys and root token, Unseal. Databases show an Encryption guide.

**Contracts**
- `GET /api/stacks/{id}/nodes/{nid}/openbao/status` → `{initialized, sealed, keyShares, threshold,
  progress}`; `POST …/openbao/unseal` → `{sealed:false}` (409 when no keys are stored).
- Design `generateCert`, `certTtlValue/Unit`, `pki`, `useProxy`, `os`/`osVersion`.
- Config `{image, os, hostname, fqdn, addr, caCert, tls, confFile, initted, sealed,
  mounts[{path, kv, version, engine, policyFile}], useProxy, ports [8200, 8201], policyDir, pki}`;
  secrets `{rootToken, unsealKeys[5], threshold}`. No host ports.
- Compose kind `openbao` (Singleton, PinOS oraclelinux 9); link `vault`.

**Decisions**
- DNS published right after the container starts — because `api_addr` is the FQDN and every later
  `bao` call goes through it; otherwise a stack with a database waiting on OpenBao deadlocks.
- Unseal keys stored in the deployment secrets — because OpenBao prints them once and a redeploy
  over surviving data can only unseal with them.
- Auto-unseal from keys on the node's disk (root only) — so databases keyed to it survive
  restarts.
- No `mongodb-v1` — because PSMDB speaks only KV v2; pg_tde likewise.
- The PostgreSQL policy reads `sys/mounts/<mount>` — because pg_tde validates the engine version
  there and otherwise downgrades the check to a warning.
- A redeploy never wipes an existing mount — because a database may still use its keys.

**Pitfalls**
- `/etc/openbao.d/tls` exists before files are copied (`CopyFile` untars into an existing folder).
- `bao status` exits non-zero when sealed or uninitialized; treat those as up.

**Check** `openbao_test.go` `TestOpenBaoHCL`, `TestOpenBaoProfile`, `TestOpenBaoPolicy`,
`TestOpenBaoMounts`, `TestOpenBaoPublishesItsDNSBeforeItUsesItsOwnName`.

### OpenBao PKI

**Build**
- `ensureOpenBaoPKI`, serialized per OpenBao container (`openbaoPKIMu`): enable the `pki` mount,
  tune max-lease-ttl 87600h; with no CA yet, stage the Intranet CA key and certificate as
  `/etc/openbao.d/pki-ca-bundle.pem` (0600), `bao write pki/config/ca pem_bundle=@…`, delete the
  bundle. On every call: `config/urls` (issuing and CRL under `<addr>/v1/pki/`), issuer
  `leaf_not_after_behavior=truncate`, roles `dbcanvas` and `psmdb` (psmdb sets
  `organization=PSMDB`) with `allow_any_name`, `enforce_hostnames=false`, IP SANs, wildcards,
  server and client flags, `key_type=any`, `require_cn=false`, ttl 2160h, max_ttl 26280h; policy
  `pki-dbcanvas` allowing `pki/sign/dbcanvas`, `pki/sign/psmdb` and read `pki/cert/ca`.
- Runs at deploy when the node's `pki` option is on, or on demand for a Kubernetes cert-manager
  issuer, which gets an AppRole (`openbaoPKIAppRole`: token_policies `pki-dbcanvas`, token_ttl 20m,
  max 1h, `secret_id_ttl=0`, unlimited uses) and a Vault Issuer.
- Sign path: `pki/sign/psmdb` for psmdb, else `pki/sign/dbcanvas` (`openbaoPKISignPath`).
- A failure during the node deploy is logged ("PKI NOT set up") and the node stays running.

**Contracts** config key `pki` = `{mount, role, policy, signPath, subject}`; design field `pki`.

**Decisions**
- The mount holds the Intranet root itself, not an intermediate — because PXC SST runs
  `openssl verify -CAfile ca.crt tls.crt`, which checks only the first certificate against only the
  CA file; with an intermediate every joiner fails SST.
- AppRole, not a token — because cert-manager's Vault issuer never renews tokens and OpenBao caps
  token life at 32 days.
- A separate `psmdb` role with O=PSMDB — because a `sign` role takes subject fields from the role
  and mongod requires matching O/OU/DC for x509 member auth.
- `sign`, not `issue` — so clients keep their private keys and any key type is accepted.

**Check** `k3dissuer_test.go` `TestOpenBaoPKIPolicy`, `TestOpenBaoPKISignPath`.

### Data-at-rest encryption keyed to OpenBao

**Build**
- Each encrypted server gets its own KV mount, a same-named policy and a periodic token
  (`bao token create -policy=<mount> -period=768h`) minted on the OpenBao node
  (`provisionVaultMount`). Mount names (`vaultMountFor`): `mysql-<host>` (kv v1 for PS 5.7, else
  kv-v2), `mongodb-<host>` (kv-v2), `postgresql-<host>` (kv-v2).
- `waitOpenBaoReady` waits for `running` with an address and root token; fails on a deploy error.
- Clients verify OpenBao with the Intranet CA already in the node's trust store (`caAnchorFor`); a
  non-TLS OpenBao needs no CA.
- MySQL family (`prepareMySQLVault`, staged before mysqld's first start): 8.4+ → component:
  `component_keyring_vault.cnf` (JSON: timeout 15, vault_url, secret_mount_point, version AUTO,
  token, vault_ca) written into `plugin_dir` found from `mysqld --no-defaults --verbose --help`
  (fallback: a search excluding `*/debug/*` and `*xtrabackup*`), manifest `mysqld.my`
  `{"components":"file://component_keyring_vault"}` beside the mysqld binary; 5.7 and 8.0 →
  plugin: `/var/lib/mysql-keyring/keyring_vault.conf` (0600 mysql) and node config lines
  `early-plugin-load=keyring_vault.so`, `keyring_vault_config=…`. Both add
  `default_table_encryption=ON`. The options are returned to the caller to land in the node's own
  config file. After start `verifyMySQLVault` checks the component (Active) or plugin (ACTIVE) and,
  on the writable member, creates and drops `dbcanvas_tde_check.probe` encrypted.
- PSMDB (`prepareMongoVault`): mongod.conf security block `enableEncryption: true` + `vault`
  `{serverName, port 8200, secret <mount>/data/<host>, tokenFile /etc/mongo/vault.token,
  serverCAFile}` or `disableTLSForTesting: true`; token file 0600 owned by mongod; staged before
  mongod's first start.
- PostgreSQL registers its pg_tde provider from SQL after start.
- Frames: PXC and Percona Server replication (`mysql`) are encrypted as a unit with a mount per
  member; Patroni through pg_tde (`vaultFrameIssues`).
- Config key `vault` (never carries the token); Encryption tab on the node.

**Contracts** design `enableVault`, `openbaoNodeId` on nodes ps, psm, pg and frames pxc, mysql,
patroni; exclusive with `keyringFile`; compose link `vault` (frame flag for clusters, node flag
only for standalone nodes).

**Decisions**
- One mount per server, never per cluster — because a secret mount point must serve one instance,
  or keys are lost or disclosed; PXC members keep their own master keys.
- Keyring staged before the first start — because InnoDB writes the master key id into tablespaces
  at creation, a PXC restart costs IST/SST, and PSMDB enables encryption only on an empty dbPath.
- Options returned to the node's own config writer — because `/etc/my.cnf` is not read on Ubuntu.
- `early-plugin-load` — because the keyring must be up before InnoDB opens its first tablespace.
- `default_table_encryption=ON` — so later tables are encrypted without `ENCRYPTION='Y'`.
- The smoke test writes an encrypted table — because a keyring with a wrong mount or token fails
  only at the first key.

**Pitfalls**
- A component `.cnf` next to mysqld instead of in `plugin_dir` leaves the component Disabled and the
  first encrypted table kills the server.
- `find` returns PXC's debug build first; exclude it.
- mongod refuses a group- or world-readable token file.
- The 5.7 plugin has no `secret_mount_point_version` and needs KV v1.

**Check** `dbvault_test.go` `TestVaultMountFor`, `TestMySQLKeyringPluginConf`,
`TestMySQLKeyringComponentConf`, `TestMySQLKeyringStageScriptsRunBeforeTheServerDoes`,
`TestMySQLKeyringVerifyScriptProvesTheKeyRoundTrips`, `TestMySQLVaultMountIsPerServer`,
`TestMySQLVaultOptions`, `TestKeyringOptionsLandInTheNodeConfig`, `TestMongoVaultBlockInConf`,
`TestVaultIssues`, `TestVaultFrameIssues`, `TestEncryptedPXCTurnsOnClusterTraffic`.

### Samba AD DC node

**Build**
- Type `sambaad`, one per stack, always the Ubuntu 24.04 systemd image whatever the design says.
- Realm = upper(DOMAIN); workgroup = upper(first DNS label); base DN from DOMAIN; admin
  `Administrator` / the node password `SAMBA_PASSWORD`; bind account
  `CN=ldapbind,CN=Users,<baseDN>` with a generated password reused on redeploy.
- Deploy (`provisionSambaNode`): wait for the Intranet → privileged container, aliases {host,
  fqdn}, DNS = Intranet → wait for systemd → `trustIntranetCA` → optional apt proxy → install samba,
  smbclient, krb5-user, winbind, libnss-winbind, libpam-winbind, ldb-tools, ldap-utils, dnsutils,
  openssl (with recommends; debconf default realm), disable smbd, nmbd and winbind →
  `samba-tool domain provision --use-rfc2307 --server-role=dc --dns-backend=SAMBA_INTERNAL` with
  `dns forwarder = <Intranet IP>` (skipped when `sam.ldb` exists) → add `ldap server require strong
  auth = no` → write `/etc/krb5.conf` (kdc and admin_server = DC FQDN, `dns_lookup_kdc true`,
  `rdns false`) → optional TLS → `systemctl enable --now samba-ad-dc` and wait for an anonymous
  LDAP rootDSE → create `ldapbind` (no expiry) → `running` → DNS.
- TLS (`generateCert`, `sambaApplyCert`): a certificate (O=DBCanvas, CN=fqdn, SAN fqdn) signed from
  the staged Intranet CA into `/var/lib/samba/private/tls/{cert,key,ca}.pem`, TTL in minutes,
  hours or days (default 365 days, minimum 1 day); Samba serves LDAPS on 636 from those default
  paths. Reissue with `POST …/samba/cert`, then restart samba-ad-dc.
- Management (`samba_mgmt.go`): users via `ldbsearch` on sam.ldb (non-computer, non-critical,
  hiding `svc-*`); create, update, password (≥ 6 characters), delete via samba-tool; groups list
  hides critical objects and DnsAdmins/DnsUpdateProxy; group create, members, delete; krb5.conf
  download; targets = FQDNs of the stack's PostgreSQL nodes (pg, patroni, repmgr, pgstream, spock)
  and MongoDB nodes (psmdb, psmrs, psm); principals list (`postgres/` and `mongodb/` SPNs);
  creating a principal makes account `svc-<service>-<shorthost>` (no expiry) with SPN
  `<service>/<fqdn>`; keytab export via `samba-tool domain exportkeytab`, served as
  `<service>_<fqdn>.keytab`.
- The directory starts clean except AD built-ins and `ldapbind`.

**Contracts**
- `GET|POST /api/stacks/{id}/nodes/{nid}/samba/users`, `POST …/samba/users/update`,
  `…/samba/users/password`, `…/samba/users/delete`; `GET|POST …/samba/groups`,
  `POST …/samba/groups/members {group, uids:"a,b"}`, `POST …/samba/groups/delete`;
  `GET …/samba/krb5`; `GET …/samba/targets`; `GET|POST …/samba/principals {service:
  postgres|mongodb, fqdn}`; `GET …/samba/keytab?principal=`; `POST …/samba/cert {value, unit}`.
- Config `{image, os, osVersion, arch, hostname, fqdn, domain, realm, workgroup, baseDN, adminUser,
  bindDN, generateCert, useProxy, tls}`; secrets `{adminPassword, bindPassword}`.
- Env `SAMBA_PASSWORD` (must meet AD complexity). Compose kind `sambaad` (PinOS ubuntu 24.04);
  links `ldap` and `kerberos` use it.

**Decisions**
- `ldap server require strong auth = no` — so databases' plain `ldap://` simple binds work.
- Install with recommends — because the `samba-ad-provision` templates come as a recommended
  package.
- The DNS forwarder is the Intranet — so the DC resolves the stack's names.

**Pitfalls**
- The OS family is fixed together with the version; pairing the design's OS with 24.04 names an
  image that does not exist.

**Check** `compose_test.go` `TestComposeSambaAndKerberosWithIntranetLDAP`.

### Directory sign-in

**Build**
- `resolveDirectory` waits up to 5 min for the chosen directory (`intranet` or `sambaad`) to be
  running. Samba: FQDN, realm, base DN, bind = `ldapbind`, attribute `sAMAccountName`. Intranet:
  `intranet.<domain>`, base `ou=People,<baseDN>`, bind = the LDAP admin DN and password from the
  Intranet's secrets, attribute `uid`.
- `applyDirectoryAuthStep`: LDAP from `ldapDirNodeId` when `ldapAuth`; Kerberos (pg and psm only;
  not offered on Percona Server)
  always from the stack's Samba DC: create principal `<postgres|mongodb>/<node fqdn>`, export the
  keytab, copy the DC's krb5.conf to `/etc/dbcanvas.krb5.conf` and the keytab to
  `/tmp/dbcanvas.keytab` in the database container. Persists `dirAuth`.
- PostgreSQL (`pgDirAuthScript`, config folder from `pgConfDir`): lines tagged
  `# dbcanvas-dirauth`: `host all postgres 0.0.0.0/0 scram-sha-256`; with Kerberos
  `hostgssenc all all 0.0.0.0/0 gss include_realm=0` and `krb_server_keyfile`; with LDAP
  `host all all 0.0.0.0/0 ldap ldapserver=… ldapbasedn=… ldapbinddn=… ldapbindpasswd=…
  ldapsearchattribute=…`; inserted with awk before the first scram catch-all, or at the top;
  `pg_reload_conf()`. Keytab at `/var/lib/pgsql/dbcanvas.keytab` (Oracle Linux) or
  `/var/lib/postgresql/dbcanvas.keytab` (Ubuntu).
- Percona Server (`mysqlDirAuthScript`, LDAP only): a `# dbcanvas-dirauth-begin/end` block in
  `/etc/my.cnf` with `plugin-load-add=authentication_ldap_simple.so`, server host, bind base DN,
  search attribute, root DN and password; restart, verify ACTIVE, revert on failure. `RESTART=0`
  only writes the block.
- PSMDB (`mongoDirAuthScript`, python3): `security.ldap` (servers, `transportSecurity none`, bind
  `queryUser`/`queryPassword`, `userToDNMapping` `<base>??sub?(<attr>={0})`);
  `setParameter.authenticationMechanisms` SCRAM-SHA-256,SCRAM-SHA-1 [+PLAIN] [+GSSAPI and
  `saslHostName: <fqdn>`]; Kerberos installs cyrus-sasl-gssapi, keytab `/etc/mongod.keytab`, a
  systemd drop-in with `KRB5_KTNAME`; restart mongod.
- Failures are logged "directory authentication skipped" and do not fail the node. The Directory
  Login tab renders from `dirAuth`.
- MySQL cluster frames (`mysql`, `pxc`) carry `ldapAuth`, `ldapDirNodeId`, `enableOIDC`,
  `keycloakNodeId`, `oidcRealm` on the frame; `clusterAuthMember` copies them onto each member
  (Kerberos off, OS and PS major from the frame):
  - Async replication (`mysqlFrameAuth`, after replication runs): LDAP on replicas, then the
    primary (restart each); OIDC on replicas first (plugin only), then the primary alone creates
    the schema and accounts, skipped if any replica failed; then restart each replica's IO thread
    (`STOP/START REPLICA|SLAVE IO_THREAD`, SLAVE on 8.0) and wait for `IO_Running: Yes`. Scope
    `primary`, `primaryFQDN` recorded.
  - A replica joining later (`mysqlJoinAuth`) loads only plugins live on another member
    (`clusterAuthLive` reads the members' `dirAuth`/`oidc`); accounts come with the copied data.
  - PXC bootstrap member (`pxcBootstrapAuth`): configured while alone under `mysql@bootstrap`,
    creates the OIDC accounts (scope `galera`).
  - PXC joiner (`pxcStageAuth`, not arbitrators): writes the option blocks before first start, only
    for logins live elsewhere; SST brings the accounts.
  - Failures are logged and skipped.

**Contracts**
- Design `ldapAuth`, `ldapDirNodeId`, `kerberosAuth` (nodes ps, pg, psm; pmm for LDAP).
- Config `dirAuth` = `{enabled, ldap, kerberos, dirType, dirFQDN, nodeFQDN, realm, userAttr,
  scope, primaryFQDN}`; per member `scope` is `primary` or `galera`.
- Validation: `dirAuthIssues` (LDAP needs a selected directory; Kerberos needs a `sambaad` node);
  `frameAuthIssues` (LDAP needs a directory and not 5.7; OIDC needs a linked SSL Keycloak and a
  supported series and minor; PXC "latest" resolved through `catalogNewest`).

**Decisions**
- LDAP and Kerberos coexist on PostgreSQL — because a Kerberos client uses `gssencmode=require`
  (matches `hostgssenc`) and a password client falls through to the ldap line.
- The `postgres` superuser keeps scram — so the app's own access survives.
- MySQL LDAP settings live in `/etc/my.cnf` — because they are startup-only and `my.cnf.d` is not
  included.
- `saslHostName` is set — because mongod otherwise builds a short-hostname acceptor principal.
- Plugins on every member first, accounts once last — because `CREATE USER … IDENTIFIED WITH
  auth_openid_connect` on a server without the plugin stops a replica's SQL thread or gets a
  Galera member voted out.
- The PXC bootstrap member is configured while alone — because restarting `mysql@bootstrap` after
  others joined bootstraps a second cluster.
- Replica receiver threads restart after the primary's restart — because replicas otherwise wait
  `SOURCE_CONNECT_RETRY` (60 s) and the cluster reports running while disconnected.

**Pitfalls**
- Ubuntu keeps `pg_hba.conf` under `/etc/postgresql`, not the data folder.
- Ubuntu images have no python3; the PostgreSQL hba edit uses awk.
- With both `ldap` and `kerberos` composed, overwriting `ldapDirNodeId` would send LDAP to the DC.
- PXC 9.7 "latest" may trail the release that added `auth_openid_connect`; check the catalogue.

**Check** `dbauth_hba_test.go` `TestPGHBAEditPlacesTheRules`; `dbauth_pg_test.go`
`TestPGKeytabPath`, `TestPGDirAuthScriptFindsTheConfigDirectory`; `clusterauth_test.go`
`TestFrameAuthIssues`, `TestComposeClusterAuthOnFrame`, `TestComposeClusterOIDCVersionRefused`,
`TestClusterAuthScriptModes`.

## PMM

The monitoring server (PMM 3) with the stack's certificate, mail, directory and single sign-on, the
client registration every database engine runs when it points `pmmNodeId` at it, and PMM 2 as a
separate end-of-life type that nothing monitors into.

### PMM 3 server

**Build**
- Image `percona/pmm-server:<tag>`; tag = the node's `version`, else the catalogue's default tag,
  else `3` (`pmmImage`). An unknown tag is a validation warning.
- Architecture (`pmmArch`): a deployed PMM keeps its stored arch; amd64 requested → amd64;
  otherwise the registry's platform list (`/distribution/<ref>/json`, cached 1 h, falling back to
  a local image's arch) decides: an arm64 image exists → arm64; explicit arm64 without one → error;
  automatic without one → amd64 under emulation with an info issue (`pmmArchIssues`). arm64 images
  exist from 3.10.0.
- Container: hostname = the stack host name, platform `linux/<arch>`, named volume
  `<instancePrefix>pmm-<stack>-<node>` on `/srv`, 8080 and 8443 published to automatic host ports
  reused across redeploys and upgrades, DNS = Intranet. Wait for `/v1/server/readyz` 200 (180 s).
- Admin password (`pmmSecrets`): the previous secret, else the node's `adminPassword` as given,
  else `pmmPolicyPassword(PMM_ADMIN_PASSWORD)`; a stored value equal to the raw environment
  password is upgraded through the policy. Set with `change-admin-password`. The policy adds `A`,
  `a`, `1` or `_` for a missing kind and pads with `0` to 12 characters. `dbcanvas passwords`
  stores and shows the policy form.
- Grafana SMTP: replace `[smtp]` in `/etc/grafana/grafana.ini` with host `intranet.<domain>:25`,
  skip_verify, NoStartTLS, from `admin@grafana.localhost`; `supervisorctl restart grafana`.
- Certificate: with `generateCert` (designer default true; compose default true unless
  `opt.generateCert=false`; a deployed PMM keeps what it had) wait for the CA, stage it as uid 1000
  into `/tmp`, and `pmmCertScript` archives `/srv/nginx` certificates to
  `/srv/nginx/archive/<ts>`, signs CN `<alias>.<domain>` with SANs alias, alias.domain, `pmm`,
  localhost, 127.0.0.1 for 365 days, keeps dhparam and restarts nginx. Reissue with
  `GET|POST /api/stacks/{id}/nodes/{nid}/pmm/cert` (`{value, unit}`, default 365 days; marks
  `generateCert` true).
- LDAP (`ldapAuth`, `pmmConfigureLDAP`): `/etc/grafana/ldap.toml` against the chosen directory over
  plain ldap:389 (bind DN and password from `resolveDirectory`, search filter `(<attr>=%s)`,
  attributes givenName, sn, `<attr>`, memberOf, mail; group_dn `*` → Editor); `[auth.ldap]`
  enabled with allow_sign_up. Config key `ldap` `{enabled, dirType, dirFQDN, userAttr, loginUrl
  https://<fqdn>:8443/graph/login}`. A failure is only logged.
- OIDC (`enableOIDC`, `pmmConfigureOIDC`, through `ensureKeycloakClientUsers`): Keycloak must have
  SSL; realm = `oidcRealm` or `dbcanvas`; confidential client `pmm`, standard flow, redirect
  `https://<fqdn>:8443/graph/login/generic_oauth`; groups `pmm-admins` and `pmm-viewers`; users
  alice (admin) and bob (viewer). grafana.ini gets `root_url = https://<fqdn>:8443/graph/` and
  `[auth.generic_oauth]` (scopes `openid profile email`, auth, token and userinfo URLs from the
  issuer, `role_attribute_path contains(groups[*],'pmm-admins') && 'Admin' || 'Viewer'`,
  `use_pkce`, `allow_sign_up`, `tls_skip_verify_insecure = true`), then
  `supervisorctl restart grafana`. Config key `oidc`. A failure is only logged.
- After `running`, `pmmRegisterWaitingProxySQL` registers every running ProxySQL node whose own or
  frame's `pmmNodeId` is this PMM.
- Removing the node removes its data volume.
- Panel tabs: Overview, Access, LDAP (only with LDAP enabled), Keycloak SSO (only with OIDC
  enabled), Certificate.

**Contracts**
- Type `pmm`; compose kind `pmm` (link `oidc`, `cert` accepted). Fields `version`,
  `adminPassword`, `generateCert`, `ldapAuth`, `ldapDirNodeId`, `enableOIDC`, `keycloakNodeId`,
  `oidcRealm`, `arch`.
- Config `{image, version, arch, hostname, fqdn, alias, adminUser, httpPort, httpsPort, smtpHost,
  generateCert, services, ldap, oidc}`. `GET /api/catalog/pmm`. Env `PMM_ADMIN_PASSWORD`.

**Decisions**
- An Intranet-CA certificate by default — because PMM's own is self-signed and the stack's desktop
  browser would stop at a warning.
- `/srv` on a named volume — because an upgrade recreates the container and an empty `/srv` loses
  the Grafana database and signing key ("session closed").
- Host ports and arch kept across redeploys — because URLs must survive upgrades and the data
  volume is tied to the arch it was built with.
- The CA staged as uid 1000 — because nginx and openssl run as the pmm user and must read the key
  and delete it from sticky `/tmp`.
- Grafana OAuth requests no `groups` scope — because Keycloak rejects unknown scopes
  (invalid_scope); the groups claim comes from a client mapper.
- `tls_skip_verify_insecure` for OAuth — because the PMM image's `/etc/pki` is read-only for its
  user.

**Pitfalls**
- PMM 3's Grafana refuses a password without upper case, lower case, digit and symbol, or shorter
  than 12 characters (`pmmPolicyPassword`).
- The PMM URL given to pmm-admin percent-encodes the credentials (`pmmServerURL`), or
  `invalid userinfo` aborts every registration.

**Check** `pmm_test.go` `TestPMMPolicyPassword`, `TestPMMWatchedProxySQL`; `pmmarch_test.go`
`TestPMMArch`; `compose_test.go` `TestResolvePMMVersion`, `TestComposePMMCertificateDefault`,
`TestComposePMMCertificateKeepsDeployed`; `nodepasswords_test.go`
`TestPMMAdminPasswordShownAsPMMUsesIt`.

### PMM client registration

**Build**
- Relation `monitor` = field `pmmNodeId` on a node or frame, pointing at a `pmm` node, never at
  `pmm2`.
- `pmmServerFor(st, doc, id)` returns the PMM's FQDN and admin credentials only when that node is
  running. MongoDB waits for it up to the deploy timeout (`mongoWaitPMM`); other engines register
  only when it is already running.
- Every registration script: install `pmm-client` from percona-release `pmm3-client` when missing →
  `systemctl enable --now pmm-agent` → `pmm-admin config --force --server-insecure-tls
  --server-url=https://admin:<pw>@<pmm-fqdn>:8443` → `pmm-admin remove <type> <name>` →
  `pmm-admin add …`. The service name is the node label (Valkey: the host name).
- Per engine:

| Engine | Registration |
|---|---|
| MongoDB | user `pmm` with role `pmmMonitor` (dbHash, find, listIndexes, listCollections, collStats, dbStats, indexStats on all; find on `system.version`; stats on `system.profile`) + `read@local` + `clusterMonitor`, + `directShardOperations` on 8.x; `add mongodb --host=127.0.0.1 --port=27017 [--cluster=<replica set or frame label>] --enable-all-collectors` |
| MySQL family | `add mysql --username=pmm --socket=/var/lib/mysql/mysql.sock --query-source=$QS` |
| PostgreSQL | `add postgresql --username=pmm --host=127.0.0.1 --port=5432 $QSFLAGS` |
| ProxySQL | `add proxysql` with the admin credentials on 127.0.0.1:6032 |
| HAProxy | `add haproxy --listen-port=7000` |

- MongoDB installs pmm-client during node preparation only when `pmmNodeId` is set.
- `POST /api/stacks/{id}/frames/{fid}/pmm {pmmNodeId}` applies or removes monitoring on the running
  members of a PXC frame.

**Contracts** `pmmNodeId`; `POST /api/stacks/{id}/frames/{fid}/pmm`; env `PMM_PASSWORD` (the
database monitoring user's password); PMM admin from the PMM node's secrets.

**Decisions**
- Registration is best-effort — because a serving database must not fail its deploy over
  monitoring.
- PMM registers waiting ProxySQL nodes when it comes up — because a redeploy leaves running
  ProxySQL nodes alone.

**Pitfalls**
- Remove before add, so a redeploy is idempotent; `pmm-admin config` needs pmm-agent running.

**Check** `pmm_test.go` `TestPMMWatchedProxySQL`; deploy a monitored node and confirm it in the PMM
inventory.

### PMM 2

**Build**
- Type `pmm2`, offered by the designer only with the `EOL` switch on (a presentation switch). Fixed
  version list 2.25.0–2.44.1, default 2.44.1 (`pmm2Versions`); an unknown version is a validation
  error and a deploy failure.
- Pulls `percona/pmm-server:<tag>` for `linux/amd64`, waits for the Intranet, volume
  `<prefix>pmm2-<stack>-<node>` on `/srv`, publishes 80 and 443 to automatic host ports kept across
  redeploys, waits for `/v1/readyz` on port 80 (240 s), sets the admin password
  `PMM_ADMIN_PASSWORD` with `change-admin-password` or, when that is missing,
  `grafana-cli … admin reset-admin-password`, then checks `/v1/version`. No certificate, SMTP, LDAP
  or OIDC.

**Contracts** type `pmm2` (not a compose kind); field `version`; config `{image, version,
hostname, fqdn, adminUser, httpPort, httpsPort}`; `GET /api/catalog/pmm2` → `{versions, default}`;
env `EOL`, `PMM_ADMIN_PASSWORD`.

**Decisions**
- A separate type — because ports, client and API differ from PMM 3.
- amd64 only — because no arm64 2.x image exists.

**Pitfalls**
- Every association picker and provisioner looks for type `pmm`; that is what keeps `pmm2`
  unmonitorable.

**Check** `compose_test.go` (`pmm2` is an unknown kind); `eol_test.go`.

## Object and block storage

SeaweedFS gives a stack an S3 endpoint for backups, with a Buckets tab to browse and move objects;
Ceph gives Kubernetes frames network block volumes that can grow.

### SeaweedFS node

**Build**
- Image `chrislusf/seaweedfs:latest` on the node platform, command `weed server -dir=/data -s3
  -s3.config=/etc/seaweedfs/s3.json` (+ `-s3.cert.file`, `-s3.key.file` with TLS). Only the 8080
  web UI is published; S3 8333 and the filer 8888 stay on the stack network.
- `s3.json`: one identity named after the access key (`accessKey`, default `seaweedfs`), its secret
  (`secretKey`, else 40 generated hex, kept across redeploys), actions Admin, Read, Write, List,
  Tagging. Staged into the created, not started container as 0644 via tar.
- TLS (`tls`): a certificate issued in Go before start (`signTLSCert`), signed by the Intranet CA
  with `generateCert`, else self-signed; SANs fqdn and host; TTL from `certTtl*`; staged to
  `/etc/seaweedfs/tls/s3.{crt,key}` 0644. Internal endpoint `http(s)://<fqdn>:8333`.
- Buckets: 1–10 (`buckets`, fallback `bucket`, deduplicated); each created with `weed shell
  s3.bucket.create` and verified with `s3.bucket.list`, retried, which doubles as the readiness
  gate. The first bucket is the default (`bucket` in config). Consumers pick theirs with
  `seaweedfsBucket` (`pickSeaweedBucket`).
- Region fixed `us-east-1`.
- `seaweedTLSBundle` = Intranet CA + the node's S3 certificate, for clients that ignore the system
  store (barman-cloud, AWS CLI). `seaweedNodeAtEndpoint` maps an endpoint URL's host to a node.
  Consumers wait with `waitSeaweedRunning` and `waitSeaweedBucket`.
- Validation: at least 1 and at most 10 buckets, names `^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$` without
  `..`, `.-`, `-.`; a consumer's bucket must exist on the node.
- Panel tabs: Overview, Access, Buckets, Backups.

**Contracts**
- Type `seaweedfs`, compose kind `seaweedfs` (scalars `buckets`, `tls`; cert). Fields `accessKey`,
  `secretKey`, `buckets`, `bucket`, `tls`, `generateCert`, `certTtlValue`, `certTtlUnit`.
- Config `{image, hostname, fqdn, alias, accessKey, bucket, buckets, region, webPort,
  internalEndpoint, tls, generateCert}`; secrets `accessKey`, `secretKey`.
- Relation `backup` (`seaweedfsNodeId`), used by PBM, pgBackRest, Barman, XtraBackup and the
  Kubernetes operators.

**Decisions**
- Scripts run with `sh -c` (`runShStep`) — because the image is Alpine without bash.
- Config and key files are 0644 — because weed runs as a non-root user; the container is the trust
  boundary.
- A CA + own certificate bundle for Python clients — because botocore uses certifi, not `/etc/pki`.

**Pitfalls**
- Stage `s3.json` and the TLS files before the first start.
- A consumer naming a bucket the node lacks fails at its first upload unless validation catches it.

**Check** `seaweedfs_test.go` `TestSeaweedBuckets`, `TestPickSeaweedBucket`,
`TestSeaweedBucketIssues`, `TestS3EndpointHost`; `compose_test.go`
`TestComposePgBackRestTurnsOnSeaweedTLS`.

### Buckets tab and file manager

**Build**
- Everything runs inside the SeaweedFS container against the filer on localhost:8888; a bucket is
  the filer folder `/buckets/<bucket>`. User values reach scripts only through the exec environment
  (`$BUCKET`, `$KEY`, `$TMP`), URL-encoded per segment.
- List: the filer's JSON listing, 200 entries per page, paging by `lastFileName`; the status code is
  appended to the output; 404 → "no such folder"; a curl failure → "filer is not answering yet".
  Object fields `name, path, size` (files), `modified` (RFC 3339), `dir`.
- Paths: trimmed, ≤ 1024 characters, any `.` or `..` segment refused (`cleanSeaweedPath`).
- Download: HEAD first (a folder has no ETag), stage with curl to `/data/.dbcanvas-tmp/<32 hex>`,
  stream out through `GetArchiveStream` as `application/octet-stream` with an RFC 5987 file name;
  the temp file is removed on a non-cancelled context.
- Upload: multipart (field name = relative path), size limit = the node upload ceiling; all files
  staged as one tar stream first, then posted to the filer one by one (folders created implicitly).
- Transfer: copy single objects (folders refused) into another bucket on the same node or on
  another running SeaweedFS node; the same node and bucket is refused; across nodes the staged
  file's archive stream is piped into the destination container.
- Delete: stat every key before deleting any; folders need `recursive` (filer `?recursive=true`).
- A stopped node answers 409 "the SeaweedFS node is not running". An unknown bucket falls back to
  the default.
- UI: the Buckets tab and a two-pane file manager ("Files…" on the tab, or the node menu's Open ›
  `Buckets`).

**Contracts**

| Method | Path | Answer |
|---|---|---|
| GET | `/api/stacks/{id}/nodes/{nid}/seaweed/objects?bucket=&path=&after=` | `{bucket, path, objects, more, after}` |
| GET | `…/seaweed/download?bucket=&path=` | the file |
| POST | `…/seaweed/upload` (multipart `bucket`, `path`, files) | |
| POST | `…/seaweed/transfer` `{bucket, paths, toNodeId, toBucket, toPath}` | `{copied, toBucket, toPath}` |
| POST | `…/seaweed/delete` `{bucket, paths, recursive}` | `{bucket, deleted}` |
| GET | `/api/stacks/{id}/seaweed/nodes` | `{nodes:[{id, label, buckets}]}` |

**Decisions**
- The filer, not S3 — because S3 needs SigV4 signing (no AWS SDK in the module) and 8333 is not
  published; filer-written objects are ordinary S3 objects.
- Staging through container disk under `/data` — because objects live in volume needles, not
  files, and this streams without being bounded by memory.
- An unknown bucket falls back to the default — because it means a stale panel.

**Pitfalls**
- Detect folders by the missing ETag, not the content type (an uploaded `.html` is a file).
- The filer's DELETE answers 204 for a missing key; stat first.

**Check** `seaweedfs_browse_test.go` `TestCleanSeaweedPath`, `TestFilerListingParsesDirsAndFiles`;
`seaweedfs_files_test.go` `TestParseSeaweedHead`, `TestSeaweedStatus`, `TestSeaweedFilerEnv`,
`TestSeaweedTempPath`, `TestSeaweedConfigOf`, `TestSeaweedRecurseQuery`.

### Ceph node

**Build**
- Image `quay.io/ceph/ceph:v19.2.6` on `k8sPlatform()`. The bootstrap script
  `/usr/local/bin/dbcanvas-ceph` is staged before start and is the container command; it is
  re-entrant:
  - first run: ceph.conf (cephx, pool size 1, chooseleaf 0, BlueStore on a sparse file of
    `cephOsdSizeGb` GB, default 20, 5–1000), AES keys only, a monmap with AES ciphers, mon `a`,
    mgr `x`, OSD 0, pool `rbd` (32 PGs, size 1, `rbd pool init`), user `client.k8s` (profile rbd
    on the pool);
  - every run: start the daemons, move the monitor if the container IP changed, mute the six
    `AUTH_INSECURE_*` health checks, wait for HEALTH_OK, write
    `/var/lib/ceph/dbcanvas/{k8s.key, fsid, ip, ready}`, and stay up while ceph-mon runs.
- The provisioner waits up to 5 min for the ready file and stores fsid, monitor `<ip>:6789`, pool,
  OSD size and user in config, the k8s key in secrets.
- Consumer contract (a K3D frame with `k3dStorage: "ceph"` and `cephNodeId`): the cluster is created
  with `--volume /dev:/dev@all --volume /lib/modules:/lib/modules:ro@all --k3s-arg
  --disable=local-storage@server:*`; before the operator, Ceph CSI chart `ceph-csi-rbd` 3.18.1 from
  `https://ceph.github.io/csi-charts` in namespace `ceph-csi-rbd`, storage class `ceph-rbd`
  (default and the only one), mapOptions `ms_mode=legacy`, imageFeatures `layering`,
  allowVolumeExpansion, reclaim Delete; it waits for the provisioner Deployment and the node-plugin
  DaemonSet. `waitCephReady` reads the monitor IP from the container, not the stored config.
- `k3dStorageGb` sets the operator's data volume size; on Ceph the release's growth switch is added
  (`enableVolumeExpansion` from PXC 1.16.0, PSMDB 1.18.0, PS 0.11.0;
  `storageScaling.enableVolumeScaling` from PXC 1.20.0, PSMDB 1.22.0, PS 1.2.0; PostgreSQL grows
  through `dataVolumeClaimSpec`).
- Panel: `GET /api/stacks/{id}/nodes/{nid}/ceph` → health, checks, total, used and provisioned
  bytes, each RBD image with provisioned and used bytes and its PVC name and namespace, and
  `ceph -s`.
- Validation: OSD size range; storage `""`, `local` or `ceph`; ceph needs a Ceph node; refused for
  OpenEverest; warnings when the volume size exceeds the OSD or the operator cannot grow volumes.

**Contracts** type `ceph` (not a compose kind); field `cephOsdSizeGb`; frame fields `k3dStorage`,
`cephNodeId`, `k3dStorageGb`; relation `storage`; config `{image, hostname, fqdn, fsid, monitor,
pool, osdSizeGb, user}`; secrets `userKey`.

**Decisions**
- A hand bootstrap instead of cephadm — because cephadm needs systemd and its own container
  runtime.
- Classic AES keys only — because the kernel RBD client rejects Squid's aes256k ("secret too big").
- `ms_mode=legacy` — because the kernel cannot decode Squid's OSD map over msgr2.
- Host `/dev` mounted into k3s nodes — because a privileged container's `/dev` is a start-time
  snapshot and new `/dev/rbdN` devices never appear.
- local-path disabled — so Ceph is the only and default class and a k3s restart cannot bring a
  second default back.
- The monitor is given by IP — because the CSI node plugin runs on the k3s node network, where
  stack names do not resolve.

**Pitfalls**
- A container restart can change the IP; the bootstrap re-injects the monmap and readers take the
  current IP (`MonitorMoved`).

**Check** `ceph_test.go` `TestDataVolumeSizeLandsWhereEachOperatorReadsIt`,
`TestVolumeGrowthIsSpelledPerRelease`, `TestQuantities`, `TestGrowPatchCoversEveryDataVolume`,
`TestCephFrameChecks`, `TestCephCSIMapsTheWayTheKernelCan`.

## Repository node

A per-stack mirror of the Percona packages, container images and operator releases the stack
uses, so nodes install from inside the stack. Nodes and frames point at it with
`repositoryNodeId`; package managers on those nodes are redirected to it transparently.

### Repository server and sync

**Build**
- One privileged container, image `dbcanvas-systemd:ubuntu-24.04-<arch>-<release>`
  (`repositoryImage`). Two servers: nginx on 80 (package trees, Helm chart repository, operator
  manifests, a browsable `index.html`, autoindex) and the distribution `docker-registry` on 5000;
  nginx also proxies `/v2/` to 127.0.0.1:5000.
- Both ports are published with `Auto` host ports; a redeploy reuses the previous ones from the
  stored config (`repoReadPorts`).
- Named volume `<prefix>repo-<stackID>-<nodeID>` on `/var/lib/dbcanvas-repo` (`repoDataVolume`)
  holds `www/`, `registry/` and `gnupg/`; a redeploy keeps the content, the signing key and the
  later additions (`cfg.Added`, `cfg.Contents` copied from the old config).
- The FQDN `<host>.<DOMAIN>` is both an Intranet record and a Docker network alias
  (`Aliases: {host, fqdn}`).
- Deploy: wait for the Intranet → create the container → point the resolver at the Intranet → wait
  for systemd → `trustIntranetCA` → optional apt proxy → install nginx, docker-registry, skopeo,
  createrepo-c, dpkg-dev, apt-utils, gnupg, curl, zstd, xz → configure → DNS → first sync. The node
  is `running` only after the first sync.
- Configure creates a GPG key once (`DBCanvas Repository <label> <repo@<domain>>`, rsa3072, no
  expiry) on the volume and exports `/dbcanvas-repo.gpg` and `/dbcanvas-repo.asc`; downloads
  `PERCONA-PACKAGING-KEY` to `/percona/yum/`.
- Content: OS targets (`oraclelinux-8/9/10`, `ubuntu-22.04/24.04`, `debian-12/13`; default
  `oraclelinux-9`), architectures (`amd64`/`arm64`; default `platformArch()`), package specs,
  extra images, operator releases, optional debug packages.
- Package spec `{repo, versions[], packages[]}`:
  - versions empty → the newest build of each package; `"*"` → every build; otherwise version
    prefixes matched on component boundaries against both RPM and Debian spellings (epoch dropped,
    `-` read as `.`), so `8.4.7-7.1` matches `8.4.7-7.1.el9` and `8.4.7-7-1.noble`, and `8.4.1`
    never matches `8.4.10` (`repoVersionMatch`); a package with no build matching a named version
    takes its newest build;
  - package names (globs allowed) narrow the set, plus their transitive requirements provided by
    the same repository; OS requirements are not followed (`selectRepoPackages`);
  - source and debug names (`-debuginfo`, `-debugsource`, `-dbg`, `-dbgsym`) are skipped unless
    `repoDebug`.
- Sync (`repoSyncer.run`), serialized per node: for every repo × target × arch read upstream
  metadata and fetch only the chosen builds, then operators, then images, then the index. A failed
  item is recorded against itself and the rest continue; the final state is `done` or `error` with
  a count.
  - yum: for `<arch>` and `noarch` under `/<repo>/yum/release/<N>/RPMS/`, read `repomd.xml` → the
    primary href → `primary.xml(.gz|.zst)`; download into the same path under `/percona/`;
    `createrepo_c --update`. A missing noarch tree gets an empty createrepo so percona-release's
    noarch section still answers.
  - apt: read `dists/<codename>/main/binary-<arch>/Packages(.gz)`; write the chosen upstream
    paragraphs verbatim; after all arches write `dists/<codename>/Release` and sign it with the
    node key (InRelease and Release.gpg).
  - Layout mirrors repo.percona.com: `/percona/<repo>/yum/release/<N>/RPMS/<arch>/` and
    `/percona/<repo>/apt/{dists,pool}/`.
  - Downloads: a list of `path dest sha256 size` lines, 4 in parallel, files already at the right
    size skipped, sha256 verified, `.part` files resumed with `curl -C -`, a transfer under
    1 KiB/s for 30 s aborted, up to 5 rounds across every origin; each retry logs a `note:` line.
  - Protocol `repoProtocol`: `auto` (default; HTTPS then HTTP), `https`, `http`. It is re-read from
    the current design on every re-sync.
  - Operators (`pxc|ps|psmdb|pg`; version `""` → catalogue latest): fetch the GitHub source tarball
    to `/operators/<kind>/<ver>/source.tar.gz`; extract `deploy/bundle.yaml`, `cr.yaml`,
    `secrets.yaml`; collect `image:` values from uncommented lines; write `cr.local.yaml` and
    `bundle.local.yaml` with images rewritten to `<fqdn>:5000/…`; fetch the operator and database
    Helm charts (`pxc-operator`/`pxc-db`, `ps-operator`/`ps-db`, `psmdb-operator`/`psmdb-db`,
    `pg-operator`/`pg-db`) whose appVersion equals the release (newest chart version wins) from
    `percona.github.io/percona-helm-charts/index.yaml`; write `/charts/index.yaml` with relative
    `urls`.
  - Images (explicit ones plus every operator image): `skopeo copy --preserve-digests` into the
    local registry, skipped when present; one arch → `--override-arch`, several →
    `--multi-arch all`. Docker Hub images keep their path (`library/` for official ones); other
    registries go under `<registry-host>/<path>`; a digest reference becomes tag `sha256-<hex>`;
    untagged → `:latest`.
  - Index: `/dbcanvas/carried/<key>.txt` per target × arch listing the repos that synced without
    error (key `yum-<N>-<x86_64|aarch64>` or `apt-<codename>-<amd64|arm64>`, `repoCarriedKey`),
    `/dbcanvas/manifest.json`, `/dbcanvas/registries.yaml`, and `index.html` rendering the manifest
    and the registry catalogue.
- Sync status (`state`, `phase`, `log` capped at 300 lines, saved at most every 2 s) lives in the
  config key `sync`; a finished re-sync updates the canvas progress message and notifies
  `repository.sync`.
- Validation (`repositoryIssues`, `repoSpecIssues`): unknown target or arch → error; repo name
  `^[a-z0-9][a-z0-9._-]*$`; a malformed glob → error; image reference pattern; operator kind in
  pxc, ps, psmdb, pg; blank package rows → one warning and ignored; carrying nothing → warning.
- UI: the design form, a manager (tabs Overview, How to use [yum/dnf, apt, Operator cr.yaml,
  Operator Helm, containerd/Docker], Add packages, Sync log), and a picker field on consuming
  nodes and frames. Node link "Repository" → `http://<host>:<httpPort>/`.

**Contracts**
- Type `repository` (not a compose kind). Fields `repoTargets[]`, `repoArches[]`,
  `repoPackages[{repo, versions[], packages[]}]`, `repoImages[]`, `repoOperators[{kind, version}]`,
  `repoDebug`, `repoStrict`, `repoProtocol` (`auto|https|http`), `useProxy`. Relation
  `repository` → `repositoryNodeId` on nodes and frames.
- Config `{image, hostname, fqdn, httpPort, registryPort, useProxy, domain, targets, arches,
  packages, images, operators, includeDebug, strict, protocol, added{packages, images, operators},
  contents{repos, images, operators, charts, diskBytes, updatedAt}, sync{state, phase, started,
  finished, message, log}}`.
- `GET /api/catalog/repository` (targets, arches, defaultArch, suggestions with versions from the
  image catalogue, operator versions); `POST /api/stacks/{id}/nodes/{nid}/repository/add`
  (`packages[], images[], operators[]`; 202; 409 while a sync runs; 400 "nothing to add");
  `POST …/repository/sync` (202; 409 while running).
- Served: `/percona/…`, `/percona/yum/PERCONA-PACKAGING-KEY`, `/dbcanvas-repo.gpg`,
  `/dbcanvas-repo.asc`, `/dbcanvas/carried/<key>.txt`, `/dbcanvas/manifest.json`,
  `/dbcanvas/registries.yaml`, `/charts/index.yaml`, `/operators/<kind>/<ver>/{source.tar.gz,
  bundle.yaml, cr.yaml, secrets.yaml, cr.local.yaml, bundle.local.yaml}`, registry `<fqdn>:5000`
  (and `/v2/` on 80).

**Decisions**
- Mirror a subset — because one Percona repository is tens of GB of builds nobody deploys.
- Keep repo.percona.com's layout — so a node is redirected by swapping the host in files
  percona-release already wrote.
- RPM metadata regenerated while packages keep Percona's signatures — so gpgcheck still passes; an
  apt Release cannot keep Percona's signature once Packages is a subset, so the node signs with its
  own key.
- The FQDN is also a Docker network alias — because k3s containerd resolves through Docker's
  embedded DNS, not the Intranet.
- Abort and resume on stalls — because a silent ESTABLISHED connection never trips curl's
  `--retry`.
- Auto protocol tries HTTPS, then HTTP — because which one stalls or is blocked differs by network.
- The first sync is part of the deploy — because consumers wait for `running`, and running must
  mean it holds the design's content.
- The signing key lives on the data volume — so a redeploy keeps nodes trusting it.

**Pitfalls**
- Only uncommented `image:` lines count; `cr.yaml`'s commented images are options not started.
- `repoSaveConfig` never recreates a deployment row that a teardown deleted.

### Consuming a Repository

**Build**
- Any node with `repositoryNodeId` that installs Percona packages calls `useRepository` after
  `ensureDNFIPv4` and before percona-release: wait for the Repository to be `running` (up to
  3 × `deployTimeout()`), then install `/etc/dbcanvas/repository.env` (`BASE=http://<fqdn>`,
  `STRICT=0|1`), `/usr/local/sbin/dbcanvas-repo-rewrite`, and wrappers
  `/usr/local/bin/{dnf,yum,apt-get,apt}` that run the rewrite and then `exec` the real binary; run
  the rewrite once.
- The rewrite fetches the carried list for this OS release and arch (cached in
  `/etc/dbcanvas/carried-<key>.txt`); rewrites `repo.percona.com/<repo>/` to
  `<BASE>/percona/<repo>/` only for carried repos in `.repo` and `.list` files; points the yum key
  URL at the mirror; on apt adds `signed-by=/etc/apt/keyrings/dbcanvas-repo.gpg` (fetched from the
  mirror) and comments out `deb-src`. Strict: yum sections still pointing at repo.percona.com get
  `enabled = 0`; such apt lines are commented out. OS repositories are untouched.
- A K3D frame with `repositoryNodeId` waits for the Repository, writes `registries.yaml`
  (`docker.io` mirrored to `http://<fqdn>:5000`; each other carried registry mirrored with rewrite
  `^(.*)$` → `<host>/$1`, `repoRegistriesYAML`) and passes it to `k3d cluster create
  --registry-config`. The operator tarball is read from the Repository container when it carries
  that exact kind and version (`carriesOperator`), else from GitHub.
- Consumer validation (`repositoryConsumerIssues`): a missing Repository → error; an OS release not
  carriable, not carried, or an arch not carried → warning (packages come from upstream); a K3D
  frame whose `K8S_PLATFORM` arch is not among the Repository's arches → warning.

**Contracts** on consumers: `/etc/dbcanvas/repository.env`, `/usr/local/sbin/dbcanvas-repo-rewrite`,
`/usr/local/bin/{dnf,yum,apt-get,apt}`, `/etc/apt/keyrings/dbcanvas-repo.gpg`.

**Decisions**
- Rewrite before every package-manager run through wrappers — because repos added to the mirror
  later are picked up by running nodes and no provisioner needs to know about mirrors.
- Rewrite only carried repos; the rest stay upstream unless strict — because a partial mirror must
  not break installs.
- `registries.yaml` is given at cluster create — because k3s reads it only on start.

**Pitfalls**
- `repoCarriedKey` (Go) and the shell key in the rewrite script spell keys identically
  (`yum-<VERSION_ID major>-<uname -m>`, `apt-<VERSION_CODENAME>-<dpkg arch>`).
- The heredoc delimiter `DBCANVAS_REWRITE` must not appear in the rewrite script.
- yum targets match by major (`9.4` → el9); apt by exact version (`repoTargetForNode`).
- k3s nodes run `K8S_PLATFORM`'s arch, which may differ from `DOCKER_PLATFORM`; images are copied
  only for the Repository's arches.
- The wrappers reach the mirror with `curl --noproxy '*'`, so a node behind the Squid proxy still
  talks to it directly.

**Check** `repository_test.go` `TestRepoRepomdPrimaryHref`, `TestRepoParsePrimary`,
`TestRepoSelectVersionRPM`, `TestRepoSelectShortVersionMatchesBothSeries`,
`TestRepoSelectLatestAndAll`, `TestRepoSelectPackagesFollowsDependencies`,
`TestRepoSelectDebianWithRPMSpelling`, `TestRepoVersionMatch`, `TestRepoVersionOrder`,
`TestRepoDebRelationNames`, `TestRepoImagePaths`, `TestRepoManifestImages`,
`TestRepoRegistriesYAML`, `TestRepoTargetsAndCarriedKeys`, `TestRepoPickChart`,
`TestRepositoryIssues`, `TestRepositoryConsumerIssues`, `TestRepoUseScriptEmbedsRewrite`,
`TestRepositoryK3DArchitecture`, `TestRepositoryBlankRowIsIgnored`, `TestRepoOrigins` (fixtures in
`app/testdata/repository/`).

## The MySQL family

Percona Server, MySQL Community, MariaDB, Percona XtraDB Cluster and InnoDB Cluster / Group
Replication, as standalone nodes and cluster frames; the proxies in front of them (ProxySQL,
HAProxy, Orchestrator); encryption at rest; XtraBackup to SeaweedFS; and what each MySQL topology
does for switchover, rebuild, rolling restart, drills, database users and joins.

### Shared provisioning base

Every MySQL-family server, whatever its kind, is built by the same steps and helpers.

**Build**
- Each server is a privileged systemd container from `pxcImage(os, osVersion, arch)`
  (`dbcanvas-systemd:<os>-<osVersion>-<arch>-<release>`) on the stack network; hostname = stack
  hostname, DNS = the Intranet node, search domain `$DOMAIN` (default `example.net`). Packages are
  installed at deploy time, never baked into the image.
- Node prep order (each `*PrepareNode`): remove an old container of the same name → create and
  start → `pointResolverAtIntranet` → record container id and the published 3306 host port as
  `exportPort` → `WaitSystemd` (90 s) → `trustIntranetCA` → `ensureDNFIPv4` → `useRepository`
  (not MariaDB) → optional Squid package proxy (`useProxy`, `http://intranet.<domain>:3128`) →
  packages → pmm-client only when a PMM node is linked → `ensureRsyslog` → config file.
- Credentials: `mysqlFamilySecrets()` builds one `pxcSecrets` from the node passwords on every
  deploy, with no per-node overrides, and stores it in the deployment row:

  | Account | Env | Notes |
  |---|---|---|
  | `root` | `MYSQL_ROOT_PASSWORD` | `/root/.my.cnf` (0600, socket) written once set (`pxcRootMyCnf`) |
  | `admin@'%'` | `MYSQL_ADMIN_PASSWORD` | network superuser |
  | `app` | `APP_PASSWORD` | application account |
  | `repl` | `REPL_PASSWORD` | replication |
  | `monitor` | `MONITOR_PASSWORD` | `MAX_USER_CONNECTIONS 100` |
  | `cluster` | `CLUSTER_PASSWORD` | `ALL WITH GRANT OPTION` |
  | `clustercheck@localhost` | `CLUSTERCHECK_PASSWORD` | `PROCESS` |
  | `orchestrator@'%'` | `ORCHESTRATOR_PASSWORD` | replication kinds only, not PXC |
  | `pmm@'%'` | `PMM_PASSWORD` | `MAX_USER_CONNECTIONS 10`, created at PMM registration |

- `server-id` = FNV-32 of the full stack hostname mod 0xFFFFFFF + 1 (`serverIDFor`), for every kind.
- Config path: RHEL writes `/etc/my.cnf`. Debian/Ubuntu writes `/etc/mysql/dbcanvas.cnf`, appends
  `!include /etc/mysql/dbcanvas.cnf` to every `update-alternatives` candidate of
  `/etc/mysql/my.cnf`, and comments out (marker `# dbcanvas: set in /etc/mysql/dbcanvas.cnf --`)
  every option it sets in the vendor drop-ins under `conf.d`, `mysql.conf.d` and
  `percona-xtradb-cluster.conf.d` (`mysqlWriteNodeCnf`, `pxcDebianIncludeCnf`,
  `pxcDebianDisableVendorCnf`, `mysqlCnfOptionKeys`). MariaDB uses its own drop-in.
- Common `[mysqld]` lines: `server-id`, datadir `/var/lib/mysql`, socket
  `/var/lib/mysql/mysql.sock`, `log-error` (`/var/log/mysqld.log` RHEL, `/var/log/mysql/error.log`
  Debian; `pxcLogError`), `pid-file`, `bind-address=0.0.0.0`, slow log on to
  `/var/lib/mysql/slow.log` with `long_query_time=2`, then tuning, then keyring options last.
- Percona repositories (`perconaRepoSetup`): `percona-release setup -y $PRODUCT`, or
  `percona-release enable $REPO release` when `$PRODUCT` is empty; 9.7 always takes `enable`. RHEL
  scripts first run `dnf module disable mysql`.

  | Product | `setup` names | `enable` repos |
  |---|---|---|
  | Percona Server (`psClientProduct`, `psRepoName`) | `ps57`, `ps80`, `ps84lts`, "" (9.7) | `ps-57`, `ps-80`, `ps-84-lts`, `ps-97-lts` |
  | PXC (`pxcProduct`, `pxcRepoName`) | `pxc80`, `pxc84lts`, "" | `pxc-80`, `pxc-84-lts`, `pxc-97-lts` |
  | XtraBackup (`pxbProduct`, `pxbPackage`) | `pxb-24`, `pxb80`, `pxb84lts`, "" | `percona-xtrabackup-24/80/84/97` |

- Installs go through `pin_install` / `pin_present` with `$VER` (see Versions, features and pinned
  installs).
- Progress: `pxcProg` (phase, percent, last 200 log lines) is saved as deployment progress; `fail`
  sets state error and raises a `node.error` notification, except when a destroy cancelled the
  deploy (then it only logs). `sideProg` relays a running member's lines into a joiner's log
  without touching the member's row.
- PMM registration (best effort, never fails the deploy): `pxcPMMRHEL/Debian` create `pmm@'%'` as
  root over the socket, then `pmm-admin add mysql` over the socket with query source `slowlog`
  when `slow_query_log=1`, else `perfschema`.
- Per-node TLS (`generateCert`): `pxcApplyCert` copies the Intranet CA cert and key to `/tmp` on
  the node, signs server and client certs (CN = FQDN, SAN via `serverCertExtScript`, TTL
  `certTtlValue`/`certTtlUnit` in minutes|hours|days, default 365 days) into `/var/lib/mysql`
  (mysql-owned, keys 0600), appends `ssl-ca/cert/key` to the config if absent, deletes the CA key,
  restarts the unit unless `NORESTART=1`.
- Datadir init for Percona Server, MySQL Community and InnoDB (`mysqlDatadirInit`): recreate the
  error log owned by mysql; if neither `/var/lib/mysql/mysql.ibd` nor `mysql/user.frm` exists, wipe
  the datadir, run `mysqld --initialize-insecure` with a minimal defaults file, start the unit.
- Root password (`mysqlSetRootPW`): if `ROOT_PW` already works, nothing; else with a temporary
  password in the error log run `ALTER USER` alone (`--connect-expired-password`) to the interim
  `Dbc#Interim7Pw`, relax validate_password, set the real password; else (Debian `auth_socket`)
  relax the policy and `ALTER USER … IDENTIFIED WITH $AUTH_PLUGIN`.
- Per-series helpers: `psMajorOf` (5.7|8.0|8.4|9.7, default 8.0); `mysqlModernMajor` (8.4, 9.7);
  `mysqlResetCmd` (`RESET BINARY LOGS AND GTIDS` on modern, else `RESET MASTER`); `psAuthPlugin`
  (`mysql_native_password` on 5.7, else `caching_sha2_password`); `validatePasswordRelax` (5.7
  underscore plugin variables, 8.0+ dotted component variables; policy LOW, length 6);
  `persistScope` (`GLOBAL` on 5.7, else `PERSIST`); `monitorGrants` (no `BACKUP_ADMIN` on 5.7);
  `logUpdatesOption` (`log_replica_updates` on 8.4/9.7 and 8.0.26+, else `log_slave_updates`).
- Stack-wide replication barrier (`deployBarrierFor`, `setDeployBarrier`): participants are fresh
  members of frames in `barrierFrames` = `pxc`, `mysql`, `mariadbrepl`, `mysqlcerepl`, only when
  the whole frame is built this pass. Each provisioner calls `arrive(id)` once its credentials and
  reset baseline are done, with a deferred drain so a failure still arrives; `wait(deployTimeout())`
  releases on all arrived or on timeout.

**Contracts**
- `GET|POST /api/stacks/{id}/nodes/{nid}/pxc/cert` and `…/mysql/cert` (`handlePXCCertInfo`,
  `handlePXCCertGenerate`, body `{value, unit}`): re-issue over the installed files with
  `NORESTART`; valid for `mysqlCertTypes` (pxc, ps, mysql, innodb, mariadb, mariadbrepl,
  mariadbgalera, mysqlce, mysqlcerepl, mysqlceinnodb); refused for arbitrators and without a
  running Intranet; sets `generateCert=true` in the stored config by map patch; returns openssl
  subject, issuer and dates.
- Shared design fields (`designcatalog_mysql.go`): `generateCert`, `certTtlValue`, `certTtlUnit`,
  `useProxy`, `gtid` (default true), `exportEnabled`, `exportHostPort`, `installInnodump`,
  `installBinlogsum`, `installMydumper`, tuning fields, `pmmNodeId`, `repositoryNodeId`, sizing
  (`cpus`, `memoryGb`, device and network limits).
- Provisioner dispatch: nodes `ps` → `provisionPerconaServer`, `mariadb` → `provisionMariaDB`,
  `mysqlce` → `provisionMySQLCE`; frames `pxc`, `mysql`, `innodb`, `mariadbrepl`, `mariadbgalera`,
  `mysqlcerepl`, `mysqlceinnodb` (member type = frame type). A frame with built and fresh members
  goes to `joinFrame` instead (see Joining members to a running MySQL-family cluster).

**Decisions**
- Credentials created locally on every replication member before the RESET — because the RESET
  purges them from the binlog, so a replica attached by auto-position would never receive them.
- `server-id` hashes the whole hostname — because ids from the trailing number collide across
  clusters (mysql01 vs pxc01) and cross-cluster replication stops when both ends share an id.
- One empty GTID baseline per cluster plus the stack barrier — because cross-cluster
  `AUTO_POSITION` channels then have nothing to backfill.
- Debian: include last and comment out vendor keys — because PXC's vendor drop-in carries
  `server-id=1` and an empty `gcomm://` that would split the cluster if the include were lost.
- PMM signs in as `pmm` over the socket, created by root — because `root@localhost` does not match
  TCP 127.0.0.1 and `caching_sha2` over plain TCP needs the server key.
- Certificate re-issue never restarts mysqld — because restarting a PXC member forces a rejoin.

**Pitfalls**
- Test "initialized" by the privilege-store file (`mysql.ibd` or `mysql/user.frm`), not the
  `mysql/` directory: an interrupted first start leaves the directory without tables and mysqld
  restart-loops.
- An expired temporary password allows only `ALTER USER`: run it alone, to a strong interim
  password, and relax validate_password after.
- The 9.x client rejects `\G` in `-e`; status polls use `--vertical`.
- `runStep` keeps only the last 160 characters of output: scripts print the real error
  (`Last_IO_Error`/`Last_SQL_Error`, non-empty only) last.
- 9.7 repositories work only with `percona-release enable`; `setup` 404s or disables everything.

**Check** — `mysqlcnf_test.go` (`TestMySQLCnfOptionKeys`, `TestMySQLCnfOptionKeysRejectsNonOptionLines`,
`TestPXCCnfDisablesVendorIdentity`, `TestMySQLReplCnfDisablesVendorPaths`, `TestDebianCnfLayout`);
`mysql97_test.go` (`TestStatusPollsDoNotUseBackslashG`, `TestPS97EnablesItsRepositoryByName`);
`replication_test.go` `TestLogUpdatesOption`; `mariadb_test.go`
`TestAttachFailureReportsTheRealErrorLast`.

### Versions, features and pinned installs

One feature table and one install helper decide what each release can do and which packages it
gets.

**Build**
- Series normalizers (default in brackets): Percona Server `psMajorOf` → 5.7|8.0|8.4|9.7 [8.0];
  MySQL Community `mysqlceMajorOf` → 8.0|8.4|9.7 [8.4]; MariaDB `mariadbMajorOf` →
  10.6|10.11|11.4|11.8|12.3 [11.4]; PXC `majorOr(pxcMajor, "8.0")`; PDPS repo → series by
  `psMajorOfRepo` (leading digits after `pdps`/`pdps-`: `9.7`/`97`, `8.4`/`84`, else 8.0).
- `mysqlModernMajor(major)` (8.4, 9.7) selects source/replica plugin names, `RESET BINARY LOGS AND
  GTIDS` and the absence of master/slave spellings; every behavioural fork hangs off it.
- Feature table `mysqlFeatures` (`mysqlfeatures.go`), entries `{key, label, since, until,
  perconaOnly}`: `default_table_encryption` 8.0.16; `binlog_encryption` 8.0.14;
  `innodb_redo_log_encrypt` 8.0.1; `innodb_undo_log_encrypt` 8.0.1;
  `innodb_temp_tablespace_encrypt` 8.0.16 Percona-only; `clone` 8.0.17; `keyring_plugins` until
  8.4; `keyring_components` since 8.4.0.
- `mysqlEffectiveVersion`: the pinned version, else `<series>.9999`. `mysqlHas(key, major,
  version)` compares the dotted parts numerically; `mysqlHasOn(…, community)` is false for
  Percona-only features on MySQL Community; `mysqlKeyringComponent(major)` is true from 8.4.
- The designer reads the same table from `web/src/lib/mysqlFeatures.json` through
  `lib/mysqlFeatures.js` (`useMySQLFeatures`, `mysqlHas(features, key, major, version, community)`).
- Version gate (`catalogVersionIssues`, versiongate.go): error when the image's catalogue entry for
  the series exists and is empty ("… the version catalogue is empty for it. Pick another OS or
  series, or run `dbcanvas versions update`"); no entry → no issue. Applies to standalone nodes,
  populated frames and All-in-One package sets.
- `upstreamVersionIssues` for MariaDB and MySQL Community: warning without a catalogue section;
  error when the series has no packages on the image; error when a pinned version is not listed
  ("newest is …"); empty version = newest.
- Pinned install (`install_pin.go`): engines source `pinInstallRHEL` or `pinInstallDebian`, which
  define `pin_install <pkgs…>` (env `VER`, optional `EXCL` dnf exclude glob) and `pin_present
  <pkgs…>`. With `VER` set, each named package with a `VER` build is pinned, and so is every
  recursive dependency the repository also builds at `VER`; a package without one installs newest
  and prints `note: <p> has no <VER> build in this repository — installing the newest it has`.
  The whole set goes in one dnf/apt transaction. RHEL matches `<p>-<VER>*` via `dnf repoquery`;
  Debian resolves the exact version with `apt-cache madison`.
- Percona Server package set: `psServerPackages` plus `psServerPackagesOptional` (EL only:
  `percona-server-shared-compat`, 5.7 `Percona-Server-shared-compat-57`) through `pin_present`.
  `mysqlDistroExcludes` sets `EXCL` = `mariadb11.8*,mysql8.4*` on EL10 for Percona Server only.

**Contracts**
- `GET /api/catalog/mysql-features` → `{"features": [...]}` (`handleMySQLFeatures`).
- Catalogue sections `percona_server`, `percona_xtradb_cluster`, `mysql_community`, `mariadb`,
  `proxysql`, `percona_orchestrator`; catalogues `GET /api/catalog/ps|pxc|mysqlce|mariadb|pdps`.
- Shell contract: `VER`, `EXCL`, `pin_install`, `pin_present`.

**Decisions**
- One feature table for validator, deploy scripts and designer — because the form, the validator
  and the written my.cnf must agree about a version.
- Keyring shape per series (plugin ≤ 8.0, component ≥ 8.4) although components exist from 8.0.24
  — because 8.4 removed the plugins and one shape per series keeps scripts simple.
- Pin dependencies that publish the same version — because `percona-server-server` has no
  exact-version Requires, so client and shared packages drift to newest otherwise.
- One install call per engine — because a later resolution can upgrade what an earlier call pinned.
- Fall back to newest with a printed note — because tools such as XtraBackup have their own
  version series, while a dropped release must still show in the deploy log.
- `EXCL` only on Percona Server EL10, never in the shared helper — because the MariaDB kind installs
  `mariadb11.8*` on purpose (dnf5 obsoletes conflict otherwise).
- Block only on an existing empty catalogue entry — because an empty list means the probe found
  nothing (the deploy would fail minutes later inside dnf), while a missing entry means unknown.
- 9.x innovation releases and MySQL Community 5.7 are not offered — because they are superseded
  within a quarter or are el7-only.

**Pitfalls**
- `psMajorOfRepo("pdps-8.0.19")` must be 8.0: read the leading digits, not any digit.
- `ps-80` has no `-lts` suffix; 8.4 and 9.7 do.
- `percona-server-shared-compat` exists only in some builds; naming it unconditionally fails the
  install (use `pin_present`).

**Check** — `mysqlfeatures_test.go` (`TestMySQLHas`, `TestMySQLFeatureTable`, `TestMySQLFeaturesJSON`);
`mysql97_test.go` (`TestPS97IsARealSeries`, `TestPS97UsesTheModernVocabulary`,
`TestEveryInstallCallerPassesTheRepo`, `TestVersionsCatalogueCarries97`,
`TestPSMajorOfRepoReadsTheSeriesNotAnyDigit`); `versiongate_test.go` `TestCatalogVersionIssues`;
`install_pin_test.go` (`TestPinInstallPinsDependenciesToo`,
`TestEveryEngineInstallsItsPackagesInOneTransaction`, `TestEveryEngineScriptDefinesTheHelperItCalls`,
`TestPackagesInstalledBesideAnEngineArePinnedToIt`, `TestDistroExcludesAreEL10Only`,
`TestDistroExcludesStayOutOfTheSharedHelper`).

### InnoDB tuning

**Build**
- Four optional fields embedded as `mysqlTuning` in nodes and frames: `innodbBufferPoolSize`,
  `innodbRedoLogCapacity`, `syncBinlog`, `innodbFlushLogAtTrxCommit`. Type `cnfValue` accepts a
  JSON string or a bare number; empty writes nothing.
- `mysqlTuningCnf` appends `innodb_buffer_pool_size`, the redo option, `sync_binlog` and
  `innodb_flush_log_at_trx_commit` to the `[mysqld]` section of `pxcMyCnf`, `mysqlMyCnf`,
  `innodbMyCnf`, `mariadbReplCnf` and `mariadbGaleraCnf`.
- Redo option (`mysqlRedoOption`): MariaDB `innodb_log_file_size`; MySQL family
  `innodb_redo_log_capacity` on 8.0.30+ or 8.4/9.7 (empty minor = newest), else
  `innodb_log_file_size`. Series from `mysqlFrameSeries` (innodb reads the minor from a PDPS repo
  name with two dots).
- Validation `mysqlTuningIssues`: error for sizes not `^[0-9]+[KMGkmg]?$`, `sync_binlog` not a
  uint32, flush not 0/1/2; warning when the buffer pool ≥ a member's `memoryGb` (arbitrators
  excluded). Applies to frames in `mysqlTuningFrameTypes` and to standalone `ps`, `mysqlce`,
  `mariadb` (`mysqlTuningNodeFrame`). Fields are locked once deployed.

**Decisions** — two redo spellings — because a server older than 8.0.30 refuses to start on
`innodb_redo_log_capacity`.

**Check** — `mysqltuning_test.go` (`TestMySQLRedoOption`, `TestMySQLTuningInEveryCnf`,
`TestCnfValueJSON`, `TestMySQLTuningIssues`, `TestMySQLTuningStandalone`).

### Percona Server: standalone and replication frame

Node `ps` and frame `mysql`: asynchronous or semi-synchronous replication with one primary.

**Build**
- Frame `mysql`: the first member with role `primary` is the primary, the others are secondaries
  sorted by label. Phases:
  1. Parallel `mysqlPrepareNode`: Percona Server packages, XtraBackup of the series, optional
     pmm-client, keyring staged by `prepareMySQLKeyring`, `mysqlMyCnf` written. Reconcile DNS.
  2. Parallel `mysqlSetupBaseline`: datadir init, start, root password, users admin, app, repl,
     monitor, cluster, clustercheck, orchestrator, then `RESET`; semi-sync plugin installed and
     `SET PERSIST|GLOBAL <enable>=1` per role. Arrive at the barrier; wait for it.
  3. Sequential `mysqlAttachReplica`; Orchestrator discovery once per frame if linked
     (`registerOrchestrator`); LDAP/OIDC (`mysqlFrameAuth`).
  4. Per member `mysqlFinishMember`: `/root/.my.cnf`, per-node cert, PMM, `verifyMySQLKeyring`
     (end-to-end only on the primary), state running.
- `mysqlMyCnf`: GTID frames add `gtid_mode=ON`, `enforce_gtid_consistency=ON`; always
  `log_bin=binlog`, the replica-updates option, `binlog_format=ROW`; 5.7 adds
  `master_info_repository=TABLE` and `relay_log_info_repository=TABLE`. `read_only` is not in the
  file.
- Attach (8.0.23+): `CHANGE REPLICATION SOURCE TO … SOURCE_AUTO_POSITION=1` (GTID) or
  `SOURCE_LOG_FILE/POS` read from the primary at attach time (`sourceBinlogPos`), always
  `GET_SOURCE_PUBLIC_KEY=1`; `START REPLICA`; poll 30 × 2 s for both threads `Yes`; then
  `SET PERSIST read_only=ON; SET PERSIST super_read_only=ON`. 5.7 uses `mysqlAttachScript57`
  (`CHANGE MASTER`, `START SLAVE`, `SHOW SLAVE STATUS`, `SET GLOBAL read_only`).
- Semi-sync plugins: 8.0 `rpl_semi_sync_master|slave` (`semisync_master.so|slave.so`); 8.4/9.7
  `rpl_semi_sync_source|replica` (`semisync_source.so|replica.so`) (`semisyncSource`,
  `semisyncReplica`).
- Standalone `ps`: `provisionPerconaServer` builds a synthetic `mysql` frame from the node's fields
  and runs prepare and baseline with role `standalone`, then `/root/.my.cnf`, cert, PMM, LDAP
  (`applyDirectoryAuth` engine `ps`, logged and skipped on error), Keycloak OIDC (`applyMySQLOIDC`,
  before the keyring check because it restarts mysqld), `verifyMySQLKeyring`.
- Units: `mysqld` on RHEL, `mysql` on Debian (`mysqlUnit`).
- `waitMySQLRunning` (used by proxies) waits until every member of a `mysql` or `mysqlcerepl` frame
  runs and returns the primary FQDN, member FQDNs and secrets; it errors if any member errored.

**Contracts**
- Compose kinds `ps` (type ps; links monitor, ldap, oidc, backup, vault) and `ps-repl` (type
  mysql, 2–9 members, default 3, primary first; scalar `replMode`; links monitor, ldap, oidc,
  orchestrator, backup, vault).
- Design fields: `psMajor` (default 8.0), `psVersion`, `replMode` (`async`|`semisync`), `role`
  (`primary`|`secondary`), `ldapAuth`, `enableOIDC`, `oidcRealm`, `enableVault`, `openbaoNodeId`,
  `keyringFile`, `encryptBinlog`, `encryptRedoUndo`, `encryptTemp`, `useXtraBackup`, `xbPitr`,
  `seaweedfsBucket`, `orchestratorNodeId`.
- Deployment config `mysqlConfig`: cluster, image, os, arch, role (primary|secondary|standalone),
  hostname, fqdn, serverId, psVersion, replMode, gtid, readOnly, sourceHost, generateCert,
  useProxy, monitoredBy, orchestratedBy, ports [3306], exportPort.

**Decisions**
- Only SOURCE/REPLICA keywords on 8.0.23+, with a separate 5.7 script — because 8.4 removed the
  master/slave spellings.
- `read_only` applied after attach with `SET PERSIST`, not in my.cnf — so bootstrap writes are not
  blocked.
- Non-GTID frames attach by file/position read at attach time — because `AUTO_POSITION` needs
  `gtid_mode=ON`.
- Standalone through a synthetic frame — so a standalone and a member are wired by the same code.

**Pitfalls**
- 5.7 needs `TABLE` replication repositories or named cross-cluster channels fail with ERROR 3077.
- `GET_SOURCE_PUBLIC_KEY=1` is required for `caching_sha2` replication over non-TLS; 5.7 must not
  send it.
- The end-to-end keyring check runs only on the primary: secondaries are `super_read_only` by then.
- Every Percona Server sibling package must be pinned (see Versions, features and pinned installs).

**Check** — `mysqlcnf_test.go` `TestMySQLReplCnfDisablesVendorPaths`; `dbvault_test.go`
`TestKeyringOptionsLandInTheNodeConfig`; `mysqltuning_test.go` `TestMySQLTuningStandalone`.

### MySQL Community

Node `mysqlce`, replication frame `mysqlcerepl`, InnoDB Cluster / GR frame `mysqlceinnodb`, from
Oracle's repositories.

**Build**
- Same server steps as Percona Server: `mysqlceSyntheticFrame` copies `mysqlceMajor`/
  `mysqlceVersion` into `PSMajor`/`PSVersion`, so `mysqlMyCnf`, `mysqlSetupBaseline`,
  `mysqlAttachReplica`, `innodbMyCnf`, `innodbBaseScript`, `innodbCreateCluster`,
  `innodbFormGroup` and `innodbSetupRouter` run unchanged. Only container creation and install
  differ.
- Series 8.0, 8.4 (default), 9.7.
- Packages (`mysqlceServerPackages`): `mysql-community-server` (+ `mysql-community-client` on
  Debian), `mysql-shell` for InnoDB Cluster, Router `mysql-router-community` (RPM) /
  `mysql-router` (Debian).
- RHEL repo file `/etc/yum.repos.d/dbcanvas-mysqlce.repo`:
  `repo.mysql.com/yum/mysql-$MAJOR-community/el/$releasever/$basearch/` plus tools repo
  `mysql-tools-<8.4|9.7>-community` or `mysql-tools-community` for 8.0 (`mysqlceToolsRepo`), key
  `RPM-GPG-KEY-mysql-2025`, `skip_if_unavailable=1`, `module_hotfixes=1`. Debian: key dearmored to
  `/etc/apt/keyrings/dbcanvas-mysql.gpg`, list `/etc/apt/sources.list.d/dbcanvas-mysqlce.list` with
  component `mysql-8.0` or `mysql-<8.4|9.7>-lts` plus `mysql-tools`, debconf root password
  preseeded empty.
- XtraBackup is installed at deploy only with `useXtraBackup` (`installXtrabackupFor`); otherwise
  the first backup installs it.
- Keyring: file keyring only. Standalone: no LDAP/OIDC step.
- The InnoDB frame records `innodbConfig` and the Router RW/RO host ports at deploy.
- `mysqlceContainer` patches the stored config through `map[string]any`.

**Contracts**
- Compose kinds `mysql` (type mysqlce; links monitor, backup), `mysql-repl` (type mysqlcerepl,
  2–9; links monitor, orchestrator, backup), `mysql-innodb` (type mysqlceinnodb, 3–9; scalars
  `replMode`, `mysqlRouter`).
- Design fields `mysqlceMajor` (default 8.4), `mysqlceVersion`, `replMode`, `mysqlRouter` (default
  true), `keyringFile`, `useXtraBackup`, `xbPitr`, `seaweedfsBucket`.

**Decisions**
- Reuse the Percona steps — because the server is identical for everything DBCanvas does.
- Signing key `RPM-GPG-KEY-mysql-2025` — because the identical `-2023` key is expired and installs
  fail the signature check.
- No OpenBao keyring — because Oracle's packages ship no vault keyring.

**Pitfalls**
- Round-tripping the stored config through one struct drops the other shape's fields (groupName,
  bootstrap, router, RW/RO ports): patch it as a map.
- Router host ports are written only at deploy here; `refreshPublishedPorts` runs on start/restart.
- The apt component spelling differs from yum (`mysql-8.4-lts` vs `mysql-8.4-community`).

**Check** — `mariadb_test.go` (`TestMySQLCEMajorOf`, `TestMySQLCESyntheticFrameCarriesMajorToSharedSteps`,
`TestMySQLCEPackages`, `TestMySQLCEUsesUnexpiredSigningKey`,
`TestMariaDBAndMySQLCEScriptsAreValidShell`,
`TestMySQLCEContainerDoesNotRoundTripThroughOneConfigStruct`); `mysql97_test.go`
`TestMySQLCE97RepoNames`.

### MariaDB

Node `mariadb`, replication frame `mariadbrepl`, Galera frame `mariadbgalera`, from mariadb.org.

**Build**
- Series 10.6, 10.11, 11.4, 11.8, 12.3, 13.0, 13.1, 13.2 (a design that names none gets 11.4,
  `mariadbMajorOf`; the catalogue offers what is published for the OS). RHEL: `MariaDB-server
  MariaDB-client MariaDB-backup` (+ `galera-4`), repo `/etc/yum.repos.d/dbcanvas-mariadb.repo` →
  `mirror.mariadb.org/yum/$MAJOR/rhel/$releasever/$basearch`, `dnf module disable mariadb mysql`.
  Debian: `mariadb-server mariadb-client mariadb-backup` (+ `galera-4`), key
  `/etc/apt/keyrings/dbcanvas-mariadb.pgp`, `mirror.mariadb.org/repo/$MAJOR/ubuntu $CODENAME main`.
  Galera adds `MariaDB-server-galera` / `mariadb-server-galera` at the server's version where the
  series has it.
- Unit `mariadb` on both families, enabled by the baseline, bootstrap and join scripts.
- Config drop-in `/etc/my.cnf.d/zz-dbcanvas.cnf` (RHEL) or
  `/etc/mysql/mariadb.conf.d/zz-dbcanvas.cnf` (Debian) (`mariadbCnfDir`); `log-error` always set.
  - Replication/standalone (`mariadbReplCnf`): `log_bin=binlog`, `binlog_format=ROW`,
    `log_slave_updates=ON`; with GTID `gtid_domain_id=<derived>`, `gtid_strict_mode=ON`; tuning.
  - Galera (`mariadbGaleraCnf`): ROW, InnoDB, `innodb_autoinc_lock_mode=2`, `wsrep_on=ON`,
    provider (`/usr/lib64/galera-4/…` RHEL, `/usr/lib/galera/…` Debian), quoted cluster name,
    address, node name and node address, `wsrep_sst_method=mariabackup`, quoted
    `wsrep_sst_auth=cluster:<pw>`, `wsrep_slave_threads=4`, `log_bin`, `log_slave_updates`.
- GTID domain = FNV-32(frame label) mod 64000 + 1 (`mariadbGTIDDomain`), shared by every member.
- Baseline (`mariadbBaselineScript`): init the datadir if `mysql/global_priv.frm` is missing
  (`mariadb-install-db --skip-test-db`, fallback `mysql_install_db`), start, `mdb_root` (probes
  unix_socket vs password, caches only a mode that works), `ALTER USER root`, delete anonymous
  users, create admin, app, repl, monitor, cluster (@localhost and @'%'), clustercheck,
  orchestrator, then `STOP SLAVE; RESET MASTER; SET GLOBAL gtid_slave_pos=''`. Semi-sync is built
  in: `SET GLOBAL rpl_semi_sync_master_enabled|slave_enabled=ON`, also appended to the drop-in.
- Attach (`mariadbAttachScript`): `CHANGE MASTER TO … MASTER_USE_GTID = slave_pos` (GTID) or `= no`,
  `START SLAVE`, poll threads, `SET GLOBAL read_only=ON`, and write `[mysqld]\nread_only=ON` to
  `zz-dbcanvas-readonly.cnf`.
- The replication frame follows the Percona Server phases, including the barrier and Orchestrator
  discovery; the standalone builds a synthetic `mariadbrepl` frame.
- Galera: seed = first member with role primary/seed, else first by label. Bootstrap
  (`mariadbGaleraBootstrapScript`): init datadir, stop a running node not in a Primary component,
  add unit drop-in `zz-dbcanvas-wsrep-new-cluster.conf` (EnvironmentFile
  `/run/mariadb-wsrep-new-cluster`, ExecStart with `$_WSREP_NEW_CLUSTER`) when the packaged unit
  lacks it, `galera_new_cluster`, wait Synced, users, SST privileges to `cluster@localhost`.
  Joiners one at a time (`mariadbGaleraJoinScript`: no datadir init, `restart --no-block`, poll
  150 × 2 s for Synced, fail fast if the unit failed). No barrier for Galera.
- DuckDB engine (`duckdb`, mariadb_duckdb.go): the plugin package of exactly the server's version,
  installed after the server. The stable plugin on EL9, EL10, Debian and Ubuntu; a gamma build for one
  release of a series, on EL8 too; none for 10.6 and 10.11 (`mariadbDuckDBIssues`). With no version named
  the server install picks the newest release that has a plugin. `run_in_duckdb()` is off unless
  `duckdbRunInDuckdb`.
- No keyring, no Repository node, no LDAP/OIDC on MariaDB.

**Contracts**
- Compose kinds `mariadb` (links monitor), `mariadb-repl` (2–9, `replMode`; links monitor,
  orchestrator), `mariadb-galera` (3–9; links monitor). Ports 3306, 4567, 4568, 4444.
- Fields `mariadbMajor`, `mariadbVersion`, `duckdb`, `duckdbRunInDuckdb`, `gtid`, `replMode`, `role`,
  `installGcacheInspector` (Galera).
- Config `mariadbConfig`: role (standalone|primary|secondary|seed|member), mariadbMajor/Version,
  replMode, gtid, gtidDomainId, readOnly, sourceHost, clusterAddress, sstMethod, ports [3306],
  exportPort.

**Decisions**
- A `zz-` drop-in instead of owning my.cnf — because the package's conf.d is included from my.cnf
  and directory order makes the drop-in win.
- Option values quoted (`mariadbOptQuote`) — because `#` mid-line starts a comment and node
  passwords contain `#`.
- `run_in_duckdb()` off although the package turns it on — because it gives any SUPER account DuckDB's
  file and network access.
- GTID domain from the label — shared inside a topology, distinct between clusters, non-zero, stable
  across deploys.
- Galera joiners sequential — because a donor serves one SST at a time and parallel joins wedge it
  in Donor/Desynced.

**Pitfalls**
- MariaDB does not initialize an empty datadir by itself; the marker is `mysql/global_priv.frm`.
- On redeploy root signs in by password, not unix_socket: `mdb_root` must try both modes.
- `SET GLOBAL gtid_slave_pos` fails with 1198 while a slave thread runs: `STOP SLAVE` first.
- Anonymous users shadow `'%'` accounts over localhost: drop them.
- The read-only drop-in needs a `[mysqld]` header or every client invocation breaks.
- No `super_read_only`: SUPER accounts can still write on a secondary (the form says so).
- The SST account must exist on the donor before any joiner starts.
- Some packaged units drop `$_WSREP_NEW_CLUSTER`; restore it with the drop-in.
- `monitor` needs `SLAVE MONITOR` and `BINLOG MONITOR`.

**Check** — `mariadb_test.go` (`TestMariaDBMajorOf`, `TestMariaDBGTIDDomainIsStableDistinctAndNonZero`,
`TestMariaDBOptQuoteProtectsHashInPasswords`, `TestMariaDBGaleraCnfHasRequiredSettings`,
`TestMariaDBReplCnfUsesMariaDBGTIDVocabulary`, `TestMariaDBAttachScriptUsesMasterUseGtid`,
`TestMariaDBBaselineStopsSlaveBeforeResettingGTID`, `TestMariaDBDatadirInitGuardsOnPrivilegeStore`,
`TestMariaDBPackagesAndPaths`, `TestMariaDBScriptsSurviveARedeploy`,
`TestMariaDBReadOnlyDropInHasSectionHeader`, `TestMariaDBGrantsIncludeSlaveMonitor`,
`TestMariaDBBaselinesDropAnonymousUsers`, `TestMariaDBOrchestratorGrantCoversEveryProbe`);
`mariadb_duckdb_test.go` (`TestMariaDBDuckDBIssues`, `TestMariaDBDuckDBScripts`).

### Percona XtraDB Cluster

Frame `pxc`: Galera data members (`regular`) and optional `arbitrator` (garbd) members.

**Build**
- Members of each role sorted by label; the first regular member bootstraps. gcomm address = comma
  list of regular FQDNs. Ports 3306, 4567, 4444, 4568 (`pxcPorts`); only regular members publish
  3306.
- Keyed cluster (`mysqlKeyringKind(frame) != ""`): before any member starts, `pxcClusterSSL` signs
  ONE certificate on the Intranet node (`pxcMintClusterSSLScript`: SANs = every member FQDN and
  short name, CN = sanitized label, TTL from the frame), reads the five PEMs back and deletes them
  there; each data member stages them in `/etc/mysql/pxc-ssl` (`pxcClusterSSLScript`).
- Phase 1, parallel `pxcPrepareNode`: `percona-xtradb-cluster` (or `percona-xtradb-cluster-garbd`
  for arbitrators), proxy written straight into dnf.conf / apt.conf.d; data members also get
  XtraBackup of the series and pmm-client if monitored; keyring staged; `pxcMyCnf`. Reconcile DNS.
- `pxcMyCnf`: optional GTID; binlog always on (`log_bin=binlog`, replica-updates option);
  `binlog_format=ROW`, `innodb_autoinc_lock_mode=2`, `pxc_strict_mode=ENFORCING`;
  `pxc_encrypt_cluster_traffic=OFF`, or `ON` with `ssl-*` in `/etc/mysql/pxc-ssl` when keyed;
  `wsrep_provider` (`/usr/lib64/galera4/…` RHEL, `/usr/lib/galera4/…` Debian),
  `wsrep_cluster_name=<label>`, `wsrep_cluster_address=gcomm://…`, `wsrep_node_name=<host>`,
  `wsrep_node_address=<fqdn>`, `wsrep_sst_method=xtrabackup-v2`; tuning; keyring options; when
  keyed a trailing `[sst]` section with `encrypt=4` and the SSL files.
- Phase 2, sequential: `pxcBootstrap` (`systemctl start mysql@bootstrap`, root password, users
  admin, app, repl, monitor, cluster, clustercheck, `RESET`, print cluster size), `/root/.my.cnf`,
  per-node cert unless keyed (logged); LDAP/OIDC on the bootstrap member while alone
  (`pxcBootstrapAuth`) and staged on each joiner before start (`pxcStageAuth`); joiners `pxcJoin`
  one by one (`systemctl start mysql`, Type=notify blocks until synced); arbitrators
  `pxcStartGarbd` (writes `/etc/sysconfig/garb` RHEL or `/etc/default/garb` Debian with
  `GALERA_NODES` host:4567 list and `GALERA_GROUP`, starts `garb`). Then every member arrives at the
  barrier.
- Phase 3 per member: `verifyMySQLKeyring` (end-to-end on the bootstrap member only; not on
  arbitrators), PMM (`pxcRegisterPMM`), running.
- No Orchestrator on PXC; no `orchestrator` user.

**Contracts**
- Compose kind `pxc` (1–9, default 3; links monitor, ldap, oidc, backup, vault).
- Fields `pxcMajor` (default 8.0; 8.0|8.4|9.7), `pxcVersion`, `role` (`regular`|`arbitrator`),
  `gtid`, `enableVault`, `openbaoNodeId`, `keyringFile`, encryption fields, `useXtraBackup`,
  `xbPitr`, `seaweedfsBucket`, `installGcacheInspector`, LDAP/OIDC fields.
- Units `mysql@bootstrap`, `mysql`, `garb`. Config `pxcConfig`: cluster, image, os, role, hostname,
  fqdn, serverId, pxcVersion, bootstrap, gtid, generateCert, useProxy, monitoredBy, ports,
  exportPort.

**Decisions**
- `xtrabackup-v2` SST — because with a keyring PXC refuses rsync SST; XtraBackup re-encrypts with a
  transition key.
- One shared cluster certificate — because PXC requires identical key and cert on every member for
  encrypted cluster traffic, and a keyed cluster must encrypt SST or it can never add a second
  member.
- Cluster certificate minted on the Intranet node — so the CA key never leaves it.
- Shared TLS outside the datadir — because a joiner's datadir must be empty and is replaced by SST,
  while the files must exist before the start.
- Users created once on the bootstrap member — joiners inherit them and the empty GTID baseline by
  SST.

**Pitfalls**
- Emulated (Rosetta) joiners can be left with an unremovable `/var/lib/mysql/.cache`: on a failed
  start remove it, start mysqld standalone once, shut down cleanly, retry; liveness accepts
  "Access denied" because the root password arrives with SST (`pxcJoinScript`).
- Per-node certificates on a keyed cluster break cluster traffic; skip them.
- EL10 PXC is 8.4-only; the Percona Server distro exclude is not wired to PXC.

**Check** — `dbvault_test.go` (`TestEncryptedPXCTurnsOnClusterTraffic`,
`TestClusterSSLStagingIsOutsideTheDatadir`); `keyringfile_test.go`
`TestKeyringFilePXCTurnsOnClusterTraffic`; `mysqlcnf_test.go` `TestPXCCnfDisablesVendorIdentity`;
`orchestrator_test.go` (`TestPXCHasNoOrchestratorWiring`, `TestPXCFrameFormHasNoOrchestratorPicker`);
`replication_test.go` `TestFrameMajorPXC`.

### InnoDB Cluster and Group Replication

Frame `innodb`: Percona Server from a Percona Distribution for MySQL (PDPS) repository, as an InnoDB
Cluster managed by MySQL Shell or as raw Group Replication, with MySQL Router on each member.

**Build**
- Repository `pdpsRepo`; empty → newest LTS (`defaultPDPSRepo(loadPDPSCatalog())`). Series from
  `psMajorOfRepo`. Install `percona-server-server` (+ `percona-mysql-router` with `mysqlRouter`,
  + `percona-mysql-shell` for `innodbcluster`) via `pdps_enable`, which resolves the stored name
  against percona-release's "Available repositories" list with dashes ignored and reports a failed
  enable.
- Modes (`replMode`): `innodbcluster` (default) or `groupreplication`. Group name: UUID reused from
  any member's stored config, else new (`genUUID`). Seeds `fqdn:33061`.
- `innodbMyCnf`: always `gtid_mode=ON`, `enforce_gtid_consistency=ON`, `log_bin`,
  `log_replica_updates=ON`, ROW; raw GR adds `plugin_load_add=group_replication.so`, group name,
  `start_on_boot=OFF`, local address, seeds, single-primary ON, update-everywhere checks OFF,
  `ip_allowlist=AUTOMATIC`, `group_replication_recovery_get_public_key=ON`; tuning. `read_only` is
  left to GR.
- Base (`innodbBaseScript`, parallel): datadir init, start, root password, relax policy, repl user
  with `sql_log_bin=0` (`REPLICATION SLAVE, BACKUP_ADMIN, CONNECTION_ADMIN,
  GROUP_REPLICATION_STREAM`; fallback without the last two), cluster user locally with
  `sql_log_bin=0`, RESET, recovery channel credentials.
- Raw GR (`innodbFormGroup`): bootstrap the first member (`group_replication_bootstrap_group`
  ON/START/OFF, wait ONLINE 30 × 2 s), create admin, app, monitor, cluster (replicated), then each
  joiner `START GROUP_REPLICATION`, wait ONLINE 60 × 2 s.
- InnoDB Cluster (`innodbShellClusterScript`, first member, as `cluster`): create users;
  `dba.configureInstance` with `{interactive:false, restart:false}` on Shell 8.0/5.7, else
  `{restart:false}` (from `mysqlsh --version`); reuse `dba.getCluster(<sanitized label>)`, or clear
  leftovers (stop GR, drop `mysql_innodb_cluster_metadata`, reset the recovery channel) and
  `createCluster`; per other member `configureInstance` + `addInstance` with
  `recoveryMethod:'clone'`, tolerating "already"; every call under `timeout`.
- Router (each member, with `mysqlRouter`): InnoDB Cluster → `mysqlrouter --bootstrap
  cluster@<member fqdn>:3306 --user=mysqlrouter --force --conf-use-sockets`; raw GR → static
  `/etc/mysqlrouter/mysqlrouter.conf` (`routing:rw` 6446 first-available, `routing:ro` 6447
  round-robin, all members). `routerStart` enables and restarts separately and checks active for
  20 s.
- Export publishes Router 6446 (requested host port) and 6447 (random) only with Router; host ports
  recorded as `rwPort`/`roPort`.
- Per member: cert, PMM, running. No barrier, no keyring, no Orchestrator.

**Contracts**
- Compose kind `innodb` (1–9; scalars `replMode`, `mysqlRouter`; `version=` is a PDPS repo name).
- Fields `replMode`, `pdpsRepo`, `mysqlRouter` (default true), `os`, `osVersion`. Ports 3306,
  33061, 6446, 6447.
- Config `innodbConfig`: cluster, image, os, arch, pdpsRepo, replMode, hostname, fqdn, serverId,
  groupName, bootstrap, router, rwPort, roPort, generateCert, useProxy, monitoredBy, ports.

**Decisions**
- Datadir initialized with a GR-free minimal config — because the package's own init loads the GR
  plugin from my.cnf and aborts.
- Cluster user created locally on every member — because Shell connects to joiners as it before
  they are cloned.
- Leftover GR state and metadata cleared before `createCluster` — because Shell crashes adopting
  stale GR.
- `recovery_get_public_key=ON` — because `caching_sha2` recovery without TLS fails "Authentication
  requires secure connection".

**Pitfalls**
- percona-release `setup` and `enable` take different spellings (`pdps97lts` vs `pdps-97-lts`);
  `enable` has no `-y`.
- `innodbBaseScript` needs `VPRELAX` and `AUTH_PLUGIN` in its env or the Debian `ALTER USER` is a
  syntax error.
- Shell 8.4 rejects `interactive`.
- Debian `mysql-router` is SysV: `enable --now` returns 0 and does nothing.
- Shell runs without a TTY: every call non-interactive and under `timeout`.

**Check** — `mysql97_test.go` (`TestPDPSCatalogueOffersOnlyEnableableRepos`,
`TestInnoDBInstallResolvesTheRepoName`); `mariadb_test.go` `TestInnoDBShellOptionsAreVersionSelected`;
`mysqltuning_test.go` `TestMySQLTuningInEveryCnf`.

### Cross-cluster replication links

**Build**
- An `async` or `bidir` edge between two member nodes of type `pxc` or `mysql` in two different
  frames of type `pxc` or `mysql` is a cross-cluster link (`replMember`, `replicationLinks`).
  `async`: From = source, To = replica, one channel on the replica. `bidir`: two directed links.
- Channel name `xrepl_<source host>`, host sanitized to `[A-Za-z0-9_]` (`replChannelName`).
- Positioning: GTID auto-position when both frames have `gtid`; otherwise file/position read from
  the source at apply time (`sourceBinlogPos`: `SHOW BINARY LOG STATUS` on `mysqlModernMajor`,
  else `SHOW MASTER STATUS`).
- No RESET on either side. The replica authenticates with the source's `repl` credentials; every
  MySQL-family member has the same family secrets, so one cluster's `repl` works on another.
- New GTID channel: if the channel does not exist yet, `GTID_SUBTRACT(<source gtid_executed>,
  @@global.gtid_executed)` is added to the replica's `gtid_purged` in the `'+…'` form, so only
  changes after link creation replicate; guarded by "channel exists" in
  `performance_schema.replication_connection_configuration` (`replChannelApply`).
  `sourceGTIDExecuted` reads with `mysql -N --raw` and strips all whitespace.
- Apply script: `STOP REPLICA FOR CHANNEL`; optional seed; `CHANGE REPLICATION SOURCE TO
  SOURCE_HOST=<fqdn>, SOURCE_PORT=3306, SOURCE_USER, SOURCE_PASSWORD, GET_SOURCE_PUBLIC_KEY=1,
  <pos> FOR CHANNEL`; `START REPLICA`; poll `SHOW REPLICA STATUS FOR CHANNEL` 15 × 2 s, else print
  Running/Last_*_Error and exit 1. A 5.7 replica uses `replChannelApply57`/`replChannelPrune57`
  (MASTER/SLAVE vocabulary, no public-key option, best-effort seed).
- Prune (`replChannelPrune`): on every replication-capable member, every channel `LIKE 'xrepl\_%'`
  not in `KEEP` is stopped and `RESET REPLICA ALL FOR CHANNEL`; members without links are visited
  too.
- `reconcileReplication` is the last deploy phase, in its own goroutine under `deployScope`, on
  every (re)deploy: wait for the stack barrier, then `waitNodeRunning` (3 s poll, deploy timeout)
  for every node in a link, then apply in `replicaApplyOrder` (topological sort over links whose
  source is itself a replica; cycles broken by smallest remaining in-degree, ties by id; the rest
  appended sorted).
- Log lines go to the replica's progress log (`replLogln`): `cross-cluster replication: A → B
  (channel …, GTID auto-position | file/position f:p)` or `… FAILED: …`. One failed link logs and
  the rest continue; prune runs with the channels that succeeded.
- Validation: error if an endpoint is not a pxc/mysql member, both are in one frame, or a pair is
  duplicated (either direction); warning when either frame has GTID off, when both ends resolve to
  the same server-id (`memberServerID`), and for every `bidir` (multi-writer).

**Contracts**
- Edge `{type: "async"|"bidir", from: {node}, to: {node}}`; frame fields `gtid`, `psMajor`,
  `pxcMajor`; `frameMajor` (mysql → `psMajorOf(psMajor)`; pxc → 8.4/9.7 else 8.0); catalogue
  `mysqlCatReplEdges`.

**Decisions**
- Seed `gtid_purged` on a new auto channel — because an SST-joined PXC source has purged early
  binlogs and plain auto-position fails with fatal 1236.
- Seed only on channel creation — because a later reconcile would skip transactions committed
  since.
- Apply in dependency order and read the source position at apply time — because a chained source
  gains its upstream's GTIDs only once its own channel is applied.
- Barrier before any link — so every cluster is at an empty GTID baseline first.
- Only frames that arrive are in the barrier — because InnoDB/GR and MariaDB Galera never arrive
  and would make every other cluster wait out the deploy timeout; a frame gaining members is out
  for the same reason.

**Pitfalls**
- MariaDB, MySQL Community and InnoDB/GR members are not link endpoints, even though `mariadbrepl`
  and `mysqlcerepl` are barrier frames (for their own attach).
- Without `--raw`, a multi-UUID GTID set comes back with a literal `\n` and breaks the seed SQL.

**Check** — `replication_test.go` (`TestReplicaApplyOrderChain`, `TestReplicaApplyOrderPlainPrimary`,
`TestFrameMajorPXC`, `TestConfiguringMarker`).

### ProxySQL

A ProxySQL node (`type: "proxysql"`) or ProxySQL cluster frame in front of a PXC, Percona Server
replication or MySQL Community replication frame.

**Build**
- Runs on `pxcImage(os, osVersion, arch)`, standalone or in a frame of 1–9 members (default 3).
  Admin 6032, clients 6033.
- Backend (`backendFrameForProxySQL`): walk association edges undirected from the node (or the
  frame) to the first `pxc`, `mysql` or `mysqlcerepl` frame, so a ProxySQL chained behind another
  finds the upstream backend. `replBackendFrame` reports `mysqlcerepl` as kind `mysql` with
  `mysqlceSyntheticFrame`.
- Standalone deploy (`provisionProxySQLInstance`): record pending config/secrets → wait Intranet →
  wait backend running (`waitPXCRunning` / `waitMySQLRunning`) → privileged container (publish 6033
  at `exportHostPort` and 6032 on a free port with `exportEnabled`) → systemd → CA, IPv4,
  Repository, proxy → install from its source (`proxysqlInstallStep`) → the backend series'
  Percona Server client (`proxysqlInstallClientRHEL/Debian`; EL disables the `mysql` dnf module
  first) → pmm-client only with `pmmNodeId` → start and configure → `proxysqlLegacyAuth` → PMM
  (best effort) → Running.
- Start (`proxysqlStartScript`): `systemctl enable --now proxysql`; connect to 6032 with the target
  credential or admin/admin; if still default, set `admin-admin_credentials` to
  `admin:<PROXYSQL_ADMIN_PASSWORD>` and persist.
- Configuration per backend:
  - PXC, source Percona or `upstream-admin`: `/etc/proxysql-admin.cnf` (`export K="v"`: PROXYSQL_*,
    CLUSTER_USERNAME/PASSWORD = PXC `cluster`, CLUSTER_HOSTNAME = first data member, MONITOR_*,
    CLUSTER_APP_*, MODE), then `proxysql-admin --enable --use-existing-monitor-password`, retried
    20 × 2 s.
  - PXC, source `upstream-native` (`proxysqlGaleraConfigureScript`, over 6032):
    `mysql_galera_hostgroups` writer 10 / backup writer 12 / reader 11 / offline 13,
    `max_transactions_behind` 100; `singlewrite` = `max_writers 1`, `writer_is_also_reader 2`,
    app-user rules `^SELECT.*FOR UPDATE`→10, `^SELECT `→11; `loadbal` = `max_writers 1000000`, no
    rules. Servers = data members only.
  - MySQL replication, any source (`proxysqlMySQLConfigureScript`): `mysql_replication_hostgroups`
    writer 10 / reader 20, every member inserted in 10 (the monitor moves read_only ones to 20),
    app user default 10; `rwsplit` adds `^SELECT.*FOR UPDATE`→10, `^SELECT`→20; `primary` clears
    rules.
- Modes: PXC `singlewrite` (default) | `loadbal`; MySQL `rwsplit` (default) | `primary`. The
  effective mode and `backendKind` are written to each deployment's config.
- `proxysqlLegacyAuth`: against the backend's write endpoint as `cluster`, moves the app user to
  `mysql_native_password` only when the installed ProxySQL is below 2.6 and the user is on
  `caching_sha2`; leaves a one-line note in the deploy log.
- Cluster frame (`provisionProxySQLFrame`): members by label; phase 1 prepares every member in
  parallel (`proxysqlPrepareMember`); `reconcileStackDNS`; phase 2 `proxysqlClusterScript` on every
  member (adds `cluster:<CLUSTER_PASSWORD>` to `admin-admin_credentials`, sets
  `admin-cluster_username/password`, fills `proxysql_servers` with every member FQDN:6032); phase 3
  configures only `members[0]`; phase 4 PMM per member. Any member failing stops the frame; each
  records its own error.
- Package source (`proxysqlSource`):
  - `""` Percona: `proxysql2`/`proxysql3` from percona-release `proxysql` (installs `which`),
    bundled proxysql-admin.
  - `upstream-admin`: repo.proxysql.com `proxysql-<X.Y>.x` (signing key fetched through
    `HTTPS_PROXY` with `useProxy`) plus proxysql-admin scripts from the percona/proxysql-admin-tool
    tag `v2.7.3` (major 2) or `v3.0.6` (major 3) (`proxysqlAdminToolScript`).
  - `upstream-native`: repo.proxysql.com package, no proxysql-admin.
  - Upstream installs verify origin: EL checks `dnf info` "From repo" = `proxysql-upstream`;
    Debian picks the exact build from repo.proxysql.com rows of `apt-cache madison`.
  - Series directory: pinned version's X.Y, else newest catalogue version for the image, else
    `3.0.x`/`2.7.x` (`proxysqlUpstreamSeries`).
- Validation: no backend → error. `proxysqlBackendIssues` refuses Percona source + PXC whose series
  proxysql-admin cannot read (8.4 needs ≥ 2.7.3, 9.x needs ≥ 3.0.9; blank = newest), `upstream-admin`
  + PXC 9.x, and any ProxySQL below 2.6 with a backend on 8.4 or 9.x. `proxysqlSourceIssues`
  refuses an unknown source, a version outside the major, or a version the upstream catalogue
  lacks for the image.
- Activity (`proxysqlActivity`): sessions and pools (optionally digests) over 6032 with the stored
  admin credential; kill = `KILL CONNECTION`.

**Contracts**
- Fields (node and frame, locked once deployed): `os`, `osVersion`, `arch`, `proxysqlSource`
  (`""|upstream-admin|upstream-native`), `proxysqlMajor` (`"2"|"3"`, default 2),
  `proxysqlVersion`, `mode`, `useProxy`, `repositoryNodeId`, `pmmNodeId`; node only
  `exportEnabled`, `exportHostPort`, sizing.
- Edges: backend frame → proxysql (directional, required; the frame takes one association line in
  all); proxysql → proxysql chain; proxysql → simulator nodes (stocksim, perfsim).
- Config `proxysqlConfig` (image, os, arch, major, proxysqlVersion, hostname, fqdn, mode,
  backendKind `pxc|mysql|postgresql`, proxysqlCluster, cluster, clusterHost, monitoredBy, source,
  repo, adminPort, mysqlPort, pgPort, ports); secrets `proxysqlSecrets` (admin, app, monitor,
  cluster users and passwords) copied from the backend's `pxcSecrets`.
- Env `PROXYSQL_ADMIN_PASSWORD` (from the node passwords, re-read each deploy).
- `GET /api/catalog/proxysql[?source=upstream-admin|upstream-native]`; versions.yaml sections
  `proxysql` and `upstream_proxysql`, keyed "2"/"3".
- Compose kinds `proxysql` (scalars `mode`, `source` = `percona|upstream-admin|upstream-native`;
  count > 1 refused with a pointer to `proxysql-cluster:N`) and `proxysql-cluster` (1–9, default 3,
  scalar `mode`, Percona catalogue).
- Files: `/etc/proxysql-admin.cnf`, `/etc/yum.repos.d/proxysql-upstream.repo`,
  `/etc/apt/keyrings/proxysql-upstream.gpg`, `/etc/apt/sources.list.d/proxysql-upstream.list`,
  `/usr/bin/proxysql-admin*`.

**Decisions**
- A cluster configures only its first member — because ProxySQL clustering syncs servers, users and
  rules to the rest.
- MySQL replication backends configured over the admin interface for every source — because
  proxysql-admin supports only PXC.
- `upstream-native` uses proxysql-admin's host-group numbers and rules — so both upstream options
  route alike.
- The installed client is the backend's own series — because proxysql-admin reads the client
  version to decide what it supports.
- `monitor` has `MAX_USER_CONNECTIONS 100` on every baseline — because each ProxySQL holds 1–2
  monitor connections and a 9-member ProxySQL cluster exceeds 10.

**Pitfalls**
- ProxySQL 2.0–2.5 cannot authenticate to `caching_sha2_password` backends: downgrade the app user
  on 8.0, refuse 8.4/9.x.
- proxysql-admin prompts about the monitor password unless `--use-existing-monitor-password`.
- proxysql-admin shells out to `which`, missing on minimal EL images.
- EL8's `mysql` dnf module hides `percona-server-client`; 5.7's client package name differs
  (`psClientPackage`); 9.7 has no `setup` alias, so the script enables the repository by name.
- Percona's packages also provide "proxysql": an upstream install must verify the origin.
- Start proxysql (admin password rewritten) before `proxysql-admin --enable` connects.
- Member FQDNs must resolve before `proxysql_servers` is filled: reconcile DNS between phases.

**Check** — `proxysqlsource_test.go` (`TestProxySQLUpstreamSeries`, `TestProxySQLInstallStep`,
`TestProxySQLSourceIssues`, `TestProxySQLBackendIssuesBySource`, `TestProxySQLGaleraEnv`,
`TestComposeProxySQLSource`); `deploywait_test.go` (`TestProxySQLBelow26`, `TestProxySQLBackendMatrix`,
`TestWaitProxySQLRunningFailsWhenEveryMemberFailed`,
`TestWaitProxySQLRunningWaitsWhileAMemberMayStillComeUp`); `proxy_mysqlce_test.go`
(`TestProxiesFrontMySQLCommunity`, `TestReplBackendFrameLeavesOthersAlone`).

### HAProxy

A standalone HAProxy node in front of exactly one cluster: MySQL kinds here; PostgreSQL backends
are added in The PostgreSQL family.

**Build**
- Backend: `haproxyClusterFrames` collects frames directly associated with the node;
  `haproxyBackend` requires exactly one of `pxc`, `mysql`, `mysqlcerepl` (or the PostgreSQL kinds);
  0 or more than one is a validation error. MariaDB and InnoDB frames are not backends.
- Ports: writes 5000, reads 5001, stats 7000; stats serves HTML at `/` and Prometheus metrics at
  `/metrics` (`http-request use-service prometheus-exporter`). With `exportEnabled`: 5000 at
  `exportHostPort`, 5001 and 7000 on free ports.
- Deploy (`provisionHAProxy`): Intranet → wait backend members → container → systemd →
  CA/IPv4/Repository/proxy → install from source → record `Repo` from
  `/etc/haproxy/.dbcanvas-repo` → pmm-client if monitored → health responder on every backend
  member → `/etc/haproxy/haproxy.cfg` → `haproxyStartScript` → PMM (best effort).
- PXC backend: `pxcSetupClustercheck` on each data member installs `/etc/dbcanvas-clustercheck.cnf`
  (user `clustercheck`, socket `/var/lib/mysql/mysql.sock`), `/usr/local/bin/dbcanvas-clustercheck`
  (HTTP 200 when `wsrep_local_state` = 4, else 503) and `mysqlchk.socket` (ListenStream 9200,
  `Accept=yes`) + `mysqlchk@.service`. `haproxyPXCCfg`: write listener with the first member active
  and the rest `backup`; read listener round-robin over all; `option httpchk`, `check port 9200`,
  `inter 3s fall 3 rise 2 on-marked-down shutdown-sessions`.
- Replication backend: `mysqlReplSetupHealthCheck` installs `/usr/local/bin/dbcanvas-mysqlchk` on
  9200: `/primary` → 200 iff `@@read_only`=0, `/replica` → 200 iff `@@read_only`=1.
  `haproxyMySQLCfg`: every member in every backend; writes check `GET /primary`; the read frontend
  uses `<cluster>_read_replicas` (`GET /replica`) while `nbsrv > 0`, else `<cluster>_read_primary`.
- Package source (`haproxySource`): `""` OS repository (no version pin); `percona` =
  `percona-haproxy` from `ppg-NN` repositories (2.8 LTS), trying the PostgreSQL backend's own
  series first then 19…13 (`haproxyPPGOrder`; MySQL backends newest first); `pgdg` =
  `pgdg-rhelN-extras` (EL only). All install the same binary, unit and config path.
- Start (`haproxyStartScript`): `haproxy -c`, `setsebool -P haproxy_connect_any 1` when SELinux
  enforces, restart, journal tail on failure.

**Contracts**
- Fields (locked once deployed): `os`, `osVersion`, `haproxySource` (`""|percona|pgdg`),
  `haproxyVersion`, `useProxy`, `exportEnabled`, `exportHostPort`, `pmmNodeId`, `repositoryNodeId`,
  sizing.
- Config `haproxyConfig`: image, os, arch, hostname, fqdn, backend (`patroni|repmgr|spock|pxc|mysql`),
  cluster, members, useProxy, monitoredBy, ports, writePort, readPort, statsPort, source, version,
  repo.
- `GET /api/catalog/haproxy?source=percona|pgdg`; versions.yaml `percona_haproxy`, `pgdg_haproxy`
  keyed by branch ("2.8").
- Compose kind `haproxy` (scalar `source` = `os|percona|pgdg`; `version=` a build or a branch
  resolved to its newest build by `resolveHAProxyVersion`; `pgdg` on Debian refused).
- Files on backend members: `/etc/dbcanvas-clustercheck.cnf` or `/etc/dbcanvas-mysqlchk.cnf`,
  `/usr/local/bin/dbcanvas-clustercheck|dbcanvas-mysqlchk`, `mysqlchk.socket`, `mysqlchk@.service`.

**Decisions**
- PXC writes go to one active member with the rest as backups — to avoid multi-writer conflicts.
- `clustercheck` created in every baseline, not at HAProxy deploy — because a later write would be
  an errant transaction across cross-cluster replication.
- One responder answers `/primary` and `/replica` from `@@read_only` — so role changes need no
  HAProxy change.

**Pitfalls**
- The responder must drain the HTTP request before replying, or the kernel sends RST and httpchk
  reports "Connection reset by peer".
- SELinux on VM nodes blocks 5000/5001/7000 without `haproxy_connect_any`.
- `haproxyPPGOrder` must not use `ppgMajorOf`, whose "" → 16 default would put ppg-16 first for a
  MySQL backend.
- The repository actually used is read back from the marker file, not assumed.

**Check** — `haproxysource_test.go` (`TestHAProxyCatalogVersions`, `TestHAProxySourceIssues`,
`TestHAProxyPPGOrder`, `TestHAProxyInstallStep`, `TestResolveHAProxyVersion`,
`TestComposeHAProxySource`); `proxy_mysqlce_test.go` `TestProxiesFrontMySQLCommunity`.

### Orchestrator

A standalone Orchestrator node that discovers asynchronous replication frames and mails alerts.

**Build**
- Installs `percona-orchestrator` + `percona-orchestrator-client` (+ `which`, `curl`) from a PDPS
  repository: first entry of the PDPS catalogue, fallback `pdps-84-lts` (`orchestratorRepo`);
  `$VER` pins via `pin_install`.
- `/etc/orchestrator.conf.json` (`orchestratorConfJSON`): `ListenAddress :3000`, `BackendDB sqlite`
  at `/usr/local/orchestrator/orchestrator.sqlite3`, `MySQLTopologyUser/Password` = the
  `orchestrator` account, `MySQLTopologySSLSkipVerify`, `DefaultInstancePort 3306`,
  `DiscoverByShowSlaveHosts`, `InstancePollSeconds 5`, no auth, `OnFailureDetectionProcesses` =
  alert hook when `alertEmail` is set.
- Debian/Ubuntu gets `/etc/systemd/system/orchestrator.service` (`orchestratorUnitFile`,
  `WorkingDirectory /usr/local/orchestrator`, `orchestrator http`); RHEL uses the packaged unit.
  Start, then wait for `GET /api/status` `"Healthy":true` (60 s).
- UI :3000 always published; the host port is reused across redeploys
  (`orchestratorConfig.ExportPort`).
- Alerts: `/usr/local/bin/dbcanvas-orch-alert.sh` speaks SMTP over `/dev/tcp` to
  `intranet.<domain>:25`, from `orchestrator@<domain>` to `alertEmail` (a bare local part gets
  `@<domain>`); default `admin`. A change needs a redeploy.
- Linking: replication frames carry `orchestratorNodeId` (relation `orchestrator`), not an edge.
  Only `mysql`, `mariadbrepl`, `mysqlcerepl` are orchestratable (`orchestratableFrame`). At the end
  of those frames' deploy and after a join, `registerOrchestrator` waits for the Orchestrator node
  to run, then `orchestrator-client -c discover -i <fqdn>:3306` per member (best effort).
- Live link: `POST /api/stacks/{id}/frames/{fid}/orchestrator` `{orchestratorNodeId}` → 409 if the
  node is not running; writes `orchestratedBy` into each running member's config and seeds
  discovery; `""` only clears the link.

**Contracts**
- Node fields `os`, `osVersion`, `orchestratorVersion`, `alertEmail` (default `admin`), `useProxy`,
  `repositoryNodeId`, sizing; frame field `orchestratorNodeId`.
- Config `orchestratorConfig`: image, os, arch, hostname, fqdn, version, alertEmail, exportPort;
  member config `orchestratedBy`.
- `GET /api/catalog/orchestrator`; compose kind `orchestrator` (scalar `alertEmail`, catalogue
  `percona_orchestrator`, exportable).

**Decisions**
- PDPS repositories only — because the PXC distribution does not carry percona-orchestrator.
- Galera and Group Replication frames are not orchestratable — because members elect their own
  primary and Orchestrator must never run a failover there.
- Embedded SQLite — so no extra database is provisioned.
- Frame → Orchestrator is a field relation like `pmmNodeId` (one to many).

**Pitfalls**
- The Debian package ships no systemd unit.
- `orchestrator-client` needs `which` and `curl`; `which` is missing on Oracle Linux 9.
- Without `WorkingDirectory /usr/local/orchestrator` every `/web/` page returns 500 "templates/layout
  is undefined".
- The alert script must read every multi-line SMTP reply in full or the conversation desyncs after
  EHLO.
- The replication frame can finish before the Orchestrator node: `registerOrchestrator` waits.

**Check** — `orchestrator_test.go` (`TestOrchestratorConfJSONIsValid`, `TestOrchestratorAlertScript`);
`mariadb_test.go` (`TestOrchestratableFramesAreReplicationOnly`,
`TestOrchestratorDefaultAlertResolvesToTheIntranetMailbox`).

### Keyring and encryption at rest

Transparent data encryption for Percona Server, PXC and MySQL Community, keyed by a local keyring
file or by OpenBao, with optional binlog, redo/undo and temp encryption and an Encryption tab.

**Build**
- One keyring per server at most: `mysqlKeyringKind(frame)` → `vault` | `file` | `""`, chosen at
  design time on a standalone node or a frame.
- Shape follows the series (`mysqlKeyringComponent`): 8.4/9.7 components
  (`component_keyring_file`, `component_keyring_vault`); 5.7/8.0 plugins (`keyring_file`,
  `keyring_vault`) loaded with `early-plugin-load`.
- Staged before mysqld's first start: `prepareMySQLKeyring` returns the `[mysqld]` lines, written
  into the node's own config by `mysqlWriteNodeCnf`. Callers: Percona Server members and
  standalone, `mysqlcePrepareNode`, PXC data members.
- Every keyring line set adds `default_table_encryption=ON` where the server has it (8.0.16+).
- Each member has its own keyring (own file or own OpenBao mount).
- Keyring directory `/var/lib/mysql-keyring` (mysql:mysql 0750).
- Keyring file, 5.7/8.0: check `keyring_file.so` exists (excluding `*/debug/*`, `*xtrabackup*`);
  lines `early-plugin-load=keyring_file.so`, `keyring_file_data=/var/lib/mysql-keyring/keyring`.
- Keyring file, 8.4/9.7: resolve `plugin_dir` from `mysqld --no-defaults --verbose --help`
  (fallback: find `component_keyring_file.so` excluding debug and xtrabackup copies); pre-create
  `/var/lib/mysql-keyring/component_keyring_file` empty, mysql:mysql 0640; write
  `<plugin_dir>/component_keyring_file.cnf` = `{"path": "/var/lib/mysql-keyring/component_keyring_file",
  "read_only": false}` (0640 mysql) and manifest `<dir of mysqld>/mysqld.my` =
  `{ "components": "file://component_keyring_file" }` (0644). No my.cnf keyring lines.
- OpenBao: wait for the linked OpenBao node (`waitOpenBaoReady`), create the server's own KV mount
  `mysql-<host>` (KV v1 on 5.7, KV v2 otherwise) and a same-named policy, mint a token
  (`bao token create -policy=<mount> -period=768h -field=token`). With TLS on OpenBao, `vault_ca`
  points at the Intranet CA already in the trust store (`caAnchorFor`).
  - 5.7/8.0: `/var/lib/mysql-keyring/keyring_vault.conf` (mysql 0600) with `vault_url`,
    `secret_mount_point`, `token`, `vault_ca`, and `secret_mount_point_version = 2` on KV v2;
    lines `early-plugin-load=keyring_vault.so`, `keyring_vault_config=<conf>`.
  - 8.4/9.7: `<plugin_dir>/component_keyring_vault.cnf` (mysql 0600) `{timeout:15, vault_url,
    secret_mount_point, secret_mount_point_version:"AUTO", token, vault_ca}` + manifest naming
    `file://component_keyring_vault`.
- Extra encryption (`mysqlEncryption{encryptBinlog, encryptRedoUndo, encryptTemp}`) maps to
  `binlog_encryption`; `innodb_redo_log_encrypt` + `innodb_undo_log_encrypt`;
  `innodb_temp_tablespace_encrypt`, each `<var>=ON` beside the keyring lines.
- Verify (`verifyMySQLKeyring`): plugin ACTIVE in `information_schema.plugins` or component `Active`
  in `performance_schema.keyring_component_status`; on the writable member only (standalone,
  replication primary, PXC bootstrap member) create and drop `dbcanvas_tde_check.probe (id INT
  PRIMARY KEY) ENCRYPTION='Y'`; a keyring file must be non-empty; then `verifyMySQLEncryption`
  (each turned-on variable reads `1|ON|MASTER_KEY|KEYRING_KEY`). Failure fails the node's deploy. A
  joined PXC member verifies without the table.
- A keyed PXC cluster forces `pxc_encrypt_cluster_traffic=ON` with the shared cluster certificate
  and `xtrabackup-v2` SST (see Percona XtraDB Cluster).
- Recorded as `Deployment.Config["vault"]` = `vaultInfo{enabled, provider ("file" | "" = OpenBao),
  method, addr, openbao, mount, kvVersion, caCert, confFile, keyringFile, encrypts[], rotatedAt}`,
  never the token.
- Validation: `keyringFileIssues` (ps, mysqlce, mysql, pxc, mysqlcerepl only; not with
  `enableVault`); `vaultIssues`/`vaultFrameIssues` (needs a linked OpenBao node; standalone `ps`,
  frames `pxc` and `mysql` only, `mysqlFamilyVaultFrame`); `mysqlEncryptionIssues` (needs a keyring;
  per-option release check from the feature table, temp encryption Percona-only; binlog encryption
  with `useXtraBackup && xbPitr` is an error).
- Designer: "Encrypt with a keyring file" (`KeyringFileOption`) clears `enableVault`/`openbaoNodeId`
  when ticked, and ticking OpenBao clears `keyringFile`; `EncryptionExtras` shows the three
  checkboxes under a keyring, greyed with the reason from `/api/catalog/mysql-features`, and the
  PITR clash; all disabled once deployed.
- Encryption tab (MySQLManager for ps, mysqlce, mysql, mysqlcerepl members; PXCManager, not
  arbitrators; only when `config.vault.enabled`): `MySQLKeyringPanel` (live, when running) above
  `VaultGuide` / `KeyringFileGuide`.
  - Status (`mysqlKeyringStatusScript`): keyring file size, mtime, mode and owner (file only),
    `performance_schema.keyring_keys` count and `INNODBKey%` count, encrypted tablespaces
    (`information_schema.innodb_tablespaces` FLAG & 8192 or `ENCRYPTION='Y'`), and the five
    encryption variables; each query may fail silently.
  - Rotate: `ALTER INSTANCE ROTATE INNODB MASTER KEY`, plus `ROTATE BINLOG MASTER KEY` when
    `binlog_encryption=1`; records `vault.rotatedAt`; stack notice `keyring.rotated`. Per server.
  - Download (file keyring only): base64 over exec, `application/octet-stream`,
    `Content-Disposition: attachment; filename="<host>-<file basename>"`, `Cache-Control: no-store`.

**Contracts**
- Fields `keyringFile`, `enableVault`, `openbaoNodeId`, `encryptBinlog`, `encryptRedoUndo`,
  `encryptTemp`.
- `GET /api/stacks/{id}/nodes/{nid}/mysql/keyring` → `{provider, method, keyringFile, rotatedAt,
  encrypts, fileBytes, fileModified, fileMode, keys, masterKeys, tablespaces, variables{}}`;
  `POST …/mysql/keyring/rotate`; `GET …/mysql/keyring/file` (400 for OpenBao). Errors: 404 not a
  MySQL-family node, 409 not running, 400 no keyring.

**Decisions**
- Stage before the first start, not install-start-add-restart — because a PXC restart means IST/SST
  mid-deploy, tablespaces created before the keyring cannot be encrypted in place, and Debian
  splits configuration into drop-ins.
- One keyring per member — because one secret mount per server is required (sharing corrupts or
  discloses keys) and PXC SST re-encrypts tablespace keys under the joiner's own master key.
- `default_table_encryption=ON` automatically — so tables created without `ENCRYPTION='Y'` are
  encrypted too.
- 8.0 uses the plugin, not the 8.0 component — because every offered 8.0 minor and PXC 8.0 SST
  handle the plugin, and it matches the vault keyring's 8.0 shape.
- Keyring file guards a copied datadir or stolen backup, not the host — so it is offered for
  download.
- Token inside the keyring conf, which is 0600 mysql — because the plugin refuses a config others
  can read.
- 5.7 gets KV v1 — because its `keyring_vault` predates KV v2.
- Binlog encryption excludes XtraBackup PITR — because restore replays binlogs with `mysqlbinlog`,
  which cannot read an encrypted binlog.
- Rotation per member — because each member's `ALTER INSTANCE` re-wraps only its own keys.
- Not on MariaDB or InnoDB/GR — because MariaDB file key management is a different plugin and key
  format.

**Pitfalls**
- A keyed PXC cluster with unencrypted cluster traffic bootstraps one member and can never add a
  second ("keyring component is enabled but transit channel is unencrypted").
- The probe table needs a primary key: `pxc_strict_mode=ENFORCING` refuses tables without one.
- A status check alone proves nothing: a wrong mount or expired token loads fine and fails at the
  first key; the probe table proves it.
- `default_table_encryption` on 5.7 / 8.0.15 is an unknown option and stops the server.
- The component keyring file must be pre-created mysql-owned, or `mysqld --initialize` (root)
  creates it root-owned and the server fails with "Failed to read keyring file".
- The component `.cnf` belongs in `plugin_dir`, not beside mysqld: there the component is
  loaded-but-Disabled and the first encrypted table kills the server.
- PXC ships three copies of each component `.so` (plugin, plugin/debug, xtrabackup/plugin): `find
  -print -quit` must exclude debug and xtrabackup.
- A missing early-load plugin `.so` stops the server from starting: check it first.
- Percona Server 8.0 reports `innodb_redo_log_encrypt` as `MASTER_KEY`, not `ON`.

**Check** — `keyringfile_test.go` (`TestMySQLKeyringKind`, `TestKeyringFileIssues`,
`TestMySQLKeyringFileOptions`, `TestMySQLKeyringFileComponentConf`, `TestMySQLKeyringFileStageScripts`,
`TestMySQLKeyringFileVerifyScript`, `TestDefaultTableEncryptionOnlyWhereItExists`); `dbvault_test.go`
(`TestKeyringOptionsLandInTheNodeConfig`, `TestMySQLKeyringStageScriptsRunBeforeTheServerDoes`,
`TestVaultFrameIssues`, `TestVaultMountFor`, `TestMySQLVaultMountIsPerServer`,
`TestMySQLKeyringPluginConf`, `TestMySQLKeyringComponentConf`, `TestMySQLVaultOptions`,
`TestMySQLKeyringVerifyScriptProvesTheKeyRoundTrips`, `TestVaultIssues`); `mysqlencryption_test.go`
(`TestMySQLEncryptionOptions`, `TestMySQLEncryptionIssues`, `TestMySQLEncryptionJSON`,
`TestMySQLEncryptionVerifyScript`); `keyring_container_test.go` `TestKeyringFileInContainer` (build
tag `containertest`, `make test-container`).

### XtraBackup to SeaweedFS

Full and incremental backups, binlog shipping for point-in-time restore, and restore, into a
SeaweedFS bucket; keyed servers use transition keys.

**Build**
- Targets (`xbTargetOf`): standalone `ps` or `mysqlce` with `useXtraBackup`; frames `mysql`, `pxc`,
  `mysqlcerepl` with `useXtraBackup`. Members exclude role `arbitrator`. Community targets run the
  Percona Server paths (`mysqlcerepl` as kind `mysql`) with `Community=true`; XtraBackup
  (`percona-xtrabackup-80|-84|-97` by server major) is installed at deploy or before the first
  backup/restore if `xtrabackup`/`xbcloud` are missing (`xbEnsureInstalled`).
- Bucket layout under `xtrabackup/<sanitized label>/`: `backups/<name>/` (xbcloud stream),
  `catalog.json`, `binlog/<host>/<epoch>/<binlog file>/`. The catalogue is read and written through
  the SeaweedFS filer from inside the SeaweedFS container (`curl
  http://localhost:<filerPort>/buckets/<bucket>/<obj>`).
- Catalogue entry `xbBackup{name, type full|incremental, base, start, end, host, nodeId, epoch,
  fromLsn, toLsn, binlogFile, binlogPos, gtid, size, server, keyring}`, sorted by `end`; name
  `<UTC 20060102T150405Z>-full|-incr`.
- Each member has `/etc/dbcanvas-xb/` (0700): `xbcloud.cnf` (`[xbcloud] storage=s3, s3-endpoint`,
  keys, bucket, `s3-bucket-lookup=path`, `s3-api-version=4`, `s3-region`), `env` (PREFIX, HOST,
  XBFLAGS), `epoch`; `--insecure` when SeaweedFS uses TLS. Rewritten before every backup and after a
  restore (`xbSetup`).
- Backup member: replication = current primary (running member with `read_only=0`, else first
  running); PXC = bootstrap member, else any running; standalone = the node. An incremental runs on
  the member that took the newest backup with `--incremental-lsn=<base toLsn>`, refused if that
  member is down or its epoch changed.
- Stream: `xtrabackup --backup --stream=xbstream --extra-lsndir --parallel=4 [--galera-info]
  [--transition-key]` piped to `xbcloud put --parallel=4`; the partial object is deleted on failure.
  LSNs, binlog position and GTID parsed from `xtrabackup_checkpoints`/`xtrabackup_info`; the
  catalogue is re-read before appending.
- PITR shipping (with `xbPitr`): `dbcanvas-binlog-ship.timer` (every 60 s) runs
  `/usr/local/sbin/dbcanvas-binlog-ship`, which uploads each closed binlog not yet in
  `shipped.<epoch>` as an xbstream of the file plus an empty `xtrabackup_tablespaces`, and runs
  `FLUSH BINARY LOGS` when 300 s have passed and the current log grew (or on `--flush`); flock.
- PITR window: oldest backup end → later of newest backup end and newest shipped binlog mtime for
  the newest backup's host/epoch.
- Delete removes the named backup and every incremental built on it, rewrites the catalogue and
  forgets their transition keys.
- Restore modes: `backup` (named, no replay), `latest` (newest backup; replay every shipped binlog
  with PITR), `time` (RFC 3339, PITR only, at most 1 min in the future; newest backup ending at or
  before it, replay with `--stop-datetime`). The chain is followed back to its full; every member
  must run.
- Restore sequence: flush and ship the current binlog on the source host; download and prepare the
  chain (`--apply-log-only` except the last step) and binlogs on each restoring member in parallel
  while servers still run; swap datadir (stop shipper and units, keep `auto.cnf`,
  `mysqld-auto.cnf`, `*.pem`, `xtrabackup --move-back`, drop `grastate.dat`/`galera.cache`, write a
  new epoch); start and wait (`mysqladmin ping`, 180 s × emulation scale); detach (`STOP REPLICA;
  RESET REPLICA ALL`, 5.7 SLAVE syntax); replay with `mysqlbinlog --start-position` piped to mysql.
  - Standalone: swap, start, detach, replay.
  - Replication: primary first, then every replica swapped, started, detached and re-attached with
    `mysqlAttachReplica`; replay last on the primary so replicas receive it.
  - PXC: the other members leave (stop units, drop Galera state, new epoch); the bootstrap member is
    restored and started as `mysql@bootstrap`, replay, the others rejoin by SST (`pxcJoinScript`).
- After restore: new epoch on all members, then a full backup as the new base; notices `backup.done`,
  `restore.done`.
- One backup/restore/delete at a time per target (in-process map keyed `<stackID>/<target id>`);
  409 otherwise.
- Transition keys (keyed targets): a full backup gets `randHex(24)` as `--transition-key`; an
  incremental reuses its base's key (refused when not on record). Recorded on every member's
  deployment secrets as `xbTransitionKeys{<backup name>: key}`; the catalogue entry gets `keyring:
  file|vault`. Restore prepares with `--transition-key`; move-back adds `--transition-key
  --generate-new-master-key` and the keyring location by `xbKeyringMode(kind, major)`:
  `file-plugin` → `--keyring-file-data=/var/lib/mysql-keyring/keyring`;
  `file-component`/`vault-component` → `--component-keyring-config=<plugin_dir>/component_keyring_<file|vault>.cnf`;
  `vault-plugin` → nothing (read from my.cnf); then `chown -R mysql:mysql /var/lib/mysql-keyring`.
  A chain whose full has a keyring but no key on record is refused.
- The cluster header backup chip for XtraBackup frames shows count, last name/type/size/time and
  whether one is running (`xbFrameStatus`).
- Compose: linking SeaweedFS to a `pxc`/`mysql`/`mysqlcerepl` frame or a standalone `ps`/`mysqlce`
  sets `useXtraBackup` and `xbPitr`; a designer drop sets `seaweedfsNodeId` and `useXtraBackup`.
- UI: designer `XtraBackupOptions` (checkbox, SeaweedFS node, bucket, "Ship binary logs for
  point-in-time restore", ticked with backups; editable after deploy); Backup tab
  `XtraBackupPanel` (Full, Incremental, catalogue with Restore/Delete, Restore latest, a
  point-in-time picker in local time sent as RFC 3339); client `xbApi` in `lib/stackApi.js`.

**Contracts**
- `POST /api/stacks/{id}/nodes/{nid}/xb/backup` `{type: full|incremental}` (default full);
  `GET …/xb/backups` → `{backups, pitr, running, repo, window{from,to}}`; `POST …/xb/restore`
  `{mode: backup|latest|time, name, time}` → `{status, restoredTo, log, backup | backupError}`;
  `POST …/xb/delete` `{name}` → `{deleted[]}`. Same four under `/api/stacks/{id}/frames/{fid}/xb/…`.
- Fields `useXtraBackup`, `xbPitr`, `seaweedfsNodeId`, `seaweedfsBucket`; validation `xbIssues`
  (SeaweedFS node and valid bucket).
- Node files: `/etc/dbcanvas-xb/{xbcloud.cnf,env,epoch,flushed,shipped.<epoch>,ship.lock}`,
  `/var/lib/dbcanvas-xb/{backup,restore,ship}`, `/usr/local/sbin/dbcanvas-binlog-ship`,
  `/etc/systemd/system/dbcanvas-binlog-ship.{service,timer}`.
- Secrets field `xbTransitionKeys` (sealed with `deployments.secrets_json`).

**Decisions**
- Own JSON catalogue — because xbcloud cannot list and incrementals need the base's LSN.
- Incrementals chain only on the member that took the base — because LSNs belong to one InnoDB
  instance.
- New binlog epoch on every restore — because the restored server renumbers binlogs from its
  backup's point and must not collide with the discarded history.
- Each shipped binlog carries an empty `xtrabackup_tablespaces` — because xbcloud accepts only a
  stream that ends in one.
- Download and prepare before stopping servers — because that is most of the restore time.
- Member identity (server_uuid, `SET PERSIST`, TLS) kept across restore — so a replica restored
  from the primary's backup is still a replica with its own UUID.
- Full backup after every restore — because the next incremental and PITR need a base on the new
  history.
- Transition key instead of copying keyrings — because each member has its own keyring, so a backup
  restores on another member only by re-wrapping under a new master key; the bucket holds nothing
  that opens the backup.
- Key kept on every member — so it survives a rebuild of the member that took the backup.

**Pitfalls**
- A replica's backup restored on the primary replicates from itself unless replication is reset.
- PXC: the restored member starts a new cluster; the others' `grastate.dat`/`galera.cache` are
  removed so they rejoin by SST.
- Replay fails clearly when the backup's binlog was never shipped.
- The start wait must scale for emulated servers.
- The primary moves after failover: find the backup member by `read_only=0` at run time.
- Losing the stack loses the transition keys and with them the backups.

**Check** — `mysqlbackup_test.go` (`TestXBChain`, `TestXBDependents`, `TestXBPlanRestore`,
`TestXBReplayLogs`, `TestXBParseInfo`, `TestXBIssues`, `TestComposeXtraBackup`,
`TestXBTargetMySQLCommunity`, `TestComposeXtraBackupMySQLCommunity`, `TestXBStartWaitScales`);
`keyringfile_test.go` `TestXBKeyringScripts`; `compose_test.go` `TestComposeVaultKerberosAndBackups`.

### MySQL cluster operations

What each MySQL topology does when asked to switch its primary, rebuild a member, restart rolling,
run a failure drill, change database users or compare configuration. Topology kinds:
`mysql`/`mysqlcerepl` → `mysql`; `mariadbrepl` → `mariadb`; `innodb`/`mysqlceinnodb` → `gr`;
`pxc`/`mariadbgalera` → `galera`.

**Build**
- Switchover: Galera kinds refuse ("every member of a Galera cluster takes writes — there is no
  primary to move").
  - `gr` (`switchGR`): read the candidate's `@@server_uuid`; on the current primary `SELECT
    group_replication_set_as_primary('<uuid>')`. MySQL Router follows by itself.
  - `mysql`/`mariadb` (`switchAsync`), in order:
    1. Dialect from the primary's `@@version` (`dialectFor`); GTID = primary `gtid_mode=ON`
       (MySQL) or candidate `Using_Gtid != No` (MariaDB). Preflight: every replica's default
       channel points at the primary and both threads run, else refuse. Semi-sync frame: install
       the replica plugin on the old primary while it is writable.
    2. Freeze the primary: MySQL `read_only=ON; super_read_only=ON`; MariaDB ≥ 11
       `read_only=NO_LOCK_NO_ADMIN`; MariaDB < 11 `read_only=ON` plus a background `FLUSH TABLES
       WITH READ LOCK; SELECT SLEEP(240) AS dbcanvas_switchover_lock` session (`mariadbLockTake`,
       confirmed within 30 s in PROCESSLIST).
    3. Final position: MySQL + GTID `gtid_executed` → `WAIT_FOR_EXECUTED_GTID_SET(set, 60)` = 0;
       otherwise binlog status → `SOURCE_POS_WAIT`/`MASTER_POS_WAIT(file, pos, 60[, ''])` ≥ 0. The
       candidate and every other replica catch up; any failure unfreezes and reports "nothing was
       changed".
    4. Stop replication on every replica; without GTID read the candidate's binlog coordinates.
    5. Candidate: `RESET REPLICA ALL`, writable (MariaDB drop-in removed), semi-sync source side
       on. From here the switch only goes forward.
    6. MariaDB < 11: kill client sessions on the old primary (`mariadbKillClients`, sparing
       system, replication and root), release the lock. The old primary follows the candidate
       read-only (MariaDB GTID: `MASTER_USE_GTID=current_pos` for the old primary, `slave_pos`
       for the others); other replicas re-pointed (`changeSource`).
    7. Each follower polled 15 × 2 s for both threads; failures make a `partialSwitch` ("X is the
       new primary, but: …").
  - `readOnly(on)`: MySQL `SET PERSIST` (5.7 `GLOBAL`) `read_only` + `super_read_only`; MariaDB
    `SET GLOBAL read_only=<ON|NO_LOCK_NO_ADMIN>` plus `zz-dbcanvas-readonly.cnf`.
  - Semi-sync moves with the primary (`swapSemisync`): MariaDB toggles
    `rpl_semi_sync_master_enabled`/`slave_enabled` and rewrites the drop-in; MySQL installs a
    missing plugin (checked in `information_schema.PLUGINS`), enables one side, disables the other
    if its variable exists; series above 8.0 use the 8.4 names.
  - Afterwards `recordNewPrimary` sets design `role` (candidate `primary`; old primary takes the
    candidate's old role or `secondary`; only when the old primary was marked `primary`) and each
    deployment's `role`, `sourceHost` (candidate `""`, others the candidate FQDN) and `readOnly`.
- Rebuild:
  - `mysql`/`mariadb` copy plan (`planSQLCopy`): dialect from the primary; GTID as above
    (`mariadbUsesGTID` for MariaDB). MySQL uses CLONE when `cloneCapable` (8.0.17+) and the
    target, if it answers, has the primary's exact `x.y.z`; otherwise a logical dump, with a
    warning.
  - CLONE (`rebuildClone`): donor installs the clone plugin and temp user `dbcanvas_clone` (random
    32-hex password, `BACKUP_ADMIN`, dropped in a defer); recipient stops replication, sets
    `super_read_only=OFF`, installs the plugin, `clone_valid_donor_list=<primary fqdn>:3306`,
    `CLONE INSTANCE FROM …`. The outcome is read from `performance_schema.clone_status` (5 s poll,
    15 min), trying the donor's then the target's root password; `In Progress` + error 3707 means
    copied but not restarted → error asking for a restart. Then semi-sync replica side, `RESET
    REPLICA ALL`, `changeSource` (GTID or the clone's binlog file/pos), start, read-only, wait both
    threads (2 min).
  - Logical copy (`rebuildDump`): temp account `dbcanvas_rebuild` on the primary with
    `sql_log_bin=0` (SELECT, SHOW VIEW, TRIGGER, EVENT, LOCK TABLES, RELOAD, PROCESS, REPLICATION
    CLIENT; + BACKUP_ADMIN on MySQL ≥ 8.0). The dump runs on the replica (`rebuildDumpScript`,
    `--no-defaults --single-transaction --add-drop-database --routines --events --triggers`, every
    database except mysql, sys, information_schema, performance_schema) into
    `/var/tmp/dbcanvas-rebuild.sql`. Position flags: MariaDB `--master-data=2 --gtid`; MySQL modern
    `--source-data=2`, else `--master-data=2`; MySQL `--set-gtid-purged=ON|OFF` by GTID (not on
    5.7). No databases → position-only dump. The position is parsed from the dump (`dumpPosRe`,
    MariaDB `dumpGTIDRe`); none → abort, nothing changed. Replica: stop and reset replication,
    writable, with GTID on MySQL `RESET BINARY LOGS AND GTIDS` (or `RESET MASTER`), drop databases
    the primary lacks, load with `sql_log_bin=0` (`rebuildLoadScript`), MariaDB GTID sets
    `gtid_slave_pos`, change source, start, read-only. Accounts are not copied.
  - `gr` (`rebuildGR`): install clone on every member (lifting `super_read_only` around it); on the
    target `STOP GROUP_REPLICATION; SET GLOBAL group_replication_clone_threshold=1; START
    GROUP_REPLICATION` (lost connection 2013 tolerated); wait secondary without problems (20 min);
    reset the threshold to max int64.
  - `galera` (`rebuildGalera`): donor = any other `Synced` member; stop `<unit>@bootstrap` and
    `<unit>`, remove `grastate.dat`, `gvwstate.dat`, `/var/lib/mysql/.cache`; PXC runs
    `pxcJoinScript`; MariaDB Galera starts `mariadb` up to 3 times clearing `.cache`; wait `Synced`
    (30 min).
- Rolling restart health per kind (`memberHealthy`): answering, no problems, lag ≤ 10 s; galera
  `Synced`; gr primary/secondary; async primary/replica. Galera restarts each member in turn and
  offers no switchover; the others restart replicas first, optionally switch to the first
  (already restarted) replica, then the old primary.
- Drills: `kill-primary` for `gr` ("Kill the primary") and `galera` ("Kill a member", any member;
  done when the others are Synced); `stop-replication` for `mysql`/`mariadb` replicas, running the
  dialect's STOP on the chosen non-primary.
- Database users (`accountsOn`, MySQL branch): `mysql.user` with `authentication_string` and a
  privilege summary (SUPER, read all, write all, per-database r/rw from `mysql.db`), keyed
  `user@host`. Galera compares presence only and changes on the first `Synced` member. Change on the
  primary: create = `CREATE USER 'n'@'h' IDENTIFIED BY …; GRANT <priv> ON <db|*>.* …` with
  `readonly` = `SELECT, SHOW VIEW`, `readwrite` = the SELECT…SHOW VIEW write list, `admin` = `ALL
  PRIVILEGES … WITH GRANT OPTION`; password = `ALTER USER`; drop = `DROP USER`. Hidden system
  accounts: `mysql.sys`, `mysql.session`, `mysql.infoschema`, `mariadb.sys`,
  `mysql_innodb_cluster_metadata`; internal: `mysql_innodb_*`, `repl`, `pmm`, `monitor`, `root`.
- Configuration compare (`memberSettings`): `JSON_OBJECTAGG(VARIABLE_NAME, VARIABLE_VALUE)` from
  `performance_schema.global_variables`, falling back to `information_schema.GLOBAL_VARIABLES`
  (lower-cased) when empty. `driftIgnore` skips identity settings (`server_id`, `server_uuid`,
  `gtid_*`, `hostname`, `report_host/port`, wsrep node/cluster addresses,
  `group_replication_group_seeds`, `group_replication_local_address`,
  `group_replication_member_weight`, `auto_increment_offset`, session counters); `driftByRole`
  marks role settings `expected` (`read_only`, `super_read_only`, `rpl_semi_sync_*_enabled`,
  `offline_mode`, `event_scheduler`, `group_replication_single_primary_mode`).
  `collapsePlugins` folds ≥ 3 rows sharing a `prefix_` and the same `(not set)` members into
  `prefix_* (N settings — a plugin or component loaded on some members only)`.
- The browser library `web/src/lib/scratch/cnfdiff.js` compares two configurations in the
  `mycnf`, `mysqlvars`, `pgconf`, `pgsettings` and `mongod` formats (`detectFormat`). my.cnf
  normalisation (`normMy`): `-` = `_`, `loose-` dropped (noted), `skip-x`/`disable-x` = `x=OFF`,
  `enable-x` = `x=ON` except real `skip_*` variables (`SKIP_VARS`), master/slave = source/replica;
  groups `mysqld|server|mariadb|mariadbd|galera[-ver]` form one scope, last line wins; repeatable
  options (`MY_MULTI`) accumulate. Values compare by meaning (`sameMeaning`: booleans, K/M/G sizes,
  units, list order). Row kinds `diff|onlyA|onlyB|written|same`; filters `diff|written|all`.
  Exports `CNF_FORMATS`, `detectFormat`, `normMy`, `readConfig`, `sameMeaning`,
  `compareConfigs(a, b, {fmtA, fmtB})`, `visibleRows(res, show)`.

**Contracts**
- Temp accounts `dbcanvas_clone`, `dbcanvas_rebuild`; file `/var/tmp/dbcanvas-rebuild.sql`; lock
  session alias `dbcanvas_switchover_lock`.

**Decisions**
- Freeze, wait every replica to the exact point, then stop all — because without GTID the
  candidate's coordinates are valid only if every member stopped at the same point, and a replica
  still attached to the demoted primary would apply new transactions twice.
- MariaDB waits on binlog coordinates even with GTID — because `MASTER_GTID_WAIT` compares
  `gtid_slave_pos`, which excludes a server's own writes.
- MariaDB < 11 takes a global read lock — because `read_only` does not stop SUPER accounts (every
  account here has ALL PRIVILEGES); 11+ uses `NO_LOCK_NO_ADMIN`.
- The old MariaDB primary follows with `current_pos` — because setting `gtid_slave_pos` writes a
  system table, refused under `NO_LOCK_NO_ADMIN`.
- Install the semi-sync plugin before the freeze — because `INSTALL PLUGIN` writes a system table
  that `super_read_only` refuses.
- No kill-primary drill on async MySQL/MariaDB — because they do not fail over and rejoin by
  themselves.
- Copy tools run on the replica — so data never passes through DBCanvas.
- CLONE only with identical releases — because CLONE requires it.
- Dump account and load kept out of the binlog — so the replica and other members never see them.
- Clear the replica's GTID history before loading — because the dump sets `gtid_purged` to the
  primary's.
- `--no-defaults` on the dump — because root's `~/.my.cnf` would sign it in as root over
  `MYSQL_PWD`.
- Galera compares account presence only — because each member hashes the replicated password with
  its own salt.
- Identity settings ignored and role settings marked expected — because members differ there by
  design; anything else is drift that changes behaviour after a failover.
- Plugin variables collapsed — because a plugin loaded on some members is one difference.

**Pitfalls**
- Find the MariaDB lock session by its column alias: the mariadb client strips comments.
- `SHOW BINARY LOG STATUS` from 8.2 (`sqlDialect.binlogStatus`); MariaDB always `SHOW MASTER
  STATUS`. Modern vocabulary only on MySQL ≥ 8.0.23; pre-.23 needs `GET_MASTER_PUBLIC_KEY=1`;
  MariaDB has no `FOR CHANNEL ''`.
- Release the MariaDB lock on every exit path, including a lock requested but not yet granted.
- After CLONE the recipient's accounts are the donor's: sign in with the donor's root password
  first. The CLONE statement returns a lost connection or 3707 by design; read `clone_status`.
- `super_read_only` refuses `INSTALL PLUGIN`: lift it first (clone, GR, semi-sync).
- Reset `group_replication_clone_threshold` afterwards or every later recovery clones.
- Remove Galera `.cache` before a rebuild: on emulated hosts SST cleanup cannot remove it.
- MariaDB may run without performance_schema: fall back to information_schema.

**Check** — `switchover_test.go` (`TestDialectFor`, `TestChangeSource`, `TestPosWaitAndReadOnly`,
`TestRecordNewPrimary`, `TestMariaDBStrictReadOnly`); `dbusers_test.go` (`TestDBUsersValidate`,
`TestMergeAccounts`); `drift_test.go` (`TestCompareSettings`, `TestCollapsePlugins`,
`TestMemberHealthy`); `smoke/render.jsx` "scratchboard: config compare" (`make smoke`).

### Joining members to a running MySQL-family cluster

New member nodes added to a deployed frame are built and copied in while the running members keep
serving.

**Build**
- `frameSplit` per member: built = deployment exists and `deployBuilt` (running, or stopped on
  purpose); fresh = never deployed or failed, sorted by label. No built members → full provision;
  no fresh → untouched; both → `joinFrame` builds only the fresh ones and never recreates or
  restarts built members.
- `joinKinds` here: `mysql`, `pxc`, `innodb`, `mysqlcerepl`, `mysqlceinnodb`, `mariadbrepl`,
  `mariadbgalera`. `rebuildOnJoin = {proxysql}` re-provisions the whole ProxySQL frame. Other kinds
  with built and fresh members: validation error and deploy-preview refusal (`joinRefused`).
- Fresh members are copied one at a time so the primary carries one copy at a time.
- Percona Server / MySQL Community replication (`joinMySQLFrame`; `mysqlcerepl` via
  `mysqlceSyntheticFrame` + `mysqlcePrepareNode`): deployments written pending with role
  `secondary`, `readOnly: true`, the family secrets; per member: prepare, `mysqlSetupBaseline`,
  find the primary by live probe (`joinPrimary`), copy with the rebuild code (`joinCopy` →
  `planSQLCopy` + `runRebuild`, CLONE or dump, steps in the deploy log via `rebuildJob.logf`),
  persist `sourceHost`, `mysqlJoinAuth`, `mysqlFinishMember`; re-register Orchestrator with every
  member.
- PXC (`joinPXCFrame`): `wsrep_cluster_address` = every non-arbitrator member; a keyed frame's
  joiner gets `ca.pem`, `server-cert.pem`, `server-key.pem`, `client-cert.pem`, `client-key.pem`
  from a running member; data members `pxcStageAuth` then `pxcJoin` (SST), an arbitrator starts
  `garbd`; keyring verified; PMM; finally `galeraAddressOnDisk` rewrites `wsrep_cluster_address` in
  the running members' config files without a restart.
- InnoDB Cluster (`joinInnoDBFrame`): `innodbAddInstanceScript` on the primary (MySQL Shell: remove
  a stale non-ONLINE metadata entry for the joiner by FQDN or short name, `configureInstance`,
  `addInstance` with `recoveryMethod:'clone'`, "already" tolerated). Raw GR installs clone on donors
  and runs `innodbCloneJoinScript` on the joiner (`clone_threshold=1`, `START GROUP_REPLICATION`),
  then `SET PERSIST group_replication_group_seeds` on running members and refreshes their static
  Router config. Router bootstrap, cert, PMM.
- MariaDB replication (`joinMariaDBFrame`): baseline as a first-deploy replica, consistent
  `mariadb-dump` of the primary, replication from the dump's position (GTID where replicas use it).
  MariaDB Galera (`joinMariaDBGaleraFrame`): start with the full cluster address → SST, then
  `galeraAddressOnDisk` on running members.

**Decisions**
- Join instead of re-provision — because re-provisioning a running cluster recreates members with
  their data.
- Reuse the rebuild copy — because joining a replica is rebuilding an empty member.
- Remove a stale InnoDB Cluster metadata entry first — because a failed attempt leaves an entry for
  data that is gone; the metadata names instances by `report_host`.
- Joiners stay out of the deploy barrier — because built members never arrive.

**Pitfalls**
- An encrypted PXC joiner must use the cluster's existing certificate, not a new one.
- Running Galera members need the new address on disk for their next restart; do not restart them.
- Unsupported kinds must be refused at validation, not rebuilt.

**Check** — `join_test.go` `TestFrameSplitAndRefusal`.

## The PostgreSQL family

Standalone PostgreSQL, Patroni (with standby clusters), streaming replication, repmgr and Spock,
from Percona's or PGDG's packages; PgBouncer, HAProxy and ProxySQL in front; pgBackRest and Barman
backups to SeaweedFS; pg_tde with OpenBao keys; extensions; directory and OIDC sign-in; and what
each PostgreSQL topology does for cluster operations and joins.

### Common foundation

**Build**
- Every member runs on the systemd OS image `pxcImage(os, osVersion, arch)`; packages are installed
  at deploy time.
- Credentials are not node properties: `pgFamilySecrets()` returns superuser `postgres` /
  `POSTGRES_PASSWORD` and replication user `replicator` / `REPL_PASSWORD`, re-read from the node
  passwords on every deploy. PMM
  connects as `pmm` with `PMM_PASSWORD`.
- Major default "16" (`ppgMajorOf`); minors may carry a package release ("17.5-3"), stripped by
  `ppgMinorOf`.
- Percona build: repository `ppg-<major>` via percona-release (`ppgProduct`); server
  `percona-postgresql<NN>-server` + `-contrib` on EL, `percona-postgresql-<NN>` on Debian
  (`pgServerPackages`).
- PGDG build (`distribution: "pgdg"`, valid for pg, patroni and pgstream only): server
  `postgresql<NN>-server` + `-contrib` on EL, `postgresql-<NN>` on Debian (`pgdgServerPackages`),
  installed through the PGDG repository scripts, EPEL on Oracle Linux (`pgInstallStep`).
- One on-disk layout for both builds (`pgBinDir`, `pgDataDir`, `pgConfDir`, `pgServiceName`):

  | | Binaries | Data | Config | Unit |
  |---|---|---|---|---|
  | EL | `/usr/pgsql-NN/bin` | `/var/lib/pgsql/NN/data` | data dir | `postgresql-NN` |
  | Debian/Ubuntu | `/usr/lib/postgresql/NN/bin` | `/var/lib/postgresql/NN/main` | `/etc/postgresql/NN/main` | `postgresql@NN-main` |

- Optional Percona components (`ppgComponents`), served with the catalogue so the designer greys out
  what validation refuses; `Available(os, major, minor)` returns a reason naming what to change:

  | id | Majors | Min minor | EL package | Debian package |
  |---|---|---|---|---|
  | pg_tde | 17, 18, 19 | 17.2 | `percona-pg_tde%s` | `percona-pg-tde%s` |
  | pg_oidc_validator | 18, 19 | – | `percona-pg_oidc_validator%s` | `percona-pg-oidc-validator%s` |
  | pgaudit | 13–19 | – | `percona-pgaudit%s` | `percona-postgresql-%s-pgaudit` |
  | set_user | 13–19 | – | `percona-pgaudit%s_set_user` | `percona-pgaudit%s-set-user` |
  | pg_repack | 13–19 | – | `percona-pg_repack%s` | `percona-postgresql-%s-repack` |
  | wal2json | 13–19 | – | `percona-wal2json%s` | `percona-postgresql-%s-wal2json` |
  | pg_cron | 14–19 | – | `percona-pg_cron_%s` | `percona-postgresql-%s-cron` |

- `distributionIssues` refuses pg_tde, pg_stat_monitor, pgAudit, set_user and OIDC on PGDG.
- Server certificates: `pgApplyCert` (data dir, postgres-owned) / `patroniApplyCert`
  (`/etc/patroni`) stage the Intranet CA in `/tmp` and sign `server.crt`, `server.key`, `ca.crt`
  with the TTL value and unit (default 365 days). Re-issue over the API never restarts PostgreSQL.
- Port 5432 (`patroniPGPort`).

**Contracts**
- `GET /api/catalog/ppg?distribution=&arch=` → `{images, arch, components}`; with
  `distribution=pgdg` the PGDG catalogue and `components: []`. `GET /api/catalog/spock`.
- `GET|POST /api/stacks/{id}/nodes/{nid}/pg/cert` (pg, patroni, repmgr, spock members;
  `pgCertDir`: `/etc/patroni` for Patroni, the data dir otherwise).
- Compose kinds `pg`, `pg-pgdg`, `patroni`, `patroni-pgdg`, `repmgr`, `pg-stream`,
  `pg-stream-pgdg`, `spock`, `pgbouncer`, `haproxy` and `proxysql` (PostgreSQL targets),
  `perfsim`. Node/frame types `pg`, `patroni`, `repmgr`, `pgstream`, `spock`, `pgbouncer`.
- Design fields: `pgMajor`, `pgVersion`, `distribution`, `pgHostAuth`, `pgQuerySource`,
  `pgVector`, `pgAudit`, `pgAuditLog`, `pgSetUser`, `pgbenchScale`, `pgTdeWal`, `enableVault`,
  `openbaoNodeId`, `usePgBackRest`, `useBarman`, `seaweedfsNodeId`, `seaweedfsBucket`,
  `generateCert`, `certTtlValue/Unit`, `pmmNodeId`, `useProxy`, `exportEnabled`/`exportHostPort`,
  `ldapAuth`, `kerberosAuth`, `enableOIDC`; frame only `pgSyncStandbys`, `pgSyncCommit`,
  `pgNoSlots`, `disablePgRewind`, `enableRoleChangeCallback`.
- Env `POSTGRES_PASSWORD`, `REPL_PASSWORD`, `PMM_PASSWORD`, `DOMAIN`, `SPOCK_REF`.

**Decisions**
- One component table drives validation and the designer — because hand-spelled package names
  drift (a wrong Debian pg_tde name breaks every Ubuntu pg_tde deploy).
- PGDG shares the Percona path helpers — because PGDG's layout is identical.

**Pitfalls**
- The Debian pg_tde package is `percona-pg-tde18` (no hyphen before the major).
- psql `:'var'` expands only on stdin or files, never with `-c`: feed every password and URL SQL on
  stdin (`pgSetPasswordScript`, `pgTDEConfigureScript`).

**Check** — `pg19_test.go` `TestPPGComponentsCover19`; `distribution_test.go` (`TestPGInstallStep`,
`TestDistributionIssues`); `pgsecurity_test.go` `TestPGExtensionIssuesUsesComponentTable`.

### Client authentication

**Build**
- `pgHostAuth` is an ordered comma list; "" → `scram-sha-256`. Duplicates collapse; unknown
  methods are kept so validation can name them. Known: `scram-sha-256, md5, cert, trust, reject`.
- `pgHostAuthLines`: `cert` → `hostssl all all 0.0.0.0/0 cert`; any other →
  `host all all 0.0.0.0/0 <m>`. Written under `# dbcanvas-remote` (standalone), `# dbcanvas-pgstream`
  (pgstream), or into Patroni's `bootstrap.pg_hba` after `local all all trust` and `host all all
  127.0.0.1/32 trust` and before the frame-owned `host replication replicator 0.0.0.0/0
  scram-sha-256`.
- `pgHostAuthIssues`: unknown method → error; `cert` without a certificate → error; `trust` → warn;
  `cert` first → warn (every TLS client must present a certificate whose CN is its role); a `host`
  method followed by more → warn naming the unreachable rules.
- `pgHostAuthRequiresClientCert`: true when `cert` is the first known method.

**Decisions**
- `cert` is `hostssl` — because a cert rule that also matched plaintext could only refuse.
- No ldap/pam/gss in the list — because directory sign-in writes its own lines.

**Pitfalls** — pg_hba is first-match and never falls through: `cert` must precede a password
method to be reachable.

**Check** — `pgbouncer_test.go` (`TestPGHostAuthLines`, `TestPGHostAuthRequiresClientCert`,
`TestPGHostAuthIssues`).

### Standalone PostgreSQL

Node `pg` (Percona) or `pg-pgdg`.

**Build** — `provisionPG`, in order:
1. Record the deployment (`pgConfig`, `pgSecrets`); wait for the Intranet; with pgBackRest wait for
   the SeaweedFS bucket (`waitSeaweedBucket`) and persist `backupBucket`/`backupRepo`.
2. Privileged container (DNS → Intranet, alias = hostname, `applyVMSize`), publish 5432 when
   exported, wait systemd, Intranet CA, DNF IPv4, Repository node, optional Squid proxy.
3. Server (+ `pgBackRestPackage(dist)`; EPEL on EL for Percona pgBackRest's libssh2); rsyslog;
   pmm-client only when monitored; pg_stat_monitor, pgvector, pgAudit/set_user (each fatal).
4. `pgInitScript`: EL `initdb -E UTF8 -k --auth-local=peer --auth-host=scram-sha-256` guarded on
   `PG_VERSION`; Debian `pg_createcluster NN main` if absent.
5. pgBackRest directories and `/etc/pgbackrest/pgbackrest.conf` before the start.
6. Optional TLS certificate into the data dir.
7. `pgConfigureScript` appends `listen_addresses='*'`, `port=5432`,
   `password_encryption=scram-sha-256`; with pgBackRest `wal_level=replica`, `archive_mode=on`,
   `archive_command='pgbackrest --stanza=<s> archive-push %p'`, `max_wal_senders=3`; with TLS
   `ssl=on` and file paths; one `shared_preload_libraries = '…' # dbcanvas-preload` line plus
   extension settings; the pg_hba lines.
8. Start the unit (enable, reset-failed, restart, is-active or journal tail). Reconcile DNS.
9. Superuser password over stdin psql; query-analytics extension, pgvector, pgAudit/set_user
   (`CREATE EXTENSION` in postgres and template1).
10. pg_tde (fatal), pgbench data (non-fatal), stanza and initial full backup (non-fatal except with
    WAL encryption), PMM (best effort), Running.
11. After Running: LDAP/Kerberos (`applyDirectoryAuth` engine `pg`) and OIDC (`applyPGOIDC`), each
    logged and skipped on failure.
- `pgConfig` records `service`, `dataDir`, `backupStanza`, `backupBucket`, `vault`, `querySource`,
  `pgVector`, `exportPort`, `distribution`.

**Contracts** — `POST /api/stacks/{id}/nodes/{nid}/pg/backup` (pgBackRest full; 400 if disabled,
409 if not running; `backup.done`); `GET …/pg/backups`; `POST …/pg/restore`; `POST …/pg/pgbench`;
`POST …/pg/tde/rotate`.

**Decisions**
- pg_tde after the server is up and before pgbench and the first backup — because the key provider
  is registered by SQL and the first backup and sample data must be encrypted.
- Extension failures are fatal on the standalone node — because a preloaded missing library stops
  the server, and a pgvector node that "deploys fine" fails every vector table later.

**Pitfalls** — only one `shared_preload_libraries` line may exist: mark it `# dbcanvas-preload` so
pg_tde replaces it with the union (`pgPreloadValue`).

**Check** — `pgquerysource_test.go` `TestPGPreloadValue`; `pgsecurity_test.go`
`TestPGSecurityPreloadJoinsQueryAnalytics`.

### Patroni

Frame `patroni` / `patroni-pgdg`: each member co-locates PostgreSQL, Patroni and an etcd member.

**Build**
- 3–7 members (error below 3 or above 7, warning on an even count, error on duplicate names).
  Ports 5432, 8008 (REST), 2379, 2380.
- Packages: Percona = server + `percona-patroni` + `etcd` (+ `percona-pgbackrest`), EPEL on EL.
  PGDG = server + `patroni patroni-etcd etcd` on EL (`pgdg-rhelN-extras` enabled), `patroni` on
  Debian plus the upstream etcd `3.5.35` tarball in `/usr/local/bin` with its own `etcd.service`
  (`pgdgEtcdUpstreamScript`, through the Intranet proxy when set).
- `provisionPatroniFrame`:
  - Phase 1, parallel `patroniPrepareNode`: container, packages, pmm-client, pg_stat_monitor,
    pgvector, pgAudit/set_user (on every member), cert into `/etc/patroni`, etcd YAML
    `/etc/etcd/etcd.conf.yaml` (v2 off), pgbackrest.conf, optional `on_role_change` callback
    `/etc/patroni/callbacks/on_role_change.sh`, Patroni config `/etc/patroni/postgresql.yml` with
    `/etc/patroni/patroni.yml` and `config.yml` as links on Debian. Debian:
    `patroniPrepDirsScript` drops the package's auto-created cluster.
  - pg_tde: cluster mount and token before members; pg_tde on every member.
  - Phase 2: `patroniEtcdStartScript` everywhere with `systemctl --no-block`, clearing stale
    `/var/lib/etcd/member`, `initial-cluster-state: new`; `patroniWaitEtcd` until every member is
    healthy and sees all members.
  - Phase 2b (standby cluster): the source must be serving.
  - Phase 3: start Patroni everywhere; `patroniWaitCluster` until a leader and all running.
  - Leader steps: pg_tde enable (fatal); stanza and initial full backup (non-fatal unless WAL
    encryption); query-analytics extension, pgvector, pgAudit/set_user, pgbench (non-fatal); all
    skipped on a standby cluster. Then PMM and recorded role (leader/replica).
- `patroniYAML`: `scope` = sanitized label, `namespace: /dbcanvas/`, `name` = host; `restapi`
  0.0.0.0:8008, connect_address FQDN; `etcd3.hosts` = all members; `bootstrap.dcs`: ttl 30,
  loop_wait 10, retry_timeout 10, maximum_lag_on_failover 1048576, optional `standby_cluster`,
  `use_pg_rewind: !disablePgRewind`, `use_slots: true`, parameters `max_connections 200`,
  `hot_standby on`, `wal_level replica`, archive settings, preload and extension parameters
  (pg_tde first with vault); `initdb: [encoding UTF8, data-checksums]`; pg_hba as above;
  `postgresql`: listen 0.0.0.0:5432, data_dir, bin_dir, `bin_name {pg_rewind: pg_tde_rewind,
  pg_basebackup: pg_tde_basebackup}` with vault, pgpass `/tmp/pgpass`, superuser and replication
  auth, ssl parameters with a cert; with pgBackRest `create_replica_methods [pgbackrest,
  basebackup]` and `pgbackrest.command: pgbackrest --stanza=<s> --delta restore` (keep_data,
  no_params); WAL encryption `recovery_conf.restore_command`; callbacks; `watchdog.mode off`; tags
  all false.
- Leader lookup: REST `/leader` 200 (`patroniRoleScript`, `patroniLeaderContainer`). Command form
  `patronictl -c /etc/patroni/postgresql.yml`. Stanza = `patroniStanza(label)`.

**Contracts** — `POST /api/stacks/{id}/frames/{fid}/patroni/backup`, `GET …/patroni/backups`,
`POST …/patroni/restore`, `POST …/patroni/pgbench`, `POST …/patroni/tde/rotate`,
`GET …/patroni/standby`, `POST …/patroni/promote`.

**Decisions**
- etcd started non-blocking — because a Type=notify etcd waits for quorum and a sequential blocking
  start deadlocks.
- The etcd check also counts members — because a misconfigured etcd is a healthy cluster of one.
- Extension and pgbench failures after bootstrap are non-fatal — because failing the leader alone
  would show a "failed" leader serving traffic; the packages are on every member.
- `tde_heap` default set through Patroni config, not `ALTER SYSTEM` — because only the leader would
  have it.
- PGDG on Debian uses upstream etcd — because the distribution's etcd lacks the gRPC gateway
  Patroni's etcd3 client needs.

**Pitfalls**
- Debian etcd reads `/etc/etcd/etcd.conf.yaml`, not `/etc/default/etcd`.
- The Debian server package auto-creates a cluster in Patroni's data_dir → "system ID mismatch".
- The Docker copy API 404s on a missing directory: create directories first
  (`patroniConfigDirsScript`, `patroniPgBackRestDirsScript`).
- Plain `pg_rewind` on a `tde_heap` cluster exits 0 and leaves corrupt pages: use `pg_tde_rewind`.

**Check** — `pgtde_test.go` `TestPatroniYAMLUsesPGTDETools`; `pgtdewal_test.go` (`TestPatroniOnUbuntu`,
`TestPatroniYAMLWALEncryption`); `pgquerysource_test.go` `TestPatroniYAMLCarriesQuerySource`.

### Patroni standby clusters

**Build**
- An `async` edge between two Patroni frames (source → standby) makes the target a standby cluster.
  Compose: `standbyOf=<name>` on a patroni entry.
- `standby_cluster.host` = every source member, comma-separated (libpq tries each; replicas serve
  cascading replication), port 5432, no slot; the source gets `wal_keep_size = 512MB`
  (`patroniEnsureWalKeep`). A new frame carries `standby_cluster` under `bootstrap.dcs`.
- `reconcilePatroniStandbys`, a final deploy phase: link + already standby of that source → hosts
  updated in place; link + not standby or another source → destructive rebuild
  (`patroniRebuildAsStandby`: stop Patroni everywhere, delete etcd keys, empty data dirs, rewrite
  config with bootstrap standby, start); no link + still standby → promote (REST `/config` PATCH
  removing `standby_cluster`). Members record `standbyOfId`.
- `POST …/patroni/promote`: refuses a non-standby; PATCH `standby_cluster: null`, clears the
  recorded source, drops the standby edges from the design, notifies `patroni.promoted`.
- `patroniStandbyIssues`: edge must be `async`; no self link; one source per standby; same major and
  distribution; no pg_tde on either end; no pgBackRest on the standby; no loops (chains allowed);
  warning listing what a read-only standby skips.

**Contracts** — `GET …/patroni/standby` → `{source, replicas, standby, members}`;
`POST …/patroni/promote` → `{status: "promoted", removedEdges}`; config `standbyOf`, `standbyOfId`.

**Decisions**
- Promote removes the edge — because a remaining link would make the next deploy rebuild the
  promoted cluster from its old source.
- No slot — because with several hosts the standby may connect to a member without it.

**Check** — `patronistandby_test.go` (`TestPatroniStandbyForListsEverySourceMember`,
`TestPatroniYAMLStandbyCluster`, `TestPatroniStandbyIssues`,
`TestPatroniStandbyEdgeIsNotAK3DOrMemberLink`, `TestComposeStandbyOf`).

### Streaming replication frame

Frame `pgstream` (`pg-stream`, `pg-stream-pgdg`): physical replication without a failover manager.

**Build**
- 2–9 members in label order; member 0 is the initial primary.
- `pgStreamConfigureScript` (every member, once, marker `dbcanvas-pgstream`): listen `*`, 5432,
  scram, `wal_level=replica`, `max_wal_senders=16`, `max_replication_slots=16`,
  `wal_keep_size=512MB`, `hot_standby=on`, `wal_log_hints=on`, archive settings on every member
  (only the primary archives), TLS, preload; pg_hba `local replication replicator peer`, `host
  replication replicator 0.0.0.0/0` and `::/0` scram, then the configured lines.
- Primary: init, configure, start, `replicator` with REPLICATION, extensions.
- Each standby: physical slot on the primary `pgStreamSlotName(host)` (`[a-z0-9_]`, ≤ 63; none with
  `pgNoSlots`), `pg_basebackup` streaming WAL through the slot, `standby.signal`,
  `primary_conninfo` with `application_name=<hostname>` and `primary_slot_name` in
  `postgresql.auto.conf`, own cert, start, wait for a streaming WAL receiver.
- Synchronous: `pgSyncStandbys > 0` → `synchronous_standby_names = 'ANY N ("h2", …)'` with N =
  min(setting, standbys) and `synchronous_commit = on|remote_write|remote_apply`, by `ALTER SYSTEM`
  + reload after every standby streams; re-applied after a join or switchover (`pgStreamResync`).
- pgBackRest optional (SeaweedFS over HTTPS); Barman not offered.

**Contracts** — `POST /api/stacks/{id}/frames/{fid}/pgstream/backup` (handled by
`handleRepmgrBackup`); config `pgStreamConfig`; compose scalars `pgvector`, `pgbench`,
`syncStandbys`.

**Decisions**
- Quorum `ANY`, not `FIRST` — because no standby is special.
- Sync applied after every standby streams — because commits would otherwise wait on standbys that
  do not exist yet.

**Pitfalls** — `syncStandbys` > members − 1 is an error (every commit hangs); = members − 1 warns
(`pgStreamFrameIssues`).

**Check** — `pgstream_test.go` (`TestPGStreamSlotName`, `TestPGStreamSyncNames`, `TestPGStreamFrameIssues`,
`TestPGStreamMemberConfig`, `TestPGStreamConfEnv`, `TestPGStreamWiredIn`, `TestPGStreamBackups`,
`TestPGRoleCheckNaming`).

### repmgr

Frame `repmgr`: PGDG PostgreSQL with repmgr and repmgrd for automatic failover.

**Build**
- 3–7 members (even count warned). Always PGDG (repmgr is not in Percona's repository): EL
  `postgresqlNN-server postgresqlNN-contrib repmgr_NN`, Debian `postgresql-NN
  postgresql-NN-repmgr`. Majors ≤ 18 (`repmgrMaxMajor`; 19 refused, also for an All-in-One repmgr
  instance).
- `node_id` = 1-based member index, `node_name` = hostname; member 0 is the initial primary.
- `/etc/repmgr/<major>/repmgr.conf` (`pgRepmgrConfPath`): conninfo as `replicator` to database
  `repmgr`, `data_directory`, `pg_bindir`, `failover=automatic`, promote and follow commands,
  reconnect 6 × 10 s, `monitoring_history=yes`, `ssh_options='-q -o ConnectTimeout=10 -o
  StrictHostKeyChecking=accept-new'`, `service_{start,stop,restart,reload}_command='sudo
  /usr/bin/systemctl <verb> <unit>'`; `.pgpass` for peers.
- Primary: init, configure (replication, `repmgr` and `pg_stat_statements` preloaded on one line,
  archiving, TLS, pg_hba), start, password, `repmgr` role and database, `primary register -F`,
  extensions (pgvector fatal here).
- Standby: `repmgr standby clone` → start → `standby register`; on Debian the configuration is
  re-applied after the clone (it lives outside the data dir); TLS re-issued per standby.
- `repmgrd` through the packaged unit (`repmgr-<major>` on EL, `repmgrd` on Debian with
  `/etc/default/repmgrd`), whichever exists.
- Passwordless SSH (`repmgrssh.go`): a per-deploy ed25519 keypair for `postgres` as `id_ed25519`,
  public key in every member's `authorized_keys` including its own; login shell set; sshd installed
  and started (`ssh-keygen -A`); `systemd-user-sessions` re-wanted and `/run/nologin` removed;
  `pam_systemd` commented out where logind is not running; scoped sudoers for exactly the systemctl
  verbs on the PostgreSQL unit and both repmgrd unit names, checked with `visudo -cf`; verified with
  repmgr's own SSH probe to the initial primary. Never fatal; the private key is stored only on the
  nodes.
- Backups, one engine (`repmgrBackupEngine`; both set → pgBackRest wins, and validation errors):
  - pgBackRest: PGDG `pgbackrest` (never `percona-pgbackrest`) on every member, archive command on
    the primary (standbys inherit by clone), SeaweedFS over HTTPS required.
  - Barman cloud: `barman-cli` (EL) / `barman-cli-cloud` (Debian) + boto3 pip-installed into the
    interpreter of the `barman-cloud` shebang; `~postgres/.aws` credentials and config forcing
    path-style, `ca_bundle` `~postgres/.aws/dbcanvas-s3-ca.crt` (Intranet CA + SeaweedFS
    self-signed leaf); archive via `barman-cloud-wal-archive`; destination
    `s3://<bucket>/barman/<server>`; works over plain HTTP. An on-demand backup repairs the TLS
    material on every member first (`repmgrEnsureBarmanTLS`).

**Contracts** — `POST /api/stacks/{id}/frames/{fid}/barman/backup` (runs whichever engine);
config `repmgrConfig` (`backupEngine`, `backupStanza`, Barman target, `service`, `dataDir`,
`repmgrConf`, `repmgrBin`, `peers`).

**Decisions**
- `service_*_command` through sudo systemctl — because `pg_ctl stop` is undone by systemd and the
  demotion hangs.
- `accept-new` host keys — because batch mode forbids prompts and the host keys are new.
- SSH failure is non-fatal — because only switchover needs it.

**Pitfalls**
- repmgr steps piped to `tail` need `pipefail`, or a failed register reads as success.
- A hand-written repmgrd unit with Type=simple dies at fork: use the packaged unit.
- botocore ignores the system trust store: it needs `ca_bundle`.
- EL9 barman runs on python3.12 while `python3-boto3` lands in 3.9: pip-install into the shebang's
  interpreter.
- `/run/nologin` blocks non-root SSH on the trimmed images.

**Check** — `repmgrssh_test.go`; `pgtdewal_test.go` `TestRepmgrOnUbuntu`; `pg19_test.go`
`TestRepmgrMajorIssues`.

### Spock

Frame `spock`: multi-master logical replication, every member writable.

**Build**
- 2–7 members, full mesh; Oracle Linux only (the Spock catalogue holds only OL images); majors
  15–18 per catalogue.
- Each member compiles PostgreSQL from postgresql.org (`REL_<major>_<minor>` from the pinned minor,
  else `REL_<major>_STABLE`) with Spock's patches, then the Spock extension at `SPOCK_REF` (default
  `v5.0.10`), into `/usr/pgsql-NN`; data `/var/lib/pgsql/NN/data`; unit `postgresql-spock`. Build
  dependencies from base + CRB + EPEL. Idempotent.
- Config: logical replication, `spock` preloaded, `track_commit_timestamp=on` (last update wins),
  pg_hba, TLS.
- Demo database `spockdemo`: spock extension, local node `spockNodeName(host)`, a demo table, public
  tables in the `default` replication set; subscriptions to every peer with `forward_origins='{}'`;
  no structure or data sync.
- pgvector compiled against the prefix at `pgVectorRef`, created in postgres and template1 before
  the demo database. Query analytics: pg_stat_statements only.

**Contracts** — `GET /api/catalog/spock`; env `SPOCK_REF`; config `spockConfig`.

**Decisions** — source build — because Spock needs a patched PostgreSQL.

### PgBouncer

Node `pgbouncer`: a connection pool for one PostgreSQL backend.

**Build**
- Exactly one backend by an association line: a standalone `pg` node, or a `patroni`, `repmgr`,
  `pgstream` or `spock` frame (`pgBouncerBackends`; 0 or more → error).
- `percona-pgbouncer` + psql from the backend's `ppg-NN` (node `pgMajor` overrides). Port 6432 (also
  the admin console, database `pgbouncer`). Config `/etc/pgbouncer`, client certs
  `/etc/pgbouncer/client`.
- Defaults (`pgBouncerDefaults`, one source for provisioner, validator and summary): pool mode
  transaction, auth scram-sha-256, max_client_conn 500, default_pool_size 20,
  ignore_startup_parameters `extra_float_digits,options,search_path`, server TLS `prefer`, routing
  `mesh` (Spock) / `rw` (pg) / `rw-ro` (others), database `spockdemo` (Spock) / `postgres`, watch
  interval 5 s.
- `pgbouncer.ini`: `%include databases.ini`; auth_file `userlist.txt` (superuser and replicator,
  plain text) unless trust; `auth_query` against pg_shadow as the superuser when `pgbAuthQuery` and
  auth is not trust or cert; admin and stats users = superuser; pool sizes;
  `server_reset_query = DISCARD ALL` with `_always = 0`; server TLS; the pool presents
  `client/postgres.crt` to the backend when it has a certificate; client TLS `verify-full` under
  cert auth, `require` with a cert, else disabled.
- `databases.ini`: `* = host=<writer> port=5432`; `rw-ro` adds `<db>_ro` on a standby; `mesh` adds
  `<db>_<alias>` per member (`pgBouncerAlias`: first label, `-` → `_`).
- Follow primary (`pgbFollowPrimary`, not for a `pg` backend): `dbcanvas-pgbouncer-watch` oneshot +
  timer; Patroni → REST `/primary`/`/replica` on 8008; repmgr/pgstream → `pg_is_in_recovery()`;
  Spock → the first member answering keeps the pool; rewrites `databases.ini` only on change and
  sends SIGHUP; never writes an empty list. Runs once during provisioning. `backend.env` 0600.
- Unit: the package's if present, else one written with `ExecReload=kill -HUP` and the binary from
  `command -v pgbouncer`; Debian's `percona-pgbouncer.service` disabled when DBCanvas's unit is
  used.
- Cert auth: one client certificate per role (CN = role, clientAuth only).
- Simulators through a pool get `default_query_exec_mode=simple_protocol` (`pgBouncerDSNExtra`)
  unless session pooling.
- `pgBouncerIssues`: cert auth requires the node certificate; cert auth with linked simulators →
  error; a backend whose pg_hba starts with `cert` needs the pool to have a certificate; reserve >
  pool and min > default warn.

**Contracts** — fields `pgbPoolMode`, `pgbAuthType`, `pgbAuthQuery`, `pgbMaxClientConn`,
`pgbDefaultPoolSize`, `pgbMinPoolSize`, `pgbReservePoolSize`, `pgbMaxDbConnections`,
`pgbServerIdleTimeout`, `pgbIgnoreStartupParams`, `pgbServerTLS`, `pgbRouting`, `pgbDatabase`,
`pgbFollowPrimary`, `pgbWatchInterval`; compose `mode=`, `cert=true`.

**Decisions**
- No `auth_query` under cert auth — because pg_shadow returns a SCRAM verifier that cannot sign in
  on the server leg.
- The watcher is a timer — because it must survive its own failures.
- Patroni REST over SQL — because a leader losing its lease stops answering `/primary` first.

**Check** — `pgbouncer_test.go` (`TestPgBouncerBackendIsExactlyOne` … `TestPgBouncerCertAuthIssues`).

### HAProxy and ProxySQL in front of PostgreSQL

The HAProxy node and the ProxySQL node of The MySQL family also front PostgreSQL clusters.

**Build**
- HAProxy backends `patroni`, `repmgr`, `pgstream`, `spock`; write :5000, read :5001, stats :7000.
  Patroni → HTTP checks on REST 8008 `/primary`, `/replica`. repmgr/pgstream → a socket-activated
  responder on :9200 per member answering by `pg_is_in_recovery()` (`repmgrSetupHealthCheck`).
  Spock → `option pgsql-check`, one active writer with the rest `backup`, reads round-robin over
  all. The `percona` source tries the backend's own `ppg-NN` series first.
- ProxySQL 3 (`proxysqlPGBackend`, standalone node only, not the cluster frame): same backend set
  as PgBouncer; requires an upstream source and major 3 (`proxysqlPGIssues`); waits for the backend
  (`waitProxySQLPGBackend`). Clients 6133, admin 6132, configured over psql with the admin
  credential moved off admin/admin. Monitor and client user = backend superuser. Host groups writer
  10 / reader 20 in `pgsql_replication_hostgroups`; every member in both; client user default 10;
  `rwsplit` adds `^SELECT.*FOR (UPDATE|SHARE)`→10, `^SELECT`→20; waits until ≥ 1 ONLINE in 10.
  `backendKind` = `postgresql`.

**Decisions** — every member in both ProxySQL groups — because the monitor does not add the primary
to the reader group, and reads have nowhere to go without a standby.

**Check** — `proxysqlsource_test.go` (`TestProxySQLPGBackendAndIssues`, `TestProxySQLPGEnvAndClient`).

### Backups and restore

**Build**
- pgBackRest repository (`patroniPgBackRestConf`, used by every PostgreSQL kind): `repo1-type=s3`,
  endpoint host:port (scheme stripped), `uri-style=path`, bucket, region, key and secret,
  `repo1-s3-verify-tls=n`, `repo1-path=/pgbackrest`, `start-fast=y`; stanza `[<sanitized label>]`
  with `pg1-path`, `pg1-port`; WAL-encryption options appended. SeaweedFS must serve S3 over TLS
  (`pgBackRestSeaweedIssues`).
- Standalone restore (`POST …/pg/restore` `{mode: latest|time|backup, time (RFC 3339), set}`):
  `pgArchiveFlushScript` (`pg_switch_wal` and wait for archived) → stop → `--delta` restore → start
  → wait out recovery. `time` → `--type=time --target='YYYY-MM-DD HH:MM:SS+00'
  --target-action=promote` (future refused); `backup` → `--set=<label> --type=immediate
  --target-action=promote`. A target past the archive → restore again to the end and say so. The
  response names the new timeline.
- `GET …/pg/backups` and `…/patroni/backups`: sets from `pgbackrest info --output=json` plus the
  earliest reachable time (end of the oldest backup).
- Patroni restore (`handlePatroniRestore`): flush the archive; stop members, replicas first;
  `patronictl remove` (two stdin answers); delta restore and recovery on the leader outside
  Patroni; start Patroni on the leader (takes the lock); full backup on the new timeline; each
  replica emptied and rebuilt by Patroni from it. Each step is logged; a failure stops and names the
  step and member.

**Decisions**
- Flush the archive first — because a target inside the unarchived segment ends recovery early and
  the server refuses to start.
- Patroni restored outside Patroni with etcd cleared — because Patroni would rejoin or rewind the
  restored leader.

**Check** — `pgrestore_test.go` (`TestPGRestoreArgs`, `TestPatroniRestoreSteps`,
`TestPGArchiveFlushReturns`); `pgstream_test.go` `TestPGStreamBackups`; `repmgrssh_test.go`
`TestRepmgrBackupEngine`.

### pg_tde and WAL encryption

**Build**
- Standalone: per-node KV v2 mount `postgresql-<host>` on the linked OpenBao node with a scoped
  token (`vaultMountFor`, never root); token file `/etc/pg_tde/vault.token` (dir 0700, file 0600,
  postgres); provider `openbao`; key `<host>-principal`; CA path only when OpenBao serves TLS
  (`NULLIF(:'ca','')`).
- Install (`pgTDEInstallRHEL/Debian`): 17.2–17.6 keep the bundled pg_tde if it loads; otherwise try
  each repository build newest first, loading each into a scratch cluster (own dir, port and socket)
  until one creates the extension.
- Configure (`pgTDEConfigureScript`): token, preload (replacing the `dbcanvas-preload` line),
  restart, extension in postgres and template1, provider add-or-change, principal key reuse,
  encrypted test table, `default_table_access_method = tde_heap` last.
- Patroni: one mount `postgresql-<cluster>` and key `<cluster>-principal` for the cluster, token on
  every member, pg_tde preloaded from bootstrap, enabled on the leader, `tde_heap` through
  patronictl, `pg_tde_rewind`/`pg_tde_basebackup`.
- WAL encryption (`pgTdeWal`, needs vault): `archive_command = <bindir>/pg_tde_archive_decrypt %f
  %p "pgbackrest --stanza=<s> archive-push %%p"`; restore_command through `pg_tde_restore_encrypt`;
  pgBackRest `archive-async=n`, `archive-header-check=n`, `checksum-page=n`; every restore passes
  `--recovery-option=restore_command=…`; the initial backup failing is fatal.
- Rotation (`POST …/pg/tde/rotate`, `POST …/patroni/tde/rotate`): new key
  `<base>-<YYYYMMDDhhmmss>` becomes the default (tables) and server key (WAL); Patroni on the
  leader only; a standby refuses; the old key stays in OpenBao.
- Gates: majors 17/18/19, minor ≥ 17.2 (component table); not on PGDG; not on Patroni standby links.

**Pitfalls**
- Name the wrapper by its full bin path: `archive_command`'s PATH lacks the server bin dir.
- Escape inner `%%f`/`%%p` in postgresql.conf and the Patroni YAML.
- `pgbackrest restore` writes its own restore_command; override it (`pgRestoreTDEArgs`).
- 17.0 has no loadable pg_tde.

**Check** — `pgtde_test.go`; `pgtdewal_test.go` (`TestPGTDEWALCommands`, `TestPGTDEWALBackRestConf`).

### Extensions, query sources and pgbench

**Build**
- pgvector: not preloaded; package from the node's own repository (`percona-pgvector_NN` /
  `percona-postgresql-NN-pgvector` for Percona; `pgvector_NN` / `postgresql-NN-pgvector` for PGDG
  and repmgr; Spock compiles it); the install verifies the `.control` lands in the server's
  sharedir; created `IF NOT EXISTS` in postgres and template1 on the primary only.
- pgAudit/set_user (Percona pg and Patroni only): packages pinned to the node's minor, `.control`
  checked, preloaded on the shared line, `pgaudit.log` default `ddl,role` (classes read, write,
  function, role, ddl, misc, misc_set, all, none, `-` prefix allowed), created in postgres and
  template1.
- Query source: `pgstatements` (pg_stat_statements) or `pgstatmonitor` (Percona package, preloaded
  beside pg_stat_statements); applies on pg/Patroni only when a PMM node is selected; repmgr and
  Spock offer pg_stat_statements only; passed as `pmm-admin add postgresql --query-source`.
- pgbench data: `pgbench -i -s N` into database `pgbench`, N ≤ 1000, after pg_tde and before the
  first backup, primary only, non-fatal. Run endpoint: up to 64 clients, 5 minutes, read/write or
  `-S`, local socket as postgres; returns TPS, latency, failed.

**Contracts** — `POST …/nodes/{nid}/pg/pgbench`, `POST …/frames/{fid}/patroni/pgbench`.

**Check** — `pgvector_test.go`, `pgsecurity_test.go`, `pgquerysource_test.go`.

### Directory sign-in and OIDC

**Build**
- OIDC (`pg` kind, PostgreSQL ≥ 18, Percona only, Keycloak with SSL): install
  `percona-pg_oidc_validator<NN>` and `percona-postgresql<NN>-libs-oauth` (downloaded and
  `rpm --nodeps`) on EL, `percona-pg-oidc-validator<NN>` + `libpq-oauth` on Debian; trust the
  Intranet CA; `oauth_validator_libraries='pg_oidc_validator'`,
  `pg_oidc_validator.authn_field='preferred_username'`; pg_hba `host all all 0.0.0.0/0 oauth
  scope="openid",issuer=<issuer>` (`<Keycloak URL>/realms/<realm>`) before the catch-all; a LOGIN
  role per sample Keycloak user; passwords in node secrets; config key `oidc`.
- LDAP/Kerberos (`pg`, `pg-pgdg`): a pg_hba `ldap` search+bind line and `hostgssenc all all
  0.0.0.0/0 gss include_realm=0` with a `postgres/<fqdn>` keytab from Samba AD and
  `krb_server_keyfile`; the postgres superuser keeps scram; the lines go before anything that would
  answer first.
- LDAP + OIDC together is an error (same catch-all line).

**Check** — `dbauth_pg_test.go` (`TestPGKeytabPath`, `TestPGDirAuthScriptFindsTheConfigDirectory`).

### PostgreSQL cluster operations and joins

Topology kinds `patroni`, `repmgr`, `pgstream`; Spock refuses every operation ("every Spock node
takes writes — there is no primary to move"; "every Spock node is its own origin — there is no
primary to copy from").

**Build**
- Switchover:
  - Patroni (`switchPatroni`): on the candidate `patronictl -c /etc/patroni/postgresql.yml
    switchover --candidate <host> --force`, without `--leader`; then wait up to 90 s for the
    candidate to report itself primary (`waitPrimary`).
  - repmgr (`switchRepmgr`): on the candidate as postgres `repmgr -f <repmgrConf> standby switchover
    --siblings-follow` (refused when the deployment does not record `repmgrConf`/`repmgrBin`); wait
    as above.
  - pgstream (`switchPGStream`): create slots on the candidate while it is a standby; clean stop of
    the primary; read its shutdown checkpoint LSN (refuse unless clean); wait for the candidate to
    replay past it; promote; demote the old primary to a standby of the candidate (`pg_rewind` once
    if it does not stream within a minute); repoint the other standbys (reloadable from PG 13);
    re-apply sync settings.
  - Deployment roles updated afterwards (repmgr/pgstream old primary → `standby`). Proxies find the
    new primary themselves.
- Rebuild:
  - Patroni (`rebuildPatroni`): `patronictl reinit <scope> <name> --force --wait`; wait replica
    without problems (20 min).
  - repmgr (`rebuildRepmgr`): stop PostgreSQL, `repmgr standby clone` from the primary, re-issue
    the cert with `generateCert`, start, `standby register`; wait replica (10 min).
  - pgstream: stop, empty the data dir, `pg_basebackup` through the slot, start as a standby.
- Rolling restart and drills: replicas first then the primary as for every kind; `kill-primary` for
  Patroni only (repmgr: the old primary returns as a second primary; pgstream: no failover).
- Database users (`accountsOn`, PostgreSQL branch): LOGIN roles from `pg_authid` excluding `pg_*`,
  roles = memberships (+ `superuser`), keyed by name (host ignored). Create = `CREATE ROLE "n" LOGIN
  PASSWORD '…'` + `readonly` `GRANT pg_read_all_data`, `readwrite` `+ pg_write_all_data`, `admin`
  `ALTER ROLE … SUPERUSER`; password `ALTER ROLE … PASSWORD`; drop `DROP ROLE`. Internal:
  `postgres`, `replicator`, `repmgr`, `pmm`.
- Configuration compare: `SELECT json_object_agg(name, setting) FROM pg_settings`.
- Joins (`joinKinds` patroni, repmgr, pgstream):
  - Patroni (`joinPatroniFrame`): prepare the joiner; from a running member remove any etcd member
    already registered at the joiner's peer URL and `etcdctl member add` it; start etcd with
    `initial-cluster-state: existing`, wait healthy; start Patroni, which takes its base backup
    from the leader (pgBackRest when configured); PMM.
  - repmgr (`joinRepmgrFrame`): `node_id` = next after the highest in use; SSH rewired across
    joiners and running members; `repmgrSetupStandby` (clone from the current primary, register);
    repmgrd started (a failure logs "failover disabled").
  - pgstream: built like first-deploy standbys from the current primary, then `pgStreamResync`.

**Decisions**
- No `--leader` on `patronictl switchover --force` — because the flag's name differs between
  Patroni releases, and without it the current leader is taken.
- Wait for the shutdown checkpoint, not the received LSN — because a stalled stream would be
  promoted short of committed writes.
- A repmgr joiner takes the next free `node_id` — because node ids must be unique and label order
  can collide with members already registered.

**Check** — `switchover_test.go`; `pgstream_test.go` `TestPGStreamCatchUpWaitsForTheShutdownCheckpoint`.

## MongoDB

Percona Server for MongoDB or MongoDB Community as a standalone node, a replica set or a sharded
cluster; directory and OIDC sign-in; encryption at rest with OpenBao; vector search with mongot;
PBM backups to SeaweedFS; the MClusterAdmin panel; and MongoDB's cluster operations and joins.

### Shared node foundation

**Build**
- Three node types share one provisioner family (`isMongoNodeType`): `psm` (standalone), `psmrs`
  (replica-set frame and members), `psmdb` (sharded frame; members carry `role`
  shard|config|mongos and `shard` index).
- Each node is a privileged container from `pxcImage(os, osVersion, arch)` on the stack network,
  hostname = stack hostname, DNS = Intranet, search domain `DOMAIN`. `mongoPrepareNode` order:
  remove an old container → create → start → resolver → `WaitSystemd` (90 s) → `trustIntranetCA` →
  `ensureDNFIPv4` → `useRepository` → optional Squid proxy → install → `ensureRsyslog` → optional
  Big Hole (`bigHole`, mongod members only) → pmm-client when `pmmNodeId` is set →
  `percona-backup-mongodb` on every psmrs/psmdb member → keyFile → optional certificate →
  `mongod.conf` → start mongod.
- Install (`mongoInstallStep`): Percona enables `psmdbRepo(major)` (6.0 → `psmdb-60`, 7.0 →
  `psmdb-70`, 8.3 → `psmdb-83`, anything else `psmdb-80`) and pin-installs
  `percona-server-mongodb-server percona-server-mongodb-tools percona-mongodb-mongosh` (`…-mongos`
  instead of `…-server` on mongos). `distribution: "community"` writes a repo.mongodb.org
  repository for 6.0/7.0/8.0/8.2 (`mdbMajors`, default 8.0) with key `server-<X>.0.asc`
  (`mdbKeyMajor`), installs `mongodb-org-server` (or `-mongos`) pinned plus `mongodb-mongosh
  mongodb-database-tools` unpinned, and a drop-in runs mongod as `mongod` (`mdbRunAsMongod`).
- `mongodConfYAML`: dbPath `/var/lib/mongo`, log `/var/log/mongo/mongod.log` (append), port 27017
  bindIpAll, optional `net.tls`, `fork: false`, pid `/var/run/mongodb/mongod.pid`, `security:
  keyFile /etc/mongo.keyFile` (cluster members) + `authorization: enabled`, optional vault block
  inside security, `replication.replSetName`, `sharding.clusterRole` (configsvr|shardsvr), then one
  optional `setParameter:` block.
- Start (`mongoStartMongodScript`): drop-in
  `/etc/systemd/system/mongod.service.d/10-dbcanvas-nofork.conf` with `Type=simple`, empty
  `PIDFile=`, `RuntimeDirectory=mongodb`; enable --now; poll `mongosh --eval ping` up to 60 s.
- Credentials (`mongoSecrets`): admin `admin` / `MONGODB_ADMIN_PASSWORD` (re-read every deploy);
  keyFile = 756 random bytes base64 (`genKeyFile`); `pmm` (previous, else `PMM_PASSWORD`); `pbm`
  (previous, else `genSecret("MongoPBM!")`); `mongot`; MClusterAdmin accounts. keyFile, PMM, PBM
  and search passwords are read back from any member's existing deployment so a redeploy keeps
  them.
- Admin: `mongoCreateAdminScript` creates `root@admin` through the localhost exception and pings
  authenticated. Every later account goes through `mongoAdminEvalScript`: authenticate as admin; if
  that fails, create admin through the localhost exception first; then run `$USER_JS`.
- TLS (`mongoTLSOn(f) == f.GenerateCert`): `mongoApplyCert` stages the Intranet CA in `/tmp`;
  `mongoCertScript` signs CN/SAN = FQDN + short host, EKU serverAuth+clientAuth, TTL value and unit
  (default 365 days) into `/etc/mongo/certs/server.pem` (cert then key), `server-cert.pem`,
  `server-key.pem`, `ca.crt`, owned by mongod. `net.tls` (`mongoTLSYAML`): `mode: preferTLS`,
  `certificateKeyFile`, `CAFile`, `allowConnectionsWithoutCertificates: true`, in mongod.conf and
  mongos.conf. Re-issue (GET shows `openssl x509 -subject -issuer -startdate -enddate`; POST
  `{value, unit}`) signs in place, never restarts mongod, and sets `generateCert: true`.
- Export: `exportEnabled` publishes 27017 (mongos only on a sharded frame); host port recorded as
  `exportPort` (and `mongosPort`).
- Diagnostic download: one `.tar.gz` named and rooted at `<hostname>_log_diagnostic_data` with the
  log (`/var/log/mongo/mongos.log` on mongos, else `mongod.log`) and the first existing directory
  of `ftdcDiagDirs`; a node without FTDC still gets the log; streamed by `streamNodeArchive`.
- Validation: missing image; duplicate frame names; `distributionIssues` refuses OIDC, LDAP,
  Kerberos, vault and vector search under `community`.

**Contracts**
- Compose kinds `psm`, `psmrs`, `psmdb`, `mdb`, `mdb-rs`, `mdb-sharded` (scalars `mca`, `setup`;
  links monitor/ldap/oidc/kerberos/vault on psm, monitor/backup on frames, monitor only on mdb).
- Fields: `distribution` (`""`|`community`), `os`, `osVersion`, `arch`, `psmdbMajor` (default
  "8.0"), `psmdbVersion`, `generateCert`, `certTtlValue`, `certTtlUnit`, `useProxy`,
  `repositoryNodeId`, `pmmNodeId`, `exportEnabled`, `exportHostPort`, `bigHole`, `mcaCredentials`,
  sizing (`mongoSizingOptions`).
- Config `mongoConfig`: distribution, cluster, image, os, arch, role, shard, replSet, hostname,
  fqdn, psmdbMajor, version, mongosPort, exportPort, configDB, generateCert, tls, useProxy,
  monitoredBy, ports, enablePBM, backupRepo, oidc*, vault, vectorSearch, searchHost, mongotHere,
  bigHolePort.
- Paths `/etc/mongod.conf`, `/etc/mongos.conf`, `/etc/mongo.keyFile` (0400), `/etc/mongo/certs/`,
  `/var/lib/mongo`, `/var/log/mongo`, `/var/run/mongodb`, `/etc/systemd/system/mongos.service`.
- `GET|POST /api/stacks/{id}/nodes/{nid}/mongo/cert`; `GET …/mongo/diagnostic`;
  `GET /api/catalog/psmdb[?distribution=community]` (sections `percona_server_mongodb`,
  `mongodb_community`).
- Env `MONGODB_ADMIN_PASSWORD`, `PMM_PASSWORD`, `DOMAIN`, `DEPLOYMENT_TIMEOUT`.

**Decisions**
- One node type per shape with a `distribution` field — so every "is this MongoDB?" consumer (PMM,
  PBM, FTDC, Explorer, log summary) works unchanged.
- `fork: false` under a Type=simple drop-in — because PSMDB 6.0/7.0 ship a Type=forking unit that
  times out when mongod stays in the foreground.
- `preferTLS`, not `requireTLS` — because deploy steps, PMM, PBM and mongot connect over plaintext
  localhost; members still talk TLS to each other.
- The certificate is fatal when TLS is on — because mongod will not start without its
  `certificateKeyFile`.
- Community nodes run as `mongod` — because Debian's package uses `mongodb` and every later step
  chowns to `mongod`.
- `psmdbRepo` has an explicit 8.3 case — because the default branch would silently install 8.0.
- The admin password is always `MONGODB_ADMIN_PASSWORD`; a frame's `rootPassword` is not read.

**Pitfalls**
- mongod.conf holds one `setParameter:` key only; a second is a duplicate YAML key and mongod will
  not start. OIDC renders its own (with both SCRAM mechanisms), LDAP/Kerberos append a marked block
  (`# dbcanvas-dirauth`), the MCA block is emitted only when neither is present
  (`mongoMCASetParams`), and search parameters merge with MCA's (`mergeSetParams`).
- Encryption at rest and its token must be in place before mongod's first start: it cannot be
  enabled on a non-empty dbPath.
- mongos derives its FTDC directory from its log path: probe `ftdcDiagDirs`, do not assume.

**Check** — `mongotls_test.go` (`TestMongoTLSConf`, `TestMongoTLSOnFollowsCert`,
`TestComposeMongoCertTurnsTLSOn`); `mongodl_test.go` (`TestMongoDownloadPathsMatchWhatIsDeployed`,
`TestMongoBundleName`, `TestIsMongoNodeType`); `distribution_test.go` (`TestMDBMajorAndKey`,
`TestMongoInstallStep`, `TestDistributionIssues`, `TestDistributionVersionGate`).

### Standalone, sign-in and encryption at rest

**Build**
- `provisionMongoStandalone` builds a synthetic frame (role `standalone`, no keyFile, no PBM). Order:
  wait Intranet → (OIDC) wait Keycloak, render setParameter, persist issuer → (vault)
  `prepareMongoVault` → `mongoPrepareNode` → (OIDC) Intranet CA into the system store
  (`/etc/pki/ca-trust/source/anchors/dbcanvas-ca.crt`, `update-ca-trust`), restart mongod →
  admin → OIDC roles or `$external` users → Keycloak setup with kcadm → MCA accounts → PMM (no
  `--cluster`) → LDAP/Kerberos (`applyDirectoryAuth` engine `psm`) → Running.
- OIDC (MONGODB-OIDC): defaults realm `mongodb`, clientId `mongodb-client`, authClaim `MyClaim`
  (`mongoOIDCDefaults`); issuer `https://<keycloak-fqdn>:8443/realms/<realm>`. setParameter
  `authenticationMechanisms: SCRAM-SHA-1,SCRAM-SHA-256,MONGODB-OIDC` and `oidcIdentityProviders`
  (issuer, audience = clientId, authNamePrefix `keycloak`, clientId, useAuthorizationClaim,
  supportsHumanFlows true, authorizationClaim when on).
  - useAuthorizationClaim on: roles `keycloak/developers` (readWriteAnyDatabase) and
    `keycloak/dbadmins` (root). Off: `principalName: email` in the provider, the same two roles,
    and `$external` users `keycloak/alice@<domain>` (dbadmins) and `keycloak/bob@<domain>`
    (developers) — `mongoOIDCExternalUsersJS` creates the roles first, since the users are
    granted them.
  - `keycloakSetupScript` (kcadm, idempotent): realm (sslRequired external), public client with
    standard and device-authorization flows, redirect `http://localhost:27097/redirect`, audience
    mapper `mongodb-audience`, group-membership mapper on the claim when used, groups dbadmins and
    developers, users alice and bob with the Keycloak sample password.
- LDAP/Kerberos (`mongoDirAuthScript`, a python edit of mongod.conf marked `# dbcanvas-dirauth …
  -end` and replaced on redeploy): `security.ldap` with servers, `transportSecurity: none`, bind
  queryUser/queryPassword, `userToDNMapping` `(.+)` → `<base>??sub?(<attr>={0})`; mechanisms
  SCRAM-SHA-256, SCRAM-SHA-1 + PLAIN (LDAP) + GSSAPI (Kerberos) with `saslHostName: <fqdn>`.
  Kerberos mints `mongodb/<fqdn>` on the Samba DC, installs cyrus-sasl-gssapi, keytab
  `/etc/mongod.keytab` (0600), `/etc/krb5.conf`, a `KRB5_KTNAME` drop-in. LDAP directory =
  Intranet OpenLDAP or Samba AD (`ldapDirNodeId`); Kerberos always the stack's Samba DC. Failures
  are logged, not fatal.
- Encryption at rest: KV v2 mount `mongodb-<host>` on the linked OpenBao node, secret
  `<mount>/data/<host>`, token `/etc/mongo/vault.token` (0600, mongod); security gains
  `enableEncryption: true` and `vault:` serverName, port, secret, tokenFile, and `serverCAFile`
  (OpenBao with TLS) or `disableTLSForTesting: true`. Persisted as config key `vault`.

**Contracts**
- Fields `enableOIDC`, `keycloakNodeId`, `oidcRealm`, `oidcClientId`, `oidcUseAuthClaim` (designer
  default true), `oidcAuthClaim`; `ldapAuth`, `ldapDirNodeId`, `kerberosAuth`; `enableVault`,
  `openbaoNodeId`. Relations oidc (keycloak), ldap (intranet|sambaad), kerberos (sambaad), vault
  (openbao).
- Config keys oidcEnabled, oidcIssuer, oidcClientId, oidcRealm, oidcAuthClaim, oidcUseAuthClaim,
  oidcSampleUsers, `dirAuth`, `vault`; secret `oidcSamplePassword`.

**Decisions**
- OIDC requires a Keycloak with Intranet-CA SSL, and the CA goes into the system store — because
  MONGODB-OIDC needs an HTTPS issuer and mongod fetches the JWKS over HTTPS.
- authNamePrefix fixed to `keycloak` — because the role and user names depend on it.
- One OpenBao mount per node — because two servers sharing a mount clobber each other's master key.

**Pitfalls**
- OIDC cannot combine with LDAP or Kerberos (each needs its own setParameter); `mongoOIDCIssues`
  errors. LDAP and Kerberos share one block.
- The LDAP edit replaces the literal `security:\n  authorization: enabled`: keep that layout.
- mongod refuses a vault token file others can read.

**Check** — `mongodb_test.go` `TestMongoOIDCIssues`; `dbvault_test.go` (`TestMongoVaultBlockInConf`,
`TestVaultMountFor`, `TestVaultIssues`).

### Cluster sign-in and encryption at rest

**Build**
- `psmrs` and `psmdb` frames (`mongoAuthFrameType`) carry the standalone node's login fields on
  the frame; `mongoclusterauth.go` writes them into every member before its first start, so no
  member restarts after the set has formed.
- `resolveMongoFrameAuth` runs after the Intranet is up and before phase 1: `resolveDirectory`
  for `ldapDirNodeId` (LDAP), and for Kerberos the stack's Samba DC plus one `mintKeytab`
  (`mongodb/<fqdn>`) per member, mongos included, one after the other (the DC exports through one
  scratch file). An error fails every member.
- Per member: `mongoMemberAuth{Security, Keytab, Krb5}`. `Security` (`mongoLDAPBlock`) is appended
  inside `security:` by `mongodConfYAML` (with the vault block) and `mongosConfYAML`.
  `mongoStageKerberos` (unit `mongod` or `mongos`) installs `cyrus-sasl-gssapi` (Oracle Linux) or
  `libsasl2-modules-gssapi-mit` (Ubuntu) and the Kerberos client tools, places
  `/etc/mongod.keytab` and `/etc/krb5.conf`, and writes a `KRB5_KTNAME` drop-in for the unit.
- setParameter (`mongoAuthSetParameter`): `authenticationMechanisms: SCRAM-SHA-1,SCRAM-SHA-256`
  + `PLAIN` (LDAP) + `GSSAPI` and `saslHostName: <fqdn>` (Kerberos). It replaces the MCA
  SCRAM-only block and is merged with the vector-search parameters (`mergeSetParams`).
- Keycloak OIDC (`enableOIDC`): `resolveMongoFrameAuth` waits for the Keycloak node
  (`waitKeycloak`) and builds the issuer; the member block is the standalone node's
  `mongoOIDCSetParameter` (MONGODB-OIDC, `oidcIdentityProviders`) on every mongod and on mongos.
  The Intranet CA is already in each member's trust store from `mongoPrepareNode`. After the MCA
  accounts, `applyMongoFrameOIDC` creates the `keycloak/<group>` roles (group claim on) or the
  sample `$external` users (off) through `mongoAdminEvalScript` on the replica set's first member,
  or on `mcaShardedAccountHosts` for a sharded cluster, then runs `keycloakSetupScript` once. Best
  effort, logged.
- Encryption at rest (`enableVault`): `prepareMongoFrameVault` runs after the logins are
  resolved and before phase 1, one member after the other: `prepareMongoVault` with a `psm` view
  of the member (mount `mongodb-<host>`, secret `<mount>/data/<host>`, its own token), for every
  mongod member and not mongos. The result is passed to `mongoPrepareNode`, which stages the
  token file and the `security.vault` block before the first start, and the `vault` summary is
  written to the member's config. An error fails every member.
- A member added to a deployed replica set (`join.go`) resolves the same settings for itself,
  with a mount and key of its own.
- `persistDirAuth` on every member at the end: scope `replset` (login host = the member), or
  `mongos` with the router's FQDN as login host and `primaryFQDN`.

**Contracts**
- Frame fields `ldapAuth`, `ldapDirNodeId`, `kerberosAuth`, `enableOIDC`, `keycloakNodeId`,
  `oidcRealm` ("" → `mongodb`), `oidcClientId`, `oidcUseAuthClaim`, `oidcAuthClaim`; relations
  ldap, kerberos and oidc; compose links `ldap`, `kerberos` and `oidc` on `psmrs` and `psmdb` (not
  `mdb-rs`, `mdb-sharded`), written to the frame only. The `oidc` link sets `oidcUseAuthClaim`
  true; `opt.oidcUseAuthClaim=false` turns it off.
- Frame fields `enableVault`, `openbaoNodeId`; relation vault; compose link `vault` on `psmrs`
  and `psmdb`. Config key `vault` on each mongod member. `vaultFrameIssues` requires the OpenBao
  node; the Community distribution refuses it.
- Config key `dirAuth` on each member (`mongoConfig.DirAuth` keeps it through a struct rewrite).
- Config keys oidcEnabled, oidcIssuer, oidcClientId, oidcRealm, oidcAuthClaim, oidcUseAuthClaim,
  oidcSampleUsers on each member, and `oidcLoginFqdn` (the mongos FQDN) on a sharded cluster's;
  secret `oidcSamplePassword`.

**Decisions**
- Written before the first start rather than applied with a restart — because a restart of a
  formed set is a rolling restart, and the config is known before any member runs.
- One OpenBao mount per mongod member — because a master key belongs to one server, as on the
  standalone node.
- Accounts are `$external` users created on the replica set's primary, or through mongos on a
  sharded cluster — because mongos reads users from the config replica set and a direct connection
  to a shard does not.

**Pitfalls**
- Keycloak OIDC is refused beside LDAP or Kerberos (`mongoFrameAuthIssues`), as on the
  standalone node.
- The designer shows "Authorize by group claim" ticked when the field is unset; ticking Keycloak
  OIDC, or drawing the line, stores `oidcUseAuthClaim: true` so the deploy matches.
- One `security:` and one `setParameter:` key per file: the LDAP block rides in the security
  argument, the mechanisms in the single merged block.
- A server told to offer GSSAPI without the SASL plugin does not start, so the plugin install is
  fatal here.

**Check** — `mongoclusterauth_test.go` (`TestMongoClusterAuthConfig`, `TestMongoClusterOIDC`,
`TestMongoFrameAuthIssues`, `TestMongoFrameVault`, `TestComposeMongoClusterDirectoryLogins`).

### Replica set

**Build**
- Members = the frame's `psmrs` nodes by label, role `member`; set name = `sanitizeName(label)`
  (fallback `rs`). 1–9 members, even count warned.
- Phase 1 parallel `mongoPrepareNode`; phase 2 `mongoInitReplicaSet` on the first member (localhost
  exception) with members `{_id, host: "<fqdn>:27017", priority}`, the first at priority 2 and the
  rest 1; wait up to 120 s for `rs.status().myState == 1`; admin, MCA accounts on member 0; vector
  search (fatal); PMM user on member 0 and every member registered with `--cluster=<rs name>`; PBM
  (best effort).
- `mongoInitRSScript` tolerates "already initialized".

**Contracts** — compose `psmrs`/`mdb-rs` (default 3, 1–9); frame fields as the shared set plus
`enablePBM`, `seaweedfsNodeId`, `seaweedfsBucket`, `vectorSearch`, `mcaCredentials`.

**Decisions** — the first member gets priority 2 — because every post-initiate step runs on it
through the localhost exception and needs it primary.

**Pitfalls** — `rs.initiate` and the admin account must come before any other user (localhost
exception).

### Sharded cluster

**Build**
- Fixed topology from `psmdbSetup` (`psmdbTopology`): `standard` = mongos + `cfg1..cfg3` + shards
  `s1r1..s3r3` (13 members); `minimum` = mongos + `cfg1` + `s1r1`, `s2r1`, `s3r1` (5). Labels
  `<frame>-mongos`, `cfgN`, `sNrM`; shard index 0..2. Replica sets `cfg`, `rs0`, `rs1`, `rs2`
  (`shardRS`); configDB `cfg/<cfg fqdn>:27017,…`.
- Order: prepare all in parallel (mongos gets directories and keyFile ownership only) → initiate
  `cfg` with `configsvr: true` → admin on the cfg primary → initiate each shard → `mongos.conf`
  (log, net, optional tls, keyFile, `sharding.configDB`, setParameter) and `mongos.service` (User
  mongod, `ExecStart=/usr/bin/mongos --config /etc/mongos.conf`), start, ping →
  `sh.addShard("rsN/host,…")` as admin (ignoring "already") → MCA accounts on the cfg primary and
  every shard primary → vector search → PMM user on the cfg and shard primaries, every member
  registered with `--cluster=<frame label>` → PBM: user on cfg and shard primaries, pbm-agent on
  every mongod member, storage configured from the cfg primary.
- Validation: one mongos; 3 (standard) or 1 (minimum) config members; 3 shards of 3 or 1 members.
  The design edit API refuses `members` for psmdb and takes `options.psmdbSetup`.

**Contracts** — node `role`, `shard`; frame `psmdbSetup` (`standard`|`minimum`, default
`standard`); compose `psmdb`/`mdb-sharded` with `setup=`.

**Decisions**
- Accounts other than admin also on each shard primary — because mongos reads users from the
  config replica set, while direct shard connections (PMM, per-shard views) authenticate on the
  shard (`mcaShardedAccountHosts`).
- The SCRAM setParameter also on mongos — because a router that does not advertise SCRAM-SHA-256
  refuses SCRAM-SHA-256-only accounts.

**Check** — `compose_test.go` `TestComposeShardedMongoTopology`; `mclusteradmin_test.go`
`TestMCAAccountsReachEveryShard`.

### Vector search

**Build**
- Frame option `vectorSearch` on psmrs/psmdb: one mongot (Percona Search for MongoDB) per
  data-bearing replica set, on its first member by label; none on config servers. psmrs: every
  member points at it; psmdb: each shard's members at their shard's mongot, mongos at shard 0's.
- mongod/mongos setParameter (merged with MCA's), written before the first start: `mongotHost` and
  `searchIndexManagementHostAndPort` = `<fqdn>:27028`,
  `skipAuthenticationToSearchIndexManagementServer: false`, `skipAuthenticationToMongot: false`,
  `searchTLSMode: disabled`, `useGrpcForSearch: true`.
- Account `mongot` with `searchCoordinator@admin` on the RS primary (sharded: cfg and every shard
  primary); password kept across redeploys (`genSecret("Mongot")`).
- Install `percona-search-mongodb` from percona-release `ps4m`; `/etc/mongot/mongot.yml`
  (`syncSource.replicaSet.hostAndPort` = RS members, scramAuth user `mongot`, passwordFile
  `/etc/mongot/secrets/passwordFile`, authSource admin; sharded adds `syncSource.router`; storage
  `/var/lib/mongot`; grpc 0.0.0.0:27028 without TLS; metrics 0.0.0.0:9946; health 0.0.0.0:8080; log
  `/var/log/mongot/mongot.log`) and the password file (0400); ownership mongod, restorecon,
  enable and restart `mongot`, wait up to 180 s for `GET :8080/health` containing SERVING; then
  `mongoProbeSearch` runs `listSearchIndexes` through mongod (best-effort log, 30 s).
- Failure is fatal to the frame.
- `mongoSearchIssues`: `psmdbMajor` ≥ 8.3; OS Oracle Linux 8/9, Ubuntu 22.04/24.04 or Debian 12;
  refused under `community`.
- Ports 27028, 8080, 9946 join the hosting member's `ports`; config `vectorSearch`, `searchHost`,
  `mongotHere`.

**Decisions**
- One mongot per replica set on the first member — matching the Percona Operator's layout (at most
  one per replica set).
- Parameters at design time — because mongod reads `mongotHost` and
  `searchIndexManagementHostAndPort` only at startup.
- mongot listens on 0.0.0.0 — because the other members reach it over the stack network.
- Unsupported OS refused at validation — because mongot is a ~290 MB install that would fail late.

**Pitfalls**
- mongot crash-loops until its user exists: create the user first.
- mongot refuses a password file others can read (chmod 400).

**Check** — deploy a psmrs 8.3 frame with `vectorSearch` and find "mongot SERVING" and "search
index API reachable through mongod" in the deploy log.

### PBM backups

**Build**
- `percona-backup-mongodb` (repo `pbm`) on every psmrs/psmdb member at deploy, then `systemctl
  disable pbm-agent`.
- With `enablePBM` and a SeaweedFS node: wait for its bucket (`waitSeaweedBucket`) → `pbm` user
  (role `pbmAnyAction` = anyAction on anyResource, plus readWrite, backup, clusterMonitor, restore
  @admin) on the primaries → pbm-agent EnvironmentFile (`/etc/sysconfig/pbm-agent` RHEL,
  `/etc/default/pbm-agent` Debian) with
  `PBM_MONGODB_URI=mongodb://pbm:<urlenc>@localhost:27017/?authSource=admin`, enable and restart on
  every mongod member (never mongos) → `/etc/pbm-storage.yaml` (type s3, region, endpointUrl =
  SeaweedFS internal endpoint, forcePathStyle true, insecureSkipTLSVerify with S3 TLS, bucket,
  prefix `pbm/<sanitized frame label>`, credentials) and `pbm config --file` from one member (cfg
  primary / RS first member) after waiting up to 20 s for `pbm status`. Best effort.
- On-demand backup: a running config member (else any running mongod member) runs `pbm backup
  --wait`; notifies `backup.done`.
- Backup status runs `pbm list --out=json`. Config `backupRepo` = "PBM → SeaweedFS S3".
- `pbmFrameIssues`/`seaweedBucketIssues`: a SeaweedFS node in the design and a bucket that node
  creates.

**Contracts** — fields `enablePBM`, `seaweedfsNodeId`, `seaweedfsBucket`; relation `backup`;
`POST /api/stacks/{id}/frames/{fid}/pbm/backup`; `GET …/frames/{fid}/backup-status`; secrets
`pbmUser`, `pbmPassword`.

**Decisions**
- Package on every member regardless of `enablePBM` — so backups can be turned on without a
  reinstall.
- pbm-agent disabled until configured — because the package enables it and it fails every start
  without its config.
- Prefix per cluster — because several clusters can share one bucket.
- `forcePathStyle` — because SeaweedFS needs path-style addressing.

**Check** — deploy psmrs with `enablePBM`, POST `pbm/backup`, find the object under
`pbm/<cluster>/` in the SeaweedFS Buckets tab.

### MClusterAdmin

**Build**
- Node `mclusteradmin`: pulls `ghcr.io/przemekmalkowski/mclusteradmin:0.3.7` for linux/amd64, waits
  for the Intranet, runs it with `--tcp_port 8787` (+ `--view-only` with `viewOnly`), publishes 8787
  on an auto host port reused across redeploys, no TLS. Config: image, version, hostname, fqdn,
  httpPort, viewOnly. Secrets `madmin`/`madmin-ro` and passwords. It draws no association lines;
  the URI is typed into its own UI.
- A MongoDB with `mcaCredentials` creates `madmin` (clusterMonitor, clusterManager, hostManager,
  dbAdminAnyDatabase, readAnyDatabase, userAdminAnyDatabase @admin, read@local) and `madmin-ro`
  (clusterMonitor, readAnyDatabase, read@local), both `mechanisms: ["SCRAM-SHA-256"]`,
  create-or-update (`mcaUserJS`), best effort. Passwords from the stack's single MClusterAdmin
  node's `mcaAdminPassword`/`mcaReadonlyPassword`; zero or several panels → `MCLUSTERADMIN_PASSWORD`
  / `MCLUSTERADMIN_RO_PASSWORD` (`mcaPasswordsFor`). The MongoDB also gets `setParameter:
  authenticationMechanisms: SCRAM-SHA-1,SCRAM-SHA-256` unless an OIDC or directory block carries
  one.

**Contracts** — compose kind `mclusteradmin` (scalar `viewOnly`), `mca=true` on psm/psmrs/psmdb/mdb*;
fields `mcaAdminPassword`, `mcaReadonlyPassword`, `viewOnly`, `mcaCredentials`.

**Decisions**
- amd64 pinned — because upstream publishes only amd64.
- No TLS — because the panel is reached on the published host port and the host browser does not
  trust the Intranet CA.
- Accounts pinned to SCRAM-SHA-256 — because that is what the panel negotiates; an account with
  only the other mechanism fails with what looks like a wrong password.
- Several panels fall back to the default passwords — because nothing says which panel a database
  belongs to.

**Check** — `mclusteradmin_test.go` (`TestMCARolesAreTheDocumentedSets`, `TestMCAUserJSIsIdempotent`,
`TestMCASecretsOnlyWhenAskedFor`, `TestComposeMClusterAdminDrawsNoLine`,
`TestComposeRefusesMCAOnANonMongoKind`, `TestMCAWritesTheSCRAMMechanismIntoTheConfig`,
`TestMCAPasswordsComeFromThePanelNode`, `TestMCAAccountsReachEveryShard`).

### MongoDB cluster operations and joins

Topology kind `mongo` for psmrs and psmdb. On a sharded frame each replica set is its own group
(`mongoGroup`: config members → `cfg`, shard members → `rs<shard>`); mongos is refused.

**Build**
- Switchover (`switchMongo`): read `replSetGetConfig` on the primary and refuse a candidate with
  priority 0 or hidden; `replSetFreeze 120` on every other member (arbiters skipped), unfrozen
  (`replSetFreeze 0`) in a defer; `replSetStepDown 60` with `secondaryCatchUpPeriodSecs 30` on the
  primary (a dropped connection is success); wait up to 90 s for the candidate to report itself
  primary.
- Rebuild (`rebuildMongo`): read dbPath from `/etc/mongod.conf` (default `/var/lib/mongo`), refuse
  `/`, `/etc*`, `/usr*`, `/var`; stop mongod, empty dbPath, start; initial sync from the set; wait
  for role secondary (30 min).
- Rolling restart: replicas first, optional switchover, primary last. Drill `kill-primary`: the set
  elects a new primary.
- Database users (`accountsOn`, MongoDB branch): `usersInfo {forAllDBs: true}` with
  `showCredentials`, keyed `<db>.<user>`, roles `role@db`. Create = `createUser` with `writeConcern
  {w: "majority"}` and, for every database, `readAnyDatabase` / `readWriteAnyDatabase` / `root` on
  admin, or for one database `read` / `readWrite` / `dbOwner`; password `updateUser`; drop
  `dropUser`. Internal: `pbm*`, `pmm`. Not offered on sharded frames.
- Configuration compare: `getParameter: "*"` on every member except mongos.
- Join (`joinMongoRSFrame`, psmrs only): needs a built member holding the keyFile (else every
  joiner fails with that reason); joiners reuse its secrets (admin password re-read from
  `MONGODB_ADMIN_PASSWORD`) and its search host. Per joiner: `mongoPrepareNode`, reconcile DNS,
  find the primary by live probe, `mongoAddMember` on it (`replSetReconfig` with the next `_id` and
  the config version + 1; a host already present is success), wait for initial sync to secondary
  (60 min), PMM, pbm-agent with `enablePBM`, Running.

**Decisions**
- Freeze the other members — so the candidate is the only member that can win the election.
- `secondaryCatchUpPeriodSecs` — because the primary then steps down only once a secondary has
  caught up, so no acknowledged write is left behind.

## Valkey

Percona Valkey as a standalone node, a sharded cluster, or a primary with replicas watched by
Sentinel.

### Standalone, cluster and Sentinel

**Build**
- Systemd base image (`valkeyNodeOS`, default oraclelinux/9, arch from the installation). Install
  from percona-release `valkey-91` with `pin_install` to `valkeyVersion`: RHEL `percona-valkey
  percona-valkey-bloom percona-valkey-json percona-valkey-search percona-valkey-ldap`; Debian
  `percona-valkey-server …-bloom …-json …-search …-tools …-sentinel`.
- Data `/var/lib/valkey/data` (valkey:valkey 750). Unit: RHEL `valkey@dbcanvas` reading
  `/etc/valkey/dbcanvas.conf`; Debian `valkey-server` reading `/etc/valkey/valkey.conf`.
- `valkey.conf`: optional `loadmodule <ldap .so>` first, port 6379, `bind 0.0.0.0`,
  `protected-mode no`, `supervised systemd`, `requirepass` + `masterauth` = the shared password,
  `dir`, `appendonly yes`; LDAP: `ldap.servers ldap://intranet.<domain>:389`, `auth_mode bind`,
  `bind_dn_prefix uid=`, suffix `,ou=People,<baseDN>`, `search_base`, `search_attribute uid`;
  cluster: `cluster-enabled yes`, `cluster-config-file nodes.conf`, `cluster-node-timeout 5000`;
  Sentinel replica: `replicaof
  <primary> 6379` and `replica-announce-ip <self fqdn>` (the primary announces too).
- Start (`valkeyStartScript`): under amd64 emulation on an arm64 host a drop-in clears
  `MemoryDenyWriteExecute`, `SystemCallFilter`, `SystemCallArchitectures` and sets
  `Restart=always`; enable, restart, check active; wait for an authenticated PING (30 s).
- Password: `VALKEY_PASSWORD`; stored as secret `password`, and PMM's as `pmmUserPassword`.
- LDAP only on Oracle Linux (Debian has no `percona-valkey-ldap`; logged as skipped).
- Cluster frame (`valkeycluster`, `valkeyMode` ""): members by label, parallel start, then
  `valkey-cli --cluster create <fqdn:6379…> --cluster-replicas <valkeyReplicas> --cluster-yes` from
  the first member (skipped if `cluster_state:ok`), wait 40 s for ok. Shape
  (`valkeyClusterShapeIssue`): replicas 0–2, members a multiple of replicas + 1, 3–7 shards, ≤ 9
  nodes.
- Sentinel (`valkeyMode: "sentinel"`): the first member is the primary, the others replicas; Sentinel
  on every member, port 26379, `sentinel monitor <sanitized frame label> <primary fqdn> 6379
  <members/2+1>`, resolve and announce hostnames, announce-ip self, `requirepass` + `sentinel-pass`
  + `auth-pass` = password, down-after 5000, failover-timeout 60000, parallel-syncs 1; conf owned
  valkey:valkey 0640 (RHEL `/etc/valkey/sentinel-dbcanvas.conf`, unit `valkey-sentinel@dbcanvas`;
  Debian `/etc/valkey/sentinel.conf`, `valkey-sentinel`). 3–9 members, no replicas setting.
- PMM (`valkeySetupPMM`, when the PMM node runs): pmm3-client, `pmm-admin config`, ACL user `pmm`
  (`~*` +@read +info +config|get +slowlog +latency) with `PMM_PASSWORD`, `pmm-admin add valkey
  <host> 127.0.0.1:6379 --username=pmm` (+ `--cluster=<frame label>`), retried with
  `--skip-connection-check`. Best effort.
- Valkey VMs run SELinux permissive (`vmSELinuxPermissive`).
- Cluster operations: switchover refused ("this Valkey cluster has no replicas to promote"),
  rebuild and rolling restart refused ("a Valkey cluster node resyncs from its primary by itself");
  configuration compare reads `valkey-cli CONFIG GET *` with `REDISCLI_AUTH`.

**Contracts**
- Types `valkey`, `valkeycluster`; compose kinds `valkey`, `valkey-cluster` (scalar `replicas`),
  `valkey-sentinel`.
- Fields `valkeyVersion`, `valkeyReplicas`, `valkeyMode` (`""`|`sentinel`), `useLdap`,
  `pmmNodeId`, `exportEnabled`, `exportHostPort`, `useProxy`,
  `installRevalSummary` (node, or frame for every member; installed by `reconcileDBFileTools`
  once the server is running, dbfiletools.go).
- Config `valkeyConfig` (image, role standalone|cluster|primary|replica, hostname, fqdn,
  exportPort, useLdap, ldapServers, monitoredBy, useProxy, ports).
- `GET /api/catalog/valkey`; catalogue section `percona_valkey`; env `VALKEY_PASSWORD`,
  `PMM_PASSWORD`.

**Decisions**
- `supervised systemd` — because the packaged unit is Type=notify and otherwise stays
  "activating".
- Data under `/var/lib/valkey` — because Debian's unit sandbox allows writes only there.
- Every member announces its hostname, the first primary included — because an IP gives Sentinel a
  second name for one server, and a later failover can tell it to replicate from itself.
- The emulation drop-in only when emulated — because the package's syscall filter kills the server
  under the translator (SIGSYS).

**Pitfalls**
- Debian splits the CLI tools and Sentinel into their own packages; without them `valkey-cli` and
  Sentinel are missing.
- The ldap module must be loaded before its `ldap.*` directives.
- Sentinel rewrites its conf: it must be owned by valkey.

**Check** — `valkeycluster_test.go` (`TestValkeyClusterShape`, `TestValkeySentinelShape`,
`TestValkeySentinelConf`, `TestValkeySentinelMemberConf`).

## Reaching nodes, node operations and cluster operations

How the app opens connections into stack networks, the per-node actions behind the node menu,
and the shared framework that the database areas' cluster operations run on.

### Reaching nodes

**Build**
- Every connection to an address on a stack network goes through `stackDial(stackID, prefer)`;
  `stackNodeDial(stackID, containerID)` is the per-node form (VM nodes and non-Docker engines are
  dialled directly or through any relay).
- Mode `DBCANVAS_NODE_DIAL`: `direct`, `tunnel`, else auto = direct on Linux, tunnel elsewhere.
  Direct: `net.Dialer{Timeout: 10s}`.
- Tunnel: a non-TTY exec inside a container on the stack network, started with `POST
  /exec/{id}/start` and `Connection: Upgrade, Upgrade: tcp`; Docker's 8-byte stream frames are
  stripped (stdout = connection bytes, stderr ≤ 4 KiB kept for errors). Relay script (bash, env
  `H`, `P`): `exec 3<>"/dev/tcp/$H/$P" || exit 7; printf 'dbcanvas-relay-ok\n' >&2; cat <&3 &
  r=$!; cat >&3; kill "$r"; wait "$r"; exit 0`. Ready when the marker arrives on stderr; stdout
  received earlier is kept as the target's first bytes. Connect bounded by 10 s
  (`relayConnectTimeout`).
- Relay order: `prefer` (the target's own container), the stack's cached relay, then running
  containers of the stack with any id containing "intranet" first. A working relay is cached per
  stack; an error that is not "unusable" (e.g. refused) returns at once.
- Containers without bash (exit 126/127, "executable file not found", exec 404/409) are
  remembered and get the static forwarder: `relaybin/dbcanvas-relay-linux-<arch>.gz` gunzipped and
  copied to `/tmp/.dbcanvas-relay` (0755), run as `/tmp/.dbcanvas-relay host:port`, re-copied once
  when missing. `app/cmd/dbcanvas-relay` dials (10 s, exit 7), prints the same marker and copies
  both ways; `dbcanvas-relay tun …` (Linux) carries a VM's share of a stack network.
- Drivers (`openStackDB`): MySQL via `mysql.RegisterDialContext("dbcanvas-stack-<stack>-<cid>")`;
  pgx via `DialFunc` plus a `LookupFunc` returning the host unchanged; `stackHTTPClient` keeps one
  transport per `<stack>/<container>` (2 idle, 30 s); `dialFunc.DialContext` adapts to the MongoDB
  driver and `http.Transport`. Errors are bash's message after the last `": "`, or "tunnel to
  ADDR: timed out connecting".

**Contracts** — env `DBCANVAS_NODE_DIAL`; embedded `app/relaybin/dbcanvas-relay-linux-{amd64,
arm64}.gz` (`make relaybin`, part of `make dbcanvas`; `CGO_ENABLED=0 -ldflags="-s -w"`, gzip -9);
marker `dbcanvas-relay-ok\n` shared by `relayOK` and the forwarder; path `/tmp/.dbcanvas-relay`.

**Decisions**
- Tunnel through a Docker exec rather than publishing ports or joining the app to stack networks —
  because the exec connects from inside the network, so container IPs, Intranet names and MetalLB
  addresses all work.
- Readiness on stderr — because either side may speak first and stdout must stay pure bytes.
- The Intranet first — because every stack has one and it always has bash.
- `tunnel` can be forced on Linux — so the macOS path is testable.

**Pitfalls**
- bash `/dev/tcp` has no connect timeout; keep the 10 s deadline.
- Target bytes can overtake the ready line; keep them.
- Docker reports a failed exec start on stdout; `relayFailure` falls back to it.
- pgx resolves names on the host by default; stack names resolve only inside the network.
- `CloseWrite` must end the exec's stdin so the relay's writer finishes.

**Check** — nodedial_it_test.go (`TestTunnelReachesAStackNode`, `TestTunnelReachesPostgres`,
`TestTunnelReachesMongoAndValkey`, `TestTunnelThroughForwarder`; need `DOCKER_IT` and
`NODEDIAL_IT_CONTAINER`).

### Node exec API, `dbcanvas exec` and `dbcanvas cp`

**Build**
- `POST /api/stacks/{id}/nodes/{nid}/exec` `{argv[], stdin, timeout, user}` runs one command
  without a TTY (`ExecInput`) → `{exitCode, stdout, stderr, stdoutBase64?, stderrBase64?,
  truncated?, timedOut?, durationMs}`. argv runs unsplit through `/bin/sh -c '<wrapper>' sh <secs>
  argv…`, which wraps it in `bash -lc 'exec "$@"'` when bash exists and in `timeout -k 5 <secs>`
  when available. Timeout default 600 s, max 3600, negative → 400; stdin ≤ 16 MiB (413); each
  stream cut at 16 MiB; non-UTF-8 output returned base64; request deadline = timeout + 30 s (504);
  exec error → 502. `timedOut` = exit 124/137/143 with elapsed ≥ timeout.
- Gate `loadRunningNode`: owned stack, running deployment, engine stamped, container id
  re-resolved by name when it drifted. POST, so a token needs write scope. Runs as the container's
  default user unless `user`.
- `dbcanvas exec STACK NODE [--] CMD [ARG...]` with `--user`, `--timeout`, `-i`, `--json`: raw
  output, exits with the command's status (a timeout with status 0 → 124), `dbcanvas:` lines on
  stderr for truncation and timeout. NODE matches label or id exactly, then label
  case-insensitively; an error lists the labels.
- `dbcanvas cp STACK SRC DST`: exactly one side is `NODE:/abs/path`. From a node: `GET
  …/fs/download?path=` streamed to a file (a gzip answer means a directory → error). To a node:
  regular files, multipart streamed to `POST …/fs/upload` with `dest` = the directory; a DST ending
  in `/` or an existing directory (checked with `test -d`) keeps the local name. Node to node is
  refused.

**Decisions**
- A dedicated exec endpoint — because the console mixes prompt, echo and escapes and has no exit
  status; `timeout` runs inside the container — so a command dies there when the request gives up;
  output capped — because the response is buffered (large files go through `cp`).

**Pitfalls** — 137/143 also come from other kills; count a timeout only when elapsed ≥ timeout.

**Check** — nodeexec_test.go (`TestNodeExecWrapperKeepsArgv`, `TestNodeExecWrapperTimeout`, …);
cmd_table_test.go (`TestExecArguments`, `TestNodePath`, `TestCommandTableMatchesTheDispatcher`).

### Node lifecycle, node menu and SSH tunnel command

**Build**
- `POST /api/stacks/{id}/nodes/{nid}/start|stop|restart` (`handleNodeAction`) on the node's own
  engine; `markNodeAction` before and after (watcher quiet window); start and restart then set
  running, `refreshPublishedPorts`, `restoreNodeResolver`, `reconcileStackDNS`; stop sets stopped.
  A timeline `action` event "<label> started|stopped|restarted" carries the actor; the updated
  deployment is returned.
- Delete is a design edit: the designer removes the node (a member re-lays its frame; the last
  member deletes the frame; edges go) and saves; `cleanupRemovedNodes` tears down every deployed
  node not in the design in the background (`removeNodeResources`: undo Performance Sim
  conditions and Pager Panic faults, remove the container with volumes on every engine of the stack,
  remove PMM and Repository named volumes, delete the row and so its host ports), reconciles DNS
  and notifies `node.removed`. A PSMDB sharded member cannot be deleted alone; deleting always
  asks first.
- Node menu endpoints: Console and Root console (`…/term`, `user=0`; "PMM console" as `pmm`), Pod
  console, Files (`…/fs/*`), Upload files (`…/upload`), Copy docker exec / limactl shell / client
  command / SSH tunnel command (`…/sshforward`), Replication role (`…/switchover`, `…/promote`),
  Rebuild, Rolling restart, Failure drill, Compare configuration (`…/config-drift`), Database
  users (`…/db-users`), Activity, Live details, Stop/Restart/Start, Delete.
- Certificate re-issue contract: `GET|POST /api/stacks/{id}/nodes/{nid}/{kind}/cert` for kind pmm,
  pxc, mysql, pg, mongo, body `{value, unit}` (minutes|hours|days, default 365 days); GET returns
  subject, issuer and dates.
- SSH tunnel command: off unless `SSH_FORWARDING_HOST` = `[user@]host[:port]` (IPv6 bracketed) of
  shell-safe tokens; anything unsafe turns it off. Login: `user@` from the variable, else the owner
  account's username if shell-safe, else `user`. Bind host = `CONTAINER_BIND_IP`, with wildcard or
  unsafe values → `127.0.0.1`. `GET …/sshforward` reads published ports from the engine at request
  time (`ContainerPorts`) → `{enabled, user, host, port, bind, ports[{container, host}], command}`,
  command `ssh -L H:bind:H … user@host -p port`. System settings carry `sshForwarding{enabled, user,
  host, port}`.
- Per-node sizing (`applyVMSize`): `cpus` 1–64, `memoryGb` 1–256, `deviceReadMbps` and
  `deviceWriteMbps` 1–16384, `devicePath` ("" auto); 0 leaves the node unlimited. The VM memory
  budget warning (Lima only) sums this stack's new VMs, other running VMs and (macOS) the Docker VM
  against host memory; unknown host memory → no warning.
- Node versions (`ensureNodeVersions`, from the stack GET in the background): for each running
  node without `serverVersion` (Intranet skipped), probe once per process (retry after 2 min on
  failure) with the type's `--version` command (`nodeVersionScripts`), bash then sh; take the
  first dotted number with build suffix, else the image tag when it is a version; persist
  `serverVersion`.

**Decisions**
- A deploy never reprovisions a stopped node — because its container holds data (`deployBuilt`
  treats running and stopped as built).
- SSH: local port = server host port — so every address the UI shows works through the tunnel;
  ports from the engine — because they differ per type; unsafe values disable — because the line
  is pasted into a shell.
- The I/O rate floor is 1 MB/s — because blk-throttle honours tiny rates and would wedge a
  database.
- Versions are probed lazily at one point — so a node without a recorded version gets one.

**Pitfalls** — k3s nodes are busybox without bash; probe with sh too.

**Check** — deploypreview_test.go `TestStoppedIsNotRebuilt`; sshforward_test.go
(`TestParseSSHForwardingHost`, `TestSSHForwardBindHost`, `TestSSHForwardCommand`, …);
vmbudget_test.go `TestVMBudgetIssue`; nodeversion_test.go (`TestParseVersionBanner`,
`TestImageTagVersion`).

### Web terminals, file manager and uploads

**Build**
- Terminal: `GET /api/stacks/{id}/nodes/{nid}/term` websocket, resolved with `loadShellNode`
  (nodeshell.go) before the upgrade so errors are HTTP. A console needs the container, not the
  node: a `running` node resolves as `loadRunningNode` does; a `pending`, `provisioning` or
  `error` node resolves when the container of its name (`deploymentContainerName`) is running in
  `ListManaged`, whose id is used for the exec and not saved (the provisioner owns the record).
  `shellLessTypes` (stocksim, perfsim, pagerpanic, clustercadet, mclusteradmin; mirrored as
  `NO_SHELL_TYPES` in StackDesigner.jsx) answer 409. `GET /api/stacks/{id}` marks such
  deployments `containerUp` (`markContainersUp`; the running list is cached for 2 s, and Docker is
  asked only when a stack has a node that is not running), which is what the side panel, the node
  menu, the Table view, the terminal's New console list and the Deployment panel's rows offer
  Console on. Browser → node: binary frames are keystrokes, text frames
  `{"type":"resize","cols","rows"}`; node → browser: raw PTY bytes; read limit 1 MiB; TTY exec via
  `HijackExec`, resized by `ResizeExec`. Command `/bin/sh -c 'if command -v bash >/dev/null 2>&1;
  then exec bash -i; else exec /bin/sh -i; fi'`, `TERM=xterm-256color`, optional `?user=`. The pod
  console parameters (`pod`, `namespace`, `container`, `shell`) work only through a K3D server node;
  `nodeShellSpec` is shared with shared-session terminals.
- `TerminalProvider.jsx` sits above the page switch so sessions survive navigation; each session is
  a dock tab, one per node + user + pod unless `fresh`; xterm with the fit addon and the bundled
  monospace font. In a shared session, opening goes through the session's terminal endpoint.
- File manager (nodefs.go; same boundary as the root console): metadata and mutations exec `sh -c`
  scripts with paths as positional arguments or env (`fsExec`); bytes move through the engine's
  archive endpoints, streamed. List: GNU `stat --printf` records `hexmode;size;uid;gid;user;group;
  mtime;perms;%N` NUL-terminated, busybox `stat -c` fallback; directories first; failure → 502 with
  a hint that a shell-less image cannot be browsed. `fsCleanPath` makes paths absolute; mutations
  refuse `/` and empty selections. chmod (octal ≤ 07777 or symbolic, env `MODE`), chown (names or
  ids, env `SPEC`), both with optional `-R`; mkdir `-p`; delete `rm -f`, directories only with
  `recursive`; rename `mv -n`, refusing an existing target. Identities from `/etc/passwd` and
  `/etc/group`. Download: one file raw with Content-Length, a directory or several paths as
  `.tar.gz`. Edit: read through the archive (regular, ≤ 2 MiB, UTF-8 without NUL) → content, size,
  mode, uid, gid, modTime; write a one-entry tar keeping mode and owner, 409 when the mtime changed
  since open. Transfer pipes a source tar into the destination node, across engines.
- Uploads (`POST …/upload`, drop on a card): `dest` ∈ {`/`, `/home`, `/root`, `/tmp`}; each file
  part's field name is its path relative to dest. 8 MiB in memory, the rest on disk; over
  `maxUploadBytes` → 413; paths validated; a tar with intermediate directories (0755) and files
  (0644) streamed into `PutArchiveStream` → `{dest, files, bytes}`. `TMPDIR` is
  `<data dir>/tmp` (0700), emptied at start. `maxUploadBytes` default 4 GiB, clamp 1 MiB–1 TiB.
  The copy's card (`dock/Uploads.jsx`) shows uploading (cancellable), extracting, done.

**Contracts**
- Terminal query `user`, `pod`, `namespace`, `container`, `shell`.
- `/api/stacks/{id}/fs/nodes`; `/api/stacks/{id}/nodes/{nid}/fs/{list, identities, download, read,
  write, upload, mkdir, delete, rename, chmod, chown, transfer}`; body `fsPathsBody{paths,
  recursive, mode, owner, group, path, to}`; `POST …/fs/write {path, content, mode, uid, gid,
  ifModTime}`; `POST …/fs/transfer {paths, toNodeId, toPath}`.
- `POST /api/stacks/{id}/nodes/{nid}/upload`; system setting `maxUploadBytes`.

**Decisions**
- Detect bash with `command -v` before exec — because exec of a missing binary kills the shell.
- Paths never interpolated — because filenames can hold any character; NUL-separated listings —
  because one newline in a name desynchronises a line listing.
- The editor keeps mode and owner — because services check ownership; editor cap 2 MiB, downloads
  streamed and unbounded.
- The relative path rides in the field name — because Go's multipart reader applies
  `filepath.Base` to filenames; parts spill to disk and the tar streams — because the ceiling is
  gibibytes; temp beside the database — because `/tmp` may be a small tmpfs.

**Pitfalls**
- WebSockets are accepted with `InsecureSkipVerify`; authorization is the pre-upgrade check.
- PutArchive to a missing directory gives an opaque error; check `[ -d dest ]` first.
- Copy exactly the header's size after a tar header, or the stream is corrupt.

**Check** — nodefs_test.go (`TestParseFSListReadsStat`, `TestParseFSListSurvivesJunk`,
`TestFSCleanPath`, `TestValidChmodMode`, `TestEditorReadsHeaderMetadata`, …); nodeupload_test.go
(`TestBuildUploadTarKeepsFolderShape`, `TestBuildUploadTarRejectsEscapes`,
`TestPlanUploadEnforcesConfiguredLimit`, `TestSystemSettingsDefaultAndClamp`, …).

### Cluster operations framework

**Build**
- Topology (`groupTopology(st, nid, kinds, refuse, allRunning)`): the node must be in a frame whose
  type maps through `kinds` (else the `refuse` reason); mongos refused; members are the frame's
  nodes of its type (PSMDB: same replica set via `mongoGroup`, mongos excluded); stopped members
  refuse (`allRunning`) or are skipped; fewer than 2 members is refused. Each member carries node,
  deployment, hostname and FQDN (`DOMAIN`, default example.net).
- Kind maps: `switchKinds` mysql/mysqlcerepl → mysql, mariadbrepl → mariadb,
  innodb/mysqlceinnodb → gr, patroni, repmgr, pgstream, psmrs/psmdb → mongo; `noPrimaryKinds` with
  reasons; `rebuildKinds` = switchKinds plus pxc/mariadbgalera → galera (also used by rolling
  restart, drills and database users).
- `probeTopo` runs the Live role probe uncached in parallel; the primary is role primary or
  standalone read-write; two claimants refuse; eligibility = not primary, answering, not arbiter,
  and for replication kinds no replication problems.
- One operation per cluster: `switchLocks["stack:frame"]` shared by switchover, rebuild and
  rolling restart (409 while held). Jobs (`rebuildJob{nodeId, label, from, method, state
  running|done|failed, steps[], error, startedAt, endedAt}`, steps stamped `15:04:05`) live in
  memory and are followed by GET.
- Every operation records a timeline event with the actor and a notification on completion or
  failure; `markNodeAction` keeps the watcher quiet on nodes being worked; `markPlannedSwitch`
  marks role changes as planned; `clearLiveRoles` makes Live show the change at once.
- Switchover: `GET …/switchover` → `{supported, kind, members, primary}` or `{supported:false,
  reason}`; `POST …/promote` takes the lock, re-probes, refuses an ineligible target (409), and
  dispatches per kind (Patroni `patronictl switchover --force --candidate`; repmgr `standby
  switchover --siblings-follow`; MongoDB freeze others, stepDown, wait, unfreeze; GR
  `group_replication_set_as_primary()`; MySQL/MariaDB async freeze writes, wait for replicas,
  promote, re-point others by GTID or coordinates; MariaDB freeze = held `FLUSH TABLES WITH READ
  LOCK` plus killing client connections), 4 min. `recordNewPrimary` edits the raw design (`role`
  only, only when the old primary was marked) and each member's config (`role`, `sourceHost`,
  `readOnly`), also on a partial switch. → `{status, primary, steps}` or `{error, steps}`.
- Rebuild: `GET …/rebuild[?job=1]` → `{job?, plan?{supported, reason, kind, method, from, fromId,
  warning}}`. Plans: Galera SST from a Synced donor (drop grastate.dat); MySQL CLONE when both ends
  are ≥ 8.0.17, else a logical dump with the primary's position; MariaDB dump; GR rejoin with clone
  threshold 1; Patroni `patronictl reinit`; repmgr `standby clone` and register; MongoDB empty
  dbPath. `POST` → 202 `{job}`; job per node; re-marks the node every 30 s; 60 min; notification
  `stack.rebuild`. `rebuildJob.logf` lets a member joining at deploy reuse the same copy.
- Rolling restart: `GET …/rolling-restart` → `{supported, kind, cluster, members, canSwitch, job?}`;
  `POST {switchover}` → 202. Every member must be healthy first. Galera: each member, wait Synced.
  Others: replicas first, each restarted (`restartContainer`) and waited healthy (≤ 15 min:
  answering, no problems, lag ≤ 10 s, expected role), then an optional switchover, then the old
  primary; 90 min; `stack.rolling`.
- Failure drills: `kill-primary` (patroni, mongo, gr; Galera "Kill a member") and
  `stop-replication` (mysql/mariadb replicas); not repmgr. One per stack, in memory; kill stops the
  container without `markNodeAction` so alerts fire. `evalDrill` ticks a checklist on each GET from
  the timeline and live probes (alert on the node, new primary or Synced, "<label> started",
  healthy, no open alert in the frame); `DELETE /api/stacks/{id}/drill` ends it with "Drill
  finished: n of m steps done". Event kind `drill`.
- Database users: `GET …/db-users` → `{kind, primary, members, users[{name, host, db, roles, on[],
  differs[], internal}]}` (credentials compared as the first 8 bytes of a SHA-256; Galera presence
  only; system accounts hidden, internal ones last). `POST {action create|password|drop, name,
  host (default %), password, privilege readonly|readwrite|admin, database}` applies on the primary
  (Galera: a Synced member) and polls ≤ 15 s that every member agrees → `{ok, on, confirmed,
  missing}`. Name `^[A-Za-z][A-Za-z0-9_.-]{0,31}$`, host `^[A-Za-z0-9_.%:-]{1,60}$`, database
  `^[A-Za-z0-9_]{0,64}$`, password ≥ 8 chars without quotes, backslash, backtick or `$`. Not offered
  for sharded psmdb.
- Compare configuration: `GET …/config-drift` asks every member (mongos excluded) for its running
  settings (MySQL globals, `pg_settings`, MongoDB getParameter, Valkey `CONFIG GET`); identity
  settings ignored, hostnames normalised to `<host>`, role-decided settings marked expected.

**Decisions**
- Background operations use their own context and timeout — because a browser navigating away
  must not abandon a switch halfway.
- Proxies (HAProxy, ProxySQL, PgBouncer, MySQL Router) find the new primary themselves, so a
  switchover does not touch them.

**Pitfalls**
- A partial switch must still update the design, or a redeploy rebuilds the old primary.
- MariaDB `read_only` does not stop SUPER accounts; use the global read lock.
- Without `markNodeAction`, restarts, rebuilds and rolling restarts raise down alerts; drills skip
  it on purpose.

**Check** — switchover_test.go (`TestRecordNewPrimary`, `TestMariaDBStrictReadOnly`, …);
drift_test.go (`TestMemberHealthy`, `TestCompareSettings`); dbusers_test.go
(`TestDBUsersValidate`, `TestMergeAccounts`).

## Live state, health, alerts and activity

The Live view samples running nodes on demand; a background watcher samples every deployed stack,
keeps history, opens alerts and feeds the Stacks page. Activity panes show what a database is doing.

### Live view and health probes

**Build**
- `GET /api/stacks/{id}/live` → `{sampledAtSec, nodes{nodeId: liveNode}, lbs?}`, polled only while
  the stack is deployed or deploying (2, 5 or 10 s; overlapping polls skipped; the client turns
  counters into rates and keeps 40 points of CPU and memory).
- `liveNode{state running|stopped|error|unreachable, ip, cpu, mem, net, block I/O, liveIO, role,
  disk}`. Stopped and error deployments report their state; a running one with missing or
  all-zero memory stats, or a role error "is not running", is `unreachable`.
- Stats: one Docker stats call per container of the stack, in parallel; `liveIOScript` adds cgroup
  v2 read/write ops, I/O PSI `some avg10`, swap used/max and host swap (busybox-safe; privileged
  nodes find their cgroup under `docker/$CID` or `system.slice/docker-$CID.scope`). IP from the
  stack network (cached), the Lima VM IP for VM nodes, none for k3d.
- Role and disk for types with an engine (`engineForType`) or Valkey, ≤ 6 in parallel, 6 s each,
  cached per `stack:node:container` (role 4 s, disk 30 s; pruned past 256 entries).
- `liveRole{role primary|replica|secondary|member|arbiter|router|standalone, access rw|ro, state,
  lagSec, replicas, problems[], down, error, load, source, sourceNode, channels[], txn,
  crossCluster}`:
  - MySQL family: one `mysql --force --vertical` batch over exec (`liveMySQLProbe`): read_only,
    wsrep state/size (performance_schema and information_schema), GR self and peers, Binlog Dump
    count, max_connections, INNODB_TRX oldest and lock waits, counters, `SHOW REPLICA STATUS` and
    `SHOW SLAVE STATUS`. Galera → member with problems for a non-Primary component, not Synced or
    fewer members than designed; GR → primary/secondary with non-ONLINE members; channels → replica
    (replicating | broken | n of m); else standalone, or primary with dump threads. Every channel
    is checked whatever the role.
  - PostgreSQL one JSON query (recovery, read-only, senders, lag, WAL receiver, idle slots);
    MongoDB `hello` plus replSetGetStatus health; Valkey `INFO replication` (+ cluster nodes).
  - Load: queries, commits, conns, maxConns, active, `atMs`.
- Post-processing: `detachedReplicas` flags a standalone member of an async frame that has a
  primary ("not replicating: no replication source is configured on this member");
  `resolveSources` maps source hosts to node ids for replication arrows and marks cross-cluster
  primaries. Disk: the first existing data dir, `du -sb` (4 s) and `df -P -B1`.
- K3D frames: `lbs{frameId: [{ip, namespace, name, ports[]}]}` from `kubectl get svc -A` on the
  server (6 s, cached 10 s per `stack:frame:server`, all namespaces, sorted by IP); an unreadable
  frame is omitted. The canvas lists them as "LOADBALANCER ADDRESSES · n in use" under the frame.
  While the stack is deployed or deploying it also polls `…/k8s/pods` per K3D frame (≥ 5 s) and
  draws "DATABASE PODS · n" (`PodStrip`): pods of the frame namespace except operators and
  Succeeded, health from phase and container readiness (`dbPods`); a click opens Kubernetes States;
  a failed poll keeps the last list.
- Error log tail (`GET …/errorlog?lines=`, default 200, max 1000) → `{source, lines[]}`: the file
  the server names (MySQL `@@log_error` under `@@datadir`; PostgreSQL `pg_current_logfile()`),
  else from config (MongoDB `systemLog.path`; Valkey `CONFIG GET logfile`), else `journalctl -u`
  of the first known unit. Shown in Live details.

**Contracts** — `GET /api/stacks/{id}/live`; types `liveNode`, `liveRole`, `liveChannel`,
`liveLoad`, `liveTxn`, `liveDisk`, `liveIO`; `useLiveStates` → `{live, error, lbs}`; layout
constants `POD_HEAD` 24, `POD_ROW` 26, `POD_W` 150.

**Decisions**
- Roles come from the engines, never the design — because a failover makes the design wrong.
- Stats per stack, not the host-wide sampler — so a stack's poll does not pay for every container.
- LoadBalancer addresses cached 10 s — because Live polls every few seconds and addresses change
  only when a Service is created or deleted. Pods are never cached — because names change.

**Pitfalls**
- The 9.x mysql client refuses `\G` from a pipe; end with `;` and use `--vertical`.
- MariaDB 11 `read_only` has OFF/ON/NO_LOCK/NO_LOCK_NO_ADMIN; anything but OFF is read-only.
- Docker returns zeros for a stopped container; zero memory usage and limit means unreachable.
- Annotate a copy of a cached role, never the shared struct.

**Check** — livestate_test.go (`TestVerticalFields`, `TestParseLiveIO`); livehealth_test.go
(`TestMySQLReplicaBroken`, `TestGaleraLostMember`, `TestPGReplicaNotStreaming`,
`TestMongoDeletedMemberStillInConfig`, `TestValkeyClusterFailedNode`,
`TestMariaDBReadOnlyWord`, `TestDetachedReplica`, `TestCrossClusterPrimary`, …);
livek3dlb_test.go (`TestLiveLBsFromServices`, `TestIPLess`); `make smoke` (`dbPods`, `PodStrip`).

### Watcher: history, timeline, alerts

**Build**
- `startLiveWatch`: every `liveWatchSeconds` (default 30, clamp 15–600, 0 = off, re-read each
  pass) runs `watchPass` over every deployed stack (≤ 3 at once, 45 s each) with `liveSnapshot`,
  then `watchDeadlocks`. Every 10 min it prunes samples over 24 h, events over 14 days, alerts of
  stacks not deployed, and rows of deleted stacks.
- Per node per pass: a sample row (rates from the previous pass; QPS/TPS from load counters by
  their own times), role-change events (only between two engine-given roles), and conditions with
  hysteresis (open/close streaks): down (error, 1/1: deployment error, unreachable, database down;
  never for a user-stopped node or within 2 min of a DBCanvas start/stop/restart,
  `nodeActionWindow`); replication (2/2); lag > LagSec (2/2); disk > DiskPct (1/2, error above
  95%); cpu, mem, conns ≥ their percentages (2/2); oldest transaction > TrxSec (2/2); lock wait >
  LockWaitSec (1/2). A changed open alert is updated in place; alerts of gone nodes or disabled
  rules close.
- Primary moves per frame: the first pass only learns; within 5 min of `markPlannedSwitch` →
  `switchover` event, else a `failover` warning and `live.failover` notification. After a restart
  the watcher seeds roles from samples of the last 10 min, so a failover across the restart is
  seen.
- Alerts open and close as `alert`/`resolved` events ("lasted …") and, with Notify, `live.alert`
  and `live.resolved` notifications.
- Rules `alertRules{down, replication, failover, lagSec, diskPct, cpuPct, memPct, connPct, trxSec,
  lockWaitSec, deadlock, notify}`, defaults true/true/true/30/85/90/90/90/600/30/true/true; ≤ 0 =
  off; clamps lag 1–86400, disk 10–99, cpu 10–1000, mem and conn 10–100, trx 10–86400, lock wait
  1–86400.
- Deadlocks: MySQL `SHOW ENGINE INNODB STATUS` latest deadlock unless equal to the last recorded;
  PostgreSQL a rise in `pg_stat_database.deadlocks` → parse the current log's last 256 KiB
  (`pg_read_file`) or record a count; event `deadlock` with JSON detail, `live.deadlock`.
- `recordStackEvent(stack, node, kind, severity, title, detail, actor)` is the audit of operational
  actions (lifecycle, switchover, rebuild, rolling restart, drills, users, kill session, deep
  instrumentation, lifetime, deploy). Deploy events: "Deployment started", then
  `reportDeployOutcome` polls every 5 s (≤ 3 h) until no node is pending, provisioning or
  configuring and writes one `deploy` event ("Deployment complete", "<name>: n nodes running[, m
  stopped]."; or "Deployment failed" with the failed labels) with `stack.deployed` or
  `stack.deployfailed`; silent when the stack was redeployed or destroyed meanwhile.
- `watchFix` names a remedy per alert kind (down → restart, replication → rebuild, lag/disk/conns
  → inspect).
- UI `StackHistory.jsx`: a Health button with an open-alert badge; tabs Alerts, Timeline, Trends
  (one chart per metric, a line per node, first eight; 1 h, 6 h, 24 h), Rules; polled at the
  watcher interval (≥ 15 s).

**Contracts**
- Tables `live_samples(stack_id, node_id, at, state, role, access, cpu, mem, fs_pct, lag, qps,
  tps, conns, max_conns, read_iops, write_iops, net_in, net_out, problems)`, `live_events(id,
  stack_id, node_id, at, kind role|failover|switchover|alert|resolved|action|deadlock|drill|deploy,
  severity info|success|warning|error, title, detail, actor)`, `live_alerts(stack_id, node_id,
  kind, opened_at, severity, title, detail)` keyed by stack, node, kind, `stack_alert_rules(stack_id,
  rules_json)`.
- `GET /api/stacks/{id}/history?minutes=(60, ≤ 1440)&events=all` → `{intervalSec, minutes,
  samples{node:[rows]}, events, alerts}`; `GET /api/stacks/{id}/alerts` → `{alerts, rules,
  intervalSec}`; `PUT /api/stacks/{id}/alert-rules`; `GET /api/alerts/summary` →
  `{stacks{id:{severity:count}}}`; `GET /api/stacks/{id}/nodes/{nid}/deadlocks` (last 50).
- System setting `liveWatchSeconds`; notification types `live.alert`, `live.resolved`,
  `live.failover`, `live.deadlock`, `stack.deployed`, `stack.deployfailed`, `stack.switchover`,
  `switchover.done`, `switchover.failed`, `stack.rebuild`, `stack.rolling`, `node.removed`.

**Decisions**
- CPU and memory alerts are judged only by the watcher — so the bell and the Health badge agree.
- A user-stopped node raises nothing — because stopping is a decision, not a failure.
- Two-sample hysteresis for most kinds — because one bad sample should not notify.

**Pitfalls**
- Without `markPlannedSwitch`, a switchover reads as an unplanned failover.
- InnoDB keeps only its latest deadlock; dedupe against the last recorded one.

**Check** — livewatch_test.go (`TestWatchAlertHysteresis`,
`TestWatchDownOpensAtOnceAndUserStopIsNot`, `TestWatchUnplannedFailover`,
`TestWatchFailoverAcrossRestart`, `TestWatchCPUAlertIsTheBellsAlert`, `TestAlertRulesNormalize`,
…); activity_test.go (`TestParseDeadlock`, `TestParsePGDeadlocks`).

### Stacks page data

**Build** — `GET /api/stacks/overview` (stacks the caller's token may see) → `{stacks{id:{load[],
alerts[]}}, host{cpuPct, memUsed, memTotal, diskUsed, diskTotal}, minutes:60}`. Load = the stack's
summed watcher CPU over the last hour in 30 buckets (max per bucket; gaps repeat the previous
value; leading empty buckets omitted). Alerts newest first. Host: running containers' CPU over the
Docker host's CPUs and memory against its memory (`sampleStats`, `HostResources`), plus the data
folder's disk (`statfs`). It starts no probes.

**Check** — stacksoverview_test.go (`TestLoadSeries`, `TestStacksOverviewEndpoint`).

### Stack passwords

**Build**
- Every account of one stack in one list (stackpasswords.go): the stack page's Passwords panel
  (`StackPasswords.jsx`) and `dbcanvas passwords STACK [NODE] [--all]`.
- Ordinary nodes (stackpasswords_nodes.go) come from `Deployment.Secrets`: what the node was built with,
  whatever the settings say now. What an older deployment did not record is worked out as the provisioner
  did, and says so.
- Kubernetes clusters (stackpasswords_k8s.go) are asked one request each, reading the operators' Secrets
  live; nothing read is stored.
- Each account has what it is for, a sign-in command that asks for the password, or a link. Accounts only
  DBCanvas or an operator uses are `internal` and shown with "all".

**Contracts** — `GET /api/stacks/{id}/passwords`, `GET /api/stacks/{id}/passwords/clusters/{fid}` →
`{groups[{type, nodeIds, nodes, frameId, state, note, accounts[{user, password, use, internal, initial,
from, command, link}]}]}`.

**Decisions**
- A cluster is a request of its own — because one that is slow or stopped must not hold up the rest.
- Kubernetes passwords are never kept — because operators change them, and a copy goes stale unnoticed.

**Pitfalls**
- No key above `password` in the answer may name a credential: `scrubJSON` would mask everything below it
  for guests.
- kubectl's output holds passwords on its error path too; never log or answer its text.
- A new node type or a new secret of one needs its accounts here.

**Check** — stackpasswords_nodes_test.go (`TestStackNodePasswordsKnowsEveryNodeType`,
`TestStackNodePasswordsCoversEverySecret`, `TestStackNodePasswordsHiddenFromGuests`, …);
stackpasswords_k8s_test.go (`TestStackClusterPasswordsPerOperator`,
`TestStackClusterPasswordsFailuresKeepSecretsOut`, …); smoke 'passwords: what a search lists, the copied
text, the terminal command'.

### Activity and deep instrumentation

**Build**
- `GET /api/stacks/{id}/nodes/{nid}/activity?with=digests,resources,deadlock` (15 s) →
  `actSnapshot` (sessions, waits as a blocking tree including metadata locks, open transactions,
  DDL in flight with progress and queue, deadlock, digests, per-session resources, notes, `at`,
  `costMs`, `deep`). One exec per request: MySQL family a JSON-producing SQL batch through the
  client (`-N --raw -B --force`); PostgreSQL one JSON query (plus pg_stat_statements digests, or a
  note when absent); MongoDB `currentOp`; ProxySQL `stats_mysql_processlist` (with digests and
  backends linked to nodes); PgBouncer `SHOW` through its admin console. Lock queries read waits
  only. Per-session resources come from `/proc` of the server thread (MySQL `THREAD_OS_ID`,
  MariaDB TID) or backend process.
- `POST …/activity/kill {session, mode query|connection}`: MySQL `KILL [QUERY]`, PostgreSQL
  `pg_cancel_backend`/`pg_terminate_backend`, MongoDB `killOp`, ProxySQL `KILL CONNECTION`; a
  timeline warning event.
- `POST …/activity/explain {session}`: `EXPLAIN FOR CONNECTION`, MariaDB `SHOW EXPLAIN`,
  PostgreSQL plain `EXPLAIN` of the text (never ANALYZE).
- `POST …/activity/deep {minutes 0–60}` (MySQL family): turns on only the performance_schema
  consumers (`events_stages_current`, `events_waits_current`, `events_transactions_current`) and
  instruments (`stage/%`, `wait/io/socket/%`, `transaction`) that were off, records exactly what
  changed and the end time in app setting `deep:<stack>:<node>`; a reverter loop (30 s, also at
  start) restores them when time is up; 0 turns it off now. Timeline events for on and off.
- UI: "Activity…" on database and proxy nodes (`ACTIVITY_TYPES`, not arbiters).

**Decisions** — deep instrumentation is time-boxed and reverts only what it changed — because it
costs a busy server and must not survive an app restart.

**Check** — activity_test.go (`TestMDLQueue`, `TestIsDDL`, `TestPgBouncerActivity`,
`TestTxnFrom`, `TestLockedKey`).

## Shared sessions

The owner invites guests by link into a live session on the workspace: guests watch, chat, draw,
and drive when given control; the host can record.

### Access, links and guests

**Build**
- Off unless the admin sets `allowGuestSessions`; `maxGuestMinutes` 5–120 (default and ceiling
  120); a session lasts 5–max minutes (default 60, or max if lower). Turning sessions off ends
  every live one (`revoked`).
- A guest is not an account. A guest request runs as the host (`store.Owner()`) with scope read
  while watching and write while driving, like an API token; `guestPrincipal{guestId, sessionId,
  name, email, avatar, hideSecrets, driving}` rides on the principal. Guest mode is explicit per
  request: header `X-DBCanvas-Guest` (sockets `?guest=1`) plus cookie `dbcanvas_guest`.
  `guestAuth` maps the cookie hash to an admitted guest of a live session; every failure is the
  same 401.
- `guestForbidden` (403 whatever the scope): admin routes, `NoToken` routes, users and tokens,
  notifications, auth and preference writes, share management not marked `GuestOK`. `guestNeed`:
  GET needs read, others write; any websocket outside the share group (node terminal, debugger,
  gdb) needs write. Watching guests get 403 "you are watching…".
- Every guest write outside the share group writes a `share_actions` row (status 0, completed
  after) and an `action` chat line before it runs.
- Hide secrets (per session): JSON GET responses to guests mask (`••••••••`) every string under
  keys containing password, passwd, secret, privatekey/private_key, accesskey/access_key,
  apikey/api_key or token; a guest's `PUT /api/stacks/{id}` has masks replaced by stored values
  (arrays of objects matched by `id`). Node passwords never reach a guest.
- Links: 32 random bytes base64url, only the SHA-256 stored, shown once; base `PUBLIC_URL` or the
  host browser's origin; path `/join/<token>`. A new link invalidates the old one for anyone not
  already in.
- Join: `GET /api/join/{token}` → `{hostName, hostAvatar, stackName, expiresAt, guest?, isHost?}`
  (unknown, ended and expired all 404). `POST /api/join/{token} {name ≤ 80, email ≤ 254, avatar}`,
  10 joins per minute per address (429); a browser already waiting or admitted gets its row back;
  a guest who left, was removed or denied cannot return on that link. The lobby entry sets the
  cookie (HttpOnly, SameSite=Strict, Secure on TLS, expiring with the session) and notifies
  `share.lobby`. `GET …/status` (waiting | admitted | denied | removed | left | ended);
  `POST …/leave`.
- Add time: `POST /api/share/sessions/{sid}/extend {minutes}` by the host; the time left is never more
  than `maxGuestMinutes`, more is cut to that, and a session that already has it is refused.
- Host only: admit or deny (waiting), remove (drops sockets and control), mute, draw on/off per
  guest and for all, give or take control `{to: guestId|"host"}`, mirror on/off, end, new link,
  transcript, recordings.

**Contracts**
- Routes under `/api/stacks/{id}/share`, `/api/share/sessions…`, `/api/share/recordings…`,
  `/api/join/{token}…`; only `ws`, `terms`, `terms/{tid}`, `terms/{tid}/ws` and `/api/join/*` are
  `GuestOK`; create and new link are `NoToken`.
- Tables `share_sessions(id, stack_id, token_hash, hide_secrets, mirror, draw, created_at,
  expires_at, ended_at, ended_reason)`, `share_guests(… state waiting|admitted|denied|removed|left,
  muted, draw_off, remote_addr, invite_hash, avatar, cookie_hash …)`, `share_messages(kind
  chat|join|leave|lobby|link|control|action|expiry-warning|end|…)`, `share_actions`,
  `share_recordings(… state recording|processing|ready, purge_at, transcript)`; cascade on session
  delete, recordings `ON DELETE SET NULL`.
- System settings `allowGuestSessions`, `maxGuestMinutes`, `sessionRetentionDays`,
  `recordingRetentionDays`; env `PUBLIC_URL`; cookie `dbcanvas_guest`; header `X-DBCanvas-Guest`.

**Decisions**
- Guests act as the host with a narrowed scope — so every handler and ownership check serves them
  unchanged.
- An explicit guest header per request — because a cookie alone would turn a colleague sharing the
  browser into a guest everywhere.
- Hide secrets is a courtesy, not a wall: a driving guest can open a shell; it guarantees values
  never reach a guest through the API and a mask never overwrites a real value.

**Pitfalls**
- A watcher must be able to Leave: public join routes need no scope even with the guest header.
- Expiry is the server's clock, not the browser's.

### Hub: chat, control, mirror, drawing

**Build**
- One in-memory hub per session (`sharehub.go`), websocket `GET /api/share/sessions/{sid}/ws`
  (host by cookie, or an admitted guest). Hello: `{you, session, history (last 200), follow,
  terms, browsers, marks}`; pings every 25 s; read limit 16 MiB + 4 KiB.
- Messages in: `chat` (≤ 2000 chars, guests 1/s, muted refused, stored), `follow` (driver, ≤ 16
  KiB, last kept for late arrivals), `cursor` (driver, ≤ 1 KiB, ≥ 50 ms apart), `invalidate`
  (driver, ≤ 4 KiB), `browser-open|nav|close` (shared browser windows, ≤ 16; open by driver or
  host), `draw|draw-erase|draw-clear`, `mirror`, `mirror-resync`, `control-request`,
  `control-release`, `control-take` (host). Out: `message`, `presence`, `follow`, `cursor`,
  `terminal-open`, `end`, `error`, ….
- Control: `controller` (0 = host). A driver whose last browser disconnects keeps control 30 s
  (`shareDriverGrace`). Expiry warnings at 10 and 2 min; the hub ends the session at expiry; a
  reaper (every minute) ends hub-less expired sessions, purges ended sessions past
  `sessionRetentionDays` hourly (default 90, 0 = forever, max 3650), and runs recording upkeep.
- Mirror: the driver's browser records its page with rrweb (`session/Mirror.jsx`, blocking
  host-only pages and masking secrets when Hide secrets is on); the hub relays only the driver's
  batches (≤ 16 MiB) and keeps nothing; late viewers ask for a resync (sent to the driver at most
  once a second); viewers replay read-only (`session/Mirror.jsx`).
- Drawing: marks in hub memory; `pen` (≤ 4000 points, width ≤ 0.05) or `text` (≤ 500 chars, size
  ≤ 0.2), coordinates as fractions of the frame (−0.05..1.05), 8 colours, ≤ 1000 marks, ≤ 96 KiB
  per message, `by` set by the hub. The host always draws; guests when session `draw` is on and
  their `draw_off` is off. Erase own marks (host any); clear own, `{all:true}` host only.
- Transcripts: chat, events and guest actions; `GET …/transcript` (text or `?format=json`);
  `GET /api/stacks/{id}/share/transcripts` lists sessions filed on a stack.

**Pitfalls** — retention 0 must survive a partial settings save (`present` map in syssettings.go).

### Shared terminals and recordings

**Build**
- `POST /api/share/sessions/{sid}/terms {stackId, nodeId, title, user, namespace, pod, container,
  shell, owner}` (the driver, or the host at any time) resolves the node with `loadRunningNode` and
  `nodeShellSpec`; one exec, many viewers; 256 KiB scrollback replayed to new viewers; slow viewers
  are cut; keystrokes and resize accepted only from the current driver, checked per message.
  `DELETE …/terms/{tid}` driver only; `GET …/terms/{tid}/ws` to watch.
- Recording (host only): `POST …/recordings {mime video/webm|video/mp4}` (finishes any previous)
  creates `<data dir>/recordings/session-<id>-<ts>-<rand>.<ext>` (0600) and a row with purge date
  = start + `recordingRetentionDays` (default 30, 1–3650). `POST
  /api/share/recordings/{rid}/chunks?seq=N` appends in order (a taken seq is acknowledged and
  dropped; a gap → 409 with `next`); chunk ≤ 64 MiB, recording ≤ 8 GiB. `…/finish {durationMs}`
  (or 3 min without chunks, or session end) → processing → ready; WebM duration patched into the
  header (`webmSetDuration`), clamped to the chunk arrival span; zero chunks → deleted; the
  transcript is sealed into the row at finish and again before the session's records are purged.
  List, file (`?inline=1`), transcript, `PUT {title, purgeAt}` (future date), delete. Upkeep
  finishes stale recordings, completes rows stuck in processing after a restart, deletes due ones,
  and hourly removes orphan files older than 1 h.

**Decisions** — the recording is the host's own tab captured in their browser — because that
picture already holds workspace, mirror, drawings and chat; nothing is composed server-side.

**Pitfalls** — moving control must move the keyboard: check the driver on every terminal message,
not once at connect.

**Check** — share_test.go (`TestGuestNeedsTheHostsAdmit`, `TestWatcherReadsButNeverWrites`,
`TestDriverWritesAndIsAudited`, `TestSomeThingsNoGuestReaches`, `TestExpiryIsTheServersClock`,
`TestHiddenSecretsNeverReachAGuest`, `TestHostAddsTime`, `TestAWatcherCanLeave`,
`TestADriverWhoDropsLosesControlAfterTheGrace`, `TestRetentionSettingSurvivesAPartialSave`, …);
sharedraw_test.go (`TestOnlyTheHostErasesOthers`, …); sharemirror_test.go
(`TestOnlyTheDriversScreenIsMirrored`, …); sharerecord_test.go (`TestWebMDurationIsWritten`,
`TestARecordingArrivesInOrder`, `TestAnAbandonedRecordingIsFinished`, `TestOrphanFilesAreSwept`,
…).

## Linux Client and All in One

Two general-purpose node types: the Linux Client, a jump box with client tools, and the All in
One node, one container running many database instances side by side.

### Linux Client

**Build**
- Node type `linuxclient`: a bare privileged host on any OS image of the catalogue
  (`dbcanvas-systemd:<os>-<ver>-<arch>-<release>`), on Intranet DNS and CA trust, with no product
  and no PMM (`provisionLinuxClient`). Hostname from the label (UI defaults `linuxclient1`, …).
- Deploy order: wait for the Intranet → create → wait for systemd → `trustIntranetCA` →
  `ensureDNFIPv4` → `useRepository` → optional package proxy → Kubernetes tools → DB clients →
  file tools → Big Hole → gdb → running → `reconcileStackDNS`. Every optional install is
  best-effort (logged, never fatal), and recorded versions are read back from the binaries
  (`lcToolVersion`, `lcFileToolVersion`).
- DB clients (linuxclient_db.go), each its own step, repos enabled with `percona-release enable`:
  `mysql` (`percona-server-client`) and `mysqlsh` (`percona-mysql-shell`) from `ps-80`,
  `ps-84-lts` or `ps-97-lts` (a series `setup` cannot handle is enabled by hand); `mongosh` from
  `psmdb-80` (`psmdb-70` on CentOS 7); `psql` from `ppg-NN` (`percona-postgresqlNN` on EL with
  `/etc/profile.d/percona-psql.sh` adding it to PATH; `percona-postgresql-client-NN` on
  Debian/Ubuntu); `pcsm` (`percona-clustersync-mongodb`). Defaults MySQL 8.4 (CentOS 7: 8.0), psql
  17 (CentOS 7: 13). Series: Debian 13 → 8.4/9.7; CentOS 7 → 8.0, psql 13, no ClusterSync; others →
  8.0/8.4/9.7 and psql 13–19 (`lcMySQLSeries`, `lcPsqlSeries`, `lcClusterSyncOn`). Oracle Linux 8
  disables the AppStream mysql/postgresql modules first.
- Kubernetes tools (linuxclient_k8s.go): kubectl = the first K3D frame's k3s tag
  (`v1.36.4-k3s1` → `v1.36.4`) or the first Kubeadm frame's version, in design order, else the k3s
  catalogue's newest (`lcKubectlVersion`), checksum-verified from `dl.k8s.io`; Helm via
  `get-helm-3`; cmctl and cfssl/cfssljson latest releases, checksum-verified.
- Offline file tools (linuxclient_files.go, scripts shared with dbfiletools.go): `innodump`,
  `binlogsum`, `gcache-inspector` static tarballs from the latest GitHub release (asset chosen from
  `checksums.txt`); `mydumper`/`myloader` per-OS packages checked against the GitHub API digest
  (installed unchecked, logged, when the API does not answer); `reval-summary`, one bash script
  with no release assets, fetched from the latest release's tag on raw.githubusercontent.com and
  installed if it has a bash shebang and passes `bash -n` (`lcFileToolsScriptBody`).
- gdb (`gdbEnabled`, `gdbCoreDir`, `gdbLibDir`, `gdbProduct` ps|pxc, `gdbMajor`, `gdbVersion`)
  installs gdb and mounts core and library folders for core-dump analysis
  (`linuxClientInstallGDB`, gdbcore.go); bind sources are probed before create.
- Kubeconfig on request (linuxclient_kubeconfig.go): GET lists the stack's K3D and Kubeadm frames
  (`k8sFrameAndServer`; context = `sanitizeName(frame label)`) and the contexts in
  `/root/.kube/config`. POST `{context?}` fetches each running cluster's admin kubeconfig on that
  cluster's engine: K3D via `k3dFetchKubeconfig` (server = serverlb); Kubeadm only after init,
  `kubectl config view --raw` unchanged (it already names `https://<controlPlane>:6443`). Each is
  renamed (`renameKubeconfig`: cluster, user, context = frame label) and merged
  (`mergeKubeconfigs`: ours replace same-named entries, foreign entries kept); current context =
  requested, else the existing one if still present, else the first of ours. An unparsable file is
  kept as `config.bak.<UTC stamp>`. Written root:root, dir 0700, file 0600 → `{state, copied,
  skipped[], backup}`. PUT sets `current-context` in the file.
- ClusterSync (lcclustersync.go, using the PCSM helpers from ClusterSync for MongoDB): pair rules
  (`pcsmPairIssue`): not the same cluster; replica set → sharded refused; sharded → replica set
  needs PCSM ≥ 1.0.0; same major among 6.0/7.0/8.0 or upgrades 6.0→7.0/8.0 and 7.0→8.0, never a
  downgrade. Start creates `pcsm-source` (backup, clusterMonitor, readAnyDatabase) and
  `pcsm-target` (restore, clusterMonitor, clusterManager, readWriteAnyDatabase) on a member of each
  cluster (server minimums 6.0.17 /
  7.0.13 / 8.0.0), writes both URIs to root-only `/etc/dbcanvas/pcsm.env` used by a drop-in on
  `pcsm.service` with `Restart=on-failure`, optionally `pcsm reset` (fresh), restarts and sends
  `pcsm start` with include/exclude namespaces (`db.*` or `db.collection`). Status = PCSM's
  localhost `GET /status`, unit state and journal tail (ANSI stripped). Pause, resume and finalize
  are PCSM commands; stop stops the service and forgets the sync; compare counts documents per
  collection on both sides. The record is the deployment's `clusterSync` key.
- Big Hole (bighole.go; option `bigHole` on Linux Client, standalone MongoDB and every mongod of a
  replica set or sharded frame): the static app built from `zelmario/Big-hole` at the pinned
  `bigHoleRef`, read from `BIGHOLE_TARBALL` (set by `applyBundle` to the unpacked bundle;
  `bundle/bighole.tar.gz` only as the fallback when unset), unpacked to
  `/usr/share/big-hole`, served by the OS nginx on container port 8070
  (`/etc/nginx/conf.d/big-hole.conf`), published on an Auto host port reused across redeploys
  (`bigHolePort`). The node link is always `http://localhost:<port>/`. Failure → port 0.
- CentOS 7 (linuxclient_el7.go): Linux Client only, only with EOL on, only on linux/amd64
  (`el7Available`). Image `centos:7` pulled; PID 1 is `bash -c "trap 'exit 0' TERM INT; while :;
  do sleep 3600 & wait $!; done"`. Bootstrap: CA trust first, then `el7BootstrapScript` writes
  `CentOS-Base.repo` (embedded, vault.centos.org 7.9.2009), `ip_resolve=4` and an optional
  `proxy=` in `/etc/yum.conf`, disables fastestmirror, repoints SCLo rh at the vault, installs
  `percona-release`. No `useRepository`, no `ensureDNFIPv4`.
- Validation: CentOS only on this type, only 7, only amd64, no gdb, no Big Hole; `lcDBClientIssues`;
  gdb checks.

**Contracts**
- Design: `os` (`oraclelinux|ubuntu|debian|centos`), `osVersion`, `useProxy`, `repositoryNodeId`,
  `lcMysqlClient`, `lcMysqlShell`, `lcMysqlMajor`, `lcMongosh`, `lcPsql`, `lcPsqlMajor`,
  `lcClusterSync`, `lcInnodump`, `lcBinlogsum`, `lcGcacheInspector`, `lcMydumper`, `lcRevalSummary`,
  `lcKubectl`,
  `lcHelm`, `lcCmctl`, `lcCfssl`, `bigHole`, the gdb fields. Not a compose kind.
- Deployment config `linuxClientConfig`: image, os, hostname, fqdn, useProxy, kubectlVersion,
  helmVersion, cmctlVersion, cfsslVersion, dbClients[{tool, label, version}], fileTools[],
  bigHolePort, the gdb config, and `clusterSync`.
- `GET|POST /api/stacks/{id}/nodes/{nid}/kubeconfig`, `PUT …/kubeconfig/context {context}`
  (`linuxclient` only); `GET …/pcsm`, `POST …/pcsm/start {source, target, include[], exclude[],
  fresh}`, `POST …/pcsm/stop`, `GET …/pcsm/compare`, `POST …/pcsm/{pause|resume|finalize}`.
- Env `BIGHOLE_TARBALL`; `make bundle` builds Big Hole in `node:20-alpine` at the ref read from
  bighole.go, only when `app/bundle/.bighole-ref` differs.

**Decisions**
- Best-effort installs with versions read back — because a jump box missing one tool is still
  useful but must never claim a tool it lacks.
- kubectl follows the stack's cluster — because kubectl is supported only within one minor of the
  API server.
- The kubeconfig is merged on request — because clusters come up concurrently with the client; and
  renamed per frame — because k3s names everything `default` and kubeadm `kubernetes`.
- `percona-release enable`, not `setup` — because setup disables the repos enabled before it.
- PCSM gets dedicated accounts and a drop-in env file — because the stack's root account should not
  be handed out and the distribution env file ships placeholders.
- Big Hole only on localhost, port 8070 — because OPFS and workers need a secure context, and a node
  may serve its own port 80.
- CentOS 7 without systemd — because systemd 219 hangs on cgroup v2 hosts; amd64 only — because
  no el7 aarch64 packages exist; the vault — because the mirror list is gone.

**Pitfalls**
- EL7 PID 1 must reap children, or every exec leaves a zombie.
- EL7: trust the CA before the first yum (HTTPS to the vault); it has `/etc/yum.conf`, so the
  bootstrap writes `ip_resolve` and `proxy` itself.
- Probe gdb bind sources before create; Docker creates a missing source as an empty directory.
- EL psql lives in `/usr/pgsql-NN/bin` only.
- PCSM's API listens on localhost; read status on the node.
- Never overwrite an unreadable kubeconfig; back it up.

**Check** — linuxclient_db_test.go (`TestLCDBClientSeries`, `TestLCDBSteps`, …);
linuxclient_k8s_test.go (`TestLCKubectlVersionFollowsTheCluster`, …); linuxclient_files_test.go;
linuxclient_kubeconfig_test.go (`TestMergeKubeconfigsTwoClusters`,
`TestMergeKubeconfigsKeepsForeignEntries`); kubeadm_test.go
(`TestLinuxClientServerForEachFrameKind`, `TestTwoKubeadmKubeconfigsMergeApart`);
lcclustersync_test.go (`TestPCSMPairIssue`, `TestPCSMNamespaces`, `TestPCSMParseState`);
bighole_ref_test.go `TestBigHoleRefIsPinnedEverywhere`.

### All in One node

**Build**
- Node type `aio`: one privileged container (`dbcanvas-systemd`, Oracle Linux or Ubuntu) running
  many instances, each with its own port slot, directory and systemd unit. No association lines:
  every relation is a per-instance picker.
- Kinds (`aioKinds`, Add-menu order; members min–max (default), odd-only): MySQL `ps`; `psrepl`
  2–5 (3); `innodb` 3–9 (3) odd; `pxc` 2–5 (3); `mysqlce`; `mysqlcerepl` 2–5 (3); `mysqlceinnodb`
  3–9 (3) odd; `mariadb`; `mariadbrepl` 2–5 (3); `mariadbgalera` 3–5 (3) odd. PostgreSQL `pg`;
  `patroni` 2–5 (3); `repmgr` 2–5 (3); `spock` 2–5 (2). MongoDB `psmdb`; `psmrs` 3–7 (3) odd;
  `psmdbsharded` exactly 5 or 13. Valkey `valkey`; `valkeycluster` 3–7 (3). `proxysql` 1–3,
  `haproxy`, `orchestrator`. Counts are clamped at plan time (`aioMemberCount`) and flagged.
- Naming: one member keeps the sanitized name (`ps01`); members are `<name>-n1..nN`. Roles
  (`aioRoleFor`): repl primary/replica; GR, Galera, valkeycluster bootstrap/member; patroni,
  repmgr, spock, psmrs primary/member; sharded member 0 `mongos`, then config, then shards (5 → 1
  config + 3 × 1; 13 → 3 config + 3 × 3); ProxySQL bootstrap/member; else standalone.
- Ports (`aioPortsFor`): family bases MySQL 13000, PG 15000, ProxySQL 16000, Mongo 17000, HAProxy
  18000, Valkey 19000, Orchestrator 20000; slot width 10, 100 slots per family, assigned
  positionally one per member (`aioAssignSlots`). Offsets: MySQL client +0, mysqlx +1, GR/gcomm +2,
  IST +3, SST +4, clustercheck +5; PG client +0, Patroni REST +1, etcd client +2, peer +3; Valkey
  bus +1; ProxySQL admin +1, cluster +2; HAProxy read +1, stats +2.
- Web endpoints: Orchestrator UI, HAProxy `/stats`, Patroni `/cluster`. Export (`exportEnabled`,
  `exportHostPort`) applies to member 0: its client port at the requested host port plus
  auto-assigned web ports, read back after create.
- Layout: `/opt/aio/<inst>/{etc,data,log}`, run dir `/run/aio/<inst>` (`RuntimeDirectory=`), env
  `/etc/dbcanvas/aio/<inst>.env`, unit `aio-<inst>.service` (`WantedBy=aio.target`, `Restart=no`,
  `TimeoutStartSec` 300, `TimeoutStopSec=120`, `LimitNOFILE` 65535, optional
  `WorkingDirectory`); vendor units masked; container `StopTimeout: 180`.
- One install per family, so one version per family at node level (`aioPsMajor/Version`,
  `aioPxc…`, `aioMariadb…`, `aioMysqlce…`, `aioPsmdb…` default 8.0, `aioMdb…`, `aioValkey…` default
  9.1, `aioProxysql…` default 2, `aioOrchestratorVersion`); PostgreSQL per instance (`pgMajor`,
  `pgVersion`). Flavors: one MySQL flavor per container (ps family, pxc, mariadb, mysqlce); per PG
  major one source (Percona, PGDG, Spock); one MongoDB distribution, decided by the first instance.
- Provisioning (`provisionAIO`): read Ready instances → write the plan → wait for the Intranet →
  reuse the running container or create it (every instance name an alias) → host ports →
  `reconcileStackDNS` → systemd → CA → `ensureDNFIPv4` → `useRepository` → `ensureRsyslog` → proxy
  → install `aioctl` → per family (sorted) install once, build only fresh instances, mark them
  ready → per-instance TLS → PMM → Orchestrator discovery (best-effort) → registry → DNS → running.
- A running node is redeployed only when the plan has instances not yet Ready
  (`aioNeedsRedeploy`); removed instances keep running; a newly exported port on a reused container
  needs a destroy and redeploy.
- Credentials: one set per node (`aioSecrets`, `aio_secrets.go`), from the node passwords, recorded
  in the deployment and passed to every provisioner; it lasts as long as the container, so an added
  instance gets the same (`aioKeptSecrets`). Keys: MySQL's (`pxcSecrets`) plus `pgSuperUser/Password`,
  `pgReplUser/Password`, `mongoAdminUser/Password`, `valkeyPassword`; absent on nodes deployed by
  older versions, whose readers use the settings. MySQL datadirs use `--initialize-insecure`; admin
  SQL over the instance socket. GR members use `group_replication_start_on_boot=OFF` and an
  executable `<inst>.poststart` run by aioctl after start; Galera members are ordered after their
  predecessor (`aioGaleraPredecessor`). Patroni's etcd runs per member and starts with
  `systemctl start --no-block`. Valkey `cluster-port` = slot+1, `supervised systemd`. Orchestrator
  runs with `-config`, SQLite in the instance datadir, its slot port, and `ORCHESTRATOR_API` in its
  env file; `DetectClusterAliasQuery` = `SELECT REGEXP_REPLACE(SUBSTRING_INDEX(@@report_host, '.',
  1), '-n[0-9]+$', '')`; with `alertEmail`, a failure hook `<confDir>/orch-alert.sh` per instance.
  Proxies name their backend by `backendInstanceId` (ProxySQL MySQL only, HAProxy MySQL or PG).
- `aioctl` (`/usr/local/bin/aioctl`, bash + awk over `/etc/dbcanvas/aio/instances.tsv`): `list`,
  `ports`, `info`, `status`, `start|stop|restart <inst|group|all>` (stop in reverse, poststart
  after start), `logs`, `connect` (mysql over the socket with `/root/.my.cnf`; psql via `runuser
  -u postgres`; mongosh; valkey-cli with `AIO_VALKEY_PW`), `help`. The registry columns are `inst
  kind family group role unit client_port all_ports datadir conf client fqdn`, empty as `-`. The
  management API execs aioctl.
- DNS: `<inst>.<DOMAIN>` per instance. Composite target `<nodeId>#<inst>` addresses Ready MySQL,
  PG and Mongo instances (not config servers) for the data tools (`aioSplitTarget`, `aioDBConn`).
- PMM per kind (`aioPMMServiceType`): mysql (user over the socket; slowlog when `slow_query_log=1`,
  else perfschema), postgresql, mongodb, valkey (read-only ACL user `pmm`), proxysql (admin port),
  haproxy (`--listen-port` = stats port), Orchestrator none (warning). The agent is configured once
  per node; every instance is re-added each deploy as `<nodeLabel>-<inst>` with `--cluster=<name>`
  (and `--replication-set` for Mongo).
- TLS per instance from the Intranet CA for MySQL, PG and Mongo kinds, enabled but never required
  (MongoDB `preferTLS`), applied after the databases are up.
- Validation (`aioIssues`, pure): no instances → warning; flavor, PG source per major and Mongo
  distribution conflicts; `distribution` only `community` on Mongo kinds and `pgdg` on pg/patroni;
  Vault on Community/PGDG; unknown kind, unnamed, duplicate; unimplemented options (LDAP, Vault,
  SeaweedFS, OIDC, TLS on non-DB kinds) refused; `innodb` only in Group Replication mode; member
  rules; dangling references; Orchestrator only on async kinds; proxies without a valid backend;
  over 100 slots → errors. More than one Orchestrator, over 20 daemons, or memory over the node cap
  or host RAM → warnings. Export host ports are checked stack-wide.

**Contracts**
- Design `type: "aio"`, `aioInstances[]` of `{id, kind, name, members, distribution,
  generateCert, certTtlValue, certTtlUnit, exportEnabled, exportHostPort, pmmNodeId,
  orchestratorRef ("<nodeId>" | "inst:<instanceId>"), openbaoNodeId, keycloakNodeId,
  seaweedfsNodeId, seaweedfsBucket, ldapAuth, ldapDirNodeId, backendInstanceId, enableVault, gtid,
  replMode, pgMajor, pgVersion, usePgBackRest, useBarman, psmdbSetup, enablePBM, enableOIDC,
  useLdap, mode, alertEmail}`, the node-level version fields, `os`, `osVersion`, `useProxy`,
  `repositoryNodeId`. Not a compose kind.
- Deployment config `aioConfig`: image, os, osVersion, arch, hostname, fqdn, useProxy, flavor,
  instances[{inst, kind, family, group, role, unit, fqdn, dataDir, conf, client, ports{base,
  client, admin, group, ist, sst, check, rest, etcdCli, etcdPr}, exportOn, export, web[], pgMajor,
  ready}].
- `GET /api/stacks/{id}/nodes/{nid}/aio/instances`; `POST …/aio/instances/{inst}/start|stop|
  restart` (inst may be a group or `all`, `aioValidSelector`); `GET …/aio/instances/{inst}/logs`.
- UI `AllInOne.jsx`; `lib/aioPorts.js` mirrors the kind catalogue and slot math (`AIO_KINDS`,
  `AIO_MENU`, `AIO_DIST_VARIANTS`).

**Decisions**
- Fixed 10-port slots per family — because two of one product on its default port collide;
  positional slots — because a redeploy must never move a running instance's port; Valkey's bus at
  slot+1 — because the default +10000 leaves the family range.
- One MySQL flavor per container — because every server package Provides mysql-server; PG conflicts
  per major — because all sources install to `/usr/pgsql-NN`.
- Reuse the container and build only instances not Ready — because re-running a MySQL baseline
  resets GTID history; removed instances are left — because deleting a datadir needs an explicit
  action.
- aioctl is the one implementation and the API execs it — so UI and CLI cannot drift; TSV read with
  awk — because jq is not on the images; connect over the socket — because a stray TCP port lands
  in the wrong instance; `runuser`, not sudo — because older images lack sudo.
- PMM agent configured once — because `pmm-admin config` drops every service already added;
  `--cluster` per instance — or PMM shows members ungrouped.
- TLS not required — because requiring it breaks aioctl and the app's tooling.
- Options without a provisioner are refused, not ignored.
- GR starts via the poststart hook — because a cold start could race members into a split group;
  Galera stops in order — so one member stays safe_to_bootstrap; etcd `--no-block` — because
  readiness needs quorum.
- Instance DNS before families build — because replicas and Orchestrator address instances by FQDN.
- The Orchestrator alias query names each cluster after the instance the user drew — because
  otherwise clusters show as `<host>:<port>`.

**Pitfalls**
- `aioPMMSetupScript` must skip `pmm-admin config` when the agent is registered, or adding one
  instance wipes the rest.
- ProxySQL PMM uses the admin port, HAProxy the stats port.
- Only member 0 exports.
- Orchestrator's unit needs `WorkingDirectory`, or every `/web/` page returns 500.
- Strip the Orchestrator cluster alias with an end-anchored regex, not `SUBSTRING_INDEX(x, '-n',
  1)`, which truncates any cluster name containing "-n" (`aioOrchClusterAliasQuery`).
- Write the Orchestrator alert hook per instance beside its config, not at a shared path: one
  container holds several Orchestrators and a shared script carries whichever address was written
  last (`aioOrchPrepare`, `aioOrchAlertScriptName`).
- The Go and JS kind catalogues must agree; generated scripts must not mask exit status.
- MongoDB instances sign in with `MONGODB_ADMIN_PASSWORD`, never the MySQL admin password.

**Check** — aio_test.go (`TestAIOPortsNeverCollide`, `TestAIOPortsStableWhenAppending`,
`TestAIOValidateRejectsMixedMySQLFlavors`, `TestAIOSupportedKindsMatchJSCatalog`,
`TestAIONeedsRedeployOnlyWhenInstancesAdded`, `TestAIOPMMScriptIsInstanceScoped`,
`TestAIOGaleraPredecessor`, `TestAIOGeneratedScriptsAreValidShell`, …); mariadb_test.go
(`TestAIOOrchClusterAliasQueryRecoversTheClusterName`, `TestAIOOrchAlertHookIsPerInstanceAndReal`,
`TestAIOOrchestratorUnitSetsItsWorkingDirectory`).

## Kubernetes

Two frame kinds run Kubernetes on the stack network: the K3D Cluster (k3s nodes created by k3d,
optionally running one database operator) and the Kubeadm Cluster (Ubuntu node containers that
DBCanvas builds, Kubernetes installed with kubeadm). Both run on `K8S_PLATFORM`, the Docker host's
own architecture. The app is not a Kubernetes client: every call runs `kubectl` inside the
cluster's server node (k3s ships kubectl; a Kubeadm control plane has it from apt). The area holds
the operator integrations, the per-cluster panel, the endpoints that tools and simulators reach,
and the Kubernetes diagnostics. Catalogue loading, `K8S_PLATFORM` detection and the Kubeadm image
build belong to the engine and catalogue areas; only what is Kubernetes-specific is here.

### K3D Cluster frame

**Build**
- Frame type `k3d`, member type `k3d`, 1–3 members (default 1). Members sorted by label: the
  first is the k3s server, the rest agents. Every setting lives on the frame. The designer offers
  a K3D frame only when the stack has an Intranet node.
- `a.kubectl(ctx, serverID, args...)` execs `kubectl` in the server container with
  `KUBECONFIG=/etc/rancher/k3s/k3s.yaml:/etc/kubernetes/admin.conf` (`k8sKubeconfig`, serves K3D
  and Kubeadm); `kubectlApply` pipes a manifest on stdin; `kubectlApplyServerSide` adds
  `--server-side --force-conflicts`; `kubectlQuiet` reports output only, never argv.
- k3d binary (`k3dBinary`): `K3D_BIN` if set; else `~/.dbcanvas/bin/k3d-v5.8.3`, downloaded on
  first use for darwin/linux × amd64/arm64, SHA-256 checked against `k3dChecksums`, written to
  `.download` then renamed under a mutex; on download failure, `k3d` on PATH. `k3dInstalled()`
  answers without downloading. `runK3D` sets `HOME=/tmp`, `DOCKER_HOST=unix://<client socket>`,
  `DOCKER_SOCK=<socket as the daemon sees it>` and logs each line as `k3d: …`.
- Validation (`k3dFrameIssues`): member count; k3d available; k3s version in `k3s:`; namespace a
  DNS-1123 label; operator one of `pxc`, `ps`, `psmdb`, `pg`, `cnpg`, `pgo`, `everest` with a version
  that resolves (Percona operators against `operators:`, the others against `charts:` through
  `k3dChartOperator` = {cnpg: cloudnative-pg, pgo: pgo, everest: openeverest}); budget warnings
  (< 4 CPU or < 6 GiB; async PS or sharded PSMDB < 8 / 12; OpenEverest < 6 / 10; > 80% of the
  host); plus each feature's own checks below. Findings on a frame whose members already run are
  downgraded to warnings, because a running frame is not redeployed and an error would block the
  whole stack.
- Deploy (`provisionK3DFrame`, from the deploy's frame loop):
  1. Upsert a pending deployment per member with the non-secret `k3dConfig`; wait for the Intranet.
  2. Remove the k3s image reference, then pull `rancher/k3s:<tag>` for `k8sPlatform()`.
  3. With a Repository node, wait for it and pull through it (see Repository node).
  4. `k3d cluster delete <cluster>`; delete this stack's clusters no frame names
     (`k3dStaleClusters`); check debugger and Everest host ports; `k3d cluster create <cluster>
     --image rancher/k3s:<tag> --network <stack network> --servers 1 --agents N-1 --k3s-arg
     --disable=servicelb@server:* --k3s-arg --disable=traefik@server:* --api-port 0.0.0.0:0 --wait
     --timeout 10m` plus debugger, registry, Ceph and Everest arguments.
  5. Adopt `k3d-<cluster>-server-0` / `-agent-<n>`; `ContainerUpdate` each with an equal share
     (NanoCPUs = cpus/nodes·1e9, memory = max(1, memGB/nodes) GiB). Disk rate limits per node
     (1–16384 MB/s): `ApplyDiskLimits` writes `io.max` into each node's cgroup; failure logged.
  6. `reconcileStackDNS`; ConfigMap `kube-system/coredns-custom` with `<domain>.server` forwarding
     the stack domain to the Intranet IP; `rollout restart deployment/coredns` and wait 120 s.
  7. MetalLB `v0.14.9` (manifest fetched by the app); `IPAddressPool` and `L2Advertisement` named
     `dbcanvas` (retried 10 × 5 s for the webhook). Failure logged; LoadBalancers stay Pending.
  8. cert-manager (non-fatal), Ceph CSI (fatal), the operator.
  9. Final upsert of every member: running, config with what landed, secrets `k3dSecrets`
     (`grafanaPassword`, `everestPassword`).
  10. `k3dWaitClusterReady` (pxc, ps, psmdb, pg): members show "configuring" ("<operator> is
      building the cluster") until the CR's `.status.state` is ready or error or the deploy times
      out; never fails the node. Then publish TLS host names and start ClusterSync.
- MetalLB pool: 8 addresses (`k3dPoolSize`) per cluster in disjoint blocks from the top of the
  stack subnet (upper half only on a /24), recorded as `metallbRange`. Block = the frame's index
  among the stack's K3D frames sorted by id, else the highest free block; a recorded range is kept
  on redeploy when it does not overlap.
- Redeploy: a fully built frame is skipped; adding a member to a running K3D frame is refused; a
  frame with no member built is recreated whole. Teardown (`destroyK3DClusters`, before the
  container sweep) ends debug sessions and deletes every frame's cluster and every k3d cluster
  with this stack's suffix. `k3dStackIDFromContainer` maps `k3d-<label>-s<id>-<tag>-{server-,
  agent-,serverlb}` back to a stack for container listings (`-serverlb` reads "<frame> load
  balancer").

**Contracts**
- Cluster name `k3dClusterName` = `<sanitized label>-s<stackID>-<instanceTag()>` (`instanceTag()`
  = `DBCANVAS_INSTANCE` minus a leading `dbcanvas-`), read back by `k3dDeployedCluster`. CR name
  `k3dCRName`: sanitized label, ≤ 22 chars, `cluster1` when empty.
- `k3dConfig` (JSON, every member): cluster, role server|agent, hostname, fqdn, nodes, k3sVersion,
  cpus, memoryGb, diskLimit, metallbRange, container, operator, operatorVer, operatorSrc,
  namespace, crName, proxy, expose*, plus the per-feature fields named below.
- Design fields: `k3dK3sVersion`, `k3dNodes`, `k3dCpus` (4), `k3dMemoryGb` (8),
  `k3dDiskReadMbps`, `k3dDiskWriteMbps`, `k3dDevicePath`, `k3dOperator`, `k3dOperatorVer`,
  `k3dNamespace` (default `default`; the designer sets the operator's name), and per-feature
  fields; relations monitor, repository, backup, storage, vault; edges `async` k3d→k3d and
  `directional` k3d→stocksim, perfsim.
- Compose kind `k3d` (1–3 members via `count`, `opt.<designField>=`); kind `kubeadm` is refused
  ("draw it on the canvas").
- `GET /api/catalog/k3s` → `{repository, defaultTag, latest, versions[]}`;
  `GET /api/catalog/operators` → entries by product plus `chart:<name>` and `image:<name>`.
- Env `K3D_BIN`; const `k3dVersion` (the Makefile reads it as `K3D_VERSION` for the licence).

**Decisions**
- Created on the stack network — so k3s nodes get Intranet names, pods reach PMM, SeaweedFS and
  OpenBao by FQDN, and MetalLB addresses are reachable from every node.
- Cluster names carry the stack id and installation tag — because k3d names are global to the
  daemon; CR names do not, because a CR never collides inside its cluster.
- The k3s version is always passed — because k3d's default trails releases and an old API server
  rejects operator CRDs (ps-operator CEL rules); the catalogue fallback is `v1.33.13-k3s1`.
- servicelb and traefik off — because servicelb fights MetalLB and traefik is unused.
  `--api-port 0.0.0.0:0` — because k3d's own port probe collides.
- CPU and memory via `ContainerUpdate` — because k3d's fake `/proc/meminfo` mount breaks when the
  daemon runs in a VM; disk limits via cgroup `io.max` — because the update endpoint drops Blkio
  settings.
- Disjoint MetalLB blocks by frame index — because two L2 speakers answering for one address flip
  on every re-ARP, and the index separates concurrent deploys.
- CoreDNS restarted after `coredns-custom` — because k3s expands the import glob only at startup.
- The app downloads manifests and sources and reads files from tarballs in memory — because the
  k3s image is busybox (no curl, git or bash).
- Custom resources always applied with `-n <namespace>` — because otherwise they land in `default`.
- Add-ons (MetalLB, cert-manager, disk limits, PMM, backups) degrade with a log line; encryption,
  issuers and Ceph CSI are fatal — because those would yield a cluster that is not what it claims.
- `k3dWaitClusterReady` never fails the node — because running is the rendezvous for replication
  and simulators, and a slow cluster is not a failed node.

**Pitfalls**
- k3d has no `--platform`; with the containerd image store a tag can hold both variants, so remove
  the image reference before pulling `k8sPlatform()`'s variant.
- `DOCKER_SOCK` is the daemon's view; on macOS `/var/run/docker.sock`, not the client's socket.
- k3d container names are not `<instance>-<stack>-…`; listings must also ask
  `k3dStackIDFromContainer`, and `k3dClustersOfStack` compares the whole suffix (`-s1` ≠ `-s15`).
- A renamed frame leaves its old cluster holding host ports; delete unnamed suffix clusters.
- Published host ports only take effect at `k3d cluster create`; check them after the delete so a
  redeploy does not collide with itself.
- Client-side apply of large CRDs overflows the 256 KiB last-applied annotation; apply
  `bundle.yaml` and other large manifests server-side.

**Check** — k3d_pool_test.go (`TestMetalLBBlocksDoNotCollide`, `TestMetalLBRedeployKeepsItsBlock`,
`TestMetalLBConcurrentFramesGetDifferentBlocks`, …); k3d_test.go (`TestOperatorCatalog`,
`TestK3DClusterNameIsScopedByStack`, `TestResolveK3SVersion`, `TestK3DStackIDFromContainer`,
`TestK3DStaleClusters`); compose_test.go (k3d kind).

### Kubeadm Cluster frame

**Build**
- Frame type `kubeadm`, 1–4 members (default 3); the first by label is the control plane. Members
  take the usual node size options and may run as VMs.
- Validation: stage ready|initialized|prepared; CNI calico|flannel|cilium; version in `kubernetes:` with
  minor ≥ 31 (v1beta4 config); < 2 GB memory warns; a 1-CPU control plane is an error; the image
  must exist; `K8S_PLATFORM` must be native (`kubeadmEmulationIssue`).
- Deploy (`kubeadmProvision`): wait for the Intranet; fail when the stack subnet overlaps pod CIDR
  `10.244.0.0/16` or Service CIDR `10.96.0.0/12`.
  - Phase 1, in parallel: container `<instance>-<stack>-<node>` from `kubeadmImage()` (privileged,
    private cgroup namespace, DNS = Intranet, `/lib/modules` read-only); wait for systemd and
    containerd; `kubeadmPrepScript` (repo `pkgs.k8s.io/core:/stable:/v1.<minor>/deb`, revision
    from `apt-cache madison`, packages held, `/etc/kubernetes/resolv.conf` naming the Intranet,
    `KUBELET_EXTRA_ARGS=--node-ip`, containerd sandbox image = kubeadm's pause, `alias k=kubectl`).
  - Phase 2: write `/root/kubeadm-config.yaml`; etcdctl/etcdutl matching the cluster's etcd
    (non-fatal); an ed25519 key trusted on every worker and workers' host keys recorded. Stage
    `prepared` stops here.
  - Phase 3: `kubeadm init --config …` (only without admin.conf), admin.conf → `/root/.kube/config`;
    workers join in parallel with `kubeadm token create --print-join-command` (skipped when
    kubelet.conf exists). Stage `initialized` stops here.
  - Phase 4: Calico `v3.33.0` (CRDs and tigera-operator server-side, pod CIDR,
    `nodeAddressAutodetectionV4: kubernetes: NodeInternalIP`, VXLAN when any member is a VM),
    Flannel `v0.28.10` (`--iface-can-reach=<Intranet IP>`) or Cilium `1.19.4` (installed with its CLI
    `v0.20.3`: VXLAN tunnel, kube-proxy kept, `policyCIDRMatchMode=nodes`); one node removes the
    control-plane taint; wait ≤ 10 min for nodes Ready and CoreDNS.
- Every script opens with `kubeadmCgroupFix` (re-establishes cgroup v2 delegation). New members of
  a running frame (`joinKubeadmFrame`) are built as workers and joined; the CNI is not reinstalled.
- `k8sFrameAndServer` resolves a K3D or Kubeadm frame to its running server; Kubeadm frames count
  only after init (`kubeadmInitialized`: admin.conf exists).

**Contracts**
- Design `kubeadmVersion` ("" = newest), `kubeadmStage` ("" = ready), `kubeadmCni` ("" = calico);
  edge `directional` kubeadm→pagerpanic and kubeadm→clustercadet. Member config `kubeadmConfig`:
  image, hostname, fqdn, ip, role, cluster, version, stage, cni, controlPlane, podCidr, serviceCidr,
  configFile.
- `/root/kubeadm-config.yaml`: advertiseAddress, bindPort 6443, containerd socket;
  controlPlaneEndpoint `<cp fqdn>:6443`, certSANs, subnets; kubelet cgroupDriver systemd,
  `failSwapOn: false`, `resolvConf: /etc/kubernetes/resolv.conf`; kube-proxy
  `conntrack.maxPerCore: 0`.
- Image `dbcanvas-kubeadm:ubuntu-24.04-<k8sArch>-<imageRelease>`; `GET /api/catalog/kubernetes`.

**Decisions**
- Nodes are containers DBCanvas builds, not kind or k3d — so kubeadm's documented init, join and
  upgrade work as written; the config file is written at every stage for hand-built clusters.
- `failSwapOn: false` — because a container cannot turn swap off; `resolvConf` names the Intranet
  — because Docker's 127.0.0.11 answers only in the node's namespace and CoreDNS would loop;
  `conntrack.maxPerCore: 0` — because `nf_conntrack_max` is host-wide and kube-proxy would exit.
- Private cgroup namespace with delegation, repaired by every script — because otherwise the
  kubelet cannot build `kubepods.slice`; the image is FROM ubuntu:24.04 — because the systemd
  base's `VOLUME /sys/fs/cgroup` hides the private mount.
- CIDRs in 10.x — because Docker's pools are 172.17–31 and 192.168. CNIs pinned — so a deploy is
  repeatable. VM members use NodeInternalIP/VXLAN or `--iface-can-reach` — because a VM's default
  route is its own interface. init and join run once — because they leave state on failure.

**Pitfalls**
- The package revision varies by release; ask `apt-cache madison`.
- The kubelet waits for containerd after a restart (image drop-in); mask `systemd-nologin.conf` or
  ssh prints "System is booting up"; the entrypoint retries delegation lost to a boot race.
- A failed join fails every node of the deploy.

**Check** — kubeadm_test.go (`TestKubeadmInitConfig`, `TestKubeadmCIDROverlap`,
`TestKubeadmShapeIssues`, `TestKubeadmScriptsRepairDelegation`,
`TestResolveK8sPlatformAgreesWithTheApp`, …); `make kubeadm-image`.

### Percona operator install and the cr.yaml rewrite

The Percona operators (`pxc`, `ps`, `psmdb`, `pg`) share one install path and rewrite the
release's own `cr.yaml`.

**Build**
- Fetch `https://github.com/percona/<repo>/archive/refs/tags/v<ver>.tar.gz` (or the Repository
  node's copy); unpack to `/root/<repo>-<ver>` on the server (`operatorSrc`); create the
  namespace; `kubectl apply --server-side -n <ns> -f <src>/deploy/bundle.yaml`; wait for the
  operator (300 s). Then in order: optional debugger, `deploy/secrets.yaml` (transformed, applied,
  written back 0600), issuer and TLS material, `deploy/cr.yaml` (transformed, issuer, storage,
  written back 0644, applied). Both are read from the tarball; write-back failure is only logged.
- `secretsTransform` (PXC, PS): rename to `<cluster>-secrets`; set root=`MYSQL_ROOT_PASSWORD`,
  monitor=`MONITOR_PASSWORD`, replication=`REPL_PASSWORD`, operator=`MYSQL_ADMIN_PASSWORD`,
  proxyadmin=`PROXYSQL_ADMIN_PASSWORD`; other keys keep the shipped values.
- `crTransform` (PXC) is line-based over `crLine` (indent, commented, body); unknown keys pass
  through. Rules: `metadata.name`; entering a spec section inserts blocks (`pxc`: `expose` and, on
  a replication source, `replicationChannels: [{name, isSource: true}]`; `haproxy`:
  `exposePrimary`, `exposeReplicas`; `proxysql`: `expose`; `tls`: `SANs`, `issuerConf`); a
  commented shipped example of an inserted key gets a `NOTE … already set` comment
  (`crDuplicateWarning`); `vaultSecretName` uncommented when set; `enabled:` true only for the
  chosen proxy (default haproxy); every `antiAffinityTopologyKey` → `"none"`; every active
  `resources:` not inside a PVC block (`crPVC`: `persistentVolumeClaim`, `dataVolumeClaimSpec`,
  `volumeClaimSpec`) commented out; PMM `enabled`/`serverHost`; backups and PITR (below).
- `psTransform` and `psmdbTransform` are path-based over `yPath` (keys by indent; list items like
  `- name: rs0` transparent); the PG transform is line-based with the same helpers.
- Service type per tier: `k3dExposePxc`, `k3dExposeHaproxy`, `k3dExposeProxysql`,
  `k3dExposeMysql`, `k3dExposeRouter`, `k3dExposeReplset`, `k3dExposeMongos`, `k3dExposePg`,
  `k3dExposePgbouncer` (`clusterip|nodeport|loadbalancer`; the hidden single `k3dExpose` fills any
  empty one; defaults ClusterIP for database tiers, LoadBalancer for front ends); `k3dExposeOf`
  maps to Kubernetes types. A PXC replication source is forced to LoadBalancer on `pxc`, a PG
  standby source on `pg`. `k3dConfig.expose` is the database tier shown on cards.
- Volumes: `k3dStorage` chooses the class: "" is k3s's local-path; `ceph` (with `cephNodeId`)
  puts every PVC on the stack's Ceph node. `k3dStorageCR` runs after each Percona transform and
  sets the data volume size from `k3dStorageGb` (1–1000 GiB; 0 keeps the shipped size). On a Ceph
  frame the deploy waits for the Ceph node (`waitCephReady`), then installs the Ceph CSI chart
  after cert-manager and before the operator; a failure of either fails the frame (a cert-manager
  failure does not: the operator then issues its own certificates). The Ceph create flags, the
  chart values and the volume-growth switch written into the CR are described under Ceph node
  (Object and block storage). Chart operators and OpenEverest take no size (`k3dStorageIssues`
  warns), and OpenEverest cannot use Ceph.
- Storage tab (`k3dstorage.go`): `GET /api/stacks/{id}/frames/{fid}/k3d/storage` →
  `k3dStorageView{storage ceph|local, storageClass, operator, operatorVersion, scaling, canGrow,
  why?, dataSize, volumes[], maxGiB, monitorMoved?}`; each volume has its PVC name, class, phase,
  requested and actual capacity, used bytes, pod, resize in progress and `data` (a database
  volume). `POST … {sizeGiB}` grows the database volumes through the operator: only when `canGrow`
  (one of the four Percona operators, volumes on Ceph, an operator release with volume scaling;
  else 409 with the reason), and only for 1–1000 GiB larger than both the CR's size and every data
  volume (else 400, because Kubernetes cannot shrink a volume). A moved Ceph monitor re-points Ceph
  CSI first (`cephRepointCSI`); then a JSON patch writes the size into the custom resource
  (`k3dGrowPatch`) and the operator resizes the PVCs.

**Contracts**
- Applied files `/root/<operator src>/deploy/cr.yaml|secrets.yaml`; Secret `<cluster>-secrets`.
- Design `k3dStorage` ("" local-path | `ceph`), `cephNodeId`, `k3dStorageGb`.

**Decisions**
- Line-based rewrite — because a YAML round-trip reflows the file and drops the comments that make
  it readable in `/root`. Blocks are inserted, not uncommented — because shipped examples carry
  cloud-specific keys.
- Anti-affinity `none`, requests commented out — because 1–3 nodes cannot place one pod per node
  or admit the shipped requests. Percona Server for MySQL 1.3.0 keeps a small CPU and memory request
  (`psMySQLCPU`, `psOptions.MySQLMemory`) — because its `autoConfig` is refused without one.
- `secrets.yaml` before `cr.yaml` — because the operator reads it once when creating users.
- Per-tier Service types — because database pods stay in-cluster while the front door takes an
  address; a ClusterIP replication source would be unreachable, so it is overridden.
- Ceph frames run without local-path — so every PVC (data, backups, logs) lands on Ceph; k3s
  cannot bring back a second default class.

**Pitfalls**
- A `resources:` inside a PVC block is the storage size; indent alone cannot tell, so track PVC
  blocks.
- Uncommenting an inserted key's example gives duplicate keys that `--server-side` rejects.
- PS `secretsName`/`sslSecretName` and PSMDB `my-cluster-name` values must be renamed too, or the
  operator generates its own passwords.

**Check** — k3d_test.go (`TestCRTransform`, `TestCRProxyChoice`, `TestSecretsTransform`);
ceph_test.go (`TestDataVolumeSizeLandsWhereEachOperatorReadsIt`, `TestCephFrameChecks`).

### Percona Server for MySQL and MongoDB operators

**Build**
- PS (`installPSOperator`): bundle `percona-server-mysql-operator`; secrets as PXC; `psTransform`:
  name; `spec.secretsName`/`sslSecretName` replace `ps-cluster1`; `spec.mysql.clusterType` from
  `k3dClusterType` (`group-replication|async`); `spec.orchestrator.enabled` = async;
  `spec.proxy.haproxy|router.enabled` per `k3dProxy` (router only with group replication);
  anti-affinity, resources, expose types, PMM, and `spec.backup.storages` → `seaweedfs`.
- PSMDB (`installPSMDBOperator`): bundle `percona-server-mongodb-operator`;
  `psmdbSecretsTransform` renames to `<cluster>-secrets`, sets every `MONGODB_*_PASSWORD` to
  the node password `MONGODB_ADMIN_PASSWORD`, drops `PMM_SERVER_API_KEY`; issuer only from
  `psmdbUserIssuerMinVer`. `psmdbTransform`: name; `spec.secrets.*` renames; `vault:` when
  encrypting; after `spec.replsets.size` (and `configsvrReplSet.size` when sharded) an inserted
  `configuration: |` (vault and `storage.wiredTiger.engineConfig.cacheSizeGB`) and split horizons;
  `spec.sharding.enabled` = `k3dSharding` (default off); expose types; PMM; `storages.seaweedfs`
  (`main: true`, `insecureSkipTLSVerify: true`, `forcePathStyle` only when `deploy/crd.yaml`
  mentions it). Issuer with `mode: preferTLS`.
- Cache `psmdbCacheSizeGB` = memGB × 0.35 / (3, or 6 sharded), floored to 2 decimals, min 0.25.
- Vector search (`k3dVectorSearch`, operator ≥ 1.23.0): image
  `percona/percona-server-mongodb:8.3.11-3` and `search: {enabled: true, image:
  percona/percona-search-mongodb:1.70.4-2, size: 1, configuration: "metrics: {enabled: true}",
  storage 5Gi}` without resources. With search on, not sharded and LoadBalancer, the operator gets
  NodePort and DBCanvas applies LoadBalancers `<cluster>-rs0-<i>-ext` (27017, pod-name selector)
  and `<cluster>-rs0-search-ext` (9946 metrics, 8080 health), labelled
  `app.kubernetes.io/managed-by: dbcanvas`. `psmdbSearchStuckReady` treats initializing with all
  replsets and search ready and an empty host as ready.

**Contracts** — design `k3dClusterType`, `k3dProxy`, `k3dSharding`, `k3dVectorSearch`; Secret
keys `MONGODB_*_PASSWORD`, `PMM_SERVER_TOKEN`; env `MONGODB_ADMIN_PASSWORD`; Service suffix
`-ext`.

**Decisions**
- Router only with group replication — because it speaks GR; async enables Orchestrator — because
  the operator requires it.
- PSMDB's own path-based transform — because `expose.type` repeats under replsets, config servers
  and mongos with different meanings. Sharding off by default — because it adds six pods.
- WiredTiger cache set — because with resources commented out mongod sizes it from the whole host.
- `PMM_SERVER_API_KEY` dropped — because without a token it selects the PMM 2 sidecar.
- Search forces 8.3 — because mongot needs it; search with LoadBalancer uses NodePort plus `-ext`
  Services — because operator 1.23.x never reports ready otherwise (empty `status.host`).

**Pitfalls**
- The search block must carry no resources (the shipped request does not schedule); `-ext` names
  and labels must not be the operator's, or it adopts or deletes them.
- Vault or search on an operator without the field is silently pruned; gate on version.
- Run the search duplicate-warning check before commenting out resources.

**Check** — k3dps_test.go (`TestPSTransform`, `TestPSRouterFrontEnd`); k3dpsmdb_test.go
(`TestPSMDBTransform`, `TestPSMDBSecretsTransform`, `TestYPathTracksNestedKeys`); k3dsearch_test.go
(`TestPSMDBSearchExposeMode`, `TestPSMDBSearchServicesYAML`, `TestPSMDBSearchStatusStuck`).

### Percona Operator for PostgreSQL

**Build**
- `installPGOperator`, in order: fetch and bundle `percona-postgresql-operator`; optional debugger;
  `secrets.yaml` via `pgSecretsTransform` (rename `cluster1`, drop `PMM_SERVER_KEY`); Secrets
  `<cluster>-pguser-postgres` and `<cluster>-pguser-<cluster>` (`user`, `password` =
  the node password `POSTGRES_PASSWORD`); issuer only from 3.1.0; backups; standby
  preparation; PMM token in `<cluster>-pmm-secret`; 3.1.0 features (`pgHasClusterFeatures`):
  logical replicas, logcollector (`enabled = !k3dPgNoLogCollector`), pg_tde (fatal); pgvector from
  2.6.0 (`pgHasPGVector`); `cr.yaml` via `pgTransform`, issuer (no SANs), storage, apply.
- `pgTransform` inserts after `spec:` in order `users:` (postgres; `<cluster>` owning database
  `<cluster>`), `expose.type`, `logicalReplicas`, `extensions`, `standby`, `secrets`; under
  `spec.proxy.pgBouncer` `expose.type` and `customTLSSecret`; sets `spec.logcollector.enabled`;
  comments non-PVC resources; `spec.pmm` with `secret: <cluster>-pmm-secret`. Logical replicas
  `replica1..N` (0–3), `databases` (flow `[]` or a list), `bootstrapMethod` (`pgbackrest` unless
  `pg_basebackup`), RWO `<N>Gi` (1–512, default 1). One `extensions:` block holds `builtin:
  {pgvector: true}` and/or `pg_tde: {enabled, walEncryption?, vault: {host, mountPath, tokenSecret,
  caSecret?}}`.
- pg_tde (`pgProvisionTDE`): KV v2 mount `postgresql-<cluster>` with a scoped token; Secret
  `<cluster>-pgtde-vault` (`token`, `ca.crt` only with TLS).
- Host-name certificates (`k3dPGCustomTLS`, host names plus a named issuer): Certificates (ECDSA
  P-256, Ready within 120 s, fatal) `<cluster>-dbcanvas-tls` (CN `<cluster>-postgres`; the four
  in-cluster forms of `-primary`, `-replicas`, `-ha`, plus `<cluster>-ha.<DOMAIN>`,
  `<cluster>-replicas.<DOMAIN>`), `<cluster>-dbcanvas-repl-tls` (`_crunchyrepl`, client auth),
  `<cluster>-dbcanvas-pgbouncer-tls` (in-cluster forms plus `<cluster>-pgbouncer.<DOMAIN>`); the
  CR gets `customTLSSecret`, `customReplicationTLSSecret` and the pgBouncer one.
- Standby (k3dpgstandby.go): an `async` edge between two pg frames makes the target a standby.
  `k3dPGStandbyPrepare` waits for the source running and ready, patches its expose to LoadBalancer
  if needed, waits ≤ 3 min for `<src>-ha`'s address, copies the source's root CA into the standby
  namespace as both `<dst>-cluster-ca-cert` and `pgo-root-cacert` (not with a named issuer), and
  with a shared SeaweedFS node and bucket waits for the source's first backup and sets `repoName:
  repo1` with the source's repo path. `spec.standby` = `{enabled: true, host, port: 5432,
  repoName?}`. `reconcileK3DPGStandbys` (final deploy goroutine): a link with another recorded
  source → `k3dPGRebuildAsStandby` (delete CR, pods, PVCs by
  `postgres-operator.crunchydata.com/cluster` and the CA Secrets, reinstall); a record without a
  link → promote and clear. The promote endpoint also drops the async edges into the frame and
  notifies `k3d.pg.promoted`.
- Logical replicas tab (pg ≥ 3.1.0, else 409): rows merge spec and status by name with Service
  `<cluster>-lr-<name>`, Job `<cluster>-lr-<name>-bootstrap` and an endpoint; backup counts; the
  primary's databases (`psql` in container `database`). Preflight blocking: operator ≥ 3.1.0,
  PostgreSQL ≥ 17, no pg_tde, no `logicalrepl` user; non-blocking: ready, a successful backup.
  Add validates the name (≤ 20, DNS-1123, unique) and databases, then JSON-merge-patches the whole
  `spec.logicalReplicas` array (`--dry-run=server` first). Reseed = remove, poll 3 s up to 3 min
  until gone from status, re-add (timeout → 202 `{ok:false, removed:true}`).

**Contracts**
- Design `k3dPgLogicalReplicas`, `k3dPgLogicalStorageGb`, `k3dPgLogicalBootstrap`,
  `k3dPgLogicalDatabases`, `k3dPgNoLogCollector`, `k3dPgTde`, `k3dPgTdeWal`, `k3dPgVector`,
  `openbaoNodeId`; `k3dConfig` `pgTde`, `pgLogicalReplicas`, `pgLogCollector`, `pgVector`,
  `tlsHostsInCert`, `pgStandbyOf`, `pgStandbyOfId`, `pgStandbyHost`, `pgStandbyRepo`.
- Env `POSTGRES_PASSWORD`, `DOMAIN` (default `example.net`).
- `POST …/k3d/pg/promote` → `{status:"promoted", removedEdges}` (404 not pg; 409 not a running
  standby; 502 patch failed).
- `GET …/k3d/logicalreplicas` → `{namespace, cluster, operatorVersion, postgresVersion,
  clusterState, replicas[], checks[], nameMax, appUser, userSecret, backups, availableDatabases[],
  ready?}`; `POST …/k3d/logicalreplicas {name, databases[], bootstrapMethod, storageGb, expose}`;
  `POST …/logicalreplicas/remove|reseed {name}`; `GET …/logicalreplicas/bootstraplog?name=`.

**Decisions**
- User Secrets before the CR — because the operator reuses an existing Secret's password for the
  SCRAM verifier. No anti-affinity rewrite — because PG's is already preferred.
- 3.1.0 features and pgvector gated at deploy as well as validation — because an older CRD rejects
  the whole `cr.yaml`. Logcollector is a negative field — because the zero value must mean on.
- pgvector and pg_tde share one `extensions:` block (no duplicate key); pgvector uses `builtin:`,
  the only spelling 2.x knows.
- pg_tde is fatal, one scoped mount per cluster, never root — because encryption cannot be added
  later and clusters sharing a mount can destroy each other's keys; it needs OpenBao and excludes
  logical replicas — because the CRD requires vault and the bootstrap Job lacks the credentials.
- Whole custom certificates for host names — because the PG operator has no SANs field.
- Standby: copy the source's root CA under both names — because replication is
  certificate-authenticated and operators before 2.5.0 use `pgo-root-cacert`; rebuild deletes PVCs
  and CA Secrets — because old volumes keep old data; promote drops the edge — or the next deploy
  rebuilds it as a standby.
- Logical replicas have no edit; unmodelled fields kept (`k3dLRSpec.Extra`); unknown databases
  refused — because the operator does not rebuild on change, the array is rewritten whole, and it
  waits forever for a missing database.

**Pitfalls**
- Emit `databases: []`; omit `caSecret` for plain-HTTP OpenBao; `mountPath` is the mount name.
- Remove `PMM_SERVER_KEY`, or the PMM 2 sidecar is chosen.
- Server and replication custom secrets go together with one `ca.crt`.
- Reseed must not re-add before status clears.
- Standby validation: errors for a non-async edge, self, two sources, loops, pg_tde on either end,
  issuer mismatch, logical replicas on the standby; warnings for version differences, a shared repo
  with one CR name, a non-LoadBalancer source, no shared bucket, and always "recreated".

**Check** — k3dpg_test.go (`TestPGTransform`, `TestPGTransform310Features`,
`TestPGTDEBlockOmitsWhatWasNotAskedFor`, `TestPGLogicalReplicasDatabasesDefaultToAnEmptyArray`,
…); k3d_test.go (`TestK3DPGFeatureIssuesGateOn310`); k3dpgtls_test.go; k3dpgstandby_test.go
(`TestK3DPGStandbyLinks`, `TestK3DPGStandbyIssues`); k3dlogrepl_test.go
(`TestK3DLRSpecKeepsUnmodelledFields`, `TestK3DLRPreflight`).

### Chart-installed operators: CloudNativePG, Crunchy PGO, OpenEverest

**Build**
- No helm binary: a k3s `HelmChart` (`helm.cattle.io/v1`, `kube-system`) is applied and
  helm-controller runs Job `helm-install-<name>`. `helmChartManifest(name, repo, chart, version,
  targetNamespace, values)` omits a blank version (= latest) and sets `createNamespace: true`.
  Waits: `waitForCRD`, `waitForDeployment`, `waitHelmInstall` (≥ 3 failures or timeout return the
  Job's last 15 log lines).
- Every manifest a chart operator applies is archived (`cnpgArchiver`, server-side for large
  ones) as `NN-<name>.yaml` in `/root/cnpg`, `/root/pgo` or `/root/openeverest` with a README;
  `manifestDir` is recorded only when every write succeeded; archive failure never fails a deploy.
- Monitoring (CNPG `k3dCnpgMonitoring`, PGO `k3dPgoMonitoring`), installed first:
  kube-prometheus-stack into `monitoring` with `promStackValues` (alertmanager off; Grafana
  LoadBalancer with `GRAFANA_PASSWORD`; dashboard sidecar label `grafana_dashboard=1`,
  `searchNamespace: ALL`; `podMonitorSelectorNilUsesHelmValues: false`,
  `ruleSelectorNilUsesHelmValues: false`; retention 7d); record `monitoredBy`, `grafanaUser`,
  `grafanaService`, `grafanaUrl` (or `pending`); members get `grafanaPassword` whenever
  `grafanaUrl` is set. Chart operators ignore `pmmNodeId`.
- CloudNativePG (cnpg.go): chart `cloudnative-pg` into `cnpg-system`, wait CRD and Deployment.
  Backups via `installBarmanPlugin` (cert-manager by chart only when its CRD is absent; plugin
  `plugin-barman-cloud` `v0.14.0`) and `ObjectStore <cluster>-store` (`s3://<bucket>/`, AWS keys,
  wal gzip, retention 30d); any failure → no backups. `Cluster`: instances 1–5 (3), image
  `ghcr.io/cloudnative-pg/postgresql:<k3dCnpgVersion>` only when set, storage 1–512 GiB (1),
  pgvector via `postInitApplicationSQL`, the barman plugin as WAL archiver; `ScheduledBackup
  <cluster>-nightly` (`"0 0 0 * * *"`, `method: plugin`). Wait for "Cluster in healthy state"
  (non-fatal); record `cnpgAppSecret=<cluster>-app` and its user/database. LoadBalancer expose =
  own Service `<cluster>-rw-lb` on `cnpg.io/instanceRole: primary`, else
  `<cluster>-rw.<ns>.svc:5432`. Pooler `<cluster>-pooler-rw` (1–5, default 2; session |
  transaction). `PodMonitor <cluster>`, the CNPG PrometheusRule and dashboard ConfigMap
  `cnpg-grafana-dashboard`.
- Crunchy PGO (k3dpgo.go): HelmChart `pgo` with `chart:
  oci://registry.developers.crunchydata.com/crunchydata/pgo` and no `spec.repo`, into the frame
  namespace. User Secrets `<cluster>-pguser-postgres|<cluster>` labelled
  `postgres-operator.crunchydata.com/cluster`, `…/role=pguser`, `…/pguser=<user>`. Backups as
  Percona PG. pgvector via ConfigMap `<cluster>-init-sql` and `spec.databaseInitSQL`.
  `PostgresCluster` `v1beta1`: `postgresVersion`, users (app user not superuser), `service.type`,
  `instance1` (1–5, default 2; 1–512 GiB), exporter when monitoring, `pgBouncer.replicas: 1`,
  `backups.pgbackrest`. Wait until `pgoStatus` has no short tier (`pgoShort`: non-numeric or
  desired 0 is short). Monitoring: `PodMonitor <cluster>-exporter` relabelling `exp_type=pg`,
  `cluster_name`, `job` = pod; dashboards `PG_Details.json`, `PGBackrest.json` rewritten by
  `pgoDashboardJSON` (datasource uid `prometheus`, variables repointed, selections cleared).
  `postgresVersion` = `k3dPgoVersion`, else catalogue `crunchy-postgres` latest (fallback 17),
  capped at 17 with monitoring; an explicit version above 17 warns (`pgoExporterIssue`).
- OpenEverest (k3deverest.go): DB namespace = `k3dNamespace` unless blank or `default` →
  `everest`; engines `k3dEverestOperators` (default all three). Before create,
  `everestPickHostPort` reserves a host port under `<frame container>#everest` (keeping the last
  one) and adds `--port <CONTAINER_BIND_IP>:<hp>:30808/tcp@loadbalancer`. HelmChart release
  `everest-core`, chart `openeverest` into `everest-system`, values: `telemetry: false`,
  `server.initialAdminPassword` (`EVEREST_PASSWORD`), LoadBalancer server, `dbNamespace.enabled`,
  `namespaceOverride`, engine booleans. Wait the install, `everest-operator`, `everest-server`, then
  DatabaseEngines installed (10 s polls; recorded as `everestEngines`). NodePort Service
  `everest-host` (8080 → 30808); record `everestUrl`, `everestUser=admin`, `everestService`. It
  creates no database (`k3dNoDatabaseOperator`, mirrored by `K3D_NO_DATABASE`).

**Contracts**
- Design `k3dCnpgInstances`, `k3dCnpgStorageGb`, `k3dCnpgVersion`, `k3dCnpgMonitoring`,
  `k3dCnpgPromVersion`, `k3dCnpgExpose`, `k3dCnpgPooler`, `k3dCnpgPoolerInstances`,
  `k3dCnpgPoolerMode`, `k3dCnpgPoolerExpose`; `k3dPgoInstances`, `k3dPgoStorageGb`,
  `k3dPgoVersion`, `k3dPgoMonitoring`, `k3dPgoPromVersion`; `k3dEverestOperators`.
- `k3dConfig` `cnpg*` (instances, storage, version, status, expose, endpoint, app secret/user/db,
  pooler), `pgo*` (same set), `grafanaUrl`, `grafanaUser`, `grafanaService`, `grafanaDashboard`,
  `monitoredBy`, `manifestDir`, `everestOperators`, `everestEngines`, `everestUrl`,
  `everestService`, `everestUser`, `everestHostPort`.
- Env (node passwords) `GRAFANA_PASSWORD`, `EVEREST_PASSWORD`, `POSTGRES_PASSWORD`.
  `everestBrokenVersions = {"1.15.0"}` is a validation error and left out of the catalogue.

**Decisions**
- HelmChart objects — because k3s ships helm-controller; manifests archived — because chart
  installs leave nothing to review otherwise.
- Charts have their own catalogue section and `chart:`/`image:` keys — because a chart version is
  not the operator version it ships; PGO versions come from registry tags confirmed by a manifest
  request — because some tagged images return 404.
- CNPG backups through the pinned Barman Cloud Plugin — because the in-tree store is deprecated and
  the plugin contract is version-specific; plain-HTTP SeaweedFS works there.
- Monitoring first — because the PodMonitor CRD must exist; own PodMonitor — because
  `enablePodMonitor` is deprecated; own primary LoadBalancer — because CNPG's Services are
  ClusterIP; dashboards loaded — or Grafana has data and no view; cert-manager not reinstalled —
  because a second install collides on ownership.
- PGO: OCI chart (no HTTP repository); `v1beta1` (PGO 5.x serves only that); labelled user Secrets
  (unlabelled ones are overwritten); app user without SUPERUSER (pgBouncer's auth_query excludes
  superusers); 2 instances (each is a 4-container pod plus repo host); PG 17 cap with monitoring
  (on 18+ the exporter's schema is never created).
- Everest: helm hooks run — because the hook approving OLM InstallPlans installs the operators;
  engine versions read back — because the chart decides them; own NodePort with fixed 30808
  published at create, host port reused — because the chart Service takes no nodePort, k3d maps
  ports only at create, and the URL should stay stable.

**Pitfalls**
- A `repo:` on an OCI chart makes helm look for `index.yaml`.
- A CRD being Established is not enough when the operator serves the CR's webhook; wait for its
  Deployment. The cert-manager webhook must serve before the plugin manifest.
- Grafana needs `searchNamespace: ALL` and Prometheus `podMonitorSelectorNilUsesHelmValues: false`.
- CNPG's ScheduledBackup cron has seconds; `pgoShort` must keep waiting on `<no value>`.
- Catalogue generation ignores chart `version:` lines nested under dependencies; a blank chart
  version trims to latest.
- Everest: unknown engine keys and a DB namespace of `everest-system`, `everest-olm` or
  `everest-monitoring` are errors; a PMM or SeaweedFS link only warns.

**Check** — cnpg_test.go (`TestHelmChartManifest`, `TestCNPGClusterManifest`,
`TestCNPGScheduledBackupUsesPlugin`, `TestPromStackValuesScrapeAllNamespaces`, …); k3dpgo_test.go
(`TestPGOHelmChartIsAnOCIReference`, `TestPGOUserSecretCarriesTheSelectorLabels`,
`TestPGOExporterVersionCeiling`, …); k3deverest_test.go (`TestEverestValues`,
`TestEverestHostPublish`, …); charts_test.go (`TestResolveChartVersionWithoutCatalog`).

### Certificates, encryption and PMM for the Percona operators

**Build**
- cert-manager (`k3dCertManager`, before Ceph CSI and the operator): version from the chart
  catalogue, else the request, else `v1.21.1`; apply the release `cert-manager.yaml` server-side;
  wait the CRD and the three Deployments (5 min each); dry-run a probe Certificate up to 24 × 5 s.
  Failure leaves `cfg.certManager` empty.
- Issuer (`k3dCertIssuer` "" | `intranet` | `openbao`; only with cert-manager and a Percona
  operator): before `cr.yaml`, a namespaced Issuer. intranet → Secret and CA Issuer
  `dbcanvas-intranet-ca` from the Intranet node's `/etc/pki/dbcanvas/ca.crt|ca.key`; openbao →
  `ensureOpenBaoPKI`, AppRole `cert-manager-<cluster label>`, Secret `dbcanvas-openbao-approle`,
  Vault Issuer `dbcanvas-openbao` (`pki/sign/dbcanvas`, or `pki/sign/psmdb` for PSMDB; `caBundle`
  only with TLS). Ready within 120 s or fatal. `k3dCRIssuer` adds `spec.tls.issuerConf` (and SANs)
  into a live `tls:`, else above `#  tls:`, else under `spec:`, only when the release's `cr.yaml`
  mentions `issuerConf`. Gates: PSMDB ≥ 1.23.0, PG ≥ 3.1.0.
- TLS host names (`k3dTlsHosts` with cert-manager): names `<svc>.<DOMAIN>` for pxc `<c>-haproxy`,
  `-haproxy-replicas`, `-proxysql`, `<c>-pxc-0..2`; ps `<c>-mysql-primary`, `-haproxy`, `-router`,
  `<c>-mysql-0..2`; psmdb `<c>-rs0-0..2` via split horizons (not sharded); pg via the custom
  certificates. PXC and PS use `tls.SANs` only when the release knows it. After ready,
  `k3dPublishTLSHosts` waits ≤ 2 min for LoadBalancers `<cluster>-*`, saves `tlsHosts` and
  `tlsHostList` ({host, ip, inCert}) on every member and calls `reconcileStackDNS`.
- Certificates tab (read live): every namespace Secret with `tls.crt`, joined with cert-manager
  Certificates by `secretName`. `k3dCheckSecret` checks dates, chain (extras as intermediates; a
  self-signed leaf against itself), `strict` (no intermediates, when tls.crt holds several) and key
  match; `invalid` on failure, `warning` under 14 days or an unready Certificate. PEMs returned,
  never `tls.key`.
- OpenBao encryption (`k3dVaultEncryption`, pxc and psmdb): KV v2 mount `mysql-<cluster>` or
  `mongodb-<cluster>` with a policy and a periodic 768h token; Secret `<cluster>-vault` before
  `cr.yaml` (`ca.crt` only with TLS); fatal on failure. PXC: key `keyring_vault.conf`, component
  JSON for 8.4+ or plugin `key = value` before, chosen by the series in the release's
  `spec.pxc.image` (`crPXCImageMajor`; unreadable is fatal); `vaultSecretName` uncommented. PSMDB
  (≥ 1.13.0): key `token`; `spec.secrets.vault`; per replica set `security.enableEncryption` and
  vault `{serverName, port 8200, secret <mount>/data/<cluster>-rs0 | -cfg, tokenFile
  /etc/mongodb-vault/token, serverCAFile | disableTLSForTesting}`.
- PMM (`pmmNodeId` naming a `pmm` node; not chart operators): `k3dPMMToken` before `cr.yaml` mints
  a token on the PMM container (Grafana service account `dbcanvas-<cluster>`, Admin, token with
  `secondsToLive`; fallback `POST /graph/api/auth/keys`), merge-patches it into the Secret
  (pxc/ps `<cluster>-secrets` key `pmmservertoken`; psmdb `<cluster>-secrets` `PMM_SERVER_TOKEN`; pg
  `<cluster>-pmm-secret` `PMM_SERVER_TOKEN`), records `pmmToken = "expires <RFC3339>"` and returns
  `<pmm fqdn>:8443` for `spec.pmm.serverHost`. Failure leaves PMM disabled. TTL from
  `k3dPmmTokenTtlValue`/`k3dPmmTokenTtlUnit` (≤ 0 → 365 days).

**Contracts**
- Design `k3dCertManager`, `k3dCertManagerVer`, `k3dCertIssuer`, `k3dTlsHosts`,
  `k3dVaultEncryption`, `openbaoNodeId`, `pmmNodeId`, `k3dPmmTokenTtlValue`, `k3dPmmTokenTtlUnit`;
  `k3dConfig` `certManager`, `certIssuer`, `tlsHosts`, `tlsHostList`, `vaultEncryption`,
  `monitoredBy`, `pmmToken`.
- `GET …/k3d/certs` → `{namespace, checkedAt, secrets[{secret, resourceVersion, status, chain[],
  ca[], checks[], certManager?{name, ready, reason, issuer, renewalTime, revision}, parseError?,
  tlsPem, caPem}]}`.

**Decisions**
- cert-manager before the operator — because an operator that reconciles first self-signs for
  good; the webhook probe — because the webhook refuses traffic briefly after it is ready.
- Namespaced Issuer — because the PS operator looks up only kind Issuer; OpenBao PKI signs as the
  Intranet CA — so every `ca.crt` is one root; PSMDB < 1.23.0 refused — because it overwrites an
  Issuer of that name; Issuer failure fatal — because a broken Issuer never forms a cluster.
- Certificates name every Service the cluster may expose; DNS publishes only what has an address.
- The tab reads live — because cert-manager renews by rewriting Secrets; `strict` exists because
  PXC SST runs `openssl verify` without intermediates.
- One vault mount per cluster — because Percona requires one per server; keyring format from the
  image — because 8.4 crash-loops on the plugin file; no `percona.com/issue-vault-token`
  annotation — because it stops reconciliation.
- `serverHost` carries `:8443` — because operators hand it to `PMM_AGENT_SERVER_ADDRESS`, which
  defaults to 443.

**Pitfalls**
- Insert `issuerConf` and `SANs` only when the release knows them.
- The token must be in the Secret before `cr.yaml`; nothing renews an expired token.
- Host-name validation flags one CR name published by two frames, sharded or old PSMDB, and PG
  without a named issuer or a LoadBalancer tier; vault validation flags a missing OpenBao node or
  PSMDB below 1.13.0.

**Check** — k3dissuer_test.go (`TestK3DCRIssuerNeedsTheField`, `TestK3DIssuerIssues`, …);
k3dtlshosts_test.go (`TestPSMDBSplitHorizons`, `TestK3DTLSHostIssues`); k3dcerts_test.go
(`TestK3DCheckSecret`); k3dvault_test.go (`TestPXCKeyringConfFollowsTheServerVersion`,
`TestPSMDBTransformVault`, …); k3dcertmanager_it_test.go (`K3D_IT=1`).

### Operator backups, PITR and the bucket browser

**Build**
- Store at deploy: `seaweedfsNodeId` and `seaweedfsBucket`; with none, `cr.yaml` keeps its shipped
  storages. PXC, PS and PSMDB use `k3dBackupSecret`: wait for the bucket, Secret
  `<cluster>-backup-s3` (`AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`), record `backupRepo`,
  `backupBucket`, `backupEndpoint` (`http(s)://<fqdn>:8333`), `backupRegion`, `backupSecret`,
  `backupStorage=seaweedfs`; a nil store skips backups with a log line. PXC and PS replace
  `storages` with `seaweedfs` (`type: s3`, `verifyTLS: false`, `s3.{bucket, credentialsSecret,
  region, endpointUrl}`, `forcePathStyle` only when the release's `cr.yaml` contains it) and
  repoint every `storageName` in `backup`. PG and PGO: a SeaweedFS node without TLS keeps the PVC
  repo; with TLS, `<cluster>-pgbackrest-secrets` (`s3.conf` with `repo1-s3-key`,
  `repo1-s3-key-secret`), `configuration: [secret]`, `global:` (`repo1-path:
  /pgbackrest/<cluster>/repo1`, `repo1-s3-uri-style: path`, `repo1-storage-verify-tls: "n"`),
  `repos[repo1].s3 {bucket, endpoint host:port, region}`, plus `<cluster>-backup-s3`.
- PITR (pxc; `k3dPitr`, `k3dPitrBucket`, `k3dPitrSeconds`): off for other operators or without a
  store. A different binlog bucket gets a second storage `seaweedfs-binlog`; `backup.pitr` gets
  `enabled`, `storageName` (the PITR storage, or `seaweedfs` when S3 is set) and
  `timeBetweenUploads` (0 keeps 60). A replication replica deploys it disabled.
- Backups tab, one table row per operator (`k3dBackupKinds`):

  | key | apiVersion | Backup / Restore kind | cluster field | storage field | finalizer |
  |---|---|---|---|---|---|
  | pxc | pxc.percona.com/v1 | PerconaXtraDBClusterBackup / …Restore | pxcCluster | storageName | yes |
  | ps | ps.percona.com/v1 | PerconaServerMySQLBackup / …Restore | clusterName | storageName | yes |
  | psmdb | psmdb.percona.com/v1 | PerconaServerMongoDBBackup / …Restore | clusterName | storageName | yes |
  | pg | pgv2.percona.com/v2 | PerconaPGBackup / PerconaPGRestore | pgCluster | repoName | no |

  Other operators get 409. Every action is a manifest written as text in the sample's field order
  (`finalizers: [percona.com/delete-backup]` when retained, commented out otherwise; restores by
  `backupName`, PG by `repoName` plus `options`), archived to
  `<operatorSrc>/deploy/backup/<name>.yaml` with apply and watch commands in a header (a failed
  archive is a `warning`), then applied. Default names `<cluster>-backup|restore-<UTC
  yyyymmdd-hhmmss>`. Storage = `backupStorage`, else `repo1`/`seaweedfs`, else the CR's storages
  preferring `seaweedfs` (`k3dPickStorage`). Lists flatten state (or Pending), storage,
  destination, completed, error (`status.error` or `comments`), type, `retained`; newest first;
  a failed list sets `backupsError`/`restoresError`. Delete backup patches the finalizer on or off
  by `data`, then deletes (PG with `data` → 400).
- Bucket browser: `aws` commands in one long-lived pod `<cluster>-dbcanvas-s3` via `kubectl exec`
  (no shell, 3 min each). Pod: `sleep infinity`, `restartPolicy: Never`, env `AWS_ENDPOINT_URL`,
  `AWS_DEFAULT_REGION`, `AWS_EC2_METADATA_DISABLED=true`, `AWS_PAGER=""`, `BUCKET`, `envFrom` the
  backup Secret; image = the CR's `spec.backup.image` for pxc/ps, else
  `percona/percona-xtrabackup:8.0`. An HTTPS endpoint of this stack's SeaweedFS node gets Secret
  `<cluster>-dbcanvas-s3-ca` (Intranet CA + node certificate) at `/etc/dbcanvas-s3/ca.pem` with
  `AWS_CA_BUNDLE`. List `s3api list-objects-v2 --delimiter / --max-keys 500` (folders first,
  markers dropped, continuation as `after`); delete `aws s3 rm [--recursive] [--dryrun]` then prune
  empty directory nodes (≤ 8 levels, 500); download checks size first (> 64 MiB → 413 with an
  in-cluster copy hint), then streams `aws s3 cp s3://B/key -`. Keys with control characters, `.`
  or `..` segments or over 1024 bytes are refused. Responses carry the exact command.

**Contracts**
- `GET …/k3d/backups` → `{operator, namespace, cluster, backupKind, backupResource, restoreKind,
  restoreResource, storage, storageField, finalizer, restoreByName, repo, bucket, endpoint, secret,
  manifestDir, backups[], restores[], backupsError?, restoresError?}`; `POST …/k3d/backups {name?,
  storage?, retain, dryRun}`; `POST …/k3d/backups/delete {name, data}`; `POST …/k3d/restores
  {backup?, name?, storage?, options[], dryRun}` (≤ 8 options matching
  `^--[a-z][a-z0-9-]*(=…)?$`); `POST …/k3d/restores/delete {name}`;
  `GET …/k3d/backups/manifests[?name=]`. Mutations → `{ok, name, manifest, message, watch,
  archived?, apply?, warning?}`.
- `GET …/k3d/bucket?prefix=&after=` → `{bucket, endpoint, prefix, objects[{name, key, size,
  modified, dir}], after, more, pod, command, manifest, kubectl}`; `POST …/k3d/bucket/delete {key,
  recursive, dryRun}`; `GET …/k3d/bucket/download?key=`; `GET|POST …/k3d/bucket/toolbox` (POST
  `{action:"stop"}` deletes the pod).
- `k3dConfig` `backup*`, `pitr`; storage names `seaweedfs`, `seaweedfs-binlog`.

**Decisions**
- The store is recorded field by field — because the tab must work after the SeaweedFS node stops.
- TLS verification off in backup clients — because backup pods trust only their image's CA bundle
  and the traffic stays on the stack network.
- PG gets a second, AWS-shaped Secret — because pgBackRest reads only an ini and the toolbox needs
  `envFrom`.
- Binlogs get their own bucket — because two collectors in one bucket interleave streams; the
  replica starts with PITR off — because the seed restore replaces its GTID history.
- Every action is an archived manifest — so it can be re-applied on the node without DBCanvas.
  Object and data deletion are separate and the finalizer is set just before deleting — because a
  backup's finalizer depends on its creator. No restore is refused — this is a lab.
- The bucket work runs in a pod — so it uses the operator's own endpoint and credentials and every
  step is a copyable kubectl command; one long-lived pod — because a cold pod costs seconds.

**Pitfalls**
- Replacing `storages` without repointing every `storageName` (schedules and `pitr`, even when off)
  makes the operator reject the CR; the general rule must skip `backup.pitr`.
- `forcePathStyle` on an older CRD fails strict decoding; detect it from the release's files.
- pgBackRest has no plaintext S3.
- PG's `status.repo` is an object; `k3dRepoName.UnmarshalJSON` takes a string or `{name}`, or one
  object empties the table.
- Restore options become argv: no quotes, `$`, backticks, backslashes or newlines; manifest names
  with `/`, `\`, `..` or over 128 chars are refused.
- The AWS CLI verifies against certifi, not the system store; replace a pod without
  `AWS_CA_BUNDLE`. Without `AWS_EC2_METADATA_DISABLED` each call probes metadata for a minute.
- SeaweedFS keeps directory nodes after a recursive delete; prune them.

**Check** — k3d_test.go (`TestCRForcePathStyleFollowsTheOperatorVersion`, `TestCRTransformPITR`);
k3dbackup_test.go (`TestBackupManifestRetainArmsTheFinalizer`,
`TestRestoreOptionsRefuseAnythingButFlags`, `TestParseBackupListReadsPGsRepoObject`, …);
k3dbucket_test.go (`TestCleanBucketKeyRefusesTraversalAndControlCharacters`,
`TestBucketPodManifestMountsTheStoreCertificateOnlyWhenThereIsOne`, …).

### Cross-cluster PXC replication

**Build**
- Links (`k3dReplLinks`): a replication edge between two K3D frames both running `pxc` is one
  directed link Src → Dst (`bidir` set up one way). Channel `<srcCR>_to_<dstCR>` (non
  `[A-Za-z0-9_]` → `_`); object names `dbcanvas-seed-<src>-to-<dst>` and
  `dbcanvas-seed-restore-<src>-to-<dst>`. "source" wins when a frame is both.
- The source deploys with `exposePxc` = LoadBalancer and `replicationChannels: [{name, isSource:
  true}]`; the replica gets no channel.
- `reconcileK3DReplication` runs in its own goroutine whenever a pxc K3D frame exists. Per link
  (errors logged on Dst, never fatal):
  1. Wait for both frames' deployments running and both CRs ready.
  2. Seed when `replSeededFrom` is empty: delete the old seed backup; back up the source to
     `seaweedfs`; credentials (`k3dReplSeedSecret`: the replica's `<dst>-backup-s3` on a shared
     node, else `<dst>-seed-src-s3` with the source's keys); disable the replica's PITR; restore
     with `backupSource` = `{destination, s3: the source's status.s3 with credentialsSecret
     replaced, verifyTLS?}`; record `replSeededFrom`; wait ready.
  3. Read per-pod addresses: Services `app.kubernetes.io/instance=<cluster>` with a pod-name
     selector and a LoadBalancer ingress (10 s retries, 3 min).
  4. Merge-patch `spec.pxc.replicationChannels` to one channel `{name, isSource: false,
     sourcesList: [{host, port: 3306, weight: 100}…], configuration?}`; record role, channel, peer,
     sources on both ends.
  5. Poll `SHOW REPLICA STATUS FOR CHANNEL` in `<cluster>-pxc-0` (root password from
     `internal-<cluster>` inside the script) every 15 s for 5 min; then enable the replica's PITR
     when wanted and running.
  Both frames show configuring with a phase label throughout.
- Prune: a frame recorded as replica but not a Dst is patched with `replicationChannels: []`
  and its record cleared (`replSeededFrom` kept).
- SSL (`k3dReplSsl`, `k3dReplSslSkipVerify` on the replica): before `cr.yaml`
  `k3dReplProvisionTLS` issues `<cluster>-ssl` (CN `<cluster>-pxc`, pxc and proxysql names) and
  `<cluster>-ssl-internal` (CN `<cluster>-pxc-internal`, pxc and haproxy names) from the Intranet
  CA, with verification adding `<cluster>-pxc-{0,1,2}.<DOMAIN>` and every MetalLB IP; via
  cert-manager Certificates (3 years, 180 s waits) or, without it, signed locally as
  `kubernetes.io/tls` Secrets. Fatal on error. Channel `configuration` = `{sourceRetryCount: 3,
  sourceConnectRetry: 60, ssl: true, sslSkipVerify, ca: /etc/mysql/ssl-internal/ca.crt}`. With
  verification the source's pod IPs go to DNS (`replHosts`) and the replica dials FQDNs.
- Validation (`k3dReplIssues`): errors for a K3D frame on one end only, self, duplicate, non-pxc
  end, a missing SeaweedFS store, both ends' PITR in one bucket, Services exceeding `k3dPoolSize`
  (3 per-pod plus HAProxy 2 or ProxySQL 1), and with verification a repeated source CR name;
  warnings for version differences, PITR on Dst, non-LoadBalancer source, bidir, and always "the
  replica is replaced and held read-only".
- Re-seed (Dst only) clears `replSeededFrom` and runs the link in the background → 202
  `{status:"started", channel, message}`.

**Contracts** — `GET …/k3d/replication` → `{role, channel, peer, cluster, sources, seededFrom,
running?, ioRunning, sqlRunning, lastError, exposed, ssl, tlsCerts, tlsSans}`;
`POST …/k3d/replication/reseed`; `k3dConfig` `replRole`, `replChannel`, `replPeer`,
`replSources`, `replSeededFrom`, `replSsl`, `tlsCerts`, `tlsSans`, `replHosts`.

**Decisions**
- The replica's channel is added only after the seed — because an early channel auto-positions on
  purged GTIDs and fails with 1236. The seed runs once, guarded by `replSeededFrom` — because it
  destroys the replica's data; re-seed is explicit. Addresses are read after the seed.
- `backupSource` copied from the source's `status.s3` — because `backupName` resolves only inside
  one cluster and the copy keeps `forcePathStyle` and `prefix`; `storageName` is left out —
  because it would resolve against the replica's storages.
- No bidirectional replication — because the operator holds a replica read-only.
- Both ends' certificates from the Intranet CA — because the client checks the chain even with
  `sslSkipVerify`; `ca` is ssl-internal — because mysqld serves the internal certificate; IP SANs
  are the whole MetalLB block — because pod addresses are unknown in advance; issued before
  `cr.yaml` — because the operator does not regenerate existing Secrets.

**Pitfalls**
- Object names derived from the channel (underscores) are rejected; use cluster names.
- Delete the previous seed backup, or a re-seed restores stale data.
- `component=pxc` returns only headless Services; filter on the pod-name selector.
- The clusters do not exist when the phase starts; wait on deployment state.
- Prune with no links left and wait for a frame being re-provisioned; re-applying `cr.yaml` does
  not remove a patched channel.
- An incomplete `s3` gives "nil s3 backup status storage" and no Job.
- A channel `configuration` stops the operator filling retry defaults; state them.
- The operator's `tls.SANs` adds DNS names only; IP SANs need DBCanvas-made certificates.

**Check** — k3drepl_test.go (`TestK3DReplLinksResolveFrames`, `TestK3DReplValidation*`,
`TestK3DReplHostsSkipTheHeadlessServices`, `TestK3DReplRestoreManifest`,
`TestK3DReplPruneRunsWithNoLinksLeft`, `TestK3DReplSeedDeletesThePreviousBackupFirst`, …);
k3dreplssl_test.go (`TestK3DReplChannelConfig`, `TestK3DReplCertSpecs`, `TestK3DReplPoolIPs`, …).

### ClusterSync for MongoDB (PCSM)

Percona ClusterSync for MongoDB copies one MongoDB cluster into another. The shared helpers in
lcclustersync.go serve the operator sync here (k3dclustersync.go) and the Linux Client sync.

**Build**
- Shared: `pcsmEndpoints` lists running replica sets (as the set) and sharded clusters (one mongos
  each); `pcsmEnsureUser` creates `pcsm-source` (backup, clusterMonitor, readAnyDatabase) through
  mongosh; `pcsmURI` (lcclustersync.go) = `mongodb://<user>:<password>@<hosts>/?authSource=admin`
  plus `&replicaSet=<rs>` for a replica set; the operator sync's source is `k3dSyncSourceURI`
  (k3dclustersync.go) = `mongodb://<hosts>/admin[?replicaSet=<rs>]` without credentials, which come
  from a Secret; `pcsmLogLines`; the UI's `ClusterSyncProgress` and `phaseOf` (starting, cloning,
  catchup, replicating, paused, finalizing, finalized, failed, stopped).
- Operator sync (`k3dClusterSync`, `k3dClusterSyncSource` = a `psmrs` or `psmdb` frame), psmdb ≥
  1.23.0 (`psmdbHasClusterSync`, mirrored by `PSMDB_CLUSTERSYNC`). Validation: matching topology,
  vector search off, source major `8.0`; sharded sync warns as a tech preview.
- After the cluster is ready, `k3dStartClusterSync` waits for the source and creates (never fatal):
  source user; Secret `<cluster>-sync-source`; CR `<cluster>-sync` `{clusterName, image:
  percona/percona-clustersync-mongodb:0.9.0, mode: running, source: {uri, credentialsSecret}}`
  with replacement probes (exec curl of `127.0.0.1:2242/status`, 25 s; liveness 30 s with
  failureThreshold 20; readiness 15 s) and env `PCSM_CLONE_NUM_INSERT_WORKERS=2·cpus`,
  `PCSM_CLONE_NUM_READ_WORKERS=max(1, cpus/2)`, `PCSM_REPL_NUM_WORKERS=cpus` (`k3dCpus`); record
  `clusterSync` on every member.
- GET returns the sync, target, support, image, user, roles, `crTemplate` (`__SOURCE_URI__`), state
  DB and target pod, plus `sources[]` (with an `issue` each) without a sync, or CR status, `pcsm
  status`, pod phase and 40 log lines with one. Start: 409 when recorded or when the namespace
  holds a `psmdb-clustersync` DBCanvas did not create; drop the state database first. Stop: delete
  CR and Secret, wait ≤ 60 s for `<name>-pcsm` to go, drop `percona_clustersync_mongodb` on the
  target as `databaseAdmin`, clear the record (a failed drop → `note`). Mode: pause, resume,
  finalize patch `spec.mode`.
- UI (K3DClusterSync.jsx, server node): source picker, progress, "Stop and remove" with
  confirmation, "Do it by hand" steps from `crTemplate`; polls 3 s with a sync, 10 s without.

**Contracts** — `GET …/k3d/clustersync`; `POST …/k3d/clustersync/start {source}`;
`POST …/clustersync/stop`; `POST …/clustersync/{pause|resume|finalize}`; Deployment
`<name>-pcsm`; deployment config key `clusterSync`.

**Decisions**
- Image pinned to 0.9.0 — because operator 1.23.x is certified against it.
- Probes replaced — because `/status` can exceed 4 s mid-clone and a killed clone cannot resume.
- Workers sized from the frame — because PCSM sizes them from every host CPU and overruns the
  target.
- State dropped on stop and before start — because leftover state makes the next sync resume and
  crash-loop. Credentials live in a Secret, never the URI.

**Pitfalls** — deleting the CR leaves PCSM's state; a still-running PCSM rewrites its heartbeat, so
wait for it before dropping; never touch a sync applied by hand.

**Check** — lcclustersync_test.go (`TestK3DClusterSyncIssues`, `TestPSMDBClusterSyncEnv`,
`TestK3DClusterSyncCR`, `TestPCSMURI`).

### The K3D cluster panel

**Build**
- Frame endpoints resolve through `k3dRBACContext` (owned stack, `k3d` frame, first running server
  member; else 409). Creating or destructive actions log one line on the server's deployment log.
- Kubeconfig and users (k3d_rbac.go): admin kubeconfig = `kubectl config view --raw` with every
  `server:` → `https://k3d-<cluster>-serverlb:6443` (`k3dFetchKubeconfig`). Create user
  `{username, namespace, role}` (role view | edit | admin | cluster-admin, the last cluster-wide):
  RSA-2048 key and CSR made in Go; CertificateSigningRequest `dbcanvas-user-<user>-<unix>` (signer
  `kubernetes.io/kube-apiserver-client`, one year) approved by DBCanvas and deleted after; Secret
  `dbcanvas-user-<user>` in `dbcanvas-system` (label `dbcanvas.io/user`, annotations role,
  namespace, created-at) and a (Cluster)RoleBinding of the same name to the built-in role. List
  reads those Secrets; a user kubeconfig is rebuilt from the Secret and the cluster CA.
- cr.yaml form (k3dcrform.go; pxc, ps, psmdb, pg): built from the live CRD's storage version.
  Top-level properties expanded; nodes pruned to a JSON `raw` box as free-form, opaque (affinity,
  tolerations, topologySpreadConstraints, security contexts, lifecycle, sidecars, extraPVCs,
  imagePullSecrets, nodeSelector, annotations, labels), deep (≥ 7) or large (> 60 descendants);
  typed additionalProperties → `map`; int-or-string → string. Help from the CRD, else the
  `crFormHelp`/`crFormLeafHelp` tables. Groups cluster, database, proxy, backup, monitor, then
  "other". POST `{patch, dryRun}` wraps `{"spec": patch}`, always runs `kubectl patch --type merge
  --dry-run=server` first (failure → 422), applies, and logs changed paths only
  (`crPatchSummary`). The page sends a JSON merge patch (deleted key → null, arrays whole).
- Secrets & ConfigMaps (k3dobjects.go): lists give key names, sizes and binary flags, never
  values; one object decodes text values (valid UTF-8 without control characters other than tab,
  newline, CR); binary entries report size only. POST `{kind, namespace, name, set{}, remove[],
  dryRun}` (keys `^[-._a-zA-Z0-9]{1,253}$`) merge-patches `data`, server dry-run first, logging key
  names only. The page masks values until revealed and never sends binary keys back.
- Pods (k3dpods.go): `GET /api/stacks/{id}/nodes/{nid}/k8s/pods` → `kubectl get pods
  --all-namespaces -o json` (≤ 8 MiB, never cached) as `{namespace, name, phase,
  containers[{name, state, ready, init, clients[]}]}`. The pod console rides the node terminal
  websocket with `pod`, `namespace`, `container`, `shell` (auto | bash | sh | mysql | psql |
  mongosh) and runs `kubectl -n <ns> exec -i -t <pod> -c <container> -- /bin/sh -c <script>`.
  Clients probe and exec with credentials found in the pod (mysql: `/etc/mysql/mysql-users-secret/
  root` or `$MYSQL_ROOT_PASSWORD` as `MYSQL_PWD`; psql `-U postgres -w`; mongosh:
  `/etc/users-secret/MONGODB_DATABASE_ADMIN_*` or env), else print why and fall back to a shell.
  The menu offers clients by container name (`k3dPodClientsFor`).
- Tabs (K3DManager.jsx; tab kept per node): Overview, kubectl (copyable commands), Kubeconfig,
  Users, Operator (PGO, Everest or Percona variant with the Delve attach guide), and on the server
  node cr.yaml, Secrets & configs, Certificates, ClusterSync, Backups, Storage, Replication,
  Logical replicas, Diagnostics, each shown only for the operators that support it.

**Contracts**
- `GET …/k3d/kubeconfig` → `{kubeconfig, cluster}`; `GET|POST …/k3d/users`;
  `POST …/k3d/users/delete {username}`; `GET …/k3d/users/{username}/kubeconfig`.
- `GET|POST …/k3d/cr`: form `{kind, resource, group, version, cluster, namespace, operator,
  sections[], spec, status, groups[]}`, field `{name, path, type, items, enum, format, default,
  min, max, desc, help, fields, element, map, raw, rawWhy, required}`.
- `GET …/k3d/objects?kind=&namespace=`, `GET|POST …/k3d/object`; object `{kind, namespace, name,
  type, immutable, createdAt, labels, entries[{key, size, binary, value}]}`.
- `k3dApi(stackId, frameId)` (web/src/lib/stackApi.js), base `/api/stacks/{id}/frames/{fid}/k3d`.

**Decisions**
- Users live only in the cluster; the CSR is made in Go — because the k3s image has no openssl.
- The form comes from the cluster's CRD — because releases add and remove fields; boilerplate is
  pruned — because the PXC spec schema is about 200 KB; server dry run first — because the API
  server validates against the same CRD; paths logged, never values — because patches can carry
  passwords.
- Lists never carry values — so they are safe on a screen-share; binary is never round-tripped —
  because a DER blob through a text box corrupts silently.
- Pod clients read credentials inside the pod — so DBCanvas never handles the password; a failed
  client falls back to a shell — because the script is PID 1.

**Pitfalls**
- A kubeconfig with the loopback API address is useless from other nodes; rewrite to serverlb.
- Quantities stay strings, and a map of them has no `type`; count `x-kubernetes-int-or-string` as
  typed. Exempt top-level sections and elements from size pruning.
- `a.kubectl` puts argv in errors; patch arguments would leak, hence `kubectlQuiet`.
- A prompting probe hangs a blank console (`</dev/null`, `psql -w`); `exec bash` without
  `command -v` kills the terminal.

**Check** — k3dcrform_test.go (`TestCRFormPrunesTheCRD`, `TestCRFormQuantityStaysAString`,
`TestCRPatchSummaryNamesPathsNotValues`, …); k3dobjects_test.go
(`TestParseK3DObjectListHidesValues`, `TestK3DObjPatchEncodesPerKind`); k3dpods_test.go
(`TestK3DPodClientScripts`, `TestK3DPodConsoleRequest`, …); `make smoke`.

### Kubernetes endpoints for tools and simulators

**Build**
- Discovery (k8starget.go): per `k3d` frame, cached 20 s (`k8sInvalidateFrame` drops one). Needs a
  running server with operator and cluster name; forces the Docker engine; reads `svc`, `pods`,
  `endpoints`; node address = the server container's stack-network IP.
- `k8sClassifyService`: skip headless, port-less, unprefixed and `-dbcanvas` Services. A pod-name
  selector means a single member (role `member`); else the longest suffix in `k8sTiers`:
  `-pgbouncer` (app user), `-ha`, `-primary`, `-replicas`, `-rw`, `-ro`, `-pooler-rw` (app user),
  `-haproxy-replicas`, `-haproxy`, `-proxysql`, `-router`, `-pxc`, `-mysql`, `-mongos`, `-cfg`,
  `-rs0`, some marked preferred. Engine from the port name, else the number. PostgreSQL endpoints
  get `TLS: "require"`; app-user tiers a `-app` kind suffix.
- Address: LoadBalancer ingress; NodePort → node address + nodePort; ClusterIP → none with a
  `Why`, unless a `<svc>-dbcanvas` companion has one (`ExposedBy`). Exec route: a Running pod of
  the selector, or from Endpoints for selector-less Services; client container by engine;
  `k8sExecArgv` = `kubectl -n <ns> exec <pod> [-c <c>] -i -- argv…` in the server container.
- Credentials (`k8sCredentials`) from Secrets: pg/pgo `<cr>-pguser-postgres` and the app Secret;
  cnpg `<cr>-app`; pxc/ps `<cr>-secrets` `root`; psmdb the first complete admin pair, auth DB
  `admin`. No user → no endpoint.
- IDs: `<frameID>/<serviceName>`; tool target `k8s:<id>`. The database explorer uses network, else
  exec for PostgreSQL; the query and benchmark tools take reachable endpoints only
  (`listK8sSQLTargets`, `k8sResolveTarget` refusing with advice); the data generator follows
  `k8sDataGenUsable` (no `-app` tiers; PostgreSQL by exec on the primary; MongoDB by network, not
  config; never MySQL).
- Expose for tools (`POST /api/dbexplorer/expose|unexpose {connectionId}`): companion
  `<svc>-dbcanvas` with the same selector and port, label `dbcanvas.io/exposed-for-tools: "true"`,
  annotations `dbcanvas.io/exposed-source` and optionally `dbcanvas.io/exposed-for`, LoadBalancer,
  re-applied as NodePort when no IP arrives in 15 s. Unexpose deletes only labelled Services; a
  selector-less Service is refused with advice.
- Simulator targets (`simK3DTarget`): poll 2 s; engine from the operator; wait for the CR's `ready`
  (pgo exempt; cnpg by recorded status); pick pxc `<cr>-haproxy`/`-proxysql` then `<cr>-pxc-*`, ps
  `-haproxy`/`-router` then `-mysql-primary`, psmdb `-mongos` or the primary's own Service
  (`<pod>-ext` or `<pod>`, `directConnection=true`), pg/pgo `-pgbouncer` (user `<cr>`) then `-ha`
  (`postgres`), cnpg the recorded endpoint. `resolveService`: LoadBalancer or NodePort
  (`k3dNodeIP`), missing address → retry, ClusterIP → final error with `k3dExposeAdvice`. Results
  `DB_ENGINE` plus `MYSQL_DSN` (`?tls=false`), `POSTGRES_DSN` (`sslmode=prefer`) or `MONGO_URI`;
  `k3dExposedTiers` warns at design time when every tier is ClusterIP.
- Performance Sim (`perfSimK8sTarget`): each Running data pod gets an address (an existing Service
  with exactly its selector, else a companion with `ExposeFor="perfsim"`); MongoDB gets user
  `perfsim` (`root`, plus `directShardOperations` when present) on every replica set and mongos,
  password in Secret `<cr>-dbcanvas-perfsim`; the front door is the proxy, mongos or `<cr>-rw`,
  else the writer pod. Recorded `k8sFrame`, `k8sNamespace`, `k8sExposed`, `k8sMongoUser`;
  `clearPerfSimK8s` removes only what this sim owns.

**Decisions**
- Network and exec routes — because operator Services default to ClusterIP; load tools take
  network only — because a process per statement would time the process.
- Credentials from Secrets — so rotated and generated passwords work. Expose adds a second Service
  — because the operator reconciles its own back; NodePort fallback — because the pool is 8.
- Members offered individually as `member` — because the cache outlives a failover.
- Simulators wait for `ready` — because `k3dConfig` is recorded minutes before the database
  answers; ok and retry are separate returns — so ClusterIP fails at once and a pending
  LoadBalancer is waited for; ports by name — because numbers move; PSMDB dials the primary's own
  Service — because a driver given seeds rediscovers in-cluster names; MySQL via the proxy — so a
  failover is invisible.
- A dedicated `perfsim` MongoDB user — because no operator account can lock members, reconfigure
  and write its own database.

**Pitfalls**
- Longest suffix wins, or `-haproxy-replicas` reads as `-haproxy`; member Services are recognised
  by the selector first.
- Poolers know only application roles; PostgreSQL operators require TLS.
- `MYSQL_PWD` does not cross `kubectl exec`.
- k3d is always on Docker, even in hybrid stacks.
- A Kubernetes annotation key allows one slash.
- Never remove Services another sim shares or the Expose control made; an operator can pass through
  `error` while starting, so judge only at the deadline.

**Check** — k8starget_test.go (`TestK8sClassifiesAPerconaPGClusterTheWayItIsBuilt`,
`TestK8sExposeManifestMirrorsWithoutTouching`, `TestK8sLoadToolsOnlyOfferWhatTheyCanDial`,
`TestK8sDataGenOffersOnlyTheEndpointThatTakesWrites`, …); simtarget_k3d_test.go
(`TestResolveServiceRetryability`, `TestK3DResolvedDSNs`, …); perfsim_k8s_test.go.

### Cluster dumps and Operator Summary

**Build**
- Capture (`opscapture.go`; endpoints in `opscaptureapi.go`): a helper container
  `helperName("k8scollect", …)` from `k8sCollectorImage()` beside the cluster, removed on every path;
  kubeconfig written by exec to `/capture/kubeconfig.yaml`; `pt-k8s-debug-collector` with double-dash
  flags; whichever `cluster-dump*` archive appeared is read back. The cluster is a K3D or Kubeadm one of
  a stack, one added to Kubernetes States, or any other by a kubeconfig used once and never stored.
  `k8sCollectResource`: pxc, ps, psmdb as is; pg → `pgv2`; others → `none`. 20-minute timeout.
- On its way to disk the archive is copied member by member (`opscapturetrim.go`), leaving out what the
  options exclude. On clusters DBCanvas runs, `dbcanvas-extra/` is added (`opscaptureextra.go`): logs of
  containers that ended, Services with endpoints, field managers, volume use, names of Secret keys. What
  cannot be read there is a warning, never a failed capture.
- Kept in `<dir(DB_PATH)>/k8sdumps` with a `k8s_dumps` row and what is said about it in `k8s_dump_about`
  (`opsarchive_keep.go`); it outlives its stack. A deleted one is in the trash for 24 h; retention by age
  or total size, with "keep for good" exempt. Uploads are kept the same way (8 GiB each, 50 GiB
  together); the same file opens the capture it already is.
- Captures by themselves: `opswhen.go` (a cluster leaves ready, a pod restarts, a backup fails; one
  capture, then 30 min of rest) and `opsseries.go` (every N minutes, at most 300 over 7 days).
- Image `dbcanvas-k8scollector:debian-12-<arch>-<imageRelease()>`: percona-toolkit
  `v${TOOLKIT_VERSION}` (3.7.2) cross-compiled on `$BUILDPLATFORM` (`pt-k8s-debug-collector`,
  `pt-mongodb-summary`) plus `pt-mysql-summary`, on `debian:12-slim` with mysql and postgresql
  clients and kubectl `v1.34.1`; a build step checks `--version`. `make k8scollector-image`, part
  of `make images`, in extraimages.go and scripts/registry.sh.
- `readOpArchive`: read as a stream (`opsarchive.go`), regular files, ≤ 256 GiB uncompressed, paths
  cleaned and cut after `cluster-dump/`; empty or non-gzip input is an error. YAML is kept whole, up to a
  budget; logs share 56 MiB in memory, the largest as their first and last lines, with what was left out
  on disk in compressed blocks so that the file viewer shows any line. `parseOpDump` builds nodes,
  workloads, pods (`podProblem`: waiting reason other than ContainerCreating/PodInitializing,
  OOMKilled, `Error`, `Restarting`, not Ready, Pending with reason; plus a 12-line log tail), CRs with
  components (`crComponentsFrom`: one object or a map) and secret references, grouped operator
  error lines (top 25), images, certificates, a secrets reference graph (never values), backups,
  storage, deployment identity from the operator image, Galera state, pod summaries, backup logs
  (`opBackupLogFailRe`), schedules, config, rollouts, budgets, RBAC, logs, findings and verdicts.
- Logs: `opLogInputs` (≤ 64 MiB, system namespaces skipped) feeds events (engine `k8sevents`),
  `<pod>/logs.txt` as `<pod> (stdout)`, `<pod>/<container>.log` and MySQL logs into Log Summary's
  builder (`lsBuild`); `opDigestLogs` keeps counts, findings and the 20 worst events; `opAnalyse`
  registers a Log Summary bundle and sets `logs.bundleId`, for uploads too.
- Findings (`critical|warning|note`): node not Ready, short workload, pods in CrashLoopBackOff,
  OOMKilled, image pull or config errors, Unschedulable or Evicted, CR not ready or in error,
  operator error groups, failed backups or running backups with failing pods, expired certificates,
  unbound PVCs, backup-log errors (critical); cordoned or pressured nodes, other pod problems,
  short components, certificates within 30 days, Galera without a safe member, suspended CronJobs,
  blocked PDBs, stuck rollouts, a capture taken while pods were starting (warning); running
  backups, seqno -1, collector errors, missing server logs (note). Verdicts: nodes, workloads,
  pods, backups, certs, operator.
- One capture opened (`opscore.go`: `opsCase`): the files, the objects with the line each begins at, and
  their graph. Every part reads it, and every text that leaves goes through a mask that keeps line
  numbers.
- Problems (`opsproblem*.go`): one cause with everything that follows from it, made from the findings
  (`opsfinding.go`): a chain whose steps are recorded, inferred by a named rule or missing; evidence by
  file and line; what to do, what else fits, what would settle it. `opsaccount.go` writes the paragraph
  and the seven checks.
- The other parts: the databases' own view per engine laid beside Kubernetes' (`opsdb*.go`,
  `opsjoin.go`); configuration rules and the support matrix (`opslint*.go`, `opsmatrix.yaml` written by
  `scripts/opsmatrix.py`); needed permissions (`opsrbac.go`); certificates and Secrets by name
  (`opssecurity.go`); schedules, recovery points and restores (`opsbackup*.go`); everything with a time
  on one clock (`opstime*.go`); the operator's messages and passes (`opsoperator*.go`); known issues
  (`opsknown.yaml`); search (`opssearch.go`).
- Two captures (`opscompare.go`): problems new, still there and gone, and the earliest change. Is it
  still true (`opsstill*.go`): each problem's question asked of the running cluster, or as a read-only
  script whose output is pasted back. Deploy a copy (`opscopy.go`): a stack file for a K3D cluster with
  the captured resource, every change listed; `opsmake.go` brings a problem about, only on a cluster
  recorded as such a copy.
- Out: case note, report as Markdown, PDF or JSON (`opsnote.go`, `opsreport.go`, `opspdf.go`), evidence
  in an investigation (`opsevidence.go`).
- UI: the panel's Diagnostics tab (`K8sCollectorCard`) starts a capture and lists kept ones with
  Download and Operator Summary (handoff `op.dump`). Page `OperatorSummary` (`#diagnose/k8s-dump`,
  `pages/opsum/`): tabs Overview, Timeline, Objects, Database, Operator, Backups, Security,
  Configuration, Files. CLI `dbcanvas opsummary`, which reads a file with no service running.

**Contracts**
- Table `k8s_dumps(id, stack_id, frame_id, cluster, operator, captured_at, size_bytes, note,
  path)`; JSON `{id, stackId, frameId, cluster, operator, capturedAt, sizeBytes, note,
  stackName?}`; `captureState {status: idle|running|done|error, message, started, finished,
  name}`.
- `GET|POST …/k3d/collect`, `GET …/k3d/collect/dumps`, `GET /api/k8sdumps/{did}/download`,
  `DELETE /api/k8sdumps/{did}`; `GET /api/opsummary/dumps`, `POST /api/opsummary/dumps/{did}`,
  `POST /api/opsummary/upload`, `POST …/k3d/opsummary`; the tabs' `/api/opsummary/…` reads take the
  capture as `src`: [docs/API_REFERENCE.md](docs/API_REFERENCE.md). What `dbcanvas opsummary read --json`
  and `GET /api/opsummary/read` print is in `opstypes.go`.
- Model of `opsummary.go`: `{source, capturedAt, kubernetes, collector, deployment{…}, images,
  secrets, backups, certs, storage, galera, podSummaries, backupLogs, schedules, config, rollouts,
  budgets, rbac, nodes, namespaces, workloads, pods, crs, operators, findings, verdicts,
  logs{sources, events, findings, worst, bundleId}, collectorErrors, available{…}}`.

**Decisions**
- The collector runs in its own container — because rancher/k3s is busybox and the per-pod
  summaries need real clients; the kubeconfig goes in by exec — because a bind mount needs a host
  path. Tools built from source — because no arm64 package exists.
- Double-dash flags, any `cluster-dump*` name — because 3.7 requires both; pg → `pgv2` — because
  `pg` collects the v1 group and yields no CRs.
- Tarballs on disk beside SQLite, indexed in the DB — so reads and backups carry no blobs.
- Logs go through Log Summary's builder — so every log rule applies to a dump.
- Running-and-Ready pods with restarts are still reported, and a Running backup with failing pods
  is critical — because captures land between restarts and the CR can stay Running.
- A problem, not a list of alerts — because one member killed for memory otherwise reads as five.
- What the capture lacks is said, with what that costs — because silence reads as health.
- Nothing is ever run on the captured cluster except a capture and reads — advice is a command to copy.

**Pitfalls**
- Single-dash flags break on 3.7; `--resource pg` gives an empty CR file.
- Remove the helper container on every path; the 20-minute timeout covers port-forwarding into
  every pod.
- Read both CR component shapes; leave backup and restore CRs out of the CR list; ignore the
  collector's `tar: … Cannot stat` noise; read only the operator's own container.

**Check** — k8sdiag_test.go (`TestK8sCollectResource`, `TestK8sDumpStoreRoundTrip`);
opsummary_test.go over `app/testdata/cluster-dump*.tar.gz` (`TestOpSummaryReadsARealArchive`,
`TestOpSummaryReadsNestedCRComponents`, `TestOpSummaryRegistersLogsForAnUpload`, …);
opscapture_test.go `TestOpsCaptureCommand`; opsarchive_test.go `TestOpsArchiveKeepsBothEnds`;
`TestOpsAccountReal`, `TestOpsProblemDump`, `TestOpsCompareLab`, `TestOpsStillScript`,
`TestOpsLintMatrixData`, `TestOpsCopyFixtures`, `TestOpsWhen`;
`make k8scollector-image`; smoke 'operator summary: …'.

### Kubernetes States

**Build**
- A source is one string (k8ssource.go): `live:<stack>/<frame>`, `kc:<id>` (k8skubeconfig.go), `dump:<id>`
  (captures and uploads, k8suploads.go), `rec:<id>` (k8skept.go). Each becomes a `k8sMoment`
  (k8smoment.go); `k8sBuildBoard` derives the board from it with pure functions: relations (k8sgraph.go),
  because of (k8sbecause.go), reasons and stuck notes (k8swhy*.go), roles (k8sroles.go), usage
  (k8susage.go), nodes, volumes and risks (k8snodes.go), fit (k8sfit.go), operations (k8soperations.go).
- Tones `ok|warn|bad|done` (k3dstates.go, k8skinds.go): an object takes the worst prop tone by rank
  "" < done < ok < warn < bad. Values are toned only under state keys (`k3dIsStateKey`,
  `k3dStateWords`); conditions True are skipped, False warn (bad for ready, available, healthy).
- One watcher per cluster (k8swatch.go), started by the first viewer: list then watch of every kind over
  one HTTP/2 connection (k8sapi.go, through the stack's dialer), 200 ms batches, metrics every 15 s. After
  three failures it samples with `kubectl` every 5 s for a while and then tries again. It stops 10 min
  after the last viewer unless kept or an alarm waits.
- Journal (k8sjournal.go): `journal.jsonl`, `objects.bin` (gzip members by offset), `metrics.jsonl` in
  `k8sstates/live/<id>`; 2 h and 50 MB, trimmed at a fifth over, the objects at the cut kept as `base`.
  `moment(ms)` rebuilds a cluster. Explanations k8sdiff.go, strip and away k8stimeline.go, compare
  k8scompare.go, evidence k8sevidence.go.
- Logs (k8slogs.go, k8slogfollow.go, k8slogsources.go, k8sloglines.go): merged pages with cursors, read
  from the API server; events grouped in k8sevents.go; `logcode` greps the operator's source on the node.
- Alarms (k8salarms.go) are rows of `k8s_alarms` looked at after every rebuild. Database readings
  (k8sdbread.go) run `kubectl exec` with what is in the container; off by default. Labs k8slabs.go.
- Page: `pages/K8sStates.jsx` is the shell, `pages/k8s/*` the views and panes given one `ctx`,
  `useBoard.js` the socket and replay, `lib/k8sBoard.js` the model, the query line and the address,
  `lib/k8sTime.js` the recording, `lib/k8sLogs.js` the stream. CLI: cmd_k8s.go.

**Contracts** — [docs/API_REFERENCE.md](docs/API_REFERENCE.md), Kubernetes States. The one-sample endpoints
(`/api/k3d/states/targets`, `…/k3d/states`, `/logs`, `/manifest`) stay; names must match
`k3dDNSSubdomain`, kind `^[A-Za-z][A-Za-z0-9.-]{0,62}$`.

**Decisions**
- Tone only from the object's own status, per property — because a board that reddens on noise is
  ignored. Everything worked out is a note beside the card.
- Watch through the API server, not `kubectl --watch` — because twenty kubectl processes on the node cost
  what twenty streams of one connection do not, and it works for a cluster by kubeconfig.
- Reasons, roles and operations are pure functions of a moment — so a capture, a recording and now give
  the same answer and each is tested from a fixture.
- Masking happens where an object enters (`k8sKeep`), not where it is shown — so nothing later can leak it.
- Kept recordings are copies in their own folder — because the live one is trimmed.

**Pitfalls**
- Journal time never runs backwards: a bookmark on an earlier moment has its time in `until`.
- A lead sentence never holds an age, or every board would be a change.
- An event that expires has not unhappened: a DELETED event is ignored.
- An import is untrusted: known names only, size limits, every object decoded and masked again.
- Compare by uid first, then by name; drop what differs only because the object is another one.
- Starting the tone at ok makes completed pods green; a bad document must not drop the pods.

**Check** — k3dstates_test.go, k8s*_test.go over `app/testdata/k8sstates/*.tgz` and the fixtures they build;
`make smoke` ('k8s …'); browser smoke `K8sStates`.

### Operator Debugger

Watches an operator from outside, and runs a Percona operator under Delve to trace, stop and read it from
a page in DBCanvas. User guide: [docs/OPERATOR_DEBUGGER.md](docs/OPERATOR_DEBUGGER.md).

**Build**
- `k3dDebugOn(f)` = `k3dDebug` and an operator in `k3dDebugProfiles` (others: designer warning, no
  debugger). Profiles: pxc container `percona-xtradb-cluster-operator`, `./cmd/manager`, env
  `PXCO_LEADER_ELECTION_ENABLED=false`; ps `manager`, `./cmd/manager`; psmdb
  `percona-server-mongodb-operator`, `./cmd/manager`; pg `operator`, `./cmd/postgres-operator`, CGO,
  env `PGO_CONTROLLER_LEADER_ELECTION_ENABLED=false`.
- At create, unless `k3dDebugNoPublish`: `--port <CONTAINER_BIND_IP>:<k3dDebugPort|40000>:30400/
  tcp@server:0`; a privileged port is an error, a published one warns, and provisioning re-checks.
- `k3dInstallDebugger`, after `bundle.yaml` and before `cr.yaml`, never fatal (`debugStatus` =
  "listening" or "not attached: <err>"): build with `golang:<go.mod major.minor>` (volumes
  `dbcanvas-go-mod`, `dbcanvas-go-build`; source at `/go/src/github.com/percona/<repo>`;
  `-gcflags="all=-N -l"`; the `go list -deps` files of modules and std into `src/{mod,std}`; `GOARCH` from `k8sPlatform()`, cross gcc for cross-arch CGO; Delve
  `DLV_VERSION`, default latest); copy the output to `/opt/dbcanvas-debug` on every k3s node; add
  `--leader-elect=false` when the main package's source names it; strategic-merge patch
  (`shareProcessNamespace`, hostPath mounted read-only at `/dbcanvas-debug`, command `dlv exec
  … --headless --listen=:40000 --api-version=2 --accept-multiclient --only-same-user=false
  --check-go-version=false --continue`, probes null, limits 2 CPU / 2Gi,
  `readOnlyRootFilesystem=false`, `SYS_PTRACE`, sidecar `dbcanvas-debug-watchdog`); rollout status
  300 s, the saved release spec put back on failure; Service `<deployment>-delve` (NodePort 30400,
  `publishNotReadyAddresses`, the Deployment's own selector), applied before the patch. The patch also
  sets `replicas: 1` and strategy `Recreate` (no lease: two operators must never overlap) and saves
  template, strategy and replicas in the annotation `dbcanvas.io/release-spec`.
- Build cache (opdbuild.go): `<dir of DB_PATH>/opdebug-builds/<op>-<ver>-<arch>-<hash>/{bin,src}.tar.gz,
  meta.json}`, keyed by recipe, operator, version, arch, Go, Delve and a hash of the source outside
  `deploy/`; 8 builds or 1.5 GB, last used longest ago out; one build per key at a time.
- Dependency source: `/opt/dbcanvas-debug/src/{mod,std}` on the server node only; `opdDepRel` names a
  compiled path `mod:…` / `std:…`, `opdDepRead` reads it.
- Make / unmake on a running cluster (opdmake.go), K3D and Kubeadm: operator found by its image
  (opdoperator.go), state in the nodes' config (`opdMade`, `opdJob`), every step repeatable,
  `opdMakeResume` at startup starts an interrupted job again (at most twice). Unmake: Service, JSON
  patch of the template under Recreate, rollout, strategy and replicas, files.
- Watchdog (10 s): no ESTABLISHED socket on port `9C40` and the operator in state `t` → pipe
  `clearall`, `exit -c`, `n` into `dlv connect 127.0.0.1:40000`.
- The unit is the pass: one run of one controller's `Reconcile` for one object (opdtypes.go). Three
  levels, and a snapshot:
  - Watch (opdwatch*.go) touches nothing: the operator's `/metrics` every second, its log grouped by
    `reconcileID`, and the journal of the Kubernetes States watcher are put together into passes, with
    why each ran marked read or inferred. It stops 2 min after the last reader.
  - Trace (opdtrace*.go): ready-made groups of markers (steps, API writes, database, exec; reads off at
    first). A hit notes the time and the values named; YAML, diffs and sentences are made after the
    operator runs again. The budget (opdtracebudget.go) takes the busiest markers off when they hold the
    operator for more than 10 % of five minutes or are hit over 500 times a second.
  - Step (opdsess.go, opdsessval.go, opdsesswatch.go): stops, stepping, values, edits, stop when a value
    changes.
  - Snapshot (opdsnap*.go): one pause, what every goroutine is for and waits on.
- Delve client (opdebugrpc.go): JSON-RPC, API version 2, on the port DAP would use. The app dials the
  first node `InternalIP` (`k3dNodeIP`) on the NodePort through `stackDial`; the host port is for IDEs.
- Session (opdsess.go), one per operator for every viewer: one goroutine, `loop`, owns the execution and
  is the only one that lets the operator run; everything else asks it through `with()`. A stop nobody
  touches ends after 5 min; the last viewer leaving takes the markers out and lets it run, at once when
  stopped, after 20 s when running. One person drives, another can take over. A stop longer than a minute
  is written to the stack's Activity.
- Values (opdval*.go): times, quantities, errors and Kubernetes objects as they are written; masked by
  name and by type until revealed, which is logged; compared with the stop before and with the cluster.
- Source (opdsrc*.go): one release parsed with `go/parser`, without a type checker; what cannot be known
  from the text is marked approximate. Also from a log line to the statement that wrote it. The map
  (opdmap.go) lists each controller's steps by hand, with those the source adds.
- Make it reconcile (opddo*.go): each action worked out into the exact kubectl lines, shown, then run.
  Recipes (opdrecipes.go, opdrecipejudge.go): a question with its markers, what sets it off and what to
  expect.
- Kept (opdkeep*.go): traced passes in `<data>/opdebug/<source>/passes-*.jsonl.gz`, masked, 200 MB and 14
  days per operator; what a person keeps stays; reports as Markdown; evidence in an investigation.
- API: `/api/opdebug/…` (opdapi.go and the parts' files); the socket needs a write token, what only
  watches is plain GET. k3ddebugapi.go still answers the cluster panel's targets, source and reconcile.
- Page `OperatorDebugger` (`#diagnose/k8s-debugger`, `pages/opdebug/`): tabs Passes, Step, Goroutines,
  Effects, Recipes and By hand. The cluster panel shows "Open debugger", a VS Code `launch.json` (attach,
  remote, 127.0.0.1:<debugPort>, substitutePath → `debugBuildDir`) and `go.toolsEnvVars`. CLI
  `dbcanvas operator`.

**Contracts**
- Design `k3dDebug`, `k3dDebugPort`, `k3dDebugNoPublish`; `k3dConfig` `debugPort`,
  `debugNodePort`, `debugBuildDir`, `debugGoarch`, `debugStatus`.
- `GET /api/k3d/debug/targets`; `GET …/k3d/debug/sources`; `GET …/k3d/debug/source?path=` →
  `{path, buildPath, content}`; `GET …/k3d/debug/ws`; `POST …/k3d/debug/reconcile`. A WebSocket
  outside the share group needs write scope. `GET /api/opdebug/ws?src=live:<stack>/<frame>|kc:<id>`.
- State `opdState{status, level, reason, detail, stop, stops[], markers[], groups, trace, idleSeconds,
  stoppedMs, allowCalls, stopOnPanic, stopOnError, queues[], halted[], viewers[], driver, target,
  version, …}`. Env `DLV_VERSION`, `CONTAINER_BIND_IP`.

**Decisions**
- Rebuild unoptimised from the release source — because the release binary is optimised and
  stripped; binaries by hostPath on every node with the stock image — because the operator derives
  init-container images from its own and a missing hostPath blocks the pod; native builder
  cross-compiling — because emulation is slow; upstream build path — so one substitutePath maps it.
- `--continue` — so the cluster deploys unattended; a fixed port bound to `CONTAINER_BIND_IP` —
  because k3d maps ports only at create and a debugger port is remote code execution;
  `--only-same-user=false` — because NodePort traffic comes from the node address.
- Leader election off, the flag detected from source — because a halted manager loses its lease
  and exits, and an unknown flag also exits.
- Probes nulled, limits raised, rootfs writable, process namespace shared — so a halted pod is not
  killed, Delve has room and /tmp, and the watchdog sees process state. The watchdog clears before
  resuming — so it does not re-hit the breakpoint.
- Delve's JSON-RPC, not DAP — because DAP answers a logpoint with a line of text, lists goroutines
  without what they wait for, and cannot load a value to a chosen depth in one request. One owner of the
  execution — because Delve serves one blocking command at a time and answers nothing else meanwhile.
- Watch first — because a stopped operator is not the operator somebody wanted to look at.
- Function calls opt-in — because they run code in the operator.
- Source read from the node's unpacked tarball — so lines match the running binary.

**Pitfalls**
- A wrong container name in the strategic merge adds a second container; check the image is
  non-empty.
- Read `go.mod` by full path (suffix matching finds `.github/linters/go.mod`); the pg operator needs
  CGO; the tar's top entry must match `/opt/dbcanvas-debug`; busybox has no bash or `find -printf`.
- `kubectl logs deployment/…` may pick the old pod; read the newest with `--limit-bytes`.
- `/proc/net/tcp` ports are upper-case hex.
- Never let a second goroutine send a command to Delve: it blocks until the operator stops.
- Do as little as possible at a hit, because every thread stands still; keep the order in one worker.
- On arm64 a watched value halts the thread before the write; run the instruction, then compare.
- Attaching must not use the request's context.

**Check** — k3ddebug_test.go (`TestK3DDebugPatchJSON`, `TestK3DDebugLeaderElectFlag`,
`TestK3DDebugPortHexMatchesListener`, …); k3ddebugapi_test.go (`TestDebugResolveTarget`, …);
opdwatch_test.go `TestOpdWatchRuns`; opdtrace_test.go; opdtracebudget_test.go `TestOpdTraceBudget`;
opdsnap_test.go `TestOpdSnapVerdicts`; opdsrc_test.go `TestOpdSrcFromLog`; opdmap_test.go
`TestOpdMapResolves`; opdmake_test.go `TestOpdDepPatchAndBack`; opddo_test.go `TestOpdDoEveryAction`;
opdkeep_test.go `TestOpdKeepSurvives`; opdtouched_test.go `TestOpdRoutesDocumented`; live tests with
`DLV` set to a dlv binary (opdsess_live_test.go).

## Data tools

The data tools talk to the databases of running stacks from the DBCanvas process: the Database
Explorer browses and queries, the Data Generator fills tables, Query Runner and Benchmark put load
on a server, and Sample Client Code writes and runs client programs on a Linux Client. Every tool
names a database by an opaque id that the server resolves against current deployments on each
request; no credential reaches the browser.

### Shared node and target picker

**Build**
- The shared target is `{stackId:number, nodeId:string, label?, engine?}` in sessionStorage
  `dbcanvas.target` (`lib/sharedTarget.js`): a reload keeps it, a new browser window starts empty.
  `setSharedTarget` notifies listeners with `{follow}`; an unchanged value without `follow` is a
  no-op. The shell sets it from `?target=` with `follow: true`.
- `TargetPicker` (`components/TargetPicker.jsx`) is the one picker for every tool that talks to a
  database. A target is `{key, stackId, stackName, cluster?, node{id,label,type}, endpoint?,
  kind: node|cluster|proxy, engine?, hint?, disabled?, reason?}`, written one way everywhere:
  "stack › cluster › node › endpoint" (`targetLabel`). Grouped by stack, then cluster (the whole
  cluster first), proxies last.
- `adopt` starts the picker on the shared node when it is usable; a tool that already has a node
  switches when the shared node changes with `follow`. `multiple` ticks several; one ticked alone
  becomes the shared node. A proxy endpoint (`via`) is never the shared node.

**Contracts** — sessionStorage `dbcanvas.target`; tool target keys are `<stackId>:<targetId>`
where the target id may itself contain colons (`k8s:…`, `proxy:…`), so a key is split on the
first colon only.

**Check** — smoke/render.jsx 'shared: one target label everywhere, proxies and whole clusters
included', 'proxies are targets of their own: listed as proxies, and never the shared node';
smoke/browser.jsx `driveTargetPicker`.

### Database Explorer: model and connection ids

**Build**
- Five engine families: `mysql` (PS, PXC, MySQL CE, MariaDB, Group Replication members, and
  everything behind HAProxy, ProxySQL or MySQL Router), `postgres` (pg, Patroni, repmgr, pgstream,
  Spock, PMM's internal PostgreSQL), `mongodb`, `valkey`, `clickhouse` (PMM Query Analytics only).
- Each engine implements `dexAdapter`: `Capabilities, Version, TestConnection, ListDatabases,
  ListSchemas, ListObjects(database, schema, folder, cursor, filter), DescribeObject,
  Query(dexQueryRequest), Close`. An adapter is opened per HTTP request and closed with it
  (`dexWithConnRW`), or belongs to a tab's session with its connection pinned (below); there are no
  shared pools.
- Capabilities (`dexCapsFor`): base `schemaBrowser, charts, queryCancel`. mysql adds sql, explain,
  transactions, multiResult, editableRows = !readOnly; postgres the same plus `schemas`; clickhouse
  sql and explain, never editableRows or transactions; mongodb documents, explain, editableRows =
  !readOnly;
  valkey keyValue, editableRows = !readOnly, charts and queryCancel off. A Kubernetes exec endpoint
  has queryCancel off.
- Connection id = `<stackId>~<shape>[~target][~extra]` (`dexRef.String`, `dexParseID`): 3 or 4
  parts, stack id a positive decimal. Shapes: `n` node; `aio` All-in-One instance (extra =
  instance); `hap` HAProxy (extra `write|read`); `pgb` PgBouncer (extra `pool`); `psq` ProxySQL;
  `rtr` MySQL Router (extra `rw|ro`); `rs` MongoDB replica set (target = frame); `vkc` Valkey
  cluster (target = frame); `ppg` PMM PostgreSQL; `pch` PMM ClickHouse; `k8s` (target = frame,
  extra = Service). Segments match `[A-Za-z0-9._-]`, at most 128 characters, not all dots
  (`dexSafeSegment`).
- `dexConnection` (browser DTO): id, stack, node id, label, engine, kind, product, version, group,
  role, preferred, host, port, hosts, status, readOnly, unlockable, policy, warning, note,
  capabilities, user (name only), exposable, exposedBy, transport (`network|exec`). No password.
- Result `dexResult{engine, sets[], durationMs, warnings, metadata, error, limit, readOnly,
  unlocked}`; `dexResultSet{kind rows|affected|explain|documents|reply, columns[{name,
  databaseType, semanticType}], rows [][]any, rowCount, affectedRows, insertId, truncated,
  statement, message, documents[], payload}`.
- Semantic types (`dexSemanticOf`): string, number, integer, boolean, datetime, date, time, json,
  binary, array, document, unknown. Strip `Nullable(..)`, `LowCardinality(..)`, size suffixes and
  MySQL's `UNSIGNED`/`SIGNED`/`ZEROFILL` before classifying.
- Cells (`dexCell`): SQL NULL → JSON null; bytes → `{"__dbx":"binary", b64, len, hex}` (hex of the
  first 32 bytes) when the column is binary or the bytes are not text (NUL, control characters,
  over 1 MiB); |int| > 2^53, NaN and Inf → `{"__dbx":"bignum", text}`; times → UTC
  `2006-01-02T15:04:05.000Z07:00`.
- Errors `dexError{engine, message, code, name, sqlState, position, detail, hint, elapsedMs,
  display}`; `display` is the line the native client prints (MySQL `ERROR 1146 (42S02): …`,
  PostgreSQL `ERROR:  <sqlstate>: …`, ClickHouse `Code: N. msg (NAME)`, Valkey `TOKEN: msg`).
  DBCanvas codes: `DBX_READONLY`, `DBX_MULTI`, `DBX_CONFIRM`, `DBX_EDIT`, `DBX_NO_IDENTITY`,
  `DBX_TIMEOUT`, `DBX_CANCELED`.
- Limits (`dexClampLimit`, `dexClampTimeout`): rows default 500, max 50,000; timeout default 30 s,
  max 300 s. Every row-returning path goes through the clamp, View Data included.

**Contracts** — `dexQueryRequest`: `connectionId, queryId, database, schema, sql, command,
mongo{collection, operation find|aggregate|count|indexes|stats|command, filter, projection, sort,
pipeline, skip}, limit, offset, explain, timeoutS, allowWrites, selection`.

**Decisions**
- The browser holds only an opaque id and no endpoint accepts a host, user or password — because
  every request re-resolves the id and credentials never leave the process.
- Rows are positional arrays — because a SQL result can repeat a column name.
- Wide integers and binaries get wrapper objects — because `JSON.parse` rounds past 2^53 and raw
  bytes render as mojibake.

**Pitfalls**
- The MySQL driver names unsigned types `UNSIGNED BIGINT`; strip the modifier or the column is
  classed as string (left-aligned, text sort, not chartable).
- MySQL returns every string column as bytes; check whether bytes are textual (`dexLooksTextual`)
  or VARCHARs render as binary.

**Check** — dbexplorer_test.go `TestDexConnectionIDRoundTrips`,
`TestDexConnectionIDRejectsNonsense`, `TestDexSemanticTypesCoverThreeEngines`,
`TestDexCellKeepsNullBinaryAndWideIntegersHonest`, `TestDexTimestampsFormatOneWay`,
`TestDexLimitsAreClamped`, `TestDexCapabilitiesDescribeWhatAnEngineCanActuallyDo`.

### Database Explorer: discovery and resolution

**Build**
- `dexConnections` walks every stack (`ListStacks`, then `GetStack` per stack because the list
  omits the design), builds endpoints with `dexStackTargets`, groups them per stack under headings
  in first-seen order (`MySQL / PXC`, `PostgreSQL`, `MongoDB`, `Valkey`, `ClickHouse`,
  `PMM Server`, `Kubernetes operators`), preferred first, then by label.
- `dexStackTargets` takes only deployments that are running with a container id:
  - Nodes: `aio` → one target per instance (`aioTargetableInstances`, `aioInstanceCreds`); `pmm` →
    two PMM targets (below); otherwise the engine from `scEngineOf(type)`. MongoDB config servers
    are skipped. Frame members are labelled `<frame> · <node>` with role `member`; a standalone node
    has role `primary` and is preferred. Notes for mongos (role `router`, preferred), replica-set
    members, Valkey cluster shards, and replicas (role `replica`, "writes will be refused here").
  - Frames: `psmrs` → the whole replica set (`rs`, dialled through its first running member, label
    `<frame> (replica set)`, preferred, `hosts` = every member FQDN); `valkeycluster` → the whole
    cluster (`vkc`, seeded from the first shard); `innodb`/`mysqlceinnodb` → Router `rw` on
    `routerRWPort` (preferred) and `ro` on `routerROPort`, dialled on the first running member.
  - Fronting nodes: `haproxy` → write port (`haproxyWritePort`, preferred) and read port
    (`haproxyReadPort`) for MySQL or PostgreSQL backends, dialling HAProxy's container with the
    backend's account; `pgbouncer` → the wildcard pool only (`pgBouncerPort`, preferred, account
    of the backend); `proxysql` → the client port (`proxysqlMySQLPort`, preferred) as the cluster's
    application user (`scCredentials`).
  - Kubernetes operator endpoints (below).
- Accounts (`dexCredentials`): MySQL `pxcSecrets.AdminUser`/`AdminPassword` (user default `admin`,
  skipped without a password); PostgreSQL `pgSecrets.Super()`/`SuperPassword`, falling back to
  `pgFamilySecrets()`; MongoDB `mongoSecrets.AdminUser` (default `admin`) with authSource `admin`;
  Valkey `default` + `valkeyPasswordFor(dep)`.
- Host shown = probed FQDN (`scProbe(dep).FQDN`) or `fqdnOf(hostname, $DOMAIN)`; version =
  `scProbe(dep).major()`, replaced by the server's own version string on `GET …/connections/{cid}`.
- `dexResolve(id)`: parse, `GetStack`, rebuild the stack's targets, match by id. A stopped or removed
  node returns 404 "connection not found — the node may have been stopped or removed".
- Each handler: `currentUser` (401), `dexResolve` (404), then unlock and open. A failure to open, list
  or describe is HTTP 200 `{error}` (the database's answer, not a server fault).
- View Data (`dexViewDataRequest`): MySQL/ClickHouse `SELECT * FROM db.tbl LIMIT n`; PostgreSQL
  `SELECT * FROM schema.tbl LIMIT n` (schema default `public`); MongoDB `find {}`; Valkey opens the
  key. Response `{request, result}`.

**Contracts**

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/api/dbexplorer/connections` | `{stacks:[{stackId, stackName, groups:[{name, engine, connections[]}], connections}], pmmWarning}` (60 s budget) |
| GET | `/api/dbexplorer/connections/{cid}` | `{connection}` with live version |
| GET | `/api/dbexplorer/connections/{cid}/databases` | `{nodes}` |
| GET | `/api/dbexplorer/connections/{cid}/schemas?database=` | `{nodes}` |
| GET | `/api/dbexplorer/connections/{cid}/objects?database=&schema=&folder=&cursor=&filter=` | `{nodes, cursor, more, folders}` sorted folder order, user before system, name |
| GET | `/api/dbexplorer/connections/{cid}/object?database=&schema=&name=&kind=&allowWrites=1` | `dexObjectDetail{ref, kind, columns, indexes, constraints, foreignKeys, triggers, primaryKey, rowEstimate, bytes, ddl, props[{label,value}], editable, editReason}` |
| GET | `/api/dbexplorer/connections/{cid}/viewdata?…&limit=&allowWrites=1` | `{request, result}` |
| POST | `/api/dbexplorer/query` | `dexQueryRequest` → `dexResult` |
| POST | `/api/dbexplorer/cancel` | `{queryId}` → `{cancelled}`; ReadOnly route |
| POST | `/api/dbexplorer/mutate` | row editing |
| POST | `/api/dbexplorer/expose`, `/api/dbexplorer/unexpose` | Kubernetes companion Service |
| GET, DELETE | `/api/dbexplorer/history`; DELETE `/api/dbexplorer/history/{hid}` | history |
| GET, POST | `/api/dbexplorer/saved`; DELETE `/api/dbexplorer/saved/{sid}` | saved queries |

These are in `api_routes.go`; everything the sections below add is in `dexRoutes()` (`dexroutes.go`),
which collects one route list per feature file. A POST that only reads (`cancel`, `sample`, `touch`,
`checks/run`, `members/check`, `index/suggest`, `activity/explain`, …) is marked ReadOnly; a
read-scoped token cannot run `query`. Env `DOMAIN` (host labels only).

**Decisions**
- The admin account, not the application account — because browsing needs the server catalogue.
- ProxySQL is opened as the application user — because ProxySQL forwards only accounts in its
  `mysql_users`, where the provisioner adds the app user.
- PgBouncer offers only its wildcard pool — because the tree opens a connection per database name
  and a named pool accepts exactly one name.
- A replica set and a Valkey cluster are one endpoint dialled through one member with
  `directConnection=true` — because the stack's DNS names do not resolve from the app, so driver
  discovery fails.
- Listing never assembles passwords or opens a database; only resolve and open do.

**Check** — `TestDexDiscoversDeployedNodesWithoutBeingAsked`,
`TestDexNeverReturnsCredentialsToTheBrowser`, `TestDexStoppedNodeStopsResolving`,
`TestDexViewDataAlwaysCarriesALimit`, `TestDexTreeSortingPutsSystemObjectsLast`.

### Database Explorer: transports, TLS and cancel

**Build**
- Network transport: the container's IP on `networkName(stackID)` via
  `dialEngine(stackID, containerID).ContainerIP` plus the target port (a Kubernetes target uses its
  own address and port), dialled through the node-dial layer: MySQL `cfg.Net = mysqlStackNet(…)`,
  PostgreSQL `openStackDB(…, "pgx", dsn)`, MongoDB `SetDialer(stackNodeDial(…))` in tunnel mode,
  Valkey and ClickHouse HTTP through `stackNodeDial`.
- Exec transport: the database's own client inside a container (PMM; Kubernetes ClusterIP
  PostgreSQL through `kubectl exec` on the k3s server container with `KUBECONFIG=k3dKubeconfig`).
- MySQL (`dexOpenMySQL`): go-sql-driver, 15 s connect timeout, native passwords, `parseTime`,
  `MultiStatements=false`, session `sql_mode=''`, pool 4 open / 2 idle / 5 min idle, ping in 15 s.
- PostgreSQL (`dexOpenPostgres`): pgx through `openStackDB`, one `*sql.DB` per database name opened
  on first use (4 open / 2 idle), `connect_timeout=15`, default database `postgres` (or the
  Kubernetes endpoint's), ping with `SELECT version()`.
- MongoDB: `mongodb://user:pass@addr/?authSource=<db|admin>&directConnection=true`, 20 s connect
  and ping.
- Valkey: a hand-written RESP2/RESP3 client (`dexRESPDial`): `AUTH`, `SELECT db`, one connection
  per operation, deadline from the context (30 s otherwise), reply nesting capped at 16.
- TLS: the stack CA is read once per stack from the Intranet at `/etc/pki/dbcanvas/ca.crt`
  (`dexStackCA`) and applied only when the target was deployed with `generateCert`. MySQL: a
  registered TLS config `dbcanvas-dex-<stackId>`, TLS ≥ 1.2, that verifies the chain against the CA
  in `VerifyPeerCertificate` with no hostname check (`dexChainOnlyTLS`); otherwise
  `tls=preferred`. PostgreSQL: the CA written to `$TMPDIR/dbcanvas-dex-ca-<stackId>.crt` (0644) and
  `sslmode=verify-ca&sslrootcert=…`; a Kubernetes endpoint with its own sslmode uses it; otherwise
  `sslmode=prefer`.
- Cancel: the query handler registers the context's cancel under the client's `queryId` (trimmed to
  64 characters); `POST /cancel` fires it; entries older than 600 s are swept on each register. A
  client disconnect also cancels. A statement of a session is ended on the server instead (below).

**Contracts** — `DBCANVAS_NODE_DIAL`; `$TMPDIR/dbcanvas-dex-ca-<stackId>.crt`; TLS config name
`dbcanvas-dex-<stackId>`.

**Decisions**
- One adapter per request outside a session — because a node restarted or destroyed between clicks
  must show on the next click, not as a pool of dead connections.
- Chain-only verification — because the app dials an IP and the certificate names the FQDN.
- TLS demanded only for nodes deployed with a certificate — because libpq has no "verify if
  offered" mode and a server with ssl off would refuse the connection.
- Statements are split by the app (`MultiStatements=false`) — so the server never receives a
  multi-statement packet.

**Pitfalls** — an operator-run PostgreSQL refuses plaintext; `prefer` is not enough there, use
the endpoint's sslmode.

**Check** — `TestDexCancel`; nodedial_it_test.go for the dial layer.

### Database Explorer: engine adapters

**Build**
- SQL splitting (`dexsplit.go`, used by the Query Runner too): a statement ends at the delimiter,
  `;` until a MySQL `DELIMITER` line changes it, or at a client's terminator (`\G`, `\gx`), outside
  quotes, comments, PostgreSQL `$tag$…$tag$` and `BEGIN ATOMIC … END`; what is a quote or a comment
  differs by engine. Each statement keeps its offset and verb; `dexVerbOf` skips leading comments and
  resolves `WITH` to INSERT/UPDATE/DELETE/MERGE if present, else SELECT. The page's splitter
  (`lib/dbxSplit.js`) follows the same rules; both run against `testdata/dexsplit.json`.
- MySQL: databases from `information_schema.SCHEMATA` with summed `DATA_LENGTH+INDEX_LENGTH`;
  `information_schema, performance_schema, mysql, sys` marked system; folders Tables, Views,
  Procedures, Functions, Triggers; DDL from `SHOW CREATE …`. A query uses one `sql.Conn`: `USE db`,
  statements in order; a statement `QueryContext` rejects (other than 1064) is re-run with
  `ExecContext` as an affected-rows set; `SHOW WARNINGS` goes into `warnings`; stop at the first
  error keeping earlier sets. Explain = `EXPLAIN FORMAT=JSON <stmt>`; a single JSON cell becomes a
  plan set with `payload`.
- PostgreSQL: databases from `pg_database WHERE datallowconn` with size, owner, encoding (`postgres`
  and `template*` system); schemas from `pg_namespace` without temp schemas; folders Tables, Views,
  Materialized Views, Sequences, Functions; row counts are `reltuples` estimates; table DDL rebuilt
  from the catalogue (`dexPGBuildDDL`: columns, defaults, generated, NOT NULL, constraints, foreign
  keys; secondary indexes as `-- index <name>` comments). An error position is mapped back through
  the statement's offset. Explain = `EXPLAIN (FORMAT JSON, VERBOSE, COSTS)`, never ANALYZE.
- PostgreSQL over exec (`dexPGExec`): `psql -U <user> -d <db> -X -q -t -A -F '|' -P footer=off
  -P pager=off -v ON_ERROR_STOP=1 -f -`. The script (`dexPGScript`) sets `\set VERBOSITY verbose`,
  wraps in `BEGIN READ ONLY; … COMMIT;` when read-only, and for SELECT/WITH/TABLE/VALUES emits
  `\echo __DBX_COLS__`, `<q> \gdesc`, `\echo __DBX_ROWS__`, then a `json_agg` of positional arrays
  over `SELECT * FROM (<q>) _i LIMIT limit+1`. psql errors are parsed back into SQLSTATE and position.
- MongoDB: `admin, local, config` system; folders Collections, Views; counts from
  `EstimatedDocumentCount`; describe = `collStats` props, indexes (TTL, sparse), columns inferred from
  the first 100 documents (types joined with ` | `, "in N of M sampled"), primary key `_id`.
  Operations find (limit+1), aggregate (appends `{$limit: limit+1}`, allowDiskUse), count
  (`CountDocuments`), indexes, stats, command (document from `filter`). Input is Extended JSON, or
  shell text (`dexsuggest_shell.go`): chains such as `db.orders.find({…}).sort({…})` whose arguments
  are literals, each statement turned into the one command mongosh would send
  (`dexsuggest_shellcmd.go`); variables and functions are refused with a message. Results carry
  `documents` (Extended JSON) and flattened `rows`. Explain = the `explain` command around a find or an
  aggregate, `queryPlanner` unless asked otherwise.
- Valkey: databases 0 .. `CONFIG GET databases`−1 (1 on a cluster), key counts from `INFO keyspace`.
  Keys by `SCAN cursor MATCH <glob> COUNT 500 [TYPE t]`, 200 keys per page, at most 20 SCAN rounds
  per page, cursor handed back; a bare prefix gets `*`; per key `TYPE`, `TTL` and length. Describe
  adds `MEMORY USAGE` and `OBJECT ENCODING`. Opening a key: string (JSON-looking → json), hash by
  `HSCAN`, list `LRANGE 0 limit`, set by `SSCAN`, zset `ZRANGE 0 limit WITHSCORES`, stream
  `XRANGE - + COUNT limit`. The console runs one quote-aware command per line; refuses `KEYS`,
  `SUBSCRIBE`, `PSUBSCRIBE`, `SSUBSCRIBE`, `MONITOR`, `SYNC`, `PSYNC`; renders `INFO` as
  section/key/value. Errors split into token + message. On a cluster's own connection a `MOVED`/`ASK` is
  followed and the result says which shard answered (`dexvalkeyfollow.go`); on one member's connection
  it is shown as the error, with a hint to pick the owning shard.
- ClickHouse: one adapter, two transports (`dexCHExec` for PMM, `dexCHHTTP` for a network node),
  JSONCompact parsed by declared type; `system`, `information_schema`, `INFORMATION_SCHEMA`,
  `default` marked system and sorted last; folders Tables, Views, Dictionaries; describe props include
  engine, partition key, sorting key, on-disk size, TTL. Explain = `EXPLAIN <stmt>`. The row cap is
  `SETTINGS max_result_rows = limit+1, result_overflow_mode = 'break', max_block_size = limit+1`,
  appended only to read verbs without their own SETTINGS (`dexCHWithLimit`). HTTP sends
  credentials in `X-ClickHouse-User`/`X-ClickHouse-Key`, 5 min timeout, 256 MiB body cap.
- Truncation is always measured by fetching one row past the limit.

**Contracts** — folder names above; Valkey type filter `string, list, set, zset, hash, stream`
passed as `folder`.

**Decisions**
- No Valkey client library — RESP is small and it saves a dependency to licence-check.
- SCAN, HSCAN, SSCAN, never KEYS or HGETALL — because those block the server on a large keyspace.
- psql output through `\gdesc` and positional `json_agg` — because `--csv` loses NULL vs empty
  string and aligned output carries no types.
- The ClickHouse cap uses SETTINGS so the query that runs is the one typed; `max_block_size` is
  needed because the other two apply at block boundaries.
- A MongoDB pipeline gets a visible `$limit` stage — so a pipeline that already limits is untouched.

**Pitfalls**
- A trailing SETTINGS on CREATE or INSERT is read by ClickHouse as table settings; never append the
  cap to a non-read verb.
- Literal quoting differs: PostgreSQL doubles `'` only; MySQL and ClickHouse also escape
  backslashes (`dexQuoteLiteral`).
- A MySQL `#` comment needs whitespace after it, or `#` inside an identifier eats the line.
- A SCAN page can be empty with a live cursor; bound the rounds or a sparse keyspace hangs.

**Check** — dbexplorer_test.go `TestDexSplitSQLRespectsQuotingAndComments`,
`TestDexVerbSeesThroughCommentsAndCTEs`, `TestDexPGScriptAsksTheServerForTypesAndKeepsNullDistinct`,
`TestDexPGParsesPsqlOutputIntoTypedRows`, `TestDexPGTruncationIsAFactNotAGuess`,
`TestDexPGReadsPsqlErrorsBackIntoStructure`, `TestDexClickHouseParsesJSONCompact`,
`TestDexClickHouseErrorsCarryTheirCode`, `TestDexClickHouseCapsTheResultAtTheTransport`,
`TestDexRESPDecodesEveryFrameType`, `TestDexValkeyRefusesKEYSAndSubscriptions`,
`TestDexValkeyCommandSplitting`, `TestDexValkeyRendersRepliesStructurally`,
`TestDexValkeyErrorsNameThemselves`, `TestDexMongoStatementReadsLikeTheShell`,
`TestDexMongoResultCarriesBothShapesAtOnce`, `TestDexMongoParsesExtendedJSON`,
`TestDexQuoteIdentAndLiteralPerEngine`.

### Database Explorer: PMM internals and the write unlock

**Build**
- A running `pmm` node gives two targets from its deployment record alone (`dexPMMTargets`): `ppg`
  "<label> · PostgreSQL — PMM Internal" (kind `pmm-postgres`, port 5432, user `postgres`, database
  `pmm-managed`) and `pch` "<label> · ClickHouse — PMM Query Analytics" (kind `pmm-clickhouse`,
  port 8123, database `pmm`). Both: group `PMM Server`, product "PMM Internal — Read Only",
  `readOnly`, `policy: "pmm-internal"`, `transport: "exec"`, preferred, `warning` = `dexPMMWarning`,
  `unlockable` = the system setting at listing time.
- Both listen on 127.0.0.1 inside the PMM container. PostgreSQL runs `psql` in the container (default
  exec user `pmm`, admitted by local trust). ClickHouse runs `curl` in the container against
  `http://127.0.0.1:8123/?default_format=JSONCompact&database=…[&readonly=2]`, with credentials
  passed by env into a 0600 curl config file under `/tmp` removed on exit. The account is read from
  `/etc/supervisord.d/qan-api2.ini` (`PMM_CLICKHOUSE_USER`, `PMM_CLICKHOUSE_PASSWORD`,
  `PMM_CLICKHOUSE_DATABASE`; fallback `default`/`clickhouse`/`pmm`), cached per container.
- Read-only is enforced by the server first: PostgreSQL wraps every statement in
  `BEGIN READ ONLY … COMMIT` (SQLSTATE 25006 on a write); ClickHouse sends `readonly=2` (error
  164). In front of both, `dexReadOnlyRefusal` allows only `SELECT, WITH, SHOW, EXPLAIN, DESCRIBE,
  DESC, TABLE, VALUES, EXISTS` and one statement per submission (`DBX_READONLY`, `DBX_MULTI`,
  display `REFUSED: …`).
- Unlock (`dexUnlock`): a submission writes only when the connection's policy is `pmm-internal`,
  the request carries `allowWrites` (`true` in query/mutate bodies, `allowWrites=1` on object and
  viewdata GETs) and the system setting `internalWrites` is on. Then the adapter reopens with
  `ReadOnly=false` and rebuilt capabilities, dropping `BEGIN READ ONLY`, `readonly=2` and the
  classifier; the result carries `unlocked: true`.

**Contracts** — policy `pmm-internal`; system setting `internalWrites` (off by default); connection
field `unlockable`; result field `unlocked`.

**Decisions**
- `readonly=2`, not 1 — because 1 also forbids the result-cap settings; 2 allows settings but not
  changing `readonly`.
- ClickHouse over curl to its HTTP port — because the bundled clickhouse-client on pmm-server:3
  fails INSERT with `Code: 100. Unknown packet 11 from server`.
- Two locks (system setting and per-request arm) — so a stale tab, saved query or replayed request
  cannot write.
- The PMM warning travels in the connections payload — so the sentence and the rule live in one
  place.

**Pitfalls**
- The ClickHouse password must not be on argv (visible in the container's process list).
- The classifier must inspect every statement, or `SELECT 1; DROP …` passes.

**Check** — `TestDexReadOnlyRefusesEveryWrite`, `TestDexReadOnlyRefusesMultiStatementBypass`,
`TestDexReadOnlyAllowsReads`, `TestDexPMMConnectionsAreReadOnlyAndLabelled`,
`TestDexUnlockNeedsBothTheSettingAndTheRequest`, `TestDexUnlockOnlyAppliesToAPolicyReadOnlyConnection`,
`TestDexUnlockableIsReportedOnlyWhenAllowed`, `TestDexUnlockedTransportsDropTheirServerSideReadOnly`,
`TestDexUnlockedAdapterRegainsEditing`, `TestDexPMMClickHouseCredentialsAreReadNotGuessed`.

### Database Explorer: row editing, history and saved queries

**Build**
- `POST /api/dbexplorer/mutate` takes `dexMutateRequest{connectionId, database, schema, object,
  op insert|update|delete (Valkey also ttl|remove-field), values{col: json}, identity{col: json},
  preview, confirm, allowWrites, document (MongoDB), key, keyType, field, value, member, score,
  index, ttl (Valkey)}` and returns `dexMutateResult{preview, executed, affectedRows, durationMs,
  error, message}`. It opens through `dexWithConnRW` (60 s) under the same unlock rule.
- Refused on a read-only connection or without editableRows; a delete without `confirm` that is not
  a preview is refused with `DBX_CONFIRM`.
- SQL (MySQL, and PostgreSQL over the network transport only): describe the table, require
  `editable`, then `dexBuildMutation`: every named column must exist; the identity must cover the
  primary key, or else a unique index whose columns are all NOT NULL (`dexIdentityKey`); a NULL
  identity value is refused; values are bound as placeholders (`?` / `$n`), identifiers quoted,
  columns in table order. `preview` returns the statement with values interpolated for display only.
  JSON null → NULL; numbers decoded with UseNumber (int64 else float64); objects and arrays bound as
  JSON text.
- Editability (`dexEditableFrom`): never on a read-only connection; only kind `table`; needs a
  primary key or unique all-NOT-NULL index; otherwise `editReason` says why.
- MongoDB: `_id` is the identity; insert `insertOne`, update `replaceOne({_id}, document)`, delete
  `deleteOne({_id})`.
- Valkey: string `SET`, hash `HSET`/`HDEL`, list `RPUSH`/`LSET index`, set `SADD`/`SREM`, zset
  `ZADD`/`ZREM`, `EXPIRE key ttl` or `PERSIST` when ttl < 0, `DEL`; preview reads like valkey-cli.
- History: tables `dex_history(id, at, connection_id, connection, engine, database, schema_name,
  statement, duration_ms, row_count, affected_rows, success, error)` and `dex_saved(id, name,
  engine, statement, description, database, created_at)`, created on first use with a "created"
  flag per store (`dexEnsureTables`). `dex_history` also has `pinned`, `digest` (runs of one statement
  are grouped by it), `first_row` and `cost`; `dex_state(key, data)` is sealed (open tabs, statements
  with a password in them) and `dex_param` holds recent `:name` values. Installation-wide, no user
  column.
- A query, View Data or executed mutation writes one history row, best effort, with the statement
  per engine (`dexStatementOf`: SQL text, Valkey command, MongoDB shell form; opening a Valkey key
  records nothing), summed row and affected counts, and the error's display text. Statements over
  64 KiB are cut with `\n-- (truncated by DBCanvas for storage)`; passwords in a statement are masked;
  the table keeps the newest 2000 (`dexHistoryKeep`) beside the pinned ones.
- History stores the connection id and the label `stack · label`, never credentials; rerunning
  re-resolves the id.
- Saved queries need a trimmed name and statement (≤ 64 KiB); listed by name.

**Contracts** — `GET /api/dbexplorer/history?limit=` (1–2000, else 200; newest first; also searched and
filtered), `…/history/groups`, `POST …/history/{hid}/pin` →
`[dexHistoryEntry]`; `DELETE /api/dbexplorer/history` and `…/history/{hid}` → `{ok}`;
`GET /api/dbexplorer/saved` → `[dexSavedQuery]`; `POST /api/dbexplorer/saved {name, engine,
statement, description, database}`; `DELETE /api/dbexplorer/saved/{sid}`.

**Decisions**
- No WHERE built from visible values — because an UPDATE on non-unique values changes every
  duplicate row.
- A MongoDB update replaces the document — so fields removed in the editor are removed.
- Tables are created lazily — so an installation that never opens the Explorer adds nothing at
  startup.

**Pitfalls**
- `col = NULL` never matches; refuse a NULL identity.
- Validate the identity on the server; the page's choice of key is not trusted.
- PostgreSQL over exec (PMM, Kubernetes ClusterIP) is not editable even when unlocked; ClickHouse
  never edits.
- A package-level "tables ready" flag makes a second store in one process skip creation; keep the
  flag per store.

**Check** — `TestDexRowEditingNeedsARealIdentity`, `TestDexMutationBindsValuesAndNamesOneRow`,
`TestDexMutationRefusesWhatItCannotNameSafely`, `TestDexDeleteBuildsExactlyOnePredicate`,
`TestDexHistoryStoresNoCredentialAndPrunes`, `TestDexSavedQueries`, `TestDexStatementOfPerEngine`.

### Database Explorer: Kubernetes endpoints and Expose

**Build**
- Endpoints come from `k8sStackEndpoints` (cached 20 s per frame, `k8sEndpointTTL`) with
  credentials from the operators' Secrets. `dexK8sTarget`: transport `network` when reachable
  (LoadBalancer IP, or NodePort on a k3s node); `exec` when only a running pod exists, offered for
  PostgreSQL only; otherwise not offered. Group `Kubernetes operators`, kind `k8s-<kind>`, product
  from `k3dOperatorLabel`, note "Service ns/name (type)" and why there is no address; exec host shown
  as `<svc>.<ns>.svc`.
- `exposable` = not reachable and the Service has a selector; `exposedBy` = the companion Service.
- Expose (`k8sExposeEndpoint`): apply Service `<svc>-dbcanvas` in the same namespace with the same
  selector and port, label `dbcanvas.io/exposed-for-tools: "true"`, annotation
  `dbcanvas.io/exposed-source: <svc>` (and `dbcanvas.io/exposed-for` when set), type LoadBalancer;
  wait 15 s for an address, else re-apply as NodePort; invalidate the frame's endpoint cache. A
  Service without a selector is refused.
- Unexpose deletes `<svc>-dbcanvas` only when it carries the label.

**Contracts** — `POST /api/dbexplorer/expose {connectionId}` →
`k8sExposeResult{service, type, addr, port, message}`; `POST /api/dbexplorer/unexpose
{connectionId}` → `{message}`; 400 for a non-Kubernetes connection; 90 s budget.

**Decisions**
- LoadBalancer first, NodePort fallback — because the MetalLB pool is eight addresses per cluster
  and a pending Service is useless.
- Delete only by the DBCanvas label — so an operator's own Service is never removed.

**Pitfalls**
- An annotation key allows one `/`; the source annotation is its own constant, not the label key
  plus `/source`.
- PostgreSQL operators publish the primary as a selector-less Service; it cannot be exposed.

**Check** — k8starget_test.go.

### Database Explorer page

**Build**
- `#database-explorer`, full height: views Query, Activity, Schema, Across members, Checks, Notebook
  and History. Query has the tree (draggable width) and the tabs, with the editor above the results or
  beside them (both draggable).
- The tree loads one level per expand. Refresh re-reads connections and remounts expanded nodes
  (`treeGen`) so failed nodes retry while staying expanded. PMM connections show the server's
  warning; Kubernetes connections with `exposable`/`exposedBy` show "Expose for tools" /
  "Exposed — remove" (`ExposeControl`).
- Tab state: connection id, database, schema, SQL, MongoDB form (collection, operation `find`,
  filter `{}`, projection, sort, pipeline `[ { "$match": {} } ]`, skip), Valkey command, row limit
  (100, 500, 1000, 5000, 10000, 50000; default 500), result, running, queryId, view, `armed`. Tabs
  are kept across a restart (`lib/dbxTabs.js`, sealed in `dex_state`, at most 200 and 4 MiB).
- Query bar: `TargetPicker` (changing connection clears database, schema and result and disarms),
  database and (with `schemas`) schema pickers, row limit, Run / Cancel, Explain, Save (asks a name),
  "Open in Query Runner" for mysql/postgres (handoff `qr-sql {stackId, nodeId, database, sql}`,
  then `#queryrun`).
- Run sends `queryId = q-<time>-<rand>` and `allowWrites` only when the tab is armed and the
  connection `unlockable`. Ctrl/⌘+Enter runs; Ctrl/⌘+Shift+Enter runs the selection or the statement
  under the caret (`statementAt`, the server's split rules). On SQL engines a statement matching
  `^(comments)*(DROP|TRUNCATE|DELETE|ALTER|RENAME|GRANT|REVOKE|SHUTDOWN|FLUSH|RESET|KILL)\b` asks for
  confirmation from both the keyboard and the button (`isDestructiveSQL`). Format moves whitespace
  only.
- Clicking an object opens a tab and fetches describe and View Data (limit 500) in parallel. Views:
  Results; Overview/Columns/Indexes/DDL for an object; Documents, Raw JSON and Stages for MongoDB;
  Chart; Explain, with "Read it in Scratchboard" (`sendToScratchboard({type:'explain', …})`); Cost;
  Messages.
- Per tab, an `unlockable` connection shows "Arm writes…" (confirm) → a red WRITES ARMED banner with
  Disarm; arming re-describes the object with `allowWrites=1`; an `unlocked` result says "ran with
  writes armed".
- Grid (`DbxGrid.jsx`): virtualised 28 px rows, NULL as `∅`, binary as `BINARY[n] 0x…`, cells cut
  at 220 characters, sort (third click restores), resize, reorder, hide, in-result filter, CSV and
  JSON export, context menu (copy cell/row TSV/column name, view value, view as JSON, sort, filter by
  value, Edit row…/Delete row… when editable), "+ Row". The edit dialog previews with
  `mutate{preview:true}` then applies with `confirm:true`; delete asks twice.
- Charts (`DbxChart.jsx`, `suggestChart`): table, bar, hbar, line, area, pie, donut, scatter,
  histogram; aggregations none, sum, avg, min, max, count. Temporal + numeric → line;
  category + numeric → bar (sum, top 20, value-descending); two numerics → scatter; one numeric →
  histogram (20 bins).
- Handoff `dbx-open {connectionId, database, sql}` opens a new tab; "Open in Explorer"
  (`OpenInExplorer.jsx`, `lib/dbxOpen.js`) sends a statement from Packets, Log Summary, pt-stalk, the
  Core dump page, Activity and the Scratchboard, without running it.
- Every submission also carries `sessionId`, the tab's session. Files: `components/dbx/` (session bar,
  wait and running panels, staging, measure, members, schema, checks, notebook) and `lib/dbx*.js`.

**Contracts** — `#database-explorer`; handoffs `dbx-open` (in), `qr-sql` (out); `lib/dbxApi.js`
wraps every endpoint.

**Decisions**
- Arming is per tab and cleared on connection change — so a write unlock is always visible beside
  the editor and never inherited.
- The destructive confirm is a guard against slips, not a security control.

**Pitfalls** — `lib/dbxApi.js` contains a byte that makes `grep` treat it as binary; use `grep -a`.

**Check** — `npm run smoke` in app/web: the "explorer: …" checks (PMM warning, NULL vs empty,
binary, NULL sorting, filter, chart suggestion and types, per-engine editors, destructive
recognition, statement at the caret, formatter, errors, object views, documents, history and saved,
arming, Kubernetes note, JSON export with duplicate columns).

### Database Explorer: sessions, waits and errors

**Build**
- Session (`dexsession.go`): a query tab pins one server connection for as long as it is open, so
  `BEGIN`, `SET SESSION`, temporary tables and prepared statements carry from one run to the next. The
  session holds an ordinary adapter whose connection is pinned (`pin`), so `Query` and
  `DescribeObject` read the same either way. One statement at a time (`s.run`); a second submission is
  refused, not queued. Not offered over an exec transport.
- Lifetime: 15 min idle, 2 min with a transaction open, a warning 1 min before; 40 sessions at most;
  the reason a session ended is kept 30 min. A transaction left open is rolled back.
- Cancel ends the statement on the server (`KILL QUERY`, `pg_cancel_backend`, `killOp`) from a second
  connection; only when the server does not answer is the connection dropped.
- Waits (`dexwait*.go`): from 700 ms into a statement a second connection of the usual account
  (`dexSessionSide`) reads once a second what the server says of it: state, what it waits for, who
  holds that and what the holder ran last. The readings are kept, so a lock wait timeout can still
  name the holder; the summary is `res.extra.wait`. `POST …/errorhelp` explains an error from the
  server's own views.
- Who answered (`dexwho.go`, `dexproxy.go`): behind HAProxy or MySQL Router the server the session
  opened on; behind ProxySQL and PgBouncer it is asked again on the same connection and marked as a
  guess unless a transaction holds the route. Waits, Cancel and lock readings open on that server
  itself (`dexMemberByServer`).
- Run as (`dexaccount.go`, `dexaccess.go`): a tab can sign in as another account DBCanvas created on
  the node, chosen by name; everything the tab does beside its session signs in as that account too.
  Access answers who has an account, what was granted, and what each may do on one object.
- Tags: a tab's statement carries `dbcanvas-dex-<session>`; statements DBCanvas sends only to look are
  told apart in one place (`dexobserve.go`), for gates, evidence and checks.
- Activity (`dexactivity.go`): the node Activity snapshot read over the connection, with the
  Explorer's own tabs marked and what open transactions hold back; `POST /api/dbexplorer/kill`.

**Contracts** — `/api/dbexplorer/sessions…`, `…/sessions/{ses}/{wait,holding,tx,keep,reset}`,
`…/connections/{cid}/{accounts,access,activity}`: [docs/API_REFERENCE.md](docs/API_REFERENCE.md).

**Decisions**
- A running statement is ended on the server, not by closing the client — because closing takes the
  transaction and the temporary tables with it.
- The 2 min limit with a transaction open — because it holds locks and old row versions.
- A password hash is never read; the columns that hold one are only compared with empty.

**Pitfalls**
- An id from the server (a thread, a backend) belongs to one server; opening the second connection
  through the proxy can land on another.
- Asking who answered right after `BEGIN` would take the transaction's snapshot, and after
  `SQL_CALC_FOUND_ROWS` it would change the next answer; it is not asked there.

**Check** — `TestDexSessionFailedTx`, `TestDexSessNote`, `TestDexSessForget`, `TestDexWaitTable`,
`TestDexErrorHelpDeadlock`, `TestDexProxyRoute`, `TestDexObserves`, `TestDexSplitTable`.

### Database Explorer: measuring, staged edits and full results

**Build**
- Measure (`dexmeasure*.go`): what one run cost, a repeat (1000 runs or 60 s), a measured plan
  (`EXPLAIN ANALYZE`), the rows a write would touch, a write tried in a transaction that is rolled
  back, and trying an index (invisible on MySQL, in a transaction or as a hypothetical one on
  PostgreSQL). A call without `confirm` changes nothing and answers `ask`: what would happen.
- A tried index can be kept (`dexindexkeep.go`): the same index is made visible and given its name; one
  nobody chose for is dropped after 10 min.
- Behind a plan (`dexplans.go`, `dexplanknew.go`): the rewritten statement, the optimizer trace, plans
  with and without a hint, and what the optimizer knew (row estimates, statistics' age, selectivity,
  histograms).
- Staged edits (`dexstage.go`, `dexdoc.go`, `dexvkstage.go`): grid changes collected in the page (at
  most 2000), built by `dexBuildMutation`, applied in one transaction on the tab's session; every
  UPDATE and DELETE must find exactly its one row or all are taken back. In a transaction the tab
  already has open they go behind a savepoint. MongoDB: `$set`/`$unset` against the document handed
  out, in a transaction where there is one, else one by one, and it says so. Valkey: `MULTI … EXEC`
  under `WATCH`, checked before because it cannot be undone.
- Load more (`dexmore.go`): the first press opens a cursor and every page comes from that one
  execution: a cursor in the open transaction, `WITH HOLD` on PostgreSQL up to 256 MiB, else a result
  left half read on a second connection. Held 5 min (2 min for an open statement), 100,000 rows.
- Full export (`/exports`): the statement is run again and streamed to a file, for at most 6 h.
- Hand-offs (`dexout*.go`): capture a statement in Packets, the statement in PMM Query Analytics, a
  certification conflict from the members' error logs, free disk and memory for an error about them;
  each opens on the server that answered, not on the proxy.

**Decisions**
- Anything that adds load or changes something asks first — because the page is also open on servers
  that matter to somebody.
- One execution for every page of rows — because a second run with an OFFSET can repeat or miss rows.

**Pitfalls**
- A rollback does not take back what a trigger did outside the database, an auto-increment value or a
  sequence (`dextriggers.go` says it before a write is tried).
- A Valkey list element is changed by position; check that it is still the one shown.

**Check** — `TestDexStageMongo`, `TestDexVKStageLive`, `TestDexMoreAlone`, `TestDexIndexCost`,
`TestDexHintSQL`, `TestDexExportPrepare`, `TestDexDocBuild`.

### Database Explorer: members, checks, schema and notebooks

**Build**
- Across members (`dexmembers*.go`): the cluster a connection belongs to is read from the stack's
  design, never from the request; one statement on every member, 8 at once, in a read-only
  transaction unless a write names its one member. Also role, lag and state (10 s per member),
  settings, configuration files, schema, activity, users, and whether one table's data is the same:
  the primary key is walked in ranges (1000 to 5000 rows) that are counted and checksummed on every
  member at one replication position where that can be had; 60 s by default, 270 s at most, stopping
  after 20 ranges that differ. Nothing is written.
- Checks (`dexchecks*.go`): read-only questions in `app/dexchecks/<engine>.yaml` (mysql, postgres,
  mongodb, valkey) and a person's own in `<data>/checks`, each with what its columns mean, when a value
  is worth a look (`seconds > 60`) and the versions it was run on. Outside that list a failure reads
  "not verified here", never as a finding. Schema notes (`dexnotes.go`) are checks with a reason and a
  statement that is shown, not run.
- Schema (`dexschema.go`, `dexcompare*.go`): the catalogue in one pass per kind of object, for the
  picture (300 tables) and for Find; compare two databases, on one server or two or against a saved
  snapshot, with the statements that would make one like the other, shown and never run.
- Notebooks (`dexnotebook*.go`): one JSON file each in `<data>/notebooks` (16 MiB, 300 cells, 200 rows
  kept per result): text, statements, charts, a Watch, Query Runner cells, `:name` parameters. The
  built-in ones (`app/dexnotebooks`) open as a copy. Export is Markdown or one HTML file with
  passwords masked, addresses replaced by a stable token and hosts written only when they are nodes.
- Completion (`dexsuggest.go`): one endpoint, one kind at a time, each list with a ceiling.
- Statements behind an answer (`dexasked.go`): a reading made of several statements returns them in
  `queries`, to run by hand.
- CLI: `dbcanvas query`, `check`, `members`, `notebook ls|run` over the same handlers.

**Contracts** — `/api/dbexplorer/{members,checks,compare,snapshots,notebooks,params}…`,
`…/connections/{cid}/{catalog,find,suggest,schemanotes}`:
[docs/API_REFERENCE.md](docs/API_REFERENCE.md).

**Decisions**
- "Verified" is only a version the statement was run on — because a diagnostic query that no longer
  fits a release gives a wrong answer that reads like a right one.
- Data is compared at one position, else the writer first and the others once they reached it —
  because under writes two plain reads always differ.

**Pitfalls** — a notebook file never holds a password: the statement as typed is only in the sealed
`dex_state`, so a copied file does not run it.

**Check** — `TestDexCheckCatalogue`, `TestDexOwnChecks`, `TestDexCompareHelpers`,
`TestDexClusterOfEveryShape`, `TestDexSumBounds`, `TestDexNotebookFile`, `TestDexNotebookExport`,
`TestDexNotebookBuiltins`.

### Data Generator: targets and introspection

**Build**
- `engineForType`: `pg, patroni, repmgr, pgstream, spock` → postgres; `pxc, ps, mysql, innodb,
  mariadb, mariadbrepl, mariadbgalera, mysqlce, mysqlcerepl, mysqlceinnodb` → mysql;
  `psm, psmdb, psmrs` → mongodb.
- `GET /api/datagen/connections` lists every running node of a supported type (each stack reloaded
  with `GetStack`): `psmdb` only with role `mongos`; All-in-One instances (id from `aioJoinTarget`;
  a `psmdbsharded` instance only through mongos); operator databases from `k8sDataGenConnections`
  (PostgreSQL: an execable primary; MongoDB: reachable and not config; never `-app` kinds) with type
  `k8s-<kind>`.
- Per-node handlers resolve with `loadOwnedStack` then `dbConnFor(st, nid)`, else 409 "node is not
  running, or is not a database the Data Generator can target". `dbConnFor` accepts running or
  provisioning, reconciles the container id and loads credentials: MySQL `pxcSecrets.RootUser`
  (default `root`); PostgreSQL `pgSecrets.Super()`; MongoDB `mongoSecrets.AdminUser` (default
  `admin`). Kubernetes targets via `k8sDBConn`, All-in-One via `aioDBConn`.
- An ordinary MySQL or PostgreSQL node is dialled over the stack network with the Go drivers and the
  Explorer's account (`dgConnFor`, `datagen_direct.go`); so are proxy endpoints that take writes
  (ProxySQL, HAProxy's write port, PgBouncer, MySQL Router's read-write port), which are reached only
  this way. The connection list asks each member whether it takes writes now, and a job aimed at one
  that does not is refused before anything is created.
- When a node cannot be dialled, and for All-in-One instances, pods and the bulk paths, the server's
  own CLI runs inside the container: MySQL `mysql -u <root> -N --raw -B` with `MYSQL_PWD` in env and
  SQL on stdin; PostgreSQL `psql -U <super> -d <db> -tAqc <sql>` as OS user `postgres` (empty inside a
  pod) and `psql -v ON_ERROR_STOP=1 … -q -f -` for writes. Introspection queries return one JSON
  value.
- Valkey: a standalone node gets keys instead of tables (below); a cluster is not a target.
- MongoDB uses the driver: `mongodb://admin:pass@<ip|addr>:<port|27017>/?authSource=admin&
  directConnection=true`, 15 s connect and ping, tunnel dialer in tunnel mode (`mongoClientFor`).
- Databases exclude system schemas (MySQL `mysql, information_schema, performance_schema, sys`;
  PostgreSQL templates and non-connectable; MongoDB `admin, local, config`). Tables: MySQL base
  tables with `table_rows`; PostgreSQL `relkind r,p` outside catalog and TimescaleDB internal
  schemas, with `reltuples`; MongoDB collections (not `system.*`) with estimated counts.
- Identifiers must match `^[A-Za-z_][A-Za-z0-9_$]*$` (≤ 63); an invalid `?db=` falls back to
  `postgres`, an invalid schema or table is refused.
- `GET …/columns` → `dgTableMeta{database, schema, table, isHypertable, timeColumn, columns,
  uniqueGroups, partitioned, storageEngine, warnings, signature}`; `dgColumn{name, dataType, udt, kind,
  nullable, default, isIdentity, isGenerated, isPrimaryKey, isUnique, charLen, numPrecision, numScale,
  vectorDim, fk{schema,table,column}, enum[], domain, check, partition, generator, generators[]}`
  (+ `fields`, `elem`, `suggest`, `note` for MongoDB). CHECK constraints and domains are read into
  ranges, lists and patterns (`datagen_pattern.go`).
- PostgreSQL meta (`pgTableMeta`): `pg_attribute`/`format_type` with identity, generated, lengths,
  precision and scale, vector dimension for `vector|halfvec|sparsevec`, enum labels; primary and
  unique from `pg_index`; single-column foreign keys from `pg_constraint`; hypertable time column
  from `timescaledb_information.dimensions` (errors ignored without TimescaleDB).
- MySQL meta (`myTableMeta`): `information_schema.columns` via `JSON_ARRAYAGG(JSON_OBJECT(…))`,
  sorted by ordinal; auto_increment → identity; non-empty `generation_expression` → generated;
  `column_key` PRI/UNI; foreign keys from `key_column_usage`; enum/set members parsed from
  `column_type`. Schema = database.

**Contracts** — `GET /api/datagen/connections` → `[dgConnection{stackId, stackName, nodeId, label,
engine, type}]`; `GET /api/datagen/stacks/{id}/nodes/{nid}/databases` → `[string]`;
`GET …/tables?db=` → `[{schema, table, estRows}]`; `GET …/columns?db=&schema=&table=`.

**Decisions**
- Dialled first, the container's own client as the fallback — because a batch is then a statement on
  an open session instead of a client started in the container; neither needs a published port.
- The MySQL password goes in `MYSQL_PWD`, never argv.
- psql runs as the `postgres` OS user — because the image's local auth is peer.
- A sharded cluster is offered only through mongos — because shard and config members reject
  client writes.

**Pitfalls**
- SQL batches go over stdin (`-f -`); argv hits the OS argument limit on wide rows × large batches.
- A Kubernetes pod has no `su`; leave the exec user empty there.

### Data Generator: generators and MongoDB

**Build**
- Generator ids are the `gen…` constants of `datagen_gen.go` (`knownSQLGens` for validation): the
  controls (`auto, skip, default, null, constant`), numbers, people, places, network, dates (`recent`,
  `after` another column, `dob`), text, `pattern`, `oneof`, `weighted`, codes (`sku`, `ean13`, `isbn`,
  `ulid`, `uuid7`), `fk`, `self_tree`, `pgvector`, `array_of`, `range`, `geo_point`, and the computed
  `expr` (an expression over the row's other columns) and `copy`.
- Default (`inferGenerator`, first match): identity, generated or a `nextval(` default → `default`;
  foreign key → `fk` (a nullable reference to its own table → `self_tree`); vector → `pgvector`; enum
  labels → `enum` (`set` for a MySQL SET); hypertable time column → `ts_timestamp`; a CHECK with a list
  → `oneof`, with a pattern → `pattern`; then the type's kind, and only inside a kind the column's name:
  a unique integer → `seqint`, money names → `price`, created/updated names → `recent`/`after`, text
  names → the matching person, place, network or code generator.
- Choices (`generatorChoices`): `auto, skip, default, null, constant`, with fk/pgvector/enum/uuid
  first where relevant, plus the type kind's options.
- Values (`valueRaw`): option `nullPct` on nullable columns; integers up to a per-type safe max
  (`intMax`: tinyint 120, smallint 32000, mediumint 8,000,000, int 1,000,000, bigint 1e9, bit 1);
  decimals within precision and scale (scale default 2); text clipped to `charLen`; dates relative to
  the job's `asOf` (now, or with a seed the start of today, UTC); `ts_metric` a sine of the row plus
  noise in [min, max] (default 0–100); `ts_device` `device-%04d` among `devices` (default 100); JSON
  cast `::json`/`::jsonb` on PostgreSQL; pgvector `'[…]'::vector` (or `::halfvec`) with `dim` and
  range default −1..1; `fk` picks from sampled literals, with `dist` uniform, zipf, exactly N or
  min–max per parent, and a composite key takes all its columns from one parent. Options out of range
  are refused (`validateColGen`), never replaced.
- Uniqueness: on unique text columns a token (`uniqueToken`: the job's nonce + the base-36 global row
  index; the nonce comes from the seed when there is one) is put inside the column's length. A column of
  at most four characters, or limited to a list, takes values the table does not hold yet; the job is
  refused up front when too few are left. Multi-column unique keys and unique foreign keys take each
  free combination once.
- Emails and URLs use `<host>.example.(com|net|org|edu)` only (`sampleDomain`).
- Database-managed columns (identity, generated, serial) are always left out of the INSERT.
- MongoDB meta (`mongoCollectionMeta`): `$sample` of 200 documents; fields in first-appearance
  order; per field the dominant non-null BSON type (ties by name; fallback `string`), nullable when
  missing or null anywhere; recurse into embedded documents (`fields`) and array elements (`elem`).
  An empty collection gives only `_id` objectId. `udt` names: `objectId, string, double, int, long,
  decimal, bool, date, timestamp, binData, regex, null, object, array, minKey, maxKey, javascript`.
- A `$jsonSchema` validator describes a collection before anything is sampled, and a field can take its
  value from another collection (`mongo_ref`, suggested for `customer_id`/`customerId` holding
  ObjectIds) (`datagen_mongo_ref.go`).
- MongoDB generators add `objectid, int64, double, decimal128, bson_date, bson_ts, binary, bson_uuid,
  regex, javascript, minkey, maxkey, embedded, array`; base choices `auto, skip, constant, null`.
  Strings reuse the SQL name generators; binary named uuid/guid/uid → `bson_uuid`.
- The request's field schema is authoritative for MongoDB (`resolveMongoGens`): fields can be added,
  renamed, retyped or removed, also on an empty collection. `skip` omits the key; `null` writes BSON
  null; array option `len` (default 1–4).

**Decisions**
- Generated hosts are under RFC 2606 example domains — so no generated address belongs to anyone.
- MongoDB uses the driver over the network — so documents are native BSON with no Extended JSON
  quoting.

**Pitfalls**
- Row indices are handed out globally across workers, or sequential and uniquified values collide.
- A generic int range overflows MySQL `tinyint`; use the per-type maximum.
- `_id` is skipped by default on the page, or a second run collides on duplicate keys.

**Check** — datagen_domains_test.go `TestDataGeneratorUsesExampleDomainsOnly`;
datagen_mongo_test.go `TestMongoInfersBSONSchema`, `TestMongoInferGenerator`,
`TestMongoValueNativeTypes`, `TestMongoSkipVsNull`, `TestMongoDocMarshalsAllBSONTypes`.

### Data Generator: jobs, sample schema and page

**Build**
- Preview, test insert and generate take `dgGenConfig{database, schema, table, rows, batch, threads,
  seed, asOf, stopOnError, fkSampleSize, columns[{name, generator, skip, options, udt, fields, elem}],
  mode, targetBytes, rateLimit, truncate, truncateConfirm, churnUpdatePct, churnDeletePct, bulk,
  output}`.
- Preview writes nothing and returns 10 rows by default (`?rows=` up to 100).
- Limits: 1,000,000,000 rows, 20,000 rows a batch, 16 workers, 4 MiB an INSERT, foreign-key sample
  100,000. A value outside its range is refused with a message. Defaults 1000 rows, batch 1000, 4
  workers, sample 500.
- A job first inserts 20 generated rows in a transaction and rolls them back; when the table refuses
  them it stops there and names the column when it can. A MySQL table that is not InnoDB cannot roll
  back, so its test is skipped and the job says so.
- Jobs are kept in memory (200, 24 h) and in the kept tool runs (`datagen`): status `running, done,
  partial, error, canceled`, and `interrupted` for one that was running when DBCanvas stopped.
- SQL run: sample foreign keys first, in an order fixed by the seed; an empty referenced table is a
  warning, and fatal for a NOT NULL key. Workers take row ranges of `batch` and send one multi-row
  INSERT each. A batch's values depend only on the seed and where the batch starts. A failed batch adds
  its rows to `errors`, listed by distinct message; with `stopOnError` the job ends there.
- Run modes: a row count; until a size on disk; a trickle at a rate until stopped; a rate limit;
  emptying the table first (its name repeated); churn afterwards (update and delete a share); or a
  SQL, CSV or NDJSON file in `<data>/datagen-files` instead of the table. From 50,000 rows
  (`dgBulkMin`) rows go in with `COPY … FROM STDIN` or `LOAD DATA INFILE`, 20,000 at a time; a batch
  holding an SQL expression goes in with INSERT.
- Several tables (`datagen_set*.go`, at most 200): foreign keys decide the order and propose the row
  counts; a cycle is broken at a nullable key, set by an UPDATE afterwards; one with none is refused.
- Saved templates (`datagen_templates.go`, at most 500) are keyed by the engine and the table's column
  signature, and export and import as YAML.
- MongoDB run: one client, unordered `InsertMany` per batch; a partial success counts the inserted
  ids and the rest as errors.
- Valkey run (`datagen_valkey*.go`): keys from a pattern, each a string, hash, list, set or sorted set
  with an optional TTL, pipelined 500 per round trip.
- On finish, `notifyStack` sends `datagen.done` (success), `datagen.partial` (warning),
  `datagen.error` (error) or `datagen.canceled` (warning). Cancel stops the context; rows written stay.
- Sample data set (`POST …/sample-schema`): the `starter` scenario at scale 1 in `dbcanvas_sample`
  (customers and orders); when the database exists nothing changes.
- Page `#data-generator`: tabs for an existing table, several tables and a scenario; connection
  (`TargetPicker`), database list, table list with filter and rows; an empty node or database offers
  the sample data set and opens it; the column template (SQL: generator, options, skip, flags
  PK/FK/identity/generated/NOT NULL) or editable field template (MongoDB: add, rename, change BSON
  type, remove; `_id` skipped). A summary counts inserted, skipped/DB-managed and FK columns.
  Preview, Test insert, Generate; progress is polled (inserted/total, rows/s, elapsed, ETA, failed
  rows by error, Cancel).
- A finished SQL job offers "View the rows in Explorer": handoff `dbx-open {connectionId, database,
  sql: "SELECT * FROM <quoted db/schema>.<quoted table> LIMIT 100"}` and `#database-explorer`. The
  connection id is the Explorer id of the same endpoint (`<stackId>~n~<nodeId>` for a canvas node,
  the `aio` shape for an All-in-One instance); the button is offered only when the target has one.

**Contracts** — `POST /api/datagen/stacks/{id}/nodes/{nid}/preview` (ReadOnly route),
`…/test-insert`, `POST …/generate` → `{jobId, warnings}`, `…/generate-set/plan`, `…/generate-set`,
`…/sample-schema`, `…/valkey/preview`, `…/valkey`; `GET /api/datagen/jobs`,
`GET /api/datagen/jobs/{job}`, `…/{job}/file`, `POST …/{job}/cancel`; `/api/datagen/templates…`:
[docs/API_REFERENCE.md](docs/API_REFERENCE.md). CLI `dbcanvas datagen run|fill|jobs`.

**Decisions**
- A test insert before anything is written — because a CHECK or a trigger would otherwise refuse the
  first batch of a table that was just emptied.
- A seed fixes the batch, not the worker — so the same seed gives the same rows whatever the number of
  workers.
- The sample data set never drops or alters a database — so asking for it twice changes nothing.
- PostgreSQL `CREATE DATABASE` runs alone — because it cannot run in a transaction block and has no
  IF NOT EXISTS.
- Unordered InsertMany — so one bad document does not sink the batch.

**Pitfalls**
- A rolled-back test insert still advances an auto-increment counter or a sequence.
- Into a table that has rows, mix the starting row count into the seed, or a second run repeats the
  first one's unique values.

**Check** — datagen_sample_test.go `TestSampleIsTheStarterScenario`; `TestSeedPerBatch`,
`TestSetOrdersParentsFirstAndSizesByRatio`, `TestSetRefusesACycleWithNoNullableKey`,
`TestDataGenTemplates`, `TestValkeyCommands`, `TestFKDistribution`; smoke/render.jsx "next steps: an
EXPLAIN as text the EXPLAIN reader reads, and the rows of a fill in Explorer".

### Data Generator: scenarios

**Build**
- A scenario is a named, related schema created and filled in one job on MySQL, PostgreSQL or MongoDB.
  Tables, keys, indexes, the MongoDB shape, checks and sample queries are a YAML file in
  `app/catalog/scenarios`, embedded; the rows come from one Go function per scenario
  (`datagen_scn_gen.go`, `datagen_scn_<name>.go`). A scenario without a Go function is filled from what
  its columns say (`datagen_scn_yaml.go`, expressions in `datagen_scn_expr.go`, evaluated in Go and
  never sent as SQL); a person's own files are in `<data>/scenarios`.
- A run (`datagen_scn_run.go`): create the database and tables with keys only, generate the rows in one
  stream from one random source while several workers write them, set the deferred references, add
  foreign keys and secondary indexes, write the marker table `_dbcanvas_dataset`, analyze, run the
  checks. Scale 0.01 to 1000 multiplies the main entities.
- Mode `create`, `append`, or `recreate` with the database's name repeated. Data sets a scenario made
  are listed and dropped by their marker.

**Contracts** — `GET /api/datagen/scenarios`, `…/{name}?engine=`, `POST` and `DELETE` for a person's
own; `POST /api/datagen/stacks/{id}/nodes/{nid}/scenario/preview` and `…/scenario`;
`GET …/datasets`, `DELETE …/datasets/{db}?confirm={db}`. CLI `dbcanvas datagen scenarios|run|drop`;
`dbcanvas up --data NODE=SCENARIO`.

**Decisions**
- The rules that tie rows together (an order's total is the sum of its lines) are code, the schema is
  configuration — because a rule across rows does not fit a column's description.
- One random stream, many writers — so the seed fixes every value whatever the number of workers.
- Foreign keys and secondary indexes after the load — because it is faster and lets a cycle load.
- Only a database with the marker is dropped or recreated — so a person's own is never lost.

**Pitfalls** — keep per-row state small: at scale 1000 a generator writes tens of millions of rows and
may hold only what a rule needs across them.

**Check** — `TestScenariosLoad`, `TestScenarioDDLOnlyCreates`, `TestScenarioRowsFitTheSchema`,
`TestScenarioSeedReproduces`, `TestHRMemory`, `TestYAMLOnlyScenario`, `TestScenarioExpressions`.

### Load-tool targets

Query Runner and Benchmark share one target model and one credential resolver.

**Build**
- A target is `qrTarget{stackId, stackName, nodeId, label, engine, type, host, port, via?,
  readOnly?}`. `nodeId` is a target id in one of four shapes:
  - `<nodeId>`: a canvas database node (engine from `engineForType`; port 3306/5432/27017);
  - `<nodeId><aioTargetSep><inst>`: an All-in-One instance (`aioJoinTarget`, `aioSplitTarget`); the
    port is the instance's slot port, never the engine default;
  - `k8s:<endpoint id>`: an operator database in a K3D frame (`k8sTargetPrefix`), LoadBalancer or
    NodePort Services only;
  - `proxy:<Explorer connection id>`: a proxy endpoint (`proxyTargetPrefix`).
  Canvas node ids never contain a colon, so the prefixes never collide with node ids.
- `listSQLTargets`: every running MySQL-family or PostgreSQL node plus every SQL instance of a
  running All-in-One node; host `fqdnOf(hostname, DOMAIN)`. `listK8sSQLTargets` and
  `listProxySQLTargets` are separate lists.
- `listProxySQLTargets`: for every stack, the Explorer's connections (`dexStackTargets`) of kind
  `proxysql`, `pgbouncer`, `haproxy-*` or `router-*` with a MySQL or PostgreSQL engine; `via` = the
  Explorer's product text ("HAProxy → PXC"); `readOnly` = the connection's flag.
- `resolveNodeCredsPort(stackID, target)` returns engine, container id, label, user, password and
  port for every shape: proxy → `resolveProxyTarget` (`dexParseID`, refuse another stack's id, then
  `dexResolve`); All-in-One → `aioInstanceCreds`; node → `resolveClassicNodeCreds` (running with a
  container; MySQL `pxcSecrets.AdminUser`, MongoDB `mongoSecrets.AdminUser`, PostgreSQL
  `pgSecrets.Super()`). Callers branch on `k8sSplitTarget` first and use
  `k8sResolveTarget(…).dialTarget()`.
- Dialling (`dialNodeDSNPort`): the container IP on `networkName(stackID)` through
  `dialEngine(stackID, containerID)`, a go-sql-driver DSN (`qrMySQLDSN`: tcp, 10 s timeout,
  parseTime, native passwords) or a pgx URL (`sslmode=prefer&connect_timeout=10`, database
  `postgres` when blank); `dialAddrDSN` does the same for a Service address with the endpoint's
  sslmode. Opened with `openStackDB`.
- The page key is `<stackId>:<targetId>`; split it on the first colon only, so `proxy:` and `k8s:`
  ids reach the server whole.

**Decisions**
- Kubernetes and proxy targets stay out of `listSQLTargets` — because that list is also the Packet
  Inspector's, which captures inside a database node's container.
- Only network-reachable Kubernetes endpoints — because a load tool needs many long-lived sockets;
  `kubectl exec` per statement would time the process, not the database.
- Proxy targets reuse the Explorer's discovery and accounts.
- The connection is resolved and dialled in the run goroutine — so request latency never includes
  address resolution.
- The network account (MySQL `admin@'%'`, PostgreSQL superuser) — because `root@localhost` and
  peer-auth accounts cannot use TCP; `admin` also has PROCESS, which the gate needs.

**Pitfalls**
- A database is not reachable by its Intranet DNS name from the app; dial the container IP.
- An All-in-One instance's port travels with the credentials; inferring it from the engine dials the
  wrong port.
- A proxy id from another stack is refused before dialling.

**Check** — app/proxyqrtarget_test.go `TestProxyTargetIDs`, `TestProxyTargetResolvesOnlyItsOwnStack`.

### Run history and compare

Finished runs are stored as kept tool runs (see Notifications, stack events, kept tool runs, What's
new).

**Build**
- A finished Query Runner run is always saved (kind `queryrun`, stack id of its first query); a
  Benchmark run only when its measured window is longer than 0 (kind `bench`). Each saved DTO
  carries `saved: true`.
- Benchmark keeps its newest 200 runs in memory, the Query Runner its newest 50. History endpoints
  return `mergeRuns(live, stored)`: the in-memory run wins over its stored copy, newest first by
  `start`, capped at 200.
- `stackNameOf(id)` stamps `stackName` on a run at start so the label survives the stack.
- `RunHistory` (`components/RunHistory.jsx`): one list per tool, rows `{id, at, title, sub,
  status, stack, metrics}`, a checkbox per row with at most two picked (the last two). With runs
  from two or more stacks a radio row narrows to one stack, starting on the shared target's stack.
  Two picked → `RunCompare`: figure, A, B, "B against A" with `change(a,b,better)`: |Δ| < 1 % is
  "about the same", else ▲ better / ▼ worse by the metric's direction, with the percent; a = 0
  shows no percent. `compareExtra` adds tool-specific content.

**Decisions**
- Store the DTO exactly as the tool shows it — so a stored run renders and compares unconverted.
- Memory wins in the merge — because a stored copy can predate the run's end.

**Check** — app/toolruns_test.go `TestToolRunsKeptAcrossReopen`, `TestToolRunsTrimmed`,
`TestMergeRunsMemoryWins`.

### Query Runner

**Build**
- Runs a scenario of 1–16 cards at once. A card is a group of 1–64 sessions, each holding its own
  connection for the card's life, that run a Setup, a Body per iteration and a Teardown. MySQL and
  PostgreSQL families only.
- Files: `queryrun_model.go` (the request and its validation), `queryrun_engine.go` (the run),
  `queryrun_sql.go` (scripts, pauses, placeholders, error classes), `queryrun_series.go` and
  `queryrun_view.go` (what is kept and what the page reads), `queryrun_evidence*.go`,
  `queryrun_faults.go`, `queryrun_expect.go`, `queryrun_report.go`, `queryrun_scenarios.go`.
- Targets: `listSQLTargets` + `listK8sSQLTargets` minus MongoDB + `listProxySQLTargets` including
  read-only ports. A card can connect as another account DBCanvas holds a password for
  (`queryrun_account.go`); the run's own reads stay on the usual one.
- Card rules: start with the run, after a delay, after another card's event, or when the run condition
  first opens; stop at a count, a time limit (at most 3600 s), when the condition closes, after another
  card, or on errors. Pace and think time; a transaction per iteration with an isolation level.
- Run condition (gate): the text or the state of another statement on the server, or a number read by
  a statement (`metric`), re-read every `pollMs` (100 to 60,000).
- Validation (`qrValidate`) refuses anything out of range with the card and the field; nothing is
  clamped. The first version's body (`queries`) is still accepted and read as cards (`qrFromV1`).
- A stop gives running statements 2 s (`qrGrace`) and then ends them on the server (`KILL QUERY`,
  `pg_cancel_backend`), unless the card says to leave them running, in which case the run says which
  statement still runs where.
- Kept per card and second: counts and a latency histogram; per session its segments (waiting, gated,
  running, cut); a statement log. Totals are derived from the seconds, so a range of seconds gives its
  own.
- Evidence: from every server the run touches, a lane of counters and session states once a second,
  and at triggers a snapshot (processlist, locks, transactions, `INNODB STATUS`, …), at most 120 per
  server, 500 rows a source, 3 s a query, on one connection tagged `dbcanvas-qr-evidence` whose
  statements are taken out of the counters.
- Taken from inside a server: thread stacks, a live core, a fatal core; done to its node: a slow disk, a
  frozen filesystem, a suspended device, a stopped process. A fault is undone at its hold time (at most
  1800 s), at Stop, at the run's end, and by a watchdog on the node 60 s after its hold time.
- Expectations are read against the finished run ("Expected vs seen") and give the CLI its exit status.
- Scenarios are the whole form as YAML. Presets are `app/queryrun_scenarios/*.yaml`, embedded and
  written to `<data>/queryrun/scenarios/presets/`; a person's own are beside that folder.
- A run's evidence trigger and a card's first error are told to a Packets flight recorder
  (`queryrun_pktwatch.go`); cores a run took link to the Core dump page and back (`coreqrlink.go`).
- Page `#queryrun` (`QueryRunner.jsx`, `components/queryrun/`): cards, a timeline with a row per
  card and the evidence lanes under it, results, evidence, history and compare. A handoff `qr-sql`
  fills the first card. CLI `dbcanvas queryrun presets|show|run`.

**Contracts**

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/api/queryrun/targets` | `[qrTarget]` |
| GET, POST | `/api/queryrun/runs` | the runs; start one: `{v: 2, scenario, cards, cleanupSQL, expect}` → `{runId, warnings}` |
| GET | `/api/queryrun/runs/{id}` | snapshot, or what is new since the last poll |
| GET | `/api/queryrun/runs/{id}/statements`, `…/evidence`, `…/takes`, `…/report.md` | parts of a run |
| POST | `/api/queryrun/runs/{id}/stop`, `…/kill`, `…/take`, `…/evidence/snapshot`, `…/evidence/case` | act on a run |
| POST | `/api/queryrun/gate-test` | what a run condition sees now |
| GET, POST, DELETE | `/api/queryrun/scenarios…` | presets and saved scenarios |
| POST | `/api/queryrun/nodes/needs`, `…/prepare-slow-disk`, `…/undo-slow-disk` | what a fault needs on a node |
| GET | `/api/queryrun/history` | kept runs |

**Decisions**
- Every statement carries `dbcanvas-qr-<run>-<card>`, and a gate leaves out only what DBCanvas sends to
  look (`dexobserve.go`) — because a gate matching its own reading never opens, while the other cards
  stay visible ("SELECT while the ALTER runs").
- One connection per session, not a pool — because locks, `SET`, temporary tables and transactions
  belong to a session.
- A stopped statement is ended on the server — because a closed client leaves it running there.
- Native drivers over `database/sql` — because a CLI per statement would time the process.
- A fault's confirmation is never read from a scenario file — so an imported file cannot stop a server
  by itself.

**Pitfalls**
- A cancelled in-flight statement is a cut, not an error.
- A watcher that is not reading must miss an event rather than stall a card: send without waiting.
- The evidence connection's own statements must be left out of what it counts.

**Check** — queryrun_test.go `TestQRValidateRefusesOutOfRange`, `TestQRValidateStartRules`,
`TestQRFromV1`, `TestQRHistogramQuantiles`, `TestQRParseScriptSplitsAndPauses`;
queryrun_evidence_test.go; queryrun_faults_test.go `TestQRFaultScriptsAndWatchdog`,
`TestQRFaultConfirmNeverInAScenarioFile`; `TestQRPresetsParseAndValidate`,
`TestQueryRunKeptAcrossRestart`; app/proxyqrtarget_test.go; app/toolruns_test.go.

### Benchmark

**Build**
- Loads a generated dataset and drives one workload for a fixed time; reports TPS, QPS, transaction
  p50/p95/p99, per-statement count/errors/avg/p95/p99, and TPS/QPS each second.
- Targets (`listBenchTargets`): `listSQLTargets` + `listK8sSQLTargets` (MongoDB included) +
  `listProxySQLTargets` without read-only ports + MongoDB nodes: `psm`, `psmrs` members, `psmdb`
  only role `mongos`; All-in-One MongoDB instances (`psmdbsharded` only mongos); port 27017 (the
  instance's client port for All-in-One).
- Vector workload (benchmark_vector.go; Percona Server for MySQL from 9.7.4-4): a table of clustered
  embeddings (10,000 a scale unit), an HNSW index built once the rows are in, nearest-neighbour searches
  with an optional share of inserts, and the index's recall against exact search after the run.
- Start, body = `benchConfig`: workload ∈ `oltp|olap|rw|ro|crud|vector` else 400. crud: `table`,
  `schema` and every filter column match `^[A-Za-z_][A-Za-z0-9_]{0,62}$`; `createDb` forced off.
  Database blank → `dbcanvas_bench`, same pattern. Clamps: scale 1..50, threads 1..128, durationS
  1..3600, warmupS 0..600; seed 0 → `time.Now().UnixNano()`. A proxy target refuses crud ("pick
  the node the proxy fronts") and read-only ports.
- Phases `preparing → loading → warmup → running → done|error|stopped`; `message` names the step
  ("creating database", "creating schema", "loading data", "reusing existing dataset",
  "introspecting table|collection").
- SQL path: createDb runs `CREATE DATABASE IF NOT EXISTS` (MySQL) or checks `pg_database` then
  creates (PostgreSQL) on a connection with no database. Pool threads + 2. Schema (`benchDDL`):
  `bench_customer`, `bench_product`, `bench_order`, `bench_order_item`, `bench_meta(k,v)`; explicit
  ids; foreign keys order→customer, item→order ON DELETE CASCADE, item→product; indexes on geo,
  email, category, customer, ts, status, order, product. Load is deterministic from the seed: per
  scale factor 10,000 customers, 1,000 products, 100,000 orders with 1–4 items; multi-row INSERTs of
  500 rows (1,000 items), orders before their items; emails `user<N>@example.com`; `scale` and
  `seed` written to `bench_meta`. `rowsTarget` counts what the load writes: customers + products +
  3.5 × orders.
- Reuse only when this run keeps data and `bench_meta` scale and seed equal this run's; otherwise
  drop, create and load. Next order id = max(MAX(order_id), orders loaded); next item id =
  MAX(item_id).
- Units: OLTP = one transaction of 3 point selects, 2 range selects, a status update, an order
  insert with items, a delete. RW = transaction of order insert, 2 updates, delete, 2 point
  selects. RO = autocommit 10 point selects + 2 range selects. OLAP = one of five aggregates per
  unit (revenue by category, monthly revenue, top 50 customers, order value by country/segment, top
  100 products since a random 30–330 days ago). PostgreSQL placeholders rewritten `?` → `$n`.
- Cleanup: keepData off and not crud → drop the `bench_*` tables on a fresh 60 s context. The
  database is never dropped.
- CRUD path: introspect the table through the Data Generator (`dbConnFor`, `tableMeta`); filter
  columns = chosen or the primary key (none → error); inserts from the Data Generator's column
  generators with `INSERT IGNORE` / `ON CONFLICT DO NOTHING`; update/delete/select filter on a random
  non-empty subset of the filter columns with values from a pool of 2,000 sampled rows refreshed
  every 3 s, written as literals. The op is picked by weights insert/update/delete/select
  (negatives → 0; all 0 → uniform). Never creates, loads or drops.
- MongoDB path: the driver via `mongoClientFor`; collections `bench_customers`, `bench_products`,
  `bench_orders` (items embedded; product category and customer country/segment copied onto the
  order), `bench_meta {_id:"params", scale, seed}`; indexes products.category,
  orders.customer_id/order_ts/status. Buckets `point_find`, `range_find`, `insert`, `update`,
  `delete`, `agg_q1..5`; `ErrNoDocuments` is not an error. CRUD on a collection filters on `_id` by
  default. Same reuse and cleanup rules.
- Measurement: warmup is not recorded. A sampler appends `{t, tps, qps}` each second (at most
  4×3600 points); a snapshot thins to ≤ 300 averaged points. `elapsedS` = measured window;
  TPS = txns / elapsed, QPS = statements / elapsed. A unit counts as a txn when recorded while the
  context is alive; txn latency only on success. Statement failures after the context ended are
  dropped.
- Stop sets `stopped` from any running phase and cancels; cleanup still runs.
- Page `#benchmark`: defaults database `dbcanvas_bench`, create on, OLTP, scale 1, threads 8,
  duration 30, warmup 5, keepData off, seed 0, weights 25 each. Workload buttons OLTP / OLAP /
  Read-Write / Read-Only / CRUD. CRUD shows a table select (Data Generator `tables`), weights,
  filter checkboxes (Data Generator `columns`, preset to the primary key) and hides Scale and Keep
  data; proxy targets are disabled for CRUD with the reason. Polled every 800 ms. Result: headline
  QPS for `ro`/`olap` else TPS, txns, queries, elapsed, p50/p95/p99, the other rate, a load progress
  bar (`rowsLoaded / rowsTarget`), the per-second chart once there are 2 points, a per-statement
  table. Compare metrics TPS, QPS (higher), p50/p95/p99 (lower); comparing two runs adds both series
  on one chart aligned on seconds from start (QPS when both are ro/olap).

**Contracts**

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/api/benchmark/targets` | `[qrTarget]` |
| POST | `/api/benchmark/runs` | `{stackId, nodeId, database, createDb, workload, scale, threads, durationS, warmupS, keepData, seed, table?, schema?, filterColumns?, weights?:{insert,update,delete,select}}` → `{runId}` |
| GET | `/api/benchmark/runs/{id}` | `{id, status, message?, workload, engine, label, database, table?, scale, threads, durationS, keepData, rowsLoaded, rowsTarget, elapsedS, txns, queries, tps, qps, txnP50Ms, txnP95Ms, txnP99Ms, stmts:[{type,count,errors,avgMs,p95Ms,p99Ms}], start, end?, stackId?, stackName?, nodeId?, series?:[{t,tps,qps}], saved?}` |
| POST | `/api/benchmark/runs/{id}/stop` | snapshot |
| GET | `/api/benchmark/history` | `[run]` |

**Decisions**
- MongoDB uses embedded documents and single-collection aggregations — because a `$lookup`
  translation of the star schema benchmarks the wrong thing.
- CRUD introspects through the Data Generator's admin path — because the workload account may lack
  rights to that path.
- CRUD filter values are SQL literals — to avoid per-driver placeholder differences.
- Cleanup runs on a fresh context — so a stopped or expired run still drops its tables.
- Proxies carry every workload but CRUD (the layout comes from a database node) and never a
  read-only port (the run loads data first).

**Pitfalls**
- About a thread count of errors at window close are cancelled in-flight statements; drop errors
  whose context ended.
- Reuse only when the current run also keeps data; a keepData-off run always reloads and drops.
- New order ids start past both the loaded range and any kept inserts.
- Read-Only is read-only only in the workload phase; the run still creates the database and loads
  and drops the dataset unless a matching kept dataset exists.

**Check** — app/benchmark_mongo_test.go `TestMongoStmtBucketsRegistered`, `TestMongoBuildOrderDoc`,
`TestMongoCrudFilterOf`, `TestMongoCrudWeightsHonored`; app/toolruns_test.go `TestThinSeries`,
`TestSampleSeries`.

### Sample Client Code: catalogue and generation

**Build**
- A sample is `database/language/client/scenario` (`scSampleID`, `scParseSampleID`: four non-empty
  parts). `scResolveSample` reports three distinct errors: no samples for the database, no such
  client, client lacks the scenario.
- Databases (`scDatabases`): `mysql` (Percona Server, PXC, MySQL Community, MariaDB), `postgres`,
  `mongodb`, `valkey`. Languages: python, node, go, java, dotnet, shell.
- Clients:
  - mysql: python/mysql-connector, python/pymysql, node/mysql2, go/database-sql, java/jdbc,
    java/hikari, dotnet/mysqlconnector, shell/mysql;
  - postgres: python/psycopg, node/pg, go/database-sql (pgx), java/jdbc, java/hikari,
    dotnet/npgsql, shell/psql;
  - mongodb: python/pymongo, node/mongodb, go/mongo-driver, java/mongodb-driver,
    dotnet/mongodb-driver, shell/mongosh;
  - valkey: python/valkey-py, node/iovalkey, go/go-redis, java/valkey-java,
    dotnet/stackexchange-redis, shell/valkey-cli.
  Order: language order, then registration order.
- Scenarios (`scOpsFor`): connect (nothing), create (schema + create), read (schema + seed + read),
  update (schema + seed + update + read), delete (schema + seed + delete), crud (schema + create +
  read + update + delete). A seed insert is reported as SEED.
- A client has label, summary, runtime, system packages, `Deps []scDep{manager pip|npm|gomod|maven|
  nuget, name, version, import, license (SPDX), url, note}`, `Files(scGen)`, `Run(scGen)`.
- Catalogue (`scCatalog`): `{databases:[{id, label, blurb, clients:[{id:"language/client",
  language, languageLabel, client, label, summary, runtime, scenarios, requires, deps}]}],
  scenarios}`; `requires` = system package labels, then `name (manager)` per dep.
- Generation context (`scNewGen`): database `dbcanvas`, table or collection `customers`, Valkey key
  prefix `{dbcanvas}:`; CA path only for TLS verify; client cert/key `<dir>/client-cert.pem`,
  `<dir>/client-key.pem` only for mutual TLS; Java `<dir>/truststore.p12`, `<dir>/keystore.p12`
  (password `changeit`); pgJDBC key `<dir>/client-key.pk8`; MongoDB combined `<dir>/client.pem`.
- Data: SQL `customers(id, name, email, created_at)` per dialect; demo row `Alice`,
  `alice@example.com`, updated to `alice@example.org`.
- Every file starts with a four-line header in its comment syntax: `Generated by DBCanvas —
  <sample id>`, `Target: host:port (product), as <user>, TLS <mode>`, a blank line, a lab-password
  warning. No licence text.
- Templates are Go `text/template` with escaping functions `q` (strconv.Quote for
  Python/JS/Go/Java), `cs` (C#), `sq` (POSIX single quotes), `urlq`, `xml`, `xmlComment`, plus
  shared DDL and demo functions. A failing template renders a file whose body is the error.
- Project files: Python `crud.py` + `requirements.txt`; Node `crud.js` + `package.json`; Go
  `main.go` + `go.mod`; Java `pom.xml` + `src/main/java/DbCanvasCrud.java`; C# `Program.cs` +
  `DbCanvasSample.csproj` (net8.0); shell `crud.sh` (`crud.js` for mongosh). Manifests come from
  the same `Deps` the installer uses.

**Contracts** — `GET /api/samplecode/catalog`; sample id format; project dir
`/root/dbcanvas-samples/<sample id with / → ->`.

**Decisions**
- One template per client — because a sample must read like idiomatic code for its driver.
- Templates use public driver APIs; dependencies are fetched at run time, never vendored; licences
  are recorded per dep and shown before install.
- Generated projects carry no licence header; the exception that covers them is stated once in
  docs/SAMPLE_CODE.md.
- Valkey keys carry the `{dbcanvas}` hash tag — so multi-key commands land in one slot on a cluster
  and still work standalone.
- C# quoting is its own function — because C# reads Go's `\x01` as up to four hex digits.

**Pitfalls**
- Credentials are arbitrary strings; escape per target language.
- `xmlComment` neutralises `--`, because node labels reach a pom.xml comment.

**Check** — app/samplecode_test.go `TestSampleCodeRendersEverySample`,
`TestSampleCodeCarriesTheDeployment`, `TestSampleCodeFilesCarryProvenanceAndNoLicence`,
`TestSampleCodeHeaderIsShort`, `TestSampleCodeRegistryIsConsistent`,
`TestSampleCodeEveryDatabaseHasAShellAndALibrary`, `TestSampleCodeJDBCAndHikari`,
`TestSampleCodeSampleIDRoundTrip`, `TestSampleCodeProjectDirsAreDistinct`,
`TestSampleCodeScenarioOps`, `TestSampleCodeCatalogue`, `TestSampleCodeClientsAreScopedToOneDatabase`,
`TestSampleCodeCatalogueSerialisesForThePage`, `TestSampleCodePomBuildsWithTheOldestShippedMaven`,
`TestSampleCodeCsprojBuildsOnEverySDK`, `TestSampleCodeCSharpQuoting`; app/samplecode_dump_test.go
`TestSampleCodeDump` (`SCDUMP=<dir> SCTLS=verify SCMTLS=<cert user> go test -run
TestSampleCodeDump ./app`, then compile the output with each toolchain).

### Sample Client Code: endpoints and TLS

**Build**
- Endpoints come only from the Linux Client's own stack (`scStackTargets`), sorted by label:
  - every running database node (engine from `engineForType`, plus `valkey`/`valkeycluster`),
    except MongoDB config servers; id = node id; role `primary` outside a frame, `member` inside
    (label `frame · node`); mongos role `router`; replica-set members get a note and `replicaSet`;
    `secondary`/`replica` role `replica`;
  - each running All-in-One instance (id `aioJoinTarget`, role `instance`);
  - a `psmrs` frame: `<frameId>#frame`, all member FQDNs, the set name, role `primary`;
  - a `valkeycluster` frame: `<frameId>#frame`, all shard addresses;
  - `innodb`/`mysqlceinnodb`: MySQL Router on the first running member, `<frameId>#router-rw`
    (6446) and `<frameId>#router-ro` (6447);
  - HAProxy fronting one cluster: `<nodeId>@write`, `<nodeId>@read`;
  - PgBouncer: `<nodeId>@pool` (wildcard pool, database `dbcanvas`) and, with routing `rw-ro`,
    `<nodeId>@pool-ro` (database `<pgbDatabase>_ro`);
  - ProxySQL: `<nodeId>` on `proxysqlMySQLPort`, backend via `backendFrameForProxySQL` (chains
    resolve).
  Kubernetes operator databases are not offered.
- Host = probed FQDN or `fqdnOf(hostname, DOMAIN)`; port = engine default; major from the node's
  series fields or the first two version components.
- Accounts (`scCredentials`): MySQL the app account (`pxcSecrets.AppUser`, falling back to admin);
  PostgreSQL the superuser; MongoDB `admin` (target dropped without a password), auth DB `admin`;
  Valkey `default` + `valkeyPasswordFor(dep)`. Proxies use their backend's first running member's
  account.
- TLS default (`scDeriveTLS`): MySQL generated cert → verify, else require; PostgreSQL generated
  cert → verify, else off; MongoDB generated cert and TLS on at deploy → verify, else off; Valkey
  off; HAProxy and ProxySQL off; PgBouncer verify when the PgBouncer node has a generated cert. Each
  carries a one-sentence `why`. CA path on the client: Debian family
  `/usr/local/share/ca-certificates/dbcanvas-ca.crt`, else
  `/etc/pki/ca-trust/source/anchors/dbcanvas-ca.crt` (`scCAPath`), from the Linux Client's OS for
  every target.
- A `tls` override ∈ off|require|verify replaces mode and `why`; other values keep the default.
- Client certificates: names from the Intranet's issued-certificate store; content from
  `dbCertDir/<user>.crt|.key` on the Intranet (user checked by `validCertUser`).

**Contracts** — `GET /api/stacks/{id}/nodes/{nid}/samplecode/targets` →
`{targets:[{id, label, engine, kind, product, major?, host, port, hosts?, replicaSet?, user,
database, role, note?, tls:{mode, ca?, why}}], clientCerts:[name], os, caPath,
unsupported:{"db/lang/client": reason}}`; no password. Endpoint ids `<nodeId>`, `<frameId>#frame`,
`<frameId>#router-rw|ro`, `<nodeId>@write|read`, `<nodeId>@pool|pool-ro`, All-in-One joined id.

**Decisions**
- Same-stack endpoints only — because generated code reaches hosts by their stack DNS names.
- MySQL samples use the app account — because root@localhost cannot use TCP and an application
  should not run as a superuser; PostgreSQL has no app account.
- MongoDB defaults to off even with a certificate — because DBCanvas does not turn on cluster TLS
  for the user.
- HAProxy defaults to off — because it passes TCP through under its own name, so verification
  checks the wrong name; PgBouncer terminates TLS, so its own certificate verifies.
- A password reaches the browser only inside a generated sample; the client key goes Intranet → app
  → Linux Client, never through the browser.

**Pitfalls**
- A client certificate with TLS off is refused; a client whose engine differs from the endpoint's
  is refused with "pick a client for this database".

**Check** — app/samplecode_targets_test.go `TestSampleCodeTargetsFromTopology`,
`TestSampleCodeTargetsSkipStoppedNodes`, `TestSampleCodeTargetsGroupReplicationRouter`,
`TestSampleCodeRefusesMismatchedClient`; app/samplecode_test.go `TestSampleCodeTLSDerivation`,
`TestSampleCodeTLSOverride`, `TestSampleCodeTLSSyntaxIsPerDriver`, `TestSampleCodeJavaTrustMaterial`.

### Sample Client Code: environment plan, jobs and page

**Build**
- Only a running `linuxclient` node is accepted; any other type → 400 naming the type.
  `GET /api/samplecode/nodes` lists every running Linux Client with stack, label, FQDN, OS, OS
  version and its stack's endpoint count, sorted by stack then label.
- `scBuild` (generate and run): resolve the sample → refuse a client this OS release cannot run
  (`scUnsupported`, before the target) → find the target ("not in this stack any more") → engine
  match → TLS override → mTLS check → `scNewGen` → `scBuildPlan(c, g, os, cfg.UseProxy)`. OS = the
  Linux Client's `os` + design `OSVersion`.
- Generate (ReadOnly route) → `{sample, title, explain, target, dir, files, plan, runCmd, deps,
  requires}`; changes nothing. `explain` is two sentences: language, client, operations, TLS, mTLS,
  what will be installed.
- Plan: `dir`; `system` steps (runtime packages, client system packages, `openssl` for Java with
  mTLS); `deps` steps (pip into the shared venv `/root/dbcanvas-samples/.venv`, npm in the project,
  `go mod tidy`, Maven into ~/.m2, NuGet); `prepare` steps (Java: PKCS#12 truststore from the CA
  with keytool, keystore from the client cert with openssl; pgJDBC: PKCS#8 DER key); a `run` step.
  Each step has `id, label, kind (system|dep|prepare|run), show`; `check`, `cmd`, `env`, `dir` stay on
  the server.
- `scSysPackages`: logical ids with `Check`, `Packages(os,target)`, optional `Alt`, `Repo`
  (percona-release product chosen by the target's series), `Modules` (EL dnf streams), `Tarball`,
  `Unsupported`. Installers `scInstallRHEL` (dnf, module disable/enable + `distro-sync`, Alt
  fallback), `scInstallEL7` (yum), `scInstallDebian` (apt-get noninteractive), `scInstallTarball`
  (download, SHA-256 check before unpacking, refuse an unpinned arch, symlink into /usr/local/bin).
- Pinned upstream tarballs where the distribution has nothing new enough: Go 1.27.1 (Debian 12,
  CentOS 7), Node.js 22.23.2 (Ubuntu 22.04; glibc-2.17 build on CentOS 7, x86_64 only), .NET SDK
  10.0.401 (Debian), Temurin JDK 21.0.12.1+1 and Maven 3.9.16 (CentOS 7). Minimums Go 1.24, Java
  release 17, .NET SDK 8. On CentOS 7 .NET (GLIBCXX_3.4.21 missing) and valkey-cli are unsupported,
  reported per client (`scUnsupportedOn`).
- A Linux Client deployed with `useProxy` gets `http://intranet.<DOMAIN>:3128` for package installs
  and as http(s)_proxy, with `no_proxy=localhost,127.0.0.1,.<DOMAIN>`.
- Run (`POST …/samplecode/runs`, action ∈ save|prepare|run|reset, else 400) → `{jobId}`; the job
  runs in the background, at most 20 minutes, on the node's engine.
  - reset: needs only a parseable sample id (works after the endpoint is gone); removes only the
    project dir, refusing anything outside `/root/dbcanvas-samples`; caches stay.
  - save: write the project. prepare: system steps, write, deps and prepare steps. run: prepare,
    then the program.
  - A step with a check runs it first and logs "<label>: installed" / "missing"; a failing step ends
    the job `error` with "<label> could not be installed" / "failed". Commands run as `bash -lc`,
    prefixed `cd <dir> || exit 1` when a dir is set.
  - Files go through `CopyFile` (0644 or the file's mode); with a client cert also
    `client-cert.pem` 0644, `client-key.pem` 0600, `client.pem` (cert + key, assembled in Go) 0600.
  - The program logs `cd <dir> && <run>`, stdout as `out`, stderr as `err`, sets `ran` and `exit`;
    non-zero exit → `error` "exit N". Java runs with `scJavaHome`, Go with `HOME=/root` and the
    toolchain PATH, .NET with `scDotnetEnv`.
- Job `{id, stackId, nodeId, sample, action, status: running|done|error|canceled, message?, dir?,
  exit, ran, start, end?, log:[{time, kind: step|cmd|out|err|ok|skip|fail|info, text}]}` in memory;
  finished jobs older than an hour are dropped when a new one starts. Stop marks `canceled` and
  cancels: the exec in flight finishes on the node, nothing after it starts.
- Page `#sample-code`: with no running Linux Client, an explanation and one "Add a Linux Client to
  <stack>" button per live stack (`addNodeTo(stackId, 'linuxclient')`; deploying stays manual).
  Otherwise: Linux Client picker (no adoption), Target picker (starts on the shared node when it is
  in this stack), Client select filtered to the target's engine (unsupported entries show the reason;
  the selection snaps to a runnable client), Example, TLS (blank = as deployed), Client
  certificate. Selection survives target changes where still valid; TLS and certificate reset when
  the target changes. Code regenerates on every change. File tabs with Copy and Download (one file
  each, `/` → `-`). Buttons Run, Prepare environment, Save to Linux Client, Reset, Stop, Open
  terminal (root shell on the client). Job polled every 700 ms; log lines prefixed `$` cmd, `✓` ok,
  `✗` fail, `·` info. The node panel's Sample Client Code button hands over
  `dbcanvas.sampleCodeNode`, applied once.

**Contracts**

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/api/samplecode/nodes` | `{nodes:[{stackId, stackName, nodeId, label, fqdn, os, osVersion, targets}]}` |
| POST | `/api/stacks/{id}/nodes/{nid}/samplecode/generate` | `{sample, target, tls?, clientCert?}` |
| POST | `/api/stacks/{id}/nodes/{nid}/samplecode/runs` | `{sample, target, tls?, clientCert?, action}` → `{jobId}` |
| GET | `/api/stacks/{id}/nodes/{nid}/samplecode/runs/{jid}` | job; 404 "job not found — it may have finished long enough ago to be forgotten" |
| POST | `/api/stacks/{id}/nodes/{nid}/samplecode/runs/{jid}/stop` | job |

Linux Client OS ids: oraclelinux 8/9/10, ubuntu 22.04/24.04, debian 12/13, centos 7 (`EOL=on`).

**Decisions**
- Samples name logical requirements, never apt or dnf; only `scSysPackages` knows package managers
  — so a new base image changes one table.
- Every step is checked before it runs — so a second run installs nothing.
- One shared virtualenv — because Debian and Ubuntu mark system Python externally managed (PEP 668).
- The JDK check asks whether javac compiles release 17 — because `command -v javac` passes on JDK 11.
- EL module switches run `dnf distro-sync` — because a half-switched maven stream leaves dangling
  jar symlinks.
- Upstream tarballs only where needed, pinned per arch, and the package manager is skipped then —
  to avoid two runtimes on PATH.
- Jobs are polled, not streamed — because progress is per step and a step is one exec.
- Unsupported clients are refused before the target is resolved — one sentence instead of a failed
  install.
- Only a Linux Client — because the feature installs packages and runs programs as root.

**Pitfalls**
- A secret is never written through a shell step or echoed; files go through `CopyFile`.
- Reset stays inside the samples root.
- Classes compiled at release 17 fail on a Java 11 runtime; run with the JDK that compiled.
- `go run` must find the toolchain `go mod tidy` used.
- .NET on Debian needs ICU installed explicitly.
- Install per release, not per family (EL8 module streams differ from EL10).

**Check** — app/samplecode_test.go `TestSampleCodeEveryStepIsCheckedExceptTheRun`,
`TestSampleCodePlanCarriesTheProxy`, `TestSampleCodeResetIsConfinedToTheSamplesRoot`,
`TestSampleCodeInstallsPerDistribution`, `TestSampleCodePlansForTheReleaseNotJustTheFamily`,
`TestSampleCodeChecksAssertVersionsNotJustPresence`,
`TestSampleCodeUpstreamRuntimesArePinnedAndVerified`,
`TestSampleCodeDotnetComesFromTheDistributionWhereItCan`.

## Diagnose

Diagnose reads what a database left behind — logs, pt-stalk captures, MongoDB FTDC, packets, core
dumps — from a running node or from an uploaded file, and turns it into a time line, verdicts and
advice. Each tool keeps its analyses in memory unless stated; a restart loses them. Every handler
checks only `currentUser` (one account). A POST marked ReadOnly may be called with a read token;
every WebSocket needs the write scope.

### Diagnose workspace

**Build**
- Diagnose is one page at `#diagnose/<tab>` (tabs `logs`, `pt-stalk`, `ftdc`, `packets`,
  `core-dump`, `analysis` (Investigations), then the Kubernetes tabs `k8s`, `k8s-dump`,
  `k8s-debugger`; `DIAGNOSE_TABS` in `lib/route.js`). `DiagnoseTabs` draws the heading "Diagnose",
  one line, and a `role=tablist` of the tabs present in navigation; arrow keys, Home and End move
  and open; a divider stands before the Kubernetes tabs.
- A tab that cannot read the shared node (FTDC on a non-MongoDB node, pt-stalk on a non-MySQL node,
  Packets on a non-database engine) is greyed, with the reason as title and `aria-description`, and
  the active tab shows the reason as a warning under the heading. It still opens.
- Tools take their node from the shared target and accept `?target=`.

**Decisions** — greyed tabs still open — because each tool also reads uploaded files.

**Check** — smoke/render.jsx 'shared: the Diagnose source bar is a radio group with only the
sources a tool takes', 'page titles: the Diagnose tools draw no h1, PageHead draws exactly one'.

### Log Summary

**Build**
- A bundle = several logs parsed together into one time-ordered event list, a state track per
  source (phases), severity buckets per source, and findings. Bundles live in memory (`lsBundles`,
  newest 12) with each source's raw bytes for download and reparse; ids `log-<unixnano>`. A missing
  bundle's 404 says bundles are lost on restart.
- Targets = Packet Inspector targets (`listPktTargets`) plus Kubernetes sources
  (`listLogK8sTargets`).
- Collect: several node ids of one stack; `lines` default 5000, max 200,000; 90 s timeout; one shared
  `ReadAt` instant for every source; partial failures go into `note: "could not read: …"`, all
  failed → 502. Default label `<stack> · N node(s)`.
- On-node read (`lsTailRaw`): MySQL tails the first readable of `pktServerLogPaths`; PostgreSQL tails
  its log and appends `journalctl -o cat -u` of patroni/repmgrd/repmgr when enabled or active, as one
  source; MongoDB `pktMongoLogPaths`; Valkey file paths, then the journal. The path comes back on
  stderr as `#lsummary-path:`.
- Kubernetes (`logsummary_k8s.go`): for every K3D frame whose operator is pxc, psmdb, pg, pgo, cnpg
  or ps: `<cluster> · operator` (`kubectl logs deploy/<operator>`, cnpg in `cnpg-system`), one
  target per member pod (`lsK8sMemberSelector`), a `~pbm` backup-agent target per PSMDB pod,
  `<cluster> · kubernetes events` (`kubectl get events -o json`), and for pxc with a `<cr>-pitr`
  Deployment the binlog collector. Target id `<k3s node id>#<what>` (`aioJoinTarget`). Member reads:
  PXC `kubectl exec … tail /var/lib/mysql/mysqld-error.log`, falling back to the `logs` sidecar with
  its JSON envelope unwrapped; PSMDB `/data/db/logs/mongod.log`; PS operator container `mysql`
  stdout; pg/pgo patroni stdout of container `database` + `tail /pgdata/*/log/*.log`; cnpg container
  `postgres` stdout parsed as operator output.
- Upload: multipart `files` (or `file`), at most 12 files of 128 MB each, optional `engine` (all
  files) and `label`.
- Parse pipeline (`lsBuild`): per source sniff the engine (`lsSniffEngine`: Kubernetes Events JSON
  first, then operator vocabulary, then header-match counts over ≤ 800 lines, default MySQL) → fold
  multi-line records → sniff the flavour → classify by catalogue → resolve state per flavour → apply
  the clock offset → merge all sources by (ts, src, line) → rewrite member UUIDs to node names
  pooled across sources (first occurrence only, UUID kept in parentheses) → collapse repeats → cap
  120,000 events → number → summary → phases → findings.
- Severity is meaning, not log level: `ok|warn|bad|info` (Good / Warning / Bad / Background); the
  level is only a floor unless a rule says otherwise (`lsRule.overLevel`). Classes: startup,
  shutdown, crash, membership, state, transfer, network, quorum, flowcontrol, replication, conflict,
  client, storage, config, security, other, plus operator classes.
- Collapse: only network, flowcontrol, client, config, security, storage, conflict and other fold,
  per source, into the latest event with the same signature (class|label|peer|state) within 60 s.
- Catalogues: MySQL family — Galera (`lsGaleraRules`), Group Replication (`lsGroupRules`), async
  replication (`lsReplRules`), together `lsMySQLRules`; PostgreSQL, Patroni, repmgr (`lsPGRules`,
  `lsPatroniRules`, with a performance advisor); MongoDB replica set, standalone and mongos
  (`lsMongoRules`, `lsShardRules`, slow-query totals, shape digest, configuration from startup
  lines); Valkey standalone, replication, cluster and systemd records; PXC operator and PITR
  collector; PSMDB operator and pbm-agent; Percona PG, Crunchy and CNPG operators; PS operator;
  Kubernetes Events. Anything else falls back to the Packet Inspector's line classifier.
- Findings (`lsFindings`): a generic set (crash, unclean restart, partition, quorum, disagreement,
  unavailability, transfer, desync, replication broken, silent reconnect, replica lag, bootstrap,
  clean stop, flow control, coverage, healthy), then the flavour sets (`lsGRFindings`,
  `lsMongoFindings`, `lsPGFindings`, `lsValkeyFindings`, `lsPXCOpFindings`, `lsPSMDBFindings`,
  `lsPGOpFindings`), worst first, each gated on the source flavour. Shape: id, sev, title, detail,
  advice, at, until, sources, events.
- Phases: each runs to the next; the last runs to the window end (silence = still in that state)
  except a DOWN track. Coverage ends at max(ReadAt, last timestamp); sources that do not overlap are
  flagged `disjoint`.
- Reads: an events page (filters `sev` csv, `src`, `class`, `q`, `fromTs`, `toTs`; `limit` 1–2000
  default 200; `offset`; `around` centres the page on the nearest event and returns `nearestNo`); a
  timeline (`buckets` 2–1000 default 180; filters apply to ticks, never to the state track); `at` =
  every source's state at one instant, the nearest non-info event before and after, and `agree` on
  member count; raw = the whole file, or a JSON window around `line` (`context` 1–500 default 40);
  offset = set one source's offset in seconds and reparse the whole bundle.
- Page (`LogSummary.jsx`): a multi-node `TargetPicker` limited to one stack, seeded from the shared
  target; lines per node default 5000; an upload panel; bundle chips; the verdict above the swimlane,
  narrowed by a dragged window; clicking an instant opens a snapshot (`/at`); list or per-node column
  layout; record detail with raw context and "send to Scratchboard" (type `logfilter`); bundles from
  Operator Summary arrive via handoff `ls.bundle`. The clock offset is API only.
- Node identity colours: five slots from the cool hue arc (`NODE_SLOTS`, `--node-1..5`); a sixth
  source is neutral; the name is always printed.

**Contracts**

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/api/logsummary/targets` | `[qrTarget]` |
| GET | `/api/logsummary/bundles` | list |
| POST | `/api/logsummary/collect` | `{stackId, nodeIds, lines, label}` |
| POST | `/api/logsummary/upload` | multipart |
| GET, DELETE | `/api/logsummary/bundles/{id}` | GET → `{bundle, findings, phases}` |
| GET | `…/{id}/events`, `…/{id}/timeline`, `…/{id}/at?at=<epoch>` | reads |
| GET | `…/{id}/sources/{src}/raw[?line=&context=]` | raw file or window |
| POST | `…/{id}/offset` | `{src, offset}` → `{bundle, findings, phases}` |

Bundle JSON: id, label, created, origin (`upload|node`), stackId, stackName, sources[],
summary{sources, events, firstTs, lastTs, counts, classes, top, overlap, disjoint}, note; source
fields `lsSource` (flavour, readAt, untimed, mongo, mongoConfig, pxcConfig, pgPerf); events
`lsEvent`. Engine strings `mysql|postgres|mongodb|valkey`, `pktEngineOperator`,
`pktEngineK8sEvents`; pseudo-paths `lsPathPITR`, `lsPathPBM`. Operator Summary also creates bundles
(`lsNewBundle("Operator Summary · …")`). UI client `lib/logApi.js`.

**Decisions**
- Severity from the record's meaning — because a PXC log narrates crash, eviction and SST almost
  entirely at [Note].
- Records are folded — because Galera view and quorum blocks carry the facts below an uninformative
  header.
- State, membership and transfer events never collapse — because folding them corrupts the state
  track.
- UUID→name rewrite runs after merging — because a UUID's name is usually in another node's file.
- `ReadAt` is a node-read source's coverage end — because a healthy member writes nothing and its log
  "stops" hours before the read, which would report one cluster's logs as disjoint.
- PostgreSQL log and Patroni/repmgr journal are one source — because the failover decision and its
  effect are split across the two, and Patroni under systemd writes only to the journal.
- Every mongod log goes through the MongoDB parser; the sniff picks the flavour only; mongos is
  sniffed before replica set.
- The PXC member log is read from the data volume, sidecar as fallback — because container stdout is
  the entrypoint's `bash -x` trace and exec fails on a member that is down.
- An offset change reparses — because collapse and phases depend on time.
- Kubernetes Events, then operators, then databases in the sniff — because event text is full of
  other engines' vocabulary.

**Pitfalls**
- A Kubernetes target id is composite; resolve it (`lsK8sResolveOp`) before `pktResolveTarget`, or
  the k3s node itself is tailed.
- Sniff the PSMDB operator before the PXC operator (same controller-runtime line shape).
- A finding that matches only event shape describes Group Replication in Galera terms; gate on
  flavour.
- MySQL Shell instance probes log [ERROR] on a healthy InnoDB Cluster; that rule keeps its own
  severity.
- Tailwind emits only literal class strings; spell out the 40 % node border (`NODE_EDGE_SOFT`).
- A PXC restore erases members' error logs; read them before restoring.

**Check** — logsummary_test.go `TestLogSummaryPhasesTile`, `TestLogSummaryStateAtPartition`,
`TestLogSummaryBucketsCoverWindow`, `TestLogSummaryDisjointSources`, `TestLogSummaryClockOffset`,
`TestLogSummaryQueryFilters`, `TestLogSummaryEventsAreOrdered`,
`TestLogSummaryCrashEvidenceIsNeverLost`, `TestLogSummaryDropsNoise`; logsummary_pxcop_test.go
`TestSilentSourcesStillOverlap`, `TestCollectorSidecarUnwraps`, `TestOperatorLogParsesAsItsOwnEngine`;
`TestPSMDBOperatorIsNotThePXCOperator`, `TestThreePGOperatorsAreToldApart`,
`TestK8sEventsAreASourceOfTheirOwn`, `TestInnoDBClusterShellProbeIsNotAFailure`; per-flavour suites
logsummary_{grouprepl,mongo*,postgres,valkey,pgop,psmdbop,psop,pxcop}_test.go; corpus
`app/testdata/logsummary/`.

### Log Summary: incidents, reproduction and lab cases

**Build**
- Every line explained (`logsummary_explain.go`): one note per record of a source, events and lines
  that are not, with what the record means given its neighbours; the Files view reads it by range.
- Incidents (`logsummary_incidents.go`): findings on the same nodes within 60 s (`lsIncidentSlack`) are
  one incident with its steps in order; a gap of 600 s splits one. Each conclusion says what it rests
  on: recorded, inferred, absent, log limit or DBCanvas.
- Evidence from the host (`logsummary_host.go`): pasted `journalctl`, `dmesg`, replica status or
  Kubernetes events become a source of the bundle, tied to a node, and the bundle is read again.
- A process that ended with no record of it (`logsummary_ends.go`), and PostgreSQL records copied in
  by pg_basebackup or pg_rewind (`logsummary_copied.go`), are told from the node's own.
- More logs: ProxySQL, XtraBackup, pgBackRest and PgBouncer beside the servers' (`logsummary_proxysql.go`,
  `logsummary_xtrabackup.go`, `logsummary_pgtools.go`).
- The DBCanvas layer (`logsummary_layer.go`): what DBCanvas did and saw in the window, from
  `live_events`, over the lanes; it can confirm a reading, never replace it.
- Lint (`logsummary_lint.go`): conclusions that contradict each other are shown as an inconsistency of
  the reading, with the rule.
- Generate (`logsummary_reproduce.go`): an incident turned, by fixed rules, into what was done and the
  steps that would make the same lines appear, with what the logs do not say listed as assumptions.
  Run in DBCanvas (`logsummary_run.go`) builds a new stack with a 4-hour lifetime, performs the steps,
  reads its logs and compares them record by record.
- Lab cases (`logsummary_lab.go`, `logsummary_lab.json`): incidents whose cause is known, reduced to
  signatures; the most similar one is shown beside an incident. `promote` adds a redacted bundle as a
  case; the redaction happens in the page.
- Notes, a Markdown report and compare (`logsummary_report.go`, `logsummary_compare.go`).

**Contracts** — `GET /api/logsummary/bundles/{id}/{report,dbcanvas,reproduce}`,
`GET …/sources/{src}/lines`, `POST …/{annotations,evidence,promote,reproduce/run}`,
`GET /api/logsummary/{compare,lab,runs}`: [docs/API_REFERENCE.md](docs/API_REFERENCE.md).

**Decisions**
- Generate is rules, not a guess — because each action must be checkable against the records it was
  read from.
- A run acts only on the stack it builds — so an incident from elsewhere cannot touch a running one.
- The server never stores the originals of a promoted case.

**Pitfalls** — a missing shutdown record is evidence only when the log also shows the run before.

**Check** — logsummary_live_test.go `TestLogSummaryLabCasesMatchTheirTruth`,
`TestLogSummaryEveryLineIsExplained`, `TestLogSummaryCorpusLint`,
`TestLogSummaryGenerateReadsTheActionsTaken`, `TestLogSummaryRunMatchReport`,
`TestLogSummaryPromoteUploadToLabCase`, `TestLogSummaryCompare`.

### Operator logs in Log Summary

**Build**
- Live targets (`listLogK8sTargets`) per K3D frame running pxc, psmdb, pg, pgo, cnpg or ps:
  `<server node>#operator` (engine `operator`), one per member pod by label, psmdb
  `#<pod>~pbm`, `#events` (engine `k8sevents`), and pxc `#pitr` when `<cr>-pitr` exists.
- `lsK8sTail` reads the operator Deployment's logs (`cnpg-system` for CNPG), events as JSON,
  `deploy/<cr>-pitr -c pitr`, `-c backup-agent`, PostgreSQL logs under `/pgdata/*/log/` then
  Patroni's stdout, CNPG `-c postgres`, PXC `/var/lib/mysql/mysqld-error.log`, PSMDB
  `/data/db/logs/mongod.log`, PS `-c mysql`, and the `logs` sidecar unwrapped from
  `{"log":…,"file":…}` envelopes as fallback.
- `lsSniffOperator` (first 256 KiB): psmdb first (or PBM → `pbmagent`), then the PG operators,
  then ps, then pxc, then the PITR collector; events by `"involvedObject"`. Folders per format
  (zap with trailing JSON and folded stack traces; Go log; PBM; logfmt; CNPG's two record kinds;
  one record per Event with its count as a repeat). Rule catalogues per flavour set severity by
  meaning; the level floor applies only to unmatched records. Findings per family (PXC Restore,
  Backup, PITRGap, PITRAbsent, Rollout, ReconcileStuck, ProbeRestart, SilentOnMembers, Settings;
  PSMDB PITRStalled, PITRWho, RestoreWritable, RolloutStuck, ClusterState, AgentDown, Backup,
  Settings; PG SilentFailover, WALArchive, Switchover, Backup, Performance, Restore), each gated to
  its own sources; config advice from the last Galera "Passing config to GCS" line and PSMDB's
  oplog span.

**Contracts** — engines `operator`, `k8sevents`; flavours pxcoperator, pxcpitr, psmdboperator,
pbmagent, perconapgoperator, crunchypgo, cnpgoperator, cnpginstance, psoperator, k8sevents;
target suffixes `operator`, `pitr`, `events`, `~pbm`.

**Decisions**
- Findings gated per family — because the catalogues share classes and labels.
- PXC member log from the volume first — because stdout is a `bash -x` trace; the sidecar copy is
  all there is when the member is down.
- Events as JSON — because the table drops count and first-seen time; config from the last
  occurrence — because a tail can span a rolling restart; members by label — because mid-scale
  clusters differ from the CR size.

**Pitfalls** — a restore wipes `mysqld-error.log`; the operator logs failures at INFO and one ERROR
per retry; sniff order matters because every Percona operator writes identical zap lines.

**Check** — logsummary_pxcop_test.go, logsummary_psmdbop_test.go, logsummary_pgop_test.go,
logsummary_psop_test.go (`TestOperatorFindingsDoNotCrossVocabularies`,
`TestThreePGOperatorsAreToldApart`, `TestK8sEventCountsBecomeARepeat`, …); corpus
`app/testdata/logsummary/`.

### pt-stalk archives and Stalk Summary

A pt-stalk capture runs on a running MySQL-family node and a pg_gather capture on a running
PostgreSQL-family node; both are taken here. This area also keeps each pt-stalk capture and
analyses it.

**Build**
- Captures (`diag.go`): `POST /api/stacks/{id}/nodes/{nid}/ptstalk` and `POST …/pggather
  {database}` start the capture script on the node in the background and answer 202; `GET` on the
  same path returns `captureState{status idle|running|done|error, message, database, started,
  finished, name}`; `GET …/ptstalk/download` and `…/pggather/download` serve the result file read
  from the node (404 "no capture available" when absent). A node of another engine gets 400, one not
  deployed 404, one not running 409. One capture per node and kind runs at a time; the state is kept
  in memory, and when there is none a result file present on the node reads as `done`, so a capture
  survives a server restart. pg_gather (`pgGatherScript`) needs a valid database name, clones
  pg_gather from GitHub (installing git if missing), runs `gather.sql` against that database as
  the `postgres` OS user, loads `gather_schema.sql` with the output and writes
  `gather_report.sql`'s output to `/tmp/pg_gather/GatherReport.html` (download
  `GatherReport.html`); pg_gather results are not kept on the server.
- The pt-stalk capture (`ptStalkScript`) writes `/tmp/ptstalk-<uname -n>/` (pt-summary,
  pt-mysql-summary with `--save-samples`, `pt-stalk --no-stalk --iterations=2 --sleep=30`, and a
  `*-digests` file from `performance_schema.events_statements_summary_by_digest` ordered by
  SUM_ROWS_EXAMINED, limit 30) and tars it to `/tmp/ptstalk.tar.gz`. Download name
  `ptstalk-<hostname>.tar.gz`.
- On success, before reporting done, the tarball is copied to
  `<dir of DB_PATH>/ptstalk/ptstalk-<host>-<YYYYMMDD-HHMMSS>.tar.gz` and indexed in
  `ptstalk_archives(id, stack_id, node_id, host, captured_at, size_bytes, note, path)`, best effort.
- The archive list covers every existing stack, with stack name and node label (host as fallback),
  newest first; a per-node list too. Delete removes the row, then the file.
- Parser (`parsePtStalk`): gzip + tar, each member ≤ 64 MB (`-mysqladmin` has no limit); members
  grouped by the suffix after the `YYYY_MM_DD_HH_MM_SS-` prefix (flat files by name); host from the
  top directory minus `ptstalk-`. Series: CPU (mpstat/vmstat, per-CPU), memory, swap, disk (iostat
  per device), mysqladmin MySQL and InnoDB counters (engine `pxc` when wsrep counters exist),
  innodbstatus (history list, checkpoint age, deadlock), replication lag (`slave-status` or
  `replica-status`), processlist, lock waits, transaction census, netstat_s, error log, metadata
  locks, netstat, digests, variables. A missing file omits its series (`available`); nothing
  recognisable is an error.
- Status variables (`statusvars*.go`): the per-second `-mysqladmin` file is read as a stream, whole,
  into a typed table of samples by variables; each variable's class comes from
  `statusvars_catalogue.tsv` (`GET /api/stalksummary/catalogue`), or from its own samples when it is not
  there. Derived from it: rates, events (ALTER, FLUSH, KILL, state changes, rotations), Galera, InnoDB,
  Group Replication and plugin measures, and IST/SST. The page's Status tab shows the table.
- Anatomy, gates, citations (`stalksummary_anatomy.go`, `stalksummary_gates.go`,
  `stalksummary_cite.go`): what kind of capture this is (trigger, iterations, restarts, warm-up, its own
  load) is read first; a rule speaks only when its gates pass (samples, activity, role, duration) and is
  listed under "Why not?" when they do not; each warning cites the file, the second and the lines.
- Verdicts (`computeVerdicts`): buffer pool, page cache, redo headroom, scans, saturation,
  throughput; levels ok|info|warn|crit. Per-chart advisors (`advisorRules`). Configuration advice
  (`vsConfigAdvice`, below).
- Compare: 2–6 kept archives, the first is the baseline; per metric value, change %, better
  direction, meaningful vs noise, and delta advisors (`buildComparison`). The page also compares two
  open analyses in the browser ("Pin as baseline").
- Page (`StalkSummary.jsx`): nodes = `/api/queryrun/targets` with `engine === 'mysql'`; upload,
  analyse a node, kept captures with open, download, delete and tick to compare; handoff `vs.target`
  from the node Diagnostics card, which polls a running capture every 3 s.

Configuration advice (`stalksummary_config.go`). Thresholds and effects are measured values, not
tuning-guide defaults, and an item's `effect` text names the hardware it was measured on (29.4 GiB,
20 threads, Percona Server 8.0.46) — because a figure without its hardware cannot be weighed against
the captured server. Each item is `vsConfig{level crit|warn|info|ok, variable, current, suggest,
why, effect, risk}`; `risk` is set for exactly the settings that trade a guarantee for speed.

| Variable | Condition | Level | Suggest | Measured effect / risk |
| --- | --- | --- | --- | --- |
| `innodb_buffer_pool_size` | pool ≤ 256 MiB on a host with ≥ 4 GiB | crit | half the host, divided among database processes on it | 19.8 TPS at p95 4.7 s with 128 MiB vs 727 TPS at p95 105 ms with 8 GiB on the source and 2 GiB on each of two replicas; worth 9 % on a Galera cluster already commit-bound |
| `innodb_buffer_pool_size` | pool < RAM/4 and miss ≥ 1 % | warn | double it | the same workload: 37× from this setting alone |
| `innodb_buffer_pool_size` | miss < 0.5 % | ok | leave it | — |
| `innodb_flush_method` | not O_DIRECT, InnoDB reads ≥ 10 MiB/s and devices serve under a quarter of that | warn | `O_DIRECT` | cost 20 % (689 → 553 TPS) with per-commit durability on a dataset that fitted the page cache; neutral when fully tuned (2,105 → 2,126 TPS); risk: needs a restart, give the pool the freed memory |
| `innodb_redo_log_capacity` | checkpoint age ≥ 60 % of capacity | crit | 8× current or more | risk: disk space and longer crash recovery |
| `innodb_redo_log_capacity` | ≤ 200 MiB with ≥ 100 fsyncs/s | warn | 2 GiB on a write-heavy server | — |
| `sync_binlog`, `innodb_flush_log_at_trx_commit` | 1 and 1 with ≥ 200 fsyncs/s, or Galera paused ≥ 10 % | info | 0 and 2 only if the data can be rebuilt | risk: a power cut or OS crash loses up to a second of commits and the binlog can fall behind the data |
| `sync_binlog`, `innodb_flush_log_at_trx_commit` | both durability settings off | warn | 1 and 1 on data you would miss | risk as above |
| `innodb_io_capacity` / `_max` | ≤ 200 while writing ≥ ~20 MB/s | warn | 2000 / 8000 on SSD or NVMe | — |
| `innodb_buffer_pool_instances` | ≤ 1 with a pool ≥ 4 GiB | info | 8 | — |
| `replica_parallel_workers` | ≤ 1 and lag ≥ 10 s | crit | 8, with WRITESET dependency tracking on the source | one applier fell 43 s behind per minute (23 min lag); 8 workers cleared it in under 3 min, 2,074 TPS with zero lag; the primary gave up 15 %; risk: needs `replica_preserve_commit_order=ON` |
| `replica_parallel_workers` | ≤ 1, keeping up | warn | 8, before it is needed | — |
| `replica_parallel_workers` | > 1 and lag ≥ 60 s | warn | 2× workers; check dependency tracking | — |
| `wsrep_slave_threads` | ≤ 1 and flow control paused ≥ 10 % | crit | 8, or the core count | defaults paused 99.9 % at 31 TPS; 8 appliers, 2 GiB gcache and `gcs.fc_limit=500` (durability relaxed too): 0.0 % paused, 2,032 TPS at p99 31 ms |
| `wsrep_slave_threads` | ≤ 1, keeping up | warn | 8 | — |
| `gcs.fc_limit` | flow control paused ≥ 20 % | warn | 500 with parallel appliers | risk: a lagging node is further behind before the cluster notices |
| `gcache.size` | 128M | warn | 2G, or the longest expected restart | with 8 appliers and `gcs.fc_limit=500`: pause 18.8 % → 0.0 %, p99 87 → 31 ms |

**Contracts**

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/api/stacks/{id}/nodes/{nid}/ptstalk/archives` | `{archives}` for one node |
| GET | `/api/ptstalk/archives` | `{archives:[{id, stackId, nodeId, host, capturedAt, sizeBytes, note, stackName, nodeLabel}]}` |
| GET | `/api/ptstalk/archives/{aid}/download` | tarball |
| POST | `/api/ptstalk/archives/{aid}/note` | `{note}` (API only) |
| DELETE | `/api/ptstalk/archives/{aid}` | delete |
| POST | `/api/stalksummary/upload` | multipart `file` (≤ 128 MB) |
| POST | `/api/stalksummary/archive/{aid}` | analyse a kept archive (ReadOnly) |
| POST | `/api/stalksummary/compare` | `{archiveIds:[…]}` (ReadOnly) |
| POST | `/api/stacks/{id}/nodes/{nid}/stalksummary` | analyse the node's `/tmp/ptstalk.tar.gz` (ReadOnly; 404 if none) |
| GET | `/api/stalksummary/catalogue` | the status variables and their classes |

Model `vsModel` (source{host, engine, capturedAt, archiveId, note}, summary, cpu, disk, series,
processlist, digests, innodbTrx, lockWaits, trxCensus, tcp, errorLog, errorLogCounts,
metadataLocks, netQueues, deadlock, verdicts, advisors, config, available, notes); `vsVerdict{id,
title, level, headline, detail, means, action}`. Env `DB_PATH` locates the archive folder.

**Decisions**
- Archives on disk, index in SQLite — because each is megabytes and blobs would bloat every
  database read and backup.
- Archive before reporting done — because the next capture overwrites the fixed node path.
- A digest snapshot is added to pt-stalk — because counters name the symptom but not the statement.
- Archive analyses stamp `capturedAt`, `archiveId` and `note` from the row — so two captures of one
  host are distinguishable in a comparison.
- "Buffer pool never filled" uses 10 % free — because the page cleaner keeps a small free list even
  on a thrashing pool.
- Configuration advice reads the whole capture — because the useful recommendations are
  cross-cutting (a small pool hidden by the page cache shows only as InnoDB and device read rates
  disagreeing).

**Pitfalls** — iostat's first sample is since boot; medians skip it (`seriesMedianSkipFirst`).

**Check** — stalksummary_verdict_test.go `TestVerdictBufferPool`, `TestVerdictPageCache`,
`TestVerdictRedoHeadroom`, `TestParseDigests`, `TestParseVariables`, `TestSeriesMedianSkipsIostatFirstSample`;
stalksummary_advice_test.go `TestAdvisorsNeverInventData`, `TestComputeAdvisorsKeyed`,
`TestParseLockWaits`, `TestParseTrxCensusTrueAge`, `TestParseMetadataLocks`;
stalksummary_compare_test.go `TestBuildComparisonNWay`, `TestBuildComparisonNeedsTwo`,
`TestCompareNoiseBand`; stalksummary_config_test.go `TestConfigInventsNothing`,
`TestConfigCatchesTheDefaultBufferPool`; stalksummary_lint_test.go; stalksummary_gates_test.go;
statusvars_test.go `TestStatusCatalogue`, `TestStatusTypedTable`, `TestStatusReset`.

### FTDC Summary

The decoder and the one-process summary. The page is MongoDB Diagnosis (next section); this summary
answers its own endpoints.

**Build**
- Decoder (`ftdcParse`): a file is back-to-back BSON documents `{_id, type, data}`; type 0 =
  metadata; type 1 = chunk: `[u32 LE len][zlib]` → a reference BSON document, `u32 metrics`,
  `u32 deltas`, column-major varint deltas where a 0 is followed by a varint run length of further
  zeros. Samples are appended across files in order; late metrics are left-padded with zeros; at
  most 200,000 samples; undecodable chunks counted in `Skipped`; 8.0 sharded role groups
  (`common.`, `router.`, `shard.`) are unwrapped.
- Time: `TS` = sample `start`, `TSEnd` = `end`; rates run end to end; a counter reset counts as 0.
- Summary (`ftdcSummarise`): about 60 chart builders in groups Replication, Work, Storage engine,
  Sharding, Host, plus a disk chart per active device; a chart appears only when its metrics exist,
  each with `why` and an advisor (ok|warn|crit|info). Downsample to 1200 points by every-nth, never
  averaging, with a note when thinned; gap notes; capture facts from the metadata document; role;
  configuration advice (`fdConfigAdvice`: cacheSizeGB, eviction threads, tickets, journal
  commitIntervalMs, blockCompressor, oplog vs cache, THP, ulimit -n, CPU allocation; router and
  cache-changed cases).
- Inputs: a node read takes the first existing of `/var/lib/mongo/diagnostic.data`,
  `/var/log/mongo/mongos.diagnostic.data`, `/var/lib/mongodb/diagnostic.data`,
  `/var/log/mongodb/mongos.diagnostic.data`, `/data/db/diagnostic.data`, tarred and base64 over exec.
  Upload takes any multipart parts; gzip and zip (by magic bytes) are unpacked keeping only
  `metrics.*`; raw files keep their names; at most 256 MiB in total. Files sort by name with
  `metrics.interim` last. Compare = 2–4 targets, each read and summarised separately, errors per
  member.
- Windowing: optional `from`/`to` epoch parameters on all three POSTs; the server re-reads the source
  and slices every series together; an empty window → 400. The server keeps nothing; the page resends
  the files or node for each zoom.
- Targets = `listPktTargets` filtered to `mongodb` (every mongod, shard member, config server, mongos,
  All-in-One MongoDB instance).
- `GET …/mongo/diagnostic` streams `<hostname>_log_diagnostic_data/` with the mongod/mongos log and
  the FTDC folder (the log alone when there is no FTDC) for offline use.
- Upload controls take a file input with no `accept` list, folder pick allowed.

**Contracts** — `GET /api/ftdc/targets`; `POST /api/ftdc/upload[?from=&to=]` multipart;
`POST /api/ftdc/compare[?from=&to=] {targets:[{stackId, nodeId}]}` → `{members:[{label, stackId,
nodeId, model|error}]}`; `POST /api/stacks/{id}/nodes/{nid}/ftdc[?from=&to=]`;
`GET /api/stacks/{id}/nodes/{nid}/mongo/diagnostic`. Model `fdModel{host, version, replSet, from,
to, ts, samples, chunks, metrics, role, skipped, charts[{id, title, group, unit, why, series[{name,
points, dashed}], stack, advice}], notes, server[{label, value, note}], config[{level, setting,
current, suggest, why, effect}]}`.

**Decisions**
- Own decoder with the zero run handled — because misreading the run length corrupts every
  following metric in the chunk.
- Rates from `end` to `end` — because a stalled collection round makes start-to-start spacing
  understate elapsed time.
- Every-nth downsampling — because averaging invents shapes.
- Look for mongos FTDC beside its log — because mongos has no dbPath.
- No `accept` list — because metrics files have no extension.

**Pitfalls**
- A young numbered file may hold no samples; the data is in `metrics.interim`.
- 8.0 sharded captures nest metrics under role groups; 8.0 reports tickets under different keys; CPU divides by the
  real core count.

**Check** — ftdc_test.go `TestFTDCDecodesARealFile`, `TestFTDCUvarint`, `TestFTDCRejectsRubbish`,
`TestFTDCDecodesSixSevenAndEight`, `TestFTDCRateIgnoresCounterResets`,
`TestFTDCDownsampleKeepsShape`, `TestFTDCLooksWhereAMongosActuallyWrites`,
`TestFTDCUnwraps80SharedRoleGroups`, `TestFTDCTicketsUseTheEightZeroKeys`,
`TestFTDCCPUIsDividedByTheRealCoreCount`; ftdcupload_test.go
`TestFTDCUploadZip`, `TestFTDCUploadNeedsAuth`, `TestFTDCCompareGuards`, `TestFTDCRangeParsing`,
`TestFTDCUploadYoungNumberedFileHasNoSamples`; ftdc_charts_test.go
`TestFTDCWindowSlicesEverySeriesTogether`, `TestFTDCSaysWhenChartsAreThinned`;
ftdcconfig_test.go. Fixtures `app/testdata/ftdc*`,
`app/testdata/diagnostic.data`.

### MongoDB Diagnosis

**Build**
- A workspace (`mongodiag.go`) reads several processes together: each node's `diagnostic.data` and its
  log, from a running stack or uploaded (2 GiB; files are sorted into processes by the directory they
  sit in). Workspaces are kept on disk and reopen without the cluster.
- Capture store (`ftdcstore.go`): a capture is decoded once, keyed by content, into `<data>/ftdc`, read
  again for any window at the width it is drawn; 4 GiB, the ones opened longest ago go first. Memory in
  use is one chunk, whatever the capture's length.
- Reading (`ftdcread.go`, `ftdcrules.go`): anatomy, then episodes. A rule runs twice: dry, so that every
  metric it needs is read from the capture in one pass, then for real. A condition is a finding when it
  held for its sustain time with short recoveries bridged; each threshold states where it comes from. A
  host is judged once however many processes it runs, an election is stated once with its witnesses, and
  a cause lists what it explains.
- Joined to it: the log's account of an end, an election or a rollback (`mongojoin.go`), statements from
  the slow-operation lines or the profiler (`mongostmt.go`), the statement behind a finding and the index
  its filter asks for (`mongoshape.go`, `mongoindex.go`), heartbeats between members (`mongolinks.go`),
  delayed members (`mongodelay.go`), one shard doing the work (`mongoshard.go`), headroom
  (`ftdcheadroom.go`), marks (`mongomarks.go`).
- Every metric can be searched, drawn by an expression (`ftdcexpr.go`: quoted names, `rate()`, `peak()`,
  `lag()`, arithmetic) and ranked by how far it left its usual range (`ftdcexplain.go`).
- Record statements: lowers `slowms` or sets the profiler to level 1 on the chosen nodes for 10 to 900 s
  and puts every setting back; the previous settings are written down first and restored at the next start
  if DBCanvas stopped in between.
- Page (`MongoDiag.jsx`, at `#diagnose/ftdc`): one window in time for the timeline, account, charts,
  metrics, logs, statements and cluster tabs.

**Contracts** — `/api/mongodiag…` (`open`, `upload`, `{id}/reading`, `series`, `catalogue`, `charts`,
`explain`, `links`, `marks`, `statements`, `profiling`, `profile/read`, `capture`, `capture/stop`):
[docs/API_REFERENCE.md](docs/API_REFERENCE.md).

**Decisions**
- Each bucket keeps its lowest and highest sample — because every-nth thinning loses a two-second
  stall in a day's chart.
- Start-up is described, not judged; an absent metric is not zero; a counter is its change in the
  window — because a healthy young cluster otherwise reads as broken.
- A process's statements come from its log or its profiler, never both — because the same operation is
  in each.
- An index is advised only for a filter it can be read off (no `$or`, pattern or negation).

**Pitfalls**
- A log beside a capture may be another process's; compare host, port and replica set before joining.
- Lag is how long ago the furthest member was where this one is; the plain difference of optimes reads
  ten seconds and more on an idle set.
- A rule must ask for the same metrics in both runs.

**Check** — ftdcstore_test.go `TestStoreHoldsWhatTheDecoderReads`, `TestEpisodes`,
`TestLagIgnoresAnIdleSet`, `TestReadingOfTheFixtures`, `TestExpressions`,
`TestWorkspaceIsWholeAfterARestart`, `TestLogMustBelongToItsCapture`, `TestIndexReadOffAShape`,
`TestStatementBehindAFinding`.

### Packet Inspector

**Build**
- Targets (`listPktTargets`): `listSQLTargets` (mysql and postgres), every running Valkey node and
  instance, every running MongoDB node including shard members, config servers and mongos (label
  ` (<role>)`), and All-in-One MongoDB instances. `pktResolveTarget` wraps `resolveNodeCredsPort`
  and adds Valkey.
- Capture (`pktcap.go`), on the node: install tcpdump if missing (dnf/apt), take the interface that
  owns the default route's source address (`dbc0` on a VM node), run `setsid nohup timeout $SECS
  tcpdump -U -i IF -s SNAP -n -q -c COUNT <BPF> -w /var/tmp/dbcanvas-pkt/<id>.cap`, write the pid to
  `<id>.pid` with CopyFile, and check after 1 s that it is alive. The command line is shown
  verbatim on the page.
- Limits: seconds 1–3600 (default 20), packets 100–100,000 (default 50,000), snaplen 64–262,144
  (default 65,535), file 192 MiB; poll every 1 s, stop at the byte ceiling and mark `sizeCapped`;
  deadline = seconds + 30 s. BPF = `(port a or port b …) and (<user filter>)` with the server port
  plus role ports; `allPorts` drops the port term. The filter passes a character whitelist and is at
  most 200 characters.
- Role ports (`pktTargetRoles`): PXC and MariaDB Galera add 4567 GCS, 4568 IST, 4444 SST; Patroni
  adds 8008 REST and 2379/2380 etcd; Valkey Cluster adds the bus port (+10000); All-in-One instances
  use their slot's ports.
- After stop or finish: SIGTERM the pid and its child, read the file back (base64 over exec), delete
  `.cap/.log/.pid`, decode, state `ready`. States: capturing | decoding | ready | error | stopped.
  Captures are kept on disk (`pktstore.go`: the newest 100, 2 GiB in all); the newest 12 stay decoded in
  memory and an older one is decoded again when it is opened.
- Decoder (`pktDecode`, pure Go, no dependencies): pcap (µs/ns) and pcapng; Ethernet + VLAN, Linux
  cooked v1/v2, raw IP, BSD loopback; IPv4/IPv6; TCP health signals; per-port role dispatch; ARP and
  DNS; at most 400,000 packets; SQL text ≤ 8192; slow response ≥ 100 ms (Valkey 50 ms); big result ≥
  1 MiB. Protocols: MySQL with TLS detection; Galera GCS/IST/SST; PostgreSQL v3 with
  SSLRequest/GSSENC, replication and COPY (SQLSTATE catalogue); Patroni REST and etcd HTTP/2/raft;
  MongoDB OP_MSG, legacy and OP_COMPRESSED (noop, zlib, snappy decoded; zstd named only); Valkey
  RESP and cluster bus; LDAP, Kerberos and TLS handshakes on every engine. The engine is sniffed from
  bytes when not given.
- Queries: packets filtered by `fromNo, toNo, fromTs, toTs, stream, proto, issue(kind|any),
  dir(c2s|s2c), q`, `limit` 1–5000 default 500, `offset`, `around` (returns `nearestNo`,
  `nearestDelta`); timeline `buckets` 2–2000 default 200; packet detail = packet, stream and hex
  dump (≤ 8192 bytes).
- Upload: multipart `file` ≤ 192 MiB, optional `engine` (else sniffed), optional `port` (default
  follows the sniffed engine), optional `log` ≤ 64 MiB parsed with the same engine; a log with no
  recognised record → 400. Decoded with no role map; 201.
- Server-log correlation (`handlePktServerLog`): window = first to last packet ± 30 s; a node capture
  tails the node log (`lines` default 2000, max 20,000; MySQL `pktServerLogPaths`, PostgreSQL
  `pktPGLogPaths` + Patroni, MongoDB `pktMongoLogPaths`, Valkey files then journal); an upload uses
  its log (at most 200,000 entries). Returns entries, top families, scanned, inWindow, logFrom/To,
  `mismatch` (timed records but none in the window), and for MySQL node captures `stats`
  (`Aborted_clients`, `Aborted_connects` and the `Connection_errors_*` counters, a
  log_error_verbosity hint). Classes aborted, auth, dns, listener, tls,
  replication, lifecycle/cluster, other.
- Page (`PacketInspector.jsx`): target from the shared target; start and stop; polled every 900 ms
  while capturing or decoding; on ready loads the timeline and first page; upload with optional
  server log; server-log card; handoff `pkt.open` opens a capture. `FilePick` is shared with Log
  Summary.

**Contracts**

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/api/pktinspect/targets` | targets |
| GET, POST | `/api/pktinspect/captures` | list; start `{stackId, nodeId, seconds, packets, snaplen, filter, iface, allPorts}` → 202 |
| POST | `/api/pktinspect/upload` | multipart |
| GET | `/api/pktinspect/captures/{id}` | capture |
| POST | `…/{id}/stop` | stop |
| GET | `…/{id}/packets`, `…/{id}/packets/{no}`, `…/{id}/timeline` | reads |
| GET | `…/{id}/download` | `application/vnd.tcpdump.pcap`, `<label>-<id>.pcap` |
| GET | `…/{id}/serverlog[?lines=&class=&all=1]` | correlation |

Capture JSON `pktCapture` (id, stackId, stackName, nodeId, label, engine, port, iface, command,
filter, source node|upload, nodeType, ports{port: role}, state, error, start, end, wantedSeconds,
bytes, nodePackets, kernelDropped, sizeCapped, logFile, logCount, summary). Roles `mysql,
galera-gcs, galera-ist, galera-sst, postgres, patroni-rest, etcd-client, etcd-peer, mongodb, valkey,
valkey-bus, valkey-sentinel`. Node path `/var/tmp/dbcanvas-pkt/<id>.{cap,log,pid}`.

**Decisions**
- Capture inside the database node's container — because the app is not on the client→server path.
- `setsid nohup` and time, packet and byte ceilings together — because an exec'd child dies with its
  session and any single ceiling fails on some workload.
- Interface from the default route's source address — because `-i any` yields cooked frames and
  duplicate loopback.
- Decode by port role — because the MySQL decoder over Galera or etcd ports manufactures nonsense.
- The upload's default port follows the sniffed engine — because the port decides which side is the
  server.
- The server-log window is widened by 30 s — because an abort is logged when the server gives up,
  after the packets.
- Hand-written decoders, zstd not decoded — no new dependency.

**Pitfalls**
- A capture id goes into a shell command; validate it (`pktSafeName`).
- Read and decode on a fresh context after the capture context expires.
- Connections open before the capture starts are decoded conservatively.
- PostgreSQL's SSL answer is one naked byte outside framing.

**Check** — pktinspect_test.go `TestPktOpenFormats`, `TestPktOpenPcapng`, `TestPktLinkLayers`,
`TestPktFilterValidation`, `TestPktBPFComposition`, `TestPktQueryRanges`, `TestPktTimelineBuckets`,
`TestPktCaptureCeilings`, `TestPktDecodeLimit`, `TestPktAroundCentersOnNearestPacket`,
`TestPktMidStreamIsConservative`; pktevents_test.go `TestPktClassifyServerLog`,
`TestPktLogWindowView`, `TestPktLogTimestampZones`; pktnet_test.go
`TestPktDefaultPortRolesCoverGalera`; pktpg_test.go (`TestPGSSLRefusedThenPlaintext`,
`TestPGReplicationAnchorsMidStream`), pktpgha_test.go `TestPGPortRolesCoverCluster`,
pktmongo_test.go, pktvalkey_test.go, pktgalera_test.go; pktsamples_test.go `TestSampleCapturesDecode`.

### Packets: paths, chains, recipes and the flight recorder

**Build**
- A path is up to 8 taps (`pktMaxTaps`). `pktpath.go` proposes them from the stack's design: client,
  proxy, server, directory, KDC, DNS, cluster members, each with the narrowest filter that still sees its
  part. tcpdump is installed everywhere first, then all taps start together. A pod's tap runs on its node
  with a filter for its address (`pktpod.go`).
- Merge (`pktmerge.go`): each tap is decoded with its own ports and roles; a frame seen at two taps is
  one frame with two sightings; clocks of uploaded files are aligned from the frames they share.
- Model: frames → messages → exchanges (`pktexchange.go`) → chains (`pktchain*.go`). Within a connection
  nesting is certain; across connections a rule links them, and the link says which rule and how sure it
  is. Elections, failovers, commits, routed commands, syncs and chunk migrations are chains of their own.
- Views from one model (`pktview.go`): Ladder, Waterfall, Map and Table, under one filter line
  (`pktfilter.go`: `proto:ldap user:testuser01 slower:100ms`).
- While it runs, new bytes are read every 2 s and decoded (`pktlive.go`); the final decode replaces it.
- An action (`pktaction.go`): one login, statement or command run on the client once every tap listens;
  60 s by default, 600 s at most. Its password arrives on the tool's standard input and is not kept.
- Recipes: `app/pkt_recipes/*.yaml`, a path, an action and expectations; each line is answered pass, fail
  or unknown, with the tap or port that was missing. Prepare makes the directory user, the account and
  the mapping a login recipe needs (`pkt-user01`), labelled, and cleanup removes only those.
- Try it (`pkttryit.go`): a delay on one node, the same capture again, the delay removed when the
  taps stop and by a watchdog on the node.
- Flight recorder (`pktrecorder.go`, `pktrectrig.go`, `pkttrigger.go`): two-second slice files, each
  read off the node and deleted there once closed; triggers on an error, TCP trouble, a slow answer,
  text, a server-log line or a Query Runner run; it can re-arm. Up to 3 cores per recording at a hit
  (`pktcore.go`).
- Secrets (`pktsecret.go`): passwords, scrambles and hashes are never in an info line and are masked in
  the hex dump. Download is `.pcap` for one tap, one `.pcapng` with an interface per tap for a path.
- CLI `dbcanvas packets recipes|show|run|cleanup`.

**Contracts** — `GET /api/pktinspect/{taps,paths,recipes}`, `POST /api/pktinspect/prepare[/cleanup]`,
`GET /api/pktinspect/captures/{id}/{overview,chains,exchanges,ladder,findings,expect}`,
`POST …/{id}/tryit`: [docs/API_REFERENCE.md](docs/API_REFERENCE.md). `run` exits 0 when every
expectation is seen, 1 when one is not, 2 when the capture could not run.

**Decisions**
- DBCanvas runs the action itself — because a login typed by hand races the taps starting.
- *Unknown* is an answer — because a capture that lacks the traffic proves neither pass nor fail.
- An action that changes the cluster needs the name of the node it acts on.

**Pitfalls**
- tcpdump starts a new slice only when a packet arrives: read a copy of the newest slice once it has not
  changed for two seconds, or the answer to a slow query waits for the next packet.
- A delay on a node shows in its own tap as frames that leave late, not that arrive late.
- Traffic from a node to its own address is on loopback; a Patroni member and its etcd need `-i any`.

**Check** — pktmerge_test.go `TestPktMergeThreeTaps`; pktexchange_test.go; pktpath_test.go
`TestPktPathDirectoryLogin`; pktexpect_test.go; `TestPktRecipesParse`, `TestPktRingQuietReply`,
`TestPktRecorderTriggers`, `TestPktCaptureRequestHasNoPassword`, `TestPktStoreRoundTrip`,
`TestPktTryItSpecAndWatchdog`.

### Core Dump Analyzer

The interactive gdb session and the analysis node behind it. The page around it is in "Core dump page".

**Build**
- An analysis host set up by hand is a Linux Client with `gdbEnabled` (design fields `gdbEnabled,
  gdbCoreDir, gdbLibDir, gdbProduct ps|pxc|ppg|psmdb|valkey, gdbMajor, gdbVersion`), running as a
  container; a VM Linux Client with `gdbEnabled` is refused at validation. Validation
  (`gdbNodeIssues`): both host paths absolute, no `:`, NUL or newline, inside `GDB_MOUNT_ROOT`; the
  same folder for both is a warning; product known; major set; OS and arch in the product's
  catalogue; version in the catalogue.
- Deploy: before creating the container, bind only `GDB_MOUNT_ROOT` at `/probe` in a throwaway
  container of the node's image and count cores, libraries and mysqld (`gdbProbeMounts`); fail
  without cores, warn without libraries or mysqld. Bind `<coreDir>:/coredumps:ro` and
  `<libDir>:/sysroot:ro`. Install gdb, elfutils (+ binutils on EL) and the pinned server and debug
  packages (`gdbPackages`, on top of the pinned install helpers); the server is never started. The
  binary: a mounted `/sysroot/mysqld|usr/sbin/mysqld|sbin/mysqld` wins over the installed
  `/usr/sbin/mysqld`, compared with `cmp`; `/usr/lib/debug/usr/sbin/*.debug` are linked under
  `/usr/lib/debug<bindir>` so gdb's debuglink lookup finds them. The result is recorded in the
  deployment config (`gdbBinary, gdbBinaryFrom, gdbBuildId, gdbInstalledId, gdbHasSymbols,
  gdbStatus, gdbCoreCount`).
- Cores (`gdbListCores`): name, size, mtime, executable, signal, build-id, build-id match, missing
  objects (eu-unstrip), resolved count, note.
- Session: one gdb per target shared by every viewer, state broadcast to all subscribers; kept 3 min
  with no viewer; frame window 200; command timeout 5 min, load 10 min; torn down with the stack.
  Started as `gdb --interpreter=mi3 -nx` with auto-load off, startup-with-shell off, pagination off,
  confirm off, print pretty on, backtrace past-main/past-entry on, sysroot, solib-search-path,
  debug-file-directory `/usr/lib/debug`, source dirs. Sysroot = the mount when it holds
  lib64/usr/lib, else a link tree at `/var/tmp/dbcanvas-sysroot`; solib path = mount + every folder
  holding `.so*`. Opening runs on a detached context.
- Console guard (`gdbUnsafeCommand`): refuses `!`, shell/sh/pipe/`|`/python/pi/guile/gi,
  file/core-file/exec-file/add-symbol-file/generate-core-file/gcore/dump/append,
  define/document/source, and `set` of startup-with-shell or auto-load, unless "allow shell
  commands" is on, which is logged. Core names stay inside the mounted folder.
- Verdict (`diagnose`): stack-exhaustion | null-deref | heap-corruption | exception | assertion |
  bad-pointer | signal | unknown; reads up to 10,000 frames, finds the repeating cycle, the culprit
  below `<signal handler called>` outside the C runtime (stems libc, libpthread, ld, libm, libgcc_s,
  libstdc++, librt, libdl), the trigger input, the running SQL (THD arguments), the siginfo fault
  address and the variable that held it, and the source statement with its values.
- Server state: an embedded `gdbserver_extract.py` run through the MI client (not the guarded
  console) reads the processlist, InnoDB transactions and lock waits, binlog position, history
  list, redo since checkpoint, the `performance_schema.error_log` buffer and PXC wsrep status;
  cached on the session.
- Source pane: whole file up to 2 MiB, resolved only inside unpacked source roots, `/usr/include` and
  `/usr/src`.
- Recipe: state carries `docker exec -it <container> gdb -nx -ex … <binary> <core>` with the same
  settings minus mi3, stty and confirm, ending with `thread apply all bt`.
- Stack tab of `CoreDumpAnalyzer.jsx`: target from handoff `dbcanvas.gdbTarget` (the node's "Open
  analyzer"); cores with build and missing-object warnings; verdict banner; stacks (fold
  libraries, filter, jump to culprit/fault/own code, threads with identical stacks folded, `bt full`
  for the top 40); Frame, Evaluate, console and source panes; Server state tab; lock correlation in
  the browser once server state is read.

**Contracts** — `GET /api/gdb/targets` → `{targets:[…gdbTarget, open]}`;
`GET /api/stacks/{id}/nodes/{nid}/gdb/cores` → `{cores, target, coreMount:"/coredumps",
sysrootMount:"/sysroot"}`; `GET /api/stacks/{id}/nodes/{nid}/gdb/ws` (WebSocket). Command
`{id, cmd, core, thread, frame, offset, expr, text, file, line, on, levels}`, cmds state, open,
close, backtrace, variables, evaluate, disassemble, threads, framevars, children, source, console,
allowShell, cores, serverstate; reply `{type:"reply", id, ok, data|error}`; `id:0` is
fire-and-forget; read limit 1 MiB. Env `GDB_MOUNT_ROOT` (default `/srv/coredumps`, settable under
`env:` in config.yaml). Node paths `/coredumps`, `/sysroot`, `/var/tmp/dbcanvas-sysroot`,
`/usr/lib/debug`. The node uses the Linux Client image.

**Decisions**
- Mount read-only, never copy — because cores are hundreds of MB and must not be truncated.
- Mounts confined to `GDB_MOUNT_ROOT` — because a bind source is a user string reaching the daemon
  as a host path.
- The probe binds the root, not the two paths — because Docker creates a missing bind source as an
  empty root-owned folder.
- Mounted mysqld preferred, compared with `cmp` — because Percona's mysqld has no build-id note.
- Install both `*-server-debuginfo` and `*-debuginfo` (DWZ common file) plus `debugsource` on EL —
  because either alone gives half or no symbols while `rpm -q` says installed. Never use Debian
  `percona-xtradb-cluster-server-debug` (a debug build).
- auto-load and startup-with-shell off — so a mounted folder cannot become code execution.
- Server state via one Python script — because per-type DWARF loads cost hundreds of MI round trips.
- Culprit matched by library stem — because flat copies hold `libc-2.28.so`, not `libc.so.6`.

**Pitfalls**
- gdb resolves `.gnu_debuglink` relative to the binary's folder; `/sysroot/mysqld` needs the links.
- A flat library folder misses gdb's `<sysroot>/<path>` lookup and silently uses the node's own
  libraries; build the link tree.
- PS 5.7 package names differ on EL (`Percona-Server-server-57…`) and Debian (`…-5.7-dbg`).
- Short function names must track template depth and `(anonymous namespace)::`.
- The WebSocket needs a single writer goroutine.

**Check** — gdbcore_test.go `TestGDBCleanHostPath`, `TestGDBMountRootDefaults`,
`TestGDBBindsAreReadOnly`, `TestGDBPackages`, `TestGDBInstallEnv`,
`TestGDBBinaryProbePrefersTheMountedCopy`, `TestGDBUnsafeCommand`, `TestGDBSafeCoreName`,
`TestGDBRecipeReproducesTheSession`, `TestGDBFlatSysroot`, `TestGDBLinkDebugScript`,
`TestGDBResolvedSourceStaysInsideTheSourceTrees`; gdbdiag_test.go `TestDiagnose*`,
`TestGDBFindCycle*`, `TestGDBFaultDetail*`; gdbmi_test.go; gdbsess_test.go; gdbserver_test.go
`TestGDBExtractScriptEmbedded`, `TestGDBParseServerState_PS`, `TestGDBParseServerState_PXC`.

### Core dump page: taking, preparing and reading a core

**Build**
- A core's id is `<stackId>~<nodeId>~<file>`. The list (`corereaders_list.go`) shows every core on every
  analysis client of the caller's stacks, with its preparation and what its readers said.
- Take a core (`coretake.go`): a live core with DBCanvas's own writer
  (`core_readers/_corewriter`), gdb's `gcore` only where python3 is missing; or an abort, offered only
  where the core is sure to land where it can be collected. Beside it `<core>.beside/` holds what a core
  cannot: log tail, option files masked, `/proc`, Galera state. Wait for the next crash (`corearm.go`):
  raises the limits, polls every 30 s and collects a core once it has settled for 40 s.
- Upload (`coreupload*.go`): in pieces that resume, for 48 h; a collector bundle, or a core with its
  binary and libraries; every archive entry checked, option files masked. `CORE_UPLOAD_MAX_BYTES`,
  `CORE_UPLOAD_MAX_UNPACKED`, `CORE_UPLOAD_DIR`.
- Hidden analysis client (`corehelper*.go`): one container per stack and build (product,
  version-release, OS, architecture), id `coreclient-<10 hex>`, not a node of the design; it goes after
  `CORE_CLIENT_IDLE` (2 h) unused, on request, or with the stack. The setting Memory for core dump analysis, or `CORE_CLIENT_MEMORY_GB`, caps it (`corememory.go`).
- Prepare (`coreprep*.go`): identify the build from the core, install that exact server and its debug
  packages, make the type files some engines need, check the core (`coreprep_facts.go` reads the ELF
  notes without gdb). A download that moves no byte for `CORE_INSTALL_STALL` (10 min) is stopped.
- Readers (`corereaders*.go`): one question each, a YAML file and a gdb Python script in
  `app/core_readers/<engine>/`, `_lib` inlined, answering with one `<<DBCANVAS <id>>>` line of JSON. They
  run in a batch gdb of their own, up to 8 to one gdb, one gdb at a time per client, with a memory cap
  (`CORE_GDB_VMEM_GB`, 12). Results are kept beside the core and on the host, so a reopened core needs no
  gdb.
- The readers' nodes and edges are merged into one wait-for graph (`corereaders_graph.go`), and the
  verdict (`corereaders_verdict.go`) grows as they finish, each clause naming its reader.
- Secrets (`corereaders_secrets.go`): masked in every result; the values sealed in `core_secrets`; Reveal
  shows one for 30 s and writes to `audit_log`.
- Compare two cores of one engine, or several members of one Galera cluster (which one to bootstrap
  from); send a verdict, a section or a chain to an investigation, masked.
- Page tabs: Overview, Waits, Sessions, Locks, Engine, Cluster, Server, Stack, By hand (each reader as a
  script, and a kit that runs with plain gdb).

**Contracts** — `/api/gdb/cores…`, `/api/gdb/{clients,collected,compare,kit,readers,uploads}…`,
`/api/stacks/{id}/nodes/{nid}/{cores,cores/collect,coreclient,coreclient/rebuild}`:
[docs/API_REFERENCE.md](docs/API_REFERENCE.md). User guide: [docs/CORE_DUMP.md](docs/CORE_DUMP.md). CLI
`dbcanvas coreclient ls|rm|rebuild`; `dbcanvas exec` reaches a `coreclient-…` id.

**Decisions**
- Never analyse on the node that crashed — because installing gdb and symbols there changes the
  evidence.
- Own core writer — because `gcore` fails on arm64 container nodes and hangs on a frozen server; the
  writer never leaves the server stopped.
- Batch gdb for readers, the live session for the Stack tab only — because the same script is several
  times slower through the MI session, which holds one core.
- One reader gdb per client — because each takes gigabytes with MySQL's symbols.

**Pitfalls**
- Ask rpm or dpkg whether a debug package is installed at the exact version-release; the package
  manager's exit status is not enough.
- Take the secrets lines out of gdb's output before anything else reads it.
- A core whose signal says "sent by itself" may still be one DBCanvas aborted; the take record beside it
  says so.

**Check** — corereaders_test.go `TestCoreRegistryEmbedded`, `TestCoreInlineMatchesReference`,
`TestMergeCoreWaitsCycle`; coreprep_test.go `TestCorePrepareNeverDoneWhenDNFFailed`;
corehelper_test.go `TestCoreHelperRunBuildsAndReuses`; coreupload_test.go
`TestCoreUploadArchiveTraversal`, `TestCoreUploadResume`; `TestCoreSecretsStoredApartAndRevealed`,
`TestCoreTakeNeedsConfirm`, `TestCoreArmWatchFlow`, `TestCompareMembersStanding`.

### Investigations

**Build**
- An investigation (`cases.go`; table `cases`, one JSON body, its creator's) holds up to 200 items of
  evidence of at most 128 MiB each, the topology they belong to, and what each covers on a clock fixed to
  UTC. Items are files under the data folder; an outer archive is expanded to at most 60 members.
- An item is anything: pt-stalk, engine and operator logs, FTDC, packet captures, cluster dumps,
  Kubernetes States, core dumps, pasted output. An unknown one is stored and tagged, never refused. The
  node and the time are proposed from the content and can be corrected.
- Reading (`cases_read.go`): each reader reads its own items, the logs together as one bundle; the
  findings are put on the investigation's clock and nodes and joined: the same topic on the same node
  within 30 s, a cause up to 120 s before its effect. `cases_status.go` and `cases_rejoin.go` join what
  two captures of the same system say.
- Items arrive from other pages with a link back to where they were taken: Core dump, Packets, Query
  Runner, the Operator Debugger, Operator Summary, Kubernetes States.
- Export is one archive, import reads it back; the report is Markdown. Page `CaseAnalysis.jsx` at
  `#diagnose/analysis`.

**Contracts** — `/api/cases…` (`items`, `items/{iid}/{raw,tag,stalksummary}`, `topology`, `logsummary`,
`reading`, `report`, `export`, `import`): [docs/API_REFERENCE.md](docs/API_REFERENCE.md).

**Decisions**
- Nothing here parses a medium — because each has a reader already, and two would disagree.
- What another page sends in arrives masked — because an investigation is exported and shared.

**Pitfalls** — a finding joined across two items is only as good as their clocks; show each item's
offset and what it rests on.

**Check** — cases_test.go `TestCaseReadingJoinsCaptureAndLog`, `TestCaseExportImport`,
`TestCaseServerStartAnchor`; cases_status_test.go `TestCaseRejoinByISTAndBySST`.

## The Stacks page and the stack canvas

The Stacks page (`pages/StackDesigner.jsx`, the home page) lists stacks and, with a stack open,
shows its canvas: cards and cluster frames laid out in role lanes, the lines between them, a side
panel with each node's settings or live manager, and the toolbar that validates and deploys. It is
a client of the stack, template, deploy, live and history APIs built in earlier areas.

### Stacks page

**Build**
- `StackDesigner` shows the list when no stack is open, else a `StackEditor` keyed by stack id.
  The open id comes from `#stacks/<id>`; a hashchange to `#stacks` closes it; opening and closing
  push history. A stack marked deleting, gone or missing (`lib/stackGone.js`) cannot be opened: the
  list shows "That stack has been deleted." (410) or "There is no stack N here…" (404). An open
  stack found gone returns to the list.
- Data: `GET /api/stacks?detail=1` (status, nodes{total, running, error}, types, labels, ttl,
  expiresAt) and `GET /api/templates`; the list is polled every 5 s while shown;
  `GET /api/stacks/overview` every 20 s (per-stack `load` over the last hour, `alerts`; `host` CPU,
  memory, disk); notifications every 15 s for the activity card. Refresh re-reads all.
- Header: "Stacks", "N running · N nodes · N need attention · N drafts", Import stack file, New stack.
- Row state (`stackState`): expired → Expired; not deployed → Draft; deployed with alerts or failed
  nodes → "N issues"; running < total → "r/t running"; else Running (pulsing dot). Row action
  (`rowAction`): expired none; empty draft "Design"; draft "Deploy"; attention "Investigate"; under
  a quarter of the lifetime left "Extend"; else "Open". Deploy posts `POST /api/stacks/{id}/deploy`
  and opens; Extend posts `/extend {by:'2h'}`.
- List columns: checkbox; Stack (status dot, name, pill, a line of up to 4 types databases first
  "+N", label chips with a pencil editor); Engines (tiles, 3 then +N); Nodes (running/total, total
  for a draft, "N failed"); Load · 1h (sparkline, scale at least 100 % so idle is flat); Expires
  (life ring, amber under 25 %, "Never", dash when not deployed); actions. A cards view shows the same
  pieces; list/cards in localStorage `dbcanvas.stacksView`.
- Filters: text over name, node type labels and `key=value` labels; chips All, Running, Drafts, Needs
  attention, Expiring soon (with counts). Sort by name, nodes or expires (default: soonest first,
  never-expiring next, expired last; ties newest id first).
- While the pointer is over the list, rows keep the order they had when it entered; released on
  leave or when sort, filter or query changes.
- Row ⋯ menu: Open (Redeploy when expired), Extend by 2 hours / 24 hours, Edit labels…, Export stack
  file (`GET /api/stacks/{id}/stackfile`), New repro board, Delete… (confirm). Double-click opens. A
  deleting row is dimmed and disabled. Ticked rows show a bar: Extend by 2 hours, Delete N…, Clear.
- Labels editor: one `key=value` per line, empty removes all, ⌘/Ctrl+Enter saves,
  `PUT /api/stacks/{id}/labels {labels}`; the server validates.
- Import stack file (.yaml/.yml/.json): `POST /api/stacks/apply {file, dryRun:true}`; errors listed;
  an `update` plan asks "Replace the design of X?" with added/changed/removed counts (danger when
  nodes are removed); then `dryRun:false` unless `unchanged`, and opens `stackId`.
- "Start from a template": every template, built-ins first, then saved ones marked "saved", with
  engine tiles, node count and category; a click opens New stack with it. "Manage templates →"
  toggles the templates panel (import, export, delete, edit metadata).
- New stack dialog: Name (placeholder = template name), Start from (Blank canvas or a template
  grouped by category, built-ins first), Lifetime (2h, 4h, 8h, 24h, 2w, 30d; default 24h).
  `POST /api/stacks {name, ttl, templateId, defaultName}` (defaultName = template name or "Untitled
  stack"; the server numbers duplicates), then opens it.
- Side column: attention card (open alerts newest first, "N nodes failed to deploy", each opening its
  stack); activity card (latest notifications; one about a stack opens it). Under the list a host
  footer: containers' CPU and memory against the host, and data-folder disk; unreadable figures are
  omitted.

**Decisions**
- Rows hold their places under the pointer — because extending a stack re-sorts it and the next
  click would hit another stack.
- A stack is unavailable the moment its delete is sent — not at the next poll.
- 410 means the server remembers deleting it, 404 that it never knew it; only 410 is "deleted".
- Import always dry-runs first — because replacing a design tears down removed nodes' containers.

**Pitfalls** — every view that shows or opens a stack checks `stackGone` first, or independent
polls keep a deleted stack openable.

**Check** — smoke/render.jsx 'stacks home: state, action, lifetime and filters for each kind of
stack', 'stacks home: load line, lifetime ring, this machine and what needs attention', 'stack
labels: the editor…', 'stack lifetimes: every one expires, the longest is 30 days', 'template picker:
grouped by category, built-ins first', 'addresses: a stack and a node on it have links of their own'.

### Canvas editor: load, save, undo, shared session

**Build**
- Load `GET /api/stacks/{id}` → design `{nodes, edges, frames, view}` and deployments. Every frame
  is re-laid out on load (width fits its header text, `frameHeaderW`) and overlapping frames are
  pushed apart.
- Autosave: when the JSON of `{nodes, edges, frames, view}` differs from the last saved,
  `PUT /api/stacks/{id} {name, design}` after 600 ms ("Saving…" → "Saved", then a quiet
  validate), or after 1500 ms silently when only the view changed. A failed save stays dirty and
  retries on the next change. `saveNow()` flushes before Validate, Deploy and Export.
- `GET /api/stacks/{id}` every 3 s updates deployments, status and name only, never the design.
- Undo/redo: snapshots of `{nodes, edges, frames}`; a burst settles into one step after 500 ms; up to
  100 steps; loads and layout are not steps. ⌘/Ctrl+Z, ⌘⇧Z or Ctrl+Y (not while typing), toolbar
  ↶ ↷.
- Shared session: only the driver's canvas saves; others are view-only. Edits go through guarded
  setters that refuse while locked and flash "View only — X has control…" (at most once per 3 s);
  loads and layout use raw setters. A follower re-reads the design when the driver saves, and once
  on becoming the driver before its first save. The driver's viewport, selection and pointer are
  published; the pointer is drawn on followers' canvases at constant size.
- `addNode`: singleton types refused when present; every type but Intranet refused until an
  Intranet exists; no `arch` stamped (the server resolves one platform); label from `nextLabel`; the
  new node is selected and lands where the add menu opened, else at a fixed viewport offset.
- Frames own members (`node.frameId`); member positions derive from the frame. Builders set default
  sizes: Patroni/repmgr 3 (3–7); PSMDB replica set 3 (1–9); streaming 2–9; Spock 2–7; Valkey Cluster
  3–7 (with replicas, whole shards up to 9); K3D 1–3, first is server; Kubeadm 3 (1–4), first by
  label is control plane; PS MongoDB sharded fixed (standard 13, minimum 5, no member add/remove;
  a second sharded frame gets "-2" on every label). Member types equal the frame type.
- K3D replication sources and Percona PG operator standby sources get `expose: loadbalancer`
  (`K3D_SOURCE_EXPOSE`) in one converging effect.
- The node set is frozen while a deployment provisions (option edits allowed); the server also
  refuses.
- Removing the last member removes the frame; removing a member drops its replication links.

**Contracts** — localStorage `dbcanvas-stack-layout` (canvas|table), `dbcanvas-live-ms`,
`dbcanvas-live-tables`, `dbcanvas-palette` ({collapsed, recent ≤ 5}), `dbcanvas-minimap-folded`,
`dbcanvas-deploy-layout`.

**Decisions**
- Only the driver saves — because the server tears down whatever a save leaves out, and a stale
  follower copy would remove the driver's new nodes.
- A view change alone saves quietly without validating.
- Frames are re-laid on every load — so stored widths never disagree with the header.
- Validate and Deploy flush the pending save first — or a just-toggled option deploys stale.

**Check** — smoke/render.jsx 'a frame fits its own header text', 'template insert: …', 'kubeadm
node: the control plane is the first label…'; smoke/browser.jsx `driveStackEditor`
(fixtures `stack-design.json`, `stack-pxc-proxysql-pmm.json`).

### Canvas layout: lanes and view

**Build**
- Units (free cards and whole clusters) stand in lanes left to right (`layoutLanes`): Access &
  Infra, Identity & Secrets, Apps & Clients, Proxies & HA, Data, Storage & Backup, Observability.
  `laneOf`: intranet, vnc, linuxclient, repository → access; keycloak, sambaad, openbao →
  identity; simulators, pagerpanic, mclusteradmin → apps; proxysql, haproxy, pgbouncer,
  orchestrator → proxies; seaweedfs, ceph → storage; pmm, pmm2 → observability; everything else →
  data. `LANE_TOP` 56, `LANE_GAP` 96; more than 4 units wrap to another column. Within a lane: type
  rank, then add order; lanes away from Data are ordered by where their links land in the
  neighbouring lane, so lines do not cross. Only lanes in use are drawn (faint band, label chip).
- Layout runs when the set of units, their sizes (live strips, cluster tables, pod strips, LB lists)
  or a pinned unit's place changes, with raw setters outside undo. A unit dragged by hand moves within
  its lane, drops into the nearest slot and is pinned. Tidy layout (View menu, and a pill while
  anything is pinned) unpins all and fits, as one undo step.
- Fit stack: every lane inside the free area (below the toolbar, above the minimap band, beside the
  side panel), margin 32, zoom 50–100 %, centred when it fits. Runs on open (a saved view is kept if
  it shows every lane whole), on Fit stack, on double-click on empty canvas, and on resize while the
  view is untouched. Wheel zooms about the cursor (0.35–2.2); dragging empty canvas pans; the tools
  pill has −, zoom %, +, Fit stack.
- Minimap (184×124, bottom left): click or drag moves the view; it folds to a "Map" button while a
  unit lies under its corner, click to peek; its − folds it on purpose. The legend sits to its right.

**Decisions** — layout is not an edit (raw setters, no undo step, saved by the next save), so
there is no "fix layout" action.

**Pitfalls**
- Attach the wheel listener non-passive after the canvas mounts, or wheel zoom never works.
- Start a drag only after the pointer travels a few pixels, so a jittery click does not pin a card.
- Measure the toolbar height with a callback ref; it does not exist on the first (loading) render.

**Check** — smoke/render.jsx 'canvas lanes: each node type has its role lane, in dependency
order', 'canvas lanes: layout by role, wrapping, pins kept, and connections never under a card',
'canvas lanes: a lane stands level with what it links to…', 'minimap: it folds while a card or
cluster is under its corner'; smoke/browser.jsx `driveFit`.

### Connections, badges and relationships

**Build**
- Connections are one list: drawn edges (association and replication links) plus relations read
  from node and frame settings (`stackRelations`: PMM, Repository, OpenBao, LDAP, SeaweedFS,
  Keycloak, Orchestrator, Ceph…; a setting whose enabling checkbox is off is not drawn; a member's
  setting folds into its frame). Each runs client → server (a simulator or proxy is the client
  end); PMM runs PMM → monitored. Ends attach to the cluster, not the member.
- Implied relationships are badges: Intranet "DNS · CA for all N nodes", "PMM" on a monitored
  cluster's title or under a monitored card, "Repo" under a card installing from a Repository,
  "monitors N targets", "serves N nodes". Their lines are drawn dotted and unlabelled only for the
  selected unit or connection. Toolbar count "Saved · N nodes · M connections" (hover splits links
  and relationships).
- Routing (`routeConnections`, lib/lanes.js): all connections together, orthogonal, around every card
  they do not join. Lines of different ends on one stretch are set side by side; several lines from one
  end share a trunk; `labelSpot` puts a label where its pill covers no card and no other label. A
  routing is kept until a card or a connection changes. `routeEdge` is the fallback, one line at a
  time. Lines sit under frames, label pills in a layer above everything. A pill is one word ("LDAP",
  "keys", "backup", "SSO"); when several lines share an end and say the same, only the first carries
  it.
- Line state (`edgeState`): design (muted), waiting (muted dashed), configuring (warning, marching
  dashes), ready (success), failed (danger). Clicking a failed line opens the failing node's
  deployment log; other clicks select it. Legend: Waiting, Configuring, Ready, Failed, Implied.
- Selecting a unit lights its connections and fades the rest (status dots and live figures stay); a
  chip "Showing X's connections · Esc shows all".
- Drawing: drag from a port on a connectable endpoint; `tryConnect` allows:
  - PXC/MySQL frame → ProxySQL node or frame; PostgreSQL node or cluster → standalone ProxySQL;
  - Patroni, repmgr, Spock, PXC or MySQL-replication frame → HAProxy (one incoming);
  - PostgreSQL node or cluster → PgBouncer (one incoming);
  - any database → Stock Market Sim; any database, HAProxy, ProxySQL, PgBouncer or K3D frame →
    Performance Sim (each sim one outgoing);
  - Kubeadm frame → Pager Panic or Cluster Cadet;
  - ProxySQL ↔ ProxySQL (a chain, any orientation the cardinality allows);
  - member ↔ member of different PXC/Percona Server frames → replication dialog (async or
    bidirectional); Patroni ↔ Patroni, PXC-operator K3D ↔ K3D and Percona PG operator K3D pairs →
    async standby only.
  Everything else is refused. Association lines have no arrowhead; replication links do
  (double-headed for bidirectional). Cardinality counts association edges only.
- Drag to connect (`lib/connections.js`, `components/ConnectPopover.jsx`): a line between a
  service node (PMM, Orchestrator, Keycloak, Samba AD, Intranet, OpenBao, Repository, SeaweedFS,
  Ceph; the Intranet as an LDAP directory beside Samba AD: `ldapAuth` + `ldapDirNodeId`, or
  `useLdap` on Valkey, which takes the Intranet only and is drawn to it by `stackRelations`) and a
  holder (a frame, or a standalone node; a member resolves to its frame), in either direction,
  sets the holder's setting instead of drawing an edge. `RULES` lists per service the holder
  types whose panel has the setting (no more), its field and section, `refuse` (the panel's own
  blocks: LDAP on MySQL 5.7, Keycloak vs Samba AD on PG/PSMDB, OIDC and pg_tde version floors,
  K3D Helm operators), `live`, `patch`/`unpatch`, `choices` (Kerberos, WAL encryption),
  `notes` (replaces, keyring file off) and `explain` (what deploy does, checked against the Go
  code). `connectionBetween(a, b)` resolves (holder, service) from either end, or `{ok:false,
  why}`; `connectableWith(from, ends)` gives the targets to outline while dragging. Service
  nodes get ports (`SERVICE_TYPES`). While dragging, the label at the pointer is the sentence or
  the refusal (red); the line ends on the target side facing its start (`relationPorts`). The
  drop opens the popover (portalled to the body): Apply writes the patch and selects the holder
  with `revealConnection` scrolling its panel to the field (`data-connect`, the select holding
  the service's id, else the section); Disconnect writes `unpatch`; a deployed holder only opens
  its settings. Edge links (`tryConnect`) are unchanged.
- Replication lines take colour and lag from Live; replication Live sees that the design does not
  draw (failover, re-pointed replica, undrawn source) is drawn as dashed warning arcs under the
  cards with the reason as title.

**Decisions**
- Implied relationships are badges — because lines to PMM, Repository and Intranet from every node
  fan across the canvas.
- Edge direction is a storage convention; resolvers walk association edges undirected, and
  cardinality is what the rules enforce.
- Cardinality counts association edges only — because counting replication edges would make one
  cluster of a replication pair refuse a simulator.
- ProxySQL ↔ ProxySQL links without asking direction — because nothing reads the direction.

**Pitfalls**
- The simulator link kinds (`SS_LINKABLE_KINDS`, `PS_LINKABLE_KINDS`) mirror the server's
  `stockSimStandaloneTargets`/`stockSimFrameTargets` and `perfSimTargets`.
- A deployed cluster's settings never change by a drop; the design would differ from the deployment
  unnoticed.

**Check** — smoke/render.jsx 'relations: PMM, repository and OpenBao settings each become a
labelled line', 'relations: a setting whose checkbox is off draws nothing', 'relations: a cluster
member folds into its frame, once', 'relations: lines join the facing sides', 'a replication link
leaves both clusters connectable', 'every Stock Market Sim link target is reachable on the canvas'.

### Add-node menu and library

**Build**
- One add menu (`components/AddNodeMenu.jsx` over `lib/addMenu.js`), opened by right-click on empty
  canvas (at the pointer; inside a lane on that lane), by A (canvas centre; not while typing, in a
  dialog, locked or deploying), or by the pill's +. Typing searches at once; ↑↓ move; → opens a lane
  or an entry's options; ← back; ↵ adds; Esc goes back, then closes.
- Home: search; "Suggested for this stack" (`suggestFor`: up to 3 entries with a reason — Intranet
  when missing; ProxySQL for MySQL clusters without a proxy; Orchestrator for async replication;
  PgBouncer for PostgreSQL clusters; PMM 3, Linux Client, SeaweedFS for database units; Percona
  Server Replication for an Intranet-only stack); then lanes access, identity, data, storage,
  observability, proxies, apps ("Apps & test workloads") with addable counts; singletons already
  placed fold into "N on the canvas already".
- Data lane: engine (MySQL family, MongoDB, PostgreSQL, Valkey, Kubernetes, All in One) → topology →
  distribution → size → version, defaults from a same-kind cluster on the canvas ("Matches
  psrepl-00"), a one-line preview, Add to canvas (↵) and More options (adds, then opens settings).
  "Add again: like X" repeats the last database cluster's size and version.
- Typing gives one flat list of entries and templates, each with its path ("Data › MySQL family ›
  Galera"), unaddable ones last; search covers label, role, category, type and aliases (redis →
  Valkey, k8s → K3D/Kubeadm).
- Entry availability (`entryState`) is shared by the menu and the docked library; experimental and
  EOL entries are filtered once (`visibleGroups`) before either reads the catalogue.
- Preference "Docked library" (the default) adds a 200 px Infrastructure Library column at the canvas's left
  (search, collapsible categories, recents ≤ 5); the menu works either way. Fit and reveal keep the
  design clear of the column (`leftInset`).
- More › Insert template merges a saved template (`insertTemplateDesign`: renumbers colliding
  labels, keeps an existing singleton, places the block clear of the design, skips duplicate edges)
  and flashes what was adjusted. Export › Save as template… leaves out passwords, host paths and
  ports.

**Contracts** — catalogue entry `{label, role, type, group, aliases, off, onClick, experimental?,
eol?}`; labels unique across groups (they are the recents ids).

**Check** — smoke/render.jsx 'add menu: suggestions for this stack, lanes, engines, and one flat
search with paths', 'add menu: the menu panel itself stays on screen near an edge', 'palette: every
Infrastructure Library label is unique', 'infrastructure library: recents saved under a renamed
label keep their place', 'All-in-One: the MDB and PGDG variants are in the Add menu…', 'tooltip: the
node palette explains every type it can add'.

### Toolbar, validate and deploy

**Build**
- Toolbar: a floating card at the top of the canvas (`data-tip-avoid`; narrow widths drop secondary
  labels). Row 1: stack name, expiry chip, "Following X — view only" when locked, status pill (while
  deploying "deploying · r/t ready"), Canvas/Table switch, "Right-click the canvas to add a node" on
  an empty canvas, Validate, Deploy, Destroy (confirm, once deployed). Deploy reads "Deploy",
  "Deploy N changes", "Up to date" (disabled; count from the deploy preview), "Deploying…", or
  "Redeploy (restarts <TTL>)" when expired. Row 2: save state and counts, Health pill, "Live figures
  unavailable", View (refresh every 2/5/10 s; card detail Strips / Strips + tables; Tidy layout; Fit
  stack), Undo/Redo, Export (Stack file; Save as template…), More (Insert template). Canvas-only
  items stay listed and greyed in Table view ("On the canvas only").
- Expiry chip: "TTL 8h · 7h left", amber under 1 h, red under 15 min with "· Extend"; extends by
  2h/4h/8h/24h/2w/30d; "A stack lives at most 30 days from now."
- Validate: `POST /api/stacks/{id}/validate` → `{ok, issues[{level, message, subject…}]}`, shown at
  the top of the side panel; clicking one selects its link, cluster or node, centres and pulses it
  (`.stk-found`); a missing image buildable here shows Build (`POST /api/images/{id}/build`). The
  issues of the last saved design are re-read quietly after each save; forms show their own and
  canvas items with errors carry a dot. Levels `error` and `warning` are counted; `info` is shown.
- Deploy (`runDeploy`): `saveNow` → validate (stop on errors) → on a stack with deployments
  `GET /api/stacks/{id}/deploy/preview` in a confirmation dialog → `POST /api/stacks/{id}/deploy`;
  opens the Deployment panel. An expired stack's deploy restarts its lifetime. Destroy:
  `POST /api/stacks/{id}/destroy`, back to draft.
- The Deployment panel is the bottom of the side column; it opens by itself while anything
  provisions unless minimised during this deploy; minimised it is a "Deployment" button at the
  canvas's bottom left (pulsing while provisioning).

**Pitfalls** — a redeploy without the preview silently removes or recreates nodes; confirm it.

### Live strips, Health and pods

**Build**
- Live is on whenever the stack is deployed or deploying: `useLiveStates` polls
  `GET /api/stacks/{id}/live` every 2/5/10 s (default 5 s), skips a tick while one is in flight,
  turns counters into rates, keeps 40 samples of CPU and memory, and reads K3D LoadBalancer
  addresses. Every card grows a strip; clusters can carry a table. Bars green under 70 %, amber
  under 90 %, red above; the number is always printed.
- Health pill ("No alerts" / "N alerts", danger on any error) opens the history panel on Alerts, else
  Trends (`GET /api/stacks/{id}/history?minutes=`, `/alerts`, `PUT /alert-rules`), with restart,
  rebuild, activity and inspect actions.
- K3D pods strip: while the stack is deployed or deploying, pods are read through the frame's running server node
  (`GET /api/stacks/{id}/nodes/{nid}/k8s/pods`) at the Live interval, never more often than
  every 5 s; the operator namespace's pods
  minus the operator pod and finished jobs; health ok/warn/down; a failed read keeps the last list;
  a pod or the header opens the cluster in Kubernetes States. Under a frame, top to bottom: Live
  table, pods, LB addresses; layout reserves their height.

**Decisions** — Live is not a toggle; interval and tables are chosen in View.

**Check** — smoke/render.jsx 'Live cluster table: …'; smoke/browser.jsx `drivePodMenu`.

### Cards, menus and keyboard

**Build**
- A card is one row (tile with the two-letter code, name, type, status); detail is in its tooltip.
  A cluster frame header has code, name, sub-label (version once deployed), +/− member controls (not
  for PS MongoDB sharded) and spins while a member configures; replicas greyed; members wear a faint
  engine wash.
- Node menu (`nodeMenuActions`): name and type, then groups:
  - Open: Console (on PMM, Root console as uid 0 and PMM console as `pmm`; a K8s server node offers
    "Enter pod console", fetched on open), Files, Upload files…, SeaweedFS buckets, web UIs
    (`nodeWebLinks`, new tab; VNC desktop in a window), Sample Client Code;
  - Investigate: Logs, Activity…, pt-stalk (MySQL), Packets, FTDC (MongoDB);
  - Copy: docker exec shell, `limactl shell` with `LIMA_HOME` for VM nodes, client command, SSH
    tunnel `ssh -L` when SSH forwarding is on (all fetched when the menu opens);
  - Cluster operations (Replication role: promote or switch over to a replica with lag, greyed with
    the reason), Live, Download (MongoDB FTDC + log archive), Lifecycle (start, stop, restart,
    rebuild…), Delete… (not for PS MongoDB sharded members).
  Pager Panic's menu is Play, start, stop. A cluster title-bar menu (`frameMenuActions`): name and
  type, Settings, Console on a running member, the cluster operations, Delete cluster…. Menus size to
  their longest label and flip and clamp on screen.
- The Properties header carries the same node actions as icon buttons and the Investigate group.
- Multi-select: Shift/⌘/Ctrl-click toggles; a bar runs Start/Stop/Restart one node at a time in canvas
  order; Clear.
- Delete always asks, naming what goes; a deployed node or cluster takes its containers and volumes.
- Canvas keys (`lib/canvasKeys.js`): Tab focuses the canvas and selects the top-left card; arrows go
  to the nearest card that way (cross-axis distance counts double); Enter, ContextMenu or Shift+F10
  opens the selection's menu; ] and [ step through the selected node's connections; Esc goes link →
  node → cluster → nothing; Delete asks. Page keys (only while the page is visible): undo/redo,
  ⌘/Ctrl+F Find (canvas only; Enter / Shift+Enter cycle matches by name, label, type or cluster), A
  the add menu, Esc closes one thing per press (menu, add menu, multi-select, drop note) then the
  side panel.
- The canvas is a focusable `role="group"` with `aria-roledescription="stack canvas"`, an sr-only
  key description and a polite live region announcing the selection.
- Address: `#stacks/<id>/<node>` follows the selection by replaceState; a node named by the address
  or ⌘K is selected and centred once loaded; a node handed over by `addNodeTo` is added and selected
  once the design loads.

**Decisions**
- Shell and tunnel commands are fetched when the menu opens — because browsers honour a clipboard
  write only while the user gesture is live.
- k3s node containers get a busybox shell, not bash.
- Multi-node restart runs one at a time — because a cluster restarted at once loses quorum.

**Pitfalls** — a page key handler checks page visibility, because a key reaches every mounted page.

**Check** — smoke/render.jsx 'canvas: a node card is one row, and its tooltip still answers for it',
'canvas keyboard: an arrow goes to the nearest card that way, straight ahead first', 'menu: a panel
is as wide as its longest label, and nothing truncates', 'add menu: a submenu flips and clamps to
stay on screen'; smoke/browser.jsx `driveMenuTooltip`.

### Side panel and Table view

**Build**
- The side panel (`StackProperties`) exists only while something is selected or validation/deploy
  has something to say; width draggable. Header: name, state pill, pin, close; under it
  `PanelActions`, the node's actions as labelled buttons (those flagged `main` in
  `nodeQuickActions`: Console, Files, Restart or Start) and `MoreActions` for the rest, a menu
  portalled to `document.body`, grouped, danger items last. A frame has `frameQuickActions`
  (Delete cluster…). Tabs, in order: Settings, or Manage for the types in `MANAGED_TYPES` once
  deployed; Live details (running node; "Waiting for the first live sample" until figures arrive);
  Activity (types with sessions); Connections (drawn lines, then implied ones). It opens on Live
  details when there is one, else on the first tab. Widths: `PANEL_W` 360, `PANEL_W_WIDE` 440 for a
  manager or a cluster, the same on every tab; Activity is drawn `PANEL_W_ACTIVITY` 600 wide over the
  canvas and does not change the width reported to it. The canvas fades what the selection does not
  touch (`litUnits`) only while Connections is in front. Pin keeps it on a node while others are
  selected. While locked, a disabled fieldset makes everything read-only.
- `Body` draws validation issues, the form, then a Platform section (`ArchField`, `RuntimeField`).
  Forms and managers hold no Delete button: Delete is in `PanelActions` and the right-click menus.
  A disabled field is drawn as fixed (`.ui-input:disabled`) with "Fixed while it is deployed."
- A field's default width, padding and text size are in `.ui-field` (index.css, `@layer base`), not
  utilities in `inputCls`, so a size written beside `inputCls` wins.
- Cluster settings are sections General, Replication, Security, Backup, Monitoring, Tuning, each with
  a one-line summary; folding is remembered per section in this browser.
- Which panel opens (`BodyForm`): a frame opens its frame form by type (proxysql, mysql, innodb,
  mariadbrepl, mariadbgalera, mysqlcerepl, mysqlceinnodb, psmdb, psmrs, patroni, pgstream, repmgr,
  spock, valkeycluster, kubeadm, k3d; default PXC). A node opens its manager when its deployment
  state is `running`, else its design form: pxc → `PXCManager`/`PXCNodeForm`; ps, mysql, mariadb,
  mysqlce, mariadbrepl, mariadbgalera, mysqlcerepl → `MySQLManager`; innodb, mysqlceinnodb →
  `InnoDBManager`; psmdb, psmrs, psm → `MongoDBManager`; patroni, pgstream, repmgr, spock, pg →
  their PostgreSQL managers; k3d → `K3DManager`; haproxy, pgbouncer, proxysql, intranet, sambaad,
  pmm, seaweedfs, ceph, aio → their managers; the remaining types their own manager or form; kubeadm
  members `KubeadmMemberForm`. A relation shows a summary and says to change it on the owning node.
- Table view (`NodeTable.jsx`): rows grouped by cluster in canvas order, then free nodes; link
  columns "→ x" / "← x" (cluster links once on the header); K3D LB addresses while deployed; live
  figures or dashes; a Columns menu hides optional columns; click selects, right-click opens the node
  menu, double-click shows it on the canvas. The canvas stays mounted, hidden, under the table.
  Canvas or Table is kept per stack (`dbcanvas-stack-layout:<id>` in localStorage). In Table view
  the bottom pill keeps Add and the shortcuts and drops zoom and fit.
- Lanes (`lib/lanes.js`): `laneColumns` starts a new sub-column after `PER_COLUMN` units or when the
  column would pass `LANE_MAX_H` (640), so tall clusters stand side by side. A saved view is kept on
  open only when it shows every node at no less than the fitted zoom.
- Toolbar: Deploy reads "Checking…" (disabled) until the pending-changes preview answers; Destroy…
  asks through `useDialog` (`askDestroy`); Insert template… is a button. `stackCommands` answers the
  `dbcanvas:stack-command` window event (deploy, validate, add, fit, table, canvas, health, destroy),
  which ⌘K sends.

**Check** — smoke/render.jsx 'cluster settings: each section says in one line what it holds';
smoke/browser.jsx `drivePanelTabs`.

### Files dropped on the canvas

**Build**
- Dragging files over the canvas outlines every running node that can take them; the one under the
  pointer says "Drop to copy N files → <node>:/tmp". A drop elsewhere does nothing (the canvas claims
  file drags so the browser does not navigate). A total over `system.maxUploadBytes` is refused with
  a note before sending; the server enforces the same ceiling.
- The copy runs as a copy window tab (`POST /api/stacks/{id}/nodes/{nid}/upload`, multipart) into
  `/tmp`. "Upload files…" in the node menu opens the file chooser for the same path. Only running
  nodes accept.

## Working windows, ⌘K, Investigate, Settings and What's new

The rest of the shell's working surface: the window layer that holds terminals, file managers, web
pages, VNC desktops and copies over every page; the ⌘K palette; Investigate, which carries a node
from the canvas into Diagnose; the Settings and Profile pages; and the What's new dialog.

### Window layer

**Build**
- One window layer (`DockArea`, `dock/Dock.jsx`) over the page area, right of the rail and below the
  top bar, always rendered. A surface is a `<DockPanel id title tab tip icon status header onClose
  onFocus canClose closeTitle page stackId>` rendered by its owner provider; its kind comes from the
  id prefix: `term:` terminal, `files:` file manager, anything else `web`.
- Content is portalled into a holder `<div>` (body, plus a head row for a toolbar such as a browser
  address bar) created once per surface and appended to the layer once; showing, hiding, moving and
  merging change only the holder's style (display, position, size, z-index).
- Window model: `{id, kind, tabs[], active, other, split, rect (fractions of the page area), mode:
  free|left|right|bottom|full, min, z, page, stackId}`.
- Joining: `term`, `web` and `upload` surfaces join the front non-minimised window of the same kind
  in the same scope as a new tab; `files` always gets its own window, offset 0.03 per existing one.
- First rect by kind: term `{x .1, y .38, w .62, h .56}`, files `{.15, .13, .7, .74}`, web
  `{.05, .05, .9, .9}`, upload `{.6, .68, .36, .26}`; the last rect per kind is remembered in
  localStorage `dbcanvas-window-rects`. Minimum 320×200 px.
- Chrome: a 40 px tab strip (drag moves; double-click on empty strip toggles full page), Split (2+
  tabs), Snap menu (Left half, Right half, Bottom half, Full page, Where it was), Minimise, Fill /
  Restore, Close. Closing a window of 2+ closable tabs asks first, naming up to 5 tabs ("Running
  commands stop." for terminals); one tab closes at once.
- Resize from 4 edges (10 px band) and 4 corners (20 px). A snapped window's shared edge (left → r,
  right → l, bottom → t) moves the split point (default `{x:.5, y:.5}`) and resizes both halves; any
  other edge frees the window at its new size. A full-page window has no handles.
- Tabs are 76–150 px wide with no scrollbar; overflow goes under "N more ▾"; the active tab and its
  split partner are always visible. Drag a tab along its strip to reorder, out to make its own
  window, onto another strip to merge at the drop index ("Release to move the tab here" / "Release to
  merge into this window" / "Release to open in a window of its own"). A whole window dragged onto a
  strip merges all its tabs. A press stays a click until it moves a few pixels. While dragging, a
  full-layer sheet and `pointer-events:none` on holders keep iframes from taking the pointer.
- Split shows two tabs side by side in strip order, each under a 26 px name row; the pane with the
  keyboard is marked; pressing in a pane makes it active.
- Ctrl+PgUp/PgDn or Ctrl+Shift+[ / ] move between tabs of the window holding focus, caught in the
  capture phase. Choosing a tab gives it the keyboard (`focusSoon`: retried on 16 ms timers up to 60
  tries, holding focus for 8 ticks unless the user moved it).
- Scope: a terminal window shows on every page. Any other window belongs to the page where its first
  surface opened, and on the Stacks page also to the stack. The shell calls `dock.setScope({page,
  stackId})` in a layout effect; out-of-scope windows hide and their surfaces keep running.
- Minimised windows are pills at the bottom centre (active tab name + "+N", hover lists tabs, click
  restores with the keyboard in it).
- Open windows list (`DockMenu`, top bar): count of windows plus extras; "Here" first, then windows
  elsewhere grouped by place ("Stacks / <name>" or the page label); a multi-tab window is one row
  plus its tabs ("last used" marks the active one); minimised marked; picking an away window sets
  the address, then focuses the tab. Hidden when empty. `useDockExtra(key, item)` adds rows from
  other providers.
- Terminal windows use dark chrome while terminals are dark; file managers, web pages and copies
  follow the theme. Terminal holders carry `data-theme="dark"` when terminals are dark.

**Contracts** — `useDock()`: `register, update, unregister, show, focusTab, focusSoon, setScope,
setExtra, patchWin, front, moveTab, mergeWin, split, termDark`; `useDockExtra`; each provider hook
falls back to a no-op outside its provider. Holder attributes `data-dock-body`, `data-dock-head`,
`data-tab-id`, `data-window`, `data-win-id`, `data-min-pills`, `data-window-layer`.

**Decisions**
- Holders are created once and only restyled — because an iframe moved in the DOM reloads (a web UI
  loses its page or login) and an xterm keeps its scrollback only if it stays put.
- Rects are fractions of the page area — so they survive a browser resize.
- Ctrl+Shift+[ / ] as an alternative — because some browsers keep Ctrl+PgDn for their own tabs.

**Pitfalls**
- Without the drag sheet and `pointer-events:none`, an iframe under the pointer swallows the drag.
- Handle Ctrl+PgDn in the capture phase or the shell receives it.
- A focus call before the holder is shown does nothing; retry on timers, not animation frames, so a
  background browser tab still gets it.

**Check** — smoke/render.jsx 'window resize: every edge and corner, the minimum kept, the far edge
still', 'window tabs: what fits is shown, the active tab always among them'; smoke/browser.jsx
`driveDock`; 'windows: a terminal shows on every page; other windows stay where they were opened'.

### Terminals

**Build**
- `TerminalProvider` sits above the pages, so xterm instances and WebSockets survive navigation.
  `openTerminal({stackId, nodeId, title, user, pod, fresh})`: refused for a stack being deleted or
  gone; one tab per node + user + pod unless `fresh` (else that tab is focused); in a shared session
  only the driver or host opens, as a shared terminal through the session hub; otherwise a WebSocket
  to `/api/stacks/{id}/nodes/{nid}/term` with optional `user`, and for a pod console `namespace`,
  `pod`, `container`, `shell` (default `auto`). Binary frames are output; input is sent as bytes;
  resize is a text frame `{type:'resize', cols, rows}` on open and on every resize. On close the tab
  prints `[session closed]`.
- Geist Mono is requested at module load; an open terminal re-measures when it lands by toggling
  `fontFamily` through a fallback.
- Tab labels: the node name, a later session on the same node numbered "galera02 (2)", user and
  session number in the tooltip; shared terminals keep their title. "New console" lists the stack's
  running nodes: own node first (as its user), then its cluster's members, then the rest in canvas
  order.
- Theme (`lib/terminalTheme.js`): `terminalIsDark(mode, pref) = pref==='dark' || mode!=='light'`;
  `XTERM_DARK` with minimumContrastRatio 1; `XTERM_LIGHT` (darkened yellow, white and brights) with
  minimumContrastRatio 4.5. A theme change repaints open terminals with no reconnect.
- `claimTerms(fn)` / `termClaimed(term)` let a Pager Panic window draw its game's shared terminals
  itself, so the provider does not open a second view.

**Contracts** — `GET /api/stacks/{id}/nodes/{nid}/term` (WebSocket; query `user`, `namespace`,
`pod`, `container`, `shell`); setting `terminalTheme: follow|dark`; `useTerminals()`.

**Decisions**
- The light terminal has its own palette and contrast ratio 4.5 — because xterm's default palette
  vanishes on white.

**Pitfalls**
- xterm measures the font once at open; a late web font leaves columns the wrong width unless
  re-measured.
- A shared session changes who may open and close terminals; the server refuses too.

**Check** — smoke/render.jsx 'terminal tabs: the node's name, a second session numbered, the rest
in the tooltip', 'New console: the terminal's node, then its cluster, then the rest', 'terminal:
follows the theme by default, "Always dark" keeps it dark, and every colour reads'.

### Web pages, VNC desktops and the Pager Panic bridge

**Build**
- `nodeLink(href)` recognises a node's published UI (this host or loopback, a port other than
  DBCanvas's). `POST /api/browse {url}` resolves it to a same-origin proxied address under
  `/_p/<key>/`; the window loads it in an iframe whose toolbar reads the frame's history and address.
- A VNC desktop's src adds `autoconnect=1&shared=1&resize=remote`, the password when this browser
  may know it, and `view_only=1` for a watcher (the server enforces view-only regardless); noVNC's
  own control bar is hidden by styling its document.
- "Open in VNC Browser" calls `POST /api/browse/desktop` (`{url}` or `{stackId, nodeId}`) to open the
  page in Firefox on the stack's VNC desktop and shows that desktop's window (reusing an open one).
- A guest's plain click on a node link opens a window (the raw port is unreachable for a guest);
  right-click offers "Open in VNC Browser" and, for non-guests, "Open in new tab"; links with
  `data-open-in-window` always open a window.
- In a shared session a window opened by the driver or host opens on every screen, follows the
  driver's address (polled once a second for single-page apps) and closes for everyone; only whoever
  has control closes it.
- Pager Panic bridge: the game iframe posts `dbcanvas:term-attach` with a MessagePort; DBCanvas opens
  the node terminal socket and relays it over the port (the page never holds a credential);
  `dbcanvas:open-stack` asks the shell to open its stack; `dbcanvas:open-terminal` pops a terminal
  out. In a session the game's terminals are shared terminals tagged `pp:<window id>:<tag>`, offered
  to every copy via `dbcanvas:term-shared`; `dbcanvas:term-hello` on load gets every shared terminal
  of its window. Only messages from a pagerpanic window, same origin, about its own stack are
  honoured.

**Contracts** — `POST /api/browse` (ReadOnly), `POST /api/browse/desktop`; proxy prefix `/_p/`;
`useBrowser()` (`openBrowser`, `openInDesktop`).

### File managers and copies

**Build**
- `openFiles({kind:'node'|'buckets', stackId, nodeId, nodeLabel, buckets, path})` opens one file
  manager per node (key `kind:stack:node`) or shows the existing one; `path` navigates it. It renders
  `pages/FileManager.jsx` or `pages/SeaweedFileManager.jsx`; surface ids `files:<stack>:<node>` and
  `files:<stack>:<node>:buckets`.
- Copies: `startUpload` posts multipart to `/api/stacks/{id}/nodes/{nid}/upload` by XHR (progress
  and abort) into `/tmp`; two phases: uploading (real percentage, Cancel allowed), then extracting
  (no percentage, no Cancel). Each copy is a card in the bottom-right corner (portalled to the
  body, on every page, stacked): what (`copyWhat`: the file, `dir/ (N files)`, or a count), where,
  the percentage and bytes, Cancel while uploading, Show in Files once done (going to the stack
  first from another page). Done and cancelled cards go after 6 s unless hovered; errors stay
  until dismissed.

**Contracts** — `/api/stacks/{id}/nodes/{nid}/fs/*` (list, mkdir, delete, rename, chmod, chown,
transfer, read, write, upload, download), `GET /api/stacks/{id}/fs/nodes`,
`POST /api/stacks/{id}/nodes/{nid}/upload`; `useFiles()`, `useUploads()`.

**Decisions** — a copy is cancellable only while uploading — because cancelling during
extraction leaves a partial copy in the node. A copy is a corner card, not a window — because
it has one line of progress and one action, nothing to arrange, split or keep open.

### ⌘K command palette

**Build**
- ⌘K / Ctrl+K toggles it anywhere; Esc closes. On open it reads `stackApi.list()` and
  `templateApi.list()`, then the designs of the first 40 stacks for their nodes.
- `searchItems(q, …)` (`lib/search.js`) returns rows in the order commands, pages, Scratchboard
  inspectors, stacks, nodes, templates; at most 8 of each kind except pages; an empty query lists
  the commands about what is on screen (`here`), then every page. Words are AND-matched,
  case-insensitive. A Diagnose tool is listed as "Diagnose › <tab>" and found by its tab name. Rows
  are drawn under a heading per kind (`GROUPS`). Until the stack and template lists arrive the
  palette says it is still looking rather than "No matches".
- `paletteCommands(…)` (`lib/commands.js`) is the list of commands for what is on screen: the open
  stack's (`stack.deploy`, `validate`, `add`, `health`, `table`, `canvas`, `fit`, `destroy`),
  `new-stack`, the two themes not in use, `refresh`, `share`, `shortcuts`, `whats-new`. A stack
  command is sent to the open editor as a `dbcanvas:stack-command` window event, which runs the same
  function as the toolbar and says on the canvas why when it cannot.
- Picking: a command runs; a page opens it; an inspector opens a new empty Scratchboard card of that
  type; a stack opens it; a node opens its stack with the node selected; a template opens New stack
  with it. ↑/↓ move; Enter or click opens.

**Decisions** — designs are read for 40 stacks only — to bound what one open costs.

**Check** — smoke/render.jsx '⌘K search: stacks, nodes and templates as well as pages', '⌘K finds
Diagnose tabs by their tab name and Scratchboard inspectors', '⌘K commands: the open stack's own
first, found by what they do, and none that cannot apply'.

### Investigate

**Build**
- A running node's menu and Properties header offer Investigate entries by engine: Logs, Activity,
  pt-stalk (MySQL), Packets, FTDC (MongoDB). Each but Activity calls `investigate(t)` (sets the
  shared target with `follow`) and goes to `#diagnose/<tab>?target=<stack>/<node>`, so a Diagnose
  tool already showing another node switches to this one.

**Check** — smoke/render.jsx '?target=: an address names the node a tool is on, and the page still
routes'.

### Settings and Profile pages

**Build**
- Settings has two tabs, Preferences and Administration. `#settings/<tab>` opens one, else
  localStorage `dbcanvas.settingsTab`, else Preferences; a tab click replaces the hash.
  `#settings/appearance` and `workspace` open Preferences; `access` and `system` open
  Administration.
- Preferences › Appearance: Theme (System / Light / Dark), Terminal (Follow the theme / Always dark),
  Tooltips (Shown / Hidden), Times (Local / UTC). Preferences › Workspace: Adding nodes (Docked library /
  Canvas menu), Scratchboard (Allow keeping boards / Temporary only; switching off needs a second
  click within 4 s and deletes every kept board). Account preferences save optimistically.
- Administration › Access & security: shared sessions (allow, longest link minutes, keep ended
  sessions days, purge recordings days), API token lifetime. › System: node file uploads (value +
  MiB/GiB/TiB, saved as bytes; the largest exact unit is shown), Audit log (who revealed what,
  newest first, 200 a page: `GET /api/system/audit?limit=&before=`, admin only), Writes to internal
  databases (PMM internals from the Database Explorer, `internalWrites`), Stack history and alerts
  (`liveWatchSeconds`, 15–600 s, 0 off; the input steps by 5). System settings save through
  `PUT /api/system/settings`.
- Profile page: first name, last name, email and avatar (`ProfileFields`, `AvatarPicker`) saved with
  `PUT /api/me/profile`; the API tokens section.
- First-run profile dialog (`ProfilePrompt`): shown once settings have loaded, `profileLater` is not
  set and the user lacks a first name or email. "Later" saves `profileLater: true` on the account;
  Save (enabled with first name, last name and a plausible email) closes it without setting Later.
  Clicking outside does not close it.

**Contracts** — `GET/PUT /api/me/settings`, `GET/PUT /api/system/settings`, `PUT /api/me/profile`;
localStorage `dbcanvas.settingsTab`.

**Decisions**
- "Later" is kept on the account — because a per-browser-session flag brings the dialog back every
  session.
- Turning off kept Scratchboard boards asks twice — because it deletes every kept board.

**Pitfalls** — `inputCls` carries `w-full`; give widths through a wrapper.

**Check** — smoke/render.jsx 'Settings: Preferences and Administration, each in named sections',
'settings: the audit log — newest first, who, when, the action in words, the core, reader and field',
'settings: the tooltip switch', 'profile prompt: "Later" is kept on the account, and nothing shows
before it is read'; app/settings_test.go `TestProfileLaterIsRemembered`.

### What's new dialog

**Build**
- `GET /api/whatsnew` → `{version, notes, unseen, hasUnseen, seen}`. The dialog opens by itself only
  when the server says `hasUnseen`; closing that one posts `POST /api/whatsnew/seen` (optimistic).
  Opening it from the account menu shows every note and records nothing.
- The first note is expanded; each note shows title, version badge, date, body and an optional doc
  link (`docURL`).

**Decisions**
- The client never compares versions; the server decides — because a wrong client comparison
  reopens the dialog on every load.
- Reading notes on request records nothing — so looking before an upgrade does not suppress the
  automatic open.

## Scratchboard and Kanban

Two working pages that hold the user's own material: the Scratchboard, a canvas of cards that decode
and compare what was pasted (certificates, JWTs, EXPLAIN plans, GTID sets, configs, logs), and
Kanban boards whose cards link stacks, nodes, packet captures and kept Scratchboard boards.

### Scratchboard

**Build**
- Page `#scratchboard` (full height). Several boards, one tab each (double-click renames; keep pin;
  close). A board is `{id, name, keep, view:{x,y,z}, cards[], links[]}`; a card `{id, type, title,
  shared, x, y, w, h, z, sized, state, colours}`.
- By default nothing is saved: boards live in React state only (no localStorage, sessionStorage or
  IndexedDB); a reload drops temporary boards; leaving the page keeps them.
- Card types (`CARD_TYPES`, families Notes / Transformers / Inspectors): note (Quick Note),
  checklist, transform (JSON/YAML/Base64), tls (TLS Inspector), diff (Text Diff), certcompare
  (Certificate Compare), secret (Kubernetes Secret decoder), gtid (GTID sets), time (Log time), units
  (Database units), mongo (MongoDB values), uri (Connection URI), logfilter (Log filter), explain
  (EXPLAIN reader), innodb (InnoDB status reader), repl (Replication status), cnfdiff (Config
  compare), redact (Redactor), jwt (JWT / OIDC decoder), digest (Query digest). Each has a default
  size, an icon and `init(text)`. All parsing runs in the browser (`lib/scratch/*`).
- Smart Paste (`lib/scratch/detect.js`): a paste on the board (not in a field, page visible) is
  scored by detectors; `suggest(text)` returns one entry per type, best first. When the top score is
  ≥ 75 and at least 15 ahead of the next, the card opens at once with an 8 s offer to choose another;
  otherwise a "Pasted — open as" menu lists the matches. Fallbacks: Quick Note 20, Redactor 15 for
  multi-line text, Text diff 10.
- Adding: "Add card" and right-click (grouped by family; right-click places at the pointer). New
  cards go left to right from the last placed, wrapping at the visible right edge (+460 px row),
  the first near the visible top-left. A card can spawn another with an arrow from it.
- Cards: drag by title bar, resize corner (the body then scrolls), fit height, duplicate, close,
  colours (11 backgrounds, 7 font colours; `inkFor` picks readable text; `cardStyle` overrides theme
  tokens on the card). Arrows between cards are drawn under the cards; clicking one removes it.
  Wheel zooms at the cursor; over a card's scrolling content it scrolls; dragging empty board pans.
- Undo (Ctrl/⌘+Z outside a field; last 30): closing a card (with its arrows), clearing a board,
  removing a board, removing an arrow. Delete closes the topmost card; Escape closes menus.
- "Search every board" over title, type label and every string in state (max 50); a result switches
  board, centres the card and rings it for 1.8 s.
- Files: export a board as JSON (`{kind:'dbcanvas-scratchboard', version:1, name, view, cards,
  links}`), copy or download Markdown (note as text, checklist as a task list, other cards' string
  fields fenced), import a board file as a new temporary board (unknown card types dropped and
  counted). A dropped file is read as text: a board export opens as a board, anything else is offered
  like a paste.
- Other pages hand content in through `sendToScratchboard({type?, title, input, state})`
  (`lib/scratch/bus.js`): an in-memory queue drained when the board subscribes; it sets the address
  to `#scratchboard`; type defaults to `suggest(input)[0]`, else note.
- Shared sessions: card bodies carry `data-mirror-private` unless the card's "Show to session" eye is
  on; card content is never synced through followed state; while a recording runs a banner says the
  recording captures every card on screen.

**Decisions**
- Off by default and in memory only — because pasted content is often certificates, Secrets and
  connection strings.
- Hand-over by an in-memory bus, not a sessionStorage handoff — because that would write card
  content to browser storage.
- `lib/scratchboardApi.js` stays apart from `lib/scratch/*` — because the parsers must never send
  card content anywhere.
- A paste auto-opens only on a confident, clearly-ahead match — because a Secret holding a
  certificate fits two cards.

**Pitfalls**
- Followed state or handoff storage for card content would leak it to guests or browser storage.
- The paste handler ignores pastes into fields and runs only while the page is visible.

**Check** — smoke/render.jsx 'scratchboard: TLS checks agree with openssl', 'scratchboard: every
card renders from its starting state', 'scratchboard: cards are private to the session mirror unless
shown', 'scratchboard: views', 'scratchboard: boards, the add menu and card colours', and the EXPLAIN,
InnoDB status, replication status, config compare, redactor and JWT checks (with Smart Paste
assertions); smoke/browser.jsx `driveScratchboard`.

### Kept Scratchboard boards

**Build**
- Boards are kept only when the account setting `scratchboard` is `on` (the default) and only those
  pinned to keep. They load once (`GET /api/me/scratchboards`); an untouched first board makes way.
- A kept board saves 800 ms after it stops changing, only when its JSON differs from the last saved,
  with `?rev=<last rev>`. A 409 with `conflict` shows the stored copy and asks: keep mine, take
  theirs, or make it temporary. Unpinning deletes the saved copy; a save that lands after unpinning
  deletes what it wrote.
- Turning the setting off deletes every kept board on the server; the page then marks all boards
  temporary.
- A Kanban link opens a kept board through handoff `scratch.board` (id only), applied once kept boards
  have loaded. Kept boards with unknown card types are filtered on load.
- Server: table `scratchboards(board_id PK, data sealed, rev, updated_at)`, data sealed with AAD
  `scratchboards.data:<id>`; the server never reads inside it.

**Contracts**

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/api/me/scratchboards` | `{enabled, boards:[{id, data, rev, updatedAt}]}` (empty when off) |
| PUT | `/api/me/scratchboards/{bid}?rev=N` | board doc `{name, view, cards, links}` → `{id, rev, updatedAt}`; no `rev` = unconditional |
| DELETE | `/api/me/scratchboards/{bid}` | always allowed, even with keeping off |

PUT errors: 409 "keeping … is off" when the setting is off; 409 `{conflict:true, rev, board}` when
the rev moved; 413 over 8 MiB; 409 at 50 kept boards; 400 for a non-object body or an id not
matching `^[A-Za-z0-9_-]{1,40}$`.

**Decisions** — saves carry the last-seen rev and conflicts ask — because two tabs saving one board
would otherwise overwrite each other silently.

**Check** — app/scratchboard_test.go `TestScratchboardKeepAndForget`.

### Kanban

**Build**
- Page `#kanban` (full height): boards list on the left (new, rename, delete), the selected board's
  columns side by side, "Filter cards" (title, description, label words), an undo toast.
- New board templates (`BOARD_TEMPLATES`): Basic (To do, In progress, Done), Sprint (Backlog, To do,
  In progress, Review, Done), Incident (Triage, Investigating, Mitigated, Resolved), Support repro
  (Reported, Reproducing, Reproduced, Fix verified, Closed), Blank (New column). With no columns
  sent the server creates To do, In progress, Done; at most 30 columns.
- Cards: title ≤ 300, description ≤ 20,000, up to 8 labels `{color, text ≤ 32}`, due date
  `YYYY-MM-DD`, colour, up to 8 links. Columns: name ≤ 120, WIP limit 0–999 (0 = none), colour.
  One palette: red, orange, yellow, green, teal, blue, purple, pink, gray (`LABEL_COLORS`); `tint`
  mixes a colour into the surface with `color-mix` so it reads in both themes. A coloured card has a
  tint and a left stripe; a coloured column tints its lane with a top edge.
- Moving: drag a card anywhere (a gap opens at the drop place, auto-scroll at edges, Escape puts it
  back; touch press-and-hold 300 ms; threshold 5 px); drag a column by its header. Keyboard: Tab to a
  card, Space picks up, arrows move within and across columns, Space drops, Escape cancels, Enter
  opens. While filtering, a drop index among visible cards is mapped to the whole column.
- Composer in a column footer: Enter adds at the bottom and stays open; Shift+Enter new line; Escape
  or an empty Enter closes. Card dialog: ⌘/Ctrl+Enter saves; a column picker moves the card.
- Every change is applied locally first (`moveLocal` mirrors the server's move rule), then saved; a
  refusal shows the error. Deleting a card shows a 7 s Undo toast that re-adds it.
- Polling: every 4 s while the page and browser tab are visible and nothing is dragged or being
  written, `GET …/boards/{id}?since=<rev>`; `{unchanged:true}` when nothing moved. The last board id
  is in localStorage `dbcanvas-kanban-board`; a board that 404s clears it. Refresh re-reads.
- Links (`lib/kanbanLinks.js`): stack (`<stack id>` → `#stacks/<id>`), node (`<stack id>/<node id>`
  → `#stacks/<id>/<node>`), capture (`<capture id>` → Diagnose › Packets via handoff `pkt.open`),
  board (a kept Scratchboard board → `#scratchboard` via handoff `scratch.board`). A link stores its
  label so it reads after its target is gone. `LinkPicker` groups stacks, nodes per stack, captures
  and kept boards.
- "New repro board" in a stack row's ⋯ menu: `newReproBoard(stack)` creates a board named after the
  stack with To do / Doing / Done, adds "Reproduce on <stack>" linked to the stack in the first
  column, and opens Kanban on it via handoff `kanban.open`.
- Server: tables `kanban_boards`, `kanban_columns`, `kanban_cards`, `kanban_card_links`; board name,
  column names, card title and description, and links sealed at rest; label words, colours and due
  dates plain. Order is an integer position per column (and per board for columns); a move is one
  transaction that removes, inserts at the index and renumbers (`placeAt`). Every change bumps the
  board rev.

**Contracts**

| Method | Path | Purpose |
| --- | --- | --- |
| GET, POST | `/api/kanban/boards` | list; create `{name, columns[]}` → 201 board |
| GET | `/api/kanban/boards/{id}[?since=rev]` | `{board, columns, cards}` or `{unchanged:true, rev}` |
| PUT, DELETE | `/api/kanban/boards/{id}` | rename `{name}`; delete |
| POST | `/api/kanban/boards/{id}/columns` | `{name, index?}` |
| PUT | `/api/kanban/columns/{cid}` | `{name, wipLimit}` or `{color}` alone |
| DELETE | `/api/kanban/columns/{cid}` | deletes its cards |
| POST | `/api/kanban/columns/{cid}/move` | `{index}` |
| POST | `/api/kanban/columns/{cid}/cards` | card input + `index` (−1 or absent = bottom) |
| PUT, DELETE | `/api/kanban/cards/{kid}` | update; delete |
| POST | `/api/kanban/cards/{kid}/move` | `{columnId, index}`; 400 for a column on another board |

Types: board `{id, name, rev, cards, createdAt, updatedAt}`; column `{id, name, position, wipLimit,
color}`; card `{id, columnId, title, description, labels[{color, text}], due, color, position,
createdAt, updatedAt, links[{kind, ref, label}]}`; `links` omitted on update = unchanged, `[]` =
clear. Handoffs `kanban.open`, `pkt.open`, `scratch.board`.

**Decisions**
- Integer positions renumbered in one transaction — so the stored order is exactly what was last
  seen.
- Every change bumps the rev — so a poll with nothing new costs a one-line answer.
- The client applies the server's move rule locally — so the result shows before the answer.
- Polls are skipped during a drag or while writes are in flight — a poll then would show a
  half-applied state.

**Pitfalls** — the label palette exists twice (`kanbanLabelColors` in app/kanban.go,
`LABEL_COLORS` in `lib/kanbanApi.js`); they must match or the server refuses colours.

**Check** — app/kanban_test.go `TestABoardStartsWithThreeColumns`,
`TestCardsKeepTheOrderTheyAreDroppedIn`, `TestColumnsReorder`, `TestACardMovesOnlyWithinItsBoard`,
`TestKanbanTextIsSealed`, `TestCardInputIsChecked`, `TestAPollWithNothingNewIsCheap`,
`TestCardsAndColumnsHaveColours`, `TestACardLinksStacksNodesCapturesAndBoards`; smoke/render.jsx
'Kanban links: each kind opens its place, and the picker groups what can be linked'.

## Application simulators

Simulators are nodes that run an application against a database of the stack: Stock Market Sim
(`stocksim`), Performance Sim (`perfsim`), the Pager Panic game (`pagerpanic`) and Cluster Cadet
(`clustercadet`). Each is its own
image built from its own folder; DBCanvas resolves the target, passes it in the environment, and
publishes the simulator's dashboard on a host port.

### Simulator node shape

**Build**
- Every simulator provisioner follows one sequence: record a `DeployPending` deployment with a
  non-secret `Config` (image, hostname, FQDN, httpPort, target kind and name), then in a goroutine
  inside `a.deployScope`: `ensureImage` → `waitIntranet` → resolve the target (blocking until it
  runs) → remove any old container of the same name → `ContainerCreate` on the stack network with
  alias = hostname, `DNS=[intranetIP]`, `DNSSearch=[domain]` and one published port
  `PortMap{ContainerPort: <sim port>, HostPort: <previous>, Auto: true}` → start → read the host port
  into `cfg.HTTPPort` → `DeployProvisioning` → wait for `Exec(<binary> -healthcheck)` every 2 s →
  `DeployRunning` → `reconcileStackDNS`.
- The host port is kept across redeploys (the previous config's `HTTPPort` passed as `HostPort`; 0 on
  first deploy).
- A linked simulator with no resolvable association line is recorded straight to `DeployError`.
- Credentials go in `Secrets` (`simSecrets{user, password, dsn}` and per-sim equivalents), never in
  `Config`.
- Each image answers `-healthcheck` (exit 0 when its own `GET /healthz` on 127.0.0.1:$PORT returns
  200); stocksim and perfsim also answer `-testconn` (connect once with the environment,
  print one line, exit 0/1).
- Connection test (stocksim, perfsim manual mode): a throwaway container
  `<stackprefix><sim>-testconn-<unixnano>` from the sim image, on the stack network if it exists
  (else Docker's default bridge), with `ExtraHosts: host.docker.internal:host-gateway` and
  `NoRestart`; start, `Exec <binary> -testconn`, return `{"ok": exit==0, "message": stdout or
  stderr}`, always remove. Settings the binary would refuse are answered without a container.
- Simulators never run as VMs ("this node type cannot run as a VM, only in a container").
- Canvas: `SIM_NODE_TYPES = {stocksim, perfsim, pagerpanic, clustercadet}`
  (association line captioned "app connection"); `nodeWebLinks` gives every sim and mclusteradmin a
  "Dashboard" link `http://<location.hostname>:<httpPort>/`, stocksim also "Report" (`/report`). Lane
  apps; codes St/Pf/Pp/Cc. `SHELLLESS_TYPES` is the same set: their images are distroless, so
  their menu has no console, file manager, file upload or docker exec line.
- Node removal first calls `clearPerfSimConditions`, `clearPerfSimK8s` and `clearPagerPanic` for
  every deployment (no-ops for other types).

**Contracts**

| Type | Image | Port | Health wait | Test endpoint (ReadOnly) |
| --- | --- | --- | --- | --- |
| stocksim | `dbcanvas-stocksim:v<VERSION>` | 8093 | 60 s | `POST /api/stacks/{id}/nodes/{nid}/stocksim/test` |
| perfsim | `dbcanvas-perfsim:v<VERSION>` | 8096 | 90 s | `POST …/perfsim/test` |
| pagerpanic | `dbcanvas-pagerpanic:v<VERSION>` | 8097 | 90 s | `POST`/`GET …/pagerpanic/selftest` |
| clustercadet | `dbcanvas-clustercadet:v<VERSION>` | 8098 | 90 s | `POST`/`GET …/clustercadet/selftest` |

`imageRelease()` = `"v" + appVersion` equals `image_release` in images/platform.sh. Test bodies:
stocksim `{engine, host, port, user, password, database, tls, params, dsn}`; perfsim `{engine,
host, port, user, password, database, tls}`. Compose kind `perfsim` (`EdgeTo`, `NoSizing`,
`ImageOnly`); `stocksim` is unsupported in compose; pagerpanic has no compose kind. Built-in
templates: "PXC + ProxySQL + PerfSim", "Kubernetes (kubeadm) + Pager Panic".

**Decisions**
- Readiness is an `Exec` of the binary's `-healthcheck` — because the Go images are distroless (no
  shell, no curl).
- The connection test runs from a container on the stack network — because that is the deployed
  node's path; testing from the DBCanvas process tests a different path.
- Dashboards are published on a host port.

**Pitfalls**
- A health check that waits for seeding times out against a slow or external database; `/healthz`
  reports reachability only, seeding runs after the listener starts.

**Check** — app/doctor_test.go `TestRegistryAppsMatchBuild`; app/bighole_ref_test.go
`TestExtraImageCatalogAgreesWithTheScripts`; CI job `sims`.

### Target resolution

**Build**
- `simLinkedTarget(doc, simID)` walks every edge touching the sim (either direction) and returns
  `(kind, targetID)` for the first other end that is a standalone node (`FrameID == ""`) of type
  ps, mariadb, mysqlce, pg, psm or valkey; an haproxy, proxysql or pgbouncer node; or a frame of type
  pxc, mysql, innodb, mariadbrepl, mariadbgalera, mysqlcerepl, mysqlceinnodb, patroni, repmgr,
  pgstream, spock, k3d, psmrs, psmdb or valkeycluster.
- Engine (`simEngineForKind`): MySQL family → `mysql`; pg/patroni/repmgr/pgstream/spock →
  `postgres`; psm/psmrs/psmdb → `mongodb`; valkey/valkeycluster → `valkey`. `simEngineForTarget`
  adds haproxy → its backend's engine (`haproxyBackend`, "" unless exactly one); pgbouncer →
  `postgres` only when `pgBouncerBackend` resolves; proxysql → `mysql`; k3d →
  `k3dOperatorEngine` (pxc/ps → mysql, psmdb → mongodb, pg/cnpg/pgo → postgres, else "").
- `waitSimTarget` dispatches k3d to `simK3DTarget` (the only one given the deploy log function),
  otherwise by engine to `simMySQLTarget`, `simPostgresTarget`, `simMongoTarget`,
  `simValkeyTarget`. Each polls every 2 s until the target is Running, errors early on
  `DeployError`, honours cancellation, and returns `simResolved{env, secrets, engine, kind,
  displayName, host, port, readPort, noPrepare}`.
- MySQL family: a standalone node's FQDN and its own `pxcSecrets`; pxc `waitPXCRunning`; mysql
  `waitMySQLRunning`; mariadbrepl/mysqlcerepl the member with role `primary`; mariadbgalera any
  running member; innodb/mysqlceinnodb the first member by label, on `routerRWPort` when the frame
  has `MySQLRouter`; haproxy its FQDN on `haproxyWritePort` (read port `haproxyReadPort` with split
  reads), kind `haproxy-<backend>`; proxysql `waitProxySQLRunning`, `proxysqlMySQLPort`, kind
  `proxysql-<backend>`. Always the application account (`AppUser`/`AppPassword`). DSN
  `user:pass@tcp(host:port)/?tls=false`; env `DB_ENGINE=mysql`, `MYSQL_DSN`, and `MYSQL_RO_DSN`
  only with a read port.
- PostgreSQL: pg its FQDN; patroni/repmgr/pgstream host = the current leader (`leaderOrFirst` with
  `patroniLeaderContainer`, `repmgrPrimaryContainer`, `pgStreamPrimaryContainer`, else the first
  member) and the DSN lists every member; spock the first running member; haproxy the write port
  (+ read port when asked); pgbouncer `pgBouncerSimEndpoint` (no failover list, no read port). The
  superuser. DSN built by hand:
  `postgres://user:pass@h1:p,h2:p/postgres?sslmode=prefer&connect_timeout=10`, plus
  `&target_session_attrs=read-write` only with a failover list, plus the endpoint's extra (PgBouncer
  in transaction or statement mode: `default_query_exec_mode=simple_protocol`, which sets
  `noPrepare`). Env `DB_ENGINE=postgres`, `POSTGRES_DSN`, `POSTGRES_RO_DSN`.
- MongoDB (`waitMongoTarget`): psm `mongodb://u:p@fqdn:27017/?authSource=admin&directConnection=true`;
  psmrs once a strict majority runs, `mongodb://u:p@h1:27017,h2:27017/?authSource=admin&replicaSet=
  <sanitizeName(frame label) or "rs">`; psmdb the first running mongos,
  `mongodb://u:p@host:27017/?authSource=admin`. Credentials from the member's `mongoSecrets`,
  falling back to `admin` / the node password `MONGODB_ADMIN_PASSWORD`. Env
  `DB_ENGINE=mongodb`, `MONGO_URI`.
- Valkey: standalone `VALKEY_ADDRS=fqdn:6379`, `VALKEY_PASSWORD`; a cluster frame needs at least 3
  running members and gives the address list; in Sentinel mode only the first member by label. Env
  `DB_ENGINE=valkey`.
- HAProxy or PgBouncer without exactly one backend is an explicit error.
- All in One: `simAIODeclared(doc, aioNode, instance)` finds the declared instance on the node's
  design (engine known before deploy); `simAIOMember(dep, declared)` picks a running member whose
  `Inst` or `Group` matches, preferring primary/bootstrap/mongos; `simAIOTarget` polls the
  deployment and builds env with `aioInstanceCreds` (mysql, postgres, mongodb only), kind
  `aio-<engine>`.
- Manual mode is per simulator; nothing is contacted at deploy and the container gets
  `ExtraHosts: host.docker.internal:host-gateway`.

**Contracts** — env `DB_ENGINE`, `MYSQL_DSN`, `MYSQL_RO_DSN`, `POSTGRES_DSN`, `POSTGRES_RO_DSN`,
`MONGO_URI`, `VALKEY_ADDRS`, `VALKEY_PASSWORD`; kinds `haproxy-<back>`, `proxysql-<back>`,
`pgbouncer-<back>`, `aio-<engine>`, `k3d-<operator>`.

**Decisions**
- Router and K3D engines are resolved from what they front — because HAProxy fronts either SQL
  family and a K3D frame is whichever operator it runs.
- The PostgreSQL DSN names every member with `target_session_attrs=read-write` — because a DSN
  naming the deploy-time primary leaves the sim on a read-only standby after a switchover (writes
  fail with 25006 while reads work); it is concatenated by hand because `url.URL` escapes the commas.
- `readPort` 0 keeps the single-DSN environment — so a node without split reads deploys unchanged.
- MySQL uses the application account — because root@localhost cannot use TCP and ProxySQL only
  knows the app user; PostgreSQL uses the superuser — because no other role exists and the app
  creates its own database or schema.
- All in One is a picker, not a line — because the All-in-One node draws no association lines.

**Pitfalls**
- `target_session_attrs=read-write` only with a failover list; on a standalone it can refuse to
  connect.
- PgBouncer in transaction or statement mode needs server-side prepares off in each client's
  dialect (`noPrepare`).
- A replication frame with replicas up but no primary fails with "running members but no primary",
  not a timeout; members sort by label so a redeploy picks the same one.
- The replica-set name in the URI is the sanitised frame label; renaming the frame after deploy needs
  a redeploy.

**Check** — app/simtarget_test.go `TestSimLinkedTargetStandaloneNodes`,
`TestSimLinkedTargetFrames`, `TestSimLinkedTargetRejectsNonDatabases`, `TestSimLinkedTargetRouters`,
`TestSimEngineForKind`, `TestSimEngineForTargetK3D`, `TestSimEngineForTargetRouters`,
`TestSimAIODeclared`, `TestSimAIOMember`, `TestSimSQLEnvSplitsReadsOnlyWhenAsked`,
`TestSimSQLEnvUsesTheEngineVariableNames`, `TestSimPostgresDSNNamesEveryMember`.

### Operator databases in a K3D frame

**Build**
- `simK3DTarget` polls every 2 s `k3dServerConfig` (the server node's `k3dConfig`), then
  `k3dResolveOperator`. A frame with no operator fails at once. Each distinct reason is logged once
  to the deploy log; the timeout names the last reason.
- Readiness: for pxc, ps, psmdb and pg, `kubectl get <operator> <cluster> -o
  jsonpath={.status.state}` must be `ready` (`error` is fatal; an unreadable CR is not ready yet).
  PSMDB with vector search stuck in `initializing` counts as ready when `psmdbSearchStuckReady`.
  Crunchy `pgo` skips the CR check; CNPG has its own path.
- Service resolution (`resolveService`): LoadBalancer → first ingress IP or hostname (none yet =
  retry); NodePort → the k3s node InternalIP + nodePort (none yet = retry); ClusterIP → settled
  error. `servicePort` prefers named ports, then the default number, then the first.
  `k3dPickEndpoint` walks a preference list keeping each candidate's reason, with separate `ok` and
  `retry` returns.
- Per operator:
  - pxc: `<cr>-haproxy` (or `<cr>-proxysql` when the proxy is ProxySQL), then per pod `<cr>-pxc-N`
    (not `-unready`); port name `mysql`; `root` from Secret `<cr>-secrets` key `root`.
  - ps: `<cr>-router` when the proxy is MySQL Router, else `<cr>-haproxy`; then
    `<cr>-mysql-primary`; port names `rw`, `mysql`; root from `<cr>-secrets`.
  - psmdb sharded: `<cr>-mongos`, port name `mongos`, no directConnection.
  - psmdb replica set: set name from `.spec.replsets[0].name` (default `rs0`); the primary from
    `kubectl exec <cr>-<rs>-N -c mongod -- mongosh --quiet --eval db.hello().primary`; Service
    `<primary><psmdbExtSuffix>` preferred, else `<primary>`; `directConnection=true`. User and
    password from `<cr>-secrets` `MONGODB_DATABASE_ADMIN_USER` (default `databaseAdmin`) /
    `MONGODB_DATABASE_ADMIN_PASSWORD`.
  - pg/pgo: `<cr>-pgbouncer`, then `<cr>-ha`, port names `pgbouncer`, `postgres`; through the
    pooler user and database are `<cr>`, direct the user is `postgres`; password from Secret
    `<cr>-pguser-<user>` key `password`.
  - cnpg: the recorded `CNPGPoolerEndpoint` when the pooler is on and exposed as LoadBalancer, else
    `CNPGEndpoint` when exposed as LoadBalancer, else a settled "only reachable inside Kubernetes"
    error; empty or `pending` = retry. User `CNPGAppUser` (default `app`), database `CNPGAppDB`
    (default `app`), password from `CNPGAppSecret` key `password`.
- Secrets are read from the cluster; defaults apply only when absent. MySQL DSN
  `root:pw@tcp(addr)/?tls=false`; PostgreSQL URL `…/<db>?sslmode=prefer&connect_timeout=10`; kind
  `k3d-<operator>`; display `<frame label> / <cluster name> (<service>)`.
- `k3dExposedTiers(frame)` maps each tier a sim could use to its Service type from the design
  (pxc: HAProxy or ProxySQL + PXC pods; ps: HAProxy or Router + primary; psmdb: mongos or replica-set
  pods; pg/pgo: pgBouncer + primary; cnpg: primary + pooler when enabled). stocksim warns when every tier
  is ClusterIP.

**Contracts** — frame fields `K3DOperator`, `K3DExpose`, `K3DExposeHAProxy`, `K3DExposeProxySQL`,
`K3DExposePXC`, `K3DExposeRouter`, `K3DExposeMySQL`, `K3DExposeMongos`, `K3DExposeReplset`,
`K3DExposePGBouncer`, `K3DExposePG`, `K3DCNPGExpose`, `K3DCNPGPooler`, `K3DCNPGPoolerExpose`,
`K3DSharding`, `K3DVectorSearch`, `K3DPgVector`.

**Decisions**
- A PSMDB replica set is reached on its current primary with `directConnection=true` — because a
  driver replaces the seeds with in-cluster `*.svc.cluster.local` names that do not resolve outside
  Kubernetes, and `clusterServiceDNSMode: External` would change addresses for in-cluster clients
  too. An election needs a sim redeploy.
- Proxy, router or pooler first, pods second — because the front door follows a failover.
- Named ports before numbers — because the PS operator's Router answers read/write on 6446.
- Through the Percona and Crunchy pgBouncer the app user is used — because the operator leaves the
  superuser out of the pooler's userlist; that user lacks CREATEDB, so the sim falls back to a schema.
- Retryable and settled reasons are told apart — so a misconfiguration fails now, not at the timeout.

**Pitfalls**
- Percona operators record `k3dConfig` as soon as cr.yaml is applied, so a Running K3D node does not
  mean a ready database; check the CR state.
- Collapsing `ok` and `retry` yields a zero endpoint and a dial of `:0`.
- `sslmode=prefer` covers all three PostgreSQL operators (Crunchy refuses plaintext).

**Check** — app/simtarget_k3d_test.go `TestServicePortPrefersNames`, `TestServicesWithPrefix`,
`TestResolveServiceRetryability`, `TestK3DResolvedDSNs`, `TestK3DOperatorLabelsCoverEveryEngine`,
`TestK3DExposedTiersCoversEveryOperator`, `TestK3DExposedTiersCNPGPooler`.

### Stock Market Sim

**Build**
- One Go image speaking MySQL, PostgreSQL, MongoDB or Valkey (`DB_ENGINE`): a stock exchange with
  browser CRUD (securities, portfolios, orders), a live dashboard (WebSocket `/ws`; `GET
  /api/events?after=&limit=` pages the event log), a printable report and CSV export.
- Modes (`stockSimMode`: `ssMode` "manual" or "aio", anything else linked): linked → `waitSimTarget`
  with `ssSplitReads`; aio → `simAIOTarget`; manual → `stockSimManualEnv` (`DB_HOST`, `DB_PORT` (0 →
  engine default 3306/5432/27017/6379), `DB_USER`, `DB_PASSWORD`, `DB_TLS` disable|prefer|require
  (default prefer), `DB_PARAMS`, optional `DB_DSN` which beats every field).
- After resolution the provisioner appends `DB_NAME`, `TARGET_KIND`, `TARGET_LABEL`, `TARGET_BYTES`,
  `WORKING_SET`, `DB_THREADS`, `IDLE_TXN`, `EXTRA_TABLES`, `TEMP_TABLES`, `LOCK_CONTENTION`,
  `SCAN_QUERIES`, `WRITE_PRESSURE`, `PORT=8093`, each resolved against the engine the target turned
  out to be.
- Load levels low/medium/high = 2/8/25 orders per second (default medium; `POST /api/control/level`).
  At High only, a backfill agent writes historical ticks unthrottled until the app's footprint
  reaches `TARGET_BYTES` (default 5 GiB; 0/off = never), backwards in time.
- Working set (default 50 %; "0.5", "2G", "off") is read back continuously. Threads default 4, max
  64, also sizing the pool. Orders older than `ORDER_RETENTION` are swept ("off" keeps all). Valkey
  cannot grow (a length-capped stream): size and working set are forced off with a warning.
- Lab knobs, validated on the canvas and mirrored in the image, per engine (`stockSimLabFor`):
  MySQL and PostgreSQL all six; MongoDB extra tables and scan queries; Valkey none. Idle transaction
  (Go duration, max 24h), extra tables (max 5000), temp tables off|memory|disk, lock contention
  off|light|heavy (heavy causes real deadlocks), scan queries per minute (max 120), write pressure
  off|commits|redo.
- Split reads: only HTTP GET and HEAD requests may go to the replica; agents and read-before-write
  paths stay on the writer.
- Every object lives under one name (`DB_NAME`, default `stocksim`): a MySQL/PostgreSQL database or
  schema, a MongoDB database, a Valkey key prefix; reserved names refused (mysql, sys,
  information_schema, performance_schema, postgres, template0, template1, admin, local, config).
- PostgreSQL placement: an own database if the role may create one and connect to it, else a schema
  in the DSN's database; `search_path` set by `SET search_path` on each new connection and
  `ALTER ROLE CURRENT_USER IN DATABASE … SET search_path` once (best effort).
- Deleting the node "with its data" calls the sim's `POST /api/control/drop` on its host port (CORS
  allowed for that).
- `waitForDatabase` pings for 60 s, then starts anyway; seeding and agents start after the listener.

**Contracts** — design fields `ssMode`, `ssEngine`, `ssHost`, `ssPort`, `ssUser`, `ssPassword`,
`ssDatabase`, `ssTLS`, `ssParams`, `ssDSN`, `ssLabel`, `ssAIONode`, `ssAIOInstance`,
`ssTargetSize`, `ssWorkingSet`, `ssThreads`, `ssSplitReads`, `ssIdleTxn`, `ssExtraTables`,
`ssTempTables`, `ssLockContention`, `ssScanQueries`, `ssWritePressure` (form defaults linked, mysql,
prefer, stocksim). Config `stockSimConfig{image, hostname, fqdn, mode, engine, database, targetKind,
targetName, httpPort, targetBytes, workingSet, threads, readEndpoint, idleTxn, extraTables,
tempTables, lockContention, scanQueries, writePressure}`. Image env aliases
`DB_DSN`/`MYSQL_DSN`/`POSTGRES_DSN`/`MONGO_URI`, `DB_RO_DSN`/`MYSQL_RO_DSN`/`POSTGRES_RO_DSN`,
`MYSQL_DB`/`POSTGRES_DB`/`MONGO_DB`/`VALKEY_PREFIX`, `VALKEY_ADDRS`, `VALKEY_PASSWORD`,
`ORDER_RETENTION`. Image HTTP: `GET /healthz`, `/api/state`, `/api/schema`, `/api/events`, `/ws`;
CRUD on `/api/securities[/{id}]` (+ `/ticks`), `/api/portfolios[/{id}]` (+ `/holdings`),
`/api/orders[/{id}]`; `POST /api/control/{pause,resume,level,clear-errors,reset,seed,wipe,drop}`;
`GET /report`, `/api/report.json`, `/api/report.csv`.

**Decisions**
- Engine list and limits are mirrored on the canvas — so a bad value is caught at Validate, not in a
  container log; adding an engine changes both sides.
- In linked and aio modes the engine comes from the target, not from `ssEngine`.
- `search_path` is not a libpq startup parameter — because PgBouncer rejects it.

**Pitfalls**
- A typo in size or working set falls back to the default in the image while Validate blocks the
  deploy with an error.
- An existing `stocksim` PostgreSQL database owned by someone else is not "ours"; placement checks
  it can create objects.
- Manual mode always validates with an info line that the external database is not verified.

**Check** — app/stocksim_lab_test.go, app/stocksim_load_test.go, app/stocksim_node_test.go
(`TestStockSimMode`, `TestStockSimEngineAndIssues`, `TestStockSimK3DExposeIssues`),
app/stocksim_size_test.go; module tests in stocksim/internal/sim and stocksim/internal/store.

### Performance Sim

**Build**
- A Go image: a dashboard of stressors ("dials") against a linked server or cluster, a steady
  workload with throughput and p50/p99, a once-a-second timeline (900 s) with bands per dial, an
  event log (200), sessions with blockers, datasets, baseline/impact, and recorded runs.
- Workload (core/workload.go): closed (workers with a pause) or open (operations arrive at a rate,
  constant, ramp, step, spike or wave, take a connection from a bounded pool or wait in a bounded queue,
  and are timed from when they were due), with a timeout, retries (none, immediate, backoff), an
  operation profile and a key distribution over 100,000 rows.
- Objectives (p99, error %, lag) are the steady state a run must keep. The baseline is the last 20 s,
  called unstable when its rate varies by more than 10 %. The sim measures its own CPU and says when it is
  the bottleneck (selfload.go).
- Scenarios (core/scenario.go): workload, objectives, steps, expectations and abort conditions, run
  unattended; the outcome is passed, failed, aborted, invalid (unstable baseline, or a stressor that did
  not start) or stopped. DBCanvas turns the YAML into the sim's JSON, with friendlier spellings, and keeps
  the built-in library (perfsim_scenarios/*.yaml).
- Through DBCanvas (perfsim_api.go): the routes below reach the sim's API over the stack network; its
  events are copied into the stack's history, and every recorded run into
  `<data>/perfsim/runs/<stack>/<node>/`, so it outlives the sim and the stack. Reports (HTML) and
  comparisons work on kept runs, also of different stacks. CLI `dbcanvas perfsim`.
- DBCanvas passes one JSON env `PERFSIM_TARGET` (`perfSimTarget`: name, engine
  mysql|postgres|mongodb|valkey, kind, manager patroni|repmgr|pgstream|spock|operator, database,
  user/password (member superuser), writerUser/writerPassword (workload account), writer {host,
  port}, uri (MongoDB), sentinelMaster, sentinels, tls, reader {host, port}, members [{id, host, port,
  role}]).
- Linked targets (`perfSimTargets`): every MySQL-family and PostgreSQL standalone or frame, psm,
  psmrs, psmdb, valkey, valkeycluster, haproxy, proxysql, pgbouncer, k3d. Members
  (`perfSimMembers`): the frame's data members (or the frame behind a router or pool) in label
  order, without arbitrators, mongos and config servers; a standalone is one member.
- Accounts: workload = the resolver's account (MySQL app user, PostgreSQL superuser, MongoDB admin);
  members: MySQL `admin@'%'` from the first member's `pxcSecrets.AdminUser` (fallback
  `mysqlFamilySecrets()`), PostgreSQL superuser, MongoDB admin, Valkey default-user password.
  Sharded MongoDB: DBCanvas runs `mongoAdminEvalScript` on every shard member to create the admin
  user, adding `directShardOperations` on 8.x. Valkey Sentinel: `valkeySentinelName(f)` and every
  member's `:valkeySentinelPort`. Spock: database `spockDefaultDB`.
- `aio` mode (`perfSimAIOTarget`): writer = `simAIOMember`; members = every instance of that declared
  name except mongos and config. `manual` mode: one member = the server; `psEngine` (default mysql),
  port default per engine, TLS prefer|disable|require, PostgreSQL `psDatabase`, MongoDB URI with
  `directConnection=true` (+ `tls=true` on require). Both set `CondWhy`.
- K3D (`perfSimK8sTarget`, always the Docker engine): wait for the CR (CNPG `cnpgStatus` healthy;
  pgo none); data pods by container (`pxc`/`mysql`, `mongod` not cfg or mongos, `database` or CNPG
  `postgres`); each pod gets an address: an existing LoadBalancer/NodePort Service with exactly its
  selector, else a companion Service via `k8sExposeEndpoint` with `ExposeFor: "perfsim"`; the workload
  goes through the front door (`<cr>-haproxy`/`-proxysql`, `-haproxy`/`-router`, `-mongos`,
  `<cr>-rw`), exposed the same way, else the writer pod. MongoDB: a `perfsim` user with `root` (+
  `directShardOperations` where it exists) created with the operator's user administrator on each
  replica set and mongos; its password in Secret `<cr>-dbcanvas-perfsim`. Config records
  `k8sFrame`, `k8sNamespace`, `k8sExposed` (only Services this sim created), `k8sMongoUser`;
  `clearPerfSimK8s` removes those (skipping ones another sim on the frame lists) and the user and
  Secret. The CR state decides only at the deadline, because an operator can pass through "error"
  while initialising.
- The container always gets `ExtraHosts: host.docker.internal:host-gateway`.
- Dials (ids): MySQL alter, bigtxn, ftwrl, stopapplier, nopk, singlethread, delay, mdl + storm,
  idle, hotrow, longtxn, commits, cpu, fullscan, redo, scan, tables, temptables; PostgreSQL bigtxn,
  rewrite, pause, conflict, delay + storm, idle, hotrow, longtxn, commits, cpu, fullscan, redo,
  scan, tables, temptables; MongoDB bulk, index, fsynclock, delay + storm, idle, hotrow, commits,
  fullscan, scan, tables; Valkey bigvalues, bigdel, debugsleep, failover + storm, idle, cpu; every
  engine netlat, netloss, netbw, diskw, diskiops, diskr, freeze, kill, cpulimit, memlimit. Groups
  Connections, Locks, I/O and CPU, Memory, Network, Disk, the database process, and replication. A
  dial the topology cannot support is listed with `Available=false` and `Why`.
- Every dial has a hold; `Hub.tick` stops a dial whose hold elapsed ("released after its maximum
  hold"); Stop all and shutdown release everything. Replica-setting changes are saved as `undo:*`
  keys first and replayed at `Init`, so a killed sim undoes them.
- Saved state (`settings`, `run:*`, `undo:*`) lives on the target (MySQL `perfsim.state`; per engine
  Save/Load/Delete); dials always come back off after a restart.
- Validation: split reads only for HAProxy (warning); PgBouncer in front of Spock refused; ProxySQL
  without a PXC/MySQL backend refused.

**Contracts** — design fields `psMode` (""|linked|aio|manual), `psAIONode`, `psAIOInstance`,
`psEngine`, `psHost`, `psPort`, `psUser`, `psPassword`, `psDatabase`, `psTLS`, `psSplitReads`.
Config `perfSimConfig{image, hostname, fqdn, httpPort, targetKind, targetName, writer, members,
memberNodes, applied, k8sFrame, k8sNamespace, k8sExposed, k8sMongoUser, condWhy}`. Image env
`PERFSIM_TARGET`, `PORT=8096`. Image API: `GET /healthz`, `GET /api/state`,
`POST /api/dials/{id}/start|params|stop`, `POST /api/stop-all`, `POST /api/threads`,
`POST /api/baseline|workload|objectives`, `POST /api/scenarios/check|run|stop`,
`GET /api/scenarios/current`, `GET /api/events|heatmap|runs`, `GET /api/runs/{id}/report`,
`POST /api/report`, `GET|POST /api/compare`, `POST /api/datasets/prepare|cancel`, `POST
/api/datasets/{name}/drop`, `POST /api/tablesets`, `POST /api/tablesets/{db}/drop`, `POST
/api/tablesets/cancel`, `GET /api/sessions`, `POST /api/record/start|stop`, `GET|DELETE
/api/runs/{id}`, `POST /api/conditions/sync`. Compose `nodes: ["perfsim,to=<name>"]`. DBCanvas's own
routes: `/api/stacks/{id}/nodes/{nid}/perfsim/…` and `/api/perfsim/scenarios`
([docs/API_REFERENCE.md](docs/API_REFERENCE.md)).

**Decisions**
- Every member is resolved, not only a write endpoint — because most stressors act on replicas.
- Members connect as the network superuser while the workload uses the application account —
  because a ProxySQL in front knows only the app user and stressors need lock and reconfigure rights.
- An open model beside the closed one — because a closed loop sends nothing while the server is stuck, so
  the worst moments are never sampled.
- "invalid" is an outcome of its own — because a run in which nothing happened is not a pass.
- On K3D, companion Services are created beside the operator's, never by editing them, and labelled
  so only DBCanvas's are removed.

**Pitfalls**
- A sharded MongoDB shard has no admin user unless created; direct shard reads need it plus
  `directShardOperations` from 8.0.
- K3D replica-set member names are cluster DNS; the URI needs `directConnection=true` unless
  sharded.

**Check** — app/perfsim_test.go `TestPerfSimMembers`, `TestPerfSimIssues`; app/perfsim_k8s_test.go
`TestPerfSimK8sDataPod`; app/perfsim_api_test.go `TestPerfSimLibraryScenariosRead`,
`TestPerfSimScenarioFriendlySpellings`; perfsim/internal/core (conditions_test, loadgen_test,
report_test, selfload_test, tablesets_test, hub_test); per
engine engine_test and idle_test in mysqlx, pgsql, mongo, valkey.

### Performance Sim: network, disk and process conditions

**Build**
- `startPerfSimConditions` runs from app start: every 2 s, for each deployed stack's perfsim nodes,
  `syncPerfSim` with a 30 s timeout.
- A sim with no `MemberNodes` (K3D pods, All in One, manual) gets caps with `NetWhy`/`DiskWhy` =
  `CondWhy` and nothing is applied.
- Otherwise DBCanvas posts `{caps, applied}` to `http://<sim IP on the stack network>:8096/api/
  conditions/sync` (`stackHTTPClient`, 5 s); the answer `{conditions:[{member, net, disk, until}]}`
  is the desired state. A failed poll clears nothing until 20 s since the last good one; then
  everything is cleared.
- `applyPerfSimConditions`: only members in `cfg.MemberNodes`; a desire past `until` counts as none;
  members in parallel with 20 s per step; disk first (`docker.ApplyDiskLimitsIOPS` with the Intranet
  image as helper; clearing restores the node's own `DeviceReadMBps`/`DeviceWriteMBps`), then network
  (`clampNetem` + `applyNetem`; clearing restores `nodeNetemSpec(node)`). Results and the kernel's
  description (`io.max …`, `describeNetem`) are stored in `cfg.Applied`, so a restarted DBCanvas
  still knows what to clear.
- Process conditions (`perfSimProc`): freeze (SIGSTOP, then SIGCONT), crash (SIGKILL; on release the
  services that stopped and are still down are started), a CPU limit and a memory limit
  (`docker update`; clearing restores the member's own).
- Caps: net false for types netem does not support; disk false for VM members and when the cgroup
  version is not 2; `DiskWarn` for members under amd64 emulation.
- In the image a condition dial is unavailable until DBCanvas has polled within 20 s. Hold options
  30/60/120/300/600 s, default 120.

**Contracts** — `perfSimNet{latencyMs, jitterMs, lossPct, rateMbit}`, `perfSimDisk{readMBps,
writeMBps, writeIops}`, `perfSimDesired{member, net, disk, proc, until}`, `perfSimCaps{net, disk,
proc, limits, kill, …Why, diskWarn}`; applied report `{member: {net, disk, err}}`.

**Decisions**
- DBCanvas polls the sim — the same direction as every DBCanvas-to-node path, and the sim needs no
  DBCanvas credentials.
- Disk before network — because a low write cap under emulation can stop a member answering, and the
  network step runs a program inside the member.

**Pitfalls** — clearing restores the node's own canvas netem and device limits, not zero.

**Check** — perfsim/internal/core/conditions_test.go.

### Pager Panic

**Build**
- An on-call game against one Kubeadm Cluster frame. The game container (Go, no dependencies,
  xterm.js vendored) holds the game and serves its page; it has no credentials and never touches the
  cluster. DBCanvas loads the task bank, runs every script as root on the frame's nodes and judges
  output with `app/internal/pagerpanic`.
- Link: an edge to a `kubeadm` frame. Validate: error without it; error with fewer than 3 members;
  error unless the frame is at the Ready stage (`KubeadmStage == ""`); error when no bank targets
  `kubeadm`; bank load errors as warnings; always an info that the game changes the cluster on
  purpose.
- Banks: YAML `*.y*ml` read from the first of `$PAGERPANIC_BANKS`, `../pagerpanic/banks`,
  `pagerpanic/banks` that has any, re-read when a file's mtime or size changes. Bank `kubernetes` is
  picked when its target matches, else the first by name. The shipped bank
  `pagerpanic/banks/kubernetes.yaml`: target kubeadm, min_nodes 3, shift 60m, lives 3, images
  nginx:1.27, nginx:1.27-alpine, busybox:1.36, registry.k8s.io/pause:3.10,
  aquasec/kube-bench:v0.16.0 and the add-ons' images, 11 categories with medals (troubleshooting,
  cluster, networking, workloads, storage, releases, config-security, observability, hardening,
  workload-security, supply-chain), 5 stages, 5 ranks, 84 tasks including two boss tasks, 3 add-ons
  and 2 tools. `make bundle` copies the banks folder, `addons/` included, into
  `app/bundle/pagerpanic/`, unpacked for `PAGERPANIC_BANKS`.
- Bank schema (`pagerpanic.Bank/Task`): id, title, kind incident|request, category, difficulty 1–3,
  points (0 = difficulty × 100), time_limit, boss, requires (calico|flannel|workers>=N|k8s>=1.N|
  apparmor|seccomp|vm|addon:NAME),
  locks, blocks/needs (scheduling, controllers, dns), vars (`{{rand N}}`, `{{pick …}}`,
  `{{int lo hi}}`, `{{worker}}`, `{{other_worker}}`, `{{worker_N}}`, `{{control_plane}}`), setup steps
  (`node` control-plane|worker|worker-N|workers|all-nodes; `run`; `timeout`; `record`), brief, hints
  (cost), check (expect equals|contains|regex|exit|nonempty|empty|min/max; guard), solution,
  explain, solve (self-test only), cleanup, monitor ({title, service, namespace, port, path} or
  {title, url}, node). Scripts get `pp_backup FILE`, `pp_restore`, `pp_wait SECONDS CMD…` and
  `pp_tool NAME`; setup and solve stop at the first failure, checks and cleanup do not.
- Node requirements (apparmor, seccomp, vm) apply to the nodes a task runs on: every step's, check's
  and monitor's node, plus the worker its text names (`{{worker}}`, `{{worker_N}}`); the control
  plane counts only when nothing else does, or through all-nodes. `{{worker}}` is drawn from the
  workers that meet them. A node not probed yet meets none. An `addon:NAME` requirement needs the
  add-on ready. An unmet requirement makes `Supports` false with a reason the player can act on
  ("needs AppArmor on a worker: run the Kubeadm nodes as VMs", "needs the metrics-server add-on").
- Bank `addons:` (`pagerpanic.Addon`): name, manifest (relative to the bank file, read at load),
  images, namespace, ready (a script, run with `-eo pipefail`), requires (as a task's). Shipped:
  metrics-server v0.7.2 (`--kubelet-insecure-tls`), ingress-nginx controller-v1.15.1 (bare metal,
  NodePort 30080 http and 30443 https), falco 0.45.2 (modern eBPF, requires vm). Tickets never delete
  an add-on's namespace.
- Bank `tools:` (`pagerpanic.Tool`): name, version, https url and sha256 per arch (amd64, arm64),
  path inside the archive (`{{arch}}` replaced; none for a bare binary). Shipped: helm v3.16.4, trivy
  v0.76.2. `pp_tool NAME` installs the tool to `/usr/local/bin/NAME` on the node it runs on when
  missing: download, `sha256sum -c`, extract, install; a second call returns at once.
- Provision: token `randHex(16)` in Secrets; a redeploy keeps `httpPort`, `active` tickets and
  `save`; wait for every frame member Running (3 s poll); env `PORT=8097`, `PAGERPANIC_TOKEN`.
- Sync loop (`startPagerPanicSync`): every 2 s, or 500 ms when a game asked `soon`; for each running
  game `POST /api/dbcanvas/sync` with header `X-Pager-Panic-Token`, body `{stack{id, name, frame},
  nodes[{host, role, nodeId, container}], env{CNI (default calico), Version, ControlPlane, Workers, Nodes, Addons},
  bankHash (8 bytes hex of the public bank's sha256), bank?, bankErrors, clusterError, results,
  saved?}`; answer `{actions[{id, op, task, seed, instance}], ack, needBank, needSaved, save, active,
  soon}`. The bank and saved record go in a second call only when asked. The first kubeadm member is
  the control plane.
- Actions run in goroutines: `diagnose` (systems check: cluster nodes, nodes Ready, system pods,
  leftovers, node features, bank and add-on images pulled on every node, add-ons, scheduling and DNS
  on every worker, tools on the control plane; step states streamed). Node features: a probe per
  node prints `PPPROBE apparmor=0|1 seccomp=0|1`; a node is a VM when its id is a Lima one
  (`dbc-`). Add-ons, in order: the manifest is copied to `/var/lib/pagerpanic/addons/NAME.yaml` on
  the control plane (the folder created first), applied when `kubectl get -f` finds objects
  missing, then `ready` is retried for up to 6 minutes; a failed add-on is a warning, not a failed
  check, and its tasks are not offered. The facts (`Env.Nodes` per host: runtime, apparmor,
  seccomp; `Env.Addons`) are kept on the deployment and applied at every sync; `setup` (instantiate with the seed, record into `cfg.Active`
  before running anything, run steps with `set -e`, run `record` commands on the control plane,
  return the public view, worker and monitor); `check` (results, solved, monitor); `cleanup` (every
  cleanup step even after failures, then forget). Scripts run as `timeout -k 5 <secs> bash -c
  <script>` via `Exec` with `PP_INSTANCE=<id>`. Results are resent until acked; acked ids are kept 15
  min so a resent action is not rerun.
- Cleanup triggers: a ticket in `cfg.Active` the game does not list (and not in flight); no answer
  for 90 s with tickets out; node removal (`clearPagerPanic`, 4 min).
- Self-test: `POST …/pagerpanic/selftest` (optional `{"tasks": [...]}`) → 202; 409 when not running,
  tickets out, not linked, cluster not running, no bank or one already running; 400 for an unknown
  task. It first probes the nodes and installs the add-ons as the systems check does, and reports a
  note per add-on (`addons`). Per task: setup, checks must fail, solve, checks must pass, cleanup,
  cluster healthy;
  instance ids prefixed `selftest-`; while it runs the sync reports "a self-test is running" as a
  cluster error and leaves `selftest-` tickets alone. `GET` returns progress (404 if none).
- Game modes arcade, marathon (no pause, no hints, categories in turn), practice (one task); phases
  title/checking/ready/playing/paused/ending/over; high scores, medals and past shifts are kept by
  DBCanvas in `cfg.Save`.
- Inside DBCanvas the game page opens in a window and its terminals go through the Pager Panic bridge;
  outside DBCanvas the page offers `docker exec -it <container> bash`.

**Contracts** — `pagerPanicConfig{image, hostname, fqdn, httpPort, frame, frameLabel, bank,
active[{bank, instance}], save}`; secrets `{token}`; env `PAGERPANIC_BANKS`; game API `GET /healthz`,
`POST /api/dbcanvas/sync` (token-checked, 8 MiB body), `GET /api/state?since=`,
`GET /api/monitor?ticket=`, `POST /api/play`.

**Decisions**
- DBCanvas polls the game and the game sees only `Public()` views — because the page is open to any
  browser and must not reach the cluster or post results; the token stops a browser posting syncs.
- Active tickets are kept on the deployment — so a restarted DBCanvas can still put the cluster back.
- Bank images are pulled during the systems check — so a ticket timer never runs on a download.
- Kubeadm with 3+ nodes — so one worker can be taken down while another keeps running.
- Add-ons are installed by the systems check, never by a ticket — so a ticket's timer never runs on
  an install, and the add-on stays for every later ticket.
- Tools are pinned by checksum and installed by the script that needs them — so a cluster without
  the tool's tickets never downloads it.

**Pitfalls**
- A self-test and a shift on one cluster collide; the self-test refuses while tickets are out and
  the sync refuses play while a self-test runs.
- A setup that fails halfway must still be cleaned up; record the instance before any step.
- Action ids are unique per run of the game; finished ids are remembered for 15 min.
- A container node cannot stop a pod that shares the host's process namespace (`hostPID`): the
  sandbox stop times out and the namespace never goes. A task that needs one requires `vm`.
- Docker copies a file only into a folder that exists.

**Check** — app/internal/pagerpanic/bank_test.go `TestShippedBanksLoad`,
`TestInstantiateIsRepeatable`, `TestInstantiateRefusesCycles`,
`TestRenderRefusesGeneratorsOutsideVars`, `TestJudge`, `TestSupports`,
`TestValidateReportsEveryProblem`, `TestPublicHidesScriptsAndSolutions`, `TestMonitorPlanAndParse`,
`TestMonitorValidation`; app/internal/pagerpanic/addons_test.go (add-ons, tools, `pp_tool`, the
probe); app/pagerpanic_test.go; pagerpanic/internal/game/game_test.go; the self-test endpoint on a
live Kubeadm cluster, with container nodes and with VM nodes.

### Cluster Cadet

**Build**
- A Go image linked to exactly one Kubeadm frame: a Kubernetes course. A skill is concept cards, commands
  typed from memory and labs on the real cluster; passing its gate unlocks the next. Cards come back on a
  spaced schedule (`clustercadet/internal/engine/fsrs.go`).
- The app holds no credentials and keeps nothing on disk. DBCanvas polls it (clustercadet_sync.go):
  every 2 s it posts the cluster, the packs' hash, finished work and the saved progress to
  `/api/dbcanvas/sync`; the answer holds the work wanted next (`health`, `setup`, `check`, `reset`,
  `repair`, `world`, `actor`, `audit`, `cleanup`), the progress and events. A result is sent until the app
  acknowledges it.
- Packs (`clustercadet/packs/<pack>`: `pack.yaml`, `skills/`, `labs/`, `addons/`) are read by DBCanvas
  (app/internal/clustercadet) from `CLUSTERCADET_PACKS`, which the service points at the unpacked bundle,
  and re-read when a file changes. The app gets them without their scripts; DBCanvas runs the scripts as
  root on the nodes (setup 6 min, reset 8 min).
- Capabilities (clustercadet_caps.go): every node is probed in the background, the answer kept 10 min; one
  counts only when every node has it, plus `cni.calico` or `cni.cilium`. A skill the cluster cannot run is
  shown as locked with what it needs, and validation names those before the deploy.
- Repair in place (clustercadet_repair.go): Reset to base puts back the baseline kept on each node in
  `/root/.clustercadet/baseline`; Re-initialize runs `kubeadm reset`, then the same init, joins and pod
  network.
- Add-on downloads are cached in `<data>/assets/addons/<add-on>/<arch>/` (clustercadet_assets.go).
- Stories (clustercadet_story.go): a world planted in the cluster in stages, labs with its names, and an
  actor with a kubeconfig of its own.
- Self-test (clustercadet_selftest.go): plays every lab, or those named: setup, checks that must not all
  pass, the solve script, checks that must, reset.

**Contracts** — config `clusterCadetConfig{image, hostname, fqdn, httpPort, frame, frameLabel, profile,
active, baselineAt, world}`; progress in `<data>/clustercadet/<profile>`; CLI `dbcanvas cadet validate`,
`cadet new-lab`, `cadet selftest`; a pack states the `engine` it needs, and a newer one is refused.

**Decisions**
- Progress lives in the data folder — so the stack can be destroyed and deployed again at any time.
- What the cluster cannot run is never offered with a stand-in.
- It never creates, destroys or redeploys a stack or a cluster.

**Pitfalls** — labs change the cluster, some on purpose: give it a Kubeadm frame of its own. Active labs
are kept in the deployment, so a restart of DBCanvas can still reset them.

**Check** — app/internal/clustercadet (`TestRepositoryPacksLoad`, `TestBadPackIsRefused`,
`TestStoreSavesAtomicallyAndKeepsBackups`); clustercadet/internal/engine (`TestFullPathToMastery`,
`TestUnlockFollowsTheTrack`, …); `dbcanvas cadet validate`.

### Simulator images and modules

**Build**
- `images/apps.sh [name …]` builds `APPS=(stocksim perfsim pagerpanic clustercadet)` from
  each folder: stages `LICENSE` and `app/scripts/go-third-party-licenses.sh` into
  `<app>/.dbcanvas-build/` (removed after), runs `docker build --platform $PLATFORM -t
  dbcanvas-<app>:<release>-<arch>`, and tags the plain `dbcanvas-<app>:<release>` only when
  `PLATFORM` is the Docker host's platform.
- Make targets `stocksim-image`, `perfsim-image`, `pagerpanic-image`, `clustercadet-image`;
  `make images` runs them last. `scripts/registry.sh` uses the same `APPS`,
  pushes the per-arch tags and joins the plain tag into a multi-arch index (`docker buildx
  imagetools create`).
- At deploy `ensureImage` pulls a missing own image (`dbcanvas-*`, no `/`) from `IMAGE_REGISTRY`;
  the error names `make <name>-image`.
- Go Dockerfiles (stocksim, perfsim, pagerpanic, clustercadet): build stage
  `--platform=$BUILDPLATFORM golang:1.26-alpine`, `CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH
  go build -trimpath -ldflags="-s -w"`, `THIRD_PARTY_LICENSES.txt` generated; runtime
  `gcr.io/distroless/static-debian12`, binary `/<app>`, licences in `/usr/share/doc/<app>/`,
  `ENV PORT`, `ENTRYPOINT ["/<app>"]`; web assets embedded (`//go:embed web/static`).
- Each Go sim is its own module (`go 1.25.0`); CI builds them with the app's Go (`go-version-file:
  app/go.mod`). pagerpanic has no external dependencies. Pinned: stocksim mysql v1.10.0, pgx v5.10.0,
  go-redis v9.22.0, mongo-driver v1.17.9, coder/websocket v1.8.15; perfsim the same without
  websocket.
- CI job `sims`: for each Go sim `gofmt -l`, `go vet ./...`, `go test -count=1 ./...`.
- `extraImageCatalog` lists `stocksim`, not buildable from the UI (it needs a checkout).

**Decisions**
- One tag per sim, not per OS and not in versions.yaml — because each is a single binary with its
  frontend embedded.
- Cross-compile in a `$BUILDPLATFORM` stage — because Go needs no emulation for the other
  architecture.
- `--platform` on every build, and the plain tag only for the home platform — so this installation
  never runs an emulated sim beside native stacks.
- Licence files staged into the context — because each sim builds from its own folder and plain
  `docker build` has no named contexts.

**Pitfalls** — `APPS` in `images/apps.sh` and `scripts/registry.sh` must match; image tags must
match the `*Image` constants and `image_release`.

**Check** — `make stocksim-image` (and the other three); `TestRegistryAppsMatchBuild`,
`TestExtraImageCatalogAgreesWithTheScripts`.
