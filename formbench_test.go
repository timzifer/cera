package cera

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/timzifer/cera/internal/testpdf"
)

// manyFields is a form of pages with twelve fields each: ten of a line and
// two of several.
func manyFields(pages int) []byte {
	objs := map[int]string{20: "<</Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding>>"}
	var kids, all strings.Builder
	for p := range pages {
		var annots strings.Builder
		for i := range 12 {
			n, y, h, flags := 1000+100*p+i, 800-24*i, 20, ""
			if i >= 10 {
				y, h, flags = 540-260*(i-10), 250, "/Ff 4096 "
			}
			objs[n] = fmt.Sprintf("<</Type /Annot /Subtype /Widget /FT /Tx %s/T (f%d.%d) /Rect [20 %d 575 %d] /MK <</BC [0 0 0]>>>>", flags, p, i, y-h, y)
			fmt.Fprintf(&annots, "%d 0 R ", n)
		}
		objs[100+p] = fmt.Sprintf("<</Type /Page /Parent 2 0 R /Annots [%s]>>", annots.String())
		fmt.Fprintf(&kids, "%d 0 R ", 100+p)
		all.WriteString(annots.String())
	}
	objs[1] = "<</Type /Catalog /Pages 2 0 R /AcroForm <</Fields [" + all.String() + "] /DA (/Helv 10 Tf 0 g) /DR <</Font <</Helv 20 0 R>>>>>>>>"
	objs[2] = fmt.Sprintf("<</Type /Pages /Kids [%s] /Count %d /MediaBox [0 0 595 842]>>", kids.String(), pages)
	return testpdf.File{Objs: objs, Trailer: "/Root 1 0 R"}.Bytes()
}

// BenchmarkFillForm takes all of the way of a form: it opens a file of ten
// pages, fills its fields, flattens them or not, and saves it. Latin text is
// in the form's Helvetica, the other in a fallback font that is embedded.
func BenchmarkFillForm(b *testing.B) {
	data := manyFields(10)
	for _, text := range []struct{ name, value string }{
		{"latin", "The quick brown fox jumps over the lazy dog, twice. "},
		{"mixed", "Žluťoučký kůň, Γρήγορη αλεπού, Быстрая лиса, fast. "},
	} {
		for _, flat := range []bool{false, true} {
			name := text.name + "/fields"
			if flat {
				name = text.name + "/flat"
			}
			b.Run(name, func(b *testing.B) {
				var out bytes.Buffer
				var doc *Document
				b.ReportAllocs()
				for b.Loop() {
					var err error
					if doc, err = Open(data); err != nil {
						b.Fatal(err)
					}
					form := doc.Form()
					state := form.NewState()
					for p := range 10 {
						for i := range 12 {
							v := text.value
							if i >= 10 {
								v = strings.Repeat(v, 20)
							}
							if err := state.SetValue(form.Field(fmt.Sprintf("f%d.%d", p, i)), TextValue(v)); err != nil {
								b.Fatal(err)
							}
						}
					}
					e := doc.Edit()
					if err := e.SetFields(state); err != nil {
						b.Fatal(err)
					}
					if flat {
						if err := e.Flatten(); err != nil {
							b.Fatal(err)
						}
					}
					out.Reset()
					if err := e.SaveWith(&out, SaveOptions{}); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(out.Len()), "file-B")
				var m runtime.MemStats
				runtime.GC()
				runtime.GC()
				runtime.ReadMemStats(&m)
				b.ReportMetric(float64(m.HeapAlloc), "heap-B")
				runtime.KeepAlive(doc)
			})
		}
	}
}
