package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// On-node diagnostic captures. Two kinds, gated by engine:
//
//	pg_gather (PostgreSQL: pg / patroni / repmgr / spock) — clone pg_gather, run its
//	  gather.sql against the chosen database, build the schema + report, producing
//	  GatherReport.html on the node for download.
//	pt-stalk  (MySQL family: pxc / mysql / ps / innodb) — pt-summary + pt-mysql-summary +
//	  pt-stalk (has a ~90s cooldown of sampling), tarred up on the node for download.
//
// Captures run asynchronously (pt-stalk is slow); the frontend polls the status endpoint
// and, once done, hits the download endpoint. Result files live at fixed paths so a
// download works even after an app restart (the status handler also probes the file).

const (
	pgGatherFile   = "/tmp/pg_gather/GatherReport.html"
	ptStalkFile    = "/tmp/ptstalk.tar.gz"
	captureRunning = "running"
	captureDone    = "done"
	captureError   = "error"
	captureIdle    = "idle"
)

// captureState is the status of one node's capture of a given kind.
type captureState struct {
	Status   string `json:"status"` // idle | running | done | error
	Message  string `json:"message,omitempty"`
	Database string `json:"database,omitempty"` // pg_gather target db
	Started  string `json:"started,omitempty"`
	Finished string `json:"finished,omitempty"`
	Name     string `json:"name,omitempty"` // download filename
	// A cluster-dump's: the kept capture, and what did not go as asked or was cut (opscapture.go).
	Dump     int64    `json:"dump,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

func captureKey(stackID int64, nodeID, kind string) string {
	return fmt.Sprintf("%d/%s/%s", stackID, nodeID, kind)
}

// loadRunningDBNode resolves a running node of the wanted engine ("postgres"|"mysql"),
// returning its deployment and design type. Errors are written to w.
func (a *App) loadRunningDBNode(w http.ResponseWriter, r *http.Request, wantEngine string) (Deployment, string, bool) {
	return a.loadRunningNodeWhere(w, r, func(typ string) bool { return engineForType(typ) == wantEngine })
}

// loadRunningNodeWhere is loadRunningDBNode for the node types typeOK accepts.
func (a *App) loadRunningNodeWhere(w http.ResponseWriter, r *http.Request, typeOK func(string) bool) (Deployment, string, bool) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return Deployment{}, "", false
	}
	nid := r.PathValue("nid")
	typ := nodeTypeIn(st, nid)
	if !typeOK(typ) {
		writeErr(w, http.StatusBadRequest, "this capture is not available for this node type")
		return Deployment{}, "", false
	}
	dep, err := a.store.GetDeployment(st.ID, nid)
	if err != nil || dep.ContainerID == "" {
		writeErr(w, http.StatusNotFound, "node is not deployed")
		return Deployment{}, "", false
	}
	if dep.State != DeployRunning {
		writeErr(w, http.StatusConflict, "node is not running")
		return Deployment{}, "", false
	}
	dep.StackID = st.ID
	a.stampEngine(r, st, nid)
	dep = a.reconcileContainerID(r.Context(), st.ID, nid, dep)
	return dep, typ, true
}

// fileExists reports whether a non-empty file exists in the container, on the engine
// carried by ctx (a VM for a hybrid stack's DB node, else Docker).
func (a *App) fileExists(ctx context.Context, containerID, path string) bool {
	res, err := a.engCtx(ctx).Exec(ctx, containerID, []string{"bash", "-c", "test -s " + path}, nil)
	return err == nil && res.Code == 0
}

// captureStatusFor returns the in-memory capture state, or — if none — a "done"/"idle"
// state derived from whether the result file is present on the node (so a prior capture
// survives an app restart).
func (a *App) captureStatusFor(ctx context.Context, stackID int64, nodeID, kind, containerID, file, name string) captureState {
	if v, ok := a.captures.Load(captureKey(stackID, nodeID, kind)); ok {
		return *(v.(*captureState))
	}
	if a.fileExists(ctx, containerID, file) {
		return captureState{Status: captureDone, Name: name}
	}
	return captureState{Status: captureIdle}
}

// startCapture launches a capture in the background, tracking its status in a.captures.
// eng is the node's engine (from the request context) — the goroutine outlives the
// request, so it carries the engine explicitly onto a background context.
func (a *App) startCapture(eng Engine, stackID int64, nodeID, kind, containerID, script string, env []string, database, name string, onDone ...func(context.Context)) {
	key := captureKey(stackID, nodeID, kind)
	if v, ok := a.captures.Load(key); ok && v.(*captureState).Status == captureRunning {
		return // already running
	}
	a.captures.Store(key, &captureState{Status: captureRunning, Database: database, Name: name, Started: time.Now().UTC().Format(time.RFC3339)})
	go func() {
		out, err := a.execScript(withEngine(context.Background(), eng), containerID, script, env)
		st := &captureState{Database: database, Name: name, Finished: time.Now().UTC().Format(time.RFC3339)}
		if v, ok := a.captures.Load(key); ok {
			st.Started = v.(*captureState).Started
		}
		if err != nil {
			st.Status = captureError
			st.Message = lastLines(err.Error(), 300)
			if kind == "ptstalk" {
				a.notifyStack(stackID, "capture.error", "error", "pt-stalk capture failed", name+": "+lastLines(err.Error(), 160), nodeID)
			}
		} else {
			st.Status = captureDone
			st.Message = strings.TrimSpace(out)
			// Keep the result before publishing "done": the next capture on this
			// node overwrites the file this reads, and a user who sees "done" may
			// start one immediately.
			for _, fn := range onDone {
				fn(withEngine(context.Background(), eng))
			}
			// A capture is a job: it ends whether or not its panel is still open, so the
			// ending is announced where the user is.
			if kind == "ptstalk" {
				a.notifyStack(stackID, "capture.done", "success", "pt-stalk capture ready",
					name+" is kept. Open it in Diagnose, Stalk Summary.", nodeID)
			}
		}
		a.captures.Store(key, st)
	}()
}

// serveContainerFile reads a file out of a container and serves it as a download, on
// the engine carried by ctx.
func (a *App) serveContainerFile(ctx context.Context, w http.ResponseWriter, containerID, path, name, contentType string) {
	if !a.fileExists(ctx, containerID, path) {
		writeErr(w, http.StatusNotFound, "no capture available — run it first")
		return
	}
	data, err := a.readContainerFile(ctx, containerID, path)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read capture: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

// hostnameOf reads a deployment's config hostname (best-effort).
func hostnameOf(dep Deployment) string {
	var c struct {
		Hostname string `json:"hostname"`
	}
	_ = json.Unmarshal(dep.Config, &c)
	if c.Hostname == "" {
		return "node"
	}
	return c.Hostname
}

// ------------------------------------------------------------------ pg_gather

func (a *App) handlePGGatherStatus(w http.ResponseWriter, r *http.Request) {
	dep, _, ok := a.loadRunningDBNode(w, r, "postgres")
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, a.captureStatusFor(r.Context(), dep.StackID, r.PathValue("nid"), "pggather", dep.ContainerID, pgGatherFile, "GatherReport.html"))
}

func (a *App) handlePGGatherStart(w http.ResponseWriter, r *http.Request) {
	dep, _, ok := a.loadRunningDBNode(w, r, "postgres")
	if !ok {
		return
	}
	var b struct {
		Database string `json:"database"`
	}
	if err := decode(r, &b); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	b.Database = strings.TrimSpace(b.Database)
	if !validName(b.Database) {
		writeErr(w, http.StatusBadRequest, "select a database to gather from")
		return
	}
	a.startCapture(a.engCtx(r.Context()), dep.StackID, r.PathValue("nid"), "pggather", dep.ContainerID, pgGatherScript, []string{"DB=" + b.Database}, b.Database, "GatherReport.html")
	writeJSON(w, http.StatusAccepted, map[string]any{"status": captureRunning, "database": b.Database})
}

func (a *App) handlePGGatherDownload(w http.ResponseWriter, r *http.Request) {
	dep, _, ok := a.loadRunningDBNode(w, r, "postgres")
	if !ok {
		return
	}
	a.serveContainerFile(r.Context(), w, dep.ContainerID, pgGatherFile, "GatherReport.html", "text/html; charset=utf-8")
}

// ------------------------------------------------------------------ pt-stalk

func (a *App) handlePTStalkStatus(w http.ResponseWriter, r *http.Request) {
	dep, _, ok := a.loadRunningDBNode(w, r, "mysql")
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, a.captureStatusFor(r.Context(), dep.StackID, r.PathValue("nid"), "ptstalk", dep.ContainerID, ptStalkFile, ptStalkName(dep)))
}

func (a *App) handlePTStalkStart(w http.ResponseWriter, r *http.Request) {
	dep, _, ok := a.loadRunningDBNode(w, r, "mysql")
	if !ok {
		return
	}
	nid, cid, host := r.PathValue("nid"), dep.ContainerID, hostnameOf(dep)
	a.startCapture(a.engCtx(r.Context()), dep.StackID, nid, "ptstalk", cid, ptStalkScript, nil, "", ptStalkName(dep),
		func(ctx context.Context) { a.keepPTStalkCapture(ctx, dep.StackID, nid, cid, host) })
	writeJSON(w, http.StatusAccepted, map[string]any{"status": captureRunning})
}

func (a *App) handlePTStalkDownload(w http.ResponseWriter, r *http.Request) {
	dep, _, ok := a.loadRunningDBNode(w, r, "mysql")
	if !ok {
		return
	}
	a.serveContainerFile(r.Context(), w, dep.ContainerID, ptStalkFile, ptStalkName(dep), "application/gzip")
}

func ptStalkName(dep Deployment) string { return "ptstalk-" + hostnameOf(dep) + ".tar.gz" }

// ptDigestSnippet adds the one thing pt-stalk does not collect and the Stalk
// Summary most needs: which statements did the work.
//
// pt-stalk's counters name a symptom perfectly — "126,000 rows/s are being read
// without an index" — and cannot say which query is doing it, so the reader is
// left to guess or to go back to the server, by which time the moment has
// passed. events_statements_summary_by_digest answers it directly, is a single
// cheap read of an in-memory table, and is the natural companion to a capture
// that already includes the processlist.
//
// Ordered by total rows examined rather than by time: the statement that reads
// the most is the one that decides how much of the dataset has to be in cache,
// which is the question the rest of this report is about. Failure is ignored
// throughout — performance_schema can be compiled out or disabled, and a missing
// file just omits the panel.
//
// It runs twice: once before pt-stalk ($DIGSUF=digests0) and once after (digests), so
// the page can subtract one from the other and show what ran during the capture rather
// than since the server started. The start snapshot is written outside $PTDEST and moved
// in afterwards, so nothing pt-stalk does to its destination can touch it.
//
// No SCHEMA_NAME filter: statements run without a default schema (every client that
// connects without a database, which is most of them in practice) have a NULL schema,
// and the filter dropped them all — on a lab it left the file empty.
const ptDigestSnippet = `mysql -e "SELECT SCHEMA_NAME, DIGEST_TEXT, COUNT_STAR, SUM_ROWS_EXAMINED, SUM_ROWS_SENT,
  SUM_NO_INDEX_USED, SUM_CREATED_TMP_DISK_TABLES, ROUND(SUM_TIMER_WAIT/1000000000000,3) AS TOTAL_SEC,
  ROUND(AVG_TIMER_WAIT/1000000000,3) AS AVG_MS
  FROM performance_schema.events_statements_summary_by_digest
  WHERE DIGEST_TEXT IS NOT NULL
  ORDER BY SUM_ROWS_EXAMINED DESC LIMIT 30" > "$DIGOUT/$(date +%Y_%m_%d_%H_%M_%S)-$DIGSUF" 2>>"$PTDEST/capture-errors.log" || true`

// ------------------------------------------------------------------ scripts

// pgGatherScript clones jobinau/pg_gather and runs its three-step capture: gather.sql
// against the chosen database ($DB), then load the schema + gathered data and build the
// HTML report into GatherReport.html. psql runs as the postgres OS user (peer auth); its
// path is resolved for PGDG / Debian / source (Spock) layouts. git is a fallback-install
// (it is pre-installed in the base images).
const pgGatherScript = `set -e
command -v git >/dev/null 2>&1 || { (command -v dnf >/dev/null 2>&1 && dnf -y -q install git >/dev/null 2>&1) || (apt-get update -qq >/dev/null && apt-get install -y -qq git >/dev/null) || { echo "git is not available"; exit 1; }; }
PSQL=$(command -v psql 2>/dev/null || true)
[ -n "$PSQL" ] || PSQL=$(ls /usr/pgsql-*/bin/psql /usr/lib/postgresql/*/bin/psql /usr/local/bin/psql 2>/dev/null | head -1)
[ -n "$PSQL" ] || { echo "psql not found on this node"; exit 1; }
rm -rf /tmp/pg_gather
git clone --depth 1 https://github.com/jobinau/pg_gather.git /tmp/pg_gather >/tmp/pgg-clone.log 2>&1 || { echo "git clone pg_gather failed:"; tail -6 /tmp/pgg-clone.log; exit 1; }
cd /tmp/pg_gather
chmod -R a+rX /tmp/pg_gather
runuser -u postgres -- "$PSQL" -U postgres -d "$DB" -X -f gather.sql > /tmp/pg_gather/out.tsv 2>/tmp/pgg1.log || { echo "gather.sql (db $DB) failed:"; tail -8 /tmp/pgg1.log; exit 1; }
runuser -u postgres -- "$PSQL" -U postgres -f gather_schema.sql -f /tmp/pg_gather/out.tsv >/tmp/pgg2.log 2>&1 || { echo "gather_schema failed:"; tail -8 /tmp/pgg2.log; exit 1; }
runuser -u postgres -- "$PSQL" -U postgres -X -f gather_report.sql > /tmp/pg_gather/GatherReport.html 2>/tmp/pgg3.log || { echo "gather_report failed:"; tail -8 /tmp/pgg3.log; exit 1; }
test -s /tmp/pg_gather/GatherReport.html || { echo "GatherReport.html was not produced"; exit 1; }
echo "GatherReport.html generated for database $DB ($(wc -c < /tmp/pg_gather/GatherReport.html) bytes)"`

// ptStalkScript captures pt-summary + pt-mysql-summary + pt-stalk (a ~90s sampling
// window) into a per-host directory, tarred to a fixed path for download. The pt-* tools
// are pre-installed (percona-toolkit) and authenticate to the local MySQL via /root/.my.cnf.
const ptStalkScript = `set -e
PTDEST=/tmp/ptstalk-$(uname -n)
rm -rf "$PTDEST" /tmp/ptstalk.tar.gz
mkdir -p "$PTDEST/samples"
pt-summary > "$PTDEST/pt-summary.out" 2>>"$PTDEST/capture-errors.log" || true
pt-mysql-summary --save-samples="$PTDEST/samples" > "$PTDEST/pt-mysql-summary.out" 2>>"$PTDEST/capture-errors.log" || true
DIGOUT=/tmp/ptstalk-digests0; rm -rf "$DIGOUT"; mkdir -p "$DIGOUT"; DIGSUF=digests0
` + ptDigestSnippet + `
pt-stalk --no-stalk --iterations=2 --sleep=30 --dest="$PTDEST" >>"$PTDEST/capture-errors.log" 2>&1 || true
mv "$DIGOUT"/* "$PTDEST"/ 2>/dev/null || true; rm -rf "$DIGOUT"
DIGOUT=$PTDEST; DIGSUF=digests
` + ptDigestSnippet + `
tar czf /tmp/ptstalk.tar.gz -C /tmp "$(basename "$PTDEST")"
test -s /tmp/ptstalk.tar.gz || { echo "pt-stalk archive was not produced"; exit 1; }
echo "pt-stalk archive ready ($(du -h /tmp/ptstalk.tar.gz | cut -f1))"`
