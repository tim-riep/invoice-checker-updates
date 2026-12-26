// Package catalog reads the checks of the repository.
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
