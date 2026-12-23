package cera

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/timzifer/forma/bidi"
	"golang.org/x/text/unicode/norm"
)

// Right-to-left text. A page shows Arabic and Hebrew as it shows any text,
// glyph by glyph where they stand, and mostly from left to right: in
// visual order, the reverse of the order they are read in, and as the
// presentation forms the glyphs are — the shape a letter has at the start,
// in the middle or at the end of a word — rather than the letters. The
// layout
//   - decomposes presentation forms to their letters, and gives the
//     letters of a ligature their parts of its box from the right;
//   - puts the characters of a line into logical order: it orders them by
//     their place on the line, resolves their directions with the Unicode
//     bidirectional algorithm, taking the direction of most letters for
//     that of the line, and reverses what reads from the right (rule L2,
//     which undoes itself). The algorithm resolves numbers and
//     punctuation by what stands before them in reading order, so a line
//     that reads from the right is given to it from its right end.
//
// Brackets are not mirrored. A bracket that reads from the right is drawn
// with the glyph of its counterpart, but writers map that glyph back to
// the character typed, as they map the forms of a letter: in the files
// seen, the text of the glyph is the bracket meant (pdf.js issue11656.pdf
// reads "(4)" that way).
//
// A line without a right-to-left character is left as it is.

// decomposeRTL replaces the Arabic and Hebrew presentation forms in s
// (U+FB1D to U+FDFF, U+FE70 to U+FEFF) with the letters they stand for.
func decomposeRTL(s string) string {
	// They are encoded with a first byte of 0xEF; most text has none.
	if strings.IndexByte(s, 0xef) < 0 || !strings.ContainsFunc(s, presentationForm) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if presentationForm(r) {
			b.WriteString(norm.NFKC.String(string(r)))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func presentationForm(r rune) bool {
	return r >= 0xfb1d && r <= 0xfdff || r >= 0xfe70 && r <= 0xfefc
}

// strongRTL reports whether the first character of s reads from the right:
// a Hebrew or Arabic letter.
func strongRTL(s string) bool {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 || r < 0x590 {
		return false
	}
	return bidi.Strong(r) == bidi.RTL
}

// reorderLine puts the characters of a line, the indices idx into chars,
// into logical order and marks those that read from the right, when the
// line has right-to-left characters. It reports whether the line as a
// whole reads from the right.
func reorderLine(chars []TextChar, idx []int) bool {
	// Right-to-left characters start at U+0590, a first byte of 0xD6:
	// most lines have nothing from there on.
	if !slices.ContainsFunc(idx, func(ci int) bool { s := chars[ci].Text; return s != "" && s[0] >= 0xd6 }) {
		return false
	}
	rtl, ltr := 0, 0
	for _, ci := range idx {
		switch r, _ := utf8.DecodeRuneInString(chars[ci].Text); {
		case strongRTL(chars[ci].Text):
			rtl++
		case r < 0x590 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= 0xc0):
			ltr++
		case r >= 0x590:
			if bidi.Strong(r) == bidi.LTR {
				ltr++
			}
		}
	}
	if rtl == 0 {
		return false
	}
	// Where they stand: by the middle of their boxes along the line.
	f := frame{chars[idx[0]].Dir}
	mid := func(ci int) float64 { return f.u(chars[ci].Origin) + chars[ci].Advance/2 }
	slices.SortStableFunc(idx, func(a, b int) int { return cmpFloat(mid(a), mid(b)) })
	// The word spaces, while the characters are in the order they stand.
	for k := 1; k < len(idx); k++ {
		a, b := &chars[idx[k-1]], &chars[idx[k]]
		if !isSpace(a.Text) && !isSpace(b.Text) && f.u(b.Origin)-f.u(a.Origin)-a.Advance > 0.15*max(a.Size, b.Size) {
			a.gapR, b.gapL = true, true
		}
	}

	// One character of text for each. The direction of the line is given:
	// the algorithm would take that of the first letter, which in visual
	// order is the last or any other.
	base, dir := rtl > ltr, bidi.LTR
	if base {
		dir = bidi.RTL
	}
	// at returns the place in idx of character k of the text.
	at := func(k int) int {
		if base {
			return len(idx) - 1 - k
		}
		return k
	}
	var visual strings.Builder
	for k := range idx {
		r, n := utf8.DecodeRuneInString(chars[idx[at(k)]].Text)
		if n == 0 || r == utf8.RuneError {
			r = '\uFFFC' // an object: neutral
		}
		visual.WriteRune(r)
	}
	text := visual.String()
	var p bidi.Paragraph
	runs := levelRuns(p.Resolve(nil, text, dir))

	// The level of each character: 0 for what reads from the left on a
	// line that does, 1 for what reads from the right, 2 for letters and
	// numbers that read from the left inside that.
	level := make([]uint8, len(idx))
	k := 0
	for i, run := range runs {
		part := text[run.Start:run.End]
		number := !strings.ContainsFunc(part, func(r rune) bool { return bidi.Strong(r) != bidi.Auto })
		beside := i > 0 && runs[i-1].Level&1 != 0 || i+1 < len(runs) && runs[i+1].Level&1 != 0
		lv := uint8(0)
		switch {
		case run.Level&1 != 0:
			lv = 1
		case base:
			lv = 2
		case number && beside:
			lv = 2 // a number in a phrase that reads from the right
		}
		for range part {
			level[at(k)] = lv
			k++
		}
	}

	// Rule L2: from the highest level down, reverse every stretch at that
	// level or above.
	for lv := uint8(2); lv >= 1; lv-- {
		for i := 0; i < len(idx); {
			if level[i] < lv {
				i++
				continue
			}
			j := i
			for j < len(idx) && level[j] >= lv {
				j++
			}
			slices.Reverse(idx[i:j])
			slices.Reverse(level[i:j])
			i = j
		}
	}
	for k, ci := range idx {
		chars[ci].rtl = level[k] == 1
	}
	return base
}

// levelRuns returns the runs of one level in the order of the text.
func levelRuns(levels []bidi.Level) []bidi.Run {
	var runs []bidi.Run
	for i := 0; i < len(levels); {
		j := i + 1
		for j < len(levels) && levels[j] == levels[i] {
			j++
		}
		runs = append(runs, bidi.Run{Start: i, End: j, Level: levels[i]})
		i = j
	}
	return runs
}
