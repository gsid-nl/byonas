package stacks

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What a container's row shows besides its state: the image's version,
// whether the registry has a newer image, where a reverse proxy serves it,
// and its memory and CPU.

// Update states of a container.
const (
	UpdateAvailable = "available" // the registry has a newer image
	UpdateCurrent   = "current"   // the image is what the registry has
	UpdateRestart   = "restart"   // a newer image is downloaded, not yet in use
	UpdateUnchecked = "unchecked" // the registry has not been asked yet
	UpdateLocal     = "local"     // built on this machine: no registry to ask
	UpdatePinned    = "pinned"    // named by digest, so it never changes
	UpdateError     = "error"     // asking the registry failed
)

// UpdateEvery is how often the registry is asked by itself; a check by hand
// can come any time.
const UpdateEvery = 6 * time.Hour

// remote is what the registry said about an image name.
type remote struct {
	digest  string
	err     string
	checked time.Time
}

// details is the Manager's memory between calls of List.
type details struct {
	mu       sync.Mutex
	versions map[string]string // by image ID, which never changes
	remotes  map[string]remote // by normalised image name
	lastRun  time.Time
	done     chan struct{}        // while the registry is being asked; closed after
	cpu      map[string]cpuSample // by container ID
}

func (d *details) init() {
	d.versions, d.remotes, d.cpu = map[string]string{}, map[string]remote{}, map[string]cpuSample{}
}

type cpuSample struct {
	usec int64
	at   time.Time
	pct  *float64 // the use since the reading before
}

// normalRef writes an image name the way Docker lists it in RepoTags:
// without docker.io/library/ and with a tag.
func normalRef(ref string) string {
	ref = strings.TrimPrefix(ref, "docker.io/")
	ref = strings.TrimPrefix(ref, "library/")
	if strings.Contains(ref, "@") {
		return ref
	}
	if !strings.Contains(ref[strings.LastIndex(ref, "/")+1:], ":") {
		ref += ":latest"
	}
	return ref
}

// repoTag splits an image name into its repository and tag.
func repoTag(ref string) (repo, tag string) {
	ref = normalRef(ref)
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		return ref[:i], ref[i+1:]
	}
	return ref, ""
}

// version reads an image's version from its labels, else from the
// environment it sets (NGINX_VERSION for nginx), else its tag.
func version(ref string, labels map[string]string, env []string) string {
	for _, l := range []string{"org.opencontainers.image.version", "org.label-schema.version", "version"} {
		if v := strings.TrimSpace(labels[l]); v != "" {
			return v
		}
	}
	repo, tag := repoTag(ref)
	base := strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(repo[strings.LastIndex(repo, "/")+1:]))
	for _, name := range []string{base + "_VERSION", "VERSION", "APP_VERSION"} {
		for _, e := range env {
			if v, ok := strings.CutPrefix(e, name+"="); ok && v != "" {
				return v
			}
		}
	}
	if tag != "latest" {
		return tag
	}
	return ""
}

var traefikHost = regexp.MustCompile("Host\\(([^)]*)\\)")

// endpoints reads the addresses Traefik or caddy-docker-proxy serve a
// container on from its labels.
func endpoints(labels map[string]string) []string {
	out := []string{}
	add := func(u string) {
		if u != "" && !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	for k, v := range labels {
		router, ok := strings.CutSuffix(strings.TrimPrefix(k, "traefik.http.routers."), ".rule")
		if !ok || !strings.HasPrefix(k, "traefik.http.routers.") {
			continue
		}
		scheme := "http://"
		p := "traefik.http.routers." + router + ".tls"
		if labels[p] == "true" || labels[p+".certresolver"] != "" || strings.Contains(labels["traefik.http.routers."+router+".entrypoints"], "websecure") {
			scheme = "https://"
		}
		for _, m := range traefikHost.FindAllStringSubmatch(v, -1) {
			for _, h := range strings.Split(m[1], ",") {
				add(scheme + strings.Trim(strings.TrimSpace(h), "`\"'"))
			}
		}
	}
	for k, v := range labels {
		if k != "caddy" && !strings.HasPrefix(k, "caddy_") || strings.Contains(k, ".") {
			continue
		}
		for _, site := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' }) {
			if !strings.Contains(site, "://") {
				site = "https://" + site
			}
			add(site)
		}
	}
	// https first, then by name.
	slices.SortFunc(out, func(a, b string) int {
		ha, hb := strings.HasPrefix(a, "https:"), strings.HasPrefix(b, "https:")
		if ha != hb {
			if ha {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	return out
}

// enrich fills in versions, update states and usage; what it cannot read
// stays empty, and the list is still shown.
func (m *Manager) enrich(ctx context.Context, list []Stack) {
	imgs, err := m.images(ctx)
	if err != nil {
		m.Log.Warn("reading images", "err", err)
		return
	}
	byID := map[string]rawImage{}
	tagged := map[string]string{} // normalised name to image ID
	for _, img := range imgs {
		byID[img.ID] = img
		for _, t := range img.RepoTags {
			tagged[normalRef(t)] = img.ID
		}
	}

	var check []string
	var running []*Container
	m.d.mu.Lock()
	for i := range list {
		for j := range list[i].Containers {
			c := &list[i].Containers[j]
			if strings.HasPrefix(c.Image, "sha256:") && c.id != "" {
				// The name points to a newer image now.
				if ref, err := m.containerImage(ctx, c.id); err == nil && ref != "" {
					c.Image = ref
				}
			}
			img := byID[c.imageID]
			c.Version = m.versionOf(ctx, c.Image, img)
			ref := normalRef(c.Image)
			r, asked := m.d.remotes[ref]
			switch {
			case strings.Contains(ref, "@"):
				c.Update = UpdatePinned
			case len(img.RepoDigests) == 0:
				c.Update = UpdateLocal
			case tagged[ref] != "" && tagged[ref] != c.imageID:
				c.Update = UpdateRestart
			case !asked:
				c.Update = UpdateUnchecked
			case r.err != "":
				c.Update, c.UpdateError = UpdateError, r.err
			case slices.ContainsFunc(img.RepoDigests, func(d string) bool { return strings.HasSuffix(d, "@"+r.digest) }):
				c.Update = UpdateCurrent
			default:
				c.Update = UpdateAvailable
			}
			if asked {
				c.Checked = r.checked.Unix()
			}
			if c.Update != UpdatePinned && c.Update != UpdateLocal && !slices.Contains(check, ref) {
				check = append(check, ref)
			}
			if c.State == "running" && c.id != "" {
				running = append(running, c)
			}
		}
	}
	due := m.d.done == nil && m.now().Sub(m.d.lastRun) > UpdateEvery && len(check) > 0
	if due {
		m.d.done = make(chan struct{})
	}
	m.d.mu.Unlock()

	if due {
		go m.checkRefs(context.WithoutCancel(ctx), check)
	}
	m.usage(running)
}

// versionOf returns an image's version, read once per image.
func (m *Manager) versionOf(ctx context.Context, ref string, img rawImage) string {
	if img.ID == "" {
		return version(ref, nil, nil)
	}
	if v, ok := m.d.versions[img.ID]; ok {
		return v
	}
	env, err := m.imageEnv(ctx, img.ID)
	if err != nil {
		return version(ref, img.Labels, nil) // try again next time
	}
	v := version(ref, img.Labels, env)
	m.d.versions[img.ID] = v
	return v
}

// CheckUpdates asks the registry now about every image in use; while a
// check runs already, it waits for that one.
func (m *Manager) CheckUpdates(ctx context.Context) error {
	m.d.mu.Lock()
	if done := m.d.done; done != nil {
		m.d.mu.Unlock()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	m.d.done = make(chan struct{}) // so List does not start a check of its own
	m.d.mu.Unlock()
	list, err := m.List(ctx)
	if err != nil {
		m.d.mu.Lock()
		close(m.d.done)
		m.d.done = nil
		m.d.mu.Unlock()
		return err
	}
	var refs []string
	for _, s := range list {
		for _, c := range s.Containers {
			ref := normalRef(c.Image)
			if c.Update != UpdatePinned && c.Update != UpdateLocal && !slices.Contains(refs, ref) {
				refs = append(refs, ref)
			}
		}
	}
	m.checkRefs(ctx, refs)
	return nil
}

// checkRefs asks the registry about each image name, four at a time.
func (m *Manager) checkRefs(ctx context.Context, refs []string) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, ref := range refs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			digest, err := m.remoteDigest(cctx, ref)
			r := remote{digest: digest, checked: m.now()}
			if err != nil {
				r.err = err.Error()
				m.Log.Info("update check failed", "image", ref, "err", err)
			}
			m.d.mu.Lock()
			m.d.remotes[ref] = r
			m.d.mu.Unlock()
		}()
	}
	wg.Wait()
	m.d.mu.Lock()
	m.d.lastRun = m.now()
	close(m.d.done)
	m.d.done = nil
	m.d.mu.Unlock()
}

// cgroupDirs are where Docker keeps a container's cgroup: with the systemd
// driver (the default on cgroup v2), then with cgroupfs.
func (m *Manager) cgroupDir(id string) string {
	for _, d := range []string{
		filepath.Join(m.Cgroups, "system.slice", "docker-"+id+".scope"),
		filepath.Join(m.Cgroups, "docker", id),
	} {
		if _, err := os.Stat(d); err == nil {
			return d
		}
	}
	return ""
}

// usage reads memory and CPU from each running container's cgroup. CPU is
// the use since the previous reading; a container without one is read twice,
// a moment apart.
func (m *Manager) usage(cs []*Container) {
	dirs := map[*Container]string{}
	for _, c := range cs {
		if d := m.cgroupDir(c.id); d != "" {
			dirs[c] = d
		}
	}
	m.d.mu.Lock()
	defer m.d.mu.Unlock()
	var fresh []*Container
	read := func(c *Container) bool {
		usec, ok := statValue(filepath.Join(dirs[c], "cpu.stat"), "usage_usec")
		if !ok {
			return false
		}
		now := m.now()
		prev, had := m.d.cpu[c.id]
		dt := now.Sub(prev.at)
		if had && dt < 100*time.Millisecond {
			// Read a moment ago (two lists at once): too short to measure.
			c.CPU = prev.pct
			return c.CPU != nil
		}
		s := cpuSample{usec: usec, at: now}
		if had && dt < 10*time.Minute && usec >= prev.usec {
			pct := float64(usec-prev.usec) / float64(dt.Microseconds()) * 100
			pct = float64(int(pct*10+0.5)) / 10
			s.pct, c.CPU = &pct, &pct
		}
		m.d.cpu[c.id] = s
		return c.CPU != nil
	}
	for c, d := range dirs {
		c.Memory, c.MemoryLimit = memory(d)
		if !read(c) {
			fresh = append(fresh, c)
		}
	}
	if len(fresh) > 0 && m.settle > 0 {
		m.d.mu.Unlock()
		time.Sleep(m.settle)
		m.d.mu.Lock()
		for _, c := range fresh {
			read(c)
		}
	}
	// Forget containers that are gone.
	for id := range m.d.cpu {
		if !slices.ContainsFunc(cs, func(c *Container) bool { return c.id == id }) {
			delete(m.d.cpu, id)
		}
	}
}

// memory is what docker stats shows: in use minus the page cache the
// kernel can drop at once, and the limit if there is one.
func memory(dir string) (used, limit int64) {
	b, err := os.ReadFile(filepath.Join(dir, "memory.current"))
	if err != nil {
		return 0, 0
	}
	used, _ = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if inactive, ok := statValue(filepath.Join(dir, "memory.stat"), "inactive_file"); ok && inactive < used {
		used -= inactive
	}
	if b, err := os.ReadFile(filepath.Join(dir, "memory.max")); err == nil {
		limit, _ = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64) // "max": 0
	}
	return used, limit
}

// statValue reads one "key value" line of a cgroup stat file.
func statValue(file, key string) (int64, bool) {
	f, err := os.Open(file)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), key+" "); ok {
			n, err := strconv.ParseInt(v, 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}
