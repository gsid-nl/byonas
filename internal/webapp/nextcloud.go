package webapp

import (
	"net/http"

	"github.com/gsid-nl/byonas/internal/nextcloud"
)

// nextcloud is how Nextcloud is set up, if it is.
func (a *app) nextcloud(w http.ResponseWriter, r *http.Request) {
	var st nextcloud.Status
	if a.call(w, r, "nextcloud.status", nil, &st) {
		writeJSON(w, http.StatusOK, st)
	}
}

// nextcloudFolders are the NAS folders in Nextcloud.
func (a *app) nextcloudFolders(w http.ResponseWriter, r *http.Request) {
	var list []nextcloud.Folder
	if a.call(w, r, "nextcloud.folders", nil, &list) {
		writeJSON(w, http.StatusOK, list)
	}
}
