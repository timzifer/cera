package cms

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"fmt"
	"math/big"
	"time"
)

type attributeOut struct {
	Type   asn1.ObjectIdentifier
	Values []asn1.RawValue `asn1:"set"`
}

// HashFor returns the digest a signature by a key of pub is made over:
// SHA-512 for Ed25519 (RFC 8419), SHA-256 for the others.
func HashFor(pub crypto.PublicKey) crypto.Hash {
	if _, ok := pub.(ed25519.PublicKey); ok {
		return crypto.SHA512
	}
	return crypto.SHA256
}

// Sign makes signed data with one signer over content that is elsewhere (a
// detached signature): digest is its digest by HashFor of the key. The
// signer's certificate cert and the certificates of chain go into the
// data, and the time at as the signing time the signer claims. The key is
// an RSA key (PKCS #1 v1.5), an ECDSA key or an Ed25519 key.
func Sign(digest []byte, cert *x509.Certificate, key crypto.Signer, at time.Time, chain ...*x509.Certificate) ([]byte, error) {
	return sign(oidData, nil, digest, cert, key, false, &at, chain)
}

// SignCAdES is Sign as PAdES asks for it (ETSI EN 319 142-1, the baseline
// signature B-B): the signed attributes name the signer's certificate by
// its digest (signing-certificate-v2, RFC 5035), so that no other
// certificate of the same key stands for it, and claim no signing time,
// which the signature dictionary of the document does. With pss an RSA
// key signs by RSASSA-PSS (SHA-256, MGF1 with SHA-256, a salt of 32
// bytes) rather than PKCS #1 v1.5.
func SignCAdES(digest []byte, cert *x509.Certificate, key crypto.Signer, pss bool, chain ...*x509.Certificate) ([]byte, error) {
	return sign(oidData, nil, digest, cert, key, pss, nil, chain)
}

// Room returns how many bytes signed data of Sign or SignCAdES takes at
// most, for the room a document leaves for it.
func Room(cert *x509.Certificate, chain ...*x509.Certificate) int {
	n := 1024 // the structure, the attributes, the names
	for _, c := range append([]*x509.Certificate{cert}, chain...) {
		n += len(c.Raw)
	}
	// Twice the issuer, once in the signer info.
	n += len(cert.RawIssuer)
	if pub, ok := cert.PublicKey.(*rsa.PublicKey); ok {
		return n + pub.Size()
	}
	return n + 160 // an ECDSA signature of P-521
}

// SignContent makes signed data that carries its content: data, or with
// timestamp the info of a timestamp token (RFC 3161, TSTInfo).
func SignContent(content []byte, timestamp bool, cert *x509.Certificate, key crypto.Signer, at time.Time, chain ...*x509.Certificate) ([]byte, error) {
	h := HashFor(key.Public()).New()
	h.Write(content)
	typ := oidData
	if timestamp {
		typ = oidTSTInfo
	}
	return sign(typ, content, h.Sum(nil), cert, key, false, &at, chain)
}

// TimestampInfo returns the info of a timestamp token that stamps the
// SHA-256 digest at the time at, for SignContent.
func TimestampInfo(digest []byte, at time.Time) ([]byte, error) {
	return asn1.Marshal(struct {
		Version int
		Policy  asn1.ObjectIdentifier
		Imprint messageImprint
		Serial  *big.Int
		GenTime time.Time `asn1:"generalized"`
	}{1, asn1.ObjectIdentifier{1, 2, 3, 4}, messageImprint{pkix.AlgorithmIdentifier{Algorithm: oidSHA256}, digest}, big.NewInt(1), at.UTC()})
}

// pssParams are the parameters of RSASSA-PSS (RFC 4055) as sign writes
// them: SHA-256, MGF1 with SHA-256, a salt of 32 bytes.
type pssParams struct {
	Hash pkix.AlgorithmIdentifier `asn1:"explicit,tag:0"`
	MGF  pkix.AlgorithmIdentifier `asn1:"explicit,tag:1"`
	Salt int                      `asn1:"explicit,tag:2"`
}

var oidMGF1 = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 8}

// sign makes the signed data. With a time at, the signer claims it; without
// one, the attributes name the signer's certificate instead. With pss an
// RSA key signs by RSASSA-PSS.
func sign(contentType asn1.ObjectIdentifier, content, digest []byte, cert *x509.Certificate, key crypto.Signer, pss bool, at *time.Time, chain []*x509.Certificate) ([]byte, error) {
	const h = crypto.SHA256
	if _, isRSA := key.Public().(*rsa.PublicKey); pss && !isRSA {
		return nil, fmt.Errorf("%w: RSASSA-PSS with a %T", ErrUnsupported, key.Public())
	}
	digestAlg := oidSHA256
	var sigAlg pkix.AlgorithmIdentifier
	var signOpts crypto.SignerOpts = h
	switch key.Public().(type) {
	case *rsa.PublicKey:
		sigAlg.Algorithm = oidRSASHA256
		if pss {
			sha := pkix.AlgorithmIdentifier{Algorithm: oidSHA256, Parameters: asn1.NullRawValue}
			shaDER, err := asn1.Marshal(sha)
			if err != nil {
				return nil, err
			}
			params, err := asn1.Marshal(pssParams{Hash: sha, MGF: pkix.AlgorithmIdentifier{Algorithm: oidMGF1, Parameters: asn1.RawValue{FullBytes: shaDER}}, Salt: 32})
			if err != nil {
				return nil, err
			}
			sigAlg = pkix.AlgorithmIdentifier{Algorithm: oidRSAPSS, Parameters: asn1.RawValue{FullBytes: params}}
			signOpts = &rsa.PSSOptions{SaltLength: 32, Hash: h}
		}
	case *ecdsa.PublicKey:
		sigAlg.Algorithm = oidECSHA256
	case ed25519.PublicKey:
		// Ed25519 signs the attributes themselves, and the digest of the
		// content is SHA-512 (RFC 8419).
		sigAlg.Algorithm, digestAlg, signOpts = oidEd25519, oidSHA512, crypto.Hash(0)
	default:
		return nil, fmt.Errorf("%w: a %T", ErrUnsupported, key.Public())
	}
	value := func(v any) asn1.RawValue {
		b, err := asn1.Marshal(v)
		if err != nil {
			panic(err) // values of fixed types
		}
		return asn1.RawValue{FullBytes: b}
	}
	attrs := []attributeOut{
		{Type: oidContentType, Values: []asn1.RawValue{value(contentType)}},
		{Type: oidMessageDigest, Values: []asn1.RawValue{value(digest)}},
	}
	if at != nil {
		attrs = append(attrs, attributeOut{Type: oidSigningTime, Values: []asn1.RawValue{value(at.UTC())}})
	} else {
		// SigningCertificateV2: the certificates, each by its digest, whose
		// algorithm is SHA-256 unless said.
		type certID struct{ Hash []byte }
		sum := sha256.Sum256(cert.Raw)
		attrs = append(attrs, attributeOut{Type: oidSigningCertV2, Values: []asn1.RawValue{
			value(struct{ Certs []certID }{[]certID{{sum[:]}}})}})
	}
	set, err := asn1.MarshalWithParams(attrs, "set")
	if err != nil {
		return nil, err
	}
	signed := set
	if signOpts.HashFunc() != 0 {
		hh := h.New()
		hh.Write(set)
		signed = hh.Sum(nil)
	}
	sig, err := key.Sign(rand.Reader, signed, signOpts)
	if err != nil {
		return nil, err
	}
	signedAttrs := append([]byte{}, set...)
	signedAttrs[0] = 0xa0 // [0] IMPLICIT in the signer info

	sid, err := asn1.Marshal(issuerAndSerial{Issuer: asn1.RawValue{FullBytes: cert.RawIssuer}, Serial: cert.SerialNumber})
	if err != nil {
		return nil, err
	}
	var certs []byte
	for _, c := range append([]*x509.Certificate{cert}, chain...) {
		certs = append(certs, c.Raw...)
	}
	encap := encapContent{Type: contentType}
	if content != nil {
		octets, err := asn1.Marshal(content)
		if err != nil {
			return nil, err
		}
		encap.Content = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: octets}
	}
	sd := signedData{
		Version:          1,
		DigestAlgorithms: []pkix.AlgorithmIdentifier{{Algorithm: digestAlg}},
		Encap:            encap,
		Certificates:     asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: certs},
		SignerInfos: []signerInfo{{
			Version:            1,
			SID:                asn1.RawValue{FullBytes: sid},
			DigestAlgorithm:    pkix.AlgorithmIdentifier{Algorithm: digestAlg},
			SignedAttrs:        asn1.RawValue{FullBytes: signedAttrs},
			SignatureAlgorithm: sigAlg,
			Signature:          sig,
		}},
	}
	inner, err := asn1.Marshal(sd)
	if err != nil {
		return nil, err
	}
	return asn1.Marshal(contentInfo{
		ContentType: oidSignedData,
		Content:     asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: inner},
	})
}

// AddTimestamp adds to signed data der, of one signer, a timestamp token
// (RFC 3161) over its signature value as the unsigned attribute
// signature-time-stamp, which makes a CAdES signature B-T. token returns
// the token for the SHA-256 digest of the value: a TimeStampToken, or
// the TimeStampResp of a timestamp authority that holds one. It fails
// when the token does not stamp that digest or its authority did not sign
// it.
func AddTimestamp(der []byte, token func(digest []byte) ([]byte, error)) ([]byte, error) {
	var ci contentInfo
	if _, err := asn1.Unmarshal(der, &ci); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSyntax, err)
	}
	var sd signedData
	if _, err := asn1.Unmarshal(ci.Content.Bytes, &sd); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSyntax, err)
	}
	if len(sd.SignerInfos) != 1 {
		return nil, fmt.Errorf("%w: %d signers", ErrSyntax, len(sd.SignerInfos))
	}
	si := &sd.SignerInfos[0]
	digest := sha256.Sum256(si.Signature)
	got, err := token(digest[:])
	if err != nil {
		return nil, err
	}
	tok, err := Token(got)
	if err != nil {
		return nil, err
	}
	if err := Stamps(tok, digest[:]); err != nil {
		return nil, err
	}
	set, err := asn1.MarshalWithParams([]attributeOut{{Type: oidTimeStampToken, Values: []asn1.RawValue{{FullBytes: tok}}}}, "set")
	if err != nil {
		return nil, err
	}
	set[0] = 0xa1 // [1] IMPLICIT in the signer info
	si.UnsignedAttrs = asn1.RawValue{FullBytes: set}
	inner, err := asn1.Marshal(sd)
	if err != nil {
		return nil, err
	}
	return asn1.Marshal(contentInfo{
		ContentType: oidSignedData,
		Content:     asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: inner},
	})
}

// Token returns the timestamp token b is or holds: b itself, a
// TimeStampToken (a ContentInfo of signed data), or the token of a
// TimeStampResp whose status grants it (RFC 3161, 2.4.2), without what
// follows it.
func Token(b []byte) ([]byte, error) {
	var raw asn1.RawValue
	if _, err := asn1.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("%w: timestamp token: %v", ErrSyntax, err)
	}
	var ci contentInfo
	if _, err := asn1.Unmarshal(raw.FullBytes, &ci); err == nil && ci.ContentType.Equal(oidSignedData) {
		return raw.FullBytes, nil
	}
	// A response: the status, and the token when it is granted.
	var resp struct {
		Status struct {
			Status int
			Rest   asn1.RawValue `asn1:"optional"`
			More   asn1.RawValue `asn1:"optional"`
		}
		Token asn1.RawValue `asn1:"optional"`
	}
	if _, err := asn1.Unmarshal(raw.FullBytes, &resp); err != nil {
		return nil, fmt.Errorf("%w: neither a timestamp token nor a response: %v", ErrSyntax, err)
	}
	if s := resp.Status.Status; s != 0 && s != 1 {
		return nil, fmt.Errorf("cms: the timestamp authority refused, status %d", s)
	}
	if len(resp.Token.FullBytes) == 0 {
		return nil, fmt.Errorf("%w: the response holds no token", ErrSyntax)
	}
	return resp.Token.FullBytes, nil
}

// Stamps checks that tok is a timestamp token its authority signed over
// the SHA-256 digest.
func Stamps(tok, digest []byte) error {
	ts, err := ParseTimestamp(tok)
	if err != nil {
		return err
	}
	if ts.Hash != crypto.SHA256 || !bytes.Equal(ts.Digest, digest) {
		return fmt.Errorf("%w: the timestamp token stamps another digest", ErrDigest)
	}
	return nil
}
