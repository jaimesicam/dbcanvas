package main

// The built-in checks, read from dexchecks/<engine>.yaml. The files say everything about a check
// but how a few of them read: one that takes several statements (a sample of keys, every
// collection) names its reader here.

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"sigs.k8s.io/yaml"
)

//go:embed dexchecks/*.yaml
var dexCheckFiles embed.FS

type dexBuiltinCheck struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Category   string `json:"category"`
	Answers    string `json:"answers"`
	Galera     bool   `json:"galera"`
	Database   string `json:"database"`
	Statements []struct {
		Flavor   string   `json:"flavor"`
		From     string   `json:"from"`
		Before   string   `json:"before"`
		Text     string   `json:"text"`
		Verified []string `json:"verified"`
	} `json:"statements"`
	Needs    string            `json:"needs"`
	Refusals []dexCheckRefusal `json:"refusals"`
	Shape    string            `json:"shape"`
	Path     string            `json:"path"`
	Read     string            `json:"read"`
	Fields   []string          `json:"fields"`
	Columns  []dexCheckCol     `json:"columns"`
	Look     []dexCheckLook    `json:"look"`
	Note     *struct {
		Heading string `json:"heading"`
		Why     string `json:"why"`
		Fix     string `json:"fix"`
		Beside  string `json:"beside"`
	} `json:"note"`
}

var dexCheckReaders = map[string]func(context.Context, dexAdapter, string) (dexResultSet, error){
	"mongo-oplog": dexMongoOplog, "mongo-collections": dexMongoCollections, "mongo-index-use": dexMongoIndexUse,
	"mongo-large-documents": dexMongoLargeDocs, "valkey-prefixes": dexValkeyPrefixes, "valkey-big-keys": dexValkeyBigKeys,
	"valkey-no-expiry": dexValkeyNoExpiry, "valkey-largest-by-prefix": dexVKLargest, "mongo-no-index": dexMongoNoIndex,
	"mysql-joined-collations": dexMySQLJoinedCollations, "config-file": dexConfigFileCheck,
}

func dexParseBuiltinChecks(engine string, b []byte) ([]dexCheck, error) {
	var in []dexBuiltinCheck
	if err := yaml.UnmarshalStrict(b, &in); err != nil {
		return nil, err
	}
	out := make([]dexCheck, 0, len(in))
	for _, x := range in {
		c := dexCheck{ID: x.ID, Engine: engine, Category: x.Category, Title: x.Title, Answers: x.Answers, Galera: x.Galera, Needs: x.Needs,
			DB: x.Database, Cols: x.Columns, Look: x.Look, Shape: x.Shape, Path: x.Path, Fields: x.Fields, Refusals: x.Refusals}
		for _, s := range x.Statements {
			c.Stmts = append(c.Stmts, dexCheckStmt{Flavor: s.Flavor, Min: s.From, Max: s.Before, Text: s.Text, Verified: s.Verified})
		}
		if x.Read != "" {
			if c.Run = dexCheckReaders[x.Read]; c.Run == nil {
				return nil, fmt.Errorf("%s: no reader is called %s", x.ID, x.Read)
			}
		}
		if n := x.Note; n != nil {
			c.Group, c.Why, c.FixNote = n.Heading, n.Why, n.Beside
			fix := n.Fix
			c.Fix = func(r dexCheckRow) string { return dexFixText(engine, fix, r) }
		}
		out = append(out, c)
	}
	return out, nil
}

// dexCheckCatalog is every built-in check. The files are in the binary, so one that cannot be read
// is a mistake in the build, which the tests find.
var dexCheckCatalog = sync.OnceValue(func() []dexCheck {
	var out []dexCheck
	for _, engine := range []string{dexMySQL, dexPostgres, dexMongoDB, dexValkey} {
		b, err := dexCheckFiles.ReadFile("dexchecks/" + engine + ".yaml")
		if err == nil {
			var list []dexCheck
			if list, err = dexParseBuiltinChecks(engine, b); err == nil {
				out = append(out, list...)
				continue
			}
		}
		panic("dexchecks/" + engine + ".yaml: " + err.Error())
	}
	return slices.Clip(out) // so that adding a person's own checks to it copies
})

var dexFixRe = regexp.MustCompile(`\{(?:(?:id|json|arg|bigint):)?[a-z_]+\}`)

// dexFixText fills a fix from a row, each value quoted for where it goes.
func dexFixText(engine, text string, r dexCheckRow) string {
	return dexFixRe.ReplaceAllStringFunc(text, func(m string) string {
		how, col, ok := strings.Cut(m[1:len(m)-1], ":")
		if !ok {
			how, col = "", how
		}
		v, ok := r[col]
		if !ok {
			return m
		}
		switch how {
		case "id":
			return dexQuoteIdent(engine, v)
		case "json":
			b, _ := json.Marshal(v)
			return string(b)
		case "arg":
			return dexValkeyArg(v)
		case "bigint": // the widest type of the same sign
			if strings.Contains(v, "unsigned") {
				return "BIGINT UNSIGNED"
			}
			return "BIGINT"
		}
		return v
	})
}
