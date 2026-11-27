package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

type kanbanFixture struct {
	app      *App
	ann, bob User
	boardID  int64
	cols     []int64
	t        *testing.T
}

func (f *kanbanFixture) do(u User, method, path string, vals map[string]string, body string, h func(*App) http.HandlerFunc) *httptest.ResponseRecorder {
	f.t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range vals {
		r.SetPathValue(k, v)
	}
	h(f.app)(w, withPrincipal(r, principal{User: u}))
	return w
}

func id(n int64) string { return strconv.FormatInt(n, 10) }

func newKanbanFixture(t *testing.T) *kanbanFixture {
	app := newTestApp(t)
	ann, _ := app.store.CreateUser("ann")
	bob, _ := app.store.CreateUser("bob")
	f := &kanbanFixture{app: app, ann: ann, bob: bob, t: t}
	w := f.do(ann, "POST", "/api/kanban/boards", nil, `{"name":"Release 1.0"}`, m((*App).handleKanbanCreateBoard))
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var b KanbanBoard
	json.Unmarshal(w.Body.Bytes(), &b)
	f.boardID = b.ID
	cols, _, _ := app.store.KanbanContents(b.ID)
	for _, c := range cols {
		f.cols = append(f.cols, c.ID)
	}
	return f
}

func (f *kanbanFixture) addCard(col int64, title string) int64 {
	f.t.Helper()
	w := f.do(f.ann, "POST", "/", map[string]string{"cid": id(col)}, `{"title":"`+title+`"}`, m((*App).handleKanbanAddCard))
	if w.Code != http.StatusCreated {
		f.t.Fatalf("add card: %d %s", w.Code, w.Body)
	}
	var out struct{ ID int64 }
	json.Unmarshal(w.Body.Bytes(), &out)
	return out.ID
}

// order is the titles of a column's cards, top to bottom.
func (f *kanbanFixture) order(col int64) string {
	_, cards, _ := f.app.store.KanbanContents(f.boardID)
	var out []string
	for _, c := range cards {
		if c.ColumnID == col {
			out = append(out, c.Title)
		}
	}
	return strings.Join(out, ",")
}

func TestABoardStartsWithThreeColumns(t *testing.T) {
	f := newKanbanFixture(t)
	cols, _, _ := f.app.store.KanbanContents(f.boardID)
	var names []string
	for _, c := range cols {
		names = append(names, c.Name)
	}
	if strings.Join(names, ",") != "To do,In progress,Done" {
		t.Errorf("columns: %v", names)
	}
}

func TestCardsKeepTheOrderTheyAreDroppedIn(t *testing.T) {
	f := newKanbanFixture(t)
	todo, doing := f.cols[0], f.cols[1]
	a, b, c := f.addCard(todo, "A"), f.addCard(todo, "B"), f.addCard(todo, "C")
	if f.order(todo) != "A,B,C" {
		t.Fatalf("added: %s", f.order(todo))
	}
	move := func(card, col int64, index int) {
		t.Helper()
		w := f.do(f.ann, "POST", "/", map[string]string{"kid": id(card)},
			`{"columnId":`+id(col)+`,"index":`+strconv.Itoa(index)+`}`, m((*App).handleKanbanMoveCard))
		if w.Code != http.StatusOK {
			t.Fatalf("move: %d %s", w.Code, w.Body)
		}
	}
	move(c, todo, 0) // C to the top
	if f.order(todo) != "C,A,B" {
		t.Errorf("C to the top: %s", f.order(todo))
	}
	move(c, todo, 2) // and back to the bottom
	if f.order(todo) != "A,B,C" {
		t.Errorf("C to the bottom: %s", f.order(todo))
	}
	move(b, doing, 0)
	move(a, doing, 1) // A under B in the other column
	if f.order(todo) != "C" || f.order(doing) != "B,A" {
		t.Errorf("across: todo %s, doing %s", f.order(todo), f.order(doing))
	}
	move(c, doing, 1) // C between B and A
	if f.order(doing) != "B,C,A" {
		t.Errorf("between: %s", f.order(doing))
	}
	move(a, doing, 99) // past the end is the bottom
	if f.order(doing) != "B,C,A" {
		t.Errorf("past the end: %s", f.order(doing))
	}
	// An insert at a place, as an undo of a delete does.
	w := f.do(f.ann, "POST", "/", map[string]string{"cid": id(doing)}, `{"title":"D","index":1}`, m((*App).handleKanbanAddCard))
	if w.Code != http.StatusCreated || f.order(doing) != "B,D,C,A" {
		t.Errorf("insert at 1: %d %s", w.Code, f.order(doing))
	}
}

func TestColumnsReorder(t *testing.T) {
	f := newKanbanFixture(t)
	w := f.do(f.ann, "POST", "/", map[string]string{"cid": id(f.cols[2])}, `{"index":0}`, m((*App).handleKanbanMoveColumn))
	cols, _, _ := f.app.store.KanbanContents(f.boardID)
	if w.Code != http.StatusOK || cols[0].Name != "Done" || cols[1].Name != "To do" {
		t.Errorf("move column: %d %+v", w.Code, cols)
	}
}

func TestACardMovesOnlyWithinItsBoard(t *testing.T) {
	f := newKanbanFixture(t)
	card := f.addCard(f.cols[0], "A")
	other, _ := f.app.store.CreateKanbanBoard("Other", []string{"X"})
	ocols, _, _ := f.app.store.KanbanContents(other.ID)
	w := f.do(f.ann, "POST", "/", map[string]string{"kid": id(card)}, `{"columnId":`+id(ocols[0].ID)+`,"index":0}`, m((*App).handleKanbanMoveCard))
	if w.Code != http.StatusBadRequest {
		t.Errorf("a card crossed boards: %d", w.Code)
	}
}

func TestKanbanTextIsSealed(t *testing.T) {
	f := newKanbanFixture(t)
	f.do(f.ann, "POST", "/", map[string]string{"cid": id(f.cols[0])},
		`{"title":"rotate the prod password","description":"it is hunter2","labels":[{"color":"red","text":"urgent"}],"due":"2026-10-31"}`,
		m((*App).handleKanbanAddCard))
	var title, desc, board, col string
	f.app.store.db.QueryRow(`SELECT title, description FROM kanban_cards`).Scan(&title, &desc)
	f.app.store.db.QueryRow(`SELECT name FROM kanban_boards`).Scan(&board)
	f.app.store.db.QueryRow(`SELECT name FROM kanban_columns LIMIT 1`).Scan(&col)
	for _, v := range []string{title, desc, board, col} {
		if !strings.HasPrefix(v, "v1:") {
			t.Errorf("stored in the clear: %q", v)
		}
	}
	_, cards, _ := f.app.store.KanbanContents(f.boardID)
	if len(cards) != 1 || cards[0].Description != "it is hunter2" || cards[0].Labels[0].Text != "urgent" || cards[0].Due != "2026-10-31" {
		t.Errorf("read back: %+v", cards)
	}
}

func TestCardInputIsChecked(t *testing.T) {
	f := newKanbanFixture(t)
	for _, body := range []string{
		`{"title":""}`,
		`{"title":"x","labels":[{"color":"chartreuse"}]}`,
		`{"title":"x","due":"tomorrow"}`,
	} {
		if w := f.do(f.ann, "POST", "/", map[string]string{"cid": id(f.cols[0])}, body, m((*App).handleKanbanAddCard)); w.Code != http.StatusBadRequest {
			t.Errorf("%s accepted: %d", body, w.Code)
		}
	}
}

func TestAPollWithNothingNewIsCheap(t *testing.T) {
	f := newKanbanFixture(t)
	b, _ := f.app.store.GetKanbanBoard(f.boardID)
	vals := map[string]string{"id": id(f.boardID)}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/?since="+strconv.FormatInt(b.Rev, 10), nil)
	r.SetPathValue("id", vals["id"])
	f.app.handleKanbanGetBoard(w, withPrincipal(r, principal{User: f.ann}))
	if !strings.Contains(w.Body.String(), `"unchanged":true`) {
		t.Errorf("unchanged poll: %s", w.Body)
	}
	f.addCard(f.cols[0], "A")
	nb, _ := f.app.store.GetKanbanBoard(f.boardID)
	if nb.Rev <= b.Rev {
		t.Error("a new card did not move the rev")
	}
}

func TestCardsAndColumnsHaveColours(t *testing.T) {
	f := newKanbanFixture(t)
	w := f.do(f.ann, "POST", "/", map[string]string{"cid": id(f.cols[0])}, `{"title":"A","color":"teal"}`, m((*App).handleKanbanAddCard))
	if w.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", w.Code, w.Body)
	}
	if w := f.do(f.ann, "POST", "/", map[string]string{"cid": id(f.cols[0])}, `{"title":"B","color":"neon"}`, m((*App).handleKanbanAddCard)); w.Code != http.StatusBadRequest {
		t.Errorf("an unknown colour was accepted: %d", w.Code)
	}
	if w := f.do(f.ann, "PUT", "/", map[string]string{"cid": id(f.cols[1])}, `{"color":"purple"}`, m((*App).handleKanbanUpdateColumn)); w.Code != http.StatusOK {
		t.Fatalf("recolour: %d %s", w.Code, w.Body)
	}
	cols, cards, _ := f.app.store.KanbanContents(f.boardID)
	if cards[0].Color != "teal" || cols[1].Color != "purple" || cols[1].Name != "In progress" {
		t.Errorf("colours: card %q, column %+v", cards[0].Color, cols[1])
	}
}

func TestACardLinksStacksNodesCapturesAndBoards(t *testing.T) {
	f := newKanbanFixture(t)
	add := f.do(f.ann, "POST", "/", map[string]string{"cid": id(f.cols[0])},
		`{"title":"Reproduce on ui-review-3e","links":[{"kind":"stack","ref":"1","label":"ui-review-3e"},{"kind":"node","ref":"1/tpl-ps","label":"ps-01"},{"kind":"stack","ref":"1"}]}`,
		m((*App).handleKanbanAddCard))
	if add.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", add.Code, add.Body)
	}
	var out struct{ ID int64 }
	json.Unmarshal(add.Body.Bytes(), &out)
	links := func() []KanbanLink {
		_, cards, err := f.app.store.KanbanContents(f.boardID)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cards {
			if c.ID == out.ID {
				return c.Links
			}
		}
		t.Fatal("card gone")
		return nil
	}
	if l := links(); len(l) != 2 || l[0].Label != "ui-review-3e" || l[1].Ref != "1/tpl-ps" {
		t.Fatalf("links = %+v (the repeated stack should be dropped)", l)
	}
	// Sealed at rest, like the rest of the card.
	var raw string
	f.app.store.db.QueryRow(`SELECT links FROM kanban_card_links WHERE card_id = ?`, out.ID).Scan(&raw)
	if strings.Contains(raw, "ui-review-3e") {
		t.Fatalf("links are stored in the clear: %s", raw)
	}
	put := func(body string) int {
		return f.do(f.ann, "PUT", "/", map[string]string{"kid": id(out.ID)}, body, m((*App).handleKanbanUpdateCard)).Code
	}
	if put(`{"title":"Renamed"}`) != http.StatusOK || len(links()) != 2 {
		t.Fatal("an update without links should keep them")
	}
	if put(`{"title":"x","links":[{"kind":"pod","ref":"1"}]}`) != http.StatusBadRequest {
		t.Fatal("an unknown kind was accepted")
	}
	if put(`{"title":"x","links":[{"kind":"node","ref":"tpl-ps"}]}`) != http.StatusBadRequest {
		t.Fatal("a node without its stack was accepted")
	}
	if put(`{"title":"x","links":[{"kind":"capture","ref":"c9","label":"capture c9"},{"kind":"board","ref":"4"}]}`) != http.StatusOK {
		t.Fatal("capture and board links refused")
	}
	if l := links(); len(l) != 2 || l[0].Kind != "capture" || l[1].Label != "board 4" {
		t.Fatalf("links = %+v", l)
	}
	if put(`{"title":"x","links":[]}`) != http.StatusOK || len(links()) != 0 {
		t.Fatal("an empty list should clear the links")
	}
	var n int
	f.app.store.db.QueryRow(`SELECT COUNT(*) FROM kanban_card_links`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d link rows left for a card with none", n)
	}
}
