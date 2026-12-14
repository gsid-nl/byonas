package nextcloud

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/gsid-nl/byonas/internal/certs"
	"github.com/gsid-nl/byonas/internal/zfs"
)

type fakeStacks struct {
	root    string
	saved   string
	started []string
	saveErr error
	exec    func(args []string) (string, error)
	tags    []string
}

func (f *fakeStacks) Save(ctx context.Context, name, content string) error {
	if f.saveErr != nil {
		return f.saveErr
	}
	f.saved = content
	return os.WriteFile(filepath.Join(f.root, name, "compose.yaml"), []byte(content), 0o644)
}
func (f *fakeStacks) Start(name, action string) error {
	f.started = append(f.started, name+" "+action)
	return nil
}
func (f *fakeStacks) Exec(ctx context.Context, name, service, user string, args ...string) (string, error) {
	if f.exec == nil {
		return "", errors.New("not running")
	}
	return f.exec(args)
}
func (f *fakeStacks) Tags(ctx context.Context, repo string) ([]string, error) {
	return f.tags, nil
}
func (f *fakeStacks) RestartRunning(ctx context.Context, name, service string) error {
	f.started = append(f.started, name+" restart "+service)
	return nil
}

type fakeCerts struct{ added []string }

func (f *fakeCerts) AddApp(host, dir string) error {
	f.added = append(f.added, host+" "+dir)
	return nil
}
func (f *fakeCerts) App(dir string) (certs.AppStatus, bool) { return certs.AppStatus{}, false }

// setup is a Manager on temp folders: pool tank mounted at <tmp>/tank.
func setup(t *testing.T) (*Manager, *fakeStacks, *fakeCerts, *[]string) {
	t.Helper()
	tmp := t.TempDir()
	st := &fakeStacks{root: filepath.Join(tmp, "stacks")}
	c := &fakeCerts{}
	var log []string
	datasets := []zfs.Dataset{{Name: "tank", Type: "filesystem", Mounted: true, Mountpoint: filepath.Join(tmp, "tank"),
		Schedule: zfs.Prop{Value: "-"}}}
	os.MkdirAll(filepath.Join(tmp, "tank"), 0o755)
	m := &Manager{Root: st.root, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Stacks: st, Certs: c, watch: 0,
		listDatasets: func(context.Context) ([]zfs.Dataset, error) { return datasets, nil },
		createDataset: func(_ context.Context, name string, props map[string]string) error {
			var kv []string
			for k, v := range props {
				kv = append(kv, k+"="+v)
			}
			log = append(log, "create "+name+" "+strings.Join(kv, ","))
			return os.MkdirAll(filepath.Join(tmp, name), 0o755)
		},
		destroy: func(_ context.Context, name string, recursive bool) error {
			log = append(log, "destroy "+name)
			return os.RemoveAll(filepath.Join(tmp, name))
		},
		chown: func(path string, uid, gid int) error {
			log = append(log, "chown "+strings.TrimPrefix(path, tmp))
			return nil
		},
		portFree:   func(port int) bool { return port != 8080 },
		selfSigned: certs.SelfSigned,
		now:        time.Now,
	}
	return m, st, c, &log
}

var good = InstallArgs{Parent: "tank", Host: "Cloud.Home.Example.com.", Port: 8443, AdminUser: "guido", AdminPassword: "correct horse battery"}

func TestInstall(t *testing.T) {
	m, st, c, log := setup(t)
	m.portFree = func(port int) bool { return port != 8443 }
	if s, _ := m.Status(context.Background()); s.Set || s.FreePort != 9443 {
		t.Errorf("before: %+v", s)
	}
	m.portFree = func(port int) bool { return port != 8080 }
	if err := m.Install(context.Background(), good); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"create tank/nextcloud byonas:snapshots=hourly=24,daily=14,weekly=8,monthly=6",
		"create tank/nextcloud/html ", "create tank/nextcloud/data ", "create tank/nextcloud/db recordsize=16K",
		"chown /tank/nextcloud/html", "chown /tank/nextcloud/data",
	}
	if !slices.Equal(*log, want) {
		t.Errorf("steps:\n%s\nwant\n%s", strings.Join(*log, "\n"), strings.Join(want, "\n"))
	}
	if !slices.Equal(st.started, []string{"nextcloud up"}) {
		t.Errorf("started %v", st.started)
	}
	dir := m.dir()
	if len(c.added) != 1 || c.added[0] != "cloud.home.example.com "+filepath.Join(dir, "certs") {
		t.Errorf("certificate %v", c.added)
	}
	modes := map[string]os.FileMode{".env": 0o600, "secrets/admin_password": 0o600, "secrets": 0o700, "certs": 0o700,
		"certs/privkey.pem": 0o600, "hooks/byonas.sh": 0o755, "byonas/join-groups.sh": 0o755, "Caddyfile": 0o644}
	for name, mode := range modes {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil || fi.Mode().Perm() != mode {
			t.Errorf("%s: %v %v, want %v", name, fi.Mode().Perm(), err, mode)
		}
	}
	env, _ := os.ReadFile(filepath.Join(dir, ".env"))
	if !strings.Contains(string(env), "NEXTCLOUD_HOST=cloud.home.example.com\nADMIN_USER=guido\nDB_PASSWORD=") {
		t.Errorf(".env: %s", env)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "secrets/admin_password")); string(b) != good.AdminPassword {
		t.Errorf("secret %q", b)
	}
	var compose struct {
		Services map[string]struct {
			Image   string   `yaml:"image"`
			Ports   []string `yaml:"ports"`
			Volumes []string `yaml:"volumes"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(st.saved), &compose); err != nil {
		t.Fatal(err)
	}
	if s := compose.Services["proxy"]; !slices.Equal(s.Ports, []string{"8443:443"}) {
		t.Errorf("proxy ports %v", s.Ports)
	}
	if s := compose.Services["db"]; len(s.Volumes) != 2 || !strings.HasSuffix(s.Volumes[0], "/tank/nextcloud/db:/var/lib/mysql") || !strings.HasSuffix(s.Volumes[1], "/tank/nextcloud/dumps:/dumps") {
		t.Errorf("db volumes %v", s.Volumes)
	}
	if compose.Services["nextcloud"].Image != "nextcloud:35-apache" || compose.Services["cron"].Image != compose.Services["nextcloud"].Image {
		t.Errorf("images %+v", compose.Services)
	}
	caddy, _ := os.ReadFile(filepath.Join(dir, "Caddyfile"))
	if !strings.Contains(string(caddy), "https://cloud.home.example.com {") {
		t.Errorf("Caddyfile:\n%s", caddy)
	}

	s, err := m.Status(context.Background())
	if err != nil || !s.Set || s.Host != "cloud.home.example.com" || s.Port != 8443 || s.Installed {
		t.Errorf("status %+v %v", s, err)
	}
	os.MkdirAll(filepath.Join(filepath.Dir(dir), "..", "tank/nextcloud/html/config"), 0o755)
	os.WriteFile(filepath.Join(filepath.Dir(dir), "..", "tank/nextcloud/html/config/config.php"), []byte("<?php\n$CONFIG = array (\n  'installed' => true,\n);"), 0o644)
	if s, _ := m.Status(context.Background()); !s.Installed {
		t.Errorf("not installed after config.php: %+v", s)
	}

	if err := m.Install(context.Background(), good); err == nil || !strings.Contains(err.Error(), "exists already") {
		t.Errorf("second install: %v", err)
	}
}

func TestInstallUndo(t *testing.T) {
	m, st, _, log := setup(t)
	st.saveErr = errors.New("compose says no")
	if err := m.Install(context.Background(), good); err == nil {
		t.Fatal("no error")
	}
	if _, err := os.Stat(m.dir()); !os.IsNotExist(err) {
		t.Errorf("stack folder left: %v", err)
	}
	if last := (*log)[len(*log)-1]; last != "destroy tank/nextcloud" {
		t.Errorf("last step %q", last)
	}
	if len(st.started) != 0 {
		t.Errorf("started %v", st.started)
	}
}

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		change func(*InstallArgs)
		want   string
	}{
		{func(a *InstallArgs) { a.Host = "cloud" }, "not a host name"},
		{func(a *InstallArgs) { a.Host = "-x.example.com" }, "not a host name"},
		{func(a *InstallArgs) { a.Port = 443 }, "between 1024"},
		{func(a *InstallArgs) { a.Port = 8080 }, "in use"},
		{func(a *InstallArgs) { a.AdminUser = "a b" }, "user name"},
		{func(a *InstallArgs) { a.AdminUser = "-x" }, "user name"},
		{func(a *InstallArgs) { a.AdminPassword = "short" }, "10 characters"},
		{func(a *InstallArgs) { a.AdminPassword = "long enough\nreally" }, "line break"},
		{func(a *InstallArgs) { a.Parent = "nope" }, "no filesystem"},
		{func(a *InstallArgs) { a.Parent = "tank/../x" }, "invalid dataset"},
	} {
		m, _, _, log := setup(t)
		a := good
		tc.change(&a)
		if err := m.Install(context.Background(), a); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %v, want %q", a, err, tc.want)
		}
		if len(*log) != 0 {
			t.Errorf("%+v: did %v", a, *log)
		}
	}
}

func TestLanHostNoLetsEncrypt(t *testing.T) {
	m, _, c, _ := setup(t)
	a := good
	a.Host = "cloud.lan"
	if err := m.Install(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if len(c.added) != 0 {
		t.Errorf("asked Let's Encrypt for %v", c.added)
	}
	if b, err := os.ReadFile(filepath.Join(m.dir(), "certs", "fullchain.pem")); err != nil || !strings.Contains(string(b), "CERTIFICATE") {
		t.Errorf("no self-signed certificate: %v", err)
	}
}

func TestCertSaved(t *testing.T) {
	m, st, _, _ := setup(t)
	m.CertSaved("/elsewhere/certs")
	m.CertSaved(filepath.Join(m.dir(), "certs"))
	if !slices.Equal(st.started, []string{"nextcloud restart proxy"}) {
		t.Errorf("%v", st.started)
	}
}
