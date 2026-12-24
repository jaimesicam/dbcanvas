package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

// cmd_table.go — every `dbcanvas` command, its arguments and its flags, in one table. The help
// text (cliUsage), `dbcanvas commands` and each command's flag parsing (cmdFlags) are all built
// from it, so what the help says, what `commands --json` reports and what the binary accepts
// cannot drift apart.

// cliFlag is one flag. Kind is bool, string, int, duration or list (repeatable string).
type cliFlag struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Value   string `json:"value,omitempty"` // the placeholder in the usage: FILE, 8h, …
	Default string `json:"default,omitempty"`
	Help    string `json:"help"`
}

// cliCommand is one command. Name may be two words (token create). Stack is the position of
// the STACK argument among the positional arguments (1-based), 0 when there is none; Service
// is whether the command starts the service when it is not running.
type cliCommand struct {
	Name    string    `json:"name"`
	Args    string    `json:"args,omitempty"`
	Summary string    `json:"summary"`
	Flags   []cliFlag `json:"flags,omitempty"`
	Stack   int       `json:"stackArg,omitempty"`
	Service bool      `json:"startsService"`
	Hidden  bool      `json:"-"`
}

var jsonFlag = cliFlag{Name: "json", Kind: "bool", Help: "print JSON instead of text"}

// idFlag names a stack by its id alone, instead of the STACK argument, which is a name or an id.
var idFlag = cliFlag{Name: "id", Kind: "int", Value: "ID", Help: "the stack with this id, instead of STACK (never matched against a name)"}

var (
	opsClusterFlag = cliFlag{Name: "cluster", Kind: "string", Value: "NAME", Help: "only this cluster of the capture: its name, or namespace/name"}
	opsFailFlag    = cliFlag{Name: "fail-on", Kind: "string", Value: "critical|warning|note", Help: "exit status 3 when a problem is this severe or worse"}
)

var cliCommands = []cliCommand{
	{Name: "open", Service: true,
		Summary: "open dbcanvas in the browser, signed in (also what `dbcanvas` alone does)",
		Flags: []cliFlag{{Name: "print", Kind: "bool",
			Help: "print the one-time sign-in link instead (for another browser, or over an SSH tunnel)"}}},
	{Name: "ls", Service: true, Summary: "list your stacks", Flags: []cliFlag{jsonFlag}},
	{Name: "export", Args: "STACK", Stack: 1, Service: true,
		Summary: "write a stack as a stack file (YAML)",
		Flags:   []cliFlag{{Name: "o", Kind: "string", Value: "FILE", Help: "write to this file instead of standard output"}}},
	{Name: "up", Args: "[NAME]", Stack: 1, Service: true,
		Summary: "create or update a stack, from a stack file (-f) or from compose entries (NAME --node …), then deploy it",
		Flags: []cliFlag{
			{Name: "f", Kind: "string", Value: "FILE", Help: "the stack file (- for standard input)"},
			{Name: "node", Kind: "list", Value: "SPEC", Help: "a compose entry, e.g. 'pxc:3,version=8.4' or 'ps,version=9.7,opt.installInnodump=true' (repeatable; with NAME instead of -f); `dbcanvas kinds KIND` lists a kind's options and opt. fields"},
			{Name: "ttl", Kind: "string", Value: "8h", Help: "the stack's lifetime, 30m to 30d: 2h, 6h, 90m, 3d, 2w (with NAME)"},
			{Name: "label", Kind: "list", Value: "k=v", Help: "a label on the stack (repeatable; with NAME)"},
			{Name: "platform", Kind: "string", Value: "amd64|arm64", Help: "the architecture of the database nodes that do not choose their own"},
			{Name: "data", Kind: "list", Value: "NODE=SCENARIO", Help: "load a Data Generator scenario onto a node once it is up, e.g. 'ps-01=library:scale=5,seed=42' (repeatable; with NAME; a file has data:); up then waits for it"},
			{Name: "dry-run", Kind: "bool", Help: "show what would change, and change nothing"},
			{Name: "wait", Kind: "bool", Help: "wait until every node is running, or one fails"},
			{Name: "timeout", Kind: "duration", Value: "1h", Default: "1h", Help: "how long --wait waits"},
			jsonFlag,
		}},
	{Name: "down", Args: "[STACK]", Stack: 1, Service: true, Summary: "remove a stack's containers, keep its design",
		Flags: []cliFlag{idFlag}},
	{Name: "rm", Args: "[STACK]", Stack: 1, Service: true, Summary: "delete a stack and everything it deployed",
		Flags: []cliFlag{idFlag}},
	{Name: "exec", Args: "STACK NODE -- CMD [ARG...]", Stack: 1, Service: true,
		Summary: "run a command in a node (or a hidden analysis client, by its coreclient-… id); its output and exit status are the command's",
		Flags: []cliFlag{
			{Name: "user", Kind: "string", Value: "USER", Help: "run as this user (default: the node's, root)"},
			{Name: "timeout", Kind: "duration", Value: "10m", Help: "stop the command after this long (at most 1h)"},
			{Name: "i", Kind: "bool", Help: "pass standard input to the command (at most 16 MiB)"},
			jsonFlag,
		}},
	{Name: "coreclient ls", Args: "[STACK]", Stack: 1, Service: true,
		Summary: "the hidden analysis clients Analyse built for core dumps (one per stack and build): state, build step, cores",
		Flags:   []cliFlag{jsonFlag}},
	{Name: "coreclient rm", Args: "STACK CLIENT", Stack: 1, Service: true,
		Summary: "remove a hidden analysis client (its coreclient-… id); its readers' results stay, and Analyse builds it again. Refused while readers run on its cores",
		Flags: []cliFlag{
			{Name: "drop-cache", Kind: "bool", Help: "also delete the packages downloaded for its build, so the next build downloads them again"},
			jsonFlag,
		}},
	{Name: "coreclient rebuild", Args: "STACK CLIENT", Stack: 1, Service: true,
		Summary: "discard a hidden analysis client and build a new one for the same build at once",
		Flags: []cliFlag{
			{Name: "drop-cache", Kind: "bool", Help: "also delete the packages downloaded for its build, so the new one downloads them again"},
			jsonFlag,
		}},
	{Name: "cp", Args: "STACK SRC DST", Stack: 1, Service: true,
		Summary: "copy one file to or from a node: NODE:/path ./file, or ./file NODE:/path"},
	{Name: "datagen scenarios", Service: true, Summary: "the Data Generator's scenarios: related tables it creates and fills, with their row counts",
		Flags: []cliFlag{jsonFlag}},
	{Name: "datagen run", Args: "STACK NODE", Stack: 1, Service: true,
		Summary: "create a scenario's database on a node and fill it (refuses a database it did not make)",
		Flags: []cliFlag{
			{Name: "scenario", Kind: "string", Value: "NAME", Help: "the scenario: starter, ecommerce, hr, library, … (`datagen scenarios` lists them)"},
			{Name: "db", Kind: "string", Value: "NAME", Help: "the database to create (default: the scenario's own)"},
			{Name: "scale", Kind: "string", Value: "N", Default: "1", Help: "multiplies the row counts, 0.01 to 1000"},
			{Name: "seed", Kind: "int", Value: "N", Help: "the same seed gives the same rows; 0 is random"},
			{Name: "as-of", Kind: "string", Value: "DATE", Help: "the day the data set's dates lead up to (YYYY-MM-DD)"},
			{Name: "recreate", Kind: "bool", Help: "drop and recreate the database when a scenario made it"},
			{Name: "add", Kind: "bool", Help: "add rows to the scenario's existing data set (ids continue, same as-of date)"},
			{Name: "no-fks", Kind: "bool", Help: "leave out the foreign keys"},
			{Name: "no-indexes", Kind: "bool", Help: "leave out the secondary indexes"},
			{Name: "no-checks", Kind: "bool", Help: "skip the checks after the load"},
			{Name: "enum-types", Kind: "bool", Help: "PostgreSQL: each enum column a type of its own (CREATE TYPE … AS ENUM) instead of a varchar with a CHECK"},
			{Name: "wait", Kind: "bool", Help: "wait for the job to end; exit 1 if it failed or a check did"},
			jsonFlag,
		}},
	{Name: "datagen fill", Args: "STACK NODE DB.TABLE", Stack: 1, Service: true,
		Summary: "fill an existing table (DB.SCHEMA.TABLE on PostgreSQL) or collection with generated rows",
		Flags: []cliFlag{
			{Name: "rows", Kind: "int", Value: "N", Help: "how many rows (default 1000, or the template's)"},
			{Name: "template", Kind: "string", Value: "FILE", Help: "a template exported from the page (YAML): the generator of each column"},
			{Name: "seed", Kind: "int", Value: "N", Help: "the same seed gives the same rows; 0 is random"},
			{Name: "workers", Kind: "int", Value: "N", Help: "parallel inserts, 1 to 16 (default 4)"},
			{Name: "rate", Kind: "int", Value: "N", Help: "at most N rows per second"},
			{Name: "until-size", Kind: "string", Value: "SIZE", Help: "fill until the table takes SIZE (500MiB, 5GiB) instead of a row count"},
			{Name: "trickle", Kind: "bool", Help: "insert at --rate until stopped (Ctrl-C with --wait, or cancel the job)"},
			{Name: "truncate", Kind: "bool", Help: "empty the table first"},
			{Name: "churn-update", Kind: "int", Value: "PCT", Help: "then rewrite PCT% of the table's rows with new values (dead tuples, purge lag)"},
			{Name: "churn-delete", Kind: "int", Value: "PCT", Help: "then delete PCT% of the table's rows"},
			{Name: "churn-only", Kind: "bool", Help: "insert nothing: only the churn"},
			{Name: "bulk", Kind: "string", Value: "auto|on|off", Help: "COPY (PostgreSQL) or LOAD DATA (MySQL) instead of INSERT; auto from 50,000 rows"},
			{Name: "wait", Kind: "bool", Help: "wait for the job to end; exit 1 if rows failed"},
			jsonFlag,
		}},
	{Name: "datagen jobs", Args: "[STACK]", Stack: 1, Service: true, Summary: "the Data Generator's running and recent jobs",
		Flags: []cliFlag{jsonFlag}},
	{Name: "datagen import", Args: "FILE", Service: true,
		Summary: "add a scenario defined in YAML alone (kept in ~/.dbcanvas/scenarios); it is checked and test-generated first",
		Flags:   []cliFlag{{Name: "replace", Kind: "bool", Help: "replace your scenario of the same name"}}},
	{Name: "datagen forget", Args: "NAME", Service: true,
		Summary: "remove a scenario you imported (built-in ones stay; data sets made from it stay too)"},
	{Name: "datagen drop", Args: "STACK NODE DB", Stack: 1, Service: true,
		Summary: "drop a database a scenario made (one with the _dbcanvas_dataset marker), after typing its name",
		Flags:   []cliFlag{{Name: "yes", Kind: "bool", Help: "do not ask (for scripts)"}}},
	{Name: "perfsim scenarios", Service: true, Summary: "the built-in performance scenarios: what each tests, what it is for, and the values it needs",
		Flags: []cliFlag{jsonFlag}},
	{Name: "perfsim show", Args: "NAME", Service: true, Summary: "print a built-in scenario's YAML, to read or to copy and change"},
	{Name: "perfsim run", Args: "STACK [SIM]", Stack: 1, Service: true,
		Summary: "run a scenario on a stack's Performance Sim; with --wait the exit status is its outcome: 0 passed, 1 failed, 3 aborted, 4 invalid, 5 stopped",
		Flags: []cliFlag{
			{Name: "scenario", Kind: "string", Value: "FILE|NAME", Help: "a scenario file (YAML or JSON, - for standard input) or a built-in scenario's name"},
			{Name: "set", Kind: "list", Value: "NAME=VALUE", Help: "a value for ${NAME} in the scenario, e.g. replica=ps-repl-2 (repeatable)"},
			{Name: "wait", Kind: "bool", Help: "follow it to the end, printing each step and expectation"},
			jsonFlag,
		}},
	{Name: "perfsim check", Args: "STACK [SIM]", Stack: 1, Service: true,
		Summary: "check a scenario against a sim's stressors and members without running it",
		Flags: []cliFlag{
			{Name: "scenario", Kind: "string", Value: "FILE|NAME", Help: "a scenario file or a built-in scenario's name"},
			{Name: "set", Kind: "list", Value: "NAME=VALUE", Help: "a value for ${NAME} in the scenario (repeatable)"},
		}},
	{Name: "perfsim status", Args: "STACK [SIM]", Stack: 1, Service: true,
		Summary: "what a Performance Sim is doing: target, workload, the last second, stressors on, the scenario",
		Flags:   []cliFlag{jsonFlag}},
	{Name: "perfsim stop", Args: "STACK [SIM]", Stack: 1, Service: true,
		Summary: "stop the running scenario and release every stressor"},
	{Name: "perfsim runs", Args: "STACK [SIM]", Stack: 1, Service: true,
		Summary: "a sim's recorded runs and scenario results, newest first (kept in the data folder)",
		Flags:   []cliFlag{jsonFlag}},
	{Name: "perfsim export", Args: "STACK [SIM] RUN", Stack: 1, Service: true,
		Summary: "one run in full as JSON: timeline, histograms, stressors, impacts, scenario result",
		Flags:   []cliFlag{{Name: "o", Kind: "string", Value: "FILE", Help: "write it to FILE instead of standard output"}}},
	{Name: "perfsim report", Args: "STACK [SIM] RUN", Stack: 1, Service: true,
		Summary: "one run as a self-contained HTML page (charts, impacts, expectations, events); --vs compares it with another",
		Flags: []cliFlag{
			{Name: "vs", Kind: "string", Value: "RUN", Help: "compare with this run, the reference (A)"},
			{Name: "o", Kind: "string", Value: "FILE", Help: "write it to FILE (default perfsim-report-RUN.html)"}}},
	{Name: "perfsim compare", Args: "STACK [SIM] A B", Stack: 1, Service: true,
		Summary: "run B measured against run A: throughput, latency, errors by kind, lag, the same stressors side by side",
		Flags:   []cliFlag{jsonFlag}},
	{Name: "queryrun presets", Service: true, Summary: "the Query Runner's presets and your saved scenarios: name, engines, cards, longest duration",
		Flags: []cliFlag{jsonFlag}},
	{Name: "queryrun show", Args: "NAME", Service: true, Summary: "print a preset's or a saved scenario's YAML, to read or to copy and change"},
	{Name: "queryrun run", Args: "FILE|NAME", Service: true,
		Summary: "run a Query Runner scenario, printing each second and the report; exit status 0 when every expectation passes, 1 when one fails, 2 when the run could not start",
		Flags: []cliFlag{
			{Name: "server", Kind: "string", Value: "STACK/NODE", Help: "the server for every card that names none (a stack's name or id, a node's label or id)"},
			{Name: "card", Kind: "list", Value: "ID=STACK/NODE", Help: "the server for one card, e.g. member2=pxc/pxc-2 (repeatable)"},
			{Name: "quiet", Kind: "bool", Help: "print only the report"},
			jsonFlag,
		}},
	{Name: "query", Args: "STACK NODE [STATEMENT]", Stack: 1, Service: true,
		Summary: "run a statement (SQL, a Valkey command, MongoDB shell text) as the Database Explorer does and print its result; standard input without STATEMENT; exit status 1 when the database refuses it",
		Flags: []cliFlag{
			{Name: "db", Kind: "string", Value: "NAME", Help: "the database to run in"},
			{Name: "all-members", Kind: "bool", Help: "run it on every member of the node's cluster, at the same time (reads only)"},
			{Name: "watch", Kind: "int", Value: "SECONDS", Help: "run it again every SECONDS until Ctrl-C, with the change per second of each number"},
			{Name: "limit", Kind: "int", Value: "N", Default: "500", Help: "at most N rows"},
			{Name: "md", Kind: "bool", Help: "print Markdown tables"},
			jsonFlag,
		}},
	{Name: "check", Args: "STACK NODE [NAME]", Stack: 1, Service: true,
		Summary: "run one of the Database Explorer's checks on a node, with what to look at in its rows; without NAME, list the checks for that server",
		Flags: []cliFlag{
			{Name: "db", Kind: "string", Value: "NAME", Help: "the database to look at"},
			{Name: "md", Kind: "bool", Help: "print Markdown tables"},
			jsonFlag,
		}},
	{Name: "members", Args: "STACK CLUSTER settings|state|users|schema", Stack: 1, Service: true,
		Summary: "compare the members of a cluster (its name, or one of its nodes) side by side: what differs in their settings, state, accounts or tables",
		Flags: []cliFlag{
			{Name: "db", Kind: "string", Value: "NAME", Help: "the database, for schema"},
			{Name: "all", Kind: "bool", Help: "also print what is the same everywhere"},
			{Name: "md", Kind: "bool", Help: "print a Markdown table"},
			jsonFlag,
		}},
	{Name: "notebook ls", Service: true, Summary: "your Database Explorer notebooks: id, cells, when each was changed",
		Flags: []cliFlag{jsonFlag}},
	{Name: "notebook run", Args: "FILE|NAME", Service: true,
		Summary: "run a notebook's statements, checks, watches and Query Runner cells in order and print it with its results as Markdown (one that ships, such as \"Health checks, MySQL\", takes --stack); exit status 0 when every cell ran, 1 when one failed (the rest are not run, except after a check), 2 when it could not run",
		Flags: []cliFlag{
			{Name: "stack", Kind: "string", Value: "STACK", Help: "run it on this stack instead: each connection's stand-in there is found by node, name, then kind"},
			{Name: "o", Kind: "string", Value: "FILE", Help: "write to FILE: .md, .html, or .json for the notebook itself"},
			{Name: "timings", Kind: "bool", Help: "include when and how long each cell ran"},
			{Name: "stack-file", Kind: "bool", Help: "add the stack file that makes the lab again"},
			jsonFlag,
		}},
	{Name: "packets recipes", Service: true, Summary: "the Packets capture recipes: name, engines, path, action, expectations",
		Flags: []cliFlag{jsonFlag}},
	{Name: "packets show", Args: "NAME", Service: true, Summary: "print a capture recipe's YAML"},
	{Name: "packets run", Args: "NAME", Service: true,
		Summary: "capture a recipe's path from one node to another with its action, printing the report; exit status 0 when every expectation is seen, 1 when one is not, 2 when the capture could not start or failed",
		Flags: []cliFlag{
			{Name: "stack", Kind: "string", Value: "STACK", Help: "the stack (its name or id)"},
			{Name: "from", Kind: "string", Value: "NODE", Help: "the client node (a label or id)"},
			{Name: "to", Kind: "string", Value: "NODE", Help: "the server node, or the proxy in front of it"},
			{Name: "user", Kind: "string", Value: "USER", Help: "the account the action logs in as (default the recipe's)"},
			{Name: "password", Kind: "string", Value: "PASSWORD", Help: "its password, kept for the run only; - reads it from standard input"},
			{Name: "tls", Kind: "bool", Help: "connect with TLS even where the recipe does not"},
			{Name: "confirm", Kind: "string", Value: "NODE", Help: "the name of the node a recipe that changes the cluster acts on, typed to confirm this run"},
			{Name: "include", Kind: "string", Value: "A,B", Help: "what the path includes instead of the recipe's: directory, kdc, dns, vault, proxy, members, etcd, config, shards"},
			{Name: "seconds", Kind: "int", Value: "N", Help: "the capture's longest duration (default the recipe's)"},
			{Name: "prepare", Kind: "bool", Help: "for a directory or Kerberos login, first make what is missing on the path: the directory user (--user, default pkt-user01) and its database account, with a generated password used for this run and printed nowhere (--password is for a user that already exists)"},
			{Name: "quiet", Kind: "bool", Help: "print only the report"},
			jsonFlag,
		}},
	{Name: "packets cleanup", Args: "NAME", Service: true,
		Summary: "remove the directory user and database account Packets made for a recipe's login (only what carries its label)",
		Flags: []cliFlag{
			{Name: "stack", Kind: "string", Value: "STACK", Help: "the stack (its name or id)"},
			{Name: "from", Kind: "string", Value: "NODE", Help: "the client node (a label or id)"},
			{Name: "to", Kind: "string", Value: "NODE", Help: "the server node, or the proxy in front of it"},
			{Name: "user", Kind: "string", Value: "USER", Help: "the user prepared (default pkt-user01)"},
			jsonFlag,
		}},
	{Name: "k8s ls", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "every object of a Kubernetes cluster (a stack's, or one added by kubeconfig: its name or kc:ID) with its state, as the Kubernetes States board shows it, and what is in progress",
		Flags: []cliFlag{
			{Name: "problems", Kind: "bool", Help: "only what is broken or changing"},
			{Name: "n", Kind: "string", Value: "NAMESPACE", Help: "only this namespace"},
			jsonFlag,
		}},
	{Name: "k8s watch", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "print every change in the cluster as it happens, one line each: when, which object, what changed and what it was, changed by whom; it runs until Ctrl-C",
		Flags: []cliFlag{
			{Name: "since", Kind: "duration", Value: "10m", Help: "begin with what the recording holds of this last while"},
			{Name: "no-follow", Kind: "bool", Help: "print what is recorded (all of it, or --since) and end"},
			{Name: "events", Kind: "bool", Help: "Kubernetes events too"},
			{Name: "all", Kind: "bool", Help: "retries and counters too, which are left out otherwise"},
			{Name: "n", Kind: "string", Value: "NAMESPACE", Help: "only this namespace"},
			{Name: "until", Kind: "string", Value: "ready|KIND/NAME", Help: "end with exit status 0 once nothing is broken or changing, or once this object is healthy or finished"},
			{Name: "timeout", Kind: "duration", Value: "10m", Help: "how long --until waits before it gives up with exit status 3"},
			{Name: "json", Kind: "bool", Help: "print each change as one line of JSON"},
		}},
	{Name: "k8s why", Args: "STACK|CLUSTER [FRAME] KIND/NAME", Stack: 1, Service: true,
		Summary: "why an object is not healthy, what that rests on and what would change it, e.g. pod/cluster1-pxc-2",
		Flags: []cliFlag{
			{Name: "n", Kind: "string", Value: "NAMESPACE", Help: "its namespace, when the name is in more than one"},
			jsonFlag,
		}},
	{Name: "k8s record start", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "keep recording the cluster's changes with nobody watching",
		Flags: []cliFlag{
			{Name: "for", Kind: "duration", Value: "8h", Default: "2h", Help: "how long, from 1m to 48h"},
			jsonFlag,
		}},
	{Name: "k8s record stop", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "stop that; what is recorded stays until it is too old or the stack is removed",
		Flags:   []cliFlag{jsonFlag}},
	{Name: "k8s record status", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "whether the cluster is recorded, until when, what the recording holds, and the recordings kept of it",
		Flags:   []cliFlag{jsonFlag}},
	{Name: "k8s record export", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "write the recording to a file that Kubernetes States opens on any DBCanvas",
		Flags: []cliFlag{
			{Name: "o", Kind: "string", Value: "FILE", Help: "write to FILE (- for standard output; default: the recording's name)"},
			{Name: "since", Kind: "duration", Value: "30m", Help: "only this last while"},
			{Name: "name", Kind: "string", Value: "NAME", Help: "the recording's name (default: the cluster and its time)"},
			{Name: "keep", Kind: "bool", Help: "also keep it here, among the recordings of Kubernetes States"},
		}},
	{Name: "operator ls", Args: "[STACK]", Stack: 1, Service: true,
		Summary: "the Kubernetes operators that run in your stacks and added clusters, and whether each can be watched only or also traced and stepped",
		Flags:   []cliFlag{jsonFlag}},
	{Name: "operator passes", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "the operator's last passes (one run of a controller's Reconcile for one object), newest first: when, how long, what it did, why it ran; read from its log and metrics, without touching it",
		Flags: []cliFlag{
			{Name: "class", Kind: "string", Value: "changes|errors|quiet", Help: "only passes that changed something, that failed, or that did neither"},
			{Name: "controller", Kind: "string", Value: "NAME", Help: "only this controller, e.g. pxc-controller"},
			{Name: "object", Kind: "string", Value: "NAMESPACE/NAME", Help: "only passes over this object"},
			{Name: "n", Kind: "int", Value: "50", Default: "50", Help: "how many"},
			{Name: "all", Kind: "bool", Help: "each quiet pass on a line of its own, which are folded otherwise"},
			{Name: "follow", Kind: "bool", Help: "go on printing passes as they are seen, oldest first, until Ctrl-C"},
			{Name: "json", Kind: "bool", Help: "print JSON; with --follow one pass on each line"},
		}},
	{Name: "operator trace", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "attach the debugger, read the operator's passes by markers that pause it for a few milliseconds each, and print each pass as it ends; puts the session back afterwards",
		Flags: []cliFlag{
			{Name: "for", Kind: "duration", Value: "30s", Default: "30s", Help: "how long; 0 is until Ctrl-C"},
			{Name: "until", Kind: "string", Value: "change|error|n=5", Help: "end with exit status 0 at the first pass that changed something, that failed, or after 5 passes; exit status 3 when --for runs out first"},
			{Name: "object", Kind: "string", Value: "NAMESPACE/NAME", Help: "only passes over this object"},
			{Name: "controller", Kind: "string", Value: "NAME", Help: "only this controller"},
			{Name: "groups", Kind: "string", Value: "A,B", Help: "what to read: step, api, reads, db, exec (default what the session has on: all but reads)"},
			{Name: "full", Kind: "bool", Help: "each pass with its steps, calls and what they changed"},
			{Name: "keep", Kind: "bool", Help: "keep each printed pass for good"},
			{Name: "take", Kind: "bool", Help: "take over from somebody who is driving the session on the page"},
			{Name: "json", Kind: "bool", Help: "print each pass as one line of JSON"},
		}},
	{Name: "operator snapshot", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "pause the operator for a moment, read what every goroutine waits for, and let it run: where it is stuck",
		Flags: []cliFlag{
			{Name: "stacks", Kind: "bool", Help: "each goroutine's stack too"},
			{Name: "keep", Kind: "bool", Help: "keep the snapshot for good"},
			jsonFlag,
		}},
	{Name: "operator recipes", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "the questions there is a recipe for on this operator, and what each does to the cluster",
		Flags:   []cliFlag{jsonFlag}},
	{Name: "operator run", Args: "STACK|CLUSTER [FRAME] RECIPE", Stack: 1, Service: true,
		Summary: "run a recipe: set its markers, make its change, print the passes that follow, and take the markers off again",
		Flags: []cliFlag{
			{Name: "set", Kind: "list", Value: "NAME=VALUE", Help: "a value its change takes (repeatable)"},
			{Name: "for", Kind: "duration", Value: "1m", Default: "1m", Help: "how long to follow; 0 is until Ctrl-C"},
			{Name: "until", Kind: "string", Value: "change|error|n=5", Help: "end earlier, as operator trace does"},
			{Name: "object", Kind: "string", Value: "NAMESPACE/NAME", Help: "only passes over this object"},
			{Name: "controller", Kind: "string", Value: "NAME", Help: "only this controller"},
			{Name: "full", Kind: "bool", Help: "each pass with its steps, calls and what they changed"},
			{Name: "keep", Kind: "bool", Help: "keep each printed pass for good"},
			{Name: "take", Kind: "bool", Help: "take over from somebody who is driving the session on the page"},
			{Name: "yes", Kind: "bool", Help: "do not ask before it changes the cluster (for scripts)"},
			{Name: "json", Kind: "bool", Help: "print each pass as one line of JSON"},
		}},
	{Name: "operator do", Args: "STACK|CLUSTER [FRAME] [ACTION]", Stack: 1, Service: true,
		Summary: "make the operator reconcile: change the size, restart a pod, take a backup, … shows the kubectl lines and asks first; without ACTION it lists them",
		Flags: []cliFlag{
			{Name: "set", Kind: "list", Value: "NAME=VALUE", Help: "a value the action takes, e.g. size=5 (repeatable)"},
			{Name: "list", Kind: "bool", Help: "list the actions (needed with FRAME)"},
			{Name: "dry-run", Kind: "bool", Help: "show the kubectl lines and run nothing"},
			{Name: "yes", Kind: "bool", Help: "do not ask (for scripts)"},
			jsonFlag,
		}},
	{Name: "operator make", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "make a running operator debuggable: build it from its source and restart its pod under the debugger; the databases go on",
		Flags: []cliFlag{
			{Name: "yes", Kind: "bool", Help: "do not ask (for scripts)"},
			{Name: "deployment", Kind: "string", Value: "NAMESPACE/NAME", Help: "which operator, where the cluster runs several"},
			{Name: "no-wait", Kind: "bool", Help: "return at once; operator ls shows when it is ready"},
			{Name: "timeout", Kind: "duration", Value: "20m", Default: "20m", Help: "how long to wait before giving up with exit status 3; the build goes on"},
			jsonFlag,
		}},
	{Name: "operator unmake", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "put the operator's release build back",
		Flags: []cliFlag{
			{Name: "yes", Kind: "bool", Help: "do not ask (for scripts)"},
			{Name: "no-wait", Kind: "bool", Help: "return at once"},
			{Name: "timeout", Kind: "duration", Value: "10m", Default: "10m", Help: "how long to wait before giving up with exit status 3"},
			jsonFlag,
		}},
	{Name: "operator report", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "the debug session, or one pass, stop or snapshot of it, as Markdown for a case or a bug report; secrets are masked",
		Flags: []cliFlag{
			{Name: "pass", Kind: "string", Value: "ID", Help: "this pass (operator passes prints the ids)"},
			{Name: "stop", Kind: "string", Value: "N", Help: "this stop of the session"},
			{Name: "snapshot", Kind: "string", Value: "ID", Help: "this snapshot"},
			{Name: "o", Kind: "string", Value: "FILE", Help: "write to FILE instead of standard output"},
			jsonFlag,
		}},
	{Name: "operator markers", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "the session's markers as YAML, to keep or to use on another cluster of the same operator",
		Flags: []cliFlag{
			{Name: "o", Kind: "string", Value: "FILE", Help: "write to FILE instead of standard output"},
			{Name: "import", Kind: "string", Value: "FILE", Help: "add the markers in FILE (- for standard input) to the session"},
			jsonFlag,
		}},
	{Name: "opsummary list", Service: true, Summary: "the cluster-dump captures DBCanvas keeps, taken here or uploaded, with the id the other commands take",
		Flags: []cliFlag{jsonFlag}},
	{Name: "opsummary read", Args: "FILE|ID",
		Summary: "what is wrong in a cluster-dump, from cause to consequence, with the lines that say so; FILE is read here with no service running, ID is a kept capture",
		Flags: []cliFlag{
			opsClusterFlag,
			{Name: "problem", Kind: "string", Value: "N|ID", Help: "one problem whole, with its excerpts, what to do and what would settle it"},
			{Name: "md", Kind: "bool", Help: "print it as a note for a case, in Markdown"},
			{Name: "json", Kind: "bool", Help: "print the problem model as JSON"},
			opsFailFlag,
		}},
	{Name: "opsummary capture", Args: "STACK|CLUSTER [FRAME]", Stack: 1, Service: true,
		Summary: "take a cluster-dump of a running cluster and keep it; prints its id",
		Flags: []cliFlag{
			{Name: "n", Kind: "list", Value: "NAMESPACE", Help: "only this namespace (repeatable)"},
			{Name: "resource", Kind: "string", Value: "KIND", Help: "the collector's --resource: pxc, ps, psmdb, pg, … (default by the cluster's operator)"},
			{Name: "no-summaries", Kind: "bool", Help: "without the summary of each database, which runs statements on it"},
			{Name: "lines", Kind: "int", Value: "N", Help: "only the last N lines of each container's log"},
			{Name: "no-extra", Kind: "bool", Help: "without what DBCanvas adds: previous logs, Services, field managers"},
			{Name: "command", Kind: "bool", Help: "print the command that would run, to use elsewhere, and take nothing"},
			{Name: "no-wait", Kind: "bool", Help: "return at once"},
			{Name: "timeout", Kind: "duration", Value: "30m", Default: "30m", Help: "how long to wait before giving up with exit status 3; the capture goes on"},
			jsonFlag,
		}},
	{Name: "opsummary compare", Args: "FILE|ID FILE|ID",
		Summary: "two captures of a cluster: which problems are new, still there and gone, and what changed between them",
		Flags: []cliFlag{
			opsClusterFlag,
			{Name: "md", Kind: "bool", Help: "print Markdown"},
			jsonFlag,
			{Name: "fail-on", Kind: "string", Value: "critical|warning|note", Help: "exit status 3 when a new problem is this severe or worse"},
		}},
	{Name: "opsummary ask", Args: "FILE|ID",
		Summary: "the request to send to whoever runs the cluster: what the capture lacks, why it matters and the commands that get it",
		Flags: []cliFlag{
			opsClusterFlag,
			{Name: "problem", Kind: "string", Value: "N|ID", Help: "only what this problem needs"},
			{Name: "o", Kind: "string", Value: "FILE", Help: "write to FILE instead of standard output"},
			jsonFlag,
		}},
	{Name: "opsummary copy", Args: "FILE|ID",
		Summary: "a stack file that builds a copy of the captured cluster, for dbcanvas up -f; what differs from the original goes to standard error",
		Flags: []cliFlag{
			opsClusterFlag,
			{Name: "o", Kind: "string", Value: "FILE", Help: "write to FILE instead of standard output"},
			{Name: "json", Kind: "bool", Help: "print the file with every change and why, as JSON"},
		}},
	{Name: "opsummary still", Args: "FILE|ID [STACK|CLUSTER [FRAME]]",
		Summary: "ask a running cluster whether each problem of a kept capture is still true, with commands that only read; for a cluster elsewhere, a script to run there and what it printed",
		Flags: []cliFlag{
			opsClusterFlag,
			{Name: "script", Kind: "bool", Help: "print the script that asks, instead"},
			{Name: "o", Kind: "string", Value: "FILE", Help: "write the script to FILE"},
			{Name: "paste", Kind: "string", Value: "FILE", Help: "read what the script printed (- for standard input)"},
			jsonFlag,
			{Name: "fail-on", Kind: "string", Value: "critical|warning|note", Help: "exit status 3 when a problem this severe or worse is not fixed"},
		}},
	{Name: "opsummary report", Args: "FILE|ID [FILE|ID]",
		Summary: "a capture as a report with its excerpts and timeline, or the comparison of two; secrets appear by name only",
		Flags: []cliFlag{
			opsClusterFlag,
			{Name: "format", Kind: "string", Value: "md|pdf|json", Help: "default by the ending of -o, else md"},
			{Name: "o", Kind: "string", Value: "FILE", Help: "write to FILE instead of standard output"},
		}},
	{Name: "opsummary file", Args: "FILE|ID [PATH[:LINE]]",
		Summary: "print a file of a capture with secrets masked, or the lines around a place a problem cites (pxc/pods.yaml:2340); without PATH, list the files",
		Flags: []cliFlag{
			{Name: "around", Kind: "int", Value: "10", Default: "10", Help: "how many lines before and after LINE"},
			jsonFlag,
		}},
	{Name: "token create", Args: "NAME", Service: true,
		Summary: "an API token for a script or another user of this computer",
		Flags: []cliFlag{
			{Name: "scope", Kind: "string", Value: "read|write|admin", Default: ScopeWrite, Help: "read (look only), write (create, deploy, change) or admin (also system settings, images and the doctor); no token can create tokens"},
			{Name: "days", Kind: "int", Value: "30", Default: "30", Help: "days until it expires; 0 never expires"},
			{Name: "own-stacks", Kind: "bool", Help: "reach only the stacks this token creates"},
			{Name: "label", Kind: "list", Value: "k=v", Help: "reach only stacks with this label, which it puts on every stack it creates (repeatable)"},
			{Name: "max-ttl", Kind: "string", Value: "8h", Help: "the longest a stack it creates may live, 30m to 30d (2h, 6h, 3d, …); none extended"},
			{Name: "deny", Kind: "string", Value: "TYPE,...", Help: "node types it may not deploy, comma separated"},
		}},
	{Name: "token ls", Service: true, Summary: "list API tokens"},
	{Name: "token rm", Args: "ID", Service: true, Summary: "revoke an API token"},
	{Name: "passwords", Args: "[NAME | STACK [NODE]]", Service: true,
		Summary: "the passwords of the accounts on nodes (root, admin, …): with STACK, every account of its nodes and Kubernetes clusters; on its own, the settings new nodes get theirs from, and NAME prints one of those",
		Flags: []cliFlag{
			{Name: "all", Kind: "bool", Help: "with STACK, also the accounts only DBCanvas or an operator uses (replication, monitoring, …)"},
			idFlag, jsonFlag,
		}},
	{Name: "kinds", Args: "[KIND]",
		Summary: "the compose kinds `up --node` takes, with their options and opt. fields; with KIND, that kind and what each of its opt. fields does",
		Flags:   []cliFlag{jsonFlag}},
	{Name: "commands", Summary: "every command with its arguments and flags", Flags: []cliFlag{jsonFlag}},
	{Name: "status", Summary: "whether the dbcanvas service runs, and what keeps it up", Flags: []cliFlag{jsonFlag}},
	{Name: "stop", Summary: "stop the service (stacks keep running; it starts again with the next command that needs it)"},
	{Name: "selfupdate",
		Summary: "update this dbcanvas to the latest release: download it, check it, keep the previous one, and restart the service if it runs (nodes keep running)",
		Flags: []cliFlag{
			{Name: "check", Kind: "bool", Help: "only say whether there is a newer release, and what is new; exit status 3 when there is"},
			{Name: "yes", Kind: "bool", Help: "do not ask (for scripts)"},
			{Name: "json", Kind: "bool", Help: "print JSON instead of text; with --check or --yes"},
		}},
	{Name: "versions", Args: "[update|reset]",
		Summary: "show the version catalogue in use; update downloads the newest into the data folder, reset goes back to the built-in one"},
	{Name: "cadet validate", Args: "[DIR]",
		Summary: "check Cluster Cadet's content packs the way DBCanvas loads them (the bundled ones, or DIR), and count what they hold",
		Flags:   []cliFlag{jsonFlag}},
	{Name: "cadet new-lab", Args: "PACKDIR SKILL ID",
		Summary: "write a Cluster Cadet lab to fill in, with every required field and a solve script",
		Flags:   []cliFlag{{Name: "scope", Kind: "string", Value: "SCOPE", Default: "namespace", Help: "namespace, cluster or node"}}},
	{Name: "cadet selftest", Args: "STACK [LAB...]", Stack: 1, Service: true,
		Summary: "play labs (all of them, or the ones named) on the stack's Cluster Cadet cluster: setup, checks, solve, checks, reset",
		Flags:   []cliFlag{jsonFlag}},
	{Name: "doctor", Summary: "check Docker, images, catalogues, data folder, node passwords, networks, k3d, the bundled files and the service, and say how to fix what fails"},
	{Name: "network check", Summary: "where the next stack network would go, and what rules ranges out"},
	{Name: "rotate-key", Summary: "re-encrypt the database's secrets under a new key (stops the service while it runs; stacks keep running)"},
	{Name: "version", Summary: "print the version"},
	{Name: "help", Summary: "this help"},
}

func cliCommandByName(name string) cliCommand {
	for _, c := range cliCommands {
		if c.Name == name {
			return c
		}
	}
	panic("no command " + name + " in cliCommands")
}

// listFlag collects a repeatable flag.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error {
	*l = append(*l, v)
	return nil
}

// cmdFlags is the flag set of a command, built from its table entry.
func cmdFlags(name string) *flag.FlagSet {
	c := cliCommandByName(name)
	fs := flag.NewFlagSet("dbcanvas "+name, flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: %s\n\n%s\n", usageLine(c), strings.ReplaceAll(c.Summary, "\n", " "))
		if len(c.Flags) > 0 {
			fmt.Fprintln(fs.Output())
			fs.PrintDefaults()
		}
	}
	for _, f := range c.Flags {
		switch f.Kind {
		case "bool":
			fs.Bool(f.Name, f.Default == "true", f.Help)
		case "string":
			fs.String(f.Name, f.Default, f.Help)
		case "int":
			n, _ := strconv.Atoi(f.Default)
			fs.Int(f.Name, n, f.Help)
		case "duration":
			d, _ := time.ParseDuration(f.Default)
			fs.Duration(f.Name, d, f.Help)
		case "list":
			fs.Var(&listFlag{}, f.Name, f.Help)
		default:
			panic("flag kind " + f.Kind)
		}
	}
	return fs
}

// noArguments parses the arguments of a command that takes none: -h prints its usage, and
// anything else is a usage error rather than something ignored.
func noArguments(name string, args []string) error {
	fs := cmdFlags(name)
	if err := fs.Parse(args); err != nil {
		return flagErr(err)
	}
	if fs.NArg() > 0 {
		return usageErr(name)
	}
	return nil
}

// cliHelpAsked prints the usage of the command in args when they ask for it, and reports whether
// they did. It covers what the commands' own flag parsing does not: a command with no flags (stop,
// token rm), where -h counts anywhere, and a group of commands (token, k8s), whose members it
// lists. A command with flags takes -h itself, since there it can be a flag's value or part of a
// command to run in a node.
func cliHelpAsked(args []string) bool {
	isHelp := func(s string) bool { return s == "-h" || s == "-help" || s == "--help" }
	var words []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			break
		}
		words = append(words, a)
	}
	if len(words) == 0 || words[0] == "help" || !slices.ContainsFunc(args, isHelp) {
		return false
	}
	if as := map[string]string{"list": "ls", "password": "passwords", "tokens": "token"}[words[0]]; as != "" {
		words[0] = as
	}
	for n := min(len(words), 3); n > 0; n-- {
		name := strings.Join(words[:n], " ")
		var group []cliCommand
		for _, c := range cliCommands {
			if c.Name == name {
				if len(c.Flags) > 0 && !isHelp(args[n]) {
					return false
				}
				cmdFlags(name).Usage()
				return true
			}
			if strings.HasPrefix(c.Name, name+" ") {
				group = append(group, c)
			}
		}
		if len(group) > 0 {
			for _, c := range group {
				fmt.Fprintf(os.Stderr, "usage: %s\n    %s\n", usageLine(c), strings.ReplaceAll(c.Summary, "\n", " "))
			}
			return true
		}
	}
	return false
}

func flagString(fs *flag.FlagSet, name string) string { return fs.Lookup(name).Value.String() }
func flagBool(fs *flag.FlagSet, name string) bool     { return fs.Lookup(name).Value.String() == "true" }
func flagInt(fs *flag.FlagSet, name string) int {
	return fs.Lookup(name).Value.(flag.Getter).Get().(int)
}
func flagDuration(fs *flag.FlagSet, name string) time.Duration {
	return fs.Lookup(name).Value.(flag.Getter).Get().(time.Duration)
}
func flagList(fs *flag.FlagSet, name string) []string {
	return []string(*fs.Lookup(name).Value.(*listFlag))
}

// usageFlag is how a flag reads in the usage: [--wait], [-f FILE], [--node SPEC]...
func usageFlag(f cliFlag) string {
	dash := "--"
	if len(f.Name) == 1 {
		dash = "-"
	}
	s := dash + f.Name
	if f.Kind != "bool" {
		s += " " + f.Value
	}
	s = "[" + s + "]"
	if f.Kind == "list" {
		s += "..."
	}
	return s
}

// usageParts is a command's synopsis as unbreakable pieces: dbcanvas, its name, its
// arguments and each flag.
func usageParts(c cliCommand) []string {
	parts := []string{"dbcanvas " + c.Name}
	pre, post, dashed := strings.Cut(c.Args, " -- ")
	if !dashed {
		pre = c.Args
	}
	if pre != "" {
		parts = append(parts, pre)
	}
	// Flags go before a `--` command, after the other arguments.
	for _, f := range c.Flags {
		parts = append(parts, usageFlag(f))
	}
	if dashed {
		parts = append(parts, "-- "+post)
	}
	return parts
}

// usageLine is a command's synopsis: dbcanvas NAME ARGS [FLAGS].
func usageLine(c cliCommand) string { return strings.Join(usageParts(c), " ") }

// wrapParts joins pieces into lines of at most width, never breaking a piece.
func wrapParts(parts []string, width int, first, rest string) []string {
	var out []string
	line := first
	for _, w := range parts {
		if strings.TrimSpace(line) != "" && len(line)+1+len(w) > width {
			out = append(out, line)
			line = rest
		}
		if strings.TrimSpace(line) == "" {
			line += w
		} else {
			line += " " + w
		}
	}
	return append(out, line)
}

// wrapWords breaks s into lines of at most width, the first line indented by first, the rest by
// rest.
func wrapWords(s string, width int, first, rest string) []string {
	return wrapParts(strings.Fields(s), width, first, rest)
}

// usageText is the help, with one %s for the data folder.
func usageText() string {
	const col, width = 32, 96
	sumWidth := width - col
	var b strings.Builder
	b.WriteString("dbcanvas — database labs on Docker\n\nUsage:\n")
	pad := strings.Repeat(" ", col)
	for _, c := range cliCommands {
		if c.Hidden {
			continue
		}
		head := wrapParts(usageParts(c), width, "  ", "      ")
		var summary []string
		for _, para := range strings.Split(c.Summary, "\n") {
			for _, l := range wrapWords(para, sumWidth, "", "") {
				summary = append(summary, l)
			}
		}
		if len(head) == 1 && len(head[0]) < col-1 {
			b.WriteString(head[0] + strings.Repeat(" ", col-len(head[0])) + summary[0] + "\n")
			summary = summary[1:]
		} else {
			for _, h := range head {
				b.WriteString(h + "\n")
			}
		}
		for _, s := range summary {
			b.WriteString(pad + s + "\n")
		}
	}
	b.WriteString(`
Any command that needs the service starts it, in the background, and returns at once.
It stops by itself when no stack has containers and nothing has used it for 10 minutes.
STACK is a stack's name or id; NODE is a node's label (ps-01) or id; FRAME is a Kubernetes
cluster's label or id, needed only when the stack has several.
Exit status: 0 on success, 1 on an error, 2 for a usage error, 3 when a deploy failed;
exec exits with the command's own status.

Data folder: %s (DBCANVAS_DATA overrides it). Settings are in its config.yaml;
the service's log is dbcanvas.log there.
`)
	return strings.ReplaceAll(strings.ReplaceAll(b.String(), "%", "%%"), "%%s (DBCANVAS_DATA", "%s (DBCANVAS_DATA")
}

var cliUsage = usageText()

// cliCommandsList is `dbcanvas commands`.
func cliCommandsList(args []string) error {
	fs := cmdFlags("commands")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return usageErr("commands")
	}
	visible := []cliCommand{}
	for _, c := range cliCommands {
		if !c.Hidden {
			visible = append(visible, c)
		}
	}
	if flagBool(fs, "json") {
		return printJSON(map[string]any{"version": appVersion, "commands": visible})
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	for _, c := range visible {
		fmt.Fprintf(tw, "%s\t%s\n", usageLine(c), strings.ReplaceAll(c.Summary, "\n", " "))
	}
	return tw.Flush()
}

// cliKinds is `dbcanvas kinds`: the compose language, read from this binary (no service).
func cliKinds(args []string) error {
	fs := cmdFlags("kinds")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 1 {
		return usageErr("kinds")
	}
	doc := composeKindsDoc()
	if len(pos) == 0 && flagBool(fs, "json") {
		return printJSON(doc)
	}
	b, _ := json.Marshal(doc)
	var d struct {
		Kinds []struct {
			Kind      string          `json:"kind"`
			Cluster   bool            `json:"cluster"`
			Members   string          `json:"members"`
			Options   []string        `json:"options"`
			Needs     []string        `json:"needs"`
			About     string          `json:"about"`
			Opt       []catalogOption `json:"opt"`
			MemberOpt []catalogOption `json:"memberOpt"`
		} `json:"kinds"`
		Unsupported []map[string]string `json:"unsupported"`
		OSAliases   []string            `json:"osAliases"`
		DefaultOS   string              `json:"defaultOS"`
		Notes       []string            `json:"notes"`
	}
	json.Unmarshal(b, &d)
	sort.Slice(d.Kinds, func(i, j int) bool { return d.Kinds[i].Kind < d.Kinds[j].Kind })
	one := ""
	if len(pos) == 1 {
		one = pos[0]
		found := false
		for _, k := range d.Kinds {
			found = found || k.Kind == one
		}
		if !found {
			return fmt.Errorf("no compose kind %q — `dbcanvas kinds` lists them", one)
		}
	}
	names := func(opts []catalogOption) string {
		out := make([]string, 0, len(opts))
		for _, o := range opts {
			out = append(out, o.Field)
		}
		return strings.Join(out, ", ")
	}
	// describe prints one line per field: its type, values, default and condition, then what it does.
	describe := func(prefix string, opts []catalogOption) {
		for _, o := range opts {
			facts := []string{o.Type}
			if len(o.Values) > 0 {
				vals := make([]string, 0, len(o.Values))
				for _, v := range o.Values {
					vals = append(vals, strconv.Quote(v))
				}
				facts = append(facts, "one of "+strings.Join(vals, ", "))
			}
			if s, ok := o.Default.(string); ok {
				facts = append(facts, "default "+strconv.Quote(s))
			} else if o.Default != nil {
				facts = append(facts, fmt.Sprintf("default %v", o.Default))
			}
			if o.When != "" {
				facts = append(facts, "when "+o.When)
			}
			for _, l := range wrapWords(prefix+o.Field+" ("+strings.Join(facts, "; ")+") — "+o.Desc, 96, "      ", "          ") {
				fmt.Println(l)
			}
		}
	}
	for _, k := range d.Kinds {
		if one != "" && k.Kind != one {
			continue
		}
		if one != "" && flagBool(fs, "json") {
			// The kind's whole entry, as the full document has it.
			var all struct {
				Kinds []map[string]any `json:"kinds"`
			}
			json.Unmarshal(b, &all)
			for _, m := range all.Kinds {
				if m["kind"] == one {
					return printJSON(m)
				}
			}
		}
		for _, l := range wrapWords(k.Kind+" — "+k.About, 96, "", "    ") {
			fmt.Println(l)
		}
		if k.Members != "" {
			fmt.Printf("    members: %s\n", k.Members)
		}
		for _, l := range wrapWords("options: "+strings.Join(k.Options, ", "), 96, "    ", "      ") {
			fmt.Println(l)
		}
		for _, n := range k.Needs {
			fmt.Printf("    needs: %s\n", n)
		}
		if one != "" {
			if len(k.Opt) > 0 {
				fmt.Println("    opt.<field>=VALUE:")
				describe("opt.", k.Opt)
			}
			if len(k.MemberOpt) > 0 {
				fmt.Println("    member.<field>=VALUE, on every member:")
				describe("member.", k.MemberOpt)
			}
			continue
		}
		if len(k.Opt) > 0 {
			for _, l := range wrapWords("opt.: "+names(k.Opt), 96, "    ", "      ") {
				fmt.Println(l)
			}
		}
		if len(k.MemberOpt) > 0 {
			for _, l := range wrapWords("member.: "+names(k.MemberOpt), 96, "    ", "      ") {
				fmt.Println(l)
			}
		}
	}
	if one != "" {
		return nil
	}
	fmt.Println()
	fmt.Println("An entry is KIND[:COUNT][,OPTION=VALUE|,FLAG]..., e.g. 'pxc:3,version=8.4,os=el9,monitor'.")
	fmt.Printf("OS: %s (default %s).\n", strings.Join(d.OSAliases, ", "), d.DefaultOS)
	for _, n := range d.Notes {
		fmt.Println(n)
	}
	fmt.Println("`dbcanvas kinds KIND` says what each of a kind's opt. and member. fields does.")
	if len(d.Unsupported) > 0 {
		fmt.Println("\nNot built by compose (start from a template in the browser instead):")
		for _, u := range d.Unsupported {
			fmt.Printf("  %s: %s\n", u["kind"], u["why"])
		}
	}
	return nil
}

// printJSON writes v as indented JSON on standard output.
func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// errUsage is a usage error: exit status 2.
type errUsage struct{ msg string }

func (e errUsage) Error() string { return e.msg }

// usageErr is the usage error of one command, its synopsis.
func usageErr(name string) error {
	return errUsage{"usage: " + usageLine(cliCommandByName(name))}
}

// flagErr is a flag parse error, which the flag package has already reported with the
// command's usage: -h asked for that usage (exit 0), anything else is a usage error (exit 2).
func flagErr(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return errExit{0}
	}
	return errExit{2}
}

// errExit ends the program with a command's own exit status, having already said everything.
type errExit struct{ code int }

func (e errExit) Error() string { return fmt.Sprintf("exit status %d", e.code) }
