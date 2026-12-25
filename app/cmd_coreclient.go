package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
)

// cmd_coreclient.go — `dbcanvas coreclient ls|rm|rebuild`: the hidden analysis clients Analyse
// builds (corehelper_remove.go), which the designer does not show.

func cliCoreClient(args []string) error {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "ls", "list":
		return cliCoreClientList(args)
	case "rm", "remove":
		return cliCoreClientAction(args, "coreclient rm", "DELETE", "")
	case "rebuild":
		return cliCoreClientAction(args, "coreclient rebuild", "POST", "/rebuild")
	}
	return errUsage{"usage: dbcanvas coreclient ls|rm|rebuild … (dbcanvas help lists their arguments)"}
}

func cliCoreClientList(args []string) error {
	fs := cmdFlags("coreclient ls")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 1 {
		return usageErr("coreclient ls")
	}
	return withDBCanvas(func(c ctl) error {
		var stackID int64
		if len(pos) == 1 {
			st, err := c.findStack(pos[0])
			if err != nil {
				return err
			}
			stackID = st.ID
		}
		b, err := c.raw("GET", "/api/gdb/clients", nil)
		if err != nil {
			return err
		}
		var res struct {
			Clients []coreHelperListEntry `json:"clients"`
		}
		if err := json.Unmarshal(b, &res); err != nil {
			return err
		}
		keep := res.Clients[:0]
		for _, h := range res.Clients {
			if stackID == 0 || h.StackID == stackID {
				keep = append(keep, h)
			}
		}
		if flagBool(fs, "json") {
			printJSON(keep)
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "STACK\tCLIENT\tBUILD\tSTATE\tMEMORY\tCORES\tSTEP")
		for _, h := range keep {
			state := h.State
			if h.Readers {
				state += " (readers running)"
			}
			step := firstNonEmpty(h.Removed, h.Why, h.Step.Detail)
			mem := "-"
			if h.MemoryMB > 0 && h.Removed == "" {
				mem = strings.TrimSuffix(fmt.Sprintf("%.1f", float64(h.MemoryMB)/1024), ".0") + " GB"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s %s %s-%s %s\t%s\t%s\t%d\t%s\n", h.StackName, h.NodeID, h.Key.Product, h.Key.Version,
				h.Key.OS, h.Key.OSVersion, h.Key.Arch, state, mem, len(h.Cores), strings.ReplaceAll(step, "\n", " "))
		}
		return tw.Flush()
	})
}

func cliCoreClientAction(args []string, name, method, suffix string) error {
	fs := cmdFlags(name)
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 2 || !coreIsHelperNode(pos[1]) {
		return usageErr(name)
	}
	q := ""
	if flagBool(fs, "drop-cache") {
		q = "?dropCache=1"
	}
	return withDocker(func(c ctl) error {
		st, err := c.findStack(pos[0])
		if err != nil {
			return err
		}
		var out map[string]any
		if err := c.do(method, fmt.Sprintf("/api/stacks/%d/nodes/%s/coreclient%s%s", st.ID, url.PathEscape(pos[1]), suffix, q), nil, &out); err != nil {
			return err
		}
		if flagBool(fs, "json") {
			printJSON(out)
			return nil
		}
		msg := "Removed the analysis client " + pos[1] + " of " + st.Name + "; Analyse on one of its cores builds it again."
		if suffix != "" {
			msg = "Removed the analysis client " + pos[1] + " of " + st.Name + " and started building a new one (dbcanvas coreclient ls shows it)."
		}
		if n, ok := out["cacheFreed"].(float64); ok {
			msg += fmt.Sprintf(" Its downloaded packages (%s) were deleted from the cache.", humanBytes(n))
		}
		fmt.Println(msg)
		return nil
	})
}
