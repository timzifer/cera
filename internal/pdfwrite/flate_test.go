package pdfwrite

import (
	"bytes"
	"compress/zlib"
	"strings"
	"testing"

	"github.com/timzifer/cera/internal/pdf"
)

// TestFlateAgain checks that a compressor that was used before writes the same as
// a new one.
func TestFlateAgain(t *testing.T) {
	for _, s := range []string{strings.Repeat("0 0 m 10 10 l S\n", 9000), "", "a", strings.Repeat("BT (text) Tj ET\n", 300)} {
		var want bytes.Buffer
		z := zlib.NewWriter(&want)
		z.Write([]byte(s))
		z.Close()
		for range 2 {
			if got, _ := Flate(pdf.Dict{}, []byte(s)).Unencrypted(); !bytes.Equal(got, want.Bytes()) {
				t.Errorf("%d bytes are compressed in another way than by a new compressor", len(s))
			}
		}
	}
}
