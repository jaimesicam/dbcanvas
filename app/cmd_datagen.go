package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"sigs.k8s.io/yaml"
)

// cmd_datagen.go — `dbcanvas datagen`: the Data Generator from the command line,
// for scripts and for the dbcanvas skill. Every subcommand is the API the
// page uses, over the control socket; --wait follows a job to its end.

func cliDatagen(args []string) error {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "scenarios":
		return cliDatagenScenarios(args)
	case "run":
		return cliDatagenRun(args)
	case "fill":
		return cliDatagenFill(args)
	case "jobs":
		return cliDatagenJobs(args)
	case "drop":
		return cliDatagenDrop(args)
	case "import":
		return cliDatagenImport(args)
	case "forget":
		return cliDatagenForget(args)
	}
	return errUsage{"usage: dbcanvas datagen scenarios|run|fill|jobs|drop|import|forget … (dbcanvas help lists their arguments)"}
}

func dgBase(st Stack, n stackNode) string {
	return fmt.Sprintf("/api/datagen/stacks/%d/nodes/%s", st.ID, url.PathEscape(n.ID))
}

func cliDatagenScenarios(args []string) error {
	fs := cmdFlags("datagen scenarios")
	if _, err := parseInterspersed(fs, args); err != nil {
		return flagErr(err)
	}
	return withDBCanvas(func(c ctl) error {
		var list []struct {
			Name     string `json:"name"`
			Title    string `json:"title"`
			Database string `json:"database"`
			Tables   []struct {
				Name string `json:"name"`
			} `json:"tables"`
			User        bool   `json:"user"`
			Rows        int64  `json:"rowsAtScale1"`
			Checks      int    `json:"checks"`
			Description string `json:"description"`
		}
		b, err := c.raw("GET", "/api/datagen/scenarios", nil)
		if err != nil {
			return err
		}
		if flagBool(fs, "json") {
			_, err := os.Stdout.Write(b)
			return err
		}
		if err := json.Unmarshal(b, &list); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tTABLES\tROWS AT SCALE 1\tCHECKS\tDATABASE\tTITLE")
		for _, s := range list {
			title := s.Title
			if s.User {
				title += " (yours)"
			}
			fmt.Fprintf(tw, "%s\t%d\t%s\t%d\t%s\t%s\n", s.Name, len(s.Tables), fmtInt(s.Rows), s.Checks, s.Database, title)
		}
		return tw.Flush()
	})
}

func cliDatagenRun(args []string) error {
	fs := cmdFlags("datagen run")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 2 || flagString(fs, "scenario") == "" {
		return usageErr("datagen run")
	}
	scale, err := strconv.ParseFloat(flagString(fs, "scale"), 64)
	if err != nil || scale <= 0 {
		return errUsage{"--scale takes a number above 0"}
	}
	return withDBCanvas(func(c ctl) error {
		st, n, err := c.stackAndNode(pos[0], pos[1])
		if err != nil {
			return err
		}
		f := false
		body := map[string]any{"scenario": flagString(fs, "scenario"), "database": flagString(fs, "db"),
			"scale": scale, "seed": flagInt(fs, "seed"), "asOf": flagString(fs, "as-of")}
		if flagBool(fs, "no-fks") {
			body["foreignKeys"] = &f
		}
		if flagBool(fs, "no-indexes") {
			body["indexes"] = &f
		}
		if flagBool(fs, "no-checks") {
			body["verify"] = &f
		}
		if flagBool(fs, "enum-types") {
			body["enumTypes"] = true
		}
		if flagBool(fs, "add") && flagBool(fs, "recreate") {
			return errUsage{"--add and --recreate do not go together"}
		}
		if flagBool(fs, "add") {
			body["mode"] = "append"
		}
		if flagBool(fs, "recreate") {
			// The API asks for the database's name as the confirmation; naming the flag is that.
			db := flagString(fs, "db")
			if db == "" {
				var d struct {
					Database string `json:"database"`
				}
				if err := c.do("GET", "/api/datagen/scenarios/"+url.PathEscape(flagString(fs, "scenario")), nil, &d); err != nil {
					return err
				}
				db = d.Database
			}
			body["mode"], body["confirm"] = "recreate", db
		}
		var out struct {
			JobID string `json:"jobId"`
		}
		if err := c.do("POST", dgBase(st, n)+"/scenario", body, &out); err != nil {
			return err
		}
		return c.followJob(out.JobID, flagBool(fs, "wait"), flagBool(fs, "json"))
	})
}

func cliDatagenFill(args []string) error {
	fs := cmdFlags("datagen fill")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 3 {
		return usageErr("datagen fill")
	}
	parts := strings.Split(pos[2], ".")
	if len(parts) < 2 || len(parts) > 3 {
		return errUsage{"name the table as DB.TABLE, or DB.SCHEMA.TABLE on PostgreSQL"}
	}
	db, schema, table := parts[0], "", parts[len(parts)-1]
	if len(parts) == 3 {
		schema = parts[1]
	}
	var tpl *dgTemplate
	if p := flagString(fs, "template"); p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		tpl = &dgTemplate{}
		if err := yaml.UnmarshalStrict(b, tpl); err != nil {
			return fmt.Errorf("%s is not a template: %v", p, err)
		}
	}
	return withDBCanvas(func(c ctl) error {
		st, n, err := c.stackAndNode(pos[0], pos[1])
		if err != nil {
			return err
		}
		base := dgBase(st, n)
		var meta dgTableMeta
		q := url.Values{"db": {db}, "schema": {schema}, "table": {table}}
		if err := c.do("GET", base+"/columns?"+q.Encode(), nil, &meta); err != nil {
			return err
		}
		cfg := dgGenConfig{Database: db, Schema: schema, Table: table, Rows: 1000, Threads: 4, Batch: 1000,
			StopOnError: true, Seed: int64(flagInt(fs, "seed")), RateLimit: int64(flagInt(fs, "rate"))}
		if tpl != nil {
			if tpl.Signature != "" && tpl.Signature != meta.Signature {
				fmt.Fprintf(os.Stderr, "note: the template was saved from %s, a table of another shape; its columns are matched by name\n", firstNonEmpty(tpl.Table, "another table"))
			}
			cfg.Columns = tpl.Columns
			if tpl.Rows > 0 {
				cfg.Rows = tpl.Rows
			}
			if tpl.Batch > 0 {
				cfg.Batch = tpl.Batch
			}
			if tpl.Threads > 0 {
				cfg.Threads = tpl.Threads
			}
		} else {
			mongo, err := c.nodeIsMongo(st, n)
			if err != nil {
				return err
			}
			for _, col := range meta.Columns {
				if mongo {
					cfg.Columns = append(cfg.Columns, mongoCLICol(col, true))
				} else {
					cfg.Columns = append(cfg.Columns, dgColConfig{Name: col.Name, Generator: col.Generator})
				}
			}
		}
		if r := flagInt(fs, "rows"); r > 0 {
			cfg.Rows = int64(r)
		}
		if w := flagInt(fs, "workers"); w > 0 {
			cfg.Threads = w
		}
		if s := flagString(fs, "until-size"); s != "" {
			size, err := parseByteSize(s)
			if err != nil {
				return errUsage{"--until-size: " + err.Error()}
			}
			cfg.Mode, cfg.TargetBytes = "size", size
		}
		if flagBool(fs, "trickle") {
			if cfg.Mode != "" {
				return errUsage{"--trickle and --until-size do not go together"}
			}
			cfg.Mode = "trickle"
		}
		if flagBool(fs, "truncate") {
			cfg.Truncate, cfg.TruncateConfirm = true, table
		}
		cfg.ChurnUpdatePct, cfg.ChurnDeletePct = float64(flagInt(fs, "churn-update")), float64(flagInt(fs, "churn-delete"))
		cfg.Bulk = flagString(fs, "bulk")
		if flagBool(fs, "churn-only") {
			if !cfg.churns() {
				return errUsage{"--churn-only goes with --churn-update or --churn-delete"}
			}
			cfg.Rows = 0
		}
		var out struct {
			JobID    string   `json:"jobId"`
			Warnings []string `json:"warnings"`
		}
		if err := c.do("POST", base+"/generate", cfg, &out); err != nil {
			return err
		}
		for _, w := range out.Warnings {
			fmt.Fprintln(os.Stderr, "warning:", w)
		}
		return c.followJob(out.JobID, flagBool(fs, "wait"), flagBool(fs, "json"))
	})
}

// mongoCLICol is a MongoDB field's default configuration, nested fields included. _id
// is left to the server, as the page does by default.
func mongoCLICol(col dgColumn, top bool) dgColConfig {
	cc := dgColConfig{Name: col.Name, Generator: col.Generator, UDT: col.UDT, Skip: top && col.Name == "_id"}
	for _, f := range col.Fields {
		cc.Fields = append(cc.Fields, mongoCLICol(f, false))
	}
	if col.Elem != nil {
		e := mongoCLICol(*col.Elem, false)
		cc.Elem = &e
	}
	return cc
}

// nodeIsMongo reports whether the Data Generator reaches the node as MongoDB.
func (c ctl) nodeIsMongo(st Stack, n stackNode) (bool, error) {
	var conns []struct {
		StackID int64  `json:"stackId"`
		NodeID  string `json:"nodeId"`
		Engine  string `json:"engine"`
	}
	if err := c.do("GET", "/api/datagen/connections", nil, &conns); err != nil {
		return false, err
	}
	for _, x := range conns {
		if x.StackID == st.ID && x.NodeID == n.ID {
			return x.Engine == "mongodb", nil
		}
	}
	return false, fmt.Errorf("%s is not running, or is not a database the Data Generator can fill", n.Label)
}

func cliDatagenJobs(args []string) error {
	fs := cmdFlags("datagen jobs")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) > 1 {
		return usageErr("datagen jobs")
	}
	return withDBCanvas(func(c ctl) error {
		path := "/api/datagen/jobs"
		if len(pos) == 1 {
			st, err := c.findStack(pos[0])
			if err != nil {
				return err
			}
			path += "?stackId=" + strconv.FormatInt(st.ID, 10)
		}
		b, err := c.raw("GET", path, nil)
		if err != nil {
			return err
		}
		if flagBool(fs, "json") {
			_, err := os.Stdout.Write(b)
			return err
		}
		var jobs []dgJobSnap
		if err := json.Unmarshal(b, &jobs); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tSTATUS\tTARGET\tROWS\tFAILED\tSTARTED\tNODE")
		for _, j := range jobs {
			target := j.Database + "." + j.Table
			if j.Kind == "scenario" {
				target = j.Table + " → " + j.Database
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s › %s\n", j.ID, j.Status, target, fmtInt(j.Inserted), fmtInt(j.Errors),
				strings.Replace(j.Start, "T", " ", 1), j.StackName, firstNonEmpty(j.NodeLabel, j.NodeID))
		}
		return tw.Flush()
	})
}

func cliDatagenDrop(args []string) error {
	fs := cmdFlags("datagen drop")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 3 {
		return usageErr("datagen drop")
	}
	db := pos[2]
	if !flagBool(fs, "yes") {
		fmt.Fprintf(os.Stderr, "This drops the database %s on %s and everything in it. Type its name to confirm: ", db, pos[1])
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if strings.TrimSpace(line) != db {
			return errors.New("not confirmed; nothing was dropped")
		}
	}
	return withDBCanvas(func(c ctl) error {
		st, n, err := c.stackAndNode(pos[0], pos[1])
		if err != nil {
			return err
		}
		if err := c.do("DELETE", dgBase(st, n)+"/datasets/"+url.PathEscape(db)+"?confirm="+url.QueryEscape(db), nil, nil); err != nil {
			return err
		}
		fmt.Printf("Dropped %s on %s.\n", db, n.Label)
		return nil
	})
}

// stackAndNode resolves STACK and NODE.
func (c ctl) stackAndNode(stack, node string) (Stack, stackNode, error) {
	st, err := c.findStack(stack)
	if err != nil {
		return st, stackNode{}, err
	}
	n, err := c.findNode(st, node)
	return st, n, err
}

// followJob prints a job's id, or with wait follows it to the end: a progress line on
// standard error, then the outcome (or the job as JSON). A job that ends in error, partial
// or with a failed check is an error.
func (c ctl) followJob(id string, wait, asJSON bool) error {
	if !wait {
		if asJSON {
			return printJSON(map[string]string{"jobId": id})
		}
		fmt.Println(id)
		return nil
	}
	fi, _ := os.Stderr.Stat()
	tty := fi != nil && fi.Mode()&os.ModeCharDevice != 0
	var j dgJobSnap
	for {
		if err := c.do("GET", "/api/datagen/jobs/"+url.PathEscape(id), nil, &j); err != nil {
			return err
		}
		if j.Status != "running" {
			break
		}
		if tty {
			line := fmt.Sprintf("%s rows", fmtInt(j.Inserted))
			if j.Total > 0 {
				line += " of " + fmtInt(j.Total)
			}
			if j.Phase != "" {
				line += " · " + j.Phase
			}
			fmt.Fprintf(os.Stderr, "\r\033[K%s", line)
		}
		time.Sleep(time.Second)
	}
	if tty {
		fmt.Fprint(os.Stderr, "\r\033[K")
	}
	if asJSON {
		if err := printJSON(j); err != nil {
			return err
		}
	} else {
		fmt.Printf("%s: %s rows in %s", j.Status, fmtInt(j.Inserted), fmtJobSecs(j.ElapsedSec))
		if j.Errors > 0 {
			fmt.Printf(", %s failed", fmtInt(j.Errors))
		}
		if j.Updated > 0 || j.Deleted > 0 {
			fmt.Printf("; churn: %s updated, %s deleted", fmtInt(j.Updated), fmtInt(j.Deleted))
		}
		fmt.Println()
		if j.Message != "" {
			fmt.Println(j.Message)
		}
		failed := 0
		for _, ck := range j.Checks {
			if !ck.Passed {
				failed++
				fmt.Printf("check failed: no %s (%d found)\n", ck.Name, ck.Rows)
			}
		}
		if len(j.Checks) > 0 && failed == 0 {
			fmt.Printf("all %d checks passed\n", len(j.Checks))
		}
	}
	if j.Status != "done" {
		return errExit{1}
	}
	return nil
}

// parseByteSize reads 500MiB, 5GiB, 2G, 1048576.
func parseByteSize(s string) (int64, error) {
	t := strings.TrimSpace(strings.ToUpper(s))
	mult := int64(1)
	for _, u := range []struct {
		suffix string
		n      int64
	}{{"TIB", 1 << 40}, {"GIB", 1 << 30}, {"MIB", 1 << 20}, {"KIB", 1 << 10}, {"TB", 1 << 40}, {"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10},
		{"T", 1 << 40}, {"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10}, {"B", 1}} {
		if strings.HasSuffix(t, u.suffix) {
			t, mult = strings.TrimSpace(strings.TrimSuffix(t, u.suffix)), u.n
			break
		}
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil || f <= 0 {
		return 0, fmt.Errorf("%q is not a size like 500MiB or 5GiB", s)
	}
	return int64(f * float64(mult)), nil
}

// cliDatagenImport sends a scenario file (YAML, as JSON, which the API also reads as YAML).
func cliDatagenImport(args []string) error {
	fs := cmdFlags("datagen import")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usageErr("datagen import")
	}
	b, err := os.ReadFile(pos[0])
	if err != nil {
		return err
	}
	j, err := yaml.YAMLToJSON(b)
	if err != nil {
		return fmt.Errorf("%s: %v", pos[0], err)
	}
	path := "/api/datagen/scenarios"
	if flagBool(fs, "replace") {
		path += "?replace=1"
	}
	return withDBCanvas(func(c ctl) error {
		var s struct {
			Name string `json:"name"`
			Rows int64  `json:"rowsAtScale1"`
		}
		if err := c.do("POST", path, json.RawMessage(j), &s); err != nil {
			return err
		}
		fmt.Printf("imported %s: %s rows at scale 1; run it with dbcanvas datagen run STACK NODE --scenario %s\n", s.Name, fmtInt(s.Rows), s.Name)
		return nil
	})
}

func cliDatagenForget(args []string) error {
	fs := cmdFlags("datagen forget")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return flagErr(err)
	}
	if len(pos) != 1 {
		return usageErr("datagen forget")
	}
	return withDBCanvas(func(c ctl) error {
		if err := c.do("DELETE", "/api/datagen/scenarios/"+url.PathEscape(pos[0]), nil, nil); err != nil {
			return err
		}
		fmt.Println("removed " + pos[0])
		return nil
	})
}

// fmtJobSecs is a job's time: under ten seconds to a tenth, so a quick job does not read "in 0s".
func fmtJobSecs(s float64) string {
	if s < 10 {
		return fmt.Sprintf("%.1fs", s)
	}
	return fmt.Sprintf("%.0fs", s)
}
