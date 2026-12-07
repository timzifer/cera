package cera

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/timzifer/cera/internal/testpdf"
)

// tableFile is a tagged document of two pages: a table with a header of
// two rows, a cell spanning two rows of the body and one spanning three
// columns on the second page, and a paragraph with a word broken across
// its lines.
func tableFile() []byte {
	show := func(mcid int, x, y float64, s string) string {
		return fmt.Sprintf("/TD <</MCID %d>> BDC BT /F1 10 Tf 1 0 0 1 %g %g Tm (%s) Tj ET EMC\n", mcid, x, y, s)
	}
	p0 := show(0, 20, 280, "Param") + show(1, 120, 280, "Spec") + show(2, 300, 280, "Unit") +
		show(3, 120, 265, "Min") + show(4, 170, 265, "Typ") + show(5, 220, 265, "Max") +
		show(6, 20, 250, "Gain") + show(7, 120, 250, "50") + show(8, 220, 250, "60") + show(9, 300, 250, "dB") +
		show(10, 120, 235, "55") + show(11, 170, 235, "56") + show(12, 220, 235, "65") + show(13, 300, 235, "dB") +
		"/P <</MCID 14>> BDC BT /F1 10 Tf 1 0 0 1 20 150 Tm (Some electri-) Tj ET EMC\n" +
		"/P <</MCID 15>> BDC BT /F1 10 Tf 1 0 0 1 20 138 Tm (cal  data) Tj ET EMC\n" +
		"/Artifact BMC BT /F1 10 Tf 1 0 0 1 190 10 Tm (1) Tj ET EMC"
	p1 := show(0, 20, 280, "Noise") + show(1, 120, 280, "3") + show(2, 300, 280, "dB")
	objs := map[int]string{
		1: "<</Type /Catalog /Pages 2 0 R /StructTreeRoot 20 0 R /MarkInfo <</Marked true>>>>",
		2: "<</Type /Pages /Kids [3 0 R 4 0 R] /Count 2 /MediaBox [0 0 400 300] /Resources <</Font <</F1 6 0 R>>>>>>",
		3: "<</Type /Page /Parent 2 0 R /Contents 5 0 R>>",
		4: "<</Type /Page /Parent 2 0 R /Contents 7 0 R>>",
		5: testpdf.Stream("", []byte(p0)),
		6: "<</Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding>>",
		7: testpdf.Stream("", []byte(p1)),

		20: "<</Type /StructTreeRoot /K 21 0 R /RoleMap <</Zelle /TD>>>>",
		21: "<</S /Document /K [22 0 R 40 0 R]>>",
		22: "<</S /Table /Pg 3 0 R /K [<</S /Caption /ActualText (Table 1)>> 23 0 R 30 0 R <</S /Div /K 35 0 R>>]>>",
		23: "<</S /THead /K [24 0 R 25 0 R]>>",
		24: "<</S /TR /K [<</S /TH /K 0 /A <</O /Table /RowSpan 2>>>> <</S /TH /K 1 /A <</O /Table /ColSpan 3 /Scope /Column>>>>" +
			" <</S /TH /K 2 /ID (unit) /A <</O /Table /RowSpan 2>>>>]>>",
		25: "<</S /TR /K [<</S /TH /K 3>> <</S /TH /K 4>> <</S /TH /K 5>>]>>",
		30: "<</S /TBody /K [31 0 R 32 0 R]>>",
		31: "<</S /TR /A <</O /Layout /BBox [10 240 390 262]>> /K [<</S /TH /K 6 /A <</O /Table /RowSpan 2 /Scope /Row>>>> <</S /TD /K 7>> <</S /TD>>" +
			" <</S /Zelle /K 8>> <</S /TD /K 9 /A <</O /Table /Headers [(unit)]>>>>]>>",
		32: "<</S /TR /K [<</S /TD /K 10>> <</S /TD /K 11>> <</S /TD /K 12>> <</S /P /K 99>> <</S /TD /K 13>>]>>",
		35: "<</S /TBody /Pg 4 0 R /K <</S /TR /K [<</S /TD /K 0>> <</S /TD /K 1 /A <</O /Table /ColSpan 3>>>> <</S /TD /K 2>>]>>>>",
		40: "<</S /P /Pg 3 0 R /K [14 15]>>",
	}
	return testpdf.File{Objs: objs, Trailer: "/Root 1 0 R"}.Bytes()
}

// gridString writes the slots of t, a row a line: the text of a cell
// where it starts, ^ and < where it spans from above and from the left.
func gridString(t *StructTable) string {
	var b strings.Builder
	for r, row := range t.Rows {
		fmt.Fprintf(&b, "%s p%d", row.Section, row.Page)
		if row.Header {
			b.WriteString(" H")
		}
		b.WriteString(" |")
		for c, cell := range row.Cells {
			switch {
			case cell.Elem == nil:
				b.WriteString(" -")
			case cell.Row < r:
				b.WriteString(" ^")
			case cell.Col < c:
				b.WriteString(" <")
			default:
				fmt.Fprintf(&b, " %q", cell.Text)
				if cell.Header {
					b.WriteString("*")
				}
				if cell.RowSpan != 1 || cell.ColSpan != 1 {
					fmt.Fprintf(&b, "%dx%d", cell.RowSpan, cell.ColSpan)
				}
			}
			if cell.Spanned(r, c) != (cell.Row != r || cell.Col != c) || cell.Elem == nil && (cell.Row != r || cell.Col != c) {
				b.WriteString("BAD")
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func TestStructTable(t *testing.T) {
	doc := editOpen(t, tableFile())
	ctx := context.Background()
	tree := doc.Structure()
	if tree == nil || !tree.Marked || tree.Suspects {
		t.Fatalf("tree %+v", tree)
	}
	table := tree.Elems[0].Kids[0].Elem
	st, err := doc.Table(ctx, table)
	if err != nil {
		t.Fatal(err)
	}
	want := `THead p0 H | "Param"*2x1 "Spec"*1x3 < < "Unit"*2x1
THead p0 H | ^ "Min"* "Typ"* "Max"* ^
TBody p0 | "Gain"*2x1 "50" "" "60" "dB"
TBody p0 | ^ "55" "56" "65" "dB"
TBody p1 | "Noise" "3"1x3 < < "dB"
`
	if got := gridString(st); got != want {
		t.Errorf("table:\n%s\nwant:\n%s", got, want)
	}
	if st.Cols != 5 || st.HeaderRows != 2 || st.Truncated || st.Elem != table || st.Caption == nil || table.Page != -1 {
		t.Errorf("table %d columns, %d header rows, truncated %v, caption %v, page %d", st.Cols, st.HeaderRows, st.Truncated, st.Caption, table.Page)
	}
	if text, _ := doc.StructText(ctx, st.Caption); text != "Table 1" {
		t.Errorf("caption %q", text)
	}
	if st.Rows[2].BBox != (Rect{10, 240, 390, 262}) || st.Rows[2].Elem == nil {
		t.Errorf("box of a row %v", st.Rows[2].BBox)
	}

	names := func(cs []StructCell) string {
		var s []string
		for _, c := range cs {
			s = append(s, c.Text)
		}
		return strings.Join(s, ",")
	}
	for _, c := range []struct {
		row, col int
		want     string
	}{
		{3, 2, "Typ,Spec,Gain"}, // above it and left of it
		{2, 4, "Unit"},          // the header it names
		{3, 4, "Unit,Gain"},
		{1, 2, "Spec"}, // not the headers left of it in a header row
		{0, 0, ""},
		{9, 0, ""},
	} {
		if got := names(st.HeadersOf(c.row, c.col)); got != c.want {
			t.Errorf("headers of %d,%d: %q, want %q", c.row, c.col, got, c.want)
		}
	}
	if n := len(doc.structTextPages); n != 2 {
		t.Errorf("%d pages kept", n)
	}

	// Text and characters.
	para := tree.Elems[0].Kids[1].Elem
	if text, err := doc.StructText(ctx, para); text != "Some electrical data" || err != nil {
		t.Errorf("paragraph %q, %v", text, err)
	}
	gain := st.Rows[3].Cells[0].Elem
	chars, err := doc.StructChars(ctx, gain)
	if err != nil || len(chars) != 4 || chars[0].Text != "G" || chars[0].Page != 0 || chars[0].Box.X0 < 19 || chars[0].Box.X0 > 21 {
		t.Errorf("characters of a cell %+v, %v", chars, err)
	}
	if text, err := doc.StructText(ctx, nil); text != "" || err != nil {
		t.Errorf("no element %q, %v", text, err)
	}

	// Elements by page, and all of them.
	types := func(es []*StructElem) string {
		var s []string
		for _, e := range es {
			s = append(s, e.Role)
		}
		return strings.Join(s, " ")
	}
	if got := types(tree.OnPage(1)); got != "Document Table Div TBody TR TD TD TD" {
		t.Errorf("on page 1: %s", got)
	}
	if got := types(tree.OnPage(0)); !strings.HasPrefix(got, "Document Table Caption THead TR TH") || !strings.HasSuffix(got, "TD P") {
		t.Errorf("on page 0: %s", got)
	}
	if es := tree.OnPage(5); es != nil {
		t.Errorf("on no page: %d", len(es))
	}
	n := 0
	for e := range tree.All() {
		if n == 0 && e != tree.Elems[0] {
			t.Error("the first element is not the top")
		}
		n++
	}
	if m := len(tree.OnPage(0)) + len(tree.OnPage(1)) - 2; n != m {
		t.Errorf("%d elements, %d on the pages", n, m)
	}
	for range table.All() {
		break // stops
	}
}

func TestStructTextTagged(t *testing.T) {
	doc := editOpen(t, structFile("/StructTreeRoot 20 0 R", nil))
	ctx := context.Background()
	tree := doc.Structure()
	if tree.Marked {
		t.Error("marked without /MarkInfo")
	}
	kids := tree.Elems[0].Kids
	for _, c := range []struct {
		e    *StructElem
		want string
	}{
		{kids[0].Elem, "Title"},
		// Across an artifact and onto the next page.
		{kids[1].Elem, "One two there three."},
		// The ActualText of the figure stands apart.
		{tree.Elems[0], "Title One two there three. x Sum"},
	} {
		if got, err := doc.StructText(ctx, c.e); got != c.want || err != nil {
			t.Errorf("text of %s: %q, %v, want %q", c.e.Role, got, err, c.want)
		}
	}
	// Many pages: the least recently used goes.
	for i := range maxStructPages + 3 {
		if _, err := doc.structPageText(ctx, i%2); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(doc.structTextPages); n != 2 {
		t.Errorf("%d pages kept", n)
	}
	if _, err := doc.structPageText(ctx, 7); err == nil {
		t.Error("a page out of range")
	}

	ctx, cancel := context.WithCancel(ctx)
	cancel()
	fresh := editOpen(t, structFile("/StructTreeRoot 20 0 R", nil))
	if _, err := fresh.StructText(ctx, fresh.Structure().Elems[0]); err == nil {
		t.Error("no error for a context that ended")
	}
	if n := len(fresh.structTextPages); n != 0 {
		t.Errorf("%d pages cut short are kept", n)
	}
}

func TestStructTableOdd(t *testing.T) {
	ctx := context.Background()
	doc := editOpen(t, tableFile())
	if _, err := doc.Table(ctx, nil); err == nil {
		t.Error("no error for no table")
	}
	// Wider than is laid out, and cells that overlap: the first keeps a
	// slot.
	wide := &StructElem{Role: "Table", Kids: []StructKid{
		{Elem: &StructElem{Role: "TR", Kids: []StructKid{
			{Elem: &StructElem{Role: "TD", attr: &StructAttr{RowSpan: 5, ColSpan: 2}}},
			{Elem: &StructElem{Role: "TD", attr: &StructAttr{RowSpan: 1, ColSpan: maxTableCols}}},
			{Elem: &StructElem{Role: "TD"}},
		}}},
		{Elem: &StructElem{Role: "TR", Kids: []StructKid{{Elem: &StructElem{Role: "TH"}}}}},
		{Elem: &StructElem{Role: "TR"}},
	}}
	st, err := doc.Table(ctx, wide)
	if err != nil || !st.Truncated || st.Cols != maxTableCols || len(st.Rows) != 3 || st.HeaderRows != 0 {
		t.Fatalf("a wide table: %d columns, %d rows, truncated %v, %v", st.Cols, len(st.Rows), st.Truncated, err)
	}
	if c := st.Rows[0].Cells[1]; c.ColSpan != 2 || c.RowSpan != 3 || !c.Spanned(0, 1) {
		t.Errorf("cell %+v", c)
	}
	if c := st.Rows[1].Cells[2]; !c.Header || c.Col != 2 || st.Rows[2].Header || st.Rows[2].Cells[2].Elem != nil {
		t.Errorf("rows %+v", st.Rows[1:])
	}
	if hs := st.HeadersOf(2, 2); len(hs) != 1 || hs[0].Elem != st.Rows[1].Cells[2].Elem {
		t.Errorf("headers %+v", hs)
	}
	// A cell naming a header outside the table.
	tree := doc.Structure()
	st.tree = tree
	st.Rows[2].Cells[0].Headers = []string{"unit", "none"}
	if hs := st.HeadersOf(2, 0); len(hs) != 1 || hs[0].Row != -1 || hs[0].Text != "" || !hs[0].Header {
		t.Errorf("a header elsewhere %+v", hs)
	}
}
