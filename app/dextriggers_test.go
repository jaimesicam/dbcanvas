package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDexTriggerNoteLive(t *testing.T) {
	for engine, make := range map[string][]string{
		dexMySQL: {"CREATE TRIGGER close1_ins AFTER INSERT ON close1_t FOR EACH ROW SET @close1 = NEW.id", "CREATE TRIGGER close1_upd AFTER UPDATE ON close1_t FOR EACH ROW SET @close1 = NEW.id"},
		dexPostgres: {"CREATE FUNCTION close1_f() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$",
			"CREATE TRIGGER close1_ins AFTER INSERT ON close1_t FOR EACH ROW EXECUTE FUNCTION close1_f()", "CREATE TRIGGER close1_upd AFTER UPDATE ON close1_t FOR EACH ROW EXECUTE FUNCTION close1_f()"},
	} {
		t.Run(engine, func(t *testing.T) {
			a, tg := dexLive(t, engine)
			ctx := context.Background()
			db := dexObsDB(t, engine)
			drop := "DROP DATABASE IF EXISTS close1_trg"
			_, _ = db.Exec(drop)
			if _, err := db.Exec("CREATE DATABASE close1_trg"); err != nil {
				t.Fatal(err)
			}
			if engine == dexPostgres {
				drop += " WITH (FORCE)"
			}
			t.Cleanup(func() { _, _ = db.Exec(drop) })
			ad, err := a.dexOpen(ctx, tg)
			if err != nil {
				t.Fatal(err)
			}
			defer ad.Close()
			for _, q := range append([]string{"CREATE TABLE close1_t (id int primary key, a int)", "CREATE TABLE close1_plain (id int primary key)", "INSERT INTO close1_t VALUES (1, 1)"}, make...) {
				if r, err := ad.Query(ctx, dexQueryRequest{SQL: q, Database: "close1_trg"}); err != nil || r.Error != nil {
					t.Fatal(q, err, r.Error)
				}
			}
			upsert := "INSERT INTO close1_t VALUES (1, 2) ON DUPLICATE KEY UPDATE a = 2"
			if engine == dexPostgres {
				upsert = "INSERT INTO close1_t VALUES (1, 2) ON CONFLICT (id) DO UPDATE SET a = 2"
			}
			for stmt, want := range map[string]string{
				"UPDATE close1_t SET a = 3 WHERE id = 1": "close1_t has the trigger close1_upd: what it does outside the database is not undone.",
				"INSERT INTO close1_t VALUES (2, 2)":     "close1_t has the trigger close1_ins: what it does outside the database is not undone.",
				upsert:                                   "close1_t has the triggers close1_ins and close1_upd: what they do outside the database is not undone.",
				"DELETE FROM close1_t WHERE id = 1":      "",
				"INSERT INTO close1_plain VALUES (1)":    "",
			} {
				if got := dexTriggerNote(ctx, ad, engine, "close1_trg", stmt); got != want {
					t.Errorf("%s: %q", stmt, got)
				}
			}
			// The page asks both ways.
			ses := dexLiveSession(t, a, tg, "close1_trg")
			body := `{"sessionId": "` + ses.ID + `", "database": "close1_trg", "sql": "INSERT INTO close1_t VALUES (2, 2)"}`
			w := httptest.NewRecorder()
			a.handleDexTouch(w, dexSigned("POST", "/", body))
			if !strings.Contains(w.Body.String(), "close1_ins") {
				t.Error("touch:", w.Body)
			}
			body = `{"sessionId": "` + ses.ID + `", "database": "close1_trg", "sql": "UPDATE close1_t SET a = 4"}`
			w = httptest.NewRecorder()
			a.handleDexPlanMeasure(w, dexSigned("POST", "/", body))
			if engine == dexPostgres && !strings.Contains(w.Body.String(), "close1_upd") { // MySQL measures the SELECT, and asks nothing
				t.Error("measure:", w.Body)
			}
		})
	}
}
