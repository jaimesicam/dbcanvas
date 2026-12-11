package main

// logsummary_promote.go — an uploaded bundle with a confirmed truth becomes a lab case,
// so an incident confirmed elsewhere is checked by every reading after it.
//
// Redaction happens in the page, with the Redactor the Scratchboard already has, because the
// reader must see what is masked — the counts and the mapping — before anything is kept. The
// page sends the redacted files and the redacted notes; the server never stores the originals
// as a case. What the server decides on its own is what the case must find: the findings of
// the incidents the notes confirm, read from the bundle as it is, so the expectation cannot
// be edited into agreement with whatever the redacted reading says.
//
// Who may promote: the owner of the bundle, never a guest, and a token only with this route's
// scope — the same rule as Run in DBCanvas, which also writes a lab case.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// lsPromoteKinds is what a confirmed action may be called, so the coverage matrix's columns
// stay a vocabulary and not a list of sentences.
var lsPromoteKinds = map[string]bool{
	"kill": true, "stop": true, "restart": true, "freeze": true, "partition": true, "oom": true, "disk-full": true,
	"crash": true, "switchover": true, "failover": true, "backup": true, "restore": true, "ddl": true, "lag": true,
	"lock-pileup": true, "connection-storm": true, "dupkey": true, "stopapplier": true, "ftwrl": true,
	"create": true, "bootstrap": true, "config": true, "upgrade": true, "other": true,
}

type lsPromoteReq struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Files []struct {
		Src  int    `json:"src"`
		Name string `json:"name"`
		Data string `json:"data"`
	} `json:"files"`
	// Actions are the confirmed notes, redacted: which note (by id), the kind of thing done,
	// the node it was done to and the note's text.
	Actions []struct {
		Note string `json:"note"`
		Do   string `json:"do"`
		Node string `json:"node"`
		By   string `json:"by"`
	} `json:"actions"`
}

func (a *App) handleLogPromote(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.lsOwned(w, r)
	if !ok {
		return
	}
	if p, ok := principalOf(r); ok && p.Guest != nil {
		writeErr(w, http.StatusForbidden, "only the host can add a lab case")
		return
	}
	var body lsPromoteReq
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rec.mu.Lock()
	notes := append([]lsAnnotation(nil), rec.Annotations...)
	orig := rec.bundle
	nsrc := len(rec.raw)
	rec.mu.Unlock()
	if orig == nil {
		orig = rec.parsed()
	}
	name, tr, inputs, msg := lsPromotePlan(body, notes, orig, nsrc)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	rb := lsBuild(inputs)
	rb.Finding = lsFindings(rb)
	c := lsLabCaseFrom(name, tr, rb)
	if err := lsWriteLabCase(name, tr, inputs, c); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"case": c})
}

// lsPromotePlan checks a promotion and turns it into the case's name, truth and inputs. The
// message is non-empty when the request cannot be kept.
func lsPromotePlan(body lsPromoteReq, notes []lsAnnotation, orig *lsBundle, nsrc int) (string, lsTruthFile, []lsInput, string) {
	var tr lsTruthFile
	name := strings.Trim(lsRunNameRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(body.Name)), "-"), "-")
	if name == "" {
		return "", tr, nil, "the case needs a name"
	}
	name = "upload-" + strings.TrimPrefix(name, "upload-")
	if len(name) > 64 {
		name = name[:64]
	}
	for _, c := range lsLabCases() {
		if c.Case == name && !strings.HasPrefix(c.Case, "upload-") {
			return "", tr, nil, "that name belongs to a shipped lab case"
		}
	}
	if len(body.Files) != nsrc || nsrc == 0 {
		return "", tr, nil, fmt.Sprintf("send every source of the bundle, redacted: %d of %d sent", len(body.Files), nsrc)
	}
	if len(body.Actions) == 0 {
		return "", tr, nil, "mark at least one note as what was done before adding the bundle to the lab"
	}
	byID := map[string]lsAnnotation{}
	for _, n := range notes {
		if n.Truth {
			byID[n.ID] = n
		}
	}
	incs := lsBuildIncidents(orig)
	engine := ""
	for _, s := range orig.Sources {
		if s.Engine != "" {
			engine = s.Engine
			break
		}
	}
	tr = lsTruthFile{Case: lsOr(strings.TrimSpace(body.Title), name), Engine: engine}
	for _, act := range body.Actions {
		n, ok := byID[act.Note]
		if !ok {
			return "", tr, nil, "every action must be a note marked as what was done: " + act.Note + " is not"
		}
		do := strings.ToLower(strings.TrimSpace(act.Do))
		if !lsPromoteKinds[do] {
			return "", tr, nil, fmt.Sprintf("%q is not one of the kinds of action the lab counts", act.Do)
		}
		at := n.IncFrom
		var expect []string
		for _, in := range incs {
			if in.ID == n.Incident || (n.IncFrom > 0 && in.From > n.IncFrom-2 && in.From < n.IncFrom+2 && in.Title == n.IncTitle) {
				at = in.From
				for _, f := range in.Findings {
					if fam := lsFindingFamily(f); !lsHas(expect, fam) && !strings.HasPrefix(fam, "observed") {
						expect = append(expect, fam)
					}
				}
			}
		}
		if at <= 0 {
			return "", tr, nil, "the note " + n.ID + " is not pinned to an incident of this bundle"
		}
		tr.Actions = append(tr.Actions, lsTruthAction{
			At: time.Unix(int64(at), 0).UTC().Format(time.RFC3339), Node: strings.TrimSpace(act.Node), Do: do,
			By: "confirmed on an upload: " + strings.TrimSpace(act.By), Expect: expect,
		})
	}
	seen := map[int]bool{}
	var inputs []lsInput
	for _, f := range body.Files {
		if f.Src < 0 || f.Src >= nsrc || seen[f.Src] {
			return "", tr, nil, fmt.Sprintf("source %d is missing or sent twice", f.Src)
		}
		seen[f.Src] = true
		eng := ""
		for _, s := range orig.Sources {
			if s.Idx == f.Src {
				eng = s.Engine
			}
		}
		fn := strings.Trim(lsRunNameRe.ReplaceAllString(strings.ToLower(f.Name), "-"), "-")
		if fn == "" {
			fn = fmt.Sprintf("source-%d", f.Src)
		}
		inputs = append(inputs, lsInput{Name: fn, Origin: "upload", Engine: eng, Data: []byte(f.Data)})
	}
	return name, tr, inputs, ""
}

// lsWriteLabCase keeps a case in the data folder (its logs, truth.yaml and case.json) and
// adds it to the library from now on. Shared by Run in DBCanvas and promotion.
func lsWriteLabCase(name string, tr lsTruthFile, inputs []lsInput, c lsLabCase) error {
	if lsUserLabDir != "" {
		dir := filepath.Join(lsUserLabDir, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		for _, in := range inputs {
			f := lsRunNameRe.ReplaceAllString(strings.ToLower(in.Name), "-") + ".log"
			if err := os.WriteFile(filepath.Join(dir, f), in.Data, 0o644); err != nil {
				return err
			}
		}
		y, _ := yaml.Marshal(tr)
		if err := os.WriteFile(filepath.Join(dir, "truth.yaml"), y, 0o644); err != nil {
			return err
		}
		j, _ := json.MarshalIndent(c, "", " ")
		if err := os.WriteFile(filepath.Join(dir, "case.json"), j, 0o644); err != nil {
			return err
		}
	}
	lsAddLabCase(c)
	return nil
}
