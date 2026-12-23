package main

// k8sdiag.go — the K3D node's Diagnostics capture: pt-k8s-debug-collector run
// against the cluster, kept on disk, and readable in Operator Summary.
//
// The collector does not run on the k3s node. It reaches the cluster over a
// kubeconfig so it does not have to, rancher/k3s is a minimal busybox image with
// no package manager, and the collector's most useful output is the per-pod
// database summary it makes by port-forwarding into a database pod and running
// pt-mysql-summary / pt-mongodb-summary / pg_gather — which need real clients. So
// a capture creates one throwaway container from dbcanvas-k8scollector on the
// stack network, writes the cluster's kubeconfig into it, runs the collector,
// reads the archive back out and removes the container. Same shape as
// gdbcore.go's mount probe.
//
// Two things about the tool that its documentation does not say, both found by
// running it rather than reading about it:
//
//   - Up to percona-toolkit 3.6 it shells out to `kubectl`, and without one on PATH
//     fails at the first step with `get namespaces: error: exec: "kubectl":
//     executable file not found`; 3.7 uses the Kubernetes API directly. The image
//     carries kubectl either way; see images/k8scollector.Dockerfile.
//   - Its flags changed in 3.7: 3.6 took Go flags (-resource, -kubeconfig, …, with
//     either one dash or two) and had no -skip-pod-summary; 3.7 takes double-dash
//     flags only, adds --skip-pod-summary and --dump-file, and names its archive
//     cluster-dump_<timestamp>.tar.gz. A capture uses double dashes and takes
//     whichever archive appeared, so both work.

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	k8sCollectDir     = "/capture"
	k8sDumpPath       = k8sCollectDir + "/cluster-dump.tar.gz"
	k8sKubeconfigPath = k8sCollectDir + "/kubeconfig.yaml"
	k8sCollectKind    = "k8scollect"
	// A capture of a large cluster port-forwards into every database pod in turn.
	// Generous on purpose.
	k8sCollectTimeout = 20 * time.Minute
)

// k8sCollectorImage is the image a capture runs in, for this installation's
// architecture. Built by `make k8scollector-image`, from percona-toolkit's source
// (see the Dockerfile).
func k8sCollectorImage() string {
	return "dbcanvas-k8scollector:debian-12-" + platformArch() + "-" + imageRelease()
}

// k8sCollectResource maps a frame's operator to the collector's -resource value.
// The two community PostgreSQL operators are not Percona's, so the collector has
// no resource mode for them: "none" still dumps every core resource, every pod
// log and the CRs it can see, which is all this summary reads anyway.
func k8sCollectResource(operator string) string {
	switch operator {
	case "pxc", "ps", "psmdb":
		return operator
	case "pg":
		// NOT "pg". The collector's `pg` mode collects the *v1* CRD group,
		// pg.percona.com, and DBCanvas installs the v2 operator, whose resources
		// live under pgv2.percona.com. Verified against a live 3.0.0 deployment:
		// `-resource pg` produced perconapgclusters.pg.percona.com.yaml holding
		// zero items while the cluster was running perfectly well, so a capture
		// taken that way silently contains no custom resources at all.
		return "pgv2"
	default:
		return "none"
	}
}

// ---------------------------------------------------------------- kept dumps

type k8sDump struct {
	ID         int64  `json:"id"`
	StackID    int64  `json:"stackId"`
	FrameID    string `json:"frameId"`
	Cluster    string `json:"cluster"`
	Operator   string `json:"operator"`
	CapturedAt string `json:"capturedAt"`
	SizeBytes  int64  `json:"sizeBytes"`
	Note       string `json:"note"`
	Path       string `json:"-"`
	StackName  string `json:"stackName,omitempty"`
	// An uploaded capture (k8suploads.go) has no stack: when it arrived and its file's name.
	UploadedAt string `json:"uploadedAt,omitempty"`
	FileName   string `json:"fileName,omitempty"`
}

// k8sDumpDir sits beside the SQLite file, like the pt-stalk archives: one volume
// holds all of dbcanvas's state, and a multi-megabyte tarball has no business in
// a database column that every backup and every read would carry.
func k8sDumpDir() string {
	dir := filepath.Dir(envOr("DB_PATH", "dbcanvas.db"))
	if dir == "" || dir == "." {
		dir = "."
	}
	return filepath.Join(dir, "k8sdumps")
}

func (s *Store) InsertK8sDump(d k8sDump) (int64, error) {
	res, err := s.db.Exec(
		`INSERT INTO k8s_dumps (stack_id, frame_id, cluster, operator, captured_at, size_bytes, note, path)
		 VALUES (?,?,?,?,?,?,?,?)`,
		d.StackID, d.FrameID, d.Cluster, d.Operator, d.CapturedAt, d.SizeBytes, d.Note, d.Path)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) K8sDumps(stackID int64, frameID string) ([]k8sDump, error) {
	rows, err := s.db.Query(
		`SELECT id, stack_id, frame_id, cluster, operator, captured_at, size_bytes, note, path
		   FROM k8s_dumps WHERE stack_id=? AND frame_id=? ORDER BY captured_at DESC, id DESC`,
		stackID, frameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanK8sDumps(rows)
}

// AllK8sDumps powers the Operator Summary picker: every dump this installation
// holds, newest first, with the stack name so a row is identifiable after the
// stack it came from is gone.
func (s *Store) AllK8sDumps() ([]k8sDump, error) {
	rows, err := s.db.Query(
		`SELECT d.id, d.stack_id, d.frame_id, d.cluster, d.operator, d.captured_at,
		        d.size_bytes, d.note, d.path, COALESCE(st.name,''), COALESCE(u.uploaded_at,''), COALESCE(u.file_name,'')
		   FROM k8s_dumps d LEFT JOIN stacks st ON st.id = d.stack_id
		   LEFT JOIN k8s_dump_uploads u ON u.dump_id = d.id
		  ORDER BY d.captured_at DESC, d.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []k8sDump
	for rows.Next() {
		var d k8sDump
		if err := rows.Scan(&d.ID, &d.StackID, &d.FrameID, &d.Cluster, &d.Operator,
			&d.CapturedAt, &d.SizeBytes, &d.Note, &d.Path, &d.StackName, &d.UploadedAt, &d.FileName); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func scanK8sDumps(rows *sql.Rows) ([]k8sDump, error) {
	var out []k8sDump
	for rows.Next() {
		var d k8sDump
		if err := rows.Scan(&d.ID, &d.StackID, &d.FrameID, &d.Cluster, &d.Operator,
			&d.CapturedAt, &d.SizeBytes, &d.Note, &d.Path); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) K8sDump(id int64) (k8sDump, error) {
	var d k8sDump
	err := s.db.QueryRow(
		`SELECT d.id, d.stack_id, d.frame_id, d.cluster, d.operator, d.captured_at, d.size_bytes, d.note, d.path,
		        COALESCE(u.uploaded_at,''), COALESCE(u.file_name,'')
		   FROM k8s_dumps d LEFT JOIN k8s_dump_uploads u ON u.dump_id = d.id WHERE d.id=?`, id).
		Scan(&d.ID, &d.StackID, &d.FrameID, &d.Cluster, &d.Operator,
			&d.CapturedAt, &d.SizeBytes, &d.Note, &d.Path, &d.UploadedAt, &d.FileName)
	return d, err
}

func (s *Store) DeleteK8sDump(id int64) error {
	if _, err := s.db.Exec(`DELETE FROM k8s_dump_uploads WHERE dump_id=?`, id); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM k8s_dumps WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- the capture

// runK8sCollect performs one capture end to end and returns the archive bytes.
// Everything it creates is torn down before it returns, including on failure.
func (a *App) runK8sCollect(ctx context.Context, st Stack, frame designFrame, server Deployment) ([]byte, error) {
	cluster := k3dDeployedCluster(st.ID, frame, server)
	kubeconfig, err := a.k3dFetchKubeconfig(ctx, server.ContainerID, cluster)
	if err != nil {
		return nil, fmt.Errorf("fetch the cluster's kubeconfig: %w", err)
	}

	eng := a.engCtx(ctx)
	if err := a.ensureImage(ctx, eng, k8sCollectorImage(), nil); err != nil {
		return nil, fmt.Errorf("the collector image: %w", err)
	}
	cid, err := eng.ContainerCreate(ctx, ContainerSpec{
		Name:      helperName("k8scollect", time.Now().UnixNano()),
		Image:     k8sCollectorImage(),
		Cmd:       []string{"sleep", strconv.Itoa(int(k8sCollectTimeout.Seconds()))},
		Network:   networkName(st.ID),
		NoRestart: true,
		Platform:  "linux/" + platformArch(),
	})
	if err != nil {
		return nil, fmt.Errorf("create the collector container: %w", err)
	}
	defer eng.ContainerRemove(context.WithoutCancel(ctx), cid)
	if err := eng.ContainerStart(ctx, cid); err != nil {
		return nil, fmt.Errorf("start the collector container: %w", err)
	}

	// The kubeconfig goes in through exec rather than a bind mount: a mount would
	// need a path on the Docker host, which is wrong under the Vagrant engine and
	// wrong again when DBCanvas is itself containerised.
	enc := base64.StdEncoding.EncodeToString([]byte(kubeconfig))
	if res, err := eng.Exec(ctx, cid, []string{"bash", "-c",
		"umask 077 && echo '" + enc + "' | base64 -d > " + k8sKubeconfigPath}, nil); err != nil || res.Code != 0 {
		return nil, fmt.Errorf("write the kubeconfig into the collector: %v %s", err, strings.TrimSpace(res.Stderr))
	}

	// Double-dash flags: percona-toolkit 3.7 takes only those, and earlier releases
	// take both. The archive is cluster-dump.tar.gz up to 3.6 and
	// cluster-dump_<timestamp>.tar.gz from 3.7; whichever was written is moved to the
	// one name this reads back.
	res, err := eng.Exec(ctx, cid, []string{"bash", "-c",
		"cd " + k8sCollectDir + " && pt-k8s-debug-collector" +
			" --kubeconfig " + k8sKubeconfigPath +
			" --resource $RESOURCE" +
			" 2>&1 | tail -40;" +
			" f=$(ls -t cluster-dump*.tar.gz 2>/dev/null | head -1);" +
			" [ -z \"$f\" ] || [ \"$f\" = cluster-dump.tar.gz ] || mv \"$f\" cluster-dump.tar.gz;" +
			" test -s " + k8sDumpPath},
		[]string{"RESOURCE=" + k8sCollectResource(frame.K3DOperator)})
	if err != nil {
		return nil, fmt.Errorf("run the collector: %w", err)
	}
	if res.Code != 0 {
		return nil, fmt.Errorf("the collector produced no archive: %s", lastLines(res.Stdout+res.Stderr, 400))
	}
	data, err := a.readContainerFile(ctx, cid, k8sDumpPath)
	if err != nil {
		return nil, fmt.Errorf("read the archive back: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("the collector's archive was empty")
	}
	return data, nil
}

// keepK8sDump writes a finished capture to disk and indexes it.
func (a *App) keepK8sDump(st Stack, frame designFrame, server Deployment, data []byte) (k8sDump, error) {
	dir := k8sDumpDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return k8sDump{}, err
	}
	now := time.Now().UTC()
	cluster := k3dDeployedCluster(st.ID, frame, server)
	name := fmt.Sprintf("clusterdump-%s-%s.tar.gz", sanitizeName(cluster), now.Format("20060102-150405"))
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return k8sDump{}, err
	}
	d := k8sDump{
		StackID: st.ID, FrameID: frame.ID, Cluster: cluster,
		Operator:   frame.K3DOperator,
		CapturedAt: now.Format(time.RFC3339), SizeBytes: int64(len(data)), Path: path,
	}
	id, err := a.store.InsertK8sDump(d)
	if err != nil {
		os.Remove(path)
		return k8sDump{}, err
	}
	d.ID = id
	a.k8sMarkCapture(d)
	return d, nil
}

// ---------------------------------------------------------------- handlers

// k8sCollectKey tracks capture state per frame, not per node: the capture is of
// the whole cluster.
func k8sCollectKey(stackID int64, frameID string) string {
	return captureKey(stackID, frameID, k8sCollectKind)
}

func (a *App) handleK8sCollectStatus(w http.ResponseWriter, r *http.Request) {
	st, frame, _, ok := a.k3dRBACContext(w, r)
	if !ok {
		return
	}
	if v, loaded := a.captures.Load(k8sCollectKey(st.ID, frame.ID)); loaded {
		writeJSON(w, http.StatusOK, v.(*captureState))
		return
	}
	// No in-memory state: a kept dump is what "done" means after a restart.
	dumps, _ := a.store.K8sDumps(st.ID, frame.ID)
	if len(dumps) > 0 {
		writeJSON(w, http.StatusOK, captureState{Status: captureDone, Name: "cluster-dump.tar.gz", Finished: dumps[0].CapturedAt})
		return
	}
	writeJSON(w, http.StatusOK, captureState{Status: captureIdle})
}

func (a *App) handleK8sCollectStart(w http.ResponseWriter, r *http.Request) {
	st, frame, dep, ok := a.k3dRBACContext(w, r)
	if !ok {
		return
	}
	if dep.State != DeployRunning {
		writeErr(w, http.StatusConflict, "the cluster's server node is not running")
		return
	}
	a.k8sStartCollect(r.Context(), st, frame, dep)
	writeJSON(w, http.StatusAccepted, map[string]any{"status": captureRunning})
}

// k8sStartCollect starts a capture in the background, and says no when one
// runs already. The bell says how it ended.
func (a *App) k8sStartCollect(ctx context.Context, st Stack, frame designFrame, dep Deployment) bool {
	key := k8sCollectKey(st.ID, frame.ID)
	if v, loaded := a.captures.Load(key); loaded && v.(*captureState).Status == captureRunning {
		return false
	}
	a.captures.Store(key, &captureState{Status: captureRunning, Started: time.Now().UTC().Format(time.RFC3339)})
	eng := a.engCtx(ctx)
	go func() {
		ctx, cancel := context.WithTimeout(withEngine(context.Background(), eng), k8sCollectTimeout)
		defer cancel()
		state := &captureState{Name: "cluster-dump.tar.gz", Finished: time.Now().UTC().Format(time.RFC3339)}
		if v, loaded := a.captures.Load(key); loaded {
			state.Started = v.(*captureState).Started
		}
		data, err := a.runK8sCollect(ctx, st, frame, dep)
		if err != nil {
			state.Status, state.Message = captureError, lastLines(err.Error(), 400)
			a.captures.Store(key, state)
			a.notifyStack(st.ID, "capture.error", "error", "Cluster dump failed",
				st.Name+": "+lastLines(err.Error(), 160), "")
			return
		}
		if _, err := a.keepK8sDump(st, frame, dep, data); err != nil {
			state.Status, state.Message = captureError, "keep the capture: "+err.Error()
			a.captures.Store(key, state)
			return
		}
		state.Status = captureDone
		state.Message = fmt.Sprintf("cluster-dump.tar.gz ready (%s)", humanBytes(float64(len(data))))
		state.Finished = time.Now().UTC().Format(time.RFC3339)
		a.captures.Store(key, state)
		// A capture is a job: it ends whether or not anybody kept its panel open, so the
		// ending is announced. Operator Summary lists it under Kept captures.
		a.notifyStack(st.ID, "capture.done", "success", "Cluster dump ready",
			st.Name+": "+state.Message+". Open it in Diagnose, Operator Summary.", "")
	}()
	return true
}

// handleK8sDumps lists the dumps kept for one cluster.
func (a *App) handleK8sDumps(w http.ResponseWriter, r *http.Request) {
	st, frame, _, ok := a.k3dRBACContext(w, r)
	if !ok {
		return
	}
	dumps, err := a.store.K8sDumps(st.ID, frame.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "list captures: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dumps": dumps})
}

// loadOwnedDump resolves a kept dump, checks the caller owns the stack it came
// from, and reads it off disk. Mirrors ptstalkarchive.go's ownedArchive, including
// its one subtlety: a dump whose stack has since been deleted stays readable by an
// admin — the whole point of keeping captures is that they outlive what they came
// from — but is not offered to anyone else.
func (a *App) loadOwnedDump(w http.ResponseWriter, r *http.Request) (k8sDump, []byte, bool) {
	_, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return k8sDump{}, nil, false
	}
	id, err := strconv.ParseInt(r.PathValue("did"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad capture id")
		return k8sDump{}, nil, false
	}
	d, err := a.store.K8sDump(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "no such capture")
		return k8sDump{}, nil, false
	}
	data, err := os.ReadFile(d.Path)
	if err != nil {
		writeErr(w, http.StatusNotFound, "the capture's file is missing from storage")
		return k8sDump{}, nil, false
	}
	return d, data, true
}

func (a *App) handleK8sDumpDownload(w http.ResponseWriter, r *http.Request) {
	d, data, ok := a.loadOwnedDump(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("attachment; filename=%q", "cluster-dump-"+sanitizeName(d.Cluster)+".tar.gz"))
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

func (a *App) handleK8sDumpDelete(w http.ResponseWriter, r *http.Request) {
	d, ok := a.k8sDumpOfPath(w, r)
	if !ok {
		return
	}
	os.Remove(d.Path)
	k8sForgetArchive(d.Path)
	if err := a.store.DeleteK8sDump(d.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "delete: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": d.ID})
}

// ---------------------------------------------------------------- summary API

func (a *App) handleOpSummaryDumps(w http.ResponseWriter, r *http.Request) {
	_, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	dumps, err := a.store.AllK8sDumps()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "list captures: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dumps": dumps})
}

// opCluster is a running Kubernetes cluster a capture can be taken from.
type opCluster struct {
	StackID   int64  `json:"stackId"`
	StackName string `json:"stackName"`
	FrameID   string `json:"frameId"`
	Cluster   string `json:"cluster"`
	Operator  string `json:"operator"`
	// Capture is the state of the capture job on this cluster: idle | running | done | error.
	Capture string `json:"capture"`
	Started string `json:"started,omitempty"`
	Message string `json:"message,omitempty"`
}

// handleOpSummaryClusters lists the clusters the Operator Summary page can capture from, so
// a capture can be started where it is read. It used to start only from deep inside the
// cluster's own panel on the canvas, and the page it fills offered a file drop and nothing
// else beside a running cluster.
func (a *App) handleOpSummaryClusters(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	out := []opCluster{}
	stacks, _ := a.store.ListStacks()
	for _, s := range stacks {
		st, err := a.store.GetStack(s.ID)
		if err != nil {
			continue
		}
		doc := buildDoc(st)
		for _, f := range doc.Frames {
			if f.Type != "k3d" {
				continue
			}
			cfg, containerID, ok := a.k3dServerConfig(st.ID, doc, f.ID)
			if !ok || containerID == "" {
				continue
			}
			c := opCluster{StackID: st.ID, StackName: st.Name, FrameID: f.ID,
				Cluster: cfg.ClusterName, Operator: f.K3DOperator, Capture: captureIdle}
			if v, loaded := a.captures.Load(k8sCollectKey(st.ID, f.ID)); loaded {
				cs := v.(*captureState)
				c.Capture, c.Started, c.Message = cs.Status, cs.Started, cs.Message
			}
			out = append(out, c)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"clusters": out})
}

func (a *App) handleOpSummaryFromDump(w http.ResponseWriter, r *http.Request) {
	d, data, ok := a.loadOwnedDump(w, r)
	if !ok {
		return
	}
	origin := "node"
	if d.UploadedAt != "" {
		origin = "upload"
	}
	m, err := a.opAnalyse(data, d.label(), origin, d.StackID, d.Cluster)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	m.CapturedAt = d.CapturedAt
	writeJSON(w, http.StatusOK, m)
}

func (a *App) handleOpSummaryUpload(w http.ResponseWriter, r *http.Request) {
	_, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	data, name, ok := k8sUploadedFile(w, r)
	if !ok {
		return
	}
	// Registered as a Log Summary bundle like any capture: an archive from a
	// cluster this installation has never seen gets the same timeline.
	m, err := a.opAnalyse(data, name, "upload", 0, "")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// Kept like a capture taken here. One that cannot be is still read, and says so.
	if d, err := a.keepK8sUpload(name, data); err != nil {
		m.NotKept = err.Error()
	} else {
		m.CapturedAt, m.DumpID = d.CapturedAt, d.ID
	}
	writeJSON(w, http.StatusOK, m)
}

// handleOpSummaryNode captures and analyses in one request — the "just tell me
// what is wrong" path from a K3D node's Diagnostics tab.
func (a *App) handleOpSummaryNode(w http.ResponseWriter, r *http.Request) {
	st, frame, dep, ok := a.k3dRBACContext(w, r)
	if !ok {
		return
	}
	if dep.State != DeployRunning {
		writeErr(w, http.StatusConflict, "the cluster's server node is not running")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), k8sCollectTimeout)
	defer cancel()
	data, err := a.runK8sCollect(ctx, st, frame, dep)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	d, keepErr := a.keepK8sDump(st, frame, dep, data)
	m, err := a.opAnalyse(data, k3dDeployedCluster(st.ID, frame, dep), "node", st.ID, st.Name)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if keepErr == nil {
		m.CapturedAt = d.CapturedAt
	}
	writeJSON(w, http.StatusOK, m)
}
