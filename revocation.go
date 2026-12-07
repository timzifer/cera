package cera

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"time"

	"github.com/timzifer/cera/internal/cms"
	"github.com/timzifer/cera/internal/pdf"
)

// Revocation (RFC 5280, RFC 6960): whether the certificate of a signature
// was revoked when it signed, as the validation data at hand says — the
// document security store (/DSS), what the signature archived with it,
// and what the caller fetched (VerifyOptions.Validation). cera fetches
// nothing itself.

// RevocationStatus says what validation data says of a certificate.
type RevocationStatus int

const (
	// RevocationNone: no validation data speaks of the certificate.
	RevocationNone RevocationStatus = iota
	// RevocationGood: an OCSP response or a CRL of its issuer says it was
	// not revoked at the time checked.
	RevocationGood
	// RevocationRevoked: it was revoked at or before the time checked.
	RevocationRevoked
	// RevocationUnknown: there is data of its issuer or responder, but
	// none that says how it stood at the time checked — too old, from
	// after the certificate expired, an OCSP "unknown", or not signed by
	// whom it must be.
	RevocationUnknown
)

func (s RevocationStatus) String() string {
	switch s {
	case RevocationGood:
		return "good"
	case RevocationRevoked:
		return "revoked"
	case RevocationUnknown:
		return "unknown"
	}
	return "none"
}

// Revocation is what validation data says of a certificate at the time a
// signature is checked at ([VerifyOptions.At]).
type Revocation struct {
	Status RevocationStatus
	// Source is the kind of data the status is from: "OCSP" or "CRL";
	// Origin where that is: "signature" (archived in the signature),
	// "DSS" (the document security store) or "options"
	// (VerifyOptions.Validation). Both are empty for RevocationNone.
	Source, Origin string
	// Updated is when the data used was current (thisUpdate).
	Updated time.Time
	// RevokedAt and Reason are when and why (RFC 5280, CRLReason) the
	// certificate was revoked, where data says so: also when that was
	// after the time checked, and the status is good.
	RevokedAt time.Time
	Reason    int
}

// revData is the validation data at hand for a signature.
type revData struct {
	certs []*x509.Certificate
	ocsps []revItem[*cms.OCSPResponse]
	crls  []revItem[*x509.RevocationList]
	seen  map[[32]byte]bool
}

type revItem[T any] struct {
	v      T
	origin string
}

// add takes certificates, OCSP responses and CRLs (DER) from origin; what
// does not parse, or was taken already, is left out.
func (r *revData) add(origin string, certs []*x509.Certificate, ocsps, crls [][]byte) {
	if r.seen == nil {
		r.seen = map[[32]byte]bool{}
	}
	fresh := func(b []byte) bool {
		sum := sha256.Sum256(b)
		if r.seen[sum] {
			return false
		}
		r.seen[sum] = true
		return true
	}
	for _, c := range certs {
		if c != nil && fresh(c.Raw) {
			r.certs = append(r.certs, c)
		}
	}
	for _, b := range ocsps {
		if !fresh(b) {
			continue
		}
		if o, err := cms.ParseOCSP(b); err == nil {
			r.ocsps = append(r.ocsps, revItem[*cms.OCSPResponse]{o, origin})
			r.certs = append(r.certs, o.Certificates...)
		}
	}
	for _, b := range crls {
		if !fresh(b) {
			continue
		}
		if l, err := x509.ParseRevocationList(b); err == nil {
			r.crls = append(r.crls, revItem[*x509.RevocationList]{l, origin})
		}
	}
}

// addDSS takes the validation data of the document security store: that
// of the whole document, and that of the signature s (/VRI).
func (r *revData) addDSS(s *Signature) {
	d := s.doc
	cat, err := d.r.Catalog()
	if err != nil {
		return
	}
	dss := d.dict(cat.Get("DSS"))
	if dss.IsZero() {
		return
	}
	streams := func(o pdf.Object) [][]byte {
		var out [][]byte
		list, _ := d.resolve(o).Array()
		for _, x := range list {
			if len(out) >= maxValidationItems {
				break
			}
			if st, ok := d.resolve(x).Stream(); ok {
				if b := d.r.Decode(st).Data; len(b) > 0 {
					out = append(out, b)
				}
			}
		}
		return out
	}
	certs := func(ders [][]byte) []*x509.Certificate {
		var out []*x509.Certificate
		for _, b := range ders {
			if c, err := x509.ParseCertificate(b); err == nil {
				out = append(out, c)
			}
		}
		return out
	}
	vri := d.dict(d.dict(dss.Get("VRI")).Get(pdf.Name(s.vriKey())))
	r.add("DSS", certs(streams(vri.Get("Cert"))), streams(vri.Get("OCSP")), streams(vri.Get("CRL")))
	r.add("DSS", certs(streams(dss.Get("Certs"))), streams(dss.Get("OCSPs")), streams(dss.Get("CRLs")))
}

// issuer returns the certificate that issued c: the next of chain, or one
// of the data at hand that signed it; nil for none.
func (r *revData) issuer(c *x509.Certificate, chain []*x509.Certificate) *x509.Certificate {
	if len(chain) > 1 && chain[0].Equal(c) {
		return chain[1]
	}
	for _, p := range append(append([]*x509.Certificate(nil), chain...), r.certs...) {
		if bytes.Equal(c.RawIssuer, p.RawSubject) && c.CheckSignatureFrom(p) == nil {
			return p
		}
	}
	return nil
}

// check returns what the data at hand says of c, which issuer issued (nil
// when not known), at the time at.
//
// Data that says the certificate was revoked at or before at counts
// whenever it is signed by whom it must be. Data that says it was not
// counts when it was current at that time — at lies between its
// thisUpdate and nextUpdate — or is from later, but not from after the
// certificate expired, when issuers may drop it from their lists.
func (r *revData) check(c, issuer *x509.Certificate, at time.Time) Revocation {
	var out Revocation
	seen := false
	usable := func(this, next time.Time) bool {
		return !this.After(at) && (next.IsZero() || !next.Before(at)) || !this.Before(at) && !this.After(c.NotAfter)
	}
	good := func(src, origin string, this, revokedAt time.Time, reason int) {
		if out.Status == RevocationRevoked || out.Status == RevocationGood && !this.After(out.Updated) {
			return
		}
		out = Revocation{Status: RevocationGood, Source: src, Origin: origin, Updated: this, RevokedAt: revokedAt, Reason: reason}
	}
	revoked := func(src, origin string, this, revokedAt time.Time, reason int) {
		if out.Status != RevocationRevoked {
			out = Revocation{Status: RevocationRevoked, Source: src, Origin: origin, Updated: this, RevokedAt: revokedAt, Reason: reason}
		}
	}

	for _, it := range r.ocsps {
		o := it.v
		for i := range o.Responses {
			s := &o.Responses[i]
			if s.Serial.Cmp(c.SerialNumber) != 0 {
				continue
			}
			seen = true
			if issuer == nil || !s.Names(c, issuer) || !ocspSignedFor(o, issuer, r.certs) {
				continue
			}
			switch {
			case s.Status == cms.OCSPRevoked && !s.RevokedAt.After(at):
				revoked("OCSP", it.origin, s.ThisUpdate, s.RevokedAt, s.Reason)
			case s.Status == cms.OCSPRevoked:
				good("OCSP", it.origin, s.ThisUpdate, s.RevokedAt, s.Reason)
			case s.Status == cms.OCSPGood && usable(s.ThisUpdate, s.NextUpdate):
				good("OCSP", it.origin, s.ThisUpdate, time.Time{}, 0)
			}
		}
	}
	for _, it := range r.crls {
		l := it.v
		if !bytes.Equal(l.RawIssuer, c.RawIssuer) {
			continue
		}
		seen = true
		if issuer == nil || l.CheckSignatureFrom(issuer) != nil {
			continue
		}
		listed := false
		for _, e := range l.RevokedCertificateEntries {
			if e.SerialNumber == nil || e.SerialNumber.Cmp(c.SerialNumber) != 0 {
				continue
			}
			listed = true
			if !e.RevocationTime.After(at) {
				revoked("CRL", it.origin, l.ThisUpdate, e.RevocationTime, e.ReasonCode)
			} else {
				good("CRL", it.origin, l.ThisUpdate, e.RevocationTime, e.ReasonCode)
			}
		}
		if !listed && usable(l.ThisUpdate, l.NextUpdate) {
			good("CRL", it.origin, l.ThisUpdate, time.Time{}, 0)
		}
	}
	if out.Status == RevocationNone && seen {
		out.Status = RevocationUnknown
	}
	return out
}

// ocspSignedFor reports whether o is signed by issuer, or by a responder
// issuer delegated OCSP to (RFC 6960, 4.2.2.2), found among o's
// certificates and certs.
func ocspSignedFor(o *cms.OCSPResponse, issuer *x509.Certificate, certs []*x509.Certificate) bool {
	resp := o.Responder(append([]*x509.Certificate{issuer}, certs...)...)
	if resp == nil || o.CheckSignatureFrom(resp) != nil {
		return false
	}
	if resp.Equal(issuer) {
		return true
	}
	if resp.CheckSignatureFrom(issuer) != nil {
		return false
	}
	for _, u := range resp.ExtKeyUsage {
		if u == x509.ExtKeyUsageOCSPSigning {
			return true
		}
	}
	return false
}
