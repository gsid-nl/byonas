package stacks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNormalRef(t *testing.T) {
	for in, want := range map[string]string{
		"nginx":                              "nginx:latest",
		"nginx:alpine":                       "nginx:alpine",
		"docker.io/library/nginx:alpine":     "nginx:alpine",
		"docker.io/linuxserver/jellyfin":     "linuxserver/jellyfin:latest",
		"ghcr.io/home-assistant/ha:stable":   "ghcr.io/home-assistant/ha:stable",
		"registry.local:5000/app":            "registry.local:5000/app:latest",
		"nginx@sha256:15306c4d74667b1bc983f": "nginx@sha256:15306c4d74667b1bc983f",
	} {
		if got := normalRef(in); got != want {
			t.Errorf("normalRef(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestVersion(t *testing.T) {
	b, err := os.ReadFile("testdata/image-nginx.json")
	if err != nil {
		t.Fatal(err)
	}
	var img struct {
		Config struct {
			Env    []string
			Labels map[string]string
		}
	}
	if err := json.Unmarshal(b, &img); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		ref    string
		labels map[string]string
		env    []string
		want   string
	}{
		{"nginx:alpine", img.Config.Labels, img.Config.Env, "1.31.11"},
		{"lscr.io/linuxserver/jellyfin:latest", map[string]string{"org.opencontainers.image.version": "10.10.3-ls46"}, nil, "10.10.3-ls46"},
		{"busybox", nil, nil, ""},
		{"redis:7-alpine", nil, []string{"PATH=/bin"}, "7-alpine"},
		{"ghcr.io/x/some-app:latest", nil, []string{"SOME_APP_VERSION=2.1"}, "2.1"},
	}
	for _, c := range cases {
		if got := version(c.ref, c.labels, c.env); got != c.want {
			t.Errorf("version(%s) = %q, want %q", c.ref, got, c.want)
		}
	}
}

func TestEndpoints(t *testing.T) {
	got := endpoints(map[string]string{
		"traefik.enable":                                        "true",
		"traefik.http.routers.photos.rule":                      "Host(`photos.example.nl`) || Host(`foto.example.nl`)",
		"traefik.http.routers.photos.tls.certresolver":          "le",
		"traefik.http.routers.lan.rule":                         "Host(`photos.lan`)",
		"traefik.http.services.photos.loadbalancer.server.port": "2283",
		"caddy":                      "media.example.nl, http://media.lan",
		"caddy.reverse_proxy":        "{{upstreams 8096}}",
		"com.docker.compose.project": "photos",
	})
	want := "https://foto.example.nl https://media.example.nl https://photos.example.nl http://media.lan http://photos.lan"
	if strings.Join(got, " ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, " "), want)
	}
	if got := endpoints(nil); got == nil || len(got) != 0 {
		t.Errorf("no labels: %v", got)
	}
}

// detailManager runs on the dev VM's containers and images, with a
// registry that has a newer busybox.
func detailManager(t *testing.T) (*Manager, *atomic.Int32) {
	b, err := os.ReadFile("testdata/images-vm.json")
	if err != nil {
		t.Fatal(err)
	}
	var imgs []rawImage
	if err := json.Unmarshal(b, &imgs); err != nil {
		t.Fatal(err)
	}
	asked := new(atomic.Int32)
	now := time.Unix(1_800_000_000, 0)
	m := &Manager{Root: "/opt/stacks", Log: slog.New(slog.NewTextHandler(io.Discard, nil)), jobs: map[string]*job{},
		now:        func() time.Time { return now },
		containers: func(context.Context) ([]rawContainer, error) { return vmContainers(t), nil },
		images:     func(context.Context) ([]rawImage, error) { return imgs, nil },
		imageEnv: func(_ context.Context, id string) ([]string, error) {
			if strings.HasPrefix(id, "sha256:1ee6c31b8203") {
				return []string{"NGINX_VERSION=1.31.11"}, nil
			}
			return nil, nil
		},
		containerImage: func(context.Context, string) (string, error) { return "", errors.New("not used") },
		remoteDigest: func(_ context.Context, ref string) (string, error) {
			asked.Add(1)
			switch ref {
			case "nginx:alpine":
				return "sha256:15306c4d74667b1bc983f3683fd35331b2eceb1325c860df6905b568b3a0ebbb", nil
			case "busybox:latest":
				return "sha256:0000000000000000000000000000000000000000000000000000000000000000", nil
			}
			return "", fmt.Errorf("unknown %s", ref)
		},
		Cgroups: t.TempDir(),
	}
	m.d.init()
	return m, asked
}

func updates(t *testing.T, m *Manager) string {
	t.Helper()
	list, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range list {
		for _, c := range s.Containers {
			out = append(out, fmt.Sprintf("%s=%s/%s", c.Name, c.Version, c.Update))
		}
	}
	return strings.Join(out, " ")
}

func TestUpdates(t *testing.T) {
	m, asked := detailManager(t)
	if got, want := updates(t, m), "broken-crash-1=/unchecked hello-web-1=1.31.11/unchecked other-idle-1=/unchecked"; got != want {
		t.Fatalf("before a check:\n got %s\nwant %s", got, want)
	}
	// The first list started a check in the background; one by hand waits.
	m.d.mu.Lock()
	done := m.d.done
	m.d.mu.Unlock()
	if done == nil {
		t.Fatal("the first list started no check")
	}
	<-done
	if err := m.CheckUpdates(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := updates(t, m), "broken-crash-1=/available hello-web-1=1.31.11/current other-idle-1=/available"; got != want {
		t.Fatalf("after a check:\n got %s\nwant %s", got, want)
	}
	// Two images, asked twice: by the background check and by hand; the
	// lists after that do not ask again within UpdateEvery.
	if n := asked.Load(); n != 4 {
		t.Errorf("registry asked %d times, want 4", n)
	}

	// A newer busybox is downloaded but the containers still run the old one.
	imgs, _ := m.images(context.Background())
	imgs = append(imgs, rawImage{ID: "sha256:new", RepoTags: []string{"busybox:latest"}, RepoDigests: []string{"busybox@sha256:00"}})
	for i := range imgs {
		if imgs[i].ID != "sha256:new" && len(imgs[i].RepoTags) > 0 && imgs[i].RepoTags[0] == "busybox:latest" {
			imgs[i].RepoTags = nil
		}
	}
	m.images = func(context.Context) ([]rawImage, error) { return imgs, nil }
	if got, want := updates(t, m), "broken-crash-1=/restart hello-web-1=1.31.11/current other-idle-1=/restart"; got != want {
		t.Fatalf("after a pull:\n got %s\nwant %s", got, want)
	}

	// An image built here has no digest: nothing to ask.
	m.images = func(context.Context) ([]rawImage, error) {
		return []rawImage{{ID: "sha256:1ee6c31b82039a3e2b2bfd0ea3bc7e8e66e2fa8ea2d0b3e4b8bc4f5f4c5c5c5c"}}, nil
	}
	if got := updates(t, m); !strings.Contains(got, "broken-crash-1=/local") {
		t.Errorf("local build: %s", got)
	}
}

func TestUsage(t *testing.T) {
	m, _ := detailManager(t)
	m.d.lastRun = m.now() // no update check in the background
	cs := vmContainers(t)
	var id string
	for _, c := range cs {
		if c.Names[0] == "/hello-web-1" {
			id = c.ID
		}
	}
	dir := filepath.Join(m.Cgroups, "system.slice", "docker-"+id+".scope")
	os.MkdirAll(dir, 0o755)
	write := func(usec int) {
		os.WriteFile(filepath.Join(dir, "cpu.stat"), []byte(fmt.Sprintf("usage_usec %d\nuser_usec 1\n", usec)), 0o644)
	}
	os.WriteFile(filepath.Join(dir, "memory.current"), []byte("5177344\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "memory.stat"), []byte("anon 4079616\ninactive_file 81920\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "memory.max"), []byte("max\n"), 0o644)
	write(1_000_000)

	hello := func() Container {
		list, err := m.List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range list {
			for _, c := range s.Containers {
				if c.Name == "hello-web-1" {
					return c
				}
			}
		}
		t.Fatal("no hello-web-1")
		return Container{}
	}
	c := hello()
	if c.Memory != 5177344-81920 || c.MemoryLimit != 0 || c.CPU != nil {
		t.Fatalf("first reading: memory %d limit %d cpu %v", c.Memory, c.MemoryLimit, c.CPU)
	}
	// 15 s later the container used 3 s of CPU: 20% of one core.
	now := m.now().Add(15 * time.Second)
	m.now = func() time.Time { return now }
	write(4_000_000)
	os.WriteFile(filepath.Join(dir, "memory.max"), []byte("536870912\n"), 0o644)
	c = hello()
	if c.CPU == nil || *c.CPU != 20 || c.MemoryLimit != 512<<20 {
		t.Fatalf("second reading: cpu %v limit %d", c.CPU, c.MemoryLimit)
	}
}
