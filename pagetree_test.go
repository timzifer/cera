package cera

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func treePDF(objs ...string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	var off []int
	for i, o := range append([]string{"<< /Type /Catalog /Pages 2 0 R >>"}, objs...) {
		off = append(off, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(off)+1)
	for _, o := range off {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(off)+1, x)
	return b.Bytes()
}

// A page tree may list a page or a branch more than once: each is shown.
// A node below itself is not, and repeats do not multiply without end.
func TestPageListedAgain(t *testing.T) {
	const page = "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] >>"
	bomb := []string{}
	for i := range 20 {
		bomb = append(bomb, "<< /Type /Pages /Kids ["+strings.Repeat(fmt.Sprintf("%d 0 R ", i+3), 10)+"] >>")
	}
	for _, tc := range []struct {
		name     string
		objs     []string
		min, max int
	}{
		{"page", []string{"<< /Type /Pages /Count 3 /Kids [3 0 R 3 0 R 3 0 R] >>", page}, 3, 3},
		{"branch", []string{"<< /Type /Pages /Kids [3 0 R 3 0 R] >>", "<< /Type /Pages /Kids [4 0 R 4 0 R 4 0 R] >>", page}, 6, 6},
		{"cycle", []string{"<< /Type /Pages /Kids [3 0 R 4 0 R] >>", "<< /Type /Pages /Kids [2 0 R 3 0 R] >>", page}, 1, 1},
		{"bomb", append(bomb, page), 1, 5000},
	} {
		doc, err := Open(treePDF(tc.objs...))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if n := doc.NumPages(); n < tc.min || n > tc.max {
			t.Errorf("%s: %d pages, want %d to %d", tc.name, n, tc.min, tc.max)
		}
	}
}

// Edited, the pages of a page listed again are pages of their own.
func TestEditPageListedAgain(t *testing.T) {
	doc, err := Open(treePDF("<< /Type /Pages /Count 3 /Kids [3 0 R 3 0 R 3 0 R] >>", "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 200] >>"))
	if err != nil {
		t.Fatal(err)
	}
	e := doc.Edit()
	if err := e.RotatePage(1, 90); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := e.Save(&out); err != nil {
		t.Fatal(err)
	}
	got, err := Open(out.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if got.NumPages() != 3 {
		t.Fatalf("%d pages, want 3", got.NumPages())
	}
	for i, want := range []int{100, 200, 100} {
		p, err := got.Page(i)
		if err != nil {
			t.Fatal(err)
		}
		if w := p.Bounds(1).Dx(); w != want {
			t.Errorf("page %d is %d wide, want %d", i+1, w, want)
		}
	}
}
