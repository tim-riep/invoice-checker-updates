package fetch

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/tim-riep/invoice-checker-updates/internal/model"
)

// web answers requests without a network.
type web map[string][]byte

func (w web) RoundTrip(req *http.Request) (*http.Response, error) {
	body, ok := w[req.URL.String()]
	status := http.StatusOK
	if !ok {
		status = http.StatusNotFound
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body)), Request: req}, nil
}

func fetcher(w http.RoundTripper) *Fetcher {
	return &Fetcher{Client: &http.Client{Transport: w, CheckRedirect: httpsOnly},
		Limits: Limits{Download: 10_000, File: 1000, Archive: 5000, Entries: 5}}
}

type entry struct {
	name, content string
	link          bool
}

func archive(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.link {
			h.SetMode(0o777 | 1<<27) // fs.ModeSymlink
		}
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, e.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

const (
	zipURL     = "https://github.com/o/r/releases/download/v1/a.zip"
	licenseURL = "https://github.com/o/r/releases/download/v1/LICENSE"
)

func TestCheck(t *testing.T) {
	good := archive(t, entry{name: "a.xslt", content: "rules"}, entry{name: "other", content: "x"})
	c := func() model.Check {
		return model.Check{ID: "a", Versions: []model.Version{{ID: "1", Status: model.Active,
			Artifacts: []model.Artifact{{Archive: &model.Download{SHA256: Hash(good), URLs: []string{zipURL}},
				Files: []model.File{{Path: "a.xslt", SHA256: Hash([]byte("rules")), Entry: true}}}},
			License: model.License{URL: licenseURL}}}}
	}
	full := web{zipURL: good, licenseURL: []byte("text")}
	run := func(w web, c model.Check) error {
		return fetcher(w).Check(context.Background(), nil, []model.Check{c}, io.Discard)
	}
	if err := run(full, c()); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		web    web
		change func(*model.Version)
	}{
		"archive hash":   {web{zipURL: append([]byte{}, append(good, 0)...), licenseURL: []byte("x")}, nil},
		"file hash":      {full, func(v *model.Version) { v.Artifacts[0].Files[0].SHA256 = Hash(nil) }},
		"missing file":   {full, func(v *model.Version) { v.Artifacts[0].Files[0].Path = "b.xslt" }},
		"dead link":      {web{licenseURL: []byte("x")}, nil},
		"dead second":    {full, func(v *model.Version) { v.Artifacts[0].Archive.URLs = []string{zipURL, zipURL + "2"} }},
		"no licence":     {web{zipURL: good}, nil},
		"empty licence":  {web{zipURL: good, licenseURL: nil}, nil},
		"large download": {web{zipURL: make([]byte, 10_001), licenseURL: []byte("x")}, nil},
	} {
		check := c()
		if tt.change != nil {
			tt.change(&check.Versions[0])
		}
		if run(tt.web, check) == nil {
			t.Errorf("%s: accepted", name)
		}
		check.Versions[0].Status = model.Withdrawn
		if err := run(tt.web, check); err != nil {
			t.Errorf("%s: a withdrawn version was checked: %v", name, err)
		}
	}
}

func TestCheckSyntaxes(t *testing.T) {
	const main, common = "https://example.com/a.xsd", "https://example.com/b.xsd"
	syntax := model.Syntax{ID: "a", Versions: []model.SyntaxVersion{{ID: "1", License: model.License{URL: licenseURL},
		Schema: []model.SchemaFile{
			{Path: "a.xsd", SHA256: Hash([]byte("main")), URLs: []string{main}, Entry: true},
			{Path: "b.xsd", SHA256: Hash([]byte("common")), URLs: []string{common}}}}}}
	for name, tt := range map[string]struct {
		web web
		ok  bool
	}{
		"good":       {web{main: []byte("main"), common: []byte("common"), licenseURL: []byte("text")}, true},
		"hash":       {web{main: []byte("main"), common: []byte("other"), licenseURL: []byte("text")}, false},
		"dead link":  {web{main: []byte("main"), licenseURL: []byte("text")}, false},
		"no licence": {web{main: []byte("main"), common: []byte("common")}, false},
	} {
		if err := fetcher(tt.web).Check(context.Background(), []model.Syntax{syntax}, nil, io.Discard); (err == nil) != tt.ok {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestUnzipRefuses(t *testing.T) {
	lying := archive(t, entry{name: "a", content: strings.Repeat("0", 900)})
	// The directory at the end claims 1 byte instead of 900.
	i := bytes.LastIndex(lying, []byte("PK\x01\x02"))
	copy(lying[i+24:], []byte{1, 0, 0, 0})

	for name, data := range map[string][]byte{
		"not a zip":     []byte("PK\x03\x04 broken"),
		"parent":        archive(t, entry{name: "../a"}),
		"absolute":      archive(t, entry{name: "/a"}),
		"backslash":     archive(t, entry{name: `x\..\..\a`}),
		"inner parent":  archive(t, entry{name: "x/../../a"}),
		"link":          archive(t, entry{name: "a", content: "/etc/passwd", link: true}),
		"twice":         archive(t, entry{name: "a"}, entry{name: "a"}),
		"many entries":  archive(t, entry{name: "1"}, entry{name: "2"}, entry{name: "3"}, entry{name: "4"}, entry{name: "5"}, entry{name: "6"}),
		"large file":    archive(t, entry{name: "a", content: strings.Repeat("0", 1001)}),
		"large archive": archive(t, entry{name: "1", content: strings.Repeat("0", 3000)}, entry{name: "2", content: strings.Repeat("0", 3000)}),
		"lying size":    lying,
	} {
		_, err := fetcher(nil).Unzip(data, func(p string) bool { return p == "a" })
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

type status int

func (s *status) RoundTrip(req *http.Request) (*http.Response, error) {
	*s++
	return &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{}, Body: http.NoBody, Request: req}, nil
}

func TestRetries(t *testing.T) {
	var calls status
	f := fetcher(&calls)
	f.Retries = 2
	if _, err := f.Get(context.Background(), zipURL); err == nil || calls != 3 {
		t.Errorf("%d calls, %v", calls, err)
	}
}

func TestRedirectStaysOnHTTPS(t *testing.T) {
	u, _ := url.Parse("http://example.com/")
	if httpsOnly(&http.Request{URL: u}, nil) == nil {
		t.Error("followed a redirect to http")
	}
}

func TestDescribe(t *testing.T) {
	f := fetcher(web{zipURL: archive(t, entry{name: "x/a.xslt", content: "rules"}, entry{name: "b"})})
	a, err := f.Describe(context.Background(), zipURL, []string{"x/a.xslt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Files) != 1 || a.Files[0].SHA256 != Hash([]byte("rules")) || !a.Files[0].Entry {
		t.Errorf("got %+v", a)
	}
	if _, err := f.Describe(context.Background(), zipURL, []string{"c"}); err == nil {
		t.Error("missing file accepted")
	}
	if _, err := f.Describe(context.Background(), "https://github.com/o/r/archive/main.zip", nil); err == nil {
		t.Error("source archive accepted")
	}
	if temporary(errTooLarge) || !temporary(errors.New("reset")) {
		t.Error("wrong errors are tried again")
	}
}
