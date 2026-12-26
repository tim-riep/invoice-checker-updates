package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tim-riep/invoice-checker-updates/internal/model"
	"github.com/tim-riep/invoice-checker-updates/internal/pki"
	"github.com/tim-riep/invoice-checker-updates/internal/testkit"
)

// TestReleaseRoundTrip runs the commands of the release workflow on the real
// checks of the repository, with a CA made for the test: first release, no
// change, and a new check.
func TestReleaseRoundTrip(t *testing.T) {
	work := t.TempDir()
	path := func(parts ...string) string { return filepath.Join(append([]string{work}, parts...)...) }

	now := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	ca := &pki.PKI{Dir: path("pki"), Now: now, Passphrase: func(string, bool) ([]byte, error) {
		return []byte("only for this test"), nil
	}}
	must(t, ca.Open())
	must(t, ca.Root())
	must(t, ca.Intermediate("intermediate"))
	must(t, ca.Signer("signer", "intermediate"))
	for from, to := range map[string]string{
		"signer.crt": "signer.crt", "intermediate.crt": "intermediate.crt",
		"root.crl": "crl/root.crl", "intermediate.crl": "crl/intermediate.crl",
	} {
		copyFile(t, path("pki", from), path("certs", to))
	}
	key, err := ca.Key("signer")
	must(t, err)
	chain, err := os.ReadFile(path("pki", "signer.chain.pem"))
	must(t, err)
	must(t, os.CopyFS(path("checks"), os.DirFS("../../checks")))
	copyFile(t, "../../syntaxes.xml", path("syntaxes.xml"))
	copyFile(t, "../../applications.xml", path("applications.xml"))
	copyFile(t, "../../countries.xml", path("countries.xml"))

	var warnings bytes.Buffer
	env := map[string]string{"SIGNING_KEY": string(key), "SIGNING_CERT_CHAIN": string(chain)}
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		app := &App{Now: func() time.Time { return now }, Getenv: func(k string) string { return env[k] }, Out: &out, Err: &warnings}
		err := app.Run(context.Background(), append(args,
			"--checks", path("checks"), "--applications", path("applications.xml"), "--syntaxes", path("syntaxes.xml"), "--countries", path("countries.xml"), "--certs", path("certs"), "--releases", path("releases")))
		return out.String(), err
	}
	expect := func(want string, args ...string) {
		t.Helper()
		out, err := run(args...)
		if err != nil {
			t.Fatalf("%s: %v", args[0], err)
		}
		if !strings.Contains(out, want) {
			t.Errorf("%s: got %q, want %q", args[0], out, want)
		}
	}

	expect("| 1.0 |", "plan")
	expect("| 1.0 |", "build", "--commit", testkit.Commit, "--out", path("out1"))
	expect("| 1.0 |", "build", "--commit", testkit.Commit, "--out", path("again"))
	first, err := os.ReadFile(path("out1", "v1.0", model.AssetName))
	must(t, err)
	if again, _ := os.ReadFile(path("again", "v1.0", model.AssetName)); !bytes.Equal(first, again) {
		t.Error("two builds differ")
	}
	expect("v1.0 signed and verified", "sign", "--in", path("out1"), "--out", path("signed1"))
	asset := path("signed1", "v1.0", model.AssetName)
	expect("v1.0 is valid", "verify", asset)
	expect("v1.0 is valid", "verify", asset, "--root", path("pki", "root.crt"))
	if _, err := run("verify", path("out1", "v1.0", model.AssetName)); err == nil {
		t.Error("an unsigned file was accepted")
	}
	if warnings.Len() > 0 {
		t.Errorf("warnings: %s", &warnings)
	}

	// Published, nothing changes, even long after the certificate has ended.
	copyFile(t, asset, path("releases", "v1.0.xml"))
	now = now.AddDate(1, 0, 0)
	expect("compared with 1 published releases", "validate")
	expect("no release", "plan")

	// A changed hash of a published version.
	now = now.AddDate(-1, 0, 5)
	file := path("checks", "xrechnung", "check.xml")
	original, err := os.ReadFile(file)
	must(t, err)
	must(t, os.WriteFile(file, bytes.Replace(original, []byte(`<archive sha256="`), []byte(`<archive sha256="0`), 1), 0o644))
	if _, err := run("validate"); err == nil {
		t.Error("a hash with 65 digits was accepted")
	}
	i := bytes.Index(original, []byte(`<archive sha256="`)) + len(`<archive sha256="`)
	changed := bytes.Clone(original)
	if changed[i] == '0' {
		changed[i] = '1'
	} else {
		changed[i] = '0'
	}
	must(t, os.WriteFile(file, changed, 0o644))
	if _, err := run("validate"); err == nil || !strings.Contains(err.Error(), "published in v1.0") {
		t.Errorf("a changed hash was accepted: %v", err)
	}
	must(t, os.WriteFile(file, original, 0o644))

	// A new check: a new major and a last word for the old one.
	extra := `<check xmlns="` + model.Namespace + `" id="extra" application="invoice" minEngine="1.0"><name>E</name><description>E</description>
<identifier type="CIUS">urn:extra</identifier><version id="1" published="2027-01-01" validFrom="2027-01-01" status="active">
<requires check="en16931" version="1.3.17"/><artifact type="xslt" syntax="cii" order="1"><download sha256="` + strings.Repeat("a", 64) + `">
<url>https://example.com/a.xslt</url></download></artifact><license url="https://example.com/l"/></version></check>`
	must(t, os.MkdirAll(path("checks", "extra"), 0o755))
	must(t, os.WriteFile(path("checks", "extra", "check.xml"), []byte(extra), 0o644))
	expect("| 1.1 | 2027-03-15 |", "build", "--commit", testkit.Commit, "--out", path("out2"))
	expect("v2.0 signed", "sign", "--in", path("out2"), "--out", path("signed2"))
	expect("v1.1 is valid", "verify", path("signed2", "v1.1", model.AssetName))

	// A release under the name of another.
	copyFile(t, asset, path("releases", "v1.1.xml"))
	if _, err := run("plan"); err == nil {
		t.Error("v1.0 was accepted as v1.1")
	}
}

func TestCertsHoldNoKeys(t *testing.T) {
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "signer.pem"), []byte("-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"), 0o600))
	app := &App{Now: time.Now, Getenv: os.Getenv, Out: io.Discard, Err: io.Discard}
	if err := app.Run(context.Background(), []string{"validate", "--checks", "../../checks", "--applications", "../../applications.xml", "--syntaxes", "../../syntaxes.xml", "--countries", "../../countries.xml", "--certs", dir}); err == nil {
		t.Error("a private key in certs/ was accepted")
	}
}

func TestUsage(t *testing.T) {
	app := &App{Now: time.Now, Getenv: os.Getenv, Out: io.Discard, Err: io.Discard}
	for _, args := range [][]string{nil, {"x"}, {"verify"}, {"plan", "x"}, {"plan", "--x"}, {"build"}} {
		if app.Run(context.Background(), args) == nil {
			t.Errorf("%q: accepted", args)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	must(t, err)
	must(t, os.MkdirAll(filepath.Dir(to), 0o755))
	must(t, os.WriteFile(to, data, 0o644))
}
