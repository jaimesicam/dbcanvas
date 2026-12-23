# Operator Debugger

The **Operator Debugger** answers questions about the Kubernetes operator that manages a database
cluster: why it restarted a pod, why it does nothing, what it decided and what it sent to the cluster.
It starts by watching the operator without touching it. Only if that is not enough does it read values
inside the operator while it runs, and only as the last step does it stop it.

![The Operator Debugger stopped in Reconcile, with the call stack and locals beside the source](screenshots/operator-debugger.png)

There is nothing to set up: no IDE, no source checkout, no Go tools. Inside, DBCanvas drives
[Delve](https://github.com/go-delve/delve), the debugger for Go.

## Open it

- **Diagnose › Kubernetes › Operator debugger** on the rail (`#diagnose/k8s-debugger`), then pick an
  operator at the top.
- **Open debugger** in the panel of a K3D cluster's **server** node.
- From an object in [Kubernetes States](KUBERNETES_STATES.md#hand-offs).
- From a terminal: see [Command line](#command-line).

## Passes

An operator is a set of **controllers**, one for each kind of resource it handles. A controller works in
passes. A **pass** is one run of its `Reconcile` function for one object: it reads what the object asks
for and what is there, changes what differs, and returns. The page is built around passes. A file and a
line are the detail beneath them.

## Three levels

| Level | What it does to the operator | Good for |
| --- | --- | --- |
| **Watch** | Nothing. It reads the operator's metrics, its log and the API server. | Is it slow, failing or looping? What changed, and roughly why? |
| **Trace** | Pauses it for a moment, usually one to a few milliseconds, at each marker, to read values. It then runs on by itself. | What did one pass read, decide and send? |
| **Step** | Stops it where you say, until you let it go. | What is in this variable? What if it were different? |

A **[snapshot](#snapshot-where-is-it-stuck)** is a fourth way: one short pause that says what every part
of the operator is waiting for.

The page opens on Watch. Use the lowest level that can answer the question: a stopped operator is not
the operator you wanted to look at. The header always says what the session has cost so far: how long
markers paused the operator, and how long it was stopped.

### Which operators

| Operator | Watch | Trace, Step, Snapshot |
| --- | --- | --- |
| Percona Operator for MySQL (PXC), for MySQL (Percona Server), for MongoDB, for PostgreSQL | yes | once it is [debuggable](#make-an-operator-debuggable) |
| CloudNativePG, Crunchy Postgres for Kubernetes, OpenEverest | yes | no |
| An operator in a [cluster added by kubeconfig](KUBERNETES_STATES.md#a-cluster-by-its-kubeconfig) | yes | no |

## Watch

The **Passes** tab lists the passes, newest first. Quiet ones that changed nothing fold into one row.

| Column | |
| --- | --- |
| **When** | When it began |
| **Controller · object** | Which controller ran, over which object |
| **Why it ran** | See below |
| **Time** | How long it took, as a bar and a number |
| **What it did** | Nothing, the objects it wrote, or the error it returned |

Filter by **All**, **Changes**, **Errors** and **Quiet**, by controller and by object.

**Why it ran** always says how it is known:

| | |
| --- | --- |
| **traced** | read inside the operator |
| **read** | read from the API server |
| **inferred** | worked out from what changed just before. Several changes can lead to one pass, so the other candidates are listed. |

Around the list:

- **Tiles**: passes a minute, errors in the last 10 minutes, the slowest step, what waits in the queue, and
  how long a debugger has stopped the operator.
- **Errors**, grouped by message with names, numbers and addresses taken out, each with how often and when.
- **Loops**: an object that is changed in the same way on pass after pass. When somebody else writes the
  same field in between, both writers are named.
- The **operator's log**, followed live. Press a line to find [the code that wrote it](#from-a-log-line-to-the-code).

A pass that logs nothing is known from the metrics alone, so its object may be missing. Watching starts
when somebody opens the page and ends two minutes after the last one leaves.

## The reconcile map

The **map** lists the steps of a pass in order: for PXC, reading the resource, users, certificates, the
StatefulSets, smart update, backups, status. Steps DBCanvas knows have a hint. The others are read from the
operator's source and marked as such.

Press a step's mark to go from nothing to **trace** to **stop** and back. A step this release does not have is
hollow and says why. In Trace, each step shows its share of the pass. In Step, the map shows where the
operator is.

## Trace

Choose **Trace** and passes are read from the inside as they happen. Groups of markers come ready made:

| Group | Reads | At first |
| --- | --- | --- |
| **Steps** | when each step of the map began and ended | on |
| **API writes** | each create, update, patch and delete, with what was there before it | on |
| **Database** | statements sent to a database, and to which pod | on |
| **Exec** | commands run in pods | on |
| **API reads** | gets and lists. An operator makes many, so this costs the most. | off |

**The budget.** When markers hold the operator for more than 10 % of five minutes, or are reached more than 500
times a second, the busiest are taken off and you are told. They come back by themselves once that time is
made up for, usually within five minutes; the passes until then are not complete. Five minutes, because an
operator works in bursts: a change that rolls through a cluster is traced whole.

A marker costs three to five milliseconds, most of it Delve halting the operator and letting it go. It also
waits for an answer on its way through the network, so where that takes longer than on the same machine
(through the relay of macOS a millisecond or more) the limit starts higher: 12 % at 1.2 ms, 16 % at 3 ms, never
more than 20 %. The session log says which limit it took and why. You can change the share in the session menu.

**When the debugger hangs.** DBCanvas asks Delve every ten seconds whether it is there. If it stops answering,
the connection is given up, and the watchdog in the operator's pod ends Delve, so that the pod starts both
again. The operator runs again within about two minutes.

Times in Trace leave out what the markers cost. They are still those of a debug build, which is slower than
the release: compare steps with each other, not with production.

### One pass

Press a pass to read it from start to end:

| Part | |
| --- | --- |
| **What happened** | The pass in a few sentences |
| **The chain** | From the cause to the effect, for example *ConfigMap edited* → *configuration hash changed* → *StatefulSet updated* → *pod deleted*. Each link opens its value and its line of code. |
| **Where the time went** | The steps on one time line, with their API calls, statements and commands under them |
| **What the operator sent** | For each write, what was there against what was sent, reduced to the lines that differ |
| **Operator log** | The lines written during this pass |
| **Returned** | When it wants to run again, or the error in full |

- **Compare with…** puts another pass beside it: steps, calls, values, times and results that differ. That is
  how to see why this pass restarted a pod and the one before it did not.
- **Stop here next time** turns what you selected into a stop for the same object.
- The **Effects** tab lists the writes, statements and commands of all passes together.

## Markers

A **marker** is a place in the operator's code with something to do there.

| Kind | Sign | What it does |
| --- | --- | --- |
| **Trace** | ◇ | Reads the expressions you name and lets the operator run on |
| **Stop** | ● | Stops the operator |
| **Stop once** | ◐ | Stops it one time and removes itself |

Set one on a step of the map, on a line number, from a log line, from a goroutine, or with a recipe. A
marker that could not be placed is hollow and gives the reason, usually that the line has no statement.

A marker can have a **rule**:

- **Condition**: an expression in Go, such as `pod.Name == "cluster1-pxc-2"`.
- **Only for this object**: passes over other clusters go by.
- **Hits**: only the third time, or every tenth.

The session menu has **Stop when a pass returns an error** and **Stop on panic** (a panic is Go's word for a
crash). **Stop when this value changes** is on a value while the operator is stopped where that value exists.

Markers stay with the session. When you leave they are taken out of the operator, and they are armed again
when you come back. **Export** writes them as YAML, **Import** reads them on another cluster of the same
operator. What does not fit its release is left out, with the reason.

## Step

When the operator stops, **This pass** says which object it is for, why it ran, which generation of the
object the operator has seen, and which steps are behind it.

| To | Press | Keys |
| --- | --- | --- |
| Let it run | **Continue** | <kbd>F8</kbd> |
| Stop it where it is | **Pause** | <kbd>Shift</kbd>+<kbd>F8</kbd> |
| Run this line | **Over** | <kbd>F10</kbd> |
| Go into the function it calls | **Into** | <kbd>F11</kbd> |
| Run to where this function returns | **Out** | <kbd>Shift</kbd>+<kbd>F11</kbd> |
| Run to the selected line | **To cursor** | <kbd>Ctrl</kbd>+<kbd>F10</kbd>, or <kbd>Alt</kbd>+click a line number |
| Run to the next write to Kubernetes | **Next API call** | <kbd>F9</kbd> |
| Run to the next statement to a database | **Next database call** | <kbd>Shift</kbd>+<kbd>F9</kbd> |
| End the pass and let go | **Finish, then run** | <kbd>Ctrl</kbd>+<kbd>F8</kbd> |
| End the pass and stay | **Finish and stop** | <kbd>Ctrl</kbd>+<kbd>Shift</kbd>+<kbd>F8</kbd> |

On a Mac, <kbd>⌘</kbd> takes the place of <kbd>Ctrl</kbd>. <kbd>?</kbd> lists all keys, and ⌘K has them too.

**Finish, then run** is the polite way to leave: the operator completes what it began and shows what it
returned.

**Into** runs through functions you seldom mean, such as logging and wrapping errors. The list is in the
session menu and can be changed.

Below the source is a strip with every stop of the session. Press an earlier one to see its stack and the
values that were open. Between two stops the page lists what the operator read and wrote. [Kubernetes
States](KUBERNETES_STATES.md) open on the same cluster lights those objects too, and in Trace the ones of the last
20 seconds.

### Values

| View | |
| --- | --- |
| **Tree** | Arguments and variables of the selected frame. A Kubernetes object is one line, such as `Pod cluster1-pxc-2 · Running`; open it for its fields. |
| **YAML** | An object as `kubectl get -o yaml` prints it, ready to copy |
| **Changed** | Only what differs from the stop before |

- Times, durations, quantities, labels, conditions, bytes and errors are shown as you would write them. The
  debugger's own text is one press away.
- A value that changed since the last stop is tinted, with what it was. A value from an earlier stop is grey,
  with the time it was read.
- **Against the cluster** compares the operator's copy of an object with the one in the API server now. An old
  copy is a common surprise.
- **Watches** hold expressions that are read again at every stop, for example `request.NamespacedName`.
- Names and values can be searched, and copied as Go, JSON or YAML.
- **Edit** writes a new value into the running operator, as a Go literal. **Undo** writes the old one back while
  the operator is still stopped there. Names the compiler made, such as `~r0`, cannot be edited.
- Secrets are dots. **Reveal** shows one to you, and the session log says that you did.

### The source

The line numbers are those of the running program.

- **Go to a file** (<kbd>Ctrl</kbd>+<kbd>P</kbd>), **a function** (<kbd>Ctrl</kbd>+<kbd>Shift</kbd>+<kbd>O</kbd>), or
  **search** all of it (<kbd>Ctrl</kbd>+<kbd>Shift</kbd>+<kbd>F</kbd>).
- <kbd>Ctrl</kbd>+click a name goes to where it is defined. **Callers** shows who calls a function and what it
  calls. Both read the text of the source and do not run a Go compiler, so a call through an interface may be
  missed.
- The libraries the operator uses and Go's own library open too.
- **Other versions** puts a function beside the same one in another release.
- While stopped, the values a line used stand beside it.

### From a log line to the code

Paste a line of an operator log, from this cluster or from a customer, or press one in the live log. DBCanvas
finds the statement that wrote it. From there, set a trace or a stop.

## Snapshot: where is it stuck

**Snapshot** is for an operator that does nothing. It pauses the operator once, reads what each of its
goroutines is doing, and lets it run on. A goroutine is one line of work inside a Go program; an operator has a
few hundred.

- The **verdict** says it in a sentence, for example *the cluster worker has waited 41 s for MySQL on
  cluster1-pxc-1*.
- The **Goroutines** tab groups them by what they are for: the workers of each controller with the object in
  hand, scheduled jobs, watches, servers. Go's own are folded.
- **Waiting for** gives the pod or Service behind an address, and the holder of a lock when it can be told.
- **Compare** with an earlier snapshot: what waits in the same place in both is stuck. The rest is traffic.
- **Next steps** lead to a packet capture of that pod, to the pod in Kubernetes States, or to a core dump of the
  operator.

The session menu can take one by itself when a pass runs longer than a time you set.

## Make it reconcile

A pass you want to see has to happen first. **Make it reconcile** causes one:

| Action | |
| --- | --- |
| **Force a pass** | Writes an annotation. Nothing in the database changes. |
| **Change the size** | The number of pods of one part of the cluster |
| **Pause the cluster** | Stops all its pods and keeps the data; the same action resumes it |
| **Restart one pod** | Deletes it. It comes back with its data. |
| **Change a system user's password** | A new random one goes into the Secret. It is never shown. |
| **Take a backup**, **Start a restore** | Creates the object the operator acts on |
| **Change a configuration value** | One setting of the database |
| **Renew the certificates** | Deletes the certificate Secrets, so new ones are made |
| **Upgrade the database version** | Another image |

Each shows what will change and the `kubectl` lines first, and asks. What cannot be done now says why. The
session log records who did it.

## Recipes

A **recipe** starts from a question. It sets the markers, makes the change that brings the pass about, and
says what to expect and what would be unusual. Afterwards it says what was seen.

| Question | Name | Level |
| --- | --- | --- |
| Why did the operator restart my pods? | `restarted` | Trace |
| Why is the cluster stuck in initializing? | `initializing` | Watch, and a snapshot |
| Why is smart update not moving on? | `smartupdate` | Trace |
| A password change is not applied | `password` | Trace |
| The backup stays in Starting | `backup` | Step |
| Deleting the cluster hangs | `deleting` | Trace |
| The operator and something else fight over a field | `fight` | Watch |
| Scale up does nothing | `scale` | Trace |

A recipe says before it runs whether it changes the cluster. One that does not fit the operator or its release
says why.

## Keep and share

- **Traced passes** are written to disk as they end. The newest stay, up to 200 MB and 14 days for each
  operator.
- **Stops and snapshots** last as long as the session, until you keep them.
- **Keep** on a pass, a stop or a snapshot saves it until you delete it, also after the stack is gone. **Kept**
  lists them.
- **Report** writes a pass, a stop or the whole session as one Markdown file: what happened, the chain, the
  times, the values, the differences, the log lines and the commands to do the same by hand. It suits a case
  note or an upstream bug report.
- **Add to an investigation** sends passes, a stop or a snapshot to an investigation. They stand on the same
  clock as its logs and packet captures. What you send is kept, so the link back goes on working.
- **By hand** has a script for Delve with the same markers, how to connect it, and the `kubectl` lines.

A stop that lasted more than a minute is written to the stack's **Activity**, with its length and the place.
If the cluster behaved oddly later, there is a record.

## Make an operator debuggable

Trace, Step and Snapshot need an operator that runs under the debugger. There are two ways.

**When you deploy.** On a **K3D cluster** frame with one of the four Percona operators, tick **Run the operator
under Delve**. This also catches the operator's very first pass.

**On a running cluster.** Press **Make debuggable** on the page. It works on K3D clusters, and on Kubeadm clusters
in your stacks whose operator you installed from the release's own files or chart.

Either way DBCanvas builds the same release from its source without optimisations and starts it under Delve. The
first build of a release takes a few minutes; it is kept, so the next is quick. On a running cluster:

- The operator's pod restarts. Until it is back nothing is reconciled. The database pods are not touched.
- Its health probes and its leader election are turned off, because a paused operator would fail them and be
  restarted. One copy runs, even if there were more. Do not start a second.
- If the debugger does not come up, the operator is put back as it was.
- It goes on when you leave the page, and after a restart of DBCanvas.

**Back to the release build** restarts the operator with the exact settings it had and removes the debugger.

On its release build a K3D cluster's operator can still be read: a log line opens its code, and markers set in the
source wait until it is debuggable.

It is refused, with the reason, for an operator installed through OLM, for an image whose tag names no release,
and in a namespace that enforces the `baseline` or `restricted` Pod Security standard.

**Also publish the debugger to the host, for an external IDE** is only for VS Code or another editor. It publishes
Delve on `127.0.0.1` (port 40000 unless you change it), and the server node's panel then shows the matching
`launch.json`. It can only be chosen at deploy time, because a port is published when the cluster is created. Two
such clusters need different ports. The page does not need it.

## Safety

**A stopped operator manages nothing.** No pod is replaced, no backup starts, no failover is followed up. So:

- The status counts how long it has been stopped, and a banner names the controllers that are halted and what
  waits for them.
- A stop nobody touches ends by itself: after 5 minutes, or the time set in the session menu. **+5 min** gives
  you longer.
- Leaving the page takes the markers out and lets the operator run, at once when it was stopped and after 20
  seconds when it was running. What a script attached goes two minutes after its last request.
- If DBCanvas itself stops, a watchdog in the operator's pod lets it run on within about ten seconds.

**One person drives.** Everybody with the operator open sees the same session. One of them gives the commands;
another can **take over**. The session log has a name beside each command, edit and reveal.

**Expressions can run code.** One that calls a function runs it inside the operator. That is refused until you
allow function calls in the session menu.

**Secrets are masked** in what is shown, kept, reported and sent to an investigation. Masking goes by names and
forms, so a password in a field that does not look like one is not recognised.

**Access.** A debugger can read the operator's memory and run its code: treat it like a root shell on the node.
Over the [API](API.md#scopes), a token with the `read` scope can watch. Everything else needs `write`. A guest of a
[shared session](SHARED_SESSIONS.md) needs control for the live session, and loses it with the control; where the
session hides secrets, a guest cannot reveal them.

## Links

The address holds what is on screen:

`#diagnose/k8s-debugger?src=live:3/frame-1&pass=…`

| Part | |
| --- | --- |
| `src` | The operator: `live:<stack>/<frame>` or `kc:<id>` |
| `tab` | `passes` `step` `goroutines` `effects` `recipes` `byhand` |
| `pass`, `stop`, `snapshot` | One of them |
| `file`, `line` | A place in the source |
| `log` | A line of an operator log, to find its code |

## Command line

| Command | |
| --- | --- |
| `dbcanvas operator ls` | The operators and what each allows |
| `dbcanvas operator passes STACK` | The last passes. `--follow` goes on. |
| `dbcanvas operator trace STACK` | Trace for `--for 30s`, or `--until change`, `error` or `n=5` |
| `dbcanvas operator snapshot STACK` | Where it is stuck |
| `dbcanvas operator recipes STACK` · `run STACK RECIPE` | The recipes, and one of them run |
| `dbcanvas operator do STACK ACTION` | Make it reconcile |
| `dbcanvas operator make STACK` · `unmake` | Make it debuggable, and back |
| `dbcanvas operator report STACK` | The session, or one pass, stop or snapshot, as Markdown |
| `dbcanvas operator markers STACK` | Its markers as YAML |

All of them take `--json`. See [The `dbcanvas` command](CLI.md#kubernetes-operators-dbcanvas-operator).

## Limits

- The page holds the last 5,000 watched passes and the last 300 traced ones; older traced passes are on disk.
- Of one pass, up to 1,500 calls and 800 steps are kept.
- A session keeps its last 200 stops.
- A pass in which the operator was stopped has no meaningful times. It says so.
- Older releases may write no pass id in their log. Their lines are then put to a pass by time.
- Watching a value for changes uses the processor's own registers. There are only a few, and an emulated
  processor may have none.

## Files

In the [data folder](CONFIGURATION.md), readable by you only:

| | |
| --- | --- |
| `opdebug/<operator>/passes-*.jsonl.gz` | Traced passes, one JSON object a line. `zcat` reads them. |
| `opdebug/<operator>/kept/` | What you kept, a file each |

Destroying a stack deletes its passes. What was kept stays.

## API

The endpoints and the commands of the live session are in the
[API reference](API_REFERENCE.md#operator-debugger).

---

See also: [Kubernetes States](KUBERNETES_STATES.md) · [Operator Summary](OPERATOR_SUMMARY.md) · [Core dump](CORE_DUMP.md) · [Packets](PACKETS.md) · [Stacks](STACKS.md)
