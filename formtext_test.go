package cera

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"github.com/timzifer/cera/internal/stdfont"
	"github.com/timzifer/forma/fonts/notosans"
	"github.com/timzifer/forma/fonts/notosansarabic"
	"github.com/timzifer/forma/fonts/notosansdevanagari"
	"github.com/timzifer/forma/segment"
)

// TestCanvasShaping draws text that needs shaping and reads it back.
func TestCanvasShaping(t *testing.T) {
	load := func(b []byte) *CanvasFont {
		f, err := NewCanvasFont(b)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	helv, _ := StandardFont("Helvetica")
	arabic, latin := load(notosansarabic.TTF), load(notosans.TTF)
	tests := []struct {
		f *CanvasFont
		s string
	}{
		{arabic, "السلام عليكم"},
		{arabic, "كِتَابٌ لا (٢٣)"},
		{load(notosansdevanagari.TTF), "हिन्दी क्षत्रिय कार्य"},
		{latin, "office AVATAR Straße"},
		{latin, "a\u0323\u0301 (x) q\u0301"},
		// Helvetica has no Hebrew. Its brackets are mirrored.
		{helv, "שלום (abc) 123 עולם"},
		{helv, "(שלום) «x»"},
		{helv, "Zu\u0308rich"},
	}
	if stdfont.Gyre {
		tests = append(tests, tests[3])
		tests[len(tests)-1].f = load(stdfont.HelveticaRegular)
	}
	e := NewEditor()
	// Two pages, so that a glyph showing two things does so across them.
	for page := range 2 {
		if err := e.AddPage(page, 500, 500); err != nil {
			t.Fatal(err)
		}
		if err := e.Draw(page, true, func(c *Canvas) {
			for i, tt := range tests {
				w := c.DrawText(tt.s, 20, 30+float64(i)*50, tt.f, 24, black)
				if want := tt.f.Width(tt.s, 24); w <= 0 || math.Abs(w-want) > 1e-9 {
					t.Errorf("%q: drawn %v wide, measured %v", tt.s, w, want)
				}
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	out := editSave(t, e)
	if !bytes.Equal(out, editSave(t, e)) {
		t.Error("a second save writes another file")
	}
	d := editOpen(t, out)
	for page := range 2 {
		var got []string
		for l := range strings.SplitSeq(pageString(t, d, page), "\n") {
			if l != "" {
				got = append(got, l)
			}
		}
		if len(got) != len(tests) {
			t.Fatalf("%d lines, want %d: %q", len(got), len(tests), got)
		}
		for i, tt := range tests {
			want := strings.ReplaceAll(tt.s, "u\u0308", "ü")
			if got[i] != want {
				t.Errorf("read %+q, want %+q", got[i], want)
			}
		}
	}

	// Letters that join are narrower than each alone, and pairs are kerned.
	if a, b := arabic.Width("ببب", 10), 3*arabic.Width("ب", 10); a >= b {
		t.Errorf("joined %v, apart %v", a, b)
	}
	if a, b := latin.Width("AV", 10), latin.Width("A", 10)+latin.Width("V", 10); a >= b {
		t.Errorf("kerned %v, apart %v", a, b)
	}
}

// TestFieldRTL fills a form with text that runs from right to left: the
// file shows it as the form did.
func TestFieldRTL(t *testing.T) {
	doc := editOpen(t, textFieldsFile())
	state := fill(t, doc, map[string]Value{
		"line":  TextValue("שלום (abc) 123"),
		"block": TextValue("שורה ראשונה שהיא ארוכה מן השדה (2)\nLatin"),
		"comb":  TextValue("אe\u0301ב"),
	})
	e := doc.Edit()
	if err := e.SetFields(state); err != nil {
		t.Fatal(err)
	}
	if lacking := e.MissingGlyphs(); len(lacking) > 0 {
		t.Errorf("fields with missing glyphs: %v", lacking)
	}
	if err := e.Flatten(); err != nil {
		t.Fatal(err)
	}
	d := editOpen(t, editSave(t, e))
	if n, most := pixDiff(renderState(t, doc, state), renderState(t, d, nil)); n > 0 {
		t.Errorf("the file renders unlike the form: %d pixels, by up to %d", n, most)
	}
	text := pageString(t, d, 0)
	for _, want := range []string{"שלום (abc) 123", "שורה ראשונה", "(2)", "Latin"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q: %q", want, text)
		}
	}
}

func testEncoder() *encoder {
	f, _ := StandardFont("Helvetica")
	return f.encoder(renderFonts{})
}

func TestWrap(t *testing.T) {
	e := testEncoder()
	for _, tt := range []struct {
		s, like string // as wide as this
		want    []string
	}{
		{"one two three", "one two", []string{"one two", "three"}},
		{"one two  three", "one two", []string{"one two", "three"}},
		{"one\r\n\ntwo\rthree", "three", []string{"one", "", "two", "three"}},
		{"one\u0085two\u2028\u2029three\vfour\ffive\u2028", "one two three four five", []string{"one", "two", "", "three", "four", "five", ""}},
		{"well-known", "well-kn", []string{"well-", "known"}},
		{"a mmmmmmm b", "mmm", []string{"a", "mmm", "mmm", "m b"}},
		{"mme\u0301", "mm", []string{"mm", "e\u0301"}},
		{"mm", "i", []string{"m", "m"}},
		{"", "m", []string{""}},
	} {
		var got []string
		for _, l := range e.block(tt.s).wrap(e.width(tt.like)) {
			got = append(got, l.t.s[l.start:l.end])
		}
		if strings.Join(got, "|") != strings.Join(tt.want, "|") {
			t.Errorf("%q: %q, want %q", tt.s, got, tt.want)
		}
	}
}

func FuzzGeneratedText(f *testing.F) {
	f.Add("one שלום (abc) 123 e\u0301\u200d\u00ad x", uint8(30))
	f.Add("\xff\t\u202e\U0001f600\r\n", uint8(0))
	f.Fuzz(func(t *testing.T, s string, w uint8) {
		if len(s) > 2000 {
			return
		}
		e := testEncoder()
		width := float64(w) / 8
		b := e.block(s)
		at, para := 0, 0
		for _, l := range b.wrap(width) {
			for b.paras[para] != l.t {
				if strings.Trim(b.paras[para].s[at:], " ") != "" {
					t.Fatalf("%q lacks its end", b.paras[para].s)
				}
				para++
				at = 0
			}
			if l.start < at || strings.Trim(l.t.s[at:l.start], " ") != "" {
				t.Fatalf("%q: a line from %d after one to %d", l.t.s, l.start, at)
			}
			at = l.end
			text := strings.TrimRight(l.t.s[l.start:l.end], " ")
			if text != "" && segment.NextGrapheme(text) < len(text) {
				if got := b.upTo[para][l.start+len(text)] - b.upTo[para][l.start]; got > width+1e-6 {
					t.Fatalf("%q is %v wide, more than %v", text, got, width)
				}
			}
			var out csw
			beginText(&out, e, 10, []float64{0})
			show(&out, e, l.line(), 1, 2)
			for _, pair := range [][2]string{{"BDC", "EMC"}, {"[<", ">] TJ"}} {
				if a, b := bytes.Count(out, []byte(pair[0])), bytes.Count(out, []byte(pair[1])); a != b {
					t.Fatalf("%q: %d %s, %d %s\n%s", text, a, pair[0], b, pair[1], out)
				}
			}
			if bytes.Contains(out, []byte("NaN")) || bytes.Contains(out, []byte("Inf")) {
				t.Fatalf("%q: %s", text, out)
			}
		}
	})
}
