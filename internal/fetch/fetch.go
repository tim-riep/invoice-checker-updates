// Package fetch downloads artifacts and compares them with their hashes. All
// content stays in memory; archives are never unpacked to disk.
package fetch

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/tim-riep/invoice-checker-updates/internal/model"
	"github.com/tim-riep/invoice-checker-updates/internal/rules"
)

// Limits bound what a download may cost.
type Limits struct {
	Download int64 // bytes of one download
	File     int64 // unpacked bytes of one file in an archive
	Archive  int64 // unpacked bytes of all files in an archive
	Entries  int   // files in an archive
}

// DefaultLimits leave room above the largest artifacts known today.
var DefaultLimits = Limits{Download: 64 << 20, File: 32 << 20, Archive: 256 << 20, Entries: 5000}

// Fetcher downloads and checks artifacts.
type Fetcher struct {
	Client  *http.Client
	Limits  Limits
	Retries int
	// Wait is the pause before the first retry; it doubles each time.
	Wait time.Duration
}

// New returns a Fetcher with timeouts that follows redirects over https only.
func New() *Fetcher {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 30 * time.Second
	return &Fetcher{
		Client: &http.Client{Transport: t, Timeout: 2 * time.Minute, CheckRedirect: httpsOnly},
		Limits: DefaultLimits, Retries: 2, Wait: 2 * time.Second,
	}
}

func httpsOnly(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("redirect to %s leaves https", req.URL.Redacted())
	}
	return nil
}

// statusError is an answer other than 200.
type statusError struct {
	url    string
	status int
}

func (e *statusError) Error() string {
	return fmt.Sprintf("%s: status %d %s", e.url, e.status, http.StatusText(e.status))
}

// Get downloads a link, up to the limit, and tries again after errors that
// may pass.
func (f *Fetcher) Get(ctx context.Context, url string) ([]byte, error) {
	wait := f.Wait
	for try := 0; ; try++ {
		data, err := f.get(ctx, url)
		if err == nil || try >= f.Retries || !temporary(err) {
			return data, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
			wait *= 2
		}
	}
}

func temporary(err error) bool {
	var s *statusError
	if errors.As(err, &s) {
		return s.status >= 500 || s.status == http.StatusTooManyRequests || s.status == http.StatusRequestTimeout
	}
	return !errors.Is(err, errTooLarge)
}

var errTooLarge = errors.New("larger than allowed")

func (f *Fetcher) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "invoice-checker-updates")
	resp, err := f.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &statusError{url, resp.StatusCode}
	}
	data, err := readAll(resp.Body, f.Limits.Download)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", url, err)
	}
	return data, nil
}

func readAll(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(data)) > limit {
		return nil, fmt.Errorf("%w, %d bytes", errTooLarge, limit)
	}
	return data, err
}

// Hash is the SHA-256 of data in hexadecimal.
func Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Check downloads every link of every syntax and of every version that is not
// withdrawn and compares the content. It reports all problems, not only the first, and
// writes a line per link to log.
func (f *Fetcher) Check(ctx context.Context, syntaxes []model.Syntax, checks []model.Check, log io.Writer) error {
	var errs []error
	done := map[string][]byte{}
	get := func(url string) ([]byte, error) {
		if data, ok := done[url]; ok {
			return data, nil
		}
		data, err := f.Get(ctx, url)
		if err == nil {
			done[url] = data
		}
		return data, err
	}
	check := func(name string, artifacts []model.Artifact, license string) {
		report := func(url string, err error) {
			state := "ok"
			if err != nil {
				state = "FAILED: " + err.Error()
				errs = append(errs, fmt.Errorf("%s: %w", name, err))
			}
			fmt.Fprintf(log, "%s: %s %s\n", name, url, state)
		}
		for _, a := range artifacts {
			for _, url := range a.Source().URLs {
				data, err := get(url)
				if err == nil {
					err = f.artifact(a, data)
				}
				report(url, err)
			}
		}
		data, err := get(license)
		if err == nil && len(bytes.TrimSpace(data)) == 0 {
			err = errors.New("the licence is empty")
		}
		report(license, err)
	}
	for _, s := range syntaxes {
		for _, v := range s.Versions {
			var files []model.Artifact
			for _, file := range v.Schema {
				files = append(files, model.Artifact{Download: &model.Download{SHA256: file.SHA256, URLs: file.URLs}})
			}
			check("syntax "+s.ID+" "+v.ID, files, v.License.URL)
		}
	}
	for _, c := range checks {
		for _, v := range c.Versions {
			if v.Status != model.Withdrawn {
				check(c.ID+" "+v.ID, v.Artifacts, v.License.URL)
			}
		}
	}
	return errors.Join(errs...)
}

func (f *Fetcher) artifact(a model.Artifact, data []byte) error {
	if got, want := Hash(data), a.Source().SHA256; got != want {
		return fmt.Errorf("SHA-256 is %s, expected %s", got, want)
	}
	if a.Archive == nil {
		return nil
	}
	want := map[string]string{}
	for _, file := range a.Files {
		want[file.Path] = file.SHA256
	}
	files, err := f.Unzip(data, func(path string) bool { return want[path] != "" })
	if err != nil {
		return err
	}
	var errs []error
	for _, file := range a.Files {
		content, ok := files[file.Path]
		if !ok {
			errs = append(errs, fmt.Errorf("%s is not in the archive", file.Path))
		} else if got := Hash(content); got != file.SHA256 {
			errs = append(errs, fmt.Errorf("%s: SHA-256 is %s, expected %s", file.Path, got, file.SHA256))
		}
	}
	return errors.Join(errs...)
}

// Unzip returns the files of an archive that want selects. It refuses the
// whole archive if any path could leave it, a path occurs twice, a link is in
// it or it unpacks to more than allowed, whatever its directory claims.
func (f *Fetcher) Unzip(data []byte, want func(path string) bool) (map[string][]byte, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	if len(z.File) > f.Limits.Entries {
		return nil, fmt.Errorf("archive has %d entries, allowed are %d", len(z.File), f.Limits.Entries)
	}
	out := map[string][]byte{}
	seen := map[string]bool{}
	left := f.Limits.Archive
	for _, e := range z.File {
		dir := e.FileInfo().IsDir()
		if !rules.SafePath(strings.TrimSuffix(e.Name, "/")) {
			return nil, fmt.Errorf("archive has the unsafe path %q", e.Name)
		}
		if seen[e.Name] {
			return nil, fmt.Errorf("archive has %q twice", e.Name)
		}
		seen[e.Name] = true
		if dir {
			continue
		}
		if !e.Mode().IsRegular() {
			return nil, fmt.Errorf("archive has %q, which is not a regular file", e.Name)
		}
		if e.UncompressedSize64 > uint64(max(left, 0)) {
			return nil, fmt.Errorf("archive unpacks to more than %d bytes", f.Limits.Archive)
		}
		left -= int64(e.UncompressedSize64)
		if !want(e.Name) {
			continue
		}
		// archive/zip fails if a file is longer than its directory entry says.
		r, err := e.Open()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name, err)
		}
		content, err := readAll(r, f.Limits.File)
		r.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name, err)
		}
		out[e.Name] = content
	}
	return out, nil
}

// Describe downloads a link and returns the artifact it would be in check.xml:
// for an archive with the named files, or all if none is named.
func (f *Fetcher) Describe(ctx context.Context, url string, only []string) (model.Artifact, error) {
	if err := rules.CheckURL(url); err != nil {
		return model.Artifact{}, err
	}
	data, err := f.Get(ctx, url)
	if err != nil {
		return model.Artifact{}, err
	}
	source := &model.Download{SHA256: Hash(data), URLs: []string{url}}
	a := model.Artifact{Type: "TODO", Syntax: "TODO", Order: 1}
	if !bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		if len(only) > 0 {
			return a, errors.New("not an archive, it has no files to name")
		}
		a.Download = source
		return a, nil
	}
	a.Archive = source
	files, err := f.Unzip(data, func(path string) bool { return len(only) == 0 || slices.Contains(only, path) })
	if err != nil {
		return a, err
	}
	for path, content := range files {
		a.Files = append(a.Files, model.File{Path: path, SHA256: Hash(content), Entry: len(files) == 1})
	}
	slices.SortFunc(a.Files, func(a, b model.File) int { return strings.Compare(a.Path, b.Path) })
	for _, path := range only {
		if _, ok := files[path]; !ok {
			return a, fmt.Errorf("%s is not in the archive", path)
		}
	}
	return a, nil
}
