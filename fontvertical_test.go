package cera

import (
	"image"
	"testing"
)

// Latin text of a CJK character collection in a font the document does not
// embed is drawn with a stand-in, across and downwards; what the stand-in
// lacks is left out and counted.
func TestCollectionNotEmbedded(t *testing.T) {
	font := func(encoding string) string {
		return `<< /Type /Font /Subtype /Type0 /BaseFont /Helvetica /Encoding /` + encoding + ` /DescendantFonts [<< /Type /Font
			/Subtype /CIDFontType2 /BaseFont /Helvetica /CIDSystemInfo << /Registry (Adobe) /Ordering (GB1) /Supplement 4 >> /DW 1000 >>] >>`
	}
	column, row := image.Rect(35, 20, 65, 80), image.Rect(50, 40, 90, 75)
	for _, tc := range []struct {
		encoding, hex     string
		in, out           image.Rectangle
		glyphs, unsupport int
	}{
		{"UniGB-UTF16-V", "004800450048", column, image.Rect(70, 0, 100, 100), 3, 0},
		{"UniGB-UTF16-H", "00480048", row, image.Rect(0, 0, 45, 100), 2, 0},
		// U+4E2D: no stand-in has it, and no box is drawn for it.
		{"UniGB-UTF16-V", "4E2D", image.Rectangle{}, image.Rect(0, 0, 100, 100), 1, 1},
	} {
		img, st := renderWith(t, textPDF("BT /F1 20 Tf 50 "+map[bool]string{true: "80", false: "30"}[tc.encoding[len(tc.encoding)-1] == 'V']+" Td <"+tc.hex+"> Tj ET", font(tc.encoding)), nil)
		if !tc.in.Empty() && inked(img, tc.in) == 0 {
			t.Errorf("%s %s: nothing drawn", tc.encoding, tc.hex)
		}
		if n := inked(img, tc.out); n != 0 {
			t.Errorf("%s %s: %d pixels drawn where nothing should be", tc.encoding, tc.hex, n)
		}
		if st.Glyphs != tc.glyphs || st.Unsupported["font-missing-gb1"] != tc.unsupport {
			t.Errorf("%s %s: %d glyphs, unsupported %v", tc.encoding, tc.hex, st.Glyphs, st.Unsupported)
		}
	}
}
