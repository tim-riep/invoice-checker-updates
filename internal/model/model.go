// Package model holds the check and release documents, reads them and writes
// them in one canonical form.
package model

import (
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	// Namespace is the namespace of check and release documents.
	Namespace = "urn:riep-tech:invoice-checker:updates:1"
	// SchemaVersion is the version of the format this code writes.
	SchemaVersion = 4
	// SchemaVersionSyntaxes is the first format that defines the syntaxes.
	// Majors that began before it keep their format.
	SchemaVersionSyntaxes = 2
	// SchemaVersionApplications is the first format with applications.
	SchemaVersionApplications = 3
	// SchemaVersionIdentifier is the first format whose syntaxes say where
	// their documents have the identifier.
	SchemaVersionIdentifier = 4
	// SchemaVersionCountries is the first format with countries.
	SchemaVersionCountries = 4
	// AssetName is the name of the one asset of a release.
	AssetName = "invoice-checker-updates.xml"

	// DateLayout is the form of a date in the documents.
	DateLayout = "2006-01-02"
	// TimeLayout is the form of a UTC timestamp in the documents.
	TimeLayout = "2006-01-02T15:04:05Z"

	// Active and Withdrawn are the states of a version.
	Active    = "active"
	Withdrawn = "withdrawn"
)

// Application is a kind of document that is checked, such as invoices.
type Application struct {
	ID          string `xml:"id,attr"`
	Name        string `xml:"name"`
	Description string `xml:"description"`
}

// Syntax says what the id of a syntax stands for: the root element of its
// documents, and its versions.
type Syntax struct {
	ID                 string              `xml:"id,attr"`
	Application        string              `xml:"application,attr"` // since format 3
	Namespace          string              `xml:"namespace,attr"`
	Root               string              `xml:"root,attr"`
	Name               string              `xml:"name"`
	DocumentIdentifier *DocumentIdentifier `xml:"documentIdentifier"` // since format 4
	Versions           []SyntaxVersion     `xml:"version"`
}

// DocumentIdentifier is where the documents of a syntax have the value that is
// compared with the identifiers of the checks. Path is relative to the root
// element and uses the prefixes of Namespaces.
type DocumentIdentifier struct {
	Path       string          `xml:"path,attr"`
	Namespaces []PrefixBinding `xml:"namespace"`
}

// PrefixBinding binds a prefix.
type PrefixBinding struct {
	Prefix string `xml:"prefix,attr"`
	URI    string `xml:"uri,attr"`
}

// SyntaxVersion is a version of a syntax with the files of its official schema.
type SyntaxVersion struct {
	ID      string       `xml:"id,attr"`
	Schema  []SchemaFile `xml:"schema>file"`
	License License      `xml:"license"`
}

// SchemaFile is a file of a schema. The paths of all files together keep the
// references between them.
type SchemaFile struct {
	Path   string   `xml:"path,attr"`
	SHA256 string   `xml:"sha256,attr"`
	Entry  bool     `xml:"entry,attr"`
	URLs   []string `xml:"url"`
}

// Version returns the version with an id, or nil.
func (s Syntax) Version(id string) *SyntaxVersion {
	for i := range s.Versions {
		if s.Versions[i].ID == id {
			return &s.Versions[i]
		}
	}
	return nil
}

// Country says what is checked in a country for the documents of an
// application.
type Country struct {
	Code        string  `xml:"code,attr"` // ISO 3166-1 alpha-2
	Application string  `xml:"application,attr"`
	Usages      []Usage `xml:"usage"`
}

// Usage is a list of checks.
type Usage struct {
	ID     string     `xml:"id,attr"` // ALWAYS: for every document of the country
	Name   string     `xml:"name"`    // empty for ALWAYS
	Checks []CheckRef `xml:"check"`
}

// CheckRef names a check in any version.
type CheckRef struct {
	Ref string `xml:"ref,attr"`
}

// Check is one kind of check with all its versions.
type Check struct {
	ID          string       `xml:"id,attr"`
	Application string       `xml:"application,attr"` // since format 3
	MinEngine   string       `xml:"minEngine,attr"`
	Internal    bool         `xml:"internal,attr"` // only in releases
	Name        string       `xml:"name"`
	Description string       `xml:"description"`
	Identifiers []Identifier `xml:"identifier"`
	Versions    []Version    `xml:"version"`
}

// Identifier is a value of BT-24 and what it stands for.
type Identifier struct {
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

// Version is one published version of the rules of a check.
type Version struct {
	ID          string       `xml:"id,attr"`
	Published   string       `xml:"published,attr"`
	ValidFrom   string       `xml:"validFrom,attr"`
	ValidTo     string       `xml:"validTo,attr"`
	Status      string       `xml:"status,attr"`
	Reason      string       `xml:"reason"`
	Identifiers []Identifier `xml:"identifier"`
	Requires    []Requires   `xml:"requires"`
	Artifacts   []Artifact   `xml:"artifact"`
	License     License      `xml:"license"`
}

// Requires names one version of another check.
type Requires struct {
	Check   string `xml:"check,attr"`
	Version string `xml:"version,attr"`
}

// Artifact is a schema, Schematron or stylesheet. It has either a Download or
// an Archive with Files.
type Artifact struct {
	Type     string    `xml:"type,attr"`
	Syntax   string    `xml:"syntax,attr"` // separated by spaces
	Order    int       `xml:"order,attr"`
	Download *Download `xml:"download"`
	Archive  *Download `xml:"archive"`
	Files    []File    `xml:"file"`
}

// Source is the download of the artifact, a file or an archive.
func (a Artifact) Source() Download {
	if a.Archive != nil {
		return *a.Archive
	}
	if a.Download != nil {
		return *a.Download
	}
	return Download{}
}

// Syntaxes are the syntaxes the artifact applies to.
func (a Artifact) Syntaxes() []string { return strings.Fields(a.Syntax) }

// Download is content with one hash at one or more places.
type Download struct {
	SHA256 string   `xml:"sha256,attr"`
	URLs   []string `xml:"url"`
}

// File is a file inside an archive.
type File struct {
	Path   string `xml:"path,attr"`
	SHA256 string `xml:"sha256,attr"`
	Entry  bool   `xml:"entry,attr"`
}

// License is the licence of the artifacts of a version.
type License struct {
	SPDX string `xml:"spdx,attr"`
	URL  string `xml:"url,attr"`
}

// Release is the content of a release file, without its signature.
type Release struct {
	SchemaVersion  int           `xml:"schemaVersion,attr"`
	Major          int           `xml:"major,attr"`
	Number         int           `xml:"number,attr"`
	Issued         string        `xml:"issued,attr"`
	Commit         string        `xml:"commit,attr"`
	SupportedUntil string        `xml:"supportedUntil,attr"`
	Applications   []Application `xml:"application"`
	Syntaxes       []Syntax      `xml:"syntax"`
	Countries      []Country     `xml:"country"`
	Checks         []Check       `xml:"check"`
}

// Tag is the tag of the release, such as v6.0.
func (r Release) Tag() string { return Tag(r.Major, r.Number) }

// Tag is the tag of a release, such as v6.0.
func Tag(major, number int) string { return fmt.Sprintf("v%d.%d", major, number) }

// ParseTag reads a tag of the form v6.0.
func ParseTag(tag string) (major, number int, ok bool) {
	if n, err := fmt.Sscanf(tag, "v%d.%d", &major, &number); err != nil || n != 2 {
		return 0, 0, false
	}
	return major, number, major > 0 && number >= 0 && Tag(major, number) == tag
}

// IssuedTime is the time the release was built.
func (r Release) IssuedTime() (time.Time, error) { return time.Parse(TimeLayout, r.Issued) }

// Check returns the check with an id, or nil.
func (r Release) Check(id string) *Check { return Find(r.Checks, id) }

// Find returns the check with an id, or nil.
func Find(checks []Check, id string) *Check {
	for i := range checks {
		if checks[i].ID == id {
			return &checks[i]
		}
	}
	return nil
}

// FindApplication returns the application with an id, or nil.
func FindApplication(applications []Application, id string) *Application {
	for i := range applications {
		if applications[i].ID == id {
			return &applications[i]
		}
	}
	return nil
}

// FindSyntax returns the syntax with an id, or nil.
func FindSyntax(syntaxes []Syntax, id string) *Syntax {
	for i := range syntaxes {
		if syntaxes[i].ID == id {
			return &syntaxes[i]
		}
	}
	return nil
}

// Version returns the version with an id, or nil.
func (c Check) Version(id string) *Version {
	for i := range c.Versions {
		if c.Versions[i].ID == id {
			return &c.Versions[i]
		}
	}
	return nil
}

// ParseApplications reads an applications.xml that is valid against the schema.
func ParseApplications(doc []byte) ([]Application, error) {
	var a struct {
		XMLName      xml.Name      `xml:"urn:riep-tech:invoice-checker:updates:1 applications"`
		Applications []Application `xml:"application"`
	}
	err := decode(doc, &a)
	return a.Applications, err
}

// ParseSyntaxes reads a syntaxes.xml that is valid against the schema.
func ParseSyntaxes(doc []byte) ([]Syntax, error) {
	var s struct {
		XMLName  xml.Name `xml:"urn:riep-tech:invoice-checker:updates:1 syntaxes"`
		Syntaxes []Syntax `xml:"syntax"`
	}
	err := decode(doc, &s)
	return s.Syntaxes, err
}

// ParseCountries reads a countries.xml that is valid against the schema.
func ParseCountries(doc []byte) ([]Country, error) {
	var c struct {
		XMLName   xml.Name  `xml:"urn:riep-tech:invoice-checker:updates:1 countries"`
		Countries []Country `xml:"country"`
	}
	err := decode(doc, &c)
	return c.Countries, err
}

// ParseCheck reads a check.xml that is valid against the schema.
func ParseCheck(doc []byte) (Check, error) {
	var c struct {
		XMLName xml.Name `xml:"urn:riep-tech:invoice-checker:updates:1 check"`
		Check
	}
	err := decode(doc, &c)
	return c.Check, err
}

// ParseRelease reads a release file that is valid against the schema.
func ParseRelease(doc []byte) (Release, error) {
	var r struct {
		XMLName xml.Name `xml:"urn:riep-tech:invoice-checker:updates:1 updates"`
		Release
	}
	err := decode(doc, &r)
	return r.Release, err
}

func decode(doc []byte, v any) error {
	dec := xml.NewDecoder(strings.NewReader(string(doc)))
	if err := dec.Decode(v); err != nil {
		return err
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if _, ok := tok.(xml.StartElement); ok {
			return fmt.Errorf("more than one root element")
		}
	}
}
