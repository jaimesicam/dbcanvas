package main

// Database Explorer — the statements behind an answer. A page that reads a server for somebody shows
// what it ran, so that it can be run by hand: the comparisons across members, the schema's picture
// and its comparison, a search, what points at a row, a count.
//
// The handler does nothing for it. dexShown puts a log into the request, the adapters write what they
// send into the log of the request they serve, and its answer gets a "queries" field.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/event"
)

const (
	dexAskedMost = 40   // statements listed: a comparison of rows has one for each range
	dexAskedLong = 8000 // characters of one
)

// dexAskedStmt is one statement: where it can be run again, and its text.
type dexAskedStmt struct {
	ConnectionID string `json:"connectionId,omitempty"` // "" is the connection the page is on
	Database     string `json:"database,omitempty"`
	Text         string `json:"text"`
}

type dexAskedLog struct {
	sync.Mutex
	list []dexAskedStmt
	seen map[string]bool
	more int
}

type (
	dexAskedKey   struct{}
	dexAskedOnKey struct{}
)

// dexAskedOn says which connection the statements of a context go to.
func dexAskedOn(ctx context.Context, connID string) context.Context {
	return context.WithValue(ctx, dexAskedOnKey{}, connID)
}

var dexAskedTag = regexp.MustCompile(`[ \t\n]*/\*\s*dbcanvas-dex[^*]*\*/`)

// dexAskedNote logs a statement, when somebody will be shown it. The same one on another member is not
// listed again.
func dexAskedNote(ctx context.Context, engine, database, text string) {
	l, _ := ctx.Value(dexAskedKey{}).(*dexAskedLog)
	if l == nil {
		return
	}
	text = strings.TrimSpace(dexMaskText(engine, dexAskedTag.ReplaceAllString(text, "")))
	if text == "" {
		return
	}
	on, _ := ctx.Value(dexAskedOnKey{}).(string)
	l.Lock()
	defer l.Unlock()
	if l.seen[database+"\x00"+text] {
		return
	}
	l.seen[database+"\x00"+text] = true
	if len(l.list) >= dexAskedMost {
		l.more++
		return
	}
	l.list = append(l.list, dexAskedStmt{on, database, dexCut(text, dexAskedLong)})
}

// dexAskedValkey logs a command as the console takes it. Signing in is left out.
func dexAskedValkey(ctx context.Context, database string, args []string) {
	if ctx.Value(dexAskedKey{}) == nil || len(args) == 0 {
		return
	}
	switch strings.ToUpper(args[0]) {
	case "AUTH", "HELLO", "SELECT", "READONLY":
		return
	}
	out := make([]string, len(args))
	for i, a := range args {
		if out[i] = a; a == "" || strings.ContainsAny(a, " \t\r\n\"'\\") {
			out[i] = dexParamsQuote(dexValkey, a)
		}
	}
	dexAskedNote(ctx, dexValkey, database, strings.Join(out, " "))
}

// dexAskedMongo logs a command as the driver sends it, as shell text. What the driver adds of its own
// is left out.
func dexAskedMongo(ctx context.Context, e *event.CommandStartedEvent) {
	if ctx.Value(dexAskedKey{}) == nil {
		return
	}
	switch strings.ToLower(e.CommandName) {
	case "hello", "ismaster", "ping", "getmore", "killcursors", "endsessions", "aborttransaction", "committransaction":
		return
	}
	if strings.HasPrefix(strings.ToLower(e.CommandName), "sasl") {
		return
	}
	var cmd bson.D
	if bson.Unmarshal(e.Command, &cmd) != nil {
		return
	}
	kept := bson.D{}
	for _, x := range cmd {
		switch x.Key {
		case "lsid", "txnNumber", "startTransaction", "autocommit", "apiVersion", "comment", "readConcern":
			continue
		}
		if !strings.HasPrefix(x.Key, "$") {
			kept = append(kept, x)
		}
	}
	j, err := bson.MarshalExtJSON(kept, false, false)
	if err != nil {
		return
	}
	dexAskedNote(ctx, dexMongoDB, e.DatabaseName, "db.runCommand("+string(j)+")")
}

// dexShown wraps a handler whose answer is a JSON object, and adds the statements behind it.
func dexShown(h func(*App) http.HandlerFunc) func(*App) http.HandlerFunc {
	return func(a *App) http.HandlerFunc {
		next := h(a)
		return func(w http.ResponseWriter, r *http.Request) {
			l := &dexAskedLog{seen: map[string]bool{}}
			kept := &dexAskedWriter{ResponseWriter: w, status: http.StatusOK}
			next(kept, r.WithContext(context.WithValue(r.Context(), dexAskedKey{}, l)))
			body := bytes.TrimSpace(kept.body.Bytes())
			l.Lock()
			defer l.Unlock()
			if n := len(body); kept.status == http.StatusOK && len(l.list) > 0 && n > 2 && body[0] == '{' && body[n-1] == '}' {
				q, _ := json.Marshal(map[string]any{"queries": l.list, "queriesMore": l.more})
				body = append(append(body[:n-1:n-1], ','), q[1:]...)
				w.Header().Del("Content-Length")
			}
			w.WriteHeader(kept.status)
			w.Write(append(body, '\n'))
		}
	}
}

type dexAskedWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (w *dexAskedWriter) WriteHeader(code int)        { w.status = code }
func (w *dexAskedWriter) Write(b []byte) (int, error) { return w.body.Write(b) }
