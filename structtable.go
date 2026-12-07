package cera

import (
	"context"
	"errors"
)

// The tables of the structure tree as a grid (PDF 2.0, 14.8.4.8.3 and
// 14.8.5.7): rows of cells, with the cells that span several rows or
// columns in each slot they cover.

// StructTable is a table of the structure tree laid out in rows and
// columns.
type StructTable struct {
	// Elem is the table.
	Elem *StructElem
	// Caption is its caption, nil for none.
	Caption *StructElem
	// Rows are the rows, in the order of the tree: the TRs of THead,
	// TBody and TFoot and those directly under the table.
	Rows []StructRow
	// Cols is the number of columns: every row has as many cells.
	Cols int
	// HeaderRows is the number of rows at the top that are headers
	// (StructRow.Header), as a heading spanning MIN, TYP and MAX on the
	// row below has two.
	HeaderRows int
	// Truncated says that the table has more columns or slots than are
	// laid out (docs/budgets.md), so that cells are missing.
	Truncated bool

	tree *StructTree
}

// StructRow is a row of a StructTable.
type StructRow struct {
	// Elem is the TR.
	Elem *StructElem
	// Section is the role of the element the row is in: "THead", "TBody"
	// or "TFoot", and "" for a row directly under the table.
	Section string
	// Header says that the row is a header row: in THead, or all its
	// cells are TH.
	Header bool
	// Page is the page of the row, -1 for one on several pages or none;
	// tables often run over pages, their rows not. BBox is its box, as
	// in [StructAttr.BBox]; the zero Rect for none.
	Page int
	BBox Rect
	// Cells are the slots of the row, one per column. A slot no cell
	// covers has a nil Elem, and its own Row and Col.
	Cells []StructCell
}

// StructCell is a slot of a StructTable: the cell that covers it. A cell
// spanning several rows or columns is in each slot it covers; its Row
// and Col are where it starts, the slot at its top left.
type StructCell struct {
	// Elem is the TH or TD, nil for an empty slot.
	Elem *StructElem
	// Text is the text of the cell, as [Document.StructText] has it.
	Text string
	// Header says that the cell is a header cell: a TH, or a cell of a
	// row in THead.
	Header bool
	// Scope and Headers are those of [StructAttr]; see
	// [StructTable.HeadersOf].
	Scope   string
	Headers []string
	// Row and Col are where the cell starts. RowSpan and ColSpan are the
	// rows and columns it covers, ending at the end of the table.
	Row, Col         int
	RowSpan, ColSpan int
}

// Spanned reports whether the slot at row and col is covered by a cell
// that starts above or left of it.
func (c StructCell) Spanned(row, col int) bool {
	return c.Elem != nil && (c.Row != row || c.Col != col)
}

// Table lays out the table e of [Document.Structure] as a grid. Its rows
// are the TRs below it, in THead, TBody and TFoot and in elements that
// are none of these; its cells are the TH and TD of the rows, put in the
// first slot of their row that no cell from a row above covers, as HTML
// lays out a table. The text of the cells is read as StructText reads it;
// when ctx ends first, the table is returned with the text read until
// then and ErrDeadline.
func (d *Document) Table(ctx context.Context, e *StructElem) (*StructTable, error) {
	if e == nil {
		return nil, errors.New("cera: no table")
	}
	t := &StructTable{Elem: e, tree: d.Structure()}
	var cells [][]*StructElem // of each row
	var walk func(e *StructElem, section string)
	walk = func(e *StructElem, section string) {
		for c := range e.Children() {
			switch c.Role {
			case "TR":
				row := StructRow{Elem: c, Section: section, Page: c.Page, BBox: c.Attr().BBox}
				var cs []*StructElem
				for k := range c.Children() {
					if k.Role == "TH" || k.Role == "TD" {
						cs = append(cs, k)
					}
				}
				t.Rows = append(t.Rows, row)
				cells = append(cells, cs)
			case "THead", "TBody", "TFoot":
				walk(c, c.Role)
			case "Caption":
				if t.Caption == nil {
					t.Caption = c
				}
			case "Table": // a table of its own
			default:
				walk(c, section)
			}
		}
	}
	walk(e, "")

	// The slots: the index of the cell that covers each, -1 for none.
	type placed struct {
		e                *StructElem
		row, col, rs, cs int
	}
	var all []placed
	slots := make([][]int32, len(t.Rows))
	for r, cs := range cells {
		col := 0
		for _, c := range cs {
			for col < len(slots[r]) && slots[r][col] >= 0 {
				col++
			}
			a := c.Attr()
			rs, span := min(a.RowSpan, len(t.Rows)-r), min(a.ColSpan, maxTableCols-col)
			if span <= 0 {
				t.Truncated = true
				break
			}
			if need := (col + span) * len(t.Rows); need > maxTableSlots {
				t.Truncated = true
				break
			}
			for rr := r; rr < r+rs; rr++ {
				for len(slots[rr]) < col+span {
					slots[rr] = append(slots[rr], -1)
				}
				for cc := col; cc < col+span; cc++ {
					if slots[rr][cc] < 0 { // overlapping cells: the first keeps it
						slots[rr][cc] = int32(len(all))
					}
				}
			}
			all = append(all, placed{c, r, col, rs, span})
			col += span
		}
		t.Cols = max(t.Cols, len(slots[r]))
	}

	var firstErr error
	made := make([]StructCell, len(all))
	for i, p := range all {
		a := p.e.Attr()
		text, err := d.StructText(ctx, p.e)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		made[i] = StructCell{Elem: p.e, Text: text, Header: p.e.Role == "TH" || t.Rows[p.row].Section == "THead",
			Scope: a.Scope, Headers: a.Headers, Row: p.row, Col: p.col, RowSpan: p.rs, ColSpan: p.cs}
	}
	top := true
	for r := range t.Rows {
		row := &t.Rows[r]
		row.Cells = make([]StructCell, t.Cols)
		ths, some := true, false
		for col := range row.Cells {
			if col < len(slots[r]) && slots[r][col] >= 0 {
				row.Cells[col] = made[slots[r][col]]
			} else {
				row.Cells[col] = StructCell{Row: r, Col: col, RowSpan: 1, ColSpan: 1}
			}
		}
		for _, k := range cells[r] {
			some = true
			ths = ths && k.Role == "TH"
		}
		row.Header = row.Section == "THead" || some && ths
		if top && row.Header {
			t.HeaderRows++
		} else {
			top = false
		}
	}
	return t, firstErr
}

// HeadersOf returns the header cells of the slot at row and col: those
// its cell names (Headers), or where it names none, the header cells
// above it in its column whose Scope is not "Row", and those left of it
// in its row whose Scope is "Row" or "Both", or none outside a header
// row, nearest first. A cell spanning
// several slots is returned once.
func (t *StructTable) HeadersOf(row, col int) []StructCell {
	if row < 0 || row >= len(t.Rows) || col < 0 || col >= t.Cols {
		return nil
	}
	c := t.Rows[row].Cells[col]
	var out []StructCell
	seen := map[*StructElem]bool{c.Elem: true}
	add := func(h StructCell) {
		if h.Elem != nil && !seen[h.Elem] {
			seen[h.Elem] = true
			out = append(out, h)
		}
	}
	if len(c.Headers) > 0 && t.tree != nil {
		for _, id := range c.Headers {
			if e := t.tree.ByID(id); e != nil {
				add(t.cellOf(e))
			}
		}
		return out
	}
	for r := c.Row - 1; r >= 0; r-- {
		if h := t.Rows[r].Cells[col]; h.Header && h.Scope != "Row" {
			add(h)
		}
	}
	inHeader := t.Rows[row].Header
	for k := c.Col - 1; k >= 0; k-- {
		if h := t.Rows[row].Cells[k]; h.Header && (h.Scope == "Row" || h.Scope == "Both" || h.Scope == "" && !inHeader) {
			add(h)
		}
	}
	return out
}

// cellOf returns the cell of e, which need not be in the table: then only
// its Elem, Header and Scope say something, and Row and Col are -1.
func (t *StructTable) cellOf(e *StructElem) StructCell {
	for _, r := range t.Rows {
		for _, c := range r.Cells {
			if c.Elem == e {
				return c
			}
		}
	}
	a := e.Attr()
	return StructCell{Elem: e, Header: e.Role == "TH", Scope: a.Scope, Headers: a.Headers, Row: -1, Col: -1, RowSpan: 1, ColSpan: 1}
}
