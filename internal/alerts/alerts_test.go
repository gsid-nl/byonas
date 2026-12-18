package alerts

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

	"github.com/gsid-nl/byonas/internal/periodic"
	"github.com/gsid-nl/byonas/internal/rpc"
)

// zedRC is the part of Debian's zed.rc that matters here.
const zedRC = `##
# zed.rc
##

##
# Email address of the zpool administrator for receipt of notifications;
#   multiple addresses can be specified if they are delimited by whitespace.
# Email will only be sent if ZED_EMAIL_ADDR is defined.
# Enabled by default; comment to disable.
#
#ZED_EMAIL_ADDR="root"

##
# Notification verbosity.
#   If set to 0, suppress notification if the pool is healthy.
#   If set to 1, send notification regardless of pool health.
#
#ZED_NOTIFY_VERBOSE=0
`

type fake struct {
	units map[string]string // unit: systemctl show output
	stdin []byte
	args  []string
	fail  string // msmtp fails with this output
	mails []string
}

func (f *fake) run(_ context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	switch name {
	case "systemctl":
		return []byte(f.units[args[len(args)-1]]), nil
	case "msmtp":
		f.stdin, f.args = stdin, args
		f.mails = append(f.mails, string(stdin))
		if f.fail != "" {
			return []byte(f.fail), errors.New("exit status 69")
		}
		return nil, nil
	}
	return nil, errors.New("unexpected " + name)
}

func setup(t *testing.T) (*Manager, *fake, string) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("bin/msmtp", "")
	write("bin/mail", "")
	write("zed.rc", zedRC)
	if err := os.Symlink("../bin/msmtp", filepath.Join(dir, "bin/sendmail")); err != nil {
		t.Fatal(err)
	}
	f := &fake{units: map[string]string{
		"zfs-zed":       "ActiveState=active\nConditionResult=yes\n",
		"smartmontools": "ConditionResult=yes\nActiveState=active\n",
	}}
	m := &Manager{
		Conf: filepath.Join(dir, "msmtprc"), Aliases: filepath.Join(dir, "aliases"),
		Zed: filepath.Join(dir, "zed.rc"), Smartd: filepath.Join(dir, "smartd.conf"),
		Mdadm: filepath.Join(dir, "mdadm.conf"),
		Schedules: func(context.Context) ([]periodic.Pool, error) {
			return []periodic.Pool{{Pool: "tank", Scrub: periodic.Plan{Every: "monthly", When: "on the second Sunday of the month, at 00:24"}}}, nil
		},
		SendmailPath: filepath.Join(dir, "bin/sendmail"), Msmtp: filepath.Join(dir, "bin/msmtp"),
		MailCmd: filepath.Join(dir, "bin/mail"), WatchFile: filepath.Join(dir, "state/alerts.json"),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		run: f.run,
	}
	return m, f, dir
}

func read(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestConfLine(t *testing.T) {
	for _, c := range []struct{ in, cmd, arg string }{
		{"  # a comment", "", ""},
		{"", "", ""},
		{"tls", "tls", ""},
		{"host\tsmtp.example.com ", "host", "smtp.example.com"},
		{`password "a"b\c" `, "password", `a"b\c`},
		{`user ""x""`, "user", `"x"`},
		{"from a#b@example.com", "from", "a#b@example.com"},
	} {
		if cmd, arg := confLine(c.in); cmd != c.cmd || arg != c.arg {
			t.Errorf("confLine(%q) = %q, %q; want %q, %q", c.in, cmd, arg, c.cmd, c.arg)
		}
	}
}

func TestTarget(t *testing.T) {
	for _, c := range []struct {
		conf        string
		name        string
		needDefault bool
	}{
		{"", "byonas", true},
		{"account gmail\nhost smtp.gmail.com", "byonas", true},
		{"account gmail\nhost smtp.gmail.com\n\naccount default : gmail", "gmail", false},
		{"account gmail\nhost a\naccount default : gmail\nport 2525", "default", false},
		{"account default\nhost a", "default", false},
	} {
		var lines []string
		if c.conf != "" {
			lines = strings.Split(c.conf, "\n")
		}
		if name, need := target(lines); name != c.name || need != c.needDefault {
			t.Errorf("target(%q) = %s, %v; want %s, %v", c.conf, name, need, c.name, c.needDefault)
		}
	}
}

func TestSetMailNew(t *testing.T) {
	m, _, dir := setup(t)
	err := m.SetMail(MailArgs{Host: "smtp.example.com", Security: "starttls", User: "nas@example.com", Password: `p"w\ ` + "x", From: "nas@example.com", To: "me@example.com, you@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	want := `# How mail leaves this machine: msmtp hands it to the mail server below.
# Set up by byonas; see man msmtp. Lines byonas does not set stay as they are.

account byonas
host smtp.example.com
port 587
tls on
tls_starttls on
auth on
user "nas@example.com"
password "p"w\ x"
from nas@example.com
set_from_header on
aliases ` + filepath.Join(dir, "aliases") + `
syslog LOG_MAIL

account default : byonas
`
	if got := read(t, m.Conf); got != want {
		t.Errorf("msmtprc:\n%s\nwant:\n%s", got, want)
	}
	if fi, _ := os.Stat(m.Conf); fi.Mode().Perm() != 0o600 {
		t.Errorf("msmtprc mode %v, want 0600", fi.Mode().Perm())
	}
	if got := read(t, m.Aliases); got != "root: me@example.com, you@example.com\ndefault: me@example.com, you@example.com\n" {
		t.Errorf("aliases:\n%s", got)
	}
	if got := read(t, m.Zed); !strings.Contains(got, "#ZED_EMAIL_ADDR=\"root\"\nZED_EMAIL_ADDR=\"root\"\n") {
		t.Errorf("zed.rc does not mail root:\n%s", got)
	}

	ml, _, err := m.readMail()
	if err != nil {
		t.Fatal(err)
	}
	if ml.Host != "smtp.example.com" || ml.Port != 587 || ml.Security != "starttls" || ml.User != "nas@example.com" || !ml.PasswordSet ||
		ml.From != "nas@example.com" || ml.To != "me@example.com, you@example.com" || ml.Account != "byonas" || !ml.Configured() {
		t.Errorf("read back %+v", ml)
	}

	// Again, without a login: the password goes too.
	if err := m.SetMail(MailArgs{Host: "relay.lan", Security: "off", From: "nas@example.com", To: "me@example.com"}); err != nil {
		t.Fatal(err)
	}
	got := read(t, m.Conf)
	if strings.Contains(got, "password") || strings.Contains(got, "user ") || !strings.Contains(got, "port 25\ntls off\nauth off\n") ||
		strings.Count(got, "account default") != 1 {
		t.Errorf("without a login:\n%s", got)
	}
}

func TestSetMailKeeps(t *testing.T) {
	m, _, _ := setup(t)
	conf := `# my own settings
defaults
tls on
tls_trust_file /etc/ssl/certs/ca-certificates.crt
logfile ~/.msmtp.log

# gmail, with an app password from pass
account gmail
host smtp.gmail.com
port 587
auth on
user me@gmail.com
passwordeval "pass show gmail"
from me@gmail.com

account default : gmail
`
	os.WriteFile(m.Conf, []byte(conf), 0o644)
	os.WriteFile(m.Aliases, []byte("# local names\npostmaster: root\nroot: old@example.com # the old one\n"), 0o644)

	ml, _, _ := m.readMail()
	if ml.Account != "gmail" || ml.Security != "starttls" || !ml.PasswordSet || ml.To != "old@example.com" {
		t.Fatalf("read %+v", ml)
	}
	if err := m.SetMail(MailArgs{Host: "smtp.gmail.com", Port: 587, Security: "starttls", User: "me@gmail.com", From: "me@gmail.com", To: "me@example.com"}); err != nil {
		t.Fatal(err)
	}
	// Comments, the defaults and the passwordeval stay; what byonas sets
	// and the account did not have goes after its last line.
	want := strings.Replace(conf, "user me@gmail.com\n", "user \"me@gmail.com\"\n", 1)
	want = strings.Replace(want, "from me@gmail.com\n", "from me@gmail.com\ntls on\ntls_starttls on\nset_from_header on\naliases "+m.Aliases+"\nsyslog LOG_MAIL\n", 1)
	if got := read(t, m.Conf); got != want {
		t.Errorf("msmtprc:\n%s\nwant:\n%s", got, want)
	}
	if got := read(t, m.Aliases); got != "# local names\npostmaster: root\nroot: me@example.com\ndefault: me@example.com\n" {
		t.Errorf("aliases:\n%s", got)
	}

	// A new password replaces the passwordeval.
	if err := m.SetMail(MailArgs{Host: "smtp.gmail.com", Security: "starttls", User: "me@gmail.com", Password: "app pw", From: "me@gmail.com", To: "me@example.com"}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, m.Conf); strings.Contains(got, "passwordeval") || !strings.Contains(got, `password "app pw"`) {
		t.Errorf("new password:\n%s", got)
	}
}

func TestSetMailRefused(t *testing.T) {
	m, _, _ := setup(t)
	for _, a := range []MailArgs{
		{Host: "smtp.example.com; rm", Security: "tls", From: "a@example.com", To: "b@example.com"},
		{Host: "smtp.example.com", Security: "ssl", From: "a@example.com", To: "b@example.com"},
		{Host: "smtp.example.com", Security: "tls", From: "a", To: "b@example.com"},
		{Host: "smtp.example.com", Security: "tls", From: "a@example.com", To: ""},
		{Host: "smtp.example.com", Security: "tls", From: "a@example.com", To: "b@example.com\nBcc: c@example.com"},
		{Host: "smtp.example.com", Security: "tls", User: "a\nhost evil", Password: "x", From: "a@example.com", To: "b@example.com"},
		{Host: "smtp.example.com", Security: "tls", User: "a", From: "a@example.com", To: "b@example.com"}, // no password
	} {
		var rpcErr *rpc.Error
		if err := m.SetMail(a); !errors.As(err, &rpcErr) || rpcErr.Code != rpc.CodeBadRequest {
			t.Errorf("%+v: %v, want a bad request", a, err)
		}
	}
	if _, err := os.Stat(m.Conf); err == nil {
		t.Error("a refused setting wrote msmtprc")
	}

	// Another mail server: byonas leaves mail to it.
	os.Remove(m.SendmailPath)
	os.WriteFile(m.SendmailPath, []byte("postfix"), 0o755)
	err := m.SetMail(MailArgs{Host: "smtp.example.com", Security: "tls", From: "a@example.com", To: "b@example.com"})
	if err == nil || !strings.Contains(err.Error(), "not msmtp") {
		t.Errorf("other mail server: %v", err)
	}
}

func TestStatus(t *testing.T) {
	m, f, _ := setup(t)
	os.WriteFile(m.Smartd, []byte("# smartd.conf\nDEVICESCAN -d removable -n standby -m root -M exec /usr/share/smartmontools/smartd-runner\n"), 0o644)

	st, err := m.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ids := func(st Status) (out []string) {
		for _, s := range st.Senders {
			out = append(out, s.ID+"="+map[bool]string{true: "ok", false: "no"}[s.OK])
		}
		return out
	}
	// zed has no address yet: Debian ships it commented out.
	if got := ids(st); !slices.Equal(got, []string{"zed=no", "scrub=no", "smartd=ok", "byonas=ok"}) {
		t.Errorf("senders %v", got)
	}
	if notes := st.Notes(); len(notes) != 3 || !strings.Contains(notes[0], "no mail is set up") {
		t.Errorf("notes %q", notes)
	}

	if err := m.SetMail(MailArgs{Host: "smtp.example.com", Security: "tls", From: "a@example.com", To: "b@example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := m.SetScrubs(true); err != nil {
		t.Fatal(err)
	}
	st, _ = m.Status(context.Background())
	if got := ids(st); !slices.Equal(got, []string{"zed=ok", "scrub=ok", "smartd=ok", "byonas=ok"}) || len(st.Notes()) != 0 || !st.ScrubsAlways {
		t.Errorf("senders %v, notes %q, always %v", got, st.Notes(), st.ScrubsAlways)
	}
	if !strings.Contains(st.Senders[1].Text, "second Sunday") || !strings.Contains(st.Senders[1].Text, "every finished scrub") {
		t.Errorf("scrub: %s", st.Senders[1].Text)
	}
	if got := read(t, m.Zed); !strings.Contains(got, "#ZED_NOTIFY_VERBOSE=0\nZED_NOTIFY_VERBOSE=1\n") {
		t.Errorf("zed.rc:\n%s", got)
	}

	// smartd skipped in a virtual machine is fine; stopped is not; no
	// mail command neither.
	f.units["smartmontools"] = "ActiveState=inactive\nConditionResult=no\n"
	st, _ = m.Status(context.Background())
	if s := st.Senders[2]; !s.OK || !strings.Contains(s.Text, "virtual machine") {
		t.Errorf("skipped smartd: %+v", s)
	}
	f.units["smartmontools"] = "ActiveState=inactive\nConditionResult=yes\n"
	os.Remove(m.MailCmd)
	os.WriteFile(m.Mdadm, []byte("MAILADDR root\n"), 0o644)
	st, _ = m.Status(context.Background())
	if got := ids(st); !slices.Equal(got, []string{"zed=no", "scrub=no", "smartd=no", "mdadm=ok", "byonas=ok"}) {
		t.Errorf("without mail and smartd: %v", got)
	}
	if st.Senders[0].Fix != "apt install bsd-mailx" || st.Senders[2].Fix != "systemctl enable --now smartmontools" {
		t.Errorf("fixes %+v", st.Senders)
	}
}

func TestTest(t *testing.T) {
	m, f, _ := setup(t)
	if err := m.Test(context.Background()); err == nil {
		t.Error("a test mail without mail set up")
	}
	if err := m.SetMail(MailArgs{Host: "smtp.example.com", Security: "tls", From: "a@example.com", To: "b@example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Test(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.args, []string{"--", "root"}) || !strings.HasPrefix(string(f.stdin), "To: b@example.com\r\nSubject: byonas on ") {
		t.Errorf("msmtp %v with\n%s", f.args, f.stdin)
	}
	f.fail = "msmtp: authentication failed (method PLAIN)\nmsmtp: could not send mail"
	var rpcErr *rpc.Error
	if err := m.Test(context.Background()); !errors.As(err, &rpcErr) || !strings.Contains(rpcErr.Message, "authentication failed") {
		t.Errorf("failed test: %v", err)
	}
}

func TestSmartdAddMail(t *testing.T) {
	const runner = "/usr/share/smartmontools/smartd-runner"
	conf := []string{
		"# smartd.conf",
		"DEFAULT -n standby",
		"DEVICESCAN -a -o on -S on -n standby,q -s S/../.././02 -W 4,45,55 ",
		"/dev/sdb -a -m admin@example.com",
		"/dev/sdc -a -M daily",
	}
	out, changed, err := smartdAddMail(conf, true, runner)
	if err != nil || !changed {
		t.Fatalf("changed %v, err %v", changed, err)
	}
	want := []string{
		"# smartd.conf",
		"DEFAULT -n standby",
		"DEVICESCAN -a -o on -S on -n standby,q -s S/../.././02 -W 4,45,55 -m root -M exec " + runner,
		"/dev/sdb -a -m admin@example.com",
		"/dev/sdc -a -M daily -m root",
	}
	if !slices.Equal(out, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(out, "\n"), strings.Join(want, "\n"))
	}
	if smartdAddress(out) != "root" {
		t.Errorf("address after = %q", smartdAddress(out))
	}

	if out, _, _ := smartdAddMail([]string{"DEVICESCAN -a"}, false, runner); out[0] != "DEVICESCAN -a -m root" {
		t.Errorf("without runner: %q", out[0])
	}
	if _, changed, _ := smartdAddMail(want, true, runner); changed {
		t.Error("a file where every line mails changed")
	}
	var rpcErr *rpc.Error
	if _, _, err := smartdAddMail([]string{"/dev/sda -a \\", "  -s L/../../7/03"}, true, runner); !errors.As(err, &rpcErr) || rpcErr.Code != rpc.CodeBadRequest {
		t.Errorf("continued line: err %v", err)
	}
}

// TestSmartdNVMeWarn: DEVICESCAN's mailing temperature limit reaches the
// NVMe drives not listed before it; its own -W or a DEFAULT line's.
func TestSmartdNVMeWarn(t *testing.T) {
	nvme := []string{"nvme0", "nvme1"}
	scan := "DEVICESCAN -a -n standby,q -W 4,45,55 -m root -M exec /runner"
	if got, w := smartdNVMeWarn([]string{"# x", scan}, nvme); !slices.Equal(got, nvme) || w != "4,45,55" {
		t.Errorf("plain = %v %q", got, w)
	}
	if got, _ := smartdNVMeWarn([]string{"/dev/nvme0n1 -a -m root", scan}, nvme); !slices.Equal(got, []string{"nvme1"}) {
		t.Errorf("nvme0 listed = %v", got)
	}
	if got, _ := smartdNVMeWarn([]string{"DEFAULT -W 0,0,60", "DEVICESCAN -a -m root"}, nvme); len(got) != 2 {
		t.Errorf("DEFAULT -W = %v", got)
	}
	for _, conf := range [][]string{
		{"DEVICESCAN -a -W 4,45 -m root"},                          // no critical limit: logged, not mailed
		{"DEVICESCAN -a -W 4,45,0 -m root"},                        // the same
		{"DEVICESCAN -a -d sat -W 4,45,55"},                        // no NVMe in the scan
		{"DEVICESCAN -a -m root"},                                  // no limit
		{scan + " \\", "  -s L/../../7/03"},                        // continued: not read
		{"DEFAULT -W 4,45,55", "DEFAULT -a", "DEVICESCAN -m root"}, // a later DEFAULT replaces it
	} {
		if got, _ := smartdNVMeWarn(conf, nvme); len(got) != 0 {
			t.Errorf("%v = %v", conf, got)
		}
	}
	if got, _ := smartdNVMeWarn([]string{scan}, nil); len(got) != 0 {
		t.Errorf("no NVMe = %v", got)
	}
}

// TestSmartdNVMeLines: a line per drive ahead of DEFAULT and DEVICESCAN,
// with DEVICESCAN's mail (or DEFAULT's) and without -W; once only.
func TestSmartdNVMeLines(t *testing.T) {
	nvme := []string{"nvme0", "nvme1"}
	conf := []string{"# Debian", "DEVICESCAN -d removable -n standby -W 4,45,55 -m root -M exec /runner -M daily"}
	out, changed, err := smartdNVMeLines(conf, nvme)
	if err != nil || !changed {
		t.Fatal(err, changed)
	}
	var lines []string
	for _, l := range out {
		if !strings.HasPrefix(l, "#") {
			lines = append(lines, l)
		}
	}
	want := []string{"/dev/nvme0 -a -m root -M exec /runner -M daily", "/dev/nvme1 -a -m root -M exec /runner -M daily", conf[1]}
	if !slices.Equal(lines, want) || out[0] != "# Debian" {
		t.Errorf("out = %q", out)
	}
	if _, changed, _ := smartdNVMeLines(out, nvme); changed {
		t.Error("changed twice")
	}
	out, _, _ = smartdNVMeLines([]string{"DEFAULT -W 4,45,55 -m admin@x", "DEVICESCAN -a"}, []string{"nvme0"})
	if out[3] != "/dev/nvme0 -a -m admin@x" || out[4] != "DEFAULT -W 4,45,55 -m admin@x" {
		t.Errorf("DEFAULT = %q", out)
	}
}

func TestScrubSender(t *testing.T) {
	m, _, _ := setup(t)
	pools := []periodic.Pool{
		{Pool: "tank", Scrub: periodic.Plan{Every: "weekly", When: "every Monday, between 00:00 and 01:00"}},
		{Pool: "backup", Scrub: periodic.Plan{Every: "off"}},
	}
	m.Schedules = func(context.Context) ([]periodic.Pool, error) { return pools, nil }
	if s := m.scrubSender(context.Background(), false, true); s.OK || !strings.HasPrefix(s.Text, "backup never scrubbed") {
		t.Errorf("one off: %+v", s)
	}
	pools = pools[:1]
	if s := m.scrubSender(context.Background(), false, true); !s.OK || !strings.Contains(s.Text, "tank weekly (every Monday") {
		t.Errorf("weekly: %+v", s)
	}
	pools = nil
	if s := m.scrubSender(context.Background(), false, true); !s.OK || s.Text != "There is no pool to scrub yet." {
		t.Errorf("no pool: %+v", s)
	}
}
