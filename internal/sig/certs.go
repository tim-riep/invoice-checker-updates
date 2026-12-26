// Package sig signs release files and verifies them, with the certificate
// chain and its revocation lists. docs/signing.md describes both.
package sig

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tim-riep/invoice-checker-updates/internal/release"
)

// WarnMonths is how many calendar months before its expiry a certificate or
// revocation list is reported.
const WarnMonths = 1

// ParseCertificates reads all certificates of a PEM text. Anything else in it,
// a private key above all, is an error.
func ParseCertificates(data []byte) ([]*x509.Certificate, error) {
	var out []*x509.Certificate
	for {
		var block *pem.Block
		if block, data = pem.Decode(data); block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			return nil, fmt.Errorf("unexpected PEM block %q", block.Type)
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if len(strings.TrimSpace(string(data))) > 0 {
		return nil, errors.New("text that is not PEM")
	}
	if len(out) == 0 {
		return nil, errors.New("no certificate")
	}
	return out, nil
}

// ParseKey reads a PKCS#8 or SEC 1 ECDSA key that is not encrypted.
func ParseKey(data []byte) (crypto.Signer, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("no PEM block")
	}
	switch block.Type {
	case "PRIVATE KEY":
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		if k, ok := key.(*ecdsa.PrivateKey); ok {
			return k, nil
		}
		return nil, errors.New("not an ECDSA key")
	case "EC PRIVATE KEY":
		return x509.ParseECPrivateKey(block.Bytes)
	}
	return nil, fmt.Errorf("unexpected PEM block %q, expected an unencrypted private key", block.Type)
}

// Store is the content of certs/.
type Store struct {
	Certificates []*x509.Certificate
	CRLs         []*x509.RevocationList
}

// LoadStore reads the certificates (*.pem, *.crt) of dir and the revocation
// lists (*.crl) of dir/crl. Neither has to exist. Other files are an error, so
// that no key hides among them.
func LoadStore(dir string) (*Store, error) {
	s := &Store{}
	err := each(dir, []string{".pem", ".crt"}, func(data []byte) error {
		certs, err := ParseCertificates(data)
		for _, c := range certs {
			if c.IsCA && c.CheckSignatureFrom(c) == nil {
				return errors.New("a root certificate does not belong here")
			}
		}
		s.Certificates = append(s.Certificates, certs...)
		return err
	})
	if err != nil {
		return nil, err
	}
	err = each(filepath.Join(dir, "crl"), []string{".crl"}, func(data []byte) error {
		crl, err := ParseCRL(data)
		if err == nil {
			s.CRLs = append(s.CRLs, crl)
		}
		return err
	})
	return s, err
}

// ParseCRL reads a revocation list in DER or PEM.
func ParseCRL(data []byte) (*x509.RevocationList, error) {
	if block, _ := pem.Decode(data); block != nil {
		if block.Type != "X509 CRL" {
			return nil, fmt.Errorf("unexpected PEM block %q", block.Type)
		}
		data = block.Bytes
	}
	return x509.ParseRevocationList(data)
}

func each(dir string, extensions []string, read func([]byte) error) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if e.Name() == "README.md" || (e.IsDir() && e.Name() == "crl") {
			continue
		}
		if !e.Type().IsRegular() || !slices.Contains(extensions, filepath.Ext(e.Name())) {
			return fmt.Errorf("%s: only %s files belong here", path, strings.Join(extensions, " and "))
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := read(data); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return nil
}

// signer reports why a certificate cannot sign releases.
func signer(c *x509.Certificate) error {
	key, ok := c.PublicKey.(*ecdsa.PublicKey)
	switch {
	case !ok || key.Curve != elliptic.P256():
		return errors.New("the signing certificate has no ECDSA P-256 key")
	case c.IsCA:
		return errors.New("a CA certificate must not sign releases")
	case c.KeyUsage&x509.KeyUsageDigitalSignature == 0:
		return errors.New("the signing certificate is not made for digital signatures")
	case !slices.Contains(c.ExtKeyUsage, x509.ExtKeyUsageCodeSigning):
		return errors.New("the signing certificate is not made for code signing")
	}
	return nil
}

// RevokedError says that a certificate has been revoked.
type RevokedError struct {
	Certificate *x509.Certificate
	At          time.Time
}

func (e *RevokedError) Error() string {
	return fmt.Sprintf("certificate %s is revoked since %s", Describe(e.Certificate), e.At.UTC().Format(time.RFC3339))
}

// checkRevocation looks up every certificate of a chain, ordered from the
// signing certificate up, in the list of its issuer. If the chain ends below the
// root, the signature of the last list cannot be checked, and its issuer's name
// has to do: then the lists come from certs/, which is trusted anyway. A list
// that is missing or out of date gives a warning; what it names is revoked all
// the same.
func checkRevocation(chain []*x509.Certificate, crls []*x509.RevocationList, now time.Time) (warnings []string, err error) {
	for i, c := range chain {
		var issuedBy func(*x509.RevocationList) bool
		if i+1 < len(chain) {
			issuedBy = func(l *x509.RevocationList) bool { return l.CheckSignatureFrom(chain[i+1]) == nil }
		} else if bytes.Equal(c.RawIssuer, c.RawSubject) {
			break // the root
		} else {
			issuedBy = func(l *x509.RevocationList) bool { return bytes.Equal(l.RawIssuer, c.RawIssuer) }
		}
		var newest *x509.RevocationList
		for _, crl := range crls {
			if !issuedBy(crl) {
				continue
			}
			for _, r := range crl.RevokedCertificateEntries {
				if r.SerialNumber.Cmp(c.SerialNumber) == 0 {
					return warnings, &RevokedError{c, r.RevocationTime}
				}
			}
			if newest == nil || crl.NextUpdate.After(newest.NextUpdate) {
				newest = crl
			}
		}
		if newest == nil {
			warnings = append(warnings, fmt.Sprintf("no revocation list of %s, cannot tell whether %s is revoked", c.Issuer.CommonName, Describe(c)))
		} else if now.After(newest.NextUpdate) {
			warnings = append(warnings, fmt.Sprintf("the revocation list of %s is out of date since %s", c.Issuer.CommonName, newest.NextUpdate.UTC().Format(time.RFC3339)))
		}
	}
	return warnings, nil
}

// Expiring lists the certificates and revocation lists that end within a
// month, or have ended without a successor.
func (s *Store) Expiring(now time.Time) (messages []string) {
	soon := release.AddMonths(now, WarnMonths)
	last := map[string]*x509.Certificate{}
	for _, c := range s.Certificates {
		key := "signer"
		if c.IsCA {
			key = "ca " + c.Subject.CommonName
		}
		if l := last[key]; l == nil || c.NotAfter.After(l.NotAfter) {
			last[key] = c
		}
	}
	for _, c := range last {
		if !c.NotAfter.After(soon) {
			messages = append(messages, fmt.Sprintf("certificate %s ends on %s", Describe(c), day(c.NotAfter)))
		}
	}
	lists := map[string]*x509.RevocationList{}
	for _, crl := range s.CRLs {
		key := string(crl.RawIssuer)
		if l := lists[key]; l == nil || crl.NextUpdate.After(l.NextUpdate) {
			lists[key] = crl
		}
	}
	for _, crl := range lists {
		if !crl.NextUpdate.After(soon) {
			messages = append(messages, fmt.Sprintf("revocation list of %s ends on %s", crl.Issuer.CommonName, day(crl.NextUpdate)))
		}
	}
	slices.Sort(messages)
	return messages
}

func day(t time.Time) string { return t.UTC().Format("2006-01-02") }

// Describe names a certificate for people.
func Describe(c *x509.Certificate) string {
	return fmt.Sprintf("%q (serial %x)", c.Subject.CommonName, c.SerialNumber)
}
