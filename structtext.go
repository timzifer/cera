package cera

import (
	"context"
	"errors"
	"strings"
)

// The text of structure elements: the marked content of their kids, read
// from the text of the pages it is on (PDF 2.0, 14.7.5 and 14.9.4).

// StructChar is a character of the content of a structure element.
type StructChar struct {
	TextChar
	// Page is the page of the character.
	Page int
}

// StructText returns the text of the element e of [Document.Structure]:
// its ActualText, or else the text of its marked content and of the
// elements below it, in the order of their kids. Characters on one line
// are joined as [PageText.String] joins them; between lines, pages and
// sequences that do not follow each other on a line stands a space, and
// a word broken by a hyphen at the end of a line is joined. The
// ActualText of an element below e stands for its content: that of an
// inline element (Span, Em, Strong, Sub, Lbl, Link, …) within the text
// around it, that of others with a space before and after. White space
// is collapsed to one space and trimmed.
//
// The text of the most recently used pages is kept (docs/budgets.md), so
// that the cells of a table can be read one by one without laying out
// their page each time. When ctx ends first, the text read until then is
// returned with ErrDeadline.
func (d *Document) StructText(ctx context.Context, e *StructElem) (string, error) {
	w := structTextWriter{hyphen: -1}
	err := d.structContent(ctx, e, true, func(p *structPage, i int) { w.char(p, i) }, w.literal)
	return w.String(), err
}

// StructChars returns the characters of the marked content of e and of
// the elements below it, in the order of their kids, ActualText or not:
// for where they stand on the page, as a column of a table does, and
// where words break.
func (d *Document) StructChars(ctx context.Context, e *StructElem) ([]StructChar, error) {
	var out []StructChar
	err := d.structContent(ctx, e, false, func(p *structPage, i int) {
		out = append(out, StructChar{TextChar: p.text.Chars[i], Page: p.page})
	}, nil)
	return out, err
}

// structContent calls char for each character of the content of e in
// order, and when actual, literal for an ActualText that stands for the
// content of an element.
func (d *Document) structContent(ctx context.Context, e *StructElem, actual bool, char func(*structPage, int), literal func(s string, inline bool)) error {
	if e == nil {
		return nil
	}
	var firstErr error
	var walk func(e *StructElem)
	walk = func(e *StructElem) {
		if actual && e.ActualText != "" {
			literal(e.ActualText, inlineRoles[e.Role])
			return
		}
		for _, k := range e.Kids {
			switch {
			case k.Elem != nil:
				walk(k.Elem)
			case k.MCID >= 0 && k.Page >= 0:
				p, err := d.structPageText(ctx, k.Page)
				if err != nil && firstErr == nil {
					firstErr = err
				}
				if p == nil {
					continue
				}
				for _, i := range p.byMCID[k.MCID] {
					char(p, int(i))
				}
			}
		}
	}
	walk(e)
	return firstErr
}

// structPage is the text of a page with its characters by marked-content
// identifier.
type structPage struct {
	page   int
	text   *PageText
	byMCID map[int][]int32 // indices into text.Chars, in order
}

// structPageText returns the text of page i, from the pages kept or laid
// out and kept. Text cut short by ctx is returned and not kept.
func (d *Document) structPageText(ctx context.Context, i int) (*structPage, error) {
	d.structTextMu.Lock()
	for n, p := range d.structTextPages {
		if p.page == i {
			// Most recently used last.
			copy(d.structTextPages[n:], d.structTextPages[n+1:])
			d.structTextPages[len(d.structTextPages)-1] = p
			d.structTextMu.Unlock()
			return p, nil
		}
	}
	d.structTextMu.Unlock()

	pg, err := d.Page(i)
	if err != nil {
		return nil, err
	}
	text, err := pg.Text(ctx)
	if text == nil {
		return nil, err
	}
	p := &structPage{page: i, text: text, byMCID: map[int][]int32{}}
	for n := range text.Chars {
		if id := text.Chars[n].MCID; id >= 0 {
			p.byMCID[id] = append(p.byMCID[id], int32(n))
		}
	}
	if err != nil {
		if errors.Is(err, ErrDeadline) {
			return p, err
		}
		return nil, err
	}
	d.structTextMu.Lock()
	defer d.structTextMu.Unlock()
	for _, q := range d.structTextPages {
		if q.page == i {
			return q, nil // laid out meanwhile
		}
	}
	if len(d.structTextPages) >= maxStructPages {
		d.structTextPages = append(d.structTextPages[:0], d.structTextPages[1:]...)
	}
	d.structTextPages = append(d.structTextPages, p)
	return p, nil
}

// structTextWriter joins the characters of structure elements.
type structTextWriter struct {
	b    []byte
	prev *structPage // of the last character written, nil after a literal
	last int         // its index
	// hyphen is the length of b before the hyphen just written at the end
	// of a hyphenated line, -1 for none.
	hyphen int
}

// char writes Chars[i] of p.
func (w *structTextWriter) char(p *structPage, i int) {
	c := &p.text.Chars[i]
	if c.Text == "" && c.group != 0 {
		return // replaced by the /ActualText before
	}
	if w.prev != nil {
		t := p.text
		switch {
		case w.prev != p:
			w.space()
		default:
			pl, cl := t.lineOf(w.last), t.lineOf(i)
			switch {
			case pl != cl:
				if t.Lines[pl].Hyphenated && cl == pl+1 && w.hyphen >= 0 {
					w.b = w.b[:w.hyphen] // the word goes on
				} else {
					w.space()
				}
			case i != w.last+1 || spaceBetween(&t.Chars[w.last], c):
				w.space()
			}
		}
	}
	if isSpace(c.Text) {
		w.space() // after a hyphen, cut with it where the word goes on
	} else {
		w.hyphen = -1
		n := len(w.b)
		if c.Text == "" {
			w.b = append(w.b, "�"...)
		} else {
			w.b = append(w.b, c.Text...)
		}
		if l := &p.text.Lines[p.text.lineOf(i)]; l.Hyphenated && lastText(p.text, l) == i {
			w.hyphen = n
		}
	}
	w.prev, w.last = p, i
}

// lastText returns the index of the last character of l that is not white
// space, the hyphen of a hyphenated line.
func lastText(t *PageText, l *TextLine) int {
	i := l.End - 1
	for i > l.Start && isSpace(t.Chars[i].Text) {
		i--
	}
	return i
}

// inlineRoles are the standard types of elements within a line of text
// (PDF 2.0, 14.8.4.7).
var inlineRoles = map[string]bool{
	"Span": true, "Quote": true, "Note": true, "Reference": true, "BibEntry": true, "Code": true,
	"Link": true, "Annot": true, "Ruby": true, "RB": true, "RT": true, "RP": true,
	"Warichu": true, "WT": true, "WP": true, "Em": true, "Strong": true, "Sub": true, "Lbl": true,
}

// literal writes the ActualText s, of an inline element or not.
func (w *structTextWriter) literal(s string, inline bool) {
	if !inline {
		w.space()
	}
	defer func() {
		if !inline {
			w.space()
		}
	}()
	for _, r := range s {
		if isSpace(string(r)) {
			w.space()
		} else {
			w.b = append(w.b, string(r)...)
		}
	}
	w.prev, w.hyphen = nil, -1
}

// space writes one space, unless the text is empty or ends in one.
func (w *structTextWriter) space() {
	if len(w.b) > 0 && w.b[len(w.b)-1] != ' ' {
		w.b = append(w.b, ' ')
	}
}

// String returns the text written, without the space at its end.
func (w *structTextWriter) String() string {
	return strings.TrimSuffix(string(w.b), " ")
}
