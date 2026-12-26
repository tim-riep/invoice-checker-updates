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
// the published releases.
func Validate(checks []model.Check, published []model.Release) error {
	var errs []error
	seen := map[string]bool{}
	for _, c := range checks {
		if seen[c.ID] {
			errs = append(errs, fmt.Errorf("%s: check exists twice", c.ID))
		}
		seen[c.ID] = true
		errs = append(errs, validateCheck(c)...)
	}
	errs = append(errs, references(checks)...)
	errs = append(errs, cycles(checks)...)
	for _, r := range published {
		errs = append(errs, unchanged(checks, r)...)
	}
	return errors.Join(errs...)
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

func artifact(a model.Artifact) (msgs []string) {
	urls := map[string]bool{}
	for _, u := range a.Source().URLs {
		if err := CheckURL(u); err != nil {
			msgs = append(msgs, err.Error())
		}
		if urls[u] {
			msgs = append(msgs, fmt.Sprintf("%s is listed twice", u))
		}
		urls[u] = true
	}
	if a.Archive == nil {
		return msgs
	}
	entries, paths := 0, map[string]bool{}
	for _, f := range a.Files {
		if f.Entry {
			entries++
		}
		if !SafePath(f.Path) {
			msgs = append(msgs, fmt.Sprintf("path %q leaves the archive or is not in its simplest form", f.Path))
		}
		if paths[f.Path] {
			msgs = append(msgs, fmt.Sprintf("path %q is listed twice", f.Path))
		}
		paths[f.Path] = true
	}
	if entries != 1 {
		msgs = append(msgs, fmt.Sprintf("an archive needs exactly one entry file, has %d", entries))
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

// unchanged compares the checks with a release. A check may be gone, a version
// may not, and only URLs, validTo, status and reason may differ.
func unchanged(checks []model.Check, r model.Release) (errs []error) {
	for _, old := range r.Checks {
		now := model.Find(checks, old.ID)
		if now == nil {
			continue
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
