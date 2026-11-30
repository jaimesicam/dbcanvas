package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"dbcanvas/internal/clustercadet"
)

// cmd_cadet.go — `dbcanvas cadet`, for whoever writes Cluster Cadet content: validate the packs
// the way DBCanvas loads them, scaffold a lab, and play labs on a stack with the self-test.

func cliCadet(args []string) error {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "validate", "check":
		return cliCadetValidate(args)
	case "new-lab":
		return cliCadetNewLab(args)
	case "selftest":
		return cliCadetSelftest(args)
	}
	return fmt.Errorf("unknown `cadet` command %q: use cadet validate, cadet new-lab or cadet selftest", sub)
}

// cadetPacksDir is the folder given, or the first one DBCanvas itself would load.
func cadetPacksDir(given string) (string, error) {
	if given != "" {
		return given, nil
	}
	for _, d := range clusterCadetPackDirs() {
		if m, _ := filepath.Glob(filepath.Join(d, "*", "pack.yaml")); len(m) > 0 {
			return d, nil
		}
	}
	return "", fmt.Errorf("no content packs found (looked in %s); name the folder", strings.Join(clusterCadetPackDirs(), ", "))
}

func cliCadetValidate(args []string) error {
	fs := cmdFlags("cadet validate")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(rest) > 1 {
		return usageErr("cadet validate")
	}
	given := ""
	if len(rest) == 1 {
		given = rest[0]
	}
	dir, err := cadetPacksDir(given)
	if err != nil {
		return err
	}
	set, errs := clustercadet.LoadDir(dir)
	type packSum struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Modules int    `json:"modules"`
		Skills  int    `json:"skills"`
		Levels  int    `json:"levels"`
		Labs    int    `json:"labs"`
		Addons  int    `json:"addons"`
	}
	var sums []packSum
	if set != nil {
		for _, p := range set.Packs {
			s := packSum{ID: p.File.ID, Version: p.File.Version, Modules: len(p.File.Modules), Skills: len(p.Skills), Labs: len(p.Labs), Addons: len(p.Addons)}
			for _, sk := range p.Skills {
				s.Levels += len(sk.Levels)
			}
			sums = append(sums, s)
		}
	}
	msgs := make([]string, 0, len(errs))
	for _, e := range errs {
		msgs = append(msgs, e.Error())
	}
	if flagBool(fs, "json") {
		if err := printJSON(map[string]any{"dir": dir, "packs": sums, "errors": msgs}); err != nil {
			return err
		}
	} else {
		fmt.Printf("%s\n", dir)
		for _, s := range sums {
			fmt.Printf("  %-18s %-10s %2d modules, %2d skills, %2d levels, %3d labs, %d add-ons\n", s.ID, s.Version, s.Modules, s.Skills, s.Levels, s.Labs, s.Addons)
		}
		for _, m := range msgs {
			fmt.Println("  ERROR", m)
		}
		if len(msgs) == 0 {
			fmt.Println("  no problems found")
		}
	}
	if len(msgs) > 0 {
		return errExit{1}
	}
	return nil
}

var cadetIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// cliCadetNewLab writes a lab file to fill in: every field DBCanvas requires, with what goes
// there, and a solve script so the self-test can play it.
func cliCadetNewLab(args []string) error {
	fs := cmdFlags("cadet new-lab")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(rest) != 3 {
		return usageErr("cadet new-lab")
	}
	packDir, skill, id := rest[0], rest[1], rest[2]
	if !cadetIDRe.MatchString(id) || !cadetIDRe.MatchString(skill) {
		return fmt.Errorf("the skill and lab ids are lower-case letters, digits and dashes")
	}
	if _, err := os.Stat(filepath.Join(packDir, "pack.yaml")); err != nil {
		return fmt.Errorf("%s is not a pack folder (it has no pack.yaml)", packDir)
	}
	if _, err := os.Stat(filepath.Join(packDir, "skills", skill+".yaml")); err != nil {
		return fmt.Errorf("the pack has no skills/%s.yaml", skill)
	}
	scope := flagString(fs, "scope")
	switch scope {
	case "namespace", "cluster", "node":
	default:
		return fmt.Errorf("--scope is namespace, cluster or node")
	}
	path := filepath.Join(packDir, "labs", id+".yaml")
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists", path)
	}
	ns := ""
	if scope == "namespace" {
		ns = "namespaces: [\"{{ns}}\"]\n"
	}
	body := fmt.Sprintf(`id: %[1]s
skill: %[2]s
title: TODO a few words
scope: %[3]s
target_time: 240   # seconds a practised learner needs
variables:         # each lab instance draws one value of each; {{control_plane}}, {{worker1}},
  ns: [shop, kitchen]   # {{worker2}} and {{instance}} are always there
  app: [menu, oven]
%[4]ssetup: |
  # Runs on the control plane as root, with kubectl. Break or prepare something.
  kubectl create deployment {{app}} --image=nginx:1.27 -n {{ns}} >/dev/null
task: |
  **LL-000 from Bea Guette:** TODO what the learner must achieve, not how.
hints: []           # guided labs: three hints, from a nudge to the command
checks:
  - name: TODO what passes
    jsonpath: {kind: deployment, name: "{{app}}", ns: "{{ns}}", path: "{.status.readyReplicas}", equals: "1"}
solution:
  imperative:
    - TODO the commands, shown after the lab
docs:
  - title: TODO the kubernetes.io page this lab practises
    url: https://kubernetes.io/docs/
reset: |
  # Undo what setup changed outside the lab's namespaces (namespaces are deleted for you).
  true
solve: |
  # What a learner would do; the self-test runs it and expects every check to pass.
  true
`, id, skill, scope, ns)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		return err
	}
	fmt.Printf("Wrote %s. Name it in the skill's labs (guided or gate), fill in the TODOs, then:\n  dbcanvas cadet validate\n  dbcanvas cadet selftest STACK %s\n", path, id)
	return nil
}

// cliCadetSelftest starts the self-test on a stack's Cluster Cadet node and follows it.
func cliCadetSelftest(args []string) error {
	fs := cmdFlags("cadet selftest")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(rest) < 1 {
		return usageErr("cadet selftest")
	}
	stackRef, labs := rest[0], rest[1:]
	asJSON := flagBool(fs, "json")
	return withDBCanvas(func(c ctl) error {
		st, err := c.findStack(stackRef)
		if err != nil {
			return err
		}
		var full Stack
		if err := c.do("GET", fmt.Sprintf("/api/stacks/%d", st.ID), nil, &full); err != nil {
			return err
		}
		var doc struct {
			Nodes []struct {
				ID    string `json:"id"`
				Type  string `json:"type"`
				Label string `json:"label"`
			} `json:"nodes"`
		}
		json.Unmarshal(full.Design, &doc)
		nodeID := ""
		for _, n := range doc.Nodes {
			if n.Type == "clustercadet" {
				nodeID = n.ID
				break
			}
		}
		if nodeID == "" {
			return fmt.Errorf("%s has no Cluster Cadet node", st.Name)
		}
		path := fmt.Sprintf("/api/stacks/%d/nodes/%s/clustercadet/selftest", st.ID, nodeID)
		if err := c.do("POST", path, map[string]any{"labs": labs}, nil); err != nil {
			return err
		}
		type labRun struct {
			Lab     string  `json:"lab"`
			State   string  `json:"state"`
			Stage   string  `json:"stage"`
			Error   string  `json:"error"`
			Seconds float64 `json:"seconds"`
		}
		var t struct {
			Running bool     `json:"running"`
			Labs    []labRun `json:"labs"`
		}
		shown := map[string]string{}
		for {
			time.Sleep(5 * time.Second)
			if err := c.do("GET", path, nil, &t); err != nil {
				return err
			}
			if !asJSON {
				for _, l := range t.Labs {
					key := l.State + "/" + l.Stage
					if shown[l.Lab] == key || l.State == "pending" {
						continue
					}
					shown[l.Lab] = key
					switch l.State {
					case "running":
						fmt.Printf("  %-22s %s\n", l.Lab, l.Stage)
					case "passed":
						fmt.Printf("ok %-22s %.0fs\n", l.Lab, l.Seconds)
					default:
						fmt.Printf("FAIL %-20s %s\n", l.Lab, l.Error)
					}
				}
			}
			if !t.Running {
				break
			}
		}
		failed := []string{}
		for _, l := range t.Labs {
			if l.State != "passed" {
				failed = append(failed, l.Lab)
			}
		}
		sort.Strings(failed)
		if asJSON {
			if err := printJSON(t); err != nil {
				return err
			}
		} else {
			fmt.Printf("%d of %d labs passed\n", len(t.Labs)-len(failed), len(t.Labs))
		}
		if len(failed) > 0 {
			return errExit{1}
		}
		return nil
	})
}
