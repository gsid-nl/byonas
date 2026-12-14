package webapp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
	"github.com/gsid-nl/byonas/internal/foldersync"
)

// Folder sync: the agent's side of it, with the machine's token, and the
// page's, with a session. byonasd does the file work; byonas-web names the
// machine from the token, so an agent reaches only its own syncs.

// agentName is the machine of the agent's token; false after answering.
func (a *app) agentName(w http.ResponseWriter, r *http.Request) (string, bool) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	name, ok := a.agents.byToken(token)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, apiError{Error: "This machine is not known to byonas (any more): pair it again."})
	}
	return name, ok
}

func (a *app) agentSyncList(w http.ResponseWriter, r *http.Request) {
	name, ok := a.agentName(w, r)
	var args foldersync.FolderArgs
	if !ok || !readBody(w, r, &args) {
		return
	}
	args.Machine = name
	var out map[string]foldersync.Entry
	if a.call(w, r, "foldersync.list", args, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) agentSyncHash(w http.ResponseWriter, r *http.Request) {
	name, ok := a.agentName(w, r)
	var args foldersync.HashArgs
	if !ok || !readBody(w, r, &args) {
		return
	}
	args.Machine = name
	var out map[string]string
	if a.call(w, r, "foldersync.hash", args, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) agentSyncMkdir(w http.ResponseWriter, r *http.Request) {
	name, ok := a.agentName(w, r)
	var args foldersync.PathArgs
	if !ok || !readBody(w, r, &args) {
		return
	}
	args.Machine = name
	var out foldersync.Entry
	if a.call(w, r, "foldersync.mkdir", args, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) agentSyncDelete(w http.ResponseWriter, r *http.Request) {
	name, ok := a.agentName(w, r)
	var args foldersync.DeleteArgs
	if !ok || !readBody(w, r, &args) {
		return
	}
	args.Machine = name
	if a.call(w, r, "foldersync.delete", args, nil) {
		w.WriteHeader(http.StatusNoContent)
	}
}

// agentSyncGet sends a file of a synced folder to the agent; its entry on
// the NAS in a header. A download that breaks off ends the connection
// without the end of the response.
func (a *app) agentSyncGet(w http.ResponseWriter, r *http.Request) {
	name, ok := a.agentName(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	args := foldersync.PathArgs{Machine: name, Sync: q.Get("sync"), Path: q.Get("path")}
	var e foldersync.Entry
	body, err := a.daemon.Stream(r.Context(), "foldersync.get", args, &e)
	if !a.answer(w, "foldersync.get", err) {
		return
	}
	defer body.Close()
	meta, _ := json.Marshal(e)
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Length", strconv.FormatInt(e.Size, 10))
	h.Set(agentproto.EntryHeader, string(meta))
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(idleResponse{w, http.NewResponseController(w)}, body); err != nil {
		panic(http.ErrAbortHandler)
	}
}

// idleRequest gives every read of a request body two minutes instead of
// the server's ReadTimeout for the whole request: an upload may be large.
type idleRequest struct {
	r  io.Reader
	rc *http.ResponseController
}

func (i idleRequest) Read(p []byte) (int, error) {
	i.rc.SetReadDeadline(time.Now().Add(2 * time.Minute))
	return i.r.Read(p)
}

// agentSyncPut takes a file the agent sends and has byonasd put it in
// place: the size, time and sha256 in the query, what the agent expects
// on the NAS in a header.
func (a *app) agentSyncPut(w http.ResponseWriter, r *http.Request) {
	name, ok := a.agentName(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	args := foldersync.PutArgs{Machine: name, Sync: q.Get("sync"), Path: q.Get("path"), SHA256: q.Get("sha256")}
	var err1, err2 error
	args.Size, err1 = strconv.ParseInt(q.Get("size"), 10, 64)
	args.MTime, err2 = strconv.ParseInt(q.Get("mtime"), 10, 64)
	if err1 != nil || err2 != nil {
		writeJSON(w, http.StatusBadRequest, apiError{Error: "An upload needs its size and time."})
		return
	}
	if x := r.Header.Get(agentproto.ExpectHeader); x != "" {
		var e foldersync.Entry
		if err := json.Unmarshal([]byte(x), &e); err != nil {
			writeJSON(w, http.StatusBadRequest, apiError{Error: "Invalid " + agentproto.ExpectHeader + "."})
			return
		}
		args.Expect = &e
	}
	body := idleRequest{r.Body, http.NewResponseController(w)}
	var out foldersync.Entry
	if a.answer(w, "foldersync.put", a.daemon.Upload(r.Context(), "foldersync.put", args, body, &out)) {
		writeJSON(w, http.StatusOK, out)
	}
}

// syncsFor are the synced folders of a machine, for its check-in; nil when
// byonasd does not answer (the agent then keeps what it had).
func (a *app) syncsFor(r *http.Request, name string) []agentproto.Sync {
	var list []foldersync.Sync
	if err := a.daemon.Call(r.Context(), "foldersync.syncs", foldersync.SyncsArgs{Machine: name}, &list); err != nil {
		return nil
	}
	out := []agentproto.Sync{}
	for _, x := range list {
		out = append(out, agentproto.Sync{ID: x.ID, Local: x.Local, Paused: x.Paused, Allow: x.Allow, Watched: x.Watched, Changed: x.Changed})
	}
	return out
}

func (a *app) folderSyncs(w http.ResponseWriter, r *http.Request) {
	var list []foldersync.Sync
	if a.call(w, r, "foldersync.syncs", foldersync.SyncsArgs{}, &list) {
		writeJSON(w, http.StatusOK, list)
	}
}

func (a *app) folderSyncAdd(w http.ResponseWriter, r *http.Request) {
	var args foldersync.Sync
	if !readBody(w, r, &args) {
		return
	}
	var out foldersync.Sync
	if a.call(w, r, "foldersync.add", foldersync.Sync{Machine: args.Machine, Local: args.Local, Folder: args.Folder}, &out) {
		a.agents.poke(out.Machine)
		writeJSON(w, http.StatusOK, out)
	}
}

func (a *app) folderSyncRemove(w http.ResponseWriter, r *http.Request) {
	if !readBody(w, r, &struct{}{}) {
		return
	}
	machine := a.syncMachine(r, r.PathValue("id"))
	if a.call(w, r, "foldersync.remove", foldersync.IDArgs{ID: r.PathValue("id")}, nil) {
		a.agents.poke(machine)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *app) folderSyncPause(w http.ResponseWriter, r *http.Request) {
	var args struct {
		Paused bool `json:"paused"`
	}
	if !readBody(w, r, &args) {
		return
	}
	machine := a.syncMachine(r, r.PathValue("id"))
	if a.call(w, r, "foldersync.pause", foldersync.PauseArgs{ID: r.PathValue("id"), Paused: args.Paused}, nil) {
		a.agents.poke(machine)
		w.WriteHeader(http.StatusNoContent)
	}
}

// folderSyncAllow lets a sync delete the many files its last round
// stopped for.
func (a *app) folderSyncAllow(w http.ResponseWriter, r *http.Request) {
	if !readBody(w, r, &struct{}{}) {
		return
	}
	machine := a.syncMachine(r, r.PathValue("id"))
	if a.call(w, r, "foldersync.allow", foldersync.IDArgs{ID: r.PathValue("id")}, nil) {
		a.agents.poke(machine)
		w.WriteHeader(http.StatusNoContent)
	}
}

// watchSyncs wakes the agent of a synced folder that changed on the NAS,
// so its round starts within seconds; until ctx ends.
func (a *app) watchSyncs(ctx context.Context) {
	for ctx.Err() == nil {
		body, err := a.daemon.Stream(ctx, "foldersync.watch", nil, nil)
		if err == nil {
			sc := bufio.NewScanner(body)
			for sc.Scan() {
				var c foldersync.Change
				if json.Unmarshal(sc.Bytes(), &c) == nil && c.Machine != "" {
					a.agents.poke(c.Machine)
				}
			}
			body.Close()
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

// syncMachine is the machine of a sync, to wake its agent after a change.
func (a *app) syncMachine(r *http.Request, id string) string {
	var list []foldersync.Sync
	a.daemon.Call(r.Context(), "foldersync.syncs", foldersync.SyncsArgs{}, &list)
	for _, x := range list {
		if x.ID == id {
			return x.Machine
		}
	}
	return ""
}
