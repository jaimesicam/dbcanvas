package main

import (
	"context"
	"fmt"
	"strings"
)

// datagen_bulk.go — large fills go in with the engines' bulk paths (F8): COPY … FROM STDIN on
// PostgreSQL, and LOAD DATA INFILE on MySQL from a file written into the server's
// secure_file_priv folder. A batch whose values include an expression (a PostGIS call, an
// array, DEFAULT) goes in with INSERT instead (datagen_lit.go reads the literals).

const (
	dgBulkMin   = 50000 // rows from which "auto" uses the bulk path
	dgBulkBatch = 20000 // rows per COPY or LOAD DATA
)

// bulkLoad says whether a fill uses COPY or LOAD DATA: "on" always, "off" never, and by
// default ("auto") for a row count of dgBulkMin or more without a rate limit.
func (cfg dgGenConfig) bulkLoad(engine string) bool {
	if engine != "postgres" && engine != "mysql" || cfg.RateLimit > 0 {
		return false
	}
	switch cfg.Bulk {
	case "off":
		return false
	case "on":
		return true
	}
	return cfg.Mode == "" && cfg.Rows >= dgBulkMin
}

// mysqlFileDir is the folder LOAD DATA INFILE may read (secure_file_priv); ok is false when
// the server allows none.
func (a *App) mysqlFileDir(ctx context.Context, c dbConn, db string) (string, bool) {
	var v []*string
	if err := a.queryJSON(ctx, c, db, "SELECT JSON_ARRAY(@@secure_file_priv)", &v); err != nil || len(v) != 1 || v[0] == nil {
		return "", false
	}
	dir := strings.TrimSuffix(*v[0], "/")
	if dir == "" {
		dir = "/tmp"
	}
	return dir, true
}

// bulkInsert loads rows of literals with COPY or LOAD DATA. used is false when a value has
// no plain form; then nothing was sent and the caller inserts them.
func (a *App) bulkInsert(ctx context.Context, c dbConn, db string, p *dgPlan, rows [][]string, fileDir, tag string) (bool, error) {
	data, ok := csvRows(c.Engine, rows)
	if !ok {
		return false, nil
	}
	cols := make([]string, len(p.gens))
	for i, g := range p.gens {
		cols[i] = qIdent(c.Engine, g.col.Name)
	}
	if c.Engine == "postgres" {
		script := "COPY " + qIdent(c.Engine, p.meta.Schema) + "." + qIdent(c.Engine, p.meta.Table) + " (" + strings.Join(cols, ",") + ") FROM STDIN WITH (FORMAT csv);\n" + data + "\\.\n"
		return true, a.execSQL(ctx, c, db, script)
	}
	path := fileDir + "/dbcanvas-" + tag + ".csv"
	res, err := c.engine().ExecInput(ctx, c.ContainerID, "", []string{"sh", "-c", `cat > "$1" && chmod 644 "$1"`, "sh", path}, nil, []byte(data))
	if err != nil {
		return true, err
	}
	if res.Code != 0 {
		return true, fmt.Errorf("writing %s for LOAD DATA: %s", path, strings.TrimSpace(res.Stderr))
	}
	defer c.engine().ExecInput(context.Background(), c.ContainerID, "", []string{"rm", "-f", path}, nil, nil)
	stmt := "LOAD DATA INFILE " + sqlLitFor("mysql", path) + " INTO TABLE " + qIdent(c.Engine, p.meta.Table) +
		" CHARACTER SET utf8mb4 FIELDS TERMINATED BY ',' OPTIONALLY ENCLOSED BY '\"' ESCAPED BY '' LINES TERMINATED BY '\\n' (" + strings.Join(cols, ",") + ");"
	return true, a.execSQL(ctx, c, db, stmt)
}
