package stacks

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// The documentation of an image: LinuxServer.io's metadata for its own
// images, else the README on Docker Hub or GitHub.

// lsioImage is one image in LinuxServer.io's list.
type lsioImage struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	GithubURL    string `json:"github_url"`
	ProjectURL   string `json:"project_url"`
	Category     string `json:"category"`
	Stars        int    `json:"stars"`
	MonthlyPulls int64  `json:"monthly_pulls"`
	Config       struct {
		ApplicationSetup string `json:"application_setup"`
		Networking       string `json:"networking"`
		Privileged       bool   `json:"privileged"`
		EnvVars          []struct {
			Name     string `json:"name"`
			Value    string `json:"value"`
			Desc     string `json:"desc"`
			Optional bool   `json:"optional"`
		} `json:"env_vars"`
		Volumes []lsioPath `json:"volumes"`
		Devices []lsioPath `json:"devices"`
		Ports   []struct {
			External string `json:"external"`
			Internal string `json:"internal"`
			Desc     string `json:"desc"`
			Optional bool   `json:"optional"`
		} `json:"ports"`
		Custom []struct {
			NameCompose string `json:"name_compose"`
			Value       any    `json:"value"`
			Desc        string `json:"desc"`
			Optional    bool   `json:"optional"`
		} `json:"custom"`
		Caps []struct {
			CapAdd   string `json:"cap_add"`
			Desc     string `json:"desc"`
			Optional bool   `json:"optional"`
		} `json:"caps"`
		SecurityOpt []struct {
			ComposeVar string `json:"compose_var"`
			Desc       string `json:"desc"`
			Optional   bool   `json:"optional"`
		} `json:"security_opt"`
	} `json:"config"`
}

type lsioPath struct {
	Path     string `json:"path"`
	HostPath string `json:"host_path"`
	Desc     string `json:"desc"`
	Optional bool   `json:"optional"`
}

// lsioName is the name of a LinuxServer.io image, "" for another image.
func lsioName(repo string) string {
	for _, p := range []string{"lscr.io/linuxserver/", "ghcr.io/linuxserver/", "docker.io/linuxserver/", "linuxserver/"} {
		if name, ok := strings.CutPrefix(repo, p); ok && !strings.Contains(name, "/") {
			return name
		}
	}
	return ""
}

// lsioFleet returns LinuxServer.io's list of images, asked at most every
// lsioTTL.
func (ds *docSources) lsioFleet(ctx context.Context, now time.Time) ([]lsioImage, error) {
	ds.mu.Lock()
	if ds.fleet != nil && now.Sub(ds.fleetAt) < lsioTTL {
		f := ds.fleet
		ds.mu.Unlock()
		return f, nil
	}
	ds.mu.Unlock()
	var body struct {
		Data struct {
			Repositories struct {
				Linuxserver []lsioImage `json:"linuxserver"`
			} `json:"repositories"`
		} `json:"data"`
	}
	if err := ds.getJSON(ctx, ds.lsio, 16<<20, &body); err != nil {
		return nil, fmt.Errorf("LinuxServer.io's list of images: %w", err)
	}
	f := body.Data.Repositories.Linuxserver
	if len(f) == 0 {
		return nil, errors.New("LinuxServer.io's list of images is empty")
	}
	ds.mu.Lock()
	ds.fleet, ds.fleetAt = f, now
	ds.mu.Unlock()
	return f, nil
}

// lsioFor returns LinuxServer.io's metadata of an image of theirs; nil for
// another image.
func (ds *docSources) lsioFor(ctx context.Context, repo string, now time.Time) (*lsioImage, error) {
	name := lsioName(repo)
	if name == "" {
		return nil, nil
	}
	fleet, err := ds.lsioFleet(ctx, now)
	if err != nil {
		return nil, err
	}
	for i := range fleet {
		if fleet[i].Name == name {
			return &fleet[i], nil
		}
	}
	return nil, nil
}

// fromLSIO takes LinuxServer.io's metadata: ports, folders, variables and
// the other settings, each with its explanation.
func (info *ImageInfo) fromLSIO(l *lsioImage) {
	info.Docs = "linuxserver"
	info.Description = l.Description
	c := l.Config
	for _, p := range c.Ports {
		port, proto, _ := strings.Cut(p.Internal, "/")
		info.addPort(DocPort{Port: port, UDP: proto == "udp", Host: p.External, Desc: lsioDesc(p.Desc), Optional: p.Optional})
	}
	for _, v := range c.Volumes {
		info.addVolume(DocPath{Path: v.Path, Example: v.HostPath, Desc: lsioDesc(v.Desc), Optional: v.Optional})
	}
	for _, d := range c.Devices {
		info.Devices = append(info.Devices, DocPath{Path: d.Path, Example: d.HostPath, Desc: lsioDesc(d.Desc), Optional: d.Optional})
	}
	for _, e := range c.EnvVars {
		info.addEnv(DocEnv{Name: e.Name, Value: e.Value, Desc: lsioDesc(e.Desc), Optional: e.Optional})
	}
	if c.Networking != "" {
		info.Extra = append(info.Extra, DocExtra{Key: "network_mode", Value: c.Networking, Desc: "LinuxServer.io runs it on the network of the NAS itself."})
	}
	if c.Privileged {
		info.Extra = append(info.Extra, DocExtra{Key: "privileged", Value: true, Desc: "LinuxServer.io runs it privileged."})
	}
	for _, x := range c.Caps {
		info.Extra = append(info.Extra, DocExtra{Key: "cap_add", Value: x.CapAdd, Desc: lsioDesc(x.Desc), Optional: x.Optional})
	}
	for _, x := range c.SecurityOpt {
		info.Extra = append(info.Extra, DocExtra{Key: "security_opt", Value: x.ComposeVar, Desc: lsioDesc(x.Desc), Optional: x.Optional})
	}
	for _, x := range c.Custom {
		if x.NameCompose != "" {
			info.Extra = append(info.Extra, DocExtra{Key: x.NameCompose, Value: x.Value, Desc: lsioDesc(x.Desc), Optional: x.Optional})
		}
	}
	info.Links = append(info.Links,
		Link{"Setup", c.ApplicationSetup},
		Link{"Image source", l.GithubURL},
		Link{"Project", l.ProjectURL})
}

var optionalPrefix = regexp.MustCompile(`(?i)^\(?optional\b\)?\s*[-:)]?\s*`)

// lsioDesc is an explanation from LinuxServer.io without its markdown, and
// without "Optional -": the form says so itself.
func lsioDesc(s string) string {
	s = plain(s)
	if t := optionalPrefix.ReplaceAllString(s, ""); t != "" {
		s = strings.ToUpper(t[:1]) + t[1:]
	}
	return s
}

// readme adds what the README says, from Docker Hub for an image there and
// else from GitHub when the image names its source there.
func (ds *docSources) readme(ctx context.Context, info *ImageInfo, cfg imageConfig) {
	host, path := registryOf(info.Repo)
	md := ""
	if host == "registry-1.docker.io" {
		var repo struct {
			Description     string `json:"description"`
			FullDescription string `json:"full_description"`
		}
		err := ds.getJSON(ctx, ds.hub+"/v2/repositories/"+path+"/", 2<<20, &repo)
		switch {
		case errors.Is(err, errNotFound):
		case err != nil:
			info.DocsError = "Docker Hub: " + err.Error()
		default:
			if repo.Description != "" {
				info.Description = repo.Description
			}
			md = repo.FullDescription
		}
		page := "https://hub.docker.com/r/" + path
		if p, ok := strings.CutPrefix(path, "library/"); ok {
			page = "https://hub.docker.com/_/" + p
		}
		info.Links = append(info.Links, Link{"Docker Hub", page})
	}
	mds := []string{md}
	// Docker Hub's README is often a short version of the one on GitHub,
	// without the compose example.
	if composeExample(md) == "" {
		owner, name := githubRepo(cfg.Labels["org.opencontainers.image.source"])
		if owner == "" {
			owner, name = githubRepo(cfg.Labels["org.opencontainers.image.url"])
		}
		if owner != "" {
			b, err := ds.getRaw(ctx, ds.github+"/repos/"+owner+"/"+name+"/readme", "application/vnd.github.raw", 1<<20)
			if err != nil && !errors.Is(err, errNotFound) && md == "" {
				info.DocsError = "GitHub: " + err.Error()
			}
			mds = append(mds, string(b))
		}
	}
	found := false
	for _, md := range mds {
		if info.Example == "" {
			info.Example = composeExample(md)
		}
		ports, vols, env := readmeTables(md)
		for _, p := range ports {
			info.addPort(p)
		}
		for _, v := range vols {
			info.addVolume(v)
		}
		for _, e := range env {
			info.addEnv(e)
		}
		found = found || len(ports)+len(vols)+len(env) > 0
	}
	if info.Example != "" || found {
		info.Docs = "readme"
	}
}

// githubRepo reads owner and name from https://github.com/owner/name.
func githubRepo(source string) (owner, name string) {
	u, err := url.Parse(strings.TrimSpace(source))
	if err != nil || u.Host != "github.com" {
		return "", ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || !ghName.MatchString(parts[0]) || !ghName.MatchString(strings.TrimSuffix(parts[1], ".git")) {
		return "", ""
	}
	return parts[0], strings.TrimSuffix(parts[1], ".git")
}

var ghName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// maxExample is the largest compose example taken from a README.
const maxExample = 32 << 10

var fenceRe = regexp.MustCompile("^\\s*(```+|~~~+)\\s*([\\w-]*)")
var servicesRe = regexp.MustCompile(`(?m)^services:\s*$`)

// composeExample returns the first fenced block of a README that is a
// compose file: one with services: at the top level.
func composeExample(md string) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		m := fenceRe.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		fence := m[1]
		indent := len(lines[i]) - len(strings.TrimLeft(lines[i], " \t"))
		var block []string
		j := i + 1
		for ; j < len(lines); j++ {
			if strings.HasPrefix(strings.TrimSpace(lines[j]), fence[:3]) {
				break
			}
			l := lines[j]
			if len(l) >= indent && strings.TrimSpace(l[:indent]) == "" {
				l = l[indent:]
			}
			block = append(block, l)
		}
		i = j
		text := strings.TrimRight(strings.Trim(strings.Join(block, "\n"), "\n"), " \t\n")
		if servicesRe.MatchString(text) && len(text) <= maxExample {
			return text + "\n"
		}
	}
	return ""
}

var (
	envName  = regexp.MustCompile(`^[A-Z][A-Z0-9_]*[A-Z0-9]$`)
	flagPort = regexp.MustCompile(`^-p\s+(?:[\d.]+:)?(?:\d+:)?(\d+)(/udp|/tcp)?$`)
	flagVol  = regexp.MustCompile(`^-v\s+(?:[^:\s]+:)?(/[^:\s]*)(?::ro|:rw)?$`)
	flagEnv  = regexp.MustCompile(`^-e\s+([A-Za-z_][A-Za-z0-9_]*)(?:=(.*))?$`)
	mdLink   = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	mdTag    = regexp.MustCompile(`<[^>]*>`)
)

// readmeTables reads the tables of a README that explain variables, ports
// and folders: a row per variable (NAME | what it does), or the rows of a
// docker run table (-p 8096 | what it is for).
func readmeTables(md string) (ports []DocPort, vols []DocPath, env []DocEnv) {
	var header []string
	inTable := false
	for _, line := range strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "|") {
			inTable, header = false, nil
			continue
		}
		cells := splitRow(t)
		if !inTable {
			inTable, header = true, cells
			continue
		}
		if isRule(cells) {
			continue
		}
		key := plain(cells[0])
		desc := ""
		if dc := descColumn(header); dc > 0 && dc < len(cells) {
			desc = plain(cells[dc])
		} else if len(cells) > 1 {
			desc = plain(cells[len(cells)-1])
		}
		value := ""
		if vc := valueColumn(header); vc > 0 && vc < len(cells) {
			value = strings.Trim(plain(cells[vc]), `"'`)
		}
		switch {
		case flagPort.MatchString(key):
			m := flagPort.FindStringSubmatch(key)
			ports = append(ports, DocPort{Port: m[1], UDP: m[2] == "/udp", Desc: desc, Optional: true})
		case flagVol.MatchString(key):
			vols = append(vols, DocPath{Path: flagVol.FindStringSubmatch(key)[1], Desc: desc, Optional: true})
		case flagEnv.MatchString(key):
			m := flagEnv.FindStringSubmatch(key)
			env = append(env, DocEnv{Name: m[1], Value: m[2], Desc: desc, Optional: true})
		case envName.MatchString(key) && nameHeader(header):
			if value == "-" || strings.EqualFold(value, "none") {
				value = ""
			}
			env = append(env, DocEnv{Name: key, Value: value, Desc: desc, Optional: true})
		}
	}
	return ports, vols, env
}

func splitRow(row string) []string {
	row = strings.TrimSuffix(strings.TrimPrefix(row, "|"), "|")
	cells := strings.Split(row, "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	return cells
}

func isRule(cells []string) bool {
	for _, c := range cells {
		if strings.Trim(c, ":- ") != "" {
			return false
		}
	}
	return true
}

// plain is a table cell without its markdown.
func plain(s string) string {
	s = mdLink.ReplaceAllString(s, "$1")
	s = mdTag.ReplaceAllString(s, " ")
	s = strings.NewReplacer("`", "", "**", "", "__", "", "\\|", "|").Replace(s)
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 400 {
		s = s[:400] + "…"
	}
	return s
}

func columnWith(header []string, words ...string) int {
	for i, h := range header {
		h = strings.ToLower(plain(h))
		for _, w := range words {
			if strings.Contains(h, w) {
				return i
			}
		}
	}
	return -1
}

func descColumn(header []string) int {
	return columnWith(header, "desc", "explanation", "purpose", "function", "meaning", "usage", "what", "notes")
}

func valueColumn(header []string) int {
	return columnWith(header, "default", "example", "value")
}

// nameHeader says whether a table's first column names variables.
func nameHeader(header []string) bool {
	if len(header) == 0 {
		return false
	}
	h := strings.ToLower(plain(header[0]))
	for _, w := range []string{"variable", "env", "name", "parameter", "option", "setting", "key"} {
		if strings.Contains(h, w) {
			return true
		}
	}
	return false
}
