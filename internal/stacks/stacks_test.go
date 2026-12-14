package stacks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

func vmContainers(t *testing.T) []rawContainer {
	t.Helper()
	b, err := os.ReadFile("testdata/containers-vm.json")
	if err != nil {
		t.Fatal(err)
	}
	var cs []rawContainer
	if err := json.Unmarshal(b, &cs); err != nil {
		t.Fatal(err)
	}
	return cs
}

// The dev VM: hello (nginx, healthy, port 8081), broken (a container that
// exits with 3 and restarts), empty (no compose file yet) and other, a
// compose project in /srv/other.
func TestBuild(t *testing.T) {
	dirs := map[string]string{"hello": "compose.yaml", "broken": "compose.yaml", "empty": ""}
	list := build("/opt/stacks", dirs, vmContainers(t))
	var got []string
	for _, s := range list {
		var cs []string
		for _, c := range s.Containers {
			cs = append(cs, fmt.Sprintf("%s/%s/%s/%s/%v", c.Service, c.State, c.Health, c.Image, c.Ports))
		}
		got = append(got, fmt.Sprintf("%s managed=%v %s file=%q %v problems=%v", s.Name, s.Managed, s.State, s.File, cs, s.Problems))
	}
	want := []string{
		`broken managed=true running file="compose.yaml" [crash/restarting//busybox/[]] problems=[broken-crash-1 keeps restarting]`,
		`empty managed=true down file="" [] problems=[]`,
		`hello managed=true running file="compose.yaml" [web/running/healthy/nginx:alpine/[8081->80/tcp]] problems=[]`,
		`other managed=false running file="" [idle/running//busybox/[]] problems=[]`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if list[3].Dir != "/srv/other" {
		t.Errorf("other: dir %q", list[3].Dir)
	}
}

func TestStates(t *testing.T) {
	c := func(state, status string) Container { return Container{Name: "x", State: state, Status: status} }
	cases := []struct {
		containers []Container
		state      string
		problem    string
	}{
		{[]Container{c("running", "Up"), c("exited", "Exited (0) 1 hour ago")}, "partial", ""},
		{[]Container{c("running", "Up"), c("exited", "Exited (137) 1 hour ago")}, "partial", "x stopped with exit code 137"},
		{[]Container{c("exited", "Exited (1) 1 hour ago")}, "stopped", ""}, // stopped on purpose, or failed: no one runs
		{[]Container{{Name: "x", State: "running", Health: "unhealthy"}}, "running", "x is unhealthy"},
	}
	for i, tc := range cases {
		s := &Stack{Containers: tc.containers}
		finish(s)
		if s.State != tc.state || strings.Join(s.Problems, ";") != tc.problem {
			t.Errorf("%d: %s %v, want %s %q", i, s.State, s.Problems, tc.state, tc.problem)
		}
	}
}

func TestNames(t *testing.T) {
	for _, n := range []string{"hello", "my-app_2", "a"} {
		if !ValidName(n) {
			t.Errorf("%q refused", n)
		}
	}
	for _, n := range []string{"", "Hello", "../etc", "a/b", "-x", ".hidden", "a b", strings.Repeat("a", 64)} {
		if ValidName(n) {
			t.Errorf("%q accepted", n)
		}
	}
}

func TestTail(t *testing.T) {
	tl := newTail(10)
	fmt.Fprint(tl, "line one\nline two\nthree\n")
	if got := tl.String(); got != "[earlier output left out]\nthree\n" {
		t.Errorf("got %q", got)
	}
	tl = newTail(100)
	fmt.Fprint(tl, "\x1b[2Kweb-1  | GET /\n")
	if got := tl.String(); got != "web-1  | GET /\n" {
		t.Errorf("escape codes kept: %q", got)
	}
}

// manager has a stack dir in a temp root; compose records its calls and
// fails when told to.
type fakeCompose struct {
	calls []string
	fail  string // fail the call that starts with this
	block chan struct{}
}

func (f *fakeCompose) run(_ context.Context, dir string, w io.Writer, args ...string) error {
	call := filepath.Base(dir) + ": " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
	if f.block != nil {
		<-f.block
	}
	if f.fail != "" && strings.HasPrefix(strings.Join(args, " "), f.fail) {
		fmt.Fprintf(w, "validating %s: services.web.image must be a string\n", filepath.Join(dir, args[len(args)-1]))
		if args[0] == "-f" {
			fmt.Fprintf(w, "validating %s: services.web.image must be a string\n", filepath.Join(dir, args[1]))
		}
		return errors.New("exit status 15")
	}
	fmt.Fprintln(w, "done")
	return nil
}

func manager(t *testing.T) (*Manager, *fakeCompose) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "hello"), 0o755)
	os.WriteFile(filepath.Join(root, "hello", "compose.yaml"), []byte("services: {}\n"), 0o640)
	os.Mkdir(filepath.Join(root, "empty"), 0o755)
	f := &fakeCompose{}
	m := &Manager{Root: root, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), jobs: map[string]*job{}, compose: f.run, now: time.Now,
		containers: func(context.Context) ([]rawContainer, error) { return nil, nil }}
	m.d.init()
	return m, f
}

func badRequest(err error) bool {
	var e *rpc.Error
	return errors.As(err, &e) && e.Code == rpc.CodeBadRequest
}

func waitJob(t *testing.T, m *Manager, name string) Job {
	t.Helper()
	for i := 0; i < 200; i++ {
		list, _ := m.List(context.Background())
		for _, s := range list {
			if s.Name == name && s.Job != nil && s.Job.Ended != 0 {
				return *s.Job
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("job did not end")
	return Job{}
}

func TestStart(t *testing.T) {
	m, f := manager(t)
	if err := m.Start("hello", "update"); err != nil {
		t.Fatal(err)
	}
	j := waitJob(t, m, "hello")
	if !j.OK || j.Action != "update" || !strings.Contains(j.Output, "$ docker compose pull\ndone\n$ docker compose up -d --remove-orphans\ndone") {
		t.Fatalf("job %+v", j)
	}
	if strings.Join(f.calls, "|") != "hello: pull|hello: up -d --remove-orphans" {
		t.Fatalf("calls %v", f.calls)
	}

	f.fail = "pull"
	m.Start("hello", "update")
	if j := waitJob(t, m, "hello"); j.OK || strings.Contains(j.Output, "up -d") {
		t.Fatalf("a failed pull went on: %+v", j)
	}

	for _, c := range [][2]string{{"hello", "explode"}, {"empty", "up"}, {"nope", "up"}, {"../hello", "up"}} {
		if err := m.Start(c[0], c[1]); !badRequest(err) {
			t.Errorf("%v: %v, want bad_request", c, err)
		}
	}
}

func TestStartBefore(t *testing.T) {
	m, f := manager(t)
	var actions []string
	m.Before = map[string]func(context.Context, string, io.Writer) error{"hello": func(_ context.Context, action string, w io.Writer) error {
		actions = append(actions, action)
		if action == "update" {
			fmt.Fprintln(w, "dumped")
			return errors.New("no snapshot")
		}
		return nil
	}}
	m.Start("hello", "update")
	if j := waitJob(t, m, "hello"); j.OK || j.Output != "dumped\nno snapshot\n" || len(f.calls) != 0 {
		t.Fatalf("job %+v, calls %v", j, f.calls)
	}
	m.Start("hello", "up")
	if j := waitJob(t, m, "hello"); !j.OK || len(f.calls) != 1 || strings.Join(actions, " ") != "update up" {
		t.Fatalf("job %+v, calls %v, before %v", j, f.calls, actions)
	}
}

func TestStartWhileBusy(t *testing.T) {
	m, f := manager(t)
	f.block = make(chan struct{})
	if err := m.Start("hello", "up"); err != nil {
		t.Fatal(err)
	}
	if err := m.Start("hello", "stop"); !badRequest(err) {
		t.Fatalf("second job: %v, want bad_request", err)
	}
	close(f.block)
	waitJob(t, m, "hello")
	if err := m.Start("hello", "stop"); err != nil {
		t.Fatalf("after the first ended: %v", err)
	}
}

func TestSave(t *testing.T) {
	m, f := manager(t)
	file := filepath.Join(m.Root, "hello", "compose.yaml")
	if err := m.Save(context.Background(), "hello", "services:\n  web:\n    image: nginx\n"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(file)
	fi, _ := os.Stat(file)
	if string(b) != "services:\n  web:\n    image: nginx\n" || fi.Mode().Perm() != 0o640 {
		t.Fatalf("file %q mode %v; want the new content, mode kept", b, fi.Mode().Perm())
	}
	if !strings.Contains(f.calls[0], "-p hello config --quiet") {
		t.Fatalf("not checked by compose: %v", f.calls)
	}

	f.fail = "-f"
	err := m.Save(context.Background(), "hello", "services:\n  web:\n    image: [1]\n")
	var e *rpc.Error
	if !errors.As(err, &e) || e.Code != rpc.CodeFailed || !strings.Contains(e.Message, "must be a string") || strings.Contains(e.Message, ".byonas-") {
		t.Fatalf("got %v, want compose's own words", err)
	}
	if b2, _ := os.ReadFile(file); string(b2) != string(b) {
		t.Fatal("a rejected file was written")
	}
	if left, _ := filepath.Glob(filepath.Join(m.Root, "hello", ".byonas-*")); len(left) > 0 {
		t.Fatalf("temp files left: %v", left)
	}
	if err := m.Save(context.Background(), "hello", "  \n"); !badRequest(err) {
		t.Fatalf("empty: %v", err)
	}
}

func TestCreate(t *testing.T) {
	m, f := manager(t)
	if err := m.Create(context.Background(), "new", "services: {}\n"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(m.Root, "new", "compose.yaml")); err != nil || string(b) != "services: {}\n" {
		t.Fatalf("%q %v", b, err)
	}
	for _, n := range []string{"hello", "Bad", "../x"} {
		if err := m.Create(context.Background(), n, "services: {}\n"); !badRequest(err) {
			t.Errorf("%s: %v, want bad_request", n, err)
		}
	}
	f.fail = "-f"
	if err := m.Create(context.Background(), "rejected", "nonsense"); err == nil {
		t.Fatal("accepted")
	}
	if _, err := os.Stat(filepath.Join(m.Root, "rejected")); !os.IsNotExist(err) {
		t.Fatal("the directory of a rejected stack stayed")
	}
}

func TestTimes(t *testing.T) {
	cs := vmContainers(t)
	gone := cs[0].ID
	m := &Manager{Root: t.TempDir(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), jobs: map[string]*job{},
		containers: func(context.Context) ([]rawContainer, error) { return cs, nil },
		containerTimes: func(_ context.Context, id string) (int64, int64, error) {
			if id == gone {
				return 0, 0, errors.New("no such container")
			}
			return 1_800_000_000, 1_799_990_000, nil
		},
	}
	list, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, s := range list {
		for _, c := range s.Containers {
			n++
			want := [2]int64{1_800_000_000, 1_799_990_000}
			if c.id == gone {
				want = [2]int64{}
			}
			if got := [2]int64{c.Started, c.Finished}; got != want {
				t.Errorf("%s: started, finished = %v, want %v", c.Name, got, want)
			}
		}
	}
	if n != len(cs) {
		t.Fatalf("%d containers listed, want %d", n, len(cs))
	}
}

func TestUnixOrZero(t *testing.T) {
	if got := unixOrZero(time.Time{}); got != 0 {
		t.Errorf("zero time = %d, want 0", got)
	}
	if got := unixOrZero(time.Date(2026, 12, 11, 18, 49, 24, 98071537, time.UTC)); got != 1797014964 {
		t.Errorf("2026-12-11T18:49:24Z = %d", got)
	}
}

func TestRestartRunning(t *testing.T) {
	m, f := manager(t)
	if err := m.RestartRunning(context.Background(), "hello", "proxy"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"hello: ps --status running --quiet proxy", "hello: restart proxy"}; !slices.Equal(f.calls, want) {
		t.Errorf("running: %v", f.calls)
	}
	// A stopped service prints no container: left alone.
	var calls []string
	m.compose = func(_ context.Context, _ string, _ io.Writer, args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}
	if err := m.RestartRunning(context.Background(), "hello", "proxy"); err != nil || len(calls) != 1 {
		t.Errorf("stopped: %v %v", calls, err)
	}
}
