package cera

import (
	"strings"
	"testing"
)

// Paint in colorants that are all /None marks nothing (PDF 2.0, 8.6.6.4),
// whether it comes from a path, an image, a shading or a pattern.
func TestNoneColorantsPaintNothing(t *testing.T) {
	const (
		tint    = "<< /FunctionType 2 /Domain [0 1] /C0 [1] /C1 [0] /N 1 >>"
		none    = "[/Separation /None /DeviceGray " + tint + "]"
		spot    = "[/Separation /Spot /DeviceGray " + tint + "]"
		image   = "<< /Type /XObject /Subtype /Image /Width 1 /Height 1 /BitsPerComponent 8 /Length 1 /ColorSpace "
		shading = "/ShadingType 2 /Coords [0 0 100 0] /Extend [true true] /Function << /FunctionType 2 /Domain [0 1] /C0 [1] /C1 [1] /N 1 >> >>"
	)
	for _, tc := range []struct{ name, content, resources, obj string }{
		{"path", "/C cs 1 scn 0 0 100 100 re f", "/ColorSpace << /C %s >>", ""},
		{"image", "100 0 0 100 0 0 cm /I Do", "/XObject << /I 100 0 R >>", image + "%s >>\nstream\n\xff\nendstream"},
		{"indexed path", "/C cs 0 scn 0 0 100 100 re f", "/ColorSpace << /C [/Indexed %s 0 <FF>] >>", ""},
		{"indexed image", "100 0 0 100 0 0 cm /I Do", "/XObject << /I 100 0 R >>", image + "[/Indexed %s 0 <FF>] >>\nstream\n\x00\nendstream"},
		{"sh", "/S sh", "/Shading << /S 100 0 R >>", "<< /ColorSpace %s " + shading},
		{"shading pattern", "/Pattern cs /P scn 0 0 100 100 re f", "/Pattern << /P << /PatternType 2 /Shading 100 0 R >> >>", "<< /ColorSpace %s " + shading},
		{"uncoloured tiling", "/C cs 1 /P scn 0 0 100 100 re f", "/ColorSpace << /C [/Pattern %s] >> /Pattern << /P 101 0 R >>", ""},
	} {
		for _, space := range []struct {
			name, cs string
			inked    bool
		}{{"None", none, false}, {"Spot", spot, true}} {
			fill := func(s string) string { return strings.ReplaceAll(s, "%s", space.cs) }
			objs := []string{"null", "<< /PatternType 1 /PaintType 2 /TilingType 1 /BBox [0 0 10 10] /XStep 10 /YStep 10 /Resources << >> /Length 14 >>\nstream\n0 0 10 10 re f\nendstream"}
			if tc.obj != "" {
				objs[0] = fill(tc.obj)
			}
			data := buildPDF([]string{tc.content}, "/Resources << "+fill(tc.resources)+" >>", objs...)
			img, st := renderWith(t, data, nil)
			if got := inked(img, img.Rect) > 0; got != space.inked {
				t.Errorf("%s in %s: painted %v, want %v (%+v)", tc.name, space.name, got, space.inked, st)
			}
			if st.Errors != 0 || len(st.Unsupported) != 0 {
				t.Errorf("%s in %s: %+v", tc.name, space.name, st)
			}
		}
	}
}
