package main

import "strings"

const dexNeedsPGSS = "relation \"pg_stat_statements\" does not exist"

// dexPGNoExtension says why a check on pg_stat_statements has no answer: the extension is not in
// this database, or the server was not started with it.
func dexPGNoExtension(e *dexError) string {
	switch {
	case e == nil:
	case strings.Contains(e.Message, dexNeedsPGSS):
		return "pg_stat_statements is not in this database. CREATE EXTENSION pg_stat_statements adds it; the server also has to load it (shared_preload_libraries)."
	case strings.Contains(e.Message, "must be loaded via"):
		return "pg_stat_statements is in this database but the server does not load it: it has to be in shared_preload_libraries, and that needs a restart."
	}
	return ""
}
