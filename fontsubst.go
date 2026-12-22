package cera

import (
	"math"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"github.com/go-opentype/fonts/arimo"
	"github.com/go-opentype/fonts/cousine"
	"github.com/go-opentype/fonts/tinos"
	"github.com/go-opentype/opentype"
	"github.com/timzifer/cera/internal/cmap"
	"github.com/timzifer/cera/internal/pdf"
	"github.com/timzifer/cera/internal/pdffont"

	"github.com/timzifer/cera/internal/stdfont"
)

// A PDF need not carry its fonts: the fourteen standard faces never are,
// and many files name any font and hope. Such text is drawn, in this
// order, with a program a FontProvider supplies, with the stand-ins for
// Symbol and ZapfDingbats (their own alphabets, from internal/stdfont), or
// with a stand-in chosen by name and descriptor from four families
// metric-compatible with Helvetica, Times and Courier (two for Courier:
// Courier itself and a sans serif monospace), with three more for text
// the first lack glyphs for. Widths the document gives always win, so
// lines keep their length whatever draws them.
// Composite fonts get a program only from a provider.

// FontProvider supplies programs for fonts a document names but does not
// embed: CJK fonts (see the module github.com/timzifer/cera/fonts/cjk) or
// the fonts of the system the document is shown on. Font is called once
// per font and document, possibly from several goroutines at a time.
type FontProvider interface {
	// Font returns a font program — TrueType, OpenType (CFF), a bare CFF
	// or a Type 1 font — for the font req describes, ok false for none.
	// For a composite font (req.Ordering set) it is either a CID-keyed
	// program of that character collection, whose glyphs are found by
	// CID, or any other program with a Unicode character map, whose
	// glyphs are found by the character each CID stands for.
	Font(req FontRequest) (program []byte, ok bool)
}

// FontProviders asks several providers in their order: the first that has
// a font for a request supplies it. The fonts of the machine before the
// fonts a program brings along:
//
//	cera.FontProviders{system.New(), cjk.Provider{japan1.Collection}}
type FontProviders []FontProvider

// Font implements FontProvider.
func (p FontProviders) Font(req FontRequest) ([]byte, bool) {
	for _, one := range p {
		if one == nil {
			continue
		}
		if program, ok := one.Font(req); ok {
			return program, true
		}
	}
	return nil, false
}

// FontRequest describes a font a document does not embed.
type FontRequest struct {
	// Name is the font's BaseFont without a subset prefix, as the document
	// spells it ("Arial,Bold", "MS-Mincho").
	Name string
	// Registry, Ordering and Supplement are the character collection of a
	// composite font ("Adobe", "Japan1", 6), empty for a simple font.
	Registry, Ordering string
	Supplement         int
	// Vertical is a composite font written top to bottom.
	Vertical bool
	// The style, from the name and the font descriptor.
	Serif, FixedPitch, Symbolic, Bold, Italic bool
	// Weight is the descriptor's /FontWeight (400 regular, 700 bold), 0 if
	// it gives none.
	Weight int
}

// OpenOptions are the options of OpenWith.
type OpenOptions struct {
	// Password opens an encrypted document: its user password, or the
	// owner password, which lifts the restrictions of
	// [Document.Permissions]. The empty password is tried when none is
	// given; [ErrPassword] says that the document needs another.
	Password string
	// Fonts supplies programs for fonts the document does not embed; nil
	// for the built-in stand-ins only.
	Fonts FontProvider
	// NaiveCMYK converts DeviceCMYK, and ICCBased spaces of four
	// components, with R = (1-C)(1-K) and its like instead of through a
	// press profile, for callers who want the device values: fills,
	// strokes, shadings and images. It takes precedence over CMYKProfile
	// and over the document's output intent.
	NaiveCMYK bool
	// CMYKProfile, if set, is an ICC profile (CMYK; lut8, lut16 or
	// lutAtoB tables; Lab or XYZ connection space) that DeviceCMYK, and
	// ICCBased spaces of four components whose own profile cera cannot
	// read, are converted through instead of the bundled one (CGATS TR
	// 005, SWOP), relative colorimetric with black point compensation.
	// Documents opened with the same profile share its tables. It takes
	// precedence over the document's output intent.
	CMYKProfile []byte
	// IgnoreOutputIntent converts DeviceCMYK through the bundled profile
	// also in a document that names the printing condition its device
	// colours are meant for. Without it, DeviceCMYK is converted through
	// the CMYK profile of the document's output intent (/OutputIntents of
	// the catalogue: PDF/X, PDF/A, PDF/E), as Acrobat and MuPDF do: a file
	// made for uncoated paper or for newsprint is shown with those
	// colours. A page with output intents of its own (PDF 2.0) converts
	// through its own profile. PDFium does not use output intents.
	IgnoreOutputIntent bool
	// ImageCacheBytes bounds the decoded images the document keeps for
	// the next page that shows them: 0 means 256 MB, a negative number
	// none, for a thumbnailer that draws each page once. An image larger
	// than the bound is decoded for each page that is recorded with it.
	ImageCacheBytes int64
	// StreamCacheBytes bounds the decoded streams the document keeps —
	// the content of pages, forms, Type 3 glyphs, functions: 0 means
	// 64 MB, a negative number none.
	StreamCacheBytes int64
	// Cache, if set, keeps the decoded images and streams of the document
	// with those of the other documents opened with it, under its one
	// bound; ImageCacheBytes and StreamCacheBytes are ignored. See
	// [NewCache].
	Cache *Cache
}

// Font descriptor flags.
const (
	flagFixedPitch = 1 << 0
	flagSerif      = 1 << 1
	flagSymbolic   = 1 << 2
	flagItalic     = 1 << 6
	flagForceBold  = 1 << 18
)

// request describes the font for a FontProvider and the stand-ins.
func (f *Font) request(d *Document) FontRequest {
	req := FontRequest{
		Name: f.name, Registry: f.registry, Ordering: f.ordering,
		Supplement: f.supplement, Vertical: f.vertical,
	}
	desc := f.pdf.Descriptor()
	flags, _ := d.num(desc.Get("Flags"))
	fl := int(flags)
	lower := strings.ToLower(f.name)
	req.Serif = fl&flagSerif != 0
	req.FixedPitch = fl&flagFixedPitch != 0
	req.Symbolic = fl&flagSymbolic != 0
	if w, ok := d.num(desc.Get("FontWeight")); ok && w >= 100 && w <= 1000 {
		req.Weight = int(w)
	}
	req.Bold = fl&flagForceBold != 0 || req.Weight >= 600 || hasAny(lower, boldWords)
	if !req.Bold && req.Weight == 0 && !hasAny(lower, lightWords) {
		if w, ok := d.num(desc.Get("StemV")); ok && w >= 120 {
			req.Bold = true
		}
	}
	req.Italic = fl&flagItalic != 0 || hasAny(lower, italicWords)
	if a, ok := d.num(desc.Get("ItalicAngle")); ok && math.Abs(a) >= 4 && math.Abs(a) < 45 {
		req.Italic = true
	}
	return req
}

var (
	boldWords   = []string{"bold", "black", "heavy", "demi", ",bd", "-bd"}
	lightWords  = []string{"light", "thin", "hairline"}
	italicWords = []string{"italic", "oblique", "slanted", "kursiv", ",it", "-it"}
)

func hasAny(s string, words []string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// substitute gives a font without a usable program one from the provider
// or a stand-in.
func (f *Font) substitute(d *Document) {
	req := f.request(d)
	if p := d.fontProvider; p != nil {
		if data, ok := p.Font(req); ok && len(data) > 0 {
			if prog := parseProgram(data); prog != nil {
				prog = atWeight(data, prog, req)
				f.attach(prog)
				f.substituted = true
				f.byUnicode = f.composite() && !prog.IsCIDKeyed()
				return
			}
		}
	}
	if f.composite() {
		// Glyphs addressed by number: a stand-in draws them only when it is
		// known which characters they are.
		f.compositeStandIn(d, req)
		return
	}
	if f.std != nil {
		if prog := stdProgram(f.std); prog != nil {
			f.attach(prog)
			f.substituted = true
			f.stdGlyphs = true
		}
		return
	}
	f.standIn(req, stretchOf(d, f.pdf.Descriptor()))
}

// A provider's font may be a variable one, and the default of a variable
// font is what its designer drew first, not what a document means: Noto
// Sans JP, SC and KR, the fonts of fonts/cjk, are Thin there. So a program
// with a weight axis is used at the weight the document asks for: that of
// the descriptor, 700 for a bold font and 400 for any other, within what
// the axis has. An embedded variable font stays as it is: its writer
// meant the default.
//
// Baking an instance is work — a quarter of a second for a CJK font — and
// the result as large as the font, so the last few are kept, by the
// program and the weight: the documents of a process share them where
// the provider hands out the same bytes, as fonts/cjk does.

// instanceKey tells the instances apart: the bytes of the program, by
// where they are, and the weight.
type instanceKey struct {
	data   *byte
	size   int
	weight int
}

type instanceEntry struct {
	once sync.Once
	prog *opentype.Font
}

// maxInstances is how many instances of variable fonts are kept.
const maxInstances = 8

var instances struct {
	sync.Mutex
	m     map[instanceKey]*instanceEntry
	order []instanceKey // oldest first
}

// atWeight returns the program p, parsed from data, at the weight req asks
// for: p itself unless it is a variable font whose default is another.
func atWeight(data []byte, p *opentype.Font, req FontRequest) *opentype.Font {
	want := 400.0
	switch {
	case req.Weight != 0:
		want = float64(req.Weight)
	case req.Bold:
		want = 700
	}
	for _, a := range p.Axes() {
		if a.Tag != "wght" {
			continue
		}
		want = min(max(want, a.Min), a.Max)
		if want == a.Default {
			return p
		}
		key := instanceKey{unsafe.SliceData(data), len(data), int(want)}
		instances.Lock()
		e := instances.m[key]
		if e == nil {
			if instances.m == nil {
				instances.m = map[instanceKey]*instanceEntry{}
			}
			if len(instances.order) >= maxInstances {
				delete(instances.m, instances.order[0])
				instances.order = instances.order[1:]
			}
			e = &instanceEntry{}
			instances.m[key] = e
			instances.order = append(instances.order, key)
		}
		instances.Unlock()
		e.once.Do(func() {
			// A font that cannot be instanced (variable CFF) is used as
			// it is.
			e.prog = p
			if q, err := p.Instance(map[string]float64{"wght": want}); err == nil {
				e.prog = q
			}
		})
		return e.prog
	}
	return p
}

// parseProgram reads a program a provider supplied, whatever its format.
func parseProgram(data []byte) *opentype.Font {
	if p, err := opentype.Parse(data); err == nil {
		return p
	}
	if p, err := opentype.ParseCFF(data); err == nil {
		return p
	}
	if p, err := opentype.ParseType1(data); err == nil {
		return p
	}
	return nil
}

// baseKey reduces a font name to what identifies its family: the part
// before a style suffix (",Bold", "-Italic"), in lower case, letters and
// digits only, without the foundry's suffixes ("PSMT", "MT", "Std").
func baseKey(name string) string {
	if i := strings.IndexAny(name, ",-"); i > 0 {
		name = name[:i]
	}
	var b strings.Builder
	for _, c := range strings.ToLower(name) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
		}
	}
	k := b.String()
	for _, suf := range []string{"psmt", "mt", "ps", "std", "pro", "lt"} {
		if len(k) > len(suf)+3 && strings.HasSuffix(k, suf) {
			k = k[:len(k)-len(suf)]
		}
	}
	return k
}

// stdAlphabet returns the standard font with its own alphabet a name
// stands for: Symbol or ZapfDingbats.
func stdAlphabet(name string) *stdfont.Font {
	switch k := baseKey(name); {
	case k == "symbol":
		return stdfont.Symbol
	case strings.Contains(k, "dingbats"):
		return stdfont.ZapfDingbats
	}
	return nil
}

var stdPrograms sync.Map // *stdfont.Font → *opentype.Font

func stdProgram(s *stdfont.Font) *opentype.Font {
	if p, ok := stdPrograms.Load(s); ok {
		return p.(*opentype.Font)
	}
	p, err := opentype.Parse(s.Program())
	if err != nil {
		return nil
	}
	got, _ := stdPrograms.LoadOrStore(s, p)
	return got.(*opentype.Font)
}

// stdGlyph is the glyph of the standard alphabet a code shows: the one the
// document names, or the one of the built-in encoding.
func (f *Font) stdGlyph(code int) (*stdfont.Glyph, bool) {
	if code < 0 || code > 255 {
		return nil, false
	}
	if f.pdf.Chosen(code) {
		if name, ok := f.pdf.GlyphName(code); ok {
			if g, ok := f.std.Glyph(name); ok {
				return g, true
			}
		}
	}
	return f.std.Code(byte(code))
}

type standIn struct {
	once sync.Once
	ttf  []byte
	font *opentype.Font
	// bolden thickens the strokes, in em (see Font.bolden).
	bolden float64
}

func (s *standIn) get() *opentype.Font {
	s.once.Do(func() {
		if len(s.ttf) > 0 {
			s.font, _ = opentype.Parse(s.ttf)
		}
	})
	return s.font
}

// family holds regular, bold, italic and bold italic.
type family [4]standIn

// The stand-ins are TeX Gyre Heros, Termes and Cursor, the shapes of
// Helvetica, Times and Courier that PDFium and MuPDF draw too, and Cousine
// for monospaced faces without serifs. Arimo, Tinos and Cousine (Arial,
// Times New Roman and Courier New metrics) take over for fonts whose
// characters TeX Gyre lacks: it has no Cyrillic.
var (
	sansFamily  = family{{ttf: stdfont.HelveticaRegular}, {ttf: stdfont.HelveticaBold}, {ttf: stdfont.HelveticaItalic}, {ttf: stdfont.HelveticaBoldItalic}}
	serifFamily = family{{ttf: stdfont.TimesRegular}, {ttf: stdfont.TimesBold}, {ttf: stdfont.TimesItalic}, {ttf: stdfont.TimesBoldItalic}}
	// Cursor's regular strokes (41 units) are thinner than Courier's (51)
	// and than those of the faces PDFium and MuPDF draw.
	courierFamily = family{{ttf: stdfont.CourierRegular, bolden: courierBolden}, {ttf: stdfont.CourierBold},
		{ttf: stdfont.CourierItalic, bolden: courierBolden}, {ttf: stdfont.CourierBoldItalic}}

	arimoFamily = family{{ttf: arimo.TTF}, {ttf: arimo.Bold}, {ttf: arimo.Italic}, {ttf: arimo.BoldItalic}}
	tinosFamily = family{{ttf: tinos.TTF}, {ttf: tinos.Bold}, {ttf: tinos.Italic}, {ttf: tinos.BoldItalic}}
	monoFamily  = family{{ttf: cousine.TTF}, {ttf: cousine.Bold}, {ttf: cousine.Italic}, {ttf: cousine.BoldItalic}}
)

// fontClass is how a stand-in draws a family: which one, which takes
// over when it lacks characters the font has, and how much narrower or
// wider.
type fontClass struct {
	fam, fallback *family
	stretch       float64 // 0: 1
}

var (
	sans    = fontClass{fam: &sansFamily, fallback: &arimoFamily}
	serif   = fontClass{fam: &serifFamily, fallback: &tinosFamily}
	mono    = fontClass{fam: &monoFamily}
	courier = fontClass{fam: &courierFamily, fallback: &monoFamily}
)

func narrow(c fontClass, s float64) fontClass { c.stretch = s; return c }

// knownFonts maps the families most often named without being embedded to
// a class, by baseKey. A key also matches names it is a prefix of
// ("helveticaneue" matches "HelveticaNeueLTStd-Roman"); the longest wins.
var knownFonts = map[string]fontClass{
	// Sans serif.
	"helvetica": sans, "arial": sans, "arialnarrow": narrow(sans, 0.82),
	"helveticanarrow": narrow(sans, 0.82), "helveticaneue": sans,
	"helveticacondensed": narrow(sans, 0.82), "arialunicode": sans,
	"calibri": narrow(sans, 0.9), "verdana": sans, "tahoma": sans,
	"segoeui": sans, "trebuchet": sans, "centurygothic": sans,
	"franklingothic": sans, "futura": sans, "gillsans": sans, "lucidasans": sans,
	"lucidagrande": sans, "myriad": sans, "frutiger": sans, "univers": sans,
	"candara": sans, "corbel": sans, "liberationsans": sans, "dejavusans": sans,
	"opensans": sans, "roboto": sans, "lato": sans, "sourcesans": sans,
	"notosans": sans, "microsoftsansserif": sans,
	"msreferencesansserif": sans, "agaramond": serif, "avenir": sans,
	"bahnschrift": narrow(sans, 0.9), "aptos": sans, "ebrima": sans,
	"meta": sans, "dinpro": sans, "din": sans, "officinasans": sans,
	"rotis": sans, "syntax": sans, "thesans": sans, "stonesans": sans,
	"impact": narrow(sans, 0.75), "haettenschweiler": narrow(sans, 0.7),
	"agencyfb": narrow(sans, 0.7), "arialblack": sans,
	// Serif.
	"times": serif, "timesnewroman": serif, "timesroman": serif,
	"cambria": serif, "georgia": serif, "garamond": serif, "bookantiqua": serif,
	"palatino": serif, "palatinolinotype": serif, "bookman": serif,
	"bookmanoldstyle": serif, "centuryschoolbook": serif, "century": serif,
	"constantia": serif, "minion": serif, "baskerville": serif, "didot": serif,
	"bodoni": serif, "caslon": serif, "charter": serif, "utopia": serif,
	"liberationserif": serif, "dejavuserif": serif, "sylfaen": serif,
	"bembo": serif, "sabon": serif, "janson": serif, "plantin": serif,
	"stempelgaramond": serif, "adobegaramond": serif, "goudy": serif,
	"rockwell": serif, "lucidabright": serif, "notoserif": serif,
	"sourceserif": serif, "newcenturyschlbk": serif, "newcenturyschoolbook": serif,
	"perpetua": serif, "calisto": serif, "cochin": serif, "hoefler": serif,
	"timesnewromancondensed": narrow(serif, 0.82),
	// Monospaced.
	"courier": courier, "couriernew": courier, "prestige": courier, "consolas": mono, "lucidaconsole": mono,
	"lucidasanstypewriter": mono, "monaco": mono, "menlo": mono,
	"andalemono": mono, "liberationmono": mono, "dejavusansmono": mono,
	"sourcecodepro": mono, "sourcecode": mono, "inconsolata": mono,
	"lettergothic": mono, "ocrb": mono, "ocra": mono,
	"cascadia": mono, "cascadiacode": mono, "cascadiamono": mono,
	"firacode": mono, "firamono": mono, "jetbrainsmono": mono, "msgothic": mono,
	"orator": mono, "notomono": mono, "robotomono": mono, "ubuntumono": mono,
}

// knownKeys are the keys of knownFonts, longest first, for prefix matches.
var knownKeys = func() []string {
	keys := make([]string, 0, len(knownFonts))
	for k := range knownFonts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	return keys
}()

// classOf finds the class of a font: by its name in knownFonts, by words
// in its name, then by its descriptor.
func classOf(req FontRequest) fontClass {
	lower := strings.ToLower(req.Name)
	c := knownClass(baseKey(req.Name))
	if c.fam == nil {
		switch {
		case strings.Contains(lower, "courier") || strings.Contains(lower, "typewriter"):
			c = courier
		case strings.Contains(lower, "mono") || strings.Contains(lower, "consol"):
			c = mono
		case strings.Contains(lower, "sans") || strings.Contains(lower, "gothic") ||
			strings.Contains(lower, "grotesk") || strings.Contains(lower, "grotesque"):
			c = sans
		case strings.Contains(lower, "times") || strings.Contains(lower, "roman") ||
			strings.Contains(lower, "serif") || strings.Contains(lower, "book") ||
			strings.Contains(lower, "antiqua") || strings.Contains(lower, "mincho"):
			c = serif
		case req.FixedPitch:
			// What PDFium and MuPDF draw such fonts with.
			c = courier
		case req.Serif:
			c = serif
		default:
			c = sans
		}
	}
	if c.stretch == 0 && hasAny(lower, []string{"narrow", "condensed", "compressed"}) && !strings.Contains(lower, "semicond") {
		c.stretch = 0.82
	}
	return c
}

// knownClass looks a baseKey up in knownFonts, exactly or by its longest
// known prefix; the zero fontClass if neither.
func knownClass(k string) fontClass {
	if c, ok := knownFonts[k]; ok {
		return c
	}
	for _, key := range knownKeys {
		if len(key) >= 4 && strings.HasPrefix(k, key) {
			return knownFonts[key]
		}
	}
	return fontClass{}
}

// stretchOf reads /FontStretch.
func stretchOf(d *Document, desc pdf.Dict) float64 {
	n, _ := d.name(desc.Get("FontStretch"))
	switch n {
	case "UltraCondensed":
		return 0.6
	case "ExtraCondensed":
		return 0.7
	case "Condensed":
		return 0.82
	case "SemiCondensed":
		return 0.9
	case "SemiExpanded":
		return 1.1
	case "Expanded":
		return 1.2
	case "ExtraExpanded":
		return 1.3
	case "UltraExpanded":
		return 1.4
	}
	return 0
}

// standIn gives a simple font without a usable program one of the
// families; stretch is the descriptor's /FontStretch (0: none).
func (f *Font) standIn(req FontRequest, stretch float64) {
	c := classOf(req)
	i := 0
	if req.Bold {
		i |= 1
	}
	if req.Italic {
		i |= 2
	}
	s := &c.fam[i]
	if c.fallback != nil {
		// Without TeX Gyre (cera_nogyre), the fallback draws everything.
		if p := s.get(); p == nil {
			s = &c.fallback[i]
		} else if n := f.lacking(p); n > 0 {
			if q := c.fallback[i].get(); q != nil && f.lacking(q) < n {
				s = &c.fallback[i]
			}
		}
	}
	p := s.get()
	if p == nil {
		return
	}
	f.attach(p)
	if c.fallback != nil {
		// TeX Gyre's ascent (1.15 em for Heros) is far above the cap
		// height; the fallbacks' keep text fields and text boxes as they
		// are.
		if q := c.fallback[i].get(); q != nil {
			f.lineMetrics(q)
		}
	}
	f.substituted = true
	f.bolden = s.bolden
	switch {
	case c.stretch > 0:
		f.stretch = c.stretch
	case stretch > 0:
		f.stretch = stretch
	}
}

// compositeStandIn gives a composite font the stand-in of its family with
// the widest repertoire, when the characters its codes show are known:
// from the character collection of a CJK font, or for Identity codes from
// the document's ToUnicode map, as of a Word document's Arial left out of
// the file. The stand-ins have no CJK characters; those stay undrawn and
// are counted as before (partial).
func (f *Font) compositeStandIn(d *Document, req FontRequest) {
	collection := cmap.Collection(f.ordering) != ""
	if f.cmap == nil || !collection && (!f.cmap.IsIdentity() || !f.hasToUnicode) {
		return
	}
	c := classOf(req)
	fam := c.fam
	if c.fallback != nil {
		fam = c.fallback
	}
	i := 0
	if req.Bold {
		i |= 1
	}
	if req.Italic {
		i |= 2
	}
	p := fam[i].get()
	if p == nil {
		return
	}
	drawable := collection
	if !drawable {
		for s := range f.pdf.UnicodeText() {
			r, _ := utf8.DecodeRuneInString(s)
			if gid, ok := p.GlyphIndex(r); ok && gid != 0 {
				drawable = true
				break
			}
		}
	}
	if !drawable {
		return
	}
	f.attach(p)
	f.substituted = true
	f.byUnicode = true
	f.partial = true
	f.bolden = fam[i].bolden
	if c.stretch > 0 {
		f.stretch = c.stretch
	} else if s := stretchOf(d, f.pdf.Descriptor()); s > 0 {
		f.stretch = s
	}
}

// unicodeOverride is the character the ToUnicode map gives a code of a
// simple font whose name comes only from the base encoding: a writer that
// put Cyrillic letters into a font with WinAnsiEncoding says so there, and
// a stand-in, unlike the font meant, is found by character.
func (f *Font) unicodeOverride(code int) (rune, bool) {
	if !f.hasToUnicode || f.pdf.Chosen(code) && !f.namedEncoding {
		return 0, false
	}
	s, ok := f.pdf.ToUnicode(code)
	if !ok {
		return 0, false
	}
	r, n := utf8.DecodeRuneInString(s)
	return r, n == len(s) && unicode.Is(unicode.Cyrillic, r)
}

// lacking counts the codes of the font, those with a glyph name or all
// of a symbolic font, that p has no glyph for.
func (f *Font) lacking(p *opentype.Font) int {
	has := func(r rune) bool {
		gid, ok := p.GlyphIndex(r)
		return ok && gid != 0
	}
	n := 0
	for code := range 256 {
		name, named := f.pdf.GlyphName(code)
		named = named && name != ".notdef"
		symbolic := f.pdf.Symbolic()
		if !named && !symbolic {
			continue
		}
		if r, ok := f.unicodeOverride(code); ok {
			if !has(r) {
				n++
			}
			continue
		}
		if symbolic && (has(rune(code)) || has(rune(0xF000+code))) {
			continue
		}
		if named {
			if gid, ok := p.GlyphIndexByName(name); ok && gid != 0 {
				continue
			}
			if r, ok := pdffont.RuneOfGlyphName(name); ok && has(r) {
				continue
			}
		}
		n++
	}
	return n
}

// missingKey is the Stats.Unsupported key of text in a font nothing could
// be found for: font-missing, or for a composite font font-missing- and
// its character collection ("font-missing-japan1"), so the report splits
// it by script.
func (f *Font) missingKey() string {
	if !f.composite() {
		return "font-missing"
	}
	switch strings.ToLower(f.ordering) {
	case "japan1":
		return "font-missing-japan1"
	case "gb1":
		return "font-missing-gb1"
	case "cns1":
		return "font-missing-cns1"
	case "korea1", "kr":
		return "font-missing-korea1"
	}
	return "font-missing-cid"
}

// courierBolden is how much the regular and italic Courier stand-ins are
// thickened, in em.
const courierBolden = 0.010

// embolden thickens an outline by strength (in its units), as FreeType's
// FT_Outline_Embolden does: every point moves outwards along the bisector
// of the normals of the edges meeting there, so far that both edges move
// by strength/2. Control points move like on-curve points. Which side is
// outwards follows from the orientation of the whole outline, so counters
// shrink as strokes grow.
func embolden(segs []opentype.Segment, strength float64) []opentype.Segment {
	type ref struct{ seg, slot int }
	var contours [][]ref
	var cur []ref
	flush := func() {
		if len(cur) > 2 {
			contours = append(contours, cur)
		}
		cur = nil
	}
	for i, g := range segs {
		switch g.Op {
		case opentype.SegMoveTo:
			flush()
			cur = append(cur, ref{i, 0})
		case opentype.SegLineTo:
			cur = append(cur, ref{i, 0})
		case opentype.SegQuadTo:
			cur = append(cur, ref{i, 0}, ref{i, 1})
		case opentype.SegClose:
			flush()
		}
	}
	flush()
	at := func(r ref) opentype.Point { return segs[r.seg].P[r.slot] }

	var area float64
	for _, c := range contours {
		for i := range c {
			a, b := at(c[i]), at(c[(i+1)%len(c)])
			area += a.X*b.Y - b.X*a.Y
		}
	}
	// Outwards is to the right of the direction of travel when the outer
	// contours run counterclockwise (y up), to the left otherwise.
	sign := 1.0
	if area < 0 {
		sign = -1
	}
	out := make([]opentype.Segment, len(segs))
	copy(out, segs)
	half := strength / 2
	for _, c := range contours {
		n := len(c)
		for i := range c {
			p := at(c[i])
			var prev, next opentype.Point
			okPrev, okNext := false, false
			for j := 1; j < n && !okPrev; j++ {
				prev = at(c[(i-j+n)%n])
				okPrev = prev != p
			}
			for j := 1; j < n && !okNext; j++ {
				next = at(c[(i+j)%n])
				okNext = next != p
			}
			if !okPrev || !okNext {
				continue
			}
			ix, iy := p.X-prev.X, p.Y-prev.Y
			ox, oy := next.X-p.X, next.Y-p.Y
			il, ol := math.Hypot(ix, iy), math.Hypot(ox, oy)
			n1x, n1y := sign*iy/il, -sign*ix/il
			n2x, n2y := sign*oy/ol, -sign*ox/ol
			// Moving by (n1+n2)·k moves each edge by (1+n1·n2)·k; limit the
			// miter of sharp spikes.
			k := half / max(1+n1x*n2x+n1y*n2y, 0.25)
			out[c[i].seg].P[c[i].slot] = opentype.Point{X: p.X + (n1x+n2x)*k, Y: p.Y + (n1y+n2y)*k}
		}
	}
	return out
}
