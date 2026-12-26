// Package rules checks what the schema cannot: references, dates, links and
// that published versions stay as they are.
package rules

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/tim-riep/invoice-checker-updates/internal/model"
)

// Validate checks the checks of the repository against each other and against
// the published releases, and that every application, syntax and check in use is
// defined.
func Validate(applications []model.Application, syntaxes []model.Syntax, countries []model.Country, checks []model.Check, published []model.Release) error {
	errs := validateApplications(applications, syntaxes, checks)
	errs = append(errs, validateSyntaxes(syntaxes)...)
	errs = append(errs, validateCountries(applications, countries, checks)...)
	seen := map[string]bool{}
	for _, c := range checks {
		if seen[c.ID] {
			errs = append(errs, fmt.Errorf("%s: check exists twice", c.ID))
		}
		seen[c.ID] = true
		errs = append(errs, validateCheck(c)...)
		errs = append(errs, undefined(syntaxes, c)...)
	}
	errs = append(errs, references(checks)...)
	errs = append(errs, cycles(checks)...)
	for _, r := range published {
		for _, old := range r.Applications {
			if model.FindApplication(applications, old.ID) == nil {
				errs = append(errs, fmt.Errorf("application %s: published in %s, must not be deleted", old.ID, r.Tag()))
			}
		}
		errs = append(errs, unchangedSyntaxes(syntaxes, r)...)
		errs = append(errs, unchanged(checks, r)...)
	}
	return errors.Join(errs...)
}

// validateApplications also checks that syntaxes, checks and what they require
// stay within one application.
func validateApplications(applications []model.Application, syntaxes []model.Syntax, checks []model.Check) (errs []error) {
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	ids := map[string]bool{}
	for _, a := range applications {
		if ids[a.ID] {
			fail("application %s: defined twice", a.ID)
		}
		ids[a.ID] = true
	}
	for _, s := range syntaxes {
		if !ids[s.Application] {
			fail("syntax %s: application %q is not defined", s.ID, s.Application)
		}
	}
	for _, c := range checks {
		if !ids[c.Application] {
			fail("%s: application %q is not defined", c.ID, c.Application)
		}
		for _, v := range c.Versions {
			for _, a := range v.Artifacts {
				for _, id := range a.Syntaxes() {
					if s := model.FindSyntax(syntaxes, id); s != nil && s.Application != c.Application {
						fail("%s %s: syntax %s belongs to application %s, not %s", c.ID, v.ID, id, s.Application, c.Application)
					}
				}
			}
			for _, r := range v.Requires {
				if dep := model.Find(checks, r.Check); dep != nil && dep.Application != c.Application {
					fail("%s %s: requires %s of application %s, not %s", c.ID, v.ID, r.Check, dep.Application, c.Application)
				}
			}
		}
	}
	return errs
}

// validateCountries checks that countries name only what is defined and stay
// within their application. The schema finds what is there twice.
func validateCountries(applications []model.Application, countries []model.Country, checks []model.Check) (errs []error) {
	for _, c := range countries {
		if model.FindApplication(applications, c.Application) == nil {
			errs = append(errs, fmt.Errorf("country %s: application %q is not defined", c.Code, c.Application))
		}
		for _, u := range c.Usages {
			for _, r := range u.Checks {
				if check := model.Find(checks, r.Ref); check == nil {
					errs = append(errs, fmt.Errorf("country %s, usage %s: check %s does not exist", c.Code, u.ID, r.Ref))
				} else if check.Application != c.Application {
					errs = append(errs, fmt.Errorf("country %s, usage %s: check %s belongs to application %s, not %s", c.Code, u.ID, r.Ref, check.Application, c.Application))
				}
			}
		}
	}
	return errs
}

func validateSyntaxes(syntaxes []model.Syntax) (errs []error) {
	ids, roots := map[string]bool{}, map[string]string{}
	for _, s := range syntaxes {
		fail := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("syntax %s: %s", s.ID, fmt.Sprintf(format, args...)))
		}
		if ids[s.ID] {
			fail("defined twice")
		}
		ids[s.ID] = true
		// Clients recognise the syntax of a document by its root element.
		root := "{" + s.Namespace + "}" + s.Root
		if other := roots[root]; other != "" {
			fail("same root element as %s, no client could tell them apart", other)
		}
		roots[root] = s.ID
		versions := map[string]bool{}
		for _, v := range s.Versions {
			if versions[v.ID] {
				fail("version %s exists twice", v.ID)
			}
			versions[v.ID] = true
			for _, msg := range schemaFiles(v.Schema) {
				fail("%s: %s", v.ID, msg)
			}
			if err := CheckURL(v.License.URL); err != nil {
				fail("%s: license: %v", v.ID, err)
			}
		}
	}
	return errs
}

func schemaFiles(files []model.SchemaFile) (msgs []string) {
	var inside []model.File
	for _, f := range files {
		inside = append(inside, model.File{Path: f.Path, Entry: f.Entry})
		msgs = append(msgs, links(f.URLs)...)
	}
	return append(msgs, paths(inside)...)
}

// undefined finds syntaxes of a check without a definition.
func undefined(syntaxes []model.Syntax, c model.Check) (errs []error) {
	for _, v := range c.Versions {
		for _, a := range v.Artifacts {
			for _, id := range a.Syntaxes() {
				if model.FindSyntax(syntaxes, id) == nil {
					errs = append(errs, fmt.Errorf("%s %s: syntax %s is not defined", c.ID, v.ID, id))
				}
			}
		}
	}
	return errs
}

func validateCheck(c model.Check) (errs []error) {
	fail := func(v model.Version, format string, args ...any) {
		errs = append(errs, fmt.Errorf("%s %s: %s", c.ID, v.ID, fmt.Sprintf(format, args...)))
	}
	if c.Internal {
		errs = append(errs, fmt.Errorf("%s: internal is set by the build only", c.ID))
	}
	ids := map[string]bool{}
	from := map[string]string{}
	for _, v := range c.Versions {
		if ids[v.ID] {
			fail(v, "version exists twice")
		}
		ids[v.ID] = true
		// Dates have the form YYYY-MM-DD, so their order is that of the text.
		if v.ValidTo != "" && v.ValidTo < v.ValidFrom {
			fail(v, "validTo %s is before validFrom %s", v.ValidTo, v.ValidFrom)
		}
		if v.Status == model.Active {
			// Clients select by validFrom, then by published.
			key := v.ValidFrom + " " + v.Published
			if other := from[key]; other != "" {
				fail(v, "same validFrom and published as %s, no client could choose", other)
			}
			from[key] = v.ID
		}
		identifiers := effective(c, v)
		if len(identifiers) == 0 {
			fail(v, "no identifier, neither here nor at the check")
		}
		for i, id := range identifiers {
			if i > 0 && identifiers[i-1].Value == id.Value {
				fail(v, "identifier %q is listed twice", id.Value)
			}
		}
		orders := map[string]bool{}
		for _, a := range v.Artifacts {
			for _, s := range a.Syntaxes() {
				key := fmt.Sprintf("%s %d", s, a.Order)
				if orders[key] {
					fail(v, "two artifacts for %s have order %d", s, a.Order)
				}
				orders[key] = true
			}
			for _, msg := range artifact(a) {
				fail(v, "%s", msg)
			}
		}
		if err := CheckURL(v.License.URL); err != nil {
			fail(v, "license: %v", err)
		}
	}
	return errs
}

func artifact(a model.Artifact) []string {
	msgs := links(a.Source().URLs)
	if a.Archive != nil {
		msgs = append(msgs, paths(a.Files)...)
	}
	return msgs
}

func links(urls []string) (msgs []string) {
	seen := map[string]bool{}
	for _, u := range urls {
		if err := CheckURL(u); err != nil {
			msgs = append(msgs, err.Error())
		}
		if seen[u] {
			msgs = append(msgs, fmt.Sprintf("%s is listed twice", u))
		}
		seen[u] = true
	}
	return msgs
}

func paths(files []model.File) (msgs []string) {
	entries, seen := 0, map[string]bool{}
	for _, f := range files {
		if f.Entry {
			entries++
		}
		if !SafePath(f.Path) {
			msgs = append(msgs, fmt.Sprintf("path %q leaves its directory or is not in its simplest form", f.Path))
		}
		if seen[f.Path] {
			msgs = append(msgs, fmt.Sprintf("path %q is listed twice", f.Path))
		}
		seen[f.Path] = true
	}
	if entries != 1 {
		msgs = append(msgs, fmt.Sprintf("needs exactly one entry file, has %d", entries))
	}
	return msgs
}

// SafePath reports whether a path in an archive is relative, uses slashes, is
// in its simplest form and stays inside the archive.
func SafePath(p string) bool {
	return p != "" && p != "." && !strings.ContainsAny(p, "\\:\x00") && !path.IsAbs(p) &&
		path.Clean(p) == p && p != ".." && !strings.HasPrefix(p, "../")
}

var (
	commit      = `[0-9a-f]{40}`
	githubAsset = regexp.MustCompile(`^/[^/]+/[^/]+/releases/download/[^/]+/[^/]+$`)
	githubBlob  = regexp.MustCompile(`^/[^/]+/[^/]+/blob/` + commit + `/.+$`)
	rawFile     = regexp.MustCompile(`^/[^/]+/[^/]+/` + commit + `/.+$`)
	gitlabRef   = regexp.MustCompile(`/-/(raw|blob)/([^/]+)/`)
	gitlabFile  = regexp.MustCompile(`/repository/files/`)
	fullCommit  = regexp.MustCompile(`^` + commit + `$`)
	archivePath = regexp.MustCompile(`/-/archive/|/repository/archive|/archive/refs/`)
)

// CheckURL accepts https links to content that does not change: release assets
// and files at a full commit. For hosts other than GitHub and GitLab it can
// only reject what is known to move; the hash catches the rest.
func CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	bad := func(why string) error { return fmt.Errorf("%s: %s", raw, why) }
	if u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return bad("must be a plain https link")
	}
	p := path.Clean("/" + u.Path)
	switch host := strings.ToLower(u.Hostname()); {
	case host == "github.com" || host == "www.github.com":
		if !githubAsset.MatchString(p) && !githubBlob.MatchString(p) {
			return bad("on GitHub only release assets and files at a full commit are allowed")
		}
	case host == "raw.githubusercontent.com":
		if !rawFile.MatchString(p) {
			return bad("must name a full commit, not a branch or tag")
		}
	case host == "codeload.github.com" || host == "api.github.com" || archivePath.MatchString(p):
		return bad("generated source archives are not allowed")
	default:
		if m := gitlabRef.FindStringSubmatch(p); m != nil && !fullCommit.MatchString(m[2]) {
			return bad("must name a full commit, not a branch or tag")
		}
		if gitlabFile.MatchString(p) && !fullCommit.MatchString(u.Query().Get("ref")) {
			return bad("must name a full commit, not a branch or tag")
		}
	}
	return nil
}

func references(checks []model.Check) (errs []error) {
	for _, c := range checks {
		for _, v := range c.Versions {
			needs := map[string]bool{}
			for _, r := range v.Requires {
				fail := func(why string) {
					errs = append(errs, fmt.Errorf("%s %s: requires %s %s, %s", c.ID, v.ID, r.Check, r.Version, why))
				}
				if needs[r.Check] {
					fail("a check can be required in one version only")
				}
				needs[r.Check] = true
				target := model.Find(checks, r.Check)
				if target == nil {
					fail("which does not exist")
					continue
				}
				tv := target.Version(r.Version)
				if tv == nil {
					fail("which does not exist")
				} else if v.Status == model.Active && tv.Status == model.Withdrawn {
					fail("which is withdrawn; withdraw this version too")
				}
			}
		}
	}
	return errs
}

func cycles(checks []model.Check) (errs []error) {
	const visiting, done = 1, 2
	state := map[model.Requires]int{}
	var visit func(at model.Requires, trail []string)
	visit = func(at model.Requires, trail []string) {
		trail = append(trail, at.Check+" "+at.Version)
		switch state[at] {
		case visiting:
			errs = append(errs, fmt.Errorf("cycle: %s", strings.Join(trail, " -> ")))
			return
		case done:
			return
		}
		state[at] = visiting
		if c := model.Find(checks, at.Check); c != nil {
			if v := c.Version(at.Version); v != nil {
				for _, r := range v.Requires {
					visit(r, trail)
				}
			}
		}
		state[at] = done
	}
	for _, c := range checks {
		for _, v := range c.Versions {
			visit(model.Requires{Check: c.ID, Version: v.ID}, nil)
		}
	}
	return errs
}

// unchangedSyntaxes compares the definitions with a release. Versions may be
// added; of what is there, only URLs and the name may differ.
func unchangedSyntaxes(syntaxes []model.Syntax, r model.Release) (errs []error) {
	for _, old := range r.Syntaxes {
		fail := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("syntax %s: published in %s, %s", old.ID, r.Tag(), fmt.Sprintf(format, args...)))
		}
		now := model.FindSyntax(syntaxes, old.ID)
		if now == nil {
			fail("must not be deleted")
			continue
		}
		if moved(r, old.Application, now.Application) {
			fail("its application must not change")
		}
		if old.Namespace != now.Namespace || old.Root != now.Root {
			fail("its root element must not change")
		}
		if old.DocumentIdentifier != nil && identifierPlace(old) != identifierPlace(*now) {
			fail("the place of its identifier must not change")
		}
		for _, ov := range old.Versions {
			if nv := now.Version(ov.ID); nv == nil {
				fail("version %s must not be deleted", ov.ID)
			} else if frozenSyntax(ov) != frozenSyntax(*nv) {
				fail("only URLs of version %s may change; add a new one", ov.ID)
			}
		}
	}
	return errs
}

// moved reports whether an application differs from the one in a release that
// has applications.
func moved(r model.Release, old, now string) bool {
	return r.SchemaVersion >= model.SchemaVersionApplications && old != now
}

// identifierPlace is the path to the identifier with the namespaces in place of
// the prefixes, which may change.
func identifierPlace(s model.Syntax) string {
	if s.DocumentIdentifier == nil {
		return ""
	}
	uris := map[string]string{}
	for _, n := range s.DocumentIdentifier.Namespaces {
		uris[n.Prefix] = n.URI
	}
	var steps []string
	for step := range strings.SplitSeq(s.DocumentIdentifier.Path, "/") {
		prefix, name, _ := strings.Cut(step, ":")
		steps = append(steps, "{"+uris[prefix]+"}"+name)
	}
	return strings.Join(steps, "/")
}

func frozenSyntax(v model.SyntaxVersion) string {
	v.License.URL, v.Schema = "", slices.Clone(v.Schema)
	for i := range v.Schema {
		v.Schema[i].URLs = nil
	}
	return string(model.Release{Syntaxes: []model.Syntax{{Versions: []model.SyntaxVersion{v}}}}.Bytes())
}

// unchanged compares the checks with a release. A check may be gone, a version
// may not, and only URLs, validTo, status and reason may differ.
func unchanged(checks []model.Check, r model.Release) (errs []error) {
	for _, old := range r.Checks {
		now := model.Find(checks, old.ID)
		if now == nil {
			continue
		}
		if moved(r, old.Application, now.Application) {
			errs = append(errs, fmt.Errorf("%s: published in %s, its application must not change", old.ID, r.Tag()))
		}
		for _, ov := range old.Versions {
			nv := now.Version(ov.ID)
			if nv == nil {
				errs = append(errs, fmt.Errorf("%s %s: published in %s, must not be deleted", old.ID, ov.ID, r.Tag()))
				continue
			}
			if a, b := frozen(old, ov), frozen(*now, *nv); a != b {
				errs = append(errs, fmt.Errorf(
					"%s %s: published in %s, only URLs, validTo, status and reason may change; withdraw it and add a new version",
					old.ID, ov.ID, r.Tag()))
			}
		}
	}
	return errs
}

// frozen writes the part of a version that must not change once published.
func frozen(c model.Check, v model.Version) string {
	v.Identifiers = effective(c, v)
	v.ValidTo, v.Status, v.Reason, v.License.URL = "", "", "", ""
	v.Artifacts = slices.Clone(v.Artifacts)
	for i, a := range v.Artifacts {
		if a.Archive != nil {
			a.Archive = &model.Download{SHA256: a.Archive.SHA256}
		}
		if a.Download != nil {
			a.Download = &model.Download{SHA256: a.Download.SHA256}
		}
		v.Artifacts[i] = a
	}
	return string(model.Release{Checks: []model.Check{{Versions: []model.Version{v}}}}.Bytes())
}

// effective are the identifiers of a version: those of the check and its own.
func effective(c model.Check, v model.Version) []model.Identifier {
	ids := slices.Concat(c.Identifiers, v.Identifiers)
	slices.SortFunc(ids, func(a, b model.Identifier) int {
		return cmp.Or(cmp.Compare(a.Value, b.Value), cmp.Compare(a.Type, b.Type))
	})
	return ids
}
