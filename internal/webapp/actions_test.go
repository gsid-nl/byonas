package webapp

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gsid-nl/byonas/internal/rpc"
)

func TestScrubEndpoint(t *testing.T) {
	h := newHandler(quiet, &rpc.Client{Socket: fakeDaemon(t, nil)}, fstest.MapFS{}, Options{})
	_, cookie := logIn(t, h, "guido", "right")

	cases := []struct {
		name   string
		url    string
		body   any
		cookie bool
		status int
		msg    string
	}{
		{"start", "/api/pools/tank/scrub", map[string]any{}, true, http.StatusNoContent, ""},
		{"no session", "/api/pools/tank/scrub", map[string]any{}, false, http.StatusUnauthorized, ""},
		{"unknown pool", "/api/pools/other/scrub", map[string]any{}, true, http.StatusBadRequest, "no pool named other"},
		{"zpool refuses", "/api/pools/tank/scrub", map[string]any{"stop": true}, true, http.StatusConflict, "no active scrub"},
		{"unknown field", "/api/pools/tank/scrub", map[string]any{"now": true}, true, http.StatusBadRequest, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var ck *http.Cookie
			if c.cookie {
				ck = cookie
			}
			rec := do(t, h, "POST", origin+c.url, c.body, ck)
			if rec.Code != c.status || !strings.Contains(rec.Body.String(), c.msg) {
				t.Fatalf("status %d %s, want %d containing %q", rec.Code, rec.Body, c.status, c.msg)
			}
		})
	}
}
