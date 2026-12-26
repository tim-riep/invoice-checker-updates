package sig

import (
	"bytes"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/beevik/etree"
	dsig "github.com/russellhaering/goxmldsig"

	"github.com/tim-riep/invoice-checker-updates/internal/model"
	"github.com/tim-riep/invoice-checker-updates/internal/release"
	"github.com/tim-riep/invoice-checker-updates/internal/xsd"
)

const (
	envelopedTransform = "http://www.w3.org/2000/09/xmldsig#enveloped-signature"
	exclusiveC14N      = "http://www.w3.org/2001/10/xml-exc-c14n#"
	sha256Digest       = "http://www.w3.org/2001/04/xmlenc#sha256"

	// clockSkew is how far issued may be ahead of the clock.
	clockSkew = 10 * time.Minute
)

// Trust says what a release file is verified against: either Root, then the
// chain has to lead there, or the certificates of Store, then the signing
// certificate has to be one of them.
type Trust struct {
	Root  *x509.Certificate
	Store *Store
	Now   time.Time
}

// Verified is the content of a release file whose signature holds.
type Verified struct {
	Release  model.Release
	Signer   *x509.Certificate
	Warnings []string
	// Revoked is set if the signing certificate has been revoked since it
	// signed the file. Verify then returns an error as well.
	Revoked *RevokedError
}

// Verify checks signature, chain, revocation, schema and references of a
// release file and returns what was signed, never what merely stands in the
// file.
//
// The chain has to be valid at the time of issue, not now: a release without
// a successor outlives its signing certificate. Only revocation ends that. A
// revoked certificate is refused whatever the time of issue says, since who
// has the key can write any.
func Verify(doc []byte, trust Trust) (*Verified, error) {
	root, err := parse(doc)
	if err != nil {
		return nil, err
	}
	signature, err := onlySignature(root)
	if err != nil {
		return nil, err
	}
	certs, err := keyInfo(signature)
	if err != nil {
		return nil, err
	}
	if err := toDER(signature); err != nil {
		return nil, err
	}
	// Taken from the unverified document, to be compared with the verified.
	claimed := root.SelectAttrValue("issued", "")
	issued, err := time.Parse(model.TimeLayout, claimed)
	if err != nil {
		return nil, fmt.Errorf("issued: %w", err)
	}
	if issued.After(trust.Now.Add(clockSkew)) {
		return nil, fmt.Errorf("issued in the future: %s", claimed)
	}
	chain, err := trust.chain(certs, issued)
	if err != nil {
		return nil, err
	}

	ctx := dsig.NewDefaultValidationContext(&dsig.MemoryX509CertificateStore{Roots: []*x509.Certificate{chain[0]}})
	ctx.Clock = dsig.NewFakeClockAt(issued)
	signed, err := ctx.Validate(root)
	if err != nil {
		return nil, fmt.Errorf("signature: %w", err)
	}

	out := etree.NewDocument()
	out.SetRoot(signed)
	content, err := out.WriteToBytes()
	if err != nil {
		return nil, err
	}
	if err := xsd.Release(content); err != nil {
		return nil, err
	}
	r, err := model.ParseRelease(content)
	if err != nil {
		return nil, err
	}
	if r.Issued != claimed {
		return nil, errors.New("issued is not the signed one")
	}
	if err := release.Validate(r); err != nil {
		return nil, err
	}
	v := &Verified{Release: r, Signer: chain[0]}
	var crls []*x509.RevocationList
	if trust.Store != nil {
		crls = trust.Store.CRLs
	}
	v.Warnings, err = checkRevocation(chain, crls, trust.Now)
	if errors.As(err, &v.Revoked) {
		return v, err
	}
	return v, err
}

// parse reads the document and refuses what a release never has: a DTD,
// comments, processing instructions, double attributes and a foreign root.
func parse(doc []byte) (*etree.Element, error) {
	d := etree.NewDocument()
	d.ReadSettings.ValidateInput = true
	d.ReadSettings.PreserveDuplicateAttrs = true // for plain to refuse them
	if err := d.ReadFromBytes(bytes.TrimSpace(doc)); err != nil {
		return nil, err
	}
	root := d.Root()
	if root == nil || root.Tag != "updates" || root.NamespaceURI() != model.Namespace {
		return nil, errors.New("not a release file: wrong root element")
	}
	return root, plain(&d.Element)
}

func plain(e *etree.Element) error {
	seen := map[string]bool{}
	for _, a := range e.Attr {
		if seen[a.FullKey()] {
			return fmt.Errorf("attribute %s occurs twice", a.FullKey())
		}
		seen[a.FullKey()] = true
	}
	for _, t := range e.Child {
		switch t := t.(type) {
		case *etree.Element:
			if err := plain(t); err != nil {
				return err
			}
		case *etree.Comment, *etree.Directive:
			return errors.New("comments and declarations are not allowed")
		case *etree.ProcInst:
			if t.Target != "xml" {
				return errors.New("processing instructions are not allowed")
			}
		}
	}
	return nil
}

// onlySignature returns the one signature, a child of the root that covers
// all of it with the expected algorithms.
func onlySignature(root *etree.Element) (*etree.Element, error) {
	var found []*etree.Element
	var walk func(*etree.Element)
	walk = func(e *etree.Element) {
		if e.Tag == "Signature" && e.NamespaceURI() == dsig.Namespace {
			found = append(found, e)
		}
		for _, c := range e.ChildElements() {
			walk(c)
		}
	}
	walk(root)
	if len(found) != 1 {
		return nil, fmt.Errorf("expected exactly one signature, found %d", len(found))
	}
	s := found[0]
	if s.Parent() != root {
		return nil, errors.New("the signature is not a child of the root element")
	}
	info, err := child(s, "SignedInfo")
	if err != nil {
		return nil, err
	}
	ref, err := child(info, "Reference")
	if err != nil {
		return nil, err
	}
	if uri := ref.SelectAttr("URI"); uri == nil || uri.Value != "" {
		return nil, errors.New("the signature does not cover the whole document")
	}
	transforms, err := child(ref, "Transforms")
	if err != nil {
		return nil, err
	}
	var used []string
	for _, t := range transforms.ChildElements() {
		if len(t.ChildElements()) > 0 {
			return nil, errors.New("a transform has parameters")
		}
		used = append(used, t.SelectAttrValue("Algorithm", ""))
	}
	if !slices.Equal(used, []string{envelopedTransform, exclusiveC14N}) {
		return nil, fmt.Errorf("unexpected transforms %q", used)
	}
	for _, want := range []struct {
		parent          *etree.Element
		name, algorithm string
	}{
		{info, "CanonicalizationMethod", exclusiveC14N},
		{info, "SignatureMethod", dsig.ECDSASHA256SignatureMethod},
		{ref, "DigestMethod", sha256Digest},
	} {
		e, err := child(want.parent, want.name)
		if err != nil {
			return nil, err
		}
		if a := e.SelectAttrValue("Algorithm", ""); a != want.algorithm {
			return nil, fmt.Errorf("unexpected %s %q", want.name, a)
		}
	}
	return s, nil
}

// child returns the only child with a name in the namespace of signatures.
func child(e *etree.Element, name string) (*etree.Element, error) {
	var found *etree.Element
	for _, c := range e.ChildElements() {
		if c.Tag != name || c.NamespaceURI() != dsig.Namespace {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("more than one %s", name)
		}
		found = c
	}
	if found == nil {
		return nil, fmt.Errorf("no %s", name)
	}
	return found, nil
}

func keyInfo(signature *etree.Element) ([]*x509.Certificate, error) {
	info, err := child(signature, "KeyInfo")
	if err != nil {
		return nil, err
	}
	data, err := child(info, "X509Data")
	if err != nil {
		return nil, err
	}
	var out []*x509.Certificate
	for _, e := range data.ChildElements() {
		if e.Tag != "X509Certificate" {
			return nil, fmt.Errorf("unexpected %s in KeyInfo", e.Tag)
		}
		der, err := decode(e.Text())
		if err != nil {
			return nil, err
		}
		c, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, errors.New("no certificate in KeyInfo")
	}
	return out, nil
}

// chain returns the confirmed certificates from the signing certificate up,
// as valid at a time.
func (t Trust) chain(certs []*x509.Certificate, at time.Time) ([]*x509.Certificate, error) {
	leaf := certs[0]
	if err := signer(leaf); err != nil {
		return nil, err
	}
	if t.Root == nil {
		return t.known(leaf, at)
	}
	roots, between := x509.NewCertPool(), x509.NewCertPool()
	roots.AddCert(t.Root)
	for _, c := range certs[1:] {
		between.AddCert(c)
	}
	chains, err := leaf.Verify(x509.VerifyOptions{
		Roots: roots, Intermediates: between, CurrentTime: at,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
	})
	if err != nil {
		return nil, fmt.Errorf("certificate chain at the time of issue: %w", err)
	}
	return chains[0], nil
}

// known looks the signing certificate up in the store and adds its issuer if
// that is there too.
func (t Trust) known(leaf *x509.Certificate, at time.Time) ([]*x509.Certificate, error) {
	if t.Store == nil || !slices.ContainsFunc(t.Store.Certificates, leaf.Equal) {
		return nil, fmt.Errorf("unknown signing certificate %s", Describe(leaf))
	}
	if at.Before(leaf.NotBefore) || at.After(leaf.NotAfter) {
		return nil, fmt.Errorf("signing certificate %s was not valid at the time of issue", Describe(leaf))
	}
	chain := []*x509.Certificate{leaf}
	for _, c := range t.Store.Certificates {
		if c.IsCA && leaf.CheckSignatureFrom(c) == nil {
			return append(chain, c), nil
		}
	}
	return chain, nil
}

// XML signatures hold an ECDSA signature as the two numbers r and s, 32 bytes
// each. crypto/x509, and with it goxmldsig, reads and writes ASN.1 DER instead.
// SignatureValue is not signed itself, so changing its form is safe.

const halfSize = 32

func toDER(signature *etree.Element) error {
	value, err := child(signature, "SignatureValue")
	if err != nil {
		return err
	}
	raw, err := decode(value.Text())
	if err != nil {
		return err
	}
	if len(raw) != 2*halfSize {
		return fmt.Errorf("SignatureValue has %d bytes, expected %d", len(raw), 2*halfSize)
	}
	der, err := asn1.Marshal(ecdsaSignature{new(big.Int).SetBytes(raw[:halfSize]), new(big.Int).SetBytes(raw[halfSize:])})
	if err != nil {
		return err
	}
	value.SetText(base64.StdEncoding.EncodeToString(der))
	return nil
}

func fromDER(signature *etree.Element) error {
	value, err := child(signature, "SignatureValue")
	if err != nil {
		return err
	}
	der, err := decode(value.Text())
	if err != nil {
		return err
	}
	var s ecdsaSignature
	if rest, err := asn1.Unmarshal(der, &s); err != nil || len(rest) > 0 {
		return errors.New("SignatureValue is not an ECDSA signature")
	}
	raw := bytes.Join([][]byte{s.R.FillBytes(make([]byte, halfSize)), s.S.FillBytes(make([]byte, halfSize))}, nil)
	value.SetText(base64.StdEncoding.EncodeToString(raw))
	return nil
}

type ecdsaSignature struct{ R, S *big.Int }

func decode(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(strings.Join(strings.Fields(s), ""))
}
