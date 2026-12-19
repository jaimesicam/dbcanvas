package main

// Query Runner — saved scenarios and presets. A scenario is the whole form as YAML
// (qrScenario). Presets are scenario files shipped in the repository
// (queryrun_scenarios/*.yaml), embedded in the binary and written to
// <data>/queryrun/scenarios/presets/ when missing or older than the binary, so one
// format is exercised by every preset and a preset can be read, copied and published as
// it is. The page shows presets read-only; Duplicate makes an editable copy among the
// user's own scenarios in <data>/queryrun/scenarios/.

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

//go:embed queryrun_scenarios/*.yaml
var qrPresetFS embed.FS

// qrScenarioDir is <data>/queryrun/scenarios; main sets it. Empty in tests, where the
// presets are read from the embedded copy and saving is refused.
var qrScenarioDir string

var qrScenarioNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func qrPresetDir() string {
	if qrScenarioDir == "" {
		return ""
	}
	return filepath.Join(qrScenarioDir, "presets")
}

// qrInstallPresets writes the shipped presets to the data folder: each one that is
// missing there or older than the binary that ships it.
func qrInstallPresets() {
	dir := qrPresetDir()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("query runner presets: %v", err)
		return
	}
	var built time.Time
	if exe, err := os.Executable(); err == nil {
		if st, err := os.Stat(exe); err == nil {
			built = st.ModTime()
		}
	}
	entries, _ := fs.ReadDir(qrPresetFS, "queryrun_scenarios")
	for _, e := range entries {
		dst := filepath.Join(dir, e.Name())
		if st, err := os.Stat(dst); err == nil && !st.ModTime().Before(built) {
			continue
		}
		b, err := qrPresetFS.ReadFile("queryrun_scenarios/" + e.Name())
		if err != nil {
			continue
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			log.Printf("query runner presets: %v", err)
		}
	}
}

// qrScenarioEntry is a scenario as the list shows it.
type qrScenarioEntry struct {
	Name       string          `json:"name"` // the file's stem: the scenario's address
	Title      string          `json:"title"`
	Note       string          `json:"note,omitempty"`
	Engines    []string        `json:"engines,omitempty"`
	Creates    string          `json:"creates,omitempty"`
	Cards      []qrCardSpec    `json:"cards"`
	CardCount  int             `json:"cardCount"`
	CleanupSQL string          `json:"cleanupSQL,omitempty"`
	Expect     []qrExpect      `json:"expect,omitempty"`
	Evidence   *qrEvidenceSpec `json:"evidence,omitempty"` // loaded with the preset: without these
	Faults     []qrFault       `json:"faults,omitempty"`   // a preset's fault was dropped on Load
	Labels     []string        `json:"labels,omitempty"`
	DurationS  int             `json:"durationS"` // the longest a run can take, from start rules and time limits
	Preset     bool            `json:"preset"`
	Problem    string          `json:"problem,omitempty"` // a file that does not parse
}

// qrParseScenario reads a scenario file, YAML or JSON.
func qrParseScenario(b []byte) (qrScenario, error) {
	var sc qrScenario
	j, err := yaml.YAMLToJSON(b)
	if err != nil {
		return sc, err
	}
	dec := json.NewDecoder(strings.NewReader(string(j)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sc); err != nil {
		return sc, err
	}
	return sc, nil
}

// qrScenarioProblems validates a scenario. A preset, or any scenario saved without
// servers, names no server: those problems are left for the run, where the server is
// chosen.
func qrScenarioProblems(sc qrScenario, needServers bool) qrProblems {
	var out qrProblems
	if strings.TrimSpace(sc.Name) == "" {
		out = append(out, qrProblem{Field: "name", Message: "a scenario needs a name"})
	}
	for _, p := range qrValidate(sc.Cards) {
		if !needServers && p.Field == "server" {
			continue
		}
		out = append(out, p)
	}
	out = append(out, qrValidateExpect(sc.Expect, sc.Cards)...)
	if _, err := qrParseScript(sc.CleanupSQL); err != nil {
		out = append(out, qrProblem{Field: "cleanupSQL", Message: err.Error()})
	}
	return out
}

// qrScenarioDuration is the longest a run of the scenario can last: each card ends at
// the latest its start rule allows plus its time limit.
func qrScenarioDuration(cards []qrCardSpec) int {
	end := map[string]int{}
	var resolve func(c qrCardSpec, depth int) int
	resolve = func(c qrCardSpec, depth int) int {
		if v, ok := end[c.ID]; ok {
			return v
		}
		start := 0
		switch c.Start.Kind {
		case "delay":
			start = (c.Start.DelayMs + 999) / 1000
		case "card":
			if o := qrFindSpec(cards, c.Start.Card); o != nil && depth < len(cards) {
				start = resolve(*o, depth+1)
				if c.Start.Event != "finishes" {
					start = start - o.TimeLimitS
					if start < 0 {
						start = 0
					}
				}
			}
		}
		v := start + c.TimeLimitS
		end[c.ID] = v
		return v
	}
	best := 0
	for _, c := range cards {
		if c.Skip {
			continue
		}
		if v := resolve(c, 0); v > best {
			best = v
		}
	}
	return best
}

func qrEntryOf(name string, sc qrScenario, preset bool) qrScenarioEntry {
	e := qrScenarioEntry{Name: name, Title: sc.Name, Note: sc.Note, Engines: sc.Engines, Creates: sc.Creates,
		Cards: sc.Cards, CardCount: len(sc.Cards), CleanupSQL: sc.CleanupSQL, Expect: sc.Expect, Evidence: sc.Evidence, Faults: sc.Faults, DurationS: qrScenarioDuration(sc.Cards), Preset: preset}
	for _, c := range sc.Cards {
		e.Labels = append(e.Labels, qrLabelOf(c))
	}
	return e
}

// qrReadScenarioFile reads one stored scenario, a preset (from the data folder, or the
// embedded copy when the folder is not there) or one of the user's.
func qrReadScenarioFile(name string) (qrScenario, bool, error) {
	if !qrScenarioNameRe.MatchString(name) {
		return qrScenario{}, false, os.ErrNotExist
	}
	if dir := qrPresetDir(); dir != "" {
		if b, err := os.ReadFile(filepath.Join(dir, name+".yaml")); err == nil {
			sc, err := qrParseScenario(b)
			sc.Preset = true
			return sc, true, err
		}
	}
	if b, err := qrPresetFS.ReadFile("queryrun_scenarios/" + name + ".yaml"); err == nil {
		sc, err := qrParseScenario(b)
		sc.Preset = true
		return sc, true, err
	}
	if qrScenarioDir == "" {
		return qrScenario{}, false, os.ErrNotExist
	}
	b, err := os.ReadFile(filepath.Join(qrScenarioDir, name+".yaml"))
	if err != nil {
		return qrScenario{}, false, err
	}
	sc, err := qrParseScenario(b)
	return sc, false, err
}

func qrIsPreset(name string) bool {
	if _, err := qrPresetFS.ReadFile("queryrun_scenarios/" + name + ".yaml"); err == nil {
		return true
	}
	if dir := qrPresetDir(); dir != "" {
		if _, err := os.Stat(filepath.Join(dir, name+".yaml")); err == nil {
			return true
		}
	}
	return false
}

// qrListScenarios is every preset, then the user's scenarios, by title.
func qrListScenarios() []qrScenarioEntry {
	out := []qrScenarioEntry{}
	seen := map[string]bool{}
	add := func(name string, b []byte, preset bool) {
		if seen[name] {
			return
		}
		seen[name] = true
		sc, err := qrParseScenario(b)
		e := qrEntryOf(name, sc, preset)
		if err != nil {
			e.Title, e.Problem = name, err.Error()
		}
		out = append(out, e)
	}
	if dir := qrPresetDir(); dir != "" {
		files, _ := filepath.Glob(filepath.Join(dir, "*.yaml"))
		for _, f := range files {
			if b, err := os.ReadFile(f); err == nil {
				add(strings.TrimSuffix(filepath.Base(f), ".yaml"), b, true)
			}
		}
	}
	entries, _ := fs.ReadDir(qrPresetFS, "queryrun_scenarios")
	for _, e := range entries {
		b, _ := qrPresetFS.ReadFile("queryrun_scenarios/" + e.Name())
		add(strings.TrimSuffix(e.Name(), ".yaml"), b, true)
	}
	if qrScenarioDir != "" {
		files, _ := filepath.Glob(filepath.Join(qrScenarioDir, "*.yaml"))
		for _, f := range files {
			if b, err := os.ReadFile(f); err == nil {
				add(strings.TrimSuffix(filepath.Base(f), ".yaml"), b, false)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Preset != out[j].Preset {
			return out[i].Preset
		}
		return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title)
	})
	return out
}

// qrSlug is a file name made from a scenario's title.
func qrSlug(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 60 {
		s = strings.Trim(s[:60], "-")
	}
	if s == "" {
		s = "scenario"
	}
	return s
}

// qrScenarioYAML is a scenario as its file is written.
func qrScenarioYAML(sc qrScenario) ([]byte, error) {
	sc.Preset = false
	j, err := json.Marshal(sc)
	if err != nil {
		return nil, err
	}
	return yaml.JSONToYAML(j)
}

// qrSaveScenario writes one of the user's scenarios.
func qrSaveScenario(name string, sc qrScenario) error {
	if qrScenarioDir == "" {
		return fmt.Errorf("no data folder to save scenarios in")
	}
	if !qrScenarioNameRe.MatchString(name) {
		return fmt.Errorf("a scenario's name is lower-case letters, digits, - and _ (got %q)", name)
	}
	if qrIsPreset(name) {
		return fmt.Errorf("%q is a preset, which cannot be changed: Duplicate it", name)
	}
	b, err := qrScenarioYAML(sc)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(qrScenarioDir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(qrScenarioDir, "."+name+".tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(qrScenarioDir, name+".yaml"))
}

// ---- handlers ----

func (a *App) handleQRScenarios(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, qrListScenarios())
}

// handleQRScenario answers one scenario as JSON, or as its YAML file with ?format=yaml.
func (a *App) handleQRScenario(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	name := r.PathValue("name")
	sc, _, err := qrReadScenarioFile(name)
	if err != nil {
		if os.IsNotExist(err) {
			writeErr(w, http.StatusNotFound, "no scenario "+name)
			return
		}
		writeErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("%s does not parse: %v", name, err))
		return
	}
	if r.URL.Query().Get("format") == "yaml" {
		b, err := qrScenarioYAML(sc)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/yaml")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.yaml"`, name))
		w.Write(b)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "preset": sc.Preset, "scenario": sc,
		"problems": qrScenarioProblems(sc, false)})
}

// qrReadScenarioBody reads a scenario sent as JSON, or as YAML (Import).
func qrReadScenarioBody(r *http.Request) (qrScenario, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return qrScenario{}, err
	}
	return qrParseScenario(b)
}

// handleQRScenarioSave saves one of the user's scenarios: POST /api/queryrun/scenarios
// names it from its title, POST …/scenarios/{name} replaces that one.
func (a *App) handleQRScenarioSave(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	sc, err := qrReadScenarioBody(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "not a scenario: "+err.Error())
		return
	}
	if p := qrScenarioProblems(sc, false); p.blocking() {
		qrWriteProblems(w, p)
		return
	}
	name := r.PathValue("name")
	if name == "" {
		name = qrSlug(sc.Name)
		if qrIsPreset(name) {
			name += "-mine"
		}
	}
	if err := qrSaveScenario(name, sc); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, qrEntryOf(name, sc, false))
}

func (a *App) handleQRScenarioDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	name := r.PathValue("name")
	if qrIsPreset(name) {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("%q is a preset, which cannot be deleted", name))
		return
	}
	if !qrScenarioNameRe.MatchString(name) || qrScenarioDir == "" {
		writeErr(w, http.StatusNotFound, "no scenario "+name)
		return
	}
	if err := os.Remove(filepath.Join(qrScenarioDir, name+".yaml")); err != nil {
		if os.IsNotExist(err) {
			writeErr(w, http.StatusNotFound, "no scenario "+name)
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleQRScenarioDuplicate makes an editable copy of a preset or a scenario.
func (a *App) handleQRScenarioDuplicate(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	src := r.PathValue("name")
	sc, _, err := qrReadScenarioFile(src)
	if err != nil {
		writeErr(w, http.StatusNotFound, "no scenario "+src)
		return
	}
	sc.Name = strings.TrimSpace(sc.Name) + " (copy)"
	sc.Preset = false
	base := strings.TrimSuffix(qrSlug(sc.Name), "-copy")
	name := base + "-copy"
	for i := 2; ; i++ {
		_, _, err := qrReadScenarioFile(name)
		if os.IsNotExist(err) {
			break
		}
		name = fmt.Sprintf("%s-copy-%d", base, i)
	}
	if err := qrSaveScenario(name, sc); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, qrEntryOf(name, sc, false))
}
