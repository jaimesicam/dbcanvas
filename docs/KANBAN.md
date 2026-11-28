# Kanban

**Kanban** keeps boards of work: a column for each stage, a card for each piece of work. Open
it from **Kanban** on the rail.

![A Kanban board: four columns, two of them coloured, cards with labels, colours, due dates and links to the stack and node they are about](screenshots/kanban.png)

## Boards

The list on the left shows your boards. **New board** asks for a name and a starting
layout:

| Layout | Columns |
| --- | --- |
| Basic | To do, In progress, Done |
| Sprint | Backlog, To do, In progress, Review, Done |
| Incident | Triage, Investigating, Mitigated, Resolved |
| Support repro | Reported, Reproducing, Reproduced, Fix verified, Closed |
| Blank | One column |

A stack's **⋯** menu on the Stacks page has **New repro board**: a board named after the stack,
with To do, Doing and Done, and a first card, "Reproduce on <stack>", that links the stack.

Rename or delete a board by right-clicking it in the list, or with its **⋯**; double-clicking
a board in the list, or its name above the columns, renames it too. A board open
in two windows shows the other window's changes within a few seconds.

## Cards

- **Add** — **Add a card** at the foot of a column, type, and press **Enter**; the box stays
  open for the next one. **Shift+Enter** is a new line, **Escape** closes it. A column's
  **⋯** adds one at the top instead.
- **Move** — drag a card wherever it belongs: up or down its column, into another column,
  between two cards. A gap opens where it will land, and it lands exactly there. Near the
  edge, the board and the column scroll. **Escape** puts it back. On a touch screen, press
  and hold a card to pick it up.
- **From the keyboard** — **Tab** to a card, **Space** to pick it up, the arrow keys to move
  it (up and down within a column, left and right across columns), **Space** to drop it,
  **Escape** to cancel. **Enter** opens it.
- **Open** — click a card for its title, description, due date and up to eight labels (a
  colour, with a word if you like). The column picker beside **in** under the title moves the
  card to another column. Closing the card saves it; **Done** and **⌘/Ctrl+Enter** save and
  close too. A due date shows on the card, amber when it is today or tomorrow and red once
  it has passed.
- **Link** — **Linked to** in the open card links what the card is about: a stack, a node,
  a packet capture or a kept [Scratchboard](STACKS.md#scratchboard) board, up to eight. Each shows on the
  card as a chip; clicking it opens the stack on the canvas, the node selected on it, the
  capture in Diagnose › Packets, or the board on the Scratchboard. **✕** on a chip in the open
  card unlinks it. A link keeps its name, so it still reads after what it named is gone.
- **Colour** — right-click a card (or use **Card colour** in the open card) to give it a
  colour: it is tinted, with a stripe down its left edge, so a kind of work stands out.
  The same menu moves a card to the top or the bottom of its column, or deletes it.
- **Delete** — from the open card, or its right-click menu. **Undo** in the notice that
  follows puts it back where it was.
- **Filter** — type in **Filter cards** to see only the cards whose title, description or label words
  mention something.

## Columns

**Column** in the board's header adds a column. Drag a column by its header to reorder the
board. Double-click a column's name to rename
it. Its **⋯** sets a **work-in-progress limit** — the count turns red when the column holds
more — gives it a **column colour** (the lane is tinted, with a coloured top edge), and
deletes the column, together with its cards once you confirm.

## What is stored

Board and column names, card titles and descriptions, and a card's links are encrypted at
rest with the rest of what you type into DBCanvas (see [Configuration](CONFIGURATION.md)). Label words,
colours and due dates are stored as they are. The
endpoints are under `/api/kanban/` in the [API reference](API_REFERENCE.md).
