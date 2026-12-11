package stacks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func TestSplitImage(t *testing.T) {
	for _, c := range []struct{ in, repo, tag, digest string }{
		{"nginx", "nginx", "", ""},
		{"nginx:1.27", "nginx", "1.27", ""},
		{"ghcr.io/jellyfin/jellyfin:12.4@sha256:abc", "ghcr.io/jellyfin/jellyfin", "12.4", "sha256:abc"},
		{"localhost:5000/app", "localhost:5000/app", "", ""},
		{"localhost:5000/app:2", "localhost:5000/app", "2", ""},
		{"app@sha256:abc", "app", "", "sha256:abc"},
	} {
		repo, tag, digest := splitImage(c.in)
		if repo != c.repo || tag != c.tag || digest != c.digest {
			t.Errorf("splitImage(%q) = %q %q %q", c.in, repo, tag, digest)
		}
	}
}

func TestRegistryOf(t *testing.T) {
	for _, c := range []struct{ in, host, path string }{
		{"nginx", "registry-1.docker.io", "library/nginx"},
		{"docker.io/nginx", "registry-1.docker.io", "library/nginx"},
		{"linuxserver/sonarr", "registry-1.docker.io", "linuxserver/sonarr"},
		{"lscr.io/linuxserver/sonarr", "lscr.io", "linuxserver/sonarr"},
		{"localhost:5000/app", "localhost:5000", "app"},
	} {
		host, path := registryOf(c.in)
		if host != c.host || path != c.path {
			t.Errorf("registryOf(%q) = %q %q", c.in, host, path)
		}
	}
}

func TestNewer(t *testing.T) {
	tags := []string{"latest", "12.3", "12.4", "12.10", "13.0", "12.5", "12.5.1", "v12.6", "12.6-alpine", "2024.1x", "9.9"}
	if got := newer("12.4", tags, 8); !slices.Equal(got, []string{"13.0", "12.10", "12.5"}) {
		t.Errorf("newer 12.4 = %v", got)
	}
	if got := newer("12.4", tags, 2); !slices.Equal(got, []string{"13.0", "12.10"}) {
		t.Errorf("newer max 2 = %v", got)
	}
	if got := newer("12.5-alpine", tags, 8); !slices.Equal(got, []string{"12.6-alpine"}) {
		t.Errorf("newer alpine = %v", got)
	}
	if got := newer("latest", tags, 8); len(got) != 0 {
		t.Errorf("newer latest = %v", got)
	}
}

func TestNextLink(t *testing.T) {
	cur := "https://r.example/v2/a/tags/list?n=1000"
	if got := nextLink(cur, `</v2/a/tags/list?last=1.2&n=1000>; rel="next"`); got != "https://r.example/v2/a/tags/list?last=1.2&n=1000" {
		t.Errorf("nextLink = %q", got)
	}
	if got := nextLink(cur, `<https://elsewhere.example/v2/a/tags/list?last=1>; rel="next"`); got != "" {
		t.Errorf("a link to another host is followed: %q", got)
	}
	if got := nextLink(cur, ""); got != "" {
		t.Errorf("no header = %q", got)
	}
}

// TestRegistryTags: an anonymous token as the challenge asks, then two pages.
func TestRegistryTags(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if r.URL.Query().Get("scope") != "repository:library/nginx:pull" || r.URL.Query().Get("service") != "reg" {
				http.Error(w, "bad scope", http.StatusBadRequest)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"token": "t1"})
		case "/v2/library/nginx/tags/list":
			if r.Header.Get("Authorization") != "Bearer t1" {
				w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/token",service="reg",scope="x"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.URL.Query().Get("last") == "" {
				w.Header().Set("Link", `</v2/library/nginx/tags/list?last=1.1&n=1000>; rel="next"`)
				json.NewEncoder(w).Encode(map[string]any{"tags": []string{"1.0", "1.1"}})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"tags": []string{"1.2"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	tags, err := registryTags(context.Background(), srv.Client(), srv.URL, "library/nginx")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tags, []string{"1.0", "1.1", "1.2"}) {
		t.Errorf("tags = %v", tags)
	}
}

// TestVersions: the digest of the tag and the newer tags, then the answer
// from the cache.
func TestVersions(t *testing.T) {
	calls := 0
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	m := &Manager{now: func() time.Time { return now },
		remoteDigest: func(_ context.Context, ref string) (string, error) {
			calls++
			if ref != "ghcr.io/jellyfin/jellyfin:12.4" {
				t.Errorf("digest asked for %q", ref)
			}
			return "sha256:new", nil
		},
		tags: func(_ context.Context, repo string) ([]string, error) {
			return []string{"12.4", "12.5", "13.0"}, nil
		},
	}
	v, err := m.Versions(context.Background(), "ghcr.io/jellyfin/jellyfin:12.4@sha256:old")
	if err != nil {
		t.Fatal(err)
	}
	if v.Repo != "ghcr.io/jellyfin/jellyfin" || v.Tag != "12.4" || v.Digest != "sha256:old" || v.Current != "sha256:new" ||
		!slices.Equal(v.Newer, []string{"13.0", "12.5"}) {
		t.Errorf("versions = %+v", v)
	}
	if _, err := m.Versions(context.Background(), "ghcr.io/jellyfin/jellyfin:12.4@sha256:old"); err != nil || calls != 1 {
		t.Errorf("second ask: err %v, %d registry calls", err, calls)
	}
	if _, err := m.Versions(context.Background(), "bad image name"); err == nil {
		t.Error("a name with spaces is accepted")
	}
}
