package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"sigs.k8s.io/yaml"
)

// opddo.go: "Make it reconcile". Each action is worked out from the cluster as it is now into the
// exact kubectl lines, shown, and only then run. opddoplan.go holds what each action means for each
// operator; this file reads the cluster, runs the lines and serves the page.
//
// A new password is made here and goes to the API server in a patch on standard input: it is in no
// command line, no answer and no log.

// ---------------------------------------------------------------- what the page gets

type opdDoOption struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
	Note  string `json:"note,omitempty"`
	Off   bool   `json:"off,omitempty"` // it can be chosen, but it will not work: Note says why
}

type opdDoField struct {
	Name     string        `json:"name"`
	Label    string        `json:"label"`
	Type     string        `json:"type"` // select | number | text (Options are suggestions) | bool
	Options  []opdDoOption `json:"options,omitempty"`
	Default  string        `json:"default,omitempty"`
	Current  string        `json:"current,omitempty"` // the value it has now, when it is one value
	Hint     string        `json:"hint,omitempty"`
	Optional bool          `json:"optional,omitempty"`
	Min      int           `json:"min,omitempty"`
	Max      int           `json:"max,omitempty"`
}

type opdDoAction struct {
	ID     string       `json:"id"`
	Label  string       `json:"label"`
	Says   string       `json:"says"`          // what it is for, one sentence
	Now    string       `json:"now,omitempty"` // the current value
	Why    string       `json:"why,omitempty"` // why it is not possible now
	Fields []opdDoField `json:"fields,omitempty"`
	Danger string       `json:"danger,omitempty"` // what it can cost
	Undo   string       `json:"undo,omitempty"`   // how it is put back; "" when it cannot be
}

type opdDoChange struct {
	What string
	Was  string
	Will string
}

// String is the change as the page shows it.
func (c opdDoChange) String() string { return c.What + ": " + c.Was + " → " + c.Will }

func (c opdDoChange) MarshalJSON() ([]byte, error) { return json.Marshal(c.String()) }

// opdDoWarn is told as one text.
type opdDoWarn []string

func (w opdDoWarn) MarshalJSON() ([]byte, error) { return json.Marshal(strings.Join(w, " ")) }

type opdDoUndo struct {
	Action  string            `json:"action"`
	Args    map[string]string `json:"args"`
	Says    string            `json:"says"`
	Kubectl []string          `json:"kubectl,omitempty"`
}

type opdDoPlan struct {
	Action  string        `json:"action"`
	Kubectl []string      `json:"kubectl"` // masked
	Says    string        `json:"says"`    // what will change
	Then    []string      `json:"then"`    // what the operator will do
	Changes []opdDoChange `json:"changes"`
	Warn    opdDoWarn     `json:"warn,omitempty"`
	Undo    *opdDoUndo    `json:"undo,omitempty"`
	did     string
	ops     []opdDoOp
	back    []opdDoOp // the lines of the undo
}

// ---------------------------------------------------------------- one line

// opdDoOp is one change to the API server, as a kubectl line and as a request.
type opdDoOp struct {
	Verb   string // annotate | patch | delete | create
	Res    string // as kubectl takes it
	Path   string // the API path of the object; of the collection for create
	NS     string
	Name   string
	Type   string // patch: merge | json
	Body   any    // the patch, or the object
	Secret bool   // Body has the value: it goes in on standard input and is shown masked
}

var opdDoPlain = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

func opdDoWord(s string) string {
	if opdDoPlain.MatchString(s) {
		return s
	}
	return shellQuote(s)
}

// argv is what runs on the node, and what it reads on standard input.
func (o opdDoOp) argv() (args []string, stdin []byte) {
	args = []string{"kubectl", "-n", o.NS}
	switch o.Verb {
	case "annotate":
		args = append(args, "annotate", o.Res, o.Name)
		notes := o.Body.(map[string]string)
		for _, k := range sortedKeysOf(notes) {
			args = append(args, k+"="+notes[k])
		}
		args = append(args, "--overwrite")
	case "patch":
		args = append(args, "patch", o.Res, o.Name, "--type", o.Type)
		if o.Secret {
			return append(args, "--patch-file", "/dev/stdin"), mustJSON(o.Body)
		}
		args = append(args, "-p", string(opdDoJSON(o.Body)))
	case "delete":
		args = append(args, "delete", o.Res, o.Name, "--wait=false")
	case "create":
		b, _ := yaml.Marshal(o.Body)
		return append(args, "create", "-f", "-"), b
	}
	return args, nil
}

// line is the same as somebody would type it, with nothing secret in it.
func (o opdDoOp) line() string {
	args, stdin := o.argv()
	words := make([]string, len(args))
	for i, a := range args {
		if o.Verb == "patch" && i > 0 && args[i-1] == "-p" {
			a = k8sMaskText(a)
		}
		words[i] = opdDoWord(a)
	}
	s := strings.Join(words, " ")
	switch {
	case o.Secret:
		return "printf %s " + shellQuote(string(opdDoJSON(opdDoVeil(o.Body)))) + " | " + s
	case o.Verb == "create":
		return s + " <<'EOF'\n" + k8sMaskYAML(string(stdin), "") + "\nEOF"
	}
	return s
}

const opdDoDots = "••••••••"

// opdDoVeil replaces every value of a patch and leaves its shape.
func opdDoVeil(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = opdDoVeil(e)
		}
		return out
	case nil:
		return nil
	}
	return opdDoDots
}

// opdDoJSON leaves <, > and & as they are: the line is read by people.
func opdDoJSON(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
	return bytes.TrimRight(b.Bytes(), "\n")
}

func sortedKeysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// send makes the same change straight at the API server, for a cluster with no node of ours.
func (o opdDoOp) send(ctx context.Context, c *k8sAPI) error {
	method, ctype, body := "PATCH", "application/merge-patch+json", o.Body
	path := o.Path
	switch o.Verb {
	case "annotate":
		body = map[string]any{"metadata": map[string]any{"annotations": o.Body}}
	case "patch":
		if o.Type == "json" {
			ctype = "application/json-patch+json"
		}
	case "delete":
		method, ctype, body = "DELETE", "application/json", map[string]any{"kind": "DeleteOptions", "apiVersion": "v1", "propagationPolicy": "Background"}
	case "create":
		method, ctype = "POST", "application/json"
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.base+path+"?fieldManager=dbcanvas", bytes.NewReader(opdDoJSON(body)))
	if err != nil {
		return err
	}
	if method == "DELETE" {
		req.URL.RawQuery = ""
	}
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("Accept", "application/json")
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 == 2 {
		return nil
	}
	var st struct {
		Message string `json:"message"`
	}
	json.Unmarshal(b, &st)
	return &k8sAPIError{resp.StatusCode, k8sMaskText(orDefault(st.Message, resp.Status))}
}

// opdDoSend runs one line on the source: kubectl on the node of a stack, the API server otherwise.
func (a *App) opdDoSend(ctx context.Context, src *k8sSource, o opdDoOp) error {
	if src.Kind != "live" || a == nil || a.store == nil {
		api, err := src.API(ctx)
		if err != nil {
			return err
		}
		return o.send(ctx, api)
	}
	st, err := a.store.GetStack(src.StackID)
	if err != nil {
		return errors.New("that stack is not here any more")
	}
	ctx, cancel := context.WithTimeout(withEngine(ctx, a.depEngine(st, src.Dep.NodeID)), time.Minute)
	defer cancel()
	args, stdin := o.argv()
	env := []string{"KUBECONFIG=" + k8sKubeconfig}
	var res ExecResult
	if stdin != nil {
		res, err = a.engCtx(ctx).ExecInput(ctx, src.Dep.ContainerID, "", args, env, stdin)
	} else {
		res, err = a.engCtx(ctx).Exec(ctx, src.Dep.ContainerID, args, env)
	}
	if err != nil {
		return err
	}
	if res.Code != 0 {
		return errors.New(k8sMaskText(strings.TrimSpace(orDefault(res.Stderr, res.Stdout))))
	}
	return nil
}

// ---------------------------------------------------------------- the cluster as it is

// opdDoCR is the custom resource an operator's clusters are.
type opdDoCR struct {
	Group    string
	Versions []string
	Plural   string
	Kind     string
	Res      string // for kubectl
	Label    string // the operator
}

var opdDoCRs = map[string]opdDoCR{
	"pxc":     {"pxc.percona.com", []string{"v1"}, "perconaxtradbclusters", "PerconaXtraDBCluster", "pxc", "Percona Operator for MySQL (PXC)"},
	"ps":      {"ps.percona.com", []string{"v1", "v1alpha1"}, "perconaservermysqls", "PerconaServerMySQL", "ps", "Percona Operator for MySQL (PS)"},
	"psmdb":   {"psmdb.percona.com", []string{"v1"}, "perconaservermongodbs", "PerconaServerMongoDB", "psmdb", "Percona Operator for MongoDB"},
	"pg":      {"pgv2.percona.com", []string{"v2"}, "perconapgclusters", "PerconaPGCluster", "pg", "Percona Operator for PostgreSQL"},
	"cnpg":    {"postgresql.cnpg.io", []string{"v1"}, "clusters", "Cluster", "clusters.postgresql.cnpg.io", "CloudNativePG"},
	"pgo":     {"postgres-operator.crunchydata.com", []string{"v1beta1", "v1"}, "postgresclusters", "PostgresCluster", "postgresclusters.postgres-operator.crunchydata.com", "Crunchy Postgres for Kubernetes"},
	"everest": {"everest.percona.com", []string{"v1alpha1"}, "databaseclusters", "DatabaseCluster", "databaseclusters.everest.percona.com", "OpenEverest"},
}

// opdDoOrder: OpenEverest's own object first, since the operators' clusters under it are written by it.
var opdDoOrder = []string{"everest", "pxc", "ps", "psmdb", "pg", "cnpg", "pgo"}

// opdOperatorKey is the operator as the tables here name it.
func opdOperatorKey(op string) string {
	if op == "crunchy" {
		return "pgo"
	}
	return op
}

type opdDoPod struct {
	Name  string
	Role  string // primary | replica | ""
	Part  string // the component label
	DB    bool
	Ready bool
}

// opdDoFacts is what the actions are worked out from.
type opdDoFacts struct {
	Op       string
	Engine   string // pxc | ps | psmdb | pg : what the database is; differs from Op for the last three
	Def      opdDoCR
	Base     string // /apis/<group>/<version>
	NS, Name string
	CR       map[string]any
	Pods     []opdDoPod
	Backups  []map[string]any
	Stores   []string          // everest: BackupStorage names
	Versions []string          // everest: engine versions it offers
	Secrets  map[string]bool   // names in the namespace, of Secrets
	Owned    map[string]bool   // of those, the ones the cluster's object owns
	Users    []string          // keys of the users' Secret
	UserSec  map[string]string // pg: user -> Secret
	Images   map[string]string // the images this operator release was tested with
	Clusters []string          // ns/name of every cluster
	Now      time.Time
}

type opdDoReader interface {
	read(ctx context.Context, path, accept string) ([]byte, error)
}

func opdDoList(ctx context.Context, api opdDoReader, path string) ([]map[string]any, error) {
	b, err := api.read(ctx, path, "application/json")
	if err != nil {
		return nil, err
	}
	var l struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, err
	}
	return l.Items, nil
}

// opdAt walks maps by name and lists by index.
func opdAt(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[k]
		case int:
			l, _ := v.([]any)
			if k < 0 || k >= len(l) {
				return nil
			}
			v = l[k]
		}
	}
	return v
}

func opdDoStr(v any, path ...any) string {
	switch x := opdAt(v, path...).(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

func opdDoInt(v any, path ...any) int {
	n, _ := opdAt(v, path...).(float64)
	return int(n)
}

func opdOn(v any, path ...any) bool { b, _ := opdAt(v, path...).(bool); return b }

func opdArr(v any, path ...any) []any { l, _ := opdAt(v, path...).([]any); return l }

func opdMap(v any, path ...any) map[string]any { m, _ := opdAt(v, path...).(map[string]any); return m }

var opdBackupPlurals = map[string]string{"pxc": "perconaxtradbclusterbackups", "ps": "perconaservermysqlbackups",
	"psmdb": "perconaservermongodbbackups", "pg": "perconapgbackups", "everest": "databaseclusterbackups"}

// opdDoGather reads the cluster. want is "ns/name", empty for the only (or first) one.
func opdDoGather(ctx context.Context, api opdDoReader, op, ns, want string) (*opdDoFacts, error) {
	op = opdOperatorKey(op)
	tries := opdDoOrder
	if _, ok := opdDoCRs[op]; ok {
		tries = []string{op}
	}
	f := &opdDoFacts{Now: time.Now(), Secrets: map[string]bool{}, Owned: map[string]bool{}, UserSec: map[string]string{}}
	var all []map[string]any
	var last error
search:
	for _, o := range tries {
		for _, v := range opdDoCRs[o].Versions {
			base := "/apis/" + opdDoCRs[o].Group + "/" + v
			l, err := opdDoList(ctx, api, base+"/"+opdDoCRs[o].Plural)
			if err != nil {
				if last == nil || k8sAPICode(err) != http.StatusNotFound {
					last = err
				}
				continue
			}
			if last = nil; len(l) > 0 {
				f.Op, f.Def, f.Base, all = o, opdDoCRs[o], base, l
				break search
			}
			break
		}
	}
	if len(all) == 0 {
		if last != nil && k8sAPICode(last) != http.StatusNotFound {
			return nil, last
		}
		return nil, errors.New("there is no database cluster here for the operator to reconcile")
	}
	pick := -1
	for i, c := range all {
		id := opdDoStr(c, "metadata", "namespace") + "/" + opdDoStr(c, "metadata", "name")
		f.Clusters = append(f.Clusters, id)
		if id == want || (want == "" && pick < 0 && opdDoStr(c, "metadata", "namespace") == ns) {
			pick = i
		}
	}
	if pick < 0 {
		if want != "" {
			return nil, fmt.Errorf("there is no cluster %s", want)
		}
		pick = 0
	}
	f.CR = all[pick]
	f.NS, f.Name = opdDoStr(f.CR, "metadata", "namespace"), opdDoStr(f.CR, "metadata", "name")
	switch f.Engine = f.Op; f.Op {
	case "cnpg", "pgo":
		f.Engine = "pg"
	case "everest":
		if f.Engine = opdDoStr(f.CR, "spec", "engine", "type"); f.Engine == "postgresql" {
			f.Engine = "pg"
		}
	}

	core := "/api/v1/namespaces/" + url.PathEscape(f.NS)
	var wg sync.WaitGroup
	var mu sync.Mutex
	do := func(fn func()) { wg.Add(1); go func() { defer wg.Done(); fn() }() }
	do(func() {
		l, _ := opdDoList(ctx, api, core+"/pods")
		pods := opdDoPods(f, l)
		mu.Lock()
		f.Pods = pods
		mu.Unlock()
	})
	do(func() { // names only: the values stay where they are
		b, err := api.read(ctx, core+"/secrets", "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1, application/json")
		if err != nil {
			return
		}
		var l struct {
			Items []struct {
				Metadata struct {
					Name            string            `json:"name"`
					Labels          map[string]string `json:"labels"`
					OwnerReferences []struct {
						Kind string `json:"kind"`
					} `json:"ownerReferences"`
				} `json:"metadata"`
			} `json:"items"`
		}
		json.Unmarshal(b, &l)
		mu.Lock()
		defer mu.Unlock()
		for _, s := range l.Items {
			f.Secrets[s.Metadata.Name] = true
			for _, o := range s.Metadata.OwnerReferences {
				f.Owned[s.Metadata.Name] = f.Owned[s.Metadata.Name] || o.Kind == f.Def.Kind
			}
			lb := s.Metadata.Labels
			if u := lb["postgres-operator.crunchydata.com/pguser"]; u != "" && lb["postgres-operator.crunchydata.com/cluster"] == f.Name {
				f.UserSec[u] = s.Metadata.Name
			}
		}
	})
	if name := f.usersSecret(); name != "" {
		do(func() {
			b, err := api.read(ctx, core+"/secrets/"+url.PathEscape(name), "application/json")
			if err != nil {
				return
			}
			var s struct {
				Data map[string]json.RawMessage `json:"data"`
			}
			json.Unmarshal(b, &s)
			mu.Lock()
			f.Users = sortedKeysOf(s.Data)
			mu.Unlock()
		})
	}
	if p := opdBackupPlurals[f.Op]; p != "" {
		do(func() {
			l, _ := opdDoList(ctx, api, f.Base+"/namespaces/"+url.PathEscape(f.NS)+"/"+p)
			mu.Lock()
			f.Backups = l
			mu.Unlock()
		})
	}
	if f.Op == "everest" {
		do(func() {
			l, _ := opdDoList(ctx, api, f.Base+"/namespaces/"+url.PathEscape(f.NS)+"/backupstorages")
			e, _ := opdDoList(ctx, api, f.Base+"/namespaces/"+url.PathEscape(f.NS)+"/databaseengines")
			mu.Lock()
			defer mu.Unlock()
			for _, s := range l {
				f.Stores = append(f.Stores, opdDoStr(s, "metadata", "name"))
			}
			for _, x := range e {
				if opdDoStr(x, "spec", "type") == opdDoStr(f.CR, "spec", "engine", "type") {
					f.Versions = sortedKeysOf(opdMap(x, "status", "availableVersions", "engine"))
				}
			}
		})
	}
	wg.Wait()
	return f, ctx.Err()
}

// opdDoPods picks the cluster's pods and says what each is.
func opdDoPods(f *opdDoFacts, l []map[string]any) []opdDoPod {
	out := []opdDoPod{}
	for _, p := range l {
		lb := opdMap(p, "metadata", "labels")
		name := opdDoStr(p, "metadata", "name")
		if opdDoStr(p, "status", "phase") == "Succeeded" || opdDoStr(p, "status", "phase") == "Failed" {
			continue
		}
		mine := opdDoStr(lb, "app.kubernetes.io/instance") == f.Name || opdDoStr(lb, "postgres-operator.crunchydata.com/cluster") == f.Name || opdDoStr(lb, "cnpg.io/cluster") == f.Name
		if !mine || opdDoStr(lb, "app.kubernetes.io/component") == "operator" {
			continue
		}
		x := opdDoPod{Name: name, Part: opdDoStr(lb, "app.kubernetes.io/component")}
		switch {
		case opdDoStr(lb, "cnpg.io/cluster") != "":
			x.DB, x.Role = opdDoStr(lb, "cnpg.io/podRole") != "pooler", orDefault(opdDoStr(lb, "cnpg.io/instanceRole"), opdDoStr(lb, "role"))
		case opdDoStr(lb, "postgres-operator.crunchydata.com/cluster") != "":
			x.DB, x.Role = opdDoStr(lb, "postgres-operator.crunchydata.com/data") == "postgres", opdDoStr(lb, "postgres-operator.crunchydata.com/role")
			if x.Role == "master" {
				x.Role = "primary"
			}
		case x.Part == "mongod" || x.Part == "cfg":
			x.DB = true
			for _, rs := range opdMap(f.CR, "status", "replsets") {
				if s := opdDoStr(rs, "members", name, "stateStr"); s != "" {
					x.Role = strings.ToLower(s)
				}
			}
		case x.Part == "database" || x.Part == "pxc":
			x.DB = true
			if opdDoStr(lb, "mysql.percona.com/primary") == "true" {
				x.Role = "primary"
			}
		}
		for _, c := range opdArr(p, "status", "conditions") {
			if opdDoStr(c, "type") == "Ready" {
				x.Ready = opdDoStr(c, "status") == "True"
			}
		}
		out = append(out, x)
	}
	slices.SortFunc(out, func(a, b opdDoPod) int {
		if a.DB != b.DB {
			if a.DB {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// opdDoImages reads the operator release's own list of images (e2e-tests/release_versions).
func opdDoImages(text string) map[string]string {
	out := map[string]string{}
	for _, l := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
		if ok && strings.HasPrefix(k, "IMAGE_") && v != "" {
			out[strings.TrimPrefix(k, "IMAGE_")] = v
		}
	}
	return out
}

// opdDoFactsOf is opdDoGather for a source, with the release's images.
func (a *App) opdDoFactsOf(ctx context.Context, src *k8sSource, want string) (*opdDoFacts, error) {
	if src.target == nil {
		return nil, errors.New("this is not a running cluster, so nothing can be changed on it")
	}
	api, err := src.API(ctx)
	if err != nil {
		return nil, err
	}
	f, err := opdDoGather(ctx, api, src.Operator, src.Namespace, want)
	if err != nil {
		return nil, err
	}
	if t, _ := src.debugTarget(); t.SrcDir != "" && t.Operator == f.Op {
		text, err := a.opdDoReleaseFile(ctx, src, t)
		if err == nil {
			f.Images = opdDoImages(text)
		}
	}
	return f, nil
}

// opdDoReleases keeps the lists of images by release: a release's never changes.
var opdDoReleases sync.Map

func (a *App) opdDoReleaseFile(ctx context.Context, src *k8sSource, t k3dDebugTarget) (string, error) {
	key := t.Operator + " " + t.OperatorVer
	if s, ok := opdDoReleases.Load(key); ok {
		return s.(string), nil
	}
	st, err := a.store.GetStack(src.StackID)
	if err != nil {
		return "", err
	}
	text, err := a.k3dDebugReadSource(withEngine(ctx, a.depEngine(st, src.Dep.NodeID)), t, "e2e-tests/release_versions")
	if err == nil && t.OperatorVer != "" {
		opdDoReleases.Store(key, text)
	}
	return text, err
}

// ---------------------------------------------------------------- run

// opdDoPassword is a new password: letters and digits, which every engine and every URL takes.
func opdDoPassword() (string, error) {
	const set = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	b := make([]byte, 24)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(set))))
		if err != nil {
			return "", err
		}
		b[i] = set[n.Int64()]
	}
	return string(b), nil
}

// opdDoRun runs one action for the page, a recipe or the command line; it returns what it changed, in words.
func (a *App) opdDoRun(ctx context.Context, src *k8sSource, who, action string, args map[string]string) (string, error) {
	p, err := a.opdDoDo(ctx, src, who, action, args)
	if err != nil {
		return "", err
	}
	return p.did, nil
}

func (a *App) opdDoDo(ctx context.Context, src *k8sSource, who, action string, args map[string]string) (*opdDoPlan, error) {
	f, err := a.opdDoFactsOf(ctx, src, args["cluster"])
	if err != nil {
		return nil, err
	}
	p, err := f.plan(action, args)
	if err != nil {
		return nil, err
	}
	for i, o := range p.ops {
		if err := a.opdDoSend(ctx, src, o); err != nil {
			a.opdDoLog(src, who, action, "failed: "+err.Error())
			if i > 0 {
				return nil, fmt.Errorf("line %d of %d failed, the ones before it are done: %w", i+1, len(p.ops), err)
			}
			return nil, err
		}
	}
	a.opdDoLog(src, who, action, p.did)
	return p, nil
}

// opdDoLog records who did what: in the audit log, the server's log and the session's.
func (a *App) opdDoLog(src *k8sSource, who, action, text string) {
	text = k8sMaskText(text)
	log.Printf("operator debugger: %s on %s: %s: %s", who, src.ID, action, text)
	if a == nil || a.store == nil {
		return
	}
	a.store.AuditAdd(auditEntry{Who: who, Action: "opdebug.do." + action, Target: src.ID, Detail: text})
	a.opdSay(src, who, text)
}

// ---------------------------------------------------------------- HTTP

// opdPost reads a POST's JSON and its source, which may stand in the URL or in the body.
func (a *App) opdPost(w http.ResponseWriter, r *http.Request, into any) (*k8sSource, bool) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err == nil && len(bytes.TrimSpace(b)) > 0 {
		err = json.Unmarshal(b, into)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "the request is not JSON: "+err.Error())
		return nil, false
	}
	var s struct {
		Src string `json:"src"`
	}
	json.Unmarshal(b, &s)
	if s.Src != "" && r.URL.Query().Get("src") == "" {
		q := r.URL.Query()
		q.Set("src", s.Src)
		r2 := r.Clone(r.Context())
		r2.URL.RawQuery = q.Encode()
		r = r2
	}
	return a.k8sSource(w, r)
}

type opdDoArgs map[string]string

// UnmarshalJSON takes numbers and booleans too: args is what a form holds.
func (m *opdDoArgs) UnmarshalJSON(b []byte) error {
	var raw map[string]any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&raw); err != nil {
		return err
	}
	*m = opdDoArgs{}
	for k, v := range raw {
		switch v.(type) {
		case nil:
		case string, bool, json.Number:
			(*m)[k] = fmt.Sprint(v)
		default:
			return fmt.Errorf("args.%s is not a plain value", k)
		}
	}
	return nil
}

func (a *App) handleOpdDo(w http.ResponseWriter, r *http.Request) {
	src, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	f, err := a.opdDoFactsOf(r.Context(), src, r.URL.Query().Get("cluster"))
	if err != nil {
		writeErr(w, http.StatusConflict, k8sMaskText(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"operator": f.Op, "operatorLabel": f.Def.Label, "kind": f.Def.Kind,
		"cluster": f.NS + "/" + f.Name, "clusters": f.Clusters, "actions": f.actions()})
}

type opdDoRequest struct {
	Action string    `json:"action"`
	Args   opdDoArgs `json:"args"`
}

func (a *App) handleOpdDoPreview(w http.ResponseWriter, r *http.Request) {
	var q opdDoRequest
	src, ok := a.opdPost(w, r, &q)
	if !ok {
		return
	}
	f, err := a.opdDoFactsOf(r.Context(), src, q.Args["cluster"])
	if err == nil {
		var p *opdDoPlan
		if p, err = f.plan(q.Action, q.Args); err == nil {
			writeJSON(w, http.StatusOK, p)
			return
		}
	}
	writeErr(w, http.StatusConflict, k8sMaskText(err.Error()))
}

func (a *App) handleOpdDoRun(w http.ResponseWriter, r *http.Request) {
	var q opdDoRequest
	src, ok := a.opdPost(w, r, &q)
	if !ok {
		return
	}
	_, who := a.auditWho(r)
	p, err := a.opdDoDo(r.Context(), src, who, q.Action, q.Args)
	if err != nil {
		writeErr(w, http.StatusConflict, k8sMaskText(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "says": p.did + ".", "kubectl": p.Kubectl, "undo": p.Undo, "then": p.Then, "at": time.Now().UnixMilli()})
}
