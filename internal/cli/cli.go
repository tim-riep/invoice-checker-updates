// Package cli is the command line of updates.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tim-riep/invoice-checker-updates/internal/catalog"
	"github.com/tim-riep/invoice-checker-updates/internal/fetch"
	"github.com/tim-riep/invoice-checker-updates/internal/github"
	"github.com/tim-riep/invoice-checker-updates/internal/model"
	"github.com/tim-riep/invoice-checker-updates/internal/release"
	"github.com/tim-riep/invoice-checker-updates/internal/rules"
	"github.com/tim-riep/invoice-checker-updates/internal/sig"
	"github.com/tim-riep/invoice-checker-updates/internal/xsd"
)

const usage = `Usage: updates <command> [flags]

  validate       check schema, definitions, references, dates, links and
                 that published versions are unchanged
  fetch-check    download all artifacts and licences and compare the hashes
  hash <url>     print hashes as XML for a new version [--file <path in archive>]...
  plan           show which releases would be made, and why
  build          write the unsigned release files to --out
  sign           sign the files of --in and write them to --out; the key is in
                 SIGNING_KEY, the chain without the root in SIGNING_CERT_CHAIN
  verify <file>  verify a release file against --certs, or against --root

  pull           download the published releases from GitHub to --releases
  publish        publish the signed files of --in on GitHub
  expiry         fail if a certificate or revocation list ends within a month

Flags:
  --checks checks      directory of the checks
  --applications applications.xml
                       definitions of the applications
  --syntaxes syntaxes.xml
                       definitions of the syntaxes
  --countries countries.xml
                       what is checked in a country
  --certs certs        directory of certificates and crl/
  --releases releases  directory of the published releases, see pull
  --in, --out          directories of release files
  --commit <hash>      commit the releases are built from
  --resign             release every maintained major again
  --root <file>        root certificate for verify
  --repo owner/name    repository on GitHub; the token is in GITHUB_TOKEN
`

const tagsFile = "tags.txt"

// App runs commands. Everything it takes from outside is a field.
type App struct {
	Now    func() time.Time
	Getenv func(string) string
	Out    io.Writer
	Err    io.Writer
	Fetch  *fetch.Fetcher
	GitHub func(repo, token string) *github.Client
}

type options struct {
	checks, applications, syntaxes, countries, certs, releases, in, out, commit, root, repo string

	resign bool
	files  []string
}

// Run runs one command.
func (a *App) Run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(a.Err, usage)
		return errors.New("no command")
	}
	var o options
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.checks, "checks", "checks", "")
	fs.StringVar(&o.applications, "applications", "applications.xml", "")
	fs.StringVar(&o.syntaxes, "syntaxes", "syntaxes.xml", "")
	fs.StringVar(&o.countries, "countries", "countries.xml", "")
	fs.StringVar(&o.certs, "certs", "certs", "")
	fs.StringVar(&o.releases, "releases", "releases", "")
	fs.StringVar(&o.in, "in", "", "")
	fs.StringVar(&o.out, "out", "", "")
	fs.StringVar(&o.commit, "commit", "", "")
	fs.StringVar(&o.root, "root", "", "")
	fs.StringVar(&o.repo, "repo", "", "")
	fs.BoolVar(&o.resign, "resign", false, "")
	fs.Func("file", "", func(s string) error { o.files = append(o.files, s); return nil })

	// Flags may stand before and after the one argument of hash and verify.
	var positional []string
	for rest := args[1:]; ; {
		if err := fs.Parse(rest); err != nil {
			fmt.Fprint(a.Err, usage)
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		positional, rest = append(positional, fs.Arg(0)), fs.Args()[1:]
	}
	commands := map[string]struct {
		run func(context.Context, options, string) error
		arg bool
	}{
		"validate":    {a.validate, false},
		"fetch-check": {a.fetchCheck, false},
		"hash":        {a.hash, true},
		"plan":        {a.plan, false},
		"build":       {a.build, false},
		"sign":        {a.sign, false},
		"verify":      {a.verify, true},
		"pull":        {a.pull, false},
		"publish":     {a.publish, false},
		"expiry":      {a.expiry, false},
	}
	cmd, ok := commands[args[0]]
	want := 0
	if cmd.arg {
		want = 1
	}
	if !ok || len(positional) != want {
		fmt.Fprint(a.Err, usage)
		return fmt.Errorf("unknown command or wrong number of arguments: %s", strings.Join(args, " "))
	}
	arg := ""
	if cmd.arg {
		arg = positional[0]
	}
	return cmd.run(ctx, o, arg)
}

// repository reads the definitions and checks.
func repository(o options) (in release.Input, err error) {
	if in.Applications, err = catalog.LoadApplications(o.applications); err != nil {
		return in, err
	}
	if in.Syntaxes, err = catalog.LoadSyntaxes(o.syntaxes); err != nil {
		return in, err
	}
	if in.Countries, err = catalog.LoadCountries(o.countries); err != nil {
		return in, err
	}
	in.Checks, err = catalog.Load(o.checks)
	return in, err
}

// load reads the repository and the published releases and validates both.
func (a *App) load(o options) (release.Input, error) {
	in, err := repository(o)
	if err != nil {
		return in, err
	}
	if in.Published, in.Tags, err = a.published(o); err != nil {
		return in, err
	}
	var old []model.Release
	for _, p := range in.Published {
		old = append(old, p.Release)
	}
	return in, rules.Validate(in.Applications, in.Syntaxes, in.Countries, in.Checks, old)
}

// published reads and verifies the releases that pull has written. Without
// the directory there are none.
func (a *App) published(o options) (out []release.Published, tags []string, err error) {
	entries, err := os.ReadDir(o.releases)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	store, err := sig.LoadStore(o.certs)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		path := filepath.Join(o.releases, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, err
		}
		if e.Name() == tagsFile {
			tags = strings.Fields(string(data))
			continue
		}
		v, err := sig.Verify(data, sig.Trust{Store: store, Now: a.Now()})
		var revoked *sig.RevokedError
		if err != nil && !errors.As(err, &revoked) {
			return nil, nil, fmt.Errorf("%s: %w", path, err)
		}
		a.warn(v.Warnings)
		if e.Name() != v.Release.Tag()+".xml" {
			return nil, nil, fmt.Errorf("%s holds release %s", path, v.Release.Tag())
		}
		out = append(out, release.Published{Release: v.Release, Revoked: revoked != nil})
	}
	return out, tags, nil
}

func (a *App) warn(warnings []string) {
	for _, w := range warnings {
		fmt.Fprintln(a.Err, "warning:", w)
	}
}

func (a *App) validate(_ context.Context, o options, _ string) error {
	if _, err := sig.LoadStore(o.certs); err != nil {
		return err
	}
	in, err := a.load(o)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "%d applications, %d syntaxes, %d countries and %d checks are valid, compared with %d published releases\n",
		len(in.Applications), len(in.Syntaxes), len(in.Countries), len(in.Checks), len(in.Published))
	return nil
}

func (a *App) fetchCheck(ctx context.Context, o options, _ string) error {
	in, err := repository(o)
	if err != nil {
		return err
	}
	if err := rules.Validate(in.Applications, in.Syntaxes, in.Countries, in.Checks, nil); err != nil {
		return err
	}
	return a.Fetch.Check(ctx, in.Syntaxes, in.Checks, a.Out)
}

func (a *App) hash(ctx context.Context, o options, url string) error {
	artifact, err := a.Fetch.Describe(ctx, url, o.files)
	if err != nil {
		return err
	}
	_, err = a.Out.Write(artifact.Fragment())
	return err
}

func (a *App) planned(o options) ([]release.Planned, error) {
	in, err := a.load(o)
	if err != nil {
		return nil, err
	}
	in.Now, in.Commit, in.Resign = a.Now(), o.commit, o.resign
	return release.Plan(in)
}

func (a *App) plan(_ context.Context, o options, _ string) error {
	plan, err := a.planned(o)
	if err != nil {
		return err
	}
	a.show(plan)
	return nil
}

// show writes a plan as Markdown, for people and the summary of a job.
func (a *App) show(plan []release.Planned) {
	if len(plan) == 0 {
		fmt.Fprintln(a.Out, "Nothing has changed, no release.")
		return
	}
	if plan[0].Number == 0 {
		fmt.Fprintf(a.Out, "**New major %d.** Every platform has to confirm it.\n\n", plan[0].Major)
	}
	fmt.Fprintln(a.Out, "| Release | Supported until | Why |\n| --- | --- | --- |")
	for _, p := range plan {
		reasons := strings.ReplaceAll(strings.Join(p.Reasons, "; "), "|", `\|`)
		fmt.Fprintf(a.Out, "| %d.%d | %s | %s |\n", p.Major, p.Number, p.SupportedUntil, reasons)
	}
}

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

func (a *App) build(_ context.Context, o options, _ string) error {
	if o.out == "" || !commitPattern.MatchString(o.commit) {
		return errors.New("build needs --out and --commit with a full commit hash")
	}
	plan, err := a.planned(o)
	if err != nil {
		return err
	}
	if err := newDir(o.out); err != nil {
		return err
	}
	for _, p := range plan {
		doc := p.Bytes()
		if err := xsd.Release(doc); err != nil {
			return fmt.Errorf("%s: %w", p.Tag(), err)
		}
		if err := write(o.out, p.Tag(), doc); err != nil {
			return err
		}
	}
	a.show(plan)
	return nil
}

func (a *App) sign(_ context.Context, o options, _ string) error {
	if o.in == "" || o.out == "" {
		return errors.New("sign needs --in and --out")
	}
	key, err := sig.ParseKey([]byte(a.Getenv("SIGNING_KEY")))
	if err != nil {
		return fmt.Errorf("SIGNING_KEY: %w", err)
	}
	chain, err := sig.ParseCertificates([]byte(a.Getenv("SIGNING_CERT_CHAIN")))
	if err != nil {
		return fmt.Errorf("SIGNING_CERT_CHAIN: %w", err)
	}
	store, err := sig.LoadStore(o.certs)
	if err != nil {
		return err
	}
	signer, err := sig.NewSigner(key, chain, store, a.Now())
	if err != nil {
		return err
	}
	a.warn(signer.Warnings)
	files, err := read(o.in)
	if err != nil {
		return err
	}
	if err := newDir(o.out); err != nil {
		return err
	}
	for _, f := range files {
		if err := xsd.Release(f.Data); err != nil {
			return fmt.Errorf("%s: %w", f.Release.Tag(), err)
		}
		signed, err := signer.Sign(f.Data)
		if err != nil {
			return fmt.Errorf("%s: %w", f.Release.Tag(), err)
		}
		if err := write(o.out, f.Release.Tag(), signed); err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "%s signed and verified\n", f.Release.Tag())
	}
	return nil
}

func (a *App) verify(_ context.Context, o options, path string) error {
	store, err := sig.LoadStore(o.certs)
	if err != nil {
		return err
	}
	trust := sig.Trust{Store: store, Now: a.Now()}
	if o.root != "" {
		data, err := os.ReadFile(o.root)
		if err != nil {
			return err
		}
		certs, err := sig.ParseCertificates(data)
		if err != nil {
			return fmt.Errorf("%s: %w", o.root, err)
		}
		if len(certs) != 1 || !certs[0].IsCA {
			return fmt.Errorf("%s: expected one root certificate", o.root)
		}
		trust.Root = certs[0]
	}
	doc, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	v, err := sig.Verify(doc, trust)
	if err != nil {
		return err
	}
	a.warn(v.Warnings)
	fmt.Fprintf(a.Out, "%s is valid, issued %s, signed by %s\n", v.Release.Tag(), v.Release.Issued, sig.Describe(v.Signer))
	return nil
}

// pull writes the latest release of every major and its .0, and the names of
// all tags. Verification comes with the use of the files.
func (a *App) pull(ctx context.Context, o options, _ string) error {
	gh, err := a.repo(o)
	if err != nil {
		return err
	}
	all, err := gh.Releases(ctx)
	if err != nil {
		return err
	}
	tags, err := gh.Tags(ctx)
	if err != nil {
		return err
	}
	latest := map[int]int{}
	for _, r := range all {
		if major, number, ok := model.ParseTag(r.Tag); ok && !r.Draft {
			latest[major] = max(latest[major], number)
		}
	}
	if err := newDir(o.releases); err != nil {
		return err
	}
	for _, r := range all {
		major, number, ok := model.ParseTag(r.Tag)
		if !ok || r.Draft || (number != 0 && number != latest[major]) {
			continue
		}
		data, err := gh.Asset(ctx, r)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(o.releases, r.Tag+".xml"), data, 0o644); err != nil {
			return err
		}
		fmt.Fprintln(a.Out, r.Tag)
	}
	return os.WriteFile(filepath.Join(o.releases, tagsFile), []byte(strings.Join(tags, "\n")+"\n"), 0o644)
}

func (a *App) publish(ctx context.Context, o options, _ string) error {
	gh, err := a.repo(o)
	if err != nil {
		return err
	}
	if o.in == "" {
		return errors.New("publish needs --in")
	}
	store, err := sig.LoadStore(o.certs)
	if err != nil {
		return err
	}
	files, err := read(o.in)
	if err != nil {
		return err
	}
	for i, f := range files {
		v, err := sig.Verify(f.Data, sig.Trust{Store: store, Now: a.Now()})
		if err != nil {
			return fmt.Errorf("%s: %w", f.Release.Tag(), err)
		}
		files[i].Release = v.Release
	}
	return gh.Publish(ctx, files, a.Out)
}

func (a *App) repo(o options) (*github.Client, error) {
	if strings.Count(o.repo, "/") != 1 {
		return nil, errors.New("--repo owner/name is needed")
	}
	return a.GitHub(o.repo, a.Getenv("GITHUB_TOKEN")), nil
}

func (a *App) expiry(_ context.Context, o options, _ string) error {
	store, err := sig.LoadStore(o.certs)
	if err != nil {
		return err
	}
	if messages := store.Expiring(a.Now()); len(messages) > 0 {
		return errors.New(strings.Join(messages, "\n"))
	}
	fmt.Fprintln(a.Out, "no certificate or revocation list ends within a month")
	return nil
}

// Release files lie in <dir>/<tag>/invoice-checker-updates.xml, so that each
// has the name of the asset.

func newDir(dir string) error {
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s is not empty", dir)
	}
	return os.MkdirAll(dir, 0o755)
}

func write(dir, tag string, data []byte) error {
	if err := os.Mkdir(filepath.Join(dir, tag), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, tag, model.AssetName), data, 0o644)
}

// read returns the release files of a directory, the highest major first.
func read(dir string) ([]github.Signed, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []github.Signed
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name(), model.AssetName))
		if err != nil {
			return nil, err
		}
		r, err := model.ParseRelease(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		if r.Tag() != e.Name() {
			return nil, fmt.Errorf("%s holds release %s", e.Name(), r.Tag())
		}
		out = append(out, github.Signed{Release: r, Data: data})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: no release files", dir)
	}
	slices.SortFunc(out, func(a, b github.Signed) int { return b.Release.Major - a.Release.Major })
	return out, nil
}
