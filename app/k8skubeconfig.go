package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"sigs.k8s.io/yaml"
)

// k8skubeconfig.go: any cluster, by its kubeconfig (the source kc:<id>).
//
// A kubeconfig is a credential. It is cut down to the one context that is used, sealed with the
// database's key (encryption.go) and never sent back: the list says where the cluster is and what
// the access may read, nothing more. DBCanvas only ever sends GET with it (k8sapi.go).

const k8sClustersSchema = `
-- Clusters added to Kubernetes States by their kubeconfig (k8skubeconfig.go).
CREATE TABLE IF NOT EXISTS k8s_clusters (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  name       TEXT NOT NULL COLLATE NOCASE UNIQUE,
  server     TEXT NOT NULL,
  context    TEXT NOT NULL DEFAULT '',
  insecure   INTEGER NOT NULL DEFAULT 0,  -- its certificate is not checked
  config     TEXT NOT NULL DEFAULT '',    -- sealed
  version    TEXT NOT NULL DEFAULT '',
  cannot     TEXT NOT NULL DEFAULT '[]',  -- the kinds this access may not list
  added_at   TEXT NOT NULL,
  checked_at TEXT NOT NULL
);`

type k8sCluster struct {
	ID        int64    `json:"id"`
	Src       string   `json:"src"`
	Name      string   `json:"name"`
	Server    string   `json:"server"`
	Context   string   `json:"context,omitempty"`
	Insecure  bool     `json:"insecure,omitempty"`
	Version   string   `json:"version"`
	Cannot    []string `json:"cannot"`
	AddedAt   string   `json:"addedAt"`
	CheckedAt string   `json:"checkedAt"`
	// The recording of it, while it is being watched.
	Recording *k8sRecording `json:"recording,omitempty"`
}

const k8sKubeconfigMax = 1 << 20

// ---------------------------------------------------------------- store

func (s *Store) K8sClusters() ([]k8sCluster, error) {
	rows, err := s.db.Query(`SELECT id, name, server, context, insecure, version, cannot, added_at, checked_at FROM k8s_clusters ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []k8sCluster{}
	for rows.Next() {
		var c k8sCluster
		var cannot string
		if err := rows.Scan(&c.ID, &c.Name, &c.Server, &c.Context, &c.Insecure, &c.Version, &cannot, &c.AddedAt, &c.CheckedAt); err != nil {
			return nil, err
		}
		c.Src = fmt.Sprintf("kc:%d", c.ID)
		json.Unmarshal([]byte(cannot), &c.Cannot)
		if c.Cannot == nil {
			c.Cannot = []string{}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) K8sCluster(id int64) (k8sCluster, error) {
	list, err := s.K8sClusters()
	if err != nil {
		return k8sCluster{}, err
	}
	for _, c := range list {
		if c.ID == id {
			return c, nil
		}
	}
	return k8sCluster{}, errors.New("no such cluster")
}

var errK8sClusterName = errors.New("another cluster has that name")

// SaveK8sCluster writes a cluster; a new one has no id. conf nil keeps the stored kubeconfig.
func (s *Store) SaveK8sCluster(c k8sCluster, conf []byte) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM k8s_clusters WHERE name = ? AND id != ?`, c.Name, c.ID).Scan(&n); err != nil {
		return 0, err
	}
	if n > 0 {
		return 0, errK8sClusterName
	}
	if c.Cannot == nil {
		c.Cannot = []string{}
	}
	cannot := string(mustJSON(c.Cannot))
	if c.ID == 0 {
		res, err := tx.Exec(`INSERT INTO k8s_clusters (name, server, context, insecure, version, cannot, added_at, checked_at) VALUES (?,?,?,?,?,?,?,?)`,
			c.Name, c.Server, c.Context, c.Insecure, c.Version, cannot, c.AddedAt, c.CheckedAt)
		if err != nil {
			return 0, err
		}
		if c.ID, err = res.LastInsertId(); err != nil {
			return 0, err
		}
	} else if _, err := tx.Exec(`UPDATE k8s_clusters SET name=?, server=?, context=?, insecure=?, version=?, cannot=?, checked_at=? WHERE id=?`,
		c.Name, c.Server, c.Context, c.Insecure, c.Version, cannot, c.CheckedAt, c.ID); err != nil {
		return 0, err
	}
	if conf != nil {
		// The sealed text is bound to its row, so the row comes first.
		sealed, err := s.sealVal(aadID("k8s_clusters", "config", c.ID), string(conf))
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`UPDATE k8s_clusters SET config=? WHERE id=?`, sealed, c.ID); err != nil {
			return 0, err
		}
	}
	return c.ID, tx.Commit()
}

func (s *Store) DeleteK8sCluster(id int64) error {
	_, err := s.db.Exec(`DELETE FROM k8s_clusters WHERE id=?`, id)
	return err
}

// k8sKubeconfigOf opens the kubeconfig of kc:<id>, for the server's own use.
func (a *App) k8sKubeconfigOf(id string) (name string, conf []byte, err error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return "", nil, errors.New("bad cluster id")
	}
	var sealed string
	if err := a.store.db.QueryRow(`SELECT name, config FROM k8s_clusters WHERE id=?`, n).Scan(&name, &sealed); err != nil {
		return "", nil, errors.New("that cluster is not in the list any more")
	}
	v, err := a.store.openVal(aadID("k8s_clusters", "config", n), sealed)
	if err != nil {
		return "", nil, fmt.Errorf("the stored kubeconfig of %s cannot be opened: %w", name, err)
	}
	return name, []byte(v), nil
}

// ---------------------------------------------------------------- reading a kubeconfig

// k8sContextInfo is one context of a kubeconfig as the dialog offers it.
type k8sContextInfo struct {
	Name    string `json:"name"`
	Cluster string `json:"cluster"`
	User    string `json:"user"`
	Server  string `json:"server"`
	Problem string `json:"problem,omitempty"` // why it cannot be used
}

func k8sReadKubeconfig(conf []byte) (k8sKubeconfigDoc, error) {
	var doc k8sKubeconfigDoc
	if len(strings.TrimSpace(string(conf))) == 0 {
		return doc, errors.New("paste a kubeconfig or choose its file")
	}
	if yaml.Unmarshal(conf, &doc) != nil {
		return doc, errors.New("this is not a kubeconfig")
	}
	if len(doc.Clusters) == 0 || len(doc.Users) == 0 {
		return doc, errors.New("this kubeconfig names no cluster or no user")
	}
	if len(doc.Contexts) == 0 {
		return doc, errors.New("this kubeconfig has no context, so it does not say which user goes with which cluster")
	}
	return doc, nil
}

// k8sKubeconfigContexts lists the contexts of a kubeconfig, the current one named.
func k8sKubeconfigContexts(conf []byte) (list []k8sContextInfo, current string, err error) {
	doc, err := k8sReadKubeconfig(conf)
	if err != nil {
		return nil, "", err
	}
	for _, c := range doc.Contexts {
		in := k8sContextInfo{Name: c.Name, Cluster: c.Context.Cluster, User: c.Context.User}
		one, server, _, err := k8sOneContext(doc, c.Name)
		in.Server = server
		if err == nil {
			_, err = newK8sAPI(one, "", "", nil)
		}
		if err != nil {
			in.Problem = err.Error()
		}
		if c.Name == doc.CurrentContext {
			current = c.Name
		}
		list = append(list, in)
	}
	if current == "" {
		current = list[0].Name
	}
	return list, current, nil
}

// k8sOneContext cuts a kubeconfig down to one context: what is stored holds no other cluster's
// credentials.
func k8sOneContext(doc k8sKubeconfigDoc, name string) (conf []byte, server string, insecure bool, err error) {
	one := k8sKubeconfigDoc{CurrentContext: name}
	for _, c := range doc.Contexts {
		if c.Name == name {
			one.Contexts = append(one.Contexts, c)
			break
		}
	}
	if len(one.Contexts) == 0 {
		return nil, "", false, fmt.Errorf("the kubeconfig has no context named %q", name)
	}
	for _, c := range doc.Clusters {
		if c.Name == one.Contexts[0].Context.Cluster {
			one.Clusters = append(one.Clusters, c)
			break
		}
	}
	for _, u := range doc.Users {
		if u.Name == one.Contexts[0].Context.User {
			one.Users = append(one.Users, u)
			break
		}
	}
	if len(one.Clusters) == 0 {
		return nil, "", false, fmt.Errorf("context %q names the cluster %q, which is not in the kubeconfig", name, one.Contexts[0].Context.Cluster)
	}
	cl := one.Clusters[0].Cluster
	server, insecure = cl.Server, cl.Insecure
	if len(one.Users) == 0 {
		return nil, server, insecure, fmt.Errorf("context %q names the user %q, which is not in the kubeconfig", name, one.Contexts[0].Context.User)
	}
	if u, err := url.Parse(server); err == nil && u.Scheme == "http" && !k8sLoopback(u.Hostname()) {
		return nil, server, insecure, errors.New("this kubeconfig's address is http, so the sign-in would travel in the clear. Only an https address, or http on this machine, can be used")
	}
	conf, err = yaml.Marshal(one)
	return conf, server, insecure, err
}

func k8sLoopback(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// k8sConnectErr says why a cluster could not be reached, in words that say what to do.
func k8sConnectErr(err error, server string) error {
	host := server
	loop := false
	if u, e := url.Parse(server); e == nil && u.Host != "" {
		host, loop = u.Host, k8sLoopback(u.Hostname())
	}
	here := ""
	if loop {
		here = ". That address is the machine DBCanvas itself runs on"
	}
	var unknown x509.UnknownAuthorityError
	var name x509.HostnameError
	var invalid x509.CertificateInvalidError
	var rec tls.RecordHeaderError
	var dns *net.DNSError
	var ne net.Error
	switch code := k8sAPICode(err); {
	case code == 401:
		return errors.New("the cluster answered, but does not accept this sign-in. Its token or certificate may have expired")
	case code == 403:
		return errors.New("the cluster answered, but this access may not ask for its version")
	case code != 0:
		return fmt.Errorf("%s answered %d: %s", host, code, lastLines(err.Error(), 200))
	case errors.As(err, &name):
		return fmt.Errorf("the certificate of %s is for another name (%s). Set tls-server-name in the kubeconfig to a name it is for", host, lastLines(name.Error(), 160))
	case errors.As(err, &unknown):
		return fmt.Errorf("the certificate of %s is not signed by the authority in this kubeconfig. It may be from an earlier cluster at the same address", host)
	case errors.As(err, &invalid):
		return fmt.Errorf("the certificate of %s cannot be accepted: %s", host, invalid.Error())
	case errors.As(err, &rec), strings.Contains(err.Error(), "HTTP response to HTTPS"):
		return fmt.Errorf("%s does not speak https", host)
	case errors.As(err, &dns):
		return fmt.Errorf("the name %s cannot be found from the machine DBCanvas runs on", dns.Name)
	case errors.Is(err, syscall.ECONNREFUSED):
		return fmt.Errorf("nothing listens at %s%s", host, here)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return fmt.Errorf("%s did not answer in time. It may not be reachable from the machine DBCanvas runs on", host)
	}
	return fmt.Errorf("%s could not be reached: %s", host, k8sPlainErr(err))
}

// k8sCheckCluster connects with a kubeconfig, reads the version and tries to list one of every kind.
func k8sCheckCluster(ctx context.Context, conf []byte, server string) (version string, cannot []string, err error) {
	api, err := newK8sAPI(conf, "", "", nil)
	if err != nil {
		return "", nil, err
	}
	defer api.close()
	vctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	b, err := api.get(vctx, "/version")
	if err != nil {
		return "", nil, k8sConnectErr(err, server)
	}
	var v struct {
		GitVersion string `json:"gitVersion"`
	}
	if json.Unmarshal(b, &v) != nil || v.GitVersion == "" {
		return "", nil, errors.New("what answers at that address is not a Kubernetes API server")
	}
	lctx, cancel2 := context.WithTimeout(ctx, 30*time.Second)
	defer cancel2()
	errs := make([]error, len(k8sWatched))
	slots := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i, r := range k8sWatched {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			_, errs[i] = api.get(lctx, r.path()+"?limit=1")
		}()
	}
	wg.Wait()
	cannot, can := []string{}, 0
	for i, err := range errs {
		switch code := k8sAPICode(err); {
		case err == nil:
			can++
		case code == 401:
			return "", nil, k8sConnectErr(err, server)
		case code == 403:
			cannot = append(cannot, k8sWatched[i].Plural)
		case code == 0:
			return "", nil, k8sConnectErr(err, server)
		}
	}
	if can == 0 {
		return "", nil, errors.New("this access may not list anything across the cluster. DBCanvas reads all namespaces: give the user the cluster role view, or one that also lists nodes and volumes")
	}
	return v.GitVersion, cannot, nil
}

// ---------------------------------------------------------------- endpoints

type k8sClusterIn struct {
	Name       string `json:"name"`
	Kubeconfig string `json:"kubeconfig"`
	Context    string `json:"context"`
}

func k8sClusterBody(w http.ResponseWriter, r *http.Request) (k8sClusterIn, bool) {
	var in k8sClusterIn
	b, err := io.ReadAll(io.LimitReader(r.Body, 2*k8sKubeconfigMax+1))
	switch {
	case err != nil || (len(b) > 0 && json.Unmarshal(b, &in) != nil):
		writeErr(w, http.StatusBadRequest, "invalid request body")
	case len(in.Kubeconfig) > k8sKubeconfigMax:
		writeErr(w, http.StatusRequestEntityTooLarge, "that is too large to be a kubeconfig")
	default:
		in.Name, in.Context = strings.TrimSpace(in.Name), strings.TrimSpace(in.Context)
		if len([]rune(in.Name)) > 80 {
			writeErr(w, http.StatusBadRequest, "the name is longer than 80 characters")
			return in, false
		}
		return in, true
	}
	return in, false
}

// k8sClusterFrom checks a kubeconfig and fills what the list shows of it.
func k8sClusterFrom(ctx context.Context, in k8sClusterIn, c k8sCluster) (k8sCluster, []byte, error) {
	doc, err := k8sReadKubeconfig([]byte(in.Kubeconfig))
	if err != nil {
		return c, nil, err
	}
	if in.Context == "" {
		if _, in.Context, err = k8sKubeconfigContexts([]byte(in.Kubeconfig)); err != nil {
			return c, nil, err
		}
	}
	conf, server, insecure, err := k8sOneContext(doc, in.Context)
	if err != nil {
		return c, nil, err
	}
	if c.Version, c.Cannot, err = k8sCheckCluster(ctx, conf, server); err != nil {
		return c, nil, err
	}
	c.Context, c.Server, c.Insecure = in.Context, server, insecure
	c.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	return c, conf, nil
}

func (a *App) k8sClusterList() ([]k8sCluster, error) {
	list, err := a.store.K8sClusters()
	for i := range list {
		list[i].Recording = k8sRunningRecording(list[i].Src)
	}
	return list, err
}

// k8sRunningRecording is the recording of a cluster that is being watched now, or nil.
func k8sRunningRecording(src string) *k8sRecording {
	w := k8sWatchRunning(src)
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	r := w.recordingLocked()
	return &r
}

func (a *App) handleK8sClusters(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	list, err := a.k8sClusterList()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"clusters": list})
}

func (a *App) handleK8sClusterContexts(w http.ResponseWriter, r *http.Request) {
	in, ok := k8sClusterBody(w, r)
	if !ok {
		return
	}
	list, current, err := k8sKubeconfigContexts([]byte(in.Kubeconfig))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"contexts": list, "current": current})
}

func (a *App) handleK8sClusterAdd(w http.ResponseWriter, r *http.Request) {
	in, ok := k8sClusterBody(w, r)
	if !ok {
		return
	}
	c, conf, err := k8sClusterFrom(r.Context(), in, k8sCluster{Name: in.Name, AddedAt: time.Now().UTC().Format(time.RFC3339)})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if c.Name == "" {
		c.Name = c.Context
	}
	a.k8sClusterWrite(w, http.StatusCreated, c, conf)
}

func (a *App) k8sClusterWrite(w http.ResponseWriter, code int, c k8sCluster, conf []byte) {
	id, err := a.store.SaveK8sCluster(c, conf)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errK8sClusterName) {
			status = http.StatusConflict
		}
		writeErr(w, status, err.Error())
		return
	}
	if c, err = a.store.K8sCluster(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, code, map[string]any{"cluster": c, "src": c.Src})
}

func (a *App) k8sClusterOfPath(w http.ResponseWriter, r *http.Request) (k8sCluster, bool) {
	id, _ := strconv.ParseInt(r.PathValue("kid"), 10, 64)
	c, err := a.store.K8sCluster(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return c, false
	}
	return c, true
}

// handleK8sClusterUpdate renames a cluster, gives it a new kubeconfig, or both.
func (a *App) handleK8sClusterUpdate(w http.ResponseWriter, r *http.Request) {
	c, ok := a.k8sClusterOfPath(w, r)
	if !ok {
		return
	}
	in, ok := k8sClusterBody(w, r)
	if !ok {
		return
	}
	if in.Name == "" && in.Kubeconfig == "" {
		writeErr(w, http.StatusBadRequest, "nothing to change: give a name or a kubeconfig")
		return
	}
	if in.Name != "" {
		c.Name = in.Name
	}
	var conf []byte
	if in.Kubeconfig != "" {
		var err error
		if c, conf, err = k8sClusterFrom(r.Context(), in, c); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	a.k8sClusterWrite(w, http.StatusOK, c, conf)
	if conf != nil {
		k8sStopWatcher(c.Src) // the next look connects with the new one
	} else if wt := k8sWatchRunning(c.Src); wt != nil {
		wt.mu.Lock()
		wt.t.Label = c.Name
		wt.mu.Unlock()
	}
}

// handleK8sClusterCheck connects again and says what the access may read now.
func (a *App) handleK8sClusterCheck(w http.ResponseWriter, r *http.Request) {
	c, ok := a.k8sClusterOfPath(w, r)
	if !ok {
		return
	}
	_, conf, err := a.k8sKubeconfigOf(strconv.FormatInt(c.ID, 10))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if c.Version, c.Cannot, err = k8sCheckCluster(r.Context(), conf, c.Server); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	c.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	a.k8sClusterWrite(w, http.StatusOK, c, nil)
}

// handleK8sClusterDelete forgets a cluster: its kubeconfig and its running recording. Recordings
// that were kept stay.
func (a *App) handleK8sClusterDelete(w http.ResponseWriter, r *http.Request) {
	c, ok := a.k8sClusterOfPath(w, r)
	if !ok {
		return
	}
	if err := a.store.DeleteK8sCluster(c.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	k8sStopWatcher(c.Src)
	os.RemoveAll(k8sLiveDir(c.Src))
	writeJSON(w, http.StatusOK, map[string]any{"deleted": c.ID})
}
