package services

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// show is systemctl show for a few units, as systemd 257 writes it.
const show = `Result=success
Id=byonasd.service
Description=byonas daemon (the part that runs as root)
LoadState=loaded
ActiveState=active
SubState=running
UnitFileState=enabled
ActiveEnterTimestamp=@1796990922

Result=success
Id=nfs-server.service
Description=NFS server and services
LoadState=not-found
ActiveState=inactive
SubState=dead
UnitFileState=
ActiveEnterTimestamp=

Result=success
Id=ssh.service
Description=OpenBSD Secure Shell server
LoadState=loaded
ActiveState=active
SubState=running
UnitFileState=enabled
ActiveEnterTimestamp=@1796983815

Result=exit-code
Id=backup-photos.service
Description=Copy the photos off site
LoadState=loaded
ActiveState=failed
SubState=failed
UnitFileState=static
ActiveEnterTimestamp=@1796980000
`

type fake struct{ calls []string }

func (f *fake) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	switch {
	case name == "systemctl" && args[0] == "list-units":
		return []byte("backup-photos.service loaded failed failed Copy the photos off site\n"), nil
	case name == "systemctl" && args[0] == "show":
		return []byte(show), nil
	case name == "systemctl":
		return nil, nil
	case name == "journalctl":
		return []byte("2026-12-11T12:00:00+00:00 nas backup[1]: rsync: connection refused\n"), nil
	}
	return nil, errors.New("unexpected " + name)
}

func manager() (*Manager, *fake) {
	f := &fake{}
	return &Manager{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), run: f.run}, f
}

func TestList(t *testing.T) {
	m, f := manager()
	list, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range list {
		got = append(got, s.Unit+"="+s.Active+"/"+strings.Join(s.Actions, "+"))
	}
	// Not installed is not shown; byonas itself cannot be stopped from here,
	// ssh not at all; a failed unit can be started again.
	want := []string{"byonasd.service=active/", "ssh.service=active/start+restart", "backup-photos.service=failed/start+restart"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if list[0].Since != 1796990922 || list[0].Role == "" || list[2].Result != "exit-code" || list[2].Since != 0 {
		t.Errorf("details %+v", list)
	}
	if !strings.Contains(f.calls[1], "backup-photos.service") {
		t.Errorf("failed unit not asked: %s", f.calls[1])
	}
}

func TestDo(t *testing.T) {
	m, f := manager()
	ctx := context.Background()
	if err := m.Do(ctx, "backup-photos.service", "start"); err != nil {
		t.Error(err)
	}
	if err := m.Do(ctx, "docker.service", "restart"); err != nil {
		t.Error(err)
	}
	for _, c := range []struct{ unit, action string }{
		{"ssh.service", "stop"},
		{"byonasd.service", "restart"},
		{"getty@tty1.service", "stop"},    // not shown here
		{"docker.service", "kill"},        // not an action
		{"-H host.service", "restart"},    // not a unit name
		{"backup-photos.service", "stop"}, // failed units start and restart only
	} {
		var rpcErr *rpc.Error
		if err := m.Do(ctx, c.unit, c.action); !errors.As(err, &rpcErr) || rpcErr.Code != rpc.CodeBadRequest {
			t.Errorf("%s %s: %v, want a bad request", c.action, c.unit, err)
		}
	}
	var ran []string
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "systemctl list-units") {
			ran = append(ran, c)
		}
	}
	if !slices.Equal(ran, []string{"systemctl start backup-photos.service", "systemctl restart docker.service"}) {
		t.Errorf("ran %v", ran)
	}
	text, err := m.Logs(ctx, "backup-photos.service", 0)
	if err != nil || !strings.Contains(text, "connection refused") || !strings.Contains(f.calls[len(f.calls)-1], "-n 100") {
		t.Errorf("logs %q %v %v", text, err, f.calls)
	}
}
