package foldersync

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"strings"
	"time"
)

// A round on the machine: the agent lists both sides, plans, and carries
// out the plan. Every step checks first that its side still has what the
// plan saw; a file that changed meanwhile is left for the next round.

// ErrChanged: the NAS no longer has what the round planned with.
var ErrChanged = errors.New("changed on the NAS meanwhile")

// ErrOffline: the NAS cannot be reached; the round stops, as every
// further step would fail too.
var ErrOffline = errors.New("the NAS cannot be reached")

// ErrTooManyDeletes: the round would delete more than byonas lets it
// without asking (TooManyDeletes).
var ErrTooManyDeletes = errors.New("too many deletes")

// Remote is the folder on the NAS, as byonas-web serves it to the agent.
type Remote interface {
	List(ctx context.Context) (map[string]Entry, error)
	Hash(ctx context.Context, paths []string) (map[string]string, error)
	Get(ctx context.Context, p string) (Entry, io.ReadCloser, error)
	// Put sends a file; expect is what the NAS should have now (nil:
	// nothing).
	Put(ctx context.Context, p string, e Entry, sha string, expect *Entry, body io.Reader) (Entry, error)
	Mkdir(ctx context.Context, p string) (Entry, error)
	Delete(ctx context.Context, p string, expect Entry) error
}

// Round is one round of one synced folder.
type Round struct {
	Local   string // the folder on the machine
	Remote  Remote
	Archive map[string]Pair // read, and updated as the round goes
	Host    string          // this machine, for the names of conflicts
	// AllowDeletes: byonas was asked and said yes to a large delete.
	AllowDeletes bool
	Log          *slog.Logger
	Now          func() time.Time
}

// Result is what a round did.
type Result struct {
	Uploaded     int `json:"uploaded"`
	Downloaded   int `json:"downloaded"`
	DeletedHere  int `json:"deleted_here"`
	DeletedThere int `json:"deleted_there"`
	Conflicts    int `json:"conflicts"`
	// Skipped changed while the round ran, or failed: the next round
	// takes them again.
	Skipped int      `json:"skipped"`
	Errors  []string `json:"errors,omitempty"`
	// Deletes is the size of a delete the round stopped for.
	Deletes int `json:"deletes,omitempty"`
}

const maxErrors = 20

func (res *Result) fail(p string, err error) {
	res.Skipped++
	if !errors.Is(err, ErrChanged) && len(res.Errors) < maxErrors {
		res.Errors = append(res.Errors, p+": "+err.Error())
	}
}

// Run runs the round.
func (rd *Round) Run(ctx context.Context) (Result, error) {
	var res Result
	if rd.Now == nil {
		rd.Now = time.Now
	}
	if rd.Archive == nil {
		rd.Archive = map[string]Pair{}
	}
	// A folder that is missing is not a folder emptied: nothing runs.
	if fi, err := os.Stat(rd.Local); err != nil || !fi.IsDir() {
		return res, fmt.Errorf("the folder %s is not there", rd.Local)
	}
	lr, err := os.OpenRoot(rd.Local)
	if err != nil {
		return res, err
	}
	defer lr.Close()
	local, err := walk(lr, rd.Now().Add(-24*time.Hour))
	if err != nil {
		return res, fmt.Errorf("reading %s: %w", rd.Local, err)
	}
	remote, err := rd.Remote.List(ctx)
	if err != nil {
		return res, fmt.Errorf("listing the folder on the NAS: %w", err)
	}
	acts := Plan(local, remote, rd.Archive)
	if acts, err = rd.compare(ctx, lr, acts); err != nil {
		return res, err
	}
	if n := Deletes(acts, local, remote); !rd.AllowDeletes && TooManyDeletes(n, len(rd.Archive)) {
		res.Deletes = n
		return res, ErrTooManyDeletes
	}
	for _, a := range acts {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if err := rd.do(ctx, lr, a, &res); errors.Is(err, ErrOffline) {
			return res, err
		}
	}
	return res, nil
}

// compare settles the Compare actions with the hashes of both sides.
func (rd *Round) compare(ctx context.Context, lr *os.Root, acts []Action) ([]Action, error) {
	var paths []string
	for _, a := range acts {
		if a.Op == Compare {
			paths = append(paths, a.Path)
		}
	}
	remote := map[string]string{}
	for i := 0; i < len(paths); i += 1000 {
		h, err := rd.Remote.Hash(ctx, paths[i:min(i+1000, len(paths))])
		if err != nil {
			return nil, fmt.Errorf("hashing on the NAS: %w", err)
		}
		for p, s := range h {
			remote[p] = s
		}
	}
	for i, a := range acts {
		if a.Op != Compare {
			continue
		}
		l, r := *a.Local, *a.Remote
		l.Hash, _ = hashFile(lr, a.Path)
		r.Hash = remote[a.Path]
		if l.Hash == "" || r.Hash == "" {
			acts[i].Op = Conflict // could not tell: keep both
		} else {
			acts[i].Op = same(&l, &r)
		}
		acts[i].Local, acts[i].Remote = &l, &r
	}
	return acts, nil
}

func hashFile(r *os.Root, p string) (string, error) {
	f, err := r.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// forget drops a path and everything under it from the archive.
func (rd *Round) forget(p string) {
	delete(rd.Archive, p)
	for q := range rd.Archive {
		if strings.HasPrefix(q, p+"/") {
			delete(rd.Archive, q)
		}
	}
}

func (rd *Round) do(ctx context.Context, lr *os.Root, a Action, res *Result) error {
	var err error
	switch a.Op {
	case Record:
		rd.Archive[a.Path] = Pair{Local: *a.Local, Remote: *a.Remote}
	case Forget:
		rd.forget(a.Path)
	case Upload:
		err = rd.upload(ctx, lr, a)
		if err == nil {
			res.Uploaded++
		}
	case Download:
		err = rd.download(ctx, lr, a.Path, *a.Remote, a.Local)
		if err == nil {
			res.Downloaded++
		}
	case DeleteRemote:
		if err = rd.Remote.Delete(ctx, a.Path, *a.Remote); err == nil {
			rd.forget(a.Path)
			res.DeletedThere++
		}
	case DeleteLocal:
		if err = rd.trashLocal(lr, a.Path, a.Local); err == nil {
			rd.forget(a.Path)
			res.DeletedHere++
		}
	case Conflict:
		// The machine's version steps aside under a name of its own,
		// which the next round uploads; the NAS's takes the name.
		name := ConflictName(a.Path, rd.Host, rd.Now())
		if cur, _ := current(lr, a.Path); !matches(cur, a.Local) {
			err = ErrChanged
		} else if err = lr.Rename(a.Path, name); err == nil {
			rd.forget(a.Path)
			res.Conflicts++
			err = rd.download(ctx, lr, a.Path, *a.Remote, nil)
		}
	}
	if err != nil {
		res.fail(a.Path, err)
		if rd.Log != nil && !errors.Is(err, ErrChanged) {
			rd.Log.Warn("folder sync", "folder", rd.Local, "path", a.Path, "op", a.Op.String(), "err", err)
		}
	}
	return err
}

// upload sends a file or makes a folder on the NAS.
func (rd *Round) upload(ctx context.Context, lr *os.Root, a Action) error {
	if a.Local.Kind == Dir {
		e, err := rd.Remote.Mkdir(ctx, a.Path)
		if err == nil {
			rd.Archive[a.Path] = Pair{Local: *a.Local, Remote: e}
		}
		return err
	}
	sha, err := hashFile(lr, a.Path)
	if err != nil {
		return err
	}
	f, err := lr.Open(a.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return err
	} else if e, _ := entryOf(fi); !matches(&e, a.Local) {
		return ErrChanged // changed since the scan: next round
	}
	e, err := rd.Remote.Put(ctx, a.Path, *a.Local, sha, a.Remote, f)
	if err != nil {
		return err
	}
	// Written while it was sent: the next round sends it again.
	if cur, _ := current(lr, a.Path); !matches(cur, a.Local) {
		return ErrChanged
	}
	l := *a.Local
	l.Hash = sha
	rd.Archive[a.Path] = Pair{Local: l, Remote: e}
	return nil
}

// download brings a file or folder from the NAS (remote: as the round saw
// it there), when the machine still has what the round saw (expect; nil:
// nothing).
func (rd *Round) download(ctx context.Context, lr *os.Root, p string, remote Entry, expect *Entry) error {
	if remote.Kind == Dir {
		if cur, _ := current(lr, p); cur != nil && cur.Kind != Dir {
			return ErrChanged
		}
		if err := lr.Mkdir(p, 0o775); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		owner(lr, p)
		rd.Archive[p] = Pair{Local: Entry{Kind: Dir}, Remote: remote}
		return nil
	}
	e, body, err := rd.Remote.Get(ctx, p)
	if err != nil {
		return err
	}
	defer body.Close()
	if !matches(&e, &remote) {
		return ErrChanged // changed on the NAS since the listing
	}
	var rnd [8]byte
	rand.Read(rnd[:])
	tmp := path.Join(path.Dir(p), tmpPrefix+hex.EncodeToString(rnd[:]))
	f, err := lr.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o664)
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			f.Close()
			lr.Remove(tmp)
		}
	}()
	n, err := io.Copy(f, body)
	if err != nil {
		return err
	}
	if n != e.Size {
		return ErrChanged // the NAS's file changed while it came
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	owner(lr, tmp)
	t := time.Unix(0, e.MTime)
	if err := lr.Chtimes(tmp, t, t); err != nil {
		return err
	}
	if cur, err := current(lr, p); err != nil {
		return err
	} else if !matches(cur, expect) {
		return ErrChanged
	}
	if err := lr.Rename(tmp, p); err != nil {
		return err
	}
	done = true
	cur, err := current(lr, p)
	if err != nil || cur == nil {
		return fmt.Errorf("after writing: %v", err)
	}
	rd.Archive[p] = Pair{Local: *cur, Remote: e}
	return nil
}

// trashLocal moves a file or folder on the machine to the trash in the
// synced folder, when it is still what the round saw.
func (rd *Round) trashLocal(lr *os.Root, p string, expect *Entry) error {
	cur, err := current(lr, p)
	if err != nil {
		return err
	}
	if cur == nil {
		return nil
	}
	if !matches(cur, expect) {
		return ErrChanged
	}
	now := rd.Now()
	dest := path.Join(TrashDir, now.Format("2006-01-02"), p)
	if _, err := lr.Lstat(dest); err == nil {
		dest += " (deleted " + now.Format("150405.000") + ")"
	}
	if err := lr.MkdirAll(path.Dir(dest), 0o775); err != nil {
		return err
	}
	return lr.Rename(p, dest)
}
