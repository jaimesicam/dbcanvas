package main

// What a rollback does not take back: a trigger that wrote a file, called a function that sends
// something, or reached another server did so for good. The question before a write is measured or
// tried says it, and only for a table whose triggers the write would fire.

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// dexTriggerEvents are the kinds of trigger a write fires.
func dexTriggerEvents(engine, stmt, verb string) []string {
	up := strings.ToUpper(dexBlank(engine, stmt))
	switch verb {
	case "REPLACE":
		return []string{"INSERT", "DELETE"}
	case "INSERT":
		if dexTriggerUpsert.MatchString(up) {
			return []string{"INSERT", "UPDATE"}
		}
	case "MERGE":
		return []string{"INSERT", "UPDATE", "DELETE"}
	}
	return []string{verb}
}

var dexTriggerUpsert = regexp.MustCompile(`ON\s+(DUPLICATE\s+KEY|CONFLICT[^;]*DO)\s+UPDATE`)

// dexTriggerNote is the sentence for a write's question, "" when no trigger would fire or none can
// be seen (MySQL shows an account only the triggers it has the TRIGGER privilege for).
func dexTriggerNote(ctx context.Context, ad dexAdapter, engine, database, stmt string) string {
	w, ok := dexReadWrite(engine, stmt)
	if verb := dexVerbOf(stmt); verb == "MERGE" {
		refs := dexTablesOf(engine, stmt)
		if ok = len(refs) > 0; ok {
			w = dexWrite{Verb: verb, Schema: refs[0].Schema, Name: refs[0].Name}
		}
	}
	if !ok || w.Name == "" {
		return ""
	}
	events := dexTriggerEvents(engine, stmt, w.Verb)
	q := ""
	switch engine {
	case dexMySQL:
		schema := "DATABASE()"
		if w.Schema != "" {
			schema = dexQuoteLiteral(engine, w.Schema)
		}
		q = "SELECT TRIGGER_NAME FROM information_schema.TRIGGERS WHERE EVENT_OBJECT_SCHEMA = " + schema + " AND EVENT_OBJECT_TABLE = " + dexQuoteLiteral(engine, w.Name) +
			" AND EVENT_MANIPULATION IN ('" + strings.Join(events, "', '") + "') ORDER BY 1"
	case dexPostgres:
		name := dexQuoteIdent(engine, w.Name)
		if w.Schema != "" {
			name = dexQuoteIdent(engine, w.Schema) + "." + name
		}
		bits := 0
		for _, e := range events {
			bits |= map[string]int{"INSERT": 4, "DELETE": 8, "UPDATE": 16}[e]
		}
		// Triggers of the server's own (foreign keys) stay inside the database.
		q = fmt.Sprintf("SELECT tgname FROM pg_trigger WHERE tgrelid = to_regclass(%s) AND NOT tgisinternal AND tgenabled <> 'D' AND tgtype & %d <> 0 ORDER BY 1", dexQuoteLiteral(engine, name), bits)
	default:
		return ""
	}
	res, err := ad.Query(ctx, dexQueryRequest{SQL: q, Database: database, Limit: 50, Tag: dexMeasureTag})
	if err != nil || res.Error != nil || len(res.Sets) == 0 {
		return ""
	}
	var names []string
	for _, r := range res.Sets[0].Rows {
		names = append(names, dexStr(r[0]))
	}
	switch n := len(names); {
	case n == 0:
		return ""
	case n == 1:
		return fmt.Sprintf("%s has the trigger %s: what it does outside the database is not undone.", w.Name, names[0])
	case n > 3:
		return fmt.Sprintf("%s has %d triggers that run (%s and more): what they do outside the database is not undone.", w.Name, n, strings.Join(names[:3], ", "))
	default:
		return fmt.Sprintf("%s has the triggers %s: what they do outside the database is not undone.", w.Name, strings.Join(names, " and "))
	}
}
