package pki

import (
	"bytes"
	"crypto/rand"
	"crypto/x509"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tim-riep/invoice-checker-updates/internal/sig"
	"github.com/tim-riep/invoice-checker-updates/internal/testkit"
)

func open(t *testing.T) *PKI {
	t.Helper()
	p := &PKI{Dir: t.TempDir(), Now: testkit.Now, Passphrase: func(string, bool) ([]byte, error) {
		return []byte("only for this test"), nil
	}}
	if err := p.Open(); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{p.Root(), p.Intermediate("intermediate"), p.Signer("signer", "intermediate")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func (p *PKI) mustCert(t *testing.T, name string) *x509.Certificate {
	t.Helper()
	c, err := p.certificate(name)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (p *PKI) mustCRL(t *testing.T, name string) *x509.RevocationList {
	t.Helper()
	data, err := os.ReadFile(p.path(name, ".crl"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := sig.ParseCRL(data)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestChain(t *testing.T) {
	p := open(t)
	roots, between := x509.NewCertPool(), x509.NewCertPool()
	roots.AddCert(p.mustCert(t, "root"))
	between.AddCert(p.mustCert(t, "intermediate"))
	leaf := p.mustCert(t, "signer")
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: between, CurrentTime: testkit.Now,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}}); err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 9, 15, 12, 0, 0, 0, time.UTC); !leaf.NotAfter.Equal(want) {
		t.Errorf("signer ends %s, want %s", leaf.NotAfter, want)
	}
	if got := leaf.CRLDistributionPoints; len(got) != 1 || got[0] != DefaultCRLBase+"intermediate.crl" {
		t.Errorf("distribution points %q", got)
	}
	if err := p.Signer("signer", "intermediate"); err == nil {
		t.Error("overwrote a certificate")
	}
	if err := p.Signer("second", "signer"); err == nil {
		t.Error("a signing certificate issued another")
	}
	p.Now = testkit.Now.AddDate(3, 0, -30)
	if err := p.Signer("late", "intermediate"); err == nil {
		t.Error("a certificate outlives its issuer")
	}

	chain, err := os.ReadFile(p.path("signer", ".chain.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if certs, err := sig.ParseCertificates(chain); err != nil || len(certs) != 2 || !certs[0].Equal(leaf) {
		t.Errorf("chain file: %d certificates, %v", len(certs), err)
	}
	key, err := p.Key("signer")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sig.ParseKey(key); err != nil {
		t.Error(err)
	}
	if _, err := p.Key("root"); err == nil {
		t.Error("the root key left its file")
	}
}

func TestRevokeAndRenew(t *testing.T) {
	p := open(t)
	if n := len(p.mustCRL(t, "intermediate").RevokedCertificateEntries); n != 0 {
		t.Errorf("a new list has %d entries", n)
	}
	p.Now = testkit.Now.AddDate(0, 1, 0)
	if err := p.Revoke("signer", "intermediate", 1); err != nil {
		t.Fatal(err)
	}
	if err := p.Revoke("signer", "intermediate", 1); err == nil {
		t.Error("revoked twice")
	}
	if err := p.Revoke("signer", "root", 1); err == nil {
		t.Error("revoked by the wrong CA")
	}
	p.Now = testkit.Now.AddDate(0, 2, 0)
	if err := p.CRL("intermediate"); err != nil {
		t.Fatal(err)
	}
	l := p.mustCRL(t, "intermediate")
	if len(l.RevokedCertificateEntries) != 1 || l.Number.Int64() != 3 ||
		!l.RevokedCertificateEntries[0].RevocationTime.Equal(testkit.Now.AddDate(0, 1, 0)) || l.RevokedCertificateEntries[0].ReasonCode != 1 {
		t.Errorf("renewed list: number %d, entries %+v", l.Number, l.RevokedCertificateEntries)
	}
	if err := l.CheckSignatureFrom(p.mustCert(t, "intermediate")); err != nil {
		t.Error(err)
	}
	if err := p.Revoke("intermediate", "root", 2); err != nil {
		t.Error(err)
	}
	if err := os.Remove(p.path("intermediate", ".crl")); err != nil {
		t.Fatal(err)
	}
	if err := p.CRL("intermediate"); err == nil {
		t.Error("a lost list was replaced by an empty one")
	}
}

func TestKeysStayOutOfGit(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Skip(err)
	}
	for _, dir := range []string{repo, filepath.Join(repo, "a", "b"), filepath.Join(link, "a")} {
		if err := (&PKI{Dir: dir}).Open(); err == nil {
			t.Errorf("%s: accepted", dir)
		}
		if _, err := os.Stat(filepath.Join(repo, "a")); err == nil {
			t.Errorf("%s: made a directory", dir)
		}
	}
}

func TestKeyEncryption(t *testing.T) {
	key := testkit.Issue(t, nil, "root", true, testkit.Now, testkit.Now).Key
	pass := []byte("only for this test")
	data, err := encryptKey(key, pass, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	back, err := decryptKey(data, pass)
	if err != nil || !back.Equal(key) {
		t.Errorf("not the same key: %v", err)
	}
	if _, err := decryptKey(data, []byte("another passphrase")); err == nil {
		t.Error("a wrong passphrase was accepted")
	}
	if _, err := decryptKey(bytes.Replace(data, []byte("M"), []byte("N"), 1), pass); err == nil {
		t.Error("a broken key was accepted")
	}
	if _, err := encryptKey(key, []byte("short"), rand.Reader); err == nil {
		t.Error("a short passphrase was accepted")
	}
}
