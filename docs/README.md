# Feature guides

One page per part of DBCanvas. To install it, see [Getting started](GETTING_STARTED.md); to
configure it, [Configuration](CONFIGURATION.md); for what it exposes and who can reach it, the
[Security model](SECURITY.md).

> [!IMPORTANT]
> **DBCanvas is for testing and learning, not production.** Everything it deploys is disposable.

## Start here

| Guide | What it covers |
| --- | --- |
| [**Getting started**](GETTING_STARTED.md) | Install, your first stack, connecting to it, and fixing a failed deploy. |

## Build and run databases

| Guide | What it covers |
| --- | --- |
| [Stacks](STACKS.md) | The canvas, every node and cluster type, deploying, TTLs, node panels, terminals and files. |
| [Operator Backups](OPERATOR_BACKUPS.md) | Backups and restores for a Percona operator on Kubernetes. |
| [All in One](ALL_IN_ONE.md) | Many database instances in one node. |
| [Nodes as virtual machines](VM_NODES.md) | Running a node as a Lima VM with its own kernel, SELinux or AppArmor, beside the stack's containers. |

## Load and query them

| Guide | What it covers |
| --- | --- |
| [Data Generator](DATA_GENERATOR.md) | Fill tables with realistic data. |
| [Query Runner](QUERY_RUNNER.md) | Run sessions against each other and see who waits for whom: locks, deadlocks, online DDL. |
| [Database Explorer](DATABASE_EXPLORER.md) | Browse and query databases, including PMM's internal ones. |
| [Benchmark](BENCHMARK.md) | Run workloads and measure throughput and latency. |

## Diagnose them

| Guide | What it covers |
| --- | --- |
| [Packets](PACKETS.md) | Capture traffic on one node or along a path of several, and read it as requests, chains and where the time went. |
| [Log Summary](LOG_SUMMARY.md) | Several nodes' logs on one timeline. |
| [Stalk Summary](STALK_SUMMARY.md) | Charts and recommendations from a pt-stalk capture. |
| [MongoDB Diagnosis](FTDC_SUMMARY.md) | MongoDB's diagnostic data (FTDC), logs and statements, for one process or a whole cluster. |
| [Kubernetes States](KUBERNETES_STATES.md) | A board of every object in a Kubernetes cluster: why something is broken, every change, replay, logs. |
| [Operator Summary](OPERATOR_SUMMARY.md) | What is wrong in a pt-k8s-debug-collector cluster-dump: the cause and what followed, with the lines that say so, what to do and what to ask for; compare two, or build a copy. |
| [Operator Debugger](OPERATOR_DEBUGGER.md) | Watch, trace and step through a Kubernetes operator: why it did something, or why it does nothing. |
| [Core dump](CORE_DUMP.md) | Take a core of a MySQL, PXC, PostgreSQL, MongoDB or Valkey server and read it: threads, waits, sessions, locks, a verdict. |

## Work together

| Guide | What it covers |
| --- | --- |
| [Kanban](KANBAN.md) | Private or shared boards of cards. |
| [Shared Sessions](SHARED_SESSIONS.md) | Share a live session through a link. |

## Learn

| Guide | What it covers |
| --- | --- |
| [Sample Client Code](SAMPLE_CODE.md) | Generate and run client code for a node. |

## Automate

| Guide | What it covers |
| --- | --- |
| [HTTP API](API.md) | Tokens, scopes, status codes and the OpenAPI document. Read this first. |
| [API reference](API_REFERENCE.md) | Every feature's endpoints. |
| [The `dbcanvas` command](CLI.md) | The service, stack files (`ls`, `export`, `up`, `down`, `rm`), commands on nodes, the tools from a terminal, tokens, passwords and maintenance. |

For contributors: [Architecture](ARCHITECTURE.md).
