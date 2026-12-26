package xsd

import (
	"strings"
	"testing"

	"github.com/tim-riep/invoice-checker-updates/internal/model"
	"github.com/tim-riep/invoice-checker-updates/internal/testkit"
)

const good = `<check xmlns="urn:riep-tech:invoice-checker:updates:1" id="a" application="invoice" minEngine="1.0">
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
		"no application":           {` application="invoice"`, ``},
		"id":                       {`id="a"`, `id="A/b"`},
		"namespace":                {`updates:1`, `updates:2`},
		"date":                     {`validFrom="2026-01-01"`, `validFrom="2026-02-30"`},
		"date with zone":           {`validFrom="2026-01-01"`, `validFrom="2026-01-01Z"`},
		"no validFrom":             {`validFrom="2026-01-01"`, ``},
		"http":                     {`https://example.com/a`, `http://example.com/a`},
		"hash in capitals":         {`sha256="a`, `sha256="A`},
		"syntax":                   {`ubl-invoice cii`, `UBL`},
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
	r.Checks[0].Internal, r.Countries = true, nil
	r.SupportedUntil = "2026-08-15"
	if err := Release(r.Bytes()); err != nil {
		t.Fatal(err)
	}
	r.Commit = "main"
	if Release(r.Bytes()) == nil {
		t.Error("a branch was accepted as commit")
	}
}

func TestReleaseCountries(t *testing.T) {
	r := testkit.Release(1, 0, testkit.Now)
	doc := string(r.Bytes())
	for name, change := range map[string][2]string{
		"code":                  {`code="DE"`, `code="de"`},
		"undefined application": {`<country code="DE" application="invoice"`, `<country code="DE" application="x"`},
		"no application":        {`<country code="DE" application="invoice"`, `<country code="DE"`},
		"undefined check":       {`<check ref="a"/>`, `<check ref="b"/>`},
		"internal check":        {`<check id="a"`, `<check internal="true" id="a"`},
		"check twice":           {`<check ref="a"/>`, `<check ref="a"/><check ref="a"/>`},
		"no check":              {`<check ref="a"/>`, ``},
		"country twice":         {`<country `, `<country code="DE" application="invoice"/><country `},
		"usage twice":           {`<usage id="x">`, `<usage id="ALWAYS">`},
		"usage without name":    {`<name>X</name>`, ``},
		"ALWAYS with name":      {`<usage id="ALWAYS">`, `<usage id="ALWAYS"><name>X</name>`},
		"usage in capitals":     {`<usage id="x">`, `<usage id="X">`},
	} {
		if !strings.Contains(doc, change[0]) {
			t.Fatalf("%s: nothing to change", name)
		}
		if Release([]byte(strings.Replace(doc, change[0], change[1], 1))) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, usages := range map[string][]model.Usage{"no usage": nil, "no ALWAYS": r.Countries[0].Usages[1:]} {
		r.Countries[0].Usages = usages
		if err := Release(r.Bytes()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	r.Countries = nil
	if err := Release(r.Bytes()); err != nil {
		t.Errorf("no country: %v", err)
	}
}

func TestReleaseSyntaxes(t *testing.T) {
	r := testkit.Release(1, 0, testkit.Now)
	doc := string(r.Bytes())
	for name, change := range map[string][2]string{
		"undefined":                       {`syntax="cii"`, `syntax="ubl-invoice"`},
		"one undefined":                   {`syntax="cii"`, `syntax="cii ubl-invoice"`},
		"format 1":                        {`schemaVersion="4"`, `schemaVersion="1"`},
		"format 2":                        {`schemaVersion="4"`, `schemaVersion="2"`},
		"application of syntax undefined": {`<syntax id="cii" application="invoice"`, `<syntax id="cii" application="x"`},
		"application of check undefined":  {`<check id="a" application="invoice"`, `<check id="a" application="x"`},
		"syntax without application":      {`<syntax id="cii" application="invoice"`, `<syntax id="cii"`},
		"check without application":       {`<check id="a" application="invoice"`, `<check id="a"`},
		"application twice":               {`<syntax `, `<application id="invoice"><name>a</name><description>b</description></application><syntax `},
		"syntax of another application":   {`<syntax id="cii" application="invoice"`, `<application id="x"><name>a</name><description>b</description></application><syntax id="cii" application="x"`},
		"format 3":                        {`schemaVersion="4"`, `schemaVersion="3"`},
		"identifier of the document":      {`<documentIdentifier path="x:Context/x:ID">`, `<documentIdentifier>`},
		"path from the root":              {`path="x:Context/x:ID"`, `path="/x:Context/x:ID"`},
		"path without prefix":             {`path="x:Context/x:ID"`, `path="x:Context/ID"`},
		"path with a condition":           {`path="x:Context/x:ID"`, `path="x:Context[1]/x:ID"`},
		"prefix not bound":                {`path="x:Context/x:ID"`, `path="x:Context/y:ID"`},
		"prefix bound twice":              {`<namespace prefix="x"`, `<namespace prefix="x" uri="urn:y"/><namespace prefix="x"`},
		"no root element":                 {` root="Invoice"`, ``},
		"two entries":                     {`<file path="common/b.xsd"`, `<file entry="true" path="common/b.xsd"`},
		"no entry":                        {` entry="true"`, ``},
		"no schema":                       {`<schema>`, `<noschema>`},
		"hash in capitals":                {`sha256="a`, `sha256="A`},
	} {
		if !strings.Contains(doc, change[0]) {
			t.Fatalf("%s: nothing to change", name)
		}
		if Release([]byte(strings.Replace(doc, change[0], change[1], 1))) == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	r.Syntaxes[0].DocumentIdentifier = nil
	if Release(r.Bytes()) == nil {
		t.Error("format 4 was accepted without the identifier of the documents")
	}
	r.SchemaVersion = 3
	if Release(r.Bytes()) == nil {
		t.Error("format 3 was accepted with a country")
	}
	r.Countries = nil
	if err := Release(r.Bytes()); err != nil {
		t.Error(err)
	}
	// Files in format 2 have no applications, in format 1 no syntaxes either.
	r.SchemaVersion, r.Applications = 2, nil
	r.Syntaxes[0].Application, r.Checks[0].Application = "", ""
	if err := Release(r.Bytes()); err != nil {
		t.Error(err)
	}
	r.SchemaVersion, r.Syntaxes = 1, nil
	if err := Release(r.Bytes()); err != nil {
		t.Error(err)
	}
	r.Checks[0].Versions[0].Artifacts[0].Syntax = "cii other"
	if Release(r.Bytes()) == nil {
		t.Error("an unknown syntax was accepted in format 1")
	}
	r.SchemaVersion = 2
	if Release(r.Bytes()) == nil {
		t.Error("format 2 was accepted without definitions")
	}
}
