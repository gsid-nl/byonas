package stacks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/atomicfile"
	"github.com/gsid-nl/byonas/internal/rpc"
)

// Job is the last long-running action on a stack, with its output.
type Job struct {
	Action  string `json:"action"`
	Started int64  `json:"started"`
	Ended   int64  `json:"ended,omitempty"` // 0 while it runs
	OK      bool   `json:"ok"`
	Output  string `json:"output"`
}

// Actions are what a stack can be asked to do, each as docker compose
// commands run one after the other.
var Actions = map[string][][]string{
	"up":      {{"up", "-d", "--remove-orphans"}},
	"stop":    {{"stop"}},
	"restart": {{"restart"}},
	"down":    {{"down", "--remove-orphans"}},
	"update":  {{"pull"}, {"up", "-d", "--remove-orphans"}},
}

// jobTimeout ends a job that hangs (a registry that never answers).
const jobTimeout = 30 * time.Minute

// MaxCompose is the largest compose file byonas writes.
const MaxCompose = 256 << 10

// Manager runs the stacks in Root.
type Manager struct {
	Root   string
	Socket string
	Log    *slog.Logger
	// Before runs ahead of a job on the stack it is named for, writing to
	// the job's output; an error ends the job there. Set before the
	// manager is used.
	Before map[string]func(ctx context.Context, action string, w io.Writer) error

	mu   sync.Mutex
	jobs map[string]*job
	// compose runs docker compose with args in dir, writing its output to
	// w; replaceable for tests.
	compose func(ctx context.Context, dir string, w io.Writer, args ...string) error
	// containers reads what Docker runs, and the functions below the rest
	// it knows; replaceable for tests.
	containers     func(ctx context.Context) ([]rawContainer, error)
	images         func(ctx context.Context) ([]rawImage, error)
	imageEnv       func(ctx context.Context, id string) ([]string, error)
	containerImage func(ctx context.Context, id string) (string, error)
	containerTimes func(ctx context.Context, id string) (started, finished int64, err error)
	remoteDigest   func(ctx context.Context, ref string) (string, error)
	tags           func(ctx context.Context, repo string) ([]string, error)
	now            func() time.Time

	// Cgroups is the cgroup file system, for memory and CPU; settle is the
	// wait between two CPU readings of a container seen for the first time.
	Cgroups string
	settle  time.Duration
	d       details
	vc      versionsCache
	docs    *docSources
}

type job struct {
	Job
	out *tail
}

// NewManager returns the Manager of /opt/stacks on this machine.
func NewManager(log *slog.Logger) *Manager {
	m := &Manager{Root: Dir, Socket: DockerSocket, Log: log, jobs: map[string]*job{}, compose: runCompose, now: time.Now,
		Cgroups: "/sys/fs/cgroup", settle: 300 * time.Millisecond}
	m.containers = func(ctx context.Context) ([]rawContainer, error) { return containers(ctx, m.Socket) }
	m.images = func(ctx context.Context) ([]rawImage, error) { return images(ctx, m.Socket) }
	m.imageEnv = func(ctx context.Context, id string) ([]string, error) { return imageEnv(ctx, m.Socket, id) }
	m.containerImage = func(ctx context.Context, id string) (string, error) { return containerImage(ctx, m.Socket, id) }
	m.containerTimes = func(ctx context.Context, id string) (int64, int64, error) { return containerTimes(ctx, m.Socket, id) }
	m.remoteDigest = func(ctx context.Context, ref string) (string, error) { return remoteDigest(ctx, m.Socket, ref) }
	registry := &http.Client{Timeout: 20 * time.Second}
	m.tags = func(ctx context.Context, repo string) ([]string, error) {
		host, path := registryOf(repo)
		return registryTags(ctx, registry, "https://"+host, path)
	}
	m.docs = newDocSources()
	m.d.init()
	return m
}

// List returns every stack in Root and every other compose project Docker
// runs, each with its last job.
func (m *Manager) List(ctx context.Context) ([]Stack, error) {
	dirs, err := readDirs(m.Root)
	if err != nil {
		return nil, err
	}
	cs, err := m.containers(ctx)
	if err != nil {
		return nil, err
	}
	list := build(m.Root, dirs, cs)
	for i := range list {
		if list[i].Managed && list[i].File != "" {
			if data, err := os.ReadFile(filepath.Join(list[i].Dir, list[i].File)); err == nil {
				list[i].Access, list[i].Graphics = composeAccess(data), composeGraphics(data)
			}
		}
	}
	if m.images != nil {
		m.enrich(ctx, list)
	}
	if m.containerTimes != nil {
		m.times(ctx, list)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range list {
		if j, ok := m.jobs[list[i].Name]; ok && list[i].Managed {
			snap := j.Job
			snap.Output = j.out.String()
			list[i].Job = &snap
		}
	}
	return list, nil
}

// times fills in when each container last started and stopped; a
// container Docker cannot tell about keeps zeros.
func (m *Manager) times(ctx context.Context, list []Stack) {
	for i := range list {
		for j := range list[i].Containers {
			c := &list[i].Containers[j]
			if c.id == "" {
				continue
			}
			if started, finished, err := m.containerTimes(ctx, c.id); err == nil {
				c.Started, c.Finished = started, finished
			}
		}
	}
}

// managed checks that name is a stack in Root with a compose file, and
// returns its directory.
func (m *Manager) managed(name string) (string, error) {
	if !ValidName(name) {
		return "", rpc.BadRequest("invalid stack name: use lower case letters, digits, - and _")
	}
	dir := filepath.Join(m.Root, name)
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return "", rpc.BadRequest("no stack named %s in %s", name, m.Root)
	}
	return dir, nil
}

// Start begins action on a stack in the background.
func (m *Manager) Start(name, action string) error {
	steps, ok := Actions[action]
	if !ok {
		return rpc.BadRequest("unknown action %q", action)
	}
	dir, err := m.managed(name)
	if err != nil {
		return err
	}
	if composeFile(dir) == "" {
		return rpc.BadRequest("stack %s has no compose file", name)
	}
	m.mu.Lock()
	if j, ok := m.jobs[name]; ok && j.Ended == 0 {
		m.mu.Unlock()
		return rpc.BadRequest("%s is still busy: %s", name, j.Action)
	}
	j := &job{Job: Job{Action: action, Started: m.now().Unix()}, out: newTail(32 << 10)}
	m.jobs[name] = j
	m.mu.Unlock()

	m.Log.Info("stack job started", "stack", name, "action", action)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), jobTimeout)
		defer cancel()
		var err error
		if before := m.Before[name]; before != nil {
			err = before(ctx, action, j.out)
			if err != nil {
				fmt.Fprintf(j.out, "%v\n", err)
				steps = nil
			}
		}
		for _, args := range steps {
			fmt.Fprintf(j.out, "$ docker compose %s\n", strings.Join(args, " "))
			if err = m.compose(ctx, dir, j.out, args...); err != nil {
				fmt.Fprintf(j.out, "%v\n", err)
				break
			}
		}
		m.mu.Lock()
		j.Ended, j.OK = m.now().Unix(), err == nil
		m.mu.Unlock()
		m.Log.Info("stack job done", "stack", name, "action", action, "ok", err == nil)
	}()
	return nil
}

// Tags lists the tags of an image repository, such as nextcloud.
func (m *Manager) Tags(ctx context.Context, repo string) ([]string, error) { return m.tags(ctx, repo) }

// RestartRunning restarts one service of a stack when it runs, so it reads
// its files again; a stopped service stays stopped.
func (m *Manager) RestartRunning(ctx context.Context, name, service string) error {
	dir, err := m.managed(name)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	ps := newTail(4 << 10)
	if err := m.compose(ctx, dir, ps, "ps", "--status", "running", "--quiet", service); err != nil {
		return failed(err, ps)
	}
	if strings.TrimSpace(ps.String()) == "" {
		return nil
	}
	out := newTail(16 << 10)
	if err := m.compose(ctx, dir, out, "restart", service); err != nil {
		return failed(err, out)
	}
	m.Log.Info("service restarted", "stack", name, "service", service)
	return nil
}

// Exec runs a command in a running service of a stack, as user, and
// returns what it printed. For byonas's own use, such as Nextcloud's occ;
// the page cannot ask for it.
func (m *Manager) Exec(ctx context.Context, name, service, user string, args ...string) (string, error) {
	dir, err := m.managed(name)
	if err != nil {
		return "", err
	}
	out := newTail(1 << 20)
	if err := m.compose(ctx, dir, out, append([]string{"exec", "-T", "-u", user, service}, args...)...); err != nil {
		return "", failed(err, out)
	}
	return out.String(), nil
}

// Logs returns the last lines the stack's containers wrote.
func (m *Manager) Logs(ctx context.Context, name string, lines int) (string, error) {
	dir, err := m.managed(name)
	if err != nil {
		return "", err
	}
	if lines < 1 || lines > 5000 {
		return "", rpc.BadRequest("lines must be between 1 and 5000")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out := newTail(2 << 20)
	if err := m.compose(ctx, dir, out, "logs", "--no-color", "--timestamps", "--tail", fmt.Sprint(lines)); err != nil {
		return "", failed(err, out)
	}
	return out.String(), nil
}

// Compose returns a stack's compose file name and content.
func (m *Manager) Compose(name string) (file, content string, err error) {
	dir, err := m.managed(name)
	if err != nil {
		return "", "", err
	}
	if file = composeFile(dir); file == "" {
		return "compose.yaml", "", nil
	}
	b, err := os.ReadFile(filepath.Join(dir, file))
	return file, string(b), err
}

// Save replaces a stack's compose file, after docker compose has checked
// the new one. A file docker compose rejects is not written; its words say
// why.
func (m *Manager) Save(ctx context.Context, name, content string) error {
	dir, err := m.managed(name)
	if err != nil {
		return err
	}
	return m.write(ctx, name, dir, content)
}

// Create makes a new stack with a compose file.
func (m *Manager) Create(ctx context.Context, name, content string) error {
	if !ValidName(name) {
		return rpc.BadRequest("invalid stack name: use lower case letters, digits, - and _")
	}
	dir := filepath.Join(m.Root, name)
	if _, err := os.Lstat(dir); err == nil {
		return rpc.BadRequest("%s already exists", dir)
	}
	if err := os.MkdirAll(m.Root, 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	if err := m.write(ctx, name, dir, content); err != nil {
		os.Remove(dir) // empty again: the compose file was never written
		return err
	}
	m.Log.Info("stack created", "stack", name)
	return nil
}

func (m *Manager) write(ctx context.Context, name, dir, content string) error {
	if len(content) > MaxCompose {
		return rpc.BadRequest("the compose file is larger than %d KiB", MaxCompose>>10)
	}
	if strings.TrimSpace(content) == "" {
		return rpc.BadRequest("the compose file is empty")
	}
	file := composeFile(dir)
	mode := os.FileMode(0o644)
	if file == "" {
		file = "compose.yaml"
	} else if fi, err := os.Stat(filepath.Join(dir, file)); err == nil {
		mode = fi.Mode().Perm()
	}

	// Next to the real file, so relative paths and .env resolve the same,
	// and the rename is atomic.
	tmp, err := os.CreateTemp(dir, ".byonas-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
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

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out := newTail(16 << 10)
	if err := m.compose(ctx, dir, out, "-f", filepath.Base(tmp.Name()), "-p", name, "config", "--quiet"); err != nil {
		err = failed(err, out)
		var e *rpc.Error
		if errors.As(err, &e) {
			// Name the file the user knows, not the one checked.
			e.Message = strings.ReplaceAll(e.Message, tmp.Name(), filepath.Join(dir, file))
		}
		return err
	}
	if err := atomicfile.Write(filepath.Join(dir, file), []byte(content), mode); err != nil {
		return err
	}
	m.Log.Info("compose file saved", "stack", name, "file", file)
	return nil
}

// failed turns a failed docker compose into an error with its own words.
func failed(err error, out *tail) error {
	var rpcErr *rpc.Error
	if errors.As(err, &rpcErr) {
		return err
	}
	msg := strings.TrimSpace(out.String())
	if msg == "" {
		msg = err.Error()
	}
	return &rpc.Error{Code: rpc.CodeFailed, Message: msg}
}

var (
	composeOnce sync.Once
	composeCmd  []string // docker compose, or docker-compose (v2)
)

// runCompose runs docker compose in dir.
func runCompose(ctx context.Context, dir string, w io.Writer, args ...string) error {
	composeOnce.Do(func() {
		env := []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root"}
		check := exec.Command("docker", "compose", "version")
		check.Env = env
		if check.Run() == nil {
			composeCmd = []string{"docker", "compose"}
		} else if _, err := exec.LookPath("docker-compose"); err == nil {
			composeCmd = []string{"docker-compose"}
		}
	})
	if composeCmd == nil {
		return rpc.Unavailable("docker compose is not installed")
	}
	full := append(append(append([]string{}, composeCmd[1:]...), "--ansi", "never", "--progress", "plain"), args...)
	cmd := exec.CommandContext(ctx, composeCmd[0], full...)
	cmd.Dir = dir
	// HOME: docker reads registry logins from /root/.docker.
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "LC_ALL=C"}
	cmd.Stdout, cmd.Stderr = w, w
	cmd.WaitDelay = 5 * time.Second
	return cmd.Run()
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu  sync.Mutex
	max int
	buf bytes.Buffer
	cut bool
}

func newTail(max int) *tail { return &tail{max: max} }

// ansi matches terminal control sequences: docker compose writes some (to
// clear a line) even with --ansi never.
var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf.Write(ansi.ReplaceAll(p, nil))
	if over := t.buf.Len() - t.max; over > 0 {
		b := t.buf.Bytes()[over:]
		if i := bytes.IndexByte(b, '\n'); i >= 0 && i < len(b)-1 {
			b = b[i+1:] // start at a whole line
		}
		rest := append([]byte(nil), b...)
		t.buf.Reset()
		t.buf.Write(rest)
		t.cut = true
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cut {
		return "[earlier output left out]\n" + t.buf.String()
	}
	return t.buf.String()
}
