package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// What the optimizer knew: for each table of a statement, how many rows it thinks there are, when
// its statistics were gathered and what changed since, how selective each index is, which of them
// it could have used, and the histograms.

type dexKnewIndex struct {
	Name      string   `json:"name"`
	Columns   []string `json:"columns"`
	Distinct  []int64  `json:"distinct,omitempty"` // of the first column, of the first two, ...
	Unique    bool     `json:"unique,omitempty"`
	Candidate bool     `json:"candidate,omitempty"` // the optimizer weighed it for this statement
	Chosen    bool     `json:"chosen,omitempty"`
}

type dexKnewColumn struct {
	Name     string  `json:"name"`
	Distinct float64 `json:"distinct"` // PostgreSQL: negative is a share of the rows
	NullPct  float64 `json:"nullPct"`
	Hist     bool    `json:"histogram"`
	HistType string  `json:"histType,omitempty"`
	Buckets  int64   `json:"buckets,omitempty"`
	Common   int64   `json:"common,omitempty"` // PostgreSQL: values listed with their own share
	Sampled  float64 `json:"sampledPct,omitempty"`
	Gathered string  `json:"gathered,omitempty"`
}

type dexKnewTable struct {
	Schema   string          `json:"schema,omitempty"`
	Table    string          `json:"table"`
	Rows     int64           `json:"rows"`
	Known    bool            `json:"known"`
	Gathered string          `json:"gathered,omitempty"`
	AgeS     *int64          `json:"ageS,omitempty"`    // how long ago that was, by the server's clock
	Changed  int64           `json:"changed,omitempty"` // rows changed since, where the server counts them
	Indexes  []dexKnewIndex  `json:"indexes,omitempty"`
	Columns  []dexKnewColumn `json:"columns,omitempty"`
	Extended []string        `json:"extended,omitempty"` // PostgreSQL: CREATE STATISTICS objects
	Note     string          `json:"note,omitempty"`
}

func dexAge(v any) *int64 {
	if n, ok := dexInt(v); ok && v != nil {
		return &n
	}
	return nil
}

func (k *dexKnewTable) say(s string) {
	if k.Note != "" {
		k.Note += " "
	}
	k.Note += s
}

func (k *dexKnewTable) prefix(index string, arity int, distinct int64) {
	for i := range k.Indexes {
		ix := &k.Indexes[i]
		// A secondary index also has the primary key's columns appended: not asked about.
		if ix.Name == index && arity == len(ix.Distinct)+1 && arity <= len(ix.Columns) {
			ix.Distinct = append(ix.Distinct, distinct)
		}
	}
}

func (c *dexMConn) knewMySQL(ctx context.Context, t dexTableRef, k *dexKnewTable, maria bool) {
	db, name := dexQuoteLiteral(dexMySQL, t.Schema), dexQuoteLiteral(dexMySQL, t.Name)
	where := " WHERE database_name = " + db + " AND table_name = " + name
	if r := c.one(ctx, "SELECT n_rows, CAST(last_update AS CHAR), TIMESTAMPDIFF(SECOND, last_update, NOW()) FROM mysql.innodb_table_stats"+where); r != nil {
		k.Rows, k.Known, k.Gathered, k.AgeS = dexIntOr(r[0]), true, dexStr(r[1]), dexAge(r[2])
		if set, err := c.q(ctx, "SELECT index_name, stat_name, stat_value FROM mysql.innodb_index_stats"+where+" AND stat_name LIKE 'n\\_diff\\_pfx%' ORDER BY index_name, stat_name"); err == nil {
			for _, r := range set.Rows {
				k.prefix(dexStr(r[0]), int(dexIntText(strings.TrimPrefix(dexStr(r[1]), "n_diff_pfx"))), dexIntOr(r[2]))
			}
		}
	} else if set, err := c.q(ctx, "SELECT INDEX_NAME, SEQ_IN_INDEX, CARDINALITY FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = "+db+" AND TABLE_NAME = "+name+" ORDER BY INDEX_NAME, SEQ_IN_INDEX"); err == nil {
		// Another engine's table, or an account that cannot read mysql.innodb_table_stats.
		for _, r := range set.Rows {
			if r[2] != nil {
				k.prefix(dexStr(r[0]), int(dexIntOr(r[1])), dexIntOr(r[2]))
			}
		}
		k.say("When the statistics were gathered is not known: InnoDB keeps no stored ones for this table, or this account cannot read them.")
	}
	view := "INNODB_TABLESTATS"
	if maria {
		view = "INNODB_SYS_TABLESTATS"
	}
	if r := c.one(ctx, "SELECT MODIFIED_COUNTER FROM information_schema."+view+" WHERE NAME = "+dexQuoteLiteral(dexMySQL, t.Schema+"/"+t.Name)); r != nil {
		k.Changed = dexIntOr(r[0])
	}
	if maria {
		c.knewMaria(ctx, db, name, k)
		return
	}
	set, err := c.q(ctx, `SELECT COLUMN_NAME, HISTOGRAM->>'$."histogram-type"', JSON_LENGTH(HISTOGRAM, '$.buckets'), HISTOGRAM->>'$."sampling-rate"', HISTOGRAM->>'$."null-values"', LEFT(HISTOGRAM->>'$."last-updated"', 19) FROM information_schema.COLUMN_STATISTICS WHERE SCHEMA_NAME = `+db+" AND TABLE_NAME = "+name)
	if err != nil {
		k.say("Histograms are there from MySQL 8.0.")
		return
	}
	for _, r := range set.Rows {
		k.Columns = append(k.Columns, dexKnewColumn{Name: dexStr(r[0]), Hist: true, HistType: dexStr(r[1]), Buckets: dexIntOr(r[2]),
			Sampled: 100 * dexFloatOr(r[3]), NullPct: 100 * dexFloatOr(r[4]), Gathered: dexStr(r[5])})
	}
	if len(set.Rows) == 0 {
		k.say("No column has a histogram. One is made with ANALYZE TABLE " + t.Name + " UPDATE HISTOGRAM ON a_column.")
	}
}

// knewMaria reads MariaDB's own statistics tables, which hold the histograms, and says whether the
// optimizer looks at them.
func (c *dexMConn) knewMaria(ctx context.Context, db, name string, k *dexKnewTable) {
	where := " WHERE db_name = " + db + " AND table_name = " + name
	use := ""
	if r := c.one(ctx, "SELECT @@SESSION.use_stat_tables"); r != nil {
		use = strings.ToUpper(dexStr(r[0]))
	}
	rows := float64(k.Rows)
	if r := c.one(ctx, "SELECT cardinality FROM mysql.table_stats"+where); r != nil {
		if n := dexIntOr(r[0]); n > 0 {
			rows = float64(n)
			if strings.HasPrefix(use, "PREFERABLY") || !k.Known {
				k.Rows, k.Known = n, true
			}
		}
	}
	set, err := c.q(ctx, "SELECT column_name, avg_frequency, nulls_ratio, hist_size, hist_type FROM mysql.column_stats"+where+" ORDER BY column_name")
	if err != nil {
		k.say("MariaDB's statistics tables could not be read by this account, so histograms are not known.")
		return
	}
	for _, r := range set.Rows {
		x := dexKnewColumn{Name: dexStr(r[0]), NullPct: 100 * dexFloatOr(r[2]), Buckets: dexIntOr(r[3]), HistType: dexStr(r[4])}
		x.Hist = x.Buckets > 0
		if f := dexFloatOr(r[1]); f > 0 {
			x.Distinct = rows / f
		}
		k.Columns = append(k.Columns, x)
	}
	switch {
	case len(set.Rows) == 0:
		k.say("MariaDB has no statistics of its own for this table, so there are no histograms. They are gathered with ANALYZE TABLE " + k.Table + " PERSISTENT FOR ALL.")
	case use == "NEVER":
		k.say("MariaDB has statistics of its own for this table, and use_stat_tables is never, so the optimizer does not look at them.")
	}
}

func dexFloatOr(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	var f float64
	_ = json.Unmarshal([]byte(dexStr(v)), &f)
	return f
}

func (c *dexMConn) knewPG(ctx context.Context, t dexTableRef, k *dexKnewTable, used map[string]bool) {
	lit := dexQuoteLiteral(dexPostgres, dexQualified(dexPostgres, t))
	r := c.one(ctx, "SELECT c.reltuples::bigint, greatest(s.last_analyze, s.last_autoanalyze)::timestamp(0)::text, s.n_mod_since_analyze, extract(epoch FROM now() - greatest(s.last_analyze, s.last_autoanalyze))::bigint FROM pg_class c LEFT JOIN pg_stat_all_tables s ON s.relid = c.oid WHERE c.oid = to_regclass("+lit+")")
	if r != nil {
		n := dexIntOr(r[0])
		k.Known, k.Rows, k.Gathered, k.Changed, k.AgeS = n >= 0, dexMax(0, n), dexStr(r[1]), dexIntOr(r[2]), dexAge(r[3])
	}
	if k.Gathered == "" {
		k.say("Statistics were never gathered for this table, so the planner guesses.")
	}
	set, err := c.q(ctx, "SELECT attname::text, n_distinct::float8, (null_frac*100)::float8, coalesce(array_length(histogram_bounds::text::text[], 1) - 1, 0), coalesce(array_length(most_common_freqs, 1), 0) FROM pg_stats WHERE schemaname = "+
		dexQuoteLiteral(dexPostgres, t.Schema)+" AND tablename = "+dexQuoteLiteral(dexPostgres, t.Name)+" ORDER BY attname")
	if err != nil {
		return
	}
	distinct := map[string]int64{}
	for _, r := range set.Rows {
		name, d := dexStr(r[0]), dexFloatOr(r[1])
		n := d
		if d < 0 {
			n = -d * float64(k.Rows)
		}
		distinct[name] = int64(n)
		if used[strings.ToLower(name)] {
			x := dexKnewColumn{Name: name, Distinct: d, NullPct: dexFloatOr(r[2]), Buckets: dexIntOr(r[3]), Common: dexIntOr(r[4])}
			x.Hist = x.Buckets > 0 || x.Common > 0
			k.Columns = append(k.Columns, x)
		}
	}
	// PostgreSQL keeps no count of distinct values for an index: its first column's is the one the
	// planner starts from.
	for i := range k.Indexes {
		ix := &k.Indexes[i]
		if len(ix.Columns) == 0 {
			continue
		}
		if ix.Unique && len(ix.Columns) == 1 {
			ix.Distinct = []int64{k.Rows}
		} else if n := distinct[dexBare(ix.Columns[0])]; n > 0 {
			ix.Distinct = []int64{n}
		}
		ix.Candidate = ix.Candidate || used[strings.ToLower(dexBare(ix.Columns[0]))]
	}
	if set, err := c.q(ctx, "SELECT pg_get_statisticsobjdef(oid) FROM pg_statistic_ext WHERE stxrelid = to_regclass("+lit+") ORDER BY stxname"); err == nil {
		for _, r := range set.Rows {
			k.Extended = append(k.Extended, dexStr(r[0]))
		}
	}
}

// refreshMore are the statements that gather again what a plain ANALYZE TABLE leaves as it is:
// the histograms a table has in MySQL, and MariaDB's own statistics. None are made that were not
// there, since that would change plans in a way nobody asked for.
func (c *dexMConn) refreshMore(ctx context.Context, t dexTableRef) []string {
	if c.t.Conn.Engine != dexMySQL {
		return nil
	}
	db, name, at := dexQuoteLiteral(dexMySQL, t.Schema), dexQuoteLiteral(dexMySQL, t.Name), dexQualified(dexMySQL, t)
	if c.myVersion(ctx).Maria {
		if c.one(ctx, "SELECT 1 FROM mysql.table_stats WHERE db_name = "+db+" AND table_name = "+name) == nil {
			return nil
		}
		return []string{"ANALYZE TABLE " + at + " PERSISTENT FOR ALL"}
	}
	var out []string
	set, err := c.q(ctx, `SELECT COLUMN_NAME, HISTOGRAM->>'$."number-of-buckets-specified"' FROM information_schema.COLUMN_STATISTICS WHERE SCHEMA_NAME = `+db+" AND TABLE_NAME = "+name)
	if err != nil {
		return nil
	}
	for _, r := range set.Rows {
		n := dexIntOr(r[1])
		if n <= 0 {
			n = 100
		}
		out = append(out, fmt.Sprintf("ANALYZE TABLE %s UPDATE HISTOGRAM ON %s WITH %d BUCKETS", at, dexQuoteIdent(dexMySQL, dexStr(r[0])), n))
	}
	return out
}

// dexWeighed marks the indexes a plan names: in MySQL's tabular EXPLAIN those the optimizer could
// use and the one it took, in PostgreSQL's JSON plan the one it took.
func dexWeighed(engine string, set dexResultSet, refs []dexTableRef, tables []dexKnewTable) {
	mark := func(table, list string, chosen bool) {
		for i := range tables {
			if table != "" && !strings.EqualFold(refs[i].Name, table) && !strings.EqualFold(refs[i].Alias, table) {
				continue
			}
			for _, name := range strings.Split(list, ",") {
				for j := range tables[i].Indexes {
					if ix := &tables[i].Indexes[j]; ix.Name == strings.TrimSpace(name) {
						ix.Candidate, ix.Chosen = true, ix.Chosen || chosen
					}
				}
			}
		}
	}
	if engine == dexPostgres {
		var p []struct{ Plan dexPGPlanNode }
		if len(set.Rows) == 0 || json.Unmarshal([]byte(planCell(set)), &p) != nil || len(p) == 0 {
			return
		}
		var walk func(n dexPGPlanNode)
		walk = func(n dexPGPlanNode) {
			mark("", n.Index, true)
			for _, k := range n.Plans {
				walk(k)
			}
		}
		walk(p[0].Plan)
		return
	}
	at := map[string]int{}
	for i, c := range set.Columns {
		at[strings.ToLower(c.Name)] = i
	}
	t, ok1 := at["table"]
	p, ok2 := at["possible_keys"]
	key, ok3 := at["key"]
	if !ok1 || !ok2 || !ok3 {
		return
	}
	for _, r := range set.Rows {
		mark(dexStr(r[t]), dexStr(r[p]), false)
		mark(dexStr(r[t]), dexStr(r[key]), true)
	}
}
