package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCoreCaseUploadsAndAdd(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DB_PATH", dir+"/x.db")
	app, u := caseTestApp(t)

	id := coreID{StackID: 3, NodeID: "coreclient-x", Core: "core.mysqld.42"}
	since := 12.5
	envs := []*coreEnvelope{{Reader: "mysql.mdl", OK: true, Sections: []json.RawMessage{
		json.RawMessage(`{"kind":"table","title":"Metadata locks","columns":[{"key":"id","label":"Session"},{"key":"obj","label":"Object"}],"rows":[{"id":7,"obj":{"value":"db.t","state":"read"}},{"id":9,"obj":{"value":null,"state":"absent"}}]}`),
		json.RawMessage(`{"kind":"kv","title":"Replication","items":[{"label":"Password","value":"******** (set, 6 bytes, ref s2)"}]}`),
	}}}
	waits := &coreWaits{
		Nodes: []coreNode{{ID: "s:7", Label: "session 7", Doing: "ALTER TABLE t"}, {ID: "s:9", Label: "session 9"}, {ID: "s:11", Label: "session 11"}},
		Edges: []coreEdge{{From: "s:9", To: "s:7", Kind: "mdl", Object: "db.t", SinceS: &since}, {From: "s:11", To: "s:9", Kind: "row"}},
		Roots: []coreRoot{{ID: "s:7", Label: "session 7", Behind: 2, Direct: 1}},
	}
	v := coreVerdict{Class: "mdl", Headline: "ALTER TABLE on db.t holds the metadata lock 2 sessions wait for",
		Paragraph: []coreClause{{Text: "session 7 runs ALTER TABLE t", Evidence: "mysql.mdl"}},
		Time:      coreTime{NowLower: "2026-12-20T10:00:00Z", NowUpper: "2026-12-20T10:00:03Z"}}
	zero := 0
	req := coreToCaseReq{Verdict: true, Roots: []string{"s:7", "nope"}}
	req.Sections = append(req.Sections, struct {
		Reader  string `json:"reader"`
		Section *int   `json:"section"`
	}{"mysql.mdl", &zero}, struct {
		Reader  string `json:"reader"`
		Section *int   `json:"section"`
	}{"mysql.mdl", nil}, struct {
		Reader  string `json:"reader"`
		Section *int   `json:"section"`
	}{"mysql.none", nil})
	ups, missing := coreCaseUploads(id, "pxc-1", v, envs, waits, nil, req)
	if len(ups) != 4 || len(missing) != 2 {
		t.Fatalf("ups %d missing %v", len(ups), missing)
	}
	for _, u := range ups {
		if u.Medium != medCore || u.Link == nil || u.Link.Core != id.String() || u.Facts == nil || u.Facts.OwnFrom == 0 {
			t.Fatalf("%s: %+v %+v", u.Name, u.Link, u.Facts)
		}
		if strings.Contains(string(u.Data), "ref s") {
			t.Fatalf("%s keeps a Reveal ref:\n%s", u.Name, u.Data)
		}
	}
	if !strings.Contains(string(ups[0].Data), "session 7 runs ALTER TABLE t  [mysql.mdl]") || ups[0].Link.View != "overview" {
		t.Fatalf("verdict:\n%s", ups[0].Data)
	}
	if !strings.Contains(string(ups[1].Data), "Session  Object") || !strings.Contains(string(ups[1].Data), "9        —") {
		t.Fatalf("section:\n%s", ups[1].Data)
	}
	if !strings.Contains(string(ups[2].Data), "******** (set, 6 bytes)") {
		t.Fatalf("all sections:\n%s", ups[2].Data)
	}
	// the link names the exact place: the reader and the section sent, or the root
	if l := ups[1].Link; l.Reader != "mysql.mdl" || l.Section == nil || *l.Section != 0 || l.Root != "" {
		t.Fatalf("section link: %+v", l)
	}
	if l := ups[2].Link; l.Reader != "mysql.mdl" || l.Section != nil {
		t.Fatalf("whole-reader link: %+v", l)
	}
	if l := ups[0].Link; l.Reader != "" || l.Section != nil || l.Root != "" {
		t.Fatalf("verdict link: %+v", l)
	}
	if b, _ := json.Marshal(ups[1].Link); !strings.Contains(string(b), `"reader":"mysql.mdl","section":0`) {
		t.Fatalf("section 0 must be stored, not omitted: %s", b)
	}
	if b, _ := json.Marshal(ups[2].Link); strings.Contains(string(b), `"section"`) {
		t.Fatalf("whole reader: no section: %s", b)
	}
	chain := string(ups[3].Data)
	if ups[3].Link.View != "waits" || ups[3].Link.Root != "s:7" || !strings.Contains(chain, "  session 9 waits [mdl] on db.t for 12.5 s") ||
		!strings.Contains(chain, "    session 11 waits [row]") {
		t.Fatalf("chain:\n%s", chain)
	}

	cid, err := app.store.CaseCreate(u.ID, caseRecord{Title: "t", Frames: []caseFrame{}, Nodes: []caseNode{}, Items: []caseItem{}})
	if err != nil {
		t.Fatal(err)
	}
	added, skipped, err := app.caseAdd(u, cid, ups, "", []string{"core-dump"})
	if err != nil || len(added) != 4 || len(skipped) != 0 {
		t.Fatalf("%v %v %v", added, skipped, err)
	}
	c, _ := app.store.CaseGet(u.ID, cid)
	it := c.Items[0]
	if it.Medium != medCore || it.Link == nil || it.Link.Kind != "core" || it.Window.From == 0 || !it.Clock.Fixed || it.Facts.Summary == "" {
		t.Fatalf("item: %+v", it)
	}
	// stored with the investigation: the section and the root come back
	for _, x := range c.Items {
		switch {
		case x.Name == ups[1].Name && (x.Link.Section == nil || *x.Link.Section != 0 || x.Link.Reader != "mysql.mdl"):
			t.Fatalf("stored section link: %+v", x.Link)
		case x.Name == ups[3].Name && (x.Link.Root != "s:7" || x.Link.View != "waits"):
			t.Fatalf("stored root link: %+v", x.Link)
		}
	}
	// the same again: already there
	_, skipped, _ = app.caseAdd(u, cid, ups[:1], "", nil)
	if len(skipped) != 1 {
		t.Fatal(skipped)
	}
}
