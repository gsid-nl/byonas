package spotlight

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"time"

	"github.com/mattn/go-sqlite3"
)

// schema: a folder has its whole path, and the files and folders in it have
// only their name. fold is the name as searches compare it.
const schema = `
CREATE TABLE IF NOT EXISTS dir (
	id INTEGER PRIMARY KEY,
	path TEXT NOT NULL UNIQUE,
	ino INTEGER NOT NULL,
	changed INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS entry (
	dir INTEGER NOT NULL,
	name TEXT NOT NULL,
	fold TEXT NOT NULL,
	folder INTEGER NOT NULL,
	type TEXT NOT NULL,
	size INTEGER,
	modified INTEGER NOT NULL,
	created INTEGER NOT NULL,
	PRIMARY KEY (dir, name)
) WITHOUT ROWID;`

// version goes up when the tables change: an index with another one is made
// again.
const version = 1

// below is the condition that d.path is a folder or inside it: / comes right
// before 0.
const below = "(d.path = ?1 OR d.path >= ?1 || '/' AND d.path < ?1 || '0')"

// index is the list of files and folders, in an SQLite file. Searches read it
// while one writer changes it.
type index struct {
	write, read *sql.DB
}

func openIndex(file string) (*index, error) {
	open := func(opts string, conns int) (*sql.DB, error) {
		db, err := sql.Open("sqlite3", "file:"+url.PathEscape(file)+"?_busy_timeout=5000&_cache_size=-4000&"+opts)
		if err == nil {
			db.SetMaxOpenConns(conns)
		}
		return db, err
	}
	// Made here, so that only root can read it: it names files that not
	// everyone may see.
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	w, err := open("_journal_mode=WAL&_synchronous=NORMAL", 1)
	if err != nil {
		return nil, err
	}
	var v int
	if err = w.QueryRow("PRAGMA user_version").Scan(&v); err == nil && v != version {
		_, err = w.Exec("DROP TABLE IF EXISTS dir; DROP TABLE IF EXISTS entry;" + schema + fmt.Sprintf("PRAGMA user_version = %d", version))
	}
	if err != nil {
		w.Close()
		return nil, err
	}
	r, err := open("mode=ro&_query_only=true", 2)
	if err != nil {
		w.Close()
		return nil, err
	}
	return &index{write: w, read: r}, nil
}

func (x *index) close() {
	x.read.Close()
	x.write.Close()
}

// removeIndex deletes the file and what SQLite keeps next to it.
func removeIndex(file string) error {
	var errs []error
	for _, f := range []string{file, file + "-wal", file + "-shm"} {
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// damaged: the file is no good any more, so the index has to be made again.
func damaged(err error) bool {
	var e sqlite3.Error
	return errors.As(err, &e) && (e.Code == sqlite3.ErrCorrupt || e.Code == sqlite3.ErrNotADB)
}

// search returns the paths of at most limit files and folders inside scope.
func (x *index) search(ctx context.Context, scope, query string, limit int) ([]string, error) {
	cond, args, err := where(query)
	if err != nil {
		return nil, badQuery{err}
	}
	rows, err := x.read.QueryContext(ctx, "SELECT d.path || '/' || e.name FROM dir d JOIN entry e ON e.dir = d.id WHERE "+below+" AND "+cond+" LIMIT ?",
		append(append([]any{scope}, args...), limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := []string{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		found = append(found, p)
	}
	return found, rows.Err()
}

type badQuery struct{ error }

// writer changes the index. It saves once a second or every few thousand
// changes, so that searches find new files while a first run goes on.
type writer struct {
	ctx   context.Context
	conn  *sql.Conn
	stmts map[string]*sql.Stmt
	open  bool
	n     int
	since time.Time
	files int64 // how many entries there are
}

func (x *index) writer(ctx context.Context) (*writer, error) {
	c, err := x.write.Conn(ctx)
	if err != nil {
		return nil, err
	}
	w := &writer{ctx: ctx, conn: c, stmts: map[string]*sql.Stmt{}}
	if err := c.QueryRowContext(ctx, "SELECT count(*) FROM entry").Scan(&w.files); err != nil {
		c.Close()
		return nil, err
	}
	return w, nil
}

func (w *writer) close() {
	for _, s := range w.stmts {
		s.Close()
	}
	w.conn.Close()
}

func (w *writer) stmt(q string) (*sql.Stmt, error) {
	if s := w.stmts[q]; s != nil {
		return s, nil
	}
	s, err := w.conn.PrepareContext(w.ctx, q)
	if err == nil {
		w.stmts[q] = s
	}
	return s, err
}

// exec runs one change and returns how many rows it was about.
func (w *writer) exec(q string, args ...any) (int64, error) {
	if !w.open {
		if _, err := w.conn.ExecContext(w.ctx, "BEGIN IMMEDIATE"); err != nil {
			return 0, err
		}
		w.open, w.n, w.since = true, 0, time.Now()
	}
	s, err := w.stmt(q)
	if err != nil {
		return 0, err
	}
	r, err := s.ExecContext(w.ctx, args...)
	if err != nil {
		return 0, err
	}
	w.n++
	return r.RowsAffected()
}

// save commits the changes, unless the last time is short ago; now commits
// them in any case.
func (w *writer) save(now bool) error {
	if !w.open || !now && w.n < 5000 && time.Since(w.since) < time.Second {
		return nil
	}
	w.open = false
	_, err := w.conn.ExecContext(w.ctx, "COMMIT")
	return err
}

// folder is a row of dir.
type folder struct {
	id, ino, changed int64
}

// folder returns the row of a folder; its id is 0 when there is none.
func (w *writer) folder(path string) (f folder, err error) {
	s, err := w.stmt("SELECT id, ino, changed FROM dir WHERE path = ?")
	if err != nil {
		return f, err
	}
	err = s.QueryRowContext(w.ctx, path).Scan(&f.id, &f.ino, &f.changed)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return f, err
}

func (w *writer) setFolder(path string, ino, changed int64) error {
	_, err := w.exec("INSERT INTO dir (path, ino, changed) VALUES (?, ?, ?) ON CONFLICT (path) DO UPDATE SET ino = excluded.ino, changed = excluded.changed", path, ino, changed)
	return err
}

// entry is a row of entry, without its folder and its name.
type entry struct {
	folder            bool
	size              sql.NullInt64
	modified, created int64
}

// entries returns what the index has in a folder.
func (w *writer) entries(id int64) (map[string]entry, error) {
	s, err := w.stmt("SELECT name, folder, size, modified, created FROM entry WHERE dir = ?")
	if err != nil {
		return nil, err
	}
	rows, err := s.QueryContext(w.ctx, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := map[string]entry{}
	for rows.Next() {
		var name string
		var e entry
		if err := rows.Scan(&name, &e.folder, &e.size, &e.modified, &e.created); err != nil {
			return nil, err
		}
		list[name] = e
	}
	return list, rows.Err()
}

func (w *writer) setEntry(dir int64, name string, e entry) error {
	t := kind(name)
	if e.folder && !isPackage(name) {
		t = folderType
	}
	n, err := w.exec("UPDATE entry SET folder = ?, type = ?, size = ?, modified = ?, created = ? WHERE dir = ? AND name = ?", e.folder, t, e.size, e.modified, e.created, dir, name)
	if err != nil || n > 0 {
		return err
	}
	w.files++
	_, err = w.exec("INSERT INTO entry (dir, name, fold, folder, type, size, modified, created) VALUES (?, ?, ?, ?, ?, ?, ?, ?)", dir, name, fold(name), e.folder, t, e.size, e.modified, e.created)
	return err
}

func (w *writer) removeEntry(dir int64, name string) error {
	n, err := w.exec("DELETE FROM entry WHERE dir = ? AND name = ?", dir, name)
	w.files -= n
	return err
}

// removeTree forgets a folder with everything in it.
func (w *writer) removeTree(path string) error {
	n, err := w.exec("DELETE FROM entry WHERE dir IN (SELECT id FROM dir d WHERE "+below+")", path)
	if err != nil {
		return err
	}
	w.files -= n
	_, err = w.exec("DELETE FROM dir AS d WHERE "+below, path)
	return err
}

// known returns the folders in the index that are in no other one: the shares
// of the last time.
func (w *writer) known() ([]string, error) {
	s, err := w.stmt("SELECT path FROM dir ORDER BY path")
	if err != nil {
		return nil, err
	}
	rows, err := s.QueryContext(w.ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tops []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		if !insideAny(p, tops) {
			tops = append(tops, p)
		}
	}
	return tops, rows.Err()
}
