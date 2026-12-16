package updates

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
)

// simulate is apt-get -s dist-upgrade with a security update, a point
// release update, a new kernel and one removal.
const simulate = `Reading package lists...
Building dependency tree...
Calculating upgrade...
The following packages will be upgraded:
   libc6 linux-image-amd64 tzdata
Remv linux-image-6.12.38+deb13-amd64 [6.12.38-1]
Inst libc6 [2.41-12] (2.41-12+deb13u1 Debian-Security:13/stable-security [amd64])
Inst linux-image-6.12.41+deb13-amd64 (6.12.41-1 Debian:13.2/stable, Debian-Security:13/stable-security [amd64])
Inst linux-image-amd64 [6.12.38-1] (6.12.41-1 Debian:13.2/stable [amd64]) []
Inst tzdata [2025b-4] (2025b-4+deb13u1 Debian:13.2/stable-updates [all])
Conf libc6 (2.41-12+deb13u1 Debian-Security:13/stable-security [amd64])
`

func TestParseSimulate(t *testing.T) {
	pkgs, removals := parseSimulate([]byte(simulate))
	var got []string
	for _, p := range pkgs {
		got = append(got, p.Name+" "+p.From+">"+p.To+" "+map[bool]string{true: "security", false: "-"}[p.Security])
	}
	want := []string{
		"libc6 2.41-12>2.41-12+deb13u1 security",
		"linux-image-6.12.41+deb13-amd64 >6.12.41-1 security",
		"linux-image-amd64 6.12.38-1>6.12.41-1 -",
		"tzdata 2025b-4>2025b-4+deb13u1 -",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	if !slices.Equal(removals, []string{"linux-image-6.12.38+deb13-amd64"}) {
		t.Errorf("removals %v", removals)
	}
}

func TestKernelLess(t *testing.T) {
	for _, c := range []struct {
		a, b string
		less bool
	}{
		{"6.12.38+deb13-amd64", "6.12.41+deb13-amd64", true},
		{"6.12.9+deb13-amd64", "6.12.41+deb13-amd64", true},
		{"6.12.121+deb13-cloud-amd64", "6.12.119+deb13-cloud-amd64", false},
		{"6.12.41+deb13-amd64", "6.12.41+deb13-amd64", false},
	} {
		if got := kernelLess(c.a, c.b); got != c.less {
			t.Errorf("kernelLess(%s, %s) = %v", c.a, c.b, got)
		}
	}
}

type fake struct {
	active   string
	modules  []string // kernels with a zfs module
	calls    []string
	periodic string
}

func (f *fake) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	switch name {
	case "apt-get":
		return []byte(simulate), nil
	case "systemctl":
		return []byte(f.active + "\n"), nil
	case "modinfo":
		if slices.Contains(f.modules, args[1]) {
			return []byte("/lib/modules/" + args[1] + "/updates/dkms/zfs.ko.xz\n"), nil
		}
		return nil, errors.New("modinfo: ERROR: Module zfs not found.")
	case "apt-config":
		return []byte("APT::Periodic \"\";\n" + f.periodic), nil
	case "systemd-run":
		return nil, nil
	}
	return nil, errors.New("unexpected " + name)
}

func setup(t *testing.T) (*Manager, *fake, string) {
	dir := t.TempDir()
	for _, f := range []string{"boot/vmlinuz-6.12.38+deb13-amd64", "boot/vmlinuz-6.12.41+deb13-amd64", "lists/deb.debian.org_dists_trixie_InRelease", "bin/unattended-upgrade"} {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o755)
		os.WriteFile(filepath.Join(dir, f), nil, 0o644)
	}
	os.WriteFile(filepath.Join(dir, "osrelease"), []byte("6.12.38+deb13-amd64\n"), 0o644)
	f := &fake{active: "inactive", modules: []string{"6.12.38+deb13-amd64"}}
	m := &Manager{
		Lists: filepath.Join(dir, "lists"), LogFile: filepath.Join(dir, "state/apt.log"), AutoConf: filepath.Join(dir, "20auto-upgrades"),
		Unattended: filepath.Join(dir, "bin/unattended-upgrade"), Boot: filepath.Join(dir, "boot"),
		RebootFile: filepath.Join(dir, "reboot-required"), OSRelease: filepath.Join(dir, "osrelease"),
		Unit: "byonas-apt.service", Log: slog.New(slog.NewTextHandler(io.Discard, nil)), run: f.run,
	}
	return m, f, dir
}

func TestStatusAndReboot(t *testing.T) {
	m, f, _ := setup(t)
	ctx := context.Background()
	st, err := m.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Packages) != 4 || st.Checked == 0 || st.Job != nil || !st.Auto.Installed || st.Auto.Enabled {
		t.Errorf("status %+v", st)
	}
	// A newer kernel without its ZFS module: a reboot is needed, and refused.
	if r := st.Reboot; !r.Needed || r.Newest != "6.12.41+deb13-amd64" || r.ZFSReady {
		t.Errorf("reboot %+v", r)
	}
	if err := m.RebootNow(ctx); err == nil || !strings.Contains(err.Error(), "no ZFS module") {
		t.Errorf("reboot without the module: %v", err)
	}
	f.modules = append(f.modules, "6.12.41+deb13-amd64")
	if err := m.RebootNow(ctx); err != nil {
		t.Error(err)
	}
	if f.calls[len(f.calls)-1] != "systemctl reboot" {
		t.Errorf("last call %s", f.calls[len(f.calls)-1])
	}
}

func TestInstallJob(t *testing.T) {
	m, f, _ := setup(t)
	ctx := context.Background()
	if err := m.Install(ctx, "security"); err != nil {
		t.Fatal(err)
	}
	run := f.calls[len(f.calls)-1]
	// Only the installed packages with a security update; the new kernel
	// package comes along as a dependency.
	if !strings.HasPrefix(run, "systemd-run --unit=byonas-apt.service") || !strings.Contains(run, "install --only-upgrade libc6; echo") ||
		!strings.Contains(run, "StandardOutput=truncate:"+m.LogFile) || !strings.Contains(run, "NEEDRESTART_MODE=l") {
		t.Errorf("ran %s", run)
	}
	if err := m.Install(ctx, "everything"); err == nil {
		t.Error("installed everything")
	}

	// The unit writes its log; while it runs, a second job is refused.
	os.WriteFile(m.LogFile, []byte("byonas: security 1796990000\nReading package lists...\nSetting up libc6 (2.41-12+deb13u1) ...\n"), 0o644)
	f.active = "active"
	if err := m.Refresh(ctx); err == nil || !strings.Contains(err.Error(), "already busy") {
		t.Errorf("second job: %v", err)
	}
	st, _ := m.Status(ctx)
	if j := st.Job; j == nil || !j.Running || j.What != "security" || j.Started != 1796990000 || !strings.HasPrefix(j.Output, "Reading package lists") {
		t.Errorf("running job %+v", st.Job)
	}
	os.WriteFile(m.LogFile, []byte("byonas: security 1796990000\nSetting up libc6 (2.41-12+deb13u1) ...\nbyonas: exit 0\n"), 0o644)
	f.active = "inactive"
	st, _ = m.Status(ctx)
	if j := st.Job; j.Running || !j.OK || strings.Contains(j.Output, "exit") {
		t.Errorf("finished job %+v", j)
	}
	// Killed half way: no exit line.
	os.WriteFile(m.LogFile, []byte("byonas: all 1796990000\nUnpacking tzdata ...\n"), 0o644)
	st, _ = m.Status(ctx)
	if j := st.Job; j.Running || j.OK || !strings.Contains(j.Output, "stopped before it finished") {
		t.Errorf("killed job %+v", j)
	}
}

func TestSetAuto(t *testing.T) {
	m, f, _ := setup(t)
	ctx := context.Background()
	os.WriteFile(m.AutoConf, []byte("// keep me\nAPT::Periodic::Unattended-Upgrade \"0\";\n"), 0o644)
	f.periodic = "APT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"1\";\n"
	if err := m.SetAuto(ctx, true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(m.AutoConf)
	if string(b) != "// keep me\nAPT::Periodic::Unattended-Upgrade \"1\";\nAPT::Periodic::Update-Package-Lists \"1\";\n" {
		t.Errorf("20auto-upgrades:\n%s", b)
	}
	// Another file still says 0: say so.
	f.periodic = "APT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"0\";\n"
	if err := m.SetAuto(ctx, true); err == nil || !strings.Contains(err.Error(), "another file") {
		t.Errorf("overridden: %v", err)
	}
}

// TestInstallPackage: only names from Installable, apt with --no-remove,
// and the job named after what was asked.
func TestInstallPackage(t *testing.T) {
	m, f, _ := setup(t)
	ctx := context.Background()
	if err := m.InstallPackage(ctx, "openssh-server; rm -rf /"); err == nil {
		t.Fatal("installed a name that is not in the list")
	}
	if err := m.InstallPackage(ctx, "msmtp-mta"); err != nil {
		t.Fatal(err)
	}
	run := f.calls[len(f.calls)-1]
	if !strings.HasPrefix(run, "systemd-run --unit=byonas-apt.service") || !strings.Contains(run, "byonas: install:msmtp-mta ") ||
		!strings.Contains(run, "dpkg --force-confdef --force-confold --configure -a; apt-get update && apt-get -y -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold --no-remove install msmtp-mta bsd-mailx; echo") {
		t.Errorf("ran %s", run)
	}
	os.WriteFile(m.LogFile, []byte("byonas: install:msmtp-mta 1796990000\nSetting up msmtp-mta ...\nbyonas: exit 0\n"), 0o644)
	if j := m.Job(ctx); j == nil || j.What != "install:msmtp-mta" || !j.OK || j.Running {
		t.Errorf("job %+v", j)
	}
}
