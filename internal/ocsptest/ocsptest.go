// Package ocsptest makes OCSP responses (RFC 6960) for tests: signed by a
// key, about certificates, saying what a test needs them to say.
package ocsptest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"fmt"
	"math/big"
	"time"
)

// The status of a certificate.
const (
	Good = iota
	Revoked
	Unknown
)

// Single is what a response says of a certificate Cert, which Issuer
// issued.
type Single struct {
	Cert, Issuer           *x509.Certificate
	Status                 int
	RevokedAt              time.Time
	Reason                 int // 0 for none given
	ThisUpdate, NextUpdate time.Time
}

// Options say who signs a response and how.
type Options struct {
	// Responder signs with Key; ByKey names it by the digest of its key
	// rather than by its subject.
	Responder *x509.Certificate
	Key       crypto.Signer
	ByKey     bool
	// Certificates go into the response, as a delegated responder's
	// certificate does.
	Certificates []*x509.Certificate
	ProducedAt   time.Time
	// Bare makes the BasicOCSPResponse, without the OCSPResponse around
	// it, as signatures archive responses.
	Bare bool
}

type certID struct {
	HashAlgorithm pkix.AlgorithmIdentifier
	NameHash      []byte
	KeyHash       []byte
	Serial        *big.Int
}

type single struct {
	CertID     certID
	Status     asn1.RawValue
	ThisUpdate time.Time `asn1:"generalized"`
	NextUpdate time.Time `asn1:"generalized,explicit,tag:0,optional"`
}

type data struct {
	ResponderID asn1.RawValue
	ProducedAt  time.Time `asn1:"generalized"`
	Responses   []single
}

type basic struct {
	TBS       asn1.RawValue
	Alg       pkix.AlgorithmIdentifier
	Signature asn1.BitString
	Certs     []asn1.RawValue `asn1:"explicit,tag:0,optional"`
}

type responseBytes struct {
	Type     asn1.ObjectIdentifier
	Response []byte
}

type response struct {
	Status asn1.Enumerated
	Bytes  responseBytes `asn1:"explicit,tag:0"`
}

// KeyBits returns the bits of the public key of c, which OCSP digests.
func KeyBits(c *x509.Certificate) []byte {
	var spki struct {
		Algorithm pkix.AlgorithmIdentifier
		Key       asn1.BitString
	}
	if _, err := asn1.Unmarshal(c.RawSubjectPublicKeyInfo, &spki); err != nil {
		panic(err)
	}
	return spki.Key.RightAlign()
}

// Response returns the DER of a response that says singles, signed as opt
// says.
func Response(opt Options, singles ...Single) ([]byte, error) {
	var d data
	if opt.ByKey {
		h := sha1.Sum(KeyBits(opt.Responder))
		inner, err := asn1.Marshal(h[:])
		if err != nil {
			return nil, err
		}
		d.ResponderID = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 2, IsCompound: true, Bytes: inner}
	} else {
		d.ResponderID = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 1, IsCompound: true, Bytes: opt.Responder.RawSubject}
	}
	d.ProducedAt = opt.ProducedAt.UTC()
	for _, s := range singles {
		nh, kh := sha1.Sum(s.Issuer.RawSubject), sha1.Sum(KeyBits(s.Issuer))
		out := single{
			CertID: certID{
				HashAlgorithm: pkix.AlgorithmIdentifier{Algorithm: asn1.ObjectIdentifier{1, 3, 14, 3, 2, 26}, Parameters: asn1.NullRawValue},
				NameHash:      nh[:], KeyHash: kh[:], Serial: s.Cert.SerialNumber,
			},
			ThisUpdate: s.ThisUpdate.UTC(), NextUpdate: s.NextUpdate.UTC(),
		}
		if s.NextUpdate.IsZero() {
			out.NextUpdate = time.Time{}
		}
		switch s.Status {
		case Good:
			out.Status = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0}
		case Revoked:
			inner, err := asn1.MarshalWithParams(s.RevokedAt.UTC(), "generalized")
			if err != nil {
				return nil, err
			}
			if s.Reason != 0 {
				r, err := asn1.MarshalWithParams(asn1.Enumerated(s.Reason), "explicit,tag:0")
				if err != nil {
					return nil, err
				}
				inner = append(inner, r...)
			}
			out.Status = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 1, IsCompound: true, Bytes: inner}
		default:
			out.Status = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 2}
		}
		d.Responses = append(d.Responses, out)
	}
	tbs, err := asn1.Marshal(d)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(tbs)
	var alg asn1.ObjectIdentifier
	switch opt.Key.Public().(type) {
	case *ecdsa.PublicKey:
		alg = asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 3, 2}
	case *rsa.PublicKey:
		alg = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 11}
	default:
		return nil, fmt.Errorf("ocsptest: a %T", opt.Key.Public())
	}
	sig, err := opt.Key.Sign(rand.Reader, digest[:], crypto.SHA256)
	if err != nil {
		return nil, err
	}
	b := basic{TBS: asn1.RawValue{FullBytes: tbs}, Alg: pkix.AlgorithmIdentifier{Algorithm: alg}, Signature: asn1.BitString{Bytes: sig, BitLength: 8 * len(sig)}}
	for _, c := range opt.Certificates {
		b.Certs = append(b.Certs, asn1.RawValue{FullBytes: c.Raw})
	}
	der, err := asn1.Marshal(b)
	if err != nil || opt.Bare {
		return der, err
	}
	return asn1.Marshal(response{Bytes: responseBytes{Type: asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 48, 1, 1}, Response: der}})
}
