package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/statedir"
)

// Mail is how mail leaves the NAS.
type Mail struct {
	// Installed: msmtp is. Sendmail is what /usr/sbin/sendmail is, which
	// every program that mails goes through: "msmtp", "" when there is
	// none, else the program it is (another mail server, set up there).
	Installed bool   `json:"installed"`
	Sendmail  string `json:"sendmail"`
	// MailCommand: /usr/bin/mail exists; zed and smartd mail with it.
	MailCommand bool `json:"mail_command"`

	File    string `json:"file"`    // /etc/msmtprc
	Account string `json:"account"` // the account in it byonas edits
	Aliases string `json:"aliases"` // the aliases file

	Host        string `json:"host"`
	Port        int    `json:"port"`
	Security    string `json:"security"` // tls, starttls or off
	User        string `json:"user"`
	PasswordSet bool   `json:"password_set"` // never the password itself
	From        string `json:"from"`
	To          string `json:"to"` // where root's mail goes
}

// Configured reports whether alerts can leave the NAS and where to.
func (m Mail) Configured() bool { return m.Sendmail == "msmtp" && m.Host != "" && m.To != "" }

// Sender is a program that mails alerts.
type Sender struct {
	ID   string `json:"id"` // zed, scrub, smartd, mdadm
	OK   bool   `json:"ok"`
	Text string `json:"text"`          // what it mails, or why it does not
	Fix  string `json:"fix,omitempty"` // a command that fixes it, as root
	// Action is what byonas can fix itself, with a button: "smartd-mail",
	// "smartd-nvme".
	Action string `json:"action,omitempty"`
	// Note is something wrong with what it mails, while it does mail:
	// false alarms.
	Note string `json:"note,omitempty"`
}

// Status is what alerts.status returns.
type Status struct {
	Mail    Mail     `json:"mail"`
	Senders []Sender `json:"senders"`
	// ScrubsAlways: zed mails every finished scrub, not only one that
	// found a problem (ZED_NOTIFY_VERBOSE).
	ScrubsAlways bool `json:"scrubs_always"`
	// Open are the alerts byonas itself watches and mails (Watch).
	Open []Open `json:"open"`
}

// Notes are the lines the overview shows about alerts: what keeps them
// from reaching you.
func (s Status) Notes() []string {
	var out []string
	if !s.Mail.Configured() {
		out = append(out, "Alerts do not reach you: no mail is set up (Alerts).")
	}
	for _, se := range s.Senders {
		if !se.OK {
			out = append(out, se.Text)
		}
		if se.Note != "" {
			out = append(out, se.Note)
		}
	}
	return out
}

// Manager reads and changes the alert setup. The paths are fields so
// tests can point them elsewhere.
type Manager struct {
	Conf, Aliases                string // /etc/msmtprc, /etc/aliases (when the file names none)
	Zed, Smartd, Mdadm, Cron     string
	SmartdRunner                 string // Debian's smartd-runner, which mails through run.d
	NVMe                         string // /sys/class/nvme: the NVMe controllers
	Timers                       string // where enabled systemd timers are linked
	SendmailPath, Msmtp, MailCmd string
	// WatchFile keeps the alerts byonas itself mails (Watch).
	WatchFile string
	Log       *slog.Logger

	mu      sync.Mutex
	watchMu sync.Mutex
	run     func(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error)
}

// NewManager returns the Manager of this machine.
func NewManager(log *slog.Logger) *Manager {
	return &Manager{
		Conf:         "/etc/msmtprc",
		Aliases:      "/etc/aliases",
		Zed:          "/etc/zfs/zed.d/zed.rc",
		Smartd:       "/etc/smartd.conf",
		SmartdRunner: "/usr/share/smartmontools/smartd-runner",
		NVMe:         "/sys/class/nvme",
		Mdadm:        "/etc/mdadm/mdadm.conf",
		Cron:         "/etc/cron.d/zfsutils-linux",
		Timers:       "/etc/systemd/system/timers.target.wants",
		SendmailPath: "/usr/sbin/sendmail",
		Msmtp:        "/usr/bin/msmtp",
		MailCmd:      "/usr/bin/mail",
		WatchFile:    filepath.Join(statedir.Dir, "alerts.json"),
		Log:          log,
		run:          run,
	}
}

func run(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root"}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}

func readLines(file string) ([]string, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s := strings.TrimSuffix(string(b), "\n")
	if s == "" {
		return nil, nil
	}
	return strings.Split(s, "\n"), nil
}

func exists(file string) bool {
	_, err := os.Stat(file)
	return err == nil
}

// writeLines replaces file atomically. mode is used for a new file, and
// for an existing one when tighter is set; else the file keeps its mode.
func writeLines(file string, lines []string, mode os.FileMode, tighter bool) error {
	if fi, err := os.Stat(file); err == nil && !tighter {
		mode = fi.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".byonas-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	data := strings.Join(lines, "\n") + "\n"
	if _, err := tmp.WriteString(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// sendmail says what /usr/sbin/sendmail is.
func (m *Manager) sendmail() string {
	target, err := os.Readlink(m.SendmailPath)
	switch {
	case err == nil && strings.Contains(filepath.Base(target), "msmtp"):
		return "msmtp"
	case err == nil:
		return filepath.Base(target)
	case exists(m.SendmailPath):
		return m.SendmailPath
	}
	return ""
}

func (m *Manager) readMail() (Mail, []string, error) {
	ml := Mail{Installed: exists(m.Msmtp), Sendmail: m.sendmail(), MailCommand: exists(m.MailCmd), File: m.Conf}
	lines, err := readLines(m.Conf)
	if err != nil {
		return ml, nil, err
	}
	name, _ := target(lines)
	ml.Account = name
	secs := sections(lines)
	ml.Aliases = m.Aliases
	s, ok := findAccount(secs, name)
	if !ok {
		return ml, lines, nil
	}
	val := func(k string) string { v, _ := get(lines, secs, s, k); return v }
	// msmtp reads a flag without argument as on.
	flag := func(k string, def bool) bool {
		v, ok := get(lines, secs, s, k)
		if !ok {
			return def
		}
		return v != "off"
	}
	ml.Host = val("host")
	tls, starttls := flag("tls", false), flag("tls_starttls", true)
	switch {
	case !tls:
		ml.Security = "off"
	case starttls:
		ml.Security = "starttls"
	default:
		ml.Security = "tls"
	}
	ml.Port, _ = strconv.Atoi(val("port"))
	if ml.Port == 0 {
		ml.Port = defaultPort(ml.Security)
	}
	if flag("auth", false) {
		ml.User = val("user")
	}
	_, pw := get(lines, secs, s, "password")
	_, pe := get(lines, secs, s, "passwordeval")
	ml.PasswordSet = ml.User != "" && (pw || pe)
	ml.From = val("from")
	if a := val("aliases"); strings.HasPrefix(a, "/") {
		ml.Aliases = a
	}
	al, err := readLines(ml.Aliases)
	if err != nil {
		return ml, lines, err
	}
	if to, ok := aliasGet(al, "root"); ok {
		ml.To = to
	} else if to, ok := aliasGet(al, "default"); ok {
		ml.To = to
	}
	return ml, lines, nil
}

// hasValue: the key is set at all (msmtp reads an empty "tls" as on).
func hasValue(lines []string, secs []section, s section, key string) bool {
	_, ok := get(lines, secs, s, key)
	return ok
}

func defaultPort(security string) int {
	switch security {
	case "tls":
		return 465
	case "starttls":
		return 587
	}
	return 25
}

// active says whether a unit runs, and whether systemd skipped starting
// it because a start condition was not met.
func (m *Manager) active(ctx context.Context, unit string) (active, skipped bool) {
	out, _ := m.run(ctx, nil, "systemctl", "show", "-p", "ActiveState,ConditionResult", unit)
	props := map[string]string{}
	for l := range strings.SplitSeq(string(out), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			props[k] = v
		}
	}
	return props["ActiveState"] == "active", props["ConditionResult"] == "no"
}

// Status reads the mail setup and who mails.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ml, _, err := m.readMail()
	if err != nil {
		return Status{}, err
	}
	st := Status{Mail: ml, Senders: []Sender{}, Open: []Open{}}
	mailFix := ""
	if !ml.MailCommand {
		mailFix = "apt install bsd-mailx"
	}

	if zed, err := readLines(m.Zed); err == nil && zed != nil {
		v, _ := rcGet(zed, "ZED_NOTIFY_VERBOSE")
		st.ScrubsAlways = v == "1"
		addr, _ := rcGet(zed, "ZED_EMAIL_ADDR")
		prog, _ := rcGet(zed, "ZED_EMAIL_PROG")
		running, _ := m.active(ctx, "zfs-zed")
		s := Sender{ID: "zed"}
		switch {
		case !running:
			s.Text, s.Fix = "zed is not running: ZFS problems are not mailed.", "systemctl enable --now zfs-zed"
		case addr == "":
			s.Text = "zed has no address to mail (ZED_EMAIL_ADDR in " + m.Zed + "): saving the mail settings sets it to root."
		case (prog == "" || prog == "mail") && !ml.MailCommand:
			s.Text, s.Fix = "zed mails with the mail command, which is not installed.", mailFix
		default:
			s.OK, s.Text = true, "zed mails a pool that degrades or faults, a disk that fails or is removed, and data errors, to "+addr+"."
		}
		st.Senders = append(st.Senders, s)
		st.Senders = append(st.Senders, m.scrubSender(st.ScrubsAlways, s.OK))
	}

	if conf, err := readLines(m.Smartd); err == nil && conf != nil {
		running, skipped := m.active(ctx, "smartmontools")
		to := smartdAddress(conf)
		s := Sender{ID: "smartd"}
		switch {
		case skipped && !running:
			s.OK, s.Text = true, "smartd does not run on this machine: systemd skipped it, as it does in a virtual machine, which has no SMART disks."
		case !running:
			s.Text, s.Fix = "smartd is not running: SMART warnings of the disks are not mailed.", "systemctl enable --now smartmontools"
		case to == "":
			s.Text, s.Action = "smartd mails nobody: no line in "+m.Smartd+" has -m (Debian's DEVICESCAN line has -m root).", "smartd-mail"
		case !ml.MailCommand:
			s.Text, s.Fix = "smartd mails with the mail command, which is not installed.", mailFix
		default:
			s.OK, s.Text = true, "smartd mails when a disk's SMART health fails, a self-test fails or sectors go bad, to "+to+"."
			if nvme, limits := smartdNVMeWarn(conf, nvmeControllers(m.NVMe)); len(nvme) > 0 {
				s.Note = fmt.Sprintf("The temperature limits on smartd's DEVICESCAN line (-W %s) are meant for hard disks but also apply to %s: NVMe drives run hotter and warn at their own limit, so smartd mails false alarms.",
					limits, joinAnd(nvme))
				s.Action = "smartd-nvme"
			}
		}
		st.Senders = append(st.Senders, s)
	}

	if conf, err := readLines(m.Mdadm); err == nil && conf != nil {
		s := Sender{ID: "mdadm"}
		to := mdadmAddress(conf)
		if to == "" {
			s.Text = "mdadm mails nobody when a RAID array fails: " + m.Mdadm + " has no MAILADDR."
		} else {
			s.OK, s.Text = true, "mdadm mails when a RAID array degrades or fails, to "+to+"."
		}
		st.Senders = append(st.Senders, s)
	}
	// byonas itself, last: what it mails, Watch does.
	to := "as soon as the mail is set up"
	if ml.Configured() {
		to = "to " + ml.To
	}
	st.Senders = append(st.Senders, Sender{ID: "byonas", OK: true,
		Text: "byonas mails when a pool is over 90% full, when automatic snapshots stop, and when a disk shows warnings for 3 days, and once more when that is solved, " + to + "."})
	if w, err := m.readWatch(); err == nil && w.Open != nil {
		st.Open = w.Open
	}
	return st, nil
}

// scrubSender says whether pools are scrubbed, and what of it is mailed.
func (m *Manager) scrubSender(always, zedMails bool) Sender {
	s := Sender{ID: "scrub"}
	when := ""
	if cron, _ := readLines(m.Cron); cron != nil {
		for _, l := range cron {
			t := strings.TrimSpace(l)
			if !strings.HasPrefix(t, "#") && strings.Contains(t, "/usr/lib/zfs-linux/scrub") {
				when = "Every pool is scrubbed by " + m.Cron
				if f := strings.Fields(t); len(f) > 2 && f[2] == "8-14" {
					when = "Every pool is scrubbed monthly, on the second Sunday (" + m.Cron + ")"
				}
			}
		}
	}
	timers, _ := filepath.Glob(filepath.Join(m.Timers, "zfs-scrub-*.timer"))
	if len(timers) > 0 {
		names := make([]string, len(timers))
		for i, t := range timers {
			names[i] = filepath.Base(t)
		}
		if when == "" {
			when = "Scrubbed by " + strings.Join(names, ", ")
		} else {
			when += ", and by " + strings.Join(names, ", ")
		}
	}
	switch {
	case when == "":
		s.Text = "No scrub is scheduled: errors on data that is rarely read stay unnoticed until it is needed."
		s.Fix = "systemctl enable --now zfs-scrub-monthly@POOL.timer"
	case !zedMails:
		s.Text = when + ", but zed does not mail the result."
	case always:
		s.OK, s.Text = true, when+"; zed mails every finished scrub."
	default:
		s.OK, s.Text = true, when+"; zed mails a finished scrub only when it found a problem."
	}
	return s
}

func smartdAddress(conf []string) string {
	for _, l := range conf {
		t := strings.TrimSpace(l)
		if t == "" || t[0] == '#' {
			continue
		}
		f := strings.Fields(t)
		if i := slices.Index(f, "-m"); i >= 0 && i+1 < len(f) && f[i+1] != "<nomailer>" {
			return f[i+1]
		}
	}
	return ""
}

func mdadmAddress(conf []string) string {
	for _, l := range conf {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "MAILADDR" {
			return f[1]
		}
	}
	return ""
}

// MailArgs are the arguments of alerts.mail.
type MailArgs struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"`
	User     string `json:"user"`
	// Password "" keeps the one there is (when User stays set).
	Password string `json:"password"`
	From     string `json:"from"`
	To       string `json:"to"`
}

var (
	hostPattern  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.:-]*[A-Za-z0-9])?$`)
	emailPattern = regexp.MustCompile(`^[^\s@"<>,;:()\\]+@[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)
)

func (a *MailArgs) check() error {
	a.Host, a.From = strings.TrimSpace(a.Host), strings.TrimSpace(a.From)
	switch {
	case len(a.Host) > 253 || !hostPattern.MatchString(a.Host):
		return rpc.BadRequest("the mail server is a host name or an address")
	case a.Security != "tls" && a.Security != "starttls" && a.Security != "off":
		return rpc.BadRequest("security is tls, starttls or off")
	case a.Port < 0 || a.Port > 65535:
		return rpc.BadRequest("the port is a number up to 65535")
	case strings.ContainsAny(a.User+a.Password, "\r\n") || len(a.User) > 256 || len(a.Password) > 1024:
		return rpc.BadRequest("the login and password are one line each")
	case !emailPattern.MatchString(a.From):
		return rpc.BadRequest("the sender is one mail address, such as nas@example.com")
	}
	var to []string
	for t := range strings.SplitSeq(a.To, ",") {
		if t = strings.TrimSpace(t); t != "" {
			if !emailPattern.MatchString(t) {
				return rpc.BadRequest("%q is not a mail address", t)
			}
			to = append(to, t)
		}
	}
	if len(to) == 0 || len(to) > 10 {
		return rpc.BadRequest("name 1 to 10 addresses to mail the alerts to")
	}
	a.To = strings.Join(to, ", ")
	if a.Port == 0 {
		a.Port = defaultPort(a.Security)
	}
	return nil
}

// SetMail writes the mail settings, and makes zed mail root when it has no
// address yet.
func (m *Manager) SetMail(a MailArgs) error {
	if err := a.check(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ml, lines, err := m.readMail()
	if err != nil {
		return err
	}
	switch {
	case !ml.Installed || ml.Sendmail == "":
		return rpc.Unavailable("msmtp is not installed: apt install msmtp-mta bsd-mailx")
	case ml.Sendmail != "msmtp":
		return rpc.BadRequest("mail goes through %s, not msmtp: set it up there", ml.Sendmail)
	case a.User != "" && a.Password == "" && (!ml.PasswordSet || ml.User == ""):
		return rpc.BadRequest("a login needs its password")
	}

	name, needDefault := target(lines)
	if len(lines) == 0 {
		lines = []string{
			"# How mail leaves this machine: msmtp hands it to the mail server below.",
			"# Set up by byonas; see man msmtp. Lines byonas does not set stay as they are.",
		}
	}
	if _, ok := findAccount(sections(lines), name); !ok {
		lines = append(lines, "", "account "+name)
	}
	tls, starttls := "on", "on"
	switch a.Security {
	case "off":
		tls, starttls = "off", ""
	case "tls":
		starttls = "off"
	}
	set := func(k, v string) { lines = setKey(lines, name, k, v) }
	setIfMissing := func(k, v string) {
		if s, ok := findAccount(sections(lines), name); ok && !hasValue(lines, sections(lines), s, k) {
			set(k, v)
		}
	}
	set("host", a.Host)
	set("port", strconv.Itoa(a.Port))
	set("tls", tls)
	set("tls_starttls", starttls)
	if a.User == "" {
		set("auth", "off")
		set("user", "")
		set("password", "")
		set("passwordeval", "")
	} else {
		set("auth", "on")
		set("user", quote(a.User))
		if a.Password != "" {
			set("passwordeval", "")
			set("password", quote(a.Password))
		}
	}
	set("from", a.From)
	set("set_from_header", "on")
	setIfMissing("aliases", m.Aliases)
	setIfMissing("syslog", "LOG_MAIL")
	if needDefault {
		lines = append(lines, "", "account default : "+name)
	}
	aliasesFile := m.Aliases
	if s, ok := findAccount(sections(lines), name); ok {
		if v, _ := get(lines, sections(lines), s, "aliases"); strings.HasPrefix(v, "/") {
			aliasesFile = v
		}
	}

	// The aliases first: a new msmtprc then never sends root's mail
	// nowhere.
	al, err := readLines(aliasesFile)
	if err != nil {
		return err
	}
	al = aliasSet(aliasSet(al, "root", a.To), "default", a.To)
	if err := writeLines(aliasesFile, al, 0o644, false); err != nil {
		return err
	}
	// Only root reads it: it holds the password.
	if err := writeLines(m.Conf, lines, 0o600, true); err != nil {
		return err
	}
	if zed, err := readLines(m.Zed); err == nil && zed != nil {
		if addr, _ := rcGet(zed, "ZED_EMAIL_ADDR"); addr == "" {
			if err := writeLines(m.Zed, rcSet(zed, "ZED_EMAIL_ADDR", "root"), 0o644, false); err != nil {
				return err
			}
		}
	}
	m.Log.Info("mail set", "host", a.Host, "port", a.Port, "security", a.Security, "to", a.To)
	return nil
}

// SetScrubs says whether zed mails every finished scrub, or only one
// that found a problem. zed reads zed.rc again for every event.
func (m *Manager) SetScrubs(always bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	zed, err := readLines(m.Zed)
	if err != nil {
		return err
	}
	if zed == nil {
		return rpc.Unavailable("there is no %s: is zfs-zed installed?", m.Zed)
	}
	v := "0"
	if always {
		v = "1"
	}
	if err := writeLines(m.Zed, rcSet(zed, "ZED_NOTIFY_VERBOSE", v), 0o644, false); err != nil {
		return err
	}
	m.Log.Info("scrub mail set", "always", always)
	return nil
}

// SmartdMail makes smartd mail root, the way Debian's own smartd.conf
// does, and has smartd read its config again.
func (m *Manager) SmartdMail(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	conf, err := readLines(m.Smartd)
	if err != nil {
		return err
	}
	if conf == nil {
		return rpc.Unavailable("there is no %s: is smartmontools installed?", m.Smartd)
	}
	out, changed, err := smartdAddMail(conf, exists(m.SmartdRunner), m.SmartdRunner)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	if err := writeLines(m.Smartd, out, 0o644, false); err != nil {
		return err
	}
	if b, err := m.run(ctx, nil, "systemctl", "reload-or-restart", "smartmontools"); err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: "smartd did not read the change: " + strings.TrimSpace(string(b))}
	}
	m.Log.Info("smartd mails root")
	return nil
}

// smartdAddMail gives every DEVICESCAN and device line without -m the
// -m root of Debian's smartd.conf, and its -M exec of smartd-runner when
// that exists: the runner hands a warning to /etc/smartmontools/run.d,
// which mails it. A DEFAULT line is left alone, as the lines after it
// get their own -m.
func smartdAddMail(conf []string, runner bool, runnerPath string) ([]string, bool, error) {
	out := slices.Clone(conf)
	changed := false
	for i, l := range out {
		t := strings.TrimSpace(l)
		if t == "" || t[0] == '#' {
			continue
		}
		if strings.HasSuffix(t, "\\") {
			return nil, false, rpc.BadRequest("smartd.conf continues a line with \\: byonas does not edit such a file")
		}
		f := strings.Fields(t)
		if f[0] == "DEFAULT" || slices.Contains(f, "-m") {
			continue
		}
		add := " -m root"
		if runner && !slices.Contains(f, "-M") {
			add += " -M exec " + runnerPath
		}
		out[i] = strings.TrimRight(l, " \t") + add
		changed = true
	}
	return out, changed, nil
}

// nvmeControllers are the NVMe controllers of this machine: nvme0, nvme1.
func nvmeControllers(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		if nvmeCtrl.MatchString(e.Name()) {
			out = append(out, e.Name())
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		x, _ := strconv.Atoi(a[4:])
		y, _ := strconv.Atoi(b[4:])
		return x - y
	})
	return out
}

var (
	nvmeCtrl = regexp.MustCompile(`^nvme\d+$`)
	nvmeDev  = regexp.MustCompile(`^/dev/(nvme\d+)(?:n\d+)?$`)
)

// smartdNVMeWarn returns the NVMe controllers a mailing temperature limit
// on smartd's DEVICESCAN line reaches (its own -W, or a DEFAULT line's
// before it), and the limits. A drive on a line of its own before
// DEVICESCAN is not scanned again.
func smartdNVMeWarn(conf []string, nvme []string) ([]string, string) {
	listed := map[string]bool{}
	defaultW := ""
	for _, l := range conf {
		t := strings.TrimSpace(l)
		if t == "" || t[0] == '#' {
			continue
		}
		if strings.HasSuffix(t, "\\") {
			return nil, "" // continued lines: byonas does not read those
		}
		f := strings.Fields(t)
		switch {
		case f[0] == "DEFAULT":
			defaultW = arg(f, "-W")
		case f[0] == "DEVICESCAN":
			w := arg(f, "-W")
			if !slices.Contains(f, "-W") {
				w = defaultW
			}
			if d := arg(f, "-d"); d != "" && d != "removable" && d != "nvme" && d != "auto" {
				return nil, "" // the scan is for other devices only
			}
			// Only the third limit, the critical one, is mailed.
			parts := strings.Split(w, ",")
			if len(parts) < 3 || strings.TrimLeft(parts[2], "0") == "" {
				return nil, ""
			}
			var out []string
			for _, n := range nvme {
				if !listed[n] {
					out = append(out, n)
				}
			}
			return out, w
		default:
			if m := nvmeDev.FindStringSubmatch(f[0]); m != nil {
				listed[m[1]] = true
			}
		}
	}
	return nil, ""
}

// arg is the value after a directive, "" when it is not there.
func arg(f []string, name string) string {
	if i := slices.Index(f, name); i >= 0 && i+1 < len(f) {
		return f[i+1]
	}
	return ""
}

// mailDirectives are the -m and -M directives of a line, in order.
func mailDirectives(f []string) []string {
	var out []string
	for i := 0; i < len(f); i++ {
		switch f[i] {
		case "-m":
			if i+1 < len(f) {
				out = append(out, f[i], f[i+1])
				i++
			}
		case "-M":
			if i+1 < len(f) {
				out = append(out, f[i], f[i+1])
				i++
				if f[i] == "exec" && i+1 < len(f) {
					out = append(out, f[i+1])
					i++
				}
			}
		}
	}
	return out
}

// smartdNVMeLines gives each NVMe drive that DEVICESCAN's temperature limit
// reaches a line of its own, ahead of DEFAULT and DEVICESCAN: all checks
// (-a) and the same mail, without -W. The drive's own warning temperature
// then counts, which -H reports.
func smartdNVMeLines(conf []string, nvme []string) ([]string, bool, error) {
	affected, _ := smartdNVMeWarn(conf, nvme)
	if len(affected) == 0 {
		return conf, false, nil
	}
	at, mail, defaultMail := -1, []string(nil), []string(nil)
	for i, l := range conf {
		t := strings.TrimSpace(l)
		if t == "" || t[0] == '#' {
			continue
		}
		f := strings.Fields(t)
		if f[0] != "DEFAULT" && f[0] != "DEVICESCAN" {
			continue
		}
		if at < 0 {
			at = i
		}
		if f[0] == "DEFAULT" {
			defaultMail = mailDirectives(f)
			continue
		}
		mail = mailDirectives(f)
		if !slices.Contains(mail, "-m") {
			mail = defaultMail
		}
		break
	}
	if at < 0 {
		return conf, false, nil
	}
	add := []string{
		"# NVMe drives: their own temperature limits, which -H reports, not the -W",
		"# limits of DEVICESCAN below, meant for hard disks. DEVICESCAN skips the",
		"# devices listed here. Added by byonas.",
	}
	for _, n := range affected {
		add = append(add, strings.Join(append([]string{"/dev/" + n, "-a"}, mail...), " "))
	}
	out := slices.Concat(conf[:at], add, conf[at:])
	return out, true, nil
}

// SmartdNVMe gives the NVMe drives smartd lines of their own, without the
// hard disks' temperature limits, and has smartd read its config again.
func (m *Manager) SmartdNVMe(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	conf, err := readLines(m.Smartd)
	if err != nil {
		return err
	}
	if conf == nil {
		return rpc.Unavailable("there is no %s: is smartmontools installed?", m.Smartd)
	}
	out, changed, err := smartdNVMeLines(conf, nvmeControllers(m.NVMe))
	if err != nil || !changed {
		return err
	}
	if err := writeLines(m.Smartd, out, 0o644, false); err != nil {
		return err
	}
	if b, err := m.run(ctx, nil, "systemctl", "reload-or-restart", "smartmontools"); err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: "smartd did not read the change: " + strings.TrimSpace(string(b))}
	}
	m.Log.Info("smartd: NVMe drives on lines of their own")
	return nil
}

// joinAnd names a list: nvme0, nvme1 and nvme2.
func joinAnd(list []string) string {
	if len(list) < 2 {
		return strings.Join(list, "")
	}
	return strings.Join(list[:len(list)-1], ", ") + " and " + list[len(list)-1]
}

// Test mails root through msmtp, the way the alerts go, and returns what
// msmtp said when that failed.
func (m *Manager) Test(ctx context.Context) error {
	m.mu.Lock()
	ml, _, err := m.readMail()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if !ml.Configured() {
		return rpc.BadRequest("set up the mail first")
	}
	host, _ := os.Hostname()
	now := time.Now()
	msg := fmt.Sprintf("To: %s\r\nSubject: byonas on %s: test mail\r\nDate: %s\r\nMessage-ID: <byonas-test-%d@%s>\r\n\r\n"+
		"This is a test mail from byonas on %s.\r\n\r\nAlerts from ZFS (zed), the disks (smartd) and scrubs reach you the same way: they mail root,\r\nand %s sends root's mail to %s.\r\n",
		ml.To, host, now.Format(time.RFC1123Z), now.UnixNano(), host, host, ml.Aliases, ml.To)
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	out, err := m.run(ctx, []byte(msg), "msmtp", "--", "root")
	if err != nil {
		text := strings.TrimSpace(string(out))
		if ctx.Err() != nil {
			text = "no answer from " + ml.Host + " within a minute"
		}
		if text == "" {
			text = err.Error()
		}
		return &rpc.Error{Code: rpc.CodeFailed, Message: text}
	}
	m.Log.Info("test mail sent", "to", ml.To)
	return nil
}

// ScrubArgs are the arguments of alerts.scrubs.
type ScrubArgs struct {
	Always bool `json:"always"`
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	err := rpc.DecodeArgs(raw, &v)
	return v, err
}

// HandleStatus is alerts.status.
func (m *Manager) HandleStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return m.Status(ctx)
}

// HandleMail is alerts.mail.
func (m *Manager) HandleMail(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[MailArgs](raw)
	if err != nil {
		return nil, err
	}
	if err := m.SetMail(a); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

// HandleScrubs is alerts.scrubs.
func (m *Manager) HandleScrubs(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[ScrubArgs](raw)
	if err != nil {
		return nil, err
	}
	if err := m.SetScrubs(a.Always); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

// HandleSmartd is alerts.smartd.
func (m *Manager) HandleSmartd(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	if err := m.SmartdMail(ctx); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

// HandleSmartdNVMe is alerts.smartd.nvme.
func (m *Manager) HandleSmartdNVMe(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	if err := m.SmartdNVMe(ctx); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

// HandleTest is alerts.test.
func (m *Manager) HandleTest(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	if err := m.Test(ctx); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}
