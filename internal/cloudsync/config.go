package cloudsync

import (
	"bufio"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// Providers are the clouds byonas sets up accounts for: rclone's backend
// name and what the page calls it.
var Providers = map[string]string{
	"drive":    "Google Drive",
	"dropbox":  "Dropbox",
	"onedrive": "OneDrive",
}

// Directions a task syncs in.
const (
	// Up: the NAS folder is the original, the cloud gets an exact copy.
	Up = "up"
	// Down: the cloud is the original, the NAS folder gets an exact copy.
	Down = "down"
	// Both: what is new or changed on either side is copied to the other.
	// Nothing is ever deleted: Debian's rclone (1.60) has no dependable
	// two-way sync with deletes yet.
	Both = "both"
)

// Every are the schedules a task can have, in minutes, with the
// OnCalendar expression of each.
var Every = map[int]string{
	5:    "*:0/5",
	15:   "*:0/15",
	30:   "*:0/30",
	60:   "hourly",
	120:  "0/2:00",
	360:  "0/6:00",
	720:  "0/12:00",
	1440: "daily",
}

var (
	taskName    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	accountName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)
)

// account is one remote in rclone.conf, with the keys byonas looks at.
type account struct {
	name, kind string
	ownApp     bool
}

// readAccounts reads the remotes from rclone.conf: an INI file of
// [name] sections with "key = value" lines.
func readAccounts(text string) []account {
	var list []account
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(l, "[") && strings.HasSuffix(l, "]") {
			list = append(list, account{name: strings.TrimSpace(l[1 : len(l)-1])})
			continue
		}
		if len(list) == 0 || l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, ";") {
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		a := &list[len(list)-1]
		switch strings.TrimSpace(k) {
		case "type":
			a.kind = strings.TrimSpace(v)
		case "client_id":
			a.ownApp = strings.TrimSpace(v) != ""
		}
	}
	return list
}

// Task is one cloud sync task: a folder on the NAS kept in step with a
// folder of an account.
type Task struct {
	Name      string `json:"name"`
	Local     string `json:"local"`
	Account   string `json:"account"`
	Path      string `json:"path"`
	Direction string `json:"direction"`
	// EveryMinutes is one of Every.
	EveryMinutes int `json:"every_minutes"`
	// LimitKiB caps the bandwidth, both ways; 0 is no limit.
	LimitKiB int `json:"limit_kib"`
}

// refused are the folders a task may not sync, nor anything in them.
var refused = []string{"/etc", "/usr", "/boot", "/efi", "/root", "/run", "/proc", "/sys", "/dev", "/tmp", "/var/tmp", "/var/lib", "/bin", "/sbin", "/lib", "/lib64"}

func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// check validates a task against the accounts that exist and the other
// tasks.
func (t *Task) check(accounts []account, others []Task) error {
	if !taskName.MatchString(t.Name) {
		return rpc.BadRequest("a task name is lowercase letters, digits and dashes, up to 32 characters")
	}
	if !slices.ContainsFunc(accounts, func(a account) bool { return a.name == t.Account }) {
		return rpc.BadRequest("there is no account %q", t.Account)
	}
	if hasControl(t.Local) || !filepath.IsAbs(t.Local) {
		return rpc.BadRequest("the folder on the NAS is a full path, starting with /")
	}
	t.Local = filepath.Clean(t.Local)
	if t.Local == "/" {
		return rpc.BadRequest("not the whole system: pick a dataset or a folder in one")
	}
	for _, r := range refused {
		if t.Local == r || strings.HasPrefix(t.Local, r+"/") {
			return rpc.BadRequest("%s holds the system, not your files", r)
		}
	}
	if hasControl(t.Path) {
		return rpc.BadRequest("the folder in the cloud has a character it cannot have")
	}
	t.Path = strings.Trim(t.Path, "/")
	switch t.Direction {
	case Up, Down, Both:
	default:
		return rpc.BadRequest("direction is up, down or both")
	}
	if _, ok := Every[t.EveryMinutes]; !ok {
		return rpc.BadRequest("pick one of the schedules on the page")
	}
	if t.LimitKiB < 0 || t.LimitKiB > 10_000_000 {
		return rpc.BadRequest("the limit is 0 (none) or a speed in KiB/s")
	}
	for _, o := range others {
		if o.Name == t.Name {
			continue
		}
		if inside(t.Local, o.Local) || inside(o.Local, t.Local) {
			return rpc.BadRequest("task %s already syncs %s: two tasks on the same files would fight over them", o.Name, o.Local)
		}
	}
	return nil
}

// inside: path is dir or in it.
func inside(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// remote is the task's folder in rclone's notation.
func (t Task) remote() string { return t.Account + ":" + t.Path }

// rcloneRuns are the rclone command lines of a task, without the binary.
func (t Task) rcloneRuns(kind string) [][]string {
	common := []string{"--config", ConfigFile, "--use-json-log", "--stats", "5s", "--stats-log-level", "NOTICE"}
	if t.LimitKiB > 0 {
		common = append(common, "--bwlimit", strconv.Itoa(t.LimitKiB)+"K")
	}
	if kind == "drive" && t.Direction == Up {
		// Google Docs exist only in Drive: a sync up would delete them.
		// Down and both ways they come down as Word, Excel and
		// PowerPoint files, with the time of the Doc, so the copy up
		// that follows finds them the same and leaves them.
		common = append(common, "--drive-skip-gdocs")
	}
	run := func(verb, src, dst string) []string {
		return append(append([]string{verb}, common...), src, dst)
	}
	switch t.Direction {
	case Up:
		return [][]string{run("sync", t.Local, t.remote())}
	case Down:
		return [][]string{run("sync", t.remote(), t.Local)}
	default:
		return [][]string{run("copy", t.remote(), t.Local), run("copy", t.Local, t.remote())}
	}
}

// quoteExec quotes one word of a systemd ExecStart line: in double
// quotes, with \ and " escaped, % doubled for specifiers and $ doubled
// for variables.
func quoteExec(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$")
	return `"` + r.Replace(s) + `"`
}

// UnitName is the systemd service of a task; its timer has the same name.
func UnitName(task string) string { return UnitPrefix + task }

// unitFiles are the service and timer of a task.
func (t Task) unitFiles(kind string) (service, timer string) {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: cloud sync task %s. Change it in byonas under Cloud, Sync.\n", marker, t.Name)
	b.WriteString("[Unit]\n")
	fmt.Fprintf(&b, "Description=byonas cloud sync %s\n", t.Name)
	b.WriteString("After=network-online.target\nWants=network-online.target\n")
	fmt.Fprintf(&b, "RequiresMountsFor=\"%s\"\n", strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(t.Local))
	b.WriteString("\n[Service]\nType=oneshot\nNice=10\nIOSchedulingClass=idle\n")
	for _, run := range t.rcloneRuns(kind) {
		words := []string{Rclone}
		for _, w := range run {
			words = append(words, quoteExec(w))
		}
		fmt.Fprintf(&b, "ExecStart=%s\n", strings.Join(words, " "))
	}
	service = b.String()
	timer = fmt.Sprintf("%s: cloud sync task %s. Change it in byonas under Cloud, Sync.\n[Unit]\nDescription=byonas cloud sync %s, %s\n\n[Timer]\nOnCalendar=%s\nPersistent=true\nRandomizedDelaySec=30s\n\n[Install]\nWantedBy=timers.target\n",
		marker, t.Name, t.Name, everyText(t.EveryMinutes), Every[t.EveryMinutes])
	return service, timer
}

func everyText(min int) string {
	switch {
	case min == 1440:
		return "daily"
	case min%60 == 0:
		return fmt.Sprintf("every %d h", min/60)
	default:
		return fmt.Sprintf("every %d min", min)
	}
}

// parseTasks reads TaskFile.
func parseTasks(data []byte) ([]Task, error) {
	var f struct {
		Tasks []Task `json:"tasks"`
	}
	if len(data) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", TaskFile, err)
	}
	return f.Tasks, nil
}

// token takes the token out of what rclone authorize printed: the JSON
// object between the arrows, or the whole paste.
func token(paste string) (string, error) {
	i, j := strings.Index(paste, "{"), strings.LastIndex(paste, "}")
	if i < 0 || j < i {
		return "", rpc.BadRequest("paste what rclone authorize printed: the part from { to }")
	}
	t := paste[i : j+1]
	var v map[string]any
	if json.Unmarshal([]byte(t), &v) != nil {
		return "", rpc.BadRequest("that is not the whole token: copy everything from { to }")
	}
	if v["access_token"] == nil && v["refresh_token"] == nil {
		return "", rpc.BadRequest("that is not a token from rclone authorize")
	}
	compact, _ := json.Marshal(v)
	return string(compact), nil
}

// secretWords mark a command-line option whose value is not shown.
var secretWords = []string{"secret", "password", "pass", "token", "key"}

// redact hides the values of secret-looking options in a command line.
func redact(words []string) []string {
	out := slices.Clone(words)
	for i, w := range out {
		if !strings.HasPrefix(w, "--") {
			continue
		}
		name, _, hasValue := strings.Cut(w, "=")
		if !slices.ContainsFunc(secretWords, func(s string) bool { return strings.Contains(strings.ToLower(name), s) }) {
			continue
		}
		if hasValue {
			out[i] = name + "=…"
		} else if i+1 < len(out) {
			out[i+1] = "…"
		}
	}
	return out
}

// execLines returns the commands of a unit file's ExecStart lines, split
// into words the way systemd does for plain quoting.
func execLines(unit string) [][]string {
	var cmds [][]string
	for l := range strings.SplitSeq(unit, "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(l), "ExecStart=")
		if !ok || strings.TrimSpace(v) == "" {
			continue
		}
		v = strings.TrimLeft(v, "-@:+!")
		cmds = append(cmds, splitWords(v))
	}
	return cmds
}

func splitWords(s string) []string {
	var words []string
	var cur strings.Builder
	quote, in := rune(0), false
	esc := false
	for _, r := range s {
		switch {
		case esc:
			cur.WriteRune(r)
			esc = false
		case r == '\\':
			esc = true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, in = r, true
		case r == ' ' || r == '\t':
			if in || cur.Len() > 0 {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if in || cur.Len() > 0 {
		words = append(words, cur.String())
	}
	return words
}

// runsRclone: a command line of a unit starts rclone.
func runsRclone(cmds [][]string) bool {
	return slices.ContainsFunc(cmds, func(c []string) bool { return len(c) > 0 && filepath.Base(c[0]) == "rclone" })
}
