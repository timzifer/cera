package cms

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"math/big"
	"testing"
	"time"
)

// selfSigned makes a certificate for name, signed by itself.
func selfSigned(t testing.TB, name string, key crypto.Signer) *x509.Certificate {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(42),
		Subject:      pkix.Name{CommonName: name, Organization: []string{"cera"}},
		NotBefore:    time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func TestSignAndVerify(t *testing.T) {
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rs, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 12, 9, 30, 0, 0, time.UTC)
	for name, key := range map[string]crypto.Signer{"ecdsa": ec, "rsa": rs} {
		cert := selfSigned(t, "Ada "+name, key)
		digest := sha256.Sum256([]byte("what is signed"))
		der, err := Sign(digest[:], cert, key, at)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		// Padded, as in a PDF.
		sd, err := Parse(append(der, make([]byte, 100)...))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if sd.Signer == nil || sd.Signer.Subject.CommonName != "Ada "+name || len(sd.Certificates) != 1 ||
			!sd.SigningTime.Equal(at) || sd.Hash() != crypto.SHA256 || sd.Content != nil {
			t.Errorf("%s: signer %v, time %v", name, sd.Signer, sd.SigningTime)
		}
		if err := sd.Verify(digest[:], nil); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		other := sha256.Sum256([]byte("what is not signed"))
		if err := sd.Verify(other[:], nil); !errors.Is(err, ErrDigest) {
			t.Errorf("%s, other content: %v", name, err)
		}
		// Another key's certificate.
		ec2, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err := sd.Verify(digest[:], selfSigned(t, "Eve", ec2)); !errors.Is(err, ErrSignature) && !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s, another certificate: %v", name, err)
		}
		// A changed signature, and a changed signed attribute (the
		// digest in it, and the time).
		for _, at := range []int{len(der) - 5, bytes.Index(der, digest[:]) + 3, bytes.Index(der, []byte("261012093000Z")) + 2} {
			bad := append([]byte{}, der...)
			bad[at] ^= 1
			if sd, err := Parse(bad); err == nil {
				if err := sd.Verify(digest[:], nil); err == nil {
					t.Errorf("%s: verifies with byte %d changed", name, at)
				}
			}
		}
		if sd.SignatureTimestamp() != nil {
			t.Errorf("%s: a timestamp", name)
		}
	}
	for _, junk := range [][]byte{nil, {0x30}, {0x30, 0x03, 0x02, 0x01, 0x01}, []byte("not asn.1")} {
		if _, err := Parse(junk); !errors.Is(err, ErrSyntax) {
			t.Errorf("%x: %v", junk, err)
		}
	}
}

// TestSignCAdES makes signed data as PAdES asks for it: it names the
// signer's certificate, claims no time, and fits the room told for it.
func TestSignCAdES(t *testing.T) {
	ec, _ := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	rs, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatal(err)
	}
	_, ed, _ := ed25519.GenerateKey(rand.Reader)
	for name, key := range map[string]crypto.Signer{"ecdsa": ec, "rsa": rs, "rsa-pss": rs, "ed25519": ed} {
		cert := selfSigned(t, "Ada "+name, key)
		ca := selfSigned(t, "An authority", key)
		h := HashFor(key.Public()).New()
		h.Write([]byte("what is signed"))
		digest := h.Sum(nil)
		der, err := SignCAdES(digest[:], cert, key, name == "rsa-pss", ca)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if room := Room(cert, ca); len(der) > room || room > len(der)+1200 {
			t.Errorf("%s: %d bytes in a room of %d", name, len(der), room)
		}
		sd, err := Parse(der)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if sd.Signer == nil || sd.Signer.Subject.CommonName != "Ada "+name || len(sd.Certificates) != 2 || !sd.SigningTime.IsZero() {
			t.Errorf("%s: signer %v, time %v, %d certificates", name, sd.Signer, sd.SigningTime, len(sd.Certificates))
		}
		if err := sd.Verify(digest[:], nil); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if want := map[string]crypto.Hash{"ed25519": crypto.SHA512}[name]; want != 0 && sd.Hash() != want || want == 0 && sd.Hash() != crypto.SHA256 {
			t.Errorf("%s: digest %v", name, sd.Hash())
		}
		if pss := sd.si.SignatureAlgorithm.Algorithm.Equal(oidRSAPSS); pss != (name == "rsa-pss") {
			t.Errorf("%s: signed by %v", name, sd.si.SignatureAlgorithm.Algorithm)
		}
		// Another digest: the signature does not hold.
		other := append([]byte{}, digest...)
		other[0] ^= 1
		if err := sd.Verify(other, nil); !errors.Is(err, ErrDigest) {
			t.Errorf("%s: another digest: %v", name, err)
		}
		// The signed attributes hold the digest of the certificate.
		sum := sha256.Sum256(cert.Raw)
		at := bytes.Index(der, sum[:])
		if at < 0 {
			t.Fatalf("%s: the signature does not name its certificate", name)
		}
		bad := append([]byte{}, der...)
		bad[at] ^= 1
		if sd, err := Parse(bad); err == nil {
			if err := sd.Verify(digest[:], nil); err == nil {
				t.Errorf("%s: verifies with the named certificate changed", name)
			}
		}
	}
}

// TestPSS checks RSASSA-PSS signatures whose parameters name another
// digest than the signer's, or none, and that PSS is for RSA keys alone.
func TestPSS(t *testing.T) {
	rs, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("signed attributes")
	for _, c := range []struct {
		name string
		h    crypto.Hash
		alg  pkix.AlgorithmIdentifier
	}{
		{"SHA-384", crypto.SHA384, func() pkix.AlgorithmIdentifier {
			sha := pkix.AlgorithmIdentifier{Algorithm: oidSHA384, Parameters: asn1.NullRawValue}
			b, _ := asn1.Marshal(struct {
				Hash pkix.AlgorithmIdentifier `asn1:"explicit,tag:0"`
			}{sha})
			return pkix.AlgorithmIdentifier{Algorithm: oidRSAPSS, Parameters: asn1.RawValue{FullBytes: b}}
		}()},
		{"no parameters: SHA-1", crypto.SHA1, pkix.AlgorithmIdentifier{Algorithm: oidRSAPSS}},
	} {
		d := c.h.New()
		d.Write(msg)
		sig, err := rsa.SignPSS(rand.Reader, rs, c.h, d.Sum(nil), nil)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(msg)
		if err := verifyMessage(&rs.PublicKey, c.alg, crypto.SHA256, msg, sum[:], sig); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if err := verifyMessage(&rs.PublicKey, c.alg, crypto.SHA256, []byte("other"), sum[:], sig); !errors.Is(err, ErrSignature) {
			t.Errorf("%s: another message: %v", c.name, err)
		}
	}
	bad := pkix.AlgorithmIdentifier{Algorithm: oidRSAPSS, Parameters: asn1.RawValue{FullBytes: []byte{0x30, 0x03, 0xa0, 0x01, 0x00}}}
	if err := verifyMessage(&rs.PublicKey, bad, crypto.SHA256, msg, nil, nil); err == nil {
		t.Error("malformed parameters verify")
	}
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if _, err := SignCAdES(make([]byte, 32), selfSigned(t, "EC", ec), ec, true); !errors.Is(err, ErrUnsupported) {
		t.Errorf("PSS with an ECDSA key: %v", err)
	}
	_, ed, _ := ed25519.GenerateKey(rand.Reader)
	if err := verifyMessage(&rs.PublicKey, pkix.AlgorithmIdentifier{Algorithm: oidEd25519}, crypto.SHA512, msg, nil, ed25519.Sign(ed, msg)); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Ed25519 with an RSA key: %v", err)
	}
}
