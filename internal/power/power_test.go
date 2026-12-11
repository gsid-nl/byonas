package power

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// fakeLogind answers busctl with what the drop-in sets, unless override
// says another file wins.
func fakeLogind(t *testing.T, override string) (*Manager, *[]string) {
	t.Helper()
	m := &Manager{DropIn: filepath.Join(t.TempDir(), "logind.conf.d", "90-byonas-power.conf"), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	var calls []string
	m.run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if name != "busctl" {
			return nil, nil
		}
		v := override
		if v == "" {
			if v, _ = readSet(m.DropIn); v == "" {
				v = "poweroff"
			}
		}
		return []byte(`s "` + v + `"` + "\n"), nil
	}
	return m, &calls
}

func TestSet(t *testing.T) {
	m, calls := fakeLogind(t, "")
	st, err := m.Status(context.Background())
	if err != nil || st != (Status{Action: "poweroff"}) {
		t.Fatalf("before: %+v, %v", st, err)
	}
	if err := m.Set(context.Background(), SetArgs{Action: "reboot"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(m.DropIn)
	if err != nil || !strings.Contains(string(b), "[Login]\nHandlePowerKey=reboot\n") {
		t.Fatalf("drop-in: %q, %v", b, err)
	}
	if fi, _ := os.Stat(m.DropIn); fi.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	if !strings.Contains(strings.Join(*calls, "\n"), "systemctl reload systemd-logind") {
		t.Errorf("logind not reloaded: %q", *calls)
	}
	if st, _ := m.Status(context.Background()); st != (Status{Action: "reboot", Set: "reboot"}) {
		t.Errorf("after: %+v", st)
	}
}

func TestSetRefused(t *testing.T) {
	m, _ := fakeLogind(t, "")
	var rpcErr *rpc.Error
	if err := m.Set(context.Background(), SetArgs{Action: "factory-reset"}); !errors.As(err, &rpcErr) || rpcErr.Code != rpc.CodeBadRequest {
		t.Errorf("factory-reset: %v", err)
	}
	if _, err := os.Stat(m.DropIn); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("drop-in written for a refused action: %v", err)
	}

	m, _ = fakeLogind(t, "suspend")
	if err := m.Set(context.Background(), SetArgs{Action: "ignore"}); err == nil || !strings.Contains(err.Error(), "still says suspend") {
		t.Errorf("overridden: %v", err)
	}
}
