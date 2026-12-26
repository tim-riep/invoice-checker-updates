// Package release decides which releases a state of the repository leads to
// and builds them. docs/versioning.md describes the rules.
package release

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tim-riep/invoice-checker-updates/internal/model"
)

// supportMonths is how long a major is maintained once it has a successor.
const supportMonths = 2

// Published is a release that is already out.
type Published struct {
	model.Release
	// Revoked says that its signing certificate has been revoked since. Its
	// content is used only when everything is signed again.
	Revoked bool
}

// Input is everything a plan depends on.
type Input struct {
	Applications []model.Application
	Syntaxes     []model.Syntax
	Countries    []model.Country
	Checks       []model.Check
	// Published holds at least the latest release of every major, and its .0
	// where there is a later one.
	Published []Published
	// Tags are all tags of the repository. Their numbers are never used
	// again, even if the release is gone.
	Tags   []string
	Now    time.Time
	Commit string
	// Resign releases every maintained major again, changed or not.
	Resign bool
}

// Planned is a release to make, and why.
type Planned struct {
	model.Release
	Reasons []string
}

// Plan returns the releases to make, the highest major first. None means that
// nothing has changed.
func Plan(in Input) ([]Planned, error) {
	h, err := newHistory(in)
	if err != nil {
		return nil, err
	}
	now := in.Now.UTC().Truncate(time.Second)
	base := model.Release{
		SchemaVersion: model.SchemaVersion,
		Applications:  in.Applications,
		Syntaxes:      in.Syntaxes,
		Countries:     in.Countries,
		Issued:        now.Format(model.TimeLayout),
		Commit:        in.Commit,
	}
	if len(h.majors) == 0 {
		r := base
		r.Major, r.Number, r.Checks = h.newMajor(), 0, in.Checks
		return []Planned{{r, []string{"first release"}}}, nil
	}

	var plan []Planned
	newest := h.majors[0]
	latest := h.latest[newest]
	if err := h.usable(latest); err != nil {
		return nil, err
	}
	if latest.IssuedAfter(now) {
		return nil, fmt.Errorf("%s was issued after now, %s", latest.Tag(), base.Issued)
	}
	successorStart := map[int]time.Time{}
	if reasons := majorReasons(in.Checks, latest.Release); len(reasons) > 0 {
		r := base
		r.Major, r.Number, r.Checks = h.newMajor(), 0, in.Checks
		plan = append(plan, Planned{r, reasons})
		successorStart[newest] = now
	}

	for i, major := range h.majors {
		last := h.latest[major]
		r := base
		r.Major = major
		start, superseded := successorStart[major]
		if i > 0 {
			superseded = true
			if last.SupportedUntil != "" {
				r.SupportedUntil = last.SupportedUntil
			} else if start, err = h.start(h.majors[i-1]); err != nil {
				return nil, err
			}
		}
		if superseded && r.SupportedUntil == "" {
			r.SupportedUntil = SupportedUntil(start)
		}
		// Dates have the form YYYY-MM-DD, so their order is that of the text.
		if superseded && now.Format(model.DateLayout) > r.SupportedUntil {
			continue
		}
		if err := h.usable(last); err != nil {
			return nil, err
		}
		if r.Checks, err = content(in.Checks, last.Release); err != nil {
			return nil, fmt.Errorf("major %d: %w", major, err)
		}
		r.Countries = countries(in.Countries, r.Checks)
		if last.SchemaVersion < model.SchemaVersion {
			r = inFormatOf(last.Release, r)
		}
		reasons := changes(last.Release, r)
		if in.Resign {
			reasons = append(reasons, "signed again on request")
		}
		if len(reasons) == 0 {
			continue
		}
		r.Number = h.next(major)
		plan = append(plan, Planned{r, reasons})
	}
	return plan, nil
}

// SupportedUntil is the last day of maintenance of a major whose successor was
// issued at start: the same day two calendar months later, or the last day of
// that month if it is shorter.
func SupportedUntil(start time.Time) string {
	return AddMonths(start.UTC(), supportMonths).Format(model.DateLayout)
}

// AddMonths adds calendar months. Unlike time.AddDate it stays in the month it
// arrives at: 31 December plus two months is the last day of February.
func AddMonths(t time.Time, months int) time.Time {
	first := time.Date(t.Year(), t.Month()+time.Month(months), 1, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), t.Location())
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(t.Day(), last)-1)
}

// IssuedAfter reports whether the release was issued after t.
func (p Published) IssuedAfter(t time.Time) bool {
	issued, err := p.IssuedTime()
	return err != nil || issued.After(t)
}

type history struct {
	majors  []int // the highest first
	latest  map[int]Published
	zero    map[int]Published
	highest map[int]int // the highest number of a major, tags included
	resign  bool
}

func newHistory(in Input) (*history, error) {
	h := &history{latest: map[int]Published{}, zero: map[int]Published{}, highest: map[int]int{}, resign: in.Resign}
	use := func(major, number int) { h.highest[major] = max(h.highest[major], number) }
	for _, p := range in.Published {
		if !known(p.SchemaVersion) {
			return nil, fmt.Errorf("%s has schemaVersion %d, this build knows up to %d", p.Tag(), p.SchemaVersion, model.SchemaVersion)
		}
		use(p.Major, p.Number)
		if p.Number == 0 {
			h.zero[p.Major] = p
		}
		if last, ok := h.latest[p.Major]; !ok || p.Number > last.Number {
			h.latest[p.Major] = p
		}
	}
	for _, t := range in.Tags {
		if major, number, ok := model.ParseTag(t); ok {
			use(major, number)
		}
	}
	for major := range h.latest {
		h.majors = append(h.majors, major)
	}
	slices.SortFunc(h.majors, func(a, b int) int { return cmp.Compare(b, a) })
	return h, nil
}

func (h *history) newMajor() int {
	highest := 0
	for major := range h.highest {
		highest = max(highest, major)
	}
	return highest + 1
}

func (h *history) next(major int) int { return h.highest[major] + 1 }

// start is the issue time of the .0 of a major.
func (h *history) start(major int) (time.Time, error) {
	p, ok := h.zero[major]
	if !ok {
		return time.Time{}, fmt.Errorf("%s is needed for the end of maintenance of the major before it, but is missing", model.Tag(major, 0))
	}
	if err := h.usable(p); err != nil {
		return time.Time{}, err
	}
	return p.IssuedTime()
}

func (h *history) usable(p Published) error {
	if p.Revoked && !h.resign {
		return fmt.Errorf("the signing certificate of %s is revoked: compare the release with its commit %s, then run again with resign", p.Tag(), p.Commit)
	}
	return nil
}

func known(schemaVersion int) bool {
	return schemaVersion >= 1 && schemaVersion <= model.SchemaVersion
}

// inFormatOf turns r into the older format of last, for the clients of a major
// that began with it. They may be older than minEngine is now, so checks they
// have keep the one of last.
func inFormatOf(last, r model.Release) model.Release {
	r.SchemaVersion = last.SchemaVersion
	if r.SchemaVersion < model.SchemaVersionSyntaxes {
		r.Syntaxes = nil
	}
	if r.SchemaVersion < model.SchemaVersionCountries {
		r.Countries = nil
	}
	r.Syntaxes = slices.Clone(r.Syntaxes)
	if r.SchemaVersion < model.SchemaVersionIdentifier {
		for i := range r.Syntaxes {
			r.Syntaxes[i].DocumentIdentifier = nil
		}
	}
	if r.SchemaVersion < model.SchemaVersionApplications {
		r.Applications = nil
		for i := range r.Syntaxes {
			r.Syntaxes[i].Application = ""
		}
		for i := range r.Checks {
			r.Checks[i].Application = ""
		}
	}
	for i := range r.Checks {
		if old := last.Check(r.Checks[i].ID); old != nil {
			r.Checks[i].MinEngine = old.MinEngine
		}
	}
	return r
}

// majorReasons lists why the checks need a new major after latest. A check
// that is only internal there does not count as known: no platform has
// confirmed it.
func majorReasons(checks []model.Check, latest model.Release) (reasons []string) {
	if latest.SchemaVersion < model.SchemaVersion {
		reasons = append(reasons, fmt.Sprintf("new format, schemaVersion %d", model.SchemaVersion))
	}
	for _, c := range checks {
		if old := latest.Check(c.ID); old == nil || old.Internal {
			reasons = append(reasons, "new check "+c.ID)
		}
	}
	for _, old := range latest.Checks {
		if !old.Internal && model.Find(checks, old.ID) == nil {
			reasons = append(reasons, "check "+old.ID+" removed")
		}
	}
	return reasons
}

// content is the content of the next release of an existing major: the checks
// its platforms have confirmed, in the state of the repository or, if gone
// there, in their last one, and as internal what these depend on.
func content(checks []model.Check, last model.Release) ([]model.Check, error) {
	var out []model.Check
	for _, old := range last.Checks {
		if old.Internal {
			continue
		}
		if now := model.Find(checks, old.ID); now != nil {
			out = append(out, *now)
		} else {
			out = append(out, old)
		}
	}
	for i := 0; i < len(out); i++ { // out grows, which makes this transitive
		for _, v := range out[i].Versions {
			for _, r := range v.Requires {
				if model.Find(out, r.Check) != nil {
					continue
				}
				dep := model.Find(checks, r.Check)
				if dep == nil {
					dep = last.Check(r.Check)
				}
				if dep == nil {
					return nil, fmt.Errorf("%s %s requires the unknown check %s", out[i].ID, v.ID, r.Check)
				}
				internal := *dep
				internal.Internal = true
				out = append(out, internal)
			}
		}
	}
	for _, c := range out {
		for _, v := range c.Versions {
			for _, r := range v.Requires {
				if model.Find(out, r.Check).Version(r.Version) == nil {
					return nil, fmt.Errorf("%s %s requires %s %s, which does not exist", c.ID, v.ID, r.Check, r.Version)
				}
			}
		}
	}
	return out, nil
}

// countries leaves out what a major does not have: checks its platforms have not
// confirmed, and usages without any other.
func countries(all []model.Country, checks []model.Check) []model.Country {
	all = slices.Clone(all)
	for i, c := range all {
		var usages []model.Usage
		for _, u := range c.Usages {
			u.Checks = slices.DeleteFunc(slices.Clone(u.Checks), func(r model.CheckRef) bool {
				check := model.Find(checks, r.Ref)
				return check == nil || check.Internal
			})
			if len(u.Checks) > 0 {
				usages = append(usages, u)
			}
		}
		all[i].Usages = usages
	}
	return all
}

// changes lists what differs between two releases of a major. It is empty
// exactly if they have the same content.
func changes(old, now model.Release) (reasons []string) {
	if model.SameContent(old, now) {
		return nil
	}
	if old.SupportedUntil != now.SupportedUntil {
		reasons = append(reasons, "supported until "+now.SupportedUntil)
	}
	if !sameDefinitions(old, now) {
		reasons = append(reasons, "applications, syntaxes or countries changed")
	}
	for _, c := range now.Checks {
		before := old.Check(c.ID)
		if before == nil {
			reasons = append(reasons, "internal check "+c.ID+" added")
			continue
		}
		if sameCheck(*before, c) {
			continue
		}
		var added []string
		for _, v := range c.Versions {
			if before.Version(v.ID) == nil {
				added = append(added, v.ID)
			}
		}
		if len(added) > 0 {
			reasons = append(reasons, fmt.Sprintf("%s: new version %s", c.ID, strings.Join(added, ", ")))
		} else {
			reasons = append(reasons, c.ID+" changed")
		}
	}
	for _, c := range old.Checks {
		if now.Check(c.ID) == nil {
			reasons = append(reasons, "internal check "+c.ID+" no longer needed")
		}
	}
	if len(reasons) == 0 {
		reasons = append(reasons, "content changed")
	}
	return reasons
}

func sameDefinitions(a, b model.Release) bool {
	return model.SameContent(model.Release{Applications: a.Applications, Syntaxes: a.Syntaxes, Countries: a.Countries},
		model.Release{Applications: b.Applications, Syntaxes: b.Syntaxes, Countries: b.Countries})
}

func sameCheck(a, b model.Check) bool {
	return model.SameContent(model.Release{Checks: []model.Check{a}}, model.Release{Checks: []model.Check{b}})
}

// Validate checks a release against its own rules, after the schema.
func Validate(r model.Release) error {
	var errs []error
	if !known(r.SchemaVersion) {
		errs = append(errs, fmt.Errorf("schemaVersion %d is unknown", r.SchemaVersion))
	}
	seen := map[string]bool{}
	for _, c := range r.Checks {
		if seen[c.ID] {
			errs = append(errs, fmt.Errorf("check %s exists twice", c.ID))
		}
		seen[c.ID] = true
		for _, v := range c.Versions {
			for _, q := range v.Requires {
				if dep := r.Check(q.Check); dep == nil || dep.Version(q.Version) == nil {
					errs = append(errs, fmt.Errorf("%s %s requires %s %s, which is not in the release", c.ID, v.ID, q.Check, q.Version))
				}
			}
		}
	}
	return errors.Join(errs...)
}
