package spotlight

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Samba speaks to the index as if it is Elasticsearch, of which it uses one
// request: POST /_all/_search with a page (from, size), the folder to search
// in and the query. From the answer it reads the number of hits and the path
// of each. It then looks at every file as the account that searches, and
// leaves out what that account cannot read.

// request is the part of Samba's request that matters (mdssvc_es.c).
type request struct {
	From  int `json:"from"`
	Size  int `json:"size"`
	Query struct {
		Bool struct {
			Filter []struct {
				Prefix map[string]string `json:"prefix"`
			} `json:"filter"`
			Must []struct {
				QueryString struct {
					Query string `json:"query"`
				} `json:"query_string"`
			} `json:"must"`
		} `json:"bool"`
	} `json:"query"`
}

type hit struct {
	Source struct {
		Path struct {
			Real string `json:"real"`
		} `json:"path"`
	} `json:"_source"`
}

type answer struct {
	Hits struct {
		Total struct {
			Value int `json:"value"`
		} `json:"total"`
		Hits []hit `json:"hits"`
	} `json:"hits"`
}

// MaxResults is how many files one search finds at most. Samba asks for them
// 50 at a time, so the rest of a search is kept for a while.
const MaxResults = 5000

const keepResults = time.Minute

type result struct {
	scope, query string
	paths        []string
	at           time.Time
}

// server answers Samba's searches.
type server struct {
	search func(ctx context.Context, scope, query string) ([]string, error)
	fail   func(error)

	mu     sync.Mutex
	recent []result
}

type allowedKey struct{}

func (s *server) http(allowed func(net.Conn) bool) *http.Server {
	return &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, allowedKey{}, allowed(c))
		},
	}
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The names of everyone's files: for Samba only, not for any account or
	// app on this machine that can open a port on it.
	if ok, _ := r.Context().Value(allowedKey{}).(bool); !ok {
		http.Error(w, "only Samba may search", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/_search") {
		http.NotFound(w, r)
		return
	}
	var req request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	b := req.Query.Bool
	if len(b.Filter) != 1 || len(b.Must) != 1 || req.From < 0 || req.Size < 0 {
		http.Error(w, "not a search as Samba sends it", http.StatusBadRequest)
		return
	}
	paths, err := s.find(r.Context(), req.From > 0, strings.TrimSuffix(b.Filter[0].Prefix["path.real"], "/"), b.Must[0].QueryString.Query)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.As(err, &badQuery{}) {
			code = http.StatusBadRequest
		}
		s.fail(err)
		http.Error(w, err.Error(), code)
		return
	}
	var a answer
	a.Hits.Total.Value = len(paths)
	from := min(req.From, len(paths))
	to := min(from+min(req.Size, MaxResults), len(paths))
	a.Hits.Hits = make([]hit, to-from)
	for i, p := range paths[from:to] {
		a.Hits.Hits[i].Source.Path.Real = p
	}
	body, err := json.Marshal(a)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Write(body)
}

// find searches. more: the next page of a search, which has to come from the
// same list as its first.
func (s *server) find(ctx context.Context, more bool, scope, query string) ([]string, error) {
	s.mu.Lock()
	for i, r := range s.recent {
		if more && r.scope == scope && r.query == query && time.Since(r.at) < keepResults {
			s.recent[i].at = time.Now()
			s.mu.Unlock()
			return r.paths, nil
		}
	}
	s.mu.Unlock()
	paths, err := s.search(ctx, scope, query)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := []result{{scope, query, paths, time.Now()}}
	for _, r := range s.recent {
		if len(kept) < 8 && time.Since(r.at) < keepResults && (r.scope != scope || r.query != query) {
			kept = append(kept, r)
		}
	}
	s.recent = kept
	return paths, nil
}

// fromSamba: the other end of the connection is Samba's search process. That
// runs as root and takes on the account that searches for a moment, so the
// owner of the connection does not tell; the process that has it does.
func fromSamba(c net.Conn) bool {
	them, ok := c.RemoteAddr().(*net.TCPAddr)
	us, ok2 := c.LocalAddr().(*net.TCPAddr)
	if !ok || !ok2 {
		return false
	}
	inode := socketOf("/proc/net/tcp", them.Port, us.Port)
	if inode == "" {
		return false
	}
	procs, _ := filepath.Glob("/proc/[0-9]*")
	for _, p := range procs {
		if comm, err := os.ReadFile(p + "/comm"); err != nil || strings.TrimSpace(string(comm)) != "rpcd_mdssvc" || !startedByRoot(p) {
			continue
		}
		fds, _ := os.ReadDir(p + "/fd")
		for _, fd := range fds {
			if l, err := os.Readlink(p + "/fd/" + fd.Name()); err == nil && l == "socket:["+inode+"]" {
				return true
			}
		}
	}
	return false
}

// socketOf returns the inode of the TCP connection from one local port to
// another.
func socketOf(file string, from, to int) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	local, remote := fmt.Sprintf(":%04X", from), fmt.Sprintf(":%04X", to)
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if l := strings.Fields(sc.Text()); len(l) > 9 && strings.HasSuffix(l[1], local) && strings.HasSuffix(l[2], remote) {
			return l[9]
		}
	}
	return ""
}

// startedByRoot: the real user of the process is root. Samba changes only the
// effective one.
func startedByRoot(proc string) bool {
	b, _ := os.ReadFile(proc + "/status")
	for l := range strings.SplitSeq(string(b), "\n") {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "Uid:" {
			return f[1] == "0"
		}
	}
	return false
}
