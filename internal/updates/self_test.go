package updates

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// selfSetup serves release 0.3.5 to a byonas 0.3.4. sqv and dpkg are
// stand-ins: a signature is good when it says so.
func selfSetup(t *testing.T) (*Self, *fake, map[string]string) {
	m, f, dir := setup(t)
	const deb = "byonas_0.3.5_amd64.deb"
	files := map[string]string{deb: "the package", "SHA256SUMS.asc": "good"}
	files["SHA256SUMS"] = fmt.Sprintf("%x  %s\n%x  byonas_0.3.5_arm64.deb\n", sha256.Sum256([]byte(files[deb])), deb, sha256.Sum256(nil))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d, name := filepath.Split(r.URL.Path)
		body, ok := files[name]
		if !ok || d != "/latest/download/" && d != "/download/0.3.5/" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	m.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		switch name {
		case "sqv":
			if b, _ := os.ReadFile(args[2]); string(b) != "good" {
				return nil, errors.New("no good signature")
			}
			return nil, nil
		case "dpkg":
			if args[1] <= args[3] { // one digit each here
				return nil, errors.New("exit status 1")
			}
			return nil, nil
		}
		return f.run(ctx, name, args...)
	}
	s := &Self{Releases: srv.URL, ConfigFile: filepath.Join(dir, "etc/updates.json"), Dir: filepath.Join(dir, "cache"),
		Version: "0.3.4", Arch: "amd64", Apt: m, Log: m.Log}
	return s, f, files
}

func TestSelfCheck(t *testing.T) {
	for _, c := range []struct {
		name   string
		set    func(*Self, map[string]string)
		newest string
		fails  string
	}{
		{"newer", func(*Self, map[string]string) {}, "0.3.5", ""},
		{"the same", func(s *Self, _ map[string]string) { s.Version = "0.3.5" }, "", ""},
		{"a plain go build", func(s *Self, _ map[string]string) { s.Version = "dev" }, "", ""},
		{"another key", func(_ *Self, f map[string]string) { f["SHA256SUMS.asc"] = "bad" }, "", "not signed with the byonas release key"},
		{"not signed", func(_ *Self, f map[string]string) { delete(f, "SHA256SUMS.asc") }, "", "SHA256SUMS.asc: 404"},
		{"no package", func(s *Self, _ map[string]string) { s.Arch = "riscv64" }, "", "no package for riscv64"},
	} {
		s, _, files := selfSetup(t)
		c.set(s, files)
		err := s.Check(context.Background())
		st := s.Status()
		if st.Newest != c.newest || (err == nil) != (c.fails == "") || !strings.Contains(st.Error, c.fails) || (st.Checked > 0) != (err == nil) {
			t.Errorf("%s: %+v, %v", c.name, st, err)
		}
	}
}

func TestSelfFetch(t *testing.T) {
	for _, c := range []struct {
		name, version string
		set           func(*Self, map[string]string)
		fails         string
	}{
		{"good", "0.3.5", func(*Self, map[string]string) {}, ""},
		{"changed package", "0.3.5", func(_ *Self, f map[string]string) { f["byonas_0.3.5_amd64.deb"] = "another" }, "does not match its checksum"},
		{"another key", "0.3.5", func(_ *Self, f map[string]string) { f["SHA256SUMS.asc"] = "bad" }, "not signed"},
		{"older", "0.3.5", func(s *Self, _ map[string]string) { s.Version = "0.3.6" }, "is not newer"},
		{"not a version", "0.3.5;reboot", func(*Self, map[string]string) {}, "is not a release"},
		{"another release's files", "0.3.6", func(*Self, map[string]string) {}, "404"},
	} {
		s, _, files := selfSetup(t)
		c.set(s, files)
		file, err := s.Fetch(context.Background(), c.version)
		left, _ := filepath.Glob(filepath.Join(s.Dir, "*"))
		if c.fails != "" {
			if err == nil || !strings.Contains(err.Error(), c.fails) || len(left) > 0 {
				t.Errorf("%s: %v, left %v", c.name, err, left)
			}
			continue
		}
		if b, _ := os.ReadFile(file); err != nil || string(b) != "the package" || len(left) != 1 {
			t.Errorf("%s: %s %v, left %v", c.name, file, err, left)
		}
	}
}

func TestSelfUpdate(t *testing.T) {
	s, f, _ := selfSetup(t)
	ctx := context.Background()
	if err := s.Update(ctx, "0.3.5"); err == nil {
		t.Error("updated to a release it has not seen")
	}
	s.Check(ctx)
	if err := s.Update(ctx, "0.3.5"); err != nil {
		t.Fatal(err)
	}
	run := f.calls[len(f.calls)-1]
	if !strings.Contains(run, "echo 'byonas: byonas:0.3.5 ") || !strings.Contains(run, "byonasd -fetch-update 0.3.5 && {") ||
		!strings.Contains(run, "--no-remove install "+filepath.Join(s.Dir, "byonas_0.3.5_amd64.deb")+" &&") {
		t.Errorf("ran %s", run)
	}
	if !s.Status().Auto {
		t.Error("the daily look is off without a setting")
	}
	if err := s.SetAuto(false); err != nil || s.Status().Auto {
		t.Errorf("still on: %v", err)
	}
}
