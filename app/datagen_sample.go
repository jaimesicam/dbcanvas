package main

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
)

// datagen_sample.go — a sample schema for a node that has nothing to fill yet.
//
// The Data Generator fills an existing table; it does not design one. A freshly deployed
// server has no database of its own (MySQL lists none, PostgreSQL only "postgres", MongoDB
// none), so step 2 had nothing to offer. This creates one small, related pair to start from:
// dbcanvas_sample with customers and orders (orders.customer_id references customers, so the
// generator's foreign-key handling has something to follow). Every statement is
// IF NOT EXISTS or checked first: running it again changes nothing, and it never drops or
// alters what is already there.

const sampleDB = "dbcanvas_sample"

// sampleTables is the SQL that creates the sample tables, for an engine ("mysql" or
// "postgres"). Both tables have a primary key, which PXC's strict mode requires.
func sampleTables(engine string) string {
	if engine == "mysql" {
		return `CREATE DATABASE IF NOT EXISTS ` + sampleDB + `;
USE ` + sampleDB + `;
CREATE TABLE IF NOT EXISTS customers (
  id INT AUTO_INCREMENT PRIMARY KEY,
  name VARCHAR(100) NOT NULL,
  email VARCHAR(255) NOT NULL,
  city VARCHAR(100),
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
) ENGINE=InnoDB;
CREATE TABLE IF NOT EXISTS orders (
  id INT AUTO_INCREMENT PRIMARY KEY,
  customer_id INT NOT NULL,
  amount DECIMAL(10,2) NOT NULL,
  status VARCHAR(20) NOT NULL,
  ordered_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  CONSTRAINT fk_orders_customer FOREIGN KEY (customer_id) REFERENCES customers(id)
) ENGINE=InnoDB;
`
	}
	return `CREATE TABLE IF NOT EXISTS customers (
  id SERIAL PRIMARY KEY,
  name VARCHAR(100) NOT NULL,
  email VARCHAR(255) NOT NULL,
  city VARCHAR(100),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS orders (
  id SERIAL PRIMARY KEY,
  customer_id INT NOT NULL REFERENCES customers(id),
  amount NUMERIC(10,2) NOT NULL,
  status VARCHAR(20) NOT NULL,
  ordered_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
`
}

// createSampleSchema creates dbcanvas_sample on the node, whichever engine it runs.
func (a *App) createSampleSchema(ctx context.Context, c dbConn) error {
	switch c.Engine {
	case "mongodb":
		client, closer, err := a.mongoClientFor(ctx, c)
		if err != nil {
			return err
		}
		defer closer()
		db := client.Database(sampleDB)
		have, err := db.ListCollectionNames(ctx, bson.M{})
		if err != nil {
			return err
		}
		for _, coll := range []string{"customers", "orders"} {
			if slices.Contains(have, coll) {
				continue
			}
			if err := db.CreateCollection(ctx, coll); err != nil {
				return err
			}
		}
		return nil
	case "mysql":
		// The script makes and selects its own database; "mysql" is one that always exists to start in.
		return a.execSQL(ctx, c, "mysql", sampleTables("mysql"))
	default:
		// PostgreSQL has no CREATE DATABASE IF NOT EXISTS, and CREATE DATABASE cannot run in a
		// transaction block, so the check and the create are separate statements.
		var have []string
		if err := a.queryJSON(ctx, c, "postgres",
			`SELECT COALESCE(json_agg(datname),'[]') FROM pg_database WHERE datname=`+sqlLit(sampleDB), &have); err != nil {
			return err
		}
		if len(have) == 0 {
			if err := a.execSQL(ctx, c, "postgres", "CREATE DATABASE "+sampleDB+";"); err != nil && !strings.Contains(err.Error(), "already exists") {
				return err
			}
		}
		return a.execSQL(ctx, c, sampleDB, sampleTables("postgres"))
	}
}

// handleDataGenSampleSchema creates the sample schema and says where it is.
func (a *App) handleDataGenSampleSchema(w http.ResponseWriter, r *http.Request) {
	c, ok := a.loadDGNode(w, r)
	if !ok {
		return
	}
	if err := a.createSampleSchema(r.Context(), c); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"database": sampleDB, "tables": []string{"customers", "orders"}})
}
