package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// cmd_opsummary.go: `dbcanvas opsummary`, Operator Summary from the command line. A capture is a
// cluster-dump archive on this computer, which is read right here with no service running, or one that
// DBCanvas keeps, by its id. Both say the same, and --json prints the problem model the page reads
// (opstypes.go, docs/CLI.md).

const opsCLIUse = "usage: dbcanvas opsummary list|read|capture|compare|ask|copy|still|report|file … (dbcanvas help lists their arguments)"

func cliOpSummary(args []string) error {
	sub := at(args, 0)
	if len(args) > 0 {
		args = args[1:]
	}
	run := map[string]func([]string) error{"list": cliOpsList, "ls": cliOpsList, "read": cliOpsRead, "capture": cliOpsCapture, "compare": cliOpsCompare,
		"ask": cliOpsAsk, "copy": cliOpsCopy, "still": cliOpsStill, "report": cliOpsReport, "file": cliOpsFile}[sub]
	if run == nil {
		return errUsage{opsCLIUse}
	}
	return run(args)
}

// ---------------------------------------------------------------- which capture

// opsCLIRef is a capture as it was named: an id, or a file.
type opsCLIRef struct {
	id   int64
	file string
}

var opsCLIID = regexp.MustCompile(`^(?:dump:)?(\d+)$`)

func opsCLIRefOf(s string) (r opsCLIRef, err error) {
	if m := opsCLIID.FindStringSubmatch(s); m != nil {
		r.id, err = strconv.ParseInt(m[1], 10, 64)
		return r, err
	}
	st, err := os.Stat(s)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return r, fmt.Errorf("there is no file %s. A kept capture is named by its id: dbcanvas opsummary list", s)
	case err != nil:
		return r, err
	case st.IsDir():
		return r, fmt.Errorf("%s is a folder: name the cluster-dump archive (.tar.gz)", s)
	}
	r.file = s
	return r, nil
}

func (r opsCLIRef) src() string { return fmt.Sprintf("dump:%d", r.id) }

// opsCLIOpen opens an archive here. The reader keeps what it unpacks of a large one beside it, so the
// archive is read through a link in a folder of our own, which done removes.
func opsCLIOpen(file, name, when string) (c *opsCase, done func(), err error) {
	full, err := filepath.Abs(file)
	if err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp("", "dbcanvas-opsummary-")
	if err != nil {
		return nil, nil, err
	}
	done = func() { os.RemoveAll(dir) }
	link := filepath.Join(dir, "cluster-dump.tar.gz")
	if err = os.Symlink(full, link); err == nil {
		var f opFiles
		if f, err = opsReadDump(k8sDump{Path: link}); err == nil {
			c, err = opsOpen(name, f, when)
		}
	}
	if err != nil {
		done()
		return nil, nil, fmt.Errorf("%s: %w", name, err)
	}
	return c, done, nil
}

// local opens a capture here: a file as it is, a kept one as DBCanvas hands it out.
func (r opsCLIRef) local() (c *opsCase, done func(), err error) {
	if r.file != "" {
		return opsCLIOpen(r.file, filepath.Base(r.file), "")
	}
	err = withDBCanvas(func(s ctl) error {
		var l struct {
			Dumps []k8sDump `json:"dumps"`
		}
		if err := s.do("GET", "/api/opsummary/dumps", nil, &l); err != nil {
			return err
		}
		i := slices.IndexFunc(l.Dumps, func(d k8sDump) bool { return d.ID == r.id })
		if i < 0 {
			return fmt.Errorf("there is no capture %d (dbcanvas opsummary list)", r.id)
		}
		resp, err := s.stream("GET", fmt.Sprintf("/api/k8sdumps/%d/download", r.id), nil, "")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		f, err := os.CreateTemp("", "dbcanvas-capture-")
		if err != nil {
			return err
		}
		_, err = io.Copy(f, resp.Body)
		if e := f.Close(); err == nil {
			err = e
		}
		drop := func() { os.Remove(f.Name()) }
		var closeCase func()
		if err == nil {
			c, closeCase, err = opsCLIOpen(f.Name(), r.src(), l.Dumps[i].CapturedAt)
		}
		if err != nil {
			drop()
			return err
		}
		d := l.Dumps[i]
		c.Dump = &d
		done = func() { closeCase(); drop() }
		return nil
	})
	return c, done, err
}

// opsCLIPick finds a cluster by its id, by namespace/name or by its name alone.
func opsCLIPick(l []opsCluster, want string) (string, error) {
	switch {
	case want == "" && len(l) == 1:
		return l[0].ID, nil
	case want == "" || want == "all":
		return "all", nil
	}
	var names, hit []string
	for _, c := range l {
		names = append(names, c.Label)
		if c.ID == want || c.Label == want {
			return c.ID, nil
		}
		if c.Obj != nil && c.Obj.Name == want {
			hit = append(hit, c.ID)
		}
	}
	switch len(hit) {
	case 1:
		return hit[0], nil
	case 0:
		return "", fmt.Errorf("the capture has no cluster %q; it has: %s", want, firstNonEmpty(strings.Join(names, ", "), "none"))
	}
	return "", fmt.Errorf("several clusters are called %q: name one as namespace/name (%s)", want, strings.Join(names, ", "))
}

// opsCLICase is a capture a command works on: opened here, or asked of the service.
type opsCLICase struct {
	c      *opsCase // nil for a kept one
	s      ctl
	src    string
	pick   string
	report *opsReport // what the choice of a cluster read already
}

// opsCLIWith runs f on the capture that is named, narrowed to the cluster of --cluster.
func opsCLIWith(name string, fs *flag.FlagSet, f func(k *opsCLICase) error) error {
	r, err := opsCLIRefOf(name)
	if err != nil {
		return err
	}
	want := flagString(fs, "cluster")
	if r.file != "" {
		c, done, err := r.local()
		if err != nil {
			return err
		}
		defer done()
		k := &opsCLICase{c: c}
		if k.pick, err = opsCLIPick(c.Clusters(), want); err != nil {
			return err
		}
		return f(k)
	}
	return withDBCanvas(func(s ctl) error {
		k := &opsCLICase{s: s, src: r.src()}
		var rep opsReport
		if err := s.do("GET", k.path("read", nil), nil, &rep); err != nil {
			return err
		}
		if k.pick, err = opsCLIPick(rep.Clusters, want); err != nil {
			return err
		}
		if rep.Cluster == k.pick {
			k.report = &rep
		}
		return f(k)
	})
}

// path is an endpoint of the service, for this capture and cluster.
func (k *opsCLICase) path(endpoint string, q url.Values) string {
	if q == nil {
		q = url.Values{}
	}
	q.Set("src", k.src)
	if k.pick != "" {
		q.Set("cluster", k.pick)
	}
	return "/api/opsummary/" + endpoint + "?" + q.Encode()
}

func (k *opsCLICase) read() (*opsReport, error) {
	if k.report == nil {
		if k.c != nil {
			k.report = (*App)(nil).opsReport(k.c, k.pick)
			return k.report, nil
		}
		k.report = &opsReport{}
		if err := k.s.do("GET", k.path("read", nil), nil, k.report); err != nil {
			return nil, err
		}
	}
	return k.report, nil
}

// ---------------------------------------------------------------- exit status and output

// opsCLIFail reads --fail-on: from which severity on a problem ends the command with exit status 3.
func opsCLIFail(fs *flag.FlagSet) (func(severity string) bool, error) {
	v := flagString(fs, "fail-on")
	least, ok := opsSeverityRank[v]
	if v != "" && !ok {
		return nil, errUsage{fmt.Sprintf("--fail-on is critical, warning or note, not %q", v)}
	}
	return func(s string) bool {
		r, known := opsSeverityRank[s]
		return v != "" && known && r <= least
	}, nil
}

func opsCLIPrint(v any) error {
	b, err := opsIndented(v)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(b)
	return err
}

// opsCLISay writes a text in lines of a terminal's width, without the control characters an archive from
// elsewhere can hold.
func opsCLISay(w io.Writer, first, rest, s string) {
	if s = k8sCLIText(opsOutText(s), 0); s == "" {
		return
	}
	line, empty := first, true
	for _, x := range strings.Fields(s) {
		switch {
		case empty:
		case len([]rune(line))+1+len([]rune(x)) > 100:
			fmt.Fprintln(w, line)
			line = rest
		default:
			line += " "
		}
		line, empty = line+x, false
	}
	fmt.Fprintln(w, line)
}

// opsCLICmd writes a command as it is, line by line.
func opsCLICmd(w io.Writer, indent, cmd string) {
	for _, l := range strings.Split(strings.TrimSpace(cmd), "\n") {
		if l = strings.TrimRight(opsOutText(l), " \r"); l != "" {
			fmt.Fprintln(w, indent+opsCLIClean(l))
		}
	}
}

func opsCLICells(l ...string) []string {
	for i := range l {
		l[i] = firstNonEmpty(k8sCLIText(opsOutText(l[i]), 90), "-")
	}
	return l
}

// ---------------------------------------------------------------- list

func cliOpsList(args []string) error {
	fs := cmdFlags("opsummary list")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 0 {
		return usageErr("opsummary list")
	}
	return withDBCanvas(func(s ctl) error {
		raw, err := s.raw("GET", "/api/opsummary/dumps", nil)
		if err != nil {
			return err
		}
		if flagBool(fs, "json") {
			return opdCLIPrint(raw)
		}
		var l struct {
			Dumps []k8sDump `json:"dumps"`
		}
		if err := json.Unmarshal(raw, &l); err != nil {
			return err
		}
		if len(l.Dumps) == 0 {
			fmt.Println("No captures are kept. dbcanvas opsummary capture STACK takes one; a file is read without being kept.")
			return nil
		}
		var rows [][]string
		for _, d := range l.Dumps {
			from := firstNonEmpty(d.StackName, "-")
			if strings.HasPrefix(d.FrameID, "kc:") {
				from = "kubeconfig"
			}
			if d.UploadedAt != "" {
				from = "uploaded"
			}
			rows = append(rows, opsCLICells(fmt.Sprint(d.ID), firstNonEmpty(d.Note, d.Cluster, d.FileName), opsOutTime(opsMS(d.CapturedAt)), d.Operator, from, fmtBytes(d.SizeBytes)))
		}
		cliTable(os.Stdout, false, []string{"ID", "NAME", "CAPTURED", "OPERATOR", "FROM", "SIZE"}, rows)
		return nil
	})
}

// ---------------------------------------------------------------- read

func cliOpsRead(args []string) error {
	fs := cmdFlags("opsummary read")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	asJSON, asMD := flagBool(fs, "json"), flagBool(fs, "md")
	if len(pos) != 1 {
		return usageErr("opsummary read")
	}
	if asJSON && asMD {
		return errUsage{"--json or --md, not both"}
	}
	fails, err := opsCLIFail(fs)
	if err != nil {
		return err
	}
	return opsCLIWith(pos[0], fs, func(k *opsCLICase) error {
		r, err := k.read()
		if err != nil {
			return err
		}
		id := flagString(fs, "problem")
		var one *opsProblem
		if id != "" {
			if one, err = opsCLIProblem(r, id); err != nil {
				return err
			}
			id = one.ID
		}
		switch {
		case asJSON && one != nil:
			err = opsCLIPrint(one)
		case asJSON:
			err = opsCLIPrint(r)
		case asMD:
			var text string
			if text, err = k.note(id); err == nil {
				_, err = os.Stdout.WriteString(text)
			}
		case one != nil:
			opsCLIOne(os.Stdout, r, one, "", true)
		default:
			opsCLIReport(os.Stdout, r, pos[0])
		}
		if err != nil {
			return err
		}
		on, _ := opsOutSplit(r.Problems)
		for _, p := range on {
			if (one == nil || one.ID == p.ID) && fails(p.Severity) {
				return errExit{3}
			}
		}
		return nil
	})
}

// opsCLIProblem finds a problem by its id, or by its number in the list as `read` prints it.
func opsCLIProblem(r *opsReport, id string) (*opsProblem, error) {
	on, _ := opsOutSplit(r.Problems)
	if n, err := strconv.Atoi(id); err == nil && n >= 1 && n <= len(on) {
		return on[n-1], nil
	}
	var have []string
	for _, p := range r.Problems {
		if p.ID == id {
			return p, nil
		}
		have = append(have, p.ID)
	}
	if len(have) == 0 {
		return nil, errors.New("the capture has no problems")
	}
	return nil, fmt.Errorf("the capture has no problem %q; it has: %s", id, strings.Join(have, ", "))
}

func (k *opsCLICase) note(problem string) (string, error) {
	if k.c != nil {
		d, ok := (*App)(nil).opsNoteFor(k.c, k.pick, problem)
		if !ok {
			return "", errors.New("that problem is not in this capture")
		}
		d.Now = time.Now()
		return d.Markdown(), nil
	}
	q := url.Values{}
	if problem != "" {
		q.Set("problem", problem)
	}
	var out struct{ Text string }
	err := k.s.do("GET", k.path("note", q), nil, &out)
	return out.Text, err
}

func opsCLIReport(w io.Writer, r *opsReport, ref string) {
	opsCLISay(w, "", "  ", opsOutName(r)+": "+firstNonEmpty(r.Account.Headline, "no operator was recognised"))
	about := "Captured " + firstNonEmpty(opsOutTime(r.CapturedAt), "at an unknown time")
	if r.Coverage.Line != "" {
		about += " · " + r.Coverage.Line
	}
	opsCLISay(w, "", "  ", about)
	if len(r.Clusters) > 1 {
		var l []string
		for _, c := range r.Clusters {
			l = append(l, c.Label)
		}
		opsCLISay(w, "", "  ", "Clusters: "+strings.Join(l, ", ")+". --cluster narrows this to one.")
	}
	fmt.Fprintln(w)
	opsCLISay(w, "", "", r.Account.Plain)
	opsCLISay(w, "", "", r.Account.Aside)
	if len(r.Tiles) > 0 {
		fmt.Fprintln(w)
		var rows [][]string
		for _, t := range r.Tiles {
			rows = append(rows, opsCLICells(t.Label, firstNonEmpty(opsOutTones[t.Tone], t.Tone), t.Value, t.Hint))
		}
		cliTable(w, false, []string{"CHECK", "STATE", "WHAT", "MORE"}, rows)
	}
	on, _ := opsOutSplit(r.Problems)
	for i, p := range on {
		fmt.Fprintln(w)
		opsCLIOne(w, r, p, fmt.Sprintf("%d. ", i+1), false)
	}
	fmt.Fprintln(w)
	if len(on) == 0 {
		fmt.Fprintln(w, "No problems.")
	}
	notes := 0
	for i, f := range opsOutLoose(r) { // the worst first, the notes last
		if f.Severity == "note" {
			notes++
			continue
		}
		if i == 0 {
			fmt.Fprintln(w, "Findings no problem explains:")
		}
		opsCLISay(w, "  - ", "    ", f.Severity+": "+f.Title)
	}
	if notes > 0 {
		fmt.Fprintf(w, "%s that no problem explains; --json and the report have them.\n", k8sTally(notes, "note", "notes"))
	}
	for _, x := range r.Folds {
		if x.Key != "unexplained" { // listed above
			opsCLISay(w, "", "  ", x.Label+": "+x.Text)
		}
	}
	if len(on) > 0 {
		fmt.Fprintf(w, "\nOne problem whole: dbcanvas opsummary read %s --problem 1\n", ref)
	}
	if n := len(r.Missing); n > 0 {
		fmt.Fprintf(w, "The capture lacks %d %s. The request for them: dbcanvas opsummary ask %s\n", n, plural(n, "thing", "things"), ref)
	}
}

// opsCLIOne prints one problem: its chain in a line each, or whole with its excerpts and commands.
func opsCLIOne(w io.Writer, r *opsReport, p *opsProblem, mark string, whole bool) {
	in := strings.Repeat(" ", len(mark))
	opsCLISay(w, mark, in, strings.ToUpper(p.Severity)+" "+p.Title)
	in += "   "
	opsCLISay(w, in, in, k8sUpper(opsOutSince(p, r.CapturedAt))+opsOutIf(p.Rank != "", "; "+p.Rank))
	if whole {
		opsCLISay(w, in, in, p.Detail)
		fmt.Fprintln(w)
	}
	for _, s := range p.Steps {
		role := map[string]string{opsCause: "cause", opsConsequence: "then", opsRisk: "next"}[s.Role]
		place := ""
		if len(s.Evidence) > 0 {
			place = opsOutPlace(s.Evidence[0])
		}
		text := s.Title
		if whole && s.Detail != "" {
			text = opsOutSentence(text) + " " + s.Detail
		}
		if s.Trust != opsRecorded {
			text += " (" + opsOutTrust(s) + ")"
		}
		if place != "" && !whole {
			text += " [" + place + "]"
		}
		opsCLISay(w, fmt.Sprintf("%s%-6s ", in, role), in+"       ", text)
		if !whole {
			continue
		}
		for _, ct := range s.Evidence {
			opsCLISay(w, in+"       ", in+"       ", ct.Claim+" ["+opsOutPlace(ct)+"]")
			opsCLICmd(w, in+"       ", opsOutLines(ct.Excerpt))
		}
	}
	if !whole {
		if len(p.Next) > 0 {
			opsCLISay(w, in+"do     ", in+"       ", p.Next[0].Title)
			opsCLICmd(w, in+"         ", p.Next[0].Cmd)
		}
		return
	}
	for i, n := range p.Next {
		if i == 0 {
			fmt.Fprintln(w, "\n"+in+"What to do:")
		}
		opsCLISay(w, fmt.Sprintf("%s%d. ", in, i+1), in+"   ", opsOutStop(n.Title)+" "+n.Text+opsOutIf(n.Doc != "", " "+n.Doc))
		opsCLICmd(w, in+"     ", n.Cmd)
	}
	for i, x := range p.Alts {
		if i == 0 {
			fmt.Fprintln(w, "\n"+in+"What else would look like this:")
		}
		opsCLISay(w, in+"- ", in+"  ", opsOutSentence(x.What)+" "+x.Why)
		opsCLICmd(w, in+"     ", x.Cmd)
	}
	for i, x := range p.Ask {
		if i == 0 {
			fmt.Fprintln(w, "\n"+in+"What would settle it:")
		}
		opsCLISay(w, in+"- ", in+"  ", opsOutSentence(x.What)+" "+x.Cost)
		opsCLICmd(w, in+"     ", x.Cmd)
	}
	for _, x := range p.Known {
		opsCLISay(w, "\n"+in, in, "Matches the signature of "+x.Key+", which is not a diagnosis: "+opsOutStop(x.Title)+opsOutIf(x.Fixed != "", " Fixed in "+x.Fixed+"."))
	}
}

// ---------------------------------------------------------------- capture

// opsCLIPoll is how often a capture that runs is asked for.
var opsCLIPoll = 2 * time.Second

func cliOpsCapture(args []string) error {
	fs := cmdFlags("opsummary capture")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageErr("opsummary capture")
	}
	if flagInt(fs, "lines") < 0 {
		return errUsage{"--lines cannot be negative"}
	}
	asJSON := flagBool(fs, "json")
	opt := map[string]any{"namespaces": append([]string{}, flagList(fs, "n")...), "resource": flagString(fs, "resource"), "noSummaries": flagBool(fs, "no-summaries"),
		"logLines": flagInt(fs, "lines"), "noExtra": flagBool(fs, "no-extra")}
	return withDBCanvas(func(s ctl) error {
		t, err := s.findK8s(pos[0], at(pos, 1))
		if err != nil {
			return err
		}
		if flagBool(fs, "command") {
			q := url.Values{"src": {t.Src}, "clusters": {"0"}, "ns": {strings.Join(flagList(fs, "n"), ",")}, "resource": {flagString(fs, "resource")}}
			for name, key := range map[string]string{"no-summaries": "nosummaries", "no-extra": "noextra"} {
				if flagBool(fs, name) {
					q.Set(key, "1")
				}
			}
			if n := flagInt(fs, "lines"); n > 0 {
				q.Set("lines", fmt.Sprint(n))
			}
			raw, err := s.raw("GET", "/api/opsummary/capture/options?"+q.Encode(), nil)
			if err != nil {
				return err
			}
			var d struct {
				Problem  string `json:"problem"`
				Commands []struct {
					Version, Line string
					After         []string
				} `json:"commands"`
			}
			if err := json.Unmarshal(raw, &d); err != nil {
				return err
			}
			if d.Problem != "" {
				return errors.New(d.Problem)
			}
			if asJSON {
				return printJSON(map[string]any{"commands": d.Commands})
			}
			for _, c := range d.Commands {
				fmt.Printf("# percona-toolkit %s\n%s\n", c.Version, c.Line)
				for _, x := range c.After {
					opsCLISay(os.Stdout, "# then ", "# ", x)
				}
			}
			return nil
		}
		var started struct {
			Job   string `json:"job"`
			Label string `json:"label"`
		}
		if err := s.do("POST", "/api/opsummary/capture", map[string]any{"src": t.Src, "options": opt}, &started); err != nil {
			return err
		}
		if flagBool(fs, "no-wait") {
			if asJSON {
				return printJSON(started)
			}
			fmt.Printf("The capture of %s has begun. dbcanvas opsummary list shows it once it is kept.\n", t.Label)
			return nil
		}
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt)
		defer signal.Stop(stop)
		limit, said := time.After(flagDuration(fs, "timeout")), ""
		for {
			var st struct {
				captureState
				Dump     int64    `json:"dump"`
				Warnings []string `json:"warnings"`
			}
			if err := s.do("GET", "/api/opsummary/capture?job="+url.QueryEscape(started.Job), nil, &st); err != nil {
				return err
			}
			switch st.Status {
			case captureDone:
				for _, x := range st.Warnings {
					opsCLISay(os.Stderr, "note: ", "  ", x)
				}
				if asJSON {
					return printJSON(map[string]any{"dump": st.Dump, "message": st.Message, "warnings": opsSome(st.Warnings)})
				}
				fmt.Printf("Kept as capture %d. dbcanvas opsummary read %d says what is in it.\n", st.Dump, st.Dump)
				return nil
			case captureError:
				return errors.New(firstNonEmpty(k8sCLIText(st.Message, 0), "the capture failed"))
			}
			if st.Message != said && st.Message != "" {
				said = st.Message
				fmt.Fprintln(os.Stderr, k8sCLIText(said, 0))
			}
			select {
			case <-stop:
				fmt.Fprintln(os.Stderr, "dbcanvas: the capture goes on without this command; dbcanvas opsummary list shows it once it is kept")
				return errExit{130}
			case <-limit:
				fmt.Fprintln(os.Stderr, "dbcanvas: not finished in time; the capture goes on without this command")
				return errExit{3}
			case <-time.After(opsCLIPoll):
			}
		}
	})
}

// ---------------------------------------------------------------- compare

// opsCLICompare compares two captures, wherever each is.
func opsCLICompare(x, y, cluster string) (*opsComparison, error) {
	a, err := opsCLIRefOf(x)
	if err != nil {
		return nil, err
	}
	b, err := opsCLIRefOf(y)
	if err != nil {
		return nil, err
	}
	if a == b {
		return nil, errUsage{"both are the same capture"}
	}
	if a.id > 0 && b.id > 0 {
		out := &opsComparison{}
		err := withDBCanvas(func(s ctl) error {
			q := url.Values{"a": {a.src()}, "b": {b.src()}}
			if cluster != "" {
				q.Set("cluster", cluster)
			}
			return s.do("GET", "/api/opsummary/compare?"+q.Encode(), nil, out)
		})
		return out, err
	}
	ca, closeA, err := a.local()
	if err != nil {
		return nil, err
	}
	defer closeA()
	cb, closeB, err := b.local()
	if err != nil {
		return nil, err
	}
	defer closeB()
	ca, cb = opsTwoCases(ca, cb)
	return opsCompare(ca, cb, cluster, (*App)(nil).opsProblemsFor(ca, "all"), (*App)(nil).opsProblemsFor(cb, "all")), nil
}

func cliOpsCompare(args []string) error {
	fs := cmdFlags("opsummary compare")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	asJSON, asMD := flagBool(fs, "json"), flagBool(fs, "md")
	if len(pos) != 2 {
		return usageErr("opsummary compare")
	}
	if asJSON && asMD {
		return errUsage{"--json or --md, not both"}
	}
	fails, err := opsCLIFail(fs)
	if err != nil {
		return err
	}
	x, err := opsCLICompare(pos[0], pos[1], flagString(fs, "cluster"))
	if err != nil {
		return err
	}
	switch {
	case asJSON:
		err = opsCLIPrint(x)
	case asMD:
		d := opsCompareDoc(x)
		d.Now = time.Now()
		_, err = os.Stdout.WriteString(d.Markdown())
	default:
		opsCLICompared(os.Stdout, x)
	}
	if err != nil {
		return err
	}
	for _, p := range x.New {
		if !p.Aside && fails(p.Severity) {
			return errExit{3}
		}
	}
	return nil
}

func opsCLICompared(w io.Writer, x *opsComparison) {
	opsCLISay(w, "Before: ", "  ", opsOutSide(x.A))
	opsCLISay(w, "After:  ", "  ", opsOutSide(x.B))
	opsCLISay(w, "", "  ", x.Line)
	fmt.Fprintln(w)
	opsCLISay(w, "", "", x.Plain)
	for _, g := range []struct {
		head string
		l    []opsCompareProblem
	}{{"New", x.New}, {"Still there", x.Still}, {"Gone", x.Gone}} {
		fmt.Fprintf(w, "\n%s: %s\n", g.head, k8sTally(len(g.l), "problem", "problems"))
		for _, p := range g.l {
			opsCLISay(w, "  - ", "    ", p.Severity+": "+p.Title+opsOutIf(p.Unsure, " (not certain: the later capture does not hold what would show it)")+opsOutIf(p.Aside, " (set aside)"))
		}
	}
	if len(x.Rows) > 0 {
		fmt.Fprintln(w)
		var rows [][]string
		for _, r := range x.Rows {
			rows = append(rows, opsCLICells(opsOutIf(r.First, "first"), opsOutObj(&r.Obj), k8sCLIText(r.Field, 60), k8sCLIText(firstNonEmpty(r.A, "not there"), 34), k8sCLIText(firstNonEmpty(r.B, "not there"), 34), opsOutTime(r.At)))
		}
		cliTable(w, false, []string{"", "OBJECT", "WHAT", "BEFORE", "AFTER", "WHEN"}, rows)
		opsCLISay(w, "", "", opsOutFirstSay(x))
	}
	for _, n := range x.Notes {
		opsCLISay(w, "note: ", "  ", n)
	}
}

// ---------------------------------------------------------------- ask, copy

func cliOpsAsk(args []string) error {
	fs := cmdFlags("opsummary ask")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usageErr("opsummary ask")
	}
	return opsCLIWith(pos[0], fs, func(k *opsCLICase) error {
		var out struct {
			Asks []opsAsk `json:"asks"`
			Text string   `json:"text"`
		}
		id := flagString(fs, "problem")
		if id != "" {
			r, err := k.read()
			if err != nil {
				return err
			}
			p, err := opsCLIProblem(r, id)
			if err != nil {
				return err
			}
			id, out.Asks = p.ID, p.Ask
		}
		if k.c == nil {
			q := url.Values{}
			if id != "" {
				q.Set("problem", id)
			}
			if err := k.s.do("GET", k.path("ask", q), nil, &out); err != nil {
				return err
			}
		} else {
			if id == "" {
				out.Asks = opsAsksFor(k.c, (*App)(nil).opsProblemsFor(k.c, k.pick), k.pick)
			}
			out.Text = opsAskText(k.c, out.Asks)
		}
		out.Asks = opsSome(out.Asks)
		if flagBool(fs, "json") {
			return opsCLIPrint(out)
		}
		return opdCLIWrite(flagString(fs, "o"), []byte(strings.TrimRight(opsOutText(out.Text), "\n")+"\n"))
	})
}

// opsCLICopy is what the command needs of a copy (opscopy.go), whichever side made it.
type opsCLICopy struct {
	OK      bool   `json:"ok"`
	Why     string `json:"why"`
	Name    string `json:"name"`
	Says    string `json:"says"`
	File    string `json:"file"`
	Changes []struct {
		What, Was, Now, Why string
	} `json:"changes"`
}

func cliOpsCopy(args []string) error {
	fs := cmdFlags("opsummary copy")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usageErr("opsummary copy")
	}
	return opsCLIWith(pos[0], fs, func(k *opsCLICase) error {
		var raw []byte
		var err error
		if k.c != nil {
			raw, err = json.Marshal(opsCopyOf(k.c, k.pick, nil, opsMachine{}))
		} else {
			raw, err = k.s.raw("GET", k.path("copy", nil), nil)
		}
		if err != nil {
			return err
		}
		var d opsCLICopy
		if err := json.Unmarshal(raw, &d); err != nil {
			return err
		}
		if flagBool(fs, "json") {
			if err := opdCLIPrint(raw); err != nil {
				return err
			}
		}
		if !d.OK {
			return errors.New(firstNonEmpty(k8sCLIText(d.Why, 0), "this capture cannot be copied"))
		}
		if flagBool(fs, "json") {
			return nil
		}
		// What differs from the captured cluster goes to standard error: the file alone is on standard output.
		opsCLISay(os.Stderr, "", "  ", d.Says)
		for _, x := range d.Changes {
			s := x.What
			if x.Was != "" || x.Now != "" {
				s += ": " + firstNonEmpty(x.Was, "not set") + " -> " + firstNonEmpty(x.Now, "not set")
			}
			opsCLISay(os.Stderr, "  - ", "    ", opsOutSentence(s)+" "+x.Why)
		}
		out := flagString(fs, "o")
		if err := opdCLIWrite(out, []byte(strings.TrimRight(d.File, "\n")+"\n")); err != nil {
			return err
		}
		if out != "" && out != "-" {
			fmt.Fprintf(os.Stderr, "Deploy it with: dbcanvas up -f %s\n", out)
		}
		return nil
	})
}

// ---------------------------------------------------------------- still

func cliOpsStill(args []string) error {
	fs := cmdFlags("opsummary still")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 1 || len(pos) > 3 {
		return usageErr("opsummary still")
	}
	script, paste := flagBool(fs, "script"), flagString(fs, "paste")
	if script && paste != "" || len(pos) > 1 && (script || paste != "") {
		return errUsage{"name a running cluster, or --script, or --paste: one of them"}
	}
	fails, err := opsCLIFail(fs)
	if err != nil {
		return err
	}
	return opsCLIWith(pos[0], fs, func(k *opsCLICase) error {
		var said opsStillReport
		var err error
		switch {
		case script:
			text := ""
			if k.c != nil {
				var left []string
				text, left = opsStillScriptOf(k.c, (*App)(nil).opsProblemsFor(k.c, k.pick))
				for _, l := range left {
					opsCLISay(os.Stderr, "not in the script: ", "  ", l)
				}
			} else {
				b, err := k.s.raw("GET", k.path("still/script", url.Values{"format": {"sh"}}), nil)
				if err != nil {
					return err
				}
				text = string(b)
			}
			return opdCLIWrite(flagString(fs, "o"), []byte(text))
		case paste != "":
			var b []byte
			if paste == "-" {
				b, err = io.ReadAll(io.LimitReader(os.Stdin, 16<<20))
			} else {
				b, err = os.ReadFile(paste)
			}
			if err != nil {
				return err
			}
			if k.c != nil {
				r, err := opsStillRead(k.c, k.pick, (*App)(nil).opsProblemsFor(k.c, k.pick), string(b))
				if err != nil {
					return err
				}
				said = *r
			} else if err := k.s.do("POST", "/api/opsummary/still/paste", map[string]string{"src": k.src, "cluster": k.pick, "text": string(b)}, &said); err != nil {
				return err
			}
		case k.c != nil:
			return errors.New("a file is not asked against a running cluster: upload it to Operator Summary first and use its id, or run the script (--script) on the cluster and give back what it prints (--paste FILE)")
		default:
			live := ""
			if len(pos) > 1 {
				t, err := k.s.findK8s(pos[1], at(pos, 2))
				if err != nil {
					return err
				}
				live = t.Src
			}
			if err := k.s.do("POST", "/api/opsummary/still", map[string]string{"src": k.src, "cluster": k.pick, "live": live}, &said); err != nil {
				return err
			}
		}
		if flagBool(fs, "json") {
			if err := opsCLIPrint(said); err != nil {
				return err
			}
		} else {
			opsCLIStill(os.Stdout, &said)
		}
		for _, r := range said.Rows {
			if (r.Answer == "still" || r.Answer == "changed") && fails(r.Severity) {
				return errExit{3}
			}
		}
		return nil
	})
}

var opsStillWords = map[string]string{"still": "still true", "changed": "changed", "fixed": "fixed", "unknown": "cannot tell"}

func opsCLIStill(w io.Writer, r *opsStillReport) {
	s := "Asked " + firstNonEmpty(r.Label, r.Live, "with the script")
	if r.CheckedAt > 0 {
		s += " at " + opsOutTime(r.CheckedAt)
	}
	opsCLISay(w, "", "  ", s+".")
	for _, n := range append([]string{r.Note}, r.Notes...) {
		opsCLISay(w, "note: ", "  ", n)
	}
	if len(r.Rows) == 0 {
		fmt.Fprintln(w, "The capture has no problems to ask about.")
		return
	}
	fmt.Fprintln(w)
	var rows [][]string
	for _, x := range r.Rows {
		rows = append(rows, []string{firstNonEmpty(opsStillWords[x.Answer], x.Answer), x.Severity, k8sCLIText(opsOutText(x.Title), 90)})
	}
	cliTable(w, false, []string{"ANSWER", "SEVERITY", "PROBLEM"}, rows)
	fmt.Fprintln(w)
	for _, x := range r.Rows {
		opsCLISay(w, "- ", "  ", opsOutStop(x.Title)+" "+x.Say)
	}
}

// ---------------------------------------------------------------- report, file

func cliOpsReport(args []string) error {
	fs := cmdFlags("opsummary report")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageErr("opsummary report")
	}
	out, format := flagString(fs, "o"), flagString(fs, "format")
	if format == "" {
		format = orDefault(strings.TrimPrefix(strings.ToLower(filepath.Ext(out)), "."), "md")
		if format == "markdown" {
			format = "md"
		}
	}
	if opsReportTypes[format] == "" {
		return errUsage{fmt.Sprintf("--format is md, pdf or json, not %q", format)}
	}
	if format == "pdf" && out == "" {
		return errUsage{"a PDF needs -o FILE (-o - for standard output)"}
	}
	if len(pos) == 2 {
		x, err := opsCLICompare(pos[0], pos[1], flagString(fs, "cluster"))
		if err != nil {
			return err
		}
		b, err := (&opsReportFile{Format: opsReportFormat, Comparison: x}).render(format, time.Now())
		if err != nil {
			return err
		}
		return opdCLIWrite(out, b)
	}
	return opsCLIWith(pos[0], fs, func(k *opsCLICase) error {
		var b []byte
		var err error
		if k.c != nil {
			f := &opsReportFile{}
			b, err = (*App)(nil).opsReportFileOf(k.c, k.pick, f.moments(format)).render(format, time.Now())
		} else {
			b, err = k.s.raw("GET", k.path("report", url.Values{"format": {format}}), nil)
		}
		if err != nil {
			return err
		}
		return opdCLIWrite(out, b)
	})
}

// cliOpsFile prints a file of a capture, masked, so that a place a problem cites can be read:
// opsummary file 12 pxc/pods.yaml:2340. Without a file it lists them.
func cliOpsFile(args []string) error {
	fs := cmdFlags("opsummary file")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) < 1 || len(pos) > 2 {
		return usageErr("opsummary file")
	}
	around := flagInt(fs, "around")
	if around < 0 {
		return errUsage{"--around cannot be negative"}
	}
	r, err := opsCLIRefOf(pos[0])
	if err != nil {
		return err
	}
	c, done, err := r.local()
	if err != nil {
		return err
	}
	defer done()
	want := strings.TrimPrefix(at(pos, 1), "/")
	name, line := want, 0
	if c.Files[want] == nil {
		if i := strings.LastIndexByte(want, ':'); i > 0 {
			if n, err := strconv.Atoi(want[i+1:]); err == nil && n > 0 {
				name, line = want[:i], n
			}
		}
	}
	if _, ok := c.Files[name]; !ok {
		// Not a file: a folder, a pattern, or nothing at all, which is every file.
		var l []string
		for _, f := range sortedKeysOf(c.Files) {
			if hit, _ := path.Match(name, f); hit || name == "" || strings.HasPrefix(f, strings.TrimSuffix(name, "/")+"/") {
				l = append(l, f)
			}
		}
		if len(l) == 0 || line > 0 {
			return fmt.Errorf("the capture has no file %q (dbcanvas opsummary file %s lists them)", name, pos[0])
		}
		if flagBool(fs, "json") {
			return printJSON(map[string]any{"files": l})
		}
		for _, f := range l {
			fmt.Println(k8sCLIText(f, 0))
		}
		return nil
	}
	from, to := 1, 0
	if line > 0 {
		from, to = max(1, line-around), line+around
	}
	var lines []opsLine
	last := 0
	err = c.EachLine(name, from, func(n int, text string) bool {
		if to > 0 && n > to {
			return false
		}
		last = n
		if flagBool(fs, "json") || line > 0 {
			x := opsLine{N: n, Text: text}
			if n == line {
				x.Mark = strings.TrimSpace(text)
			}
			lines = append(lines, x)
		} else {
			_, err = fmt.Println(opsCLIClean(text))
		}
		return err == nil
	})
	switch {
	case err != nil:
		return err
	case line > 0 && last < line:
		return fmt.Errorf("%s has no line %d", name, line)
	case flagBool(fs, "json"):
		return printJSON(map[string]any{"file": name, "lines": opsSome(lines)})
	case line > 0:
		for _, l := range strings.Split(strings.TrimRight(opsOutLines(lines), "\n"), "\n") {
			fmt.Println(opsCLIClean(l))
		}
	}
	return nil
}

// opsCLIClean takes the control characters out of a line of somebody's log, and keeps its spaces.
func opsCLIClean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 && r != '\t' || r >= 127 && r < 160 {
			return -1
		}
		return r
	}, s)
}
