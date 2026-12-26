package sig

import (
	"crypto/x509"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tim-riep/invoice-checker-updates/internal/testkit"
)

type fixture struct {
	root, inter, leaf *testkit.Cert
	store             *Store
	signed            string
}

func setup(t *testing.T) *fixture {
	t.Helper()
	now := testkit.Now
	f := &fixture{}
	f.root = testkit.Issue(t, nil, "root", true, now.AddDate(-1, 0, 0), now.AddDate(9, 0, 0))
	f.inter = testkit.Issue(t, f.root, "intermediate", true, now.AddDate(-1, 0, 0), now.AddDate(2, 0, 0))
	f.leaf = testkit.Issue(t, f.inter, "signer", false, now.AddDate(0, -1, 0), now.AddDate(0, 2, 0))
	f.store = &Store{
		Certificates: []*x509.Certificate{f.leaf.Certificate, f.inter.Certificate},
		CRLs: []*x509.RevocationList{testkit.CRL(t, f.root, now.AddDate(0, 6, 0)),
			testkit.CRL(t, f.inter, now.AddDate(0, 3, 0))},
	}
	f.signed = string(f.sign(t, f.leaf, now))
	return f
}

func (f *fixture) sign(t *testing.T, leaf *testkit.Cert, at time.Time) []byte {
	t.Helper()
	s, err := NewSigner(leaf.Key, []*x509.Certificate{leaf.Certificate, f.inter.Certificate}, f.store, at)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := s.Sign(testkit.Release(1, 0, at).Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func (f *fixture) trusts(now time.Time) map[string]Trust {
	return map[string]Trust{
		"certs": {Store: f.store, Now: now},
		"root":  {Store: f.store, Root: f.root.Certificate, Now: now},
	}
}

func TestSignAndVerify(t *testing.T) {
	f := setup(t)
	for name, trust := range f.trusts(testkit.Now) {
		v, err := Verify([]byte(f.signed), trust)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(v.Warnings) > 0 {
			t.Errorf("%s: warnings %q", name, v.Warnings)
		}
		if got, want := string(v.Release.Bytes()), string(testkit.Release(1, 0, testkit.Now).Bytes()); got != want {
			t.Errorf("%s: got %s\nwant %s", name, got, want)
		}
	}
	if strings.Contains(f.signed, base64.StdEncoding.EncodeToString(f.root.Raw)) {
		t.Error("the root certificate is in the file")
	}
	if n := strings.Count(f.signed, "X509Certificate>"); n != 4 {
		t.Errorf("expected two certificates in KeyInfo, got %d tags", n)
	}
}

// XML signatures hold r and s, not ASN.1 DER.
func TestSignatureValueForm(t *testing.T) {
	f := setup(t)
	value := regexp.MustCompile(`SignatureValue>([^<]+)<`).FindStringSubmatch(f.signed)[1]
	raw, err := decode(value)
	if err != nil || len(raw) != 64 {
		t.Fatalf("%d bytes, %v", len(raw), err)
	}
	root, err := parse([]byte(f.signed))
	if err != nil {
		t.Fatal(err)
	}
	s, err := onlySignature(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := toDER(s); err != nil {
		t.Fatal(err)
	}
	der, _ := child(s, "SignatureValue")
	refuse(t, f, strings.Replace(f.signed, value, der.Text(), 1), "SignatureValue has")
}

func refuse(t *testing.T, f *fixture, doc, want string) {
	t.Helper()
	for name, trust := range f.trusts(testkit.Now) {
		v, err := Verify([]byte(doc), trust)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", name, err, want)
		}
		if v != nil {
			t.Errorf("%s: returned content", name)
		}
	}
}

func TestManipulated(t *testing.T) {
	f := setup(t)
	signature := regexp.MustCompile(`(?s)<ds:Signature .*</ds:Signature>`).FindString(f.signed)
	unsigned := strings.Replace(f.signed, signature, "", 1)
	if signature == "" {
		t.Fatal("no signature")
	}
	in := func(old, new string) string {
		if !strings.Contains(f.signed, old) {
			t.Fatalf("%q is not in the file", old)
		}
		return strings.Replace(f.signed, old, new, 1)
	}
	evil := strings.Replace(strings.TrimPrefix(unsigned, `<?xml version="1.0" encoding="UTF-8"?>`), "urn:a", "urn:evil", 1)
	inner := strings.TrimPrefix(f.signed, `<?xml version="1.0" encoding="UTF-8"?>`)

	for name, tt := range map[string]struct{ doc, want string }{
		"content":            {in("urn:a", "urn:b"), "could not be verified"},
		"number":             {in(`number="0"`, `number="9"`), "could not be verified"},
		"issued":             {in(`issued="2026-06-15T12:00:00Z"`, `issued="2026-06-15T11:00:00Z"`), "could not be verified"},
		"no signature":       {unsigned, "found 0"},
		"two signatures":     {in(signature, signature+signature), "found 2"},
		"hidden signature":   {in("<name>", "<name>"+signature), "found 2"},
		"moved signature":    {strings.Replace(unsigned, "<name>", "<name>"+signature, 1), "not a child of the root"},
		"wrapped as child":   {strings.Replace(evil, "</updates>", inner+"</updates>", 1), "not a child of the root"},
		"wrapped in object":  {strings.Replace(evil, "</updates>", strings.Replace(signature, "</ds:Signature>", "<ds:Object>"+unsignedBody(unsigned)+"</ds:Object></ds:Signature>", 1)+"</updates>", 1), "could not be verified"},
		"reference to an id": {in(`URI=""`, `URI="#x"`), "whole document"},
		"no uri":             {in(` URI=""`, ""), "whole document"},
		"weaker digest":      {in("xmlenc#sha256", "xmldsig#sha1"), "DigestMethod"},
		"other method":       {in("ecdsa-sha256", "hmac-sha256"), "SignatureMethod"},
		"extra transform":    {in("<ds:Transforms>", `<ds:Transforms><ds:Transform Algorithm="http://www.w3.org/TR/1999/REC-xslt-19991116"/>`), "transforms"},
		"two references":     {in("</ds:SignedInfo>", regexp.MustCompile(`(?s)<ds:Reference.*</ds:Reference>`).FindString(f.signed)+"</ds:SignedInfo>"), "more than one Reference"},
		"comment":            {in("urn:a", "urn:<!-- -->a"), "comments"},
		"dtd":                {in("<updates ", "<!DOCTYPE updates []><updates "), "declarations"},
		"double attribute":   {in(`number="0"`, `number="0" number="9"`), "twice"},
		"instruction":        {in("<name>", "<?x y?><name>"), "processing instructions"},
		"other root":         {strings.ReplaceAll(strings.Replace(f.signed, "<updates ", "<update ", 1), "</updates>", "</update>"), "wrong root"},
		"cut off":            {f.signed[:len(f.signed)/2], ""},
		"empty":              {"", "EOF"},
	} {
		t.Run(name, func(t *testing.T) { refuse(t, f, tt.doc, tt.want) })
	}
}

func unsignedBody(doc string) string {
	return strings.TrimPrefix(doc, `<?xml version="1.0" encoding="UTF-8"?>`)
}

func TestForeignCertificates(t *testing.T) {
	f, other := setup(t), setup(t)
	refuse(t, f, other.signed, "") // another root and another store

	// A certificate of the right CA that is not in certs/ passes with the
	// root only.
	stranger := testkit.Issue(t, f.inter, "stranger", false, testkit.Now.AddDate(0, -1, 0), testkit.Now.AddDate(0, 2, 0))
	g := *f
	g.store = &Store{Certificates: append([]*x509.Certificate{stranger.Certificate}, f.store.Certificates...), CRLs: f.store.CRLs}
	doc := g.sign(t, stranger, testkit.Now)
	if _, err := Verify(doc, f.trusts(testkit.Now)["certs"]); err == nil || !strings.Contains(err.Error(), "unknown signing certificate") {
		t.Errorf("got %v", err)
	}
	if _, err := Verify(doc, f.trusts(testkit.Now)["root"]); err != nil {
		t.Error(err)
	}
}

func TestWrongChain(t *testing.T) {
	f := setup(t)
	trust := f.trusts(testkit.Now)["root"]
	inter := base64.StdEncoding.EncodeToString(f.inter.Raw)
	element := regexp.MustCompile(`<ds:X509Certificate>` + regexp.QuoteMeta(inter) + `</ds:X509Certificate>`)
	if !element.MatchString(f.signed) {
		t.Fatal("no intermediate in the file")
	}
	foreign := setup(t).inter
	for name, doc := range map[string]string{
		"no intermediate":      element.ReplaceAllString(f.signed, ""),
		"foreign intermediate": strings.Replace(f.signed, inter, base64.StdEncoding.EncodeToString(foreign.Raw), 1),
	} {
		if _, err := Verify([]byte(doc), trust); err == nil || !strings.Contains(err.Error(), "chain") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// What counts is the time of issue: a file outlives its certificate, but a
// certificate cannot sign outside its own time.
func TestExpiredCertificate(t *testing.T) {
	f := setup(t)
	later := testkit.Now.AddDate(1, 0, 0)
	for name, trust := range f.trusts(later) {
		if _, err := Verify([]byte(f.signed), trust); err != nil {
			t.Errorf("%s: a file from the time of the certificate was refused: %v", name, err)
		}
	}
	chain := []*x509.Certificate{f.leaf.Certificate, f.inter.Certificate}
	if _, err := NewSigner(f.leaf.Key, chain, f.store, later); err == nil {
		t.Error("signed with an expired certificate")
	}
	// Issued after the end of the certificate, signed with the clock set back.
	s, err := NewSigner(f.leaf.Key, chain, f.store, testkit.Now)
	if err != nil {
		t.Fatal(err)
	}
	s.now = later
	if _, err := s.Sign(testkit.Release(1, 0, later).Bytes()); err == nil || !strings.Contains(err.Error(), "not valid at the time of issue") {
		t.Errorf("got %v", err)
	}
	if _, err := Verify([]byte(f.signed), f.trusts(testkit.Now.Add(-time.Hour))["root"]); err == nil {
		t.Error("a file from the future was accepted")
	}
}

func TestRevocation(t *testing.T) {
	f := setup(t)
	now := testkit.Now
	fresh, stale := now.AddDate(0, 3, 0), now.AddDate(0, 0, -1)
	rootCRL, interCRL := f.store.CRLs[0], f.store.CRLs[1]
	for name, tt := range map[string]struct {
		crls    []*x509.RevocationList
		revoked bool
		warning string
	}{
		"signer":               {[]*x509.RevocationList{rootCRL, testkit.CRL(t, f.inter, fresh, f.leaf)}, true, ""},
		"signer in stale list": {[]*x509.RevocationList{rootCRL, testkit.CRL(t, f.inter, stale, f.leaf)}, true, ""},
		"signer in older list": {[]*x509.RevocationList{rootCRL, testkit.CRL(t, f.inter, stale, f.leaf), interCRL}, true, ""},
		"intermediate":         {[]*x509.RevocationList{testkit.CRL(t, f.root, fresh, f.inter), interCRL}, true, ""},
		"no lists":             {nil, false, "no revocation list"},
		"stale lists":          {[]*x509.RevocationList{testkit.CRL(t, f.root, stale), testkit.CRL(t, f.inter, stale)}, false, "out of date"},
	} {
		f.store.CRLs = tt.crls
		for by, trust := range f.trusts(now) {
			v, err := Verify([]byte(f.signed), trust)
			var revoked *RevokedError
			if errors.As(err, &revoked) != tt.revoked || (err != nil && !tt.revoked) {
				t.Errorf("%s, %s: got %v", name, by, err)
			}
			if w := strings.Join(v.Warnings, ";"); !tt.revoked && !strings.Contains(w, tt.warning) {
				t.Errorf("%s, %s: warnings %q", name, by, w)
			}
		}
		_, err := NewSigner(f.leaf.Key, []*x509.Certificate{f.leaf.Certificate, f.inter.Certificate}, f.store, now)
		if (err != nil) != tt.revoked {
			t.Errorf("%s: signer: %v", name, err)
		}
	}

	// A list by somebody else says nothing.
	fake := testkit.Issue(t, nil, "intermediate", true, now.AddDate(-1, 0, 0), now.AddDate(1, 0, 0))
	f.store.CRLs = []*x509.RevocationList{rootCRL, interCRL, testkit.CRL(t, fake, fresh, f.leaf)}
	if _, err := Verify([]byte(f.signed), f.trusts(now)["root"]); err != nil {
		t.Error(err)
	}
}

func TestSignerRefuses(t *testing.T) {
	f := setup(t)
	now := testkit.Now
	ca := testkit.Issue(t, f.inter, "ca", true, now.AddDate(0, -1, 0), now.AddDate(0, 1, 0))
	c := func(certs ...*testkit.Cert) (out []*x509.Certificate) {
		for _, x := range certs {
			out = append(out, x.Certificate)
		}
		return out
	}
	for name, tt := range map[string]struct {
		key   *testkit.Cert
		chain []*x509.Certificate
	}{
		"other key":      {f.inter, c(f.leaf, f.inter)},
		"ca":             {ca, c(ca, f.inter)},
		"root in chain":  {f.leaf, c(f.leaf, f.inter, f.root)},
		"wrong order":    {f.leaf, c(f.leaf, f.leaf)},
		"no certificate": {f.leaf, nil},
	} {
		if _, err := NewSigner(tt.key.Key, tt.chain, f.store, now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := NewSigner(f.leaf.Key, c(f.leaf, f.inter), &Store{}, now); err == nil {
		t.Error("signed with a certificate that is not in certs/")
	}
}

func TestExpiryWarning(t *testing.T) {
	f := setup(t) // the signing certificate ends on 15 August
	chain := []*x509.Certificate{f.leaf.Certificate, f.inter.Certificate}
	for day, want := range map[int]int{14: 0, 15: 1, 16: 1} {
		now := time.Date(2026, 7, day, 12, 0, 0, 0, time.UTC)
		s, err := NewSigner(f.leaf.Key, chain, f.store, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(s.Warnings) != want {
			t.Errorf("%d July: %q", day, s.Warnings)
		}
		if got := f.store.Expiring(now); len(got) != want {
			t.Errorf("%d July: %q", day, got)
		}
	}
	// A successor ends the warning about the store.
	next := testkit.Issue(t, f.inter, "signer 2", false, testkit.Now, testkit.Now.AddDate(0, 3, 0))
	f.store.Certificates = append(f.store.Certificates, next.Certificate)
	if got := f.store.Expiring(time.Date(2026, 7, 20, 0, 0, 0, 0, time.UTC)); len(got) != 0 {
		t.Errorf("got %q", got)
	}
}
