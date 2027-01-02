// Package pdfedit puts edited documents together: the page tree, the
// catalogue, pages of the edited document with everything around them and
// pages imported from others alone (ADR 0013). It works on the reader's
// documents and writes through pdfwrite; cera's Editor is its API.
package pdfedit

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"

	"github.com/timzifer/cera/internal/pdf"
	"github.com/timzifer/cera/internal/pdfwrite"
)

// Page is one page of the output: page Index of Src, turned by Rotate more
// degrees (a multiple of 90). An own page is a page of the edited document,
// kept with everything around it; it appears at most once. Any other page
// is imported alone, from any document, the edited one included. A page
// without Src is a blank one, Width by Height points. Draws are painted on
// the page, in their order.
type Page struct {
	Src    *pdf.Document
	Index  int
	Rotate int
	Own    bool
	Fields bool // an imported page brings its fields

	Width, Height float64
	Draws         []Draw
	// Geo, when set, changes the boxes of the page and moves what is on
	// it (geometry.go).
	Geo *Geometry
}

// Doc is what is written: the pages of the edited document Base (nil for
// a new one) and others, in order.
type Doc struct {
	Base  *pdf.Document
	Pages []Page
	// Patches change objects of the edited document. Objects are new
	// ones, in its space; patches and they refer to them by NewRef.
	// ObjectSrc names, by its index, the document whose space a new
	// object is in instead: one made of what a page of that document has.
	Patches   []Patch
	Objects   []pdf.Object
	ObjectSrc map[int]*pdf.Document
	// Info, when not zero, is the document information dictionary of the
	// result, of direct values, in place of the edited document's or the
	// first source's. XMP, when not nil, is its XMP packet, the catalogue's
	// /Metadata stream; the edited document's is changed by a patch.
	Info pdf.Dict
	XMP  []byte
	// Crypt, when set, encrypts a new file ([Write]), and Encrypt is its
	// encryption dictionary, of direct values. An update is encrypted as
	// the file it extends is.
	Crypt   *pdf.Encryptor
	Encrypt pdf.Dict
	// Imports says what the pages imported from a document bring besides
	// themselves (merge.go). PageLabels, when not zero, is the /PageLabels
	// of a new document; the edited document's is changed by a patch.
	Imports    map[*pdf.Document]Import
	PageLabels pdf.Dict
	// Sig, when set, names the new object that is a signature dictionary
	// being made; see [Update].
	Sig *Sig
	// Packed writes a new file with object streams and a cross-reference
	// stream ([Write]); see pdfwrite.Writer.Packed.
	Packed bool
	// What makes a new file smaller ([Write]; optimise.go). Prune writes
	// with every page, and with the form XObjects, tiling patterns and
	// Type 3 fonts its content draws, the resources that content names and
	// no others. Join writes streams and fonts that are the same once.
	// Compress stores streams with the Flate filter that the sources have
	// plain; see pdfwrite.Importer.Compress. Drop names what is left out.
	Prune, Join, Compress bool
	Drop                  Drop
	// Replace holds objects of the documents of the pages to write in
	// place of what they have, by object number, in the space of their
	// document: images made smaller ([Write]).
	Replace map[*pdf.Document]map[int32]pdf.Object
	// Linear writes a new file linearised ([Write]); see
	// pdfwrite.Writer.Linear.
	Linear bool
	// With OutlineSet, Outline is the outline of the result in place of
	// the edited document's (outline.go): alone, or with what imported
	// pages bring after it. OutlinePrune leaves out the entries that led
	// to pages which are not in the result.
	Outline                                []OutlineItem
	OutlineSet, OutlineAlone, OutlinePrune bool
}

// Sig is a signature dictionary an update adds: Objects[Object], with a
// /Contents of the length the signature may take and a /ByteRange. Update
// sets Contents and ByteRange to where in the file it wrote the two, from
// their first byte to past their last: the signer writes the ranges the
// signature covers into the room of the one, pads it with spaces, and the
// signature into the other.
type Sig struct {
	Object              int
	Contents, ByteRange [2]int64
}

// MayAssemble reports whether the permissions of d allow reassembling it
// (bit 11 of /P), which writing it decrypted and importing its pages is.
func MayAssemble(d *pdf.Document) bool {
	prot, ok := d.Protection()
	return !ok || prot.Owner || prot.Permissions&pdf.PermAssemble != 0
}

// Write writes doc to w as a new file. Nothing is written when it fails,
// but for an error of w itself.
func Write(w io.Writer, doc Doc) error {
	if len(doc.Pages) == 0 {
		return errors.New("the document has no pages")
	}
	b := newBuilder(doc, nil)
	if err := b.build(); err != nil {
		return err
	}
	b.w.Packed = doc.Packed
	if doc.Linear {
		b.w.Linear = &pdfwrite.Linear{Pages: b.pageRefs}
	}
	return b.write(w)
}

// Errors of Update.
var (
	ErrNoBase   = errors.New("a new document has no file to update")
	ErrRepaired = errors.New("the file needed a repair")
)

// Update writes the file of doc.Base to w and appends to it what makes it
// doc (PDF 2.0, 7.5.6): the pages of the edited document keep their
// objects and numbers, deleted ones and what hung on them alone are freed,
// so that references to them read as null, and imported pages are copied
// in. A document whose pages are unchanged is written as it is. Nothing is
// written when it fails, but for an error of w itself.
func Update(w io.Writer, doc Doc) error {
	base := doc.Base
	if base == nil {
		return ErrNoBase
	}
	ub, ok := base.UpdateBase()
	if !ok {
		return ErrRepaired
	}
	if len(doc.Pages) == 0 {
		return errors.New("the document has no pages")
	}
	if unchanged(doc) && len(doc.Patches) == 0 && !doc.OutlineSet {
		return base.WriteSource(w)
	}
	b := newBuilder(doc, &ub)
	if err := b.build(); err != nil {
		return err
	}
	if doc.Sig != nil {
		b.w.Sig = b.newObject(int32(doc.Sig.Object))
	}
	if err := b.write(w); err != nil {
		return err
	}
	if doc.Sig != nil {
		doc.Sig.Contents, doc.Sig.ByteRange = b.w.SigContents, b.w.SigByteRange
	}
	return nil
}

// unchanged reports whether doc has the pages of its base, in their order
// and turned as they are, with nothing drawn on them.
func unchanged(doc Doc) bool {
	if len(doc.Pages) != doc.Base.PageCount() {
		return false
	}
	for i, p := range doc.Pages {
		if !p.Own || p.Index != i || p.Rotate%360 != 0 || len(p.Draws) > 0 || p.Geo != nil {
			return false
		}
	}
	return true
}

// A builder puts the objects of one output together.
type builder struct {
	doc Doc
	w   *pdfwrite.Writer
	// upd describes the edited file for an incremental update; nil when
	// a new file is written.
	upd *pdf.UpdateBase
	// patched holds the changed objects of the edited document, newOut
	// the output numbers of the new objects once referred to.
	patched map[int32]pdf.Object
	newOut  map[int32]pdfwrite.Ref
	// lead is the document the output takes after where it has none of
	// its own: the edited one, or the one the first page comes from; nil
	// for a document of blank pages.
	lead *source

	// sources are the sources of the pages, the base first, then in the
	// order their first page comes, by document and whether their pages
	// are own.
	sources []*source
	bySrc   map[srcKey]*source

	catalog, pages, info pdfwrite.Ref
	// form is the interactive form when imported pages bring fields,
	// names the root field names the output has.
	form  pdf.Object
	names map[string]bool
	// outlines is the outline of the output where the edited document
	// has none to extend, names2 the /Names of its catalogue with the
	// named destinations imported pages bring; dropDests says that the
	// names of an old /Dests dictionary are in that tree.
	outlines, names2 pdf.Object
	dropDests        bool
	// noOutline says that the output has no outline though the edited
	// document has one.
	noOutline bool

	// pageRes holds, by output page, the resources of the pages that lose
	// some to pruning, in their source's space; srcOwn says that
	// doc.ObjectSrc is the builder's own map.
	pageRes []pdf.Object
	srcOwn  bool
	// pageRefs are the pages of the output, in order.
	pageRefs []pdfwrite.Ref
	// pageAnnots holds, by output page, the annotations of the pages of
	// the edited document whose geometry moves them.
	pageAnnots []pdf.Object
	// joined holds the output numbers of the objects written once for
	// all that are the same, by their sums; docIDs numbers the documents.
	joined map[sum]pdfwrite.Ref
	docIDs map[*pdf.Document]uint64
	// st is the structure tree of the output where imported pages bring
	// theirs (structure.go).
	st *structMerge
	// pageGeo holds the geometry of the pages of the output that move,
	// by their numbers.
	pageGeo map[pdfwrite.Ref]*Geometry
}

type srcKey struct {
	d   *pdf.Document
	own bool
}

// source is one source in an output: its importer and the output numbers
// of its pages.
type source struct {
	b   *builder
	d   *pdf.Document
	im  *pdfwrite.Importer
	own bool
	// shared is, for pages imported from the edited document, the source
	// of its own pages: what they share with them (fonts, images, layers)
	// is copied once.
	shared *source

	// isPage holds the object numbers of every source page, pageOut the
	// output number of the first copy of each one in the output.
	isPage  map[int32]bool
	pageOut map[int32]pdfwrite.Ref
	// skip holds source objects never copied: the /Encrypt dictionary,
	// and for own pages what hangs on deleted ones alone, which dead
	// holds too: an update frees it.
	skip map[int32]bool
	dead map[int32]bool
	// fields is what pages imported with their fields bring.
	fields *fieldCopy

	// pr finds the unused resources of what the source's importer
	// copies; sums holds the sums of objects, summing those being summed.
	pr      *pruner
	sums    map[int32]sum
	summing map[int32]bool
	// st is the structure tree the source's pages bring.
	st *srcStruct
}

func newBuilder(doc Doc, upd *pdf.UpdateBase) *builder {
	b := &builder{doc: doc, w: pdfwrite.New(), upd: upd, bySrc: map[srcKey]*source{}, newOut: map[int32]pdfwrite.Ref{}}
	if upd != nil {
		base := pdfwrite.Base{
			Size: upd.Size, Prev: upd.Startxref, Next: upd.Next, Stream: upd.XrefStream,
			Gen:   doc.Base.Generation,
			Crypt: doc.Base.Encryptor(),
		}
		if enc := doc.Base.Trailer().Get("Encrypt"); !enc.IsNull() {
			// The encryption dictionary stays as it is: by reference,
			// or written again where it is direct.
			base.Encrypt = enc
			if r, ok := enc.Ref(); ok {
				base.Encrypt = pdfwrite.Ref(r.Num).Object()
			}
		}
		b.w = pdfwrite.NewUpdate(base)
	}
	if doc.Base != nil {
		b.patched = patches(doc)
		b.source(doc.Base, true)
	}
	for _, p := range doc.Pages {
		if p.Src != nil {
			b.source(p.Src, p.Own)
		}
	}
	if len(b.sources) > 0 {
		b.lead = b.sources[0]
	}
	// The documents new objects are made of, in the order of the objects.
	made := make([]int, 0, len(doc.ObjectSrc))
	for i := range doc.ObjectSrc {
		made = append(made, i)
	}
	slices.Sort(made)
	for _, i := range made {
		b.source(doc.ObjectSrc[i], false)
	}
	return b
}

// source returns the import state of d, made when it is first met.
func (b *builder) source(d *pdf.Document, own bool) *source {
	k := srcKey{d, own}
	if x, ok := b.bySrc[k]; ok {
		return x
	}
	x := &source{
		b:       b,
		d:       d,
		im:      b.w.Import(d),
		own:     own,
		isPage:  map[int32]bool{},
		pageOut: map[int32]pdfwrite.Ref{},
		skip:    map[int32]bool{},
	}
	x.im.MapRef = x.ref
	if own {
		for num, o := range b.doc.Replace[d] {
			if _, ok := b.patched[num]; !ok {
				b.patched[num] = o
			}
		}
		x.im.Patch = b.patched
		// Fields of deleted pages leave holes in the lists of fields.
		x.im.Compact = map[pdf.Name]bool{"Fields": true, "Kids": true, "CO": true, "Annots": true}
	} else {
		// /Parent leads up a tree the output does not have: the page
		// tree, a field's parents. Only the links the builder makes
		// itself stay.
		x.im.Drop = map[pdf.Name]bool{"Parent": true}
		x.shared = b.bySrc[srcKey{d, true}]
		if r := b.doc.Replace[d]; len(r) > 0 {
			x.im.Patch = maps.Clone(r)
		}
	}
	b.dropKeys(x.im)
	x.im.Compress = b.doc.Compress && b.upd == nil
	for i := range d.PageCount() {
		if r, ok := d.PageRef(i + 1); ok {
			x.isPage[r.Num] = true
		}
	}
	if r, ok := d.Trailer().Get("Encrypt").Ref(); ok {
		x.skip[r.Num] = true
	}
	b.bySrc[k] = x
	b.sources = append(b.sources, x)
	return x
}

// ref returns the output number of a source object, numbering it for
// copying when it is first met, or 0 when the reference is written as
// null: a page that is not in the output, a page tree node, a missing
// object. The edited document's catalogue is the output's.
func (x *source) ref(r pdf.Ref) pdfwrite.Ref {
	if r.Gen == newGen {
		return x.b.newObject(r.Num)
	}
	if r.Num <= 0 || x.skip[r.Num] {
		return 0
	}
	if x.own && x.b.upd != nil {
		// An update keeps the edited file's objects where they are.
		if r.Num >= x.b.upd.Next {
			return 0
		}
		return pdfwrite.Ref(r.Num)
	}
	if n, ok := x.pageOut[r.Num]; ok {
		return n
	}
	if n, ok := x.structRef(r.Num); ok {
		return n
	}
	if x.shared != nil {
		if n := x.shared.ref(r); n != x.b.catalog {
			return n
		}
		return 0
	}
	if x.isPage[r.Num] {
		return 0
	}
	if n, ok := x.im.Copied(r); ok {
		return n
	}
	o, err := x.d.Get(r)
	if err != nil || o.IsNull() {
		return 0
	}
	if d, ok := o.Dict(); ok {
		// Reached other than through /Parent: still not part of a page.
		switch t, _ := d.Get("Type").Name(); t {
		case "Catalog":
			if x.own {
				return x.b.catalog
			}
			return 0
		case "Page", "Pages", "XRef", "ObjStm":
			return 0
		}
	}
	if x.b.doc.Join && x.b.upd == nil && joins(o) {
		return x.join(r)
	}
	return x.im.Copy(r)
}

// build makes the catalogue, the page tree and the pages.
func (b *builder) build() error {
	if b.upd != nil && unchanged(b.doc) {
		return b.buildPatches()
	}
	if b.upd != nil {
		r, ok := b.doc.Base.Trailer().Get("Root").Ref()
		if !ok {
			return ErrRepaired
		}
		b.catalog = pdfwrite.Ref(r.Num) // replaced below
	} else {
		b.catalog = b.w.Alloc() // filled in below
	}
	b.pages = b.w.Alloc()
	out := make([]pdfwrite.Ref, len(b.doc.Pages))
	b.pageRefs = out
	kids := make(pdf.Array, len(out))
	for i, p := range b.doc.Pages {
		if p.Src == nil {
			out[i] = b.w.Alloc()
			kids[i] = out[i].Object()
			continue
		}
		x := b.bySrc[srcKey{p.Src, p.Own}]
		r, ok := x.d.PageRef(p.Index + 1)
		if b.upd != nil && p.Own && ok && r.Num > 0 {
			out[i] = pdfwrite.Ref(r.Num) // replaced below
		} else {
			out[i] = b.w.Alloc()
		}
		kids[i] = out[i].Object()
		if _, ok := x.pageOut[r.Num]; !ok {
			x.pageOut[r.Num] = out[i]
		}
	}
	for i, p := range b.doc.Pages {
		if p.Geo != nil && p.Geo.Moves {
			if b.pageGeo == nil {
				b.pageGeo = map[pdfwrite.Ref]*Geometry{}
			}
			b.pageGeo[out[i]] = p.Geo
		}
	}
	// Before the changed objects of the edited document are written.
	b.movePages()
	b.moveDests()
	if b.doc.Base != nil {
		x := b.bySrc[srcKey{b.doc.Base, true}]
		x.pruneDeleted()
		if b.upd != nil {
			x.setPatched()
			x.freeDeleted()
		}
	}
	// Before anything of a source is copied: pruning changes objects.
	if b.doc.Prune && b.upd == nil {
		b.prunePages()
	}
	// Before the pages: their keys of the structure tree, and the forms
	// they draw with theirs.
	b.prepareStructure()
	// Pages are made once every page has its number, so links between
	// them can point at the copies.
	for i, p := range b.doc.Pages {
		if p.Src == nil {
			b.w.Set(out[i], b.blank(p))
			continue
		}
		x := b.bySrc[srcKey{p.Src, p.Own}]
		r, _ := x.d.PageRef(p.Index + 1)
		dict, err := x.page(p, i, x.pageOut[r.Num] == out[i])
		if err != nil {
			return err
		}
		b.w.Set(out[i], dict.Object())
	}
	for _, x := range b.sources {
		x.finishFields()
	}
	switch {
	case b.doc.OutlineSet:
		if root, ok := b.setOutline(); ok {
			b.outlines = root.Object()
		} else {
			b.noOutline = true
		}
	case len(b.doc.Imports) > 0:
		b.mergeOutlines()
	}
	if len(b.doc.Imports) > 0 {
		b.mergeDests()
	}
	b.writeStructure()
	b.form = b.formDict()

	b.w.Set(b.pages, pdf.NewDict(
		pdf.Entry{Key: "Type", Val: pdf.Name("Pages").Object()},
		pdf.Entry{Key: "Kids", Val: kids.Object()},
		pdf.Entry{Key: "Count", Val: pdf.Integer(int64(len(out)))},
	).Object())

	cat, err := b.catalogDict()
	if err != nil {
		return err
	}
	b.w.Set(b.catalog, cat.Object())

	// The information dictionary is the edited document's, or the first
	// source's.
	if !b.doc.Info.IsZero() {
		b.info = b.w.Add(b.doc.Info.Object())
	} else if x := b.lead; x != nil {
		info := x.d.Trailer().Get("Info")
		if r, ok := info.Ref(); ok {
			b.info = x.ref(r)
		} else if info.Kind() == pdf.KindDict {
			b.info = b.w.Add(x.im.Map(info))
		}
	}
	b.w.Version = b.version()
	return nil
}

// freeDeleted frees, in an update, the deleted pages of the edited file
// and what hung on them alone, and replaces what listed them: the form
// and the fields that keep some of their kids.
func (x *source) freeDeleted() {
	for i := range x.d.PageCount() {
		if r, ok := x.d.PageRef(i + 1); ok {
			if _, kept := x.pageOut[r.Num]; !kept {
				x.b.w.Free(r.Num)
			}
		}
	}
	if len(x.dead) == 0 {
		return
	}
	for n := range x.dead {
		x.b.w.Free(n)
	}
	cat, _ := x.d.Catalog()
	if r, ok := cat.Get("AcroForm").Ref(); ok {
		x.b.w.Set(pdfwrite.Ref(r.Num), x.im.Map(x.obj(r)))
	}
	form, _ := x.d.GetDict(cat, "AcroForm")
	fields, _ := x.d.Resolve(form.Get("Fields")).Array()
	seen := map[int32]bool{}
	var walk func(o pdf.Object)
	walk = func(o pdf.Object) {
		r, ok := o.Ref()
		if !ok || x.skip[r.Num] || seen[r.Num] || len(seen) >= maxFieldNodes {
			return
		}
		seen[r.Num] = true
		node, _ := x.d.Resolve(o).Dict()
		kids, _ := x.d.Resolve(node.Get("Kids")).Array()
		lost := false
		for _, k := range kids {
			if kr, ok := k.Ref(); ok && x.skip[kr.Num] {
				lost = true
			}
			walk(k)
		}
		if lost {
			x.b.w.Set(pdfwrite.Ref(r.Num), x.im.Map(x.obj(r)))
		}
	}
	for _, f := range fields {
		walk(f)
	}
}

// maxFieldNodes bounds the walk of a form's field tree.
const maxFieldNodes = 1 << 16

// pruneDeleted marks what hangs on deleted pages of the edited document
// alone as not to be copied: their annotations, and form fields whose
// widgets were all on them.
func (x *source) pruneDeleted() {
	dead := map[int32]bool{}
	var kept []pdf.Dict
	for i := range x.d.PageCount() {
		r, ok := x.d.PageRef(i + 1)
		if !ok {
			continue
		}
		page, err := x.d.Page(i + 1)
		if err != nil {
			continue
		}
		if _, ok := x.pageOut[r.Num]; ok {
			kept = append(kept, page)
			continue
		}
		annots, _ := x.d.Resolve(page.Get("Annots")).Array()
		for _, a := range annots {
			if ar, ok := a.Ref(); ok {
				dead[ar.Num] = true
			}
		}
	}
	if len(dead) == 0 {
		return
	}
	// A kept page may list an annotation of a deleted one too.
	for _, page := range kept {
		annots, _ := x.d.Resolve(page.Get("Annots")).Array()
		for _, a := range annots {
			if ar, ok := a.Ref(); ok {
				delete(dead, ar.Num)
			}
		}
	}
	x.dead = dead
	for n := range dead {
		x.skip[n] = true
	}
	// A field dies with all its kids.
	cat, _ := x.d.Catalog()
	form, _ := x.d.GetDict(cat, "AcroForm")
	fields, _ := x.d.Resolve(form.Get("Fields")).Array()
	visits := 0
	seen := map[int32]bool{}
	var walk func(o pdf.Object) bool // reports whether o is dead
	walk = func(o pdf.Object) bool {
		r, ok := o.Ref()
		if !ok {
			return false
		}
		if x.skip[r.Num] {
			return true
		}
		if seen[r.Num] || visits >= maxFieldNodes {
			return false
		}
		seen[r.Num] = true
		visits++
		node, _ := x.d.Resolve(o).Dict()
		kids, _ := x.d.Resolve(node.Get("Kids")).Array()
		if len(kids) == 0 {
			return false
		}
		all := true
		for _, k := range kids {
			if !walk(k) {
				all = false
			}
		}
		if all {
			x.skip[r.Num] = true
			x.dead[r.Num] = true
		}
		return all
	}
	for _, f := range fields {
		walk(f)
	}
}

// catalogDict makes the output's catalogue: the edited document's with a
// new page tree, or a new one with the language of the first source that
// has one. The optional content properties of every source are merged.
func (b *builder) catalogDict() (pdf.Dict, error) {
	entries := []pdf.Entry{
		{Key: "Type", Val: pdf.Name("Catalog").Object()},
		{Key: "Pages", Val: b.pages.Object()},
	}
	if x := b.own(); x != nil {
		cat, err := x.d.Catalog()
		if err != nil {
			return pdf.Dict{}, err
		}
		if r, ok := x.d.Trailer().Get("Root").Ref(); ok {
			if p, ok := x.obj(r).Dict(); ok && x.obj(r).Kind() == pdf.KindDict {
				cat = p // patched
			}
		}
		for k, v := range cat.All() {
			if b.dropped(k, false) {
				continue
			}
			switch k {
			case "Type", "Pages", "OCProperties":
				continue
			case "AcroForm":
				if !b.form.IsNull() {
					continue // below
				}
			case "Outlines":
				if !b.outlines.IsNull() || b.noOutline {
					continue
				}
			case "Names":
				if !b.names2.IsNull() {
					continue
				}
			case "Dests":
				if b.dropDests {
					continue
				}
			case "MarkInfo":
				if b.st != nil {
					continue // below
				}
			case "StructTreeRoot":
				if b.st != nil && b.st.lead != nil {
					continue // a tree the edited document has not as an object of its own
				}
			}
			entries = append(entries, pdf.Entry{Key: k, Val: x.im.Map(v)})
		}
	} else {
		for _, x := range b.sources {
			cat, err := x.d.Catalog()
			if err != nil {
				return pdf.Dict{}, err
			}
			if v := cat.Get("Lang"); !v.IsNull() {
				entries = append(entries, pdf.Entry{Key: "Lang", Val: x.im.Map(v)})
				break
			}
		}
	}
	if oc := b.ocProperties(); !oc.IsNull() {
		entries = append(entries, pdf.Entry{Key: "OCProperties", Val: oc})
	}
	if !b.outlines.IsNull() {
		entries = append(entries, pdf.Entry{Key: "Outlines", Val: b.outlines})
	}
	if !b.names2.IsNull() {
		entries = append(entries, pdf.Entry{Key: "Names", Val: b.names2})
	}
	if !b.doc.PageLabels.IsZero() && b.own() == nil {
		entries = append(entries, pdf.Entry{Key: "PageLabels", Val: b.doc.PageLabels.Object()})
	}
	if b.doc.XMP != nil {
		meta := b.w.Add(pdf.NewStream(pdf.NewDict(
			pdf.Entry{Key: "Type", Val: pdf.Name("Metadata").Object()},
			pdf.Entry{Key: "Subtype", Val: pdf.Name("XML").Object()},
		), b.doc.XMP).Object())
		entries = append(entries, pdf.Entry{Key: "Metadata", Val: meta.Object()})
	}
	if !b.form.IsNull() {
		entries = append(entries, pdf.Entry{Key: "AcroForm", Val: b.form})
	}
	if b.st != nil {
		if b.st.lead != nil {
			entries = append(entries, pdf.Entry{Key: "StructTreeRoot", Val: b.st.root.Object()})
		}
		entries = append(entries, pdf.Entry{Key: "MarkInfo", Val: b.markInfo()})
	}
	if b.upd != nil {
		// An update keeps the header: a newer version goes into the
		// catalogue.
		if v := b.version(); v > b.doc.Base.Version() {
			entries = append(entries, pdf.Entry{Key: "Version", Val: pdf.Name(v).Object()})
		}
	}
	return pdf.NewDict(entries...), nil
}

// version returns the newest version of the sources, by their headers and
// catalogues, and at least 1.7 for a new file.
func (b *builder) version() string {
	v := "1.7"
	if b.upd != nil {
		v = "1.0"
	}
	for _, x := range b.sources {
		if h := x.d.Version(); validVersion(h) && h > v {
			v = h
		}
		cat, _ := x.d.Catalog()
		if n, ok := x.d.Resolve(cat.Get("Version")).Name(); ok && validVersion(string(n)) && string(n) > v {
			v = string(n)
		}
	}
	return v
}

// validVersion reports whether v reads as a PDF version, "1.4" or "2.0".
func validVersion(v string) bool {
	return len(v) == 3 && v[0] >= '1' && v[0] <= '9' && v[1] == '.' && v[2] >= '0' && v[2] <= '9'
}

// write writes the output.
func (b *builder) write(w io.Writer) error {
	t := pdfwrite.Trailer{Root: b.catalog, Info: b.info}
	if b.upd == nil && b.doc.Crypt != nil {
		b.w.Crypt, b.w.Encrypt = b.doc.Crypt, b.w.Add(b.doc.Encrypt.Object())
	}
	if b.upd != nil {
		if err := b.doc.Base.WriteSource(w); err != nil {
			return err
		}
	}
	if x := b.own(); x != nil {
		// The output stands for the edited file.
		if id, ok := x.d.Resolve(x.d.Trailer().Get("ID")).Array(); ok && len(id) == 2 {
			if s, ok := x.d.Resolve(id[0]).Str(); ok && len(s) > 0 {
				t.ID = s
			}
		}
	}
	return b.w.Write(w, t)
}

// Page attributes that are not copied: the page tree is new and the
// rotation rewritten. For an imported page the annotations are rewritten
// too, and beads, thumbnails and the structure tree's key are dropped.
var (
	ownDropped      = map[pdf.Name]bool{"Type": true, "Parent": true, "Rotate": true}
	importedDropped = map[pdf.Name]bool{
		"Type": true, "Parent": true, "Rotate": true, "Annots": true,
		"B": true, "Thumb": true, "StructParents": true,
	}
)

// pageDict returns the dictionary of a source page as it is written, in
// the source's space: with the attributes it inherits, and changed where
// it is patched.
func (x *source) pageDict(p Page) (pdf.Dict, error) {
	src, err := x.d.Page(p.Index + 1) // with the inherited attributes
	if err != nil {
		return pdf.Dict{}, fmt.Errorf("page %d: %w", p.Index, err)
	}
	if r, ok := x.d.PageRef(p.Index + 1); ok && x.own {
		if o, ok := x.b.patched[r.Num]; ok {
			// A patched page: its entries over the inherited ones.
			// Patches of pages set entries, they remove none.
			pd, _ := o.Dict()
			for k, v := range pd.All() {
				src = src.With(k, v)
			}
		}
	}
	return src, nil
}

// page makes the dictionary of output page i.
func (x *source) page(p Page, i int, first bool) (pdf.Dict, error) {
	src, err := x.pageDict(p)
	if err != nil {
		return pdf.Dict{}, err
	}
	// The resources without those nothing names, before a drawing adds
	// to them.
	if res := x.b.pageRes; res != nil && !res[i].IsNull() {
		src = src.With("Resources", res[i])
	}
	if a := x.b.pageAnnots; a != nil && !a[i].IsNull() {
		src = src.With("Annots", a[i])
	}
	if len(p.Draws) > 0 {
		src = x.b.drawn(src, x.resolve, p.Draws)
	}
	if p.Geo != nil {
		src = x.b.geometry(src, x, p.Geo)
	}
	entries := []pdf.Entry{
		{Key: "Type", Val: pdf.Name("Page").Object()},
		{Key: "Parent", Val: x.b.pages.Object()},
	}
	dropped := importedDropped
	if x.own {
		dropped = ownDropped
	}
	for k, v := range src.All() {
		if dropped[k] || x.b.dropped(k, true) {
			continue
		}
		if k == "Annots" {
			// Written in place, without the annotations of deleted
			// pages.
			v = x.d.Resolve(v)
		}
		entries = append(entries, pdf.Entry{Key: k, Val: x.im.Map(v)})
	}
	if rot := Rotation(x.d.Resolve(src.Get("Rotate")), p.Rotate); rot != 0 {
		entries = append(entries, pdf.Entry{Key: "Rotate", Val: pdf.Integer(int64(rot))})
	}
	if !x.own {
		if annots := x.annots(src.Get("Annots"), p.Fields && first, first, p.Geo); len(annots) > 0 {
			entries = append(entries, pdf.Entry{Key: "Annots", Val: annots.Object()})
		}
		if r, ok := x.d.PageRef(p.Index + 1); ok && first && x.st != nil {
			if k, ok := x.st.pageKey[r.Num]; ok {
				entries = append(entries, pdf.Entry{Key: "StructParents", Val: pdf.Integer(k)})
			}
		}
	}
	return pdf.NewDict(entries...), nil
}

// ocProperties returns the optional content properties of the output: the
// one source document's that has them as they are, or those of several
// merged. The groups of all are listed; the default configuration is the
// first one's, with the state, the usage applications, the order, the
// radio button groups and the locks every document gives its own groups.
// Alternate configurations are left out when merging. Pages imported from the edited
// document share its groups.
func (b *builder) ocProperties() pdf.Object {
	var with []*source
	done := map[*pdf.Document]bool{}
	for _, x := range b.sources {
		if done[x.d] {
			continue
		}
		cat, _ := x.d.Catalog()
		if _, ok := x.d.GetDict(cat, "OCProperties"); ok {
			with = append(with, x)
			done[x.d] = true
		}
	}
	switch len(with) {
	case 0:
		return pdf.Null
	case 1:
		cat, _ := with[0].d.Catalog()
		return with[0].im.Map(cat.Get("OCProperties"))
	}
	// One configuration has one /BaseState and one /Intent for all groups,
	// and the sources may differ in both. So every group starts on, those
	// off in their own document are listed, and a group of an intent its
	// own configuration does not consider, which shows always, stays on.
	var ocgs pdf.Array
	seen := map[pdf.Object]bool{}
	d := []pdf.Entry{
		{Key: "BaseState", Val: pdf.Name("ON").Object()},
		{Key: "Intent", Val: pdf.Name("All").Object()},
	}
	lists := map[pdf.Name]pdf.Array{}
	for i, x := range with {
		cat, _ := x.d.Catalog()
		props, _ := x.d.GetDict(cat, "OCProperties")
		def, _ := x.d.GetDict(props, "D")
		list := func(k pdf.Name) pdf.Array {
			a, _ := x.d.Resolve(def.Get(k)).Array()
			return a
		}
		base, _ := x.d.Resolve(def.Get("BaseState")).Name()
		off := map[pdf.Object]bool{}
		for _, g := range list("ON") {
			off[g] = false
		}
		for _, g := range list("OFF") {
			off[g] = true
		}
		intent := x.ocIntent(def)
		optional := map[pdf.Object]bool{}
		groups, _ := x.d.Resolve(props.Get("OCGs")).Array()
		for _, g := range groups {
			o := x.im.Map(g)
			if o.Kind() != pdf.KindRef || seen[o] {
				continue
			}
			seen[o] = true
			ocgs = append(ocgs, o)
			if group, _ := x.d.Resolve(g).Dict(); x.ocIntent(group)&intent == 0 {
				continue
			}
			optional[g] = true
			hidden, listed := off[g]
			if !listed {
				hidden = base == "OFF"
			}
			if hidden {
				lists["OFF"] = append(lists["OFF"], o)
			}
		}
		for _, e := range list("AS") {
			app, ok := x.d.Resolve(e).Dict()
			if !ok {
				continue
			}
			var in pdf.Array
			of, _ := x.d.Resolve(app.Get("OCGs")).Array()
			for _, g := range of {
				if optional[g] {
					in = append(in, g)
				}
			}
			if len(in) > 0 {
				lists["AS"] = append(lists["AS"], x.im.Map(app.With("OCGs", in.Object()).Object()))
			}
		}
		for _, k := range []pdf.Name{"Order", "RBGroups", "Locked"} {
			for _, e := range list(k) {
				if o := x.im.Map(e); !o.IsNull() {
					lists[k] = append(lists[k], o)
				}
			}
		}
		if i == 0 {
			for k, v := range def.All() {
				switch k {
				case "BaseState", "Intent", "ON", "OFF", "AS", "Order", "RBGroups", "Locked":
				default:
					d = append(d, pdf.Entry{Key: k, Val: x.im.Map(v)})
				}
			}
		}
	}
	for _, k := range []pdf.Name{"OFF", "AS", "Order", "RBGroups", "Locked"} {
		if a, ok := lists[k]; ok {
			d = append(d, pdf.Entry{Key: k, Val: a.Object()})
		}
	}
	return pdf.NewDict(
		pdf.Entry{Key: "OCGs", Val: ocgs.Object()},
		pdf.Entry{Key: "D", Val: pdf.NewDict(d...).Object()},
	).Object()
}

// ocIntent returns the intents of d, an optional content group or a
// configuration, as a set of bits: View, Design and any other; View when
// it names none.
func (x *source) ocIntent(d pdf.Dict) uint8 {
	const view, design, other = 1, 2, 4
	one := func(o pdf.Object) uint8 {
		switch n, _ := x.d.Resolve(o).Name(); n {
		case "":
			return 0
		case "View":
			return view
		case "Design":
			return design
		case "All":
			return view | design | other
		}
		return other
	}
	o := x.d.Resolve(d.Get("Intent"))
	if a, ok := o.Array(); ok {
		var s uint8
		for _, e := range a {
			s |= one(e)
		}
		return s
	}
	if s := one(o); s != 0 {
		return s
	}
	return view
}

// obj returns object r of the edited document as it is to be written:
// patched, or as the file has it.
func (x *source) obj(r pdf.Ref) pdf.Object {
	if o, ok := x.b.patched[r.Num]; ok {
		return o
	}
	return x.d.Resolve(r.Object())
}

// setPatched replaces, in an update, the objects of the edited document
// that are patched.
func (x *source) setPatched() {
	for num, o := range x.b.patched {
		if !x.skip[num] {
			x.b.w.Set(pdfwrite.Ref(num), x.im.Map(o))
		}
	}
}

// buildPatches makes an update of a document whose pages are unchanged:
// the patched objects and the new ones alone.
func (b *builder) buildPatches() error {
	x := b.own()
	r, ok := x.d.Trailer().Get("Root").Ref()
	if !ok {
		return ErrRepaired
	}
	b.catalog = pdfwrite.Ref(r.Num)
	if !b.doc.Info.IsZero() {
		b.info = b.w.Add(b.doc.Info.Object())
	} else if info, ok := x.d.Trailer().Get("Info").Ref(); ok {
		b.info = x.ref(info)
	}
	if b.doc.OutlineSet {
		// The catalogue names the new outline, or none.
		cat, ok := x.obj(r).Dict()
		if !ok || x.obj(r).Kind() != pdf.KindDict {
			return ErrRepaired
		}
		p := Patch{Del: []pdf.Name{"Outlines"}}
		if root, ok := b.setOutline(); ok {
			p = Patch{Set: []pdf.Entry{{Key: "Outlines", Val: b.alias(root)}}}
		}
		b.patched[r.Num] = apply(cat, p).Object()
	}
	x.setPatched()
	return nil
}
