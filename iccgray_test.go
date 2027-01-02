package cera

import (
	"encoding/binary"
	"math"
	"testing"
)

// The curve of a grey profile leads to Y when the profile connects in XYZ
// and to L* when it connects in Lab.
func TestICCGrayCurve(t *testing.T) {
	profile := func(pcs string, curv ...byte) []byte {
		b := make([]byte, 128)
		copy(b[12:], "prtrGRAY"+pcs)
		copy(b[36:], "acsp")
		b = binary.BigEndian.AppendUint32(b, 1)
		b = append(b, "kTRC"...)
		b = binary.BigEndian.AppendUint32(b, 144)
		b = binary.BigEndian.AppendUint32(b, uint32(8+len(curv)))
		return append(append(b, "curv\x00\x00\x00\x00"...), curv...)
	}
	linear := []byte{0, 0, 0, 0}
	gamma2 := []byte{0, 0, 0, 1, 2, 0}
	for _, tc := range []struct {
		name    string
		data    []byte
		v, want float64
	}{
		{"XYZ, half", profile("XYZ ", linear...), 0.5, 0.735},
		{"Lab, half", profile("Lab ", linear...), 0.5, 119. / 255},
		{"Lab, dark", profile("Lab ", linear...), 0.05, 17. / 255},
		{"Lab, black", profile("Lab ", linear...), 0, 0},
		{"Lab, white", profile("Lab ", linear...), 1, 1},
		{"Lab, gamma 2", profile("Lab ", gamma2...), math.Sqrt(0.5), 119. / 255},
	} {
		s, _ := iccProfile(tc.data, 1)
		if s == nil {
			t.Fatalf("%s: not read", tc.name)
		}
		if r, g, b := s.rgb([]float64{tc.v}); math.Abs(r-tc.want) > 0.004 || g != r || b != r {
			t.Errorf("%s: %.3f is %.3f %.3f %.3f, want %.3f", tc.name, tc.v, r, g, b, tc.want)
		}
	}
}
