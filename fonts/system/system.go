// Package system supplies the fonts installed on the machine for fonts a
// PDF names but does not embed, to cera through its FontProvider:
//
//	doc, err := cera.OpenWith(data, cera.OpenOptions{
//		Fonts: cera.FontProviders{system.New(), cjk.Provider{japan1.Collection}},
//	})
//
// A document that asks for "Segoe UI" or "MS Mincho" on a machine that has
// them gets them. A font is found by the name the document spells —
// "Arial,Bold", "ArialMT", "Arial-BoldMT" — or by its family with the
// weight and slope asked for, and never by a font of another family:
// where the machine does not have the family, cera's stand-ins and the
// providers after this one do better.
//
// The font directories of the platform are read on first use, once for a
// Provider, by forma/system: that knows where fonts are and what they are
// called, and this package how documents spell their names. On js/wasm
// there are none.
//
// This module is separate from cera's because what it does depends on the
// machine: a page drawn with it is not the same everywhere.
package system

import (
	"cmp"
	"encoding/binary"
	"io"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/timzifer/cera"
	"github.com/timzifer/forma/system"
)

// Face is a font of the machine: a file, or one face of a collection.
type Face struct {
	// File is the font file, and Index the face in it when it is a
	// collection (.ttc), else 0.
	File  string
	Index int
	// PostScript is the PostScript name ("Arial-BoldMT"), Family and Style
	// the family and the style in it ("Arial", "Bold"), Full the full name
	// ("Arial Bold").
	PostScript, Family, Style, Full string
	// Weight is the weight class, 400 for regular and 700 for bold, and
	// Italic says that the face is slanted. A variable font has the weight
	// nearest to regular that it can be drawn at.
	Weight int
	Italic bool

	weights [2]int // the lightest and the boldest
}

// Provider is a cera.FontProvider of the fonts in some directories. The
// zero Provider has none; New returns that of the machine. It is safe for
// concurrent use.
type Provider struct {
	fonts *system.Fonts

	once     sync.Once
	faces    []Face
	byName   map[string]int   // PostScript and full names, folded
	byFamily map[string][]int // families, folded
}

// New returns the provider of the fonts installed on the machine: in the
// font directories of the platform, the user's among them.
func New() *Provider { return &Provider{fonts: system.New()} }

// NewDirs returns a provider of the fonts in dirs and the directories
// below them.
func NewDirs(dirs ...string) *Provider { return &Provider{fonts: system.NewDirs(dirs...)} }

// Faces returns the fonts the provider found, in the order of their
// files. It reads the directories when they were not read yet.
func (p *Provider) Faces() []Face {
	p.load()
	return slices.Clone(p.faces)
}

func (p *Provider) load() {
	p.once.Do(func() {
		p.byName, p.byFamily = map[string]int{}, map[string][]int{}
		if p.fonts == nil {
			return
		}
		for i, f := range p.fonts.Faces() {
			lo, hi := int(f.Weight[0]), int(f.Weight[1])
			p.faces = append(p.faces, Face{File: f.File, Index: f.Index, PostScript: f.PostScript, Family: f.Family, Style: f.Style, Full: f.Full,
				Weight: min(max(400, lo), hi), Italic: f.Italic, weights: [2]int{lo, hi}})
			// The first of two fonts of one name stays: the system's
			// directories come before the user's.
			for _, name := range []string{f.PostScript, f.Full, f.Family + " " + f.Style} {
				if k := fold(name); k != "" {
					if _, ok := p.byName[k]; !ok {
						p.byName[k] = i
					}
				}
			}
			if k := fold(f.Family); k != "" {
				p.byFamily[k] = append(p.byFamily[k], i)
			}
		}
	})
}

// off returns by how much the weight of a face misses one.
func (f *Face) off(weight int) int { return max(f.weights[0]-weight, weight-f.weights[1], 0) }

// fold returns a name as names are compared: without case, spaces,
// hyphens, commas and underscores.
func fold(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ', '-', ',', '_':
			return -1
		}
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

// styleWords are what the names of fonts say of their style, the longer
// first; each with the weight it means (0: none) and whether it slants.
var styleWords = []struct {
	word   string
	weight int
	italic bool
}{
	{"bolditalic", 700, true}, {"boldoblique", 700, true}, {"semibold", 600, false}, {"demibold", 600, false},
	{"extrabold", 800, false}, {"ultrabold", 800, false}, {"extralight", 200, false}, {"ultralight", 200, false},
	{"regular", 400, false}, {"italic", 0, true}, {"oblique", 0, true}, {"medium", 500, false}, {"roman", 400, false},
	{"normal", 400, false}, {"light", 300, false}, {"black", 900, false}, {"heavy", 900, false}, {"thin", 100, false},
	{"bold", 700, false}, {"demi", 600, false}, {"book", 400, false},
}

// split takes the name of a font as a document spells it apart: the
// family, folded, and what the name says of the style.
func split(name string) (family string, weight int, italic bool) {
	s := fold(name)
	// What vendors put after their names: Arial*MT*, TimesNewRoman*PS*MT.
	s = strings.TrimSuffix(s, "mt")
	for changed := true; changed; {
		changed = false
		for _, w := range styleWords {
			if strings.HasSuffix(s, w.word) && len(s) > len(w.word) {
				s = s[:len(s)-len(w.word)]
				weight, italic, changed = max(weight, w.weight), italic || w.italic, true
			}
		}
	}
	return strings.TrimSuffix(strings.TrimSuffix(s, "mt"), "ps"), weight, italic
}

// Font implements cera.FontProvider: the font of the machine req names,
// or the face of its family that is nearest in weight and has its slope.
func (p *Provider) Font(req cera.FontRequest) ([]byte, bool) {
	f, ok := p.Match(req)
	if !ok {
		return nil, false
	}
	prog, err := f.Program()
	return prog, err == nil
}

// Match returns the face Font supplies for req.
func (p *Provider) Match(req cera.FontRequest) (Face, bool) {
	p.load()
	if i, ok := p.byName[fold(req.Name)]; ok {
		return p.faces[i], true
	}
	family, weight, italic := split(req.Name)
	italic = italic || req.Italic
	switch {
	case weight != 0:
	case req.Weight != 0:
		weight = req.Weight
	case req.Bold:
		weight = 700
	default:
		weight = 400
	}
	faces := p.byFamily[family]
	if len(faces) == 0 {
		// "TimesNewRomanPS" is the family "Times New Roman".
		faces = p.byFamily[strings.TrimSuffix(family, "ps")]
	}
	if len(faces) == 0 {
		return Face{}, false
	}
	best := slices.MinFunc(faces, func(a, b int) int {
		fa, fb := p.faces[a], p.faces[b]
		// The slope first, then the weight; of two as near, the lighter
		// for a light request and the bolder for a bold one.
		return cmp.Or(
			cmp.Compare(btoi(fa.Italic != italic), btoi(fb.Italic != italic)),
			cmp.Compare(fa.off(weight), fb.off(weight)),
			cmp.Compare(abs(fa.Weight-400), abs(fb.Weight-400)),
		)
	})
	return p.faces[best], true
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func abs(v int) int { return max(v, -v) }

// Program returns the font program of the face: its file, or for a face
// of a collection a font file made of its tables.
func (f Face) Program() ([]byte, error) {
	data, err := os.ReadFile(f.File)
	if err != nil || len(data) < 12 || string(data[:4]) != "ttcf" {
		return data, err
	}
	at := 12 + 4*f.Index
	if at+4 > len(data) {
		return nil, io.ErrUnexpectedEOF
	}
	return extract(data, int64(binary.BigEndian.Uint32(data[at:])))
}

// An sfnt file: a directory of tables, each a tag, a checksum, an offset
// and a length; a collection is several directories over shared tables.

// extract makes a font file of the face of a collection whose table
// directory is at off: the directory with the tables it names, one after
// another.
func extract(data []byte, off int64) ([]byte, error) {
	if off < 0 || off+12 > int64(len(data)) {
		return nil, io.ErrUnexpectedEOF
	}
	n := int(binary.BigEndian.Uint16(data[off+4:]))
	if off+12+16*int64(n) > int64(len(data)) {
		return nil, io.ErrUnexpectedEOF
	}
	out := slices.Clone(data[off : off+12+16*int64(n)])
	for i := range n {
		rec := 12 + 16*i
		at, length := int64(binary.BigEndian.Uint32(out[rec+8:])), int64(binary.BigEndian.Uint32(out[rec+12:]))
		if at < 0 || at+length > int64(len(data)) {
			return nil, io.ErrUnexpectedEOF
		}
		for len(out)%4 != 0 {
			out = append(out, 0)
		}
		binary.BigEndian.PutUint32(out[rec+8:], uint32(len(out)))
		out = append(out, data[at:at+length]...)
	}
	return out, nil
}
