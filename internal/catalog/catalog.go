// Package catalog reads the checks and definitions of the repository.
package catalog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tim-riep/invoice-checker-updates/internal/model"
	"github.com/tim-riep/invoice-checker-updates/internal/xsd"
)

// FileName is the one file of a check directory.
const FileName = "check.xml"

// LoadApplications reads and validates the definitions of the applications.
func LoadApplications(file string) ([]model.Application, error) {
	return definitions(file, xsd.Applications, model.ParseApplications)
}

// LoadSyntaxes reads and validates the definitions of the syntaxes.
func LoadSyntaxes(file string) ([]model.Syntax, error) {
	return definitions(file, xsd.Syntaxes, model.ParseSyntaxes)
}

// LoadCountries reads and validates the definitions of the countries.
func LoadCountries(file string) ([]model.Country, error) {
	return definitions(file, xsd.Countries, model.ParseCountries)
}

func definitions[T any](file string, validate func([]byte) error, parse func([]byte) ([]T, error)) ([]T, error) {
	doc, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if err := validate(doc); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	out, err := parse(doc)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return out, nil
}

// Load reads and validates dir/<id>/check.xml for every directory in dir.
func Load(dir string) ([]model.Check, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var checks []model.Check
	var errs []error
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if !e.IsDir() {
			errs = append(errs, fmt.Errorf("%s: only directories with a %s belong here", path, FileName))
			continue
		}
		c, err := read(path)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		checks = append(checks, c)
	}
	if len(errs) == 0 && len(checks) == 0 {
		errs = append(errs, fmt.Errorf("%s: no checks", dir))
	}
	return checks, errors.Join(errs...)
}

func read(dir string) (model.Check, error) {
	fail := func(err error) (model.Check, error) {
		return model.Check{}, fmt.Errorf("%s: %w", dir, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return fail(err)
	}
	if len(files) != 1 || files[0].Name() != FileName || !files[0].Type().IsRegular() {
		return fail(fmt.Errorf("must hold exactly one file, %s", FileName))
	}
	doc, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		return fail(err)
	}
	if err := xsd.Check(doc); err != nil {
		return fail(err)
	}
	c, err := model.ParseCheck(doc)
	if err != nil {
		return fail(err)
	}
	if c.ID != filepath.Base(dir) {
		return fail(fmt.Errorf("id %q is not the name of the directory", c.ID))
	}
	return c, nil
}
