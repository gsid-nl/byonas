package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/gsid-nl/byonas/internal/agentproto"
)

var snapshotID = regexp.MustCompile(`^[0-9a-f]{8,64}$`)

// checkRestore refuses a restore the agent will not run: it only ever
// restores into a new folder, so nothing on the machine is overwritten.
func checkRestore(r agentproto.Restore) error {
	switch {
	case r.ID == "":
		return errors.New("a restore without an id")
	case !snapshotID.MatchString(r.Snapshot):
		return fmt.Errorf("not a snapshot: %q", r.Snapshot)
	case !strings.HasPrefix(r.Path, "/") || path.Clean(r.Path) != r.Path || strings.ContainsAny(r.Path, "\x00\n\r"):
		return fmt.Errorf("not a path in a backup: %q", r.Path)
	case !filepath.IsAbs(r.Target) || filepath.Clean(r.Target) != r.Target || filepath.Dir(r.Target) == r.Target ||
		strings.ContainsAny(r.Target, "\x00\n\r"):
		return fmt.Errorf("not a folder to restore into: %q", r.Target)
	}
	if _, err := os.Lstat(r.Target); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s already exists: restore into a new folder, so nothing that is there is overwritten", r.Target)
	}
	return nil
}

// restoreArgs is restic's command line for r: the folder that holds Path,
// with only Path in it, so Target gets Path's last element; all of the
// snapshot for /.
func restoreArgs(r agentproto.Restore) []string {
	args := []string{"restore", "--json", "--target", r.Target}
	if r.Path == "/" {
		return append(args, r.Snapshot)
	}
	dir, base := path.Split(r.Path)
	src := r.Snapshot
	if dir != "/" {
		src += ":" + strings.TrimSuffix(dir, "/")
	}
	return append(args, "--include", "/"+globEscape(base), src)
}

// globEscape keeps restic from reading a name with * ? [ or \ as a pattern.
func globEscape(name string) string {
	var b strings.Builder
	for _, c := range name {
		if strings.ContainsRune(`*?[\`, c) {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// restoreOutput follows restic restore --json: status lines while it runs,
// a summary at the end.
type restoreOutput struct {
	files    int
	bytes    int64
	progress func(agentproto.Progress)
}

func (o *restoreOutput) line(b []byte) {
	var l struct {
		MessageType      string  `json:"message_type"`
		SecondsElapsed   int     `json:"seconds_elapsed"`
		SecondsRemaining int     `json:"seconds_remaining"`
		PercentDone      float64 `json:"percent_done"`
		TotalFiles       int     `json:"total_files"`
		FilesRestored    int     `json:"files_restored"`
		TotalBytes       int64   `json:"total_bytes"`
		BytesRestored    int64   `json:"bytes_restored"`
	}
	if json.Unmarshal(b, &l) != nil {
		return
	}
	switch l.MessageType {
	case "status":
		if o.progress != nil {
			o.progress(agentproto.Progress{Percent: l.PercentDone * 100, FilesDone: l.FilesRestored, TotalFiles: l.TotalFiles,
				BytesDone: l.BytesRestored, TotalBytes: l.TotalBytes, SecondsElapsed: l.SecondsElapsed, SecondsRemaining: l.SecondsRemaining})
		}
	case "summary":
		// files_restored counts folders too; total_files is the files.
		o.files, o.bytes = l.TotalFiles, l.BytesRestored
	}
}

// Restore puts files back as byonas asks, and keeps how it went for the
// next check-ins.
func (a *Agent) Restore(ctx context.Context, r agentproto.Restore) {
	a.mu.Lock()
	run := &agentproto.RestoreRun{Restore: r, Start: a.now(), Progress: &agentproto.Progress{}}
	a.restore = run
	a.mu.Unlock()
	a.wakeUp()

	err := checkRestore(r)
	var o restoreOutput
	if err == nil {
		a.Log.Info("restore started", "snapshot", r.Snapshot, "path", r.Path, "target", r.Target)
		o.progress = func(p agentproto.Progress) {
			a.mu.Lock()
			run.Progress = &p
			a.mu.Unlock()
		}
		err = a.runRestore(ctx, r, &o)
		if err == nil {
			if oerr := ownLikeParent(r.Target); oerr != nil {
				a.Log.Warn("cannot give the restored folder its parent's owner", "target", r.Target, "err", oerr)
			}
		}
	}
	end := a.now()
	a.mu.Lock()
	run.End, run.Progress = &end, nil
	run.OK, run.Files, run.Bytes = err == nil, o.files, o.bytes
	if err != nil {
		run.Error = err.Error()
	}
	a.mu.Unlock()
	a.Log.Info("restore done", "ok", run.OK, "error", run.Error, "target", r.Target, "files", run.Files, "bytes", run.Bytes)
	a.wakeUp()
}

func (a *Agent) runRestore(ctx context.Context, r agentproto.Restore, o *restoreOutput) error {
	a.mu.Lock()
	cfg := *a.cfg
	a.mu.Unlock()
	cmd := exec.CommandContext(ctx, a.Restic, restoreArgs(r)...)
	cmd.Env = append(os.Environ(),
		"RESTIC_REPOSITORY="+cfg.Repository.URL(),
		"RESTIC_PASSWORD="+cfg.Repository.RepoPassword,
		"RESTIC_CACHE_DIR="+a.Dirs.Cache,
		"RESTIC_PROGRESS_FPS=1",
	)
	if cfg.Repository.Certificate != "" {
		cmd.Env = append(cmd.Env, "RESTIC_CACERT="+a.Dirs.cert())
	}
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	stdout, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		return err
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		o.line(sc.Bytes())
	}
	io.Copy(io.Discard, stdout)
	if err := cmd.Wait(); err != nil {
		return errors.New(lastLine(errOut.String(), err))
	}
	return nil
}
