package offsite

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// pruneEvery is how often a run also removes the data of forgotten copies:
// that reads and rewrites part of the repository, so not every day.
const pruneEvery = 7 * 24 * time.Hour

// Run makes one copy: a snapshot of every chosen dataset, mounted over the
// dataset's own folder, so restic reads the snapshot under the folder's
// real name; then restic forget, and once a week prune.
//
// The mounts are only seen by this run: byonas-offsite.service has mounts
// of its own (PrivateMounts=yes), and Run refuses to mount anything when it
// shares the mounts of the rest of the machine.
func (m *Manager) Run(ctx context.Context) error {
	cfg, err := m.config()
	if err != nil || cfg == nil {
		return err
	}
	if !privateMounts() {
		return errors.New("the off-site copy runs as byonas-offsite.service, which has mounts of its own: start that")
	}
	st := m.state()
	run := &Run{Start: m.Now().UTC()}
	defer os.Remove(m.ProgressFile)
	err = m.copy(ctx, *cfg, &st, run)
	run.End = m.Now().UTC()
	if err != nil {
		run.OK = false
		if ctx.Err() != nil {
			run.Stopped = true
			run.Error = "stopped"
		} else if run.Error == "" {
			run.Error = err.Error()
		}
	}
	st.Last = run
	if run.OK {
		st.LastOK = run
	}
	data, _ := json.MarshalIndent(st, "", "  ")
	if werr := writeFile(m.StateFile, append(data, '\n'), 0o644); werr != nil && err == nil {
		err = werr
	}
	m.Log.Info("off-site copy done", "ok", run.OK, "error", run.Error, "added", run.DataAdded, "files", run.Files)
	return err
}

// privateMounts says whether this process has mounts of its own.
func privateMounts() bool {
	self, err1 := os.Readlink("/proc/self/ns/mnt")
	pid1, err2 := os.Readlink("/proc/1/ns/mnt")
	return err1 == nil && err2 == nil && self != pid1
}

func (m *Manager) progress(p Progress) {
	data, _ := json.Marshal(p)
	writeFile(m.ProgressFile, data, 0o644)
}

func (m *Manager) copy(ctx context.Context, cfg Config, st *State, run *Run) error {
	m.progress(Progress{Phase: "snapshot", Start: run.Start})
	all, err := m.datasets(ctx)
	if err != nil {
		return err
	}
	var chosen []Dataset
	var missing []string
	for _, name := range cfg.Datasets {
		i := slices.IndexFunc(all, func(d Dataset) bool { return d.Name == name })
		if i < 0 || !all[i].Mounted {
			missing = append(missing, name)
			continue
		}
		chosen = append(chosen, all[i])
	}
	if len(chosen) == 0 {
		return fmt.Errorf("none of the datasets is there and mounted: %s", strings.Join(cfg.Datasets, ", "))
	}
	sort.Slice(chosen, func(i, j int) bool { return chosen[i].Mountpoint < chosen[j].Mountpoint })

	// A snapshot left by a run that did not end well goes first.
	var snaps []string
	for _, d := range chosen {
		snaps = append(snaps, d.Name+"@"+SnapshotName)
	}
	old, _ := zfs.ListSnapshots(ctx, cfg.Datasets...)
	for _, s := range old {
		if s.Snapshot == SnapshotName {
			if err := zfs.Destroy(ctx, s.Name, false); err != nil {
				return fmt.Errorf("the snapshot %s of an earlier run: %w", s.Name, err)
			}
		}
	}
	if err := zfs.TakeSnapshots(ctx, snaps); err != nil {
		return err
	}
	var mounted []string
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		for _, mp := range slices.Backward(mounted) {
			if err := syscall.Unmount(mp, 0); err != nil {
				m.Log.Warn("off-site copy: unmount", "mountpoint", mp, "err", err)
			}
		}
		for _, s := range snaps {
			if err := zfs.Destroy(cleanup, s, false); err != nil {
				m.Log.Warn("off-site copy: snapshot left", "snapshot", s, "err", err)
			}
		}
	}()
	for _, d := range chosen {
		if err := syscall.Mount(d.Name+"@"+SnapshotName, d.Mountpoint, "zfs", syscall.MS_RDONLY, ""); err != nil {
			return fmt.Errorf("mount the snapshot of %s: %w", d.Name, err)
		}
		mounted = append(mounted, d.Mountpoint)
	}

	m.progress(Progress{Phase: "backup", Start: run.Start})
	if err := m.backup(ctx, cfg, chosen, run); err != nil {
		return err
	}
	if len(missing) > 0 {
		run.OK = false
		run.Error = "not there or not mounted, so not in this copy: " + strings.Join(missing, ", ")
	}

	host, _ := os.Hostname()
	args := append([]string{"forget", "--host", host, "--tag", Tag, "--group-by", "host,tags"}, Keep...)
	phase := "forget"
	if m.Now().Sub(st.LastPrune) >= pruneEvery {
		args, phase = append(args, "--prune"), "prune"
	}
	m.progress(Progress{Phase: phase, Start: run.Start})
	// A run broken off by a restart of the NAS leaves its lock behind, and
	// forget needs the repository to itself. unlock removes only stale
	// locks: ones nobody refreshed for half an hour, or of a process gone.
	var unlockErr bytes.Buffer
	unlock := m.restic(ctx, cfg.Target, m.password(), "unlock")
	unlock.Stderr = &unlockErr
	if err := unlock.Run(); err != nil && ctx.Err() == nil {
		m.Log.Warn("off-site copy: restic unlock", "err", resticError(unlockErr.String()))
	}
	var errOut bytes.Buffer
	cmd := m.restic(ctx, cfg.Target, m.password(), args...)
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// The copy is made; the old ones stay until the next run.
		m.Log.Warn("off-site copy: restic forget", "err", resticError(errOut.String()))
		return nil
	}
	if phase == "prune" {
		st.LastPrune, run.Pruned = m.Now().UTC(), true
	}
	return nil
}

// topPaths are the folders restic is given: a dataset mounted inside another
// chosen one comes along with that one.
func topPaths(chosen []Dataset) []string {
	var paths []string
	for _, d := range chosen {
		if !slices.ContainsFunc(paths, func(p string) bool { return p == "/" || strings.HasPrefix(d.Mountpoint+"/", p+"/") }) {
			paths = append(paths, d.Mountpoint)
		}
	}
	return paths
}

func (m *Manager) backup(ctx context.Context, cfg Config, chosen []Dataset, run *Run) error {
	host, _ := os.Hostname()
	paths := topPaths(chosen)
	args := []string{"backup", "--json", "--host", host, "--tag", Tag, "--exclude-caches"}
	for _, d := range chosen {
		args = append(args, "--exclude", d.Mountpoint+"/.zfs")
	}
	cmd := m.restic(ctx, cfg.Target, m.password(), append(append(args, "--"), paths...)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	if err := cmd.Start(); err != nil {
		return err
	}
	o := output{run: run, progress: func(p agentproto.Progress) {
		m.progress(Progress{Phase: "backup", Start: run.Start, Progress: &p})
	}}
	o.read(stdout)
	err = cmd.Wait()
	switch code := exitCode(err); {
	case err == nil:
		run.OK = true
	case code == exitIncomplete:
		// The copy is there, without the files restic could not read.
		run.OK = true
		run.Error = fmt.Sprintf("%d files could not be read", run.Unreadable)
	case ctx.Err() != nil:
		return ctx.Err()
	default:
		run.Error = resticError(errOut.String())
		return errors.New(run.Error)
	}
	return nil
}

// output follows restic backup --json: status lines are the progress, the
// summary says what the backup did, error lines are files it could not read.
type output struct {
	run      *Run
	progress func(agentproto.Progress)
	last     time.Time
}

func (o *output) line(b []byte) {
	var line struct {
		MessageType      string   `json:"message_type"`
		PercentDone      float64  `json:"percent_done"`
		FilesDone        int      `json:"files_done"`
		TotalFiles       int      `json:"total_files"`
		BytesDone        int64    `json:"bytes_done"`
		TotalBytes       int64    `json:"total_bytes"`
		SecondsElapsed   int      `json:"seconds_elapsed"`
		SecondsRemaining int      `json:"seconds_remaining"`
		ErrorCount       int      `json:"error_count"`
		CurrentFiles     []string `json:"current_files"`
		FilesNew         int      `json:"files_new"`
		FilesChanged     int      `json:"files_changed"`
		DataAdded        int64    `json:"data_added"`
		TotalFiles2      int      `json:"total_files_processed"`
		TotalBytes2      int64    `json:"total_bytes_processed"`
		SnapshotID       string   `json:"snapshot_id"`
	}
	if json.Unmarshal(b, &line) != nil {
		return
	}
	switch line.MessageType {
	case "status":
		// One write every two seconds is enough for the page.
		if o.progress != nil && time.Since(o.last) >= 2*time.Second {
			o.last = time.Now()
			o.progress(agentproto.Progress{Percent: line.PercentDone * 100, FilesDone: line.FilesDone, TotalFiles: line.TotalFiles,
				BytesDone: line.BytesDone, TotalBytes: line.TotalBytes, SecondsElapsed: line.SecondsElapsed,
				SecondsRemaining: line.SecondsRemaining, ErrorCount: line.ErrorCount, CurrentFiles: line.CurrentFiles})
		}
	case "summary":
		r := o.run
		r.FilesNew, r.FilesChanged, r.DataAdded, r.Snapshot = line.FilesNew, line.FilesChanged, line.DataAdded, line.SnapshotID
		r.Files, r.Bytes = line.TotalFiles2, line.TotalBytes2
	case "error":
		o.run.Unreadable++
	}
}

func (o *output) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		o.line(sc.Bytes())
	}
	io.Copy(io.Discard, r)
}
