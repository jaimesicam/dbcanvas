# Operator Summary

Operator Summary reads a **pt-k8s-debug-collector** `cluster-dump.tar.gz` and says what is wrong with the
database cluster it came from: the cause, what followed from it, since when, which lines of the capture say
so, what to do, and what the capture cannot tell.

Open it from **Diagnose › Kubernetes › Operator Summary**, or at `#diagnose/k8s-dump`. The same reading is
there from a terminal, with [`dbcanvas opsummary`](CLI.md#operator-summary-dbcanvas-opsummary).

It reads captures of the Percona operators for MySQL (PXC and Percona Server), MongoDB and PostgreSQL, of
Crunchy's PostgreSQL operator, of CloudNativePG and of OpenEverest. It only reads: advice on somebody's
cluster is a command to copy, never something the page does.

![Operator Summary, Overview: the account of a PXC cluster with one member killed for memory, the captures of the cluster, the seven checks, the first problem from cause to consequence, and where everything runs](screenshots/operator-summary.png)

- [Get a capture](#get-a-capture)
- [Read one](#read-one): the account, the checks, the problems
- [The tabs](#the-tabs)
- [Compare two captures](#compare-two-captures)
- [Is it still true](#is-it-still-true)
- [Deploy a copy](#deploy-a-copy)
- [Take it away](#take-it-away): case note, report, investigation, Scratchboard, command line
- [How long captures are kept](#how-long-captures-are-kept)
- [Limits](#limits)

## Get a capture

**Upload one.** Drop a `cluster-dump.tar.gz` on the page, or click **Choose a file**. It is kept, and you can
give it a name, a case reference and a note. The same file again opens the capture it already is. The
collector's output has the same layout wherever it was taken.

**Capture now.** Pick a cluster and start. It works for:

| Cluster | |
| --- | --- |
| K3D and Kubeadm clusters of your stacks | with what DBCanvas adds, below |
| A cluster added to Kubernetes States by its kubeconfig | |
| Any other cluster | Paste or upload its kubeconfig. It is used for this one capture and never stored or logged. |

The options are the namespaces, the collector's `--resource`, whether the summary of each database is made
(it runs statements on the database), and how many lines of each container's log are kept. The command is
shown, so that it can be run elsewhere. The capture runs in a container of its own beside the cluster. It goes on when you leave the page, and the
bell says when it is ready. A busy cluster takes a few minutes.

On clusters DBCanvas runs, it adds what the collector leaves out, in the archive's `dbcanvas-extra` folder:
the logs of containers that ended before the present ones, Services with their endpoints, which program
last wrote each field, how full the volumes are, and the names (not the values) of the keys in each Secret. This can be switched off.

**Capture by itself.** For a fault that is over by the time anyone looks:

- **When something happens**: a database cluster leaves ready, a pod restarts more than a number of times, or
  a backup fails. One capture is taken, then the condition rests for 30 minutes, or as long as you say.
- **Every few minutes**, for some hours: a series, to see a fault develop. The strip of captures shows the
  problems found in each.

## Read one

The page opens on the **Overview**. Its head says where the capture came from, when it was taken, which
collector took it and how much it holds: "214 files read · 3 pods without logs · no nodes". Look at that line
first: a thin capture proves little.

When the capture holds several database clusters, pick one. The whole page is then about that one. **All**
puts them together.

**The account** is one paragraph: what serves, what does not and since when, what else is wrong, and the
nearest deadline. A healthy capture gets one sentence and a short page.

**Seven checks** stand under it: Nodes, Workloads, Pods, Database, Backups, Certificates and Operator. Each
leads to its tab.

### Problems

A problem is one cause with everything that follows from it. A member killed for memory is one problem, not
five alerts about the pod, the StatefulSet, the custom resource, its size and the operator's log. Problems
that are still happening come first, then those with the most at stake: data at risk, service down,
redundancy lost, a deadline, hygiene. Backups that cannot be made are data at risk too, and come after a
member that is down.

Open one to see:

- **The chain**, from the cause to what comes next. Each step is **recorded** (written in the capture, or
  joined by ownership or use), **inferred** (it follows by a named rule) or **not in the capture** (it would
  settle the matter, and is missing).
- **The evidence** for each step: the sentence, the file and line it was read from, and the lines
  themselves with the words marked. Click the place to open the file there.
- **What to do**, with commands that already hold your names, and a note where the operator would undo a
  change made by hand.
- **What else would look like this**, and what would rule each out. Read it before you act: a rule
  can be wrong.
- **What would settle it**: what to get from the cluster.
- **Seen before**, in your other captures, and **known issues**: upstream issues whose signature matches. A
  match is not a diagnosis.

**Mark as expected** sets a problem aside with a reason, for example "a lab, no backups on purpose". The
account then says that somebody set it aside. The mark is kept with the capture.

Below the problems are the findings that no problem explains, what was folded away (start-up messages of a
new cluster, everything that is healthy), **where everything runs**, one column per node with its pods and
what they ask of it, and **what this capture cannot tell you**, with the command that would get each thing.

## The tabs

| Tab | What it shows |
| --- | --- |
| **Overview** | All of the above |
| **Timeline** | Everything in the capture that has a time, on one clock: objects made, conditions that changed, containers that started and ended, events, backups, rollouts and every log. Bars show each object's state. Pick 1 hour, 24 hours, 7 days or since creation; a moment lists what was recorded within 30 seconds of it. **What the order shows** puts the first change before the first failure. Kubernetes keeps events for about an hour, and the page says where the record thins out |
| **Objects** | Every object in one table, with its state, node, age and problem; healthy ones are folded. Click one for its YAML, events, logs and owners. Images are here too |
| **Database** | What the databases say about themselves, beside what Kubernetes says: members, who leads, position and lag, a memory limit against the database's own memory setting, a pod that is Ready but does not serve. When no member serves, which one to start from and how |
| **Operator** | The operator's messages, grouped, with how often and since when; its passes over each object and whether the same error repeats; whether the operator itself is healthy; what it manages, and what nobody does. **Open the code** shows the line of the release that writes a message; the source is fetched from GitHub the first time |
| **Backups** | The newest point each cluster can be restored to, how far point-in-time recovery reaches and where it has gaps, and a strip per schedule with each expected run: succeeded, failed, missed. A failed one says why. Restores are here too |
| **Security** | Certificates with their issuer and what renews them, Secrets by name with who uses each and which are named but absent, and what the operator may do against what its release needs |
| **Configuration** | What the custom resource sets against the release's defaults, settings that are risky or contradict each other, and the ConfigMaps |
| **Files** | The archive as it is, with what was read and what was not. Large files open too |

**Search** (<kbd>/</kbd>) looks through object names, YAML, events and logs. Each hit opens at its line. The
**chips** under the tabs narrow every tab to a namespace, a node, a pod or a severity.

| Keys | What they do |
| --- | --- |
| <kbd>j</kbd> <kbd>k</kbd>, <kbd>Enter</kbd> | Next and previous problem, open it |
| <kbd>e</kbd> | Its evidence |
| <kbd>t</kbd> | The timeline when it began |
| <kbd>c</kbd> | Copy it as a case note |
| <kbd>/</kbd> | Search |
| <kbd>Esc</kbd> | Close the drawer, then the problem |

The address holds the place: copy it to come back to a problem, an object or a line. **Show it in States**
opens an object on the board of [Kubernetes States](KUBERNETES_STATES.md), and the logs open in
[Log Summary](LOG_SUMMARY.md).

## Compare two captures

**Compare with…** takes a second capture. The two are matched by the custom resource's identity, and the page
says when they are of different clusters. It shows which problems are **new**, **still there** and **gone**,
and every difference that matters, with the earliest change marked. Fields that always differ are left out.
Below are the configuration line by line, the images, and which of the operator's messages are new, gone or
more frequent.

A problem that the later capture could not have shown, because it lacks the file, is marked as not certain.

To compare the objects themselves, field by field, use **Every object, in States**.

## Is it still true

Each problem of a capture can be asked again, without taking a new one:

- **On a running cluster** DBCanvas reaches. It finds the capture's own cluster by itself, and only reads. Each
  problem is then still true, changed, fixed, or could not be told.
- **On any other cluster**, as one script that only reads. Whoever runs the cluster runs it and sends back what
  it prints; paste that in.

## Deploy a copy

**Deploy a copy** writes a stack file for a K3D cluster with the same operator and release, the nearest
Kubernetes version DBCanvas has, and the captured custom resource. Storage and memory are scaled down,
Secrets are generated anew, and addresses outside the stack (S3, PMM) are pointed at DBCanvas's own or
removed. You see the file, and every change with its reason, before anything is made. For some problems the
copy can then **make it happen**.

A copy is not the customer's cluster: its nodes, storage and data differ.

## Take it away

Everything under **Report** holds names, never the values of Secrets, and passwords in log lines are masked.
Times are UTC. Look through a file before you send it all the same: host names, addresses and the names of
users are in it.

| | |
| --- | --- |
| **Copy as a case note** | Markdown: the account, the problems from cause to consequence with the places they were read from, what to do and what to ask for. On an open problem, that problem alone |
| **Copy the request for the customer** | One message with the commands that get what the capture lacks, and why each is asked for |
| **Report**, Markdown or PDF | The note with the lines of evidence, the checks, the database, backups, certificates, settings, the operator's messages and the timeline as a table. While two captures are compared, the comparison |
| **Report**, JSON | The same for a program: [the problem model](#the-json) |
| **Add to an investigation** | The capture, one problem, or a moment of the timeline as evidence in an investigation, on one clock with logs and packets from elsewhere. The capture is then kept for good, so the link back goes on working |
| **Cards on the Scratchboard** | One checklist per problem with its next steps |

The PDF knows the letters of Western European languages only. Any other letter is written as `?`. The
Markdown and JSON forms have them all.

From a terminal, a file can be read with no service running:

```sh
dbcanvas opsummary read cluster-dump.tar.gz
dbcanvas opsummary report cluster-dump.tar.gz -o case.pdf
dbcanvas opsummary read cluster-dump.tar.gz --json --fail-on critical > problems.json
```

See [`dbcanvas opsummary`](CLI.md#operator-summary-dbcanvas-opsummary).

### The JSON

`dbcanvas opsummary read --json` and `GET /api/opsummary/read` print the same object. Times are milliseconds
since 1970, UTC; an empty field is left out, an empty list is `[]`.

| Field | What it holds |
| --- | --- |
| `capturedAt`, `name`, `coverage` | Which capture, and how much of it was read |
| `clusters`, `cluster` | The database clusters in it, and the `id` of the one this is about, or `all` |
| `account` | `headline` (operator, database, Kubernetes), `plain` (the paragraph), `healthy` |
| `tiles` | The seven checks: `key`, `tone` (`good`, `warn`, `bad`, `none`: not in the capture), `value`, `hint` |
| `problems` | Below |
| `findings` | Every single symptom: `id`, `severity`, `title`, `detail`, `obj`, `evidence`. Those a problem explains are named in its `explains` |
| `missing` | What the capture cannot tell: `what`, `why`, `cost`, `cmd` |

A problem:

| Field | What it holds |
| --- | --- |
| `id` | Its name within this capture, as in the page's address |
| `sig` | The same problem in another capture has the same signature |
| `rule`, `severity`, `stake`, `rank` | The rule that found it, `critical`, `warning` or `note`, what is at stake, and why it ranks where it does |
| `title`, `detail`, `obj`, `objs`, `cluster` | What it is and what it is about |
| `since`, `now` | When it began, and whether it was still so at the capture |
| `steps` | The chain. `role`: `cause`, `consequence` or `risk`; `trust`: `recorded`, `inferred` (with `rule`) or `missing`; `title`, `detail`, `at`, and `evidence` |
| `next`, `alternatives`, `ask` | What to do, what else fits, what would settle it, each with its `cmd` |
| `known`, `seenIn`, `aside` | Matching upstream issues, other captures with it, and who marked it as expected |

One piece of `evidence` has `claim`, `file`, `line`, and `excerpt`, a list of lines: `n` the number, `t` the
text, `mark` the words that were read.

```sh
# every critical problem with its cause and where that was read
dbcanvas opsummary read cluster-dump.tar.gz --json | jq -r '.problems[] | select(.severity == "critical")
  | .title, (.steps[] | select(.role == "cause") | "  " + .title, (.evidence[]? | "    \(.file):\(.line)"))'
```

The JSON report (`dbcanvas opsummary report --format json`) wraps this object as `report` and adds
`databases`, `backups`, `certificates`, `settings`, `messages`, `asks` and `timeline`.

## How long captures are kept

A capture is kept when its cluster is gone. By default all are kept. The retention setting can remove those
older than a number of days, or the oldest once all of them pass a size. **Keep for good** exempts one, and a
capture that was sent to an investigation is exempt.

A deleted capture is in the trash for a day and can be brought back. Then its file, its marks and all that was
kept about it are deleted.

An archive is evidence from somebody else's system. Delete it when the case is closed.

## Limits

- **A capture is one moment.** Object times, events and logs reach back; nothing else does. Kubernetes keeps
  events for about an hour, and of a container that restarted 14 times only the last end is recorded.
- **What the collector leaves out.** Secret values, always; field managers; the logs of containers that ended;
  and, before version 3.7, Services. The page lists what is missing and what that costs.
- **A capture taken while pods are starting has few logs**: the collector cannot read those of a container
  that has not started. Take it again once the cluster is up.
- **Clocks differ.** The nodes, the API server and the databases each have one. An order that rests on a second
  proves nothing.
- **Large archives** are read from disk. When the logs are too large to hold, the first and last lines of the
  largest are read, and the page names those logs. The file viewer still shows every line.
- **Older collectors** (up to 3.6) keep one log per pod, which mixes its containers. When a sidecar writes more
  than the database, the log can be read as the sidecar's.
- **A database summary can fail, or be another member's**: the collector reaches the pods through one port.
  The page goes by the host name inside the summary.

---

See also: [Kubernetes States](KUBERNETES_STATES.md) · [Operator Debugger](OPERATOR_DEBUGGER.md) · [Log Summary](LOG_SUMMARY.md) · [Stacks](STACKS.md)
