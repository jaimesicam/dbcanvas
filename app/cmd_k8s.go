package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/coder/websocket"
)

// cmd_k8s.go — `dbcanvas k8s`: Kubernetes States from the command line. `ls` is the board, `watch`
// the journal as it is written, `why` the reading of one object and `record` the recorder. They
// read what the page reads (k8ssource.go), so both say the same.

func cliK8s(args []string) error {
	sub := at(args, 0)
	if len(args) > 0 {
		args = args[1:]
	}
	switch sub {
	case "ls", "list":
		return cliK8sLs(args)
	case "watch":
		return cliK8sWatch(args)
	case "why":
		return cliK8sWhy(args)
	case "record":
		sub = at(args, 0)
		if len(args) > 0 {
			args = args[1:]
		}
		switch sub {
		case "start":
			return cliK8sRecordStart(args)
		case "stop":
			return cliK8sRecordStop(args)
		case "status":
			return cliK8sRecordStatus(args)
		case "export":
			return cliK8sRecordExport(args)
		}
		return errUsage{"usage: dbcanvas k8s record start|stop|status|export STACK|CLUSTER [FRAME] … (dbcanvas help lists their arguments)"}
	}
	return errUsage{"usage: dbcanvas k8s ls|watch|why|record … (dbcanvas help lists their arguments)"}
}

// k8sCLITarget is the cluster a command names.
type k8sCLITarget struct {
	Src   string
	Label string
}

func (t k8sCLITarget) path(endpoint string, q url.Values) string {
	if q == nil {
		q = url.Values{}
	}
	q.Set("src", t.Src)
	return "/api/k8sstates/" + endpoint + "?" + q.Encode()
}

// findK8sAdded finds a cluster that was added by kubeconfig, by kc:<id> or its name.
func (c ctl) findK8sAdded(ref string) (t k8sCLITarget, ok bool, err error) {
	var d struct {
		Clusters []k8sCluster `json:"clusters"`
	}
	if err := c.do("GET", "/api/k8sstates/clusters", nil, &d); err != nil {
		return t, false, err
	}
	for _, same := range []func(k k8sCluster) bool{
		func(k k8sCluster) bool { return k.Src == ref || k.Name == ref },
		func(k k8sCluster) bool { return strings.EqualFold(k.Name, ref) },
	} {
		for _, k := range d.Clusters {
			if same(k) {
				return k8sCLITarget{Src: k.Src, Label: k.Name}, true, nil
			}
		}
	}
	return t, false, nil
}

// findK8s resolves STACK and the optional FRAME: the stack's only Kubernetes cluster when FRAME
// is not given. Where no stack has the name, it is that of a cluster added by kubeconfig.
func (c ctl) findK8s(stack, frame string) (k8sCLITarget, error) {
	added := strings.HasPrefix(stack, "kc:")
	st, err := Stack{}, error(nil)
	if !added {
		st, err = c.findStack(stack)
	}
	if added || err != nil {
		t, ok, kerr := c.findK8sAdded(stack)
		switch {
		case kerr != nil && added:
			return k8sCLITarget{}, kerr
		case ok && frame != "":
			return k8sCLITarget{}, fmt.Errorf("%s is one cluster, added by kubeconfig: leave out %q", t.Label, frame)
		case ok:
			return t, nil
		case added:
			return k8sCLITarget{}, fmt.Errorf("no cluster %s was added by kubeconfig", stack)
		case kerr == nil && strings.HasPrefix(err.Error(), "no stack"):
			err = fmt.Errorf("no stack called %q, and no cluster of that name added by kubeconfig", stack)
		}
		return k8sCLITarget{}, err
	}
	// Only the clusters of stacks are containers; one added by kubeconfig answers without Docker.
	if err := dockerGate(c); err != nil {
		return k8sCLITarget{}, err
	}
	var d struct {
		Design struct {
			Frames []struct{ ID, Type, Label string } `json:"frames"`
		} `json:"design"`
	}
	if err := c.do("GET", fmt.Sprintf("/api/stacks/%d", st.ID), nil, &d); err != nil {
		return k8sCLITarget{}, err
	}
	var found []k8sCLITarget
	var labels []string
	for _, f := range d.Design.Frames {
		if f.Type != "k3d" && f.Type != "kubeadm" {
			continue
		}
		label := firstNonEmpty(f.Label, f.ID)
		labels = append(labels, label)
		found = append(found, k8sCLITarget{Src: fmt.Sprintf("live:%d/%s", st.ID, f.ID), Label: st.Name + " · " + label})
	}
	switch {
	case len(found) == 0:
		return k8sCLITarget{}, fmt.Errorf("%s has no Kubernetes cluster", st.Name)
	case frame == "" && len(found) == 1:
		return found[0], nil
	case frame == "":
		return k8sCLITarget{}, fmt.Errorf("%s has %d Kubernetes clusters; name one: %s", st.Name, len(found), strings.Join(labels, ", "))
	}
	for i, t := range found {
		if labels[i] == frame || strings.HasSuffix(t.Src, "/"+frame) {
			return t, nil
		}
	}
	for i, t := range found {
		if strings.EqualFold(labels[i], frame) {
			return t, nil
		}
	}
	return k8sCLITarget{}, fmt.Errorf("%s has no Kubernetes cluster %q; it has: %s", st.Name, frame, strings.Join(labels, ", "))
}

// k8sCLITone is a card's colour in a word.
func k8sCLITone(tone string) string {
	switch tone {
	case toneOK:
		return "healthy"
	case toneWarn:
		return "changing"
	case toneBad:
		return "broken"
	case toneDone:
		return "finished"
	}
	return "-"
}

func k8sCLIWrong(tone string) bool { return tone == toneWarn || tone == toneBad }

// k8sCLIText makes a cluster's text safe and short for one line of a terminal; max 0 keeps it whole.
func k8sCLIText(s string, max int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); max > 0 && len(r) > max {
		s = string(r[:max-1]) + "…"
	}
	return s
}

func k8sCLIRef(kind, ns, name string) string {
	if ns != "" {
		name = ns + "/" + name
	}
	return k8sCLIText(kind+" "+name, 0)
}

// k8sCLITime is a moment in this computer's zone, with its day when that is not today.
func k8sCLITime(ms int64) string {
	t := time.UnixMilli(ms)
	if y, d := t.Year(), t.YearDay(); y != time.Now().Year() || d != time.Now().YearDay() {
		return t.Format("2006-01-02 15:04:05")
	}
	return t.Format("15:04:05")
}

// k8sCLIAge is a length of time in its largest unit, as kubectl prints one.
func k8sCLIAge(d time.Duration) string {
	switch {
	case d < 0:
		return "0s"
	case d < 2*time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < 2*time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// ---------------------------------------------------------------- ls

func cliK8sLs(args []string) error {
	fs := cmdFlags("k8s ls")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageErr("k8s ls")
	}
	problems, ns := flagBool(fs, "problems"), flagString(fs, "n")
	return withDBCanvas(func(c ctl) error {
		t, err := c.findK8s(pos[0], at(pos, 1))
		if err != nil {
			return err
		}
		raw, err := c.raw("GET", t.path("board", nil), nil)
		if err != nil {
			return err
		}
		show := func(o k3dStateObj) bool {
			return (ns == "" || o.Namespace == ns) && (!problems || k8sCLIWrong(o.Tone))
		}
		if flagBool(fs, "json") {
			return k8sCLIBoardJSON(raw, show)
		}
		var b k8sBoard
		if err := json.Unmarshal(raw, &b); err != nil {
			return err
		}
		k8sCLIBoard(os.Stdout, t, b, show, problems)
		return nil
	})
}

// k8sCLIBoardJSON prints the board as the API gives it, with only the objects asked for.
func k8sCLIBoardJSON(raw []byte, show func(k3dStateObj) bool) error {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	var objs []json.RawMessage
	if err := json.Unmarshal(doc["objects"], &objs); err != nil {
		return err
	}
	kept := []json.RawMessage{}
	for _, j := range objs {
		var o k3dStateObj
		if json.Unmarshal(j, &o) == nil && show(o) {
			kept = append(kept, j)
		}
	}
	var err error
	if doc["objects"], err = json.Marshal(kept); err != nil {
		return err
	}
	return printJSON(doc)
}

func k8sCLIBoard(w io.Writer, t k8sCLITarget, b k8sBoard, show func(k3dStateObj) bool, problems bool) {
	now, _ := time.Parse(time.RFC3339Nano, b.At)
	var rows [][]string
	for _, o := range b.Objects {
		if !show(o) {
			continue
		}
		about := o.Summary
		if r := b.Roles[o.UID]; r.Text != "" {
			about = strings.Trim(about+"; "+r.Text, "; ")
		}
		// An affects note is the other end of somebody else's because.
		for _, n := range b.Notes[o.UID] {
			if n.Kind != "affects" {
				about = strings.Trim(about+"; "+n.Text, "; ")
			}
		}
		age := "-"
		if made, err := time.Parse(time.RFC3339, o.CreatedAt); err == nil && !now.IsZero() {
			age = k8sCLIAge(now.Sub(made))
		}
		rows = append(rows, []string{o.Kind, firstNonEmpty(o.Namespace, "-"), o.Name, k8sCLITone(o.Tone), age,
			firstNonEmpty(o.Node, "-"), firstNonEmpty(k8sCLIText(about, 160), "-")})
	}
	switch {
	case len(rows) > 0:
		cliTable(w, false, []string{"KIND", "NAMESPACE", "NAME", "STATE", "AGE", "NODE", "ABOUT"}, rows)
	case problems:
		fmt.Fprintf(w, "Nothing is broken or changing in %s.\n", t.Label)
	default:
		fmt.Fprintf(w, "There is nothing to show in %s.\n", t.Label)
	}
	head := "\nIn progress:"
	for _, op := range b.Operations {
		if op.Ended != 0 {
			continue
		}
		line := k8sCLIText(op.Title, 0)
		if !op.Seen {
			line = "looks like: " + line
		}
		if op.Since > 0 {
			line += ", since " + k8sCLITime(op.Since)
		}
		if op.Wait != "" {
			line += ". " + k8sCLIText(op.Wait, 0)
		}
		if head != "" {
			fmt.Fprintln(w, head)
			head = ""
		}
		fmt.Fprintln(w, "  "+line)
	}
	for _, x := range b.Warnings {
		fmt.Fprintln(os.Stderr, "note:", k8sCLIText(x, 0))
	}
}

// ---------------------------------------------------------------- why

// k8sCLIKinds are the short names kubectl and the operators have for the kinds on a board.
var k8sCLIKinds = map[string]string{"po": "Pod", "sts": "StatefulSet", "deploy": "Deployment", "rs": "ReplicaSet", "ds": "DaemonSet",
	"cj": "CronJob", "pvc": "PersistentVolumeClaim", "pv": "PersistentVolume", "svc": "Service", "no": "Node", "pdb": "PodDisruptionBudget",
	"cm": "ConfigMap", "sa": "ServiceAccount", "ing": "Ingress", "hpa": "HorizontalPodAutoscaler", "netpol": "NetworkPolicy",
	"sc": "StorageClass", "ns": "Namespace", "pxc": "PerconaXtraDBCluster", "ps": "PerconaServerMySQL", "psmdb": "PerconaServerMongoDB",
	"pg": "PerconaPGCluster"}

// k8sCLIIsKind: ref names the kind as kubectl takes it: in any case, singular, plural or short, with or
// without its group.
func k8sCLIIsKind(kind, ref string) bool {
	ref, _, _ = strings.Cut(strings.ToLower(ref), ".")
	kind = strings.ToLower(kind)
	return ref == kind || ref == kind+"s" || ref == kind+"es" || strings.HasSuffix(kind, "y") && ref == strings.TrimSuffix(kind, "y")+"ies" ||
		strings.ToLower(k8sCLIKinds[ref]) == kind
}

// k8sCLIFind is the object KIND/NAME on a board.
func k8sCLIFind(objs []k3dStateObj, ref, ns string) (k3dStateObj, error) {
	kind, name, _ := strings.Cut(ref, "/")
	var found []k3dStateObj
	var places, others []string
	for _, o := range objs {
		if !k8sCLIIsKind(o.Kind, kind) || (ns != "" && o.Namespace != ns) {
			continue
		}
		if o.Name == name {
			found = append(found, o)
			places = append(places, o.Namespace)
		} else if len(others) < 12 {
			others = append(others, o.Name)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return k3dStateObj{}, fmt.Errorf("%s is in %d namespaces; choose one with -n: %s", ref, len(found), strings.Join(places, ", "))
	}
	where := "the cluster"
	if ns != "" {
		where = "namespace " + ns
	}
	if len(others) == 0 {
		return k3dStateObj{}, fmt.Errorf("there is no %s in %s, nor anything else of that kind", ref, where)
	}
	return k3dStateObj{}, fmt.Errorf("there is no %s in %s; it has: %s", ref, where, strings.Join(others, ", "))
}

// k8sCLIIsRef: KIND/NAME, both given.
func k8sCLIIsRef(s string) bool {
	kind, name, ok := strings.Cut(s, "/")
	return ok && kind != "" && name != "" && !strings.Contains(name, "/")
}

func cliK8sWhy(args []string) error {
	fs := cmdFlags("k8s why")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 2 || len(pos) > 3 {
		return usageErr("k8s why")
	}
	ref, frame := pos[len(pos)-1], ""
	if len(pos) == 3 {
		frame = pos[1]
	}
	if !k8sCLIIsRef(ref) {
		return errUsage{fmt.Sprintf("name the object as KIND/NAME, such as pod/cluster1-pxc-0, not %q", ref)}
	}
	return withDBCanvas(func(c ctl) error {
		t, err := c.findK8s(pos[0], frame)
		if err != nil {
			return err
		}
		var b struct {
			Objects []k3dStateObj `json:"objects"`
		}
		if err := c.do("GET", t.path("board", nil), nil, &b); err != nil {
			return err
		}
		o, err := k8sCLIFind(b.Objects, ref, flagString(fs, "n"))
		if err != nil {
			return err
		}
		raw, err := c.raw("GET", t.path("why", url.Values{"uid": {o.UID}}), nil)
		if err != nil {
			return err
		}
		if flagBool(fs, "json") {
			return printJSON(json.RawMessage(raw))
		}
		var y *k8sWhy
		if err := json.Unmarshal(raw, &y); err != nil {
			return err
		}
		k8sCLIWhy(os.Stdout, o, y)
		return nil
	})
}

func k8sCLIWhy(w io.Writer, o k3dStateObj, y *k8sWhy) {
	fmt.Fprintf(w, "%s: %s", k8sCLIRef(o.Kind, o.Namespace, o.Name), k8sCLITone(o.Tone))
	if o.Summary != "" {
		fmt.Fprintf(w, " (%s)", k8sCLIText(o.Summary, 0))
	}
	fmt.Fprintln(w)
	para := func(s, first, rest string) {
		for _, l := range wrapWords(k8sCLIText(s, 0), 96, first, rest) {
			fmt.Fprintln(w, l)
		}
	}
	if y == nil || (y.Lead == "" && y.Body == "" && len(y.Facts) == 0) {
		fmt.Fprintln(w, "\nThere is nothing to explain about it.")
		return
	}
	fmt.Fprintln(w)
	for _, s := range []string{y.Lead, y.Body} {
		if s != "" {
			para(s, "", "")
		}
	}
	if len(y.Facts) > 0 {
		fmt.Fprintln(w, "\nWhat this rests on:")
	}
	for _, f := range y.Facts {
		line := f.Text
		if f.Source != "" {
			line += " (" + f.Source + ")"
		}
		para(line, "  -", "    ")
		if f.Detail != "" {
			para(f.Detail, "    ", "    ")
		}
	}
	if len(y.Fixes) > 0 {
		fmt.Fprintf(w, "\n%s:\n", firstNonEmpty(k8sCLIText(strings.TrimRight(y.FixLead, " :…"), 0), "It would change if"))
		for _, s := range y.Fixes {
			para(s, "  -", "    ")
		}
	}
	if len(y.Raw) > 0 {
		fmt.Fprintln(w, "\nThe messages it was read from:")
		for _, s := range y.Raw {
			fmt.Fprintln(w, "  "+k8sCLIText(s, 0))
		}
	}
	if l := y.Log; l != nil && l.Pod != "" {
		cmd := "kubectl logs -n " + l.Namespace + " " + l.Pod
		if l.Container != "" {
			cmd += " -c " + l.Container
		}
		if l.Previous {
			cmd += " --previous"
		}
		fmt.Fprintln(w, "\nRead next: "+k8sCLIText(cmd, 0))
	}
}

// ---------------------------------------------------------------- watch

// k8sCLIHold is how long --until wants it to stay so: between two steps of a rollout a cluster is
// healthy for a moment.
var k8sCLIHold = 5 * time.Second

// How long watch waits for the service to come back, and between two tries.
var k8sCLILost, k8sCLIRetry = time.Minute, 2 * time.Second

type k8sCLIWatch struct {
	c      ctl
	t      k8sCLITarget
	out    io.Writer
	errOut io.Writer

	json, quiet, events, noFollow bool
	ns                            string
	since                         time.Duration
	until                         string

	begun   bool // the first hello came
	lastSeq int64
	lastT   int64
	state   string
	objs    map[string]k3dStateObj // for --until
	have    bool                   // the whole board came
}

type k8sCLIWatchMsg struct {
	Type      string            `json:"type"`
	State     string            `json:"state"`
	Text      string            `json:"text"`
	Recording k8sRecording      `json:"recording"`
	Objects   []k3dStateObj     `json:"objects"`
	Gone      []string          `json:"gone"`
	Entries   []json.RawMessage `json:"entries"`
	Board     struct {
		Objects []k3dStateObj `json:"objects"`
	} `json:"board"`
}

var (
	errK8sWatchDone    = errors.New("done")
	errK8sWatchTimeout = errors.New("timeout")
)

func cliK8sWatch(args []string) error {
	fs := cmdFlags("k8s watch")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageErr("k8s watch")
	}
	w := &k8sCLIWatch{out: os.Stdout, errOut: os.Stderr, json: flagBool(fs, "json"), quiet: flagBool(fs, "all"), events: flagBool(fs, "events"),
		noFollow: flagBool(fs, "no-follow"), ns: flagString(fs, "n"), since: flagDuration(fs, "since"), until: flagString(fs, "until")}
	timeout := flagDuration(fs, "timeout")
	switch {
	case w.since < 0 || timeout < 0:
		return errUsage{"--since and --timeout cannot be negative"}
	case w.until != "" && w.until != "ready" && !k8sCLIIsRef(w.until):
		return errUsage{fmt.Sprintf("--until takes ready or KIND/NAME, not %q", w.until)}
	case w.until != "" && w.noFollow:
		return errUsage{"--until follows the cluster, so it does not go with --no-follow"}
	case timeout > 0 && w.until == "":
		return errUsage{"--timeout goes with --until"}
	}
	return withDBCanvas(func(c ctl) error {
		t, err := c.findK8s(pos[0], at(pos, 1))
		if err != nil {
			return err
		}
		w.c, w.t = c, t
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		err = w.run(ctx, timeout)
		switch {
		case errors.Is(err, errK8sWatchDone):
			return nil
		case errors.Is(err, errK8sWatchTimeout):
			return errExit{3}
		case ctx.Err() != nil && w.until != "":
			return errExit{130} // it was not reached; a script must not go on
		case ctx.Err() != nil:
			return nil
		}
		return err
	})
}

// run follows the cluster, connecting again when the service lets it go or restarts.
func (w *k8sCLIWatch) run(ctx context.Context, timeout time.Duration) error {
	var limit <-chan time.Time
	if timeout > 0 {
		limit = time.After(timeout)
	}
	var lost time.Time
	for {
		connected, err := w.session(ctx, limit)
		var refused *apiError
		if errors.Is(err, errK8sWatchDone) || errors.Is(err, errK8sWatchTimeout) || ctx.Err() != nil || errors.As(err, &refused) || !w.begun {
			return err
		}
		if connected || lost.IsZero() {
			lost = time.Now()
			fmt.Fprintln(w.errOut, "The connection to dbcanvas ended; connecting again.")
		} else if time.Since(lost) > k8sCLILost {
			return fmt.Errorf("dbcanvas does not answer any more: %v", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-limit:
			return w.late()
		case <-time.After(k8sCLIRetry):
		}
	}
}

func (w *k8sCLIWatch) session(ctx context.Context, limit <-chan time.Time) (connected bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, "ws://dbcanvas"+w.t.path("ws", nil), &websocket.DialOptions{HTTPClient: w.c.c})
	if err != nil {
		if resp != nil && resp.StatusCode >= 400 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
			var e struct {
				Error string `json:"error"`
			}
			json.Unmarshal(b, &e)
			return false, &apiError{Status: resp.StatusCode, Msg: firstNonEmpty(e.Error, strings.TrimSpace(string(b)), resp.Status)}
		}
		return false, err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(-1) // a board of a large cluster is megabytes
	w.objs, w.have, w.state = map[string]k3dStateObj{}, false, ""

	type item struct {
		m   k8sCLIWatchMsg
		err error
	}
	items := make(chan item)
	go func() {
		for {
			_, b, err := conn.Read(ctx)
			it := item{err: err}
			if err == nil {
				it.err = json.Unmarshal(b, &it.m)
			}
			select {
			case items <- it:
			case <-ctx.Done():
				return
			}
			if it.err != nil {
				return
			}
		}
	}()
	// A cluster that does not answer never sends the board --no-follow waits for.
	var patience <-chan time.Time
	if w.noFollow {
		patience = time.After(45 * time.Second)
	}
	var held <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return connected, ctx.Err()
		case <-limit:
			return connected, w.late()
		case <-held:
			fmt.Fprintln(w.errOut, w.reached())
			return connected, errK8sWatchDone
		case <-patience:
			return connected, w.recorded(0)
		case it := <-items:
			if it.err != nil {
				return connected, it.err
			}
			connected = true
			if err := w.take(it.m); err != nil {
				return connected, err
			}
			if w.until == "" {
				continue
			}
			if !w.isReady() {
				held = nil
			} else if held == nil {
				held = time.After(k8sCLIHold)
			}
		}
	}
}

// take handles one message.
func (w *k8sCLIWatch) take(m k8sCLIWatchMsg) error {
	switch m.Type {
	case "hello":
		w.state = m.State
		if err := w.hello(m.Recording); err != nil {
			return err
		}
		if m.State != "watching" && m.Text != "" && m.Text != "connecting" {
			fmt.Fprintln(w.errOut, k8sCLIText(m.Text, 0))
		}
	case "status":
		was := w.state
		w.state = m.State
		switch {
		case m.State != "watching" && m.Text != "":
			fmt.Fprintln(w.errOut, k8sCLIText(m.Text, 0))
			if w.noFollow && m.State == "reconnecting" {
				return w.recorded(0)
			}
		case m.State == "watching" && was != "watching" && w.have:
			fmt.Fprintln(w.errOut, "Watching again.")
		}
	case "board", "delta":
		if m.Type == "board" {
			w.objs = map[string]k3dStateObj{}
			m.Objects = m.Board.Objects
		}
		for _, o := range m.Objects {
			w.objs[o.UID] = o
		}
		for _, uid := range m.Gone {
			delete(w.objs, uid)
		}
		// The first delta after a start holds every object; one that holds none is a bookmark.
		w.have = w.have || m.Type == "board" || len(m.Objects) > 0
		if w.noFollow {
			if w.have {
				return w.recorded(0)
			}
			return nil
		}
		return w.print(m.Entries)
	}
	return nil
}

// hello begins, or goes on where the last connection ended.
func (w *k8sCLIWatch) hello(rec k8sRecording) error {
	if w.noFollow {
		w.begun = true
		return nil
	}
	if w.begun {
		if rec.From > w.lastT {
			w.lastSeq = 0 // another recording: it numbers from the start again
		}
		return w.recorded(w.lastT)
	}
	w.begun = true
	w.lastT = time.Now().UnixMilli()
	fmt.Fprintf(w.errOut, "Watching %s. Ctrl-C ends.\n", w.t.Label)
	if w.since == 0 {
		return nil
	}
	return w.recorded(w.lastT - w.since.Milliseconds())
}

// recorded prints what the recording holds from a moment on; with --no-follow that is all there is
// to do.
func (w *k8sCLIWatch) recorded(from int64) error {
	first := w.lastSeq == 0 && w.since > 0
	if w.noFollow && w.since > 0 {
		from = time.Now().Add(-w.since).UnixMilli()
	}
	q := url.Values{}
	if from > 0 {
		q.Set("from", fmt.Sprint(from))
	}
	if w.quiet {
		q.Set("quiet", "1")
	}
	var d struct {
		Entries []json.RawMessage `json:"entries"`
		From    int64             `json:"from"`
		Cut     bool              `json:"cut"`
	}
	if err := w.c.do("GET", w.t.path("entries", q), nil, &d); err != nil {
		return err
	}
	switch {
	case first && d.From == 0:
		fmt.Fprintln(w.errOut, "Nothing was recorded before now.")
	case first && d.From > from:
		fmt.Fprintf(w.errOut, "The recording starts at %s; before that the cluster was not watched.\n", k8sCLITime(d.From))
	}
	if d.Cut {
		fmt.Fprintf(w.errOut, "Only the last %d changes are printed.\n", len(d.Entries))
	}
	if err := w.print(d.Entries); err != nil {
		return err
	}
	if w.noFollow {
		return errK8sWatchDone
	}
	return nil
}

func (w *k8sCLIWatch) print(entries []json.RawMessage) error {
	for _, raw := range entries {
		var e k8sEntry
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		if e.Seq <= w.lastSeq {
			continue
		}
		w.lastSeq, w.lastT = e.Seq, max64(w.lastT, e.T)
		if e.Op == jBase || (e.Quiet && !w.quiet) || (e.Op == jEvent && !w.events) || (w.ns != "" && e.Namespace != w.ns && e.Op != jGap) {
			continue
		}
		line := string(raw)
		if !w.json {
			line = k8sCLILine(e)
		}
		if _, err := fmt.Fprintln(w.out, line); err != nil {
			return err
		}
	}
	return nil
}

// k8sCLILine is one change as a line: when, object, what changed with what it was, by whom.
func k8sCLILine(e k8sEntry) string {
	what := k8sCLIText(e.Text, 0)
	switch e.Op {
	case jAdd:
		what = "appeared"
		if k8sCLIWrong(e.Tone) {
			what += ", " + k8sCLITone(e.Tone)
		}
	case jDel:
		what = "deleted"
	case jMod:
		var parts []string
		for _, c := range e.Changes {
			from, to := k8sCLIText(c.From, 80), k8sCLIText(c.To, 80)
			switch {
			case to == "":
				parts = append(parts, fmt.Sprintf("%s no longer %s", c.Key, from))
			case from == "":
				parts = append(parts, fmt.Sprintf("%s %s (new)", c.Key, to))
			default:
				parts = append(parts, fmt.Sprintf("%s %s (was %s)", c.Key, to, from))
			}
		}
		if e.Tone != e.WasTone && e.Tone != "" {
			parts = append(parts, "now "+k8sCLITone(e.Tone))
		}
		what = firstNonEmpty(k8sCLIText(strings.Join(parts, ", "), 0), "changed")
	case jEvent:
		if e.Event != nil {
			what = fmt.Sprintf("event %s: %s", e.Event.Reason, k8sCLIText(e.Event.Message, 0))
			if e.Event.Type == "Warning" {
				what = "warning " + strings.TrimPrefix(what, "event ")
			}
			if e.Event.Count > 1 {
				what += fmt.Sprintf(" (%d times)", e.Event.Count)
			}
			e.By = firstNonEmpty(e.By, e.Event.Source)
		}
	case jGap:
		what = fmt.Sprintf("not watched until %s; what changed in between follows", k8sCLITime(e.Until))
	case jBookmark, jNote:
		what = e.Op + ": " + what
		if e.Until > 0 {
			what += " (about " + k8sCLITime(e.Until) + ")"
		}
	}
	line := k8sCLITime(e.T)
	if e.Name != "" {
		line += fmt.Sprintf("  %-40s", k8sCLIRef(e.Kind, e.Namespace, e.Name))
	}
	line += "  " + what
	if e.By != "" {
		line += "  by " + k8sCLIText(e.By, 0)
	}
	return line
}

// notReady lists what --until still waits for. ok is false while that cannot be told.
func (w *k8sCLIWatch) notReady() (wrong []string, ok bool) {
	if !w.have || w.state == "reconnecting" {
		return nil, false
	}
	var objs []k3dStateObj
	for _, o := range w.objs {
		if w.ns == "" || o.Namespace == w.ns {
			objs = append(objs, o)
		}
	}
	if w.until != "ready" {
		kind, name, _ := strings.Cut(w.until, "/")
		var found []k3dStateObj
		for _, o := range objs {
			if o.Name == name && k8sCLIIsKind(o.Kind, kind) {
				found = append(found, o)
			}
		}
		if objs = found; len(objs) == 0 {
			return []string{w.until + " is not there"}, true
		}
	} else if len(objs) == 0 {
		return []string{"there is nothing there yet"}, true
	}
	sortK3DStates(objs)
	for _, o := range objs {
		if k8sCLIWrong(o.Tone) && !k8sCLIOnlyRestarted(o) {
			wrong = append(wrong, fmt.Sprintf("%s is %s: %s", k8sCLIRef(o.Kind, o.Namespace, o.Name), k8sCLITone(o.Tone), k8sCLIText(o.Summary, 120)))
		}
	}
	return wrong, true
}

// k8sCLIOnlyRestarted is a pod whose card is amber for a restart it is over: it is ready now, and
// the count never goes down again.
func k8sCLIOnlyRestarted(o k3dStateObj) bool {
	if o.Kind != "Pod" || o.Tone != toneWarn {
		return false
	}
	for _, p := range o.Props {
		if p.Key != "Restarts" && k8sCLIWrong(p.Tone) {
			return false
		}
	}
	return true
}

func (w *k8sCLIWatch) isReady() bool {
	wrong, ok := w.notReady()
	return ok && len(wrong) == 0
}

func (w *k8sCLIWatch) reached() string {
	if w.until == "ready" {
		return "Ready: nothing is broken or changing."
	}
	return w.until + " is ready."
}

// late says what --until was still waiting for when --timeout ran out.
func (w *k8sCLIWatch) late() error {
	fmt.Fprintln(w.errOut, "dbcanvas: not ready in time")
	wrong, ok := w.notReady()
	if !ok {
		wrong = []string{"the cluster could not be read"}
	}
	for i, s := range wrong {
		if i == 10 {
			fmt.Fprintf(w.errOut, "  and %d more\n", len(wrong)-i)
			break
		}
		fmt.Fprintln(w.errOut, "  "+s)
	}
	return errK8sWatchTimeout
}

// ---------------------------------------------------------------- record

// k8sCLIRecordArgs parses the arguments the record commands share.
func k8sCLIRecordArgs(name string, args []string) (*flag.FlagSet, []string, error) {
	fs := cmdFlags(name)
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return nil, nil, flagErr(err)
	}
	if len(pos) < 1 || len(pos) > 2 {
		return nil, nil, usageErr(name)
	}
	return fs, pos, nil
}

func cliK8sRecordStart(args []string) error {
	fs, pos, err := k8sCLIRecordArgs("k8s record start", args)
	if err != nil {
		return err
	}
	long := flagDuration(fs, "for")
	if long < time.Minute || long > k8sKeepMax {
		return errUsage{fmt.Sprintf("--for is between 1m and %dh", int(k8sKeepMax.Hours()))}
	}
	return withDBCanvas(func(c ctl) error {
		t, err := c.findK8s(pos[0], at(pos, 1))
		if err != nil {
			return err
		}
		var st k8sKeepStatus
		minutes := int((long + time.Minute - 1) / time.Minute)
		if err := c.do("POST", "/api/k8sstates/keep", map[string]any{"src": t.Src, "on": true, "minutes": minutes}, &st); err != nil {
			return err
		}
		if flagBool(fs, "json") {
			return printJSON(st)
		}
		fmt.Printf("Recording %s until %s.\n", t.Label, k8sCLITime(st.Recording.KeepUntil))
		k8sCLIRecordTrouble(st)
		return nil
	})
}

// k8sCLIRecordTrouble says on standard error what keeps a recording from being whole.
func k8sCLIRecordTrouble(st k8sKeepStatus) {
	if st.Running && st.State != "watching" && st.Text != "" {
		fmt.Fprintln(os.Stderr, "note:", k8sCLIText(st.Text, 0))
	}
	if st.Recording.Failed != "" {
		fmt.Fprintln(os.Stderr, "note:", k8sCLIText(st.Recording.Failed, 0))
	}
}

func cliK8sRecordStop(args []string) error {
	fs, pos, err := k8sCLIRecordArgs("k8s record stop", args)
	if err != nil {
		return err
	}
	return withDBCanvas(func(c ctl) error {
		t, err := c.findK8s(pos[0], at(pos, 1))
		if err != nil {
			return err
		}
		var was, st k8sKeepStatus
		if err := c.do("GET", t.path("keep", nil), nil, &was); err != nil {
			return err
		}
		if err := c.do("POST", "/api/k8sstates/keep", map[string]any{"src": t.Src, "on": false}, &st); err != nil {
			return err
		}
		switch {
		case flagBool(fs, "json"):
			return printJSON(st)
		case !was.Recording.Keep:
			fmt.Printf("%s was not being kept recording.\n", t.Label)
		case st.Viewers > 0:
			fmt.Printf("%s is recorded only while somebody watches it now, and %d %s.\n", t.Label, st.Viewers, plural(st.Viewers, "viewer does", "viewers do"))
		default:
			fmt.Printf("Stopped: the recording of %s ends within %d minutes, unless somebody opens it.\n", t.Label, int(k8sIdleStop.Minutes()))
		}
		return nil
	})
}

// k8sCLIKept is a recording that was kept (GET /api/k8sstates/recordings).
type k8sCLIKept struct {
	ID        any    `json:"id"`
	Src       string `json:"src"`
	Name      string `json:"name"`
	Label     string `json:"label"`
	From      int64  `json:"from"`
	To        int64  `json:"to"`
	SizeBytes int64  `json:"sizeBytes"`
	Entries   int    `json:"entries"`
}

// key is the recording's id as its path takes it: "5" of rec:5.
func (k k8sCLIKept) key() string { return url.PathEscape(strings.TrimPrefix(k.Src, "rec:")) }

func cliK8sRecordStatus(args []string) error {
	fs, pos, err := k8sCLIRecordArgs("k8s record status", args)
	if err != nil {
		return err
	}
	return withDBCanvas(func(c ctl) error {
		t, err := c.findK8s(pos[0], at(pos, 1))
		if err != nil {
			return err
		}
		var st k8sKeepStatus
		if err := c.do("GET", t.path("keep", nil), nil, &st); err != nil {
			return err
		}
		var all struct {
			Recordings []k8sCLIKept `json:"recordings"`
		}
		if err := c.do("GET", "/api/k8sstates/recordings", nil, &all); err != nil {
			return err
		}
		kept := []k8sCLIKept{}
		for _, k := range all.Recordings {
			if k.Label == st.Label {
				kept = append(kept, k)
			}
		}
		if flagBool(fs, "json") {
			return printJSON(struct {
				k8sKeepStatus
				Kept []k8sCLIKept `json:"kept"`
			}{st, kept})
		}
		r := st.Recording
		switch {
		case r.Keep:
			fmt.Printf("%s is recorded until %s.\n", t.Label, k8sCLITime(r.KeepUntil))
		case st.Running && st.Viewers > 0:
			fmt.Printf("%s is recorded while it is watched: %d %s.\n", t.Label, st.Viewers, plural(st.Viewers, "viewer", "viewers"))
		case st.Running:
			fmt.Printf("%s is still recorded, for %d minutes after the last viewer left.\n", t.Label, int(k8sIdleStop.Minutes()))
		default:
			fmt.Printf("%s is not being recorded.\n", t.Label)
		}
		if r.From == 0 {
			fmt.Println("Nothing is recorded yet.")
		} else {
			fmt.Printf("The recording holds %s to %s: %s %s, %s.\n", k8sCLITime(r.From), k8sCLITime(r.To), fmtInt(int64(r.Entries)),
				plural(r.Entries, "entry", "entries"), fmtBytes(r.Bytes))
		}
		if len(kept) > 0 {
			var rows [][]string
			for _, k := range kept {
				rows = append(rows, []string{k.Src, k8sCLITime(k.From), k8sCLITime(k.To), fmtBytes(k.SizeBytes), k8sCLIText(k.Name, 60)})
			}
			fmt.Println()
			cliTable(os.Stdout, false, []string{"KEPT", "FROM", "TO", "SIZE", "NAME"}, rows)
		}
		k8sCLIRecordTrouble(st)
		return nil
	})
}

// cliK8sRecordExport keeps the recording, downloads it and removes the copy again unless --keep.
func cliK8sRecordExport(args []string) error {
	fs, pos, err := k8sCLIRecordArgs("k8s record export", args)
	if err != nil {
		return err
	}
	since, out, keep := flagDuration(fs, "since"), flagString(fs, "o"), flagBool(fs, "keep")
	if since < 0 {
		return errUsage{"--since cannot be negative"}
	}
	return withDBCanvas(func(c ctl) (err error) {
		t, err := c.findK8s(pos[0], at(pos, 1))
		if err != nil {
			return err
		}
		var st k8sKeepStatus
		if err := c.do("GET", t.path("keep", nil), nil, &st); err != nil {
			return err
		}
		if st.Recording.From == 0 {
			return fmt.Errorf("nothing is recorded of %s yet; dbcanvas k8s record start %s starts it", t.Label, strings.Join(pos, " "))
		}
		from := int64(0)
		if since > 0 {
			from = time.Now().Add(-since).UnixMilli()
		}
		var k k8sCLIKept
		if err := c.do("POST", "/api/k8sstates/recordings", map[string]any{"src": t.Src, "from": from, "to": 0, "name": flagString(fs, "name")}, &k); err != nil {
			return err
		}
		if !keep {
			defer func() {
				if e := c.do("DELETE", "/api/k8sstates/recordings/"+k.key(), nil, nil); e != nil && err == nil {
					fmt.Fprintf(os.Stderr, "note: the copy made for the export is still among the kept recordings, as %s: %v\n", k.Src, e)
				}
			}()
		}
		resp, err := c.stream("GET", "/api/k8sstates/recordings/"+k.key()+"/export", nil, "")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if out == "-" {
			_, err := io.Copy(os.Stdout, resp.Body)
			return err
		}
		if out == "" {
			out = k8sCLIFileName(resp.Header, k)
		}
		n, err := k8sCLISave(out, resp.Body)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "Wrote %s to %s of %s to %s (%s).\n", k8sCLITime(k.From), k8sCLITime(k.To), t.Label, out, fmtBytes(n))
		if keep {
			fmt.Fprintf(os.Stderr, "It is also kept here, as %s.\n", k.Src)
		}
		return nil
	})
}

// k8sCLIFileName is the name the server gave the download, never a path.
func k8sCLIFileName(h http.Header, k k8sCLIKept) string {
	_, params, _ := mime.ParseMediaType(h.Get("Content-Disposition"))
	name := filepath.Base(strings.ReplaceAll(params["filename"], `\`, "/"))
	if name == "" || strings.HasPrefix(name, ".") || name == string(filepath.Separator) {
		return "recording-" + strings.TrimPrefix(k.Src, "rec:") + ".k8srec.tar.gz"
	}
	return name
}

// k8sCLISave writes a download to a file, and leaves none behind when it was cut short.
func k8sCLISave(name string, r io.Reader) (int64, error) {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(name)
	}
	return n, err
}
