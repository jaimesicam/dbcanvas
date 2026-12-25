# The `dbcanvas` command

`dbcanvas` is the whole program: the web app, the deploy engine and the command line, in one
binary. This page covers every command. For the browser, start with
[Getting started](GETTING_STARTED.md); for settings, [Configuration](CONFIGURATION.md).

```text
dbcanvas                      open dbcanvas in the browser, signed in
dbcanvas open [--print]       the same; --print prints the one-time sign-in link instead
dbcanvas ls [--json]          list your stacks
dbcanvas export STACK [-o FILE]
dbcanvas up -f FILE [--platform amd64|arm64] [--dry-run] [--wait] [--timeout 1h] [--json]
dbcanvas up NAME --node SPEC... [--ttl 8h] [--label k=v]... [--data NODE=SCENARIO]...
            [--platform …] [--dry-run] [--wait] [--timeout 1h] [--json]
dbcanvas down STACK | --id ID remove a stack's containers, keep its design
dbcanvas rm STACK | --id ID   delete a stack and everything it deployed
dbcanvas exec STACK NODE [--user USER] [--timeout 10m] [-i] [--json] -- CMD [ARG...]
dbcanvas cp STACK NODE:/path ./file | dbcanvas cp STACK ./file NODE:/path
dbcanvas coreclient ls [STACK] [--json] | coreclient rm|rebuild STACK CLIENT [--drop-cache] [--json]
                              the hidden analysis clients Analyse builds for core dumps
dbcanvas token create NAME [--scope read|write|admin] [--days 30]
               [--own-stacks] [--label k=v]... [--max-ttl 8h] [--deny TYPE,...]
dbcanvas token ls | token rm ID
dbcanvas passwords STACK [NODE] [--all] [--json]
                              the accounts a stack's nodes and clusters have, and their passwords
dbcanvas passwords [NAME] [--json]
                              the settings new nodes get their passwords from, or one of them
dbcanvas kinds [KIND] [--json]
                              the compose kinds, their options and opt. fields
dbcanvas commands [--json]    every command with its arguments and flags
dbcanvas status [--json]      whether the service runs, and what keeps it up
dbcanvas stop                 stop the service
dbcanvas query STACK NODE [STATEMENT] [--db NAME] [--all-members] [--watch SECONDS]
               [--limit N] [--md] [--json]
                              run a statement as the Database Explorer does
dbcanvas check STACK NODE [NAME] [--db NAME] [--md] [--json]
                              one of its checks on a node, or the list of them
dbcanvas members STACK CLUSTER settings|state|users|schema [--db NAME] [--all] [--md] [--json]
                              what differs between the members of a cluster
dbcanvas notebook ls [--json] | notebook run FILE|NAME [--stack STACK] [-o FILE] [--timings]
               [--stack-file] [--json]
                              the Database Explorer's notebooks
dbcanvas datagen scenarios|jobs|run|fill|drop|import|forget …
                              generate data, one table or a whole scenario
dbcanvas queryrun presets|show|run …
                              run a Query Runner scenario
dbcanvas packets recipes|show|run|cleanup …
                              capture the traffic between nodes with a recipe
dbcanvas perfsim scenarios|show|check|run|status|stop|runs|export|report|compare …
                              drive a stack's Performance Sim
dbcanvas cadet validate|new-lab|selftest …
                              check Cluster Cadet's content packs
dbcanvas k8s ls STACK|CLUSTER [FRAME] [--problems] [-n NAMESPACE] [--json]
                              the objects of a Kubernetes cluster with their state
dbcanvas k8s watch STACK|CLUSTER [FRAME] [--since 10m] [--no-follow] [--events] [--all]
               [-n NAMESPACE] [--until ready|KIND/NAME] [--timeout 10m] [--json]
                              every change in it, as it happens
dbcanvas k8s why STACK|CLUSTER [FRAME] KIND/NAME [-n NAMESPACE] [--json]
                              why an object is not healthy
dbcanvas k8s record start STACK|CLUSTER [FRAME] [--for 8h] [--json]
dbcanvas k8s record stop|status STACK|CLUSTER [FRAME] [--json]
dbcanvas k8s record export STACK|CLUSTER [FRAME] [-o FILE] [--since 30m] [--name NAME] [--keep]
                              keep recording it, and take the recording away
dbcanvas operator ls [STACK] [--json]
                              the Kubernetes operators, and what the debugger can do with each
dbcanvas operator passes STACK|CLUSTER [FRAME] [--class changes|errors|quiet] [--controller NAME]
               [--object NAMESPACE/NAME] [--n 50] [--all] [--follow] [--json]
                              what the operator did, and why
dbcanvas operator trace STACK|CLUSTER [FRAME] [--for 30s] [--until change|error|n=5] [--object …]
               [--controller NAME] [--groups A,B] [--full] [--keep] [--take] [--json]
                              the same, read inside the operator as it happens
dbcanvas operator snapshot STACK|CLUSTER [FRAME] [--stacks] [--keep] [--json]
                              what it waits for
dbcanvas operator recipes STACK|CLUSTER [FRAME] [--json]
dbcanvas operator run STACK|CLUSTER [FRAME] RECIPE [--set NAME=VALUE]... [--for 1m] [--until …]
               [--object …] [--controller NAME] [--full] [--keep] [--take] [--yes] [--json]
                              start from a question
dbcanvas operator do STACK|CLUSTER [FRAME] [ACTION] [--set NAME=VALUE]... [--list] [--dry-run]
               [--yes] [--json]
                              make it reconcile
dbcanvas operator make|unmake STACK|CLUSTER [FRAME] [--deployment NAME] [--yes] [--no-wait] [--timeout 20m] [--json]
                              run it under the debugger, and back
dbcanvas operator report STACK|CLUSTER [FRAME] [--pass ID|--stop N|--snapshot ID] [-o FILE] [--json]
dbcanvas operator markers STACK|CLUSTER [FRAME] [-o FILE|--import FILE] [--json]
dbcanvas opsummary read FILE|ID [--cluster NAME] [--problem N|ID] [--md|--json] [--fail-on SEVERITY]
                              what is wrong in a cluster-dump, and why
dbcanvas opsummary list [--json]
                              the captures that are kept
dbcanvas opsummary capture STACK|CLUSTER [FRAME] [-n NAMESPACE]... [--resource KIND]
            [--no-summaries] [--lines N] [--no-extra] [--command] [--no-wait] [--timeout 30m] [--json]
dbcanvas opsummary compare FILE|ID FILE|ID [--cluster NAME] [--md|--json] [--fail-on SEVERITY]
dbcanvas opsummary ask FILE|ID [--cluster NAME] [--problem N|ID] [-o FILE] [--json]
                              the request for whoever runs the cluster
dbcanvas opsummary copy FILE|ID [--cluster NAME] [-o FILE] [--json]
                              a stack file that builds a copy of it
dbcanvas opsummary still FILE|ID [STACK|CLUSTER [FRAME]] [--cluster NAME] [--script [-o FILE]]
            [--paste FILE] [--json] [--fail-on SEVERITY]
                              is each problem still there
dbcanvas opsummary report FILE|ID [FILE|ID] [--cluster NAME] [--format md|pdf|json] [-o FILE]
dbcanvas opsummary file FILE|ID [PATH[:LINE]] [--around 10] [--json]
dbcanvas selfupdate [--check | --yes] [--json]
                              update dbcanvas itself to the latest release
dbcanvas versions [update|reset]
dbcanvas doctor
dbcanvas network check
dbcanvas rotate-key
dbcanvas version
```

`STACK` is a stack's name or its ID, as `dbcanvas ls` shows them. `NODE` is a node's label
(`ps-01`) or its ID. `FRAME` is a Kubernetes cluster's label or its ID; leave it out when the
stack has one. `dbcanvas COMMAND --help` prints one command's arguments and flags, and does nothing
else.

## The service

The web app and the deploy engine run as a background service of your own user. There is
nothing to install or enable:

- Any command that needs the service starts it when it is not running, in the background,
  and returns the prompt at once. Only `status`, `stop`, `selfupdate`, `kinds`, `commands`, `versions`,
  `doctor`, `network check`, `rotate-key`, `version`, `cadet validate`, `cadet new-lab`,
  `opsummary` on a cluster-dump file and the help do without it.
- It stops by itself when no stack has containers and nothing has used it for 10 minutes
  (`DBCANVAS_IDLE_GRACE` changes the wait). A Kubernetes recording that is to go on, or a condition of
  Kubernetes States that waits, keeps it running too. A stack that is deployed keeps it running until
  the stack's TTL ends.
- `dbcanvas stop` stops it now. Stacks keep running; the next command starts it again.
- After a reboot it is not running until a command needs it. Containers come back with Docker;
  [VM nodes](VM_NODES.md) reach their stack network only while the service runs, and a VM that
  stopped without being asked to is started again when the service starts.
- When Docker does not answer, `dbcanvas` and `ls` say so on stderr and go on (stacks can still
  be designed), and the commands that act on containers (`up`, `down`, `rm`, `exec`, `cp`,
  `query`, `check`, `members`, `notebook run`, `datagen run`, `fill`, `drop`, `import`,
  `packets run`, `cleanup`, `queryrun run`, `perfsim check`, `run`, `stop`, `cadet selftest`,
  `coreclient rm`, `rebuild`, `k8s` and `operator` on a cluster of a stack) stop with how to
  start it. The
  service checks Docker every 15 seconds and says in the bell when it stops answering and when it is back.
- When the `dbcanvas` file is replaced by a newer build, the service switches to it once no
  deploy is running and no browser tab is open.

`dbcanvas status` says whether it runs, on which port, and what keeps it up (deployed
containers, a running deploy, open connections):

```console
$ dbcanvas status
dbcanvas 0.1.0 is running (pid 4242, since 2026-11-17T15:58:35Z) at http://127.0.0.1:8080/
Instance dbcanvas-testuser01, data in /home/testuser01/.dbcanvas
Docker runs on amd64; nodes default to amd64, Kubernetes nodes run on amd64
Kept up by: 3 node(s) with containers
```

When some of those nodes run as VMs, the line adds how many, for example `Kept up by: 3 node(s)
with containers; 1 of them VM(s), which reach their stack network only while dbcanvas runs`.

The service is reached on a socket only your user can open, `~/.dbcanvas/dbcanvas.sock` (or, for
a data folder whose path is too long for a socket, one in `/tmp/dbcanvas-<uid>/`; `dbcanvas
status` names it). Its log is `~/.dbcanvas/dbcanvas.log`.

## Signing in: `dbcanvas` and `dbcanvas open`

`dbcanvas` (or `dbcanvas open`) opens your browser on DBCanvas, signed in. It does this with a
one-time start link that works once, within 3 minutes, and sets a session cookie in that
browser.

On a server with no browser (Linux with no display, or any SSH session), `dbcanvas` opens
nothing: it prints the SSH tunnel to make from your own computer, with this machine's port, and
the link to open there. `dbcanvas open --print` prints just a new link, the 127.0.0.1 one first:

```sh
# on your laptop: the same port number on both ends
ssh -N -L 8080:127.0.0.1:8080 testuser01@lab-host.example.com
# on lab-host
dbcanvas open --print
# open the printed link on the laptop, within 3 minutes
```

DBCanvas answers only on `127.0.0.1:<its port>`, so forward the same port number: a tunnel to
another local port is refused. When you reach it through a tunnel or reverse proxy of your own
instead, set `publicUrl` in `~/.dbcanvas/config.yaml`; the link is then printed on that address
too.

The port listens on 127.0.0.1 only and answers nothing without a credential. See
[Security](SECURITY.md).

## Stacks

### `dbcanvas ls`

```console
$ dbcanvas ls
ID  NAME      STATE    NODES  TTL  EXPIRES
1   pxc-lab   running  5/5    8h   2026-11-18T02:15:16Z
```

STATE is what the stack's nodes are doing: `not deployed`, `deploying`, `configuring` (every node is
up, but one is not finished, such as an operator still building its database), `running`, `failed`
(a node failed), `partial` (some nodes are stopped), `stopped` or `expired`. NODES is how many run,
how many failed, and how many run with a warning: a part of their set-up, such as the sign-in
through Keycloak, was skipped.

### `dbcanvas export STACK [-o FILE]`

Writes the stack as a stack file to standard output, or to `FILE`. The file carries the whole
canvas design, so applying it again gives the same stack.

### `dbcanvas up`

Creates a stack, or updates it when a stack of that name exists, then deploys it. The stack
comes from a [stack file](#stack-files) (`-f FILE`, or `-f -` for standard input), or from
[compose entries](#compose-entries) on the command line:

```sh
dbcanvas up pxc-lab --node 'pxc:3,version=8.4,monitor' --node pmm --ttl 8h --label team=qa --wait
```

which is the same as a stack file with that `name`, `ttl`, `labels` and `nodes` list. Without
`--ttl` or `--label`, a stack that exists keeps its own.

| Flag | |
| --- | --- |
| `--dry-run` | Show what would be added, changed and removed, and change nothing. |
| `--wait` | Wait until every node is running, or one fails. The exit status is non-zero on a failure. A part of a node's set-up that was skipped is printed as a warning, with how to finish it. |
| `--timeout 1h` | How long `--wait` waits. |
| `--platform amd64\|arm64` | The architecture of the database nodes that do not choose their own. Overrides the file's `platform:`. |
| `--node SPEC` | A compose entry, repeatable. With `NAME`, instead of `-f`. |
| `--ttl 8h` | The stack's lifetime: any whole number of minutes from `30m` to `30d`, such as `6h`, `90m`, `3d` or `2w`. With `NAME`. |
| `--label k=v` | A label on the stack, repeatable. With `NAME`. |
| `--data NODE=SCENARIO` | Load a [Data Generator](DATA_GENERATOR.md#scenarios) scenario onto a node once it is up, such as `ps-01=library:scale=5,seed=42` (options `scale`, `seed`, `db`, `asOf`, `enumTypes`). Repeatable; with `NAME`, like a file's `data:`. `up` then waits for the nodes and the data. |
| `--json` | Print the plan, whether the deploy started, and with `--wait` each node's final state and error, as one JSON object. |

Without `--wait`, `up` returns once the deploy has started; `dbcanvas ls` and the browser show
its progress. With data to load (`--data`, or a file's `data:`) it always waits: it deploys,
waits for the nodes, then creates each data set, prints its rows and checks, and exits non-zero
when one did not load in full. Each scenario name is checked before anything is deployed.

```sh
dbcanvas up shop-lab --node 'ps,version=8.4' --node pg --data ps-01=ecommerce --data 'pg-01=ecommerce:scale=2,seed=7' --ttl 4h
```

```console
$ dbcanvas up -f pxc-lab.yaml --dry-run
Would create pxc-lab
  + node  intranet-01 (arm64)
  + node  pxc-01 (arm64)
  + node  pxc-02 (arm64)
  + node  pxc-03 (arm64)
  + node  pmm-01 (arm64)
  + frame pxc-cluster-01 (arm64)
```

Applying a file to a stack that exists is declarative: the stack's design becomes the file's,
a node no longer in it loses its container, and the deploy builds what is not running. A
running node whose settings changed keeps running as it is, and the plan says so.

### `dbcanvas down STACK` and `dbcanvas rm STACK`

`down` removes the stack's containers and networks and keeps its design, to deploy again
later. `rm` removes everything, the design included.

`STACK` is matched as a name first, then as an ID, so a stack called `12` wins over the stack
whose ID is 12. A script that recorded a stack's ID (from `dbcanvas ls --json` or
`dbcanvas up --json`) passes `--id ID` instead of `STACK`: it matches the ID alone and never a
name.

```console
$ dbcanvas rm --id 12
Deleted lab and everything it deployed.
```

## Working on nodes

### `dbcanvas exec STACK NODE -- CMD [ARG...]`

Runs one command in a node, without a terminal, and returns when it ends. The command's
standard output and standard error are dbcanvas's, and dbcanvas exits with the command's exit
status, so it works in scripts like a local command:

```console
$ dbcanvas exec pxc-lab pxc-01 -- mysql -N -e 'select @@version'
8.4.6-6.1
$ dbcanvas exec pxc-lab pxc-01 -- test -f /var/lib/mysql/auto.cnf; echo $?
0
```

The command runs as the node's default user (root on every node image) in a login shell, so
`PATH` is the one the node's console has. The arguments are passed as they are, with no shell in
between: write `-- sh -c '…'` for pipes and redirections. Without `--`, everything after `NODE`
is the command, and dbcanvas's own flags must come before `STACK`.

| Flag | |
| --- | --- |
| `--user USER` | Run as this user. |
| `--timeout 10m` | Stop the command after this long, at most `1h`. A stopped command exits with 124. |
| `-i` | Pass standard input to the command, up to 16 MiB: `dbcanvas exec -i lab ps-01 -- mysql < dump.sql`. |
| `--json` | Print `exitCode`, `stdout`, `stderr`, `timedOut` and `durationMs` as one object instead (binary output comes base64-encoded in `stdoutBase64`). The exit status is still the command's. |

Output is limited in size; for a large result, write it to a file on the node and copy it with
`dbcanvas cp`.

### `dbcanvas cp`

Copies one regular file between this machine and a node:

```sh
dbcanvas cp pxc-lab pxc-01:/etc/my.cnf ./my.cnf       # from the node
dbcanvas cp pxc-lab ./my.cnf pxc-01:/etc/my.cnf       # to the node
dbcanvas cp pxc-lab ./dump.sql pxc-01:/root/          # into a directory, keeping the name
```

The node side is written `NODE:/absolute/path`. Copying to a node, the destination is a file
name, or a directory that exists (with or without a trailing `/`). Copying from a node into a
local directory keeps the file's name. Directories are not copied: archive one on the node with
`dbcanvas exec … -- tar czf /tmp/x.tgz …` and copy the archive. The browser's file manager copies
directories and between nodes.

### `dbcanvas coreclient`

**Analyse** on the [Core dump](CORE_DUMP.md#the-analysis-client) page builds a hidden analysis
client for a core's build. `coreclient ls [STACK]` lists them with their state, memory limit,
cores and build step. `coreclient rm STACK CLIENT` removes one, and Analyse builds it again; `coreclient rebuild
STACK CLIENT` removes it and builds a new one at once. `CLIENT` is its `coreclient-…` id.
`--drop-cache` also deletes the packages downloaded for its build. Both are refused while readers
run on its cores.

## Databases and tools

### `dbcanvas query`, `check` and `members`

The [Database Explorer](DATABASE_EXPLORER.md#command-line) from a terminal. `query` runs a
statement (SQL, a Valkey command or MongoDB shell text) on a node, read from standard input when
none is given; `check` runs one of its checks, or lists them without a `NAME`; `members`
compares the settings, state, accounts or tables of a cluster's members.

```sh
dbcanvas query pxc-lab pxc-01 "SHOW STATUS LIKE 'wsrep_cluster%'" --all-members
dbcanvas check pxc-lab pxc-01
dbcanvas members pxc-lab pxc-cluster-01 settings --all
```

| Flag | |
| --- | --- |
| `--db NAME` | The database to run in or look at (`members`: with `schema`). |
| `--all-members` | `query`: run it on every member of the node's cluster at the same time. Reads only. |
| `--watch SECONDS` | `query`: run it again every so many seconds until Ctrl-C, with each number's change per second. |
| `--limit N` | `query`: at most this many rows (500). |
| `--all` | `members`: also what is the same everywhere. |
| `--md`, `--json` | Markdown tables, or JSON, instead of text. |

### `dbcanvas notebook`

`notebook ls` lists your Database Explorer notebooks. `notebook run FILE|NAME` runs one and
prints it with its results as Markdown; one that ships takes `--stack`.

| Flag | |
| --- | --- |
| `--stack STACK` | Run it on this stack: each connection's stand-in is found by node, name, then kind. |
| `-o FILE` | Write to a file: `.md`, `.html`, or `.json` for the notebook itself. |
| `--timings` | Include when and how long each cell ran. |
| `--stack-file` | Add the stack file that makes the lab again. |
| `--json` | Print JSON instead of text. |

### `dbcanvas datagen`, `queryrun` and `packets`

Each is described with its page:

- `datagen` fills a table, or creates a scenario's database and fills it: see
  [Data Generator](DATA_GENERATOR.md#command-line).
- `queryrun` runs a preset or a scenario file and prints its report: see
  [Query Runner](QUERY_RUNNER.md#from-the-command-line).
- `packets` captures a recipe's path between two nodes and checks what it expects to see: see
  [Packets](PACKETS.md#command-line).

## Kubernetes clusters: `dbcanvas k8s`

[Kubernetes States](KUBERNETES_STATES.md) from a terminal: the same board, the same record of
changes and the same reasons as the page. These commands only read the cluster. They take the clusters of
your stacks, K3D and Kubeadm; name the frame when a stack has several. A cluster that was added by
kubeconfig stands in the same place by its name or as `kc:3`: `dbcanvas k8s ls kc:3 --problems`. Where a
stack has the same name, the stack is meant.

A state is `healthy`, `changing` (on its way somewhere, or short of what it wants), `broken` or
`finished`: the page's green, amber, red and grey.

### `dbcanvas k8s ls STACK|CLUSTER [FRAME]`

Lists every object with its state, age, node and what it says of itself, and under the table what
is in progress (a rolling update, a drain, a backup). `--problems` keeps only what is broken or
changing, `-n` one namespace. `--json` prints the board as `GET /api/k8sstates/board` gives it, with
the same objects left out.

```sh
dbcanvas k8s ls pxc-op --problems
```

### `dbcanvas k8s watch STACK|CLUSTER [FRAME]`

Prints a line for every change until Ctrl-C: the time, the object, each value that changed with
what it was, and who changed it.

```console
$ dbcanvas k8s watch pxc-op --since 10m
Watching pxc-op · k3d-01. Ctrl-C ends.
13:02:11  Node node-c                               Cordoned yes (new)  by kubectl-cordon
13:02:12  Pod pxc/cluster1-pxc-2                    deleted
13:02:14  Pod pxc/cluster1-pxc-2                    appeared, changing  by kube-controller-manager
13:02:14  StatefulSet pxc/cluster1-pxc              Ready 2/3 (was 3/3), now changing  by kube-controller-manager
```

Changes go to standard output; everything about the watching itself (which cluster, a cluster that
does not answer, a connection that was made again) goes to standard error. A stretch nobody
watched is a line of its own, `not watched until 13:41:10`, followed by what had changed by then.

| Flag | |
| --- | --- |
| `--since 10m` | Begin with the last while of the recording. The command says when the recording starts later than that. |
| `--no-follow` | Print what is recorded, all of it or `--since`, and end. |
| `--events` | Kubernetes events too. |
| `--all` | Also the retries and counters that are left out otherwise. |
| `-n NAMESPACE` | Only this namespace (so not the nodes, which are in none). |
| `--until ready` | End with exit status 0 once nothing is broken or changing, and has stayed so for 5 seconds. A pod that restarted and is ready again counts as ready. With `-n`, in that namespace. `--until KIND/NAME` waits for one object to be healthy or finished. |
| `--timeout 10m` | How long `--until` waits. Then it lists what is still not ready and exits with 3. Without it, there is no limit. |
| `--json` | Each change as one line of JSON, an entry of `GET /api/k8sstates/entries`. |

```sh
# wait for the cluster to be ready again, in a script
dbcanvas k8s watch pxc-op --until pxc/cluster1 --timeout 15m || dbcanvas k8s why pxc-op pxc/cluster1
```

### `dbcanvas k8s why STACK|CLUSTER [FRAME] KIND/NAME`

Says why an object is not healthy in a sentence, the facts that rests on with where each was
read, what would change it, the messages it was read from and which log to read next. `KIND` is
written as for `kubectl`: `pod`, `pods` and `po` are the same, and so are `pvc`, `sts`, `svc`,
`pxc`, `psmdb`. `-n` chooses the namespace when the name is in several.

```sh
dbcanvas k8s why pxc-op pod/cluster1-pxc-2
```

### `dbcanvas k8s record start|stop|status|export STACK|CLUSTER [FRAME]`

A cluster's changes are recorded while somebody has it open, on the page or with `k8s watch`,
and for 10 minutes after. `record start` keeps that going with nobody watching, for 2 hours or
`--for` (1 minute to 48 hours); `record stop` ends it, and `record status` says until when it runs,
what the recording holds and which recordings of this cluster were kept. A recording holds
the last 2 hours (or as long as `--for` asked for) and at most 50 MiB.

`record export` writes the recording as a file that Kubernetes States opens on this or any other
DBCanvas. `--since 30m` takes only the last while, `-o` names the file (`-` for standard
output), `--name` names the recording, and `--keep` also keeps it here. Secret values are not in it.

```sh
dbcanvas k8s record start pxc-op --for 8h
./run-the-test.sh
dbcanvas k8s record export pxc-op --name 'node drain' -o drain.k8srec.tar.gz
dbcanvas k8s record stop pxc-op
```

## Kubernetes operators: `dbcanvas operator`

The [Operator Debugger](OPERATOR_DEBUGGER.md) from a terminal. A **pass** is one run of a controller's
`Reconcile` for one object. `ls`, `passes` and `recipes` only look. The other commands use the session that
the page shows too, so a script and a person never hold the operator at the same time. Name the frame when a
stack has several clusters.

### `dbcanvas operator ls` and `passes`

`ls` lists the operators with their version, and whether each can only be watched or also be traced.
`passes` prints the last passes: when, over what, how long, what each did, and why it ran. *(inferred)* marks
a reason that was worked out from what changed just before.

```sh
dbcanvas operator ls
dbcanvas operator passes pxc-op --class errors
dbcanvas operator passes pxc-op --follow
```

`--follow` prints each pass on a line as it is seen, until Ctrl-C.

### `dbcanvas operator trace STACK|CLUSTER [FRAME]`

Attaches the debugger, reads each pass by markers, and prints it when it ends. When it is done, or you press
Ctrl-C, it puts the session back as it was and says how long the markers paused the operator.

```console
$ dbcanvas operator trace pxc-op --until change
Tracing the operator of pxc-op · k3d-01 for 30 s. Ctrl-C ends.
13:43:55  default/cluster1    412 ms  No change
13:43:56  default/cluster1    1.9 s   Updated StatefulSet cluster1-pxc  because ConfigMap cluster1-pxc changed
The markers paused the operator for 3.1 ms in total (0.12 % of the time).
```

| Flag | |
| --- | --- |
| `--for 30s` | How long. `0` is until Ctrl-C. |
| `--until` | End with exit status 0 at the first pass that changed something (`change`), at the first that failed (`error`), or after a number of passes (`n=5`). When `--for` runs out first, the exit status is 3. |
| `--object`, `--controller` | Only these passes. |
| `--groups api,db` | What to read: `step`, `api`, `reads`, `db`, `exec`. |
| `--full` | Each pass with its steps, its calls and what they changed. |
| `--keep` | Keep each printed pass for good. |
| `--take` | Take over from somebody who is driving the session on the page. Without it the command stops and names them. |
| `--json` | Each pass as one line of JSON. |

It does not start while the operator is stopped in the debugger, nor on a release build; `operator make`
changes that.

### `dbcanvas operator snapshot STACK|CLUSTER [FRAME]`

Pauses the operator for a moment and says what each part of it waits for. `--stacks` adds the stacks.

### `dbcanvas operator recipes` and `run`

`recipes` lists the questions with a recipe. `run` sets its markers, makes its change, prints the passes that
follow for `--for`, says what was seen against what was expected, and takes the markers off again. It asks
before it changes the cluster, unless there is `--yes`. When a recipe stops the operator, the stop is printed
and kept and the operator runs on at once. What was seen does not change the exit status.

```sh
dbcanvas operator run pxc-op restarted --until change --full
```

### `dbcanvas operator do STACK|CLUSTER [FRAME] [ACTION]`

Makes the operator reconcile. Without ACTION it lists what can be done and which values each takes. It shows
the `kubectl` lines and asks; `--dry-run` stops there and `--yes` does not ask.

```sh
dbcanvas operator do pxc-op size --set size=5 --dry-run
dbcanvas operator do pxc-op force --yes
```

### `dbcanvas operator make` and `unmake`

`make` builds the running release with debug information and restarts the operator under the debugger;
`unmake` puts the release build back. Both restart the operator's pod and leave the databases alone. They wait
until it is done, or return at once with `--no-wait`. Where a cluster runs several operators, `--deployment`
says which.

### `dbcanvas operator report` and `markers`

`report` prints the session as Markdown, or one pass, stop or snapshot of it. Secrets are masked. `markers`
prints the session's markers as YAML, and `--import FILE` adds them to another session.

```sh
dbcanvas operator report pxc-op --pass "$(dbcanvas operator passes pxc-op --class errors --json | jq -r '.passes[0].id')" -o pass.md
```

## Operator Summary: `dbcanvas opsummary`

[Operator Summary](OPERATOR_SUMMARY.md) from a terminal: what is wrong in a cluster-dump of
pt-k8s-debug-collector, from cause to consequence, and what to do.

A capture is named in one of two ways:

- **`FILE`**, an archive on this computer. It is read by the command itself: the service is not started,
  nothing is kept, and nothing leaves the computer. Marks, known captures and running clusters are not
  consulted.
- **`ID`**, a capture DBCanvas keeps, as `dbcanvas opsummary list` shows it: `12` or `dump:12`. For a file that
  is called `12`, write `./12`.

When a capture holds several database clusters, `--cluster` picks one by its name, or as `namespace/name`.
Everything printed has Secrets by name only and passwords masked. Times are UTC.

### `dbcanvas opsummary read FILE|ID`

Prints the account, the seven checks, each problem with its chain and the place it was read from, and the
findings no problem explains. `--problem 1` prints one problem whole, with its excerpts, what else would look
like it and what would settle it. `--md` prints the [case note](OPERATOR_SUMMARY.md#take-it-away), and
`--json` [the problem model](OPERATOR_SUMMARY.md#the-json).

```sh
dbcanvas opsummary read cluster-dump.tar.gz
dbcanvas opsummary read cluster-dump.tar.gz --problem 1
dbcanvas opsummary read 12 --cluster pxc/cluster1 --md > note.md
```

`--fail-on critical` ends with exit status 3 when a problem is critical, `--fail-on warning` when one is a
warning or worse. A problem that was marked as expected does not count. The output is printed either way.

```sh
# in a pipeline: stop when the lab cluster is not well
id=$(dbcanvas opsummary capture pxc-op --json | jq .dump)
dbcanvas opsummary read "$id" --fail-on critical --md > note.md || cat note.md
```

### `dbcanvas opsummary list` and `capture STACK|CLUSTER [FRAME]`

`list` shows the kept captures with their ids. `capture` takes one of a cluster of a stack, or of a cluster
that was added by its kubeconfig, waits for it and prints its id. `-n` keeps one namespace (repeat it for
more), `--no-summaries` leaves out the summary of each database, `--lines` shortens the containers' logs.
`--command` prints the collector's command line instead, to run it elsewhere. With `--timeout` passed it
gives up with exit status 3, and the capture goes on; so it does after Ctrl-C (130).

### `dbcanvas opsummary compare FILE|ID FILE|ID`

Which problems are new, still there and gone, and what changed. The order does not matter: the earlier
capture is "before". One can be a file and the other a kept capture. `--fail-on` looks at the new problems only.

### `dbcanvas opsummary ask FILE|ID`

One message to send to whoever runs the cluster: what the capture lacks, why it matters and the commands that
get it. With `--problem`, only what that problem needs.

### `dbcanvas opsummary copy FILE|ID`

Prints a [stack file](#stack-files) that builds a copy of the captured cluster on K3D. What differs from the original
goes to standard error, so the file can be redirected.

```sh
dbcanvas opsummary copy cluster-dump.tar.gz -o copy.yaml
dbcanvas up -f copy.yaml --wait
```

### `dbcanvas opsummary still FILE|ID [STACK|CLUSTER [FRAME]]`

Asks whether each problem is still true. A kept capture is asked on a running cluster, with commands that only
read; without a cluster, the capture's own is looked for. For a cluster DBCanvas cannot reach, `--script`
prints a script to run there and `--paste` reads what it printed; both work on a file too. `--fail-on` counts
the problems that are still true or have changed.

```sh
dbcanvas opsummary still 12
dbcanvas opsummary still cluster-dump.tar.gz --script -o still-true.sh
dbcanvas opsummary still cluster-dump.tar.gz --paste output.txt
```

### `dbcanvas opsummary report FILE|ID [FILE|ID]`

The [report](OPERATOR_SUMMARY.md#take-it-away): the note with its excerpts, the checks, the database, backups,
certificates and the timeline as a table. With two captures, their comparison. The form follows the ending of
`-o` (`.md`, `.pdf`, `.json`) or `--format`. A PDF needs `-o`; `-o -` writes it to standard output.

```sh
dbcanvas opsummary report cluster-dump.tar.gz -o case.pdf
```

### `dbcanvas opsummary file FILE|ID [PATH[:LINE]]`

Prints a file of the capture, or the lines around a place that `read` cites. Without a path, or with a folder
or a pattern, it lists the files.

```sh
dbcanvas opsummary file cluster-dump.tar.gz pxc/pods.yaml:2340
dbcanvas opsummary file cluster-dump.tar.gz 'pxc/*.yaml'
```

## Scripting

- `--json` on most commands (`ls`, `status`, `up`, `exec`, `query`, `k8s ls` and others; `dbcanvas
  commands` shows which) prints JSON instead of text, and on `k8s watch` one JSON object per line. `dbcanvas status
  --json` answers `{"running": false}` without starting the service.
- `dbcanvas kinds` lists the compose kinds with their options, what they need and their
  `opt.` and `member.` fields, from the binary itself; `--json` prints the same as
  `GET /api/stacks/compose/kinds`. `dbcanvas kinds KIND` prints one kind, with what each field
  does.
- `dbcanvas commands --json` lists every command, its arguments, its flags (name, kind, default)
  and whether it starts the service. It is built from the same table as the help and the flag
  parsing, so it is exactly what this build accepts.
- The exit status says what happened (below).

## Stack files

A stack file is YAML (JSON is read too):

```yaml
apiVersion: dbcanvas/v1
kind: Stack
name: pxc-lab
ttl: 8h
labels: {team: example}
platform: arm64        # optional: the database nodes' architecture
nodes:
  - pxc:3,version=8.4,os=el9,monitor
  - pmm
data:                  # optional: Data Generator scenarios to load once the nodes are up
  - pxc-01=library:scale=5,seed=42
```

| Key | |
| --- | --- |
| `name` | The stack's name. Required. |
| `ttl` | How long the stack lives: any whole number of minutes from `30m` to `30d`, such as `6h`, `90m`, `3d` or `2w`. Every stack expires; extending one never takes it further than 30 days from now. A new stack without one gets the default; an existing stack keeps its own. |
| `labels` | Key/value labels. An empty map clears them. |
| `platform` | `amd64` or `arm64` for every database node that does not choose its own architecture. |
| `nodes` | Compose entries, one per node or cluster (below). |
| `design` | The full canvas document, as `dbcanvas export` writes it. Give `nodes` or `design`, not both. |
| `data` | Data sets `dbcanvas up` loads once the nodes are up: `NODE=SCENARIO[:scale=N,seed=N,db=NAME,asOf=DATE]`, or a map with `node`, `scenario`, `scale`, `seed`, `db`, `asOf`. NODE is the node's label (`ps-01`). Applying the file from the browser ignores it: the Data Generator's Scenario tab does the same by hand. |

### Compose entries

A compose entry is a kind, an optional count, and options:

```yaml
nodes:
  - ps:1,version=8.0,os=el8,ldap
  - pxc:3,version=8.4,monitor
  - patroni:3,name=site-a
  - patroni:3,name=site-b,standbyOf=site-a
  - pmm
```

The same entry can be written as a map (`{kind: pxc, count: 3, version: "8.4"}`). The Intranet
node every stack needs is added for you. A short version such as `8.4` resolves to the newest
build of that line in the version catalogue, and `up --dry-run` shows what it resolved to.

`dbcanvas kinds` lists them all with their options. The kinds include `ps`, `pxc`, `ps-repl`, `mysql`, `mysql-repl`, `innodb`, `mariadb`,
`mariadb-galera`, `pg`, `pg-pgdg`, `patroni`, `pg-stream`, `repmgr`, `spock`, `psmdb`, `psmrs`,
`mdb`, `mdb-rs`, `valkey`, `valkey-cluster`, `valkey-sentinel`, `proxysql`, `haproxy`,
`pgbouncer`, `orchestrator`, `pmm`, `seaweedfs`, `keycloak`, `openbao`, `sambaad`, `vnc`, `k3d`,
`kubeadm`, `linuxclient`, `perfsim` and `mclusteradmin`.

A `pmm` entry serves HTTPS with a certificate from the Intranet CA by default (`pmm,cert` means
the same); `pmm,opt.generateCert=false` keeps PMM's own self-signed certificate. `up` on an
existing stack leaves a deployed PMM's certificate as it was built. A `keycloak` entry has the
same default, since an OIDC issuer has to be HTTPS; `keycloak,opt.generateCert=false` turns it off.

Any field the design catalogue lists can be set in a one-line entry too: `opt.FIELD=VALUE`
sets it on the node (or a cluster's frame), and `member.FIELD=VALUE` on every member of a
cluster. That is how a K3D cluster is composed, for example a Percona Operator for MySQL
cluster on two k3s nodes:

```sh
dbcanvas up k8s-lab --node 'k3d:2,opt.k3dOperator=pxc,opt.k3dOperatorVer=1.20.0' --ttl 8h --wait
dbcanvas exec k8s-lab k3d-1 -- kubectl get pods -A
```

A Kubeadm cluster (a control plane and up to three workers) and a Linux Client with its tools are
composed the same way:

```sh
dbcanvas up kube-lab --node 'kubeadm:3,opt.kubeadmCni=cilium' --node 'linuxclient,opt.lcKubectl=true,opt.lcHelm=true' --wait
```

`dbcanvas kinds` lists the fields each kind takes, as `opt.:` and, for a cluster, `member.:`.
`dbcanvas kinds KIND` describes them: each field's type, accepted values, default and what it
does. The install options of a server are set this way, for example Percona Server 9.7 with
innodump and binlogsum, or a Valkey Sentinel group with reval-summary on every member:

```sh
dbcanvas kinds ps
dbcanvas up lab --node 'ps,version=9.7,opt.installInnodump=true,opt.installBinlogsum=true' --wait
dbcanvas up cache --node 'valkey-sentinel:3,opt.installRevalSummary=true' --wait
```

These tools are installed after the server is running, so they can land shortly after `--wait`
returns.

Patroni and repmgr clusters take at least 3 members. A node or cluster with `runtime=vm` runs
as a virtual machine; see [Nodes that run as virtual machines](VM_NODES.md).

Kubeadm, All in One, the Stock Market Sim, Pager Panic, Cluster Cadet, Linux Client (core-dump
hosts included), Repository and Ceph are not built by compose: build them in the browser, on the canvas or from a template, then `dbcanvas export` the
stack and keep the file.

## Tokens: `dbcanvas token`

An API token lets a script, or another program of yours, use the HTTP API (see
[HTTP API](API.md)).

```console
$ dbcanvas token create nightly --scope write --days 30 --max-ttl 8h
Token 2, "nightly" (write scope), expires 2026-12-17T15:59:16Z.
Its secret is shown this once:

  dbc_…
```

| Flag | |
| --- | --- |
| `--scope read` | Every `GET`, and the requests that only compute something (validate, compare, preview). Not a node's terminal, the Operator Debugger or gdb, which need `write`. |
| `--scope write` | Everything the browser can do with stacks. The default. |
| `--scope admin` | Also system settings, image builds, the doctor, the audit log, a core dump's masked values, and clusters added by kubeconfig. No token can create tokens. |
| `--days 30` | Days until it expires, at most **Settings → API token lifetime**; `0` never expires. |
| `--own-stacks` | Reach only the stacks this token creates. |
| `--label k=v` | Reach only stacks with this label, which it puts on every stack it creates. Repeatable. |
| `--max-ttl 8h` | The longest a stack it creates may live. |
| `--deny TYPE,...` | Node types it may not deploy. |

`dbcanvas token ls` lists tokens (never their secrets), and `dbcanvas token rm ID` revokes
one. The **API** page in the browser does the same.

## Passwords: `dbcanvas passwords`

### The accounts of a stack

```console
$ dbcanvas passwords orders-lab
NODE            ACCOUNT  PASSWORD          USED FOR
pxc-cluster-01  root     sample-root-41    on the node only
                admin    sample-admin-27   administration
                app      sample-app-93     applications
pmm-01          admin    sample-pmm-35!    web sign-in

$ dbcanvas passwords orders-lab pmm-01
$ dbcanvas passwords --id 12 --all
```

It lists the accounts each node was deployed with, the same as **Passwords** on the
[stack page](STACKS.md#every-password-of-a-stack). `NODE` is a node, a cluster, or a database in a
Kubernetes cluster. The accounts of a Kubernetes cluster are read from its Secrets at that moment; a
cluster that cannot be read is named on stderr with why, and the exit status is 1.

Accounts that only DBCanvas or an operator uses, such as replication and monitoring, are counted
and left out; `--all` lists them. `--json` always holds every account, those with
`"internal": true`.

### The settings new nodes get theirs from

The accounts DBCanvas creates on nodes (database root and application users, PMM's admin,
the VNC desktop, Keycloak's sample users and so on) take their passwords from settings such
as `APP_PASSWORD` and `PMM_ADMIN_PASSWORD`. They are generated on the first run and kept
encrypted in the database.

```console
$ dbcanvas passwords
$ dbcanvas passwords PMM_ADMIN_PASSWORD
```

A value set under `env:` in `config.yaml` takes precedence over the generated one. A node keeps
the password it was deployed with. See [Configuration](CONFIGURATION.md#node-passwords).

PMM 3 requires an admin password of at least 12 characters, with upper and lower case, a digit
and a symbol. The generated `PMM_ADMIN_PASSWORD` already meets this requirement. When a value set in
`config.yaml` does not, the deploy adds the missing characters, and `dbcanvas passwords` marks
the setting with † and prints the password PMM 3 servers get.

A single argument that is one of these settings, with or without `_PASSWORD` and in any case, prints
that setting. For a stack with such a name (`vnc`), use `--id`.

## Cluster Cadet content: `dbcanvas cadet`

For whoever writes Cluster Cadet's content packs (`clustercadet/packs`; see
[Stacks](STACKS.md)). Packs are YAML: a `pack.yaml`, `skills/`, `labs/` and `addons/`.

```sh
dbcanvas cadet validate [DIR]                  # load the packs as DBCanvas does; exit 1 on a problem
dbcanvas cadet new-lab PACKDIR SKILL ID        # a lab file to fill in (--scope namespace|cluster|node)
dbcanvas cadet selftest STACK [LAB...]         # play labs on the stack's cluster, report each
```

`validate` with no folder checks the packs DBCanvas would load (`CLUSTERCADET_PACKS`, or the
bundled ones) and counts their modules, skills, levels, labs and add-ons. `selftest` plays
every lab named (all of them when none is): the preflight, the lab's setup, the checks (which
must not all pass yet), its `solve` script, the checks again (which must all pass), the reset
and the preflight again. It exits 1 when a lab fails, and refuses while a learner has a lab
on the cluster.

## Performance tests: `dbcanvas perfsim`

Drives a stack's Performance Sim node (see [Stacks](STACKS.md)) from a script. `SIM` is the
node's name or id, and can be left out when the stack has one sim.

```sh
dbcanvas perfsim scenarios                     # the built-in scenarios, and the values each needs
dbcanvas perfsim show NAME                     # one scenario's YAML, to read or to copy and change
dbcanvas perfsim check STACK [SIM] --scenario FILE|NAME [--set K=V ...]
dbcanvas perfsim run STACK [SIM] --scenario FILE|NAME [--set K=V ...] [--wait] [--json]
dbcanvas perfsim status STACK [SIM]            # the workload, the last seconds, the running scenario
dbcanvas perfsim stop STACK [SIM]              # stop the scenario and release every stressor
dbcanvas perfsim runs STACK [SIM]              # recorded runs, newest first, with their result
dbcanvas perfsim export STACK [SIM] RUN [-o FILE]
dbcanvas perfsim report STACK [SIM] RUN [--vs RUN] [-o FILE]   # an HTML page; --vs compares
dbcanvas perfsim compare STACK [SIM] A B [--json]              # B measured against A
```

`report` writes one run as a self-contained HTML page (charts with the stressors shaded,
impacts, expectations and events) that opens anywhere; with
`--vs` it compares the two, the `--vs` run as the reference. `compare` prints the same comparison
as a table: throughput, latency percentiles, errors by kind, lag, the same stressors side by side,
and notes on what makes the runs hard to compare (a different workload, version or length).
Runs are read from DBCanvas's data folder, so they can be compared after the stack is gone, as
long as a sim of the stack is running to draw them.

A scenario file is YAML (or JSON): its workload, objectives, steps, expectations and abort
conditions; `perfsim show` prints a built-in one as a starting point. `--set member=pg-01`
fills a `${member}` in it, and a value the scenario needs but was not given is an error before
anything starts. `run` returns once the scenario starts; with `--wait` it follows it to the
end, printing each step and expectation, and exits with how it ended:

| Status | |
| --- | --- |
| `0` | passed |
| `1` | failed: an expectation did not hold |
| `3` | aborted: an abort condition held |
| `4` | invalid: the run proves nothing (a stressor could not start, the baseline was unsteady) |
| `5` | stopped before the end |

## Maintenance

### `dbcanvas selfupdate`

Replaces this `dbcanvas` with the latest release from GitHub:

```console
$ dbcanvas selfupdate
dbcanvas 0.1.4 → 0.1.5

  0.1.5    The title of each thing that is new
  https://github.com/jaimesicam/dbcanvas/releases/tag/v0.1.5

It replaces /home/you/.local/bin/dbcanvas, and keeps this one as dbcanvas.previous.
The service is stopped, its database copied, and the service started again. Nodes keep running.
Update now? [y/N]
```

| Flag | |
| --- | --- |
| `--check` | Only say whether there is a newer release and what is new. |
| `--yes` | Do not ask. Needed where there is no terminal to ask on. |
| `--json` | Print the result as one object: `current`, `latest`, `available`, `notes`, `updated`, `rolledBack`, `signature`, `previousBinary`, `databaseBackup`, `serviceRestarted`, `error`. With `--check` or `--yes`. |

| Exit status | |
| --- | --- |
| `0` | Updated, or there is nothing newer. |
| `1` | Not updated; the reason is on standard error. Also when you answer no. |
| `2` | A usage error, or no terminal to ask on and no `--yes`. |
| `3` | `--check` found a newer release. |
| `130` | Stopped with Ctrl-C before anything was changed. |

What it does, in order:

1. Downloads the file for this computer into the folder the current one is in, and compares its
   SHA-256 with the release's `dbcanvas-checksums.txt`. A file that is not listed there is not used.
2. When `cosign` is on the `PATH`, checks that the checksums were signed by this repository's release
   workflow at that version's tag, and stops if they were not. Without `cosign` it says that the
   signature was not checked; see [Verifying a download](GETTING_STARTED.md#verifying-a-download).
3. Runs the new file once, to see that it works here and is the version it should be.
4. Stops the service if it runs, copies the database to `dbcanvas.db.before-<new version>` in the data
   folder, and swaps the binaries. The old one stays beside the new one as `dbcanvas.previous`
   (`dbcanvas.previous.exe` on Windows). Only the last of each is kept.
5. Starts the service again if it was running, and waits until it answers as the new version. If it
   does not, the previous binary and database are put back and the previous version is started.

Nodes keep running throughout. Browser tabs, shared sessions and commands that wait lose their
connection for a moment, and so does the link of [VM nodes](VM_NODES.md) to their stack network.

It changes nothing, and says why, when:

- a deploy is running: try again when it has finished;
- the binary was built from a checkout (it lies in the source tree, or has no version number): run
  `git pull` and `make dbcanvas` there;
- you cannot write to the folder the binary is in: move it to a folder of your own that is on your
  `PATH`. It never uses `sudo`;
- another `selfupdate` is replacing the same file.

Other instances that run from the same file, each with its own `DBCANVAS_DATA`, are listed and left
running. Each switches to the new version by itself once it has no deploy running and nothing connected;
their databases are not copied.

To go back to the previous version, run `dbcanvas stop`, rename `dbcanvas.previous` to `dbcanvas`,
delete `dbcanvas.db-wal` and `dbcanvas.db-shm` from the data folder if they are there, and copy
`dbcanvas.db.before-<version>` over `dbcanvas.db`. Changes made since the update are lost with that.
If you replaced the encryption key since (`dbcanvas rotate-key`), put the key from before back too.

On Windows a running program can be renamed but not replaced, so for an instant between two renames
there is no `dbcanvas.exe`. If the computer goes down exactly then, rename `dbcanvas.previous.exe` to
`dbcanvas.exe`.

### `dbcanvas versions [update|reset]`

DBCanvas offers the database versions its version catalogue lists, one catalogue per
architecture. The catalogue is built into the binary. `dbcanvas versions` shows which one is in
use; `dbcanvas versions update` downloads the newest from the project's repository into the data
folder, where it is read ahead of the built-in one; `dbcanvas versions reset` deletes the
download. Nothing is downloaded unless you run `update`. A running service uses an updated
catalogue from its next deploy.

### `dbcanvas doctor`

Checks Docker and access to its socket, the architecture, the base images, both catalogues,
the data folder's permissions and free space, the encryption key, the node passwords (a
warning for one set to a published example value), stack networks, k3d, the bundled files,
Lima for [VM nodes](VM_NODES.md) and the service, and says how to fix each problem:

```console
$ dbcanvas doctor
ok    docker             answers on /var/run/docker.sock
ok    architecture       Docker runs on amd64; nodes default to amd64, Kubernetes nodes run on amd64
ok    stack networks     the next stack gets 10.125.226.0/24 (dbcanvas network check shows why)
...
```

Lima appears under *vm nodes* (its version and the folder VMs are kept in, or a note that it is
missing, which is not a failure), QEMU under *vm qemu amd64* and *vm qemu arm64*, and on Linux
`/dev/kvm` under *kvm* (a warning when it is missing: VMs would then run under emulation).

It exits non-zero when a check fails.

### `dbcanvas network check`

Shows where the next stack network would go and every range ruled out: Docker's networks,
Docker's default address pools, this host's interfaces and routes, and the Kubernetes ranges.
It needs no running service. Run it on a shared host before deploying there, and set
`networkRange` in `config.yaml` if the default search space is not yours to use. See
[Configuration](CONFIGURATION.md#stack-networks).

### `dbcanvas rotate-key`

Re-encrypts the secrets in the database under a new key. It stops the service first; stacks
keep running, and the next command starts the service again. The old key is kept beside the new one as
`<key>.old`: back up the new key, then delete the old one.

### `dbcanvas version`

Prints the version.

## Exit status

| Status | |
| --- | --- |
| `0` | Success. |
| `1` | The command failed; the reason is on standard error. `doctor` exits 1 when a check fails, `query` when the database refuses the statement, `datagen run` and `fill` with `--wait` when the job did not end *done*, `queryrun run` and `packets run` when an expectation is not met, and `notebook run` when a cell failed. |
| `2` | A usage error: an unknown command or flag, missing arguments, or arguments a command does not take. `queryrun run`, `packets run` and `notebook run` also exit 2 when they could not run. |
| `3` | `up --wait` saw a node fail, or the deploy did not finish within `--timeout`; `perfsim run --wait`: the scenario was aborted; `k8s watch --until`: not ready within `--timeout`; `operator trace --until` and `operator run --until`: not reached within `--for`; `operator make` and `unmake`: not done within `--timeout`; `opsummary read`, `compare` and `still` with `--fail-on`: a problem that severe was found; `opsummary capture`: not finished within `--timeout`; `selfupdate --check`: there is a newer release. |
| `4`, `5` | `perfsim run --wait`: the scenario was invalid, or stopped. |
| `130` | `k8s watch --until`, `operator trace --until` or `operator run --until` was stopped with Ctrl-C before it was reached. Without `--until`, Ctrl-C ends it with `0`. Also `opsummary capture`, which then goes on without the command, and `selfupdate` before it changed anything. |
| any | `exec` exits with the command's own status (124 when `--timeout` stopped it). |
