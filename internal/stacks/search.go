package stacks

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// Finding an image to start an app from: Docker Hub's search and
// LinuxServer.io's list. An image elsewhere (ghcr.io, a registry of its
// own) is found by typing its whole name.

// SearchArgs are the arguments of stacks.search.
type SearchArgs struct {
	Query string `json:"query"`
}

// SearchHit is an image that matches.
type SearchHit struct {
	Image       string `json:"image"`  // the name to use in a compose file
	Source      string `json:"source"` // official, linuxserver, dockerhub, name
	Description string `json:"description"`
	Stars       int    `json:"stars"`
	Pulls       int64  `json:"pulls"` // LinuxServer.io: a month's
	Category    string `json:"category,omitempty"`
}

// Search is what stacks.search returns.
type Search struct {
	Hits []SearchHit `json:"hits"`
	// HubError says why Docker Hub could not be asked, LSIOError the same
	// for LinuxServer.io; the other's hits are still there.
	HubError  string `json:"hub_error,omitempty"`
	LSIOError string `json:"lsio_error,omitempty"`
}

const maxHits = 30

var queryRe = regexp.MustCompile(`^[\w .:/@-]{1,100}$`)

// Search finds images by name or words.
func (m *Manager) Search(ctx context.Context, query string) (Search, error) {
	query = strings.TrimSpace(query)
	if !queryRe.MatchString(query) {
		return Search{}, rpc.BadRequest("search for a name or a few words")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	out := Search{Hits: []SearchHit{}}

	// A whole name with a registry in it: that image, as typed.
	if first, _, ok := strings.Cut(query, "/"); ok && strings.ContainsAny(first, ".:") && imageRe.MatchString(query) {
		out.Hits = append(out.Hits, SearchHit{Image: query, Source: "name"})
	}

	type hubResult struct {
		hits []SearchHit
		err  error
	}
	hubc := make(chan hubResult, 1)
	go func() {
		hits, err := m.docs.hubSearch(ctx, query)
		hubc <- hubResult{hits, err}
	}()
	lsio, err := m.docs.lsioFleet(ctx, m.now())
	if err != nil {
		out.LSIOError = err.Error()
	}
	hub := <-hubc
	if hub.err != nil {
		out.HubError = "Docker Hub: " + hub.err.Error()
	}

	words := strings.Fields(strings.ToLower(query))
	lsioNames := map[string]bool{}
	var found []SearchHit
	for _, l := range lsio {
		lsioNames[l.Name] = true
		hay := strings.ToLower(l.Name + " " + l.Category + " " + l.Description)
		if !slices.ContainsFunc(words, func(w string) bool { return strings.Contains(hay, w) }) {
			continue
		}
		found = append(found, SearchHit{Image: "lscr.io/linuxserver/" + l.Name, Source: "linuxserver",
			Description: firstSentence(l.Description), Stars: l.Stars, Pulls: l.MonthlyPulls, Category: l.Category})
	}
	for _, h := range hub.hits {
		// LinuxServer.io's own images come from their list, with lscr.io.
		if n := lsioName(h.Image); n != "" && lsioNames[n] {
			continue
		}
		found = append(found, h)
	}
	rankHits(found, words)
	if len(found) > maxHits {
		found = found[:maxHits]
	}
	out.Hits = append(out.Hits, found...)
	return out, nil
}

// HandleSearch is stacks.search.
func (m *Manager) HandleSearch(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[SearchArgs](raw)
	if err != nil {
		return nil, err
	}
	return m.Search(ctx, a.Query)
}

// hubSearch asks Docker Hub.
func (ds *docSources) hubSearch(ctx context.Context, query string) ([]SearchHit, error) {
	var body struct {
		Results []struct {
			RepoName         string `json:"repo_name"`
			ShortDescription string `json:"short_description"`
			StarCount        int    `json:"star_count"`
			PullCount        int64  `json:"pull_count"`
			IsOfficial       bool   `json:"is_official"`
		} `json:"results"`
	}
	u := ds.hub + "/v2/search/repositories/?page_size=25&query=" + url.QueryEscape(query)
	if err := ds.getJSON(ctx, u, 2<<20, &body); err != nil {
		return nil, err
	}
	hits := []SearchHit{}
	for _, r := range body.Results {
		if !imageRe.MatchString(r.RepoName) {
			continue
		}
		src := "dockerhub"
		if r.IsOfficial {
			src = "official"
		}
		hits = append(hits, SearchHit{Image: strings.TrimPrefix(r.RepoName, "library/"), Source: src,
			Description: strings.TrimSpace(r.ShortDescription), Stars: r.StarCount, Pulls: r.PullCount})
	}
	return hits, nil
}

// rankHits puts first the images named after the search, then official
// images, then LinuxServer.io's, then the most pulled.
func rankHits(hits []SearchHit, words []string) {
	q := strings.Join(words, " ")
	named := func(h SearchHit) int {
		base := h.Image[strings.LastIndex(h.Image, "/")+1:]
		switch {
		case base == q:
			return 0
		case strings.Contains(base, q):
			return 1
		}
		return 2
	}
	kind := map[string]int{"official": 0, "linuxserver": 1, "dockerhub": 2}
	slices.SortStableFunc(hits, func(a, b SearchHit) int {
		if d := named(a) - named(b); d != 0 {
			return d
		}
		if d := kind[a.Source] - kind[b.Source]; d != 0 {
			return d
		}
		switch {
		case a.Pulls > b.Pulls:
			return -1
		case a.Pulls < b.Pulls:
			return 1
		}
		return 0
	})
}

// firstSentence shortens a description to its first sentence.
func firstSentence(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if i := strings.Index(s, ". "); i > 0 && i < 300 {
		return s[:i+1]
	}
	if len(s) > 300 {
		return s[:300] + "…"
	}
	return s
}
