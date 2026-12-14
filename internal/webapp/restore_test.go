package webapp

import (
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/gsid-nl/byonas/internal/rpc"
)

func TestBackupDownload(t *testing.T) {
	h := newHandler(quiet, &rpc.Client{Socket: fakeDaemon(t, nil)}, fstest.MapFS{}, Options{})
	_, cookie := logIn(t, h, "guido", "right")
	base := "/api/backup/machines/devbox/snapshots/88f10603/download?path="

	rec := get(t, h, base+"/home/dev/a.txt", cookie)
	if rec.Code != http.StatusOK || rec.Body.String() != "contents of /home/dev/a.txt" {
		t.Fatalf("download: %d %q", rec.Code, rec.Body)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename*=utf-8''Lettre%20%C3%A0%20Anne.txt` {
		t.Errorf("Content-Disposition %s", cd)
	}
	if rec := get(t, h, base+"/missing", cookie); rec.Code != http.StatusBadRequest {
		t.Errorf("a path that is not there: %d %s", rec.Code, rec.Body)
	}
	if rec := get(t, h, base+"/home/dev/a.txt"); rec.Code != http.StatusUnauthorized {
		t.Errorf("without a session: %d", rec.Code)
	}

	// Broken off midway: the response must not end as if it were whole.
	func() {
		defer func() {
			if r := recover(); r != http.ErrAbortHandler {
				t.Errorf("a download that broke off ended with %v", r)
			}
		}()
		get(t, h, base+"/broken", cookie)
	}()
}
