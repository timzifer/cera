package cera

import (
	"encoding/binary"
	"sync"
	"sync/atomic"
	"unicode"

	"github.com/timzifer/cera/internal/pdf"
	"github.com/timzifer/cera/internal/pdffont"
	"github.com/timzifer/forma/font"
	"github.com/timzifer/stilus"

	"github.com/timzifer/cera/internal/cmap"
	"github.com/timzifer/cera/internal/stdfont"
)

// Fonts split the work as the spec's layers do: internal/pdffont reads what
// the document says about a font (codes, widths, encodings, ToUnicode), and
// forma/font reads the embedded program (TrueType, CFF, Type 1)
// that the outlines come from. cera keeps each outline once per font, as a
// Path in em units, and hands it to the device; the raster device caches
// what it draws of it (see glyphcache.go).

// Font is a font of a document, as the interpreter uses it. Devices get it
// with every GlyphRun: for the text a code stands for (Text) and for what
// the font is called (Name).
type Font struct {
	// id identifies the font in glyph caches that outlive the document.
	id   uint64
	pdf  *pdffont.Font
	name string // BaseFont without a subset tag
	// kind, subset and embedded are what Type, Subset and Embedded
	// report (fontinfo.go).
	kind             string
	subset, embedded bool

	// program is the embedded font program or a stand-in. Outlines come in
	// font units, what a FontMatrix does besides scaling done; perEm
	// scales them to em.
	program *font.Font
	perEm   float64
	// substituted says the program is a stand-in for one the document
	// does not carry (from a FontProvider or built in); bad that the
	// document carries one cera cannot read.
	substituted bool
	bad         bool
	// glyphWidths says the codes are glyphs of the program and move the
	// pen by its advances: a fallback font of generated appearances,
	// which declares no widths (formfont.go).
	glyphWidths bool
	// stretch scales the outlines of a stand-in horizontally (narrow
	// faces); 0 is 1.
	stretch float64
	// bolden thickens the strokes of a stand-in by this much, in em
	// (fontsubst.go); 0 for none.
	bolden float64
	// std is the alphabet of a font named Symbol or ZapfDingbats (its
	// built-in encoding, AFM widths and characters), stdGlyphs that its
	// program is cera's stand-in for it.
	std       *stdfont.Font
	stdGlyphs bool

	// cmap reads the codes of a composite font (fontcid.go); cmapMissing
	// says the font names one cera does not know.
	cmap        *cmap.CMap
	cmapMissing bool
	// registry, ordering and supplement are a composite font's character
	// collection ("Adobe", "Japan1", 6).
	registry, ordering string
	supplement         int
	// byUnicode says the program is keyed by Unicode, not by CID (a
	// provider's stand-in for a composite font): CIDs find their glyphs
	// through the characters they stand for.
	byUnicode bool
	// partial says the program stands in for a composite font without
	// having all its characters: what it lacks is left out, not drawn as
	// its glyph 0.
	partial bool
	// vertical is a composite font written top to bottom (WMode 1), with
	// its default and per-CID vertical metrics (/DW2, /W2).
	vertical bool
	dw2      vmetric
	w2       map[int]vmetric
	// vert caches the vertical glyph forms of the program (f.mu).
	vert map[font.GID]font.GID
	// ascent and descent are em fractions, for text boxes.
	ascent, descent float64

	mu sync.Mutex
	// outlines are the glyphs read so far, by glyph index, in em units. A
	// nil entry is a glyph the program does not have (or an empty one).
	// Paths are never modified once stored, so devices may read them from
	// any goroutine.
	outlines map[font.GID]*Path
	// builtinBase says the codes of a simple font are the program's own:
	// a symbolic Type 1 or CFF program and no /Encoding at all, so the
	// built-in encoding comes before StandardEncoding (PDF 2.0 9.6.5.2,
	// as PDFium and pdf.js read it).
	builtinBase bool
	// hasToUnicode says the font dictionary has a ToUnicode map.
	hasToUnicode bool
	// namedEncoding says /Encoding is a name, so that no code is named by
	// /Differences.
	namedEncoding bool
	// gids caches the glyph index of each code of a simple font (-1 = not
	// yet looked up).
	gids [256]int32
	// procs are the decoded glyph procedures of a Type 3 font, by name.
	procs map[string][]byte

	// enc maps characters to the codes of a simple font, for generated
	// appearances (formgen.go).
	encOnce sync.Once
	enc     map[rune]byte
}

var fontIDs atomic.Uint64

// Name returns the font's BaseFont without a subset prefix ("ABCDEF+").
func (f *Font) Name() string { return f.name }

// Text returns the characters a code stands for: the font's ToUnicode map,
// what its encoding calls the glyph, or for fonts of the Adobe CJK
// character collections what the code's CID stands for. ok is false when
// none says.
func (f *Font) Text(code int) (string, bool) {
	if f.std != nil && !f.pdf.Chosen(code) && code >= 0 && code <= 255 {
		// Symbol and ZapfDingbats: what the document does not name, the
		// built-in encoding does (not StandardEncoding, as pdffont
		// assumes).
		if f.hasToUnicode {
			if s, ok := f.pdf.Text(code); ok {
				return s, true
			}
		}
		if g, ok := f.std.Code(byte(code)); ok && g.Rune != 0 {
			return string(g.Rune), true
		}
		return "", false
	}
	return f.pdf.Text(code)
}

// Vertical reports a font written top to bottom.
func (f *Font) Vertical() bool { return f.vertical }

// Type3 reports a font whose glyphs are content streams (their Glyph has no
// Outline).
func (f *Font) Type3() bool { return f.pdf.Kind() == pdffont.Type3 }

// Metrics returns the ascent and descent (negative) as fractions of the em.
func (f *Font) Metrics() (ascent, descent float64) { return f.ascent, f.descent }

func (f *Font) composite() bool { return f.pdf.Kind() == pdffont.Composite }

// font returns the font a font resource stands for. Fonts reached through
// an indirect reference are loaded once per document.
func (d *Document) font(o pdf.Object) *Font {
	ref, isRef := o.Ref()
	if isRef && ref == helvRef {
		return d.helvetica()
	}
	if isRef && ref.Num < helvRef.Num {
		return d.fallbackFont(ref)
	}
	if isRef {
		d.fontMu.Lock()
		f, ok := d.fonts[ref]
		d.fontMu.Unlock()
		if ok {
			return f
		}
	}
	dict := d.dict(o)
	var f *Font
	if !dict.IsZero() {
		f = d.loadFont(dict)
	}
	if isRef {
		d.fontMu.Lock()
		if d.fonts == nil {
			d.fonts = map[pdf.Ref]*Font{}
		}
		if g, ok := d.fonts[ref]; ok {
			f = g // loaded concurrently
		} else {
			d.fonts[ref] = f
		}
		d.fontMu.Unlock()
	}
	return f
}

func (d *Document) loadFont(dict pdf.Dict) *Font { return d.loadFontWith(dict, nil) }

// loadFontWith is loadFont with program in place of the one the font
// embeds, when it is not nil.
func (d *Document) loadFontWith(dict pdf.Dict, program *font.Font) *Font {
	pf := pdffont.Read(d.r, dict)
	f := &Font{id: fontIDs.Add(1), pdf: pf, ascent: 0.8, descent: -0.2}
	for i := range f.gids {
		f.gids[i] = -1
	}
	if n, ok := d.name(dict.Get("BaseFont")); ok {
		f.name = string(n)
		if len(f.name) > 7 && f.name[6] == '+' {
			f.name = f.name[7:]
		}
	}
	f.hasToUnicode = !d.resolve(dict.Get("ToUnicode")).IsNull()
	_, f.namedEncoding = d.name(dict.Get("Encoding"))
	f.fontFacts(d, dict)
	if f.composite() {
		f.readCMap(d, dict)
	}
	if pf.Kind() == pdffont.Type3 {
		return f
	}
	if !f.composite() {
		f.std = stdAlphabet(f.name)
	}
	if program != nil {
		f.attach(program)
	} else if key, data, ok := pf.Program(); ok {
		if p, err := readProgram(key, data); err == nil {
			f.attach(p)
		} else {
			f.bad = true
		}
	}
	if f.program == nil {
		f.substitute(d)
	}
	if f.program != nil && !f.substituted && !f.composite() && f.pdf.Symbolic() && !isTrueType(f.program) &&
		d.resolve(dict.Get("Encoding")).IsNull() {
		f.builtinBase = true
	}
	if f.program != nil && !f.composite() && f.pdf.Symbolic() {
		// A symbolic font's codes are its own; what the program calls
		// them is the best text there is for codes the document does not
		// name.
		pf.SetFallback(func(code int) (string, bool) {
			f.mu.Lock()
			gid := f.glyphIndex(code)
			f.mu.Unlock()
			if name := f.program.GlyphName(gid); name != "" && !isTrueType(f.program) {
				return pdffont.TextOfGlyphName(name)
			}
			return "", false
		})
	}
	return f
}

func (f *Font) attach(p *font.Font) {
	f.program = p
	f.perEm = float64(p.UnitsPerEm())
	f.lineMetrics(p)
}

// lineMetrics takes the ascent and descent of p, when they are sane.
// A program without tables does not say; its lines are an em high.
func (f *Font) lineMetrics(p *font.Font) {
	a, dsc := 1.0, 0.0
	if t := p.Table("hhea"); len(t) >= 8 {
		em := float64(p.UnitsPerEm())
		a = float64(int16(binary.BigEndian.Uint16(t[4:]))) / em
		dsc = float64(int16(binary.BigEndian.Uint16(t[6:]))) / em
	}
	if a > 0 && a < 2 && dsc <= 0 && dsc > -1 {
		f.ascent, f.descent = a, dsc
	}
}

// readProgram decodes an embedded font program. FontFile is a Type 1
// program (or, from some writers, a bare CFF one), FontFile2 TrueType,
// FontFile3 a bare CFF program or a whole OpenType font.
func readProgram(key pdf.Name, data []byte) (*font.Font, error) {
	switch {
	case key == "FontFile" && !isCFF(data):
		return font.ParseType1(data)
	case key != "FontFile2":
		if p, err := parseSFNT(data); err == nil {
			return p, nil
		}
		return font.ParseCFF(data)
	}
	return parseSFNT(data)
}

// parseSFNT parses a TrueType or OpenType program, repaired where a repair
// is known (fontrepair.go).
func parseSFNT(data []byte) (*font.Font, error) {
	if first, ok := firstOfCollection(data); ok {
		data = first
	}
	data, err := soundSFNT(data)
	if err != nil {
		return nil, err
	}
	return font.Parse(data)
}

// advance returns how far the pen moves for code (a CID for a composite
// font), in em. A stand-in for a font the document gives no widths for
// moves by the AFM widths of Symbol and ZapfDingbats, or by its own
// advances (all stand-ins are metric-compatible with Helvetica, Times or
// Courier).
func (f *Font) advance(code int) float64 {
	if f.glyphWidths {
		return float64(f.program.Advance(font.GID(code))) / f.perEm
	}
	if f.pdf.HasWidth(code) || !f.substituted || f.composite() {
		return f.pdf.Width(code)
	}
	if f.stdGlyphs {
		if g, ok := f.stdGlyph(code); ok {
			return float64(g.Width) / 1000
		}
		return f.pdf.Width(code)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	w := float64(f.program.Advance(f.glyphIndex(code))) / f.perEm
	if f.stretch > 0 {
		w *= f.stretch
	}
	return w
}

// glyph returns the glyph index and the outline (in em, nil if none) of a
// code (a CID for a composite font).
func (f *Font) glyph(code int) (gid font.GID, outline *Path) {
	if f.program == nil {
		return 0, nil
	}
	sx := 1.0
	if f.stretch > 0 {
		sx = f.stretch
	}
	var target float64 // the width a standard alphabet's glyph is drawn to
	if f.stdGlyphs {
		target = f.advance(code)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	gid = f.glyphIndex(code)
	if f.partial && gid == 0 {
		return 0, nil
	}
	if p, ok := f.outlines[gid]; ok {
		return gid, p
	}
	if target > 0 {
		// Drawn to the AFM width (or the document's), as the other
		// stand-ins are metric-compatible by design.
		if a := float64(f.program.Advance(gid)) / f.perEm; a > 0 {
			sx = min(max(target/a, 0.5), 2)
		}
	}
	o := scratch.Get().(*font.Outline)
	f.program.Outline(o, gid)
	o.Embolden(float32(f.bolden * f.perEm))
	outline = outlinePath(o, sx/f.perEm, 1/f.perEm)
	scratch.Put(o)
	if f.outlines == nil {
		f.outlines = map[font.GID]*Path{}
	}
	f.outlines[gid] = outline
	return gid, outline
}

// scratch holds outlines on their way to a Path.
var scratch = sync.Pool{New: func() any { return new(font.Outline) }}

// outlinePath converts an outline in font units to a Path scaled by sx and
// sy, nil for an empty one.
func outlinePath(o *font.Outline, sx, sy float64) *Path {
	if len(o.Points) == 0 {
		return nil
	}
	p := &Path{Verbs: make([]stilus.Verb, 0, len(o.Ops)), Points: make([]stilus.Point, 0, len(o.Points))}
	pts := o.Points
	at := func(i int) (float32, float32) {
		return float32(sx * float64(pts[i].X)), float32(sy * float64(pts[i].Y))
	}
	for _, op := range o.Ops {
		switch op {
		case font.MoveTo:
			p.MoveTo(at(0))
			pts = pts[1:]
		case font.LineTo:
			p.LineTo(at(0))
			pts = pts[1:]
		case font.QuadTo:
			cx, cy := at(0)
			x, y := at(1)
			p.QuadTo(cx, cy, x, y)
			pts = pts[2:]
		case font.CubicTo:
			ax, ay := at(0)
			bx, by := at(1)
			x, y := at(2)
			p.CubicTo(ax, ay, bx, by, x, y)
			pts = pts[3:]
		case font.Close:
			p.Close()
		}
	}
	if p.Empty() {
		return nil
	}
	return p
}

// glyphIndex works out which glyph of the program a code stands for (the
// rules of the go-pdfkit/render M2 spike, measured on its corpus). f.mu is
// held.
func (f *Font) glyphIndex(code int) font.GID {
	if f.composite() {
		return f.cidGlyph(code)
	}
	if code < 0 || code > 255 {
		return 0
	}
	if g := f.gids[code]; g >= 0 {
		return font.GID(g)
	}
	gid := f.simpleGlyphIndex(code)
	f.gids[code] = int32(gid)
	return gid
}

func (f *Font) simpleGlyphIndex(code int) font.GID {
	p := f.program
	if f.stdGlyphs {
		if g, ok := f.stdGlyph(code); ok {
			return font.GID(g.GID)
		}
		return 0
	}
	if f.substituted {
		if r, ok := f.unicodeOverride(code); ok {
			if gid := p.Glyph(r); gid != 0 {
				return gid
			}
		}
	}
	if f.builtinBase {
		if gid, ok := p.GlyphByCode(byte(code)); ok {
			return gid
		}
	}
	if f.pdf.Symbolic() {
		if gid, ok := f.byChar(code); ok {
			return gid
		}
	}
	if name, ok := f.pdf.GlyphName(code); ok {
		if gid := byName(p, name); gid != 0 {
			return gid
		}
		if r, ok := pdffont.RuneOfGlyphName(name); ok {
			if gid := p.Glyph(r); gid != 0 {
				// A subset without a shape for the character, but with
				// one where the Macintosh cmap has the code: the writer
				// took its codes from there, whatever /Encoding says
				// (borb 0343.pdf).
				if !unicode.IsSpace(r) && isTrueType(p) && !draws(p, gid) {
					if g, ok := p.GlyphByCode(byte(code)); ok && draws(p, g) {
						return g
					}
				}
				return gid
			}
		}
		if isTrueType(p) {
			// The names of the 'post' table (PDF 2.0 9.6.5.4), or a
			// program without a cmap in the order of the Macintosh.
			if gid, _ := p.GlyphByName(name); gid != 0 {
				return gid
			}
			if i, ok := macGlyphIndex()[name]; ok && !p.HasCharacters() && i < p.NumGlyphs() {
				return font.GID(i)
			}
		}
	}
	if gid, ok := f.byChar(code); ok {
		return gid
	}
	if gid, ok := p.GlyphByCode(byte(code)); ok {
		return gid
	}
	return font.GID(code)
}

// draws reports whether a glyph has a shape.
func draws(p *font.Font, gid font.GID) bool {
	o := scratch.Get().(*font.Outline)
	defer scratch.Put(o)
	p.Outline(o, gid)
	return len(o.Points) > 0
}

// byName returns the glyph a CFF or Type 1 program gives a name to, 0 if
// it has none. The names of TrueType programs come after their characters.
func byName(p *font.Font, name string) font.GID {
	if isTrueType(p) {
		return 0
	}
	gid, _ := p.GlyphByName(name)
	return gid
}

// isTrueType reports a program with TrueType outlines. Only those may be
// read in the Macintosh glyph order: a Type 1 or CFF program without a
// cmap keeps its glyphs in its own order and has its own encoding.
func isTrueType(p *font.Font) bool { return !p.CFF() }

// byChar looks a code up as a character, then in the range reserved for a
// symbolic font's own glyphs. The codes of a symbolic font are those of
// the program's Macintosh cmap before that, whatever character the
// Macintosh has there (PDF 2.0 9.6.5.4).
func (f *Font) byChar(code int) (font.GID, bool) {
	p := f.program
	if f.pdf.Symbolic() && isTrueType(p) && !p.Symbolic() {
		if gid, ok := p.GlyphByCode(byte(code)); ok {
			return gid, true
		}
	}
	for _, r := range [2]rune{rune(code), rune(0xF000 + code)} {
		if gid := p.Glyph(r); gid != 0 {
			return gid, true
		}
	}
	return 0, false
}
