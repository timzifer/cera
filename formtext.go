package cera

import (
	"math"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/timzifer/forma"
	"github.com/timzifer/forma/bidi"
	"github.com/timzifer/forma/segment"
	"github.com/timzifer/forma/shaping"
	"golang.org/x/text/unicode/norm"
)

// The layout of generated text: the values of form fields, the text of
// annotations and what a canvas draws (ADR 0015). forma says where
// characters begin, where lines may break, which way text runs, and which
// glyphs of an embedded font show it. A simple font of a PDF, such as
// Helvetica, shows each character with its code and its width, as ever.

// genGlyph is a glyph of generated text. All measures are in em.
type genGlyph struct {
	fb   *fallbackFont // nil: the encoder's own font
	code uint16
	adv  float64 // from this glyph to the next
	w    float64 // the width the font declares
	// Where the glyph is, from where the pen is.
	dx, dy float64
	// What it shows. Of the glyphs that show text together the first has
	// all of it, and more is how many follow it.
	text string
	more int
}

// genItem is a piece of a paragraph that is shaped at once: of one font,
// one direction and one script.
type genItem struct {
	start, end int
	fb         *fallbackFont
	level      bidi.Level
	script     shaping.Tag
}

// genText is a paragraph.
type genText struct {
	e      *encoder
	s      string
	breaks []segment.Break
	levels []bidi.Level // of each byte
	base   bidi.Level
	items  []genItem // in the order of the text
}

// genLine is a line in the order it is shown, from left to right.
type genLine struct {
	glyphs []genGlyph
	width  float64
}

var genLinePool = sync.Pool{New: func() any { return new(genLine) }}

// release gives the memory of the line to another, where it is no longer
// used.
func (l *genLine) release() { genLinePool.Put(l) }

// textTools is the memory for laying out text.
type textTools struct {
	shaper shaping.Shaper
	seg    segment.Segmenter
	bidi   bidi.Paragraph
	glyphs []shaping.Glyph
	levels []bidi.Level
	parts  []genItem
	text   genText // of a single line
}

var textToolsPool = sync.Pool{New: func() any { return new(textTools) }}

// ignorable reports whether r shows nothing by itself, so that no font
// needs to have it: joiners, marks of direction, variation selectors.
func ignorable(r rune) bool {
	switch {
	case r < 0x80:
		return false
	case r == 0xad, r == 0x34f, r == 0x61c, r >= 0x200b && r <= 0x200f, r >= 0x202a && r <= 0x202e,
		r >= 0x2060 && r <= 0x206f, r == 0xfeff:
		return true
	}
	return unicode.Is(unicode.Variation_Selector, r)
}

// mirrored are the characters of simple fonts that look the other way in
// text that runs from right to left.
const mirrored = "()<>[]{}«»‹›"

func mirror(r rune) rune {
	m := []rune(mirrored)
	if i := slices.Index(m, r); i >= 0 {
		return m[i^1]
	}
	return r
}

// has reports whether fb has all of the character s, as people see it.
func (fb *fallbackFont) has(s string) bool {
	if s == "\u00a0" {
		_, ok := fb.glyph(0xa0)
		return ok
	}
	p := fb.program()
	return p != nil && forma.Covers(p, s)
}

// composed returns the character s with its accents in one, where Unicode
// has it so.
func composed(s string) string {
	if utf8.RuneCountInString(s) == 1 {
		return s
	}
	return norm.NFC.String(s)
}

// choose returns the font that shows the character s: nil for the
// encoder's own. It reports whether that font has it.
func (e *encoder) choose(s string) (*fallbackFont, bool) {
	if e.prim != nil {
		if e.prim.has(s) {
			return e.prim, true
		}
	} else if e.encodes(composed(s)) {
		return nil, true
	}
	for _, fb := range e.d.fallbackFonts() {
		if fb.has(s) {
			return fb, true
		}
	}
	return e.prim, false
}

// paragraph prepares s, which has no line ends.
func (e *encoder) paragraph(s string, tools *textTools) *genText {
	t := new(genText)
	t.prepare(e, s, tools)
	return t
}

// prepare makes t the paragraph s, with the memory t had.
func (t *genText) prepare(e *encoder, s string, tools *textTools) {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\t", " "), "�")
	t.e, t.s, t.items = e, s, t.items[:0]
	t.breaks = tools.seg.Breaks(t.breaks, s)
	t.levels = tools.bidi.Resolve(t.levels, s, bidi.Auto)
	t.base = tools.bidi.Base()

	add := func(start, end int, fb *fallbackFont, script shaping.Tag) {
		if n := len(t.items); n > 0 {
			it := &t.items[n-1]
			if it.fb == fb && it.level == t.levels[start] && (script == 0 || it.script == 0 || it.script == script) {
				if it.end = end; it.script == 0 {
					it.script = script
				}
				return
			}
			// Punctuation in another font is of the script before it.
			if script == 0 && it.level == t.levels[start] {
				script = it.script
			}
		}
		t.items = append(t.items, genItem{start: start, end: end, fb: fb, level: t.levels[start], script: script})
	}
	for i := 0; i < len(s); {
		j := i + 1
		for j < len(s) && t.breaks[j]&segment.Grapheme == 0 {
			j++
		}
		if fb, ok := e.choose(s[i:j]); ok {
			add(i, j, fb, shaping.ScriptOf(s[i:j]))
			i = j
			continue
		}
		// No font has the whole character: each part of it alone.
		for i < j {
			r, n := utf8.DecodeRuneInString(s[i:])
			fb, ok := e.choose(s[i : i+n])
			if !ok {
				e.fonts.missing(r)
			}
			add(i, i+n, fb, shaping.ScriptOf(s[i:i+n]))
			i += n
		}
	}
}

// shape appends the glyphs of the text from start to end, a part of it, in
// the order they are shown, and calls each with the start of what they
// show and how far they go.
func (t *genText) shape(dst []genGlyph, it *genItem, start, end int, tools *textTools, each func(at int, adv float64)) []genGlyph {
	if it.fb == nil {
		return t.simple(dst, it, start, end, each)
	}
	in := shaping.Input{Font: it.fb.prog, Text: t.s, Start: start, End: end, Script: it.script}
	if it.level&1 != 0 {
		in.Direction = shaping.RTL
	}
	tools.glyphs = tools.shaper.Shape(tools.glyphs[:0], &in)
	gs := tools.glyphs
	em := it.fb.perEm
	for i := 0; i < len(gs); {
		at := int(gs[i].Cluster)
		j := i + 1
		for j < len(gs) && gs[j].Cluster == gs[i].Cluster {
			j++
		}
		// The text goes on to the next cluster.
		to := end
		if it.level&1 != 0 {
			if i > 0 {
				to = int(gs[i-1].Cluster)
			}
		} else if j < len(gs) {
			to = int(gs[j].Cluster)
		}
		first := len(dst)
		adv := 0.0
		for _, g := range gs[i:j] {
			dst = append(dst, genGlyph{
				fb: it.fb, code: uint16(g.GID), adv: float64(g.XAdvance) / em, w: it.fb.advance(uint16(g.GID)),
				dx: float64(g.XOffset) / em, dy: float64(g.YOffset) / em,
			})
			adv += float64(g.XAdvance) / em
		}
		t.name(dst[first:], t.s[at:to], it.level&1 != 0)
		if each != nil {
			each(at, adv)
		}
		i = j
	}
	return dst
}

// name says which text the glyphs gs show. Where each has a character of
// its own, as a letter and its accent do, it shows that.
func (t *genText) name(gs []genGlyph, s string, rtl bool) {
	if !rtl && len(gs) > 1 && utf8.RuneCountInString(s) == len(gs) {
		i, own := 0, true
		for _, r := range s {
			gid, ok := gs[i].fb.glyph(r)
			own = own && ok && gid == gs[i].code
			i++
		}
		if own {
			i = 0
			for at, r := range s {
				gs[i].text = s[at : at+utf8.RuneLen(r)]
				i++
			}
			return
		}
	}
	gs[0].text, gs[0].more = s, len(gs)-1
}

// simple is shape for the encoder's own font: a code for each character.
func (t *genText) simple(dst []genGlyph, it *genItem, start, end int, each func(at int, adv float64)) []genGlyph {
	first := len(dst)
	for i := start; i < end; {
		j := i + 1
		for j < end && t.breaks[j]&segment.Grapheme == 0 {
			j++
		}
		sum := 0.0
		for _, r := range composed(t.s[i:j]) {
			if ignorable(r) {
				continue
			}
			shown := r
			if it.level&1 != 0 {
				shown = mirror(r)
			}
			c, ok := t.e.own(shown)
			if !ok {
				shown = '?'
				c = t.e.f.encoding()['?']
			}
			g := genGlyph{code: uint16(c), adv: t.e.f.advance(int(c))}
			g.w = g.adv
			if ok && shown != r {
				g.text = string(r) // not what the code stands for
			}
			sum += g.adv
			dst = append(dst, g)
		}
		if each != nil {
			each(i, sum)
		}
		i = j
	}
	if it.level&1 != 0 {
		slices.Reverse(dst[first:])
	}
	return dst
}

// line returns the text from start to end as a line.
func (t *genText) line(start, end int, tools *textTools) *genLine {
	l := genLinePool.Get().(*genLine)
	l.glyphs, l.width = l.glyphs[:0], 0
	if start >= end {
		return l
	}
	levels := append(tools.levels[:0], t.levels[start:end]...)
	tools.levels = levels
	bidi.Trim(levels, t.s[start:end], t.base)
	parts := tools.parts[:0]
	for i := range t.items {
		it := t.items[i]
		it.start, it.end = max(it.start, start), min(it.end, end)
		for it.start < it.end {
			// The spaces at the end can have another level.
			p := it
			p.level = levels[p.start-start]
			for p.end = p.start; p.end < it.end && levels[p.end-start] == p.level; {
				p.end++
			}
			parts = append(parts, p)
			it.start = p.end
		}
	}
	bidi.Reorder(parts, func(p genItem) bidi.Level { return p.level })
	for i := range parts {
		l.glyphs = t.shape(l.glyphs, &parts[i], parts[i].start, parts[i].end, tools, nil)
	}
	for i := range l.glyphs {
		l.width += l.glyphs[i].adv
	}
	clear(parts)
	tools.parts = parts
	return l
}

// line returns s as one line.
func (e *encoder) line(s string) *genLine {
	tools := textToolsPool.Get().(*textTools)
	defer textToolsPool.Put(tools)
	t := &tools.text
	t.prepare(e, s, tools)
	l := t.line(0, len(t.s), tools)
	clear(t.items)
	t.e, t.s = nil, ""
	return l
}

// width returns the width of s in em.
func (e *encoder) width(s string) float64 {
	l := e.line(s)
	defer l.release()
	return l.width
}

// genBlock is text that is broken into lines, of any width.
type genBlock struct {
	paras []*genText
	// How wide each paragraph is up to each byte.
	upTo [][]float64
}

// The characters that always end a line, as Unicode has it (UAX #14), as
// newlines or as spaces.
var (
	toLF    = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\v", "\n", "\f", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")
	toSpace = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ", "\v", " ", "\f", " ", "\u0085", " ", "\u2028", " ", "\u2029", " ")
)

// block prepares text of several paragraphs.
func (e *encoder) block(s string) *genBlock {
	b := new(genBlock)
	s = toLF.Replace(s)
	tools := textToolsPool.Get().(*textTools)
	defer textToolsPool.Put(tools)
	var glyphs []genGlyph
	for para := range strings.SplitSeq(s, "\n") {
		t := e.paragraph(para, tools)
		upTo := make([]float64, len(t.s)+1)
		for i := range t.items {
			it := &t.items[i]
			glyphs = t.shape(glyphs[:0], it, it.start, it.end, tools, func(at int, adv float64) { upTo[at+1] += adv })
		}
		for i := 1; i < len(upTo); i++ {
			upTo[i] += upTo[i-1]
		}
		b.paras, b.upTo = append(b.paras, t), append(b.upTo, upTo)
	}
	return b
}

// lineRange is a part of a paragraph.
type lineRange struct {
	t          *genText
	start, end int
}

func (r lineRange) line() *genLine {
	tools := textToolsPool.Get().(*textTools)
	defer textToolsPool.Put(tools)
	return r.t.line(r.start, r.end, tools)
}

// wrap breaks the text into lines no wider than width em.
func (b *genBlock) wrap(width float64) []lineRange {
	var out []lineRange
	for k, t := range b.paras {
		out = t.wrap(out, b.upTo[k], width)
	}
	return out
}

func (t *genText) wrap(out []lineRange, upTo []float64, width float64) []lineRange {
	s := t.s
	fits := func(start, end int) bool { return upTo[end]-upTo[start] <= width+1e-9 }
	trim := func(start, end int) int { return start + len(strings.TrimRight(s[start:end], " ")) }
	start, last := 0, 0 // of the line, and the last place it can end
	for i := 1; i <= len(s); i++ {
		if i < len(s) {
			if t.breaks[i]&segment.Line == 0 || strings.HasSuffix(s[:i], "\u00ad") {
				continue // no hyphen would show
			}
		}
		if end := trim(start, i); fits(start, end) {
			last = i
			continue
		}
		if last > start {
			out = append(out, lineRange{t, start, trim(start, last)})
			start = last
		}
		// What is wider than a line is broken between characters.
		for end := trim(start, i); !fits(start, end); {
			at := 0
			for j := start + 1; j < end; j++ {
				if t.breaks[j]&segment.Grapheme == 0 {
					continue
				}
				if at > 0 && !fits(start, j) {
					break
				}
				at = j
			}
			if at == 0 {
				break // a single character
			}
			out = append(out, lineRange{t, start, at})
			start = at
		}
		last = i
	}
	return append(out, lineRange{t, start, len(s)})
}

// show appends the line l of e at (x, y), a move from the start of the
// line as Td makes it. Glyphs of another font are a string of their own,
// and all are placed as they were laid out, whatever widths a font
// declares; the start of the line is then put back to (x, y).
func show(w *csw, e *encoder, l *genLine, x, y float64) {
	w.pt(x, y)
	w.op("Td")
	const hex = "0123456789ABCDEF"
	var (
		at, pen float64 // where the text is, and where the last string got
		moved   float64 // the start of the line, from x
		rise    float64
		open    bool // a string is being written,
		array   bool // which began here, in an array
		begin   int
		span    int // glyphs left that share their text
	)
	finish := func() {
		if !open {
			return
		}
		if array {
			w.op(">] TJ")
		} else {
			*w = append((*w)[:begin], (*w)[begin+1:]...) // the bracket
			w.op("> Tj")
		}
		open = false
	}
	for i := range l.glyphs {
		g := &l.glyphs[i]
		if g.fb != e.cur {
			finish()
			e.selectFont(w, g.fb)
		}
		if g.dy != rise {
			finish()
			rise = g.dy
			w.num(rise * e.size)
			w.op("Ts")
		}
		actual := false
		if span == 0 {
			// The first of the glyphs that show a text.
			ok := g.fb == nil && g.text == "" || g.fb != nil && e.fonts.used(g.fb, g.code, g.text)
			for k := 1; k <= g.more; k++ {
				e.fonts.used(g.fb, l.glyphs[i+k].code, "")
			}
			if actual = !ok || g.more > 0; actual {
				finish()
				*w = append(*w, "/Span <</ActualText <FEFF"...)
				for _, u := range utf16.Encode([]rune(g.text)) {
					*w = append(*w, hex[u>>12], hex[u>>8&15], hex[u>>4&15], hex[u&15])
				}
				w.op(">>> BDC")
				span = g.more + 1
			}
		}
		to := at + g.dx
		if !open {
			if math.Abs(to-pen) > 1e-7 {
				w.pt((to-moved)*e.size, 0)
				w.op("Td")
				moved, pen = to, to
			}
			begin = len(*w)
			*w = append(*w, '[', '<')
			open, array = true, false
		} else if d := math.Round((pen-to)*1e4) / 10; d != 0 {
			*w = append(*w, '>')
			w.num(d)
			(*w)[len(*w)-1] = '<'
			array = true
			pen -= d / 1000
		}
		if g.fb != nil {
			*w = append(*w, hex[g.code>>12], hex[g.code>>8&15])
		}
		*w = append(*w, hex[g.code>>4&15], hex[g.code&15])
		pen += g.w
		at += g.adv
		if span > 0 {
			if span--; span == 0 {
				finish()
				w.op("EMC")
			}
		}
	}
	finish()
	if rise != 0 {
		w.op("0 Ts")
	}
	if moved != 0 {
		w.pt(-moved*e.size, 0)
		w.op("Td")
	}
}
