package webapp

import (
	"mime"
	"net/http"

	"github.com/gsid-nl/byonas/internal/offsite"
)

// offsite is the off-site copy of the NAS.
func (a *app) offsite(w http.ResponseWriter, r *http.Request) {
	var st offsite.Status
	if a.call(w, r, "offsite.status", nil, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

// offsiteKey makes the NAS's SSH key, if there is none, and returns it.
func (a *app) offsiteKey(w http.ResponseWriter, r *http.Request) {
	var key struct {
		PublicKey string `json:"public_key"`
	}
	if a.call(w, r, "offsite.key", nil, &key) {
		writeJSON(w, http.StatusOK, key)
	}
}

// offsiteRecovery is the recovery sheet, as a file to keep.
func (a *app) offsiteRecovery(w http.ResponseWriter, r *http.Request) {
	var rec offsite.Recovery
	if !a.call(w, r, "offsite.recovery", nil, &rec) {
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": rec.Filename}))
	w.Header().Set("Cache-Control", "no-store")
	w.Write([]byte(rec.Text))
}
