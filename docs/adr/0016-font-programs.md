# 0016: forma reads the fonts of documents

- Status: accepted
- Date: 2026-12-23

## Context

[ADR 0015](0015-generated-text.md) brought forma for the text that cera writes.
The fonts of documents were still read with go-opentype: two readers of fonts,
and two answers to what a glyph is. go-opentype was also not made for programs
out of PDF files. It took only the scale of a FontMatrix, so cera read the
matrices of CFF and Type 1 programs again (`cffcid.go`, `fontmatrix.go`); it
rejected dictionaries with a number that does not read, so cera rewrote them;
and it dropped glyphs of damaged programs without saying so.

## Decision

`forma/font` reads all font programs, makes the subsets and gives the weights
of variable fonts; `forma/shaping` finds vertical forms. The font files of the
stand-ins come from the modules `forma/fonts` and `forma/fonts/cjk`.

forma gives what is left of a damaged font, and never says that it is too
little. PDFium, MuPDF and pdf.js draw a stand-in then, and cera does as well:
`soundSFNT` checks that the tables glyphs come from are there and long enough,
and repairs them where that is known to help, before forma sees the program.
CFF and Type 1 programs need no repair.

Which glyph a code of a simple TrueType font shows follows PDF 2.0, 9.6.5.4,
more closely:

- the codes of a symbolic font are looked up in the Macintosh cmap as they
  are, not as characters;
- characters of a font with a Macintosh cmap only are found through Mac OS
  Roman;
- names that are no characters are looked up in the `post` table, also in a
  program that has a cmap;
- where a subset has an empty glyph for the character, and a shape for the
  code in the Macintosh cmap, that shape is drawn.

## Consequences

Compared on 5897 pages of the pdf.js, borb and veraPDF corpora with the
version before: the text is the same but for four files, where it is better.
187 pages look different, 137 of them closer to PDFium. Text that was missing
is there in a dozen files (`issue7769`, `cff_bluescale_small_zones`,
`issue_cff_unsigned_bbox`, `issue11131_reduced`, `bug1650302_reduced`). Two are
farther on purpose: the small capitals that `issue215` names, and what is left
of a glyph that contains itself.

- Outlines of CFF and Type 1 programs keep their cubic curves instead of an
  approximation with quadratic ones.
- A page that is drawn for the first time takes the same time, or a little
  less, with a third fewer allocations.
- A variable font is used at a weight at once; no instance is written, and no
  cache of them kept.
- `NewCanvasFont` and the fonts of a `FontProvider` can be WOFF or WOFF2.
