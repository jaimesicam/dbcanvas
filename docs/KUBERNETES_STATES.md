# Kubernetes States

**Kubernetes States** is a board of every object in a Kubernetes cluster, kept open while something
happens: a failover, a rolling update, a backup, a node going away. It says which objects are broken,
why, what they wait for and what depends on them. It records every change, so the board can be shown
as it was at any moment.

![Kubernetes States, view Owners: a node is being drained, and the Why tab says why a pod of the PXC cluster has no node](screenshots/kubernetes-states.png)

The page only reads. It never scales, deletes, restarts or patches anything. Where something can be
done, it gives you the command or opens the page that does it (see [Hand-offs](#hand-offs)).

## Open it

- **Diagnose › Kubernetes › States** on the rail (`#diagnose/k8s`), then pick a source.
- **Watch Kubernetes states** on a K3D cluster's **server** node panel, or on a Kubeadm cluster's
  **control plane** panel.
- From a terminal, for the clusters of your stacks: see [Command line](#command-line).

## The colour rule

**A card's colour is what the object says of itself, and nothing else.** What DBCanvas works out (a
reason, a cause elsewhere, something stuck, a risk, a bar near its limit) stands beside the card as a
chip or a line and never changes a colour. Events explain a colour; they never set one.

| Colour | State | Examples |
| --- | --- | --- |
| **Red** | Broken | `Failed` pod · container in `CrashLoopBackOff` or `ImagePullBackOff` · container that ended with an error · `Lost` claim · node not ready · custom resource in `error` · workload with no ready replica |
| **Amber** | Changing, or short of its target | `Pending` · `ContainerCreating` · `Terminating` · ready 2/3 · restarts above 0 · cordoned node · LoadBalancer with no address yet · custom resource `initializing` |
| **Green** | Healthy | running, fully ready pod · 3/3 replicas · `Bound` claim · `state: ready` |
| **Grey** | Finished on purpose | `Succeeded` pod · completed Job · workload scaled to 0 |
| **Dashed grey** | Deleted | an object that is gone from the cluster |
| None | It has no state | ConfigMap, Secret, StorageClass, Role |

## Sources

| Source | What it is |
| --- | --- |
| **Running clusters** | Every running Kubernetes frame in your stacks: K3D, or Kubeadm once `kubeadm init` has run, nodes on VMs included. |
| **Clusters by kubeconfig** | Any other cluster this computer can reach. See below. |
| **Captures** | A `pt-k8s-debug-collector` cluster-dump taken by a cluster's **Diagnostics** tab. It remains after the cluster is gone. |
| **Uploaded captures** | A `cluster-dump.tar.gz` from your computer, from any cluster. |
| **Kept recordings** | A recording you kept, or one imported from another DBCanvas. See [Kept recordings](#kept-recordings). |

Every view works on every source, with what that source holds.

### A cluster by its kubeconfig

**Add a cluster** takes a kubeconfig, pasted, dropped or chosen as a file. DBCanvas connects with it
first and refuses it with the reason when that fails.

- Only the chosen context is stored, encrypted with the [database's key](CONFIGURATION.md#the-encryption-key).
  It is never shown or sent back.
- It needs a token or a client certificate inside it. One that signs in by running a program, or that
  points at certificate files, is refused. `kubectl config view --raw --flatten --minify` writes one with
  everything in it.
- The address must be `https`, or `http` on this machine.
- The access has to list objects across all namespaces. Kinds it may not list are named, and the board
  goes without them.
- DBCanvas only sends reads to such a cluster. It is never asked about its
  [databases](#database-roles), and captures, consoles and the other pages that need a stack are not
  offered for it.

In the source list you can rename a cluster, test the connection, give it a new kubeconfig or remove it.
Removing it forgets the kubeconfig and the running recording. Kept recordings stay. Only the owner, or a
token with the `admin` scope, can add or change these clusters.

### Captures and uploads

A capture is one moment: no changes, no replay, no history, and no CPU or memory readings. If the
collector could not read something, the board says how many things and quotes the first.

An upload is kept like a capture taken here, and [Operator Summary](OPERATOR_SUMMARY.md) lists the same ones. The
same file uploaded again is the same capture. How long captures are kept, and the trash a deleted one stays in
for a day, are set [there](OPERATOR_SUMMARY.md#how-long-captures-are-kept).

This page shows a capture as a board of objects. [Operator Summary](OPERATOR_SUMMARY.md) reads the same capture for
what is wrong with the database cluster: the cause, what followed from it, and what to do.

| In the capture | Where you see it |
| --- | --- |
| Every resource the collector saved, custom resources of any operator included | A card per object |
| Events | **State** and **Why** tabs, **Logs and events** |
| A log per container, or one per pod from older collectors | **Logs** tab, **Logs and events** |
| `mysqld-error.log`, `innobackup.*.log`, PostgreSQL and pgBackRest logs, `grastate.dat`, `gvwstate.dat`, `patronictl list`, the summaries | the pod's **Logs** tab |
| Anything else in the archive | **All files of this capture**, in the ⋯ menu |

## Watching and recording

The first person to open a running cluster starts one **watcher** for it, inside DBCanvas. Everybody
who opens it shares that watcher. It follows the cluster's API server, so a change is on the board within
about a second, objects that live for a second are seen, and a tab in the background misses nothing.

Every change is written to a **recording** as it happens. The **Recorder** strip under the board says how
much is recorded.

| | |
| --- | --- |
| Recording runs | while somebody has the cluster open, on the page or with `dbcanvas k8s watch`, and for 10 minutes after |
| It holds | the last 2 hours, and at most 50 MB. Past either limit the oldest part goes; what was there at the cut stays as the start. |
| **Keep recording** | goes on with nobody watching for 1, 2 or 8 hours, 1 day or 2 days, and keeps that much instead of 2 hours. The 50 MB limit stays. |
| A [condition](#tell-me-when) that waits | also keeps it going |

A recording is trimmed once it is a fifth over a limit, so it can be a little over for a while. DBCanvas
stays up while a recording is to go on. If you stop it, the time it was stopped is marked as not watched,
and the recording goes on when DBCanvas is next started. Destroying the stack deletes it. What you [kept](#kept-recordings) stays.

**When the cluster was not watched.** If the API server does not answer, the page says so and tries
again. If it still does not, a cluster of a stack is read with `kubectl` every 5 seconds instead, until the
API server is back, and the page says so. A stretch that was not watched is hatched on the strip and is a
row of its own in the changes: what is different after it happened at some time in between. When only one
kind of object could not be read, the row names that kind. A disk with no room leaves such a row too.
**Recording stopped** marks where the watcher ended.

**Who may do what.** Anybody who can read a cluster can follow it: a guest of a [shared
session](SHARED_SESSIONS.md), a token with the `read` scope. Keeping it recorded, watching more kinds and
asking the databases need a guest with control or a token with the `write` scope. The page says so when it
refuses. A session that hides secrets hides them here too.

### What is watched

- Nodes, Pods, StatefulSets, Deployments, ReplicaSets, DaemonSets, Jobs, CronJobs, claims and volumes,
  Services, disruption budgets, ConfigMaps, Secrets, StorageClasses, EndpointSlices, Ingresses,
  NetworkPolicies, autoscalers, Leases and Events.
- The custom resources of the operators from Percona, CloudNativePG, Crunchy and OpenEverest, of
  cert-manager, and VolumeSnapshots. An operator installed later is picked up within half a minute.
- **More kinds**, beside the kind chips, lists the cluster's other custom resources by API. Tick one to
  watch it. Everybody who has the cluster open sees it, and it stays on for that cluster.

## Views

| View | What it shows |
| --- | --- |
| **Owners** | A band per top-level owner (a custom resource, or a workload nobody owns) and a lane per workload under it. The page opens here. |
| **Kinds** | A column per kind, a card per object. Drag to pan, use the wheel to zoom. |
| **Nodes** | A column per node with its pods, and one for pods that are not placed. See [Bars and nodes](#bars-and-nodes). |
| **Table** | Every object as a row: sort by any column, filter from the column heads, export as CSV. |
| **Logs and events** | Logs, events and changes in one stream. See [Logs and events](#logs-and-events). |
| **Changes** | Every change that was recorded. See [Changes](#changes). |

A board with no owners to draw opens on Kinds.

**In Owners**, a lane is the workload, its pods in the order they are restarted, and its claims, Services
and budget beside them. Backups and their Jobs stand under their cluster, and an operator that manages
one cluster stands with it.

- Healthy pods of one workload that say the same **stack** into one card (`cluster1-pxc ×3`). Press it
  to see each. A pod that differs in anything, such as the writer, stands alone. Nothing stacks while a
  rolling update runs: pods are then marked **new revision**, **next to restart** and **to do**.
- The pods of a StatefulSet run from the highest number down; those of Percona Server for MySQL and of
  PostgreSQL from the lowest up, as their operators restart them. The operators of Percona and
  CloudNativePG restart the writer last, so it stands last.
- The cluster's own namespaces (`kube-system` and the like) fold into one line each, unless something in
  them is wrong. What belongs under no owner is counted at the end, a line per namespace and state. An
  amber or red object is never folded.
- Older finished backups and Jobs fold; the two newest stay.

**In Kinds**, a column of more than twelve cards folds its healthy ones into a line per namespace.

### What a card shows

| Kind | Card shows |
| --- | --- |
| Pod | phase, ready *n*/*m*, restarts, node, IP, and a row for each container that is not simply running |
| StatefulSet, Deployment | ready *n*/*m*, updated *n*/*m* during a rollout, available |
| Job, CronJob | active, succeeded, failed, start and finish · schedule, suspended or not, last run |
| Claim, volume | phase, capacity, storage class or reclaim policy, what it is bound to |
| Service, EndpointSlice | type, cluster IP, ports, LoadBalancer address · addresses that are ready |
| Node | Ready, any pressure, cordoned, kubelet version |
| Disruption budget | healthy *n*/*m*, disruptions allowed |
| ConfigMap, Secret | the number of keys and a Secret's type, never a key's name or value |
| Lease | who holds it, since when |
| Certificate, Issuer, VolumeSnapshot, Ingress, NetworkPolicy, autoscaler | what it reports, such as when a certificate expires or how many replicas an autoscaler wants |
| Custom resource | its status, such as `state: ready`, and any condition that is not True |

Inside a card, coloured rows come first.

A value that changed is lit for about twelve seconds with what it was, for example `Ready 2/3 (was 3/3)`.
With reduced motion set on your computer the highlight does not move. A deleted object stays where it was,
dashed and struck through, with the time it went. Remove it with the **✕** on its card, or **Dismiss *n*
deleted** for all.

### Because of, and affects

When an amber or red object depends on another one that is amber or red, its card says **because of** and
names it, for example `because of node-c`; press the chip to open it. The other card says **affects 3**.
A pod depends on its node, claims and volumes, a workload on its pods, a custom resource on its workloads,
a budget on the pods it covers. Two cases are left out on purpose: a cordoned node is not the reason for a
pod that already runs on it, and a claim that waits for its first pod is not the reason for that pod.

Select a card to dim everything not related to it. Point at one to light its relations and read two lines
about it.

## The query line

The line above the board says what is on it. Plain words match anywhere: name, kind, namespace, state and
values.

| Term | Matches |
| --- | --- |
| `namespace:pxc,default` | either namespace |
| `kind:pod` | a kind, in full or short: `po` `sts` `deploy` `ds` `rs` `cj` `no` `pvc` `pv` `svc` `pdb` `cm` `ep` `netpol` `sc` |
| `tone:bad` | `bad` `warn` `ok` `done` `gone`, or `broken` `changing` `healthy` `finished` `deleted` |
| `name:haproxy` | a name that holds the word, or the whole name with `*` |
| `node:agent-0` | what runs on the node, and the node. The end of its name is enough. |
| `owner:cluster1` | it and everything it owns, at any depth |
| `label:app=haproxy` | a label's value; `label:app` for any value |
| `restarts>3` `age>1d` `changed<10m` | numbers and times, in `s` `m` `h` `d` `w` |

A comma means "or", `*` stands for anything, a minus leaves out (`-kind:service`), and quotes keep words
together. A term that cannot be read is named under the line, and the rest still applies. The state chips,
the kind chips and the namespace picker write the same line, so they filter every view. The star saves a query for this cluster in your browser.

Kinds that are seldom the question (RBAC, ConfigMaps, Secrets, ReplicaSets, EndpointSlices, Leases,
certificates and the like) start **folded**. Press a kind chip to see only that kind, press another to add it,
and press it again or **All kinds** to let go. A folded kind is shown when it is asked for. Shift-click a
chip to fold its kind away or keep it on the board without asking for it.

## Inspect an object

Press a card to open it as a **pane**. Panes stand in a drawer over the board's right edge, so the board
does not move. Drag the drawer's handle to widen it, or fold it away with the button on it. An amber or
red object opens on **Why**, any other on **State**.

| Tab | Shows |
| --- | --- |
| **Why** | Why it is not healthy. See [Why](#why). |
| **State** | Every property with its colour and change note, CPU, memory and volume use over the recording (pods and nodes), and its five newest warnings. **All its events** opens the rest. |
| **Logs** | One container's log (pods only). |
| **YAML** | The object as YAML, with secret values masked. **follow** reads it again when the object changes. |
| **History** | Its own changes, its YAML at any of them, its restarts over time, and whether its controller has acted on the latest settings. Not on a capture. |
| **Related** | What it belongs to up to the root, what it owns, mounts and uses, what selects it, and its node. |

**Pin** a pane to keep it while you look at other cards. A pinned pane can move to a row under the board.
Any pane can open in a window of its own or fill the page. When you switch to another source the pins stay
with the one you left and come back with it.

The **⋯** on a card, or the right mouse button, opens its menu: show only what it owns, its logs and
events, add a note, copy a link, or hand it to another page.

When somebody else has the same cluster open, the header says who, and their initial stands on the card
they are looking at.

## Why

**Why** gives one sentence, the facts it rests on with where each was read, what would change it, and the
messages it was read from. For a container that fails, the end of its log is shown below.

| State | What it says |
| --- | --- |
| A pod no node takes | how many nodes each reason rules out, and per node what is in the way: cordoned, too little CPU or memory (asked against free), its volume is on another node, a rule that keeps pods apart, a taint |
| A pod that waits for its claim | the claim's own reason: no such class, no volume yet, it waits for its first pod |
| Being created for long | an image that is still pulled, a volume that does not attach or mount, a missing Secret or ConfigMap |
| An image that cannot be pulled | the image, what the registry answered, whether another pod runs the same one |
| A container that keeps crashing | how it ended (exit code, killed for memory, killed by a probe), restarts and the wait before the next try |
| Running, not ready | which probe fails and with what output |
| Deleting for long | the finalizers left, or the node that does not answer |
| A workload short of pods | which pods and their reasons, or a rollout that does not progress |
| A failed Job | the limit that was reached and the failing pod's reason |
| A custom resource that is not ready | its messages, which component is short, whether its operator runs, how old its status is |
| A node in trouble, or cordoned | its condition's message, the pods on it, those that left, and the budget that keeps a drain from ending |
| A Service with no endpoints | the label no pod has, or the pods that are not ready |
| A budget that allows nothing | which pods count, and what it holds up |
| A certificate, issuer, snapshot, autoscaler or Ingress | what it says failed, or what it names that does not exist |

The sentence is also a chip on the card. A green card can have one too, when its own status does not tell:
a Service that leads nowhere, a pod on a node that no longer answers, a custom resource that says ready
while its pods are not. A chip also says when something has **stood still** too long:

| What | After |
| --- | --- |
| A pod without a node, a claim without a volume | 5 minutes |
| A pod with a node whose containers do not run | 3 minutes |
| An object that is being deleted | 2 minutes past the time it was given to stop, or 5 minutes after it was asked |
| A workload short of pods, none of them changing | 10 minutes |
| A Job that has made no pod | 1 minute |
| A change of settings its operator has not taken in | 2 minutes |
| A custom resource that does not say ready although all its pods are | 5 minutes |
| A custom resource that is not ready and whose status is not written | 5 times its usual interval, between 2 and 10 minutes |

Reasons read the English messages of the scheduler, the kubelet and the registries, which differ between
versions. That is why the messages are always there to compare.

## Bars and nodes

Thin bars on a card show memory and CPU in use against the pod's limit, and how full its volume is. Memory
is measured for the container nearest its own limit, because a container is killed at its own. A bar turns
amber at 85 %.

The figures come from the metrics API and the nodes' kubelets, every 15 seconds. They are averages and
arrive a little late, so a bar does not prove or rule out a spike. Without metrics-server, use is read from
the kubelets alone, and the page says so. On K3D's local storage a volume is a directory on the node's
disk, so the bar is that disk's.

**Nodes** has a column per node: its state and size, a bar of what is in use or asked for against what it
can give (memory, CPU or volume), and its pods with their own bars. System pods are folded. Pods that no
node has taken stand in a column of their own. Select a pod for a table of the scheduler's tests on every
node, pass or fail with the figure, what would let it start, and whether the scheduler's own message
agrees.

Below the columns:

- **What this layout risks**: members that share a node, a node whose loss stops writes, a database near
  its memory limit and how fast it gets there, pods whose volumes tie them to one node, nodes whose pods
  the others could not take over, databases without a disruption budget. These are notes, not alarms.
- **Volumes**: every claim with its node, size and how full it is.

## Operations

Above the board, what is going on is said as one thing instead of a dozen changes: a card with how far it
is, what it waits for and its steps. Press its title to replay it from its start. One that has ended stays
as a line for 10 minutes; press it for its steps. With nothing in progress, the page says when the last
change was.

| Operation | Recognised by | It says |
| --- | --- | --- |
| Node drain | a node is cordoned, then pods are evicted from it | evicted, replaced, not placed, left, and the budget that holds up the rest |
| Rolling update, version change | a workload's pods are replaced for a new template or image | pods done, in progress and to do, in the controller's order; what the current one waits for; the reason (a new certificate, a configuration, new CPU or memory settings, an image from and to); whether the writes moved, and for how long they had nowhere to go |
| First start | a StatefulSet that never had all its pods | its pods, and what the current one waits for. What the operator settles meanwhile is not an update, and a writer that comes and goes is not a failover |
| Scale | the number of wanted pods changes | pods made or removed, claims bound |
| Backup, restore | a backup or restore resource, or a backup Job | its steps, what it waits for, how long earlier runs took |
| Failover | the pod that takes the writes changes, and no update, restore or stop is the cause | the old and the new one, and how long writes had nowhere to go |
| Restart loop | a container restarts again and again | restarts, how the last run ended, the wait before the next try; over once it has run for 10 minutes |
| Volume resize | a claim asks for more | claims that have grown, and what the others wait for |
| Certificate renewal | a TLS Secret is replaced | which pods have restarted since |

An operation is read from the order of changes. Until the change that defines it has been seen, its card
says **It looks like**: a node that is only cordoned, for example. What happens to the same pods after an
operation is over is not counted to it. The changes themselves are never hidden.

When a [Cluster Cadet](STACKS.md#application-simulators) lab or a Pager Panic ticket expects one of these on the cluster, the
board says whether it has been seen since the lab began.

### Tell me when

**Tell me when…** waits for one thing on a running cluster. It is in the toolbar, in a card's menu and, as a
bell, on an operation and on each property of the **State** tab:

- a property of an object reaches a value, leaves it, or changes at all;
- an object becomes healthy, or broken;
- an operation ends;
- a pod restarts: any, or those of a name or a namespace;
- an object of a kind appears or disappears.

When it happens you get a DBCanvas notification, and the recording gets a mark. It can also start a
capture for [Operator Summary](OPERATOR_SUMMARY.md), or end **Keep recording**. A condition is over once it has
come true, unless you ask for it **every time**; then it speaks at most once a minute.

The server waits, not the page: it goes on with nobody watching and after a restart of DBCanvas. An object
goes by its name, so a pod that is replaced still counts. You can have 50 conditions waiting on one cluster.

## Database roles

A database pod has a **role line**: primary, replica, member, arbiter, router, proxy, and how many of its
cluster are ready. The pod that takes the writes is marked **writes**. A role or a writer that moves is a
change like any other.

By default nothing is asked of the database. The role comes from what Kubernetes already holds:

| Cluster | Role from |
| --- | --- |
| CloudNativePG, Percona and Crunchy PostgreSQL | the operator's role label, or the cluster's status |
| Percona Server for MySQL | the operator's label for the primary |
| Percona Server for MongoDB | the custom resource's status |
| PXC | every member takes writes. The writer is the one the proxy sends them to, worked out from HAProxy's or ProxySQL's order. With no proxy, none is marked. |

A primary is marked as the writer only while the Service in front of it answers with it. On a capture,
roles also come from `grastate.dat`, `pt-mysql-summary`, `pg_gather` and `patronictl list`. Point at the
line to see where it was read.

**Ask the databases for their state**, above the board, is off until somebody ticks it for the cluster. Then
each member is asked one short question every 15 seconds, while somebody has the board open: its Galera
state, group replication role, `hello`, or `pg_is_in_recovery()` and how far it is behind. The proxy of a
PXC cluster is asked which member gets the writes. The line then gives the member's own answer and its age;
one older than 90 seconds is not used.

It runs through `kubectl exec` with the client and the account that are already in the container, so
DBCanvas reads no Secret for it. It works on clusters of your stacks only, and is off again once the watcher
has stopped. While it is on, a change of the cluster size the databases count is recorded too.

## Logs and events

**Logs and events** puts the logs of any containers, Kubernetes events and the recorded changes in one
stream, in time order. Opened from an object it starts with that object's logs, those of the pods beside
it and its operator's. **Add a source** takes any other container, or every pod of a workload.

| Control | What it does |
| --- | --- |
| Source chips | Switch a source off and on, or take it out. |
| Search | Lights the matches and steps through them, also in lines that are not loaded. `/…/` is a regular expression. **only matches** leaves out the rest. |
| All, warnings, errors | Lines of that level and worse. |
| **read JSON lines as text** | The message first and its fields after it. |
| **previous runs** | The run before the last restart, for each container that has one. |
| Events and changes | Of the chosen pods, of their namespaces, or of the whole cluster. |
| **Follow live** | Keeps up with what is written. |
| **Download** | What is loaded, or everything the sources have (up to 64 MB). |
| **Open in Log Summary** | The same sources, read by [Log Summary](LOG_SUMMARY.md). |

Scroll up for earlier lines. Pick a line to see it whole, what Log Summary calls it, and to open the
board at its moment. On a line the operator wrote, **Code that writes it** finds the statement in the
operator's source, where that is on the cluster.

Lines are read from the cluster when you ask. The kubelet keeps about 10 MB per container and the logs of
one earlier run, and a deleted pod's log is gone. A container whose oldest lines were rotated away says so.
When a node's clock is off, the page says by how much.

**The Logs tab** of a pane shows one container and opens on the one that is worst off, or else the database's own. **Open in the
stream** shows the same lines among those of its siblings.

**Events, grouped** lists every event of the whole recording by reason and object, with how often, when, and
a bar. Normal events are folded. Probe failures while a new cluster comes up (its first 15 minutes) are
folded too and not counted as warnings. The API server forgets an event after an hour; the recording keeps it as long as it
keeps the rest.

## Replay

The **Recorder** strip has a mark for each change: tall for what was created or deleted, coloured by what
the object became. Bursts are named, such as `node-c drained: 14 changes in 9 s`.

- **Drag back**, or press a mark, and the board is shown as it was at that moment, in every view. A
  banner says which moment it is. **Back to live** returns.
- **Previous change** and **Next change** step. **Play** runs the changes at ×1 to ×32 and does not wait
  through quiet stretches. Started from live, it goes back ten minutes.
- Zoom with **+**, **−** and the spans, or hold <kbd>Shift</kbd> and drag over a stretch.
- **+ bookmark** names a moment. Bookmarks and notes are kept with the recording, for everybody who opens
  it.
- Something deleted stays on a replayed board for two minutes, dashed.
- A capture taken during the recording has a mark of its own.

**While you were away.** When you come back after two minutes or more, one line says what changed since you
last looked, and leads to the first change.

## Changes

**Changes** is a row for every change: when, which object, each value with what it was, and who changed
it. Filter by kind, state, one object or any words, or show only what was asked for (changes to a spec).
Retries, heartbeats and counters are folded and counted. **Download as CSV** takes the rows shown.

Pick a row and the board goes to that moment, with:

- the object **before and after**, as a difference of its YAML, unchanged lines folded;
- **who changed it**: a controller, the operator, `kubectl`. Kubernetes keeps this for writes to the
  second. It does not say who deleted an object.
- **what followed**: changes to related objects in the next 60 seconds, in order.

**Logs at this moment** opens the logs, events and changes around that second.

## Compare

**Compare…** takes any two of a moment, a capture, a recording and a running cluster. It lists what
changed, what is new and what is gone. **Show on the board** draws the second one with what is different
lit and its old value, and what only the first had as deleted. Two moments of one recording also give the
changes in between.

Objects are matched by their identity first and then by name. For one that was deleted and created again,
or two clusters, addresses, generated names and hashes are not counted as differences. Between a capture and
a watched cluster, the kinds that only one of them ever holds are left out and named.

This compares objects. For what it means, which problems are new, still there or gone between two captures, use
[Operator Summary](OPERATOR_SUMMARY.md#compare-two-captures); each page opens the other with both captures.

## Kept recordings

**Keep this recording** on the strip gives the recording, or the part in the window, a name and keeps it
until you delete it. **Recordings** in the ⋯ menu lists them: open, rename, export, delete.
Together they take up to 2 GB; after that DBCanvas asks you to delete one first.

**Export** writes one file (`.k8srec.tar.gz`) that any DBCanvas can import. An import is not trusted: it
must hold only a recording's own files, up to 256 MB, and every object in it is masked again.

A kept recording replays like a running cluster. It holds changes, events and metrics but **no logs**.

## Hand-offs

A card's menu, a change and the toolbar lead to the pages that do something. What does not work for the
object or the source is not offered.

| To | From | On |
| --- | --- | --- |
| **Copy as kubectl**: `get -o yaml`, `describe`, `logs` | any object | every source |
| **Packets**: record a pod, or it and a peer | a pod | clusters of a stack |
| **Console** in a container; on its node | a pod; a pod or a node | K3D; clusters of a stack |
| **Core dump**: the commands that take a core of the database | a database pod | running clusters |
| The **cr.yaml form**, the **Secrets** and **ConfigMaps** editors | the cluster's custom resource, a Secret, a ConfigMap | K3D |
| **[Operator debugger](OPERATOR_DEBUGGER.md)**: its controller, or **Why did this object change?** on a change the operator wrote, which opens the pass that made it | a resource the operator handles | clusters of a stack |
| **Capture now**, and its reading in **[Operator Summary](OPERATOR_SUMMARY.md)** | the board | clusters of a stack |
| **Send to an investigation**: a window, a moment or an object | the board, the strip, a change, a card | every source |

A window of a running cluster sent to an investigation is kept as a recording first, so its link goes on
working.

While the Operator debugger is attached to the same operator, the objects it has just read or written are lit on the
board, and a line at the top says so.

In the other direction, **Show it in States** in Operator Summary and the Operator debugger opens an object
here, at the moment when one is known. The Database Explorer does so for the Service of a Kubernetes
connection, Investigations for a cluster-dump, and the canvas for a database pod.

## Keyboard

| Keys | What they do |
| --- | --- |
| <kbd>←</kbd> <kbd>→</kbd> <kbd>↑</kbd> <kbd>↓</kbd>, <kbd>Enter</kbd> | Move between cards, open one |
| <kbd>w</kbd> <kbd>l</kbd> <kbd>y</kbd> <kbd>h</kbd> <kbd>r</kbd> | Why, logs, YAML, history, related |
| <kbd>p</kbd> | Pin or unpin |
| <kbd>/</kbd> | The query line |
| <kbd>[</kbd> <kbd>]</kbd> <kbd>Space</kbd> | Previous change, next change, play or pause |
| <kbd>g</kbd> then <kbd>o</kbd> <kbd>k</kbd> <kbd>n</kbd> <kbd>t</kbd> <kbd>l</kbd> <kbd>c</kbd> | Owners, Kinds, Nodes, Table, Logs and events, Changes |
| <kbd>Esc</kbd> | Close what is open |

All of them are in ⌘K and in the list <kbd>?</kbd> opens. The toolbar's **Density, stacks and map** sets
how much a card shows, whether healthy pods stack, and the map of a board larger than the window.

## Links

The address holds what is on screen, so copying it sends somebody to the same place:

`#diagnose/k8s?c=live:8/frame-1&view=owners&q=tone:bad&o=pod/pxc/cluster1-pxc-2&tab=why&at=1766444400000`

| Part | |
| --- | --- |
| `c` | The source: `live:<stack>/<frame>`, `kc:<id>`, `dump:<id>` or `rec:<id>` |
| `view` | `owners` `kinds` `nodes` `table` `logs` `changes` |
| `q` | The query line |
| `o`, `tab` | An object, by its uid or as `kind/namespace/name`, and `why` `state` `logs` `yaml` `history` `related` |
| `at` | A moment, in milliseconds |

Every part may be left out. A link to a moment of a running cluster works while the recording still holds
it.

## Command line

| Command | |
| --- | --- |
| `dbcanvas k8s ls STACK [FRAME]` | Every object with its state, and what is in progress. `--problems` for what is broken or changing. |
| `dbcanvas k8s watch STACK [FRAME]` | A line for every change. `--since 10m` begins with what is recorded, `--until ready` waits. |
| `dbcanvas k8s why STACK [FRAME] KIND/NAME` | Why an object is not healthy. |
| `dbcanvas k8s record start` · `stop` · `status` · `export` | Keep recording with nobody watching, and take the recording away as a file. |

A cluster added by kubeconfig stands in the place of STACK, by its name or as `kc:3`. They read the same
recording and the same reasons as the page. All of them take `--json`, `export` aside.
See [The `dbcanvas` command](CLI.md#kubernetes-clusters-dbcanvas-k8s).

## What is masked, and what is never recorded

Masking happens as an object arrives, before it is stored or shown.

| | |
| --- | --- |
| Secrets | Every value is `***`. The YAML shows the names of the keys. When values change, the recording says only `data`: `other values` to `new values`. |
| ConfigMaps | Values under names such as `password`, `token` or `secret_key`, lines that set one, key files, private keys, the password in a URL and the one a client is given on its command line are `***`. Binary data is left out. |
| Other objects | The same in their spec, status and annotations, and an environment variable whose name says it holds a secret. Copies of the whole object in its annotations (`last-applied-configuration`, K3s' own) are dropped, or masked when they are packed. |
| Events, log lines and the files of a capture | Passwords, tokens and keys in the text. The objects in a capture's files are masked as above. |

Masking goes by names and forms. A password in a field that does not look like one is not recognised, so
treat a recording as you would the cluster's configuration.

Never recorded: Secret values, log lines, node heartbeats and node leases, the list of images on a node,
Helm's release records, and the fields each manager owns (only who wrote and when).

Masking happens on the way to the page for logs and for a capture's files. The archive itself stays as the
collector wrote it, so **Download** gives it unmasked.

## Limits

- One answer of the **Changes** view holds the newest 20,000 changes. Older ones are on the strip and in
  the CSV of the [API](API_REFERENCE.md#kubernetes-states).
- Up to 40 logs are read together, and a line is cut at 16 KB.
- A difference shows up to 4,000 lines, and what followed up to 200 changes.
- Volume use is read from up to 30 nodes.
- A bookmark is up to 200 characters, a note up to 2,000.

## How it works

DBCanvas talks to the cluster's API server directly, over one connection: the stack's own network for K3D
and Kubeadm, the kubeconfig's address for other clusters. It lists each kind once and then follows it. When
a stream ends it goes on from where it was; when that is no longer possible the kind is listed again and
the time in between is marked as not watched.

Changes within a fifth of a second are one update; on a very large cluster updates come further apart. Each update rebuilds the board and sends every open page
only what is different. A running cluster, a recorded moment and a capture are turned into the same thing
first, one moment of a cluster, and everything on the page is worked out from that. So the three show the
same board, and a reason at a moment of the past is the reason as it was then.

An update that only moves a heartbeat, a version or a renewal time is not a change. For every other one the
recording keeps each value with what it was, the object after it, and which program wrote it, read from the
object's managed fields.

## Files

In the [data folder](CONFIGURATION.md), readable by you only:

| | |
| --- | --- |
| `k8sstates/live/<cluster>/` | The recording of a running cluster: `journal.jsonl` (the changes), `objects.bin` (each object after each change, compressed) and `metrics.jsonl`. `keep.json` and a list of kinds stand beside them while **Keep recording** or **More kinds** is on. |
| `k8sstates/kept/<id>/` | A kept recording, the same three files. |
| `k8sdumps/` | Captures and uploads. |
| `dbcanvas.db` | Names of recordings and captures, conditions that wait, and the kubeconfigs, encrypted. |

Saved queries, density and the last time you looked are in your browser.

## API

Everything on the page is in the [API reference](API_REFERENCE.md#kubernetes-states).

---

See also: [Operator Summary](OPERATOR_SUMMARY.md) · [Operator Debugger](OPERATOR_DEBUGGER.md) · [Log Summary](LOG_SUMMARY.md) · [Stacks](STACKS.md)
