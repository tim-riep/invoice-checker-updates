package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tim-riep/invoice-checker-updates/internal/model"
)

// server plays the releases of GitHub. It fails every writing request after
// the first left ones, like a run that is cut off.
type server struct {
	*httptest.Server
	releases []*Release
	latest   string
	assets   map[string][]byte
	left     int
	nextID   int64
}

func newServer(t *testing.T) *server {
	s := &server{assets: map[string][]byte{}, left: 1000}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.Close)
	return s
}

func (s *server) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		if s.left == 0 {
			http.Error(w, "cut off", http.StatusServiceUnavailable)
			return
		}
		s.left--
	}
	answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	body, _ := io.ReadAll(r.Body)
	path := strings.TrimPrefix(r.URL.Path, "/repos/o/r")
	var id int64
	_, _ = fmt.Sscanf(path, "/releases/%d", &id)
	index := -1
	for i, rel := range s.releases {
		if rel.ID == id {
			index = i
		}
	}
	switch {
	case r.Method == http.MethodGet && path == "/releases":
		answer(s.releases)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/assets/"):
		_, _ = w.Write(s.assets[path])
	case r.Method == http.MethodPost && path == "/releases":
		s.nextID++
		rel := &Release{ID: s.nextID, UploadURL: fmt.Sprintf("%s/repos/o/r/releases/%d/upload{?name,label}", s.URL, s.nextID)}
		_ = json.Unmarshal(body, rel)
		s.releases = append(s.releases, rel)
		answer(rel)
	case index < 0:
		http.NotFound(w, r)
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/upload"):
		asset := fmt.Sprintf("/assets/%d", id)
		s.assets[asset] = body
		a := Asset{Name: r.URL.Query().Get("name"), URL: s.URL + "/repos/o/r" + asset}
		s.releases[index].Assets = append(s.releases[index].Assets, a)
		answer(a)
	case r.Method == http.MethodPatch:
		var change struct {
			Latest string `json:"make_latest"`
		}
		_ = json.Unmarshal(body, &change)
		s.releases[index].Draft = false
		if change.Latest == "true" {
			s.latest = s.releases[index].Tag
		}
		answer(s.releases[index])
	case r.Method == http.MethodDelete:
		s.releases = append(s.releases[:index], s.releases[index+1:]...)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *server) client() *Client {
	return &Client{API: s.URL, Repo: "o/r", HTTP: s.Client()}
}

func (s *server) state() string {
	var out []string
	for _, r := range s.releases {
		t := r.Tag
		if r.Draft {
			t += "(draft)"
		}
		out = append(out, t)
	}
	return strings.Join(out, " ")
}

func signed(major, number int, content string) Signed {
	return Signed{Release: model.Release{Major: major, Number: number, Commit: "c"}, Data: []byte(content)}
}

func TestPublish(t *testing.T) {
	s := newServer(t)
	if err := s.client().Publish(context.Background(), []Signed{signed(2, 0, "x"), signed(1, 1, "y")}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if s.state() != "v2.0 v1.1" || s.latest != "v2.0" {
		t.Errorf("got %s, latest %s", s.state(), s.latest)
	}
	// A release of an older major alone does not become the latest.
	if err := s.client().Publish(context.Background(), []Signed{signed(1, 2, "z")}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if s.latest != "v2.0" {
		t.Errorf("latest is %s", s.latest)
	}
}

// Whenever a run is cut off, running the job again completes it, and nothing
// is out before all drafts are complete.
func TestPublishAfterInterruption(t *testing.T) {
	files := []Signed{signed(2, 0, "x"), signed(1, 1, "y")}
	const requests = 6 // two drafts, two uploads, two publications
	for left := range requests {
		s := newServer(t)
		s.left = left
		if err := s.client().Publish(context.Background(), files, io.Discard); err == nil {
			t.Fatalf("cut off after %d: no error", left)
		}
		if out := strings.ReplaceAll(s.state(), "(draft)", ""); left <= 4 && strings.Count(s.state(), "(draft)") != len(strings.Fields(out)) {
			t.Errorf("cut off after %d: something is out already: %s", left, s.state())
		}
		s.left = 1000
		if err := s.client().Publish(context.Background(), files, io.Discard); err != nil {
			t.Fatalf("cut off after %d: %v", left, err)
		}
		seen := map[string]bool{}
		for _, r := range s.releases {
			if seen[r.Tag] || r.Draft || len(r.Assets) != 1 {
				t.Errorf("cut off after %d: %s", left, s.state())
			}
			seen[r.Tag] = true
		}
		if len(seen) != 2 || s.latest != "v2.0" {
			t.Errorf("cut off after %d: %s, latest %s", left, s.state(), s.latest)
		}
	}
}

func TestPublishRefusesUsedNumbers(t *testing.T) {
	s := newServer(t)
	if err := s.client().Publish(context.Background(), []Signed{signed(1, 1, "x")}, io.Discard); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]Signed{"same number": signed(1, 1, "y"), "lower number": signed(1, 0, "x")} {
		if err := s.client().Publish(context.Background(), []Signed{f}, io.Discard); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if s.state() != "v1.1" {
		t.Errorf("got %s", s.state())
	}
}
