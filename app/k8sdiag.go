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
// stack network, gives it the cluster's kubeconfig, runs the collector, reads the
// archive back out and removes the container (opscapture.go). Same shape as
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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const (
	k8sCollectDir  = "/capture"
	k8sDumpPath    = k8sCollectDir + "/cluster-dump.tar.gz"
	k8sCollectKind = "k8scollect"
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
	// What was said about it, and what took it (opsarchive_keep.go). Note is its name.
	CaseRef string `json:"caseRef,omitempty"`
	Remark  string `json:"remark,omitempty"`
	Keep    bool   `json:"keep,omitempty"`    // for good: the retention setting passes it by
	Trigger string `json:"trigger,omitempty"` // "cluster1 left ready: it is initializing"
	WhenID  int64  `json:"whenId,omitempty"`  // the condition that took it
	RunID   int64  `json:"runId,omitempty"`   // the series it belongs to, and its place there
	RunN    int    `json:"runN,omitempty"`
	Missing bool   `json:"missing,omitempty"` // its file is not there any more
	// In the trash since, and why; such a one is not a capture to anybody else.
	TrashedAt  string `json:"trashedAt,omitempty"`
	TrashedWhy string `json:"trashedWhy,omitempty"`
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

const k8sDumpSelect = `SELECT d.id, d.stack_id, d.frame_id, d.cluster, d.operator, d.captured_at, d.size_bytes, d.note, d.path,
       COALESCE(st.name,''), COALESCE(u.uploaded_at,''), COALESCE(u.file_name,''),
       COALESCE(b.case_ref,''), COALESCE(b.remark,''), COALESCE(b.keep,0), COALESCE(b.trigger_text,''), COALESCE(b.when_id,0),
       COALESCE(b.run_id,0), COALESCE(b.run_n,0), COALESCE(b.trashed_at,''), COALESCE(b.trashed_why,'')
  FROM k8s_dumps d LEFT JOIN stacks st ON st.id = d.stack_id
  LEFT JOIN k8s_dump_uploads u ON u.dump_id = d.id
  LEFT JOIN k8s_dump_about b ON b.dump_id = d.id `

const k8sDumpKept = `COALESCE(b.trashed_at,'')=''`

// k8sDumpsWhere lists captures, newest first, those in the trash included unless where leaves them out.
func (s *Store) k8sDumpsWhere(where string, args ...any) ([]k8sDump, error) {
	rows, err := s.db.Query(k8sDumpSelect+where+` ORDER BY d.captured_at DESC, d.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []k8sDump
	for rows.Next() {
		var d k8sDump
		if err := rows.Scan(&d.ID, &d.StackID, &d.FrameID, &d.Cluster, &d.Operator, &d.CapturedAt, &d.SizeBytes, &d.Note, &d.Path,
			&d.StackName, &d.UploadedAt, &d.FileName, &d.CaseRef, &d.Remark, &d.Keep, &d.Trigger, &d.WhenID,
			&d.RunID, &d.RunN, &d.TrashedAt, &d.TrashedWhy); err != nil {
			return nil, err
		}
		_, err := os.Stat(d.Path)
		d.Missing = os.IsNotExist(err)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) K8sDumps(stackID int64, frameID string) ([]k8sDump, error) {
	return s.k8sDumpsWhere(`WHERE d.stack_id=? AND d.frame_id=? AND `+k8sDumpKept, stackID, frameID)
}

// AllK8sDumps powers the Operator Summary picker: every dump this installation
// holds, newest first, with the stack name so a row is identifiable after the
// stack it came from is gone.
func (s *Store) AllK8sDumps() ([]k8sDump, error) { return s.k8sDumpsWhere(`WHERE ` + k8sDumpKept) }

func (s *Store) K8sDump(id int64) (k8sDump, error) {
	l, err := s.k8sDumpsWhere(`WHERE d.id=? AND `+k8sDumpKept, id)
	if err == nil && len(l) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return k8sDump{}, err
	}
	return l[0], nil
}

func (s *Store) DeleteK8sDump(id int64) error {
	for _, t := range []string{"k8s_dump_uploads", "k8s_dump_about"} {
		if _, err := s.db.Exec(`DELETE FROM `+t+` WHERE dump_id=?`, id); err != nil {
			return err
		}
	}
	_, err := s.db.Exec(`DELETE FROM k8s_dumps WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- the capture

// The capture itself is in opscapture.go, for every kind of cluster.

// ---------------------------------------------------------------- handlers

// k8sCollectKey tracks capture state per frame, not per node: the capture is of
// the whole cluster.
func k8sCollectKey(stackID int64, frameID string) string {
	return captureKey(stackID, frameID, k8sCollectKind)
}

func (a *App) handleK8sCollectStatus(w http.ResponseWriter, r *http.Request) {
	st, frame, _, ok := a.k8sCollectContext(w, r)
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
	st, frame, dep, ok := a.k8sCollectContext(w, r)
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

// k8sStartCollect starts a whole capture of a cluster of a stack in the background, and says no when
// one runs already.
func (a *App) k8sStartCollect(ctx context.Context, st Stack, frame designFrame, dep Deployment) bool {
	return a.opsStartCapture(ctx, a.opsLiveTarget(st, frame, dep), opsCaptureOptions{Namespaces: []string{}})
}

// k8sCollectContext is k3dRBACContext for a capture, which a Kubeadm cluster can give too.
func (a *App) k8sCollectContext(w http.ResponseWriter, r *http.Request) (Stack, designFrame, Deployment, bool) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return Stack{}, designFrame{}, Deployment{}, false
	}
	frame, dep, err := a.k8sFrameAndServer(st, buildDoc(st), r.PathValue("fid"))
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return Stack{}, designFrame{}, Deployment{}, false
	}
	return st, frame, dep, true
}

// handleK8sDumps lists the dumps kept for one cluster.
func (a *App) handleK8sDumps(w http.ResponseWriter, r *http.Request) {
	st, frame, _, ok := a.k8sCollectContext(w, r)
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
// from, and that its file is there. Mirrors ptstalkarchive.go's ownedArchive, including
// its one subtlety: a dump whose stack has since been deleted stays readable by an
// admin — the whole point of keeping captures is that they outlive what they came
// from — but is not offered to anyone else.
//
// The file is not read here: a capture can be gigabytes (opsarchive.go).
func (a *App) loadOwnedDump(w http.ResponseWriter, r *http.Request) (k8sDump, bool) {
	d, ok := a.k8sDumpOfPath(w, r)
	if ok && d.Missing {
		writeErr(w, http.StatusNotFound, "the capture's file is missing from storage")
		return k8sDump{}, false
	}
	return d, ok
}

func (a *App) handleK8sDumpDownload(w http.ResponseWriter, r *http.Request) {
	d, ok := a.loadOwnedDump(w, r)
	if !ok {
		return
	}
	f, err := os.Open(d.Path)
	if err != nil {
		writeErr(w, http.StatusNotFound, "the capture's file is missing from storage")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("attachment; filename=%q", "cluster-dump-"+sanitizeName(d.Cluster)+".tar.gz"))
	http.ServeContent(w, r, "", time.Time{}, f)
}

// handleK8sDumpDelete puts a capture in the trash, where it stays for a day (opsarchive_keep.go).
func (a *App) handleK8sDumpDelete(w http.ResponseWriter, r *http.Request) {
	d, ok := a.k8sDumpOfPath(w, r)
	if !ok {
		return
	}
	if err := a.opsTrash(d, "deleted by hand"); err != nil {
		writeErr(w, http.StatusInternalServerError, "delete: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": d.ID, "until": time.Now().Add(opsTrashKeep).UTC().Format(time.RFC3339)})
}

// ---------------------------------------------------------------- summary API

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
			if f.Type != "k3d" && f.Type != "kubeadm" {
				continue
			}
			_, dep, err := a.k8sFrameAndServer(st, doc, f.ID)
			if err != nil {
				continue
			}
			name := orDefault(f.Label, f.ID)
			if f.Type == "k3d" {
				var cfg k3dConfig
				json.Unmarshal(dep.Config, &cfg)
				name = cfg.ClusterName
			} else if !a.kubeadmInitialized(withEngine(r.Context(), a.depEngine(st, dep.NodeID)), dep.ContainerID) {
				continue // nobody has run kubeadm init: there is no API server yet
			}
			c := opCluster{StackID: st.ID, StackName: st.Name, FrameID: f.ID,
				Cluster: name, Operator: f.K3DOperator, Capture: captureIdle}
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
	d, ok := a.loadOwnedDump(w, r)
	if !ok {
		return
	}
	files, err := opsReadDump(d)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	origin := "node"
	if d.UploadedAt != "" {
		origin = "upload"
	}
	m, err := a.opAnalyseFiles(files, d.label(), origin, d.StackID, d.Cluster)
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
	up, ok := a.opsReceive(w, r)
	if !ok {
		return
	}
	defer up.drop()
	// Kept like a capture taken here. One that cannot be is still read, and says so.
	d, keepErr := a.opsKeepUpload(up)
	file := d.Path
	if keepErr != nil {
		file = up.path
	}
	files, err := opsReadUpload(file, keepErr)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// Registered as a Log Summary bundle like any capture: an archive from a
	// cluster this installation has never seen gets the same timeline.
	m, err := a.opAnalyseFiles(files, up.name, "upload", 0, "")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if keepErr != nil {
		m.NotKept = keepErr.Error()
	} else {
		m.CapturedAt, m.DumpID = d.CapturedAt, d.ID
	}
	writeJSON(w, http.StatusOK, m)
}

// handleOpSummaryNode captures and analyses in one request — the "just tell me
// what is wrong" path from a K3D node's Diagnostics tab.
func (a *App) handleOpSummaryNode(w http.ResponseWriter, r *http.Request) {
	st, frame, dep, ok := a.k8sCollectContext(w, r)
	if !ok {
		return
	}
	if dep.State != DeployRunning {
		writeErr(w, http.StatusConflict, "the cluster's server node is not running")
		return
	}
	d, err := a.opsCaptureNow(r.Context(), a.opsLiveTarget(st, frame, dep), opsCaptureOptions{})
	if err != nil {
		code := http.StatusBadGateway
		if errors.Is(err, errOpsCapturing) {
			code = http.StatusConflict
		}
		writeErr(w, code, err.Error())
		return
	}
	data, err := os.ReadFile(d.Path)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read the capture: "+err.Error())
		return
	}
	m, err := a.opAnalyse(data, d.Cluster, "node", st.ID, st.Name)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	m.CapturedAt, m.DumpID = d.CapturedAt, d.ID
	writeJSON(w, http.StatusOK, m)
}
