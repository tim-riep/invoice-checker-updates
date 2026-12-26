package xsd

import (
	"strings"
	"testing"

	"github.com/tim-riep/invoice-checker-updates/internal/testkit"
)

const good = `<check xmlns="urn:riep-tech:invoice-checker:updates:1" id="a" minEngine="1.0">
  <name>A</name>
  <description>B</description>
  <identifier type="CORE">urn:a</identifier>
  <version id="1" published="2026-01-01" validFrom="2026-01-01" status="active">
    <artifact type="xslt" syntax="ubl-invoice cii" order="1">
      <archive sha256="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"><url>https://example.com/a</url></archive>
      <file path="a" sha256="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" entry="true"/>
    </artifact>
    <license url="https://example.com/l"/>
  </version>
</check>`

func TestCheck(t *testing.T) {
	if err := Check([]byte(good)); err != nil {
		t.Fatal(err)
	}
	withdrawn := strings.Replace(good, `status="active">`, `status="withdrawn"><reason>wrong</reason>`, 1)
	if err := Check([]byte(withdrawn)); err != nil {
		t.Error(err)
	}
	for name, change := range map[string][2]string{
		"withdrawn without reason": {`status="active"`, `status="withdrawn"`},
		"reason while active":      {`status="active">`, `status="active"><reason>x</reason>`},
		"internal in the source":   {`id="a"`, `id="a" internal="true"`},
		"id":                       {`id="a"`, `id="A/b"`},
		"namespace":                {`updates:1`, `updates:2`},
		"date":                     {`validFrom="2026-01-01"`, `validFrom="2026-02-30"`},
		"date with zone":           {`validFrom="2026-01-01"`, `validFrom="2026-01-01Z"`},
		"no validFrom":             {`validFrom="2026-01-01"`, ``},
		"http":                     {`https://example.com/a`, `http://example.com/a`},
		"hash in capitals":         {`sha256="a`, `sha256="A`},
		"syntax":                   {`ubl-invoice cii`, `ubl`},
		"no syntax":                {`ubl-invoice cii`, ``},
		"space in identifier":      {`>urn:a<`, `> urn:a<`},
		"unknown element":          {`<name>`, `<x/><name>`},
		"archive without files":    {`<file `, `<nofile `},
	} {
		if !strings.Contains(good, change[0]) {
			t.Fatalf("%s: nothing to change", name)
		}
		if Check([]byte(strings.Replace(good, change[0], change[1], 1))) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRelease(t *testing.T) {
	r := testkit.Release(1, 0, testkit.Now)
	r.Checks[0].Internal = true
	r.SupportedUntil = "2026-08-15"
	if err := Release(r.Bytes()); err != nil {
		t.Fatal(err)
	}
	r.Commit = "main"
	if Release(r.Bytes()) == nil {
		t.Error("a branch was accepted as commit")
	}
}
