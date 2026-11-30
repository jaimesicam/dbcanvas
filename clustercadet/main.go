// Command clustercadet is Cluster Cadet: a Kubernetes learning app played against a cluster
// on a DBCanvas canvas. This server keeps the learner's session and serves the page. It
// never touches the cluster and keeps nothing on disk: DBCanvas polls /api/dbcanvas/sync,
// sends the content packs and the saved progress, runs the labs on the cluster's nodes and
// writes the progress back to its own data folder.
package main

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"clustercadet/internal/engine"
)

//go:embed web/static
var webDist embed.FS

func main() {
	for _, arg := range os.Args[1:] {
		// The image is distroless, so DBCanvas checks readiness by running the binary.
		if arg == "-healthcheck" || arg == "--healthcheck" {
			healthcheck()
			return
		}
	}
	port := envOr("PORT", "8098")
	// Only DBCanvas knows the token, so a browser on the page cannot post lab results.
	token := os.Getenv("CLUSTERCADET_TOKEN")
	e := engine.New()
	go func() {
		for range time.Tick(time.Second) {
			e.Tick()
		}
	}()

	mux := http.NewServeMux()
	static, _ := fs.Sub(webDist, "web/static")
	mux.Handle("GET /", http.FileServer(http.FS(static)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })

	mux.HandleFunc("POST /api/dbcanvas/sync", func(w http.ResponseWriter, r *http.Request) {
		if token != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Cluster-Cadet-Token")), []byte(token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var req engine.SyncRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, e.Sync(req))
	})

	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.Atoi(r.URL.Query().Get("since"))
		w.Header().Set("Cache-Control", "no-store")
		v, changed := e.View(since)
		if !changed {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, http.StatusOK, v)
	})

	mux.HandleFunc("GET /api/catalog", func(w http.ResponseWriter, r *http.Request) {
		raw, hash := e.CatalogJSON()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Catalog-Hash", hash)
		w.Write(raw)
	})

	mux.HandleFunc("POST /api/act", func(w http.ResponseWriter, r *http.Request) {
		var m engine.Move
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&m); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
			return
		}
		out, err := e.Act(m)
		if err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": out})
	})

	log.Printf("clustercadet: listening on :%s", port)
	srv := &http.Server{Addr: ":" + port, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func healthcheck() {
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get("http://127.0.0.1:" + envOr("PORT", "8098") + "/healthz")
	if err != nil || resp.StatusCode != 200 {
		os.Exit(1)
	}
	os.Exit(0)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
