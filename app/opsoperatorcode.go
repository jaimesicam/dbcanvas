package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// opsoperatorcode.go: from a message to the statement that writes it, with no debuggable cluster. The
// source of the operator's release is one tarball from GitHub, fetched when a message is opened the first
// time and kept on disk; the Operator debugger's index reads it, and shares it when it has it already.

// opsOpCodeRelease is the source a log can be read against.
type opsOpCodeRelease struct {
	Repo    string `json:"repo"`              // percona/percona-xtradb-cluster-operator
	Version string `json:"version,omitempty"` // a release
	Commit  string `json:"commit,omitempty"`  // for an image that is none, from what the operator says as it starts
	Have    bool   `json:"have"`              // on this machine already
}

var opsOpRepos = map[string]string{"pxc": "percona/percona-xtradb-cluster-operator", "ps": "percona/percona-server-mysql-operator", "psmdb": "percona/percona-server-mongodb-operator",
	"pg": "percona/percona-postgresql-operator", "everest": "percona/everest-operator", "cnpg": "cloudnative-pg/cloudnative-pg", "pgo": "CrunchyData/postgres-operator"}

var opsOpCommit = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

func opsOpReleaseOf(op *opsOperatorOne, lines []*opsOpLine) *opsOpCodeRelease {
	r := &opsOpCodeRelease{Repo: opsOpRepos[op.Kind]}
	if r.Repo == "" {
		return nil
	}
	if v := opsOpSemver.FindString(op.Version); v == op.Version && v != "" {
		r.Version = v
	}
	if r.Version == "" {
		for _, l := range lines {
			for _, f := range l.KV {
				if strings.EqualFold(f.Name, "gitCommit") && opsOpCommit.MatchString(f.Value) {
					r.Commit = f.Value // of the last start
				}
			}
		}
	}
	if r.Version == "" && r.Commit == "" {
		return nil
	}
	return r
}

func (r *opsOpCodeRelease) name() string {
	if r.Version != "" {
		return "release " + r.Version
	}
	return "commit " + r.Commit[:min(12, len(r.Commit))]
}

func (r *opsOpCodeRelease) ref() string {
	if r.Version != "" {
		return "v" + r.Version
	}
	return r.Commit
}

// opsOpSourceHost is where a tarball comes from; a test has its own.
var opsOpSourceHost = "https://github.com"

func (r *opsOpCodeRelease) url() string {
	if r.Version != "" {
		return opsOpSourceHost + "/" + r.Repo + "/archive/refs/tags/v" + r.Version + ".tar.gz"
	}
	return opsOpSourceHost + "/" + r.Repo + "/archive/" + r.Commit + ".tar.gz"
}

// ---------------------------------------------------------------- the disk

// opsOpSourceKeep bounds what the tarballs take on disk; the ones used last stay.
const opsOpSourceKeep = 200 << 20

func opsOpSourceDir() string {
	return filepath.Join(filepath.Dir(envOr("DB_PATH", "dbcanvas.db")), "opsummary", "src")
}

func (r *opsOpCodeRelease) file(kind string) string {
	return filepath.Join(opsOpSourceDir(), kind+"-"+orDefault(r.Version, r.Commit)+".tar.gz")
}

// opsOpKept are the places a release may lie: fetched here, or by the Operator debugger.
func (r *opsOpCodeRelease) kept(kind string) []string {
	l := []string{r.file(kind)}
	if r.Version != "" {
		l = append(l, opdSrcTarball(kind, r.Version))
	}
	return l
}

func (r *opsOpCodeRelease) have(kind string) bool {
	if opdSrcHeld(r.key(kind)) != nil {
		return true
	}
	for _, p := range r.kept(kind) {
		if st, err := os.Stat(p); err == nil && st.Size() > 0 {
			return true
		}
	}
	return false
}

// key is the Operator debugger's for a release, so that both use one index.
func (r *opsOpCodeRelease) key(kind string) string {
	return "release|" + kind + "|" + orDefault(r.Version, r.Commit)
}

var opsOpSourceMu sync.Mutex

func opsOpSourceSave(file string, tgz []byte, limit int64) {
	opsOpSourceMu.Lock()
	defer opsOpSourceMu.Unlock()
	dir := filepath.Dir(file)
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "get-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(tgz)
	if cerr := tmp.Close(); werr != nil || cerr != nil || os.Rename(tmp.Name(), file) != nil {
		os.Remove(tmp.Name())
		return
	}
	opsOpSourceTrim(dir, file, limit)
}

// opsOpSourceTrim deletes the tarballs used longest ago until the rest fit. It touches only its own
// directory, never the debugger's.
func opsOpSourceTrim(dir, keep string, limit int64) {
	l, _ := os.ReadDir(dir)
	var files []fs.FileInfo
	total := int64(0)
	for _, e := range l {
		if i, err := e.Info(); err == nil && !e.IsDir() && strings.HasSuffix(e.Name(), ".tar.gz") {
			files = append(files, i)
			total += i.Size()
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().Before(files[j].ModTime()) })
	for _, i := range files {
		if total <= limit {
			return
		}
		if p := filepath.Join(dir, i.Name()); p != keep && os.Remove(p) == nil {
			total -= i.Size()
		}
	}
}

// ---------------------------------------------------------------- the source

// opsOpSource is the parsed source of a release: held, kept on disk, on a cluster or in a Repository of
// DBCanvas, or from GitHub.
func (a *App) opsOpSource(ctx context.Context, kind string, r *opsOpCodeRelease) (*opdSourceIndex, error) {
	key := r.key(kind)
	if ix := opdSrcHeld(key); ix != nil {
		return ix, nil
	}
	onDisk := false
	for _, p := range r.kept(kind) {
		if st, err := os.Stat(p); err == nil && st.Size() > 0 {
			onDisk = true
		}
	}
	if !onDisk && r.Version != "" && a != nil && a.store != nil && k3dOperatorRepos[kind] != "" {
		for _, v := range a.opdSrcVersions(kind) {
			if v.Version == r.Version && (v.target != nil || v.repoCID != "") {
				if ix, err := a.opdRelease(ctx, kind, r.Version); err == nil {
					return ix, nil
				}
			}
		}
	}
	return opdSrcOnce(ctx, key, func(ctx context.Context) (*opdSourceIndex, error) {
		read := func(tgz []byte) (*opdSourceIndex, error) {
			raw, err := gunzip(tgz)
			if err != nil {
				return nil, fmt.Errorf("the source of %s cannot be unpacked: %w", r.name(), err)
			}
			files, err := opdSrcUntar(strings.NewReader(string(raw)), true)
			if err != nil {
				return nil, fmt.Errorf("the source of %s cannot be unpacked: %w", r.name(), err)
			}
			return opdParseSources(kind, orDefault(r.Version, r.Commit), files)
		}
		for _, p := range r.kept(kind) {
			if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
				if ix, err := read(b); err == nil {
					if p == r.file(kind) {
						now := time.Now()
						os.Chtimes(p, now, now)
					}
					return ix, nil
				}
			}
		}
		ctx, cancel := context.WithTimeout(ctx, 100*time.Second)
		defer cancel()
		tgz, err := httpGetBytes(ctx, r.url())
		if err != nil {
			return nil, &opsOpNoSource{r, err}
		}
		ix, err := read(tgz)
		if err == nil {
			opsOpSourceSave(r.file(kind), tgz, opsOpSourceKeep)
		}
		return ix, err
	})
}

type opsOpNoSource struct {
	r   *opsOpCodeRelease
	err error
}

func (e *opsOpNoSource) Unwrap() error { return e.err }

func (e *opsOpNoSource) Error() string {
	why := e.err.Error()
	var u *url.Error
	switch {
	case strings.HasSuffix(why, "404 Not Found"):
		return "GitHub has no source for " + e.r.name() + " of " + e.r.Repo + "."
	case errors.Is(e.err, context.DeadlineExceeded):
		why = "it took too long"
	case errors.As(e.err, &u):
		why = u.Err.Error()
	}
	return "The source of " + e.r.Repo + ", " + e.r.name() + ", is not on this machine and could not be downloaded from github.com: " + why + ". DBCanvas needs the internet for this once; the release is kept afterwards."
}

// ---------------------------------------------------------------- the answer

type opsOpCode struct {
	Found   bool             `json:"found"`
	Note    string           `json:"note,omitempty"` // why not, or what to know about it
	Message string           `json:"message"`
	Sample  string           `json:"sample"` // the line, for the Operator debugger
	Kind    string           `json:"operator"`
	Repo    string           `json:"repo,omitempty"`
	Version string           `json:"version,omitempty"`
	Commit  string           `json:"commit,omitempty"`
	File    string           `json:"file,omitempty"`
	Line    int              `json:"line,omitempty"`
	Func    string           `json:"func,omitempty"`
	Lines   []opsLine        `json:"lines"`
	Places  []opsOpCodePlace `json:"places"` // every place that could have written it, best first; the first is the one above
}

type opsOpCodePlace struct {
	File  string    `json:"file"`
	Line  int       `json:"line"`
	Func  string    `json:"func,omitempty"`
	Kind  string    `json:"kind"`
	Says  string    `json:"says"` // why it is offered
	Sure  bool      `json:"sure"`
	Lines []opsLine `json:"lines"`
	URL   string    `json:"url,omitempty"`
}

// opsOpAroundCode is the code around a line: the function it is in when that is short.
func opsOpAroundCode(ix *opdSourceIndex, file string, line int) []opsLine {
	f := ix.files[file]
	if f == nil {
		return []opsLine{}
	}
	from, to := line-12, line+14
	if fn := ix.at(file, line); fn != nil {
		from, to = max(from, fn.Line), min(to, fn.End)
	}
	from = max(1, from)
	out := []opsLine{}
	for i, t := range strings.Split(opdSrcLines(f.src, from, to), "\n") {
		if from+i > to {
			break
		}
		x := opsLine{N: from + i, Text: strings.ReplaceAll(t, "\t", "    ")}
		if x.N == line {
			x.Mark = strings.TrimSpace(x.Text)
		}
		out = append(out, x)
	}
	return out
}

// opsOpCodeOf finds the code behind a group.
func (a *App) opsOpCodeOf(ctx context.Context, c *opsCase, id string) (*opsOpCode, bool) {
	var op *opsOperatorOne
	var g *opsMsgGroup
	for i := range c.OperatorView().Operators {
		o := &c.OperatorView().Operators[i]
		for j := range o.Groups {
			if o.Groups[j].ID == id {
				op, g = o, &o.Groups[j]
			}
		}
	}
	if g == nil {
		return nil, false
	}
	out := &opsOpCode{Message: g.Message, Sample: g.Sample, Kind: op.Kind, Version: op.Version, Lines: []opsLine{}, Places: []opsOpCodePlace{}}
	fromTrace := func() {
		if g.Frame != nil && g.Frame.Line > 0 {
			out.File, out.Line, out.Func = g.Frame.File, g.Frame.Line, g.Frame.Func
			out.Note += " The stack trace in the log names the place itself: " + g.Frame.File + ":" + fmt.Sprint(g.Frame.Line) + "."
		}
	}
	if op.Code == nil {
		out.Note = "Which release this operator is cannot be told from the capture, so its source cannot be fetched."
		if opsOpRepos[op.Kind] == "" {
			out.Note = "DBCanvas does not know where the source of this operator is."
		}
		fromTrace()
		return out, true
	}
	out.Repo, out.Version, out.Commit = op.Code.Repo, op.Code.Version, op.Code.Commit
	ix, err := a.opsOpSource(ctx, op.Kind, op.Code)
	if err != nil {
		out.Note = err.Error()
		fromTrace()
		return out, true
	}
	at := op.lines[g.ID]
	all := strings.Split(string(c.Files[at.file]), "\n")
	text := ""
	if at.line > 0 && at.end <= len(all) {
		text = strings.Join(all[at.line-1:at.end], "\n")
	}
	found, _ := ix.FromLog(text)
	for i, m := range found {
		if i == 6 || ix.files[m.File] == nil {
			break
		}
		p := opsOpCodePlace{File: m.File, Line: m.Line, Func: m.Func, Kind: m.Kind, Says: m.Says, Lines: opsOpAroundCode(ix, m.File, m.Line)}
		p.Sure = m.Kind != "text" && (i > 0 || len(found) == 1 || m.Score >= 1.15*found[1].Score || m.Score >= 95)
		p.URL = "https://github.com/" + op.Code.Repo + "/blob/" + op.Code.ref() + "/" + m.File + "#L" + fmt.Sprint(m.Line)
		out.Places = append(out.Places, p)
	}
	if len(out.Places) == 0 {
		out.Note = "This text is not in the operator's own source. A library wrote it, or it is put together as the operator runs."
		fromTrace()
		return out, true
	}
	b := out.Places[0]
	out.Found, out.File, out.Line, out.Func, out.Lines = true, b.File, b.Line, b.Func, b.Lines
	if !b.Sure {
		out.Note = "Which statement wrote it is not certain; these are the places that could have."
	}
	return out, true
}

// opsOpHave says of each operator whether its source is here already; it can come after the view was made.
func opsOpHave(v *opsOperatorView) {
	for i := range v.Operators {
		if r := v.Operators[i].Code; r != nil {
			x := *r
			x.Have = r.have(v.Operators[i].Kind)
			v.Operators[i].Code = &x
		}
	}
}

func (a *App) handleOpsOperatorCode(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	out, ok := a.opsOpCodeOf(r.Context(), c, r.URL.Query().Get("group"))
	if !ok {
		writeErr(w, http.StatusNotFound, "that message is not in this capture")
		return
	}
	if r.Context().Err() != nil {
		return // whoever asked has left; the download goes on for the next one
	}
	writeJSON(w, http.StatusOK, out)
}
