package main

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	yaml3 "go.yaml.in/yaml/v3"
)

// opddoconf.go: the two actions that need to know a format or a version: a configuration value, and
// the database version.

// ---------------------------------------------------------------- texts

var opdIniSection = regexp.MustCompile(`^\s*\[([^\]]+)\]\s*$`)

// opdIniKey reads one line: MySQL takes - and _ in a name as the same.
func opdIniKey(line string) (key, val string, ok bool) {
	t := strings.TrimSpace(line)
	if t == "" || t[0] == '#' || t[0] == ';' || t[0] == '[' {
		return "", "", false
	}
	key, val, _ = strings.Cut(t, "=")
	return strings.ReplaceAll(strings.TrimSpace(key), "-", "_"), strings.TrimSpace(val), true
}

// opdIniGet reads a name in a section; section "" is a file without any.
func opdIniGet(text, section, name string) (string, bool) {
	at, found, val := "", false, ""
	name = strings.ReplaceAll(name, "-", "_")
	for _, l := range strings.Split(text, "\n") {
		if m := opdIniSection.FindStringSubmatch(l); m != nil {
			at = m[1]
		} else if k, v, ok := opdIniKey(l); ok && k == name && at == section {
			val, found = v, true // the last one counts
		}
	}
	return val, found
}

// opdIniSet writes a name in a section and leaves every other line as it is. remove takes it out.
func opdIniSet(text, section, name, val string, remove bool) string {
	name = strings.ReplaceAll(name, "-", "_")
	line := name + "=" + val
	if section == "" {
		line = name + " = " + val
	}
	lines := []string{}
	if strings.TrimSpace(text) != "" {
		lines = strings.Split(strings.TrimRight(text, "\n"), "\n")
	}
	at, done, end := "", false, -1 // end: after the last line of the section
	if section == "" {
		end = 0
	}
	out := []string{}
	for _, l := range lines {
		if m := opdIniSection.FindStringSubmatch(l); m != nil {
			at = m[1]
		} else if k, _, ok := opdIniKey(l); ok && k == name && at == section {
			if done || remove {
				continue
			}
			l, done = line, true
		}
		out = append(out, l)
		if at == section && strings.TrimSpace(l) != "" {
			end = len(out)
		}
	}
	switch {
	case done || remove:
	case end >= 0:
		out = slices.Insert(out, end, line)
	default:
		out = append(out, "["+section+"]", line)
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

// opdYAMLGet reads "storage.wiredTiger.engineConfig.cacheSizeGB" in a mongod configuration.
func opdYAMLGet(text, name string) (string, bool) {
	var root yaml3.Node
	if yaml3.Unmarshal([]byte(text), &root) != nil || len(root.Content) == 0 {
		return "", false
	}
	n := root.Content[0]
	for _, k := range strings.Split(name, ".") {
		if n = opdYAMLKid(n, k); n == nil {
			return "", false
		}
	}
	return n.Value, n.Kind == yaml3.ScalarNode
}

func opdYAMLKid(n *yaml3.Node, key string) *yaml3.Node {
	for i := 0; n.Kind == yaml3.MappingNode && i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// opdYAMLSet writes one value and keeps the rest of the text, comments too. remove takes it out,
// with the maps it leaves empty.
func opdYAMLSet(text, name, val string, remove bool) (string, error) {
	var root yaml3.Node
	if err := yaml3.Unmarshal([]byte(text), &root); err != nil {
		return "", errors.New("the present configuration is not YAML: " + err.Error())
	}
	if len(root.Content) == 0 {
		root = yaml3.Node{Kind: yaml3.DocumentNode, Content: []*yaml3.Node{{Kind: yaml3.MappingNode, Tag: "!!map"}}}
	}
	keys := strings.Split(name, ".")
	if remove {
		var cut func(n *yaml3.Node, keys []string)
		cut = func(n *yaml3.Node, keys []string) {
			for i := 0; n.Kind == yaml3.MappingNode && i+1 < len(n.Content); i += 2 {
				if n.Content[i].Value != keys[0] {
					continue
				}
				if len(keys) > 1 {
					cut(n.Content[i+1], keys[1:])
				}
				if len(keys) == 1 || (n.Content[i+1].Kind == yaml3.MappingNode && len(n.Content[i+1].Content) == 0) {
					n.Content = slices.Delete(n.Content, i, i+2)
				}
				return
			}
		}
		cut(root.Content[0], keys)
		if len(root.Content[0].Content) == 0 {
			return "", nil
		}
	} else {
		n := root.Content[0]
		for i, k := range keys {
			if n.Kind != yaml3.MappingNode {
				return "", fmt.Errorf("%s is a value in the present configuration, not a section", strings.Join(keys[:i], "."))
			}
			kid := opdYAMLKid(n, k)
			if kid == nil {
				kid = &yaml3.Node{Kind: yaml3.MappingNode, Tag: "!!map"}
				n.Style = 0
				n.Content = append(n.Content, &yaml3.Node{Kind: yaml3.ScalarNode, Tag: "!!str", Value: k}, kid)
			}
			n = kid
		}
		if n.Kind == yaml3.MappingNode && len(n.Content) > 0 {
			return "", fmt.Errorf("%s is a section, not a value", name)
		}
		*n = yaml3.Node{Kind: yaml3.ScalarNode, Value: val}
	}
	var b strings.Builder
	enc := yaml3.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(&root); err != nil {
		return "", err
	}
	return b.String(), nil
}

// ---------------------------------------------------------------- a configuration value

type opdDoConf struct {
	ID, Label string
	Path      []any
	Kind      string // ini (section [mysqld]) | plain (name = value, no section) | yaml | map (one field for each name)
	Section   string
	Try       []string
}

var (
	opdTryMySQL = []string{"max_connections", "innodb_buffer_pool_size", "long_query_time", "max_allowed_packet", "wait_timeout"}
	opdTryMongo = []string{"operationProfiling.slowOpThresholdMs", "operationProfiling.mode", "storage.wiredTiger.engineConfig.cacheSizeGB", "systemLog.verbosity"}
	opdTryPG    = []string{"log_min_duration_statement", "work_mem", "max_connections", "shared_buffers", "log_statement"}
)

func (f *opdDoFacts) confs() []opdDoConf {
	switch f.Op {
	case "pxc":
		return []opdDoConf{{"pxc", "MySQL", opdP("spec", "pxc", "configuration"), "ini", "mysqld", opdTryMySQL}}
	case "ps":
		return []opdDoConf{{"mysql", "MySQL", opdP("spec", "mysql", "configuration"), "ini", "mysqld", opdTryMySQL}}
	case "psmdb":
		out := []opdDoConf{}
		for i, rs := range opdArr(f.CR, "spec", "replsets") {
			n := opdDoStr(rs, "name")
			out = append(out, opdDoConf{n, "mongod of " + n, opdP("spec", "replsets", i, "configuration"), "yaml", "", opdTryMongo})
		}
		if opdOn(f.CR, "spec", "sharding", "enabled") {
			out = append(out, opdDoConf{"cfg", "mongod of the config servers", opdP("spec", "sharding", "configsvrReplSet", "configuration"), "yaml", "", opdTryMongo},
				opdDoConf{"mongos", "mongos", opdP("spec", "sharding", "mongos", "configuration"), "yaml", "", opdTryMongo[3:]})
		}
		return out
	case "pg", "pgo":
		return []opdDoConf{{"postgresql", "PostgreSQL", opdP("spec", "patroni", "dynamicConfiguration", "postgresql", "parameters"), "map", "", opdTryPG}}
	case "cnpg":
		return []opdDoConf{{"postgresql", "PostgreSQL", opdP("spec", "postgresql", "parameters"), "map", "", opdTryPG}}
	case "everest":
		c := opdDoConf{"engine", "the database", opdP("spec", "engine", "config"), "plain", "", opdTryPG}
		switch f.Engine {
		case "pxc":
			c.Kind, c.Section, c.Try = "ini", "mysqld", opdTryMySQL
		case "psmdb":
			c.Kind, c.Try = "yaml", opdTryMongo
		}
		return []opdDoConf{c}
	}
	return nil
}

func (f *opdDoFacts) confGet(c opdDoConf, name string) (string, bool) {
	switch c.Kind {
	case "map":
		v := opdAt(f.CR, append(slices.Clone(c.Path), name)...)
		return opdDoStr(v), v != nil
	case "yaml":
		return opdYAMLGet(opdDoStr(f.CR, c.Path...), name)
	}
	return opdIniGet(opdDoStr(f.CR, c.Path...), c.Section, name)
}

func (f *opdDoFacts) actConfig() opdDoAction {
	a := opdDoAction{ID: "config", Label: "Change a configuration value", Undo: "Put the old value back", Says: "Sets one setting of the database in the cluster's object.",
		Danger: "Most settings restart the database pods one after another."}
	list := f.confs()
	if len(list) == 0 {
		a.Why = "Nothing in this cluster has a configuration."
		return a
	}
	part := opdDoField{Name: "part", Label: "Of", Type: "select", Default: list[0].ID}
	set := 0
	for _, c := range list {
		note := "nothing set"
		if v := opdAt(f.CR, c.Path...); opdDoStr(v) != "" || len(opdMap(v)) > 0 {
			note, set = "has settings", set+1
		}
		part.Options = append(part.Options, opdDoOption{Value: c.ID, Label: c.Label, Note: note})
	}
	a.Now = map[bool]string{true: "has settings", false: "nothing set"}[set > 0]
	name := opdDoField{Name: "name", Label: "Setting", Type: "text", Default: list[0].Try[0], Hint: "for example " + strings.Join(list[0].Try[1:4], ", ")}
	for _, t := range list[0].Try {
		v, ok := f.confGet(list[0], t)
		name.Options = append(name.Options, opdDoOption{Value: t, Label: t, Note: map[bool]string{true: "now " + v, false: ""}[ok]})
	}
	a.Fields = []opdDoField{part, name, {Name: "value", Label: "Value", Type: "text", Optional: true, Hint: "empty takes the setting out"}}
	return a
}

var (
	opdSettingName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)
	opdDoNumber    = regexp.MustCompile(`^-?[0-9]+$`)
)

func (f *opdDoFacts) planConfig(args map[string]string) (*opdDoPlan, error) {
	list := f.confs()
	i := slices.IndexFunc(list, func(c opdDoConf) bool { return c.ID == args["part"] })
	if i < 0 {
		return nil, fmt.Errorf("this cluster has no part %q with a configuration", args["part"])
	}
	c, name, val := list[i], strings.TrimSpace(args["name"]), strings.TrimSpace(args["value"])
	if !opdSettingName.MatchString(name) {
		return nil, fmt.Errorf("%q is not the name of a setting", name)
	}
	if strings.ContainsAny(val, "\r\n") {
		return nil, errors.New("a value is one line")
	}
	was, had := f.confGet(c, name)
	remove := val == ""
	if remove && !had {
		return nil, fmt.Errorf("give a value for %s; it is not set, so there is nothing to take out", name)
	}
	if had && was == val {
		return nil, fmt.Errorf("%s is %s already", name, val)
	}
	write := func(val string, remove bool) (opdDoOp, error) {
		switch c.Kind {
		case "map":
			var v any
			if !remove {
				v = val
				if n, err := strconv.Atoi(val); err == nil && opdDoNumber.MatchString(val) && f.Op != "cnpg" { // CloudNativePG takes texts only
					v = n
				}
			}
			return f.patch(opdSet{append(slices.Clone(c.Path), name), v}), nil
		case "yaml":
			s, err := opdYAMLSet(opdDoStr(f.CR, c.Path...), name, val, remove)
			if err != nil {
				return opdDoOp{}, err
			}
			return f.patch(opdSet{c.Path, opdOrNil(s)}), nil
		}
		return f.patch(opdSet{c.Path, opdOrNil(opdIniSet(opdDoStr(f.CR, c.Path...), c.Section, name, val, remove))}), nil
	}
	op, err := write(val, remove)
	if err != nil {
		return nil, err
	}
	p := &opdDoPlan{ops: []opdDoOp{op}, Says: fmt.Sprintf("Sets %s to %s for %s in %s.", name, val, c.Label, f.what()), did: fmt.Sprintf("Set %s to %s for %s in %s", name, val, c.Label, f.what()),
		Changes: []opdDoChange{{opdPathText(c.Path) + ", " + name, map[bool]string{true: was, false: "not set"}[had], map[bool]string{true: "taken out", false: val}[remove]}},
		Undo:    &opdDoUndo{Action: "config", Args: map[string]string{"part": c.ID, "name": name, "value": was}, Says: map[bool]string{true: "Put " + name + " back to " + was, false: "Take " + name + " out again"}[had]}}
	if remove {
		p.Says, p.did = fmt.Sprintf("Takes %s out of the configuration of %s in %s.", name, c.Label, f.what()), fmt.Sprintf("Took %s out of the configuration of %s in %s", name, c.Label, f.what())
	}
	// The undo is the whole present value: when nothing else changes it, that is the same.
	if c.Kind == "map" {
		back, _ := write(was, !had)
		p.back = []opdDoOp{back}
		if !had { // it is not there now, so the patch has nothing to take out yet
			p.back = []opdDoOp{f.patch(opdSet{append(slices.Clone(c.Path), name), nil})}
		}
	} else {
		p.back = []opdDoOp{f.patch(opdSet{c.Path, opdOrNil(opdDoStr(f.CR, c.Path...))})}
		if len(opdArrOps(p.back[0].Body)) == 0 && p.back[0].Type == "json" {
			p.back = nil // the old state is "no configuration": the page's undo works it out when it is pressed
		}
	}
	switch f.Engine {
	case "pxc":
		p.Then = []string{"The operator writes the configuration to a ConfigMap. Its hash is part of what the pods are started with, so they are restarted one by one, the primary last."}
	case "ps":
		p.Then = []string{"The operator writes the configuration to a ConfigMap. Newer operators set what MySQL can change while it runs; for the rest, and with older ones, the pods are restarted one by one."}
	case "psmdb":
		p.Then = []string{"The operator writes the configuration to a ConfigMap. Its hash is part of what the pods are started with, so they are restarted one by one, the primary last."}
	default:
		p.Then = []string{"The setting goes to every instance. PostgreSQL takes it while it runs; one that needs a restart restarts the instances."}
	}
	if !slices.Contains(c.Try, name) {
		p.Warn = append(p.Warn, "DBCanvas does not check the name: a setting the database does not know can keep it from starting.")
	}
	return p, nil
}

func opdOrNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func opdArrOps(v any) []any { // the operations of a JSON patch that are not checks
	out := []any{}
	l, _ := v.([]any)
	for _, x := range l {
		if m, _ := x.(map[string]any); m["op"] != "test" {
			out = append(out, x)
		}
	}
	return out
}

// ---------------------------------------------------------------- the database version

var opdImageVer = regexp.MustCompile(`:(?:postgresql)?(\d+(?:\.\d+)*(?:-\d+(?:\.\d+)*)?)`)

// opdImageVersion is the version an image's tag names: "8.4.8-8.1".
func opdImageVersion(image string) string {
	if m := opdImageVer.FindStringSubmatch(image); m != nil {
		return m[1]
	}
	return ""
}

func opdMajorOf(engine, ver string) string {
	n := 2
	if engine == "pg" {
		n = 1
	}
	parts := strings.SplitN(strings.SplitN(ver, "-", 2)[0], ".", n+1)
	return strings.Join(parts[:min(n, len(parts))], ".")
}

func (f *opdDoFacts) image() (path []any, now string) {
	switch f.Op {
	case "pxc":
		path = opdP("spec", "pxc", "image")
	case "ps":
		path = opdP("spec", "mysql", "image")
	case "cnpg":
		path = opdP("spec", "imageName")
	case "everest":
		path = opdP("spec", "engine", "version")
	default:
		path = opdP("spec", "image")
	}
	return path, opdDoStr(f.CR, path...)
}

func (f *opdDoFacts) version() string {
	if f.Op == "everest" {
		return opdDoStr(f.CR, "spec", "engine", "version")
	}
	_, now := f.image()
	return opdImageVersion(now)
}

type opdDoVersion struct {
	Value, Version, Major string
	Key                   string // the suffix of its images in the release's list: "84"
}

// newer are the versions this operator release was tested with that are newer than the cluster's.
func (f *opdDoFacts) newer() (up []opdDoVersion, known bool) {
	have := f.version()
	prefix := map[string]string{"pxc": "PXC", "ps": "MYSQL", "psmdb": "MONGOD", "pg": "POSTGRESQL"}[f.Op]
	add := func(v opdDoVersion) {
		known = true
		if have != "" && opdVersionCmp(v.Version, have) > 0 {
			up = append(up, v)
		}
	}
	for k, img := range f.Images {
		key, ok := strings.CutPrefix(k, prefix)
		if prefix == "" || !ok || key == "" || strings.Trim(key, "0123456789") != "" {
			continue
		}
		if _, now := f.image(); f.Op == "pg" && strings.HasPrefix(now, "docker.io/") && !strings.HasPrefix(img, "docker.io/") {
			img = "docker.io/" + img
		}
		ver := opdImageVersion(img)
		add(opdDoVersion{Value: img, Version: ver, Major: opdMajorOf(f.Engine, ver), Key: key})
	}
	if f.Op == "everest" {
		for _, v := range f.Versions {
			add(opdDoVersion{Value: v, Version: v, Major: opdMajorOf(f.Engine, v)})
		}
	}
	slices.SortFunc(up, func(a, b opdDoVersion) int { return opdVersionCmp(a.Version, b.Version) })
	return up, known
}

// opdVersionCmp compares every number of two versions in order: 8.4.8-8.1 with 8.4.11-11.1.
func opdVersionCmp(a, b string) int {
	cut := func(s string) []string { return strings.FieldsFunc(s, func(r rune) bool { return r < '0' || r > '9' }) }
	x, y := cut(a), cut(b)
	for i := 0; i < len(x) && i < len(y); i++ {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m - n
		}
	}
	return len(x) - len(y)
}

func (f *opdDoFacts) actUpgrade() opdDoAction {
	a := opdDoAction{ID: "upgrade", Label: "Upgrade the database version", Now: f.version(), Says: "Puts a newer image of the database in the cluster's object.",
		Danger: "There is no way back to the old version once the data was opened by a new major one. Every database pod is restarted."}
	up, known := f.newer()
	_, now := f.image()
	fd := opdDoField{Name: "image", Label: "Image", Type: "text", Current: now, Hint: "any image the operator can run"}
	if f.Op == "everest" {
		fd.Label, fd.Hint = "Version", ""
	}
	for _, v := range up {
		note := ""
		if v.Major != opdMajorOf(f.Engine, f.version()) {
			note = "a new major version"
		} else {
			fd.Default = v.Value
		}
		fd.Options = append(fd.Options, opdDoOption{Value: v.Value, Label: v.Version, Note: note})
	}
	if len(up) > 0 {
		fd.Type = "select"
		fd.Default = orDefault(fd.Default, up[0].Value)
	}
	switch {
	case known && len(up) == 0:
		a.Why = "The cluster runs " + f.version() + ", the newest version this release of the operator was tested with."
	case !known:
		fd.Default = now
		if f.Op == "everest" {
			a.Why = "OpenEverest offers no version for this database."
		}
	}
	a.Fields = []opdDoField{fd}
	return a
}

var opdImageRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]*$`)

func (f *opdDoFacts) planUpgrade(args map[string]string) (*opdDoPlan, error) {
	path, now := f.image()
	to := strings.TrimSpace(args["image"])
	if !opdImageRef.MatchString(to) {
		return nil, errors.New("that is not the name of an image")
	}
	if to == now {
		return nil, errors.New("the cluster runs " + to + " already")
	}
	up, _ := f.newer()
	was, ver := f.version(), opdImageVersion(to)
	if f.Op == "everest" {
		ver = to
	}
	var known opdDoVersion
	if i := slices.IndexFunc(up, func(v opdDoVersion) bool { return v.Value == to }); i >= 0 {
		known, ver = up[i], up[i].Version
	}
	major := ver != "" && was != "" && opdMajorOf(f.Engine, ver) != opdMajorOf(f.Engine, was)
	p := &opdDoPlan{Says: fmt.Sprintf("Changes the database of %s from %s to %s.", f.what(), orDefault(was, now), orDefault(ver, to)), did: fmt.Sprintf("Set the database image of %s to %s", f.what(), to)}
	if ver != "" && was != "" && opdVersionCmp(ver, was) < 0 {
		p.Warn = append(p.Warn, "This is an older version than the cluster runs: the database may not start on its data.")
	}
	if major && f.Op == "pg" {
		return f.planPGMajor(p, known, was, ver)
	}
	sets := []opdSet{{path, to}}
	also := func(key string, path ...any) { // images that belong to a major version
		if img := f.Images[key+known.Key]; known.Key != "" && img != "" && opdDoStr(f.CR, path...) != "" && opdDoStr(f.CR, path...) != img {
			sets = append(sets, opdSet{path, img})
		}
	}
	switch f.Op {
	case "pxc":
		also("BACKUP", "spec", "backup", "image")
	case "ps":
		also("BACKUP", "spec", "backup", "image")
		also("ROUTER", "spec", "proxy", "router", "image")
	}
	for _, s := range sets {
		p.Changes = append(p.Changes, opdDoChange{opdPathText(s.Path), orDefault(opdDoStr(f.CR, s.Path...), "not set"), fmt.Sprint(s.Value)})
	}
	p.ops = []opdDoOp{f.patch(sets...)}
	p.Then = map[string][]string{
		"pxc":   {"The operator writes the new image to the StatefulSet. Smart update then restarts the pods one by one, the primary last, and waits for each to be synced."},
		"ps":    {"The operator writes the new image to the StatefulSet. Smart update then restarts the pods one by one and the primary last."},
		"psmdb": {"The operator writes the new image to the StatefulSets. Smart update then restarts the members one by one, has the primary step down and restarts it last."},
		"pg":    {"The operator starts the instances again with the new image, the replicas first."},
	}[f.Engine]
	if major {
		p.Warn = append(p.Warn, "This is another major version: there is no way back except a restore. Take a backup first.")
		if f.Op == "psmdb" {
			p.Warn = append(p.Warn, "The feature compatibility version stays as it is unless spec.upgradeOptions.setFCV is true.")
		}
		if f.Op == "cnpg" {
			p.Warn = append(p.Warn, "CloudNativePG stops every instance and runs pg_upgrade.")
		}
	}
	if st := opdDoStr(f.CR, "spec", "updateStrategy"); st != "" && st != "SmartUpdate" {
		p.Warn = append(p.Warn, "spec.updateStrategy is "+st+": "+map[bool]string{true: "each pod takes the image only when somebody deletes it.", false: "Kubernetes restarts the pods, not the operator."}[st == "OnDelete"])
	}
	return p, nil
}

// planPGMajor: the Percona operator moves PostgreSQL to a new major version by an object of its own.
func (f *opdDoFacts) planPGMajor(p *opdDoPlan, v opdDoVersion, was, ver string) (*opdDoPlan, error) {
	hub := func(key string) string {
		img := f.Images[key]
		if img != "" && !strings.HasPrefix(img, "docker.io/") {
			img = "docker.io/" + img
		}
		return img
	}
	from, _ := strconv.Atoi(opdMajorOf("pg", was))
	to, _ := strconv.Atoi(opdMajorOf("pg", ver))
	if v.Key == "" || hub("UPGRADE") == "" {
		return nil, fmt.Errorf("going from PostgreSQL %d to %d needs a PerconaPGUpgrade and the upgrade image of this operator release, which is not known here", from, to)
	}
	name := fmt.Sprintf("%s-%d-to-%d", f.Name, from, to)
	p.ops = []opdDoOp{f.create("perconapgupgrades", "", map[string]any{"apiVersion": strings.TrimPrefix(f.Base, "/apis/"), "kind": "PerconaPGUpgrade", "metadata": map[string]any{"name": name},
		"spec": map[string]any{"postgresClusterName": f.Name, "image": hub("UPGRADE"), "fromPostgresVersion": from, "toPostgresVersion": to, "toPostgresImage": v.Value,
			"toPgBouncerImage": hub("PGBOUNCER" + v.Key), "toPgBackRestImage": hub("BACKREST" + v.Key)}})}
	p.Says = fmt.Sprintf("Creates PerconaPGUpgrade %s, which moves %s from PostgreSQL %d to %d.", name, f.Name, from, to)
	p.did = "Created PerconaPGUpgrade " + name
	p.Changes = []opdDoChange{{"PerconaPGUpgrade " + name, "not there", "created"}, {"PostgreSQL", strconv.Itoa(from), strconv.Itoa(to)}}
	p.Then = []string{"The upgrade controller pauses the cluster, runs pg_upgrade in a Job, puts the new version in the cluster's object and resumes it."}
	p.Warn = append(p.Warn, "The database is down during the upgrade, and there is no way back except a restore. Take a backup first.")
	return p, nil
}
