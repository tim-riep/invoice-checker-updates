package sig

import (
	"crypto"
	"crypto/x509"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/beevik/etree"
	dsig "github.com/russellhaering/goxmldsig"

	"github.com/tim-riep/invoice-checker-updates/internal/model"
	"github.com/tim-riep/invoice-checker-updates/internal/release"
)

// Signer signs release files.
type Signer struct {
	key   crypto.Signer
	chain []*x509.Certificate
	store *Store
	now   time.Time
	// Warnings are what should be looked at, but does not prevent signing.
	Warnings []string
}

// NewSigner checks key and chain, which starts with the signing certificate
// and goes on with its intermediates, without the root. The signing
// certificate has to be in the store: others verify with what is published
// there.
func NewSigner(key crypto.Signer, chain []*x509.Certificate, store *Store, now time.Time) (*Signer, error) {
	if len(chain) == 0 {
		return nil, errors.New("no signing certificate")
	}
	leaf := chain[0]
	if err := signer(leaf); err != nil {
		return nil, err
	}
	if pub, ok := key.Public().(interface{ Equal(crypto.PublicKey) bool }); !ok || !pub.Equal(leaf.PublicKey) {
		return nil, errors.New("the key does not belong to the signing certificate")
	}
	s := &Signer{key: key, chain: chain, store: store, now: now}
	for i, c := range chain {
		if now.Before(c.NotBefore) || now.After(c.NotAfter) {
			return nil, fmt.Errorf("certificate %s is valid from %s to %s only", Describe(c), day(c.NotBefore), day(c.NotAfter))
		}
		if !release.AddMonths(now, WarnMonths).Before(c.NotAfter) {
			s.Warnings = append(s.Warnings, fmt.Sprintf("certificate %s ends on %s", Describe(c), day(c.NotAfter)))
		}
		if c.IsCA && c.CheckSignatureFrom(c) == nil {
			return nil, errors.New("the chain must not hold the root certificate")
		}
		if i > 0 {
			if err := chain[i-1].CheckSignatureFrom(c); err != nil {
				return nil, fmt.Errorf("certificate %s was not issued by %s: %w", Describe(chain[i-1]), Describe(c), err)
			}
		}
	}
	if !slices.ContainsFunc(store.Certificates, leaf.Equal) {
		return nil, fmt.Errorf("signing certificate %s is not in certs/, nobody could verify the release", Describe(leaf))
	}
	warnings, err := checkRevocation(chain, store.CRLs, now)
	s.Warnings = append(s.Warnings, warnings...)
	return s, err
}

// Sign signs a release file and verifies the result.
func (s *Signer) Sign(doc []byte) ([]byte, error) {
	root, err := parse(doc)
	if err != nil {
		return nil, err
	}
	ders := make([][]byte, len(s.chain))
	for i, c := range s.chain {
		ders[i] = c.Raw
	}
	ctx, err := dsig.NewSigningContext(s.key, ders)
	if err != nil {
		return nil, err
	}
	ctx.Canonicalizer = dsig.MakeC14N10ExclusiveCanonicalizerWithPrefixList("")
	if err := ctx.SetSignatureMethod(dsig.ECDSASHA256SignatureMethod); err != nil {
		return nil, err
	}
	signature, err := ctx.ConstructSignature(root, true)
	if err != nil {
		return nil, err
	}
	if err := fromDER(signature); err != nil {
		return nil, err
	}
	root.AddChild(signature)
	out := etree.NewDocument()
	out.CreateProcInst("xml", `version="1.0" encoding="UTF-8"`)
	out.SetRoot(root)
	signed, err := out.WriteToBytes()
	if err != nil {
		return nil, err
	}

	before, err := model.ParseRelease(doc)
	if err != nil {
		return nil, err
	}
	v, err := Verify(signed, Trust{Store: s.store, Now: s.now})
	if err != nil {
		return nil, fmt.Errorf("the new signature does not verify: %w", err)
	}
	if string(v.Release.Bytes()) != string(before.Bytes()) {
		return nil, errors.New("the signed content is not the content to sign")
	}
	return signed, nil
}
