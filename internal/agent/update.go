package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
)

// The agent updates itself: when byonas serves a newer agent, the agent
// fetches it from byonas over the pinned connection, checks its size and
// sha256 against the check-in's answer, checks that it runs and is that
// version, and puts it in its own place. Run then ends with ErrRestart. On
// Linux and macOS the program starts the new version in the same process,
// so the service manager notices nothing; on Windows the service ends with
// an error and the service manager starts it again. It waits while a
// backup or restore runs.

// ErrRestart: Run ended because the new version of the agent is in place.
var ErrRestart = errors.New("restart into the new version of the agent")

// updateRetry: an update that failed is tried again after this long.
const updateRetry = time.Hour

// canUpdate says whether the agent can update to u now, with a.mu held.
func (a *Agent) canUpdate(u *agentproto.Update) bool {
	if u == nil || a.running != nil || (a.restore != nil && a.restore.End == nil) {
		return false
	}
	return a.updateFailed != u.Version || a.now().Sub(a.updateFailedAt) >= updateRetry
}

// update puts the agent of u in the place of this program.
func (a *Agent) update(ctx context.Context, u agentproto.Update) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	return a.replace(ctx, u, exe)
}

// replace puts the agent of u in the place of the program exe.
func (a *Agent) replace(ctx context.Context, u agentproto.Update, exe string) error {
	a.mu.Lock()
	url, fp := a.cfg.URL, a.cfg.Fingerprint
	a.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+agentproto.AgentPath+u.File, nil)
	if err != nil {
		return err
	}
	c := client(fp)
	c.Timeout = 0
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("byonas answers %s for %s", resp.Status, u.File)
	}

	// Next to the program, so the rename stays on one file system.
	f, err := os.CreateTemp(filepath.Dir(exe), ".byonas-agent-new-*"+filepath.Ext(exe))
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // after the rename there is nothing to remove
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, u.Size+1))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n != u.Size {
		return fmt.Errorf("got %d bytes of %s, byonas said %d", n, u.File, u.Size)
	}
	if sum := hex.EncodeToString(h.Sum(nil)); sum != u.SHA256 {
		return fmt.Errorf("%s has sha256 %s, byonas said %s", u.File, sum, u.SHA256)
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	if err := checkRuns(ctx, tmp, u.Version); err != nil {
		return err
	}
	// The version before stays next to it, to go back by hand.
	os.Remove(exe + ".old")
	if runtime.GOOS == "windows" {
		// Windows does not replace a running program, but renames it;
		// to another name when the .old before runs still (byonas-agent
		// tray, started by hand). The service removes those at start.
		old := exe + ".old"
		if _, err := os.Stat(old); err == nil {
			old = fmt.Sprintf("%s.%d.old", exe, a.now().Unix())
		}
		if err := os.Rename(exe, old); err != nil {
			return err
		}
		if err := os.Rename(tmp, exe); err != nil {
			os.Rename(old, exe)
			return err
		}
		return nil
	}
	if err := os.Link(exe, exe+".old"); err != nil {
		a.Log.Warn("cannot keep the old agent", "err", err)
	}
	return os.Rename(tmp, exe)
}

// checkRuns runs the new program's version command: it must start on this
// machine and be the version byonas offered.
func checkRuns(ctx context.Context, file, want string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, file, "version").Output()
	if err != nil {
		return fmt.Errorf("the new agent does not run here: %w", err)
	}
	if got := strings.TrimSpace(string(out)); got != want {
		return fmt.Errorf("the new agent says it is %q, byonas offered %q", got, want)
	}
	return nil
}

// stopSyncs stops every synced folder's loop and waits for them, for a
// clean end before the restart.
func (a *Agent) stopSyncs() {
	a.mu.Lock()
	var done []chan struct{}
	for id, r := range a.syncs {
		r.cancel()
		done = append(done, r.done)
		delete(a.syncs, id)
	}
	a.mu.Unlock()
	t := time.NewTimer(30 * time.Second)
	defer t.Stop()
	for _, d := range done {
		select {
		case <-d:
		case <-t.C:
			return
		}
	}
}
