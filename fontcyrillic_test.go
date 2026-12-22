package cera

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// The same Ukrainian word, in fonts the document does not embed, by the ways
// a writer has to say which letters its codes are. All must look as the one
// that names them uniXXXX.
func TestCyrillicNotEmbedded(t *testing.T) {
	word := []rune("Їжґєі")
	afii := []string{"afii10056", "afii10072", "afii10098", "afii10101", "afii10103"}
	var uni, bf strings.Builder
	for i, r := range word {
		fmt.Fprintf(&uni, "/uni%04X ", r)
		fmt.Fprintf(&bf, "<%02X> <%04X>\n", 0xC0+i, r)
	}
	toUni := func(space, chars string) string {
		s := "1 begincodespacerange\n" + space + "\nendcodespacerange\n5 beginbfchar\n" + chars + "endbfchar\n"
		return fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(s), s)
	}
	const simple = "<< /Type /Font /Subtype /TrueType /BaseFont /Arial /FirstChar 192 /LastChar 196 /Widths [600 600 600 600 600] "
	draw := func(hex, font string, objs ...string) ([]byte, Stats) {
		img, st := renderWith(t, textPDF("BT /F1 30 Tf 5 30 Td <"+hex+"> Tj ET", font, objs...), nil)
		return img.Pix, st
	}
	want, _ := draw("C0C1C2C3C4", simple+"/Encoding << /Differences [192 "+uni.String()+"] >> >>")
	blank, _ := draw("", simple+">>")
	if bytes.Equal(want, blank) {
		t.Fatal("nothing drawn")
	}
	composite := "<< /Type /Font /Subtype /Type0 /BaseFont /Arial /Encoding /Identity-H /ToUnicode 101 0 R /DescendantFonts [<< /Type /Font" +
		" /Subtype /CIDFontType2 /BaseFont /Arial /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> /DW 600 >>] >>"
	for _, tc := range []struct {
		name, hex, font string
		objs            []string
	}{
		{"afii names", "C0C1C2C3C4", simple + "/Encoding << /BaseEncoding /WinAnsiEncoding /Differences [192 /" + strings.Join(afii, " /") + "] >> >>", nil},
		{"WinAnsi and ToUnicode", "C0C1C2C3C4", simple + "/Encoding /WinAnsiEncoding /ToUnicode 101 0 R >>", []string{toUni("<00> <FF>", bf.String())}},
		{"Identity-H and ToUnicode", "00C000C100C200C300C4", composite, []string{toUni("<0000> <FFFF>", strings.ReplaceAll(bf.String(), "<C", "<00C"))}},
	} {
		got, st := draw(tc.hex, tc.font, tc.objs...)
		if !bytes.Equal(got, want) {
			t.Errorf("%s: not drawn as the letters named uniXXXX (blank: %v)", tc.name, bytes.Equal(got, blank))
		}
		if len(st.Unsupported) != 0 {
			t.Errorf("%s: unsupported %v", tc.name, st.Unsupported)
		}
	}
}
