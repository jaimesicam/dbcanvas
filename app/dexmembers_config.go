package main

// Database Explorer — Across members: a server's settings against its configuration files.
//
// A setting that is not as the file has it means one of three things: it was set while the server
// ran and is lost at the next restart, the file was changed and the server was not restarted, or the
// server took another value when it started. The server's own word is used where it has one (MySQL
// 8.0's variables_info, MariaDB's SYSTEM_VARIABLES, PostgreSQL's pg_file_settings); the file's time
// against the server's start tells the rest.
//
// The files are read inside the node, parsed here and thrown away: only a setting that differs is
// ever said, and a secret's value never is.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"
)

// dexInNode runs a shell script beside a member's server: in its container, or in its pod.
func (a *App) dexInNode(ctx context.Context, t dexTarget, script string, env []string) (string, error) {
	if dexInNodeStub != nil {
		return dexInNodeStub(script, env)
	}
	eng, err := a.dexEngineOf(t.Conn.StackID, t.ContainerID)
	if err != nil {
		return "", err
	}
	var run dexExecRunner
	switch {
	case t.K8s != nil:
		run = dexK8sExec{eng: a.docker, id: t.K8s.ServerID, ep: *t.K8s}
		// kubectl exec carries no environment into the pod.
		script = strings.Join(append(dexShellEnv(env), script), "\n")
		env = nil
	case t.ContainerID != "":
		run = dexContainerExec{eng: eng, id: t.ContainerID}
	default:
		return "", fmt.Errorf("this server has no node DBCanvas can read files on")
	}
	res, err := run.run(ctx, []string{"sh", "-c", script}, env, nil)
	if err != nil {
		return "", err
	}
	if res.Code != 0 {
		return "", fmt.Errorf("%s", firstNonEmpty(lastLines(strings.TrimSpace(res.Stderr), 200), "the node gave no answer"))
	}
	return res.Stdout, nil
}

// dexInNodeStub replaces dexInNode in tests, as dexOpenStub does dexOpen.
var dexInNodeStub func(script string, env []string) (string, error)

// dexEngineOf is the engine a container of a stack runs on; a test with a server but no stack has none.
func (a *App) dexEngineOf(stack int64, container string) (Engine, error) {
	if dexOpenStub != nil {
		return nil, fmt.Errorf("there is no container to ask")
	}
	return a.dialEngine(stack, container), nil
}

func dexShellEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		out = append(out, k+"='"+strings.ReplaceAll(v, "'", `'\''`)+"'")
	}
	return out
}

// dexConfScript prints each file that exists with what it includes in place, between marks that
// carry its time. STYLE says how the files include others.
const dexConfScript = `n=0
show() {
  [ -r "$1" ] && [ -f "$1" ] || return 0
  n=$((n+1)); [ "$n" -gt 60 ] && return 0
  printf '##FILE %s %s\n' "$(stat -L -c %Y "$1" 2>/dev/null || echo 0)" "$1"
  while IFS= read -r line || [ -n "$line" ]; do
    case "$STYLE $line" in
      'mysql !includedir'*) d=$(printf %s "${line#!includedir}" | tr -d '\t\r '); for f in "$d"/*.cnf; do show "$f"; done ;;
      'mysql !include'*) show "$(printf %s "${line#!include}" | tr -d '\t\r ')" ;;
      'valkey include '*) show "$(printf %s "${line#include }" | tr -d '\t\r"')" ;;
      *) printf '%s\n' "$line" ;;
    esac
  done < "$1"
  printf '\n##END\n'
}
printf '##NOW %s\n' "$(date +%s)"
for p in $FILES; do show "$p"; done
[ "$n" -gt 0 ] || printf '##NONE\n'`

// dexConfLine is one line of the files, in the order the server reads them.
type dexConfLine struct {
	text string
	file string
	at   int64 // the file's time
}

type dexConfText struct {
	now   int64
	lines []dexConfLine
	files []string
}

func dexParseConfText(out string) dexConfText {
	var c dexConfText
	var stack []dexConfLine
	for _, ln := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(ln, "##NOW "); ok {
			c.now, _ = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			continue
		}
		if v, ok := strings.CutPrefix(ln, "##FILE "); ok {
			at, path, _ := strings.Cut(v, " ")
			sec, _ := strconv.ParseInt(at, 10, 64)
			stack = append(stack, dexConfLine{file: path, at: sec})
			if !slices.Contains(c.files, path) {
				c.files = append(c.files, path)
			}
			// A mark of its own, so that a section of the file before does not run on into this one.
			c.lines = append(c.lines, dexConfLine{text: "", file: path, at: sec})
			continue
		}
		if ln == "##END" {
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			continue
		}
		if len(stack) > 0 {
			top := stack[len(stack)-1]
			top.text = strings.TrimRight(ln, "\r")
			c.lines = append(c.lines, top)
		}
	}
	return c
}

// dexConfVal is what a configuration file gives a setting.
type dexConfVal struct {
	val  string
	file string
	at   int64
}

// ---------------------------------------------------------------- MySQL

// dexMyNames gives an option's name in the file the name the server's variable has.
func dexMyName(opt string, live map[string]string) (name string, off, on bool) {
	name = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(opt)), "-", "_")
	name = strings.TrimPrefix(name, "loose_")
	has := func(n string) bool { _, ok := live[n]; return ok }
	if has(name) || name == "wsrep_provider_options" { // its parts are settings of their own here
		return name, false, false
	}
	if n, ok := strings.CutPrefix(name, "skip_"); ok && has(n) {
		return n, true, false
	}
	if n, ok := strings.CutPrefix(name, "disable_"); ok && has(n) {
		return n, true, false
	}
	if n, ok := strings.CutPrefix(name, "enable_"); ok && has(n) {
		return n, false, true
	}
	for _, r := range [][2]string{{"wsrep_slave_threads", "wsrep_applier_threads"}, {"slave", "replica"}, {"master", "source"}, {"tx_isolation", "transaction_isolation"}, {"tx_read_only", "transaction_read_only"}} {
		if n := strings.Replace(name, r[0], r[1], 1); has(n) {
			return n, false, false
		}
		if n := strings.Replace(name, r[1], r[0], 1); has(n) {
			return n, false, false
		}
	}
	return "", false, false
}

// dexMyGroups are the sections of an option file that the server reads.
func dexMyGroups(version string) map[string]bool {
	mm := ""
	if m := dexVersionRe.FindStringSubmatch(version); m != nil {
		mm = "-" + m[1] + "." + m[2]
	}
	out := map[string]bool{"mysqld": true, "server": true, "mysqld" + mm: true}
	if strings.Contains(strings.ToLower(version), "mariadb") {
		for _, g := range []string{"mariadb", "mariadb" + mm, "mariadbd", "mariadbd" + mm, "client-server", "galera"} {
			out[g] = true
		}
	}
	return out
}

// dexMyConf reads option files. The last file to name a setting wins; mysqld-auto.cnf, which SET
// PERSIST writes, comes after all of them.
func dexMyConf(c dexConfText, live map[string]string) map[string]dexConfVal {
	out := map[string]dexConfVal{}
	groups := dexMyGroups(live["version"])
	group, file := map[string]string{}, ""
	var auto strings.Builder
	var autoAt dexConfLine
	for _, l := range c.lines {
		if strings.HasSuffix(l.file, "mysqld-auto.cnf") {
			auto.WriteString(l.text + "\n")
			autoAt = l
			continue
		}
		file = l.file
		s := strings.TrimSpace(l.text)
		if s == "" || s[0] == '#' || s[0] == ';' {
			continue
		}
		if s[0] == '[' {
			g, _, _ := strings.Cut(s[1:], "]")
			group[file] = strings.TrimSpace(g)
			continue
		}
		if !groups[group[file]] {
			continue
		}
		opt, val, given := strings.Cut(s, "=")
		if val = strings.TrimSpace(val); len(val) > 1 && (val[0] == '"' || val[0] == '\'') {
			if i := strings.IndexByte(val[1:], val[0]); i >= 0 {
				val = val[1 : 1+i]
			}
		} else if i := strings.Index(val, "#"); i >= 0 {
			val = strings.TrimSpace(val[:i])
		}
		if !given {
			opt, _, _ = strings.Cut(opt, "#")
		}
		name, off, on := dexMyName(opt, live)
		if name == "" {
			continue
		}
		switch {
		case off:
			val = "OFF"
		case on || !given:
			val = "ON"
		}
		if name == "log_bin" && !strings.EqualFold(val, "OFF") && val != "0" {
			val = "ON" // the option takes a file's name, the variable says whether it is on
		}
		if name == "wsrep_provider_options" {
			for _, o := range strings.Split(val, ";") {
				if k, v, ok := strings.Cut(o, "="); ok {
					out[name+": "+strings.TrimSpace(k)] = dexConfVal{strings.TrimSpace(v), l.file, l.at}
				}
			}
			continue
		}
		out[name] = dexConfVal{val, l.file, l.at}
	}
	for k, v := range dexMyPersisted(auto.String()) {
		if name, _, _ := dexMyName(k, live); name != "" {
			out[name] = dexConfVal{v, autoAt.file, autoAt.at}
		}
	}
	return out
}

// dexMyPersisted reads mysqld-auto.cnf: {"mysql_server": {name: {"Value": …}}} in 8.0, and lists of
// kinds ("mysql_dynamic_variables", …) from 8.0.29.
func dexMyPersisted(text string) map[string]string {
	out := map[string]string{}
	var top map[string]any
	if json.Unmarshal([]byte(text), &top) != nil {
		return out
	}
	var walk func(m map[string]any)
	walk = func(m map[string]any) {
		for k, v := range m {
			x, ok := v.(map[string]any)
			if !ok {
				continue
			}
			if val, ok := x["Value"].(string); ok {
				out[k] = val
				continue
			}
			walk(x)
		}
	}
	walk(top)
	return out
}

var dexSizeUnit = map[byte]float64{'k': 1 << 10, 'm': 1 << 20, 'g': 1 << 30, 't': 1 << 40, 'p': 1 << 50, 'e': 1 << 60}

// dexMyNumber reads a number with MySQL's size letters.
func dexMyNumber(s string) (float64, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return 0, false
	}
	mul := 1.0
	if u, ok := dexSizeUnit[s[len(s)-1]]; ok {
		mul, s = u, s[:len(s)-1]
	}
	f, err := strconv.ParseFloat(s, 64)
	return f * mul, err == nil
}

var dexBoolText = map[string]string{"on": "1", "true": "1", "yes": "1", "off": "0", "false": "0", "no": "0"}

func dexWordSet(s string) []string {
	f := strings.FieldsFunc(strings.ToUpper(s), func(r rune) bool { return r == ',' || r == ' ' })
	slices.Sort(f)
	return slices.Compact(f)
}

// dexMySame says whether the file's value is what the server has. Relative file names, partial lists
// of switches and values rounded to a tick are the same setting.
func dexMySame(name, file, live string) bool {
	f, l := strings.TrimSpace(file), strings.TrimSpace(live)
	if strings.EqualFold(f, l) {
		return true
	}
	fb, lb := firstNonEmpty(dexBoolText[strings.ToLower(f)], f), firstNonEmpty(dexBoolText[strings.ToLower(l)], l)
	if fb == lb {
		return true
	}
	a, ok1 := dexMyNumber(f)
	b, ok2 := dexMyNumber(l)
	if ok1 && ok2 {
		return a == b
	}
	if strings.ContainsAny(f+l, "/") {
		f, l = strings.TrimRight(strings.TrimPrefix(f, "./"), "/"), strings.TrimRight(l, "/")
		return f != "" && (f == l || !strings.HasPrefix(f, "/") && strings.HasSuffix(l, "/"+f))
	}
	fs, ls := dexWordSet(f), dexWordSet(l)
	if strings.HasSuffix(name, "_switch") {
		for _, w := range fs {
			if !slices.Contains(ls, w) {
				return false
			}
		}
		return true
	}
	return len(fs) > 1 && slices.Equal(fs, ls)
}

// ---------------------------------------------------------------- Valkey

// dexVKSkip are the lines of valkey.conf that are not settings of one value.
var dexVKSkip = map[string]bool{"user": true, "loadmodule": true, "rename-command": true, "include": true, "sentinel": true,
	"client-output-buffer-limit": true, "supervised": true, "daemonize": true}

func dexVKConf(c dexConfText) map[string]dexConfVal {
	out := map[string]dexConfVal{}
	for _, l := range c.lines {
		s := strings.TrimSpace(l.text)
		if s == "" || s[0] == '#' {
			continue
		}
		args, err := dexSplitCommand(s)
		if err != nil || len(args) < 2 {
			continue
		}
		k := strings.ToLower(args[0])
		if dexVKSkip[k] {
			continue
		}
		v := strings.Join(args[1:], " ")
		if k == "save" && out[k].val != "" && v != "" {
			v = out[k].val + " " + v // one line for each rule
		}
		out[k] = dexConfVal{v, l.file, l.at}
	}
	return out
}

func dexVKNumber(s string) (float64, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, u := range []struct {
		s string
		n float64
	}{{"kb", 1 << 10}, {"mb", 1 << 20}, {"gb", 1 << 30}, {"k", 1e3}, {"m", 1e6}, {"g", 1e9}, {"b", 1}} {
		if x, ok := strings.CutSuffix(s, u.s); ok {
			f, err := strconv.ParseFloat(x, 64)
			return f * u.n, err == nil
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil
}

func dexVKSame(file, live string) bool {
	if strings.EqualFold(file, live) {
		return true
	}
	a, ok1 := dexVKNumber(file)
	b, ok2 := dexVKNumber(live)
	return ok1 && ok2 && a == b
}

// ---------------------------------------------------------------- PostgreSQL

var dexPGUnits = map[string]float64{"b": 1, "kb": 1 << 10, "8kb": 8 << 10, "16kb": 16 << 10, "mb": 1 << 20, "16mb": 16 << 20, "gb": 1 << 30, "tb": 1 << 40,
	"us": 1e-3, "ms": 1, "s": 1e3, "min": 6e4, "h": 36e5, "d": 864e5}

// dexPGAmount reads "128MB", or "128" in the setting's own unit.
func dexPGAmount(s, unit string) (float64, bool) {
	s = strings.TrimSpace(s)
	i := strings.LastIndexAny(s, "0123456789.") + 1
	f, err := strconv.ParseFloat(strings.TrimSpace(s[:i]), 64)
	if err != nil {
		return 0, false
	}
	u := strings.ToLower(strings.TrimSpace(s[i:]))
	if u == "" {
		u = strings.ToLower(unit)
	}
	if u == "" {
		return f, true
	}
	mul, ok := dexPGUnits[u]
	return f * mul, ok
}

func dexPGSame(file, live, unit string) bool {
	if strings.EqualFold(file, live) {
		return true
	}
	fb, lb := dexBoolText[strings.ToLower(file)], dexBoolText[strings.ToLower(live)]
	if lb != "" && firstNonEmpty(fb, file) == lb {
		return true
	}
	a, ok1 := dexPGAmount(file, unit)
	b, ok2 := dexPGAmount(live, unit)
	return ok1 && ok2 && a == b
}

// dexPGFileNotes reads pg_file_settings, the server's own reading of its files as they are now.
func dexPGFileNotes(ctx context.Context, ad dexAdapter, notes map[string]string) ([]string, error) {
	_, rows, err := dexReadText(ctx, ad, "", `SELECT s.name, f.setting, s.setting, coalesce(s.unit, ''), s.source, coalesce(f.error, ''), s.pending_restart::text, coalesce(f.sourcefile, ''), s.context
	  FROM pg_settings s LEFT JOIN (SELECT DISTINCT ON (lower(name)) lower(name) AS name, setting, error, sourcefile FROM pg_file_settings ORDER BY lower(name), seqno DESC) f ON f.name = lower(s.name)
	  WHERE f.name IS NOT NULL OR s.source IN ('configuration file', 'command line') OR s.pending_restart`)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if n := dexPGFileNote(dexText(r[0]), r[1], dexText(r[2]), dexText(r[3]), dexText(r[4]), dexText(r[5]), strings.HasPrefix(dexText(r[6]), "t"), dexText(r[8])); n != "" {
			notes[dexText(r[0])] = n
		}
	}
	_, files, err := dexReadText(ctx, ad, "", "SELECT DISTINCT sourcefile FROM pg_file_settings WHERE sourcefile IS NOT NULL ORDER BY 1")
	var out []string
	for _, f := range files {
		out = append(out, dexText(f[0]))
	}
	return out, err
}

func dexPGFileNote(name string, file *string, live, unit, source, problem string, pending bool, context string) string {
	if file == nil {
		switch {
		case pending:
			return "taken out of the file, and not restarted"
		case source == "configuration file":
			return "no longer in the file: it goes back to its default when the configuration is loaded"
		}
		return ""
	}
	has := dexFileHas(name, *file)
	switch {
	case dexPGSame(*file, live, unit):
		return ""
	case pending:
		return "changed and not restarted: " + has
	case source == "command line":
		return "given when the server was started, which wins over the file: " + has
	case source != "configuration file" && source != "default": // set by a role, a database or this session
		return ""
	case problem != "":
		return "the file's value was not taken (" + problem + "): " + has
	case context == "postmaster":
		return "changed and not restarted: " + has
	case context != "internal":
		return "changed and not loaded: " + has + ". SELECT pg_reload_conf() loads it"
	}
	return ""
}

// ---------------------------------------------------------------- the notes

// dexFileHas says the file's value, or for a secret that it is another one.
func dexFileHas(name, val string) string {
	if dexSecretSetting(name) {
		return "the file has another value"
	}
	if val = dexHideIn(val); val == "" {
		return "the file has it empty"
	}
	if len(val) > 120 {
		val = val[:120] + "…"
	}
	return "the file has " + val
}

// dexConfNote compares one setting with the files. dynamic is the server's word that it was set while
// running, known whether the server says such things at all.
func dexConfNote(name string, live string, f dexConfVal, inFile, same, dynamic, known bool, started int64) string {
	switch {
	case inFile && same:
		return ""
	case !inFile && dynamic:
		return "set while running and not in the file: lost at the next restart"
	case !inFile:
		return ""
	case dynamic:
		return "set while running: " + dexFileHas(name, f.val)
	case started > 0 && f.at > started:
		return "changed and not restarted: " + dexFileHas(name, f.val)
	case known:
		return dexFileHas(name, f.val) + ", and the server took this value when it started"
	}
	return dexFileHas(name, f.val) + ": set while running, or adjusted by the server when it started"
}

// dexConfSkip leaves out what a file cannot be held against: a value the server itself hides
// (wsrep_sst_auth reads as asterisks), and variables that are a command, which is given and not kept.
func dexConfSkip(name, live string) bool {
	return live != "" && strings.Trim(live, "*") == "" || strings.HasSuffix(name, "_now") || strings.HasSuffix(name, "_abort")
}

// dexFilesRead is where a member's configuration was read, or why it was not.
type dexFilesRead struct {
	Files []string `json:"files,omitempty"`
	Why   string   `json:"why,omitempty"`
}

// dexFileNotes adds to notes what the configuration files say about the settings of a member.
// dynamic is dexReadSettings' word on which were set while running.
func (a *App) dexFileNotes(ctx context.Context, t dexTarget, ad dexAdapter, facts []dexFact, dynamic map[string]bool, notes map[string]string) (dexFilesRead, map[string]dexConfVal) {
	live := map[string]string{}
	for _, f := range facts {
		if f.Group != "Started with" {
			live[f.Name] = f.Val
		}
	}
	fail := func(err error) (dexFilesRead, map[string]dexConfVal) {
		return dexFilesRead{Why: "The configuration file could not be read: " + dexAsDexError(t.Conn.Engine, err).Message}, nil
	}
	read := func(style string, files ...string) (dexConfText, error) {
		out, err := a.dexInNode(ctx, t, dexConfScript, []string{"STYLE=" + style, "FILES=" + strings.Join(files, " ")})
		c := dexParseConfText(out)
		if err == nil && len(c.files) == 0 {
			err = fmt.Errorf("none of %s is there", strings.Join(files, ", "))
		}
		return c, err
	}
	var conf map[string]dexConfVal
	var c dexConfText
	var up int64
	same := func(name, file, live string) bool { return dexVKSame(file, live) }
	switch t.Conn.Engine {
	case dexPostgres:
		files, err := dexPGFileNotes(ctx, ad, notes)
		if err != nil {
			return fail(err)
		}
		return dexFilesRead{Files: files}, nil
	case dexMySQL:
		files := []string{"/etc/my.cnf", "/etc/mysql/my.cnf"}
		if ref, _ := dexParseID(t.Conn.ID); ref.Shape == dexShapeAIO {
			files = []string{aioInstDir(ref.Extra) + "/etc/my.cnf"}
		}
		if d := live["datadir"]; d != "" && !strings.ContainsAny(d, " '\"$`") {
			files = append(files, strings.TrimRight(d, "/")+"/mysqld-auto.cnf")
		}
		var err error
		if c, err = read("mysql", files...); err != nil {
			return fail(err)
		}
		st, _ := dexPairs(ctx, ad, "SHOW GLOBAL STATUS LIKE 'Uptime'")
		up = dexIntText(st["uptime"])
		conf, same = dexMyConf(c, live), dexMySame
	case dexValkey:
		srv, err := dexInfo(ctx, ad, "server")
		if err != nil {
			return fail(err)
		}
		if srv["config_file"] == "" {
			return dexFilesRead{Why: "The server was started without a configuration file."}, nil
		}
		if c, err = read("valkey", srv["config_file"]); err != nil {
			return fail(err)
		}
		up = dexIntText(srv["uptime_in_seconds"])
		conf = dexVKConf(c)
	case dexMongoDB:
		return a.dexMongoFileNotes(ctx, ad, facts, notes, read)
	}
	started := int64(0)
	if up > 0 && c.now > 0 {
		started = c.now - up
	}
	for name, v := range live {
		if dexConfSkip(name, v) {
			continue
		}
		f, in := conf[name]
		dyn, marked := dynamic[name]
		if n := dexConfNote(name, v, f, in, in && same(name, f.val, v), dyn, dynamic != nil && dyn == marked, started); n != "" {
			notes[name] = n
		}
	}
	return dexFilesRead{Files: c.files}, conf
}

// dexMongoFileNotes compares mongod.conf with what the server was started with, and the parameters
// and the profiler, which can be changed while it runs, with their values now.
func (a *App) dexMongoFileNotes(ctx context.Context, ad dexAdapter, facts []dexFact, notes map[string]string, read func(style string, files ...string) (dexConfText, error)) (dexFilesRead, map[string]dexConfVal) {
	path := ""
	for _, f := range facts {
		if f.Group == "Started with" && f.Name == "config" {
			path = f.Val
		}
	}
	if path == "" {
		return dexFilesRead{Why: "The server was started without a configuration file."}, nil
	}
	c, err := read("mongodb", path)
	if err != nil {
		return dexFilesRead{Why: "The configuration file could not be read: " + err.Error()}, nil
	}
	var text strings.Builder
	for _, l := range c.lines {
		text.WriteString(l.text + "\n")
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(text.String()), &doc); err != nil {
		return dexFilesRead{Files: c.files, Why: "The configuration file could not be read as YAML."}, nil
	}
	conf := map[string]dexConfVal{}
	dexFlatten("", doc, func(k, v string) { conf[k] = dexConfVal{val: v, file: path} })
	dexMongoNotes(conf, facts, notes)
	return dexFilesRead{Files: c.files}, conf
}

func dexMongoNotes(conf map[string]dexConfVal, facts []dexFact, notes map[string]string) {
	if all, ok := conf["net.bindIpAll"]; ok { // mongod takes it as an address and reports it so
		delete(conf, "net.bindIpAll")
		if all.val == "true" {
			all.val = "*"
			conf["net.bindIp"] = all
		}
	}
	started := map[string]string{}
	for _, f := range facts {
		if f.Group == "Started with" {
			started[f.Name] = f.Val
		}
	}
	for _, f := range facts {
		switch f.Group {
		case "Started with":
			if v, ok := conf[f.Name]; ok && !dexVKSame(v.val, f.Val) {
				notes[f.Name] = "changed and not restarted: " + dexFileHas(f.Name, v.val)
			} else if !ok && f.Name != "config" {
				notes[f.Name] = "given when the server was started, or taken out of the file since"
			}
		case "Parameters":
			key := "setParameter." + f.Name
			switch f.Name {
			case "profiler slowms":
				key = "operationProfiling.slowOpThresholdMs"
			case "logLevel":
				if conf["setParameter.logLevel"].val == "" {
					key = "systemLog.verbosity"
				}
			}
			v, ok := conf[key]
			if ok && !dexVKSame(v.val, f.Val) && dexVKSame(firstNonEmpty(started[key], v.val), v.val) {
				notes[f.Name] = "set while running: " + dexFileHas(f.Name, v.val)
			} else if def := map[string]string{"profiler slowms": "100", "logLevel": "0"}[f.Name]; !ok && def != "" && f.Val != def {
				notes[f.Name] = "set while running and not in the file: lost at the next restart"
			}
		}
	}
	for k, v := range conf {
		if _, ok := started[k]; !ok && v.val != "null" && v.val != "" {
			// It has no row of its own; the row it stands under says so.
			notes["config"] = "changed and not restarted: the file also has " + k
		}
	}
}

// dexNotInFiles is the remark on a setting that no member has in its file and yet differs: a default
// is the same everywhere, so somebody set it. Only where the server does not say itself.
func dexNotInFiles(r dexRow, conf []map[string]dexConfVal) string {
	if !r.Differs || r.Expected != "" || r.Group == "Started with" {
		return ""
	}
	n := 0
	for i, c := range r.Cells {
		if c == nil {
			continue
		}
		if conf[i] == nil {
			return ""
		}
		if _, ok := conf[i][r.Name]; ok || r.Notes[i] != "" {
			return ""
		}
		n++
	}
	if n < 2 {
		return ""
	}
	return "No member has it in its file, so it was set on one of them while it ran, or the server worked it out from its size."
}
