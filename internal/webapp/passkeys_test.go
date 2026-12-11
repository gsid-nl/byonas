package webapp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/descope/virtualwebauthn"

	"github.com/gsid-nl/byonas/internal/passkey"
	"github.com/gsid-nl/byonas/internal/rpc"
)

const origin = "http://localhost:8090"

var rp = virtualwebauthn.RelyingParty{ID: "localhost", Name: "byonas", Origin: origin}

func passkeyHandler(t *testing.T) http.Handler {
	t.Helper()
	store, err := passkey.Open(filepath.Join(t.TempDir(), "passkeys.json"))
	if err != nil {
		t.Fatal(err)
	}
	return newHandler(quiet, &rpc.Client{Socket: fakeDaemon(t, nil)}, fstest.MapFS{}, Options{
		Passkeys:    store,
		PasskeyHost: func(host string) bool { return host == "localhost" },
	})
}

// do sends a request as a browser on origin would.
func do(t *testing.T, h http.Handler, method, url string, body any, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body != nil {
		b, _ := json.Marshal(body)
		r = httptest.NewRequest(method, url, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, url, nil)
	}
	r.Header.Set("Origin", origin)
	if cookie != nil {
		r.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

type begin struct {
	Ceremony string          `json:"ceremony"`
	Options  json.RawMessage `json:"options"`
}

func beginOf(t *testing.T, rec *httptest.ResponseRecorder) begin {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("begin: status %d: %s", rec.Code, rec.Body)
	}
	var b begin
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

type device struct {
	auth virtualwebauthn.Authenticator
	cred virtualwebauthn.Credential
}

// register adds a passkey for the logged-in user and returns the device.
func register(t *testing.T, h http.Handler, cookie *http.Cookie) device {
	t.Helper()
	b := beginOf(t, do(t, h, "POST", origin+"/api/passkeys/register/begin", map[string]any{}, cookie))
	opts, err := virtualwebauthn.ParseAttestationOptions(string(b.Options))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b.Options, []byte(`"residentKey":"required"`)) || !bytes.Contains(b.Options, []byte(`"userVerification":"required"`)) {
		t.Errorf("options do not require a discoverable, verified passkey: %s", b.Options)
	}
	d := device{
		auth: virtualwebauthn.NewAuthenticatorWithOptions(virtualwebauthn.AuthenticatorOptions{UserHandle: []byte(opts.UserID)}),
		cred: virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2),
	}
	d.auth.AddCredential(d.cred)
	resp := virtualwebauthn.CreateAttestationResponse(rp, d.auth, d.cred, *opts)
	rec := do(t, h, "POST", origin+"/api/passkeys/register/finish",
		map[string]any{"ceremony": b.Ceremony, "name": "laptop", "credential": json.RawMessage(resp)}, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("register finish: status %d: %s", rec.Code, rec.Body)
	}
	return d
}

// passkeyLogin logs in with d and returns the response and session cookie.
func passkeyLogin(t *testing.T, h http.Handler, d device) (*httptest.ResponseRecorder, *http.Cookie) {
	t.Helper()
	b := beginOf(t, do(t, h, "POST", origin+"/api/passkeys/login/begin", map[string]any{}, nil))
	opts, err := virtualwebauthn.ParseAssertionOptions(string(b.Options))
	if err != nil {
		t.Fatal(err)
	}
	resp := virtualwebauthn.CreateAssertionResponse(rp, d.auth, d.cred, *opts)
	rec := do(t, h, "POST", origin+"/api/passkeys/login/finish",
		map[string]any{"ceremony": b.Ceremony, "credential": json.RawMessage(resp)}, nil)
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie && c.Value != "" {
			return rec, c
		}
	}
	return rec, nil
}

func TestPasskeyRegisterAndLogin(t *testing.T) {
	h := passkeyHandler(t)
	_, cookie := logIn(t, h, "guido", "right")
	d := register(t, h, cookie)

	var list []passkeyView
	rec := do(t, h, "GET", origin+"/api/passkeys", nil, cookie)
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Name != "laptop" {
		t.Fatalf("list: %s", rec.Body)
	}

	rec, session := passkeyLogin(t, h, d)
	if rec.Code != http.StatusOK || session == nil {
		t.Fatalf("passkey login: status %d: %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, "GET", origin+"/api/session", nil, session); rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"guido"`)) {
		t.Fatalf("session after passkey login: %d %s", rec.Code, rec.Body)
	}

	// Removed: the same passkey no longer logs in.
	if rec := do(t, h, "DELETE", origin+"/api/passkeys/"+list[0].ID, nil, cookie); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: status %d", rec.Code)
	}
	if rec, session := passkeyLogin(t, h, d); rec.Code != http.StatusUnauthorized || session != nil {
		t.Fatalf("login with a removed passkey: status %d", rec.Code)
	}
}

func TestPasskeyLockedAccount(t *testing.T) {
	h := passkeyHandler(t)
	_, cookie := logIn(t, h, "guido", "right")
	d := register(t, h, cookie)

	accountRefused["guido"] = true
	defer delete(accountRefused, "guido")
	if rec, session := passkeyLogin(t, h, d); rec.Code != http.StatusUnauthorized || session != nil {
		t.Fatalf("passkey login to a locked account: status %d", rec.Code)
	}
}

func TestPasskeysOnlyOnTrustedHosts(t *testing.T) {
	h := passkeyHandler(t)
	_, cookie := logIn(t, h, "guido", "right")

	var avail passkeysAvailable
	json.Unmarshal(do(t, h, "GET", "http://192.168.1.10:8443/api/passkeys/available", nil, nil).Body.Bytes(), &avail)
	if avail.Available {
		t.Fatal("passkeys offered on an IP address")
	}
	r := httptest.NewRequest("POST", "http://192.168.1.10:8443/api/passkeys/register/begin", bytes.NewReader([]byte("{}")))
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusConflict {
		t.Fatalf("register on an IP address: status %d, want 409", rec.Code)
	}
}

func TestPasskeyRegisterNeedsSession(t *testing.T) {
	h := passkeyHandler(t)
	if rec := do(t, h, "POST", origin+"/api/passkeys/register/begin", map[string]any{}, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", rec.Code)
	}
}
