package stacks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestComposeExample(t *testing.T) {
	md := "# App\n\n```bash\ndocker run -p 80:80 app\n```\n\n" +
		"Compose:\n\n```yaml\nservices:\n  app:\n    image: app:1\n```\n\n```yaml\nservices:\n  second: {}\n```\n"
	if got := composeExample(md); got != "services:\n  app:\n    image: app:1\n" {
		t.Errorf("composeExample = %q", got)
	}
	// Indented under a list item, and a block that only mentions services.
	md = "1. Write:\n   ```\n   name: x\n   services:\n     web:\n       image: nginx\n   ```\n"
	if got := composeExample(md); got != "name: x\nservices:\n  web:\n    image: nginx\n" {
		t.Errorf("composeExample indented = %q", got)
	}
	if got := composeExample("```\n  services:\n```\n"); got != "" {
		t.Errorf("composeExample nested services = %q", got)
	}
}

func TestReadmeTables(t *testing.T) {
	md := strings.Join([]string{
		"| Parameter | Function |",
		"| :----: | --- |",
		"| `-p 8096:8096` | Http webUI. |",
		"| `-p 7359:7359/udp` | Discovery. |",
		"| `-e PUID=1000` | for UserID |",
		"| `-v /config` | Settings, see [the docs](https://x). |",
		"",
		"| Variable | Default | Description |",
		"|---|---|---|",
		"| `DB_HOST` | `db` | Where the **database** is |",
		"| `lower_case` | - | not a variable name |",
		"",
		"| Version | Notes |",
		"|---|---|",
		"| RELEASE | not a variable table |",
	}, "\n")
	ports, vols, env := readmeTables(md)
	if len(ports) != 2 || ports[0].Port != "8096" || ports[0].Desc != "Http webUI." || ports[1].Port != "7359" || !ports[1].UDP {
		t.Errorf("ports = %+v", ports)
	}
	if len(vols) != 1 || vols[0].Path != "/config" || vols[0].Desc != "Settings, see the docs." {
		t.Errorf("volumes = %+v", vols)
	}
	if len(env) != 2 || env[0].Name != "PUID" || env[0].Value != "1000" || env[1].Name != "DB_HOST" || env[1].Value != "db" || env[1].Desc != "Where the database is" {
		t.Errorf("env = %+v", env)
	}
}

func TestLsioDesc(t *testing.T) {
	for in, want := range map[string]string{
		"Optional - Https webUI (you need to set up your own certificate).": "Https webUI (you need to set up your own certificate).",
		"Media goes here, e.g. `/data/movies`.":                             "Media goes here, e.g. /data/movies.",
		"(Optional) allows discovery":                                       "Allows discovery",
		"Optionally set the URL":                                            "Optionally set the URL",
	} {
		if got := lsioDesc(in); got != want {
			t.Errorf("lsioDesc(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLsioName(t *testing.T) {
	for in, want := range map[string]string{
		"lscr.io/linuxserver/jellyfin":   "jellyfin",
		"linuxserver/sonarr":             "sonarr",
		"ghcr.io/linuxserver/radarr":     "radarr",
		"jellyfin/jellyfin":              "",
		"lscr.io/linuxserver/mods/thing": "",
	} {
		if got := lsioName(in); got != want {
			t.Errorf("lsioName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGithubRepo(t *testing.T) {
	if o, n := githubRepo("https://github.com/dani-garcia/vaultwarden.git"); o != "dani-garcia" || n != "vaultwarden" {
		t.Errorf("githubRepo = %q %q", o, n)
	}
	if o, _ := githubRepo("https://gitlab.com/a/b"); o != "" {
		t.Errorf("githubRepo gitlab = %q", o)
	}
	if o, _ := githubRepo("https://github.com/a"); o != "" {
		t.Errorf("githubRepo no name = %q", o)
	}
}

func TestCleanLinks(t *testing.T) {
	got := cleanLinks([]Link{{"A", "https://x.org/"}, {"B", "javascript:alert(1)"}, {"C", ""}, {"D", "https://x.org"}, {"E", "http://y.org/a.git"}})
	if len(got) != 2 || got[0] != (Link{"A", "https://x.org"}) || got[1] != (Link{"E", "http://y.org/a"}) {
		t.Errorf("cleanLinks = %+v", got)
	}
}

// TestReadConfig: the index, this machine's manifest, its config; the
// token asked for as the registry's challenge says.
func TestReadConfig(t *testing.T) {
	cfg := `{"os":"linux","config":{"ExposedPorts":{"80/tcp":{}},"Volumes":{"/data":{}},"User":"1000","Labels":{"org.opencontainers.image.source":"https://github.com/acme/app"}}}`
	srv := tlsRegistry(t, cfg)
	ds := newDocSources()
	ds.client = srv.Client()
	ds.registry = func(string) string { return srv.URL }
	c, platforms, err := ds.readConfig(context.Background(), "example.org", "acme/app", "1.0")
	if err != nil {
		t.Fatal(err)
	}
	if len(platforms) != 2 || platforms[0] != "linux/s390x" {
		t.Errorf("platforms = %v", platforms)
	}
	if _, ok := c.ExposedPorts["80/tcp"]; !ok || c.User != "1000" || c.Labels["org.opencontainers.image.source"] == "" {
		t.Errorf("config = %+v", c)
	}
	if _, _, err := ds.readConfig(context.Background(), "example.org", "acme/none", "1.0"); err == nil || !strings.Contains(err.Error(), "does not have") {
		t.Errorf("missing image: %v", err)
	}
}

// tlsRegistry serves two images: an index with this machine's build and
// another, behind an anonymous token.
func tlsRegistry(t *testing.T, cfg string) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			w.Write([]byte(`{"token":"tok"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/token",service="test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v2/acme/app/manifests/1.0", "/v2/linuxserver/jelly/manifests/latest":
			w.Write([]byte(`{"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[
				{"digest":"sha256:other","platform":{"os":"linux","architecture":"s390x"}},
				{"digest":"sha256:att","platform":{"os":"unknown","architecture":"unknown"}},
				{"digest":"sha256:mine","platform":{"os":"linux","architecture":"` + runtime.GOARCH + `","variant":"` + armVariant() + `"}}]}`))
		case "/v2/acme/app/manifests/sha256:mine", "/v2/linuxserver/jelly/manifests/sha256:mine":
			w.Write([]byte(`{"config":{"digest":"sha256:cfg"}}`))
		case "/v2/acme/app/blobs/sha256:cfg", "/v2/linuxserver/jelly/blobs/sha256:cfg":
			w.Write([]byte(cfg))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestImageLinuxServer: LinuxServer.io's metadata first, the image's own
// ports and folders added, the image's defaults for named variables.
func TestImageLinuxServer(t *testing.T) {
	cfg := `{"config":{"ExposedPorts":{"8096/tcp":{},"9999/tcp":{}},"Volumes":{"/config":{}},"Env":["PUID=911","PATH=/bin"]}}`
	reg := tlsRegistry(t, cfg)
	lsio := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"repositories": map[string]any{"linuxserver": []any{
			map[string]any{"name": "jelly", "description": "A media server. More.", "github_url": "https://github.com/linuxserver/docker-jelly",
				"config": map[string]any{
					"application_setup": "javascript:bad",
					"networking":        "host",
					"env_vars":          []any{map[string]any{"name": "PUID", "value": "", "desc": "User ID", "optional": false}},
					"volumes":           []any{map[string]any{"path": "/config", "host_path": "/path/to/config", "desc": "Settings", "optional": false}},
					"ports":             []any{map[string]any{"external": "8096", "internal": "8096", "desc": "Web UI", "optional": false}, map[string]any{"external": "7359", "internal": "7359/udp", "desc": "Discovery", "optional": true}},
					"caps":              []any{map[string]any{"cap_add": "NET_ADMIN", "desc": "VPN", "optional": false}},
				}},
		}}}})
	}))
	t.Cleanup(lsio.Close)
	m := &Manager{now: time.Now, docs: newDocSources()}
	m.docs.client = reg.Client()
	m.docs.registry = func(string) string { return reg.URL }
	m.docs.lsio = lsio.URL
	info, err := m.Image(context.Background(), "lscr.io/linuxserver/jelly")
	if err != nil {
		t.Fatal(err)
	}
	if info.Docs != "linuxserver" || !info.Runs || info.ImageError != "" || info.DocsError != "" {
		t.Fatalf("info = %+v", info)
	}
	if len(info.Ports) != 3 || info.Ports[0].Desc != "Web UI" || !info.Ports[1].UDP || info.Ports[2].Port != "9999" {
		t.Errorf("ports = %+v", info.Ports)
	}
	if len(info.Volumes) != 1 || info.Volumes[0].Example != "/path/to/config" {
		t.Errorf("volumes = %+v", info.Volumes)
	}
	if len(info.Env) != 1 || info.Env[0].Value != "911" {
		t.Errorf("env = %+v", info.Env)
	}
	if len(info.Extra) != 2 || info.Extra[0].Key != "network_mode" || info.Extra[1].Value != "NET_ADMIN" {
		t.Errorf("extra = %+v", info.Extra)
	}
	if len(info.Links) != 1 || info.Links[0].URL != "https://github.com/linuxserver/docker-jelly" {
		t.Errorf("links = %+v", info.Links)
	}
}

func TestRankHits(t *testing.T) {
	hits := []SearchHit{
		{Image: "someone/jellyfin-tools", Source: "dockerhub", Pulls: 9e9},
		{Image: "jellyfin/jellyfin", Source: "dockerhub", Pulls: 5},
		{Image: "lscr.io/linuxserver/jellyfin", Source: "linuxserver", Pulls: 1},
		{Image: "other/media", Source: "dockerhub", Pulls: 9e9},
	}
	rankHits(hits, []string{"jellyfin"})
	got := []string{}
	for _, h := range hits {
		got = append(got, h.Image)
	}
	want := "lscr.io/linuxserver/jellyfin jellyfin/jellyfin someone/jellyfin-tools other/media"
	if strings.Join(got, " ") != want {
		t.Errorf("rank = %v", got)
	}
}
