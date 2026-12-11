package webapp

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/storage"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// call runs a byonasd action for a request and writes its result, or its
// error with a status that fits: byonasd's own message reaches the user.
func (a *app) call(w http.ResponseWriter, r *http.Request, action string, args, result any) bool {
	err := a.daemon.Call(r.Context(), action, args, result)
	if err == nil {
		return true
	}
	var e *rpc.Error
	if !errors.As(err, &e) {
		a.log.Warn("byonasd unreachable", "action", action, "err", err)
		writeJSON(w, http.StatusServiceUnavailable, apiError{Error: "byonasd is not answering. Is the byonasd service running?"})
		return false
	}
	status := http.StatusInternalServerError
	switch e.Code {
	case rpc.CodeBadRequest:
		status = http.StatusBadRequest
	case rpc.CodeFailed:
		status = http.StatusConflict
	case rpc.CodeUnavailable:
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, apiError{Error: e.Message})
	return false
}

// readBody decodes a small JSON request body strictly; an empty body is {}.
func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if !sameOrigin(r) || !isJSON(r) {
		writeJSON(w, http.StatusForbidden, apiError{Error: "Cross-site or non-JSON request refused."})
		return false
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, apiError{Error: "Invalid request: " + err.Error()})
		return false
	}
	return true
}

func (a *app) pools(w http.ResponseWriter, r *http.Request) {
	var pools []zfs.Pool
	if a.call(w, r, "pools.list", nil, &pools) {
		writeJSON(w, http.StatusOK, pools)
	}
}

func (a *app) scrub(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Stop bool `json:"stop"`
	}
	if !readBody(w, r, &body) {
		return
	}
	if a.call(w, r, "pools.scrub", storage.ScrubArgs{Pool: r.PathValue("pool"), Stop: body.Stop}, nil) {
		w.WriteHeader(http.StatusNoContent)
	}
}
