package main

// pktrecipe.go — recipes (spec 7.5, 10.2).
//
// A recipe is a path, an action, filters, expectations and a "what you will see" note, as
// YAML in app/pkt_recipes/, embedded in the binary the way Query Runner presets are
// (queryrun_scenarios.go). Its path is written in roles (client, server, proxy…); the
// nodes are given when it is run, by the page or by `dbcanvas packets run NAME --stack S
// --from NODE --to NODE`, and GET /paths turns them into taps.

import (
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"
)

//go:embed pkt_recipes/*.yaml
var pktRecipeFS embed.FS

var pktRecipeNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// pktRecipe is one recipe file.
type pktRecipe struct {
	// File is the file's stem, the recipe's address (directory-login).
	File    string        `json:"file"`
	Name    string        `json:"name"`
	Note    string        `json:"note"`
	Engines []string      `json:"engines"`
	Path    pktRecipePath `json:"path"`
	// Seconds is the capture's duration ceiling; with an action that stops the capture
	// after it ends, the capture is usually much shorter.
	Seconds int              `json:"seconds,omitempty"`
	Action  *pktRecipeAction `json:"action,omitempty"`
	// Delay is for the recipes that add one (slow dependency): which role gets it and how
	// much. It is applied by Try it, with the node's name typed, never by the recipe alone.
	Delay  *pktRecipeDelay `json:"delay,omitempty"`
	Expect []pktExpect     `json:"expect,omitempty"`
	// Shows is the spec's "Shows" column: what to look for, one line each.
	Shows []string `json:"shows,omitempty"`
}

// pktRecipePath is a path in roles.
type pktRecipePath struct {
	From string `json:"from"` // a role, bound to --from: client
	To   string `json:"to"`   // a role, bound to --to: server (or "database", the spec's word)
	// Include is what GET /paths includes beyond the two ends.
	Include []string `json:"include,omitempty"`
	// Requires names what the design must have for the recipe to mean anything: a
	// directory, a proxy, members… A recipe run against a path without it says so.
	Requires []string `json:"requires,omitempty"`
}

// pktRecipeAction is an action written in roles, with per-engine text.
type pktRecipeAction struct {
	Kind string `json:"kind"`
	// At is the role of the node it runs on (default client; not "on", which YAML reads as
	// true); Target the role it connects to (default the front of the path: the proxy
	// when there is one, else the server).
	At     string `json:"at,omitempty"`
	Target string `json:"target,omitempty"`
	User   string `json:"user,omitempty"`
	TLS    bool   `json:"tls"`
	Auth   string `json:"auth,omitempty"`
	// Statement is used for every engine without its own in Statements.
	Statement   string            `json:"statement,omitempty"`
	Statements  map[string]string `json:"statements,omitempty"`
	Command     string            `json:"command,omitempty"`
	Commands    map[string]string `json:"commands,omitempty"`
	Database    string            `json:"database,omitempty"`
	Databases   map[string]string `json:"databases,omitempty"` // per engine, over Database
	Follow      bool              `json:"follow,omitempty"`
	DelayMs     int               `json:"delayMs,omitempty"`
	StopAfterMs int               `json:"stopAfterMs,omitempty"`
	TimeoutS    int               `json:"timeoutS,omitempty"`
	Disruptive  bool              `json:"disruptive,omitempty"`
}

// pktRecipeDelay is the delay a slow-dependency recipe adds.
type pktRecipeDelay struct {
	Role string `json:"role"`
	Ms   int    `json:"ms"`
}

// pktRecipeEntry is a recipe as the list shows it.
type pktRecipeEntry struct {
	File       string   `json:"file"`
	Name       string   `json:"name"`
	Note       string   `json:"note"`
	Engines    []string `json:"engines"`
	From       string   `json:"from"`
	To         string   `json:"to"`
	Include    []string `json:"include,omitempty"`
	Action     string   `json:"action"`
	Disruptive bool     `json:"disruptive,omitempty"`
	Expect     int      `json:"expect"`
	Problem    string   `json:"problem,omitempty"`
}

// pktParseRecipe reads and checks one recipe file.
func pktParseRecipe(file string, b []byte) (pktRecipe, error) {
	var r pktRecipe
	if err := yaml.UnmarshalStrict(b, &r); err != nil {
		return r, fmt.Errorf("%s: %v", file, err)
	}
	r.File = file
	if strings.TrimSpace(r.Name) == "" || strings.TrimSpace(r.Note) == "" {
		return r, fmt.Errorf("%s: a recipe has a name and a note", file)
	}
	if len(r.Engines) == 0 {
		return r, fmt.Errorf("%s: a recipe names its engines", file)
	}
	for _, e := range r.Engines {
		switch e {
		case pktEngineMySQL, pktEnginePostgres, pktEngineMongoDB, pktEngineValkey:
		default:
			return r, fmt.Errorf("%s: engine %q: mysql, postgres, mongodb or valkey", file, e)
		}
	}
	roles := map[string]bool{pktPathClient: true, pktPathServer: true, "database": true, pktPathProxy: true,
		pktPathMember: true, pktPathDirectory: true, pktPathKDC: true, pktPathDNS: true, pktPathConfig: true,
		pktPathShard: true, pktPathVault: true}
	if !roles[r.Path.From] || !roles[r.Path.To] {
		return r, fmt.Errorf("%s: path.from and path.to are roles (client, server…)", file)
	}
	for _, inc := range r.Path.Requires {
		if _, ok := pktPathIncludes[inc]; !ok {
			return r, fmt.Errorf("%s: path.requires: %q is not one of %s", file, inc, strings.Join(pktSortedKeys(pktPathIncludes), ", "))
		}
	}
	for _, inc := range r.Path.Include {
		if _, ok := pktPathIncludes[inc]; !ok {
			return r, fmt.Errorf("%s: path.include: %q is not one of %s", file, inc, strings.Join(pktSortedKeys(pktPathIncludes), ", "))
		}
	}
	if r.Seconds < 0 || r.Seconds > pktMaxSeconds {
		return r, fmt.Errorf("%s: seconds is 0 to %d", file, pktMaxSeconds)
	}
	if a := r.Action; a != nil {
		switch a.Kind {
		case pktActLogin, pktActStatement, pktActCommand, pktActNone:
		default:
			return r, fmt.Errorf("%s: action.kind is login, statement, command or none", file)
		}
		if a.At != "" && !roles[a.At] || a.Target != "" && !roles[a.Target] {
			return r, fmt.Errorf("%s: action.at and action.target are roles", file)
		}
		if a.Kind == pktActStatement && a.Statement == "" {
			for _, e := range r.Engines {
				if a.Statements[e] == "" {
					return r, fmt.Errorf("%s: action: no statement for %s", file, e)
				}
			}
		}
		if a.Kind == pktActCommand && a.Command == "" && len(a.Commands) == 0 {
			return r, fmt.Errorf("%s: action: a command action needs a command", file)
		}
	}
	if d := r.Delay; d != nil && (!roles[d.Role] || d.Ms <= 0 || d.Ms > netemMaxLatencyMS) {
		return r, fmt.Errorf("%s: delay names a role and 1 to %d ms", file, netemMaxLatencyMS)
	}
	for i, e := range r.Expect {
		if err := pktValidateExpect(e); err != nil {
			return r, fmt.Errorf("%s: expect[%d]: %v", file, i, err)
		}
	}
	return r, nil
}

// pktRecipes is every shipped recipe, sorted by file name, with the files that do not
// parse listed by their problem.
func pktRecipes() ([]pktRecipe, []pktRecipeEntry) {
	var ok []pktRecipe
	var bad []pktRecipeEntry
	entries, _ := fs.ReadDir(pktRecipeFS, "pkt_recipes")
	for _, e := range entries {
		file := strings.TrimSuffix(e.Name(), ".yaml")
		b, err := pktRecipeFS.ReadFile("pkt_recipes/" + e.Name())
		if err != nil {
			continue
		}
		r, err := pktParseRecipe(file, b)
		if err != nil {
			bad = append(bad, pktRecipeEntry{File: file, Problem: err.Error()})
			continue
		}
		ok = append(ok, r)
	}
	sort.Slice(ok, func(i, j int) bool { return ok[i].File < ok[j].File })
	return ok, bad
}

// pktLoadRecipe is one recipe by its file name (or, failing that, its display name).
func pktLoadRecipe(name string) (pktRecipe, error) {
	name = strings.TrimSpace(name)
	list, bad := pktRecipes()
	for _, r := range list {
		if r.File == name {
			return r, nil
		}
	}
	for _, r := range list {
		if strings.EqualFold(r.Name, name) {
			return r, nil
		}
	}
	for _, b := range bad {
		if b.File == name {
			return pktRecipe{}, fmt.Errorf("%s", b.Problem)
		}
	}
	return pktRecipe{}, fmt.Errorf("no recipe %q (dbcanvas packets recipes lists them)", name)
}

// statementFor is the action's text for an engine.
func (a *pktRecipeAction) statementFor(engine string) string {
	if s := a.Statements[engine]; s != "" {
		return s
	}
	return a.Statement
}

func (a *pktRecipeAction) databaseFor(engine string) string {
	if s := a.Databases[engine]; s != "" {
		return s
	}
	return a.Database
}

func (a *pktRecipeAction) commandFor(engine string) string {
	if s := a.Commands[engine]; s != "" {
		return s
	}
	return a.Command
}

func (a *App) handlePktRecipes(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	list, bad := pktRecipes()
	out := []pktRecipeEntry{}
	for _, rc := range list {
		e := pktRecipeEntry{File: rc.File, Name: rc.Name, Note: rc.Note, Engines: rc.Engines, From: rc.Path.From,
			To: rc.Path.To, Include: rc.Path.Include, Action: pktActNone, Expect: len(rc.Expect)}
		if rc.Action != nil {
			e.Action, e.Disruptive = rc.Action.Kind, rc.Action.Disruptive
		}
		out = append(out, e)
	}
	out = append(out, bad...)
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handlePktRecipe(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	name := r.PathValue("name")
	if !pktRecipeNameRe.MatchString(name) {
		writeErr(w, http.StatusBadRequest, "a recipe's name is its file name: lower case, digits and dashes")
		return
	}
	rc, err := pktLoadRecipe(name)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if r.URL.Query().Get("format") == "yaml" {
		b, err := pktRecipeFS.ReadFile("pkt_recipes/" + rc.File + ".yaml")
		if err != nil {
			writeErr(w, http.StatusNotFound, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		w.Write(b)
		return
	}
	writeJSON(w, http.StatusOK, rc)
}
