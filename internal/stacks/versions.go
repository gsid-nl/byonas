package stacks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// The versions of an image at its registry, for the compose form: what its
// tag points to now (so a pinned digest can be seen to be behind) and the
// newer versions next to the tag.

// VersionsArgs are the arguments of stacks.versions.
type VersionsArgs struct {
	Image string `json:"image"`
}

// Versions is what stacks.versions returns.
type Versions struct {
	Repo   string `json:"repo"`   // the image name without tag and digest, as written
	Tag    string `json:"tag"`    // "" for none, which is latest
	Digest string `json:"digest"` // the digest it is pinned to, "" when not pinned
	// Current is the digest the tag points to now.
	Current      string `json:"current"`
	CurrentError string `json:"current_error,omitempty"`
	// Newer are the newer versions written like the tag (12.5 next to
	// 12.4, 1.28-alpine next to 1.27-alpine), newest first.
	Newer     []string `json:"newer"`
	TagsError string   `json:"tags_error,omitempty"`
}

// maxNewer is how many newer versions are shown.
const maxNewer = 8

// versionsTTL is how long an answer is kept: the form asks as you type.
const versionsTTL = 10 * time.Minute

var imageRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/:@-]{0,254}$`)

type versionsCache struct {
	mu   sync.Mutex
	seen map[string]cachedVersions
}

type cachedVersions struct {
	v  Versions
	at time.Time
}

// splitImage takes an image name apart: repo:tag@digest.
func splitImage(image string) (repo, tag, digest string) {
	repo = image
	if i := strings.Index(repo, "@"); i >= 0 {
		repo, digest = repo[:i], repo[i+1:]
	}
	if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
		repo, tag = repo[:i], repo[i+1:]
	}
	return repo, tag, digest
}

// registryOf returns the registry host of a repository and its path there,
// as Docker reads a name: no host part means Docker Hub, and an official
// image there lives under library/.
func registryOf(repo string) (host, path string) {
	first, rest, ok := strings.Cut(repo, "/")
	if !ok || (!strings.ContainsAny(first, ".:") && first != "localhost") {
		first, rest = "docker.io", repo
	}
	if first == "docker.io" || first == "index.docker.io" || first == "registry-1.docker.io" {
		if !strings.Contains(rest, "/") {
			rest = "library/" + rest
		}
		return "registry-1.docker.io", rest
	}
	return first, rest
}

// Versions asks the registry about an image. The digest goes through Docker,
// with its logins; the list of tags is asked of the registry itself,
// without a login.
func (m *Manager) Versions(ctx context.Context, image string) (Versions, error) {
	image = strings.TrimSpace(image)
	if !imageRe.MatchString(image) {
		return Versions{}, rpc.BadRequest("not an image name: %q", image)
	}
	m.vc.mu.Lock()
	if c, ok := m.vc.seen[image]; ok && m.now().Sub(c.at) < versionsTTL {
		m.vc.mu.Unlock()
		return c.v, nil
	}
	m.vc.mu.Unlock()

	repo, tag, digest := splitImage(image)
	v := Versions{Repo: repo, Tag: tag, Digest: digest, Newer: []string{}}
	ref := repo + ":" + tag
	if tag == "" {
		ref = repo + ":latest"
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		d, err := m.remoteDigest(ctx, ref)
		v.Current = d
		if err != nil {
			v.CurrentError = err.Error()
		}
	}()
	if parseVersion(tag) != nil {
		tags, err := m.tags(ctx, repo)
		if err != nil {
			v.TagsError = err.Error()
		} else {
			v.Newer = newer(tag, tags, maxNewer)
		}
	}
	wg.Wait()

	if v.CurrentError == "" && v.TagsError == "" {
		m.vc.mu.Lock()
		if m.vc.seen == nil {
			m.vc.seen = map[string]cachedVersions{}
		}
		m.vc.seen[image] = cachedVersions{v: v, at: m.now()}
		m.vc.mu.Unlock()
	}
	return v, nil
}

// HandleVersions is stacks.versions.
func (m *Manager) HandleVersions(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[VersionsArgs](raw)
	if err != nil {
		return nil, err
	}
	return m.Versions(ctx, a.Image)
}

// tagVersion is a tag read as a version: v1.27.3-alpine is prefix v, numbers
// 1 27 3 and suffix -alpine.
type tagVersion struct {
	prefix, suffix string
	nums           []int
}

var versionRe = regexp.MustCompile(`^(v?)(\d+(?:\.\d+)*)(.*)$`)

func parseVersion(tag string) *tagVersion {
	m := versionRe.FindStringSubmatch(tag)
	if m == nil {
		return nil
	}
	v := &tagVersion{prefix: m[1], suffix: m[3]}
	for _, p := range strings.Split(m[2], ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil
		}
		v.nums = append(v.nums, n)
	}
	return v
}

// newer returns the tags written like tag that are a higher version, the
// highest first, at most max.
func newer(tag string, tags []string, max int) []string {
	cur := parseVersion(tag)
	if cur == nil {
		return []string{}
	}
	type found struct {
		tag string
		v   *tagVersion
	}
	var list []found
	for _, t := range tags {
		v := parseVersion(t)
		if v == nil || v.prefix != cur.prefix || v.suffix != cur.suffix || len(v.nums) != len(cur.nums) {
			continue
		}
		if slices.Compare(v.nums, cur.nums) > 0 {
			list = append(list, found{t, v})
		}
	}
	slices.SortFunc(list, func(a, b found) int { return slices.Compare(b.v.nums, a.v.nums) })
	out := []string{}
	for i := 0; i < len(list) && i < max; i++ {
		out = append(out, list[i].tag)
	}
	return out
}

// registryTags lists the tags of a repository, over the registry's own API.
func registryTags(ctx context.Context, client *http.Client, base, path string) ([]string, error) {
	next := base + "/v2/" + path + "/tags/list?n=1000"
	token := ""
	var all []string
	for page := 0; next != "" && page < 30; page++ {
		resp, err := registryGet(ctx, client, next, token)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusUnauthorized && token == "" {
			challenge := resp.Header.Get("WWW-Authenticate")
			resp.Body.Close()
			if token, err = registryToken(ctx, client, challenge, path); err != nil {
				return nil, err
			}
			if resp, err = registryGet(ctx, client, next, token); err != nil {
				return nil, err
			}
		}
		var body struct {
			Tags []string `json:"tags"`
		}
		err = func() error {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				return errors.New("the registry lists the versions only after a login")
			}
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("the registry answered %s", resp.Status)
			}
			return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&body)
		}()
		if err != nil {
			return nil, err
		}
		all = append(all, body.Tags...)
		next = nextLink(next, resp.Header.Get("Link"))
	}
	return all, nil
}

func registryGet(ctx context.Context, client *http.Client, u, token string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("registry: %w", err)
	}
	return resp, nil
}

var challengeRe = regexp.MustCompile(`(\w+)="([^"]*)"`)

// registryToken gets an anonymous pull token as the registry's challenge
// asks: Bearer realm="https://auth.docker.io/token",service="...".
func registryToken(ctx context.Context, client *http.Client, challenge, path string) (string, error) {
	scheme, params, _ := strings.Cut(challenge, " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return "", errors.New("the registry lists the versions only after a login")
	}
	p := map[string]string{}
	for _, m := range challengeRe.FindAllStringSubmatch(params, -1) {
		p[strings.ToLower(m[1])] = m[2]
	}
	realm, err := url.Parse(p["realm"])
	if err != nil || realm.Scheme != "https" || realm.Host == "" {
		return "", fmt.Errorf("the registry names no usable login service (%q)", p["realm"])
	}
	q := realm.Query()
	if p["service"] != "" {
		q.Set("service", p["service"])
	}
	q.Set("scope", "repository:"+path+":pull")
	realm.RawQuery = q.Encode()
	resp, err := registryGet(ctx, client, realm.String(), "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("the registry lists the versions only after a login")
	}
	var t struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&t); err != nil {
		return "", fmt.Errorf("registry login: %w", err)
	}
	if t.Token == "" {
		t.Token = t.AccessToken
	}
	if t.Token == "" {
		return "", errors.New("the registry gave no token")
	}
	return t.Token, nil
}

// nextLink reads the next page from a Link header:
// </v2/x/tags/list?last=1.2&n=1000>; rel="next".
func nextLink(cur, header string) string {
	for _, part := range strings.Split(header, ",") {
		target, rel, _ := strings.Cut(part, ";")
		if !strings.Contains(rel, `rel="next"`) {
			continue
		}
		target = strings.Trim(strings.TrimSpace(target), "<>")
		base, err := url.Parse(cur)
		if err != nil {
			return ""
		}
		u, err := base.Parse(target)
		if err != nil || u.Host != base.Host {
			return ""
		}
		return u.String()
	}
	return ""
}
