package release

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tim-riep/invoice-checker-updates/internal/model"
)

const commit = "0123456789abcdef0123456789abcdef01234567"

// version is "id" or "id>check/version,check/version".
func check(id string, versions ...string) model.Check {
	c := model.Check{ID: id, MinEngine: "1.0", Name: id, Description: id,
		Identifiers: []model.Identifier{{Type: "CIUS", Value: "urn:test:" + id}}}
	for i, spec := range versions {
		vid, needs, _ := strings.Cut(spec, ">")
		v := model.Version{ID: vid, Published: "2026-01-01", ValidFrom: fmt.Sprintf("2026-01-%02d", i+1), Status: model.Active,
			Artifacts: []model.Artifact{{Type: "xslt", Syntax: "cii", Order: 1,
				Download: &model.Download{SHA256: strings.Repeat("a", 64), URLs: []string{"https://example.com/" + id + vid}}}},
			License: model.License{URL: "https://example.com/license"}}
		if needs != "" {
			for _, n := range strings.Split(needs, ",") {
				cid, nv, _ := strings.Cut(n, "/")
				v.Requires = append(v.Requires, model.Requires{Check: cid, Version: nv})
			}
		}
		c.Versions = append(c.Versions, v)
	}
	return c
}

func at(date string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", date+" 12:00")
	if err != nil {
		panic(err)
	}
	return t
}

// repo plays the repository over time: every release made is published.
type repo struct {
	t         *testing.T
	published []Published
}

func (r *repo) plan(date string, checks ...model.Check) []Planned {
	r.t.Helper()
	plan, err := Plan(Input{Checks: checks, Published: r.published, Now: at(date), Commit: commit})
	if err != nil {
		r.t.Fatal(err)
	}
	for _, p := range plan {
		if err := Validate(p.Release); err != nil {
			r.t.Errorf("%s: %v", p.Tag(), err)
		}
	}
	return plan
}

func (r *repo) release(date string, checks ...model.Check) []Planned {
	r.t.Helper()
	plan := r.plan(date, checks...)
	r.publish(plan...)
	return plan
}

func (r *repo) publish(plan ...Planned) {
	for _, p := range plan {
		r.published = append(r.published, Published{Release: p.Release})
	}
}

// text writes a plan as "2.0[a b] 1.3[a b(internal)]until 2026-03-01".
func text(plan []Planned) string {
	var out []string
	for _, p := range plan {
		var ids []string
		for _, c := range p.Checks {
			id := c.ID
			if c.Internal {
				id += "(internal)"
			}
			ids = append(ids, id)
		}
		slices.Sort(ids)
		s := fmt.Sprintf("%d.%d[%s]", p.Major, p.Number, strings.Join(ids, " "))
		if p.SupportedUntil != "" {
			s += "until " + p.SupportedUntil
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func expect(t *testing.T, plan []Planned, want string) {
	t.Helper()
	if got := text(plan); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestFirstRelease(t *testing.T) {
	r := &repo{t: t}
	expect(t, r.release("2026-01-10", check("a", "1"), check("b", "1>a/1")), "1.0[a b]")
}

func TestNoChangeNoRelease(t *testing.T) {
	r := &repo{t: t}
	r.release("2026-01-10", check("a", "1", "2"))
	expect(t, r.plan("2026-05-10", check("a", "1", "2")), "")

	// The order in the file is no change.
	c := check("a", "1", "2")
	slices.Reverse(c.Versions)
	expect(t, r.plan("2026-05-10", c), "")
}

func TestNewVersionCountsUp(t *testing.T) {
	r := &repo{t: t}
	r.release("2026-01-10", check("a", "1"))
	expect(t, r.release("2026-01-11", check("a", "1", "2")), "1.1[a]")
	expect(t, r.release("2026-01-12", check("a", "1", "2", "3")), "1.2[a]")
}

func TestNewChecksMakeOneMajor(t *testing.T) {
	for _, extra := range [][]model.Check{{check("b", "1")}, {check("b", "1"), check("c", "1")}} {
		r := &repo{t: t}
		r.release("2026-01-10", check("a", "1"))
		plan := r.release("2026-02-01", append([]model.Check{check("a", "1")}, extra...)...)
		if len(plan) != 2 || plan[0].Major != 2 || plan[0].Number != 0 || len(plan[0].Checks) != 1+len(extra) {
			t.Errorf("got %s", text(plan))
		}
		// The predecessor gets supportedUntil though nothing else changed.
		expect(t, plan[1:], "1.1[a]until 2026-04-01")
	}
}

func TestNewCheckAndNewVersion(t *testing.T) {
	r := &repo{t: t}
	r.release("2026-01-10", check("a", "1"))
	r.release("2026-02-01", check("a", "1"), check("b", "1"))
	plan := r.release("2026-03-01", check("a", "1", "2"), check("b", "1"), check("c", "1"))
	expect(t, plan, "3.0[a b c] 2.1[a b]until 2026-05-01 1.2[a]until 2026-04-01")
	for _, p := range plan {
		if p.Check("a").Version("2") == nil {
			t.Errorf("%s lacks the new version", p.Tag())
		}
	}
}

func TestOldMajorIsMaintainedTwoMoreMonths(t *testing.T) {
	r := &repo{t: t}
	a := []string{"1"}
	r.release("2026-01-10", check("a", a...))
	expect(t, r.release("2026-06-10", check("a", a...), check("b", "1")), "2.0[a b] 1.1[a]until 2026-08-10")
	expect(t, r.release("2026-08-01", check("a", "1", "2"), check("b", "1")), "2.1[a b] 1.2[a]until 2026-08-10")
	expect(t, r.release("2026-08-11", check("a", "1", "2", "3"), check("b", "1")), "2.2[a b]")
	// The newest major never ends.
	expect(t, r.release("2029-01-01", check("a", "1", "2", "3", "4"), check("b", "1")), "2.3[a b]")
}

func TestSeveralMajorsAtOnce(t *testing.T) {
	r := &repo{t: t}
	r.release("2026-01-10", check("a", "1"))
	r.release("2026-01-20", check("a", "1"), check("b", "1"))
	r.release("2026-01-30", check("a", "1"), check("b", "1"), check("c", "1"))
	expect(t, r.release("2026-02-10", check("a", "1", "2"), check("b", "1"), check("c", "1")),
		"3.1[a b c] 2.2[a b]until 2026-03-30 1.2[a]until 2026-03-20")
	expect(t, r.release("2026-03-25", check("a", "1", "2", "3"), check("b", "1"), check("c", "1")),
		"3.2[a b c] 2.3[a b]until 2026-03-30")
}

func TestEndOfMaintenance(t *testing.T) {
	for _, tt := range []struct{ successor, until, after string }{
		{"2026-03-15", "2026-05-15", "2026-05-16"},
		{"2026-12-31", "2027-02-28", "2027-03-01"},
		{"2027-12-31", "2028-02-29", "2028-03-01"},
		{"2026-12-28", "2027-02-28", "2027-03-01"},
		{"2026-06-30", "2026-08-30", "2026-08-31"},
	} {
		r := &repo{t: t}
		r.release("2026-01-10", check("a", "1"))
		r.release(tt.successor, check("a", "1"), check("b", "1"))
		dayBefore := at(tt.until).AddDate(0, 0, -1).Format(model.DateLayout)
		for date, majors := range map[string]int{dayBefore: 2, tt.until: 2, tt.after: 1} {
			if plan := r.plan(date, check("a", "1", "2"), check("b", "1")); len(plan) != majors {
				t.Errorf("successor %s, on %s: got %s", tt.successor, date, text(plan))
			}
		}
		if got := r.published[2].SupportedUntil; got != tt.until {
			t.Errorf("successor %s: supported until %s, want %s", tt.successor, got, tt.until)
		}
	}
}

func TestUnknownDependencyIsInternal(t *testing.T) {
	r := &repo{t: t}
	r.release("2026-01-10", check("a", "1"))
	b, c, d := check("b", "1>c/1"), check("c", "1"), check("d", "1")
	plan := r.release("2026-02-01", check("a", "1", "2>b/1"), b, c, d)
	expect(t, plan, "2.0[a b c d] 1.1[a b(internal) c(internal)]until 2026-04-01")

	// What is internal gets new versions too, and stays internal.
	expect(t, r.release("2026-02-02", check("a", "1", "2>b/1"), check("b", "1>c/1", "2"), c, d),
		"2.1[a b c d] 1.2[a b(internal) c(internal)]until 2026-04-01")
}

func TestInternalIsNotConfirmed(t *testing.T) {
	// b is known to the newest major as internal only: it is new for the
	// platforms and needs a major.
	a, b := check("a", "1>b/1"), check("b", "1")
	internal := b
	internal.Internal = true
	r := &repo{t: t}
	r.publish(Planned{Release: model.Release{SchemaVersion: model.SchemaVersion, Major: 1, Issued: "2026-01-10T12:00:00Z", Checks: []model.Check{a, internal}}})
	expect(t, r.release("2026-02-01", a, b), "2.0[a b] 1.1[a b(internal)]until 2026-04-01")
}

func TestRemovedCheck(t *testing.T) {
	r := &repo{t: t}
	r.release("2026-01-10", check("a", "1"), check("b", "1>c/1"), check("c", "1"))
	plan := r.release("2026-02-01", check("a", "1", "2"))
	expect(t, plan, "2.0[a] 1.1[a b c]until 2026-04-01")
	expect(t, r.release("2026-02-02", check("a", "1", "2", "3")), "2.1[a] 1.2[a b c]until 2026-04-01")
}

// Everything between nothing and all releases of a run may be out when a run
// is interrupted. The next run completes it without using a number twice.
func TestRunAfterInterruptedRelease(t *testing.T) {
	checks := []model.Check{check("a", "1", "2"), check("b", "1")}
	for done, want := range []string{
		"2.0[a b] 1.1[a]until 2026-04-02",
		"1.1[a]until 2026-04-01", // from the 2.0 that is out
		"",
	} {
		r := &repo{t: t}
		r.release("2026-01-10", check("a", "1"))
		r.publish(r.plan("2026-02-01", checks...)[:done]...)
		expect(t, r.plan("2026-02-02", checks...), want)
	}
}

func TestTagsAreNeverUsedAgain(t *testing.T) {
	r := &repo{t: t}
	r.release("2026-01-10", check("a", "1"))
	in := Input{Checks: []model.Check{check("a", "1", "2"), check("b", "1")}, Published: r.published,
		Tags: []string{"v1.0", "v1.4", "v3.0", "other", "v01.9"}, Now: at("2026-02-01"), Commit: commit}
	plan, err := Plan(in)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, plan, "4.0[a b] 1.5[a]until 2026-04-01")
}

func TestResignAfterRevocation(t *testing.T) {
	r := &repo{t: t}
	checks := []model.Check{check("a", "1"), check("b", "1")}
	r.release("2026-01-10", checks[0])
	r.release("2026-02-01", checks...)
	for i := range r.published {
		r.published[i].Revoked = true
	}
	in := Input{Checks: checks, Published: r.published, Now: at("2026-02-10"), Commit: commit}
	if _, err := Plan(in); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Errorf("a revoked release was used: %v", err)
	}
	in.Resign = true
	plan, err := Plan(in)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, plan, "2.1[a b] 1.2[a]until 2026-04-01")

	// After that it goes on without resign.
	r.publish(plan...)
	expect(t, r.release("2026-02-11", check("a", "1", "2"), checks[1]), "2.2[a b] 1.3[a]until 2026-04-01")
}

func TestMissingZeroIsAnError(t *testing.T) {
	r := &repo{t: t}
	r.release("2026-01-10", check("a", "1"))
	plan := r.plan("2026-02-01", check("a", "1"), check("b", "1"))
	plan[0].Number = 3 // 2.0 is gone, and 1.0 does not say when it ends
	r.publish(plan[0])
	if _, err := Plan(Input{Checks: []model.Check{check("a", "1"), check("b", "1")}, Published: r.published, Now: at("2026-02-02")}); err == nil {
		t.Error("planned without v2.0")
	}
}

func TestClockBehindLastRelease(t *testing.T) {
	r := &repo{t: t}
	r.release("2026-01-10", check("a", "1"))
	if _, err := Plan(Input{Checks: []model.Check{check("a", "1", "2")}, Published: r.published, Now: at("2026-01-09")}); err == nil {
		t.Error("planned before the last release")
	}
}

func TestBytesAreDeterministic(t *testing.T) {
	a, b := check("a", "1", "2"), check("b", "1>a/1")
	r := &repo{t: t}
	one := r.plan("2026-01-10", a, b)[0].Bytes()
	slices.Reverse(a.Versions)
	if two := r.plan("2026-01-10", b, a)[0].Bytes(); string(one) != string(two) {
		t.Errorf("differ:\n%s\n%s", one, two)
	}
}

// An older major names in its countries only checks that it has.
func TestCountriesOfOlderMajors(t *testing.T) {
	country := func(usages ...model.Usage) []model.Country {
		return []model.Country{{Code: "DE", Application: "invoice", Usages: usages}}
	}
	usage := func(id string, checks ...string) model.Usage {
		u := model.Usage{ID: id}
		for _, c := range checks {
			u.Checks = append(u.Checks, model.CheckRef{Ref: c})
		}
		return u
	}
	a, b := check("a", "1"), check("b", "1")
	in := Input{Checks: []model.Check{a}, Countries: country(usage("ALWAYS", "a")), Now: at("2026-01-10"), Commit: commit}
	plan, err := Plan(in)
	if err != nil {
		t.Fatal(err)
	}
	r := &repo{t: t}
	r.publish(plan...)
	in.Checks, in.Countries, in.Published, in.Now = []model.Check{a, b}, country(usage("ALWAYS", "a", "b"), usage("x", "b")), r.published, at("2026-02-01")
	if plan, err = Plan(in); err != nil {
		t.Fatal(err)
	}
	expect(t, plan, "2.0[a b] 1.1[a]until 2026-04-01")
	for i, want := range [][]model.Country{in.Countries, country(usage("ALWAYS", "a"))} {
		if !reflect.DeepEqual(plan[i].Countries, want) {
			t.Errorf("%s: got %+v, want %+v", plan[i].Tag(), plan[i].Countries, want)
		}
	}

	// A new usage of known checks is the next number.
	r.publish(plan...)
	in.Published, in.Now, in.Countries = r.published, at("2026-02-02"), append(in.Countries, model.Country{Code: "AT", Application: "invoice", Usages: []model.Usage{usage("ALWAYS", "b")}})
	if plan, err = Plan(in); err != nil {
		t.Fatal(err)
	}
	expect(t, plan, "2.1[a b] 1.2[a]until 2026-04-01")
}

// A new format makes a new major. The old one stays readable for its clients.
func TestNewFormat(t *testing.T) {
	r := &repo{t: t}
	syntax := model.Syntax{ID: "cii", Namespace: "urn:cii", Root: "Invoice", Name: "CII"}
	applied, old := syntax, check("a", "1")
	applied.Application, old.Application = "invoice", "invoice"
	full := applied
	full.DocumentIdentifier = &model.DocumentIdentifier{Path: "x:ID", Namespaces: []model.PrefixBinding{{Prefix: "x", URI: "urn:x"}}}
	r.publish(
		Planned{Release: model.Release{SchemaVersion: 1, Major: 1, Issued: "2026-01-10T12:00:00Z", Commit: commit,
			Checks: []model.Check{check("a", "1")}}},
		Planned{Release: model.Release{SchemaVersion: 2, Major: 2, Issued: "2026-01-20T12:00:00Z", Commit: commit,
			Syntaxes: []model.Syntax{syntax}, Checks: []model.Check{check("a", "1")}}},
		Planned{Release: model.Release{SchemaVersion: 3, Major: 3, Issued: "2026-01-25T12:00:00Z", Commit: commit,
			Applications: []model.Application{{ID: "invoice"}}, Syntaxes: []model.Syntax{applied}, Checks: []model.Check{old}}})
	now := check("a", "1")
	now.MinEngine, now.Application = "1.2", "invoice"
	in := Input{Applications: []model.Application{{ID: "invoice"}},
		Syntaxes:  []model.Syntax{full},
		Countries: []model.Country{{Code: "DE", Application: "invoice", Usages: []model.Usage{{ID: "ALWAYS", Checks: []model.CheckRef{{Ref: "a"}}}}}},
		Checks:    []model.Check{now}, Published: r.published, Now: at("2026-02-01"), Commit: commit}
	plan, err := Plan(in)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, plan, "4.0[a] 3.1[a]until 2026-04-01 2.1[a]until 2026-03-25 1.1[a]until 2026-03-20")
	for i, want := range []struct {
		format, applications, syntaxes int
		application, minEngine         string
		identifier                     bool
	}{{4, 1, 1, "invoice", "1.2", true}, {3, 1, 1, "invoice", "1.0", false}, {2, 0, 1, "", "1.0", false}, {1, 0, 0, "", "1.0", false}} {
		p := plan[i]
		if p.SchemaVersion != want.format || len(p.Applications) != want.applications || len(p.Syntaxes) != want.syntaxes ||
			(len(p.Countries) == 1) != want.identifier || p.Checks[0].Application != want.application || len(p.Syntaxes) > 0 && (p.Syntaxes[0].Application != want.application || (p.Syntaxes[0].DocumentIdentifier != nil) != want.identifier) || p.Checks[0].MinEngine != want.minEngine {
			t.Errorf("%s: schemaVersion %d, %d syntaxes, minEngine %s", p.Tag(), p.SchemaVersion, len(p.Syntaxes), p.Checks[0].MinEngine)
		}
	}

	// After that nothing changes, and a new version of a syntax only counts up.
	r.publish(plan...)
	in.Published, in.Now = r.published, at("2026-02-02")
	if plan, err = Plan(in); err != nil || len(plan) != 0 {
		t.Errorf("got %s, %v", text(plan), err)
	}
	in.Syntaxes = []model.Syntax{in.Syntaxes[0]}
	in.Syntaxes[0].Versions = []model.SyntaxVersion{{ID: "2"}}
	if plan, err = Plan(in); err != nil {
		t.Fatal(err)
	}
	expect(t, plan, "4.1[a] 3.2[a]until 2026-04-01 2.2[a]until 2026-03-25")

	r.published[0].SchemaVersion = model.SchemaVersion + 1
	in.Published = r.published
	if _, err := Plan(in); err == nil {
		t.Error("an unknown format was accepted")
	}
}
