// Package pki makes the certificates that sign the releases: a root, an
// intermediate below it and short-lived signing certificates below that, with
// a revocation list for each CA. It works on a directory outside of Git.
package pki

import (
	"bytes"
	"cmp"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tim-riep/invoice-checker-updates/internal/release"
	"github.com/tim-riep/invoice-checker-updates/internal/sig"
)

const (
	// DefaultCRLBase is where the revocation lists are published. It is
	// written into the certificates.
	DefaultCRLBase = "https://raw.githubusercontent.com/tim-riep/invoice-checker-updates/main/certs/crl/"

	rootMonths         = 10 * 12
	intermediateMonths = 3 * 12
	signerMonths       = 3
	rootCRLMonths      = 12
	otherCRLMonths     = 4

	organization = "invoice-checker-updates"
	rootName     = "root"
)

// PKI is a directory with <name>.crt, <name>.key and <name>.crl files.
type PKI struct {
	Dir     string
	CRLBase string
	Now     time.Time
	// Passphrase returns the passphrase of a key. For a new key it is asked
	// to confirm it.
	Passphrase func(name string, confirm bool) ([]byte, error)
	Rand       io.Reader
}

var namePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Open checks the directory and creates it if needed. A directory inside a Git
// working tree is refused, so that keys cannot be committed.
func (p *PKI) Open() error {
	abs, err := filepath.Abs(p.Dir)
	if err != nil {
		return err
	}
	existing := abs
	for {
		if _, err := os.Stat(existing); err == nil || existing == filepath.Dir(existing) {
			break
		}
		existing = filepath.Dir(existing)
	}
	real, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return err
	}
	for d := real; ; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return fmt.Errorf("%s is inside the Git repository %s: private keys must stay outside", p.Dir, d)
		}
		if d == filepath.Dir(d) {
			break
		}
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return err
	}
	p.Dir = abs
	p.CRLBase = strings.TrimSuffix(cmp.Or(p.CRLBase, DefaultCRLBase), "/") + "/"
	if p.Rand == nil {
		p.Rand = rand.Reader
	}
	return nil
}

// Root makes the root certificate and its empty revocation list.
func (p *PKI) Root() error {
	t := p.ca("Root CA", rootMonths)
	t.MaxPathLen = 1
	return p.issueCA(rootName, "", t)
}

// Intermediate makes an intermediate certificate below the root and its empty
// revocation list.
func (p *PKI) Intermediate(name string) error {
	t := p.ca("Intermediate CA "+p.Now.UTC().Format("2006-01-02"), intermediateMonths)
	t.MaxPathLenZero = true
	return p.issueCA(name, rootName, t)
}

// Signer makes a signing certificate below an intermediate, for three months.
// Next to it, <name>.chain.pem holds the certificate and its intermediate.
func (p *PKI) Signer(name, issuer string) error {
	err := p.issue(name, issuer, &x509.Certificate{
		Subject:     subject("Release Signing " + p.Now.UTC().Format("2006-01-02")),
		NotBefore:   p.Now,
		NotAfter:    release.AddMonths(p.Now, signerMonths),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},

		BasicConstraintsValid: true,
	})
	if err != nil {
		return err
	}
	var chain []byte
	for _, n := range []string{name, issuer} {
		data, err := os.ReadFile(p.path(n, ".crt"))
		if err != nil {
			return err
		}
		chain = append(chain, data...)
	}
	return p.create(name, ".chain.pem", chain, 0o644)
}

// Revoke puts a certificate on the revocation list of its issuer.
func (p *PKI) Revoke(name, issuer string, reason int) error {
	c, err := p.certificate(name)
	if err != nil {
		return err
	}
	ca, err := p.certificate(issuer)
	if err != nil {
		return err
	}
	if err := c.CheckSignatureFrom(ca); err != nil || name == issuer {
		return fmt.Errorf("%s was not issued by %s", name, issuer)
	}
	return p.crl(issuer, &x509.RevocationListEntry{
		SerialNumber: c.SerialNumber, RevocationTime: p.Now.UTC(), ReasonCode: reason,
	})
}

// CRL renews the revocation list of a CA with the same entries.
func (p *PKI) CRL(issuer string) error { return p.crl(issuer, nil) }

// Key returns a key without encryption, for the secret SIGNING_KEY.
func (p *PKI) Key(name string) ([]byte, error) {
	if name == rootName {
		return nil, errors.New("the root key never leaves its file")
	}
	key, err := p.key(name)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

func (p *PKI) ca(name string, months int) *x509.Certificate {
	return &x509.Certificate{
		Subject:   subject(name),
		NotBefore: p.Now, NotAfter: release.AddMonths(p.Now, months),
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		IsCA:     true, BasicConstraintsValid: true,
	}
}

func subject(name string) pkix.Name {
	return pkix.Name{Organization: []string{organization}, CommonName: "invoice-checker " + name}
}

func (p *PKI) issueCA(name, issuer string, t *x509.Certificate) error {
	if err := p.issue(name, issuer, t); err != nil {
		return err
	}
	return p.crl(name, nil)
}

// issue makes key and certificate. Without an issuer it signs itself.
func (p *PKI) issue(name, issuer string, t *x509.Certificate) error {
	if !namePattern.MatchString(name) || (name == rootName) != (issuer == "") {
		return fmt.Errorf("name %q is not possible", name)
	}
	for _, ext := range []string{".key", ".crt"} {
		if _, err := os.Lstat(p.path(name, ext)); err == nil {
			return fmt.Errorf("%s exists already", p.path(name, ext))
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), p.Rand)
	if err != nil {
		return err
	}
	if t.SerialNumber, err = serial(p.Rand); err != nil {
		return err
	}
	parent, parentKey := t, key
	if issuer != "" {
		if parent, err = p.certificate(issuer); err != nil {
			return err
		}
		if !parent.IsCA {
			return fmt.Errorf("%s is not a CA", issuer)
		}
		if t.NotBefore.Before(parent.NotBefore) || t.NotAfter.After(parent.NotAfter) {
			return fmt.Errorf("%s is valid until %s only, renew it first", issuer, parent.NotAfter.UTC().Format("2006-01-02"))
		}
		if parentKey, err = p.key(issuer); err != nil {
			return err
		}
		t.CRLDistributionPoints = []string{p.CRLBase + issuer + ".crl"}
	}
	der, err := x509.CreateCertificate(p.Rand, t, parent, &key.PublicKey, parentKey)
	if err != nil {
		return err
	}
	passphrase, err := p.Passphrase(name, true)
	if err != nil {
		return err
	}
	encrypted, err := encryptKey(key, passphrase, p.Rand)
	if err != nil {
		return err
	}
	if err := p.create(name, ".key", encrypted, 0o600); err != nil {
		return err
	}
	return p.create(name, ".crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

func (p *PKI) crl(issuer string, add *x509.RevocationListEntry) error {
	ca, err := p.certificate(issuer)
	if err != nil {
		return err
	}
	if !ca.IsCA {
		return fmt.Errorf("%s is not a CA", issuer)
	}
	months := otherCRLMonths
	if issuer == rootName {
		months = rootCRLMonths
	}
	t := &x509.RevocationList{Number: big.NewInt(1), ThisUpdate: p.Now, NextUpdate: release.AddMonths(p.Now, months)}
	old, err := os.ReadFile(p.path(issuer, ".crl"))
	switch {
	case err == nil:
		last, err := sig.ParseCRL(old)
		if err != nil {
			return err
		}
		if err := last.CheckSignatureFrom(ca); err != nil {
			return fmt.Errorf("%s: %w", p.path(issuer, ".crl"), err)
		}
		t.Number.Add(last.Number, t.Number)
		for _, e := range last.RevokedCertificateEntries {
			if add != nil && e.SerialNumber.Cmp(add.SerialNumber) == 0 {
				return errors.New("the certificate is revoked already")
			}
			t.RevokedCertificateEntries = append(t.RevokedCertificateEntries, x509.RevocationListEntry{
				SerialNumber: e.SerialNumber, RevocationTime: e.RevocationTime, ReasonCode: e.ReasonCode,
			})
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	case p.Now.After(ca.NotBefore.Add(time.Minute)):
		// Starting over would forget what was revoked.
		return fmt.Errorf("%s is missing: restore it, for example from certs/crl", p.path(issuer, ".crl"))
	}
	if add != nil {
		t.RevokedCertificateEntries = append(t.RevokedCertificateEntries, *add)
	}
	key, err := p.key(issuer)
	if err != nil {
		return err
	}
	der, err := x509.CreateRevocationList(p.Rand, t, ca, key)
	if err != nil {
		return err
	}
	tmp := p.path(issuer, ".crl.new")
	if err := os.WriteFile(tmp, der, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p.path(issuer, ".crl"))
}

func (p *PKI) path(name, ext string) string { return filepath.Join(p.Dir, name+ext) }

func (p *PKI) create(name, ext string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(p.path(name, ext), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, bytes.NewReader(data))
	return errors.Join(err, f.Close())
}

func (p *PKI) certificate(name string) (*x509.Certificate, error) {
	if !namePattern.MatchString(name) {
		return nil, fmt.Errorf("name %q is not possible", name)
	}
	data, err := os.ReadFile(p.path(name, ".crt"))
	if err != nil {
		return nil, err
	}
	certs, err := sig.ParseCertificates(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p.path(name, ".crt"), err)
	}
	return certs[0], nil
}

func (p *PKI) key(name string) (*ecdsa.PrivateKey, error) {
	if !namePattern.MatchString(name) {
		return nil, fmt.Errorf("name %q is not possible", name)
	}
	data, err := os.ReadFile(p.path(name, ".key"))
	if err != nil {
		return nil, err
	}
	passphrase, err := p.Passphrase(name, false)
	if err != nil {
		return nil, err
	}
	key, err := decryptKey(data, passphrase)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p.path(name, ".key"), err)
	}
	return key, nil
}

// serial returns a random positive number of 127 bits.
func serial(r io.Reader) (*big.Int, error) {
	b := make([]byte, 16)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	b[0] = b[0]&0x7f | 0x40
	return new(big.Int).SetBytes(b), nil
}
