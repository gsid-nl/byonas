package webapp

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
	"github.com/gsid-nl/byonas/internal/backup"
)

// Getting files back from a machine's backups: byonasd reads the snapshots
// on the NAS with byonas's own key, so this works while the machine is off.

func (a *app) backupSnapshots(w http.ResponseWriter, r *http.Request) {
	var snaps []backup.Snapshot
	if a.call(w, r, "backup.snapshots", backup.SnapshotsArgs{Name: r.PathValue("name")}, &snaps) {
		writeJSON(w, http.StatusOK, snaps)
	}
}

func (a *app) backupList(w http.ResponseWriter, r *http.Request) {
	args := backup.ListArgs{Name: r.PathValue("name"), Snapshot: r.PathValue("snapshot"), Path: r.URL.Query().Get("path")}
	var l backup.Listing
	if a.call(w, r, "backup.ls", args, &l) {
		writeJSON(w, http.StatusOK, l)
	}
}

// backupDownload sends a file of a backup, or a folder as a zip file, as
// restic reads it. A GET, so the browser downloads it itself, with its own
// progress; it only reads. A download that breaks off midway ends the
// connection without the end of the response, so the browser marks it
// failed instead of keeping half a file.
func (a *app) backupDownload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	args := backup.DumpArgs{Name: r.PathValue("name"), Snapshot: r.PathValue("snapshot"), Path: q.Get("path"), Zip: q.Get("zip") == "1"}
	var d backup.Download
	body, err := a.daemon.Stream(r.Context(), "backup.dump", args, &d)
	if !a.answer(w, "backup.dump", err) {
		return
	}
	defer body.Close()
	h := w.Header()
	h.Set("Content-Type", d.ContentType)
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": d.Filename}))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	n, err := io.Copy(idleResponse{w, http.NewResponseController(w)}, body)
	if err != nil {
		a.log.Warn("download broke off", "machine", args.Name, "path", args.Path, "sent", n, "err", err)
		panic(http.ErrAbortHandler)
	}
	a.log.Info("download", "machine", args.Name, "snapshot", args.Snapshot, "path", args.Path, "bytes", n)
}

// idleResponse gives every write two minutes instead of the server's
// WriteTimeout for the whole response: a large download may take hours.
type idleResponse struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func (i idleResponse) Write(p []byte) (int, error) {
	i.rc.SetWriteDeadline(time.Now().Add(2 * time.Minute))
	return i.w.Write(p)
}

// RestoreArgs is what the page asks to put back on a machine.
type RestoreArgs struct {
	Snapshot string `json:"snapshot"`
	Path     string `json:"path"`
	Target   string `json:"target"`
}

var windowsAbs = regexp.MustCompile(`^[A-Za-z]:\\`)

// checkTarget refuses a folder to restore into that is not one; the agent
// checks it against its own disk too, and refuses one that exists.
func checkTarget(t string) string {
	if t == "" || strings.TrimSpace(t) != t || len(t) > 4096 || strings.ContainsAny(t, "\x00\n\r") ||
		!(strings.HasPrefix(t, "/") || windowsAbs.MatchString(t)) || t == "/" {
		return "Restore into a new folder, given as a full path."
	}
	return ""
}

// startRestore hands a restore to the agent at its next check-in; the
// reason it cannot when one waits or runs already.
func (s *agentStore) startRestore(name string, r agentproto.Restore) string {
	s.mu.Lock()
	switch run := s.restores[name]; {
	case s.restoreReq[name] != nil:
		s.mu.Unlock()
		return "A restore waits for " + name + " already."
	case run != nil && run.End == nil:
		s.mu.Unlock()
		return "A restore runs on " + name + " already: wait until it is done."
	}
	s.restoreReq[name] = &r
	s.mu.Unlock()
	s.poke(name)
	return ""
}

// backupRestore puts a file or folder of a backup back on the machine, by
// its agent, in a new folder.
func (a *app) backupRestore(w http.ResponseWriter, r *http.Request) {
	var req RestoreArgs
	if !readBody(w, r, &req) {
		return
	}
	name := r.PathValue("name")
	info, ok := a.agents.info()[name]
	conflict := func(msg string) { writeJSON(w, http.StatusConflict, apiError{Error: msg}) }
	switch {
	case !ok:
		writeJSON(w, http.StatusBadRequest, apiError{Error: name + " has no byonas agent."})
		return
	case !slices.Contains(info.Features, agentproto.FeatureRestore):
		conflict("The agent on " + name + " is too old to restore: install the new one, or download the files instead.")
		return
	case info.Seen == nil || time.Since(*info.Seen) > 2*agentproto.MaxWait:
		conflict(name + " does not answer now: it is off, asleep or away from home. Download the files instead.")
		return
	}
	if err := backup.CheckSnapshotPath(req.Snapshot, req.Path); err != nil {
		a.answer(w, "backup.restore", err)
		return
	}
	if msg := checkTarget(req.Target); msg != "" {
		writeJSON(w, http.StatusBadRequest, apiError{Error: msg})
		return
	}
	id := make([]byte, 8)
	rand.Read(id)
	if msg := a.agents.startRestore(name, agentproto.Restore{ID: hex.EncodeToString(id), Snapshot: req.Snapshot, Path: req.Path, Target: req.Target}); msg != "" {
		conflict(msg)
		return
	}
	a.log.Info("restore asked", "machine", name, "snapshot", req.Snapshot, "path", req.Path, "target", req.Target)
	w.WriteHeader(http.StatusNoContent)
}
