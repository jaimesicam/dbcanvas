package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// opswhen.go: capture when. A condition of k8salarms.go whose end is a capture: a database cluster
// leaves ready, a pod restarts more than N times, a backup fails. It is kept in the database with what
// it saw last, so it goes on after a restart; it fires once for what happened and then rests.
//
// Every capture somebody did not press a button for goes through opsCaptureFor, which writes on it
// what took it.

const (
	opsCoolDefault = 30 // minutes
	opsWhenMax     = 50 // for one cluster
)

func (s *k8sAlarmSpec) whenKind() bool {
	return s.Kind == "unready" || s.Kind == "restarts" || s.Kind == "backup"
}

func (s *k8sAlarmSpec) whenWords(where string) string {
	who := func(any, named string) string {
		if s.Name == "" {
			return any + where
		}
		return named + " " + s.Name + where
	}
	switch s.Kind {
	case "unready":
		return who("A database cluster", "The cluster") + " leaves ready"
	case "backup":
		return who("A backup", "A backup named") + " fails"
	}
	if s.More == 0 {
		return who("A pod", "A pod named") + " restarts"
	}
	return who("A pod", "A pod named") + " restarts more than " + k8sCount(s.More, "time", "times")
}

func (s *k8sAlarmSpec) whenFits(it *k3dRawItem) bool {
	if s.Namespace != "" && s.Namespace != it.Metadata.Namespace {
		return false
	}
	ok, _ := path.Match(orDefault(s.Name, "*"), it.Metadata.Name)
	return ok
}

// opsReadyOf is a database resource's state in its own word, and whether that means it serves.
func opsReadyOf(it *k3dRawItem) (word string, ready, known bool) {
	var st struct {
		State, Status, Phase any
		Conditions           []struct{ Type, Status, Reason string }
	}
	if json.Unmarshal(it.Status, &st) != nil {
		return "", false, false
	}
	for _, v := range []any{st.State, st.Status, st.Phase} {
		if s, _ := v.(string); s != "" {
			l := strings.ToLower(s)
			return s, l == "ready" || strings.Contains(l, "healthy") && !strings.Contains(l, "unhealthy") && !strings.Contains(l, "not healthy"), true
		}
	}
	for _, c := range st.Conditions {
		if c.Type == "Ready" {
			return orDefault(c.Reason, "not ready"), c.Status == "True", true
		}
	}
	return "", false, false
}

// opsPausedOn says that somebody stopped the cluster: it leaves ready because it was told to.
func opsPausedOn(it *k3dRawItem) bool {
	var sp struct {
		Pause    bool
		Paused   bool
		Shutdown bool
	}
	json.Unmarshal(it.Spec, &sp)
	return sp.Pause || sp.Paused || sp.Shutdown || it.Metadata.DeletionTimestamp != ""
}

// whenLook is look for the three. What it saw is kept in last, as a map by the object's uid; the first
// look only fills it.
func (al *k8sAlarm) whenLook(m *k8sMoment) string {
	was := map[string]int{}
	first := al.last == "" || json.Unmarshal([]byte(al.last), &was) != nil
	now, said := map[string]int{}, []string{}
	switch al.Kind {
	case "unready":
		for i := range m.Items {
			it := &m.Items[i]
			if !k8sIsDatabaseKind(it.Kind) || len(k8sManagedGroups[k8sGroupOf(it)]) == 0 || !al.whenFits(it) {
				continue
			}
			uid := k8sUID(it)
			word, ready, known := opsReadyOf(it)
			switch {
			case !known:
				now[uid] = was[uid]
			case ready:
				now[uid] = 1
			case was[uid] == 1 && !opsPausedOn(it):
				said = append(said, fmt.Sprintf("%s left ready: it says %s", it.Metadata.Name, word))
			}
			if !ready && known {
				now[uid] = 0
			}
		}
	case "restarts":
		for _, it := range m.ofKind("Pod") {
			if !al.whenFits(it) {
				continue
			}
			uid, n := k8sUID(it), 0
			for _, c := range k8sPodStatusOf(it).ContainerStatuses {
				n += c.RestartCount
			}
			base, seen := was[uid]
			if !seen && first {
				base = n
			}
			now[uid] = base
			if n-base > al.More {
				said = append(said, fmt.Sprintf("%s restarted %s (%d in all)", it.Metadata.Name, k8sCount(n-base, "time", "times"), n))
			}
		}
	case "backup":
		for _, op := range k8sOperationsWithin(m, 10*365*24*time.Hour) {
			if op.Kind != k8sOpBackup || !op.Failed || al.Namespace != "" && al.Namespace != op.Namespace {
				continue
			}
			if ok, _ := path.Match(orDefault(al.Name, "*"), op.Name); !ok {
				continue
			}
			now[op.ID] = 1
			if was[op.ID] == 0 {
				said = append(said, op.Title)
			}
		}
	}
	al.last = string(mustJSON(now))
	if first || len(said) == 0 {
		return ""
	}
	sort.Strings(said)
	return k8sSomeOf(said, 2) + "."
}

// whenFired starts the count of restarts again. Until it fires the count goes on, through the pause too.
func (al *k8sAlarm) whenFired(m *k8sMoment) {
	if al.Kind == "restarts" {
		al.last = ""
		al.whenLook(m)
	}
}

// ---------------------------------------------------------------- a capture with its reason

// opsCaptureWhy is what a capture was taken for.
type opsCaptureWhy struct {
	Trigger string // a sentence
	When    int64  // the condition
	Run     int64  // the series, and the place in it
	N       int
}

// Variables for the tests.
var (
	opsTakeCapture = (*App).k8sCaptureNow
	opsTagEvery    = time.Second
)

// opsCaptureFor starts a capture and writes on what comes out why it was taken. started is false when
// one was running already; that one then gets the reason, unless it has one. done, which may be nil,
// hears how it ended.
func (a *App) opsCaptureFor(stackID int64, frameID string, why opsCaptureWhy, done func(d *k8sDump, err error)) (started bool, err error) {
	var last int64
	if err := a.store.db.QueryRow(`SELECT COALESCE(MAX(id),0) FROM k8s_dumps WHERE stack_id=? AND frame_id=?`, stackID, frameID).Scan(&last); err != nil {
		return false, err
	}
	if started, err = opsTakeCapture(a, stackID, frameID); err != nil {
		return started, err
	}
	if !started && why.Run > 0 {
		return false, nil // a series does not take somebody else's
	}
	go func() {
		d, err := a.opsWaitCapture(stackID, frameID, last)
		if err == nil {
			err = a.store.opsSetWhy(d.ID, why)
		}
		if done != nil {
			done(d, err)
		}
	}()
	return started, nil
}

// opsWaitCapture waits for the capture that runs on a cluster now.
func (a *App) opsWaitCapture(stackID int64, frameID string, after int64) (*k8sDump, error) {
	key := k8sCollectKey(stackID, frameID)
	for end := time.Now().Add(k8sCollectTimeout + time.Minute); time.Now().Before(end); time.Sleep(opsTagEvery) {
		v, ok := a.captures.Load(key)
		if !ok {
			return nil, errors.New("the capture was given up")
		}
		s := v.(*captureState)
		if s.Status == captureRunning {
			continue
		}
		if s.Status == captureError {
			return nil, errors.New(orDefault(s.Message, "the capture failed"))
		}
		l, err := a.store.k8sDumpsWhere(`WHERE d.stack_id=? AND d.frame_id=? AND d.id>?`, stackID, frameID, after)
		if err != nil {
			return nil, err
		}
		if len(l) == 0 {
			return nil, errors.New("the capture was not kept")
		}
		sort.Slice(l, func(i, j int) bool { return l[i].ID < l[j].ID })
		return &l[0], nil
	}
	return nil, errors.New("the capture did not end in time")
}

// opsSetWhy writes the reason, where there is none yet.
func (s *Store) opsSetWhy(id int64, y opsCaptureWhy) error {
	if err := s.opsAboutRow(id); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE k8s_dump_about SET trigger_text=?, when_id=?, run_id=?, run_n=? WHERE dump_id=? AND trigger_text='' AND run_id=0`,
		y.Trigger, y.When, y.Run, y.N, id)
	return err
}

// ---------------------------------------------------------------- endpoints

// opsWhen is a condition as the page lists it.
type opsWhen struct {
	ID        int64  `json:"id"`
	Src       string `json:"src"`
	Cluster   string `json:"cluster"`
	Text      string `json:"text"`
	Kind      string `json:"kind"`
	More      int    `json:"more,omitempty"`
	Cool      int    `json:"cool"` // minutes
	Waiting   bool   `json:"waiting"`
	CreatedAt string `json:"createdAt"`
	LastAt    string `json:"lastAt,omitempty"` // when it fired last, and at what
	LastText  string `json:"lastText,omitempty"`
	Taken     int    `json:"taken"`          // captures kept now that it took
	Dump      int64  `json:"dump,omitempty"` // the newest of them
}

func (a *App) opsWhenList() ([]opsWhen, error) {
	l, err := a.store.k8sAlarmsQuery("")
	if err != nil {
		return nil, err
	}
	dumps, err := a.store.AllK8sDumps()
	if err != nil {
		return nil, err
	}
	out := []opsWhen{}
	for _, al := range l {
		if al.Then != "capture" {
			continue
		}
		w := opsWhen{ID: al.ID, Src: al.Src, Cluster: a.opsClusterLabel(al.Src), Text: al.Text, Kind: al.Kind, More: al.More, Cool: max(1, al.Cool),
			Waiting: al.waiting(), CreatedAt: al.CreatedAt, LastAt: al.FiredAt, LastText: al.FiredText}
		for _, d := range dumps {
			if d.WhenID == al.ID {
				w.Taken++
				w.Dump = max(w.Dump, d.ID)
			}
		}
		out = append(out, w)
	}
	return out, nil
}

// opsClusterLabel names a cluster of a stack: "lab · cluster-01".
func (a *App) opsClusterLabel(src string) string {
	stack, frame, ok := opsLiveSrc(src)
	if !ok {
		return src
	}
	st, err := a.store.GetStack(stack)
	if err != nil {
		return "a stack that is gone"
	}
	for _, f := range buildDoc(st).Frames {
		if f.ID == frame {
			return st.Name + " · " + orDefault(f.Label, f.ID)
		}
	}
	return st.Name
}

// opsLiveSrc takes live:<stack>/<frame> apart.
func opsLiveSrc(src string) (stack int64, frame string, ok bool) {
	ref, ok := strings.CutPrefix(src, "live:")
	id, frame, both := strings.Cut(ref, "/")
	stack, err := strconv.ParseInt(id, 10, 64)
	return stack, frame, ok && both && err == nil && frame != ""
}

func (a *App) handleOpsWhen(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.opsSignedIn(w, r); !ok {
		return
	}
	l, err := a.opsWhenList()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"when": l})
}

func (a *App) handleOpsWhenAdd(w http.ResponseWriter, r *http.Request) {
	u, ok := a.opsSignedIn(w, r)
	if !ok {
		return
	}
	var b struct {
		Src       string `json:"src"`
		Kind      string `json:"kind"`
		Namespace string `json:"ns"`
		Name      string `json:"name"`
		More      int    `json:"more"`
		Cool      *int   `json:"cool"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b) != nil {
		writeErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	al := &k8sAlarm{UserID: u.ID, Src: b.Src, k8sAlarmSpec: k8sAlarmSpec{Kind: b.Kind, Namespace: strings.TrimSpace(b.Namespace),
		Name: strings.TrimSpace(b.Name), Then: "capture", Repeat: true, More: b.More, Cool: opsCoolDefault}}
	if b.Cool != nil {
		al.Cool = max(1, *b.Cool)
	}
	if !al.whenKind() {
		writeErr(w, http.StatusBadRequest, "kind is one of unready, restarts, backup")
		return
	}
	if why := al.check(); why != "" {
		writeErr(w, http.StatusBadRequest, why)
		return
	}
	if _, _, ok := opsLiveSrc(b.Src); !ok {
		writeErr(w, http.StatusBadRequest, "src is a running cluster of a stack: live:<stack>/<frame>")
		return
	}
	src, ok := r.Context().Value(k8sSourceKey{}).(*k8sSource) // a test's
	if !ok {
		var code int
		var err error
		if src, code, err = a.k8sSourceOf(r.Context(), b.Src); err != nil {
			writeErr(w, code, err.Error())
			return
		}
	}
	if src.target != nil && !k8sCaptureTakes(src.target.Kubeadm) {
		writeErr(w, http.StatusConflict, errK8sCaptureTakes.Error())
		return
	}
	had, err := a.store.k8sAlarmsQuery("WHERE src=?", b.Src)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	n := 0
	for _, h := range had {
		if h.Then == "capture" && h.waiting() {
			n++
			if h.k8sAlarmSpec == al.k8sAlarmSpec {
				writeErr(w, http.StatusConflict, "that is waited for already")
				return
			}
		}
	}
	if n >= opsWhenMax {
		writeErr(w, http.StatusConflict, fmt.Sprintf("%d conditions wait on this cluster already; remove one first", n))
		return
	}
	m, err := src.Moment(r.Context(), 0)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	al.whenLook(m) // what it is now is where a change is measured from
	if err := a.store.K8sAlarmAdd(al); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.k8sAlarmBook().forget()
	l, err := a.opsWhenList()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"when": l, "id": al.ID})
}

func (a *App) handleOpsWhenDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.opsSignedIn(w, r); !ok {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("wid"), 10, 64)
	l, err := a.store.k8sAlarmsQuery("WHERE id=?", id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Captures are everybody's here, and so are the conditions that take them; the other ones are not.
	if len(l) == 0 || l[0].Then != "capture" {
		writeErr(w, http.StatusNotFound, "no such condition")
		return
	}
	if _, err := a.store.db.Exec(`DELETE FROM k8s_alarms WHERE id=?`, id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.k8sAlarmBook().forget()
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func init() {
	opsRoutes = append(opsRoutes,
		apiRoute{Method: "GET", Path: "/api/opsummary/when", Group: gOpSum, Handler: m((*App).handleOpsWhen),
			Summary: "The conditions that take a capture, on every cluster: what each waits for, when it fired last and the captures it took."},
		apiRoute{Method: "POST", Path: "/api/opsummary/when", Group: gOpSum, Handler: m((*App).handleOpsWhenAdd),
			Summary: "Take a capture when something happens: {\"src\": \"live:<stack>/<frame>\", \"kind\": \"unready\" | \"restarts\" | \"backup\", \"ns\", \"name\", \"more\", \"cool\"}. `more` is the number of restarts to pass, `cool` the minutes before it can fire again (30)."},
		apiRoute{Method: "DELETE", Path: "/api/opsummary/when/{wid}", Group: gOpSum, Handler: m((*App).handleOpsWhenDelete),
			Summary: "Remove a condition that takes captures. The captures it took stay."},
	)
}
