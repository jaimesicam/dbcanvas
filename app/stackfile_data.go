package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// stackfile_data.go — a stack file's `data:` section:
// Data Generator scenarios to load onto nodes once they are up, so a lab
// arrives filled.
//
//	data:
//	  - {node: ps-01, scenario: library, scale: 5, seed: 42}
//	  - pg-01=ecommerce:scale=2,db=shop
//
// `dbcanvas up` does the loading: it deploys, waits for the nodes, then creates each data
// set and waits for it. The service keeps no record of it; a stack applied from the page
// ignores the section (the Scenario tab does the same by hand).

type stackData struct {
	Node     string  `json:"node"`
	Scenario string  `json:"scenario"`
	Scale    float64 `json:"scale,omitempty"`
	Seed     int64   `json:"seed,omitempty"`
	Database string  `json:"db,omitempty"`
	AsOf     string  `json:"asOf,omitempty"`
	// EnumTypes: PostgreSQL enum columns as types of their own (CREATE TYPE … AS ENUM).
	EnumTypes bool `json:"enumTypes,omitempty"`
}

func (d stackData) String() string {
	s := d.Scenario + " on " + d.Node
	var opts []string
	if d.Database != "" {
		opts = append(opts, "database "+d.Database)
	}
	if d.Scale != 0 {
		opts = append(opts, "scale "+strconv.FormatFloat(d.Scale, 'f', -1, 64))
	}
	if d.Seed != 0 {
		opts = append(opts, "seed "+strconv.FormatInt(d.Seed, 10))
	}
	if d.AsOf != "" {
		opts = append(opts, "as of "+d.AsOf)
	}
	if len(opts) > 0 {
		s += " (" + strings.Join(opts, ", ") + ")"
	}
	return s
}

func (d stackData) validate() error {
	if strings.TrimSpace(d.Node) == "" || strings.TrimSpace(d.Scenario) == "" {
		return errors.New("a data entry names a node and a scenario")
	}
	if d.Scale < 0 || d.Scale > 1000 {
		return fmt.Errorf("data %s: scale is 0.01 to 1000", d.Node)
	}
	if d.AsOf != "" {
		if _, err := time.Parse("2006-01-02", d.AsOf); err != nil {
			return fmt.Errorf("data %s: asOf is a date, YYYY-MM-DD", d.Node)
		}
	}
	return nil
}

// parseDataShort reads NODE=SCENARIO[:scale=N,seed=N,db=NAME,asOf=DATE,enumTypes=true].
func parseDataShort(s string) (stackData, error) {
	var d stackData
	node, rest, ok := strings.Cut(strings.TrimSpace(s), "=")
	if !ok {
		return d, fmt.Errorf("data %q: want NODE=SCENARIO[:scale=N,seed=N,db=NAME]", s)
	}
	d.Node = strings.TrimSpace(node)
	scn, opts, _ := strings.Cut(rest, ":")
	d.Scenario = strings.TrimSpace(scn)
	if strings.TrimSpace(opts) != "" {
		for _, kv := range strings.Split(opts, ",") {
			k, v, ok := strings.Cut(kv, "=")
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			if !ok {
				return d, fmt.Errorf("data %q: %q is not key=value", s, kv)
			}
			var err error
			switch k {
			case "scale":
				d.Scale, err = strconv.ParseFloat(v, 64)
			case "seed":
				d.Seed, err = strconv.ParseInt(v, 10, 64)
			case "db", "database":
				d.Database = v
			case "asOf", "as-of":
				d.AsOf = v
			case "enumTypes", "enum-types":
				d.EnumTypes, err = strconv.ParseBool(v)
			default:
				return d, fmt.Errorf("data %q: unknown option %q (scale, seed, db, asOf, enumTypes)", s, k)
			}
			if err != nil {
				return d, fmt.Errorf("data %q: %s: %v", s, k, err)
			}
		}
	}
	return d, d.validate()
}

// dataEntry is one `data:` entry: the short form as a string, or a map.
func dataEntry(n *yaml.Node) (stackData, error) {
	switch n.Kind {
	case yaml.ScalarNode:
		return parseDataShort(n.Value)
	case yaml.MappingNode:
		var d stackData
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i].Value, n.Content[i+1]
			var err error
			switch k {
			case "node":
				d.Node = v.Value
			case "scenario":
				d.Scenario = v.Value
			case "scale":
				err = v.Decode(&d.Scale)
			case "seed":
				err = v.Decode(&d.Seed)
			case "db", "database":
				d.Database = v.Value
			case "asOf":
				d.AsOf = v.Value
			case "enumTypes":
				err = v.Decode(&d.EnumTypes)
			default:
				return d, fmt.Errorf("data: unknown key %q (node, scenario, scale, seed, db, asOf, enumTypes)", k)
			}
			if err != nil {
				return d, fmt.Errorf("data %s: %v", k, err)
			}
		}
		return d, d.validate()
	}
	return stackData{}, errors.New("a data entry is a string (ps-01=library:scale=5) or a map")
}

// loadStackData creates each data set on its node and waits for it; the outcome of each,
// and an error when one did not end done.
func (c ctl) loadStackData(st Stack, data []stackData, quiet bool) ([]dgJobSnap, error) {
	var out []dgJobSnap
	var failed []string
	for _, d := range data {
		n, err := c.findNode(st, d.Node)
		if err != nil {
			return out, err
		}
		if !quiet {
			fmt.Printf("Loading %s…\n", d)
		}
		body := map[string]any{"scenario": d.Scenario, "database": d.Database, "scale": d.Scale, "seed": d.Seed, "asOf": d.AsOf, "enumTypes": d.EnumTypes}
		if d.Scale == 0 {
			body["scale"] = 1
		}
		var started struct {
			JobID string `json:"jobId"`
		}
		if err := c.do("POST", dgBase(st, n)+"/scenario", body, &started); err != nil {
			return out, fmt.Errorf("%s: %v", d, err)
		}
		var j dgJobSnap
		for {
			if err := c.do("GET", "/api/datagen/jobs/"+url.PathEscape(started.JobID), nil, &j); err != nil {
				return out, err
			}
			if j.Status != "running" {
				break
			}
			time.Sleep(time.Second)
		}
		out = append(out, j)
		checks := ""
		bad := 0
		for _, ck := range j.Checks {
			if !ck.Passed {
				bad++
			}
		}
		if len(j.Checks) > 0 {
			checks = fmt.Sprintf(", %d of %d checks passed", len(j.Checks)-bad, len(j.Checks))
		}
		if !quiet {
			fmt.Printf("  %s: %s rows into %s in %s%s\n", j.Status, fmtInt(j.Inserted), j.Database, fmtJobSecs(j.ElapsedSec), checks)
			if j.Message != "" && j.Status != "done" {
				fmt.Fprintln(os.Stderr, "  "+j.Message)
			}
		}
		if j.Status != "done" {
			failed = append(failed, d.String())
		}
	}
	if len(failed) > 0 {
		return out, fmt.Errorf("data not loaded in full: %s", strings.Join(failed, "; "))
	}
	return out, nil
}
