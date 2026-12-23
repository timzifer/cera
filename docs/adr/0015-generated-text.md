# 0015. Generated text is laid out with forma

- Status: accepted
- Date: 2026-12-23
- Milestone: M9

## Context

cera writes text of its own: the values of form fields, notes and stamps,
the text over redactions, and what a caller draws on a `Canvas`. Each
character was shown by one glyph, from left to right. That is right for most
languages in Latin, Greek, Cyrillic and Han, but Arabic did not join and ran
the wrong way, Indic scripts fell apart, a letter with a combining accent
showed two characters, and lines broke only at spaces, so that a paragraph
of Japanese broke between any two characters.

## Decision

[forma](https://github.com/timzifer/forma) lays out this text: it finds the
characters, the places where a line may break and the direction, and shapes
what an embedded font shows, a caller's or a fallback font. It is written for
cera, pinax and figure, has no dependencies, and is compared with HarfBuzz and
the tests of Unicode.

- `formtext.go` splits a paragraph into items of one font, direction and
  script. A font is chosen for a whole character with its accents: the
  encoder's own, else the first fallback font that has all of it.
- The simple font of a field and the standard 14 fonts keep their codes and
  widths, without kerning, as other viewers show them. A letter and an accent
  are composed where the font has them so, and brackets are mirrored.
- Glyphs are placed as they were laid out, with `TJ` and `Ts`, relative to the
  widths the file declares.
- `/ToUnicode` gives a glyph all the text it shows, such as the letters of a
  ligature. A glyph can stand for one text only: where it shows another, or
  several glyphs show a text together, they are in a `/Span` with
  `/ActualText`. What a glyph stands for is what the editor showed with it
  first, so that a document saved twice is the same file.
- A box of a comb holds one character with its accents.

The levels of text extraction (`textbidi.go`) come from forma as well, in
place of golang.org/x/text/unicode/bidi, which gave brackets between scripts
the wrong side.

At first go-opentype still read the fonts of documents and made the subsets;
since [ADR 0016](0016-font-programs.md) forma does that too.

## Consequences

- Text in every script that a font has the rules for is right, in forms,
  annotations and drawings.
- Latin text in an embedded font is kerned and has ligatures: it can be
  narrower than before. In the standard fonts nothing changes, but for lines
  that now break after a hyphen, too.
- The fallback fonts are still Arimo and those of the `FontProvider` for
  Chinese, Japanese and Korean. A field with Arabic needs a font that has it.

- Other readers can give Arabic with vowel signs, and brackets around Arabic
  digits, in another order. cera reads `كِتَابٌ لا (٢٣)` back as it was written.
  Poppler 24.02.0 (`pdftotext`, plain, `-layout` and `-raw`) and PDFium
  (pypdfium2 5.15.2) do not: they sort glyphs by where they are and do not use
  `/ActualText` for the order. From the same text in a PDF that Chromium 153
  wrote, Poppler reads exactly the same (plain and `-layout`), and PDFium errs
  in the same places. Text without vowel signs and brackets, such as
  `السلام عليكم`, is right in both. Nothing was normalized for this.

## Alternatives considered

- Kerning the standard fonts: their widths are fixed by the standard, their
  kerning is not in the file, and other viewers draw them without.
- A code of its own for each pair of glyph and text, in place of
  `/ActualText`: fonts with CFF outlines have no map from codes to glyphs.
