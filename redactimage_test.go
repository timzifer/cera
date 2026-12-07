package cera

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/timzifer/cera/internal/pdf"
	"github.com/timzifer/cera/internal/testpdf"
)

// TestRedactImageNative redacts images of every kind of samples and mask:
// what is left of them stays in their colour space and depth, and is not
// painted in the area.
func TestRedactImageNative(t *testing.T) {
	const n = 20 // samples a side
	fill := func(size int, b byte) []byte { return bytes.Repeat([]byte{b}, size) }
	var gray bytes.Buffer
	g := image.NewGray(image.Rect(0, 0, n, n))
	for i := range g.Pix {
		g.Pix[i] = 0x40
	}
	if err := jpeg.Encode(&gray, g, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	head := fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d ", n, n)
	for _, c := range []struct {
		name  string
		image string            // the image, object 7
		more  map[int]string    // further objects
		want  map[string]string // entries of the image written, by key, as they print
		mask  string            // the key of its mask
	}{
		{"CMYK", testpdf.Stream(head+"/ColorSpace /DeviceCMYK /BitsPerComponent 8 /Metadata 8 0 R /Alternates [<</Image 8 0 R>>]", fill(4*n*n, 0x80)),
			map[int]string{8: testpdf.Stream("/Type /Metadata /Subtype /XML", []byte("<x:xmpmeta>thumbnail</x:xmpmeta>"))},
			map[string]string{"ColorSpace": "/DeviceCMYK", "BitsPerComponent": "8", "Metadata": "null", "Alternates": "null"}, "Mask"},
		{"one bit", testpdf.Stream(head+"/ColorSpace /DeviceGray /BitsPerComponent 1 /Decode [1 0]", fill(3*n, 0xff)), nil,
			map[string]string{"ColorSpace": "/DeviceGray", "BitsPerComponent": "1", "Decode": "[1 0]"}, "Mask"},
		{"sixteen bits", testpdf.Stream(head+"/ColorSpace /DeviceGray /BitsPerComponent 16", fill(2*n*n, 0x30)), nil,
			map[string]string{"BitsPerComponent": "16"}, "Mask"},
		{"indexed with a colour key", testpdf.Stream(head+"/ColorSpace [/Indexed /DeviceRGB 1 <0000FF00FF00>] /BitsPerComponent 4 /Mask [0 0]", fill(n*n/2, 0x11)), nil,
			map[string]string{"BitsPerComponent": "4", "Mask": "[0 0]"}, ""},
		{"soft mask", testpdf.Stream(head+"/ColorSpace /DeviceRGB /BitsPerComponent 8 /SMask 8 0 R", fill(3*n*n, 0x20)),
			map[int]string{8: testpdf.Stream("/Type /XObject /Subtype /Image /Width 10 /Height 10 /ColorSpace /DeviceGray /BitsPerComponent 8", fill(100, 0xff))},
			map[string]string{"ColorSpace": "/DeviceRGB"}, "SMask"},
		{"stencil mask", testpdf.Stream(head+"/ColorSpace /DeviceRGB /BitsPerComponent 8 /Mask 8 0 R", fill(3*n*n, 0x20)),
			map[int]string{8: testpdf.Stream("/Type /XObject /Subtype /Image /Width 40 /Height 40 /ImageMask true /Decode [1 0]", fill(5*40, 0xff))},
			nil, "Mask"},
		{"CCITT", testpdf.Stream(head+"/ColorSpace /DeviceGray /BitsPerComponent 1 /Filter /CCITTFaxDecode /DecodeParms <</K -1 /Columns 20 /Rows 20>>",
			pdf.EncodeCCITTG4(fill(3*n, 0x0f), n, n)), nil,
			map[string]string{"BitsPerComponent": "1", "Filter": "/FlateDecode", "DecodeParms": "null"}, "Mask"},
		{"a colour key it cannot match: in RGB", testpdf.Stream(head+"/ColorSpace /DeviceGray /BitsPerComponent 8 /Mask [9 3]", fill(n*n, 0x40)), nil,
			map[string]string{"ColorSpace": "/DeviceRGB", "Mask": "null"}, "SMask"},
		{"JPEG", testpdf.Stream(head+"/ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /DCTDecode", gray.Bytes()), nil,
			map[string]string{"ColorSpace": "/DeviceGray", "Filter": "/FlateDecode"}, "Mask"},
	} {
		t.Run(c.name, func(t *testing.T) {
			objs := map[int]string{
				1: "<</Type /Catalog /Pages 2 0 R>>",
				2: "<</Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 100 100]>>",
				3: "<</Type /Page /Parent 2 0 R /Contents 5 0 R /Resources <</XObject <</Im 7 0 R>>>>>>",
				5: testpdf.Stream("", []byte("1 0 0 rg 0 0 100 100 re f q 100 0 0 100 0 0 cm /Im Do Q")),
				7: c.image,
			}
			for k, v := range c.more {
				objs[k] = v
			}
			src := testpdf.File{Objs: objs, Trailer: "/Root 1 0 R"}.Bytes()
			before := renderView(t, mustPage(t, editOpen(t, src)))

			e := editOpen(t, src).Edit()
			area := Rect{30, 30, 60, 60}
			if err := e.Redact(0, []Quad{QuadOf(area)}, nil); err != nil {
				t.Fatal(err)
			}
			out := editSave(t, e)
			od := editOpen(t, out)
			p := mustPage(t, od)
			after := renderView(t, p)
			for y := range 100 {
				for x := range 100 {
					in := x > 35 && x < 55 && y > 35 && y < 55
					far := x < 20 || x > 70 || y < 20 || y > 70
					switch got := after.RGBAAt(x, y); {
					case in && got != white: // the red under it is gone too
						t.Fatalf("%v at %d, %d in the area", got, x, y)
					case far && got != before.RGBAAt(x, y):
						t.Fatalf("%v at %d, %d away from the area, was %v", got, x, y, before.RGBAAt(x, y))
					}
				}
			}

			// The image, under the name the redaction gave it.
			var im *pdf.Stream
			for _, v := range od.dict(od.dict(p.dict.Get("Resources")).Get("XObject")).All() {
				if s, ok := od.resolve(v).Stream(); ok && fmt.Sprint(od.resolve(s.Dict.Get("Subtype"))) == "/Image" {
					im = s
				}
			}
			if im == nil {
				t.Fatal("no image")
			}
			for k, want := range c.want {
				if got := fmt.Sprint(od.resolve(im.Dict.Get(pdf.Name(k)))); got != want && !strings.Contains(got, want) {
					t.Errorf("/%s %s, want %s", k, got, want)
				}
			}
			if c.mask != "" {
				ms, ok := od.resolve(im.Dict.Get(pdf.Name(c.mask))).Stream()
				if !ok || (c.mask == "Mask") != od.boolean(ms.Dict.Get("ImageMask")) {
					t.Errorf("/%s %v", c.mask, ms.Dict)
				}
				if other := map[string]string{"Mask": "SMask", "SMask": "Mask"}[c.mask]; im.Dict.Has(pdf.Name(other)) {
					t.Errorf("both masks: %v", im.Dict)
				}
			}
			if bytes.Contains(everything(t, out), []byte("thumbnail")) {
				t.Error("the image's metadata is still there")
			}
		})
	}
}
