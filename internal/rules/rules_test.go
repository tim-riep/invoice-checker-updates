package rules

import (
	"strings"
	"testing"

	"github.com/tim-riep/invoice-checker-updates/internal/model"
	"github.com/tim-riep/invoice-checker-updates/internal/testkit"
)

const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func two() []model.Check {
	version := func(id string) model.Version {
		return model.Version{ID: id, Published: "2026-01-01", ValidFrom: "2026-02-01", Status: model.Active,
			Artifacts: []model.Artifact{{Type: "xslt", Syntax: "cii", Order: 1,
				Archive: &model.Download{SHA256: sha, URLs: []string{"https://github.com/o/r/releases/download/v1/a.zip"}},
				Files:   []model.File{{Path: "x/a.xslt", SHA256: sha, Entry: true}}}},
			License: model.License{SPDX: "MIT", URL: "https://github.com/o/r/releases/download/v1/LICENSE"}}
	}
	a := model.Check{ID: "a", Application: "invoice", Identifiers: []model.Identifier{{Type: "CORE", Value: "urn:a"}}, Versions: []model.Version{version("1")}}
	b := model.Check{ID: "b", Application: "invoice", Identifiers: []model.Identifier{{Type: "CIUS", Value: "urn:b"}}, Versions: []model.Version{version("1")}}
	b.Versions[0].Requires = []model.Requires{{Check: "a", Version: "1"}}
	return []model.Check{a, b}
}

func applications() []model.Application { return []model.Application{testkit.Application()} }

func syntaxes() []model.Syntax { return []model.Syntax{testkit.Syntax("cii"), testkit.Syntax("ubl")} }

func TestSyntaxes(t *testing.T) {
	published := []model.Release{{SchemaVersion: model.SchemaVersion, Major: 1, Applications: applications(), Syntaxes: syntaxes()}}
	for name, tt := range map[string]struct {
		change func(s []model.Syntax) []model.Syntax
		want   string // empty if it is allowed
	}{
		"same":       {func(s []model.Syntax) []model.Syntax { return s }, ""},
		"url":        {func(s []model.Syntax) []model.Syntax { s[0].Versions[0].Schema[0].URLs[0] += "x"; return s }, ""},
		"name":       {func(s []model.Syntax) []model.Syntax { s[0].Name = "x"; return s }, ""},
		"new syntax": {func(s []model.Syntax) []model.Syntax { return append(s, testkit.Syntax("new")) }, ""},
		"new version": {func(s []model.Syntax) []model.Syntax {
			v := s[0].Versions[0]
			v.ID = "2"
			s[0].Versions = append(s[0].Versions, v)
			return s
		}, ""},

		"undefined":       {func(s []model.Syntax) []model.Syntax { s[0].ID = "x"; return s }, "syntax cii is not defined"},
		"deleted":         {func(s []model.Syntax) []model.Syntax { return s[:1] }, "syntax ubl: published in v1.0, must not be deleted"},
		"deleted version": {func(s []model.Syntax) []model.Syntax { s[0].Versions[0].ID = "2"; return s }, "version 1 must not be deleted"},
		"hash": {func(s []model.Syntax) []model.Syntax {
			s[0].Versions[0].Schema[0].SHA256 = strings.Repeat("b", 64)
			return s
		}, "only URLs"},
		"root": {func(s []model.Syntax) []model.Syntax { s[0].Root = "x"; return s }, "root element must not change"},
		"prefix": {func(s []model.Syntax) []model.Syntax {
			s[0].DocumentIdentifier = &model.DocumentIdentifier{Path: "y:Context/y:ID", Namespaces: []model.PrefixBinding{{Prefix: "y", URI: "urn:x"}}}
			return s
		}, ""},
		"identifier path":      {func(s []model.Syntax) []model.Syntax { s[0].DocumentIdentifier.Path = "x:ID"; return s }, "place of its identifier must not change"},
		"identifier namespace": {func(s []model.Syntax) []model.Syntax { s[0].DocumentIdentifier.Namespaces[0].URI = "urn:y"; return s }, "place of its identifier must not change"},
		"twice":                {func(s []model.Syntax) []model.Syntax { return append(s, s[0]) }, "defined twice"},
		"same root":            {func(s []model.Syntax) []model.Syntax { s[1].Namespace = s[0].Namespace; return s }, "same root element as cii"},
		"version twice": {func(s []model.Syntax) []model.Syntax {
			s[0].Versions = append(s[0].Versions, s[0].Versions[0])
			return s
		}, "version 1 exists twice"},
		"no entry": {func(s []model.Syntax) []model.Syntax { s[0].Versions[0].Schema[1].Entry = false; return s }, "exactly one entry"},
		"path":     {func(s []model.Syntax) []model.Syntax { s[0].Versions[0].Schema[0].Path = "../b.xsd"; return s }, "leaves its directory"},
		"branch": {func(s []model.Syntax) []model.Syntax {
			s[0].Versions[0].Schema[0].URLs[0] = "https://github.com/o/r/blob/main/a.xsd"
			return s
		}, "full commit"},
	} {
		err := Validate(applications(), tt.change(syntaxes()), nil, two(), published)
		if (err == nil) != (tt.want == "") || err != nil && !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: got %v, want %q", name, err, tt.want)
		}
	}
}

func TestApplications(t *testing.T) {
	other := model.Application{ID: "other", Name: "Other", Description: "Other"}
	in := func() model.Release {
		return model.Release{SchemaVersion: model.SchemaVersion, Major: 1, Applications: append(applications(), other), Syntaxes: syntaxes(), Checks: two()}
	}
	published := []model.Release{in()}
	before := in()
	before.SchemaVersion, before.Applications = 2, nil
	before.Checks[0].Application, before.Checks[1].Application = "", ""
	for i := range before.Syntaxes {
		before.Syntaxes[i].Application, before.Syntaxes[i].DocumentIdentifier = "", nil
	}
	for name, tt := range map[string]struct {
		change    func(r *model.Release)
		published []model.Release
		want      string // empty if it is allowed
	}{
		"same":              {func(*model.Release) {}, published, ""},
		"after format 2":    {func(*model.Release) {}, []model.Release{before}, ""},
		"name":              {func(r *model.Release) { r.Applications[0].Name = "x" }, published, ""},
		"twice":             {func(r *model.Release) { r.Applications[1].ID = "invoice" }, nil, "defined twice"},
		"deleted":           {func(r *model.Release) { r.Applications = r.Applications[:1] }, published, "application other: published in v1.0, must not be deleted"},
		"undefined, syntax": {func(r *model.Release) { r.Syntaxes[1].Application = "x" }, nil, `syntax ubl: application "x" is not defined`},
		"undefined, check":  {func(r *model.Release) { r.Checks[1].Application = "x" }, nil, `b: application "x" is not defined`},
		"none":              {func(r *model.Release) { r.Checks[1].Application = "" }, nil, "is not defined"},
		"foreign syntax":    {func(r *model.Release) { r.Syntaxes[0].Application = "other" }, nil, "syntax cii belongs to application other"},
		"foreign check":     {func(r *model.Release) { r.Checks[0].Application = "other" }, nil, "requires a of application other"},
		"moved syntax":      {func(r *model.Release) { r.Syntaxes[1].Application = "other" }, published, "syntax ubl: published in v1.0, its application must not change"},
		"moved check":       {func(r *model.Release) { r.Checks[1].Application = "other" }, published, "b: published in v1.0, its application must not change"},
	} {
		r := in()
		tt.change(&r)
		err := Validate(r.Applications, r.Syntaxes, r.Countries, r.Checks, tt.published)
		if (err == nil) != (tt.want == "") || err != nil && !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: got %v, want %q", name, err, tt.want)
		}
	}
}

func TestCountries(t *testing.T) {
	country := func(application, check string) []model.Country {
		return []model.Country{{Code: "DE", Application: application, Usages: []model.Usage{{ID: "ALWAYS", Checks: []model.CheckRef{{Ref: check}}}}}}
	}
	defined := append(applications(), model.Application{ID: "other", Name: "Other", Description: "Other"})
	for name, tt := range map[string]struct {
		countries []model.Country
		want      string // empty if it is allowed
	}{
		"check":                 {country("invoice", "a"), ""},
		"no usage":              {[]model.Country{{Code: "DE", Application: "invoice"}}, ""},
		"undefined check":       {country("invoice", "x"), "country DE, usage ALWAYS: check x does not exist"},
		"undefined application": {country("x", "a"), `country DE: application "x" is not defined`},
		"foreign check":         {country("other", "a"), "check a belongs to application invoice, not other"},
	} {
		err := Validate(defined, syntaxes(), tt.countries, two(), nil)
		if (err == nil) != (tt.want == "") || err != nil && !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: got %v, want %q", name, err, tt.want)
		}
	}
}

func TestValidate(t *testing.T) {
	if err := Validate(applications(), syntaxes(), nil, two(), nil); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		change func(a, b *model.Check)
		want   string
	}{
		"cycle": {func(a, _ *model.Check) {
			a.Versions[0].Requires = []model.Requires{{Check: "b", Version: "1"}}
		}, "cycle: a 1 -> b 1 -> a 1"},
		"missing check":     {func(_, b *model.Check) { b.Versions[0].Requires[0].Check = "c" }, "requires c 1, which does not exist"},
		"missing version":   {func(_, b *model.Check) { b.Versions[0].Requires[0].Version = "2" }, "requires a 2, which does not exist"},
		"withdrawn":         {func(a, _ *model.Check) { a.Versions[0].Status = model.Withdrawn }, "which is withdrawn"},
		"double check":      {func(a, b *model.Check) { b.ID = "a"; b.Versions[0].Requires = nil }, "check exists twice"},
		"double version":    {func(a, _ *model.Check) { a.Versions = append(a.Versions, a.Versions[0]) }, "version exists twice"},
		"dates":             {func(a, _ *model.Check) { a.Versions[0].ValidTo = "2026-01-31" }, "is before validFrom"},
		"no identifier":     {func(a, _ *model.Check) { a.Identifiers = nil }, "no identifier"},
		"double identifier": {func(a, _ *model.Check) { a.Versions[0].Identifiers = a.Identifiers }, "listed twice"},
		"path":              {func(a, _ *model.Check) { a.Versions[0].Artifacts[0].Files[0].Path = "../a" }, "leaves its directory"},
		"no entry":          {func(a, _ *model.Check) { a.Versions[0].Artifacts[0].Files[0].Entry = false }, "exactly one entry"},
		"order": {func(a, _ *model.Check) {
			v := &a.Versions[0]
			v.Artifacts = append(v.Artifacts, v.Artifacts[0])
		}, "two artifacts for cii have order 1"},
		"license": {func(a, _ *model.Check) { a.Versions[0].License.URL = "https://github.com/o/r/blob/main/LICENSE" }, "license"},
	} {
		c := two()
		tt.change(&c[0], &c[1])
		if err := Validate(applications(), syntaxes(), nil, c, nil); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: got %v, want %q", name, err, tt.want)
		}
	}
}

func TestPublishedVersionsAreFrozen(t *testing.T) {
	published := []model.Release{{SchemaVersion: model.SchemaVersion, Major: 1, Checks: two()}}
	for name, tt := range map[string]struct {
		change func(c *model.Check, v *model.Version)
		ok     bool
	}{
		"url":     {func(_ *model.Check, v *model.Version) { v.Artifacts[0].Archive.URLs[0] += "x" }, true},
		"validTo": {func(_ *model.Check, v *model.Version) { v.ValidTo = "2027-01-01" }, true},
		"withdrawn": {func(_ *model.Check, v *model.Version) {
			v.Status, v.Reason = model.Withdrawn, "wrong hash"
		}, true},
		"new version": {func(c *model.Check, v *model.Version) {
			n := *v
			n.ID, n.ValidFrom = "2", "2026-03-01"
			c.Versions = append(c.Versions, n)
		}, true},
		"identifier moved to the version": {func(c *model.Check, v *model.Version) {
			v.Identifiers, c.Identifiers = c.Identifiers, nil
		}, true},
		"archive hash": {func(_ *model.Check, v *model.Version) { v.Artifacts[0].Archive.SHA256 = strings.Repeat("b", 64) }, false},
		"file hash":    {func(_ *model.Check, v *model.Version) { v.Artifacts[0].Files[0].SHA256 = strings.Repeat("b", 64) }, false},
		"validFrom":    {func(_ *model.Check, v *model.Version) { v.ValidFrom = "2026-02-02" }, false},
		"requires":     {func(_ *model.Check, v *model.Version) { v.Requires = nil }, false},
		"license":      {func(_ *model.Check, v *model.Version) { v.License.SPDX = "" }, false},
		"identifier":   {func(c *model.Check, _ *model.Version) { c.Identifiers[0].Value += "x" }, false},
		"deleted":      {func(_ *model.Check, v *model.Version) { v.ID = "2" }, false},
	} {
		c := two()
		tt.change(&c[1], &c[1].Versions[0])
		if err := Validate(applications(), syntaxes(), nil, c, published); (err == nil) != tt.ok {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if err := Validate(applications(), syntaxes(), nil, two()[:1], published); err != nil {
		t.Errorf("a whole check may go: %v", err)
	}
}

func TestCheckURL(t *testing.T) {
	const c = "0123456789abcdef0123456789abcdef01234567"
	for url, ok := range map[string]bool{
		"https://github.com/o/r/releases/download/v1/a.zip":                  true,
		"https://raw.githubusercontent.com/o/r/" + c + "/a/b.xslt":           true,
		"https://github.com/o/r/blob/" + c + "/a":                            true,
		"https://gitlab.example/o/r/-/raw/" + c + "/a.xslt":                  true,
		"https://example.com/files/a.zip":                                    true,
		"http://github.com/o/r/releases/download/v1/a.zip":                   false,
		"https://user@example.com/a.zip":                                     false,
		"https://github.com/o/r/releases/latest/download/a.zip":              false,
		"https://github.com/o/r/archive/refs/tags/v1.zip":                    false,
		"https://github.com/o/r/archive/" + c + ".zip":                       false,
		"https://github.com/o/r/raw/main/a":                                  false,
		"https://codeload.github.com/o/r/zip/refs/tags/v1":                   false,
		"https://raw.githubusercontent.com/o/r/main/a.xslt":                  false,
		"https://raw.githubusercontent.com/o/r/refs/heads/main/a.xslt":       false,
		"https://raw.githubusercontent.com/o/r/v1/a.xslt":                    false,
		"https://gitlab.example/o/r/-/raw/main/a.xslt":                       false,
		"https://gitlab.example/o/r/-/archive/v1/r-v1.zip":                   false,
		"https://gitlab.example/api/v4/projects/1/repository/archive.zip":    false,
		"https://gitlab.example/api/v4/projects/1/repository/files/a/raw":    false,
		"https://github.com/o/r/releases/download/v1/../../../archive/m.zip": false,
	} {
		if err := CheckURL(url); (err == nil) != ok {
			t.Errorf("%s: %v", url, err)
		}
	}
}
