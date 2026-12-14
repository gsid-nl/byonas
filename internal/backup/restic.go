package backup

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// Snapshot is one backup of a machine, as restic snapshots --json gives it.
// The summary is there for backups made by restic 0.17 and later.
type Snapshot struct {
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	Host     string    `json:"host"`
	Paths    []string  `json:"paths"`
	Summary  *Summary  `json:"summary,omitempty"`
	Duration float64   `json:"duration,omitempty"` // seconds, from the summary
}

// Summary is what one backup did.
type Summary struct {
	FilesNew     int   `json:"files_new"`
	FilesChanged int   `json:"files_changed"`
	DataAdded    int64 `json:"data_added"`
	Files        int   `json:"files"`
	Bytes        int64 `json:"bytes"`
}

// resticSnapshot is the part of restic's JSON byonas uses.
type resticSnapshot struct {
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	Hostname string    `json:"hostname"`
	Paths    []string  `json:"paths"`
	Summary  *struct {
		BackupStart         time.Time `json:"backup_start"`
		BackupEnd           time.Time `json:"backup_end"`
		FilesNew            int       `json:"files_new"`
		FilesChanged        int       `json:"files_changed"`
		DataAdded           int64     `json:"data_added"`
		TotalFilesProcessed int       `json:"total_files_processed"`
		TotalBytesProcessed int64     `json:"total_bytes_processed"`
	} `json:"summary"`
}

// parseSnapshots turns restic snapshots --json into the number of
// snapshots and the newest one, nil when there is none.
func parseSnapshots(out []byte) (int, *Snapshot, error) {
	var list []resticSnapshot
	if err := json.Unmarshal(out, &list); err != nil {
		return 0, nil, fmt.Errorf("restic snapshots: %w", err)
	}
	var last *resticSnapshot
	for i := range list {
		if last == nil || list[i].Time.After(last.Time) {
			last = &list[i]
		}
	}
	if last == nil {
		return 0, nil, nil
	}
	return len(list), last.snapshot(), nil
}

func (rs *resticSnapshot) snapshot() *Snapshot {
	s := &Snapshot{ID: rs.ID, Time: rs.Time, Host: rs.Hostname, Paths: rs.Paths}
	if sum := rs.Summary; sum != nil {
		s.Summary = &Summary{FilesNew: sum.FilesNew, FilesChanged: sum.FilesChanged, DataAdded: sum.DataAdded,
			Files: sum.TotalFilesProcessed, Bytes: sum.TotalBytesProcessed}
		if !sum.BackupStart.IsZero() && sum.BackupEnd.After(sum.BackupStart) {
			s.Duration = sum.BackupEnd.Sub(sum.BackupStart).Seconds()
		}
	}
	return s
}

// States of a machine: green, orange and red on the page, and red is mailed.
const (
	StateOK      = "ok"
	StateLate    = "late"
	StateOverdue = "overdue"
	StateError   = "error"
)

// Late is when a machine that backs up every day turns orange, Overdue when
// it turns red and byonas mails about it.
const (
	Late    = 26 * time.Hour
	Overdue = 72 * time.Hour
)

// state says how a machine is doing: by its last backup, or, before the
// first one, by when its repository was made.
func state(now time.Time, last *Snapshot, created time.Time) string {
	since := created
	if last != nil {
		since = last.Time
	}
	switch age := now.Sub(since); {
	case last != nil && age < Late:
		return StateOK
	case age < Overdue:
		return StateLate
	default:
		return StateOverdue
	}
}

// runner runs restic on a repository on the NAS, as the user
// restic-rest-server runs as: files restic adds (locks, new index and pack
// files in a prune) must stay that user's, or the server cannot read them.
type runner struct {
	restic string
	cred   *syscall.Credential // nil: as ourselves (development, tests)
}

// newRunner finds the restic-rest-server account. Not running as root, the
// commands run as ourselves.
func newRunner(restic, account string) (*runner, error) {
	r := &runner{restic: restic}
	if os.Geteuid() != 0 {
		return r, nil
	}
	u, err := user.Lookup(account)
	if err != nil {
		return nil, fmt.Errorf("account %s: %w (is restic-rest-server installed?)", account, err)
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return nil, err
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return nil, err
	}
	r.cred = &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: []uint32{}}
	return r, nil
}

// run runs restic on repo with password; stdin, when not "", is its input.
// Without a cache: the account has no home, and these runs are rare.
func (r *runner) run(ctx context.Context, repo, password, stdin string, args ...string) ([]byte, error) {
	full := append([]string{"--repo", repo, "--no-cache", "--quiet"}, args...)
	cmd := exec.CommandContext(ctx, r.restic, full...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/nonexistent", "RESTIC_PASSWORD=" + password}
	cmd.Dir = "/"
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	if r.cred != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: r.cred}
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errOut.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("restic %s: %s", args[0], msg)
	}
	return out.Bytes(), nil
}

// start starts restic on repo with password, for its output as it comes:
// the reader ends with an error when restic fails, with what it said on
// stderr. Closing it ends restic.
func (r *runner) start(ctx context.Context, repo, password string, args ...string) (*bufio.Reader, io.Closer, error) {
	ctx, cancel := context.WithCancel(ctx)
	full := append([]string{"--repo", repo, "--no-cache", "--quiet"}, args...)
	cmd := exec.CommandContext(ctx, r.restic, full...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/nonexistent", "RESTIC_PASSWORD=" + password}
	cmd.Dir = "/"
	if r.cred != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: r.cred}
	}
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	stdout, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		return nil, nil, err
	}
	p := &process{cmd: cmd, stdout: stdout, stderr: &errOut, cancel: cancel, what: args[0]}
	return bufio.NewReaderSize(p, 64<<10), p, nil
}

// process is a running restic: its stdout, and at the end its exit.
type process struct {
	cmd    *exec.Cmd
	stdout io.Reader
	stderr *bytes.Buffer
	cancel context.CancelFunc
	what   string
	err    error
	done   bool
}

func (p *process) Read(b []byte) (int, error) {
	if p.done {
		return 0, p.err
	}
	n, err := p.stdout.Read(b)
	if err == io.EOF {
		p.done, p.err = true, p.wait()
		if p.err == nil {
			p.err = io.EOF
		}
		if n > 0 {
			return n, nil
		}
		return 0, p.err
	}
	return n, err
}

func (p *process) wait() error {
	if err := p.cmd.Wait(); err != nil {
		msg := strings.TrimSpace(p.stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return &rpc.Error{Code: rpc.CodeFailed, Message: "restic " + p.what + ": " + msg}
	}
	return nil
}

func (p *process) Close() error {
	p.cancel()
	if !p.done {
		p.done, p.err = true, io.ErrClosedPipe
		p.cmd.Wait()
	}
	return nil
}

// chown gives path to the restic-rest-server account; nothing when not root.
func (r *runner) chown(path string) error {
	if r.cred == nil {
		return nil
	}
	return os.Chown(path, int(r.cred.Uid), int(r.cred.Gid))
}
