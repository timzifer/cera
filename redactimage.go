package cera

import (
	"bytes"
	"image"
	"math"

	"github.com/go-images/jpeg"

	"github.com/timzifer/cera/internal/pdf"
	"github.com/timzifer/cera/internal/pdfwrite"
)

// Images that reach into an area of a redaction, emptied in their own
// colour space: the samples of the area are set to zero, and a mask stops
// them from being painted — the image's soft mask or explicit mask
// emptied there too, its colour key matched by them, or else a stencil
// mask (/Mask) made for it, so that a page without transparency stays
// without. The samples are written with the Flate filter, in the colour
// space, the bits per component and the /Decode the image had. An image
// whose samples cannot be read so falls back to RGB (redactor.image).

// nativeSamples are the decoded samples of an image: h rows of stride
// bytes, n components of bpc bits each.
type nativeSamples struct {
	data         []byte
	w, h, n, bpc int
	stride       int
	colorSpace   pdf.Object // what the written image names, the image's own unless the filter says otherwise
}

// set sets component c of sample x of row y to v.
func (s *nativeSamples) set(x, y, c int, v uint32) {
	row := s.data[y*s.stride:]
	bit := (x*s.n + c) * s.bpc
	switch s.bpc {
	case 8:
		row[bit/8] = uint8(v)
	case 16:
		row[bit/8], row[bit/8+1] = uint8(v>>8), uint8(v)
	default: // 1, 2, 4: within a byte, from its high bits
		shift := 8 - s.bpc - bit%8
		mask := byte(1<<s.bpc-1) << shift
		row[bit/8] = row[bit/8]&^mask | byte(v)<<shift&mask
	}
}

// samples reads the samples of an image stream as they are, in its own
// colour space: through the filters but for an image filter, or through
// DCTDecode or JBIG2Decode. alpha reads a soft mask, stencil an explicit
// mask, both of one component. It fails for anything else, and for data
// it cannot read to the end.
func (r *redactor) samples(s *pdf.Stream, res pdf.Dict, alpha, stencil bool) (*nativeSamples, bool) {
	d := r.doc
	dict := s.Dict
	w, _ := d.integer(dict.Get("Width"))
	h, _ := d.integer(dict.Get("Height"))
	if w <= 0 || h <= 0 || int64(w)*int64(h) > maxCodecPixels {
		return nil, false
	}
	dec := d.r.DecodeBytes(dict, d.r.Raw(s))
	if dec.Recovered || len(dec.Data) == 0 {
		return nil, false
	}
	out := &nativeSamples{w: w, h: h, colorSpace: dict.Get("ColorSpace")}
	n := 1
	if !alpha && !stencil {
		cs, _ := d.colorSpace(dict.Get("ColorSpace"), res, 0)
		if cs == nil || cs.kind == csPattern {
			return nil, false
		}
		n = cs.n
	}
	switch dec.Image {
	case "":
		bpc, _ := d.integer(dict.Get("BitsPerComponent"))
		if stencil {
			bpc = 1
		}
		if bpc != 1 && bpc != 2 && bpc != 4 && bpc != 8 && bpc != 16 {
			return nil, false
		}
		out.n, out.bpc = n, bpc
		out.stride = (w*n*bpc + 7) / 8
		out.data = make([]byte, out.stride*h) // what the data lacks is zero, as it is drawn
		copy(out.data, dec.Data)
	case "JBIG2Decode":
		if alpha {
			return nil, false
		}
		dc := imageDecoder{d: d, res: res}
		pp, err := dc.jbig2(dict, dec.Data)
		if err != nil || pp.Width != w || pp.Height != h {
			return nil, false
		}
		out.data, out.n, out.bpc, out.stride = pp.Data, 1, 1, pp.Stride
		if !stencil {
			out.colorSpace = pdf.Name("DeviceGray").Object() // whatever the dictionary says
		}
	case "DCTDecode", "DCT":
		if stencil {
			return nil, false
		}
		img, err := jpeg.Decode(bytes.NewReader(dec.Data))
		if err != nil || img.Bounds().Dx() != w || img.Bounds().Dy() != h {
			return nil, false
		}
		// The rows packed, without what the decoder keeps beside them.
		tight := func(pix []byte, stride, comps int) []byte {
			b := make([]byte, 0, w*comps*h)
			for y := range h {
				b = append(b, pix[y*stride:][:w*comps]...)
			}
			return b
		}
		switch im := img.(type) {
		case *image.Gray:
			out.data, out.n = tight(im.Pix[im.PixOffset(0, 0):], im.Stride, 1), 1
		case *image.CMYK:
			// As the renderer reads them: the samples stored, not Go's
			// inversion of Adobe's.
			out.data, out.n = tight(im.Pix[im.PixOffset(0, 0):], im.Stride, 4), 4
			for i := range out.data {
				out.data[i] = 255 - out.data[i]
			}
		case *image.YCbCr:
			out.data, out.n = rgbBytes(im), 3
		default:
			return nil, false
		}
		if out.n != n {
			return nil, false
		}
		out.bpc, out.stride = 8, w*out.n
	default:
		return nil, false
	}
	return out, true
}

// emptied calls fn for each sample of an image of w by h samples that an
// area reaches into; inv takes the areas to the unit square of the image.
// A sample may come more than once.
func (r *redactor) emptied(inv Matrix, w, h int, fn func(x, y int)) {
	// The unit square of the image has its first row at the top.
	toSamples := Matrix{float64(w), 0, 0, -float64(h), 0, float64(h)}
	for _, a := range r.areas {
		q := a.Transform(inv).Transform(toSamples)
		b := q.Bounds()
		x0, y0 := max(int(math.Floor(b.X0))-1, 0), max(int(math.Floor(b.Y0))-1, 0)
		x1, y1 := min(int(math.Ceil(b.X1))+1, w), min(int(math.Ceil(b.Y1))+1, h)
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				if quadsMeet(QuadOf(Rect{float64(x), float64(y), float64(x + 1), float64(y + 1)}), q) {
					fn(x, y)
				}
			}
		}
	}
}

// nativeImage returns the image s with the samples in the areas emptied
// in its own colour space, written anew; false when it cannot.
func (r *redactor) nativeImage(s *pdf.Stream, res pdf.Dict, inv Matrix) (pdf.Object, bool) {
	d := r.doc
	dict := s.Dict
	if d.boolean(dict.Get("ImageMask")) {
		return pdf.Null, false
	}
	img, ok := r.samples(s, res, false, false)
	if !ok {
		return pdf.Null, false
	}
	hit := false
	r.emptied(inv, img.w, img.h, func(x, y int) {
		hit = true
		for c := range img.n {
			img.set(x, y, c, 0)
		}
	})
	if !hit {
		return pdf.Null, false // drawn beside the areas: as the RGB path finds
	}

	// What stops the emptied samples from being painted.
	var maskKey pdf.Name
	var mask pdf.Object
	smaskObj := dict.Get("SMask")
	maskObj := d.resolve(dict.Get("Mask"))
	switch sm, isStream := d.resolve(smaskObj).Stream(); {
	case isStream:
		// A soft mask: emptied there too; an explicit mask beside it is
		// not used, and goes.
		a, ok := r.samples(sm, res, true, false)
		if !ok {
			return pdf.Null, false
		}
		r.emptied(inv, a.w, a.h, func(x, y int) { a.set(x, y, 0, 0) })
		md := pdf.NewDict()
		for k, v := range sm.Dict.All() {
			if keepImageKey(k) {
				md = md.With(k, v)
			}
		}
		md = md.With("Width", pdf.Integer(int64(a.w))).With("Height", pdf.Integer(int64(a.h))).With("BitsPerComponent", pdf.Integer(int64(a.bpc))).
			With("ColorSpace", pdf.Name("DeviceGray").Object())
		maskKey, mask = "SMask", r.add(pdfwrite.Flate(md, a.data).Object())
	case maskObj.Kind() == pdf.KindArray:
		// A colour key: the emptied samples are given the lowest value
		// of each range, which is masked.
		key, _ := maskObj.Array()
		if len(key) < 2*img.n {
			return pdf.Null, false
		}
		mins := make([]uint32, img.n)
		for c := range img.n {
			v, ok := d.integer(key[2*c])
			hi, ok2 := d.integer(key[2*c+1])
			if !ok || !ok2 || v < 0 || v > hi || v >= 1<<img.bpc {
				return pdf.Null, false
			}
			mins[c] = uint32(v)
		}
		r.emptied(inv, img.w, img.h, func(x, y int) {
			for c := range img.n {
				img.set(x, y, c, mins[c])
			}
		})
		maskKey, mask = "Mask", maskObj
	default:
		// A stencil mask: the image's own, with the area masked, or one
		// made of the area alone. 1 masks, unless /Decode turns it.
		var m *nativeSamples
		masked := uint32(1)
		md := pdf.NewDict()
		if ms, ok := maskObj.Stream(); ok {
			if m, ok = r.samples(ms, res, false, true); !ok {
				return pdf.Null, false
			}
			if dec, ok := d.resolve(ms.Dict.Get("Decode")).Array(); ok && len(dec) == 2 {
				if v, _ := d.num(dec[0]); v == 1 {
					masked = 0
				}
			}
			for k, v := range ms.Dict.All() {
				if keepImageKey(k) {
					md = md.With(k, v)
				}
			}
		} else {
			m = &nativeSamples{w: img.w, h: img.h, n: 1, bpc: 1, stride: (img.w + 7) / 8}
			m.data = make([]byte, m.stride*m.h)
		}
		r.emptied(inv, m.w, m.h, func(x, y int) { m.set(x, y, 0, masked) })
		md = md.With("Type", pdf.Name("XObject").Object()).With("Subtype", pdf.Name("Image").Object()).
			With("Width", pdf.Integer(int64(m.w))).With("Height", pdf.Integer(int64(m.h))).With("ImageMask", pdf.Boolean(true)).With("BitsPerComponent", pdf.Integer(1))
		maskKey, mask = "Mask", r.add(pdfwrite.Flate(md, m.data).Object())
	}

	out := pdf.NewDict()
	for k, v := range dict.All() {
		if keepImageKey(k) && k != "ColorSpace" {
			out = out.With(k, v)
		}
	}
	out = out.With("Width", pdf.Integer(int64(img.w))).With("Height", pdf.Integer(int64(img.h))).With("BitsPerComponent", pdf.Integer(int64(img.bpc))).
		With("ColorSpace", img.colorSpace).With(maskKey, mask)
	return r.add(pdfwrite.Flate(out, img.data).Object()), true
}

// keepImageKey reports whether an entry of an image dictionary stays when
// its samples are written anew: not how they were encoded, not its masks
// (written anew themselves), and not what holds the picture as it was —
// alternate images, its XMP (which may hold a thumbnail), an OPI proxy.
func keepImageKey(k pdf.Name) bool {
	switch k {
	case "Length", "Filter", "DecodeParms", "DL", "F", "FFilter", "FDecodeParms",
		"Width", "Height", "BitsPerComponent", "SMask", "Mask", "SMaskInData",
		"Metadata", "Alternates", "OPI", "Name":
		return false
	}
	return true
}
