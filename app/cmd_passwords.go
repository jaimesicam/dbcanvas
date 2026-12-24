package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"sync"
	"text/tabwriter"
)

// cmd_passwords.go — `dbcanvas passwords`: the settings the node accounts take their passwords
// from (nodepasswords.go), or, with a stack, the accounts its nodes really have
// (stackpasswords.go).
//
// NAME and STACK are told apart by the settings, which are a fixed list and were here first: a
// stack named like one of them ("vnc") is reached with --id, or by naming a node of it.

// cliPasswords lists or prints the settings, or lists a stack's accounts.
func cliPasswords(args []string) error {
	fs := cmdFlags("passwords")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	asJSON, all, id := flagBool(fs, "json"), flagBool(fs, "all"), flagInt(fs, "id")
	if len(pos) > 2 || id != 0 && len(pos) > 1 {
		return usageErr("passwords")
	}
	return withDBCanvas(func(c ctl) error {
		if id != 0 {
			st, err := c.findStackByID(int64(id))
			if err != nil {
				return err
			}
			return c.stackPasswords(st, firstArg(pos), all, asJSON)
		}
		if len(pos) < 2 {
			var out struct {
				Passwords []nodePasswordInfo `json:"passwords"`
			}
			if err := c.do("GET", "/api/solo/passwords", nil, &out); err != nil {
				return err
			}
			if len(pos) == 0 {
				if all {
					return errUsage{"--all goes with a stack: dbcanvas passwords STACK --all"}
				}
				if asJSON {
					return printPasswordsJSON(os.Stdout, map[string]any{"passwords": out.Passwords})
				}
				printPasswordSettings(os.Stdout, out.Passwords)
				return nil
			}
			if p, ok := findPasswordSetting(out.Passwords, pos[0]); ok {
				if asJSON {
					return printPasswordsJSON(os.Stdout, p)
				}
				fmt.Println(p.Value)
				return nil
			}
		}
		st, err := c.findStack(pos[0])
		if err != nil {
			if len(pos) == 1 {
				return fmt.Errorf("%q is neither a stack nor a password setting; `dbcanvas ls` lists the stacks, `dbcanvas passwords` the settings", pos[0])
			}
			return err
		}
		node := ""
		if len(pos) == 2 {
			node = pos[1]
		}
		return c.stackPasswords(st, node, all, asJSON)
	})
}

// passwordsArg is a name as it is typed in a shell: quoted only where it has to be.
func passwordsArg(name string) string {
	if strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.") == "" && name != "" {
		return name
	}
	return shellQuote(name)
}

// findPasswordSetting is the setting NAME names: in any case, with or without its _PASSWORD.
func findPasswordSetting(list []nodePasswordInfo, name string) (nodePasswordInfo, bool) {
	want := strings.ToUpper(strings.TrimSpace(name))
	if !strings.HasSuffix(want, "_PASSWORD") {
		want += "_PASSWORD"
	}
	for _, p := range list {
		if p.Name == want {
			return p, true
		}
	}
	return nodePasswordInfo{}, false
}

func printPasswordsJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// printPasswordSettings is the table of the settings, with what they are overridden by.
func printPasswordSettings(w io.Writer, list []nodePasswordInfo) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "SETTING\tPASSWORD\tFROM")
	replaced, pmm3 := false, ""
	for _, p := range list {
		from := "generated"
		if p.Source == "config" {
			from = "config.yaml or the environment"
			if p.Replaced {
				from += " *"
				replaced = true
			}
		}
		if p.PMM3 != "" {
			from += " †"
			pmm3 = p.PMM3
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", p.Name, p.Value, from)
	}
	tw.Flush()
	if pmm3 != "" {
		fmt.Fprintf(w, "\n† PMM 3 servers get %s: their password policy needs 12 characters, upper and lower case, a digit and a symbol.\n", pmm3)
	}
	if replaced {
		fmt.Fprintln(w, "\n* Replaces the generated one: nodes built before keep the generated password until they are rebuilt.")
	}
	fmt.Fprintln(w, "\nSet any of them under env: in ~/.dbcanvas/config.yaml; it applies to the nodes built after.")
	fmt.Fprintln(w, "The accounts one stack really has: dbcanvas passwords STACK")
}

// stackPasswords lists a stack's accounts, or those of one node, cluster or database in it.
func (c ctl) stackPasswords(st Stack, node string, all, asJSON bool) error {
	var out struct {
		Groups []stackPwGroup `json:"groups"`
	}
	if err := c.do("GET", fmt.Sprintf("/api/stacks/%d/passwords", st.ID), nil, &out); err != nil {
		return err
	}
	groups := pickPasswordGroups(out.Groups, node, func(cl []stackPwGroup) []stackPwGroup {
		return c.clusterPasswords(st, cl)
	})
	if node != "" && len(groups) == 0 {
		return fmt.Errorf("%s has no node, cluster or database %q with accounts; `dbcanvas passwords %s` lists what it has", st.Name, node, passwordsArg(st.Name))
	}
	if asJSON {
		if err := printPasswordsJSON(os.Stdout, map[string]any{"stack": st.Name, "groups": groups}); err != nil {
			return err
		}
	} else {
		what := passwordsArg(st.Name)
		if node != "" {
			what += " " + passwordsArg(node)
		}
		printStackPasswords(os.Stdout, os.Stderr, what, groups, all)
	}
	// A script has to be able to tell "no accounts" from "could not be asked".
	for _, g := range groups {
		if g.State == stackPwError {
			return errExit{1}
		}
	}
	return nil
}

// clusterPasswords asks each Kubernetes cluster at once, so a slow one costs its own time only,
// and answers in the clusters' order.
func (c ctl) clusterPasswords(st Stack, clusters []stackPwGroup) []stackPwGroup {
	got := make([][]stackPwGroup, len(clusters))
	var wg sync.WaitGroup
	for i, g := range clusters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var out struct {
				Groups []stackPwGroup `json:"groups"`
			}
			if err := c.do("GET", fmt.Sprintf("/api/stacks/%d/passwords/clusters/%s", st.ID, url.PathEscape(g.FrameID)), nil, &out); err != nil {
				g.State, g.Note = stackPwError, err.Error()
				out.Groups = []stackPwGroup{g}
			}
			got[i] = out.Groups
		}()
	}
	wg.Wait()
	var all []stackPwGroup
	for _, l := range got {
		all = append(all, l...)
	}
	return all
}

// pickPasswordGroups keeps what node names, or everything, and replaces each Kubernetes cluster
// with what ask reads from it. The clusters are asked only when they can matter: a node outside
// them is answered without waiting for any.
func pickPasswordGroups(groups []stackPwGroup, node string, ask func([]stackPwGroup) []stackPwGroup) []stackPwGroup {
	var clusters, out []stackPwGroup
	for _, g := range groups {
		if node == "" || passwordGroupNamed(g, node) {
			if g.State == stackPwCluster {
				clusters = append(clusters, g)
			} else {
				out = append(out, g)
			}
		}
	}
	if len(clusters) > 0 {
		return append(out, ask(clusters)...)
	}
	if node == "" || len(out) > 0 {
		return out
	}
	// Not a node or a cluster: perhaps a database inside one.
	for _, g := range groups {
		if g.State == stackPwCluster {
			clusters = append(clusters, g)
		}
	}
	if len(clusters) == 0 {
		return nil
	}
	for _, g := range ask(clusters) {
		// A cluster that could not be read may be the one that holds it.
		if g.State == stackPwError || passwordGroupNamed(g, node) {
			out = append(out, g)
		}
	}
	return out
}

func passwordGroupNamed(g stackPwGroup, name string) bool {
	if strings.EqualFold(g.Name, name) {
		return true
	}
	for i, n := range g.Nodes {
		if strings.EqualFold(n, name) || i < len(g.NodeIDs) && g.NodeIDs[i] == name {
			return true
		}
	}
	return false
}

// printStackPasswords is the table on w; what could not be listed, and what was left out, is on
// notes, so the table can be piped. what is the command's arguments, for the hint at the end.
func printStackPasswords(w, notes io.Writer, what string, groups []stackPwGroup, all bool) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	hidden, rows := 0, 0
	for _, g := range groups {
		name := g.Name
		for _, a := range g.Accounts {
			if a.Internal && !all {
				hidden++
				continue
			}
			if rows == 0 {
				fmt.Fprintln(tw, "NODE\tACCOUNT\tPASSWORD\tUSED FOR")
			}
			use := a.Use
			if a.Initial {
				use = strings.TrimPrefix(use+", as set at deploy", ", ")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", name, a.User, a.Password, use)
			name = ""
			rows++
		}
	}
	tw.Flush()
	if rows == 0 && hidden == 0 {
		fmt.Fprintln(notes, "No accounts to list.")
	}
	for _, g := range groups {
		if g.Note != "" {
			fmt.Fprintf(notes, "%s: %s\n", g.Name, g.Note)
		}
	}
	if hidden > 0 {
		fmt.Fprintf(notes, "\n%d more that only DBCanvas or an operator uses: dbcanvas passwords %s --all\n", hidden, what)
	}
}
