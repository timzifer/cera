package cms

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/timzifer/cera/internal/ocsptest"
)

func TestOCSP(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	ca, other := selfSigned(t, "CA", key), selfSigned(t, "Other", rsaKey)
	leaf := *ca
	leaf.SerialNumber = big.NewInt(1234)
	now := time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)
	singles := []ocsptest.Single{
		{Cert: &leaf, Issuer: ca, Status: ocsptest.Good, ThisUpdate: now, NextUpdate: now.AddDate(0, 0, 7)},
		{Cert: ca, Issuer: ca, Status: ocsptest.Revoked, RevokedAt: now.Add(-time.Hour), Reason: 1, ThisUpdate: now},
		{Cert: other, Issuer: ca, Status: ocsptest.Unknown, ThisUpdate: now},
	}
	for _, c := range []struct {
		name  string
		opt   ocsptest.Options
		other bool // signed by other's key
	}{
		{"by name", ocsptest.Options{Responder: ca, Key: key, ProducedAt: now}, false},
		{"by key, bare", ocsptest.Options{Responder: ca, Key: key, ByKey: true, Bare: true, ProducedAt: now}, false},
		{"RSA, carrying its responder", ocsptest.Options{Responder: other, Key: rsaKey, Certificates: []*x509.Certificate{other}, ProducedAt: now}, true},
	} {
		der, err := ocsptest.Response(c.opt, singles...)
		if err != nil {
			t.Fatal(err)
		}
		r, err := ParseOCSP(der)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !r.ProducedAt.Equal(now) || len(r.Responses) != 3 {
			t.Fatalf("%s: %+v", c.name, r)
		}
		good, revoked, unknown := r.Responses[0], r.Responses[1], r.Responses[2]
		if good.Status != OCSPGood || !good.NextUpdate.Equal(now.AddDate(0, 0, 7)) || !good.Names(&leaf, ca) || good.Names(ca, ca) || good.Names(&leaf, other) {
			t.Errorf("%s: good %+v", c.name, good)
		}
		if revoked.Status != OCSPRevoked || !revoked.RevokedAt.Equal(now.Add(-time.Hour)) || revoked.Reason != 1 || !revoked.NextUpdate.IsZero() || !revoked.Names(ca, ca) {
			t.Errorf("%s: revoked %+v", c.name, revoked)
		}
		if unknown.Status != OCSPUnknown {
			t.Errorf("%s: unknown %+v", c.name, unknown)
		}
		want, wrong := ca, other
		if c.other {
			want, wrong = other, ca
		}
		if resp := r.Responder(wrong, want); resp == nil || !resp.Equal(want) {
			t.Errorf("%s: the responder is %v", c.name, resp != nil)
		}
		if resp := r.Responder(); c.other != (resp != nil && resp.Equal(other)) {
			t.Errorf("%s: the responder it carries is not found", c.name)
		}
		if err := r.CheckSignatureFrom(want); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if err := r.CheckSignatureFrom(wrong); err == nil {
			t.Errorf("%s: signed by the wrong key", c.name)
		}
	}

	// Not a response, a refusal, another type, an unknown algorithm.
	refused, _ := asn1.Marshal(struct{ Status asn1.Enumerated }{3})
	otherType, _ := asn1.Marshal(ocspResponse{Bytes: ocspResponseBytes{Type: asn1.ObjectIdentifier{1, 2, 3}, Response: []byte{1}}})
	for _, b := range [][]byte{[]byte("nothing"), refused, otherType} {
		if _, err := ParseOCSP(b); err == nil {
			t.Errorf("%x parses", b)
		}
	}
	r := &OCSPResponse{sigAlg: pkix.AlgorithmIdentifier{Algorithm: asn1.ObjectIdentifier{1, 2, 3, 4}}}
	if err := r.CheckSignatureFrom(ca); !errors.Is(err, ErrUnsupported) {
		t.Errorf("an unknown algorithm: %v", err)
	}
	r.sigAlg.Algorithm = oidEd25519
	if err := r.CheckSignatureFrom(ca); !errors.Is(err, ErrSignature) {
		t.Errorf("Ed25519 with an EC key: %v", err)
	}
}

func TestRevocationArchive(t *testing.T) {
	crl, ocsp := []byte{0x30, 0x01, 0x01}, []byte{0x30, 0x01, 0x02}
	type list struct {
		CRLs  []asn1.RawValue `asn1:"explicit,tag:0,optional"`
		OCSPs []asn1.RawValue `asn1:"explicit,tag:1,optional"`
		Other []asn1.RawValue `asn1:"explicit,tag:2,optional"`
	}
	b, err := asn1.Marshal(list{
		CRLs:  []asn1.RawValue{{FullBytes: crl}},
		OCSPs: []asn1.RawValue{{FullBytes: ocsp}, {FullBytes: ocsp}},
		Other: []asn1.RawValue{{FullBytes: crl}},
	})
	if err != nil {
		t.Fatal(err)
	}
	crls, ocsps := revocationArchive(b)
	if len(crls) != 1 || len(ocsps) != 2 || string(crls[0]) != string(crl) || string(ocsps[1]) != string(ocsp) {
		t.Errorf("%x %x", crls, ocsps)
	}
	if crls, ocsps := revocationArchive([]byte("x")); crls != nil || ocsps != nil {
		t.Error("garbage gives data")
	}
}

// FuzzSignedData reads what signatures carry: signed data, timestamp
// tokens, OCSP responses and archived revocation data.
func FuzzSignedData(f *testing.F) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := selfSigned(f, "CA", key)
	now := time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)
	for _, bare := range []bool{false, true} {
		b, err := ocsptest.Response(ocsptest.Options{Responder: ca, Key: key, ProducedAt: now, Bare: bare, Certificates: []*x509.Certificate{ca}},
			ocsptest.Single{Cert: ca, Issuer: ca, Status: ocsptest.Revoked, RevokedAt: now, Reason: 1, ThisUpdate: now, NextUpdate: now})
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	sd, err := SignContent([]byte("content"), false, ca, key, now)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(sd)
	f.Fuzz(func(t *testing.T, b []byte) {
		if r, err := ParseOCSP(b); err == nil {
			r.Responder(ca)
			_ = r.CheckSignatureFrom(ca)
			for i := range r.Responses {
				r.Responses[i].Names(ca, ca)
			}
		}
		if s, err := Parse(b); err == nil {
			_ = s.VerifyContent(ca)
			s.SignatureTimestamp()
		}
		_, _ = ParseTimestamp(b)
		revocationArchive(b)
	})
}
