package cera

import "testing"

// Documents whose layers start in different states, are considered by
// different intents and print by different rules look merged as they do on
// their own, whichever comes first.
func TestMergeLayerDefaults(t *testing.T) {
	const content = "0 0 1 rg /OC /a BDC 0 0 40 100 re f EMC /OC /b BDC 40 0 40 100 re f EMC /OC /c BDC 80 0 40 100 re f EMC"
	const resources = "/Resources << /Properties << /a 100 0 R /b 101 0 R /c 102 0 R >> >>"
	source := func(config, printState string) *Document {
		return editOpen(t, buildPDFCatalog("/OCProperties << /OCGs [100 0 R 101 0 R 102 0 R] /D << "+config+" /AS [103 0 R] >> >>",
			[]string{content}, resources,
			"<< /Type /OCG /Name (a) >>",
			"<< /Type /OCG /Name (b) /Usage << /Print << /PrintState /"+printState+" >> >> >>",
			"<< /Type /OCG /Name (c) /Intent /Design /Usage << /Print << /PrintState /OFF >> >> >>",
			"<< /Event /Print /OCGs [101 0 R 102 0 R] /Category [/Print] >>"))
	}
	on := source("/OFF [101 0 R]", "ON")
	off := source("/BaseState /OFF /ON [101 0 R] /Intent [/View /Design]", "OFF")
	for _, srcs := range [][2]*Document{{on, off}, {off, on}} {
		e := NewEditor()
		for _, src := range srcs {
			if err := e.ImportPages(e.NumPages(), src, EditPage{}); err != nil {
				t.Fatal(err)
			}
		}
		doc := editOpen(t, editSave(t, e))
		if l := doc.Layers(); l == nil || len(l.Layers) != 6 {
			t.Fatalf("layers %+v, want 6", l)
		}
		for i, src := range srcs {
			before, err := src.Page(0)
			if err != nil {
				t.Fatal(err)
			}
			after, err := doc.Page(i)
			if err != nil {
				t.Fatal(err)
			}
			for _, u := range []Usage{UsageView, UsagePrint, UsageExport} {
				want, _ := columns(t, before, RenderOptions{Usage: u})
				if got, _ := columns(t, after, RenderOptions{Usage: u}); got != want {
					t.Errorf("page %d, usage %v: shows %v, want %v", i, u, got, want)
				}
			}
		}
	}
}
