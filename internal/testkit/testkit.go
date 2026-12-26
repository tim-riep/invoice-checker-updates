// Package testkit makes keys, certificates and releases for tests, at run
// time and in memory. No test key is ever stored.
package testkit

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/tim-riep/invoice-checker-updates/internal/model"
)

// Now is the time of all tests.
var Now = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

// Commit is a commit hash.
const Commit = "0123456789abcdef0123456789abcdef01234567"

// Cert is a certificate with its key.
type Cert struct {
	*x509.Certificate
	Key *ecdsa.PrivateKey
}

var serial int64

// Issue makes a certificate below issuer, or a root if issuer is nil.
func Issue(t testing.TB, issuer *Cert, name string, ca bool, from, to time.Time) *Cert {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial++
	c := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name},
		NotBefore: from, NotAfter: to, BasicConstraintsValid: true, IsCA: ca}
	if ca {
		c.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	} else {
		c.KeyUsage = x509.KeyUsageDigitalSignature
		c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}
	}
	parent, parentKey := c, key
	if issuer != nil {
		parent, parentKey = issuer.Certificate, issuer.Key
	}
	der, err := x509.CreateCertificate(rand.Reader, c, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	if c, err = x509.ParseCertificate(der); err != nil {
		t.Fatal(err)
	}
	return &Cert{c, key}
}

// CRL makes a revocation list that ends at next.
func CRL(t testing.TB, issuer *Cert, next time.Time, revoked ...*Cert) *x509.RevocationList {
	t.Helper()
	l := &x509.RevocationList{Number: big.NewInt(1), ThisUpdate: next.AddDate(0, -4, 0), NextUpdate: next}
	for _, r := range revoked {
		l.RevokedCertificateEntries = append(l.RevokedCertificateEntries,
			x509.RevocationListEntry{SerialNumber: r.SerialNumber, RevocationTime: Now})
	}
	der, err := x509.CreateRevocationList(rand.Reader, l, issuer.Certificate, issuer.Key)
	if err != nil {
		t.Fatal(err)
	}
	if l, err = x509.ParseRevocationList(der); err != nil {
		t.Fatal(err)
	}
	return l
}

// Application is the application of all syntaxes and checks here.
func Application() model.Application {
	return model.Application{ID: "invoice", Name: "Invoices", Description: "Test"}
}

// Syntax is a definition with a schema of two files.
func Syntax(id string) model.Syntax {
	file := func(path string, entry bool) model.SchemaFile {
		return model.SchemaFile{Path: path, SHA256: strings.Repeat("a", 64), Entry: entry, URLs: []string{"https://example.com/" + id + "/" + path}}
	}
	return model.Syntax{ID: id, Application: "invoice", Namespace: "urn:" + id, Root: "Invoice", Name: id,
		DocumentIdentifier: &model.DocumentIdentifier{Path: "x:Context/x:ID", Namespaces: []model.PrefixBinding{{Prefix: "x", URI: "urn:x"}}},
		Versions: []model.SyntaxVersion{{ID: "1", Schema: []model.SchemaFile{file("common/b.xsd", false), file("main/a.xsd", true)},
			License: model.License{URL: "https://example.com/license"}}}}
}

// Release is a small release issued at a time.
func Release(major, number int, issued time.Time) model.Release {
	return model.Release{SchemaVersion: model.SchemaVersion, Major: major, Number: number,
		Issued: issued.Format(model.TimeLayout), Commit: Commit,
		Applications: []model.Application{Application()},
		Syntaxes:     []model.Syntax{Syntax("cii")},
		Countries: []model.Country{{Code: "DE", Application: "invoice", Usages: []model.Usage{
			{ID: "ALWAYS", Checks: []model.CheckRef{{Ref: "a"}}}, {ID: "x", Name: "X", Checks: []model.CheckRef{{Ref: "a"}}}}}},
		Checks: []model.Check{{ID: "a", Application: "invoice", MinEngine: "1.0", Name: "A & Ä", Description: "Test",
			Identifiers: []model.Identifier{{Type: "CORE", Value: "urn:a"}},
			Versions: []model.Version{{ID: "1", Published: "2026-01-01", ValidFrom: "2026-01-01", Status: model.Active,
				Artifacts: []model.Artifact{{Type: "xslt", Syntax: "cii", Order: 1,
					Download: &model.Download{SHA256: strings.Repeat("a", 64), URLs: []string{"https://example.com/a?b=1&c=2"}}}},
				License: model.License{URL: "https://example.com/license"}}}}}}
}
