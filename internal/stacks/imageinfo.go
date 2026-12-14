package stacks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// What an image says about itself and what its documentation says, for the
// wizard that starts an app from an image and for the help beside the
// compose form. The image's settings come from its registry without
// pulling it; the explanations from LinuxServer.io's metadata, Docker Hub
// or the README on GitHub.

// ImageArgs are the arguments of stacks.image.
type ImageArgs struct {
	Image string `json:"image"`
}

// DocPort is a port the image listens on.
type DocPort struct {
	Port     string `json:"port"`           // in the container
	UDP      bool   `json:"udp"`            // tcp otherwise
	Host     string `json:"host,omitempty"` // the port on the NAS the docs suggest
	Desc     string `json:"desc,omitempty"`
	Optional bool   `json:"optional"`
}

// DocPath is a folder (or a device) the image uses.
type DocPath struct {
	Path     string `json:"path"`
	Example  string `json:"example,omitempty"` // the docs' own example on the host
	Desc     string `json:"desc,omitempty"`
	Optional bool   `json:"optional"`
}

// DocEnv is an environment variable the image reads.
type DocEnv struct {
	Name     string `json:"name"`
	Value    string `json:"value,omitempty"` // an example or the default
	Desc     string `json:"desc,omitempty"`
	Optional bool   `json:"optional"`
}

// DocExtra is another compose setting the docs ask for: cap_add,
// network_mode, sysctls, shm_size, security_opt.
type DocExtra struct {
	Key      string `json:"key"`
	Value    any    `json:"value"`
	Desc     string `json:"desc,omitempty"`
	Optional bool   `json:"optional"`
}

// Link is a page about the image.
type Link struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// ImageInfo is what stacks.image returns.
type ImageInfo struct {
	Image       string `json:"image"`
	Repo        string `json:"repo"`
	Description string `json:"description"`
	// Docs is where the explanations come from: linuxserver, readme or ""
	// for none beyond the image itself.
	Docs      string     `json:"docs"`
	Links     []Link     `json:"links"`
	Platforms []string   `json:"platforms"` // linux/amd64, linux/arm64/v8
	Arch      string     `json:"arch"`      // this machine's
	Runs      bool       `json:"runs"`      // the image has a build for this machine
	User      string     `json:"user,omitempty"`
	Ports     []DocPort  `json:"ports"`
	Volumes   []DocPath  `json:"volumes"`
	Devices   []DocPath  `json:"devices"`
	Env       []DocEnv   `json:"env"`
	Extra     []DocExtra `json:"extra"`
	Example   string     `json:"example,omitempty"` // a compose file from the README
	// ImageError says why the registry could not be read; the docs may
	// still be there.
	ImageError string `json:"image_error,omitempty"`
	DocsError  string `json:"docs_error,omitempty"`
}

// imageTTL is how long an answer is kept; lsioTTL the LinuxServer.io list.
const (
	imageTTL = time.Hour
	lsioTTL  = 6 * time.Hour
)

// docSources are the outside services byonas asks; replaceable for tests.
type docSources struct {
	client   *http.Client
	hub      string                   // https://hub.docker.com
	lsio     string                   // the LinuxServer.io image list
	github   string                   // https://api.github.com
	registry func(host string) string // https://host

	mu      sync.Mutex
	images  map[string]cachedInfo
	fleet   []lsioImage
	fleetAt time.Time
}

type cachedInfo struct {
	info ImageInfo
	at   time.Time
}

func newDocSources() *docSources {
	return &docSources{
		client:   &http.Client{Timeout: 20 * time.Second},
		hub:      "https://hub.docker.com",
		lsio:     "https://api.linuxserver.io/api/v1/images?include_config=true&include_deprecated=false",
		github:   "https://api.github.com",
		registry: func(host string) string { return "https://" + host },
	}
}

// Image reads an image and its documentation.
func (m *Manager) Image(ctx context.Context, image string) (ImageInfo, error) {
	image = strings.TrimSpace(image)
	if !imageRe.MatchString(image) {
		return ImageInfo{}, rpc.BadRequest("not an image name: %q", image)
	}
	ds := m.docs
	ds.mu.Lock()
	if c, ok := ds.images[image]; ok && m.now().Sub(c.at) < imageTTL {
		ds.mu.Unlock()
		return c.info, nil
	}
	ds.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	repo, tag, digest := splitImage(image)
	ref := digest
	if ref == "" {
		ref = tag
	}
	if ref == "" {
		ref = "latest"
	}
	info := ImageInfo{Image: image, Repo: repo, Arch: platformName("linux", runtime.GOARCH, armVariant()),
		Links: []Link{}, Platforms: []string{}, Ports: []DocPort{}, Volumes: []DocPath{}, Devices: []DocPath{}, Env: []DocEnv{}, Extra: []DocExtra{}}

	var cfg imageConfig
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		host, path := registryOf(repo)
		c, platforms, err := m.docs.readConfig(ctx, host, path, ref)
		info.Platforms = platforms
		if err != nil {
			info.ImageError = err.Error()
			return
		}
		info.Runs = true
		cfg = c
	}()
	lsio, lsioErr := m.docs.lsioFor(ctx, repo, m.now())
	wg.Wait()

	if lsio != nil {
		info.fromLSIO(lsio)
	} else if lsioErr != nil {
		info.DocsError = lsioErr.Error()
	}
	info.fromConfig(cfg)
	if lsio == nil {
		m.docs.readme(ctx, &info, cfg)
	}
	info.envDefaults(cfg)
	info.Links = cleanLinks(info.Links)
	if info.ImageError == "" && info.DocsError == "" {
		ds.mu.Lock()
		if ds.images == nil {
			ds.images = map[string]cachedInfo{}
		}
		ds.images[image] = cachedInfo{info: info, at: m.now()}
		ds.mu.Unlock()
	}
	return info, nil
}

// HandleImage is stacks.image.
func (m *Manager) HandleImage(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[ImageArgs](raw)
	if err != nil {
		return nil, err
	}
	return m.Image(ctx, a.Image)
}

// armVariant is the variant of this machine's arm, as image indexes name it.
func armVariant() string {
	switch runtime.GOARCH {
	case "arm64":
		return "v8"
	case "arm":
		return "v7"
	}
	return ""
}

func platformName(os, arch, variant string) string {
	if variant != "" {
		return os + "/" + arch + "/" + variant
	}
	return os + "/" + arch
}

// imageConfig is the part of an image's config byonas reads.
type imageConfig struct {
	ExposedPorts map[string]struct{} `json:"ExposedPorts"`
	Env          []string            `json:"Env"`
	Volumes      map[string]struct{} `json:"Volumes"`
	User         string              `json:"User"`
	Labels       map[string]string   `json:"Labels"`
}

// fromConfig adds what the image itself says: its ports, folders and labels.
func (info *ImageInfo) fromConfig(cfg imageConfig) {
	info.User = cfg.User
	ports := make([]string, 0, len(cfg.ExposedPorts))
	for p := range cfg.ExposedPorts {
		ports = append(ports, p)
	}
	sort.Strings(ports)
	for _, p := range ports {
		port, proto, _ := strings.Cut(p, "/")
		info.addPort(DocPort{Port: port, UDP: proto == "udp"})
	}
	vols := make([]string, 0, len(cfg.Volumes))
	for v := range cfg.Volumes {
		vols = append(vols, v)
	}
	sort.Strings(vols)
	for _, v := range vols {
		info.addVolume(DocPath{Path: v})
	}
	l := cfg.Labels
	if info.Description == "" {
		info.Description = l["org.opencontainers.image.description"]
	}
	info.Links = append(info.Links,
		Link{"Documentation", l["org.opencontainers.image.documentation"]},
		Link{"Website", l["org.opencontainers.image.url"]},
		Link{"Source", l["org.opencontainers.image.source"]})
}

// envDefaults fills in the defaults the image sets for the variables its
// docs name.
func (info *ImageInfo) envDefaults(cfg imageConfig) {
	for _, e := range cfg.Env {
		name, value, _ := strings.Cut(e, "=")
		for i := range info.Env {
			if info.Env[i].Name == name && info.Env[i].Value == "" {
				info.Env[i].Value = value
			}
		}
	}
}

// addPort adds a port the list does not have yet, or fills in its
// explanation.
func (info *ImageInfo) addPort(p DocPort) {
	for i := range info.Ports {
		if info.Ports[i].Port == p.Port && info.Ports[i].UDP == p.UDP {
			if info.Ports[i].Desc == "" {
				info.Ports[i].Desc = p.Desc
			}
			return
		}
	}
	info.Ports = append(info.Ports, p)
}

func (info *ImageInfo) addVolume(v DocPath) {
	for i := range info.Volumes {
		if info.Volumes[i].Path == v.Path {
			if info.Volumes[i].Desc == "" {
				info.Volumes[i].Desc = v.Desc
			}
			return
		}
	}
	info.Volumes = append(info.Volumes, v)
}

func (info *ImageInfo) addEnv(e DocEnv) {
	for i := range info.Env {
		if info.Env[i].Name == e.Name {
			if info.Env[i].Desc == "" {
				info.Env[i].Desc = e.Desc
			}
			return
		}
	}
	info.Env = append(info.Env, e)
}

// cleanLinks keeps the http(s) links, each address once.
func cleanLinks(in []Link) []Link {
	out := []Link{}
	seen := map[string]bool{}
	for _, l := range in {
		u, err := url.Parse(strings.TrimSpace(l.URL))
		if l.URL == "" || err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			continue
		}
		s := strings.TrimSuffix(strings.TrimSuffix(u.String(), "/"), ".git")
		if !seen[s] {
			seen[s] = true
			out = append(out, Link{l.Label, s})
		}
	}
	return out
}

// Media types of manifests and indexes.
var manifestTypes = strings.Join([]string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}, ", ")

type manifest struct {
	MediaType string `json:"mediaType"`
	Manifests []struct {
		Digest   string `json:"digest"`
		Platform struct {
			OS           string `json:"os"`
			Architecture string `json:"architecture"`
			Variant      string `json:"variant"`
		} `json:"platform"`
	} `json:"manifests"`
	Config struct {
		Digest string `json:"digest"`
	} `json:"config"`
}

// readConfig reads the config of the image for this machine from the
// registry, anonymously, without pulling it; and the platforms it has.
func (ds *docSources) readConfig(ctx context.Context, host, path, ref string) (imageConfig, []string, error) {
	var cfg imageConfig
	platforms := []string{}
	token := ""
	get := func(suffix, accept string, limit int64, v any) error {
		u := ds.registry(host) + "/v2/" + path + suffix
		do := func() (*http.Response, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			if err != nil {
				return nil, err
			}
			if accept != "" {
				req.Header.Set("Accept", accept)
			}
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			resp, err := ds.client.Do(req)
			if err != nil {
				return nil, fmt.Errorf("registry: %w", err)
			}
			return resp, nil
		}
		resp, err := do()
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusUnauthorized && token == "" {
			challenge := resp.Header.Get("WWW-Authenticate")
			resp.Body.Close()
			if token, err = registryToken(ctx, ds.client, challenge, path); err != nil {
				return errors.New("the registry shows this image only after a login")
			}
			if resp, err = do(); err != nil {
				return err
			}
		}
		defer resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusNotFound:
			return errors.New("the registry does not have this image")
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
			return errors.New("the registry shows this image only after a login, or does not have it")
		case resp.StatusCode != http.StatusOK:
			return fmt.Errorf("the registry answered %s", resp.Status)
		}
		return json.NewDecoder(io.LimitReader(resp.Body, limit)).Decode(v)
	}

	var man manifest
	if err := get("/manifests/"+ref, manifestTypes, 4<<20, &man); err != nil {
		return cfg, platforms, err
	}
	if len(man.Manifests) > 0 {
		want := ""
		for _, m := range man.Manifests {
			p := m.Platform
			if p.OS == "" || p.OS == "unknown" {
				continue // attestations
			}
			platforms = append(platforms, platformName(p.OS, p.Architecture, p.Variant))
			if want == "" && p.OS == "linux" && p.Architecture == runtime.GOARCH && (p.Variant == "" || p.Variant == armVariant()) {
				want = m.Digest
			}
		}
		if want == "" {
			return cfg, platforms, fmt.Errorf("the image has no build for this machine (%s)", platformName("linux", runtime.GOARCH, armVariant()))
		}
		man = manifest{}
		if err := get("/manifests/"+want, manifestTypes, 4<<20, &man); err != nil {
			return cfg, platforms, err
		}
	}
	if man.Config.Digest == "" {
		return cfg, platforms, errors.New("the registry gave a manifest without a config")
	}
	var blob struct {
		OS           string      `json:"os"`
		Architecture string      `json:"architecture"`
		Variant      string      `json:"variant"`
		Config       imageConfig `json:"config"`
	}
	if err := get("/blobs/"+man.Config.Digest, "", 4<<20, &blob); err != nil {
		return cfg, platforms, err
	}
	if len(platforms) == 0 && blob.OS != "" {
		platforms = append(platforms, platformName(blob.OS, blob.Architecture, blob.Variant))
		if blob.Architecture != runtime.GOARCH {
			return cfg, platforms, fmt.Errorf("the image has no build for this machine (%s)", platformName("linux", runtime.GOARCH, armVariant()))
		}
	}
	return blob.Config, platforms, nil
}

// getJSON asks an outside service for JSON.
func (ds *docSources) getJSON(ctx context.Context, u string, limit int64, v any) error {
	body, err := ds.getRaw(ctx, u, "application/json", limit)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, v)
}

var errNotFound = errors.New("not found")

func (ds *docSources) getRaw(ctx context.Context, u, accept string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "byonas")
	resp, err := ds.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", req.URL.Host, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}
