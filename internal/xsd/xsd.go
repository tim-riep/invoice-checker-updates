// Package xsd validates check and release documents against the schemas of
// this repository.
package xsd

import (
	"fmt"
	"strings"
	"sync"

	"github.com/tim-riep/go-xslt/engine"

	"github.com/tim-riep/invoice-checker-updates/schema"
)

var (
	check = sync.OnceValues(func() (*engine.Schema, error) {
		return compile(schema.Check)
	})
	applications = sync.OnceValues(func() (*engine.Schema, error) {
		return compile(schema.Applications, schema.Check)
	})
	syntaxes = sync.OnceValues(func() (*engine.Schema, error) {
		return compile(schema.Syntaxes, schema.Check)
	})
	countries = sync.OnceValues(func() (*engine.Schema, error) {
		return compile(schema.Countries, schema.Check)
	})
	release = sync.OnceValues(func() (*engine.Schema, error) {
		return compile(schema.Release, schema.Check)
	})
)

// Check validates a check.xml.
func Check(doc []byte) error { return validate(check, doc) }

// Applications validates an applications.xml.
func Applications(doc []byte) error { return validate(applications, doc) }

// Syntaxes validates a syntaxes.xml.
func Syntaxes(doc []byte) error { return validate(syntaxes, doc) }

// Countries validates a countries.xml.
func Countries(doc []byte) error { return validate(countries, doc) }

// Release validates a release file, with or without its signature.
func Release(doc []byte) error { return validate(release, doc) }

func compile(schemas ...string) (*engine.Schema, error) {
	s, diags := engine.CompileSchema(engine.ValidateRequest{Schemas: schemas, Version: engine.XSD11})
	if s == nil {
		return nil, fmt.Errorf("compile schema: %s", text(diags))
	}
	return s, nil
}

func validate(get func() (*engine.Schema, error), doc []byte) error {
	s, err := get()
	if err != nil {
		return err
	}
	if r := s.Validate(engine.InstanceRequest{Instance: string(doc)}); !r.Valid {
		return fmt.Errorf("not valid against the schema: %s", text(r.Diagnostics))
	}
	return nil
}

func text(diags []engine.Diagnostic) string {
	var out []string
	for _, d := range diags {
		if d.Severity == engine.SeverityError {
			out = append(out, fmt.Sprintf("line %d: %s", d.Line, d.Message))
		}
	}
	return strings.Join(out, "; ")
}
