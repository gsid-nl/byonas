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
	cases = append(cases, []struct {
		name   string
		url    string
		body   any
		cookie bool
		status int
		msg    string
	}{
		{"large compose file", "PUT /api/stacks/hello/compose", map[string]any{"content": strings.Repeat("x", 250<<10)}, true, http.StatusNoContent, ""},
		{"stack name from the path", "PUT /api/stacks/hello/compose", map[string]any{"stack": "other", "content": strings.Repeat("x", 250<<10)}, true, http.StatusNoContent, ""},
		{"service from the path", "/api/services/docker.service/action", map[string]any{"unit": "ssh.service", "action": "restart"}, true, http.StatusNoContent, ""},
		{"reboot needs a session", "/api/system/reboot", map[string]any{}, false, http.StatusUnauthorized, ""},
		{"mail settings", "PUT /api/alerts/mail", map[string]any{"host": "smtp.example.com", "port": 587, "security": "starttls", "user": "me", "password": "secret", "from": "nas@example.com", "to": "me@example.com"}, true, http.StatusNoContent, ""},
		{"mail settings need a session", "PUT /api/alerts/mail", map[string]any{"host": "smtp.example.com"}, false, http.StatusUnauthorized, ""},
		{"share path from the URL", "PUT /api/shares/tank/media%20files", map[string]any{"path": "/etc", "clients": []map[string]any{{"host": "*", "access": "ro", "writes": "sync", "squash": "root_squash"}}}, true, http.StatusNoContent, ""},
		{"pool name from the path", "/api/pools/tank/grow", map[string]any{"pool": "other", "how": "cache", "disks": []string{"sdc"}}, true, http.StatusNoContent, ""},
		{"update check", "/api/stacks/check", map[string]any{}, true, http.StatusNoContent, ""},
		{"stack action", "/api/stacks/hello/action", map[string]any{"action": "update"}, true, http.StatusNoContent, ""},
		{"dataset name from the path", "PATCH /api/datasets/tank/media", map[string]any{"compression": "zstd"}, true, http.StatusNoContent, ""},
		{"no name smuggled in the body", "PATCH /api/datasets/tank/media", map[string]any{"name": "tank/other", "compression": "zstd"}, true, http.StatusNoContent, ""},
		{"snapshot name from the path", "DELETE /api/snapshots/tank/media@one", map[string]any{}, true, http.StatusNoContent, ""},
	}...)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var ck *http.Cookie
			if c.cookie {
				ck = cookie
			}
			method, url := "POST", c.url
			if m, u, ok := strings.Cut(c.url, " "); ok {
				method, url = m, u
			}
			rec := do(t, h, method, origin+url, c.body, ck)
			if rec.Code != c.status || !strings.Contains(rec.Body.String(), c.msg) {
				t.Fatalf("status %d %s, want %d containing %q", rec.Code, rec.Body, c.status, c.msg)
			}
		})
	}
}
