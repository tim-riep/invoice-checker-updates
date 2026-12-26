// Package github reads and publishes the releases of a repository on GitHub.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tim-riep/invoice-checker-updates/internal/model"
)

const maxAsset = 64 << 20

// Client is a repository on GitHub.
type Client struct {
	API   string // https://api.github.com
	Repo  string // owner/name
	Token string
	HTTP  *http.Client
}

// New returns a client for owner/name.
func New(repo, token string) *Client {
	return &Client{API: "https://api.github.com", Repo: repo, Token: token, HTTP: &http.Client{Timeout: 2 * time.Minute}}
}

// Release is a release on GitHub.
type Release struct {
	ID        int64   `json:"id"`
	Tag       string  `json:"tag_name"`
	Draft     bool    `json:"draft"`
	UploadURL string  `json:"upload_url"`
	Assets    []Asset `json:"assets"`
}

// Asset is a file of a release.
type Asset struct {
	URL  string `json:"url"`
	Name string `json:"name"`
}

// Releases lists all releases; drafts only if the token may write.
func (c *Client) Releases(ctx context.Context) ([]Release, error) {
	return pages[Release](ctx, c, "/releases")
}

// Tags lists the names of all tags.
func (c *Client) Tags(ctx context.Context) ([]string, error) {
	tags, err := pages[struct{ Name string }](ctx, c, "/tags")
	var out []string
	for _, t := range tags {
		out = append(out, t.Name)
	}
	return out, err
}

func pages[T any](ctx context.Context, c *Client, path string) ([]T, error) {
	const size = 100
	var all []T
	for page := 1; ; page++ {
		var part []T
		if err := c.call(ctx, http.MethodGet, fmt.Sprintf("%s?per_page=%d&page=%d", path, size, page), nil, &part); err != nil {
			return nil, err
		}
		all = append(all, part...)
		if len(part) < size {
			return all, nil
		}
	}
}

// Asset downloads the one asset of a release.
func (c *Client) Asset(ctx context.Context, r Release) ([]byte, error) {
	if len(r.Assets) != 1 || r.Assets[0].Name != model.AssetName {
		return nil, fmt.Errorf("release %s must have exactly one asset, %s", r.Tag, model.AssetName)
	}
	return c.do(ctx, http.MethodGet, r.Assets[0].URL, "application/octet-stream", "", nil)
}

// Signed is a signed release file.
type Signed struct {
	Release model.Release
	Data    []byte
}

// Publish publishes releases, given with the highest major first. It makes
// drafts of all and publishes them only once every draft is complete.
//
// It can be run again after it was interrupted: drafts left behind are
// replaced, and releases that are out already are kept if they are the same
// file. A different file under the same or a lower number is refused.
func (c *Client) Publish(ctx context.Context, files []Signed, log io.Writer) error {
	existing, err := c.Releases(ctx)
	if err != nil {
		return err
	}
	out := map[string]bool{}
	for _, f := range files {
		for _, r := range existing {
			major, number, ok := model.ParseTag(r.Tag)
			if r.Draft || !ok || major != f.Release.Major || number < f.Release.Number {
				continue
			}
			if number > f.Release.Number {
				return fmt.Errorf("%s is out already, %s is too old: start a new run", r.Tag, f.Release.Tag())
			}
			data, err := c.Asset(ctx, r)
			if err != nil {
				return err
			}
			if !bytes.Equal(data, f.Data) {
				return fmt.Errorf("%s is out already with other content: start a new run", r.Tag)
			}
			out[r.Tag] = true
		}
	}
	latest := 0
	for _, r := range existing {
		major, _, ok := model.ParseTag(r.Tag)
		if !ok {
			continue
		}
		if !r.Draft {
			latest = max(latest, major)
			continue
		}
		fmt.Fprintf(log, "delete the draft %s of an earlier run\n", r.Tag)
		if err := c.call(ctx, http.MethodDelete, fmt.Sprintf("/releases/%d", r.ID), nil, nil); err != nil {
			return err
		}
	}

	drafts := map[string]Release{}
	for _, f := range files {
		latest = max(latest, f.Release.Major)
		if tag := f.Release.Tag(); !out[tag] {
			if drafts[tag], err = c.draft(ctx, f); err != nil {
				return fmt.Errorf("draft %s: %w", tag, err)
			}
			fmt.Fprintf(log, "draft %s is complete\n", tag)
		}
	}
	for _, f := range files {
		tag := f.Release.Tag()
		if out[tag] {
			fmt.Fprintf(log, "%s is out already\n", tag)
			continue
		}
		makeLatest := "false"
		if f.Release.Major == latest {
			makeLatest = "true"
		}
		change := map[string]any{"draft": false, "make_latest": makeLatest}
		if err := c.call(ctx, http.MethodPatch, fmt.Sprintf("/releases/%d", drafts[tag].ID), change, nil); err != nil {
			return fmt.Errorf("publish %s: %w", tag, err)
		}
		fmt.Fprintf(log, "%s is out\n", tag)
	}
	return nil
}

// draft makes a draft with its asset and reads the asset back.
func (c *Client) draft(ctx context.Context, f Signed) (Release, error) {
	var r Release
	err := c.call(ctx, http.MethodPost, "/releases", map[string]any{
		"tag_name": f.Release.Tag(), "name": f.Release.Tag(), "target_commitish": f.Release.Commit,
		"body": notes(f.Release), "draft": true,
	}, &r)
	if err != nil {
		return r, err
	}
	upload, _, _ := strings.Cut(r.UploadURL, "{")
	data, err := c.do(ctx, http.MethodPost, upload+"?name="+url.QueryEscape(model.AssetName), "application/vnd.github+json", "application/xml", f.Data)
	if err != nil {
		return r, err
	}
	var asset Asset
	if err := json.Unmarshal(data, &asset); err != nil {
		return r, err
	}
	back, err := c.Asset(ctx, Release{Tag: r.Tag, Assets: []Asset{asset}})
	if err != nil {
		return r, err
	}
	if !bytes.Equal(back, f.Data) {
		return r, errors.New("the uploaded asset differs")
	}
	return r, nil
}

func notes(r model.Release) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Major %d, number %d, built from %s.\n\n", r.Major, r.Number, r.Commit)
	if r.SupportedUntil != "" {
		fmt.Fprintf(&b, "Major %d is maintained until %s.\n\n", r.Major, r.SupportedUntil)
	}
	for _, c := range r.Checks {
		if !c.Internal {
			fmt.Fprintf(&b, "- `%s`: %s\n", c.ID, c.Name)
		}
	}
	return b.String()
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	data, err := c.do(ctx, method, c.API+"/repos/"+c.Repo+path, "application/vnd.github+json", "application/json", body)
	if err != nil || out == nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func (c *Client) do(ctx context.Context, method, link, accept, contentType string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, link, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token) // not sent on to other hosts
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAsset+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("%s %s: status %d: %.300s", method, req.URL.Path, resp.StatusCode, data)
	}
	if len(data) > maxAsset {
		return nil, fmt.Errorf("%s: answer too large", req.URL.Path)
	}
	return data, nil
}
