package cera

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"testing"
	"time"

	"github.com/timzifer/cera/internal/ocsptest"
)

// issued is a certificate for name issued by ca, for the extended key
// usages eku.
func issued(t *testing.T, ca testSigner, name string, serial int64, eku ...x509.ExtKeyUsage) testSigner {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  eku,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, key.Public(), ca.key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return testSigner{key, cert}
}

// TestRevocation checks the signer and the timestamp authority against
// the validation data of the document security store and of the options.
func TestRevocation(t *testing.T) {
	ca := ecSigner(t, "Root")
	ada := issued(t, ca, "Ada Lovelace", 100)
	tsa := issued(t, ca, "Time Authority", 101, x509.ExtKeyUsageTimeStamping)
	responder := issued(t, ca, "Responder", 102, x509.ExtKeyUsageOCSPSigning)
	stranger := issued(t, ca, "Stranger", 103)
	at := stampedAt // the time of the signature: its timestamp

	src := viewFile()
	opt := signOptions(ada)
	opt.Chain = []*x509.Certificate{ca.cert}
	opt.Timestamp = testAuthority(tsa, false)
	signed := signWith(t, editOpen(t, src).Edit(), src, opt)
	roots := x509.NewCertPool()
	roots.AddCert(ca.cert)
	verify := func(d *Document, v Validation) SignatureStatus {
		t.Helper()
		st, err := d.Signatures()[0].Verify(VerifyOptions{Roots: roots, Validation: v})
		if err != nil || !st.Intact || !st.Trusted || !st.Timestamped {
			t.Fatalf("%+v, %v", st, err)
		}
		return st
	}

	// Without data: nothing is known; the authority's chain holds.
	d := editOpen(t, signed)
	st := verify(d, Validation{})
	if st.Revocation != (Revocation{}) || st.TimestamperRevocation != (Revocation{}) || !st.TimestamperTrusted || st.TimestamperTrustError != nil {
		t.Errorf("without data: %+v", st)
	}

	// An OCSP response of a delegated responder in the store, found by
	// the signature's entry, and a CRL for the authority.
	good, err := ocsptest.Response(ocsptest.Options{Responder: responder.cert, Key: responder.key, ProducedAt: at.Add(time.Hour)},
		ocsptest.Single{Cert: ada.cert, Issuer: ca.cert, Status: ocsptest.Good, ThisUpdate: at.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	crl := func(this, next time.Time, revoked ...x509.RevocationListEntry) []byte {
		b, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{Number: big.NewInt(1), ThisUpdate: this, NextUpdate: next, RevokedCertificateEntries: revoked}, ca.cert, ca.key)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	fresh := crl(at.Add(-time.Hour), at.AddDate(0, 0, 7))
	e := d.Edit()
	if err := e.AddValidation(&d.Signatures()[0], Validation{Certificates: []*x509.Certificate{responder.cert}, OCSPs: [][]byte{good}}); err != nil {
		t.Fatal(err)
	}
	if err := e.AddValidation(nil, Validation{CRLs: [][]byte{fresh}}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := e.Update(&out); err != nil {
		t.Fatal(err)
	}
	stored := editOpen(t, out.Bytes())
	st = verify(stored, Validation{})
	if r := st.Revocation; r.Status != RevocationGood || r.Source != "OCSP" || r.Origin != "DSS" || !r.Updated.Equal(at.Add(time.Hour)) || !r.RevokedAt.IsZero() {
		t.Errorf("signer %+v", r)
	}
	if r := st.TimestamperRevocation; r.Status != RevocationGood || r.Source != "CRL" || r.Origin != "DSS" {
		t.Errorf("authority %+v", r)
	}

	// A CRL of the options that says the signer was revoked before: that
	// wins over the response that says good.
	revoked := crl(at.Add(time.Hour), at.AddDate(0, 0, 7), x509.RevocationListEntry{SerialNumber: big.NewInt(100), RevocationTime: at.Add(-time.Minute), ReasonCode: 1})
	st = verify(stored, Validation{CRLs: [][]byte{revoked}})
	if r := st.Revocation; r.Status != RevocationRevoked || r.Source != "CRL" || r.Origin != "options" || !r.RevokedAt.Equal(at.Add(-time.Minute)) || r.Reason != 1 {
		t.Errorf("revoked signer %+v", r)
	}
	if r := st.TimestamperRevocation; r.Status != RevocationGood || !r.Updated.Equal(at.Add(time.Hour)) {
		t.Errorf("authority with the later list %+v", r)
	}
	if s := RevocationRevoked.String() + RevocationGood.String() + RevocationUnknown.String() + RevocationNone.String(); s != "revokedgoodunknownnone" {
		t.Errorf("statuses %s", s)
	}

	// Each case on its own: what the data says of the signer.
	ocsp := func(signer testSigner, carry bool, s ocsptest.Single) []byte {
		o := ocsptest.Options{Responder: signer.cert, Key: signer.key, ProducedAt: s.ThisUpdate}
		if carry {
			o.Certificates = []*x509.Certificate{signer.cert}
		}
		s.Cert, s.Issuer = ada.cert, ca.cert
		b, err := ocsptest.Response(o, s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	later := at.Add(24 * time.Hour)
	for _, c := range []struct {
		name   string
		v      Validation
		status RevocationStatus
	}{
		{"by the issuer", Validation{OCSPs: [][]byte{ocsp(ca, false, ocsptest.Single{Status: ocsptest.Good, ThisUpdate: later})}}, RevocationGood},
		{"current at the time", Validation{OCSPs: [][]byte{ocsp(responder, true, ocsptest.Single{Status: ocsptest.Good, ThisUpdate: at.Add(-time.Hour), NextUpdate: later})}}, RevocationGood},
		{"revoked later", Validation{OCSPs: [][]byte{ocsp(ca, false, ocsptest.Single{Status: ocsptest.Revoked, RevokedAt: later, ThisUpdate: later})}}, RevocationGood},
		{"revoked", Validation{OCSPs: [][]byte{ocsp(ca, false, ocsptest.Single{Status: ocsptest.Revoked, RevokedAt: at.Add(-time.Hour), ThisUpdate: later})}}, RevocationRevoked},
		{"unknown", Validation{OCSPs: [][]byte{ocsp(ca, false, ocsptest.Single{Status: ocsptest.Unknown, ThisUpdate: later})}}, RevocationUnknown},
		{"too old", Validation{OCSPs: [][]byte{ocsp(ca, false, ocsptest.Single{Status: ocsptest.Good, ThisUpdate: at.AddDate(0, -1, 0), NextUpdate: at.AddDate(0, 0, -7)})}}, RevocationUnknown},
		{"after expiry", Validation{OCSPs: [][]byte{ocsp(ca, false, ocsptest.Single{Status: ocsptest.Good, ThisUpdate: ada.cert.NotAfter.AddDate(0, 0, 1)})}}, RevocationUnknown},
		{"not a responder", Validation{OCSPs: [][]byte{ocsp(stranger, true, ocsptest.Single{Status: ocsptest.Revoked, RevokedAt: at.Add(-time.Hour), ThisUpdate: later})}}, RevocationUnknown},
		{"responder unknown", Validation{OCSPs: [][]byte{ocsp(responder, false, ocsptest.Single{Status: ocsptest.Good, ThisUpdate: later})}}, RevocationUnknown},
		{"old list", Validation{CRLs: [][]byte{crl(at.AddDate(0, -1, 0), at.AddDate(0, 0, -7))}}, RevocationUnknown},
		{"list of another", Validation{CRLs: [][]byte{func() []byte {
			b, _ := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{Number: big.NewInt(1), ThisUpdate: later, NextUpdate: later}, ada.cert, ada.key)
			return b
		}()}}, RevocationNone},
		{"garbage", Validation{OCSPs: [][]byte{[]byte("no")}, CRLs: [][]byte{[]byte("no")}}, RevocationNone},
	} {
		st := verify(d, c.v)
		if st.Revocation.Status != c.status {
			t.Errorf("%s: %+v, want %v", c.name, st.Revocation, c.status)
		}
	}

	// Without roots revocation is checked all the same, by the issuer the
	// signature carries.
	st, err = d.Signatures()[0].Verify(VerifyOptions{Validation: Validation{CRLs: [][]byte{revoked}}})
	if err != nil || st.Trusted || st.TimestamperTrusted || st.Revocation.Status != RevocationRevoked {
		t.Errorf("without roots: %+v, %v", st, err)
	}
	// An authority that does not lead to the roots: those trust the
	// signer alone.
	other := x509.NewCertPool()
	other.AddCert(ada.cert)
	st, err = d.Signatures()[0].Verify(VerifyOptions{Roots: other})
	if err != nil || !st.Trusted || st.TimestamperTrusted || st.TimestamperTrustError == nil {
		t.Errorf("other roots: %+v, %v", st, err)
	}
}
