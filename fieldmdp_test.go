package cera

import (
	"bytes"
	"errors"
	"testing"
)

// A signature that says itself which fields it locks (FieldMDP), in a field
// without /Lock, locks them as /Lock does (PDF 2.0, 12.8.2.4).
func TestFieldMDPLocks(t *testing.T) {
	ada := ecSigner(t, "Ada")
	src := signedFile(false, 0, false)
	opt := signOptions(ada)
	opt.Lock = &FieldLock{Action: "Include", Fields: []string{"name"}}
	signed := signWith(t, editOpen(t, src).Edit(), src, opt)

	// The same file without /Lock: the signature holds no more, but what it
	// declares is read all the same.
	bare := bytes.ReplaceAll(signed, []byte("/Lock"), []byte("/Lokk"))
	if bytes.Equal(bare, signed) {
		t.Fatal("no /Lock in the file")
	}
	for name, data := range map[string][]byte{"with /Lock": signed, "FieldMDP alone": bare} {
		d := editOpen(t, data)
		for field, want := range map[string]error{"name": ErrLocked, "city": nil} {
			if err := d.Edit().SetFields(fill(t, d, map[string]Value{field: TextValue("x")})); !errors.Is(err, want) {
				t.Errorf("%s: writing %s: %v, want %v", name, field, err, want)
			}
		}
		// A change made all the same is one the signature does not allow.
		for field, want := range map[string]bool{"name": false, "city": true} {
			e := d.Edit()
			e.unguarded = true
			if err := e.SetFields(fill(t, d, map[string]Value{field: TextValue("x")})); err != nil {
				t.Fatal(err)
			}
			after := editOpen(t, editUpdate(t, e, data))
			if got := after.Signatures()[0].allowed(Changes{Fields: []string{field}}); got != want {
				t.Errorf("%s: a change of %s allowed: %v, want %v", name, field, got, want)
			}
		}
	}
}
