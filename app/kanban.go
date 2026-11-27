package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

// kanban.go — Kanban boards: the Kanban page (web/src/pages/Kanban.jsx).
//
// A person keeps as many boards as they like. Each board has columns, in an order
// they choose, and each column has cards, in an order they choose: a card dropped
// third in a column is third, and stays third. Order is an integer position per
// column (and per board, for columns); a move is one transaction that takes the
// item out, puts it in at the index asked for, and renumbers what is left, so the
// stored order is always exactly what the person last saw.
//
// Everything a person writes on a board (its name, column names, card
// titles and descriptions) is sealed at rest like the rest of what they type
// (encryption.go).
//
// A card and a column may each carry a colour from the label palette: a card's
// tints it, a column's tints the lane — a way to see a kind of work, or a stage, at a
// glance.
//
// rev counts every change to a board, so a page that has it open asks "anything
// since rev N?" every few seconds and gets a one-line answer when nothing moved.

const kanbanSchema = `
CREATE TABLE IF NOT EXISTS kanban_boards (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  name       TEXT NOT NULL,
  rev        INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS kanban_columns (
  id        INTEGER PRIMARY KEY AUTOINCREMENT,
  board_id  INTEGER NOT NULL REFERENCES kanban_boards(id) ON DELETE CASCADE,
  name      TEXT NOT NULL,
  position  INTEGER NOT NULL,
  wip_limit INTEGER NOT NULL DEFAULT 0,
  color     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_kanban_columns_board ON kanban_columns(board_id, position);
CREATE TABLE IF NOT EXISTS kanban_cards (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  board_id    INTEGER NOT NULL REFERENCES kanban_boards(id) ON DELETE CASCADE,
  column_id   INTEGER NOT NULL REFERENCES kanban_columns(id) ON DELETE CASCADE,
  title       TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  labels      TEXT NOT NULL DEFAULT '[]',
  due         TEXT NOT NULL DEFAULT '',
  color       TEXT NOT NULL DEFAULT '',
  position    INTEGER NOT NULL,
  created_at  TEXT NOT NULL,
  updated_at  TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_kanban_cards_column ON kanban_cards(column_id, position);
-- What a card is about: a stack, a node, a packet capture or a kept Scratchboard board, as
-- one sealed JSON list per card (KanbanLink). A card with none has no row.
CREATE TABLE IF NOT EXISTS kanban_card_links (
  card_id  INTEGER PRIMARY KEY REFERENCES kanban_cards(id) ON DELETE CASCADE,
  board_id INTEGER NOT NULL REFERENCES kanban_boards(id) ON DELETE CASCADE,
  links    TEXT NOT NULL
);`

const (
	kanbanNameMax  = 120
	kanbanTitleMax = 300
	kanbanDescMax  = 20000
	kanbanLabelMax = 8
	kanbanLabelLen = 32
	kanbanColsMax  = 30
	kanbanCardsMax = 2000 // per board
	kanbanLinksMax = 8    // per card
)

// KanbanLink is something a card is about, shown as a chip that opens it.
//
//	stack    Ref "<stack id>"            opens #stacks/<id>
//	node     Ref "<stack id>/<node id>"  opens #stacks/<id>/<node>
//	capture  Ref "<capture id>"          opens the capture in Diagnose › Packets
//	board    Ref "<board id>"            opens a kept Scratchboard board
//
// Label is what the chip says, kept so a link still reads after what it names is gone.
type KanbanLink struct {
	Kind  string `json:"kind"`
	Ref   string `json:"ref"`
	Label string `json:"label"`
}

var kanbanLinkKinds = map[string]bool{"stack": true, "node": true, "capture": true, "board": true}

// kanbanLabelColors is the palette a label is drawn in (Kanban.jsx has the same).
var kanbanLabelColors = map[string]bool{
	"red": true, "orange": true, "yellow": true, "green": true, "teal": true, "blue": true, "purple": true, "pink": true, "gray": true,
}

type KanbanBoard struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Rev       int64  `json:"rev"`
	Cards     int    `json:"cards"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

type KanbanColumn struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Position int    `json:"position"`
	WIPLimit int    `json:"wipLimit"`
	Color    string `json:"color"`
}

type KanbanLabel struct {
	Color string `json:"color"`
	Text  string `json:"text"`
}

type KanbanCard struct {
	ID          int64         `json:"id"`
	ColumnID    int64         `json:"columnId"`
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Labels      []KanbanLabel `json:"labels"`
	Due         string        `json:"due"`
	Color       string        `json:"color"`
	Position    int           `json:"position"`
	CreatedAt   string        `json:"createdAt"`
	UpdatedAt   string        `json:"updatedAt"`
	Links       []KanbanLink  `json:"links"`
}

var errKanbanNotFound = errors.New("board not found")

// ------------------------------------------------------------------ store

func (s *Store) kanbanSeal(table, col string, boardID int64, v string) (string, error) {
	return s.sealVal(aadID(table, col, boardID), v)
}

func (s *Store) kanbanOpen(table, col string, boardID int64, v string) (string, error) {
	return s.openVal(aadID(table, col, boardID), v)
}

// bumpBoard records a change: a new rev for anyone polling.
func bumpBoard(tx *sql.Tx, boardID int64) error {
	_, err := tx.Exec(`UPDATE kanban_boards SET rev = rev + 1, updated_at = ? WHERE id = ?`, nowRFC3339(), boardID)
	return err
}

// ListKanbanBoards is the boards, most recently changed first.
func (s *Store) ListKanbanBoards() ([]KanbanBoard, error) {
	rows, err := s.db.Query(`SELECT b.id, b.name, b.rev, b.created_at, b.updated_at,
		(SELECT COUNT(*) FROM kanban_cards c WHERE c.board_id = b.id)
		FROM kanban_boards b ORDER BY b.updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KanbanBoard{}
	for rows.Next() {
		b, err := s.scanKanbanBoard(rows, true)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) scanKanbanBoard(row interface{ Scan(...any) error }, withCount bool) (KanbanBoard, error) {
	var b KanbanBoard
	dest := []any{&b.ID, &b.Name, &b.Rev, &b.CreatedAt, &b.UpdatedAt}
	if withCount {
		dest = append(dest, &b.Cards)
	}
	if err := row.Scan(dest...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return b, errKanbanNotFound
		}
		return b, err
	}
	var err error
	b.Name, err = s.kanbanOpen("kanban_boards", "name", b.ID, b.Name)
	return b, err
}

func (s *Store) GetKanbanBoard(id int64) (KanbanBoard, error) {
	return s.scanKanbanBoard(s.db.QueryRow(`SELECT id, name, rev, created_at, updated_at,
		(SELECT COUNT(*) FROM kanban_cards c WHERE c.board_id = kanban_boards.id) FROM kanban_boards WHERE id = ?`, id), true)
}

// CreateKanbanBoard makes a board with the given columns, left to right.
func (s *Store) CreateKanbanBoard(name string, columns []string) (KanbanBoard, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return KanbanBoard{}, err
	}
	defer tx.Rollback()
	now := nowRFC3339()
	res, err := tx.Exec(`INSERT INTO kanban_boards (name, created_at, updated_at) VALUES ('',?,?)`, now, now)
	if err != nil {
		return KanbanBoard{}, err
	}
	id, _ := res.LastInsertId()
	sealed, err := s.kanbanSeal("kanban_boards", "name", id, name)
	if err != nil {
		return KanbanBoard{}, err
	}
	if _, err := tx.Exec(`UPDATE kanban_boards SET name = ? WHERE id = ?`, sealed, id); err != nil {
		return KanbanBoard{}, err
	}
	for i, c := range columns {
		cn, err := s.kanbanSeal("kanban_columns", "name", id, c)
		if err != nil {
			return KanbanBoard{}, err
		}
		if _, err := tx.Exec(`INSERT INTO kanban_columns (board_id, name, position) VALUES (?,?,?)`, id, cn, i); err != nil {
			return KanbanBoard{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return KanbanBoard{}, err
	}
	return s.GetKanbanBoard(id)
}

func (s *Store) UpdateKanbanBoard(id int64, name string) error {
	sealed, err := s.kanbanSeal("kanban_boards", "name", id, name)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE kanban_boards SET name = ?, rev = rev + 1, updated_at = ? WHERE id = ?`,
		sealed, nowRFC3339(), id)
	return err
}

func (s *Store) DeleteKanbanBoard(id int64) error {
	_, err := s.db.Exec(`DELETE FROM kanban_boards WHERE id = ?`, id)
	return err
}

// KanbanContents is a board's columns and cards, in order.
func (s *Store) KanbanContents(boardID int64) ([]KanbanColumn, []KanbanCard, error) {
	cols := []KanbanColumn{}
	rows, err := s.db.Query(`SELECT id, name, position, wip_limit, color FROM kanban_columns WHERE board_id = ? ORDER BY position, id`, boardID)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var c KanbanColumn
		if err := rows.Scan(&c.ID, &c.Name, &c.Position, &c.WIPLimit, &c.Color); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if c.Name, err = s.kanbanOpen("kanban_columns", "name", boardID, c.Name); err != nil {
			rows.Close()
			return nil, nil, err
		}
		cols = append(cols, c)
	}
	rows.Close()
	cards := []KanbanCard{}
	rows, err = s.db.Query(`SELECT k.id, k.column_id, k.title, k.description, k.labels, k.due, k.color, k.position,
		k.created_at, k.updated_at
		FROM kanban_cards k JOIN kanban_columns c ON c.id = k.column_id
		WHERE k.board_id = ? ORDER BY c.position, k.position, k.id`, boardID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		c, err := s.scanKanbanCard(rows, boardID)
		if err != nil {
			return nil, nil, err
		}
		cards = append(cards, c)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	links, err := s.kanbanLinks(boardID)
	if err != nil {
		return nil, nil, err
	}
	for i := range cards {
		if l := links[cards[i].ID]; l != nil {
			cards[i].Links = l
		}
	}
	return cols, cards, nil
}

// kanbanLinks is every card's links on a board, by card.
func (s *Store) kanbanLinks(boardID int64) (map[int64][]KanbanLink, error) {
	rows, err := s.db.Query(`SELECT card_id, links FROM kanban_card_links WHERE board_id = ?`, boardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]KanbanLink{}
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if raw, err = s.kanbanOpen("kanban_card_links", "links", boardID, raw); err != nil {
			return nil, err
		}
		var l []KanbanLink
		if json.Unmarshal([]byte(raw), &l) == nil && len(l) > 0 {
			out[id] = l
		}
	}
	return out, rows.Err()
}

// setKanbanLinks replaces a card's links; none removes its row.
func (s *Store) setKanbanLinks(tx *sql.Tx, boardID, cardID int64, links []KanbanLink) error {
	if len(links) == 0 {
		_, err := tx.Exec(`DELETE FROM kanban_card_links WHERE card_id = ?`, cardID)
		return err
	}
	b, _ := json.Marshal(links)
	v, err := s.kanbanSeal("kanban_card_links", "links", boardID, string(b))
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO kanban_card_links (card_id, board_id, links) VALUES (?,?,?)
	  ON CONFLICT(card_id) DO UPDATE SET links = excluded.links`, cardID, boardID, v)
	return err
}

func (s *Store) scanKanbanCard(row interface{ Scan(...any) error }, boardID int64) (KanbanCard, error) {
	var c KanbanCard
	var labels string
	if err := row.Scan(&c.ID, &c.ColumnID, &c.Title, &c.Description, &labels, &c.Due, &c.Color, &c.Position,
		&c.CreatedAt, &c.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return c, errKanbanNotFound
		}
		return c, err
	}
	var err error
	if c.Title, err = s.kanbanOpen("kanban_cards", "title", boardID, c.Title); err != nil {
		return c, err
	}
	if c.Description, err = s.kanbanOpen("kanban_cards", "description", boardID, c.Description); err != nil {
		return c, err
	}
	c.Labels = []KanbanLabel{}
	json.Unmarshal([]byte(labels), &c.Labels)
	c.Links = []KanbanLink{}
	return c, nil
}

// columnBoard is the board a column belongs to.
func (s *Store) columnBoard(colID int64) (int64, error) {
	var b int64
	err := s.db.QueryRow(`SELECT board_id FROM kanban_columns WHERE id = ?`, colID).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errKanbanNotFound
	}
	return b, err
}

// cardBoard is the board a card belongs to.
func (s *Store) cardBoard(cardID int64) (int64, error) {
	var b int64
	err := s.db.QueryRow(`SELECT board_id FROM kanban_cards WHERE id = ?`, cardID).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errKanbanNotFound
	}
	return b, err
}

// placeAt reorders ids so that id sits at index (clamped), and writes positions
// 0..n-1 to table for every row in the list.
func placeAt(tx *sql.Tx, table string, ids []int64, id int64, index int) error {
	rest := make([]int64, 0, len(ids)+1)
	for _, x := range ids {
		if x != id {
			rest = append(rest, x)
		}
	}
	if index < 0 || index > len(rest) {
		index = len(rest)
	}
	order := append(append(append([]int64{}, rest[:index]...), id), rest[index:]...)
	for i, x := range order {
		if _, err := tx.Exec(`UPDATE `+table+` SET position = ? WHERE id = ?`, i, x); err != nil {
			return err
		}
	}
	return nil
}

func idsOf(tx *sql.Tx, q string, args ...any) ([]int64, error) {
	rows, err := tx.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) AddKanbanColumn(boardID int64, name string, index int) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	ids, err := idsOf(tx, `SELECT id FROM kanban_columns WHERE board_id = ? ORDER BY position, id`, boardID)
	if err != nil {
		return 0, err
	}
	if len(ids) >= kanbanColsMax {
		return 0, errors.New("a board has at most 30 columns")
	}
	sealed, err := s.kanbanSeal("kanban_columns", "name", boardID, name)
	if err != nil {
		return 0, err
	}
	res, err := tx.Exec(`INSERT INTO kanban_columns (board_id, name, position) VALUES (?,?,?)`, boardID, sealed, len(ids))
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if err := placeAt(tx, "kanban_columns", ids, id, index); err != nil {
		return 0, err
	}
	if err := bumpBoard(tx, boardID); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// SetKanbanColumnColor changes only a column's colour ("" for none).
func (s *Store) SetKanbanColumnColor(boardID, colID int64, color string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE kanban_columns SET color = ? WHERE id = ?`, color, colID); err != nil {
		return err
	}
	if err := bumpBoard(tx, boardID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UpdateKanbanColumn(boardID, colID int64, name string, wip int) error {
	sealed, err := s.kanbanSeal("kanban_columns", "name", boardID, name)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE kanban_columns SET name = ?, wip_limit = ? WHERE id = ?`, sealed, wip, colID); err != nil {
		return err
	}
	if err := bumpBoard(tx, boardID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteKanbanColumn(boardID, colID int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM kanban_cards WHERE column_id = ?`, colID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM kanban_columns WHERE id = ?`, colID); err != nil {
		return err
	}
	if err := bumpBoard(tx, boardID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) MoveKanbanColumn(boardID, colID int64, index int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ids, err := idsOf(tx, `SELECT id FROM kanban_columns WHERE board_id = ? ORDER BY position, id`, boardID)
	if err != nil {
		return err
	}
	if err := placeAt(tx, "kanban_columns", ids, colID, index); err != nil {
		return err
	}
	if err := bumpBoard(tx, boardID); err != nil {
		return err
	}
	return tx.Commit()
}

// AddKanbanCard puts a new card in a column at index (-1: at the bottom).
func (s *Store) AddKanbanCard(boardID, colID int64, c KanbanCard, index int) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var n int
	tx.QueryRow(`SELECT COUNT(*) FROM kanban_cards WHERE board_id = ?`, boardID).Scan(&n)
	if n >= kanbanCardsMax {
		return 0, errors.New("a board holds at most 2,000 cards")
	}
	ids, err := idsOf(tx, `SELECT id FROM kanban_cards WHERE column_id = ? ORDER BY position, id`, colID)
	if err != nil {
		return 0, err
	}
	title, desc, labels, err := s.sealCard(boardID, c)
	if err != nil {
		return 0, err
	}
	now := nowRFC3339()
	res, err := tx.Exec(`INSERT INTO kanban_cards (board_id, column_id, title, description, labels, due, color, position,
		created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		boardID, colID, title, desc, labels, c.Due, c.Color, len(ids), now, now)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if index >= 0 {
		if err := placeAt(tx, "kanban_cards", ids, id, index); err != nil {
			return 0, err
		}
	}
	if err := s.setKanbanLinks(tx, boardID, id, c.Links); err != nil {
		return 0, err
	}
	if err := bumpBoard(tx, boardID); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (s *Store) sealCard(boardID int64, c KanbanCard) (title, desc, labels string, err error) {
	if title, err = s.kanbanSeal("kanban_cards", "title", boardID, c.Title); err != nil {
		return
	}
	if desc, err = s.kanbanSeal("kanban_cards", "description", boardID, c.Description); err != nil {
		return
	}
	if c.Labels == nil {
		c.Labels = []KanbanLabel{}
	}
	b, _ := json.Marshal(c.Labels)
	return title, desc, string(b), nil
}

func (s *Store) UpdateKanbanCard(boardID, cardID int64, c KanbanCard) error {
	title, desc, labels, err := s.sealCard(boardID, c)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE kanban_cards SET title = ?, description = ?, labels = ?, due = ?, color = ?, updated_at = ? WHERE id = ?`,
		title, desc, labels, c.Due, c.Color, nowRFC3339(), cardID); err != nil {
		return err
	}
	// nil leaves the links as they are: a client that does not know about them keeps them.
	if c.Links != nil {
		if err := s.setKanbanLinks(tx, boardID, cardID, c.Links); err != nil {
			return err
		}
	}
	if err := bumpBoard(tx, boardID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteKanbanCard(boardID, cardID int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM kanban_cards WHERE id = ?`, cardID); err != nil {
		return err
	}
	if err := bumpBoard(tx, boardID); err != nil {
		return err
	}
	return tx.Commit()
}

// MoveKanbanCard puts a card into a column (its own or another on the same board)
// at index: 0 is the top, past the end is the bottom.
func (s *Store) MoveKanbanCard(boardID, cardID, toCol int64, index int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var from int64
	if err := tx.QueryRow(`SELECT column_id FROM kanban_cards WHERE id = ?`, cardID).Scan(&from); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE kanban_cards SET column_id = ?, updated_at = ? WHERE id = ?`, toCol, nowRFC3339(), cardID); err != nil {
		return err
	}
	ids, err := idsOf(tx, `SELECT id FROM kanban_cards WHERE column_id = ? AND id != ? ORDER BY position, id`, toCol, cardID)
	if err != nil {
		return err
	}
	if err := placeAt(tx, "kanban_cards", ids, cardID, index); err != nil {
		return err
	}
	if from != toCol {
		left, err := idsOf(tx, `SELECT id FROM kanban_cards WHERE column_id = ? ORDER BY position, id`, from)
		if err != nil {
			return err
		}
		for i, x := range left {
			if _, err := tx.Exec(`UPDATE kanban_cards SET position = ? WHERE id = ?`, i, x); err != nil {
				return err
			}
		}
	}
	if err := bumpBoard(tx, boardID); err != nil {
		return err
	}
	return tx.Commit()
}

// ------------------------------------------------------------------ handlers

// kanbanBoardFor loads the board a request is about.
func (a *App) kanbanBoardFor(w http.ResponseWriter, r *http.Request, boardID int64) (KanbanBoard, bool) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return KanbanBoard{}, false
	}
	b, err := a.store.GetKanbanBoard(boardID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "board not found")
		return KanbanBoard{}, false
	}
	return b, true
}

func kanbanPathID(r *http.Request, name string) int64 {
	n, _ := strconv.ParseInt(r.PathValue(name), 10, 64)
	return n
}

func cleanText(s string, max int, what string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New(what + " cannot be empty")
	}
	if utf8.RuneCountInString(s) > max {
		return "", errors.New(what + " is too long")
	}
	return s, nil
}

func (a *App) handleKanbanBoards(w http.ResponseWriter, r *http.Request) {
	_, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	list, err := a.store.ListKanbanBoards()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to list boards")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (a *App) handleKanbanCreateBoard(w http.ResponseWriter, r *http.Request) {
	_, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var in struct {
		Name    string   `json:"name"`
		Columns []string `json:"columns"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name, err := cleanText(in.Name, kanbanNameMax, "a board's name")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cols := []string{}
	for _, c := range in.Columns {
		if c, err := cleanText(c, kanbanNameMax, "a column's name"); err == nil {
			cols = append(cols, c)
		}
	}
	if len(in.Columns) == 0 {
		cols = []string{"To do", "In progress", "Done"}
	}
	if len(cols) > kanbanColsMax {
		cols = cols[:kanbanColsMax]
	}
	b, err := a.store.CreateKanbanBoard(name, cols)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to create the board")
		return
	}
	writeJSON(w, http.StatusCreated, b)
}

func (a *App) handleKanbanGetBoard(w http.ResponseWriter, r *http.Request) {
	b, ok := a.kanbanBoardFor(w, r, kanbanPathID(r, "id"))
	if !ok {
		return
	}
	// A poll with the rev it already has gets a one-liner when nothing changed.
	if since, err := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64); err == nil && since == b.Rev {
		writeJSON(w, http.StatusOK, map[string]any{"unchanged": true, "rev": b.Rev})
		return
	}
	cols, cards, err := a.store.KanbanContents(b.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to read the board")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"board": b, "columns": cols, "cards": cards})
}

func (a *App) handleKanbanUpdateBoard(w http.ResponseWriter, r *http.Request) {
	b, ok := a.kanbanBoardFor(w, r, kanbanPathID(r, "id"))
	if !ok {
		return
	}
	var in struct {
		Name *string `json:"name"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name := b.Name
	if in.Name != nil {
		n, err := cleanText(*in.Name, kanbanNameMax, "a board's name")
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		name = n
	}
	if err := a.store.UpdateKanbanBoard(b.ID, name); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to save the board")
		return
	}
	nb, _ := a.store.GetKanbanBoard(b.ID)
	writeJSON(w, http.StatusOK, nb)
}

func (a *App) handleKanbanDeleteBoard(w http.ResponseWriter, r *http.Request) {
	b, ok := a.kanbanBoardFor(w, r, kanbanPathID(r, "id"))
	if !ok {
		return
	}
	if err := a.store.DeleteKanbanBoard(b.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to delete the board")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": b.ID})
}

func (a *App) handleKanbanAddColumn(w http.ResponseWriter, r *http.Request) {
	b, ok := a.kanbanBoardFor(w, r, kanbanPathID(r, "id"))
	if !ok {
		return
	}
	var in struct {
		Name  string `json:"name"`
		Index *int   `json:"index"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name, err := cleanText(in.Name, kanbanNameMax, "a column's name")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	idx := -1
	if in.Index != nil {
		idx = *in.Index
	}
	id, err := a.store.AddKanbanColumn(b.ID, name, idx)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// kanbanColumnFor resolves a column and the board it is on, with the board's check.
func (a *App) kanbanColumnFor(w http.ResponseWriter, r *http.Request) (KanbanBoard, int64, bool) {
	cid := kanbanPathID(r, "cid")
	bid, err := a.store.columnBoard(cid)
	if err != nil {
		writeErr(w, http.StatusNotFound, "column not found")
		return KanbanBoard{}, 0, false
	}
	b, ok := a.kanbanBoardFor(w, r, bid)
	return b, cid, ok
}

func (a *App) handleKanbanUpdateColumn(w http.ResponseWriter, r *http.Request) {
	b, cid, ok := a.kanbanColumnFor(w, r)
	if !ok {
		return
	}
	var in struct {
		Name     string  `json:"name"`
		WIPLimit int     `json:"wipLimit"`
		Color    *string `json:"color"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// {color} alone recolours the column and leaves the rest as it is.
	if in.Color != nil {
		if *in.Color != "" && !kanbanLabelColors[*in.Color] {
			writeErr(w, http.StatusBadRequest, "a colour is one of the palette's, or empty for none")
			return
		}
		if err := a.store.SetKanbanColumnColor(b.ID, cid, *in.Color); err != nil {
			writeErr(w, http.StatusInternalServerError, "failed to save the column")
			return
		}
		if in.Name == "" {
			writeJSON(w, http.StatusOK, map[string]any{"id": cid})
			return
		}
	}
	name, err := cleanText(in.Name, kanbanNameMax, "a column's name")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.WIPLimit < 0 || in.WIPLimit > 999 {
		writeErr(w, http.StatusBadRequest, "a WIP limit is 0 (none) to 999")
		return
	}
	if err := a.store.UpdateKanbanColumn(b.ID, cid, name, in.WIPLimit); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to save the column")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": cid})
}

func (a *App) handleKanbanDeleteColumn(w http.ResponseWriter, r *http.Request) {
	b, cid, ok := a.kanbanColumnFor(w, r)
	if !ok {
		return
	}
	if err := a.store.DeleteKanbanColumn(b.ID, cid); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to delete the column")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": cid})
}

func (a *App) handleKanbanMoveColumn(w http.ResponseWriter, r *http.Request) {
	b, cid, ok := a.kanbanColumnFor(w, r)
	if !ok {
		return
	}
	var in struct {
		Index int `json:"index"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := a.store.MoveKanbanColumn(b.ID, cid, in.Index); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to move the column")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": cid})
}

// cardInput is what a card is made of, checked.
type cardInput struct {
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Labels      []KanbanLabel `json:"labels"`
	Due         string        `json:"due"`
	Color       string        `json:"color"`
	Index       *int          `json:"index"`
	Links       *[]KanbanLink `json:"links"`
}

func (a *App) checkCard(in cardInput) (KanbanCard, error) {
	title, err := cleanText(in.Title, kanbanTitleMax, "a card's title")
	if err != nil {
		return KanbanCard{}, err
	}
	if utf8.RuneCountInString(in.Description) > kanbanDescMax {
		return KanbanCard{}, errors.New("the description is too long")
	}
	if len(in.Labels) > kanbanLabelMax {
		return KanbanCard{}, errors.New("a card has at most 8 labels")
	}
	labels := []KanbanLabel{}
	for _, l := range in.Labels {
		l.Text = strings.TrimSpace(l.Text)
		if !kanbanLabelColors[l.Color] || utf8.RuneCountInString(l.Text) > kanbanLabelLen {
			return KanbanCard{}, errors.New("a label is a palette colour and at most 32 characters")
		}
		labels = append(labels, l)
	}
	due := strings.TrimSpace(in.Due)
	if due != "" {
		if len(due) != 10 || due[4] != '-' || due[7] != '-' {
			return KanbanCard{}, errors.New("a due date is YYYY-MM-DD")
		}
	}
	if in.Color != "" && !kanbanLabelColors[in.Color] {
		return KanbanCard{}, errors.New("a colour is one of the palette's, or empty for none")
	}
	var links []KanbanLink
	if in.Links != nil {
		if links, err = checkLinks(*in.Links); err != nil {
			return KanbanCard{}, err
		}
	}
	return KanbanCard{Title: title, Description: strings.TrimRight(in.Description, " \n\t"), Labels: labels, Due: due, Color: in.Color, Links: links}, nil
}

// checkLinks validates a card's links: known kinds, a ref of the kind's shape, each once.
// An empty list (not nil) clears them.
func checkLinks(in []KanbanLink) ([]KanbanLink, error) {
	if len(in) > kanbanLinksMax {
		return nil, errors.New("a card links at most 8 things")
	}
	out := []KanbanLink{}
	seen := map[string]bool{}
	for _, l := range in {
		l.Ref = strings.TrimSpace(l.Ref)
		l.Label = strings.TrimSpace(l.Label)
		if !kanbanLinkKinds[l.Kind] {
			return nil, fmt.Errorf("a card cannot link a %q", l.Kind)
		}
		ok := l.Ref != "" && len(l.Ref) <= 200 && !strings.ContainsAny(l.Ref, " \t\n#?")
		switch l.Kind {
		case "stack", "board":
			_, err := strconv.ParseInt(l.Ref, 10, 64)
			ok = ok && err == nil
		case "node":
			st, node, cut := strings.Cut(l.Ref, "/")
			_, err := strconv.ParseInt(st, 10, 64)
			ok = ok && cut && err == nil && node != ""
		}
		if !ok {
			return nil, fmt.Errorf("a %s link's reference %q is not one", l.Kind, l.Ref)
		}
		if utf8.RuneCountInString(l.Label) > kanbanNameMax {
			return nil, errors.New("a link's label is at most 120 characters")
		}
		if l.Label == "" {
			l.Label = l.Kind + " " + l.Ref
		}
		key := l.Kind + ":" + l.Ref
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, l)
	}
	return out, nil
}

func (a *App) handleKanbanAddCard(w http.ResponseWriter, r *http.Request) {
	b, cid, ok := a.kanbanColumnFor(w, r)
	if !ok {
		return
	}
	var in cardInput
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	c, err := a.checkCard(in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	idx := -1
	if in.Index != nil {
		idx = *in.Index
	}
	id, err := a.store.AddKanbanCard(b.ID, cid, c, idx)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// kanbanCardFor resolves a card and its board, with the board's check.
func (a *App) kanbanCardFor(w http.ResponseWriter, r *http.Request) (KanbanBoard, int64, bool) {
	id := kanbanPathID(r, "kid")
	bid, err := a.store.cardBoard(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "card not found")
		return KanbanBoard{}, 0, false
	}
	b, ok := a.kanbanBoardFor(w, r, bid)
	return b, id, ok
}

func (a *App) handleKanbanUpdateCard(w http.ResponseWriter, r *http.Request) {
	b, id, ok := a.kanbanCardFor(w, r)
	if !ok {
		return
	}
	var in cardInput
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	c, err := a.checkCard(in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.store.UpdateKanbanCard(b.ID, id, c); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to save the card")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

func (a *App) handleKanbanDeleteCard(w http.ResponseWriter, r *http.Request) {
	b, id, ok := a.kanbanCardFor(w, r)
	if !ok {
		return
	}
	if err := a.store.DeleteKanbanCard(b.ID, id); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to delete the card")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (a *App) handleKanbanMoveCard(w http.ResponseWriter, r *http.Request) {
	b, id, ok := a.kanbanCardFor(w, r)
	if !ok {
		return
	}
	var in struct {
		ColumnID int64 `json:"columnId"`
		Index    int   `json:"index"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if cb, err := a.store.columnBoard(in.ColumnID); err != nil || cb != b.ID {
		writeErr(w, http.StatusBadRequest, "a card moves to a column on its own board")
		return
	}
	if err := a.store.MoveKanbanCard(b.ID, id, in.ColumnID, in.Index); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to move the card")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}
