package catalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tim-riep/invoice-checker-updates/internal/rules"
)

func TestRepository(t *testing.T) {
	checks, err := Load("../../checks")
	if err != nil {
		t.Fatal(err)
	}
	applications, err := LoadApplications("../../applications.xml")
	if err != nil {
		t.Fatal(err)
	}
	syntaxes, err := LoadSyntaxes("../../syntaxes.xml")
	if err != nil {
		t.Fatal(err)
	}
	countries, err := LoadCountries("../../countries.xml")
	if err != nil {
		t.Fatal(err)
	}
	if err := rules.Validate(applications, syntaxes, countries, checks, nil); err != nil {
		t.Error(err)
	}
}

func TestLayout(t *testing.T) {
	doc, err := os.ReadFile("../../checks/en16931/check.xml")
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"other/check.xml":    "not the name of the directory",
		"en16931/other.xml":  "exactly one file",
		"check.xml":          "only directories",
		"en16931/x/file.xsd": "exactly one file",
	} {
		dir := t.TempDir()
		file := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, doc, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", path, err, want)
		}
	}
}
