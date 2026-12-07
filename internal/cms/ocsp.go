package cms

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"fmt"
	"math/big"
	"time"
)

// OCSP responses (RFC 6960) and the revocation data a signature archives
// (adbe-revocationInfoArchival), read as far as checking a certificate at
// a time needs them.

var (
	oidOCSPBasic         = asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 48, 1, 1}
	oidRevocationArchive = asn1.ObjectIdentifier{1, 2, 840, 113583, 1, 1, 8}
	oidEd25519           = asn1.ObjectIdentifier{1, 3, 101, 112}
)

// The status of a certificate in an OCSP response.
const (
	OCSPGood = iota
	OCSPRevoked
	OCSPUnknown
)

// OCSPResponse is a basic OCSP response: what its responder says of the
// certificates it names.
type OCSPResponse struct {
	// Certificates are those the response carries: its responder's, and
	// what leads to the issuer.
	Certificates []*x509.Certificate
	// ProducedAt is when the response was signed.
	ProducedAt time.Time
	// Responses say what the responder says of each certificate.
	Responses []OCSPSingle

	tbs       []byte
	sigAlg    pkix.AlgorithmIdentifier
	signature []byte
	byName    []byte // the responder's subject, nil for one named by key
	byKeyHash []byte // the SHA-1 digest of the responder's key
}

// OCSPSingle is what an OCSP response says of one certificate.
type OCSPSingle struct {
	// Hash, IssuerNameHash, IssuerKeyHash and Serial name the
	// certificate: see Names.
	Hash                          crypto.Hash
	IssuerNameHash, IssuerKeyHash []byte
	Serial                        *big.Int
	// Status is OCSPGood, OCSPRevoked or OCSPUnknown. RevokedAt and
	// Reason are when and why it was revoked (RFC 5280, CRLReason; 0 for
	// none given).
	Status    int
	RevokedAt time.Time
	Reason    int
	// ThisUpdate is when the status was known to be so, NextUpdate when
	// newer information will be there; zero for none said.
	ThisUpdate, NextUpdate time.Time
}

type ocspResponse struct {
	Status asn1.Enumerated
	Bytes  ocspResponseBytes `asn1:"explicit,tag:0,optional"`
}

type ocspResponseBytes struct {
	Type     asn1.ObjectIdentifier
	Response []byte
}

type ocspBasic struct {
	TBS          ocspData
	SigAlg       pkix.AlgorithmIdentifier
	Signature    asn1.BitString
	Certificates []asn1.RawValue `asn1:"explicit,tag:0,optional"`
}

type ocspData struct {
	Raw         asn1.RawContent
	Version     int `asn1:"optional,default:0,explicit,tag:0"`
	ResponderID asn1.RawValue
	ProducedAt  time.Time `asn1:"generalized"`
	Responses   []ocspSingle
}

type ocspSingle struct {
	CertID     ocspCertID
	Good       asn1.Flag        `asn1:"tag:0,optional"`
	Revoked    ocspRevoked      `asn1:"tag:1,optional"`
	Unknown    asn1.Flag        `asn1:"tag:2,optional"`
	ThisUpdate time.Time        `asn1:"generalized"`
	NextUpdate time.Time        `asn1:"generalized,explicit,tag:0,optional"`
	Extensions []pkix.Extension `asn1:"explicit,tag:1,optional"`
}

type ocspRevoked struct {
	Time   time.Time       `asn1:"generalized"`
	Reason asn1.Enumerated `asn1:"explicit,tag:0,optional"`
}

type ocspCertID struct {
	HashAlgorithm pkix.AlgorithmIdentifier
	NameHash      []byte
	KeyHash       []byte
	Serial        *big.Int
}

// ParseOCSP reads an OCSP response: the OCSPResponse a responder answers
// with, or the BasicOCSPResponse inside it, as signatures archive it. It
// does not check the response's signature; see CheckSignatureFrom.
func ParseOCSP(der []byte) (*OCSPResponse, error) {
	var resp ocspResponse
	if _, err := asn1.Unmarshal(der, &resp); err == nil && resp.Bytes.Type != nil {
		if resp.Status != 0 {
			return nil, fmt.Errorf("%w: OCSP response status %d", ErrSyntax, resp.Status)
		}
		if !resp.Bytes.Type.Equal(oidOCSPBasic) {
			return nil, fmt.Errorf("%w: OCSP response of type %v", ErrUnsupported, resp.Bytes.Type)
		}
		der = resp.Bytes.Response
	}
	var b ocspBasic
	if _, err := asn1.Unmarshal(der, &b); err != nil {
		return nil, fmt.Errorf("%w: OCSP response: %v", ErrSyntax, err)
	}
	out := &OCSPResponse{ProducedAt: b.TBS.ProducedAt, tbs: b.TBS.Raw, sigAlg: b.SigAlg, signature: b.Signature.RightAlign()}
	switch id := b.TBS.ResponderID; {
	case id.Class == asn1.ClassContextSpecific && id.Tag == 1:
		out.byName = id.Bytes
	case id.Class == asn1.ClassContextSpecific && id.Tag == 2:
		var h []byte
		if _, err := asn1.Unmarshal(id.Bytes, &h); err != nil {
			return nil, fmt.Errorf("%w: OCSP responder: %v", ErrSyntax, err)
		}
		out.byKeyHash = h
	default:
		return nil, fmt.Errorf("%w: OCSP responder", ErrSyntax)
	}
	for _, raw := range b.Certificates {
		if c, err := x509.ParseCertificate(raw.FullBytes); err == nil {
			out.Certificates = append(out.Certificates, c)
		}
	}
	for _, r := range b.TBS.Responses {
		h, err := hashOf(r.CertID.HashAlgorithm.Algorithm)
		if err != nil || r.CertID.Serial == nil {
			continue
		}
		s := OCSPSingle{Hash: h, IssuerNameHash: r.CertID.NameHash, IssuerKeyHash: r.CertID.KeyHash, Serial: r.CertID.Serial,
			Status: OCSPUnknown, ThisUpdate: r.ThisUpdate, NextUpdate: r.NextUpdate}
		switch {
		case bool(r.Good):
			s.Status = OCSPGood
		case !r.Revoked.Time.IsZero():
			s.Status, s.RevokedAt, s.Reason = OCSPRevoked, r.Revoked.Time, int(r.Revoked.Reason)
		}
		out.Responses = append(out.Responses, s)
	}
	return out, nil
}

// Names reports whether s is about cert, which issuer issued.
func (s *OCSPSingle) Names(cert, issuer *x509.Certificate) bool {
	if s.Serial.Cmp(cert.SerialNumber) != 0 || !s.Hash.Available() {
		return false
	}
	h := s.Hash.New()
	h.Write(issuer.RawSubject)
	if !bytes.Equal(h.Sum(nil), s.IssuerNameHash) {
		return false
	}
	h.Reset()
	h.Write(publicKeyBits(issuer))
	return bytes.Equal(h.Sum(nil), s.IssuerKeyHash)
}

// Responder returns the certificate of the responder that signed r: of
// candidates and the certificates r carries, the one its responder ID
// names; nil for none.
func (r *OCSPResponse) Responder(candidates ...*x509.Certificate) *x509.Certificate {
	for _, c := range append(append([]*x509.Certificate(nil), r.Certificates...), candidates...) {
		if c == nil {
			continue
		}
		if r.byName != nil && bytes.Equal(c.RawSubject, r.byName) {
			return c
		}
		if r.byKeyHash != nil {
			h := crypto.SHA1.New()
			h.Write(publicKeyBits(c))
			if bytes.Equal(h.Sum(nil), r.byKeyHash) {
				return c
			}
		}
	}
	return nil
}

// CheckSignatureFrom checks that responder signed r.
func (r *OCSPResponse) CheckSignatureFrom(responder *x509.Certificate) error {
	oid := r.sigAlg.Algorithm
	if oid.Equal(oidEd25519) {
		k, ok := responder.PublicKey.(ed25519.PublicKey)
		if !ok || !ed25519.Verify(k, r.tbs, r.signature) {
			return ErrSignature
		}
		return nil
	}
	var h crypto.Hash
	switch {
	case oid.Equal(oidRSASHA1), oid.Equal(oidECSHA1):
		h = crypto.SHA1
	case oid.Equal(oidRSASHA256), oid.Equal(oidECSHA256):
		h = crypto.SHA256
	case oid.Equal(oidRSASHA384), oid.Equal(oidECSHA384):
		h = crypto.SHA384
	case oid.Equal(oidRSASHA512), oid.Equal(oidECSHA512):
		h = crypto.SHA512
	default:
		return fmt.Errorf("%w: OCSP signature %v", ErrUnsupported, oid)
	}
	d := h.New()
	d.Write(r.tbs)
	return verify(responder.PublicKey, r.sigAlg, h, d.Sum(nil), r.signature)
}

// publicKeyBits returns the bits of the public key of c, which the key
// hashes of OCSP digest.
func publicKeyBits(c *x509.Certificate) []byte {
	var spki struct {
		Algorithm pkix.AlgorithmIdentifier
		Key       asn1.BitString
	}
	if _, err := asn1.Unmarshal(c.RawSubjectPublicKeyInfo, &spki); err != nil {
		return nil
	}
	return spki.Key.RightAlign()
}

// revocationArchive reads the value of an adbe-revocationInfoArchival
// attribute: [0] CRLs, [1] OCSP responses, each a SEQUENCE of them.
func revocationArchive(b []byte) (crls, ocsps [][]byte) {
	var seq asn1.RawValue
	if _, err := asn1.Unmarshal(b, &seq); err != nil {
		return nil, nil
	}
	for rest := seq.Bytes; len(rest) > 0; {
		var field asn1.RawValue
		var err error
		if rest, err = asn1.Unmarshal(rest, &field); err != nil || field.Class != asn1.ClassContextSpecific {
			break
		}
		var list asn1.RawValue
		if _, err := asn1.Unmarshal(field.Bytes, &list); err != nil {
			continue
		}
		for items := list.Bytes; len(items) > 0; {
			var item asn1.RawValue
			if items, err = asn1.Unmarshal(items, &item); err != nil {
				break
			}
			switch field.Tag {
			case 0:
				crls = append(crls, item.FullBytes)
			case 1:
				ocsps = append(ocsps, item.FullBytes)
			}
		}
	}
	return crls, ocsps
}
