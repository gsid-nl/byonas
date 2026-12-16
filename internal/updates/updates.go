// Package updates shows the apt updates waiting for this machine and
// installs them, says when a reboot is needed (and whether ZFS will come
// back after it), and switches Debian's automatic security updates on or
// off.
//
// apt runs in a transient systemd unit (byonas-apt.service), not as a child
// of byonasd: an upgrade may restart byonasd, and must not die with it. Its
// output goes to a log file, which ends with the exit code; that file and
// the unit's state are the job, so byonasd knows how it went also after a
// restart of its own.
package updates

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gsid-nl/byonas/internal/atomicfile"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/statedir"
)

// Package is an update waiting to be installed.
type Package struct {
	Name     string `json:"name"`
	From     string `json:"from,omitempty"` // the installed version; "" for a new package
	To       string `json:"to"`
	Origin   string `json:"origin"` // Debian:13.2/stable, Debian-Security:13/stable-security
	Security bool   `json:"security"`
}

// Job is the last apt run.
type Job struct {
	What    string `json:"what"` // refresh, security or all
	Started int64  `json:"started"`
	Running bool   `json:"running"`
	OK      bool   `json:"ok"`
	Output  string `json:"output"` // its last part
}

// Reboot says whether the machine needs one.
type Reboot struct {
	Needed  bool   `json:"needed"`
	Why     string `json:"why,omitempty"`
	Running string `json:"running"` // the kernel that runs
	Newest  string `json:"newest"`  // the newest kernel installed
	// ZFSReady: there is a ZFS module for the newest kernel, or ZFS is
	// not used. Without it the pools do not import after a reboot.
	ZFSReady bool `json:"zfs_ready"`
}

// Auto is Debian's automatic security updates (unattended-upgrades).
type Auto struct {
	Installed bool `json:"installed"`
	Enabled   bool `json:"enabled"`
}

// Status is what updates.status returns.
type Status struct {
	Checked  int64     `json:"checked"` // when the package lists were fetched, unix time
	Packages []Package `json:"packages"`
	Removals []string  `json:"removals"` // packages installing all would remove
	Reboot   Reboot    `json:"reboot"`
	Auto     Auto      `json:"auto"`
	Job      *Job      `json:"job,omitempty"`
}

// Manager reads and installs the updates. The paths are fields so tests
// can point them elsewhere.
type Manager struct {
	Lists, LogFile, AutoConf, Unattended string
	Boot, RebootFile, OSRelease          string
	Unit                                 string
	// AptDir holds sources.list; Distro is os-release, for the codename.
	AptDir, Distro string
	Log            *slog.Logger

	mu       sync.Mutex
	packages []Package // the last list, shown while apt runs
	removals []string
	run      func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// NewManager returns the Manager of this machine.
func NewManager(log *slog.Logger) *Manager {
	return &Manager{
		Lists:      "/var/lib/apt/lists",
		LogFile:    filepath.Join(statedir.Dir, "apt.log"),
		AutoConf:   "/etc/apt/apt.conf.d/20auto-upgrades",
		Unattended: "/usr/bin/unattended-upgrade",
		Boot:       "/boot",
		RebootFile: "/run/reboot-required",
		OSRelease:  "/proc/sys/kernel/osrelease",
		Unit:       "byonas-apt.service",
		AptDir:     "/etc/apt",
		Distro:     "/etc/os-release",
		Log:        log,
		run:        run,
	}
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if err != nil && errOut.Len() > 0 {
		err = errors.New(strings.TrimSpace(errOut.String()))
	}
	return out.Bytes(), err
}

// inst matches a line of apt-get -s: Inst name [installed] (new origins [arch]).
var inst = regexp.MustCompile(`^Inst (\S+) (?:\[([^\]]+)\] )?\((\S+) (.+?) \[[^\]]+\]\)`)

// parseSimulate reads what apt-get -s dist-upgrade would do.
func parseSimulate(out []byte) (pkgs []Package, removals []string) {
	pkgs, removals = []Package{}, []string{}
	for l := range strings.SplitSeq(string(out), "\n") {
		if m := inst.FindStringSubmatch(l); m != nil {
			p := Package{Name: m[1], From: m[2], To: m[3], Origin: m[4]}
			p.Security = strings.Contains(p.Origin, "Security") || strings.Contains(p.Origin, "-security")
			pkgs = append(pkgs, p)
		} else if name, ok := strings.CutPrefix(l, "Remv "); ok {
			removals = append(removals, strings.Fields(name)[0])
		}
	}
	return pkgs, removals
}

// checked is when apt last fetched its package lists.
func (m *Manager) checked() int64 {
	var newest int64
	files, _ := filepath.Glob(filepath.Join(m.Lists, "*Release"))
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && fi.ModTime().Unix() > newest {
			newest = fi.ModTime().Unix()
		}
	}
	return newest
}

// job reads the state of the last apt run from its unit and its log.
func (m *Manager) job(ctx context.Context) *Job {
	f, err := os.Open(m.LogFile)
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, _ := f.Stat()
	var head [256]byte
	n, _ := f.Read(head[:])
	first, _, _ := strings.Cut(string(head[:n]), "\n")
	f2 := strings.Fields(strings.TrimPrefix(first, "byonas: "))
	j := &Job{}
	if len(f2) >= 2 {
		j.What = f2[0]
		j.Started, _ = strconv.ParseInt(f2[1], 10, 64)
	}
	const keep = 16 << 10
	start := max(fi.Size()-keep, 0)
	f.Seek(start, io.SeekStart)
	body, _ := io.ReadAll(f)
	text := string(body)
	if start > 0 {
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			text = text[i+1:]
		}
	}
	out, _ := m.run(ctx, "systemctl", "show", "-p", "ActiveState", "--value", m.Unit)
	switch strings.TrimSpace(string(out)) {
	case "active", "activating", "deactivating", "reloading":
		j.Running = true
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	last := lines[len(lines)-1]
	if code, ok := strings.CutPrefix(last, "byonas: exit "); ok {
		j.OK = code == "0"
		text = strings.Join(lines[:len(lines)-1], "\n")
	} else if !j.Running {
		text += "\n(apt stopped before it finished)"
	}
	j.Output = strings.TrimPrefix(text, first+"\n")
	return j
}

// kernelLess compares kernel versions part by part: numbers as numbers.
func kernelLess(a, b string) bool {
	split := func(s string) []string {
		var parts []string
		cur := ""
		for i, r := range s {
			if i > 0 && unicode.IsDigit(r) != unicode.IsDigit(rune(s[i-1])) {
				parts = append(parts, cur)
				cur = ""
			}
			cur += string(r)
		}
		return append(parts, cur)
	}
	pa, pb := split(a), split(b)
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] == pb[i] {
			continue
		}
		na, ea := strconv.Atoi(pa[i])
		nb, eb := strconv.Atoi(pb[i])
		if ea == nil && eb == nil {
			return na < nb
		}
		return pa[i] < pb[i]
	}
	return len(pa) < len(pb)
}

func (m *Manager) reboot(ctx context.Context) Reboot {
	r := Reboot{ZFSReady: true}
	if b, err := os.ReadFile(m.OSRelease); err == nil {
		r.Running = strings.TrimSpace(string(b))
	}
	r.Newest = r.Running
	kernels, _ := filepath.Glob(filepath.Join(m.Boot, "vmlinuz-*"))
	for _, k := range kernels {
		if v := strings.TrimPrefix(filepath.Base(k), "vmlinuz-"); kernelLess(r.Newest, v) {
			r.Newest = v
		}
	}
	switch {
	case r.Newest != r.Running:
		r.Needed, r.Why = true, "kernel "+r.Newest+" is installed; "+r.Running+" runs"
	case fileExists(m.RebootFile):
		r.Needed, r.Why = true, "an update asks for it ("+m.RebootFile+")"
	}
	if r.Newest != r.Running {
		_, errRunning := m.run(ctx, "modinfo", "-k", r.Running, "-F", "filename", "zfs")
		_, errNewest := m.run(ctx, "modinfo", "-k", r.Newest, "-F", "filename", "zfs")
		r.ZFSReady = errRunning != nil || errNewest == nil
	}
	return r
}

func fileExists(f string) bool {
	_, err := os.Stat(f)
	return err == nil
}

var periodic = regexp.MustCompile(`^APT::Periodic::(Update-Package-Lists|Unattended-Upgrade) "([^"]*)";$`)

func (m *Manager) auto(ctx context.Context) Auto {
	a := Auto{Installed: fileExists(m.Unattended)}
	out, err := m.run(ctx, "apt-config", "dump", "APT::Periodic")
	if err != nil {
		return a
	}
	got := map[string]string{}
	for l := range strings.SplitSeq(string(out), "\n") {
		if mm := periodic.FindStringSubmatch(strings.TrimSpace(l)); mm != nil {
			got[mm[1]] = mm[2]
		}
	}
	a.Enabled = a.Installed && got["Unattended-Upgrade"] != "" && got["Unattended-Upgrade"] != "0" &&
		got["Update-Package-Lists"] != "" && got["Update-Package-Lists"] != "0"
	return a
}

// Status reads the updates; while apt runs, the list from before.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := Status{Checked: m.checked(), Job: m.job(ctx), Reboot: m.reboot(ctx), Auto: m.auto(ctx)}
	if st.Job == nil || !st.Job.Running || m.packages == nil {
		out, err := m.run(ctx, "apt-get", "-s", "-o", "Debug::NoLocking=1", "dist-upgrade")
		if err != nil {
			return Status{}, fmt.Errorf("apt-get -s dist-upgrade: %v", err)
		}
		m.packages, m.removals = parseSimulate(out)
	}
	st.Packages, st.Removals = m.packages, m.removals
	return st, nil
}

var pkgName = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]*(:[a-z0-9]+)?$`)

// start runs apt in byonas-apt.service. script is built here from fixed
// commands and checked package names only.
func (m *Manager) start(ctx context.Context, what, script string) error {
	if j := m.job(ctx); j != nil && j.Running {
		return rpc.BadRequest("apt is already busy (%s)", j.What)
	}
	if err := os.MkdirAll(filepath.Dir(m.LogFile), 0o755); err != nil {
		return err
	}
	full := fmt.Sprintf("echo 'byonas: %s %d'; %s; echo \"byonas: exit $?\"", what, time.Now().Unix(), script)
	out, err := m.run(ctx, "systemd-run", "--unit="+m.Unit, "--collect", "--quiet", "--service-type=exec",
		"--description=byonas: apt "+what,
		"-p", "StandardOutput=truncate:"+m.LogFile, "-p", "StandardError=inherit",
		"--setenv=DEBIAN_FRONTEND=noninteractive", "--setenv=NEEDRESTART_MODE=l", "--setenv=LC_ALL=C",
		"--setenv=PATH=/usr/sbin:/usr/bin:/sbin:/bin",
		"/bin/sh", "-c", full)
	if err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: strings.TrimSpace(string(out) + " " + err.Error())}
	}
	m.Log.Info("apt started", "what", what)
	return nil
}

// finish has dpkg set up what an earlier run left half done, when the power
// went out or someone stopped it: until then apt refuses every install. With
// nothing left over it does nothing; what still fails is up to apt to say.
const finish = "dpkg --force-confdef --force-confold --configure -a; "

const upgradeOpts = "-y -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold"

// Refresh fetches the package lists (apt-get update).
func (m *Manager) Refresh(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.start(ctx, "refresh", "apt-get update")
}

// Install installs the security updates, or all of them. A changed
// configuration file of a package keeps your version.
func (m *Manager) Install(ctx context.Context, what string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch what {
	case "all":
		return m.start(ctx, what, finish+"apt-get "+upgradeOpts+" dist-upgrade")
	case "security":
		out, err := m.run(ctx, "apt-get", "-s", "-o", "Debug::NoLocking=1", "dist-upgrade")
		if err != nil {
			return err
		}
		pkgs, _ := parseSimulate(out)
		var names []string
		for _, p := range pkgs {
			if p.Security && p.From != "" && pkgName.MatchString(p.Name) {
				names = append(names, p.Name)
			}
		}
		if len(names) == 0 {
			return rpc.BadRequest("there are no security updates")
		}
		return m.start(ctx, what, finish+"apt-get "+upgradeOpts+" install --only-upgrade "+strings.Join(names, " "))
	}
	return rpc.BadRequest("install security or all")
}

// Installable are the packages a page may have byonas install, by the name
// it asks for: the request picks one of these, it never names packages.
// openresolv and Docker are not here on purpose: the first takes over the
// machine's resolv.conf, the second needs a choice of where it comes from.
// The gpu- entries are what a graphics chip needs to convert video in
// hardware; NVIDIA's without the X server and its settings tool, which a
// NAS has no use for. The container toolkit comes from NVIDIA: nvidia.go.
var Installable = map[string][]string{
	"wireguard-tools":     {"wireguard-tools"},
	"wireguard-server":    {"wireguard-tools", "iptables"},
	"openvpn":             {"openvpn"},
	"nfs-kernel-server":   {"nfs-kernel-server"},
	"samba":               {"samba"},
	"msmtp-mta":           {"msmtp-mta", "bsd-mailx"},
	"bsd-mailx":           {"bsd-mailx"},
	"unattended-upgrades": {"unattended-upgrades"},
	"restic-rest-server":  {"restic-rest-server", "restic"},
	"restic":              {"restic"},
	"rclone":              {"rclone"},
	"gpu-intel":           {"firmware-intel-graphics", "intel-media-va-driver-non-free", "vainfo"},
	"gpu-amd":             {"firmware-amd-graphics", "mesa-va-drivers", "vainfo"},
	"gpu-nvidia": {"nvidia-kernel-dkms", "firmware-nvidia-gsp", "nvidia-smi", "libcuda1", "libnvidia-encode1", "libnvcuvid1",
		"linux-headers-" + runtime.GOARCH},
	toolkit: {toolkit},
}

// Components are the archive areas beyond main an entry of Installable
// comes from. InstallPackage adds them to Debian's sources first.
var Components = map[string][]string{
	"gpu-intel":  {"non-free", "non-free-firmware"},
	"gpu-amd":    {"non-free-firmware"},
	"gpu-nvidia": {"non-free", "non-free-firmware"},
}

// InstallPackage installs one of Installable in byonas-apt.service, after
// fetching the package lists. --no-remove: apt stops rather than remove
// anything, such as another mail server in the way of msmtp-mta.
func (m *Manager) InstallPackage(ctx context.Context, name string) error {
	pkgs, ok := Installable[name]
	if !ok {
		return rpc.BadRequest("byonas does not install %q", name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if j := m.job(ctx); j != nil && j.Running {
		return rpc.BadRequest("apt is already busy (%s)", j.What)
	}
	if _, err := m.enableComponents(Components[name]); err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: err.Error()}
	}
	script := finish + "apt-get update && apt-get " + upgradeOpts + " --no-remove install " + strings.Join(pkgs, " ")
	if name == toolkit {
		if err := m.addNvidiaRepo(); err != nil {
			return &rpc.Error{Code: rpc.CodeFailed, Message: err.Error()}
		}
		script += " && " + restartDocker
	}
	return m.start(ctx, "install:"+name, script)
}

// Job returns the last apt run, nil for none.
func (m *Manager) Job(ctx context.Context) *Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.job(ctx)
}

// SetAuto switches unattended-upgrades on or off in 20auto-upgrades, the
// file dpkg-reconfigure unattended-upgrades writes, and checks that no
// other file overrides it.
func (m *Manager) SetAuto(ctx context.Context, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !fileExists(m.Unattended) {
		return rpc.Unavailable("unattended-upgrades is not installed: apt install unattended-upgrades")
	}
	v := "0"
	if on {
		v = "1"
	}
	b, err := os.ReadFile(m.AutoConf)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lines := []string{}
	if s := strings.TrimRight(string(b), "\n"); s != "" {
		lines = strings.Split(s, "\n")
	}
	for _, key := range []string{"Update-Package-Lists", "Unattended-Upgrade"} {
		text := fmt.Sprintf("APT::Periodic::%s %q;", key, v)
		i := slices.IndexFunc(lines, func(l string) bool {
			mm := periodic.FindStringSubmatch(strings.TrimSpace(l))
			return mm != nil && mm[1] == key
		})
		if i >= 0 {
			lines[i] = text
		} else {
			lines = append(lines, text)
		}
	}
	if err := atomicfile.Write(m.AutoConf, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	if got := m.auto(ctx); got.Enabled != on {
		return &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf("%s is written, but another file in %s sets it otherwise: apt-config dump APT::Periodic", m.AutoConf, filepath.Dir(m.AutoConf))}
	}
	m.Log.Info("automatic updates set", "on", on)
	return nil
}

// RebootNow restarts the machine, unless apt runs or ZFS would not come
// back.
func (m *Manager) RebootNow(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j := m.job(ctx); j != nil && j.Running {
		return rpc.BadRequest("apt is busy: reboot when it is done")
	}
	if r := m.reboot(ctx); !r.ZFSReady {
		return rpc.BadRequest("there is no ZFS module for kernel %s: after a reboot the pools would not import. Wait for the update to finish, or run dkms autoinstall -k %s", r.Newest, r.Newest)
	}
	m.Log.Warn("reboot asked from the web interface")
	if out, err := m.run(ctx, "systemctl", "reboot"); err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: strings.TrimSpace(string(out) + " " + err.Error())}
	}
	return nil
}

// InstallArgs are the arguments of updates.install.
type InstallArgs struct {
	What string `json:"what"`
}

// PackageArgs are the arguments of packages.install.
type PackageArgs struct {
	Name string `json:"name"`
}

// AutoArgs are the arguments of updates.auto.
type AutoArgs struct {
	Enabled bool `json:"enabled"`
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	err := rpc.DecodeArgs(raw, &v)
	return v, err
}

func none(raw json.RawMessage) error {
	_, err := decode[struct{}](raw)
	return err
}

// HandleStatus is updates.status.
func (m *Manager) HandleStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	if err := none(raw); err != nil {
		return nil, err
	}
	return m.Status(ctx)
}

// HandleRefresh is updates.refresh.
func (m *Manager) HandleRefresh(ctx context.Context, raw json.RawMessage) (any, error) {
	if err := none(raw); err != nil {
		return nil, err
	}
	if err := m.Refresh(ctx); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

// HandleInstall is updates.install.
func (m *Manager) HandleInstall(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[InstallArgs](raw)
	if err != nil {
		return nil, err
	}
	if err := m.Install(ctx, a.What); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

// HandlePackageInstall is packages.install: it starts apt and returns.
func (m *Manager) HandlePackageInstall(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[PackageArgs](raw)
	if err != nil {
		return nil, err
	}
	if err := m.InstallPackage(ctx, a.Name); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

// HandleJob is packages.job: the last apt run, or {} for none.
func (m *Manager) HandleJob(ctx context.Context, raw json.RawMessage) (any, error) {
	if err := none(raw); err != nil {
		return nil, err
	}
	if j := m.Job(ctx); j != nil {
		return j, nil
	}
	return Job{}, nil
}

// HandleAuto is updates.auto.
func (m *Manager) HandleAuto(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[AutoArgs](raw)
	if err != nil {
		return nil, err
	}
	if err := m.SetAuto(ctx, a.Enabled); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

// HandleReboot is updates.reboot.
func (m *Manager) HandleReboot(ctx context.Context, raw json.RawMessage) (any, error) {
	if err := none(raw); err != nil {
		return nil, err
	}
	if err := m.RebootNow(ctx); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}
