package main

import (
	"net/http"
	"regexp"
	"strings"
)

// apimeta.go — the API describing itself.
//
// Two views over the same slice in api_routes.go. `/api/meta/endpoints` is the one
// the API page renders: grouped, ordered, and carrying the access each endpoint
// needs so the page can say up front what the caller's token will and will not
// reach. `/api/meta/openapi.json` is the same surface as an OpenAPI 3.1 document,
// which costs almost nothing once the table exists and makes the whole thing usable
// from a generated client, Postman or Bruno.
//
// Neither endpoint reveals anything a signed-in account could not discover by
// clicking around the app, but both still require a session: the route list names
// every feature this installation has, and an unauthenticated inventory of that is
// a courtesy to a scanner, not to a user.

// pathParamRe matches a Go 1.22 mux wildcard: {id}, {nid}, {username}.
var pathParamRe = regexp.MustCompile(`\{([a-zA-Z0-9_]+)\}`)

// paramDoc explains the wildcards, once, rather than per route. Every route that
// uses {id} means the same thing by it — except the handful listed in
// paramDocByPrefix, where {id} is a capture or a bundle rather than a stack.
var paramDoc = map[string]string{
	"id":       "The stack's numeric id.",
	"nid":      "The node's id within the stack's design (its `id` on the canvas, not its hostname).",
	"fid":      "The frame's id within the stack's design — a cluster or Kubernetes frame.",
	"eid":      "A line's id within the stack's design (its `id` in the design's edges).",
	"aid":      "A kept pt-stalk archive's numeric id.",
	"kid":      "A cluster added by its kubeconfig: its numeric id.",
	"did":      "A kept pt-k8s-debug-collector cluster-dump's numeric id.",
	"name":     "A collected core's directory name under GDB_MOUNT_ROOT/dbcanvas, as GET /api/gdb/collected lists it.",
	"job":      "A Data Generator job id, as returned when the job was started.",
	"inst":     "An instance name inside an All-in-One node.",
	"no":       "A packet's sequence number within its capture.",
	"src":      "A source's index within a log bundle.",
	"run":      "A Log Summary Run in DBCanvas, as POST …/reproduce/run returned it.",
	"dial":     "A Performance Sim stressor's id (stopapplier, netlat, freeze, …), as the sim's state lists them under dials.",
	"rid":      "A Performance Sim run's id, as GET …/perfsim/runs lists it.",
	"user":     "The database username the certificate was issued for.",
	"username": "The Kubernetes RBAC username.",
	"action":   "What to do to the ClusterSync: pause, resume or finalize (a Linux Client also takes resume-failed).",
	"jid":      "A Sample Client Code job id, as returned when the job was started.",
	"cid":      "A Database Explorer connection id, as returned by GET /api/dbexplorer/connections. It is an opaque token that is re-resolved and re-authorized on every request.",
	"hid":      "A Database Explorer history entry's numeric id.",
	"sid":      "A saved Database Explorer query's numeric id.",
	"snap":     "A saved schema snapshot's id, as GET /api/dbexplorer/snapshots lists it.",
	"ses":      "A Database Explorer session's id, as POST /api/dbexplorer/sessions returned it.",
	"check":    "A check of your own, by its id as GET /api/dbexplorer/checks lists it (own:<name>).",
	"nb":       "A Database Explorer notebook's id, as GET /api/dbexplorer/notebooks lists it.",
	"xid":      "A Database Explorer export's id, as POST /api/dbexplorer/exports returned it.",
	"bid":      "A Scratchboard board's id, chosen by the page (letters, digits, - and _; up to 40).",
}

// paramDocByPrefix overrides paramDoc for route families where a wildcard name is
// reused for something else. Longest matching prefix wins.
var paramDocByPrefix = map[string]map[string]string{
	"/api/users":                {"id": "The account's numeric id.", "sid": "A session's id, as listed by GET /api/users/{id}/sessions."},
	"/api/templates":            {"id": "The template's id — a number, or `builtin:<name>` for one that ships with the app."},
	"/api/dbexplorer/notebooks": {"run": "A Query Runner run's id, as POST /api/dbexplorer/notebooks/runs returned it."},
	"/api/queryrun/runs":        {"id": "The query run's id."},
	"/api/benchmark/runs":       {"id": "The benchmark run's id."},
	"/api/pktinspect/captures":  {"id": "The capture's id."},
	"/api/logsummary/bundles":   {"id": "The log bundle's id."},
	"/api/mongodiag":            {"id": "The workspace's id, as POST /api/mongodiag/open or /upload returned it.", "mid": "A mark's id, as POST /api/mongodiag/{id}/marks returned it."},
	"/api/notifications":        {"id": "The notification's numeric id."},
	"/api/stalksummary/archive": {"aid": "A kept pt-stalk archive's numeric id."},
	"/api/cases":                {"cid": "The case's numeric id.", "iid": "An evidence item's id within the case, as the case lists it."},
	"/api/share/sessions": {"sid": "The shared session's numeric id.", "gid": "A guest's numeric id within the session.",
		"tid": "A shared terminal's id within the session."},
	"/api/opsummary/when":       {"wid": "A condition's numeric id, as GET /api/opsummary/when lists it."},
	"/api/opsummary/runs":       {"rid": "A series of captures: its numeric id, as GET /api/opsummary/runs lists it."},
	"/api/k8sstates/recordings": {"rid": "A kept recording's numeric id, as GET /api/k8sstates/recordings lists it."},
	"/api/share/recordings":     {"rid": "A session recording's numeric id."},
	"/api/gdb/cores": {"core": "A core: its `id` from GET /api/gdb/cores, <stackId>~<nodeId>~<core file name> (or the same with ':'), naming the analysis client's stack and node and the file in its /coredumps; an uploaded core no analysis client mounts yet is upload~<upload id>~<core file> (Analyse takes it).",
		"rid": "A core reader's id (mysql.mdl, any.threads …), as GET /api/gdb/readers lists it."},
	"/api/gdb/uploads":       {"id": "A core upload's id (up-<time>-<hex>), as POST /api/gdb/cores/upload returned it."},
	"/api/gdb/readers":       {"rid": "A core reader's id (mysql.mdl, any.threads …), as GET /api/gdb/readers lists it."},
	"/api/join":              {"token": "The share link's token — the last part of the link the host sent."},
	"/api/kanban/boards":     {"id": "The board's numeric id."},
	"/api/kanban/columns":    {"cid": "The column's numeric id."},
	"/api/kanban/cards":      {"kid": "The card's numeric id."},
	"/api/perfsim/scenarios": {"name": "A built-in Performance Sim scenario's name, as GET /api/perfsim/scenarios lists it."},
	"/api/datagen/scenarios": {"name": "A Data Generator scenario's name (starter, ecommerce, hr, …), as GET /api/datagen/scenarios lists it."},
	"/api/datagen/stacks":    {"db": "A database on the node that a Data Generator scenario created (it carries the _dbcanvas_dataset marker)."},
	"/api/datagen/templates": {"tid": "A saved Data Generator template's id, as GET /api/datagen/templates lists it."},
}

// endpointParam is one path wildcard.
type endpointParam struct {
	Name string `json:"name"`
	Help string `json:"help"`
}

// endpointDoc is one route as the API page sees it.
type endpointDoc struct {
	Method   string          `json:"method"`
	Path     string          `json:"path"`
	Group    string          `json:"group"`
	Summary  string          `json:"summary"`
	Auth     string          `json:"auth"`  // public | user | admin
	Scope    string          `json:"scope"` // read | write | admin — the least a token needs
	Media    string          `json:"media,omitempty"`
	ReadOnly bool            `json:"readOnly,omitempty"`
	Params   []endpointParam `json:"params,omitempty"`
}

// endpointGroup is one heading on the API page.
type endpointGroup struct {
	Name      string        `json:"name"`
	Endpoints []endpointDoc `json:"endpoints"`
}

// describeRoute turns a route into its documented form.
func describeRoute(rt apiRoute) endpointDoc {
	d := endpointDoc{
		Method:   rt.Method,
		Path:     rt.Path,
		Group:    rt.Group,
		Summary:  rt.Summary,
		Auth:     rt.Auth.String(),
		Scope:    routeScope(rt),
		Media:    string(rt.Media),
		ReadOnly: rt.ReadOnly,
	}
	for _, mt := range pathParamRe.FindAllStringSubmatch(rt.Path, -1) {
		d.Params = append(d.Params, endpointParam{Name: mt[1], Help: paramHelp(rt.Path, mt[1])})
	}
	return d
}

// paramHelp resolves a wildcard's explanation, preferring the most specific
// route-family override.
func paramHelp(path, name string) string {
	best := ""
	for prefix, overrides := range paramDocByPrefix {
		if !strings.HasPrefix(path, prefix) || len(prefix) <= len(best) {
			continue
		}
		if _, ok := overrides[name]; ok {
			best = prefix
		}
	}
	if best != "" {
		return paramDocByPrefix[best][name]
	}
	return paramDoc[name]
}

// groupedEndpoints returns every route grouped and ordered for presentation:
// apiGroupOrder first, then any group nobody thought to add to it.
func groupedEndpoints() []endpointGroup {
	byGroup := map[string][]endpointDoc{}
	var seen []string
	for _, rt := range apiRoutes() {
		if _, ok := byGroup[rt.Group]; !ok {
			seen = append(seen, rt.Group)
		}
		byGroup[rt.Group] = append(byGroup[rt.Group], describeRoute(rt))
	}
	ordered := make([]endpointGroup, 0, len(byGroup))
	taken := map[string]bool{}
	for _, name := range apiGroupOrder {
		if eps, ok := byGroup[name]; ok {
			ordered = append(ordered, endpointGroup{Name: name, Endpoints: eps})
			taken[name] = true
		}
	}
	for _, name := range seen {
		if !taken[name] {
			ordered = append(ordered, endpointGroup{Name: name, Endpoints: byGroup[name]})
		}
	}
	return ordered
}

func (a *App) handleAPIEndpoints(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version": appVersion,
		"total":   len(apiRoutes()),
		"groups":  groupedEndpoints(),
	})
}

// ------------------------------------------------------------- OpenAPI

// operationID builds a stable, readable operationId from the method and path:
// GET /api/stacks/{id}/nodes/{nid} -> getStacksByIdNodesByNid.
//
// The wildcards have to be in there. Dropping them reads better in isolation, but
// it collides — GET /api/stacks and GET /api/stacks/{id} both reduce to getStacks,
// and six such pairs exist in this table. A generated client would then have two
// methods of the same name, so TestOpenAPIOperationIDsAreUnique guards it.
func operationID(rt apiRoute) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(rt.Method))
	for _, seg := range strings.Split(strings.TrimPrefix(rt.Path, "/api/"), "/") {
		if seg == "" {
			continue
		}
		if strings.HasPrefix(seg, "{") {
			name := strings.Trim(seg, "{}")
			seg = "by" + strings.ToUpper(name[:1]) + name[1:]
		}
		seg = strings.NewReplacer(".", "", "-", "", "_", "").Replace(seg)
		if seg == "" {
			continue
		}
		b.WriteString(strings.ToUpper(seg[:1]))
		b.WriteString(seg[1:])
	}
	return b.String()
}

// openAPIDocument renders the route table as OpenAPI 3.1.
//
// Request and response bodies stay deliberately untyped. Writing 206 JSON schemas
// by hand would be a second description of the app that could disagree with the
// first, which is exactly what this file exists to avoid; what a generated client
// actually needs from us — the paths, the methods, the parameters, the auth and one
// sentence each — is all here and all true.
func openAPIDocument() map[string]any {
	freeForm := map[string]any{"type": "object", "additionalProperties": true}
	jsonBody := map[string]any{
		"content": map[string]any{"application/json": map[string]any{"schema": freeForm}},
	}

	paths := map[string]any{}
	for _, rt := range apiRoutes() {
		op := map[string]any{
			"tags":        []string{rt.Group},
			"summary":     rt.Summary,
			"operationId": operationID(rt),
			"responses": map[string]any{
				"200": map[string]any{"description": "Success.", "content": jsonBody["content"]},
				"401": map[string]any{"description": "Not signed in, or the token is invalid, expired or revoked."},
				"403": map[string]any{"description": "Signed in, but not permitted — not your stack, not an admin, or the token's scope is too narrow."},
			},
		}
		if rt.Auth == authPublic {
			op["security"] = []any{}
		}
		if rt.ReadOnly {
			op["description"] = rt.Summary + " Changes nothing, so a read-scoped token may call it."
		}
		switch rt.Media {
		case mediaSSE:
			op["responses"].(map[string]any)["200"] = map[string]any{
				"description": "An event stream; each event's data is one JSON notification.",
				"content":     map[string]any{"text/event-stream": map[string]any{"schema": map[string]any{"type": "string"}}},
			}
		case mediaWebSocket:
			op["responses"].(map[string]any)["101"] = map[string]any{"description": "Switching protocols — the connection becomes a WebSocket."}
		case mediaDownload:
			op["responses"].(map[string]any)["200"] = map[string]any{
				"description": "The file, as an attachment.",
				"content":     map[string]any{"application/octet-stream": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}},
			}
		case mediaBinary:
			op["requestBody"] = map[string]any{
				"required": true,
				"content":  map[string]any{"application/octet-stream": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}},
			}
		case mediaMultipart:
			op["requestBody"] = map[string]any{
				"required": true,
				"content": map[string]any{"multipart/form-data": map[string]any{
					"schema": map[string]any{"type": "object", "additionalProperties": true},
				}},
			}
		}
		if rt.Media == mediaJSON && rt.Method != http.MethodGet {
			op["requestBody"] = jsonBody
		}

		var params []any
		for _, mt := range pathParamRe.FindAllStringSubmatch(rt.Path, -1) {
			params = append(params, map[string]any{
				"name":        mt[1],
				"in":          "path",
				"required":    true,
				"description": paramHelp(rt.Path, mt[1]),
				"schema":      map[string]any{"type": "string"},
			})
		}
		if params != nil {
			op["parameters"] = params
		}

		item, ok := paths[rt.Path].(map[string]any)
		if !ok {
			item = map[string]any{}
			paths[rt.Path] = item
		}
		item[strings.ToLower(rt.Method)] = op
	}

	tags := make([]any, 0, len(apiGroupOrder))
	for _, g := range groupedEndpoints() {
		tags = append(tags, map[string]any{"name": g.Name})
	}

	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":   "DBCanvas",
			"version": appVersion,
			"description": "Everything DBCanvas does over HTTP. Authenticate with an API token " +
				"(Settings → API → Tokens) and send it as `Authorization: Bearer dbc_…`. " +
				"A session cookie from the web UI works too.",
		},
		"servers": []any{map[string]any{"url": "/", "description": "This installation."}},
		"tags":    tags,
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"bearerAuth": map[string]any{
					"type":        "http",
					"scheme":      "bearer",
					"description": "A DBCanvas API token, `dbc_` followed by 43 characters.",
				},
			},
		},
		"security": []any{map[string]any{"bearerAuth": []any{}}},
		"paths":    paths,
	}
}

func (a *App) handleAPIOpenAPI(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, openAPIDocument())
}
