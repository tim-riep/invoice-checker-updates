package model

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"slices"
	"strconv"
	"strings"
)

// Normalize returns a copy of the check in canonical order, so that the order
// in check.xml never causes a release. The order of URLs is kept: clients try
// them in turn.
func (c Check) Normalize() Check {
	c.Name, c.Description = collapse(c.Name), collapse(c.Description)
	c.Identifiers = sortIdentifiers(c.Identifiers)
	c.Versions = slices.Clone(c.Versions)
	for i, v := range c.Versions {
		v.Reason = collapse(v.Reason)
		v.Identifiers = sortIdentifiers(v.Identifiers)
		v.Requires = slices.Clone(v.Requires)
		slices.SortFunc(v.Requires, func(a, b Requires) int {
			return cmp.Or(cmp.Compare(a.Check, b.Check), cmp.Compare(a.Version, b.Version))
		})
		v.Artifacts = slices.Clone(v.Artifacts)
		for j, a := range v.Artifacts {
			s := a.Syntaxes()
			slices.Sort(s)
			a.Syntax = strings.Join(s, " ")
			a.Files = slices.Clone(a.Files)
			slices.SortFunc(a.Files, func(a, b File) int { return cmp.Compare(a.Path, b.Path) })
			v.Artifacts[j] = a
		}
		slices.SortStableFunc(v.Artifacts, func(a, b Artifact) int {
			return cmp.Or(cmp.Compare(a.Syntax, b.Syntax), cmp.Compare(a.Order, b.Order))
		})
		c.Versions[i] = v
	}
	slices.SortFunc(c.Versions, func(a, b Version) int {
		return cmp.Or(cmp.Compare(a.ValidFrom, b.ValidFrom),
			cmp.Compare(a.Published, b.Published), cmp.Compare(a.ID, b.ID))
	})
	return c
}

func sortIdentifiers(in []Identifier) []Identifier {
	out := slices.Clone(in)
	slices.SortFunc(out, func(a, b Identifier) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Value, b.Value))
	})
	return out
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

// Bytes writes the release in canonical form: the same content always gives
// the same bytes.
func (r Release) Bytes() []byte {
	w := &writer{}
	w.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	w.open("updates", "xmlns", Namespace, "schemaVersion", strconv.Itoa(r.SchemaVersion),
		"major", strconv.Itoa(r.Major), "number", strconv.Itoa(r.Number),
		"issued", r.Issued, "commit", r.Commit, "supportedUntil", r.SupportedUntil)
	applications := slices.Clone(r.Applications)
	slices.SortFunc(applications, func(a, b Application) int { return cmp.Compare(a.ID, b.ID) })
	for _, a := range applications {
		w.open("application", "id", a.ID)
		w.text("name", collapse(a.Name))
		w.text("description", collapse(a.Description))
		w.close("application")
	}
	syntaxes := slices.Clone(r.Syntaxes)
	slices.SortFunc(syntaxes, func(a, b Syntax) int { return cmp.Compare(a.ID, b.ID) })
	for _, s := range syntaxes {
		w.syntax(s)
	}
	countries := slices.Clone(r.Countries)
	slices.SortFunc(countries, func(a, b Country) int {
		return cmp.Or(cmp.Compare(a.Code, b.Code), cmp.Compare(a.Application, b.Application))
	})
	for _, c := range countries {
		w.country(c)
	}
	checks := slices.Clone(r.Checks)
	slices.SortFunc(checks, func(a, b Check) int { return cmp.Compare(a.ID, b.ID) })
	for _, c := range checks {
		w.check(c.Normalize())
	}
	w.close("updates")
	return w.Bytes()
}

// SameContent reports whether two releases of a major differ in nothing but
// number, issue time and commit.
func SameContent(a, b Release) bool {
	b.Number, b.Issued, b.Commit = a.Number, a.Issued, a.Commit
	return bytes.Equal(a.Bytes(), b.Bytes())
}

// Fragment writes an artifact the way check.xml has it.
func (a Artifact) Fragment() []byte {
	w := &writer{depth: 2}
	w.artifact(a)
	return w.Bytes()
}

type writer struct {
	bytes.Buffer
	depth int
}

// start writes a tag; attributes with an empty value are left out.
func (w *writer) start(name, end string, attrs []string) {
	w.WriteString(strings.Repeat("  ", w.depth) + "<" + name)
	for i := 0; i < len(attrs); i += 2 {
		if attrs[i+1] != "" {
			w.WriteString(" " + attrs[i] + `="` + escape(attrs[i+1]) + `"`)
		}
	}
	w.WriteString(end)
}

func (w *writer) open(name string, attrs ...string) {
	w.start(name, ">\n", attrs)
	w.depth++
}

func (w *writer) close(name string) {
	w.depth--
	w.WriteString(strings.Repeat("  ", w.depth) + "</" + name + ">\n")
}

func (w *writer) empty(name string, attrs ...string) { w.start(name, "/>\n", attrs) }

func (w *writer) text(name, value string, attrs ...string) {
	w.start(name, ">", attrs)
	w.WriteString(escape(value) + "</" + name + ">\n")
}

func (w *writer) syntax(s Syntax) {
	w.open("syntax", "id", s.ID, "application", s.Application, "namespace", s.Namespace, "root", s.Root)
	w.text("name", collapse(s.Name))
	if d := s.DocumentIdentifier; d != nil {
		w.open("documentIdentifier", "path", d.Path)
		namespaces := slices.Clone(d.Namespaces)
		slices.SortFunc(namespaces, func(a, b PrefixBinding) int { return cmp.Compare(a.Prefix, b.Prefix) })
		for _, n := range namespaces {
			w.empty("namespace", "prefix", n.Prefix, "uri", n.URI)
		}
		w.close("documentIdentifier")
	}
	versions := slices.Clone(s.Versions)
	slices.SortFunc(versions, func(a, b SyntaxVersion) int { return cmp.Compare(a.ID, b.ID) })
	for _, v := range versions {
		w.open("version", "id", v.ID)
		w.open("schema")
		files := slices.Clone(v.Schema)
		slices.SortFunc(files, func(a, b SchemaFile) int { return cmp.Compare(a.Path, b.Path) })
		for _, f := range files {
			w.open("file", "path", f.Path, "sha256", f.SHA256, "entry", flag(f.Entry))
			w.urls(f.URLs)
			w.close("file")
		}
		w.close("schema")
		w.empty("license", "spdx", v.License.SPDX, "url", v.License.URL)
		w.close("version")
	}
	w.close("syntax")
}

func (w *writer) country(c Country) {
	w.open("country", "code", c.Code, "application", c.Application)
	usages := slices.Clone(c.Usages)
	slices.SortFunc(usages, func(a, b Usage) int { return cmp.Compare(a.ID, b.ID) })
	for _, u := range usages {
		w.open("usage", "id", u.ID)
		if u.Name != "" {
			w.text("name", collapse(u.Name))
		}
		refs := slices.Clone(u.Checks)
		slices.SortFunc(refs, func(a, b CheckRef) int { return cmp.Compare(a.Ref, b.Ref) })
		for _, r := range refs {
			w.empty("check", "ref", r.Ref)
		}
		w.close("usage")
	}
	w.close("country")
}

func (w *writer) check(c Check) {
	w.open("check", "id", c.ID, "application", c.Application, "minEngine", c.MinEngine, "internal", flag(c.Internal))
	w.text("name", c.Name)
	w.text("description", c.Description)
	w.identifiers(c.Identifiers)
	for _, v := range c.Versions {
		w.open("version", "id", v.ID, "published", v.Published,
			"validFrom", v.ValidFrom, "validTo", v.ValidTo, "status", v.Status)
		if v.Reason != "" {
			w.text("reason", v.Reason)
		}
		w.identifiers(v.Identifiers)
		for _, r := range v.Requires {
			w.empty("requires", "check", r.Check, "version", r.Version)
		}
		for _, a := range v.Artifacts {
			w.artifact(a)
		}
		w.empty("license", "spdx", v.License.SPDX, "url", v.License.URL)
		w.close("version")
	}
	w.close("check")
}

func (w *writer) identifiers(ids []Identifier) {
	for _, id := range ids {
		w.text("identifier", id.Value, "type", id.Type)
	}
}

func (w *writer) artifact(a Artifact) {
	w.open("artifact", "type", a.Type, "syntax", a.Syntax, "order", strconv.Itoa(a.Order))
	name := "download"
	if a.Archive != nil {
		name = "archive"
	}
	src := a.Source()
	w.open(name, "sha256", src.SHA256)
	w.urls(src.URLs)
	w.close(name)
	for _, f := range a.Files {
		w.empty("file", "path", f.Path, "sha256", f.SHA256, "entry", flag(f.Entry))
	}
	w.close("artifact")
}

func (w *writer) urls(urls []string) {
	for _, u := range urls {
		w.text("url", u)
	}
}

func flag(b bool) string {
	if b {
		return "true"
	}
	return ""
}

func escape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s)) // a strings.Builder never fails
	return b.String()
}
